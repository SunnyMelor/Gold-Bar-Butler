package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

const timeLayout = "2006-01-02 15:04:05"

// The original application is used in China and every business timestamp is
// stored as Beijing wall-clock time without a zone suffix.  Pin the zone so
// the executable behaves identically even when Windows is set to another
// timezone.
var beijingZone = time.FixedZone("Asia/Shanghai", 8*60*60)

func nowBeijing() time.Time { return time.Now().In(beijingZone) }

func nowTimestamp() string { return nowBeijing().Format(timeLayout) }

// Account is the shape returned by GET /api/accounts.
type Account struct {
	AccountName         string          `json:"account_name"`
	WindowTitle         string          `json:"window_title"`
	GroupName           string          `json:"group_name"`
	CollectLevel        int64           `json:"collect_level"`
	CraftLevel          int64           `json:"craft_level"`
	CombatLevel         int64           `json:"combat_level"`
	Notes               string          `json:"notes"`
	WeeklyFishingDone   bool            `json:"weekly_fishing_done"`
	WeeklyBossDone      bool            `json:"weekly_boss_done"`
	WeeklyAllianceDone  bool            `json:"weekly_alliance_done"`
	WeeklyPointsDone    bool            `json:"weekly_points_done"`
	Tasks               map[string]bool `json:"tasks"`
	GoldQuantity        int64           `json:"gold_quantity"`
	LastUpdate          string          `json:"last_update"`
	LastGoldAt          *string         `json:"last_gold_at"`
	HeroReturnStartedAt *string         `json:"hero_return_started_at"`
	HeroDoubleStartedAt *string         `json:"hero_double_started_at"`
	WeeklyComboDoneAt   *string         `json:"weekly_combo_done_at"`
	WeeklyComboRounds   int64           `json:"weekly_combo_rounds"`
	BannedUntil         *string         `json:"banned_until"`
}

// InitialAccount is what the old Socket.IO "initial_data" event sent on
// connect: the account object plus its accumulated change.
type InitialAccount struct {
	Account
	Change int64 `json:"change"`
}

type DashboardAccount struct {
	AccountName     string `json:"account_name"`
	CurrentQuantity int64  `json:"current_quantity"`
	Change          int64  `json:"change"`
	LastUpdate      string `json:"last_update"`
}

type HistoryRecord struct {
	ID          int64  `json:"id"`
	AccountName string `json:"account_name"`
	Quantity    int64  `json:"quantity"`
	Change      int64  `json:"change"`
	Timestamp   string `json:"timestamp"`
}

type HistoryResponse struct {
	Data     []HistoryRecord `json:"data"`
	Total    int             `json:"total"`
	AllTotal int             `json:"all_total"`
	Page     int             `json:"page"`
	PerPage  int             `json:"per_page"`
	HasNext  bool            `json:"has_next"`
}

type Group struct {
	ID    int64   `json:"id"`
	Name  string  `json:"name"`
	Notes *string `json:"notes"`
}

type AutoResetLog struct {
	ResetDate     string `json:"reset_date"`
	ResetTime     string `json:"reset_time"`
	AccountsCount int64  `json:"accounts_count"`
	CreatedAt     string `json:"created_at"`
}

type DaysTrackerEntry struct {
	AccountName string  `json:"account_name"`
	Notes       *string `json:"notes"`
	StartDate   string  `json:"start_date"`
	CreatedAt   string  `json:"created_at"`
	UpdatedAt   string  `json:"updated_at"`
}

// ---------------------------------------------------------------------------
// Schema and migrations
// ---------------------------------------------------------------------------

const schemaSQL = `
CREATE TABLE IF NOT EXISTS records (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    account_name TEXT NOT NULL,
    quantity INTEGER NOT NULL,
    timestamp TEXT NOT NULL,
    change INTEGER DEFAULT 0
);
CREATE TABLE IF NOT EXISTS accounts (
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
    window_title TEXT DEFAULT "",
    last_gold_at TEXT DEFAULT NULL,
    hero_return_started_at TEXT DEFAULT NULL,
    hero_double_started_at TEXT DEFAULT NULL,
    weekly_combo_done_at TEXT DEFAULT NULL,
    weekly_combo_rounds INTEGER DEFAULT 0
);
CREATE TABLE IF NOT EXISTS groups (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT UNIQUE NOT NULL,
    notes TEXT DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_account_timestamp ON records(account_name, timestamp DESC);
CREATE INDEX IF NOT EXISTS idx_records_timestamp_id ON records(timestamp DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_records_account_timestamp_id ON records(account_name, timestamp DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_account_name ON accounts(account_name);
CREATE TABLE IF NOT EXISTS auto_reset_log (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    reset_date TEXT NOT NULL,
    reset_time TEXT NOT NULL,
    accounts_count INTEGER DEFAULT 0,
    created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS app_meta (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS days_tracker_entries (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    account_name TEXT UNIQUE NOT NULL,
    notes TEXT DEFAULT '',
    start_date TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS hero_return_log (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    account_name TEXT NOT NULL,
    recognized_at TEXT NOT NULL,
    eligible_at TEXT NOT NULL,
    quantity INTEGER DEFAULT 0,
    window_title TEXT DEFAULT '',
    created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_hero_return_account ON hero_return_log(account_name, recognized_at DESC);
`

