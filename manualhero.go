package main

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"
)

// HeroReturnActiveDays is how long the in-game "hero return" (回归激活) lasts
// after the player logs in once the offline period is complete.  The manual
// tracker always presents the 7-day mode; the 6-day variant and regular-return
// calendar rules are left to the player.
const HeroReturnActiveDays = 7

// heroTrackerReadyAt reports whether a manual tracker has been active for the
// full offline period (15 days) at the given time.  Malformed timestamps are
// treated as "not ready" so a broken row can never auto-enrol or be stopped as
// if it had completed the offline period.
func heroTrackerReadyAt(started string, now time.Time) bool {
	t, ok := parseHeroTime(started)
	if !ok {
		return false
	}
	return now.Sub(t) >= HeroReturnDays*24*time.Hour
}

// handleManualHeroReturn starts or stops the manual "卡英雄回归" timer.
//
//	POST /api/hero-return/manual {"account_name":"...","action":"start|stop"}
//
// A manual start records the current Beijing time in
// accounts.hero_return_started_at.  Starting an already-active account keeps
// the original start time so a double click never silently restarts the
// countdown.  A fresh start clears any previous 336/double-window planner
// state, because it begins a brand-new hero-return cycle.
//
// Stopping a READY tracker (>=15 offline days) is treated as "I logged back
// in": if no double window has been recorded yet, hero_double_started_at is
// set to now, which starts the seven-day double window used by the 3+3+6
// planner. Stopping a still-counting tracker is just a cancellation and does
// not start a window.
func (a *App) handleManualHeroReturn(w http.ResponseWriter, r *http.Request) {
	data, err := decodeJSONObject(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "无效的请求数据")
		return
	}
	accountName, ok := stringField(data, "account_name")
	accountName = strings.TrimSpace(accountName)
	if !ok || accountName == "" {
		writeJSONError(w, http.StatusBadRequest, "缺少 account_name")
		return
	}
	action, _ := stringField(data, "action")
	action = strings.TrimSpace(strings.ToLower(action))
	if action != "start" && action != "stop" {
		writeJSONError(w, http.StatusBadRequest, "action 必须是 start 或 stop")
		return
	}

	ctx := r.Context()
	var existing, existingDouble sql.NullString
	err = a.db.QueryRowContext(ctx, "SELECT hero_return_started_at, hero_double_started_at FROM accounts WHERE account_name = ?", accountName).Scan(&existing, &existingDouble)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSONError(w, http.StatusNotFound, "未找到指定的角色")
		return
	}
	if err != nil {
		a.log.Errorf("读取卡英雄回归状态失败: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "读取卡英雄回归状态失败")
		return
	}

	nowTime := nowBeijing()
	now := nowTime.Format(timeLayout)
	message := ""
	var started *string
	var doubleOut any
	var doubleStarted bool
	if existingDouble.Valid && existingDouble.String != "" {
		doubleOut = existingDouble.String
	}
	switch action {
	case "start":
		if existing.Valid && existing.String != "" {
			value := existing.String
			started = &value
			message = "该角色已在卡英雄回归中"
		} else {
			if _, err = a.db.ExecContext(ctx,
				"UPDATE accounts SET hero_return_started_at = ?, hero_double_started_at = NULL, weekly_combo_done_at = NULL, weekly_combo_rounds = 0, updated_at = ? WHERE account_name = ?",
				now, now, accountName); err != nil {
				a.log.Errorf("开始卡英雄回归失败: %v", err)
				writeJSONError(w, http.StatusInternalServerError, "开始卡英雄回归失败")
				return
			}
			value := now
			started = &value
			doubleOut = nil
			message = "已开始卡英雄回归：请勿登录该账号"
			a.log.Infof("手动开始卡英雄回归: %s", accountName)
		}
	case "stop":
		// A READY tracker has already served the 15 offline days. Ending it
		// without an existing window means the player just logged in and
		// activated the return: remember that moment as the double-window start.
		if existing.Valid && existing.String != "" && (!existingDouble.Valid || existingDouble.String == "") {
			if heroTrackerReadyAt(existing.String, nowTime) {
				if _, err = a.db.ExecContext(ctx,
					"UPDATE accounts SET hero_return_started_at = NULL, hero_double_started_at = ?, updated_at = ? WHERE account_name = ?",
					now, now, accountName); err != nil {
					a.log.Errorf("结束卡英雄回归失败: %v", err)
					writeJSONError(w, http.StatusInternalServerError, "结束卡英雄回归失败")
					return
				}
				doubleStarted = true
				doubleOut = now
				message = "已结束卡英雄回归：已登录回归，7 天双倍窗口从现在开始"
			}
		}
		if !doubleStarted {
			if _, err = a.db.ExecContext(ctx,
				"UPDATE accounts SET hero_return_started_at = NULL, updated_at = ? WHERE account_name = ?",
				now, accountName); err != nil {
				a.log.Errorf("结束卡英雄回归失败: %v", err)
				writeJSONError(w, http.StatusInternalServerError, "结束卡英雄回归失败")
				return
			}
			message = "已结束卡英雄回归"
		}
		a.log.Infof("手动结束卡英雄回归: %s", accountName)
	}

	// Publish after the write so every open page refreshes its highlight,
	// progress and top reminder from one consistent snapshot.
	if a.hub != nil {
		a.hub.Publish("data_updated", nil)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success":               true,
		"message":               message,
		"account_name":          accountName,
		"action":                action,
		"started_at":            started,
		"offline_days":          HeroReturnDays,
		"active_days":           HeroReturnActiveDays,
		"double_started_at":     doubleOut,
		"double_window_started": doubleStarted,
	})
}
