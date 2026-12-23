package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// History API: strict pagination/date validation, incremental fields + all_total
// ---------------------------------------------------------------------------

func TestHistoryDataValidationAndFields(t *testing.T) {
	app, _ := newTestApp(t)
	h := app.routes()

	if _, err := app.db.Exec(`INSERT INTO records (account_name, quantity, timestamp, change) VALUES
		('甲', 100, '2026-12-19 23:59:59', 0),
		('甲', 250, '2026-12-20 00:00:00', 150),
		('乙', 80, '2026-12-20 23:59:59', -20),
		('甲', 300, '2026-12-21 00:00:00', 50)`); err != nil {
		t.Fatal(err)
	}

	rec := doJSON(t, h, "GET", "/api/history-data?page=1&per_page=2", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("history status = %d: %s", rec.Code, rec.Body.String())
	}
	obj := decodeJSONMap(t, rec)
	if got := mustNum(t, obj, "total"); got != 4 {
		t.Fatalf("total = %v, want 4", got)
	}
	if got := mustNum(t, obj, "all_total"); got != 4 {
		t.Fatalf("all_total = %v, want 4", got)
	}
	if !mustBool(t, obj, "has_next") {
		t.Fatalf("page 1 of 4 with per_page=2 should have next")
	}
	rows := mustArray(t, obj["data"], "data")
	if len(rows) != 2 {
		t.Fatalf("len(data) = %d, want 2", len(rows))
	}
	first := mustObject(t, rows[0], "first row")
	if got := mustNum(t, first, "change"); got != 50 {
		t.Fatalf("newest change = %v, want 50", got)
	}
	if _, ok := first["id"]; !ok {
		t.Fatalf("history row missing incremental id field: %v", first)
	}
	if got := mustNum(t, first, "quantity"); got != 300 {
		t.Fatalf("newest quantity = %v, want 300", got)
	}

	// Filtered request still returns the unfiltered all_total.
	rec = doJSON(t, h, "GET", "/api/history-data?date=2026-12-20", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("date filter status = %d: %s", rec.Code, rec.Body.String())
	}
	obj = decodeJSONMap(t, rec)
	if got := mustNum(t, obj, "total"); got != 2 {
		t.Fatalf("filtered total = %v, want 2", got)
	}
	if got := mustNum(t, obj, "all_total"); got != 4 {
		t.Fatalf("filtered all_total = %v, want 4", got)
	}

	// Invalid page/per_page/date values are rejected instead of silently
	// returning a wrong page or a LIKE-wildcard match of the whole table.
	for _, target := range []string{
		"/api/history-data?page=0",
		"/api/history-data?page=-1",
		"/api/history-data?page=1000001",
		"/api/history-data?page=abc",
		"/api/history-data?per_page=0",
		"/api/history-data?per_page=-1",
		"/api/history-data?per_page=101",
		"/api/history-data?date=%25",
		"/api/history-data?date=not-a-date",
	} {
		rec = doJSON(t, h, "GET", target, "")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400 (%s)", target, rec.Code, rec.Body.String())
		}
	}

	// Missing/empty params keep their defaults.
	rec = doJSON(t, h, "GET", "/api/history-data", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("default history request status = %d", rec.Code)
	}
	obj = decodeJSONMap(t, rec)
	if got := mustNum(t, obj, "per_page"); got != 20 {
		t.Fatalf("default per_page = %v, want 20", got)
	}
}

func TestHistoryAccountNamesIncludeRecordOnlyNames(t *testing.T) {
	app, _ := newTestApp(t)
	h := app.routes()
	seedAccount(t, app, "现有角色", "", nil, nil)
	if _, err := app.db.Exec(`INSERT INTO records (account_name, quantity, timestamp, change) VALUES ('旧记录角色', 1, '2026-12-20 12:00:00', 0)`); err != nil {
		t.Fatal(err)
	}
	rec := doJSON(t, h, "GET", "/api/account-names", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("account-names status = %d", rec.Code)
	}
	names := mustArray(t, decodeJSONAny(t, rec), "names")
	seen := map[string]bool{}
	for _, raw := range names {
		seen[fmt.Sprint(raw)] = true
	}
	if !seen["现有角色"] || !seen["旧记录角色"] {
		t.Fatalf("account names should be accounts ∪ records, got %v", names)
	}
}

