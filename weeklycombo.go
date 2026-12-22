package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"
)

// Weekly-combo planner constants.
//
//   - Daily normal/daily bounty stock is assumed to refill three calendar
//     days after a 3+3+6 completion, at 03:00 Beijing time.
//   - Weekly boss/alliance stock resets every Sunday 03:00.
//   - The next *full* 3+3+6 therefore needs both: max(completion date + 3 days
//     03:00, next Sunday 03:00 strictly after completion). Finishing on
//     Monday–Thursday means the next group can only be done on Sunday.
//   - The hero-return double window is modelled as seven calendar days
//     starting on the day the player returned/activated (hero_double_started_at):
//     it ends at 03:00 on the same weekday next week. Activation is recorded
//     when the player ends a READY card-return tracker, when the first 3+3+6
//     is auto-recorded from a READY tracker, or (for older manual records)
//     from the first recorded completion.
//
// NOTE: assets/hero-combo.js mirrors these date rules for the hero-return plan
// and reminders. Keep the two in sync via the vectors in weeklycombo_test.go
// and scripts/test-hero-combo.mjs.
const (
	WeeklyComboWaitDays   = 3
	WeeklyComboWindowDays = 7
	WeeklyComboMaxRounds  = 2
	weeklyResetHour       = 3
)

func beijingDayStart(t time.Time, dayOffset int) time.Time {
	t = t.In(beijingZone)
	y, m, d := t.Date()
	return time.Date(y, m, d+dayOffset, weeklyResetHour, 0, 0, 0, beijingZone)
}

// weeklyComboWindowEnd returns the end of the seven-day double window that
// starts on the calendar day of the given Beijing timestamp, at 03:00.
func weeklyComboWindowEnd(started string) (time.Time, bool) {
	t, ok := parseHeroTime(started)
	if !ok {
		return time.Time{}, false
	}
	return beijingDayStart(t, WeeklyComboWindowDays), true
}

// nextSundayResetAfter returns the first Sunday 03:00 strictly after t.
func nextSundayResetAfter(t time.Time) time.Time {
	t = t.In(beijingZone)
	base := beijingDayStart(t, 0)
	delta := (7 - int(t.Weekday())) % 7
	cand := base.AddDate(0, 0, delta)
	if !cand.After(t) {
		cand = cand.AddDate(0, 0, 7)
	}
	return cand
}

// weeklyComboNextFullAt is the earliest moment a complete 3+3+6 can be run
// again: daily stock has refilled after three days AND the weekly reset has
// happened after the previous completion.
func weeklyComboNextFullAt(done time.Time) time.Time {
	daily := beijingDayStart(done, WeeklyComboWaitDays)
	weekly := nextSundayResetAfter(done)
	if weekly.After(daily) {
		return weekly
	}
	return daily
}

// WeeklyComboAutoRecord is returned by POST /api/tasks/complete when a hero
// return account was automatically enrolled by completing its weekly tasks.
type WeeklyComboAutoRecord struct {
	AccountName      string `json:"account_name"`
	Round            int    `json:"weekly_combo_rounds"`
	DoubleStartedAt  string `json:"hero_double_started_at"`
	DoneAt           string `json:"weekly_combo_done_at"`
	StartedNewWindow bool   `json:"started_new_window"`
}

// backfillWeeklyCombo migrates pre-planner manual records (weekly_combo_done_at
// without the new round/window fields) into a first round whose window starts
// on the recorded day. Idempotent.
func (a *App) backfillWeeklyCombo(ctx context.Context) error {
	if _, err := a.db.ExecContext(ctx, `
        UPDATE accounts
           SET hero_double_started_at = weekly_combo_done_at
         WHERE weekly_combo_done_at IS NOT NULL AND weekly_combo_done_at <> ''
           AND (hero_double_started_at IS NULL OR hero_double_started_at = '')`); err != nil {
		return err
	}
	_, err := a.db.ExecContext(ctx, `
        UPDATE accounts
           SET weekly_combo_rounds = 1
         WHERE weekly_combo_done_at IS NOT NULL AND weekly_combo_done_at <> ''
           AND weekly_combo_rounds = 0`)
	return err
}

