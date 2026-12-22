package main

import (
	"context"
	"database/sql"
	"math"
	"net/http"
	"sort"
	"time"
)

// This file is the legacy automatic hero-return eligibility engine
// (GET /api/hero-return + dashboard-state.hero_return).  Since v1.4 the UI
// only uses the manual tracker in manualhero.go and the 3+3+6 planner in
// weeklycombo.go; this API, last_gold_at and hero_return_log stay for
// backwards compatibility.  parseHeroTime() is still shared by both live
// modules, so keep it here until those callers move to a common file.

// HeroReturnDays is how long a character has to stay unrecognized before it
// becomes eligible for the "hero return" (英雄回归) campaign.
const HeroReturnDays = 15

// HeroReturnAccount is one tracked, unbanned account in the eligible/pending
// lists (and inside eligible_by_server).
type HeroReturnAccount struct {
	AccountName      string  `json:"account_name"`
	Server           string  `json:"server"`
	WindowTitle      string  `json:"window_title"`
	GoldQuantity     int64   `json:"gold_quantity"`
	LastGoldAt       string  `json:"last_gold_at"`
	EligibleAt       string  `json:"eligible_at"`
	RemainingSeconds int64   `json:"remaining_seconds"`
	ElapsedDays      int     `json:"elapsed_days"`
	OverdueDays      int     `json:"overdue_days"`
	Progress         float64 `json:"progress"`
}

// HeroReturnUntracked is an unbanned account that has never been recognized.
type HeroReturnUntracked struct {
	AccountName  string `json:"account_name"`
	Server       string `json:"server"`
	WindowTitle  string `json:"window_title"`
	GoldQuantity int64  `json:"gold_quantity"`
}

type HeroReturnServerGroup struct {
	Server   string              `json:"server"`
	Accounts []HeroReturnAccount `json:"accounts"`
	Count    int                 `json:"count"`
}

// HeroReturnRecent is one recognition event from hero_return_log.
type HeroReturnRecent struct {
	ID               int64   `json:"id"`
	AccountName      string  `json:"account_name"`
	Server           string  `json:"server"`
	Quantity         int64   `json:"quantity"`
	RecognizedAt     string  `json:"recognized_at"`
	EligibleAt       string  `json:"eligible_at"`
	Eligible         bool    `json:"eligible"`
	RemainingSeconds int64   `json:"remaining_seconds"`
	ElapsedDays      int     `json:"elapsed_days"`
	Progress         float64 `json:"progress"`
}

type HeroReturnStats struct {
	Total               int     `json:"total"`
	Eligible            int     `json:"eligible"`
	Pending             int     `json:"pending"`
	Untracked           int     `json:"untracked"`
	NextEligibleAt      *string `json:"next_eligible_at"`
	NextEligibleAccount string  `json:"next_eligible_account"`
}

type HeroReturnData struct {
	Days             int                     `json:"days"`
	Now              string                  `json:"now"`
	Stats            HeroReturnStats         `json:"stats"`
	Eligible         []HeroReturnAccount     `json:"eligible"`
	EligibleByServer []HeroReturnServerGroup `json:"eligible_by_server"`
	Pending          []HeroReturnAccount     `json:"pending"`
	Untracked        []HeroReturnUntracked   `json:"untracked"`
	Recent           []HeroReturnRecent      `json:"recent"`
}

// heroEligibleAt is the one and only eligible-time calculation: the stored
// Beijing wall-clock timestamp plus HeroReturnDays * 24h.  time.ParseInLocation
// keeps it independent of the host timezone.
func heroEligibleAt(last time.Time) time.Time {
	return last.Add(HeroReturnDays * 24 * time.Hour)
}

