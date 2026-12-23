package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func taskState(t *testing.T, app *App, name string) map[string]bool {
	t.Helper()
	acc := accountByName(t, app, name)
	if acc.Tasks == nil {
		t.Fatalf("account %s has nil tasks map", name)
	}
	return acc.Tasks
}

// wantTaskFlags checks the tasks map (missing keys mean false) and that the
// legacy flat weekly_* fields mirror the four default tasks.
func wantTaskFlags(t *testing.T, app *App, name string, want map[string]bool) {
	t.Helper()
	acc := accountByName(t, app, name)
	for _, key := range []string{"fishing", "boss", "alliance", "points"} {
		got := acc.Tasks[key]
		if got != want[key] {
			t.Fatalf("%s tasks[%s] = %v, want %v (all=%v)", name, key, got, want[key], acc.Tasks)
		}
	}
	if acc.WeeklyFishingDone != want["fishing"] || acc.WeeklyBossDone != want["boss"] ||
		acc.WeeklyAllianceDone != want["alliance"] || acc.WeeklyPointsDone != want["points"] {
		t.Fatalf("%s legacy weekly flags do not mirror tasks: %+v vs %v", name, acc, want)
	}
}

func resetAllTaskFlags(t *testing.T, app *App) {
	t.Helper()
	if _, err := app.db.Exec(`UPDATE accounts SET weekly_fishing_done = 0, weekly_boss_done = 0,
        weekly_alliance_done = 0, weekly_points_done = 0`); err != nil {
		t.Fatalf("reset task flags: %v", err)
	}
}

func taskKeysFromResponse(t *testing.T, body map[string]any) []string {
	t.Helper()
	arr := mustArray(t, body["task_keys"], "task_keys")
	out := make([]string, len(arr))
	for i, raw := range arr {
		s, ok := raw.(string)
		if !ok {
			t.Fatalf("task_keys[%d] = %T, want string", i, raw)
		}
		out[i] = s
	}
	return out
}

func TestTaskRegistryDefaultsAndMeta(t *testing.T) {
	wantDefs := []TaskDefinition{
		{Key: "fishing", Field: "weekly_fishing_done", Label: "钓鱼", Icon: "fish", Color: "#3d9fd1"},
		{Key: "boss", Field: "weekly_boss_done", Label: "周本", Icon: "swords", Color: "#7f5af0"},
		{Key: "alliance", Field: "weekly_alliance_done", Label: "联盟行动", Icon: "users", Color: "#e45858"},
		{Key: "points", Field: "weekly_points_done", Label: "周积分", Icon: "star", Color: "#2cb67d"},
	}
	if len(taskDefinitions) != len(wantDefs) {
		t.Fatalf("taskDefinitions len = %d, want %d", len(taskDefinitions), len(wantDefs))
	}
	for i, want := range wantDefs {
		if taskDefinitions[i] != want {
			t.Errorf("taskDefinitions[%d] = %+v, want %+v", i, taskDefinitions[i], want)
		}
	}
	for _, want := range wantDefs {
		byKey, ok := taskByKey(want.Key)
		if !ok || byKey != want {
			t.Errorf("taskByKey(%q) = %+v, %v", want.Key, byKey, ok)
		}
		byField, ok := taskByField(want.Field)
		if !ok || byField != want {
			t.Errorf("taskByField(%q) = %+v, %v", want.Field, byField, ok)
		}
	}
	if _, ok := taskByKey("no-such-task"); ok {
		t.Error("taskByKey accepted an unknown key")
	}
	if _, ok := taskByField("no_such_field"); ok {
		t.Error("taskByField accepted an unknown field")
	}

	app, _ := newTestApp(t)
	h := app.routes()
	rec := doJSON(t, h, "GET", "/api/meta", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/meta status=%d body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("meta content-type = %q", ct)
	}
	body := decodeJSONMap(t, rec)
	assertKeys(t, body, "version", "tasks", "hero_return_days", "nav")
	if mustStr(t, body, "version") != "1.5.0-go" {
		t.Fatalf("version = %q", mustStr(t, body, "version"))
	}
	if appVersion != "1.5.0-go" {
		t.Fatalf("appVersion = %q, want 1.5.0-go", appVersion)
	}
	if mustInt(t, body, "hero_return_days") != HeroReturnDays || HeroReturnDays != 15 {
		t.Fatalf("hero_return_days = %v, HeroReturnDays=%d", body["hero_return_days"], HeroReturnDays)
	}

	tasksArr := mustArray(t, body["tasks"], "tasks")
	if len(tasksArr) != 4 {
		t.Fatalf("meta tasks len = %d, want 4", len(tasksArr))
	}
	for i, want := range wantDefs {
		got := mustObject(t, tasksArr[i], fmt.Sprintf("tasks[%d]", i))
		assertKeys(t, got, "key", "field", "label", "icon", "color")
		if mustStr(t, got, "key") != want.Key || mustStr(t, got, "field") != want.Field ||
			mustStr(t, got, "label") != want.Label || mustStr(t, got, "icon") != want.Icon ||
			mustStr(t, got, "color") != want.Color {
			t.Fatalf("meta task[%d] = %v, want %+v", i, got, want)
		}
	}

	navArr := mustArray(t, body["nav"], "nav")
	wantNav := []NavItem{
		{Key: "dashboard", Href: "/", Label: "主面板", Icon: "dashboard"},
		{Key: "accounts", Href: "/accounts", Label: "角色列表", Icon: "users"},
		{Key: "hero-return", Href: "/hero-return", Label: "英雄回归", Icon: "heart"},
		{Key: "history", Href: "/history", Label: "历史记录", Icon: "history"},
		{Key: "groups", Href: "/groups", Label: "分组管理", Icon: "folder"},
		{Key: "days-tracker", Href: "/days-tracker", Label: "萌芽计划", Icon: "sprout"},
	}
	if len(navArr) != len(wantNav) {
		t.Fatalf("meta nav len = %d, want %d", len(navArr), len(wantNav))
	}
	for i, want := range wantNav {
		got := mustObject(t, navArr[i], fmt.Sprintf("nav[%d]", i))
		assertKeys(t, got, "key", "href", "label", "icon")
		item := NavItem{Key: mustStr(t, got, "key"), Href: mustStr(t, got, "href"),
			Label: mustStr(t, got, "label"), Icon: mustStr(t, got, "icon")}
		if item != want {
			t.Fatalf("nav[%d] = %+v, want %+v", i, item, want)
		}
	}
}

