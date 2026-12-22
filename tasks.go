package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// TaskDefinition describes one weekly task shown on the dashboard.  The
// registry below is the single source of truth: adding an entry is enough for
// the database column, the API payloads and POST /api/tasks/complete to pick
// it up.  Nothing else in the backend hard-codes the task list.
type TaskDefinition struct {
	Key         string `json:"key"`
	Field       string `json:"field"`
	Label       string `json:"label"`
	Icon        string `json:"icon"`
	Color       string `json:"color"`
	Description string `json:"description,omitempty"`
}

var taskDefinitions = []TaskDefinition{
	{Key: "fishing", Field: "weekly_fishing_done", Label: "钓鱼", Icon: "fish", Color: "#3d9fd1"},
	{Key: "boss", Field: "weekly_boss_done", Label: "周本", Icon: "swords", Color: "#7f5af0"},
	{Key: "alliance", Field: "weekly_alliance_done", Label: "联盟行动", Icon: "users", Color: "#e45858"},
	{Key: "points", Field: "weekly_points_done", Label: "周积分", Icon: "star", Color: "#2cb67d"},
}

// legacyTaskFields are the four columns that predate the registry.  They stay
// readable/resettable/writable even if a future registry is edited, so the
// old API contract and old databases keep working.
var legacyTaskFields = []string{
	"weekly_fishing_done",
	"weekly_boss_done",
	"weekly_alliance_done",
	"weekly_points_done",
}

func taskByKey(key string) (TaskDefinition, bool) {
	for _, td := range taskDefinitions {
		if td.Key == key {
			return td, true
		}
	}
	return TaskDefinition{}, false
}

func taskByField(field string) (TaskDefinition, bool) {
	for _, td := range taskDefinitions {
		if td.Field == field {
			return td, true
		}
	}
	return TaskDefinition{}, false
}

// taskSnapshot returns a copy of the registry so callers cannot mutate the
// global slice while iterating it.
func taskSnapshot() []TaskDefinition {
	out := make([]TaskDefinition, len(taskDefinitions))
	copy(out, taskDefinitions)
	return out
}

// taskQueryFields returns every weekly-task column the backend reads/writes:
// registry fields first, then the legacy columns not already covered.  It is
// the union used by the generic SQL helpers; the complete endpoint only ever
// touches columns returned by taskByKey (a hard whitelist).
func taskQueryFields() []string {
	fields := make([]string, 0, len(taskDefinitions)+len(legacyTaskFields))
	seen := make(map[string]bool, len(taskDefinitions)+len(legacyTaskFields))
	for _, td := range taskDefinitions {
		if !seen[td.Field] {
			seen[td.Field] = true
			fields = append(fields, td.Field)
		}
	}
	for _, field := range legacyTaskFields {
		if !seen[field] {
			seen[field] = true
			fields = append(fields, field)
		}
	}
	return fields
}

// validSQLIdentifier guards the few SQL fragments built with fmt.Sprintf.
func validSQLIdentifier(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		isLetter := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_'
		isDigit := r >= '0' && r <= '9'
		if isLetter || (i > 0 && isDigit) {
			continue
		}
		return false
	}
	return true
}

func validateTaskDefinitions() error {
	keys := make(map[string]bool, len(taskDefinitions))
	fields := make(map[string]bool, len(taskDefinitions))
	for _, td := range taskDefinitions {
		if strings.TrimSpace(td.Key) == "" {
			return errors.New("任务定义缺少 key")
		}
		if !validSQLIdentifier(td.Field) {
			return fmt.Errorf("任务 %q 的字段名 %q 不是合法的 SQL 列名", td.Key, td.Field)
		}
		if keys[td.Key] {
			return fmt.Errorf("任务 key 重复: %s", td.Key)
		}
		if fields[td.Field] {
			return fmt.Errorf("任务字段重复: %s", td.Field)
		}
		keys[td.Key] = true
		fields[td.Field] = true
	}
	return nil
}

