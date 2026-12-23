package main

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Overview is the read-only data contract behind the main dashboard.  The
// dashboard is deliberately small: four headline numbers plus enough daily
// history to draw the gold-total and daily-change charts.  Everything that
// belongs to a single account lives on /accounts or /hero-return instead.

const (
	overviewDefaultDays = 30
	overviewMaxDays     = 365
	repoURL             = "https://github.com/SunnyMelor/Gold-Bar-Butler"
)

type OverviewSummary struct {
	TotalGold    int64  `json:"total_gold"`
	TotalChange  int64  `json:"total_change"`
	BannedCount  int    `json:"banned_count"`
	AccountCount int    `json:"account_count"`
	ActiveCount  int    `json:"active_count"`
	HeroTracking int    `json:"hero_tracking"`
	HeroCounting int    `json:"hero_counting"`
	HeroReady    int    `json:"hero_ready"`
	HistoryCount int64  `json:"history_count"`
	LastUpdate   string `json:"last_update"`
	SproutCount  int    `json:"sprout_count"`
}

type OverviewTrendPoint struct {
	Date         string `json:"date"`
	TotalGold    int64  `json:"total_gold"`
	DailyChange  int64  `json:"daily_change"`
	AccountCount int    `json:"account_count"`
	Recorded     bool   `json:"recorded"`
}

type OverviewResponse struct {
	Summary     OverviewSummary      `json:"summary"`
	GoldTrend   []OverviewTrendPoint `json:"gold_trend"`
	Sprouts     []OverviewSproutItem `json:"sprouts"`
	Schedule    GameSchedule         `json:"schedule"`
	Days        int                  `json:"days"`
	GeneratedAt string               `json:"generated_at"`
	Version     string               `json:"version"`
	RepoURL     string               `json:"repo_url"`
}

func parseOverviewDays(raw string) (int, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return overviewDefaultDays, true
	}
	days, err := strconv.Atoi(raw)
	if err != nil || days < 1 || days > overviewMaxDays {
		return 0, false
	}
	return days, true
}