func parseHeroTime(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation(timeLayout, s, beijingZone)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// heroProgress returns elapsed/15d*100 clamped to [0,100] and rounded to one
// decimal place.  Negative durations (clock skew / future timestamps) count 0.
func heroProgress(elapsed time.Duration) float64 {
	if elapsed <= 0 {
		return 0
	}
	raw := elapsed.Seconds() / (float64(HeroReturnDays) * 24 * 3600) * 100
	if raw >= 100 {
		return 100
	}
	return math.Round(raw*10) / 10
}

// heroNameLess gives the natural account ordering used by the hero-return
// lists, with a raw-string fallback so case-only differences stay stable.
func heroNameLess(a, b string) bool {
	if naturalLess(a, b) {
		return true
	}
	if naturalLess(b, a) {
		return false
	}
	return a < b
}

func heroElapsedDays(elapsed time.Duration) int {
	if elapsed <= 0 {
		return 0
	}
	return int(elapsed.Hours() / 24)
}

func heroRemainingSeconds(eligibleAt, now time.Time) int64 {
	if !eligibleAt.After(now) {
		return 0
	}
	remaining := int64(eligibleAt.Sub(now).Seconds())
	if remaining < 0 {
		return 0
	}
	return remaining
}

func heroOverdueDays(eligibleAt, now time.Time) int {
	elapsed := now.Sub(eligibleAt)
	if elapsed <= 0 {
		return 0
	}
	return int(elapsed.Hours() / 24)
}

// backfillHeroReturn is idempotent.  It runs on every initDatabase call:
//  1. accounts.last_gold_at that is NULL/” is filled from the account's
//     latest record; accounts with no records stay NULL (untracked).
//  2. every tracked account without any hero_return_log row gets one backfill
//     row whose quantities/title come from the current account/records state.
func (a *App) backfillHeroReturn(ctx context.Context) error {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if _, err := tx.ExecContext(ctx, `
        UPDATE accounts
        SET last_gold_at = (
            SELECT MAX(r.timestamp) FROM records r WHERE r.account_name = accounts.account_name
        )
        WHERE last_gold_at IS NULL OR last_gold_at = ''`); err != nil {
		return err
	}

	rows, err := tx.QueryContext(ctx, `
        SELECT a.account_name, a.last_gold_at, COALESCE(a.window_title, ''), COALESCE(r.quantity, 0)
        FROM accounts a
        LEFT JOIN (
            SELECT account_name, quantity,
                   ROW_NUMBER() OVER (PARTITION BY account_name ORDER BY timestamp DESC, id DESC) as rn
            FROM records
        ) r ON r.account_name = a.account_name AND r.rn = 1
        WHERE a.last_gold_at IS NOT NULL AND a.last_gold_at != ''
          AND NOT EXISTS (SELECT 1 FROM hero_return_log h WHERE h.account_name = a.account_name)
        ORDER BY a.account_name ASC`)
	if err != nil {
		return err
	}
	type candidate struct {
		accountName string
		lastGoldAt  string
		windowTitle string
		quantity    int64
	}
	var candidates []candidate
	for rows.Next() {
		var c candidate
		var lastGoldAt sql.NullString
		if err := rows.Scan(&c.accountName, &lastGoldAt, &c.windowTitle, &c.quantity); err != nil {
			rows.Close()
			return err
		}
		if !lastGoldAt.Valid || lastGoldAt.String == "" {
			continue
		}
		c.lastGoldAt = lastGoldAt.String
		candidates = append(candidates, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	for _, c := range candidates {
		recognized, ok := parseHeroTime(c.lastGoldAt)
		if !ok {
			a.log.Warnf("英雄回归回填跳过账号 %s：无法解析 last_gold_at %q", c.accountName, c.lastGoldAt)
			continue
		}
		eligibleAt := heroEligibleAt(recognized).Format(timeLayout)
		if _, err := tx.ExecContext(ctx, `
            INSERT INTO hero_return_log (account_name, recognized_at, eligible_at, quantity, window_title, created_at)
            SELECT ?, ?, ?, ?, ?, ?
            WHERE NOT EXISTS (SELECT 1 FROM hero_return_log WHERE account_name = ?)`,
			c.accountName, c.lastGoldAt, eligibleAt, c.quantity, c.windowTitle, c.lastGoldAt, c.accountName); err != nil {
			return err
		}
	}

	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true
	if len(candidates) > 0 {
		a.log.Infof("已为 %d 个账号回填英雄回归识别记录。", len(candidates))
	}
	return nil
}

type heroAccountRow struct {
	accountName string
	windowTitle string
	lastGoldAt  string
	hasLastGold bool
	gold        int64
}

// getHeroReturnDataAt is a pure read: callers pass the reference time so the
// calculation is fully testable.  Banned accounts are excluded from every
// list and statistic; the handler and dashboard-state run autoUnbanAccounts
// first, so expired bans naturally re-enter.
func (a *App) getHeroReturnDataAt(ctx context.Context, now time.Time) (HeroReturnData, error) {
	now = now.In(beijingZone)
	out := HeroReturnData{
		Days:             HeroReturnDays,
		Now:              now.Format(timeLayout),
		Eligible:         make([]HeroReturnAccount, 0),
		EligibleByServer: make([]HeroReturnServerGroup, 0),
		Pending:          make([]HeroReturnAccount, 0),
		Untracked:        make([]HeroReturnUntracked, 0),
		Recent:           make([]HeroReturnRecent, 0),
	}

	rows, err := a.db.QueryContext(ctx, `
        SELECT a.account_name, COALESCE(a.window_title, ''), a.last_gold_at, COALESCE(r.quantity, 0)
        FROM accounts a
        LEFT JOIN (
            SELECT account_name, quantity,
                   ROW_NUMBER() OVER (PARTITION BY account_name ORDER BY timestamp DESC, id DESC) as rn
            FROM records
        ) r ON r.account_name = a.account_name AND r.rn = 1
        WHERE a.banned_until IS NULL
        ORDER BY a.account_name ASC`)
	if err != nil {
		return out, err
	}
	var accountRows []heroAccountRow
	for rows.Next() {
		var (
			row      heroAccountRow
			lastGold sql.NullString
			quantity sql.NullInt64
		)
		if err := rows.Scan(&row.accountName, &row.windowTitle, &lastGold, &quantity); err != nil {
			rows.Close()
			return out, err
		}
		if lastGold.Valid && lastGold.String != "" {
			row.hasLastGold = true
			row.lastGoldAt = lastGold.String
		}
		row.gold = quantity.Int64
		accountRows = append(accountRows, row)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return out, err
	}
	rows.Close()

	for _, row := range accountRows {
		server := extractServerName(row.windowTitle)
		if !row.hasLastGold {
			out.Untracked = append(out.Untracked, HeroReturnUntracked{
				AccountName:  row.accountName,
				Server:       server,
				WindowTitle:  row.windowTitle,
				GoldQuantity: row.gold,
			})
			continue
		}
		last, ok := parseHeroTime(row.lastGoldAt)
		if !ok {
			// A malformed legacy timestamp cannot produce a trustworthy
			// eligibility time, so the account is treated as untracked.
			out.Untracked = append(out.Untracked, HeroReturnUntracked{
				AccountName:  row.accountName,
				Server:       server,
				WindowTitle:  row.windowTitle,
				GoldQuantity: row.gold,
			})
			continue
		}
		eligibleAt := heroEligibleAt(last)
		elapsed := now.Sub(last)
		item := HeroReturnAccount{
			AccountName:      row.accountName,
			Server:           server,
			WindowTitle:      row.windowTitle,
			GoldQuantity:     row.gold,
			LastGoldAt:       row.lastGoldAt,
			EligibleAt:       eligibleAt.Format(timeLayout),
			RemainingSeconds: heroRemainingSeconds(eligibleAt, now),
			ElapsedDays:      heroElapsedDays(elapsed),
			OverdueDays:      heroOverdueDays(eligibleAt, now),
			Progress:         heroProgress(elapsed),
		}
		if now.Before(eligibleAt) {
			out.Pending = append(out.Pending, item)
		} else {
			out.Eligible = append(out.Eligible, item)
		}
	}

	// Pending: earliest eligible first; same instant ordered naturally by name.
	sort.SliceStable(out.Pending, func(i, j int) bool {
		if out.Pending[i].EligibleAt != out.Pending[j].EligibleAt {
			return out.Pending[i].EligibleAt < out.Pending[j].EligibleAt
		}
		return heroNameLess(out.Pending[i].AccountName, out.Pending[j].AccountName)
	})
	// Eligible: earliest satisfied first (natural tie-break for stability).
	sort.SliceStable(out.Eligible, func(i, j int) bool {
		if out.Eligible[i].EligibleAt != out.Eligible[j].EligibleAt {
			return out.Eligible[i].EligibleAt < out.Eligible[j].EligibleAt
		}
		return heroNameLess(out.Eligible[i].AccountName, out.Eligible[j].AccountName)
	})
	// Untracked: natural name order.
	sort.SliceStable(out.Untracked, func(i, j int) bool {
		return heroNameLess(out.Untracked[i].AccountName, out.Untracked[j].AccountName)
	})

	// Group eligible accounts by server; servers naturally sorted, accounts
	// keep the eligible ordering (earliest eligible first) inside each group.
	grouped := make(map[string][]HeroReturnAccount)
	servers := make([]string, 0)
	for _, item := range out.Eligible {
		if _, ok := grouped[item.Server]; !ok {
			servers = append(servers, item.Server)
		}
		grouped[item.Server] = append(grouped[item.Server], item)
	}
	sort.SliceStable(servers, func(i, j int) bool { return heroNameLess(servers[i], servers[j]) })
	for _, server := range servers {
		accounts := grouped[server]
		out.EligibleByServer = append(out.EligibleByServer, HeroReturnServerGroup{
			Server:   server,
			Accounts: accounts,
			Count:    len(accounts),
		})
	}

	// Recent: the 20 latest recognition events of unbanned accounts.
	recentRows, err := a.db.QueryContext(ctx, `
        SELECT h.id, h.account_name, h.quantity, h.recognized_at, h.eligible_at, COALESCE(h.window_title, '')
        FROM hero_return_log h
        JOIN accounts a ON a.account_name = h.account_name
        WHERE a.banned_until IS NULL
        ORDER BY h.recognized_at DESC, h.id DESC
        LIMIT 20`)
	if err != nil {
		return out, err
	}
	defer recentRows.Close()
	for recentRows.Next() {
		var (
			id                       int64
			accountName              string
			quantity                 sql.NullInt64
			recognizedAt, eligibleAt string
			windowTitle              string
		)
		if err := recentRows.Scan(&id, &accountName, &quantity, &recognizedAt, &eligibleAt, &windowTitle); err != nil {
			return out, err
		}
		recognized, ok := parseHeroTime(recognizedAt)
		if !ok {
			continue
		}
		eligible, ok := parseHeroTime(eligibleAt)
		if !ok {
			continue
		}
		elapsed := now.Sub(recognized)
		out.Recent = append(out.Recent, HeroReturnRecent{
			ID:               id,
			AccountName:      accountName,
			Server:           extractServerName(windowTitle),
			Quantity:         quantity.Int64,
			RecognizedAt:     recognizedAt,
			EligibleAt:       eligibleAt,
			Eligible:         !now.Before(eligible),
			RemainingSeconds: heroRemainingSeconds(eligible, now),
			ElapsedDays:      heroElapsedDays(elapsed),
			Progress:         heroProgress(elapsed),
		})
	}
	if err := recentRows.Err(); err != nil {
		return out, err
	}

	out.Stats = HeroReturnStats{
		Total:     len(out.Eligible) + len(out.Pending) + len(out.Untracked),
		Eligible:  len(out.Eligible),
		Pending:   len(out.Pending),
		Untracked: len(out.Untracked),
	}
	if len(out.Pending) > 0 {
		next := out.Pending[0].EligibleAt
		out.Stats.NextEligibleAt = &next
		out.Stats.NextEligibleAccount = out.Pending[0].AccountName
	}
	return out, nil
}

func (a *App) handleHeroReturn(w http.ResponseWriter, r *http.Request) {
	// Same side effect as /api/accounts: expired bans are lifted first.  The
	// weekly auto-reset is deliberately NOT triggered here.
	if err := a.autoUnbanAccounts(r.Context()); err != nil {
		a.log.Errorf("自动解封账号时出错: %v", err)
	}
	// Truncate the reference time to whole seconds: all stored timestamps have
	// second precision, so this keeps "now", remaining_seconds and the
	// pending/eligible boundary mutually consistent for API clients.
	data, err := a.getHeroReturnDataAt(r.Context(), nowBeijing().Truncate(time.Second))
	if err != nil {
		a.log.Errorf("获取英雄回归数据时出错: %v", err)
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, data)
}
