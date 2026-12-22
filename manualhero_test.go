package main

import (
	"context"
	"database/sql"
	"net/http"
	"strings"
	"testing"
)

func manualAccount(t *testing.T, h http.Handler, name string) map[string]any {
	t.Helper()
	rec := doJSON(t, h, "GET", "/api/accounts", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/accounts = %d: %s", rec.Code, rec.Body.String())
	}
	arr := mustArray(t, decodeJSONAny(t, rec), "accounts")
	for _, item := range arr {
		m := mustObject(t, item, "account")
		if s, _ := m["account_name"].(string); s == name {
			return m
		}
	}
	t.Fatalf("account %q not found", name)
	return nil
}

func startedAtOf(t *testing.T, acc map[string]any) string {
	t.Helper()
	v, ok := acc["hero_return_started_at"]
	if !ok {
		t.Fatalf("hero_return_started_at missing from account payload: %v", acc)
	}
	if v == nil {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		t.Fatalf("hero_return_started_at: want string or null, got %T (%v)", v, v)
	}
	return s
}

func TestManualHeroReturnStartStopAndPersistence(t *testing.T) {
	app, _ := newTestApp(t)
	h := app.routes()
	ctx := context.Background()
	if _, _, err := app.applyRecord(ctx, "手动角色", 1234, "手动角色 -  - 测试服 - 明日之后"); err != nil {
		t.Fatalf("seed record: %v", err)
	}
	if got := startedAtOf(t, manualAccount(t, h, "手动角色")); got != "" {
		t.Fatalf("new account should not be manually tracking, got %q", got)
	}

	rec := doJSON(t, h, "POST", "/api/hero-return/manual", `{"account_name":"手动角色","action":"start"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("start = %d: %s", rec.Code, rec.Body.String())
	}
	body := decodeJSONMap(t, rec)
	if ok, _ := body["success"].(bool); !ok {
		t.Fatalf("start success = %v", body["success"])
	}
	if got := mustStr(t, body, "account_name"); got != "手动角色" {
		t.Fatalf("account_name = %q", got)
	}
	started := mustStr(t, body, "started_at")
	if started == "" {
		t.Fatal("started_at is empty after start")
	}
	if mustNum(t, body, "offline_days") != 15 || mustNum(t, body, "active_days") != 7 {
		t.Fatalf("duration fields = %v / %v", body["offline_days"], body["active_days"])
	}
	if got := startedAtOf(t, manualAccount(t, h, "手动角色")); got != started {
		t.Fatalf("GET accounts started_at = %q, want %q", got, started)
	}
	// dashboard-state must expose the same field so the main panel can render
	// the highlight without another request.
	rec = doJSON(t, h, "GET", "/api/dashboard-state", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("dashboard-state = %d", rec.Code)
	}
	state := decodeJSONMap(t, rec)
	stateAccounts := mustArray(t, state["accounts"], "state.accounts")
	if len(stateAccounts) != 1 || mustStr(t, mustObject(t, stateAccounts[0], "state account"), "hero_return_started_at") != started {
		t.Fatalf("dashboard-state account does not carry hero_return_started_at: %v", stateAccounts)
	}

	// A second start (double click) keeps the original start time.
	oldStart := "2026-12-01 03:04:05"
	if _, err := app.db.ExecContext(ctx, "UPDATE accounts SET hero_return_started_at = ? WHERE account_name = ?", oldStart, "手动角色"); err != nil {
		t.Fatal(err)
	}
	rec = doJSON(t, h, "POST", "/api/hero-return/manual", `{"account_name":"手动角色","action":"start"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("second start = %d: %s", rec.Code, rec.Body.String())
	}
	if got := mustStr(t, decodeJSONMap(t, rec), "started_at"); got != oldStart {
		t.Fatalf("second start reset timer: got %q, want %q", got, oldStart)
	}

	// Normal record / note / task / group updates must not touch the manual
	// timer (the old automatic recognition-based mechanism is no longer wired
	// to this field).
	if _, _, err := app.applyRecord(ctx, "手动角色", 1300, "手动角色 -  - 测试服 - 明日之后"); err != nil {
		t.Fatal(err)
	}
	doJSON(t, h, "POST", "/api/accounts", `{"account_name":"手动角色","notes":"测试账号"}`)
	doJSON(t, h, "POST", "/api/tasks/complete", `{"account_names":["手动角色"]}`)
	doJSON(t, h, "POST", "/api/accounts", `{"account_name":"手动角色","group_name":"测试组"}`)
	if got := startedAtOf(t, manualAccount(t, h, "手动角色")); got != oldStart {
		t.Fatalf("manual timer changed by normal updates: got %q, want %q", got, oldStart)
	}

	rec = doJSON(t, h, "POST", "/api/hero-return/manual", `{"account_name":"手动角色","action":"stop"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("stop = %d: %s", rec.Code, rec.Body.String())
	}
	stopBody := decodeJSONMap(t, rec)
	if v, ok := stopBody["started_at"]; !ok || v != nil {
		t.Fatalf("stop started_at = %v (ok=%v), want null", v, ok)
	}
	if got := startedAtOf(t, manualAccount(t, h, "手动角色")); got != "" {
		t.Fatalf("started_at after stop = %q, want empty", got)
	}
	var ns sql.NullString
	if err := app.db.QueryRowContext(ctx, "SELECT hero_return_started_at FROM accounts WHERE account_name = ?", "手动角色").Scan(&ns); err != nil {
		t.Fatal(err)
	}
	if ns.Valid {
		t.Fatalf("DB hero_return_started_at after stop = %q, want NULL", ns.String)
	}
	// Stopping an inactive account is idempotent.
	rec = doJSON(t, h, "POST", "/api/hero-return/manual", `{"account_name":"手动角色","action":"stop"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("second stop = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestManualHeroReturnValidation(t *testing.T) {
	app, _ := newTestApp(t)
	h := app.routes()
	ctx := context.Background()
	if _, _, err := app.applyRecord(ctx, "校验角色", 10, "校验角色 - S - 明日之后"); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, body string
		want       int
	}{
		{"malformed", `{`, http.StatusBadRequest},
		{"empty", ``, http.StatusBadRequest},
		{"missing account", `{"action":"start"}`, http.StatusBadRequest},
		{"empty account", `{"account_name":"  ","action":"start"}`, http.StatusBadRequest},
		{"missing action", `{"account_name":"校验角色"}`, http.StatusBadRequest},
		{"bad action", `{"account_name":"校验角色","action":"pause"}`, http.StatusBadRequest},
		{"unknown account", `{"account_name":"不存在","action":"start"}`, http.StatusNotFound},
	}
	for _, tc := range cases {
		rec := doJSON(t, h, "POST", "/api/hero-return/manual", tc.body)
		if rec.Code != tc.want {
			t.Errorf("%s: status = %d, want %d (%s)", tc.name, rec.Code, tc.want, rec.Body.String())
		}
	}
	// Failed calls must not have created/started anything.
	if got := startedAtOf(t, manualAccount(t, h, "校验角色")); got != "" {
		t.Fatalf("validation failure changed state: started_at = %q", got)
	}
}

func TestManualHeroReturnProtectedFromGenericUpdates(t *testing.T) {
	app, _ := newTestApp(t)
	h := app.routes()
	ctx := context.Background()
	if _, _, err := app.applyRecord(ctx, "保护角色", 100, "保护角色 - S - 明日之后"); err != nil {
		t.Fatal(err)
	}
	// Starting via POST /api/accounts with the field is ignored on a new
	// account too (new-account path only reads fixed fields).
	doJSON(t, h, "POST", "/api/hero-return/manual", `{"account_name":"保护角色","action":"start"}`)
	orig := startedAtOf(t, manualAccount(t, h, "保护角色"))
	if orig == "" {
		t.Fatal("setup: start failed")
	}
	// Direct generic update with the special field must be ignored; notes
	// should still be written.
	doJSON(t, h, "POST", "/api/accounts", `{"account_name":"保护角色","notes":"保留账号","hero_return_started_at":"2000-01-01 00:00:00"}`)
	acc := manualAccount(t, h, "保护角色")
	if got := startedAtOf(t, acc); got != orig {
		t.Fatalf("POST /api/accounts changed hero_return_started_at: got %q, want %q", got, orig)
	}
	if mustStr(t, acc, "notes") != "保留账号" {
		t.Fatalf("notes not saved: %v", acc["notes"])
	}
	// Bulk updates must ignore it as well (both clearing and overwriting).
	rec := doJSON(t, h, "POST", "/api/accounts/bulk-update", `{"account_names":["保护角色"],"updates":{"hero_return_started_at":null,"notes":"批量账号"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("bulk-update = %d: %s", rec.Code, rec.Body.String())
	}
	acc = manualAccount(t, h, "保护角色")
	if got := startedAtOf(t, acc); got != orig {
		t.Fatalf("bulk-update changed hero_return_started_at: got %q, want %q", got, orig)
	}
	if mustStr(t, acc, "notes") != "批量账号" {
		t.Fatalf("bulk notes not saved: %v", acc["notes"])
	}
	// Once stopped, generic updates cannot turn the manual timer back on.
	doJSON(t, h, "POST", "/api/hero-return/manual", `{"account_name":"保护角色","action":"stop"}`)
	doJSON(t, h, "POST", "/api/accounts", `{"account_name":"保护角色","hero_return_started_at":"2020-01-01 00:00:00"}`)
	if got := startedAtOf(t, manualAccount(t, h, "保护角色")); got != "" {
		t.Fatalf("POST /api/accounts restarted manual timer: %q", got)
	}
	// New account payload containing the special field must not start it.
	rec = doJSON(t, h, "POST", "/api/accounts", `{"account_name":"新保护角色","hero_return_started_at":"2020-01-01 00:00:00"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("create account = %d: %s", rec.Code, rec.Body.String())
	}
	if got := startedAtOf(t, manualAccount(t, h, "新保护角色")); got != "" {
		t.Fatalf("new account started manual timer via generic API: %q", got)
	}
}

func TestManualHeroReturnRouteIsPostOnly(t *testing.T) {
	app, _ := newTestApp(t)
	h := app.routes()
	req := doJSON(t, h, "GET", "/api/hero-return/manual", "")
	if req.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /api/hero-return/manual = %d, want 405 (body=%s)", req.Code, strings.TrimSpace(req.Body.String()))
	}
}
