package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// Shared test helpers
// ---------------------------------------------------------------------------

func parseBeijing(t *testing.T, s string) time.Time {
	t.Helper()
	parsed, err := time.ParseInLocation(timeLayout, s, beijingZone)
	if err != nil {
		t.Fatalf("parseBeijing(%q): %v", s, err)
	}
	return parsed
}

func doJSON(t *testing.T, h http.Handler, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decodeJSONMap(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(rec.Body.String()))
	dec.UseNumber()
	var out map[string]any
	if err := dec.Decode(&out); err != nil {
		t.Fatalf("decode response %q: %v", rec.Body.String(), err)
	}
	return out
}

func decodeJSONAny(t *testing.T, rec *httptest.ResponseRecorder) any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(rec.Body.String()))
	dec.UseNumber()
	var out any
	if err := dec.Decode(&out); err != nil {
		t.Fatalf("decode response %q: %v", rec.Body.String(), err)
	}
	return out
}

func mustObject(t *testing.T, v any, what string) map[string]any {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("%s: want JSON object, got %T (%v)", what, v, v)
	}
	return m
}

func mustArray(t *testing.T, v any, what string) []any {
	t.Helper()
	arr, ok := v.([]any)
	if !ok {
		t.Fatalf("%s: want JSON array, got %T (%v)", what, v, v)
	}
	return arr
}

func mustStr(t *testing.T, m map[string]any, key string) string {
	t.Helper()
	v, ok := m[key]
	if !ok {
		t.Fatalf("missing key %q in %v", key, m)
	}
	s, ok := v.(string)
	if !ok {
		t.Fatalf("%s: want string, got %T (%v)", key, v, v)
	}
	return s
}

func mustBool(t *testing.T, m map[string]any, key string) bool {
	t.Helper()
	v, ok := m[key]
	if !ok {
		t.Fatalf("missing key %q in %v", key, m)
	}
	b, ok := v.(bool)
	if !ok {
		t.Fatalf("%s: want bool, got %T (%v)", key, v, v)
	}
	return b
}

func mustInt(t *testing.T, m map[string]any, key string) int64 {
	t.Helper()
	v, ok := m[key]
	if !ok {
		t.Fatalf("missing key %q in %v", key, m)
	}
	n, ok := v.(json.Number)
	if !ok {
		t.Fatalf("%s: want number, got %T (%v)", key, v, v)
	}
	i, err := n.Int64()
	if err != nil {
		t.Fatalf("%s: want integer, got %v", key, n)
	}
	return i
}

func mustNum(t *testing.T, m map[string]any, key string) float64 {
	t.Helper()
	v, ok := m[key]
	if !ok {
		t.Fatalf("missing key %q in %v", key, m)
	}
	n, ok := v.(json.Number)
	if !ok {
		t.Fatalf("%s: want number, got %T (%v)", key, v, v)
	}
	f, err := n.Float64()
	if err != nil {
		t.Fatalf("%s: want number, got %v", key, n)
	}
	return f
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func assertKeys(t *testing.T, m map[string]any, want ...string) {
	t.Helper()
	sort.Strings(want)
	got := sortedKeys(m)
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("JSON keys = %v, want %v", got, want)
	}
}

func seedRecord(t *testing.T, app *App, name string, quantity int64, timestamp string) int64 {
	t.Helper()
	res, err := app.db.Exec(
		`INSERT INTO records (account_name, quantity, timestamp, change) VALUES (?, ?, ?, 0)`,
		name, quantity, timestamp)
	if err != nil {
		t.Fatalf("seed record for %s: %v", name, err)
	}
	id, _ := res.LastInsertId()
	return id
}

func seedAccount(t *testing.T, app *App, name, title string, lastGold any, bannedUntil any) {
	t.Helper()
	_, err := app.db.Exec(`
        INSERT INTO accounts (account_name, window_title, last_gold_at, banned_until, created_at, updated_at)
        VALUES (?, ?, ?, ?, '2026-01-01 00:00:00', '2026-01-01 00:00:00')`,
		name, title, lastGold, bannedUntil)
	if err != nil {
		t.Fatalf("seed account %s: %v", name, err)
	}
}

func accountLastGold(t *testing.T, app *App, name string) sql.NullString {
	t.Helper()
	var last sql.NullString
	if err := app.db.QueryRow(`SELECT last_gold_at FROM accounts WHERE account_name = ?`, name).Scan(&last); err != nil {
		t.Fatalf("query last_gold_at for %s: %v", name, err)
	}
	return last
}

func accountByName(t *testing.T, app *App, name string) Account {
	t.Helper()
	accounts, err := app.getAccountsData(context.Background())
	if err != nil {
		t.Fatalf("getAccountsData: %v", err)
	}
	for _, acc := range accounts {
		if acc.AccountName == name {
			return acc
		}
	}
	t.Fatalf("account %q not found in %+v", name, accounts)
	return Account{}
}

func heroNames(items []HeroReturnAccount) []string {
	names := make([]string, len(items))
	for i, item := range items {
		names[i] = item.AccountName
	}
	return names
}

type heroLogRow struct {
	id                       int64
	accountName              string
	recognizedAt, eligibleAt string
	quantity                 int64
	windowTitle, createdAt   string
}