type comboAutoPlan struct {
	AccountName      string
	Round            int
	DoubleStartedAt  string
	DoneAt           string
	StartedNewWindow bool
}

func comboAllTasksDone(done map[string]bool) bool {
	for _, td := range taskDefinitions {
		if !done[td.Field] {
			return false
		}
	}
	return true
}

// planWeeklyComboAutoRecords inspects the pre-update task flags and decides
// which accounts should be enrolled (or advance to round two) because THIS
// completion call changed their weekly tasks from incomplete to complete.
// It only reads; the caller runs the task UPDATE and then applies the plans
// in the same transaction.
func (a *App) planWeeklyComboAutoRecords(ctx context.Context, tx *sql.Tx, accountNames []string, selectedFields map[string]bool, now time.Time) ([]comboAutoPlan, error) {
	taskFields := taskSnapshot()
	cols := []string{"account_name", "hero_return_started_at", "hero_double_started_at", "weekly_combo_done_at", "weekly_combo_rounds"}
	for _, td := range taskFields {
		cols = append(cols, td.Field)
	}
	query := "SELECT " + strings.Join(cols, ", ") + " FROM accounts WHERE banned_until IS NULL"
	args := make([]any, 0, len(accountNames))
	if len(accountNames) > 0 {
		placeholders := make([]string, len(accountNames))
		for i, name := range accountNames {
			placeholders[i] = "?"
			args = append(args, name)
		}
		query += " AND account_name IN (" + strings.Join(placeholders, ", ") + ")"
	}
	query += " ORDER BY account_name"
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	nowText := now.In(beijingZone).Format(timeLayout)
	plans := make([]comboAutoPlan, 0, 2)
	for rows.Next() {
		var (
			name                       string
			heroStarted, doubleStarted sql.NullString
			comboDone                  sql.NullString
			rounds                     sql.NullInt64
		)
		dest := []any{&name, &heroStarted, &doubleStarted, &comboDone, &rounds}
		values := make([]sql.NullInt64, len(taskFields))
		for i := range values {
			dest = append(dest, &values[i])
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		wasDone := make(map[string]bool, len(taskFields))
		willBeDone := make(map[string]bool, len(taskFields))
		for i, td := range taskFields {
			already := values[i].Int64 != 0
			wasDone[td.Field] = already
			willBeDone[td.Field] = already || selectedFields[td.Field]
		}
		// Only a real transition incomplete -> complete may enroll an account.
		// Repeated /api/tasks/complete calls must never advance rounds.
		if comboAllTasksDone(wasDone) || !comboAllTasksDone(willBeDone) {
			continue
		}

		windowStart := ""
		if doubleStarted.Valid && doubleStarted.String != "" {
			windowStart = doubleStarted.String
		} else if comboDone.Valid && comboDone.String != "" {
			// Defensive fallback for a record created before the window field
			// existed (normally already repaired by backfillWeeklyCombo).
			windowStart = comboDone.String
		}
		if windowStart != "" {
			end, ok := weeklyComboWindowEnd(windowStart)
			if !ok || !now.Before(end) {
				continue // double window is over
			}
			currentRounds := rounds.Int64
			if currentRounds < 0 {
				currentRounds = 0
			}
			if currentRounds >= WeeklyComboMaxRounds {
				continue // already did both 3+3+6 groups
			}
			nextRound := int(currentRounds) + 1
			plans = append(plans, comboAutoPlan{
				AccountName:     name,
				Round:           nextRound,
				DoubleStartedAt: windowStart,
				DoneAt:          nowText,
			})
			continue
		}

		// No window yet: a completed weekly task set on a READY hero-return
		// tracker (>= 15 offline days) is the signal that the player returned
		// and activated the seven-day double window. A still-counting tracker
		// (< 15 days) must never be enrolled.
		if !heroStarted.Valid || !heroTrackerReadyAt(heroStarted.String, now) {
			continue
		}
		plans = append(plans, comboAutoPlan{
			AccountName:      name,
			Round:            1,
			DoubleStartedAt:  nowText,
			DoneAt:           nowText,
			StartedNewWindow: true,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return plans, nil
}

// applyWeeklyComboAutoPlans writes the planned planner fields inside the same
// transaction as the task completion. It never touches hero_return_started_at,
// so the card-return folder remains under the player's manual control.
func (a *App) applyWeeklyComboAutoPlans(ctx context.Context, tx *sql.Tx, plans []comboAutoPlan, nowText string) ([]WeeklyComboAutoRecord, error) {
	out := make([]WeeklyComboAutoRecord, 0, len(plans))
	for _, p := range plans {
		if _, err := tx.ExecContext(ctx, `
            UPDATE accounts
               SET hero_double_started_at = ?, weekly_combo_done_at = ?, weekly_combo_rounds = ?, updated_at = ?
             WHERE account_name = ?`,
			p.DoubleStartedAt, p.DoneAt, p.Round, nowText, p.AccountName); err != nil {
			return nil, err
		}
		out = append(out, WeeklyComboAutoRecord{
			AccountName:      p.AccountName,
			Round:            p.Round,
			DoubleStartedAt:  p.DoubleStartedAt,
			DoneAt:           p.DoneAt,
			StartedNewWindow: p.StartedNewWindow,
		})
	}
	return out, nil
}

// handleWeeklyCombo is the manual correction endpoint for the planner.
//
//	POST /api/weekly-combo {"action":"record|clear","accounts":["角色A","角色B"]}
//
// The dashboard now records 3+3+6 automatically through POST /api/tasks/complete
// (完成周常). This endpoint remains for explicit corrections/tests: "record"
// starts a window & round one, or advances to round two within the active
// window; "clear" removes the planner state without touching card tracking.
func (a *App) handleWeeklyCombo(w http.ResponseWriter, r *http.Request) {
	data, err := decodeJSONObject(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "无效的请求数据")
		return
	}
	action := strings.ToLower(strings.TrimSpace(stringFieldOrEmpty(data, "action")))
	if action != "record" && action != "clear" {
		writeJSONError(w, http.StatusBadRequest, "action 必须是 record 或 clear")
		return
	}

	seen := map[string]bool{}
	names := make([]string, 0, 4)
	addName := func(raw string) {
		name := strings.TrimSpace(raw)
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		names = append(names, name)
	}
	if single, ok := stringField(data, "account_name"); ok {
		addName(single)
	}
	for _, key := range []string{"accounts", "account_names"} {
		if raw, exists := data[key]; exists {
			arr, ok := raw.([]any)
			if !ok {
				writeJSONError(w, http.StatusBadRequest, key+" 必须是角色名数组")
				return
			}
			for _, item := range arr {
				name, ok := item.(string)
				if !ok {
					writeJSONError(w, http.StatusBadRequest, key+" 必须是角色名数组")
					return
				}
				addName(name)
			}
		}
	}
	if len(names) == 0 {
		writeJSONError(w, http.StatusBadRequest, "缺少账号名称")
		return
	}
	if len(names) > 200 {
		writeJSONError(w, http.StatusBadRequest, "一次最多处理 200 个角色")
		return
	}

	now := nowBeijing()
	nowText := now.Format(timeLayout)
	ctx := r.Context()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		a.log.Errorf("开始双倍周积分事务失败: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "记录双倍周积分失败")
		return
	}
	defer tx.Rollback()

	for _, name := range names {
		var one int
		err := tx.QueryRowContext(ctx, "SELECT 1 FROM accounts WHERE account_name = ?", name).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			writeJSONError(w, http.StatusNotFound, "未找到指定的角色："+name)
			return
		}
		if err != nil {
			a.log.Errorf("读取双倍周积分角色失败: %v", err)
			writeJSONError(w, http.StatusInternalServerError, "记录双倍周积分失败")
			return
		}
	}

	results := make([]map[string]any, 0, len(names))
	for _, name := range names {
		var started, done sql.NullString
		var rounds int64
		if err := tx.QueryRowContext(ctx,
			"SELECT hero_double_started_at, weekly_combo_done_at, weekly_combo_rounds FROM accounts WHERE account_name = ?", name).
			Scan(&started, &done, &rounds); err != nil {
			a.log.Errorf("读取双倍周积分状态失败: %v", err)
			writeJSONError(w, http.StatusInternalServerError, "记录双倍周积分失败")
			return
		}
		var startedOut, doneOut any
		if action == "clear" {
			rounds = 0
			if _, err := tx.ExecContext(ctx,
				"UPDATE accounts SET hero_double_started_at = NULL, weekly_combo_done_at = NULL, weekly_combo_rounds = 0, updated_at = ? WHERE account_name = ?",
				nowText, name); err != nil {
				a.log.Errorf("清除双倍周积分失败: %v", err)
				writeJSONError(w, http.StatusInternalServerError, "清除双倍周积分失败")
				return
			}
		} else {
			windowActive := false
			if started.Valid && started.String != "" {
				if end, ok := weeklyComboWindowEnd(started.String); ok && now.Before(end) {
					windowActive = true
				}
			}
			if windowActive && rounds >= WeeklyComboMaxRounds {
				// Already completed both groups in this window: keep it as-is.
				startedOut = started.String
				if done.Valid && done.String != "" {
					doneOut = done.String
				}
			} else if windowActive {
				rounds++
				if rounds < 1 {
					rounds = 1
				}
				startedOut = started.String
				doneOut = nowText
				if _, err := tx.ExecContext(ctx,
					"UPDATE accounts SET weekly_combo_done_at = ?, weekly_combo_rounds = ?, updated_at = ? WHERE account_name = ?",
					nowText, rounds, nowText, name); err != nil {
					a.log.Errorf("记录双倍周积分失败: %v", err)
					writeJSONError(w, http.StatusInternalServerError, "记录双倍周积分失败")
					return
				}
			} else {
				rounds = 1
				startedOut = nowText
				doneOut = nowText
				if _, err := tx.ExecContext(ctx,
					"UPDATE accounts SET hero_double_started_at = ?, weekly_combo_done_at = ?, weekly_combo_rounds = 1, updated_at = ? WHERE account_name = ?",
					nowText, nowText, nowText, name); err != nil {
					a.log.Errorf("记录双倍周积分失败: %v", err)
					writeJSONError(w, http.StatusInternalServerError, "记录双倍周积分失败")
					return
				}
			}
		}
		results = append(results, map[string]any{
			"account_name":           name,
			"hero_double_started_at": startedOut,
			"weekly_combo_done_at":   doneOut,
			"weekly_combo_rounds":    rounds,
		})
	}
	if err := tx.Commit(); err != nil {
		a.log.Errorf("提交双倍周积分事务失败: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "记录双倍周积分失败")
		return
	}

	message := "已记录 3+3+6；按周日 03:00 刷新与 7 天双倍窗口计算提醒"
	if action == "clear" {
		message = "已清除 336 计划记录"
	}
	a.log.Infof("336 计划手动 %s: %s", action, strings.Join(names, "、"))
	if a.hub != nil {
		a.hub.Publish("data_updated", nil)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success":           true,
		"message":           message,
		"action":            action,
		"accounts":          results,
		"recorded_at":       map[bool]any{true: nowText, false: nil}[action == "record"],
		"wait_days":         WeeklyComboWaitDays,
		"window_days":       WeeklyComboWindowDays,
		"reminder_hour_cst": weeklyResetHour,
	})
}

func stringFieldOrEmpty(data map[string]any, key string) string {
	v, _ := stringField(data, key)
	return v
}