// completeTasks marks the selected weekly tasks as done for the selected
// (unbanned) accounts.  Empty accountNames means every unbanned account; empty
// taskKeys means every registered task.  Column names come exclusively from
// taskByKey so the dynamically built SQL can never be injected by a caller.
func (a *App) completeTasks(ctx context.Context, accountNames []string, taskKeys []string) (int64, []string, []WeeklyComboAutoRecord, error) {
	selected := make([]string, 0, len(taskKeys))
	fields := make([]string, 0, len(taskKeys))
	seen := make(map[string]bool, len(taskKeys))
	if len(taskKeys) == 0 {
		for _, td := range taskSnapshot() {
			selected = append(selected, td.Key)
			fields = append(fields, td.Field)
		}
	} else {
		for _, key := range taskKeys {
			td, ok := taskByKey(key)
			if !ok {
				return 0, nil, nil, fmt.Errorf("未知的任务类型: %s", key)
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			selected = append(selected, key)
			fields = append(fields, td.Field)
		}
	}
	if len(fields) == 0 {
		return 0, selected, []WeeklyComboAutoRecord{}, nil
	}

	now := nowBeijing()
	nowText := now.Format(timeLayout)
	setParts := make([]string, 0, len(fields)+1)
	args := make([]any, 0, len(fields)+1+len(accountNames))
	for _, field := range fields {
		setParts = append(setParts, field+" = 1")
	}
	setParts = append(setParts, "updated_at = ?")
	args = append(args, nowText)

	query := "UPDATE accounts SET " + strings.Join(setParts, ", ") + " WHERE banned_until IS NULL"
	if len(accountNames) > 0 {
		placeholders := make([]string, len(accountNames))
		for i, name := range accountNames {
			placeholders[i] = "?"
			args = append(args, name)
		}
		query += " AND account_name IN (" + strings.Join(placeholders, ", ") + ")"
	}

	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, nil, nil, err
	}
	defer tx.Rollback()

	// Inspect the pre-update task flags first. Only accounts whose weekly tasks
	// actually transition from incomplete to complete can be auto-enrolled in
	// the hero-return 3+3+6 planner.
	selectedFields := make(map[string]bool, len(fields))
	for _, field := range fields {
		selectedFields[field] = true
	}
	plans, err := a.planWeeklyComboAutoRecords(ctx, tx, accountNames, selectedFields, now)
	if err != nil {
		return 0, nil, nil, err
	}

	res, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, nil, nil, err
	}
	updated, _ := res.RowsAffected()

	auto, err := a.applyWeeklyComboAutoPlans(ctx, tx, plans, nowText)
	if err != nil {
		return 0, nil, nil, err
	}
	if err := tx.Commit(); err != nil {
		return 0, nil, nil, err
	}
	return updated, selected, auto, nil
}

func stringSliceField(data map[string]any, key string) ([]string, bool, error) {
	raw, ok := data[key]
	if !ok || raw == nil {
		return nil, false, nil
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil, true, fmt.Errorf("%s 必须是字符串数组", key)
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		s, ok := item.(string)
		if !ok {
			return nil, true, fmt.Errorf("%s 必须是字符串数组", key)
		}
		out = append(out, s)
	}
	return out, true, nil
}

func (a *App) handleTasksComplete(w http.ResponseWriter, r *http.Request) {
	data, err := decodeOptionalJSONObject(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "无效的请求数据")
		return
	}
	rawKeys, _, err := stringSliceField(data, "task_keys")
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "无效的请求数据")
		return
	}
	accountNames, _, err := stringSliceField(data, "account_names")
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "无效的请求数据")
		return
	}

	// Resolve the selection up front so unknown keys fail with the documented
	// 400 before anything is written.  An explicit [] means "all tasks".
	selected := make([]string, 0, len(rawKeys))
	seen := make(map[string]bool, len(rawKeys))
	if len(rawKeys) == 0 {
		for _, td := range taskSnapshot() {
			selected = append(selected, td.Key)
		}
	} else {
		for _, key := range rawKeys {
			if _, ok := taskByKey(key); !ok {
				writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("未知的任务类型: %s", key))
				return
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			selected = append(selected, key)
		}
	}

	// Make sure a Sunday-03:00 weekly reset is applied before judging an
	// "incomplete -> complete" transition (the page may have been open across
	// the boundary). Idempotent: it only logs a reset once per week.
	if _, err := a.checkAndAutoReset(r.Context()); err != nil {
		a.log.Errorf("完成周常前检查周常复位失败: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "检查周常刷新失败")
		return
	}

	updated, effectiveKeys, autoRecorded, err := a.completeTasks(r.Context(), accountNames, selected)
	if err != nil {
		a.log.Errorf("完成周常任务时出错: %v", err)
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if effectiveKeys == nil {
		effectiveKeys = []string{}
	}
	if autoRecorded == nil {
		autoRecorded = []WeeklyComboAutoRecord{}
	}
	a.log.Infof("已为 %d 个角色完成周常任务: %s", updated, strings.Join(effectiveKeys, ", "))
	if len(autoRecorded) > 0 {
		names := make([]string, 0, len(autoRecorded))
		for _, rec := range autoRecorded {
			names = append(names, fmt.Sprintf("%s(第%d组)", rec.AccountName, rec.Round))
		}
		a.log.Infof("英雄回归 336 计划自动计入: %s", strings.Join(names, ", "))
	}
	a.hub.Publish("data_updated", nil)
	writeJSON(w, http.StatusOK, map[string]any{
		"success":       true,
		"updated":       updated,
		"task_keys":     effectiveKeys,
		"auto_recorded": autoRecorded,
		"message":       fmt.Sprintf("已为 %d 个角色完成周常任务", updated),
	})
}