func heroLogsFor(t *testing.T, app *App, name string) []heroLogRow {
	t.Helper()
	rows, err := app.db.Query(`
        SELECT id, account_name, recognized_at, eligible_at, quantity, COALESCE(window_title, ''), created_at
        FROM hero_return_log WHERE account_name = ? ORDER BY id ASC`, name)
	if err != nil {
		t.Fatalf("query hero_return_log for %s: %v", name, err)
	}
	defer rows.Close()
	var out []heroLogRow
	for rows.Next() {
		var r heroLogRow
		if err := rows.Scan(&r.id, &r.accountName, &r.recognizedAt, &r.eligibleAt, &r.quantity, &r.windowTitle, &r.createdAt); err != nil {
			t.Fatalf("scan hero_return_log: %v", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("hero_return_log rows: %v", err)
	}
	return out
}

// ---------------------------------------------------------------------------
// Time boundaries, sorting, statistics (pure, injected now)
// ---------------------------------------------------------------------------

func TestHeroReturnTimeBoundariesAndStats(t *testing.T) {
	app, _ := newTestApp(t)
	ctx := context.Background()
	now := parseBeijing(t, "2026-12-20 14:30:00")
	recordTS := "2026-12-19 10:00:00"
	title := func(name, server string) string { return name + " -  - " + server + " - 明日之后" }

	type trackedSeed struct {
		name   string
		offset time.Duration
		server string
		qty    int64 // <=0 means no record row at all
	}
	seeds := []trackedSeed{
		{"临界差1秒", -(14*24+23)*time.Hour - 59*time.Minute - 59*time.Second, "学神附体", 1234},
		{"临界15天", -15 * 24 * time.Hour, "学神附体", 2000},
		{"过16天", -16 * 24 * time.Hour, "白树高地", 3000},
		{"半程", -(7*24 + 12) * time.Hour, "白树高地", 4000},
		{"刚识别", 0, "学神附体", 5000},
		{"未来时间", 24 * time.Hour, "", 0},
	}
	for _, s := range seeds {
		seedTitle := s.name
		if s.server != "" {
			seedTitle = title(s.name, s.server)
		}
		seedAccount(t, app, s.name, seedTitle, now.Add(s.offset).Format(timeLayout), nil)
		if s.qty > 0 {
			seedRecord(t, app, s.name, s.qty, recordTS)
		}
	}
	// Untracked accounts (no last_gold_at) and a banned tracked account.
	seedAccount(t, app, "未追踪角色", title("未追踪角色", "学神附体"), nil, nil)
	seedAccount(t, app, "未追踪乙", "未追踪乙", nil, nil)
	seedAccount(t, app, "封禁角色", title("封禁角色", "学神附体"),
		now.Add(-100*24*time.Hour).Format(timeLayout), now.Add(24*time.Hour).Format(timeLayout))
	seedRecord(t, app, "封禁角色", 9999, recordTS)
	// A recognition log for the banned account must never surface in recent.
	if _, err := app.db.Exec(`
        INSERT INTO hero_return_log (account_name, recognized_at, eligible_at, quantity, window_title, created_at)
        VALUES ('封禁角色', ?, ?, 9999, ?, ?)`,
		now.Add(-20*24*time.Hour).Format(timeLayout),
		now.Add(-5*24*time.Hour).Format(timeLayout),
		title("封禁角色", "学神附体"),
		now.Add(-20*24*time.Hour).Format(timeLayout)); err != nil {
		t.Fatal(err)
	}

	data, err := app.getHeroReturnDataAt(ctx, now)
	if err != nil {
		t.Fatalf("getHeroReturnDataAt: %v", err)
	}

	if data.Days != 15 || data.Now != "2026-12-20 14:30:00" {
		t.Fatalf("days/now = %d/%q", data.Days, data.Now)
	}

	// eligible: 过16天 was eligible 2026-12-19 14:30; 临界15天 exactly now.
	if got, want := heroNames(data.Eligible), []string{"过16天", "临界15天"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("eligible order = %v, want %v", got, want)
	}
	over16 := data.Eligible[0]
	if over16.Server != "白树高地" || over16.WindowTitle != title("过16天", "白树高地") ||
		over16.GoldQuantity != 3000 || over16.LastGoldAt != "2026-12-04 14:30:00" ||
		over16.EligibleAt != "2026-12-19 14:30:00" || over16.RemainingSeconds != 0 ||
		over16.ElapsedDays != 16 || over16.OverdueDays != 1 || over16.Progress != 100 {
		t.Fatalf("过16天 item = %+v", over16)
	}
	exact15 := data.Eligible[1]
	if exact15.EligibleAt != "2026-12-20 14:30:00" || exact15.RemainingSeconds != 0 ||
		exact15.ElapsedDays != 15 || exact15.OverdueDays != 0 || exact15.Progress != 100 ||
		exact15.Server != "学神附体" {
		t.Fatalf("临界15天 item = %+v", exact15)
	}

	// pending sorted by eligible_at ascending.
	wantPending := []string{"临界差1秒", "半程", "刚识别", "未来时间"}
	if got := heroNames(data.Pending); !reflect.DeepEqual(got, wantPending) {
		t.Fatalf("pending order = %v, want %v", got, wantPending)
	}
	near := data.Pending[0]
	if near.LastGoldAt != "2026-12-05 14:30:01" || near.EligibleAt != "2026-12-20 14:30:01" ||
		near.RemainingSeconds != 1 || near.ElapsedDays != 14 || near.OverdueDays != 0 ||
		near.GoldQuantity != 1234 || near.Server != "学神附体" {
		t.Fatalf("临界差1秒 item = %+v", near)
	}
	if near.Progress != 100 { // 14d23:59:59 = 99.9999% -> rounded to 1 decimal
		t.Fatalf("临界差1秒 progress = %v, want 100 after rounding", near.Progress)
	}
	half := data.Pending[1]
	if half.EligibleAt != "2026-12-28 02:30:00" || half.RemainingSeconds != 648000 ||
		half.ElapsedDays != 7 || half.Progress != 50 {
		t.Fatalf("半程 item = %+v", half)
	}
	justNow := data.Pending[2]
	if justNow.EligibleAt != "2027-01-04 14:30:00" || justNow.RemainingSeconds != 1296000 ||
		justNow.ElapsedDays != 0 || justNow.OverdueDays != 0 || justNow.Progress != 0 {
		t.Fatalf("刚识别 item = %+v", justNow)
	}
	future := data.Pending[3]
	if future.EligibleAt != "2027-01-05 14:30:00" || future.RemainingSeconds != 1382400 ||
		future.ElapsedDays != 0 || future.OverdueDays != 0 || future.Progress != 0 ||
		future.GoldQuantity != 0 || future.Server != "未知服务器" || future.WindowTitle != "未来时间" {
		t.Fatalf("未来时间 item = %+v", future)
	}

	// untracked natural order; server parsed from window title with fallback.
	if got, want := len(data.Untracked), 2; got != want {
		t.Fatalf("untracked len = %d, want %d (%+v)", got, want, data.Untracked)
	}
	if data.Untracked[0].AccountName != "未追踪乙" || data.Untracked[0].Server != "未知服务器" {
		t.Fatalf("untracked[0] = %+v", data.Untracked[0])
	}
	if data.Untracked[1].AccountName != "未追踪角色" || data.Untracked[1].Server != "学神附体" ||
		data.Untracked[1].GoldQuantity != 0 {
		t.Fatalf("untracked[1] = %+v", data.Untracked[1])
	}

	// eligible_by_server: servers natural order, accounts keep eligible order.
	if len(data.EligibleByServer) != 2 {
		t.Fatalf("eligible_by_server = %+v", data.EligibleByServer)
	}
	if data.EligibleByServer[0].Server != "学神附体" || data.EligibleByServer[0].Count != 1 ||
		data.EligibleByServer[0].Accounts[0].AccountName != "临界15天" {
		t.Fatalf("eligible_by_server[0] = %+v", data.EligibleByServer[0])
	}
	if data.EligibleByServer[1].Server != "白树高地" || data.EligibleByServer[1].Count != 1 ||
		data.EligibleByServer[1].Accounts[0].AccountName != "过16天" {
		t.Fatalf("eligible_by_server[1] = %+v", data.EligibleByServer[1])
	}

	// Stats only include unbanned accounts.
	st := data.Stats
	if st.Total != 8 || st.Eligible != 2 || st.Pending != 4 || st.Untracked != 2 {
		t.Fatalf("stats = %+v", st)
	}
	if st.NextEligibleAt == nil || *st.NextEligibleAt != "2026-12-20 14:30:01" ||
		st.NextEligibleAccount != "临界差1秒" {
		t.Fatalf("next eligible = %v / %q", st.NextEligibleAt, st.NextEligibleAccount)
	}
	if len(data.Recent) != 0 {
		t.Fatalf("recent should exclude banned account logs, got %+v", data.Recent)
	}

	// The pure read must not touch account state.
	var banned sql.NullString
	if err := app.db.QueryRow(`SELECT banned_until FROM accounts WHERE account_name = '封禁角色'`).Scan(&banned); err != nil {
		t.Fatal(err)
	}
	if !banned.Valid {
		t.Fatal("getHeroReturnDataAt must not unban accounts")
	}

	// JSON contract: nullable next_eligible_at, [] (not null) arrays.
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"eligible", "eligible_by_server", "pending", "untracked", "recent"} {
		arr, ok := decoded[key].([]any)
		if !ok || arr == nil {
			t.Fatalf("%s must marshal as a JSON array, got %s", key, raw)
		}
	}
	if decoded["recent"] == nil || len(decoded["recent"].([]any)) != 0 {
		t.Fatalf("recent should marshal as [], got %s", raw)
	}
}

func TestHeroReturnNextEligibleNullWhenNoPending(t *testing.T) {
	app, _ := newTestApp(t)
	ctx := context.Background()
	now := parseBeijing(t, "2026-12-20 14:30:00")
	seedAccount(t, app, "已回归", "已回归 -  - 学神附体 - 明日之后",
		now.Add(-20*24*time.Hour).Format(timeLayout), nil)
	data, err := app.getHeroReturnDataAt(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if data.Stats.NextEligibleAt != nil || data.Stats.NextEligibleAccount != "" {
		t.Fatalf("next eligible = %v / %q, want nil / empty", data.Stats.NextEligibleAt, data.Stats.NextEligibleAccount)
	}
	raw, _ := json.Marshal(data)
	if !strings.Contains(string(raw), `"next_eligible_at":null`) {
		t.Fatalf("next_eligible_at must be null without pending accounts: %s", raw)
	}
	if !strings.Contains(string(raw), `"next_eligible_account":""`) {
		t.Fatalf("next_eligible_account must be empty without pending accounts: %s", raw)
	}
}

// ---------------------------------------------------------------------------
// /api/record tracking + manual updates / auto reset / task completion
// ---------------------------------------------------------------------------

func TestRecordUpdatesLastGoldAtAndLogsBothBranches(t *testing.T) {
	app, _ := newTestApp(t)
	h := app.routes()
	title1 := "记录角色 -  - 学神附体 - 明日之后"
	title2 := "记录角色 -  - 白树高地 - 明日之后"

	rec := doJSON(t, h, "POST", "/api/record",
		`{"account_name":"记录角色","quantity":100,"window_title":`+fmt.Sprintf("%q", title1)+`}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("record #1 status = %d body=%s", rec.Code, rec.Body.String())
	}
	body := decodeJSONMap(t, rec)
	assertKeys(t, body, "success", "message", "changed")
	if !mustBool(t, body, "changed") || mustStr(t, body, "message") != "数据已记录" {
		t.Fatalf("record #1 response = %v", body)
	}
	firstLast := accountLastGold(t, app, "记录角色")
	if !firstLast.Valid || firstLast.String == "" {
		t.Fatalf("last_gold_at not set by first record: %+v", firstLast)
	}
	logs := heroLogsFor(t, app, "记录角色")
	if len(logs) != 1 {
		t.Fatalf("hero_return_log after record #1 = %d, want 1", len(logs))
	}
	first := logs[0]
	eligibleWant := parseBeijing(t, first.recognizedAt).Add(HeroReturnDays * 24 * time.Hour).Format(timeLayout)
	if first.recognizedAt != firstLast.String || first.eligibleAt != eligibleWant ||
		first.createdAt != firstLast.String || first.quantity != 100 || first.windowTitle != title1 {
		t.Fatalf("hero log #1 = %+v (last_gold_at=%q eligibleWant=%q)", first, firstLast.String, eligibleWant)
	}

	// Force an old last_gold_at so we can see the same-quantity branch update it.
	if _, err := app.db.Exec(`UPDATE accounts SET last_gold_at = '2020-01-01 00:00:00' WHERE account_name = '记录角色'`); err != nil {
		t.Fatal(err)
	}
	rec = doJSON(t, h, "POST", "/api/record",
		`{"account_name":"记录角色","quantity":100,"window_title":`+fmt.Sprintf("%q", title2)+`}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("record #2 status = %d body=%s", rec.Code, rec.Body.String())
	}
	body = decodeJSONMap(t, rec)
	assertKeys(t, body, "success", "message", "changed")
	if mustBool(t, body, "changed") || mustStr(t, body, "message") != "数据已同步" {
		t.Fatalf("record #2 response = %v, want unchanged sync response", body)
	}
	if n := countRows(t, app, `SELECT COUNT(*) FROM records WHERE account_name = ?`, "记录角色"); n != 1 {
		t.Fatalf("records after unchanged report = %d, want 1", n)
	}
	secondLast := accountLastGold(t, app, "记录角色")
	if !secondLast.Valid || secondLast.String == "2020-01-01 00:00:00" {
		t.Fatalf("last_gold_at was not refreshed by unchanged record: %+v", secondLast)
	}
	logs = heroLogsFor(t, app, "记录角色")
	if len(logs) != 2 {
		t.Fatalf("hero_return_log after unchanged report = %d, want 2", len(logs))
	}
	second := logs[1]
	if second.recognizedAt != secondLast.String || second.quantity != 100 || second.windowTitle != title2 ||
		second.eligibleAt != parseBeijing(t, second.recognizedAt).Add(HeroReturnDays*24*time.Hour).Format(timeLayout) ||
		second.createdAt != second.recognizedAt {
		t.Fatalf("hero log #2 = %+v (last_gold_at=%q)", second, secondLast.String)
	}
	if second.id <= first.id {
		t.Fatalf("hero log ids not increasing: first=%d second=%d", first.id, second.id)
	}
}

func TestManualUpdatesAutoResetAndTasksDoNotTouchLastGoldAt(t *testing.T) {
	app, _ := newTestApp(t)
	h := app.routes()
	ctx := context.Background()
	const oldGold = "2020-01-01 00:00:00"
	const name = "手工角色"

	if _, _, err := app.applyRecord(ctx, name, 100, name+" -  - 学神附体 - 明日之后"); err != nil {
		t.Fatal(err)
	}
	forceOld := func() {
		t.Helper()
		if _, err := app.db.Exec(`UPDATE accounts SET last_gold_at = ? WHERE account_name = ?`, oldGold, name); err != nil {
			t.Fatal(err)
		}
	}
	assertOld := func(stage string) {
		t.Helper()
		last := accountLastGold(t, app, name)
		if !last.Valid || last.String != oldGold {
			t.Fatalf("%s changed last_gold_at to %+v, want %q", stage, last, oldGold)
		}
	}
	logCount := func() int {
		t.Helper()
		return countRows(t, app, `SELECT COUNT(*) FROM hero_return_log WHERE account_name = ?`, name)
	}

	// 1. POST /api/accounts with notes, levels, a legacy weekly flag, a tasks
	//    map alias and a bogus last_gold_at.  None of them may touch the column.
	forceOld()
	rec := doJSON(t, h, "POST", "/api/accounts", `{
        "account_name":"手工角色",
        "notes":"手动备注",
        "collect_level":50,
        "group_name":"误改组",
        "weekly_boss_done":true,
        "tasks":{"fishing":true},
        "last_gold_at":"2099-01-01 00:00:00"
    }`)
	if rec.Code != http.StatusOK {
		t.Fatalf("manual POST /api/accounts status=%d body=%s", rec.Code, rec.Body.String())
	}
	assertOld("manual note/task/level update")
	acc := accountByName(t, app, name)
	if acc.Notes != "手动备注" || acc.CollectLevel != 50 || !acc.WeeklyBossDone ||
		!acc.Tasks["fishing"] || !acc.Tasks["boss"] || acc.GroupName != "" {
		t.Fatalf("account after manual update = %+v", acc)
	}
	if logCount() != 1 {
		t.Fatalf("manual update changed hero_return_log count to %d", logCount())
	}

	// 2. Group-only update is allowed and still must not touch last_gold_at.
	forceOld()
	rec = doJSON(t, h, "POST", "/api/accounts", `{"account_name":"手工角色","group_name":"新组"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("group-only POST status=%d body=%s", rec.Code, rec.Body.String())
	}
	assertOld("group-only update")
	acc = accountByName(t, app, name)
	if acc.GroupName != "新组" || acc.Notes != "手动备注" {
		t.Fatalf("account after group update = %+v", acc)
	}

	// 3. Weekly auto-reset clears every task column but not last_gold_at.
	forceOld()
	reset, err := app.checkAndAutoReset(ctx)
	if err != nil || !reset {
		t.Fatalf("checkAndAutoReset = %v, %v; want true", reset, err)
	}
	assertOld("weekly auto reset")
	acc = accountByName(t, app, name)
	if acc.WeeklyBossDone || acc.WeeklyFishingDone || acc.Tasks["boss"] || acc.Tasks["fishing"] || len(acc.Tasks) != 4 {
		t.Fatalf("tasks after auto reset = %+v", acc.Tasks)
	}
	if logCount() != 1 {
		t.Fatalf("auto reset changed hero_return_log count to %d", logCount())
	}

	// 4. Completing tasks must not touch last_gold_at either.
	forceOld()
	rec = doJSON(t, h, "POST", "/api/tasks/complete", `{"account_names":["手工角色"],"task_keys":["points"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("tasks/complete status=%d body=%s", rec.Code, rec.Body.String())
	}
	assertOld("tasks/complete")
	acc = accountByName(t, app, name)
	if !acc.Tasks["points"] || acc.WeeklyPointsDone != true {
		t.Fatalf("tasks/complete did not set points: %+v", acc.Tasks)
	}
	if logCount() != 1 {
		t.Fatalf("tasks/complete changed hero_return_log count to %d", logCount())
	}

	// 5. Banning only touches banned_until.
	forceOld()
	rec = doJSON(t, h, "POST", "/api/ban-account", `{"account_name":"手工角色"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("ban-account status=%d body=%s", rec.Code, rec.Body.String())
	}
	assertOld("ban-account")
	if logCount() != 1 {
		t.Fatalf("ban-account changed hero_return_log count to %d", logCount())
	}

	// 6. bulk-update filters out last_gold_at while applying other fields.
	forceOld()
	n, err := app.bulkUpdateAccounts(ctx, []string{name}, map[string]any{
		"last_gold_at": "2099-01-01 00:00:00", "notes": "批量备注",
	})
	if err != nil || n != 1 {
		t.Fatalf("bulkUpdateAccounts = %d, %v; want 1", n, err)
	}
	assertOld("bulk update")
	if acc = accountByName(t, app, name); acc.Notes != "批量备注" {
		t.Fatalf("bulk update did not apply notes: %+v", acc)
	}

	// 7. A brand-new manual account starts untracked (last_gold_at null).
	rec = doJSON(t, h, "POST", "/api/accounts", `{"account_name":"新建手工","notes":"n","tasks":{"boss":true}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("new account POST status=%d body=%s", rec.Code, rec.Body.String())
	}
	fresh := accountByName(t, app, "新建手工")
	if fresh.LastGoldAt != nil {
		t.Fatalf("new manual account last_gold_at = %v, want nil", *fresh.LastGoldAt)
	}
	if !fresh.Tasks["boss"] || fresh.Tasks["fishing"] || fresh.WeeklyBossDone != true || len(fresh.Tasks) != 4 {
		t.Fatalf("new manual account tasks = %+v", fresh.Tasks)
	}
	if n := countRows(t, app, `SELECT COUNT(*) FROM hero_return_log WHERE account_name = '新建手工'`); n != 0 {
		t.Fatalf("new manual account should have no hero_return_log, got %d", n)
	}
}

// ---------------------------------------------------------------------------
// Backfill / migration
// ---------------------------------------------------------------------------

const legacyHeroSchema = `
CREATE TABLE records (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    account_name TEXT NOT NULL,
    quantity INTEGER NOT NULL,
    timestamp TEXT NOT NULL
);
CREATE TABLE accounts (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    account_name TEXT UNIQUE NOT NULL,
    group_name TEXT DEFAULT '',
    collect_level INTEGER DEFAULT 0,
    craft_level INTEGER DEFAULT 0,
    combat_level INTEGER DEFAULT 0,
    notes TEXT DEFAULT '',
    weekly_fishing_done BOOLEAN DEFAULT 0,
    weekly_boss_done BOOLEAN DEFAULT 0,
    weekly_alliance_done BOOLEAN DEFAULT 0,
    weekly_points_done BOOLEAN DEFAULT 0,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    window_title TEXT DEFAULT '',
    banned_until TEXT DEFAULT NULL,
    last_gold_at TEXT DEFAULT NULL
);`

func TestHeroReturnBackfillIdempotent(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "records.db")
	oldDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := oldDB.Exec(legacyHeroSchema); err != nil {
		t.Fatalf("create legacy schema: %v", err)
	}
	ts := "2026-01-01 00:00:00"
	insertAccount := func(name, title string, lastGold any) {
		t.Helper()
		if _, err := oldDB.Exec(`INSERT INTO accounts (account_name, window_title, last_gold_at, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
			name, title, lastGold, ts, ts); err != nil {
			t.Fatalf("insert legacy account %s: %v", name, err)
		}
	}
	insertRecord := func(name string, qty int64, timestamp string) {
		t.Helper()
		if _, err := oldDB.Exec(`INSERT INTO records (account_name, quantity, timestamp) VALUES (?, ?, ?)`, name, qty, timestamp); err != nil {
			t.Fatalf("insert legacy record: %v", err)
		}
	}

	// 回填甲: empty last_gold_at, records inserted out of chronological order.
	insertAccount("回填甲", "回填甲 -  - 学神附体 - 明日之后", nil)
	insertRecord("回填甲", 180, "2026-12-04 06:00:00")
	insertRecord("回填甲", 250, "2026-12-05 08:00:00")
	insertRecord("回填甲", 100, "2026-12-01 03:00:00")
	// 回填乙: empty-string last_gold_at (still counts as untracked before backfill).
	insertAccount("回填乙", "", "")
	insertRecord("回填乙", 42, "2026-11-30 23:59:59")
	// No records at all: stay untracked, last_gold_at must end up NULL.
	insertAccount("未记录丙", "", nil)
	insertAccount("未记录丁", "", "")
	// 已跟踪己: an explicit last_gold_at must be preserved even when records are newer.
	insertAccount("已跟踪己", "已跟踪己 -  - 白树高地 - 明日之后", "2026-12-10 00:00:00")
	insertRecord("已跟踪己", 77, "2026-12-18 00:00:00")
	if err := oldDB.Close(); err != nil {
		t.Fatal(err)
	}

	app, err := newApp(dir, dbPath, 0, newLogger("test", dir, false))
	if err != nil {
		t.Fatalf("newApp migration: %v", err)
	}
	assertBackfill := func(stage string, a *App) {
		t.Helper()
		wantLast := map[string]sql.NullString{
			"回填甲":  {String: "2026-12-05 08:00:00", Valid: true},
			"回填乙":  {String: "2026-11-30 23:59:59", Valid: true},
			"未记录丙": {},
			"未记录丁": {},
			"已跟踪己": {String: "2026-12-10 00:00:00", Valid: true},
		}
		for name, want := range wantLast {
			got := accountLastGold(t, a, name)
			if got != want {
				t.Errorf("%s: %s last_gold_at = %+v, want %+v", stage, name, got, want)
			}
		}
		if n := countRows(t, a, `SELECT COUNT(*) FROM hero_return_log`); n != 3 {
			t.Errorf("%s: hero_return_log rows = %d, want 3", stage, n)
		}
		wantLogs := []struct {
			name, recognized, eligible string
			qty                        int64
			title                      string
		}{
			{"回填甲", "2026-12-05 08:00:00", "2026-12-20 08:00:00", 250, "回填甲 -  - 学神附体 - 明日之后"},
			{"回填乙", "2026-11-30 23:59:59", "2026-12-15 23:59:59", 42, ""},
			{"已跟踪己", "2026-12-10 00:00:00", "2026-12-25 00:00:00", 77, "已跟踪己 -  - 白树高地 - 明日之后"},
		}
		for _, w := range wantLogs {
			logs := heroLogsFor(t, a, w.name)
			if len(logs) != 1 {
				t.Errorf("%s: %s logs = %d, want 1", stage, w.name, len(logs))
				continue
			}
			got := logs[0]
			if got.recognizedAt != w.recognized || got.eligibleAt != w.eligible || got.quantity != w.qty ||
				got.windowTitle != w.title || got.createdAt != w.recognized {
				t.Errorf("%s: %s backfill log = %+v, want %+v", stage, w.name, got, w)
			}
		}
		if n := countRows(t, a, `SELECT COUNT(*) FROM accounts WHERE account_name IN ('未记录丙','未记录丁') AND last_gold_at IS NULL`); n != 2 {
			t.Errorf("%s: no-record accounts should have NULL last_gold_at, got %d", stage, n)
		}
	}

	assertBackfill("first migration", app)
	ctx := context.Background()
	if err := app.initDatabase(ctx); err != nil {
		t.Fatalf("second initDatabase: %v", err)
	}
	assertBackfill("second initDatabase", app)

	// Hero computation against the backfilled data.
	now := parseBeijing(t, "2026-12-20 14:30:00")
	data, err := app.getHeroReturnDataAt(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if data.Stats.Total != 5 || data.Stats.Eligible != 2 || data.Stats.Pending != 1 || data.Stats.Untracked != 2 {
		t.Fatalf("hero stats after backfill = %+v", data.Stats)
	}
	if got, want := heroNames(data.Eligible), []string{"回填乙", "回填甲"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("eligible after backfill = %v, want %v", got, want)
	}
	if got := heroNames(data.Pending); !reflect.DeepEqual(got, []string{"已跟踪己"}) {
		t.Fatalf("pending after backfill = %v", got)
	}
	for _, item := range data.Eligible {
		if item.AccountName == "回填甲" && item.GoldQuantity != 250 {
			t.Fatalf("回填甲 gold quantity = %d, want latest record 250", item.GoldQuantity)
		}
	}

	// Reopening the database runs migration again: still one log per account.
	app.close()
	app2, err := newApp(dir, dbPath, 0, newLogger("test", dir, false))
	if err != nil {
		t.Fatalf("reopen newApp: %v", err)
	}
	defer app2.close()
	assertBackfill("reopen", app2)
}

// ---------------------------------------------------------------------------
// /api/hero-return HTTP shape, grouping, recent
// ---------------------------------------------------------------------------

func TestHeroReturnHTTPResponseShape(t *testing.T) {
	app, _ := newTestApp(t)
	now := nowBeijing().Truncate(time.Second)
	title := func(name, server string) string { return name + " -  - " + server + " - 明日之后" }

	// Eligible: eligible_at ascending -> 回归甲 (now-5d), 回归丙 (now-3d), 回归乙 (now-2d).
	eligibleSeed := []struct {
		name   string
		offset time.Duration
		server string
		qty    int64
	}{
		{"回归甲", -20 * 24 * time.Hour, "学神附体", 100},
		{"回归乙", -17 * 24 * time.Hour, "学神附体", 200},
		{"回归丙", -18 * 24 * time.Hour, "白树高地", 300},
	}
	for _, s := range eligibleSeed {
		seedAccount(t, app, s.name, title(s.name, s.server), now.Add(s.offset).Format(timeLayout), nil)
		seedRecord(t, app, s.name, s.qty, now.Add(s.offset+2*time.Hour).Format(timeLayout))
	}
	// Pending: 示例2 tie with 示例10 (natural order), then 等待乙, 等待甲.
	seedAccount(t, app, "等待甲", title("等待甲", "学神附体"), now.Add(-24*time.Hour).Format(timeLayout), nil)
	seedRecord(t, app, "等待甲", 11, now.Add(-23*time.Hour).Format(timeLayout))
	seedAccount(t, app, "等待乙", title("等待乙", "白树高地"), now.Add(-5*24*time.Hour).Format(timeLayout), nil)
	seedRecord(t, app, "等待乙", 12, now.Add(-4*24*time.Hour).Format(timeLayout))
	for _, name := range []string{"示例10", "示例2"} {
		seedAccount(t, app, name, title(name, "白树高地"), now.Add(-10*24*time.Hour).Format(timeLayout), nil)
		seedRecord(t, app, name, 13, now.Add(-9*24*time.Hour).Format(timeLayout))
	}
	// Untracked: natural order 新角色2, 新角色10.
	seedAccount(t, app, "新角色10", title("新角色10", "学神附体"), nil, nil)
	seedAccount(t, app, "新角色2", title("新角色2", "白树高地"), nil, nil)
	// Banned: excluded everywhere, including its recent log.
	seedAccount(t, app, "封禁回归", title("封禁回归", "学神附体"),
		now.Add(-30*24*time.Hour).Format(timeLayout), now.Add(24*time.Hour).Format(timeLayout))
	// Recent logs: 回归甲 two recent, 回归丙 one old (eligible), plus banned one.
	insertLog := func(name string, recognized time.Time, qty int64, server string) int64 {
		t.Helper()
		res, err := app.db.Exec(`
            INSERT INTO hero_return_log (account_name, recognized_at, eligible_at, quantity, window_title, created_at)
            VALUES (?, ?, ?, ?, ?, ?)`,
			name, recognized.Format(timeLayout), heroEligibleAt(recognized).Format(timeLayout), qty,
			title(name, server), recognized.Format(timeLayout))
		if err != nil {
			t.Fatalf("insert hero log: %v", err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	logRecent1 := insertLog("回归甲", now.Add(-10*time.Minute), 95, "学神附体")
	logRecent2 := insertLog("回归甲", now.Add(-2*time.Hour), 90, "学神附体")
	logOld := insertLog("回归丙", now.Add(-20*24*time.Hour), 300, "白树高地")
	insertLog("封禁回归", now.Add(-1*time.Minute), 999, "学神附体")

	rec := doJSON(t, app.routes(), "GET", "/api/hero-return", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/hero-return status=%d body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("hero-return content-type = %q", ct)
	}
	body := decodeJSONMap(t, rec)
	assertKeys(t, body, "days", "now", "stats", "eligible", "eligible_by_server", "pending", "untracked", "recent")
	if mustInt(t, body, "days") != 15 {
		t.Fatalf("days = %v", body["days"])
	}
	respNow := parseBeijing(t, mustStr(t, body, "now"))

	stats := mustObject(t, body["stats"], "stats")
	assertKeys(t, stats, "total", "eligible", "pending", "untracked", "next_eligible_at", "next_eligible_account")
	if mustInt(t, stats, "total") != 9 || mustInt(t, stats, "eligible") != 3 ||
		mustInt(t, stats, "pending") != 4 || mustInt(t, stats, "untracked") != 2 {
		t.Fatalf("stats = %v", stats)
	}
	if next := mustStr(t, stats, "next_eligible_at"); next != now.Add(-10*24*time.Hour).Add(HeroReturnDays*24*time.Hour).Format(timeLayout) {
		t.Fatalf("next_eligible_at = %q", next)
	}
	if mustStr(t, stats, "next_eligible_account") != "示例2" {
		t.Fatalf("next_eligible_account = %q, want 示例2", mustStr(t, stats, "next_eligible_account"))
	}

	eligibleArr := mustArray(t, body["eligible"], "eligible")
	if len(eligibleArr) != 3 {
		t.Fatalf("eligible len = %d", len(eligibleArr))
	}
	first := mustObject(t, eligibleArr[0], "eligible[0]")
	assertKeys(t, first, "account_name", "server", "window_title", "gold_quantity", "last_gold_at",
		"eligible_at", "remaining_seconds", "elapsed_days", "overdue_days", "progress")
	if mustStr(t, first, "account_name") != "回归甲" || mustStr(t, first, "server") != "学神附体" ||
		mustInt(t, first, "gold_quantity") != 100 || mustStr(t, first, "eligible_at") != now.Add(-5*24*time.Hour).Format(timeLayout) ||
		mustInt(t, first, "remaining_seconds") != 0 || mustInt(t, first, "elapsed_days") != 20 ||
		mustInt(t, first, "overdue_days") != 5 || mustNum(t, first, "progress") != 100 {
		t.Fatalf("eligible[0] = %v", first)
	}
	if got := []string{
		mustStr(t, mustObject(t, eligibleArr[0], "e0"), "account_name"),
		mustStr(t, mustObject(t, eligibleArr[1], "e1"), "account_name"),
		mustStr(t, mustObject(t, eligibleArr[2], "e2"), "account_name"),
	}; !reflect.DeepEqual(got, []string{"回归甲", "回归丙", "回归乙"}) {
		t.Fatalf("eligible order = %v", got)
	}

	groups := mustArray(t, body["eligible_by_server"], "eligible_by_server")
	if len(groups) != 2 {
		t.Fatalf("eligible_by_server len = %d: %v", len(groups), groups)
	}
	g0 := mustObject(t, groups[0], "group0")
	assertKeys(t, g0, "server", "accounts", "count")
	if mustStr(t, g0, "server") != "学神附体" || mustInt(t, g0, "count") != 2 {
		t.Fatalf("group0 = %v", g0)
	}
	g0Accounts := mustArray(t, g0["accounts"], "group0.accounts")
	if len(g0Accounts) != 2 || mustStr(t, mustObject(t, g0Accounts[0], "g0a0"), "account_name") != "回归甲" ||
		mustStr(t, mustObject(t, g0Accounts[1], "g0a1"), "account_name") != "回归乙" {
		t.Fatalf("group0 accounts = %v", g0Accounts)
	}
	g1 := mustObject(t, groups[1], "group1")
	if mustStr(t, g1, "server") != "白树高地" || mustInt(t, g1, "count") != 1 {
		t.Fatalf("group1 = %v", g1)
	}

	pendingArr := mustArray(t, body["pending"], "pending")
	var pendingNames []string
	for i, raw := range pendingArr {
		item := mustObject(t, raw, fmt.Sprintf("pending[%d]", i))
		if item["remaining_seconds"].(json.Number).String() == "0" {
			t.Fatalf("pending item %d has remaining_seconds 0", i)
		}
		pendingNames = append(pendingNames, mustStr(t, item, "account_name"))
	}
	if want := []string{"示例2", "示例10", "等待乙", "等待甲"}; !reflect.DeepEqual(pendingNames, want) {
		t.Fatalf("pending order = %v, want %v", pendingNames, want)
	}

	untrackedArr := mustArray(t, body["untracked"], "untracked")
	if len(untrackedArr) != 2 {
		t.Fatalf("untracked len = %d", len(untrackedArr))
	}
	u0 := mustObject(t, untrackedArr[0], "untracked[0]")
	assertKeys(t, u0, "account_name", "server", "window_title", "gold_quantity")
	if mustStr(t, u0, "account_name") != "新角色2" || mustStr(t, u0, "server") != "白树高地" {
		t.Fatalf("untracked[0] = %v", u0)
	}
	if mustStr(t, mustObject(t, untrackedArr[1], "u1"), "account_name") != "新角色10" {
		t.Fatalf("untracked[1] = %v", untrackedArr[1])
	}

	// Recent: banned log excluded; order recognized desc, then id desc.
	recentArr := mustArray(t, body["recent"], "recent")
	if len(recentArr) != 3 {
		t.Fatalf("recent len = %d, want 3 (banned excluded): %v", len(recentArr), recentArr)
	}
	wantRecent := []struct {
		id       int64
		name     string
		server   string
		qty      int64
		eligible bool
	}{
		{logRecent1, "回归甲", "学神附体", 95, false},
		{logRecent2, "回归甲", "学神附体", 90, false},
		{logOld, "回归丙", "白树高地", 300, true},
	}
	for i, w := range wantRecent {
		item := mustObject(t, recentArr[i], fmt.Sprintf("recent[%d]", i))
		assertKeys(t, item, "id", "account_name", "server", "quantity", "recognized_at", "eligible_at",
			"eligible", "remaining_seconds", "elapsed_days", "progress")
		if mustInt(t, item, "id") != w.id || mustStr(t, item, "account_name") != w.name ||
			mustStr(t, item, "server") != w.server || mustInt(t, item, "quantity") != w.qty ||
			mustBool(t, item, "eligible") != w.eligible {
			t.Fatalf("recent[%d] = %v, want %+v", i, item, w)
		}
		recognized := parseBeijing(t, mustStr(t, item, "recognized_at"))
		eligibleAt := parseBeijing(t, mustStr(t, item, "eligible_at"))
		wantRemaining := int64(0)
		if eligibleAt.After(respNow) {
			wantRemaining = int64(eligibleAt.Sub(respNow).Seconds())
		}
		if got := mustInt(t, item, "remaining_seconds"); got != wantRemaining {
			t.Fatalf("recent[%d] remaining_seconds = %d, want %d (now=%s)", i, got, wantRemaining, respNow.Format(timeLayout))
		}
		wantElapsed := int(respNow.Sub(recognized).Hours() / 24)
		if mustInt(t, item, "elapsed_days") != int64(wantElapsed) {
			t.Fatalf("recent[%d] elapsed_days = %d, want %d", i, mustInt(t, item, "elapsed_days"), wantElapsed)
		}
		if w.eligible && mustNum(t, item, "progress") != 100 {
			t.Fatalf("recent[%d] eligible progress = %v, want 100", i, item["progress"])
		}
	}
	if got := mustInt(t, mustObject(t, recentArr[2], "recent[2]"), "elapsed_days"); got != 20 {
		t.Fatalf("old recent elapsed_days = %d, want 20", got)
	}
}

func TestHeroReturnRecentLimitAndTieBreak(t *testing.T) {
	app, _ := newTestApp(t)
	now := nowBeijing().Truncate(time.Second)
	title := "日志角色 -  - 学神附体 - 明日之后"
	seedAccount(t, app, "日志角色", title, now.Add(-2*time.Hour).Format(timeLayout), nil)

	// 25 logs: i=0 newest; i=5 and i=6 share a timestamp so the higher id wins.
	// Inserting in ascending i means id = i+1.
	for i := 0; i < 25; i++ {
		recognized := now.Add(-1*time.Hour - time.Duration(i)*time.Minute)
		if i == 6 {
			recognized = now.Add(-1*time.Hour - 5*time.Minute)
		}
		if _, err := app.db.Exec(`
            INSERT INTO hero_return_log (account_name, recognized_at, eligible_at, quantity, window_title, created_at)
            VALUES ('日志角色', ?, ?, ?, ?, ?)`,
			recognized.Format(timeLayout), heroEligibleAt(recognized).Format(timeLayout),
			int64(1000+i), title, recognized.Format(timeLayout)); err != nil {
			t.Fatalf("insert log %d: %v", i, err)
		}
	}
	// A banned account's brand-new log must not consume a recent slot.
	seedAccount(t, app, "封禁日志", title, now.Add(-2*time.Hour).Format(timeLayout), now.Add(24*time.Hour).Format(timeLayout))
	if _, err := app.db.Exec(`
        INSERT INTO hero_return_log (account_name, recognized_at, eligible_at, quantity, window_title, created_at)
        VALUES ('封禁日志', ?, ?, 9999, ?, ?)`,
		now.Format(timeLayout), heroEligibleAt(now).Format(timeLayout), title, now.Format(timeLayout)); err != nil {
		t.Fatal(err)
	}

	rec := doJSON(t, app.routes(), "GET", "/api/hero-return", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	body := decodeJSONMap(t, rec)
	recentArr := mustArray(t, body["recent"], "recent")
	if len(recentArr) != 20 {
		t.Fatalf("recent len = %d, want 20 (limit)", len(recentArr))
	}
	var ids []int64
	for _, raw := range recentArr {
		ids = append(ids, mustInt(t, mustObject(t, raw, "recent item"), "id"))
	}
	want := []int64{1, 2, 3, 4, 5, 7, 6, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("recent ids = %v, want %v (limit 20, tie-break id desc, banned excluded)", ids, want)
	}
	for _, raw := range recentArr {
		item := mustObject(t, raw, "recent item")
		if mustStr(t, item, "account_name") != "日志角色" {
			t.Fatalf("banned log leaked into recent: %v", item)
		}
	}
}

func TestHeroReturnHandlerAutoUnbanDoesNotResetWeekly(t *testing.T) {
	app, _ := newTestApp(t)
	h := app.routes()
	now := nowBeijing()
	name := "过期封禁"
	seedAccount(t, app, name, name+" -  - 学神附体 - 明日之后",
		now.Add(-20*24*time.Hour).Format(timeLayout), "2020-01-01 00:00:00")
	if _, err := app.db.Exec(`UPDATE accounts SET weekly_fishing_done = 1, weekly_boss_done = 1 WHERE account_name = ?`, name); err != nil {
		t.Fatal(err)
	}
	rec := doJSON(t, h, "GET", "/api/hero-return", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	body := decodeJSONMap(t, rec)
	eligible := mustArray(t, body["eligible"], "eligible")
	if len(eligible) != 1 || mustStr(t, mustObject(t, eligible[0], "eligible[0]"), "account_name") != name {
		t.Fatalf("expired-banned account should be auto-unbanned and eligible: %v", eligible)
	}
	// hero-return must not trigger the weekly auto reset.
	if n := countRows(t, app, `SELECT COUNT(*) FROM auto_reset_log`); n != 0 {
		t.Fatalf("hero-return triggered auto_reset_log rows=%d", n)
	}
	acc := accountByName(t, app, name)
	if !acc.WeeklyFishingDone || !acc.WeeklyBossDone || acc.BannedUntil != nil {
		t.Fatalf("hero-return side effects wrong: weekly=%v/%v banned=%v", acc.WeeklyFishingDone, acc.WeeklyBossDone, acc.BannedUntil)
	}
}

// ---------------------------------------------------------------------------
// /api/dashboard-state aggregate
// ---------------------------------------------------------------------------

func sortByName(items []any) {
	sort.SliceStable(items, func(i, j int) bool {
		a, _ := items[i].(map[string]any)["account_name"].(string)
		b, _ := items[j].(map[string]any)["account_name"].(string)
		return a < b
	})
}

func TestDashboardStateAggregateAndSideEffects(t *testing.T) {
	app, _ := newTestApp(t)
	h := app.routes()
	ctx := context.Background()
	now := nowBeijing()

	// 状态甲: tracked by a real report. 状态乙: tracked legacy data with an
	// expired ban and weekly flags. 状态丙: untracked.
	if _, _, err := app.applyRecord(ctx, "状态甲", 100, "状态甲 -  - 学神附体 - 明日之后"); err != nil {
		t.Fatal(err)
	}
	ts := now.Add(-20 * 24 * time.Hour).Format(timeLayout)
	seedAccount(t, app, "状态乙", "状态乙 -  - 白树高地 - 明日之后", ts, "2020-01-01 00:00:00")
	seedRecord(t, app, "状态乙", 777, ts)
	seedAccount(t, app, "状态丙", "", nil, nil)
	if _, err := app.db.Exec(`UPDATE accounts SET weekly_fishing_done = 1, weekly_boss_done = 1,
        weekly_alliance_done = 1, weekly_points_done = 1 WHERE account_name IN ('状态甲','状态乙')`); err != nil {
		t.Fatal(err)
	}
	lastJia := accountLastGold(t, app, "状态甲")
	if !lastJia.Valid {
		t.Fatal("状态甲 last_gold_at not set by applyRecord")
	}

	// 1. /api/hero-return before any reset: auto-unbans 状态乙 but does not
	//    reset weekly tasks (auto_reset_log stays empty).
	rec := doJSON(t, h, "GET", "/api/hero-return", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("hero-return status=%d body=%s", rec.Code, rec.Body.String())
	}
	heroBefore := decodeJSONMap(t, rec)
	if got := mustObject(t, heroBefore["stats"], "heroBefore.stats"); mustInt(t, got, "total") != 3 ||
		mustInt(t, got, "eligible") != 1 || mustInt(t, got, "pending") != 1 || mustInt(t, got, "untracked") != 1 {
		t.Fatalf("heroBefore stats = %v", got)
	}
	if n := countRows(t, app, `SELECT COUNT(*) FROM auto_reset_log`); n != 0 {
		t.Fatalf("hero-return triggered weekly reset: rows=%d", n)
	}
	acc := accountByName(t, app, "状态甲")
	if !acc.WeeklyFishingDone {
		t.Fatal("hero-return reset weekly flags unexpectedly")
	}
	if acc = accountByName(t, app, "状态乙"); acc.BannedUntil != nil {
		t.Fatal("hero-return did not auto-unban the expired account")
	}

	// Re-ban 状态乙 so dashboard-state's own auto-unban step is exercised.
	if _, err := app.db.Exec(`UPDATE accounts SET banned_until = '2020-01-01 00:00:00' WHERE account_name = '状态乙'`); err != nil {
		t.Fatal(err)
	}

	// No events should be emitted by dashboard-state.
	client := app.hub.subscribe()
	defer app.hub.unsubscribe(client)

	rec = doJSON(t, h, "GET", "/api/dashboard-state", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("dashboard-state status=%d body=%s", rec.Code, rec.Body.String())
	}
	state := decodeJSONMap(t, rec)
	assertKeys(t, state, "accounts", "dashboard", "hero_return", "meta")

	accountsArr := mustArray(t, state["accounts"], "accounts")
	if len(accountsArr) != 3 {
		t.Fatalf("accounts len = %d, want 3", len(accountsArr))
	}
	byName := map[string]map[string]any{}
	for _, raw := range accountsArr {
		m := mustObject(t, raw, "account")
		name := mustStr(t, m, "account_name")
		byName[name] = m
		assertKeys(t, m, "account_name", "window_title", "group_name", "collect_level", "craft_level",
			"combat_level", "notes", "weekly_fishing_done", "weekly_boss_done", "weekly_alliance_done",
			"weekly_points_done", "tasks", "gold_quantity", "last_update", "last_gold_at", "hero_return_started_at", "hero_double_started_at", "weekly_combo_done_at", "weekly_combo_rounds", "banned_until")
	}
	jia := byName["状态甲"]
	if mustBool(t, jia, "weekly_fishing_done") || mustBool(t, jia, "weekly_boss_done") ||
		mustBool(t, jia, "weekly_alliance_done") || mustBool(t, jia, "weekly_points_done") {
		t.Fatalf("dashboard-state did not auto-reset 状态甲: %v", jia)
	}
	tasks := mustObject(t, jia["tasks"], "状态甲.tasks")
	assertKeys(t, tasks, "fishing", "boss", "alliance", "points")
	for _, key := range []string{"fishing", "boss", "alliance", "points"} {
		if mustBool(t, tasks, key) {
			t.Fatalf("tasks[%s] should be false after reset: %v", key, tasks)
		}
	}
	if mustStr(t, jia, "last_gold_at") != lastJia.String {
		t.Fatalf("dashboard-state changed 状态甲 last_gold_at: %v, want %q", jia["last_gold_at"], lastJia.String)
	}
	yi := byName["状态乙"]
	if yi["banned_until"] != nil {
		t.Fatalf("dashboard-state did not auto-unban 状态乙: banned_until=%v", yi["banned_until"])
	}

	dashArr := mustArray(t, state["dashboard"], "dashboard")
	if len(dashArr) != 3 {
		t.Fatalf("dashboard len = %d, want 3", len(dashArr))
	}
	dashByName := map[string]map[string]any{}
	for _, raw := range dashArr {
		m := mustObject(t, raw, "dashboard item")
		dashByName[mustStr(t, m, "account_name")] = m
	}
	if mustInt(t, dashByName["状态甲"], "current_quantity") != 100 ||
		mustInt(t, dashByName["状态乙"], "current_quantity") != 777 {
		t.Fatalf("dashboard quantities = %v / %v", dashByName["状态甲"], dashByName["状态乙"])
	}

	hero := mustObject(t, state["hero_return"], "hero_return")
	assertKeys(t, hero, "days", "now", "stats", "eligible", "eligible_by_server", "pending", "untracked", "recent")
	heroStats := mustObject(t, hero["stats"], "hero_return.stats")
	if mustInt(t, heroStats, "total") != 3 || mustInt(t, heroStats, "eligible") != 1 ||
		mustInt(t, heroStats, "pending") != 1 || mustInt(t, heroStats, "untracked") != 1 {
		t.Fatalf("hero_return stats = %v", heroStats)
	}
	heroEligible := mustArray(t, hero["eligible"], "hero_return.eligible")
	if len(heroEligible) != 1 || mustStr(t, mustObject(t, heroEligible[0], "hero eligible"), "account_name") != "状态乙" {
		t.Fatalf("hero_return eligible = %v", heroEligible)
	}
	heroPending := mustArray(t, hero["pending"], "hero_return.pending")
	if len(heroPending) != 1 || mustStr(t, mustObject(t, heroPending[0], "hero pending"), "account_name") != "状态甲" {
		t.Fatalf("hero_return pending = %v", heroPending)
	}
	if mustStr(t, mustObject(t, heroEligible[0], "hero eligible"), "server") != "白树高地" {
		t.Fatalf("hero eligible server wrong: %v", heroEligible[0])
	}

	meta := mustObject(t, state["meta"], "meta")
	if mustStr(t, meta, "version") != "1.4.0-go" || mustInt(t, meta, "hero_return_days") != 15 ||
		len(mustArray(t, meta["tasks"], "meta.tasks")) != 4 || len(mustArray(t, meta["nav"], "meta.nav")) != 6 {
		t.Fatalf("meta = %v", meta)
	}

	if n := countRows(t, app, `SELECT COUNT(*) FROM auto_reset_log`); n != 1 {
		t.Fatalf("auto_reset_log rows = %d, want 1", n)
	}
	select {
	case msg := <-client.ch:
		t.Fatalf("dashboard-state published an unexpected event: %s", msg)
	default:
	}

	// Second call is stable (reset is idempotent) and emits nothing.
	rec = doJSON(t, h, "GET", "/api/dashboard-state", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("second dashboard-state status=%d", rec.Code)
	}
	if n := countRows(t, app, `SELECT COUNT(*) FROM auto_reset_log`); n != 1 {
		t.Fatalf("auto_reset_log rows after second call = %d, want 1", n)
	}
	select {
	case msg := <-client.ch:
		t.Fatalf("second dashboard-state published an unexpected event: %s", msg)
	default:
	}

	// The aggregate matches the individual legacy endpoints.
	legacyAccounts := decodeJSONAny(t, doJSON(t, h, "GET", "/api/accounts", ""))
	sortByName(legacyAccounts.([]any))
	sortByName(accountsArr)
	if !reflect.DeepEqual(legacyAccounts, any(accountsArr)) {
		t.Fatalf("dashboard-state accounts != /api/accounts\nstate=%v\nlegacy=%v", accountsArr, legacyAccounts)
	}
	legacyDash := decodeJSONAny(t, doJSON(t, h, "GET", "/api/dashboard-data", ""))
	sortByName(legacyDash.([]any))
	sortByName(dashArr)
	if !reflect.DeepEqual(legacyDash, any(dashArr)) {
		t.Fatalf("dashboard-state dashboard != /api/dashboard-data\nstate=%v\nlegacy=%v", dashArr, legacyDash)
	}
	legacyMeta := decodeJSONAny(t, doJSON(t, h, "GET", "/api/meta", ""))
	if !reflect.DeepEqual(legacyMeta, any(meta)) {
		t.Fatalf("dashboard-state meta != /api/meta\nstate=%v\nlegacy=%v", meta, legacyMeta)
	}
	legacyHero := decodeJSONMap(t, doJSON(t, h, "GET", "/api/hero-return", ""))
	if !reflect.DeepEqual(legacyHero["stats"], hero["stats"]) {
		t.Fatalf("dashboard-state hero stats != /api/hero-return stats: %v vs %v", hero["stats"], legacyHero["stats"])
	}
}

// ---------------------------------------------------------------------------
// Delete account cleanup
// ---------------------------------------------------------------------------

func TestDeleteAccountCleansHeroReturnLogAndKeepsDaysTracker(t *testing.T) {
	app, _ := newTestApp(t)
	h := app.routes()
	ctx := context.Background()
	for _, qty := range []int64{100, 200} {
		if _, _, err := app.applyRecord(ctx, "删除角色", qty, "删除角色 -  - 学神附体 - 明日之后"); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := app.applyRecord(ctx, "保留角色", 50, "保留角色 -  - 学神附体 - 明日之后"); err != nil {
		t.Fatal(err)
	}
	if err := app.upsertDaysTrackerEntry(ctx, "删除角色", "2026-12-01", "备注"); err != nil {
		t.Fatal(err)
	}
	if err := app.upsertDaysTrackerEntry(ctx, "保留角色", "2026-12-02", "备注2"); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, app, `SELECT COUNT(*) FROM hero_return_log WHERE account_name = '删除角色'`); n != 2 {
		t.Fatalf("precondition: 删除角色 logs = %d, want 2", n)
	}

	rec := doJSON(t, h, "DELETE", "/api/accounts/"+url.PathEscape("删除角色"), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE account status=%d body=%s", rec.Code, rec.Body.String())
	}
	if n := countRows(t, app, `SELECT COUNT(*) FROM hero_return_log WHERE account_name = '删除角色'`); n != 0 {
		t.Fatalf("hero_return_log rows for deleted account = %d, want 0", n)
	}
	if n := countRows(t, app, `SELECT COUNT(*) FROM records WHERE account_name = '删除角色'`); n != 0 {
		t.Fatalf("records rows for deleted account = %d, want 0", n)
	}
	if n := countRows(t, app, `SELECT COUNT(*) FROM accounts WHERE account_name = '删除角色'`); n != 0 {
		t.Fatalf("accounts rows for deleted account = %d, want 0", n)
	}
	if n := countRows(t, app, `SELECT COUNT(*) FROM hero_return_log WHERE account_name = '保留角色'`); n != 1 {
		t.Fatalf("other account logs changed: %d, want 1", n)
	}
	// days_tracker cleanup is deliberately NOT part of account deletion.
	if n := countRows(t, app, `SELECT COUNT(*) FROM days_tracker_entries WHERE account_name = '删除角色'`); n != 1 {
		t.Fatalf("days_tracker_entries for deleted account = %d, want 1 (old behavior kept)", n)
	}
	if n := countRows(t, app, `SELECT COUNT(*) FROM days_tracker_entries`); n != 2 {
		t.Fatalf("days_tracker_entries total = %d, want 2", n)
	}
}

// ---------------------------------------------------------------------------
// Static assets / page routes added with the v1.4 backend
// ---------------------------------------------------------------------------

func TestEmbeddedPagesAndAssetsRoutes(t *testing.T) {
	app, _ := newTestApp(t)
	h := app.routes()

	for _, tc := range []struct {
		path, contentType, cacheControl string
	}{
		{"/assets/app.css", "text/css", "no-cache"},
		{"/assets/app.js", "application/javascript", "no-cache"},
		{"/favicon.ico", "image/x-icon", ""},
		{"/hero-return", "text/html", ""},
		{"/history", "text/html", ""},
		{"/groups", "text/html", ""},
		{"/days-tracker", "text/html", ""},
	} {
		rec := doJSON(t, h, "GET", tc.path, "")
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s status = %d body=%q", tc.path, rec.Code, rec.Body.String())
			continue
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, tc.contentType) {
			t.Errorf("GET %s Content-Type = %q, want %q", tc.path, ct, tc.contentType)
		}
		if tc.cacheControl != "" && rec.Header().Get("Cache-Control") != tc.cacheControl {
			t.Errorf("GET %s Cache-Control = %q, want %q", tc.path, rec.Header().Get("Cache-Control"), tc.cacheControl)
		}
		if rec.Body.Len() == 0 {
			t.Errorf("GET %s returned an empty body", tc.path)
		}
	}
	// Missing assets must 404, not fall through to a page.
	if rec := doJSON(t, h, "GET", "/assets/definitely-not-here.js", ""); rec.Code != http.StatusNotFound {
		t.Errorf("GET missing asset status = %d, want 404", rec.Code)
	}
}