func (a *App) initDatabase(ctx context.Context) error {
	if err := validateTaskDefinitions(); err != nil {
		return err
	}
	if _, err := a.db.ExecContext(ctx, schemaSQL); err != nil {
		return err
	}
	migrations := []struct {
		table  string
		column string
		def    string
	}{
		{"records", "change", "INTEGER DEFAULT 0"},
		{"accounts", "window_title", `TEXT DEFAULT ""`},
		{"accounts", "banned_until", "TEXT DEFAULT NULL"},
		{"accounts", "last_gold_at", "TEXT DEFAULT NULL"},
		{"accounts", "hero_return_started_at", "TEXT DEFAULT NULL"},
		{"accounts", "hero_double_started_at", "TEXT DEFAULT NULL"},
		{"accounts", "weekly_combo_done_at", "TEXT DEFAULT NULL"},
		{"accounts", "weekly_combo_rounds", "INTEGER DEFAULT 0"},
	}
	for _, m := range migrations {
		exists, err := a.columnExists(ctx, m.table, m.column)
		if err != nil {
			return err
		}
		if !exists {
			a.log.Infof("向表 %s 添加新字段: %s", m.table, m.column)
			if _, err := a.db.ExecContext(ctx, fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", m.table, m.column, m.def)); err != nil {
				return err
			}
		}
	}
	// Weekly-task columns are driven by the registry: adding a task only needs
	// an entry in taskDefinitions and the column is created here automatically.
	for _, td := range taskSnapshot() {
		exists, err := a.columnExists(ctx, "accounts", td.Field)
		if err != nil {
			return err
		}
		if !exists {
			a.log.Infof("向表 %s 添加新字段: %s", "accounts", td.Field)
			if _, err := a.db.ExecContext(ctx,
				fmt.Sprintf("ALTER TABLE accounts ADD COLUMN %s BOOLEAN DEFAULT 0", td.Field)); err != nil {
				return err
			}
		}
	}
	// Hero-return migration/backfill is idempotent and safe to run on every
	// startup (and on the /api/initialize trigger).
	if err := a.backfillHeroReturn(ctx); err != nil {
		return err
	}
	if err := a.backfillWeeklyCombo(ctx); err != nil {
		return err
	}
	a.log.Info("数据库初始化检查完成。")
	return nil
}

func (a *App) columnExists(ctx context.Context, table, column string) (bool, error) {
	rows, err := a.db.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			cid       int
			name      string
			ctype     string
			notnull   int
			dfltValue sql.NullString
			pk        int
		)
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dfltValue, &pk); err != nil {
			return false, err
		}
		if strings.EqualFold(name, column) {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (a *App) accountColumns(ctx context.Context) (map[string]bool, error) {
	rows, err := a.db.QueryContext(ctx, "PRAGMA table_info(accounts)")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var (
			cid       int
			name      string
			ctype     string
			notnull   int
			dfltValue sql.NullString
			pk        int
		)
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dfltValue, &pk); err != nil {
			return nil, err
		}
		out[name] = true
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------
// Read helpers
// ---------------------------------------------------------------------------

func (a *App) getChangeBaseline(ctx context.Context) string {
	var value string
	err := a.db.QueryRowContext(ctx, "SELECT value FROM app_meta WHERE key = 'change_baseline'").Scan(&value)
	if err == nil && value != "" {
		return value
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		a.log.Errorf("获取变化基准时间失败: %v", err)
	}
	return "1970-01-01 00:00:00"
}

func (a *App) latestQuantity(ctx context.Context, accountName string) (int64, bool, error) {
	var quantity int64
	err := a.db.QueryRowContext(ctx,
		"SELECT quantity FROM records WHERE account_name = ? ORDER BY timestamp DESC, id DESC LIMIT 1",
		accountName).Scan(&quantity)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return quantity, true, nil
}

func (a *App) getGlobalTotals(ctx context.Context) (int64, int64, error) {
	var totalGold sql.NullInt64
	err := a.db.QueryRowContext(ctx, `
        SELECT SUM(lq.quantity) as total_gold
        FROM (
            SELECT r.account_name, r.quantity, ROW_NUMBER() OVER(PARTITION BY r.account_name ORDER BY r.timestamp DESC, r.id DESC) as rn
            FROM records r
            JOIN accounts a ON r.account_name = a.account_name
            WHERE a.banned_until IS NULL
        ) lq
        WHERE lq.rn = 1`).Scan(&totalGold)
	if err != nil {
		return 0, 0, err
	}

	baseline := a.getChangeBaseline(ctx)
	var totalChange sql.NullInt64
	err = a.db.QueryRowContext(ctx, `
        SELECT SUM(r.change) as total_change
        FROM records r
        JOIN accounts a ON r.account_name = a.account_name
        WHERE r.timestamp >= ? AND a.banned_until IS NULL
    `, baseline).Scan(&totalChange)
	if err != nil {
		return 0, 0, err
	}
	return totalGold.Int64, totalChange.Int64, nil
}

func (a *App) fetchDashboardData(ctx context.Context) ([]DashboardAccount, error) {
	baseline := a.getChangeBaseline(ctx)
	rows, err := a.db.QueryContext(ctx, `
        WITH AccChanges AS (
            SELECT account_name, SUM(change) as acc_change
            FROM records
            WHERE timestamp >= ?
            GROUP BY account_name
        ),
        LatestQuantities AS (
            SELECT account_name, quantity, timestamp,
                   ROW_NUMBER() OVER(PARTITION BY account_name ORDER BY timestamp DESC, id DESC) as rn
            FROM records
        )
        SELECT
            a.account_name,
            COALESCE(lq.quantity, 0) as current_quantity,
            COALESCE(dc.acc_change, 0) as change,
            lq.timestamp as last_update
        FROM accounts a
        LEFT JOIN (SELECT * FROM LatestQuantities WHERE rn = 1) lq ON a.account_name = lq.account_name
        LEFT JOIN AccChanges dc ON a.account_name = dc.account_name
    `, baseline)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]DashboardAccount, 0)
	for rows.Next() {
		var item DashboardAccount
		var lastUpdate sql.NullString
		if err := rows.Scan(&item.AccountName, &item.CurrentQuantity, &item.Change, &lastUpdate); err != nil {
			return nil, err
		}
		item.LastUpdate = lastUpdate.String
		out = append(out, item)
	}
	return out, rows.Err()
}

