package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func weeklyComboAtOf(t *testing.T, acc map[string]any) string {
	t.Helper()
	v, ok := acc["weekly_combo_done_at"]
	if !ok {
		t.Fatalf("weekly_combo_done_at missing from account payload: %v", acc)
	}
	if v == nil {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		t.Fatalf("weekly_combo_done_at: want string or null, got %T (%v)", v, v)
	}
	return s
}

func doubleStartedAtOf(t *testing.T, acc map[string]any) string {
	t.Helper()
	v, ok := acc["hero_double_started_at"]
	if !ok {
		t.Fatalf("hero_double_started_at missing from account payload: %v", acc)
	}
	if v == nil {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		t.Fatalf("hero_double_started_at: want string or null, got %T (%v)", v, v)
	}
	return s
}

func comboRoundsOf(t *testing.T, acc map[string]any) int {
	t.Helper()
	v, ok := acc["weekly_combo_rounds"]
	if !ok {
		t.Fatalf("weekly_combo_rounds missing from account payload: %v", acc)
	}
	switch n := v.(type) {
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			t.Fatalf("weekly_combo_rounds: bad number %v", n)
		}
		return int(i)
	case float64:
		return int(n)
	case int64:
		return int(n)
	case int:
		return n
	}
	t.Fatalf("weekly_combo_rounds: want number, got %T (%v)", v, v)
	return 0
}

func bjTime(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.ParseInLocation(timeLayout, s, beijingZone)
	if err != nil {
		t.Fatalf("bad Beijing time %q: %v", s, err)
	}
	return v
}

func TestWeeklyComboScheduleHelpers(t *testing.T) {
	// Monday 2026-12-21 is the real date used in the planner's Sunday rules.
	// Finishing Monday–Thursday: the next *full* 3+3+6 can only be done on
	// Sunday 03:00 (weekly reset), not the naive +3-day Thursday.
	cases := []struct {
		name string
		done string
		want string
	}{
		{"monday", "2026-12-21 19:58:11", "2026-12-27 03:00:00"},
		{"tuesday", "2026-12-22 10:00:00", "2026-12-27 03:00:00"},
		{"wednesday", "2026-12-23 23:00:00", "2026-12-27 03:00:00"},
		{"thursday", "2026-12-24 20:00:00", "2026-12-27 03:00:00"},
		{"thursday before reset", "2026-12-24 02:00:00", "2026-12-27 03:00:00"},
		{"friday", "2026-12-25 20:00:00", "2026-12-28 03:00:00"},
		{"saturday", "2026-12-26 20:00:00", "2026-12-29 03:00:00"},
		{"sunday after reset", "2026-12-27 10:00:00", "2027-01-03 03:00:00"},
		{"sunday before reset", "2026-12-27 01:00:00", "2026-12-30 03:00:00"},
		{"sunday exactly at reset", "2026-12-27 03:00:00", "2027-01-03 03:00:00"},
	}
	for _, tc := range cases {
		got := weeklyComboNextFullAt(bjTime(t, tc.done)).Format(timeLayout)
		if got != tc.want {
			t.Errorf("%s: nextFull(%s) = %s, want %s", tc.name, tc.done, got, tc.want)
		}
	}

	// The seven-day window ends at 03:00 on the same weekday next week.
	windowCases := []struct {
		started string
		want    string
	}{
		{"2026-12-21 19:58:11", "2026-12-28 03:00:00"}, // Monday -> next Monday 03:00
		{"2026-12-24 20:00:00", "2026-12-31 03:00:00"},
		{"2026-12-27 10:00:00", "2027-01-03 03:00:00"}, // Sunday return -> next Sunday 03:00
		{"2026-12-27 01:00:00", "2027-01-03 03:00:00"},
	}
	for _, tc := range windowCases {
		got, ok := weeklyComboWindowEnd(tc.started)
		if !ok || got.Format(timeLayout) != tc.want {
			t.Errorf("windowEnd(%s) = %v (%v), want %s", tc.started, got, ok, tc.want)
		}
	}

	// Monday completion: Sunday 03:00 is strictly before the Monday 03:00
	// expiry, so Sunday is the last usable double day ("第二天就没了").
	done := bjTime(t, "2026-12-21 19:58:11")
	next := weeklyComboNextFullAt(done)
	end, _ := weeklyComboWindowEnd("2026-12-21 19:58:11")
	if !next.Before(end) {
		t.Fatalf("Monday case: Sunday %v should be before window end %v", next, end)
	}
	if got := end.Sub(next); got != 24*time.Hour {
		t.Fatalf("Monday case: window end - next = %v, want 24h", got)
	}
	// Sunday 10:00 return: next Sunday 03:00 equals expiry -> only one 3+3+6.
	sunDone := bjTime(t, "2026-12-27 10:00:00")
	sunEnd, _ := weeklyComboWindowEnd("2026-12-27 10:00:00")
	if weeklyComboNextFullAt(sunDone).Before(sunEnd) {
		t.Fatalf("Sunday return should not fit a second full 3+3+6 before expiry")
	}
}

