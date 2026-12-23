package main

import (
	"context"
	"testing"
	"time"
)

func scheduleTime(y int, m time.Month, d, hh, mm, ss int) time.Time {
	return time.Date(y, m, d, hh, mm, ss, 0, beijingZone)
}

func TestGameScheduleBeforeAndAtDailyReset(t *testing.T) {
	// 2026-12-23 02:10 is still the game day of 2026-12-22, which is the
	// user-observed 秋日秘径 (the table's 12-22 row).  At 03:00 the game day
	// rolls to 12-23 and 黄沙戈壁.
	before := buildGameSchedule(scheduleTime(2026, 12, 23, 2, 10, 0))
	if before.GameDate != "2026-12-22" || before.Daily.Date != "2026-12-22" || before.Daily.Weekday != "周二" {
		t.Fatalf("before reset daily = %+v, game_date=%q", before.Daily, before.GameDate)
	}
	if before.Daily.Dungeon != "秋日秘径" {
		t.Fatalf("before reset dungeon = %q, want 秋日秘径", before.Daily.Dungeon)
	}
	if before.NextDailyReset != "2026-12-23 03:00:00" || before.NextDailyResetIn != 3000 {
		t.Fatalf("next daily reset = %q in %ds, want 2026-12-23 03:00:00 / 3000", before.NextDailyReset, before.NextDailyResetIn)
	}
	wantUpcoming := []struct{ date, weekday, dungeon, relative string }{
		{"2026-12-23", "周三", "黄沙戈壁", "明天"},
		{"2026-12-24", "周四", "黑泥沼", "后天"},
		{"2026-12-25", "周五", "高地工厂", "3 天后"},
		{"2026-12-26", "周六", "迷境诡林", "4 天后"},
		{"2026-12-27", "周日", "黑珍珠城堡", "5 天后"},
		{"2026-12-28", "周一", "海岛暗礁", "6 天后"},
		{"2026-12-29", "周二", "山脚据点", "7 天后"},
	}
	if len(before.Upcoming) != len(wantUpcoming) {
		t.Fatalf("len(upcoming) = %d, want %d", len(before.Upcoming), len(wantUpcoming))
	}
	for i, w := range wantUpcoming {
		got := before.Upcoming[i]
		if got.Date != w.date || got.Weekday != w.weekday || got.Dungeon != w.dungeon || got.Relative != w.relative {
			t.Fatalf("upcoming[%d] = %+v, want %+v", i, got, w)
		}
	}
	if before.DailyResetHour != 3 || before.WeeklyResetHour != 3 || before.WeeklyResetWeekday != 0 || before.WeeklyResetWeekdayCN != "周日" {
		t.Fatalf("reset constants = %+v", before)
	}

	at := buildGameSchedule(scheduleTime(2026, 12, 23, 3, 0, 0))
	if at.GameDate != "2026-12-23" || at.Daily.Dungeon != "黄沙戈壁" || at.Daily.Weekday != "周三" {
		t.Fatalf("at reset daily = %+v, game_date=%q", at.Daily, at.GameDate)
	}
	if at.NextDailyReset != "2026-12-24 03:00:00" || at.NextDailyResetIn != 86400 {
		t.Fatalf("at reset next daily = %q in %ds", at.NextDailyReset, at.NextDailyResetIn)
	}
}

