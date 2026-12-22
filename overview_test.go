package main

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func seedOverviewRecord(t *testing.T, app *App, name string, quantity, change int64, timestamp string) {
	t.Helper()
	if _, err := app.db.Exec(
		`INSERT INTO records (account_name, quantity, timestamp, change) VALUES (?, ?, ?, ?)`,
		name, quantity, timestamp, change); err != nil {
		t.Fatalf("seed overview record for %s: %v", name, err)
	}
}

func TestOverviewSummaryTrendAndHeroCounts(t *testing.T) {
	app, _ := newTestApp(t)
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, beijingZone)

	seedAccount(t, app, "甲", "甲 -  - 学神附体 - 明日之后", "2026-12-22 09:00:00", nil)
	seedAccount(t, app, "乙", "乙 -  - 明日返校 - 明日之后", "2026-12-21 09:00:00", nil)
	seedAccount(t, app, "丙", "丙 -  - 学神附体 - 明日之后", "2026-12-22 09:00:00", "2099-01-01 00:00:00")
	if _, err := app.db.Exec(`INSERT OR REPLACE INTO app_meta (key, value) VALUES ('change_baseline', '2000-01-01 00:00:00')`); err != nil {
		t.Fatal(err)
	}
	if _, err := app.db.Exec(`
		UPDATE accounts SET hero_return_started_at = CASE account_name
			WHEN '甲' THEN '2026-12-07 12:00:00'
			WHEN '乙' THEN '2026-12-20 12:00:00'
			ELSE NULL END`); err != nil {
		t.Fatal(err)
	}

	seedOverviewRecord(t, app, "甲", 100, 0, "2026-12-18 10:00:00")
	seedOverviewRecord(t, app, "甲", 150, 50, "2026-12-20 10:00:00")
	seedOverviewRecord(t, app, "甲", 120, -30, "2026-12-22 09:00:00")
	seedOverviewRecord(t, app, "乙", 200, 0, "2026-12-15 09:00:00")
	seedOverviewRecord(t, app, "乙", 260, 60, "2026-12-21 09:00:00")
	seedOverviewRecord(t, app, "丙", 999, 0, "2026-12-19 09:00:00")

	data, err := app.buildOverview(context.Background(), now, 5)
	if err != nil {
		t.Fatalf("buildOverview: %v", err)
	}
	s := data.Summary
	if s.TotalGold != 380 {
		t.Fatalf("total_gold = %d, want 380 (banned 丙 excluded, latest 甲 120 + 乙 260)", s.TotalGold)
	}
	if s.TotalChange != 80 {
		t.Fatalf("total_change = %d, want 80", s.TotalChange)
	}
	if s.BannedCount != 1 || s.AccountCount != 3 || s.ActiveCount != 2 {
		t.Fatalf("account counts = banned %d / total %d / active %d, want 1/3/2", s.BannedCount, s.AccountCount, s.ActiveCount)
	}
	if s.HeroTracking != 2 || s.HeroCounting != 1 || s.HeroReady != 1 {
		t.Fatalf("hero counts = tracking %d / counting %d / ready %d, want 2/1/1", s.HeroTracking, s.HeroCounting, s.HeroReady)
	}
	if s.HistoryCount != 6 {
		t.Fatalf("history_count = %d, want 6", s.HistoryCount)
	}
	if s.LastUpdate != "2026-12-22 09:00:00" {
		t.Fatalf("last_update = %q", s.LastUpdate)
	}
	if data.Version != appVersion || data.RepoURL != repoURL || data.Days != 5 {
		t.Fatalf("overview envelope = %+v", data)
	}
	if len(data.GoldTrend) != 5 {
		t.Fatalf("len(gold_trend) = %d, want 5", len(data.GoldTrend))
	}
	want := []OverviewTrendPoint{
		{Date: "2026-12-18", TotalGold: 300, DailyChange: 0, AccountCount: 2, Recorded: true},
		{Date: "2026-12-19", TotalGold: 300, DailyChange: 0, AccountCount: 2, Recorded: false},
		{Date: "2026-12-20", TotalGold: 350, DailyChange: 50, AccountCount: 2, Recorded: true},
		{Date: "2026-12-21", TotalGold: 410, DailyChange: 60, AccountCount: 2, Recorded: true},
		{Date: "2026-12-22", TotalGold: 380, DailyChange: -30, AccountCount: 2, Recorded: true},
	}
	for i, w := range want {
		if data.GoldTrend[i] != w {
			t.Fatalf("gold_trend[%d] = %+v, want %+v", i, data.GoldTrend[i], w)
		}
	}
	if data.GoldTrend[len(data.GoldTrend)-1].TotalGold != s.TotalGold {
		t.Fatalf("last trend point %d != total_gold %d", data.GoldTrend[len(data.GoldTrend)-1].TotalGold, s.TotalGold)
	}
}

func TestOverviewEmptyDatabaseAndValidation(t *testing.T) {
	app, _ := newTestApp(t)
	h := app.routes()

	rec := doJSON(t, h, "GET", "/api/overview?days=7", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("empty overview status = %d: %s", rec.Code, rec.Body.String())
	}
	obj := decodeJSONMap(t, rec)
	s := mustObject(t, obj["summary"], "summary")
	if mustNum(t, s, "total_gold") != 0 || mustNum(t, s, "hero_tracking") != 0 || mustNum(t, s, "banned_count") != 0 {
		t.Fatalf("empty summary = %v", s)
	}
	trend := mustArray(t, obj["gold_trend"], "gold_trend")
	if len(trend) != 7 {
		t.Fatalf("empty trend length = %d, want 7", len(trend))
	}
	for i, raw := range trend {
		p := mustObject(t, raw, "trend point")
		if mustNum(t, p, "total_gold") != 0 || mustBool(t, p, "recorded") {
			t.Fatalf("empty trend[%d] = %v", i, p)
		}
	}

	// Default window is 30 days, and the repo URL is always present.
	rec = doJSON(t, h, "GET", "/api/overview", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("default overview status = %d", rec.Code)
	}
	obj = decodeJSONMap(t, rec)
	if len(mustArray(t, obj["gold_trend"], "gold_trend")) != overviewDefaultDays {
		t.Fatalf("default trend length != %d", overviewDefaultDays)
	}
	if mustStr(t, obj, "repo_url") != "https://github.com/SunnyMelor/Gold-Bar-Butler" {
		t.Fatalf("repo_url = %q", mustStr(t, obj, "repo_url"))
	}

	for _, target := range []string{
		"/api/overview?days=0",
		"/api/overview?days=-1",
		"/api/overview?days=366",
		"/api/overview?days=abc",
	} {
		rec = doJSON(t, h, "GET", target, "")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400 (%s)", target, rec.Code, rec.Body.String())
		}
	}
}
