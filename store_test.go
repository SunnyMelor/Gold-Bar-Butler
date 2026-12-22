package main

import (
	"context"
	"database/sql"
	"encoding/csv"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

func newTestApp(t *testing.T) (*App, string) {
	t.Helper()
	dir := t.TempDir()
	logger := newLogger("test", dir, false)
	app, err := newApp(dir, filepath.Join(dir, "records.db"), 0, logger)
	if err != nil {
		t.Fatalf("newApp: %v", err)
	}
	t.Cleanup(app.close)
	return app, dir
}

func countRows(t *testing.T, app *App, query string, args ...any) int {
	t.Helper()
	var n int
	if err := app.db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return n
}

func TestRecordDedupAndChange(t *testing.T) {
	app, _ := newTestApp(t)
	ctx := context.Background()

	update, changed, err := app.applyRecord(ctx, "测试角色", 100, "测试角色 - S - 明日之后")
	if err != nil || !changed {
		t.Fatalf("first record: changed=%v err=%v", changed, err)
	}
	if update.NewChange != 0 || update.NewQuantity != 100 {
		t.Fatalf("first record payload = %+v", update)
	}
	var firstChange int64
	if err := app.db.QueryRow("SELECT change FROM records WHERE account_name = '测试角色'").Scan(&firstChange); err != nil {
		t.Fatal(err)
	}
	if firstChange != 0 {
		t.Fatalf("first record change = %d, want 0", firstChange)
	}
	if n := countRows(t, app, "SELECT COUNT(*) FROM records WHERE account_name = ?", "测试角色"); n != 1 {
		t.Fatalf("record count after first = %d", n)
	}

	// Same quantity: no record insert, but window_title/updated_at refresh.
	update, changed, err = app.applyRecord(ctx, "测试角色", 100, "测试角色 -  - 新服务器 - 明日之后")
	if err != nil || changed {
		t.Fatalf("same record: changed=%v err=%v", changed, err)
	}
	if n := countRows(t, app, "SELECT COUNT(*) FROM records WHERE account_name = ?", "测试角色"); n != 1 {
		t.Fatalf("record count after dedup = %d", n)
	}
	if update.NewChange != 0 {
		t.Fatalf("same record new_change = %d", update.NewChange)
	}
	var title string
	if err := app.db.QueryRow("SELECT window_title FROM accounts WHERE account_name = '测试角色'").Scan(&title); err != nil {
		t.Fatal(err)
	}
	if title != "测试角色 -  - 新服务器 - 明日之后" {
		t.Fatalf("window title after dedup = %q", title)
	}

	// Quantity changed: append a record with delta as change.
	update, changed, err = app.applyRecord(ctx, "测试角色", 250, "测试角色 -  - 学神附体 - 明日之后")
	if err != nil || !changed {
		t.Fatalf("increased record: changed=%v err=%v", changed, err)
	}
	if update.NewChange != 150 || update.TotalChange != 150 {
		t.Fatalf("increased payload = %+v", update)
	}
	if n := countRows(t, app, "SELECT COUNT(*) FROM records WHERE account_name = ?", "测试角色"); n != 2 {
		t.Fatalf("record count after increase = %d", n)
	}
}

func TestSameSecondRecordsUseNewestInsert(t *testing.T) {
	app, _ := newTestApp(t)
	ts := "2026-12-20 14:00:05"
	if _, err := app.db.Exec(`INSERT INTO accounts (account_name, created_at, updated_at) VALUES ('同秒角色', ?, ?)`, ts, ts); err != nil {
		t.Fatal(err)
	}
	// Deliberately insert the rows in an order where the highest id is not the
	// highest quantity. The old code had no id tie-break and could return any
	// of these three rows as "latest"; the Go implementation must return the
	// newest insert deterministically.
	for _, q := range []int64{100, 250, 40} {
		if _, err := app.db.Exec(`INSERT INTO records (account_name, quantity, timestamp, change) VALUES ('同秒角色', ?, ?, ?)`, q, ts, int64(0)); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	qty, ok, err := app.latestQuantity(ctx, "同秒角色")
	if err != nil || !ok || qty != 40 {
		t.Fatalf("latestQuantity = %d, %v, %v; want 40", qty, ok, err)
	}
	accounts, err := app.getAccountsData(ctx)
	if err != nil || len(accounts) != 1 || accounts[0].GoldQuantity != 40 {
		t.Fatalf("getAccountsData = %+v, err=%v", accounts, err)
	}
	dash, err := app.fetchDashboardData(ctx)
	if err != nil || len(dash) != 1 || dash[0].CurrentQuantity != 40 {
		t.Fatalf("fetchDashboardData = %+v, err=%v", dash, err)
	}
	hist, err := app.getHistoryData(ctx, 1, 20, "同秒角色", "")
	if err != nil || len(hist.Data) != 3 {
		t.Fatalf("history = %+v, err=%v", hist, err)
	}
	if hist.Data[0].Quantity != 40 || hist.Data[2].Quantity != 100 {
		t.Fatalf("history order = %+v", hist.Data)
	}
}

func TestNaturalSortMatchesPythonRules(t *testing.T) {
	names := []string{"示例23", "示例2", "示例10", "示例3", "示例18", "a10", "a2", "A1", "角色02"}
	sort.SliceStable(names, func(i, j int) bool { return naturalLess(names[i], names[j]) })
	want := []string{"A1", "a2", "a10", "示例2", "示例3", "示例10", "示例18", "示例23", "角色02"}
	if strings.Join(names, "|") != strings.Join(want, "|") {
		t.Fatalf("natural sort = %v, want %v", names, want)
	}
}

func TestLastSundayResetPoint(t *testing.T) {
	cases := []struct {
		now  string
		want string
	}{
		{"2026-12-20T02:59:00+08:00", "2026-12-13 03:00:00"}, // Sunday before 03:00
		{"2026-12-20T03:00:00+08:00", "2026-12-20 03:00:00"}, // Sunday at 03:00
		{"2026-12-20T14:00:00+08:00", "2026-12-20 03:00:00"},
		{"2026-12-21T01:00:00+08:00", "2026-12-20 03:00:00"}, // Monday
		{"2026-12-16T12:00:00+08:00", "2026-12-13 03:00:00"}, // Wednesday
		{"2026-12-19T23:59:00+08:00", "2026-12-13 03:00:00"}, // Saturday
	}
	for _, tc := range cases {
		parsed, err := time.Parse(time.RFC3339, tc.now)
		if err != nil {
			t.Fatal(err)
		}
		got := lastSundayResetPoint(parsed).Format(timeLayout)
		if got != tc.want {
			t.Errorf("lastSundayResetPoint(%s) = %s, want %s", tc.now, got, tc.want)
		}
	}
}

func TestAutoResetIsIdempotent(t *testing.T) {
	app, _ := newTestApp(t)
	ctx := context.Background()
	ts := nowTimestamp()
	if _, err := app.db.Exec(`INSERT INTO accounts (account_name, weekly_fishing_done, weekly_boss_done, weekly_alliance_done, weekly_points_done, created_at, updated_at, last_gold_at)
		VALUES ('周常角色', 1, 1, 1, 1, ?, ?, '2026-12-01 00:00:00')`, ts, ts); err != nil {
		t.Fatal(err)
	}
	first, err := app.checkAndAutoReset(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !first {
		// If a previous test happened to run after a real reset in the same DB
		// this would be false; temp DBs are fresh so it must be true.
		t.Fatal("first auto reset returned false on a fresh database")
	}
	second, err := app.checkAndAutoReset(ctx)
	if err != nil || second {
		t.Fatalf("second auto reset = %v, err=%v; want false", second, err)
	}
	var flags int
	if err := app.db.QueryRow(`SELECT weekly_fishing_done + weekly_boss_done + weekly_alliance_done + weekly_points_done FROM accounts WHERE account_name='周常角色'`).Scan(&flags); err != nil {
		t.Fatal(err)
	}
	if flags != 0 {
		t.Fatalf("weekly flags after reset = %d", flags)
	}
	if n := countRows(t, app, "SELECT COUNT(*) FROM auto_reset_log"); n != 1 {
		t.Fatalf("auto_reset_log rows = %d, want 1", n)
	}
	// Weekly auto reset is not a recognition event: last_gold_at must survive.
	var lastGold sql.NullString
	if err := app.db.QueryRow(`SELECT last_gold_at FROM accounts WHERE account_name='周常角色'`).Scan(&lastGold); err != nil {
		t.Fatal(err)
	}
	if !lastGold.Valid || lastGold.String != "2026-12-01 00:00:00" {
		t.Fatalf("last_gold_at after auto reset = %+v, want unchanged 2026-12-01 00:00:00", lastGold)
	}
}

func TestUpdateAccountGroupProtectionAndBulk(t *testing.T) {
	app, _ := newTestApp(t)
	ctx := context.Background()
	if err := app.updateAccount(ctx, map[string]any{
		"account_name": "角色甲", "group_name": "旧组", "notes": "n",
	}); err != nil {
		t.Fatal(err)
	}
	// A dashboard-style payload carries dashboard fields and must not overwrite group_name.
	if err := app.updateAccount(ctx, map[string]any{
		"account_name": "角色甲", "group_name": "误改组", "collect_level": float64(10),
	}); err != nil {
		t.Fatal(err)
	}
	// A group-page payload (only group_name) must update it.
	if err := app.updateAccount(ctx, map[string]any{"account_name": "角色甲", "group_name": "新组"}); err != nil {
		t.Fatal(err)
	}
	accounts, err := app.getAccountsData(ctx)
	if err != nil || len(accounts) != 1 || accounts[0].GroupName != "新组" || accounts[0].CollectLevel != 10 {
		t.Fatalf("accounts = %+v, err=%v", accounts, err)
	}

	n, err := app.bulkUpdateAccounts(ctx, []string{"角色甲", "不存在"}, map[string]any{"group_name": "批量组", "bogus": "x"})
	if err != nil || n != 1 {
		t.Fatalf("bulk update = %d, %v; want 1", n, err)
	}
	accounts, _ = app.getAccountsData(ctx)
	if accounts[0].GroupName != "批量组" {
		t.Fatalf("group after bulk = %q", accounts[0].GroupName)
	}
}

func TestMigrationAddsMissingColumns(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "records.db")
	oldDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := oldDB.Exec(`CREATE TABLE records (id INTEGER PRIMARY KEY AUTOINCREMENT, account_name TEXT NOT NULL, quantity INTEGER NOT NULL, timestamp TEXT NOT NULL);
		CREATE TABLE accounts (id INTEGER PRIMARY KEY AUTOINCREMENT, account_name TEXT UNIQUE NOT NULL, group_name TEXT DEFAULT '', collect_level INTEGER DEFAULT 0, craft_level INTEGER DEFAULT 0, combat_level INTEGER DEFAULT 0, notes TEXT DEFAULT '', weekly_fishing_done BOOLEAN DEFAULT 0, weekly_boss_done BOOLEAN DEFAULT 0, weekly_alliance_done BOOLEAN DEFAULT 0, weekly_points_done BOOLEAN DEFAULT 0, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);`); err != nil {
		t.Fatal(err)
	}
	_ = oldDB.Close()
	app, err := newApp(dir, dbPath, 0, newLogger("test", dir, false))
	if err != nil {
		t.Fatal(err)
	}
	defer app.close()
	for _, col := range []struct{ table, name string }{
		{"records", "change"},
		{"accounts", "window_title"},
		{"accounts", "banned_until"},
		{"accounts", "last_gold_at"},
		{"accounts", "hero_return_started_at"},
		{"accounts", "hero_double_started_at"},
		{"accounts", "weekly_combo_done_at"},
		{"accounts", "weekly_combo_rounds"},
		{"accounts", "weekly_fishing_done"},
		{"accounts", "weekly_boss_done"},
		{"accounts", "weekly_alliance_done"},
		{"accounts", "weekly_points_done"},
	} {
		ok, err := app.columnExists(context.Background(), col.table, col.name)
		if err != nil || !ok {
			t.Fatalf("column %s.%s missing after migration (ok=%v err=%v)", col.table, col.name, ok, err)
		}
	}
	// hero_return_log and its index are created for a pre-v1.4 database too.
	if n := countRows(t, app, `SELECT COUNT(*) FROM hero_return_log`); n != 0 {
		t.Fatalf("hero_return_log rows after migrating empty legacy db = %d, want 0", n)
	}
	ok, err := app.columnExists(context.Background(), "hero_return_log", "eligible_at")
	if err != nil || !ok {
		t.Fatalf("hero_return_log.eligible_at missing after migration (ok=%v err=%v)", ok, err)
	}
}

func TestExportCSVContents(t *testing.T) {
	app, dir := newTestApp(t)
	ts := nowTimestamp()
	accounts := []struct {
		name, title, banned string
		qty                 int64
	}{
		{"角色10", "角色10 -  - 学神附体 - 明日之后", "", 50097},
		{"角色2", "角色2 - ServerB - 明日之后", "2026-12-23 03:00:00", 100},
		{"角色1", "不匹配的标题", "", 0},
	}
	for _, a := range accounts {
		if _, err := app.db.Exec(`INSERT INTO accounts (account_name, window_title, banned_until, created_at, updated_at) VALUES (?, ?, NULLIF(?, ''), ?, ?)`, a.name, a.title, a.banned, ts, ts); err != nil {
			t.Fatal(err)
		}
		if _, err := app.db.Exec(`INSERT INTO records (account_name, quantity, timestamp, change) VALUES (?, ?, ?, 0)`, a.name, a.qty, ts); err != nil {
			t.Fatal(err)
		}
	}
	app.runExport()
	files, err := filepath.Glob(filepath.Join(dir, "downloads", "金条数据_*.csv"))
	if err != nil || len(files) != 1 {
		t.Fatalf("export files = %v, err=%v", files, err)
	}
	raw, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) < 3 || string(raw[:3]) != "\xEF\xBB\xBF" {
		t.Fatalf("missing UTF-8 BOM: % x", raw[:3])
	}
	if !strings.Contains(string(raw), "\r\n") {
		t.Fatalf("CSV should use CRLF line endings")
	}
	rows, err := csv.NewReader(strings.NewReader(string(raw[3:]))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 4 {
		t.Fatalf("CSV rows = %d, want 4", len(rows))
	}
	want := [][]string{
		{"服务器", "角色名称", "金条数", "状态"},
		{"未知服务器", "角色1", "0", ""},
		{"ServerB", "角色2", "100", "封禁中"},
		{"学神附体", "角色10", "50097", ""},
	}
	for i := range want {
		if strings.Join(rows[i], "|") != strings.Join(want[i], "|") {
			t.Errorf("row %d = %v, want %v", i, rows[i], want[i])
		}
	}
}