func TestGameScheduleWeeklyBossAndAlliance(t *testing.T) {
	// Week beginning Sunday 2026-12-20: 英雄公园 + 一祸起蛛巢.
	now := scheduleTime(2026, 12, 23, 2, 10, 0)
	s := buildGameSchedule(now)
	if s.WeeklyBoss.Name != "英雄公园" || s.WeeklyBoss.NextKnown {
		t.Fatalf("weekly boss = %+v", s.WeeklyBoss)
	}
	if s.NextWeeklyReset != "2026-12-27 03:00:00" || s.NextWeeklyResetIn != 4*86400+50*60 {
		t.Fatalf("next weekly = %q in %ds", s.NextWeeklyReset, s.NextWeeklyResetIn)
	}
	if s.WeeklyBoss.DurationDays != 7 || s.WeeklyBoss.WeekStart != "2026-12-20 03:00:00" || s.WeeklyBoss.WeekEnd != "2026-12-27 03:00:00" {
		t.Fatalf("weekly boss window = %+v", s.WeeklyBoss)
	}
	a := s.Alliance
	if a.Name != "祸起蛛巢" || a.Label != "一祸起蛛巢" || a.Stage != "第 1 周" {
		t.Fatalf("alliance current = %+v", a)
	}
	if !a.NextKnown || a.NextName != "祸起蛛巢" || a.NextLabel != "二祸起蛛巢" || a.NextStage != "第 2 周" {
		t.Fatalf("alliance next = %+v", a)
	}
	if len(a.Future) != 3 || a.Future[0].WeekStart != "2026-12-27 03:00:00" || !a.Future[0].IsNext || a.Future[1].Label != "三祸起蛛巢" {
		t.Fatalf("alliance future = %+v", a.Future)
	}
	if a.DurationDays != 7 || a.NextResetAt != "2026-12-27 03:00:00" || a.RefreshRule == "" {
		t.Fatalf("alliance rules = %+v", a)
	}

	// 2026-12-27 02:59 is still Saturday's game day and the old week.
	before := buildGameSchedule(scheduleTime(2026, 12, 27, 2, 59, 59))
	if before.GameDate != "2026-12-26" || before.Daily.Dungeon != "迷境诡林" {
		t.Fatalf("Sunday before reset daily = %+v", before.Daily)
	}
	if before.WeeklyBoss.Name != "英雄公园" || before.Alliance.Label != "一祸起蛛巢" ||
		before.NextWeeklyReset != "2026-12-27 03:00:00" || before.NextWeeklyResetIn != 1 {
		t.Fatalf("Sunday before reset weekly = %+v / %+v / %q in %ds", before.WeeklyBoss, before.Alliance, before.NextWeeklyReset, before.NextWeeklyResetIn)
	}

	// At exactly Sunday 03:00 the new week starts: 二祸起蛛巢.  The next
	// weekly boss rotation is not known yet and must not be invented.
	at := buildGameSchedule(scheduleTime(2026, 12, 27, 3, 0, 0))
	if at.GameDate != "2026-12-27" || at.Daily.Dungeon != "黑珍珠城堡" {
		t.Fatalf("Sunday at reset daily = %+v", at.Daily)
	}
	if at.WeeklyBoss.Name != "待确认" || at.WeeklyBoss.NextKnown {
		t.Fatalf("weekly boss after reset = %+v", at.WeeklyBoss)
	}
	if at.Alliance.Label != "二祸起蛛巢" || at.Alliance.Stage != "第 2 周" || at.Alliance.NextLabel != "三祸起蛛巢" {
		t.Fatalf("alliance after reset = %+v", at.Alliance)
	}
	if at.NextWeeklyReset != "2027-01-03 03:00:00" {
		t.Fatalf("next weekly after reset = %q", at.NextWeeklyReset)
	}
	if len(at.Alliance.Future) != 2 || at.Alliance.Future[0].Label != "三祸起蛛巢" || at.Alliance.Future[1].Label != "四祸起蛛巢" {
		t.Fatalf("alliance future after reset = %+v", at.Alliance.Future)
	}
}

func TestGameScheduleDailyCycleAcrossDecemberAndNewYear(t *testing.T) {
	cases := []struct{ date, dungeon string }{
		{"2026-12-01", "高地工厂"},
		{"2026-12-05", "山脚据点"},
		{"2026-12-06", "秋日秘径"},
		{"2026-12-13", "山脚据点"},
		{"2026-12-20", "海岛暗礁"},
		{"2026-12-22", "秋日秘径"},
		{"2026-12-23", "黄沙戈壁"},
		{"2026-12-31", "黄沙戈壁"},
		{"2027-01-01", "黑泥沼"},
		{"2027-01-02", "高地工厂"},
	}
	for _, tc := range cases {
		day, _ := time.ParseInLocation(gameDayLayout, tc.date, beijingZone)
		s := buildGameSchedule(day.Add(12 * time.Hour))
		if s.Daily.Dungeon != tc.dungeon {
			t.Errorf("%s dungeon = %q, want %q", tc.date, s.Daily.Dungeon, tc.dungeon)
		}
	}
	// 2026-12-20 belongs to the alliance week that began 2026-12-13.
	s := buildGameSchedule(scheduleTime(2026, 12, 20, 12, 0, 0))
	if s.Alliance.Label != "一祸起蛛巢" || s.Alliance.WeekStart != "2026-12-20 03:00:00" {
		t.Fatalf("2026-12-20 alliance = %+v", s.Alliance)
	}
	first := buildGameSchedule(scheduleTime(2026, 12, 1, 12, 0, 0))
	if first.Alliance.Label != "二遗迹岛屿" {
		t.Fatalf("2026-12-01 alliance = %+v", first.Alliance)
	}
}