func (a *App) getAccountsData(ctx context.Context) ([]Account, error) {
	// Weekly-task columns are selected dynamically from the registry (plus the
	// legacy columns) instead of hard-coding the original four.
	fields := taskQueryFields()
	fieldIndex := make(map[string]int, len(fields))
	for i, f := range fields {
		fieldIndex[f] = i
	}
	selectCols := []string{
		"a.account_name", "a.window_title", "a.group_name",
		"a.collect_level", "a.craft_level", "a.combat_level", "a.notes",
	}
	for _, f := range fields {
		selectCols = append(selectCols, "a."+f)
	}
	selectCols = append(selectCols, "r.quantity", "r.timestamp", "a.banned_until", "a.last_gold_at", "a.hero_return_started_at", "a.hero_double_started_at", "a.weekly_combo_done_at", "a.weekly_combo_rounds")
	query := `SELECT ` + strings.Join(selectCols, ", ") + `
        FROM accounts a
        LEFT JOIN (
            SELECT account_name, quantity, timestamp,
                   ROW_NUMBER() OVER (PARTITION BY account_name ORDER BY timestamp DESC, id DESC) as rn
            FROM records
        ) r ON a.account_name = r.account_name AND r.rn = 1
    `
	rows, err := a.db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Account, 0)
	for rows.Next() {
		var (
			acc                           Account
			windowTitle, groupName, notes sql.NullString
			collect, craft, combat        sql.NullInt64
			taskVals                      = make([]sql.NullInt64, len(fields))
			quantity                      sql.NullInt64
			lastUpdate                    sql.NullString
			bannedUntil                   sql.NullString
			lastGoldAt                    sql.NullString
			heroReturnStartedAt           sql.NullString
			heroDoubleStartedAt           sql.NullString
			weeklyComboDoneAt             sql.NullString
			weeklyComboRounds             sql.NullInt64
		)
		dest := make([]any, 0, 7+len(fields)+4)
		dest = append(dest, &acc.AccountName, &windowTitle, &groupName, &collect, &craft, &combat, &notes)
		for i := range taskVals {
			dest = append(dest, &taskVals[i])
		}
		dest = append(dest, &quantity, &lastUpdate, &bannedUntil, &lastGoldAt, &heroReturnStartedAt, &heroDoubleStartedAt, &weeklyComboDoneAt, &weeklyComboRounds)
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		acc.WindowTitle = windowTitle.String
		acc.GroupName = groupName.String
		acc.CollectLevel = collect.Int64
		acc.CraftLevel = craft.Int64
		acc.CombatLevel = combat.Int64
		acc.Notes = notes.String
		acc.Tasks = make(map[string]bool, len(taskDefinitions))
		for _, td := range taskSnapshot() {
			idx, ok := fieldIndex[td.Field]
			acc.Tasks[td.Key] = ok && taskVals[idx].Int64 != 0
		}
		// The legacy flat weekly_* flags always reflect their original
		// columns so old frontends keep working unchanged.
		if idx, ok := fieldIndex["weekly_fishing_done"]; ok {
			acc.WeeklyFishingDone = taskVals[idx].Int64 != 0
		}
		if idx, ok := fieldIndex["weekly_boss_done"]; ok {
			acc.WeeklyBossDone = taskVals[idx].Int64 != 0
		}
		if idx, ok := fieldIndex["weekly_alliance_done"]; ok {
			acc.WeeklyAllianceDone = taskVals[idx].Int64 != 0
		}
		if idx, ok := fieldIndex["weekly_points_done"]; ok {
			acc.WeeklyPointsDone = taskVals[idx].Int64 != 0
		}
		acc.GoldQuantity = quantity.Int64
		acc.LastUpdate = lastUpdate.String
		if bannedUntil.Valid {
			v := bannedUntil.String
			acc.BannedUntil = &v
		}
		if lastGoldAt.Valid && lastGoldAt.String != "" {
			v := lastGoldAt.String
			acc.LastGoldAt = &v
		}
		if heroReturnStartedAt.Valid && heroReturnStartedAt.String != "" {
			v := heroReturnStartedAt.String
			acc.HeroReturnStartedAt = &v
		}
		if heroDoubleStartedAt.Valid && heroDoubleStartedAt.String != "" {
			v := heroDoubleStartedAt.String
			acc.HeroDoubleStartedAt = &v
		}
		if weeklyComboDoneAt.Valid && weeklyComboDoneAt.String != "" {
			v := weeklyComboDoneAt.String
			acc.WeeklyComboDoneAt = &v
		}
		acc.WeeklyComboRounds = weeklyComboRounds.Int64
		out = append(out, acc)
	}
	return out, rows.Err()
}