func TestTasksCompleteEndpoint(t *testing.T) {
	app, _ := newTestApp(t)
	h := app.routes()
	ctx := context.Background()

	createAccount := func(name, group, notes string) {
		t.Helper()
		body := fmt.Sprintf(`{"account_name":%q,"group_name":%q,"notes":%q}`, name, group, notes)
		rec := doJSON(t, h, "POST", "/api/accounts", body)
		if rec.Code != http.StatusOK {
			t.Fatalf("create %s: status=%d body=%s", name, rec.Code, rec.Body.String())
		}
	}
	createAccount("角色A", "分组一", "备注A")
	createAccount("角色B", "分组二", "备注B")
	createAccount("角色C", "", "")
	createAccount("封禁角色", "分组封", "备注封")

	// Track 角色A via a real report so we can prove tasks/complete does not
	// touch last_gold_at.
	if _, _, err := app.applyRecord(ctx, "角色A", 321, "角色A -  - 学神附体 - 明日之后"); err != nil {
		t.Fatal(err)
	}
	lastGoldBefore := accountLastGold(t, app, "角色A")
	if !lastGoldBefore.Valid {
		t.Fatal("applyRecord did not set last_gold_at")
	}
	// Ban 封禁角色 for three days (future).
	bannedUntil := nowBeijing().Add(72 * time.Hour).Format(timeLayout)
	if _, err := app.db.Exec(`UPDATE accounts SET banned_until = ? WHERE account_name = '封禁角色'`, bannedUntil); err != nil {
		t.Fatal(err)
	}
	// Seed this week's auto-reset log so GET /api/accounts never resets the
	// flags we are about to assert on.
	if reset, err := app.checkAndAutoReset(ctx); err != nil || !reset {
		t.Fatalf("seed auto reset = %v, %v", reset, err)
	}

	allKeys := []string{"fishing", "boss", "alliance", "points"}
	allTrue := map[string]bool{"fishing": true, "boss": true, "alliance": true, "points": true}
	allFalse := map[string]bool{}

	assertComplete := func(rec *httptest.ResponseRecorder, wantUpdated int64, wantKeys []string) map[string]any {
		t.Helper()
		if rec.Code != http.StatusOK {
			t.Fatalf("tasks/complete status=%d body=%s", rec.Code, rec.Body.String())
		}
		body := decodeJSONMap(t, rec)
		assertKeys(t, body, "success", "updated", "task_keys", "auto_recorded", "message")
		if !mustBool(t, body, "success") {
			t.Fatalf("success = false: %v", body)
		}
		if got := mustInt(t, body, "updated"); got != wantUpdated {
			t.Fatalf("updated = %d, want %d (body=%v)", got, wantUpdated, body)
		}
		if got := taskKeysFromResponse(t, body); !reflect.DeepEqual(got, wantKeys) {
			t.Fatalf("task_keys = %v, want %v", got, wantKeys)
		}
		wantMsg := fmt.Sprintf("已为 %d 个角色完成周常任务", wantUpdated)
		if got := mustStr(t, body, "message"); got != wantMsg {
			t.Fatalf("message = %q, want %q", got, wantMsg)
		}
		if auto := mustArray(t, body["auto_recorded"], "auto_recorded"); len(auto) != 0 {
			t.Fatalf("auto_recorded = %v, want empty for non-hero-return accounts", auto)
		}
		return body
	}

	// 1. Omitted body -> all tasks, every unbanned account.
	assertComplete(doJSON(t, h, "POST", "/api/tasks/complete", ""), 3, allKeys)
	for _, name := range []string{"角色A", "角色B", "角色C"} {
		wantTaskFlags(t, app, name, allTrue)
	}
	wantTaskFlags(t, app, "封禁角色", allFalse)
	if accountLastGold(t, app, "角色A") != lastGoldBefore {
		t.Fatal("tasks/complete changed last_gold_at")
	}
	// Repeating the call still reports the matched accounts (UPDATE touches
	// updated_at even when the flags are already 1).
	assertComplete(doJSON(t, h, "POST", "/api/tasks/complete", ""), 3, allKeys)

	// 2. "{}" behaves like an omitted body.
	resetAllTaskFlags(t, app)
	assertComplete(doJSON(t, h, "POST", "/api/tasks/complete", "{}"), 3, allKeys)
	wantTaskFlags(t, app, "角色A", allTrue)

	// 3. Specified account and task only.
	resetAllTaskFlags(t, app)
	assertComplete(doJSON(t, h, "POST", "/api/tasks/complete",
		`{"account_names":["角色A"],"task_keys":["fishing"]}`), 1, []string{"fishing"})
	wantTaskFlags(t, app, "角色A", map[string]bool{"fishing": true})
	wantTaskFlags(t, app, "角色B", allFalse)
	wantTaskFlags(t, app, "角色C", allFalse)
	wantTaskFlags(t, app, "封禁角色", allFalse)

	// 4. Nonexistent names are ignored; banned accounts never count.
	resetAllTaskFlags(t, app)
	assertComplete(doJSON(t, h, "POST", "/api/tasks/complete",
		`{"account_names":["角色A","不存在"],"task_keys":["boss"]}`), 1, []string{"boss"})
	wantTaskFlags(t, app, "角色A", map[string]bool{"boss": true})
	wantTaskFlags(t, app, "角色B", allFalse)

	// 5. Unknown task key -> exact 400 error and no partial update.
	resetAllTaskFlags(t, app)
	rec := doJSON(t, h, "POST", "/api/tasks/complete", `{"task_keys":["boss","nope"]}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown key status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
	}
	errBody := decodeJSONMap(t, rec)
	assertKeys(t, errBody, "error")
	if got := mustStr(t, errBody, "error"); got != "未知的任务类型: nope" {
		t.Fatalf("unknown key error = %q", got)
	}
	for _, name := range []string{"角色A", "角色B", "角色C", "封禁角色"} {
		wantTaskFlags(t, app, name, allFalse)
	}

	// 6. Explicit empty arrays mean "all tasks for all unbanned accounts".
	assertComplete(doJSON(t, h, "POST", "/api/tasks/complete",
		`{"account_names":[],"task_keys":[]}`), 3, allKeys)
	for _, name := range []string{"角色A", "角色B", "角色C"} {
		wantTaskFlags(t, app, name, allTrue)
	}
	wantTaskFlags(t, app, "封禁角色", allFalse)

	// 7. Only nonexistent accounts -> success with updated 0.
	resetAllTaskFlags(t, app)
	assertComplete(doJSON(t, h, "POST", "/api/tasks/complete", `{"account_names":["不存在"]}`), 0, allKeys)
	for _, name := range []string{"角色A", "角色B", "角色C"} {
		wantTaskFlags(t, app, name, allFalse)
	}

	// 8. Only a banned account -> success with updated 0 and untouched flags.
	assertComplete(doJSON(t, h, "POST", "/api/tasks/complete", `{"account_names":["封禁角色"]}`), 0, allKeys)
	wantTaskFlags(t, app, "封禁角色", allFalse)

	// 9. Duplicate task keys are de-duplicated; order of the request is kept.
	resetAllTaskFlags(t, app)
	assertComplete(doJSON(t, h, "POST", "/api/tasks/complete",
		`{"account_names":["角色B"],"task_keys":["points","points","boss"]}`), 1, []string{"points", "boss"})
	wantTaskFlags(t, app, "角色B", map[string]bool{"points": true, "boss": true})
	wantTaskFlags(t, app, "角色A", allFalse)

	// 10. Invalid field types / malformed JSON -> 400 without side effects.
	for _, bad := range []string{
		`{"task_keys":"fishing"}`,
		`{"account_names":"角色B"}`,
		`{"task_keys":[1,2]}`,
		`{`,
	} {
		rec = doJSON(t, h, "POST", "/api/tasks/complete", bad)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("body %q status = %d, want 400 (body=%s)", bad, rec.Code, rec.Body.String())
		}
	}
	wantTaskFlags(t, app, "角色B", map[string]bool{"points": true, "boss": true})

	// 11. The legacy single-field POST toggles one task and leaves the rest
	//     (plus group/notes) alone.  The tasks map alias is accepted too.
	rec = doJSON(t, h, "POST", "/api/accounts", `{"account_name":"角色B","weekly_points_done":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("single-field uncomplete status=%d body=%s", rec.Code, rec.Body.String())
	}
	wantTaskFlags(t, app, "角色B", map[string]bool{"boss": true})
	rec = doJSON(t, h, "POST", "/api/accounts", `{"account_name":"角色B","tasks":{"alliance":true,"boss":false,"bogus":true}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("tasks alias update status=%d body=%s", rec.Code, rec.Body.String())
	}
	wantTaskFlags(t, app, "角色B", map[string]bool{"alliance": true})
	accB := accountByName(t, app, "角色B")
	if accB.GroupName != "分组二" || accB.Notes != "备注B" {
		t.Fatalf("task toggles cleared group/notes: %+v", accB)
	}

	// 12. Literal null body also counts as "{}" (all tasks, all unbanned).
	rec = doJSON(t, h, "POST", "/api/tasks/complete", "null")
	assertComplete(rec, 3, allKeys)
	for _, name := range []string{"角色A", "角色B", "角色C"} {
		wantTaskFlags(t, app, name, allTrue)
	}

	// 13. GET /api/accounts exposes the tasks map and the legacy fields; the
	//     completed flags survive (auto reset already recorded this week).
	rec = doJSON(t, h, "GET", "/api/accounts", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/accounts status=%d body=%s", rec.Code, rec.Body.String())
	}
	accountsArr := mustArray(t, decodeJSONAny(t, rec), "accounts")
	byName := map[string]map[string]any{}
	for _, raw := range accountsArr {
		m := mustObject(t, raw, "account")
		byName[mustStr(t, m, "account_name")] = m
	}
	for _, name := range []string{"角色A", "角色B", "角色C"} {
		m := byName[name]
		if m == nil {
			t.Fatalf("GET /api/accounts missing %s", name)
		}
		tasks := mustObject(t, m["tasks"], name+".tasks")
		assertKeys(t, tasks, "fishing", "boss", "alliance", "points")
		for _, key := range allKeys {
			if !mustBool(t, tasks, key) {
				t.Fatalf("%s tasks[%s] = false after completion", name, key)
			}
		}
		if !mustBool(t, m, "weekly_fishing_done") || !mustBool(t, m, "weekly_boss_done") ||
			!mustBool(t, m, "weekly_alliance_done") || !mustBool(t, m, "weekly_points_done") {
			t.Fatalf("%s legacy weekly fields not true: %v", name, m)
		}
	}
	bannedTasks := mustObject(t, byName["封禁角色"]["tasks"], "封禁角色.tasks")
	for _, key := range allKeys {
		if mustBool(t, bannedTasks, key) {
			t.Fatalf("banned account tasks[%s] = true", key)
		}
	}
	if n := countRows(t, app, `SELECT COUNT(*) FROM auto_reset_log`); n != 1 {
		t.Fatalf("tasks/complete or GET /api/accounts created auto_reset_log rows: %d", n)
	}
	if accountLastGold(t, app, "角色A") != lastGoldBefore {
		t.Fatal("last_gold_at changed after the full task flow")
	}
}

func TestTaskRegistryAutoMigrationAndReset(t *testing.T) {
	app, _ := newTestApp(t)
	h := app.routes()
	ctx := context.Background()

	// Create an account while the registry still has 4 tasks.
	rec := doJSON(t, h, "POST", "/api/accounts", `{"account_name":"扩展角色","group_name":"g","notes":"n"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("create 扩展角色: %d %s", rec.Code, rec.Body.String())
	}

	oldDefs := append([]TaskDefinition(nil), taskDefinitions...)
	defer func() { taskDefinitions = oldDefs }()
	taskDefinitions = append(taskDefinitions, TaskDefinition{
		Key: "guild", Field: "weekly_guild_done", Label: "公会任务", Icon: "users", Color: "#123456", Description: "自动迁移测试",
	})

	// initDatabase adds the missing column (running twice is fine).
	for i := 0; i < 2; i++ {
		if err := app.initDatabase(ctx); err != nil {
			t.Fatalf("initDatabase #%d with extended registry: %v", i+1, err)
		}
	}
	exists, err := app.columnExists(ctx, "accounts", "weekly_guild_done")
	if err != nil || !exists {
		t.Fatalf("weekly_guild_done column missing after registry migration (ok=%v err=%v)", exists, err)
	}

	// Existing account reports the new task as false (column default 0).
	acc := accountByName(t, app, "扩展角色")
	if len(acc.Tasks) != 5 {
		t.Fatalf("tasks map after registry extension = %v (len %d), want 5 keys", acc.Tasks, len(acc.Tasks))
	}
	if v, present := acc.Tasks["guild"]; !present || v {
		t.Fatalf("existing account guild task = %v (present=%v), want false", v, present)
	}
	if _, ok := acc.Tasks["fishing"]; !ok {
		t.Fatalf("existing tasks missing after extension: %v", acc.Tasks)
	}

	// /api/meta reflects the extended registry.
	meta := decodeJSONMap(t, doJSON(t, h, "GET", "/api/meta", ""))
	if got := len(mustArray(t, meta["tasks"], "meta.tasks")); got != 5 {
		t.Fatalf("meta tasks len = %d, want 5", got)
	}

	// Complete the custom task via the normal endpoint.
	rec = doJSON(t, h, "POST", "/api/tasks/complete", `{"task_keys":["guild"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("complete custom task status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := mustInt(t, decodeJSONMap(t, rec), "updated"); got != 1 {
		t.Fatalf("complete custom task updated = %d, want 1", got)
	}
	acc = accountByName(t, app, "扩展角色")
	if !acc.Tasks["guild"] || acc.WeeklyFishingDone {
		t.Fatalf("custom task completion state = %v", acc.Tasks)
	}

	// A brand-new account accepts the custom column via the tasks map alias.
	rec = doJSON(t, h, "POST", "/api/accounts", `{"account_name":"扩展新角色","tasks":{"guild":true}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("create 扩展新角色: %d %s", rec.Code, rec.Body.String())
	}
	acc = accountByName(t, app, "扩展新角色")
	if len(acc.Tasks) != 5 || !acc.Tasks["guild"] || acc.Tasks["fishing"] {
		t.Fatalf("new account custom task state = %v", acc.Tasks)
	}

	// Weekly auto reset is generated from the registry and resets the custom
	// column together with the legacy four.
	if _, err := app.db.Exec(`UPDATE accounts SET weekly_fishing_done = 1 WHERE account_name = '扩展角色'`); err != nil {
		t.Fatal(err)
	}
	if _, err := app.db.Exec(`DELETE FROM auto_reset_log`); err != nil {
		t.Fatal(err)
	}
	reset, err := app.checkAndAutoReset(ctx)
	if err != nil || !reset {
		t.Fatalf("checkAndAutoReset with extended registry = %v, %v", reset, err)
	}
	acc = accountByName(t, app, "扩展角色")
	if acc.Tasks["guild"] || acc.WeeklyFishingDone {
		t.Fatalf("custom/legacy task not reset dynamically: %v", acc.Tasks)
	}
	acc = accountByName(t, app, "扩展新角色")
	if acc.Tasks["guild"] {
		t.Fatalf("custom task not reset for second account: %v", acc.Tasks)
	}
}