// buildOverview reads the summary and fills a Beijing-calendar daily series.
// The series is forward-filled: every day ends with each (currently unbanned)
// account's latest known quantity on or before that day.  That keeps the last
// chart point equal to the "总金条数" KPI even on days with no OCR activity.
func (a *App) buildOverview(ctx context.Context, now time.Time, days int) (OverviewResponse, error) {
	now = now.In(beijingZone).Truncate(time.Second)
	if days < 1 || days > overviewMaxDays {
		days = overviewDefaultDays
	}

	summary := OverviewSummary{}
	var err error
	summary.TotalGold, summary.TotalChange, err = a.getGlobalTotals(ctx)
	if err != nil {
		return OverviewResponse{}, err
	}

	if err := a.db.QueryRowContext(ctx, `
		SELECT
			COUNT(*),
			COALESCE(SUM(CASE WHEN banned_until IS NOT NULL AND banned_until <> '' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN banned_until IS NULL OR banned_until = '' THEN 1 ELSE 0 END), 0)
		FROM accounts`).Scan(&summary.AccountCount, &summary.BannedCount, &summary.ActiveCount); err != nil {
		return OverviewResponse{}, err
	}

	if err := a.db.QueryRowContext(ctx, `
		SELECT COUNT(*), COALESCE(MAX(timestamp), '')
		FROM records`).Scan(&summary.HistoryCount, &summary.LastUpdate); err != nil {
		return OverviewResponse{}, err
	}

	if err := a.db.QueryRowContext(ctx, `
		SELECT COALESCE(MAX(r.timestamp), '')
		FROM records r JOIN accounts a ON a.account_name = r.account_name
		WHERE a.banned_until IS NULL OR a.banned_until = ''`).Scan(&summary.LastUpdate); err != nil {
		return OverviewResponse{}, err
	}

	rows, err := a.db.QueryContext(ctx, `
		SELECT hero_return_started_at FROM accounts
		WHERE hero_return_started_at IS NOT NULL AND hero_return_started_at <> ''`)
	if err != nil {
		return OverviewResponse{}, err
	}
	for rows.Next() {
		var started string
		if err := rows.Scan(&started); err != nil {
			rows.Close()
			return OverviewResponse{}, err
		}
		summary.HeroTracking++
		if t, ok := parseHeroTime(started); ok && !now.Before(t.Add(HeroReturnDays*24*time.Hour)) {
			summary.HeroReady++
		} else {
			summary.HeroCounting++
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return OverviewResponse{}, err
	}
	rows.Close()

	// The main panel only carries a compact sprout-plan summary and today's
	// game schedule. The full role list stays on /accounts, so this endpoint
	// does not load accounts/groups or build a second roster payload.
	sprouts, err := a.buildOverviewSprouts(ctx, now)
	if err != nil {
		return OverviewResponse{}, err
	}
	summary.SproutCount = len(sprouts)

	type quantityRecord struct {
		account  string
		quantity int64
		change   int64
		at       time.Time
	}
	recordRows, err := a.db.QueryContext(ctx, `
		SELECT r.account_name, r.quantity, r.change, r.timestamp
		FROM records r JOIN accounts a ON a.account_name = r.account_name
		WHERE a.banned_until IS NULL OR a.banned_until = ''
		ORDER BY r.timestamp ASC, r.id ASC`)
	if err != nil {
		return OverviewResponse{}, err
	}
	records := make([]quantityRecord, 0)
	for recordRows.Next() {
		var (
			rec quantityRecord
			raw string
		)
		if err := recordRows.Scan(&rec.account, &rec.quantity, &rec.change, &raw); err != nil {
			recordRows.Close()
			return OverviewResponse{}, err
		}
		parsed, ok := parseHeroTime(raw)
		if !ok {
			continue
		}
		rec.at = parsed.In(beijingZone)
		records = append(records, rec)
	}
	if err := recordRows.Err(); err != nil {
		recordRows.Close()
		return OverviewResponse{}, err
	}
	recordRows.Close()

	y, m, d := now.Date()
	startDay := time.Date(y, m, d-(days-1), 0, 0, 0, 0, beijingZone)
	latest := make(map[string]int64)
	var runningTotal int64
	idx := 0
	// Prime the running total with everything known before the window.
	for idx < len(records) && records[idx].at.Before(startDay) {
		rec := records[idx]
		prev := latest[rec.account]
		runningTotal += rec.quantity - prev
		latest[rec.account] = rec.quantity
		idx++
	}

	points := make([]OverviewTrendPoint, 0, days)
	for i := 0; i < days; i++ {
		dayStart := startDay.AddDate(0, 0, i)
		dayEnd := dayStart.AddDate(0, 0, 1)
		var dailyChange int64
		recorded := false
		for idx < len(records) && records[idx].at.Before(dayEnd) {
			rec := records[idx]
			prev := latest[rec.account]
			runningTotal += rec.quantity - prev
			latest[rec.account] = rec.quantity
			dailyChange += rec.change
			recorded = true
			idx++
		}
		points = append(points, OverviewTrendPoint{
			Date:         dayStart.Format("2006-01-02"),
			TotalGold:    runningTotal,
			DailyChange:  dailyChange,
			AccountCount: len(latest),
			Recorded:     recorded,
		})
	}

	return OverviewResponse{
		Summary:     summary,
		GoldTrend:   points,
		Sprouts:     sprouts,
		Schedule:    buildGameSchedule(now),
		Days:        days,
		GeneratedAt: now.Format(timeLayout),
		Version:     appVersion,
		RepoURL:     repoURL,
	}, nil
}

func (a *App) handleOverview(w http.ResponseWriter, r *http.Request) {
	days, ok := parseOverviewDays(r.URL.Query().Get("days"))
	if !ok {
		writeJSONError(w, http.StatusBadRequest, "days 参数无效：应为 1~365 的整数")
		return
	}
	ctx := r.Context()
	if _, err := a.checkAndAutoReset(ctx); err != nil {
		a.log.Errorf("自动复位检查失败: %v", err)
	}
	if err := a.autoUnbanAccounts(ctx); err != nil {
		a.log.Errorf("自动解封账号时出错: %v", err)
	}
	data, err := a.buildOverview(ctx, nowBeijing(), days)
	if err != nil {
		a.log.Errorf("获取主面板概览时出错: %v", err)
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, data)
}