// ---------------------------------------------------------------------------
// Groups: rename + member migration is atomic on the server
// ---------------------------------------------------------------------------

func TestGroupRenameCascadesInTransaction(t *testing.T) {
	app, _ := newTestApp(t)
	h := app.routes()
	rec := doJSON(t, h, "POST", "/api/groups", `{"name":"旧组","notes":"说明"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create group = %d: %s", rec.Code, rec.Body.String())
	}
	groupID := mustNum(t, decodeJSONMap(t, rec), "id")
	for _, name := range []string{"组员一", "组员二"} {
		rec = doJSON(t, h, "POST", "/api/accounts", fmt.Sprintf(`{"account_name":%q,"group_name":"旧组"}`, name))
		if rec.Code != http.StatusOK {
			t.Fatalf("seed account %s = %d: %s", name, rec.Code, rec.Body.String())
		}
	}

	rec = doJSON(t, h, "PUT", fmt.Sprintf("/api/groups/%.0f", groupID), `{"name":"新组","notes":"新说明"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("rename group = %d: %s", rec.Code, rec.Body.String())
	}
	obj := decodeJSONMap(t, rec)
	if got := mustNum(t, obj, "renamed_accounts"); got != 2 {
		t.Fatalf("renamed_accounts = %v, want 2", got)
	}
	var oldCount, newCount int
	if err := app.db.QueryRow(`SELECT COUNT(*) FROM accounts WHERE group_name = '旧组'`).Scan(&oldCount); err != nil {
		t.Fatal(err)
	}
	if err := app.db.QueryRow(`SELECT COUNT(*) FROM accounts WHERE group_name = '新组'`).Scan(&newCount); err != nil {
		t.Fatal(err)
	}
	if oldCount != 0 || newCount != 2 {
		t.Fatalf("after rename old=%d new=%d, want 0/2", oldCount, newCount)
	}

	// Force the accounts UPDATE to fail: the group name change must roll back.
	if _, err := app.db.Exec(`CREATE TRIGGER block_group_rename BEFORE UPDATE OF group_name ON accounts
		BEGIN SELECT RAISE(ABORT, 'blocked'); END`); err != nil {
		t.Fatal(err)
	}
	rec = doJSON(t, h, "PUT", fmt.Sprintf("/api/groups/%.0f", groupID), `{"name":"第三组","notes":""}`)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("rename with failing cascade = %d, want 500: %s", rec.Code, rec.Body.String())
	}
	var groupName string
	if err := app.db.QueryRow(`SELECT name FROM groups WHERE id = ?`, groupID).Scan(&groupName); err != nil {
		t.Fatal(err)
	}
	if groupName != "新组" {
		t.Fatalf("group name after failed cascade = %q, want rollback to 新组", groupName)
	}
}