func (a *App) initialData(ctx context.Context) ([]InitialAccount, error) {
	accounts, err := a.getAccountsData(ctx)
	if err != nil {
		return nil, err
	}
	dash, err := a.fetchDashboardData(ctx)
	if err != nil {
		return nil, err
	}
	changes := make(map[string]int64, len(dash))
	for _, item := range dash {
		changes[item.AccountName] = item.Change
	}
	out := make([]InitialAccount, 0, len(accounts))
	for _, acc := range accounts {
		out = append(out, InitialAccount{Account: acc, Change: changes[acc.AccountName]})
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Record writes
// ---------------------------------------------------------------------------

type RecordUpdate struct {
	AccountName string
	NewQuantity int64
	NewChange   int64
	LastUpdate  string
	TotalGold   int64
	TotalChange int64
}

// applyRecord mirrors the old POST /api/record handler, including its
// "only insert a row when the quantity changed" de-duplication rule.
func (a *App) applyRecord(ctx context.Context, accountName string, quantity int64, windowTitle string) (update RecordUpdate, changed bool, err error) {
	now := nowBeijing()
	timestamp := now.Format(timeLayout)
	eligibleAt := heroEligibleAt(now).Format(timeLayout)
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return update, false, err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	var latest sql.NullInt64
	scanErr := tx.QueryRowContext(ctx,
		"SELECT quantity FROM records WHERE account_name = ? ORDER BY timestamp DESC, id DESC LIMIT 1",
		accountName).Scan(&latest)
	if scanErr != nil && !errors.Is(scanErr, sql.ErrNoRows) {
		err = scanErr
		return update, false, err
	}
	hadLatest := scanErr == nil
	changed = !hadLatest || latest.Int64 != quantity

	if changed {
		var change int64
		if hadLatest {
			change = quantity - latest.Int64
		}
		if _, err = tx.ExecContext(ctx,
			"INSERT INTO records (account_name, quantity, timestamp, change) VALUES (?, ?, ?, ?)",
			accountName, quantity, timestamp, change); err != nil {
			return update, false, err
		}
	}

	var existingID int64
	accErr := tx.QueryRowContext(ctx, "SELECT id FROM accounts WHERE account_name = ?", accountName).Scan(&existingID)
	switch {
	case errors.Is(accErr, sql.ErrNoRows):
		if _, err = tx.ExecContext(ctx,
			"INSERT INTO accounts (account_name, window_title, created_at, updated_at, last_gold_at) VALUES (?, ?, ?, ?, ?)",
			accountName, windowTitle, timestamp, timestamp, timestamp); err != nil {
			return update, false, err
		}
	case accErr != nil:
		err = accErr
		return update, false, err
	default:
		if _, err = tx.ExecContext(ctx,
			"UPDATE accounts SET window_title = ?, updated_at = ?, last_gold_at = ? WHERE account_name = ?",
			windowTitle, timestamp, timestamp, accountName); err != nil {
			return update, false, err
		}
	}

	// Every successful report counts as one recognition, including the
	// quantity-unchanged branch where no records row is appended.
	if _, err = tx.ExecContext(ctx, `
        INSERT INTO hero_return_log (account_name, recognized_at, eligible_at, quantity, window_title, created_at)
        VALUES (?, ?, ?, ?, ?, ?)`,
		accountName, timestamp, eligibleAt, quantity, windowTitle, timestamp); err != nil {
		return update, false, err
	}

	if err = tx.Commit(); err != nil {
		return update, false, err
	}

	baseline := a.getChangeBaseline(ctx)
	var accChange sql.NullInt64
	if err = a.db.QueryRowContext(ctx, `
        SELECT SUM(change) as acc_change
        FROM records
        WHERE account_name = ? AND timestamp >= ?`, accountName, baseline).Scan(&accChange); err != nil {
		return update, false, err
	}
	totalGold, totalChange, err := a.getGlobalTotals(ctx)
	if err != nil {
		return update, false, err
	}
	update = RecordUpdate{
		AccountName: accountName,
		NewQuantity: quantity,
		NewChange:   accChange.Int64,
		LastUpdate:  timestamp,
		TotalGold:   totalGold,
		TotalChange: totalChange,
	}
	return update, changed, nil
}

// ---------------------------------------------------------------------------
// Weekly auto-reset and account auto-unban
// ---------------------------------------------------------------------------

func lastSundayResetPoint(now time.Time) time.Time {
	now = now.In(beijingZone)
	wd := int(now.Weekday()) // Sunday = 0
	var day time.Time
	if wd == 0 {
		if now.Hour() >= 3 {
			day = now
		} else {
			day = now.AddDate(0, 0, -7)
		}
	} else {
		day = now.AddDate(0, 0, -wd)
	}
	return time.Date(day.Year(), day.Month(), day.Day(), 3, 0, 0, 0, beijingZone)
}

func (a *App) checkAndAutoReset(ctx context.Context) (bool, error) {
	now := nowBeijing()
	lastReset := lastSundayResetPoint(now)
	resetDate := lastReset.Format("2006-01-02")
	var existingID int64
	err := a.db.QueryRowContext(ctx, "SELECT id FROM auto_reset_log WHERE reset_date = ?", resetDate).Scan(&existingID)
	if err == nil {
		return false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}

	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	nowText := now.Format(timeLayout)
	// Reset every registered weekly task column (plus the legacy columns).
	// last_gold_at is deliberately untouched: a weekly reset is not a
	// recognition event.
	resetFields := taskQueryFields()
	setParts := make([]string, 0, len(resetFields)+1)
	for _, field := range resetFields {
		setParts = append(setParts, field+" = 0")
	}
	setParts = append(setParts, "updated_at = ?")
	res, err := tx.ExecContext(ctx,
		"UPDATE accounts SET "+strings.Join(setParts, ", "), nowText)
	if err != nil {
		return false, err
	}
	count, _ := res.RowsAffected()
	if _, err = tx.ExecContext(ctx, `
        INSERT INTO auto_reset_log (reset_date, reset_time, accounts_count, created_at)
        VALUES (?, ?, ?, ?)
    `, resetDate, lastReset.Format("15:04:05"), count, nowText); err != nil {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	committed = true
	a.log.Infof("成功自动复位 %d 个账号的周常任务。", count)
	return true, nil
}

func (a *App) autoUnbanAccounts(ctx context.Context) error {
	nowText := nowTimestamp()
	res, err := a.db.ExecContext(ctx,
		"UPDATE accounts SET banned_until = NULL WHERE banned_until IS NOT NULL AND banned_until <= ?", nowText)
	if err != nil {
		return err
	}
	count, _ := res.RowsAffected()
	if count > 0 {
		a.log.Infof("自动解封了 %d 个账号。", count)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Account updates
// ---------------------------------------------------------------------------

func (a *App) updateAccount(ctx context.Context, data map[string]any) error {
	accountName, _ := data["account_name"].(string)
	columns, err := a.accountColumns(ctx)
	if err != nil {
		return err
	}
	timestamp := nowTimestamp()

	// Accept the convenience {"tasks": {"fishing": true}} payload in addition
	// to the legacy flat weekly_* columns.  Unknown task keys are ignored like
	// any other unknown field this endpoint receives.
	taskAliases := map[string]any{}
	hasTasksMap := false
	if raw, ok := data["tasks"]; ok {
		if m, ok := raw.(map[string]any); ok {
			hasTasksMap = true
			for key, value := range m {
				if td, ok := taskByKey(key); ok {
					taskAliases[td.Field] = value
				}
			}
		}
	}
	taskFields := taskQueryFields()
	isTaskField := make(map[string]bool, len(taskFields))
	for _, field := range taskFields {
		isTaskField[field] = true
	}

	var existingID int64
	accErr := a.db.QueryRowContext(ctx, "SELECT id FROM accounts WHERE account_name = ?", accountName).Scan(&existingID)
	if accErr == nil {
		// A dashboard-style payload carries dashboard fields and must not
		// overwrite group_name; group-page payloads only send group_name.
		isDashboardUpdate := hasTasksMap
		for _, key := range []string{"collect_level", "craft_level", "combat_level", "notes"} {
			if _, ok := data[key]; ok {
				isDashboardUpdate = true
				break
			}
		}
		if !isDashboardUpdate {
			for key := range data {
				if isTaskField[key] {
					isDashboardUpdate = true
					break
				}
			}
		}

		setFields := map[string]any{"updated_at": timestamp}
		for key, value := range data {
			// last_gold_at is owned exclusively by POST /api/record;
			// hero_return_started_at is owned exclusively by the manual
			// hero-return endpoints; the three weekly_combo / double-window
			// fields by /api/weekly-combo and the automatic task-completion
			// hook. General edits must never touch any of them.
			if key == "account_name" || key == "tasks" || key == "last_gold_at" || key == "hero_return_started_at" || key == "hero_double_started_at" || key == "weekly_combo_done_at" || key == "weekly_combo_rounds" || !columns[key] {
				continue
			}
			if key == "group_name" && isDashboardUpdate {
				continue
			}
			v, convErr := dbValue(value)
			if convErr != nil {
				return convErr
			}
			setFields[key] = v
		}
		for field, value := range taskAliases {
			if !columns[field] {
				continue
			}
			v, convErr := dbValue(value)
			if convErr != nil {
				return convErr
			}
			setFields[field] = v
		}
		// Keep deterministic SQL; the logical result does not depend on order.
		keys := make([]string, 0, len(setFields))
		for k := range setFields {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		clauses := make([]string, 0, len(keys))
		args := make([]any, 0, len(keys)+1)
		for _, k := range keys {
			clauses = append(clauses, fmt.Sprintf("%s = ?", k))
			args = append(args, setFields[k])
		}
		args = append(args, accountName)
		_, err = a.db.ExecContext(ctx,
			fmt.Sprintf("UPDATE accounts SET %s WHERE account_name = ?", strings.Join(clauses, ", ")), args...)
		return err
	}
	if !errors.Is(accErr, sql.ErrNoRows) {
		return accErr
	}

	// New account: the original handler only accepts the fixed dashboard
	// fields and deliberately ignores window_title / banned_until supplied by
	// the client.  Weekly-task columns are registry-driven; last_gold_at is
	// never set here (a new manual account stays untracked until a report).
	get := func(key string, def any) any {
		if v, ok := data[key]; ok {
			return v
		}
		return def
	}
	conv := func(key string, def any) (any, error) { return dbValue(get(key, def)) }
	groupName, err := conv("group_name", "")
	if err != nil {
		return err
	}
	collectLevel, err := conv("collect_level", int64(0))
	if err != nil {
		return err
	}
	craftLevel, err := conv("craft_level", int64(0))
	if err != nil {
		return err
	}
	combatLevel, err := conv("combat_level", int64(0))
	if err != nil {
		return err
	}
	notes, err := conv("notes", "")
	if err != nil {
		return err
	}

	insertCols := []string{
		"account_name", "group_name", "collect_level", "craft_level", "combat_level", "notes",
	}
	insertVals := []any{accountName, groupName, collectLevel, craftLevel, combatLevel, notes}
	for _, field := range taskFields {
		var value any = int64(0)
		if raw, ok := data[field]; ok {
			value, err = dbValue(raw)
		} else if raw, ok := taskAliases[field]; ok {
			value, err = dbValue(raw)
		}
		if err != nil {
			return err
		}
		insertCols = append(insertCols, field)
		insertVals = append(insertVals, value)
	}
	insertCols = append(insertCols, "created_at", "updated_at")
	insertVals = append(insertVals, timestamp, timestamp)
	placeholders := make([]string, len(insertCols))
	for i := range placeholders {
		placeholders[i] = "?"
	}
	_, err = a.db.ExecContext(ctx,
		fmt.Sprintf("INSERT INTO accounts (%s) VALUES (%s)", strings.Join(insertCols, ", "), strings.Join(placeholders, ", ")),
		insertVals...)
	return err
}

func (a *App) bulkUpdateAccounts(ctx context.Context, accountNames []string, updates map[string]any) (int64, error) {
	columns, err := a.accountColumns(ctx)
	if err != nil {
		return 0, err
	}
	safe := map[string]any{}
	for key, value := range updates {
		// last_gold_at is owned exclusively by POST /api/record;
		// hero_return_started_at is owned exclusively by the manual endpoint;
		// the weekly-combo planner fields by /api/weekly-combo and the
		// automatic task-completion hook.
		if !columns[key] || key == "last_gold_at" || key == "hero_return_started_at" || key == "hero_double_started_at" || key == "weekly_combo_done_at" || key == "weekly_combo_rounds" {
			continue
		}
		v, convErr := dbValue(value)
		if convErr != nil {
			return 0, convErr
		}
		safe[key] = v
	}
	if len(safe) == 0 {
		return 0, errNoValidFields
	}
	safe["updated_at"] = nowTimestamp()
	keys := make([]string, 0, len(safe))
	for k := range safe {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	clauses := make([]string, 0, len(keys))
	args := make([]any, 0, len(keys)+len(accountNames))
	for _, k := range keys {
		clauses = append(clauses, fmt.Sprintf("%s = ?", k))
		args = append(args, safe[k])
	}
	placeholders := make([]string, len(accountNames))
	for i, name := range accountNames {
		placeholders[i] = "?"
		args = append(args, name)
	}
	res, err := a.db.ExecContext(ctx,
		fmt.Sprintf("UPDATE accounts SET %s WHERE account_name IN (%s)", strings.Join(clauses, ", "), strings.Join(placeholders, ",")),
		args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

var errNoValidFields = errors.New("没有有效的更新字段")

func (a *App) deleteAccount(ctx context.Context, accountName string) (int64, error) {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, "DELETE FROM records WHERE account_name = ?", accountName)
	if err != nil {
		return 0, err
	}
	deleted, _ := res.RowsAffected()
	if _, err = tx.ExecContext(ctx, "DELETE FROM accounts WHERE account_name = ?", accountName); err != nil {
		return 0, err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM hero_return_log WHERE account_name = ?", accountName); err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return deleted, nil
}

func (a *App) resetChange(ctx context.Context) (string, error) {
	timestamp := nowTimestamp()
	_, err := a.db.ExecContext(ctx,
		"INSERT OR REPLACE INTO app_meta (key, value) VALUES ('change_baseline', ?)", timestamp)
	if err != nil {
		return "", err
	}
	return timestamp, nil
}

// ---------------------------------------------------------------------------
// Groups
// ---------------------------------------------------------------------------

func (a *App) getGroups(ctx context.Context) ([]Group, error) {
	rows, err := a.db.QueryContext(ctx, "SELECT id, name, notes FROM groups ORDER BY name ASC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Group, 0)
	for rows.Next() {
		var g Group
		var notes sql.NullString
		if err := rows.Scan(&g.ID, &g.Name, &notes); err != nil {
			return nil, err
		}
		if notes.Valid {
			v := notes.String
			g.Notes = &v
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (a *App) createGroup(ctx context.Context, name string, notes any) (int64, error) {
	ts := nowTimestamp()
	nv, err := dbValue(notes)
	if err != nil {
		return 0, err
	}
	res, err := a.db.ExecContext(ctx,
		"INSERT INTO groups (name, notes, created_at, updated_at) VALUES (?, ?, ?, ?)",
		name, nv, ts, ts)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// updateGroup renames a group and migrates its members in one transaction.
// It returns the number of group rows changed and the number of accounts whose
// group_name followed the rename.  Moving the cascade into the same transaction
// removes the old front-end two-request compensation path (which could leave
// orphan group names behind when the second request failed).
func (a *App) updateGroup(ctx context.Context, id int64, name string, notes any) (int64, int64, error) {
	nv, err := dbValue(notes)
	if err != nil {
		return 0, 0, err
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback() }()

	var oldName string
	err = tx.QueryRowContext(ctx, "SELECT name FROM groups WHERE id = ?", id).Scan(&oldName)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, err
	}
	ts := nowTimestamp()
	res, err := tx.ExecContext(ctx,
		"UPDATE groups SET name = ?, notes = ?, updated_at = ? WHERE id = ?",
		name, nv, ts, id)
	if err != nil {
		return 0, 0, err
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return 0, 0, err
	}
	var renamed int64
	if oldName != name {
		r, err := tx.ExecContext(ctx,
			"UPDATE accounts SET group_name = ?, updated_at = ? WHERE group_name = ?",
			name, ts, oldName)
		if err != nil {
			return 0, 0, err
		}
		renamed, err = r.RowsAffected()
		if err != nil {
			return 0, 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	return rows, renamed, nil
}

func (a *App) deleteGroup(ctx context.Context, id int64) (int64, error) {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	var name string
	err = tx.QueryRowContext(ctx, "SELECT name FROM groups WHERE id = ?", id).Scan(&name)
	if err == nil {
		if _, err = tx.ExecContext(ctx, `UPDATE accounts SET group_name = "" WHERE group_name = ?`, name); err != nil {
			return 0, err
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, "DELETE FROM groups WHERE id = ?", id)
	if err != nil {
		return 0, err
	}
	deleted, _ := res.RowsAffected()
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return deleted, nil
}

// ---------------------------------------------------------------------------
// Days tracker
// ---------------------------------------------------------------------------

func (a *App) getDaysTrackerEntries(ctx context.Context) ([]DaysTrackerEntry, error) {
	rows, err := a.db.QueryContext(ctx,
		"SELECT account_name, notes, start_date, created_at, updated_at FROM days_tracker_entries ORDER BY account_name ASC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]DaysTrackerEntry, 0)
	for rows.Next() {
		var e DaysTrackerEntry
		var notes sql.NullString
		if err := rows.Scan(&e.AccountName, &notes, &e.StartDate, &e.CreatedAt, &e.UpdatedAt); err != nil {
			return nil, err
		}
		if notes.Valid {
			v := notes.String
			e.Notes = &v
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (a *App) upsertDaysTrackerEntry(ctx context.Context, accountName, startDate string, notes any) error {
	ts := nowTimestamp()
	nv, err := dbValue(notes)
	if err != nil {
		return err
	}
	// Single atomic upsert: the old SELECT-then-INSERT could race on first
	// creation and fail with UNIQUE(account_name). created_at is preserved.
	_, err = a.db.ExecContext(ctx, `
        INSERT INTO days_tracker_entries (account_name, notes, start_date, created_at, updated_at)
        VALUES (?, ?, ?, ?, ?)
        ON CONFLICT(account_name) DO UPDATE SET
            notes = excluded.notes,
            start_date = excluded.start_date,
            updated_at = excluded.updated_at`,
		accountName, nv, startDate, ts, ts)
	return err
}

// patchDaysTrackerEntry updates only the supplied fields.  Used by the
// 「设为今日」 action so it never writes back a stale copy of notes.
func (a *App) patchDaysTrackerEntry(ctx context.Context, accountName string, startDate, notes *string) (bool, error) {
	sets := make([]string, 0, 3)
	args := make([]any, 0, 4)
	if startDate != nil {
		sets = append(sets, "start_date = ?")
		args = append(args, *startDate)
	}
	if notes != nil {
		sets = append(sets, "notes = ?")
		args = append(args, *notes)
	}
	if len(sets) == 0 {
		return false, nil
	}
	sets = append(sets, "updated_at = ?")
	args = append(args, nowTimestamp(), accountName)
	res, err := a.db.ExecContext(ctx,
		"UPDATE days_tracker_entries SET "+strings.Join(sets, ", ")+" WHERE account_name = ?", args...)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

func (a *App) deleteDaysTrackerEntry(ctx context.Context, accountName string) (int64, error) {
	res, err := a.db.ExecContext(ctx, "DELETE FROM days_tracker_entries WHERE account_name = ?", accountName)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ---------------------------------------------------------------------------
// History, auto-reset log
// ---------------------------------------------------------------------------

func (a *App) getHistoryData(ctx context.Context, page, perPage int, accountName, dateFilter string) (HistoryResponse, error) {
	if page < 1 {
		page = 1
	}
	if page > 1_000_000 {
		page = 1_000_000
	}
	if perPage < 1 {
		perPage = 20
	}
	if perPage > 100 {
		perPage = 100
	}
	baseQuery := "SELECT id, account_name, quantity, COALESCE(change, 0), timestamp FROM records"
	var conditions []string
	var params []any
	if accountName != "" {
		conditions = append(conditions, "account_name = ?")
		params = append(params, accountName)
	}
	if dateFilter != "" {
		// Strict YYYY-MM-DD validation + half-open range instead of LIKE, so
		// '%' / '_' cannot act as wildcards and the timestamp index is usable.
		start, err := time.ParseInLocation("2006-01-02", dateFilter, beijingZone)
		if err != nil {
			return HistoryResponse{}, fmt.Errorf("日期格式应为 YYYY-MM-DD")
		}
		end := start.AddDate(0, 0, 1)
		conditions = append(conditions, "timestamp >= ? AND timestamp < ?")
		params = append(params, start.Format(timeLayout), end.Format(timeLayout))
	}
	if len(conditions) > 0 {
		baseQuery += " WHERE " + strings.Join(conditions, " AND ")
	}
	var total int
	if err := a.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM ("+baseQuery+")", params...).Scan(&total); err != nil {
		return HistoryResponse{}, err
	}
	allTotal := total
	if len(conditions) > 0 {
		if err := a.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM records").Scan(&allTotal); err != nil {
			return HistoryResponse{}, err
		}
	}
	// Tie-break same-second records by id so the newest insert is shown first.
	limitQuery := baseQuery + " ORDER BY timestamp DESC, id DESC LIMIT ? OFFSET ?"
	offset := (int64(page) - 1) * int64(perPage)
	queryParams := append(append([]any{}, params...), perPage, offset)
	rows, err := a.db.QueryContext(ctx, limitQuery, queryParams...)
	if err != nil {
		return HistoryResponse{}, err
	}
	defer rows.Close()
	data := make([]HistoryRecord, 0)
	for rows.Next() {
		var r HistoryRecord
		if err := rows.Scan(&r.ID, &r.AccountName, &r.Quantity, &r.Change, &r.Timestamp); err != nil {
			return HistoryResponse{}, err
		}
		data = append(data, r)
	}
	if err := rows.Err(); err != nil {
		return HistoryResponse{}, err
	}
	return HistoryResponse{
		Data:     data,
		Total:    total,
		AllTotal: allTotal,
		Page:     page,
		PerPage:  perPage,
		HasNext:  int64(page)*int64(perPage) < int64(total),
	}, nil
}

func (a *App) getAutoResetLog(ctx context.Context) ([]AutoResetLog, error) {
	rows, err := a.db.QueryContext(ctx,
		"SELECT reset_date, reset_time, accounts_count, created_at FROM auto_reset_log ORDER BY reset_date DESC LIMIT 10")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]AutoResetLog, 0)
	for rows.Next() {
		var item AutoResetLog
		var count sql.NullInt64
		if err := rows.Scan(&item.ResetDate, &item.ResetTime, &count, &item.CreatedAt); err != nil {
			return nil, err
		}
		item.AccountsCount = count.Int64
		out = append(out, item)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------
// Small conversion / sorting helpers
// ---------------------------------------------------------------------------

// dbValue converts a value decoded from JSON into something the SQLite driver
// stores the same way the Python sqlite3 module did. In particular Python
// booleans become integer 0/1 in SQLite and json.Number has to be unwrapped.
func dbValue(v any) (any, error) {
	switch x := v.(type) {
	case nil:
		return nil, nil
	case bool:
		if x {
			return int64(1), nil
		}
		return int64(0), nil
	case string:
		return x, nil
	case int:
		return int64(x), nil
	case int64:
		return x, nil
	case float64:
		return x, nil
	case interface{ Int64() (int64, error) }:
		return x.Int64()
	case interface{ Float64() (float64, error) }:
		return x.Float64()
	default:
		return nil, fmt.Errorf("unsupported parameter type: %T", v)
	}
}

func nullStringValue(ns sql.NullString) any {
	if ns.Valid {
		return ns.String
	}
	return nil
}

// parseBoundedInt parses an optional query-string integer and enforces the
// allowed range. An empty value returns the default. ok is false when the
// value is not an integer or is outside [min, max].
func parseBoundedInt(s string, def, min, max int) (int, bool) {
	if s == "" {
		return def, true
	}
	v, err := strconv.Atoi(s)
	if err != nil || v < min || v > max {
		return 0, false
	}
	return v, true
}

// naturalLess reproduces the old natural_sort_key() used for CSV export:
// digit runs compare numerically, everything else case-insensitively.
func naturalLess(a, b string) bool {
	ta := naturalTokens(a)
	tb := naturalTokens(b)
	for i := 0; i < len(ta) && i < len(tb); i++ {
		x, y := ta[i], tb[i]
		xIsNum := isDigits(x)
		yIsNum := isDigits(y)
		if xIsNum && yIsNum {
			xs := strings.TrimLeft(x, "0")
			ys := strings.TrimLeft(y, "0")
			if len(xs) != len(ys) {
				return len(xs) < len(ys)
			}
			if xs != ys {
				return xs < ys
			}
			continue
		}
		lx, ly := strings.ToLower(x), strings.ToLower(y)
		if lx != ly {
			return lx < ly
		}
	}
	return len(ta) < len(tb)
}

func naturalTokens(s string) []string {
	var tokens []string
	start := 0
	lastDigit := false
	have := false
	for i, r := range s {
		isDigit := r >= '0' && r <= '9'
		if have && isDigit != lastDigit {
			tokens = append(tokens, s[start:i])
			start = i
		}
		lastDigit = isDigit
		have = true
	}
	if have {
		tokens = append(tokens, s[start:])
	}
	return tokens
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func isUniqueConstraint(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "unique constraint")
}