func TestOverviewSproutsAndSchedule(t *testing.T) {
	app, _ := newTestApp(t)
	now := scheduleTime(2026, 12, 23, 2, 10, 0)
	ctx := context.Background()

	// 2026-12-09 -> 2026-12-22 is 13 days in the 03:00 game-day calendar
	// (now=12-23 02:10 is still 12-22): near / 1 day left.
	if err := app.upsertDaysTrackerEntry(ctx, "筑梦2", "2026-12-09", "萌芽主号"); err != nil {
		t.Fatalf("upsert sprout: %v", err)
	}
	// A tracker entry whose account was deleted must still be visible.
	if err := app.upsertDaysTrackerEntry(ctx, "已删除的萌芽号", "2026-12-20", "历史记录"); err != nil {
		t.Fatalf("upsert orphan sprout: %v", err)
	}
	if err := app.upsertDaysTrackerEntry(ctx, "未来号", "2026-12-25", ""); err != nil {
		t.Fatalf("upsert upcoming sprout: %v", err)
	}
	if err := app.upsertDaysTrackerEntry(ctx, "达成号", "2026-12-01", ""); err != nil {
		t.Fatalf("upsert achieved sprout: %v", err)
	}

	data, err := app.buildOverview(ctx, now, 7)
	if err != nil {
		t.Fatalf("buildOverview: %v", err)
	}
	if data.Summary.SproutCount != 4 || len(data.Sprouts) != 4 {
		t.Fatalf("sprout summary = %d, items = %d", data.Summary.SproutCount, len(data.Sprouts))
	}
	// Most urgent first: near -> active -> upcoming -> achieved.
	wantOrder := []string{"筑梦2", "已删除的萌芽号", "未来号", "达成号"}
	wantStatus := []string{"near", "active", "upcoming", "achieved"}
	for i, item := range data.Sprouts {
		if item.AccountName != wantOrder[i] || item.Sprout.Status != wantStatus[i] {
			t.Fatalf("sprouts[%d] = %+v, want %s / %s", i, item, wantOrder[i], wantStatus[i])
		}
	}
	two := data.Sprouts[0].Sprout
	if two.StartDate != "2026-12-09" || two.Day != 13 || two.Remaining != 1 || two.Progress != 93 || two.Notes != "萌芽主号" {
		t.Fatalf("筑梦2 sprout = %+v", two)
	}
	orphan := data.Sprouts[1].Sprout
	if orphan.Day != 2 || orphan.Remaining != 12 || orphan.Notes != "历史记录" {
		t.Fatalf("orphan sprout = %+v", orphan)
	}

	// The overview HTTP endpoint carries only the compact main-panel data:
	// sprouts + schedule, never the full role list.
	h := app.routes()
	rec := doJSON(t, h, "GET", "/api/overview?days=7", "")
	if rec.Code != 200 {
		t.Fatalf("overview endpoint status = %d: %s", rec.Code, rec.Body.String())
	}
	obj := decodeJSONMap(t, rec)
	if _, exists := obj["roster"]; exists {
		t.Fatalf("overview payload must not include the full roster: %v", obj["roster"])
	}
	if len(mustArray(t, obj["sprouts"], "sprouts")) != 4 {
		t.Fatalf("sprouts payload = %v", obj["sprouts"])
	}
	schedObj := mustObject(t, obj["schedule"], "schedule")
	if mustStr(t, mustObject(t, schedObj["daily"], "schedule.daily"), "dungeon") == "" {
		t.Fatalf("schedule.daily = %v", schedObj["daily"])
	}
	if len(mustArray(t, schedObj["upcoming"], "schedule.upcoming")) != 7 {
		t.Fatalf("schedule.upcoming = %v", schedObj["upcoming"])
	}
}

func TestDescribeSproutGameDayStates(t *testing.T) {
	// 02:00 on 12-23 is still the 12-22 game day.
	now := scheduleTime(2026, 12, 23, 2, 0, 0)
	cases := []struct {
		start, status            string
		day, remaining, progress int
	}{
		{"2026-12-23", "upcoming", -1, 14, 0},
		{"2026-12-22", "active", 0, 14, 0},
		{"2026-12-12", "active", 10, 4, 71},
		{"2026-12-11", "near", 11, 3, 79},
		{"2026-12-09", "near", 13, 1, 93},
		{"2026-12-08", "achieved", 14, 0, 100},
		{"bad-date", "invalid", 0, 0, 0},
	}
	for _, tc := range cases {
		got := describeSprout(tc.start, "", now)
		if got.Status != tc.status || got.Day != tc.day || got.Remaining != tc.remaining || got.Progress != tc.progress {
			t.Errorf("describeSprout(%q) = %+v, want status=%s day=%d remaining=%d progress=%d", tc.start, got, tc.status, tc.day, tc.remaining, tc.progress)
		}
	}
	at := describeSprout("2026-12-22", "", scheduleTime(2026, 12, 23, 3, 0, 0))
	if at.Day != 1 || at.Status != "active" {
		t.Fatalf("after 03:00 = %+v", at)
	}
}

func TestNaturalLessNumericNames(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"筑梦2", "筑梦10", true},
		{"筑梦10", "筑梦2", false},
		{"筑梦1", "筑梦01", false},
		{"Alpha2", "alpha10", true},
		{"A", "B", true},
	}
	for _, tc := range cases {
		if got := naturalLess(tc.a, tc.b); got != tc.want {
			t.Errorf("naturalLess(%q,%q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}