func TestBulkUpdateReportsActualCount(t *testing.T) {
	app, _ := newTestApp(t)
	h := app.routes()
	seedAccount(t, app, "批量存在", "", nil, nil)
	rec := doJSON(t, h, "POST", "/api/accounts/bulk-update",
		`{"account_names":["批量存在","不存在"],"updates":{"group_name":"目标组"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("bulk-update = %d: %s", rec.Code, rec.Body.String())
	}
	obj := decodeJSONMap(t, rec)
	if got := mustNum(t, obj, "updated"); got != 1 {
		t.Fatalf("updated = %v, want 1", got)
	}
	if got := mustNum(t, obj, "requested"); got != 2 {
		t.Fatalf("requested = %v, want 2", got)
	}
}

// ---------------------------------------------------------------------------
// Days tracker: validation, atomic upsert, partial PATCH
// ---------------------------------------------------------------------------

func TestDaysTrackerValidationUpsertAndPatch(t *testing.T) {
	app, _ := newTestApp(t)
	h := app.routes()

	for _, body := range []string{
		`{"account_name":"   ","start_date":"2026-12-20"}`,
		`{"account_name":"角色","start_date":"not-a-date"}`,
		`{"account_name":"角色","start_date":"2026-12-20","notes":{"bad":true}}`,
		`{"account_name":"角色","start_date":"2026-12-20","notes":"` + strings.Repeat("很长", 101) + `"}`,
	} {
		rec := doJSON(t, h, "POST", "/api/days-tracker-entries", body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid days entry = %d, want 400: %s", rec.Code, rec.Body.String())
		}
	}

	rec := doJSON(t, h, "POST", "/api/days-tracker-entries", `{"account_name":"萌芽一号","start_date":"2026-12-20","notes":"旧备注"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid upsert = %d: %s", rec.Code, rec.Body.String())
	}
	var createdAt, firstNotes string
	if err := app.db.QueryRow(`SELECT created_at, notes FROM days_tracker_entries WHERE account_name = '萌芽一号'`).Scan(&createdAt, &firstNotes); err != nil {
		t.Fatal(err)
	}
	// Overwrite via POST keeps created_at.
	rec = doJSON(t, h, "POST", "/api/days-tracker-entries", `{"account_name":"萌芽一号","start_date":"2026-12-21","notes":"新备注"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("upsert again = %d: %s", rec.Code, rec.Body.String())
	}
	var createdAfter, notesAfter string
	if err := app.db.QueryRow(`SELECT created_at, notes FROM days_tracker_entries WHERE account_name = '萌芽一号'`).Scan(&createdAfter, &notesAfter); err != nil {
		t.Fatal(err)
	}
	if createdAfter != createdAt || notesAfter != "新备注" {
		t.Fatalf("upsert should keep created_at (%q→%q) and update notes (%q)", createdAt, createdAfter, notesAfter)
	}

	// PATCH only start_date must not clobber notes.
	rec = doJSON(t, h, "PATCH", "/api/days-tracker-entries/%E8%90%8C%E8%8A%BD%E4%B8%80%E5%8F%B7", `{"start_date":"2026-12-22"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch start_date = %d: %s", rec.Code, rec.Body.String())
	}
	var startAfter string
	if err := app.db.QueryRow(`SELECT start_date, notes FROM days_tracker_entries WHERE account_name = '萌芽一号'`).Scan(&startAfter, &notesAfter); err != nil {
		t.Fatal(err)
	}
	if startAfter != "2026-12-22" || notesAfter != "新备注" {
		t.Fatalf("after PATCH start_date=%q notes=%q, want 2026-12-22 / 新备注", startAfter, notesAfter)
	}

	for _, tc := range []struct {
		target string
		body   string
		want   int
	}{
		{"/api/days-tracker-entries/%E8%90%8C%E8%8A%BD%E4%B8%80%E5%8F%B7", `{"start_date":"bad"}`, http.StatusBadRequest},
		{"/api/days-tracker-entries/%E8%90%8C%E8%8A%BD%E4%B8%80%E5%8F%B7", `{"notes":1}`, http.StatusBadRequest},
		{"/api/days-tracker-entries/%E8%90%8C%E8%8A%BD%E4%B8%80%E5%8F%B7", `{}`, http.StatusBadRequest},
		{"/api/days-tracker-entries/no-such", `{"start_date":"2026-12-22"}`, http.StatusNotFound},
	} {
		rec = doJSON(t, h, "PATCH", tc.target, tc.body)
		if rec.Code != tc.want {
			t.Fatalf("PATCH %s %s = %d, want %d: %s", tc.target, tc.body, rec.Code, tc.want, rec.Body.String())
		}
	}
}

func TestEmbeddedPagesAndScripts(t *testing.T) {
	app, _ := newTestApp(t)
	h := app.routes()

	for _, target := range []string{
		"/assets/overview.js", "/assets/overview.css",
		"/assets/accounts.js", "/assets/accounts.css",
		"/assets/hero-combo.js", "/assets/hero-return.js", "/assets/hero-return.css",
		"/assets/groups.js", "/assets/days-tracker.js", "/assets/history.js",
	} {
		rec := doJSON(t, h, "GET", target, "")
		if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
			t.Fatalf("GET %s = %d (%d bytes)", target, rec.Code, rec.Body.Len())
		}
		if strings.HasSuffix(target, ".js") {
			if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
				t.Fatalf("GET %s Content-Type = %q", target, ct)
			}
		}
	}

	// 主面板：四项指标 + 紧凑的今日日程 / 萌芽摘要 + 两张走势图。
	rec := doJSON(t, h, "GET", "/", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, needle := range []string{
		"id=\"kpiGold\"", "id=\"kpiChange\"", "id=\"kpiBanned\"", "id=\"kpiHero\"",
		"id=\"goldChart\"", "id=\"changeChart\"", "id=\"rangeSwitch\"",
		"id=\"planMore\"", "id=\"dailyCountdown\"", "id=\"weeklyBossName\"",
		"id=\"allianceName\"", "id=\"sproutList\"", "id=\"sproutCount\"",
		"/assets/overview.js",
		"https://github.com/SunnyMelor/Gold-Bar-Butler",
	} {
		if !strings.Contains(body, needle) {
			t.Fatalf("dashboard.html missing %q", needle)
		}
	}
	for _, forbidden := range []string{
		"id=\"heroAlert\"", "id=\"comboPanel\"", "hero-combo.js", "id=\"accountTable\"",
		"data-action=\"hero-return\"", "id=\"startHeroSection\"",
		// The full role list belongs on /accounts; the main panel only keeps
		// the compact sprout summary.
		"id=\"rosterBody\"", "id=\"rosterFilters\"", "id=\"rosterSearch\"",
		"id=\"rosterTitle\"", "ov-role-grid", "data-filter=",
	} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("dashboard.html should not contain hero/account-list content %q", forbidden)
		}
	}

	// 角色列表：表格、文件夹、周常等保留；英雄回归 / 336 全部移出。
	rec = doJSON(t, h, "GET", "/accounts", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /accounts = %d", rec.Code)
	}
	body = rec.Body.String()
	for _, needle := range []string{
		"<h1 class=\"page-title\">角色列表</h1>", "id=\"accountTable\"", "id=\"folderBar\"",
		"id=\"searchInput\"", "id=\"completeAllBtn\"", "/assets/accounts.js", "/assets/accounts.css",
	} {
		if !strings.Contains(body, needle) {
			t.Fatalf("accounts.html missing %q", needle)
		}
	}
	for _, forbidden := range []string{
		"hero-combo.js", "hero-return.js", "id=\"heroAlert\"", "id=\"comboPanel\"",
		"data-action=\"hero-return\"", "卡英雄回归", "卡回归", "英雄回归", "336",
	} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("accounts.html should not contain hero content %q", forbidden)
		}
	}

	// 英雄回归：所有英雄回归功能（卡点提醒、开始追踪、3+3+6 计划）集中在这里。
	rec = doJSON(t, h, "GET", "/hero-return", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /hero-return = %d", rec.Code)
	}
	body = rec.Body.String()
	for _, needle := range []string{
		"/assets/hero-combo.js", "/assets/hero-return.js", "id=\"comboToggle\"", "id=\"comboBody\"",
		"aria-controls=\"comboBody\"", "id=\"heroAlertToggle\"", "id=\"startHeroSection\"",
		"id=\"startSearch\"", "id=\"heroContent\"", "id=\"kpiCombo\"",
	} {
		if !strings.Contains(body, needle) {
			t.Fatalf("hero-return.html missing %q", needle)
		}
	}
	if strings.Contains(body, "id=\"accountTable\"") {
		t.Fatalf("hero-return.html should not contain the account table")
	}
}