func TestWeeklyComboManualEndpoint(t *testing.T) {
	app, _ := newTestApp(t)
	h := app.routes()
	ctx := context.Background()
	for _, name := range []string{"积分甲", "积分乙", "积分丙"} {
		if _, _, err := app.applyRecord(ctx, name, 100, name+" -  - 学神附体 - 明日之后"); err != nil {
			t.Fatalf("seed %s: %v", name, err)
		}
	}
	for _, name := range []string{"积分甲", "积分乙", "积分丙"} {
		acc := manualAccount(t, h, name)
		if weeklyComboAtOf(t, acc) != "" || doubleStartedAtOf(t, acc) != "" || comboRoundsOf(t, acc) != 0 {
			t.Fatalf("%s should start empty: %v", name, acc)
		}
	}

	rec := doJSON(t, h, "POST", "/api/weekly-combo", `{"action":"record","accounts":["积分甲","积分乙"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("record = %d: %s", rec.Code, rec.Body.String())
	}
	body := decodeJSONMap(t, rec)
	if ok, _ := body["success"].(bool); !ok {
		t.Fatalf("success = %v", body["success"])
	}
	recorded := mustStr(t, body, "recorded_at")
	if recorded == "" {
		t.Fatal("recorded_at is empty")
	}
	if mustNum(t, body, "wait_days") != 3 || mustNum(t, body, "window_days") != 7 || mustNum(t, body, "reminder_hour_cst") != 3 {
		t.Fatalf("unexpected cadence fields: %v", body)
	}
	results := mustArray(t, body["accounts"], "accounts")
	if len(results) != 2 {
		t.Fatalf("accounts result len = %d, want 2", len(results))
	}
	for _, name := range []string{"积分甲", "积分乙"} {
		acc := manualAccount(t, h, name)
		if got := weeklyComboAtOf(t, acc); got != recorded {
			t.Fatalf("%s weekly_combo_done_at = %q, want %q", name, got, recorded)
		}
		if got := doubleStartedAtOf(t, acc); got != recorded {
			t.Fatalf("%s hero_double_started_at = %q, want %q", name, got, recorded)
		}
		if got := comboRoundsOf(t, acc); got != 1 {
			t.Fatalf("%s rounds = %d, want 1", name, got)
		}
	}
	if got := weeklyComboAtOf(t, manualAccount(t, h, "积分丙")); got != "" {
		t.Fatalf("untouched account got %q", got)
	}

	// Re-recording inside the active window advances to round two and keeps
	// the original window start.
	firstStart := doubleStartedAtOf(t, manualAccount(t, h, "积分甲"))
	rec = doJSON(t, h, "POST", "/api/weekly-combo", `{"action":"record","account_name":"积分甲"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("second record = %d: %s", rec.Code, rec.Body.String())
	}
	acc := manualAccount(t, h, "积分甲")
	if got := comboRoundsOf(t, acc); got != 2 {
		t.Fatalf("rounds after second record = %d, want 2", got)
	}
	if got := doubleStartedAtOf(t, acc); got != firstStart {
		t.Fatalf("second record changed window start: %q -> %q", firstStart, got)
	}
	secondDone := weeklyComboAtOf(t, acc)
	// A third record in the same window is a no-op (max two rounds).
	rec = doJSON(t, h, "POST", "/api/weekly-combo", `{"action":"record","account_name":"积分甲"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("third record = %d: %s", rec.Code, rec.Body.String())
	}
	acc = manualAccount(t, h, "积分甲")
	if got := comboRoundsOf(t, acc); got != 2 || weeklyComboAtOf(t, acc) != secondDone {
		t.Fatalf("third record changed a completed window: rounds=%d done=%q", got, weeklyComboAtOf(t, acc))
	}
	// 积分乙 from the first batch is unaffected by the single-account records.
	if got := weeklyComboAtOf(t, manualAccount(t, h, "积分乙")); got != recorded {
		t.Fatalf("single record changed batch sibling: %q", got)
	}

	// An expired window restarts as round one when recorded manually.
	if _, err := app.db.ExecContext(ctx, "UPDATE accounts SET hero_double_started_at = '2020-01-01 00:00:00', weekly_combo_done_at = '2020-01-01 00:00:00', weekly_combo_rounds = 1 WHERE account_name = '积分甲'"); err != nil {
		t.Fatal(err)
	}
	rec = doJSON(t, h, "POST", "/api/weekly-combo", `{"action":"record","account_name":"积分甲"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expired record = %d: %s", rec.Code, rec.Body.String())
	}
	acc = manualAccount(t, h, "积分甲")
	if comboRoundsOf(t, acc) != 1 || weeklyComboAtOf(t, acc) == "2020-01-01 00:00:00" || doubleStartedAtOf(t, acc) == "2020-01-01 00:00:00" {
		t.Fatalf("expired window did not restart: %v", acc)
	}

	// Clear resets all three planner fields and persists in the DB.
	rec = doJSON(t, h, "POST", "/api/weekly-combo", `{"action":"clear","accounts":["积分甲","积分乙"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("clear = %d: %s", rec.Code, rec.Body.String())
	}
	for _, name := range []string{"积分甲", "积分乙"} {
		acc := manualAccount(t, h, name)
		if weeklyComboAtOf(t, acc) != "" || doubleStartedAtOf(t, acc) != "" || comboRoundsOf(t, acc) != 0 {
			t.Fatalf("%s not cleared: done=%q double=%q rounds=%d", name, weeklyComboAtOf(t, acc), doubleStartedAtOf(t, acc), comboRoundsOf(t, acc))
		}
	}
	var rounds int
	if err := app.db.QueryRowContext(ctx, "SELECT weekly_combo_rounds FROM accounts WHERE account_name = '积分甲'").Scan(&rounds); err != nil {
		t.Fatal(err)
	}
	if rounds != 0 {
		t.Fatalf("DB rounds after clear = %d, want 0", rounds)
	}
	if got := weeklyComboAtOf(t, manualAccount(t, h, "积分丙")); got != "" {
		t.Fatalf("积分丙 unexpectedly changed: %q", got)
	}
}

func TestWeeklyComboValidation(t *testing.T) {
	app, _ := newTestApp(t)
	h := app.routes()
	if _, _, err := app.applyRecord(context.Background(), "校验积分角色", 10, "校验积分角色 -  - 学神附体 - 明日之后"); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		body string
		want int
	}{
		{"empty", ``, http.StatusBadRequest},
		{"bad json", `{`, http.StatusBadRequest},
		{"missing action", `{"accounts":["校验积分角色"]}`, http.StatusBadRequest},
		{"bad action", `{"action":"start","accounts":["校验积分角色"]}`, http.StatusBadRequest},
		{"missing account", `{"action":"record"}`, http.StatusBadRequest},
		{"empty accounts", `{"action":"record","accounts":[]}`, http.StatusBadRequest},
		{"empty names", `{"action":"record","accounts":[" ",""]}`, http.StatusBadRequest},
		{"accounts not array", `{"action":"record","accounts":"校验积分角色"}`, http.StatusBadRequest},
		{"empty account_name", `{"action":"record","account_name":"  "}`, http.StatusBadRequest},
		{"unknown account", `{"action":"record","accounts":["校验积分角色","不存在"]}`, http.StatusNotFound},
	}
	for _, tc := range cases {
		rec := doJSON(t, h, "POST", "/api/weekly-combo", tc.body)
		if rec.Code != tc.want {
			t.Errorf("%s: status = %d, want %d (%s)", tc.name, rec.Code, tc.want, rec.Body.String())
		}
	}
	// The whole batch is atomic: a failed batch with one unknown account must
	// not record the valid account either.
	if got := weeklyComboAtOf(t, manualAccount(t, h, "校验积分角色")); got != "" {
		t.Fatalf("failed batch changed state: %q", got)
	}
	req := doJSON(t, h, "GET", "/api/weekly-combo", "")
	if req.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /api/weekly-combo = %d, want 405 (body=%s)", req.Code, strings.TrimSpace(req.Body.String()))
	}
}

func TestWeeklyComboProtectedFromGenericUpdates(t *testing.T) {
	app, _ := newTestApp(t)
	h := app.routes()
	ctx := context.Background()
	if _, _, err := app.applyRecord(ctx, "积分保护", 100, "积分保护 -  - 学神附体 - 明日之后"); err != nil {
		t.Fatal(err)
	}
	doJSON(t, h, "POST", "/api/weekly-combo", `{"action":"record","accounts":["积分保护"]}`)
	orig := manualAccount(t, h, "积分保护")
	origDone, origDouble, origRounds := weeklyComboAtOf(t, orig), doubleStartedAtOf(t, orig), comboRoundsOf(t, orig)
	if origDone == "" || origDouble == "" || origRounds != 1 {
		t.Fatalf("setup: bad planner state %v", orig)
	}
	doJSON(t, h, "POST", "/api/accounts", `{"account_name":"积分保护","notes":"保留账号","hero_double_started_at":"2000-01-01 00:00:00","weekly_combo_done_at":"2000-01-01 00:00:00","weekly_combo_rounds":2}`)
	acc := manualAccount(t, h, "积分保护")
	if weeklyComboAtOf(t, acc) != origDone || doubleStartedAtOf(t, acc) != origDouble || comboRoundsOf(t, acc) != origRounds {
		t.Fatalf("POST /api/accounts changed planner fields: got done=%q double=%q rounds=%d", weeklyComboAtOf(t, acc), doubleStartedAtOf(t, acc), comboRoundsOf(t, acc))
	}
	if mustStr(t, acc, "notes") != "保留账号" {
		t.Fatalf("notes not saved: %v", acc["notes"])
	}
	rec := doJSON(t, h, "POST", "/api/accounts/bulk-update", `{"account_names":["积分保护"],"updates":{"hero_double_started_at":null,"weekly_combo_done_at":null,"weekly_combo_rounds":0,"notes":"批量"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("bulk-update = %d: %s", rec.Code, rec.Body.String())
	}
	acc = manualAccount(t, h, "积分保护")
	if weeklyComboAtOf(t, acc) != origDone || doubleStartedAtOf(t, acc) != origDouble || comboRoundsOf(t, acc) != origRounds {
		t.Fatalf("bulk-update changed planner fields: got done=%q double=%q rounds=%d", weeklyComboAtOf(t, acc), doubleStartedAtOf(t, acc), comboRoundsOf(t, acc))
	}
	doJSON(t, h, "POST", "/api/accounts", `{"account_name":"积分新保护","hero_double_started_at":"2020-01-01 00:00:00","weekly_combo_done_at":"2020-01-01 00:00:00","weekly_combo_rounds":1}`)
	if got := manualAccount(t, h, "积分新保护"); weeklyComboAtOf(t, got) != "" || doubleStartedAtOf(t, got) != "" || comboRoundsOf(t, got) != 0 {
		t.Fatalf("new account got planner fields via generic API: %v", got)
	}
	// After clear, generic updates cannot turn the planner back on either.
	doJSON(t, h, "POST", "/api/weekly-combo", `{"action":"clear","accounts":["积分保护"]}`)
	doJSON(t, h, "POST", "/api/accounts", `{"account_name":"积分保护","hero_double_started_at":"2020-01-01 00:00:00","weekly_combo_done_at":"2020-01-01 00:00:00","weekly_combo_rounds":1}`)
	if got := manualAccount(t, h, "积分保护"); weeklyComboAtOf(t, got) != "" || doubleStartedAtOf(t, got) != "" || comboRoundsOf(t, got) != 0 {
		t.Fatalf("generic update re-enabled planner fields: %v", got)
	}
}

func TestWeeklyComboBackfillFromManualRecord(t *testing.T) {
	app, _ := newTestApp(t)
	ctx := context.Background()
	if _, _, err := app.applyRecord(ctx, "旧记录", 100, "旧记录 -  - 学神附体 - 明日之后"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.db.ExecContext(ctx, `UPDATE accounts SET weekly_combo_done_at = '2026-12-21 19:58:11', hero_double_started_at = NULL, weekly_combo_rounds = 0 WHERE account_name = '旧记录'`); err != nil {
		t.Fatal(err)
	}
	if err := app.backfillWeeklyCombo(ctx); err != nil {
		t.Fatalf("backfill: %v", err)
	}
	var started, done sql.NullString
	var rounds int
	if err := app.db.QueryRowContext(ctx, "SELECT hero_double_started_at, weekly_combo_done_at, weekly_combo_rounds FROM accounts WHERE account_name = '旧记录'").Scan(&started, &done, &rounds); err != nil {
		t.Fatal(err)
	}
	if !started.Valid || started.String != "2026-12-21 19:58:11" || done.String != "2026-12-21 19:58:11" || rounds != 1 {
		t.Fatalf("backfill result started=%v done=%v rounds=%d", started, done, rounds)
	}
	// Idempotent, and must never overwrite a real window start / round two.
	second := "2026-12-27 03:10:00"
	if _, err := app.db.ExecContext(ctx, `UPDATE accounts SET hero_double_started_at = '2026-12-21 19:58:11', weekly_combo_done_at = ?, weekly_combo_rounds = 2 WHERE account_name = '旧记录'`, second); err != nil {
		t.Fatal(err)
	}
	if err := app.backfillWeeklyCombo(ctx); err != nil {
		t.Fatal(err)
	}
	if err := app.db.QueryRowContext(ctx, "SELECT weekly_combo_done_at, weekly_combo_rounds FROM accounts WHERE account_name = '旧记录'").Scan(&done, &rounds); err != nil {
		t.Fatal(err)
	}
	if done.String != second || rounds != 2 {
		t.Fatalf("second backfill overwrote record: done=%q rounds=%d", done.String, rounds)
	}
}

// markHeroReady ages hero_return_started_at so the account is READY (>=15 days).
func markHeroReady(t *testing.T, app *App, name string, age time.Duration) string {
	t.Helper()
	start := nowBeijing().Add(-age).Format(timeLayout)
	if _, err := app.db.Exec(`UPDATE accounts SET hero_return_started_at = ? WHERE account_name = ?`, start, name); err != nil {
		t.Fatalf("age hero timer: %v", err)
	}
	return start
}

func autoAccountsFrom(t *testing.T, rec *httptest.ResponseRecorder) []map[string]any {
	t.Helper()
	body := decodeJSONMap(t, rec)
	return mustObjectSlice(t, body["auto_recorded"], "auto_recorded")
}

func mustObjectSlice(t *testing.T, v any, label string) []map[string]any {
	t.Helper()
	arr, ok := v.([]any)
	if !ok {
		t.Fatalf("%s: want array, got %T (%v)", label, v, v)
	}
	out := make([]map[string]any, 0, len(arr))
	for i, item := range arr {
		m, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("%s[%d]: want object, got %T (%v)", label, i, item, v)
		}
		out = append(out, m)
	}
	return out
}

func TestAutoWeeklyComboOnWeeklyTaskCompletion(t *testing.T) {
	app, _ := newTestApp(t)
	h := app.routes()
	ctx := context.Background()
	const name = "自动积分号"
	if _, _, err := app.applyRecord(ctx, name, 100, name+" -  - 学神附体 - 明日之后"); err != nil {
		t.Fatal(err)
	}
	start := markHeroReady(t, app, name, 16*24*time.Hour)

	rec := doJSON(t, h, "POST", "/api/tasks/complete", `{"account_names":["自动积分号"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("tasks/complete = %d: %s", rec.Code, rec.Body.String())
	}
	auto := autoAccountsFrom(t, rec)
	if len(auto) != 1 {
		t.Fatalf("auto_recorded len = %d, want 1 (%v)", len(auto), auto)
	}
	if got := mustStr(t, auto[0], "account_name"); got != name {
		t.Fatalf("auto account = %q", got)
	}
	if got := mustNum(t, auto[0], "weekly_combo_rounds"); got != 1 {
		t.Fatalf("auto round = %v, want 1", got)
	}
	if startedNew, _ := auto[0]["started_new_window"].(bool); !startedNew {
		t.Fatalf("first auto record should start a new window: %v", auto[0])
	}
	autoDouble := mustStr(t, auto[0], "hero_double_started_at")
	autoDone := mustStr(t, auto[0], "weekly_combo_done_at")
	if autoDouble == "" || autoDouble != autoDone {
		t.Fatalf("first auto timestamps = %q / %q", autoDouble, autoDone)
	}
	acc := manualAccount(t, h, name)
	if got := weeklyComboAtOf(t, acc); got != autoDone {
		t.Fatalf("account weekly_combo_done_at = %q, want %q", got, autoDone)
	}
	if got := doubleStartedAtOf(t, acc); got != autoDouble {
		t.Fatalf("account hero_double_started_at = %q, want %q", got, autoDouble)
	}
	if got := comboRoundsOf(t, acc); got != 1 {
		t.Fatalf("account rounds = %d, want 1", got)
	}
	if got := mustStr(t, acc, "hero_return_started_at"); got != start {
		t.Fatalf("auto enrollment changed hero_return_started_at: %q -> %q", start, got)
	}
	if !mustBool(t, acc, "weekly_fishing_done") || !mustBool(t, acc, "weekly_boss_done") ||
		!mustBool(t, acc, "weekly_alliance_done") || !mustBool(t, acc, "weekly_points_done") {
		t.Fatalf("tasks not fully completed: %v", acc)
	}

	// A repeated completion call (same week's flags already 1) must not advance
	// the planner to round two or restart the clock.
	rec = doJSON(t, h, "POST", "/api/tasks/complete", `{"account_names":["自动积分号"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("repeat tasks/complete = %d: %s", rec.Code, rec.Body.String())
	}
	if auto := autoAccountsFrom(t, rec); len(auto) != 0 {
		t.Fatalf("repeat completion auto-recorded again: %v", auto)
	}
	acc = manualAccount(t, h, name)
	if comboRoundsOf(t, acc) != 1 || weeklyComboAtOf(t, acc) != autoDone {
		t.Fatalf("repeat completion changed planner: rounds=%d done=%q", comboRoundsOf(t, acc), weeklyComboAtOf(t, acc))
	}

	// Simulate next week's reset: tasks incomplete again, the same double
	// window is still active and round one was two days ago.
	resetAllTaskFlags(t, app)
	if _, err := app.db.ExecContext(ctx, `UPDATE accounts SET hero_double_started_at = ?, weekly_combo_done_at = ?, weekly_combo_rounds = 1 WHERE account_name = ?`,
		nowBeijing().Add(-48*time.Hour).Format(timeLayout), nowBeijing().Add(-48*time.Hour).Format(timeLayout), name); err != nil {
		t.Fatal(err)
	}
	beforeDouble := doubleStartedAtOf(t, manualAccount(t, h, name))
	rec = doJSON(t, h, "POST", "/api/tasks/complete", `{"account_names":["自动积分号"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("round2 tasks/complete = %d: %s", rec.Code, rec.Body.String())
	}
	auto = autoAccountsFrom(t, rec)
	if len(auto) != 1 || mustNum(t, auto[0], "weekly_combo_rounds") != 2 {
		t.Fatalf("round2 auto_recorded = %v, want one round-2 record", auto)
	}
	if startedNew, _ := auto[0]["started_new_window"].(bool); startedNew {
		t.Fatalf("round2 must not start a new window: %v", auto[0])
	}
	acc = manualAccount(t, h, name)
	if got := doubleStartedAtOf(t, acc); got != beforeDouble {
		t.Fatalf("round2 changed window start: %q -> %q", beforeDouble, got)
	}
	round2Done := weeklyComboAtOf(t, acc)
	if round2Done == "" || round2Done == beforeDouble {
		t.Fatalf("round2 did not update done time: %q", round2Done)
	}
	if comboRoundsOf(t, acc) != 2 {
		t.Fatalf("round2 rounds = %d, want 2", comboRoundsOf(t, acc))
	}

	// Third completion in the same window (after another reset) is a no-op.
	resetAllTaskFlags(t, app)
	rec = doJSON(t, h, "POST", "/api/tasks/complete", `{"account_names":["自动积分号"]}`)
	if auto := autoAccountsFrom(t, rec); len(auto) != 0 {
		t.Fatalf("third round auto-recorded: %v", auto)
	}
	acc = manualAccount(t, h, name)
	if comboRoundsOf(t, acc) != 2 || weeklyComboAtOf(t, acc) != round2Done {
		t.Fatalf("third completion changed completed plan: %v", acc)
	}
}

func TestAutoWeeklyComboGuardsAndBulk(t *testing.T) {
	app, _ := newTestApp(t)
	h := app.routes()
	ctx := context.Background()
	seed := func(name string) {
		t.Helper()
		if _, _, err := app.applyRecord(ctx, name, 100, name+" -  - 学神附体 - 明日之后"); err != nil {
			t.Fatalf("seed %s: %v", name, err)
		}
	}
	for _, name := range []string{"计数号", "过期号", "待首组号", "已停追踪二轮号", "分段号", "批量甲", "批量乙", "批量丙", "批量丁", "封禁号"} {
		seed(name)
	}
	// Seed this week's reset log first so later task-flag setups are not
	// wiped by the handler's boundary check.
	if _, err := app.checkAndAutoReset(ctx); err != nil {
		t.Fatal(err)
	}
	markHeroReady(t, app, "计数号", 5*24*time.Hour) // < 15 days: must not enroll
	markHeroReady(t, app, "过期号", 20*24*time.Hour)
	if _, err := app.db.ExecContext(ctx, `UPDATE accounts SET hero_double_started_at = ?, weekly_combo_done_at = ?, weekly_combo_rounds = 1 WHERE account_name = '过期号'`,
		nowBeijing().Add(-8*24*time.Hour).Format(timeLayout), nowBeijing().Add(-8*24*time.Hour).Format(timeLayout)); err != nil {
		t.Fatal(err)
	}
	// Returned & window started, but no first 3+3+6 yet (hero tracker already ended).
	pendingStart := nowBeijing().Add(-24 * time.Hour).Format(timeLayout)
	if _, err := app.db.ExecContext(ctx, `UPDATE accounts SET hero_double_started_at = ?, weekly_combo_rounds = 0 WHERE account_name = '待首组号'`, pendingStart); err != nil {
		t.Fatal(err)
	}
	// Tracking ended long ago, active window, round one done: second round is automatic.
	secondStart := nowBeijing().Add(-48 * time.Hour).Format(timeLayout)
	if _, err := app.db.ExecContext(ctx, `UPDATE accounts SET hero_double_started_at = ?, weekly_combo_done_at = ?, weekly_combo_rounds = 1 WHERE account_name = '已停追踪二轮号'`, secondStart, secondStart); err != nil {
		t.Fatal(err)
	}
	markHeroReady(t, app, "分段号", 16*24*time.Hour)
	markHeroReady(t, app, "批量甲", 16*24*time.Hour)
	markHeroReady(t, app, "批量丙", 5*24*time.Hour) // counting only
	markHeroReady(t, app, "批量丁", 16*24*time.Hour)
	if _, err := app.db.ExecContext(ctx, `UPDATE accounts SET weekly_fishing_done = 1, weekly_boss_done = 1, weekly_alliance_done = 1, weekly_points_done = 1 WHERE account_name = '批量丁'`); err != nil {
		t.Fatal(err)
	}
	markHeroReady(t, app, "封禁号", 16*24*time.Hour)
	if _, err := app.db.ExecContext(ctx, `UPDATE accounts SET banned_until = ? WHERE account_name = '封禁号'`, nowBeijing().Add(48*time.Hour).Format(timeLayout)); err != nil {
		t.Fatal(err)
	}

	// 1. Counting hero (<15 days): no enrollment.
	rec := doJSON(t, h, "POST", "/api/tasks/complete", `{"account_names":["计数号"]}`)
	if auto := autoAccountsFrom(t, rec); len(auto) != 0 {
		t.Fatalf("counting hero auto-enrolled: %v", auto)
	}
	if acc := manualAccount(t, h, "计数号"); weeklyComboAtOf(t, acc) != "" || comboRoundsOf(t, acc) != 0 || doubleStartedAtOf(t, acc) != "" {
		t.Fatalf("counting hero got planner state: %v", acc)
	}
	// 2. Expired window: no enrollment.
	rec = doJSON(t, h, "POST", "/api/tasks/complete", `{"account_names":["过期号"]}`)
	if auto := autoAccountsFrom(t, rec); len(auto) != 0 {
		t.Fatalf("expired window auto-enrolled: %v", auto)
	}
	if acc := manualAccount(t, h, "过期号"); comboRoundsOf(t, acc) != 1 {
		t.Fatalf("expired window changed rounds: %v", acc)
	}
	// 3. Active window without a record: first completion records round one,
	// keeping the original window start (not starting a new window).
	rec = doJSON(t, h, "POST", "/api/tasks/complete", `{"account_names":["待首组号"]}`)
	auto := autoAccountsFrom(t, rec)
	if len(auto) != 1 || mustNum(t, auto[0], "weekly_combo_rounds") != 1 {
		t.Fatalf("pending-window auto = %v", auto)
	}
	if startedNew, _ := auto[0]["started_new_window"].(bool); startedNew {
		t.Fatalf("pending-window first record must keep existing start: %v", auto[0])
	}
	if acc := manualAccount(t, h, "待首组号"); doubleStartedAtOf(t, acc) != pendingStart || comboRoundsOf(t, acc) != 1 {
		t.Fatalf("pending-window state = double %q rounds %d", doubleStartedAtOf(t, acc), comboRoundsOf(t, acc))
	}
	// 4. Tracking already ended but active window & round one: second round.
	rec = doJSON(t, h, "POST", "/api/tasks/complete", `{"account_names":["已停追踪二轮号"]}`)
	auto = autoAccountsFrom(t, rec)
	if len(auto) != 1 || mustNum(t, auto[0], "weekly_combo_rounds") != 2 {
		t.Fatalf("ended-tracking window auto = %v", auto)
	}
	if acc := manualAccount(t, h, "已停追踪二轮号"); doubleStartedAtOf(t, acc) != secondStart || comboRoundsOf(t, acc) != 2 {
		t.Fatalf("ended-tracking window state = double %q rounds %d", doubleStartedAtOf(t, acc), comboRoundsOf(t, acc))
	}
	// 5. Partial task completion must not enroll; finishing the rest does.
	rec = doJSON(t, h, "POST", "/api/tasks/complete", `{"account_names":["分段号"],"task_keys":["fishing"]}`)
	if auto := autoAccountsFrom(t, rec); len(auto) != 0 {
		t.Fatalf("partial tasks auto-enrolled: %v", auto)
	}
	if acc := manualAccount(t, h, "分段号"); weeklyComboAtOf(t, acc) != "" {
		t.Fatalf("partial tasks wrote combo: %v", acc)
	}
	rec = doJSON(t, h, "POST", "/api/tasks/complete", `{"account_names":["分段号"],"task_keys":["boss","alliance","points"]}`)
	if auto := autoAccountsFrom(t, rec); len(auto) != 1 || mustNum(t, auto[0], "weekly_combo_rounds") != 1 {
		t.Fatalf("completing remaining tasks auto = %v", auto)
	}
	// 6. Banned accounts are excluded.
	rec = doJSON(t, h, "POST", "/api/tasks/complete", `{"account_names":["封禁号"]}`)
	if auto := autoAccountsFrom(t, rec); len(auto) != 0 {
		t.Fatalf("banned hero auto-enrolled: %v", auto)
	}
	if acc := manualAccount(t, h, "封禁号"); weeklyComboAtOf(t, acc) != "" || comboRoundsOf(t, acc) != 0 {
		t.Fatalf("banned hero got planner state: %v", acc)
	}
	// 7. Bulk completion enrolls only hero-ready accounts whose tasks
	// transitioned from incomplete to complete; already-done hero accounts
	// and normal/counting accounts are untouched.
	rec = doJSON(t, h, "POST", "/api/tasks/complete", `{}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("bulk complete = %d: %s", rec.Code, rec.Body.String())
	}
	auto = autoAccountsFrom(t, rec)
	autoNames := make(map[string]bool, len(auto))
	for _, a := range auto {
		autoNames[mustStr(t, a, "account_name")] = true
	}
	// 批量甲 is newly enrolled; 批量丁 was already complete; 批量丙 counting; 批量乙 normal.
	// 计数号/过期号 etc. were already complete from earlier single calls; only
	// 批量甲 should appear from this bulk call.
	if len(auto) != 1 || !autoNames["批量甲"] {
		t.Fatalf("bulk auto_recorded = %v, want only 批量甲", auto)
	}
	for _, name := range []string{"批量乙", "批量丙", "批量丁"} {
		if acc := manualAccount(t, h, name); weeklyComboAtOf(t, acc) != "" || comboRoundsOf(t, acc) != 0 || doubleStartedAtOf(t, acc) != "" {
			t.Fatalf("%s unexpectedly enrolled by bulk: %v", name, acc)
		}
	}
	// Repeating the bulk call (all flags already complete) changes nothing.
	before := manualAccount(t, h, "批量甲")
	rec = doJSON(t, h, "POST", "/api/tasks/complete", `{}`)
	auto = autoAccountsFrom(t, rec)
	if len(auto) != 0 {
		t.Fatalf("repeat bulk auto_recorded = %v, want none", auto)
	}
	after := manualAccount(t, h, "批量甲")
	if comboRoundsOf(t, after) != 1 || weeklyComboAtOf(t, after) != weeklyComboAtOf(t, before) {
		t.Fatalf("repeat bulk changed 批量甲 state: %v", after)
	}
}

func TestHeroReturnStopReadyStartsDoubleWindowAndFreshStartClears(t *testing.T) {
	app, _ := newTestApp(t)
	h := app.routes()
	ctx := context.Background()
	const name = "回归窗口号"
	if _, _, err := app.applyRecord(ctx, name, 100, name+" -  - 学神附体 - 明日之后"); err != nil {
		t.Fatal(err)
	}

	// Starting and stopping while still counting is just a cancellation.
	if rec := doJSON(t, h, "POST", "/api/hero-return/manual", `{"account_name":"回归窗口号","action":"start"}`); rec.Code != http.StatusOK {
		t.Fatalf("start = %d: %s", rec.Code, rec.Body.String())
	}
	rec := doJSON(t, h, "POST", "/api/hero-return/manual", `{"account_name":"回归窗口号","action":"stop"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("stop counting = %d: %s", rec.Code, rec.Body.String())
	}
	if got, _ := decodeJSONMap(t, rec)["double_window_started"].(bool); got {
		t.Fatalf("stopping a counting tracker started a double window")
	}
	if acc := manualAccount(t, h, name); doubleStartedAtOf(t, acc) != "" || comboRoundsOf(t, acc) != 0 {
		t.Fatalf("counting stop set planner state: %v", acc)
	}

	// A READY tracker stopped without an existing window = just logged in:
	// hero_double_started_at starts now, but no 3+3+6 is recorded yet.
	doJSON(t, h, "POST", "/api/hero-return/manual", `{"account_name":"回归窗口号","action":"start"}`)
	markHeroReady(t, app, name, 16*24*time.Hour)
	rec = doJSON(t, h, "POST", "/api/hero-return/manual", `{"account_name":"回归窗口号","action":"stop"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("stop ready = %d: %s", rec.Code, rec.Body.String())
	}
	stopBody := decodeJSONMap(t, rec)
	if started, _ := stopBody["double_window_started"].(bool); !started {
		t.Fatalf("stopping READY tracker did not start double window: %v", stopBody)
	}
	doubleAt := mustStr(t, stopBody, "double_started_at")
	acc := manualAccount(t, h, name)
	if doubleStartedAtOf(t, acc) != doubleAt || doubleAt == "" {
		t.Fatalf("double start not persisted: %q vs %q", doubleStartedAtOf(t, acc), doubleAt)
	}
	if acc["hero_return_started_at"] != nil {
		t.Fatalf("hero tracker still active after stop: %v", acc["hero_return_started_at"])
	}
	if weeklyComboAtOf(t, acc) != "" || comboRoundsOf(t, acc) != 0 {
		t.Fatalf("stop-ready should not record 3+3+6 automatically: %v", acc)
	}

	// A second stop / an already existing window must never overwrite it.
	oldStart := "2026-12-21 10:00:00"
	if _, err := app.db.ExecContext(ctx, `UPDATE accounts SET hero_return_started_at = ?, hero_double_started_at = ?, weekly_combo_done_at = ?, weekly_combo_rounds = 1 WHERE account_name = ?`,
		nowBeijing().Add(-16*24*time.Hour).Format(timeLayout), oldStart, oldStart, name); err != nil {
		t.Fatal(err)
	}
	rec = doJSON(t, h, "POST", "/api/hero-return/manual", `{"account_name":"回归窗口号","action":"stop"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("stop with existing window = %d: %s", rec.Code, rec.Body.String())
	}
	if acc := manualAccount(t, h, name); doubleStartedAtOf(t, acc) != oldStart || comboRoundsOf(t, acc) != 1 {
		t.Fatalf("stop overwrote existing window: %v", acc)
	}

	// Starting a brand-new card-return cycle clears the previous planner
	// state; a repeated start on an already-active tracker preserves it.
	doJSON(t, h, "POST", "/api/weekly-combo", `{"action":"record","account_name":"回归窗口号"}`)
	rec = doJSON(t, h, "POST", "/api/hero-return/manual", `{"account_name":"回归窗口号","action":"start"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("fresh start = %d: %s", rec.Code, rec.Body.String())
	}
	freshStart := mustStr(t, decodeJSONMap(t, rec), "started_at")
	acc = manualAccount(t, h, name)
	if weeklyComboAtOf(t, acc) != "" || doubleStartedAtOf(t, acc) != "" || comboRoundsOf(t, acc) != 0 {
		t.Fatalf("fresh start did not clear planner: %v", acc)
	}
	if mustStr(t, acc, "hero_return_started_at") != freshStart {
		t.Fatalf("fresh start did not set hero timer: %v", acc["hero_return_started_at"])
	}
	doJSON(t, h, "POST", "/api/weekly-combo", `{"action":"record","account_name":"回归窗口号"}`)
	acc = manualAccount(t, h, name)
	keptDone, keptDouble, keptRounds := weeklyComboAtOf(t, acc), doubleStartedAtOf(t, acc), comboRoundsOf(t, acc)
	rec = doJSON(t, h, "POST", "/api/hero-return/manual", `{"account_name":"回归窗口号","action":"start"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("repeat start = %d: %s", rec.Code, rec.Body.String())
	}
	acc = manualAccount(t, h, name)
	if mustStr(t, acc, "hero_return_started_at") != freshStart {
		t.Fatalf("repeat start reset hero timer: %v", acc["hero_return_started_at"])
	}
	if weeklyComboAtOf(t, acc) != keptDone || doubleStartedAtOf(t, acc) != keptDouble || comboRoundsOf(t, acc) != keptRounds {
		t.Fatalf("repeat start cleared planner: done=%q double=%q rounds=%d", weeklyComboAtOf(t, acc), doubleStartedAtOf(t, acc), comboRoundsOf(t, acc))
	}
}
