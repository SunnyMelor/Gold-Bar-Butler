package main

import (
	"bytes"
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	_ "modernc.org/sqlite"
)

//go:embed dashboard.html accounts.html history.html groups.html days_tracker.html hero-return.html assets
var htmlFS embed.FS

type App struct {
	baseDir  string
	dbPath   string
	port     int
	db       *sql.DB
	log      *Logger
	hub      *EventHub
	exportMu sync.Mutex
}

func newApp(baseDir, dbPath string, port int, logger *Logger) (*App, error) {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}
	// One connection makes every multi-statement operation naturally
	// serialized, is plenty for a personal dashboard, and removes any chance
	// of SQLITE_BUSY between concurrent HTTP handlers.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA busy_timeout = 15000"); err != nil {
		_ = db.Close()
		return nil, err
	}
	app := &App{
		baseDir: baseDir,
		dbPath:  dbPath,
		port:    port,
		db:      db,
		log:     logger,
		hub:     newEventHub(),
	}
	if err := app.initDatabase(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	return app, nil
}

func (a *App) close() {
	if a.db != nil {
		_ = a.db.Close()
	}
}

// apiNoCacheWriter preserves http.Flusher so the SSE handler keeps working
// through the middleware.
type apiNoCacheWriter struct {
	http.ResponseWriter
}

func (w *apiNoCacheWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *apiNoCacheWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// publishDataUpdated tells every open page that persisted data changed. Pages
// that support live sync (dashboard, hero-return, history, groups) reload from
// one consistent read instead of waiting for their next polling tick.
func (a *App) publishDataUpdated() {
	if a.hub != nil {
		a.hub.Publish("data_updated", nil)
	}
}

func (a *App) routes() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		if _, err := a.checkAndAutoReset(r.Context()); err != nil {
			a.log.Errorf("自动复位检查失败: %v", err)
		}
		a.serveHTML(w, "dashboard.html")
	})
	mux.HandleFunc("GET /history", func(w http.ResponseWriter, r *http.Request) { a.serveHTML(w, "history.html") })
	mux.HandleFunc("GET /accounts", func(w http.ResponseWriter, r *http.Request) { a.serveHTML(w, "accounts.html") })
	mux.HandleFunc("GET /groups", func(w http.ResponseWriter, r *http.Request) { a.serveHTML(w, "groups.html") })
	mux.HandleFunc("GET /days-tracker", func(w http.ResponseWriter, r *http.Request) { a.serveHTML(w, "days_tracker.html") })
	mux.HandleFunc("GET /hero-return", func(w http.ResponseWriter, r *http.Request) { a.serveHTML(w, "hero-return.html") })
	mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		data, err := htmlFS.ReadFile("assets/app.ico")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/x-icon")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(data)
	})
	// Shared frontend assets live under assets/ and are embedded into the
	// binary.  Content types are pinned by extension (Windows registry MIME
	// mappings are not trustworthy for .js/.css on every machine).
	assetsFS, err := fs.Sub(htmlFS, "assets")
	if err != nil {
		panic(fmt.Sprintf("embedded assets missing: %v", err))
	}
	assetFiles := http.StripPrefix("/assets/", http.FileServer(http.FS(assetsFS)))
	mux.HandleFunc("GET /assets/{name...}", func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-cache")
		switch strings.ToLower(filepath.Ext(r.URL.Path)) {
		case ".css":
			h.Set("Content-Type", "text/css; charset=utf-8")
		case ".js":
			h.Set("Content-Type", "application/javascript; charset=utf-8")
		case ".svg":
			h.Set("Content-Type", "image/svg+xml")
		case ".ico":
			h.Set("Content-Type", "image/x-icon")
		case ".json", ".webmanifest":
			h.Set("Content-Type", "application/json; charset=utf-8")
		case ".manifest":
			h.Set("Content-Type", "text/cache-manifest; charset=utf-8")
		}
		assetFiles.ServeHTTP(w, r)
	})

	// The dashboard still requests this exact URL. It now returns a small
	// local compatibility shim instead of a Socket.IO bundle.
	mux.HandleFunc("GET /socket.io/socket.io.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = io.WriteString(w, socketShimJS)
	})

	mux.HandleFunc("GET /api/events", a.handleEvents)
	mux.HandleFunc("POST /api/socket-emit", a.handleSocketEmit)
	mux.HandleFunc("POST /api/export", a.handleExportTrigger)
	mux.HandleFunc("POST /api/initialize", a.handleInitializeTrigger)

	mux.HandleFunc("POST /api/record", a.handleRecord)
	mux.HandleFunc("GET /api/meta", a.handleMeta)
	mux.HandleFunc("GET /api/hero-return", a.handleHeroReturn)
	mux.HandleFunc("POST /api/hero-return/manual", a.handleManualHeroReturn)
	mux.HandleFunc("POST /api/weekly-combo", a.handleWeeklyCombo)
	mux.HandleFunc("GET /api/overview", a.handleOverview)
	mux.HandleFunc("GET /api/dashboard-state", a.handleDashboardState)
	mux.HandleFunc("POST /api/tasks/complete", a.handleTasksComplete)
	mux.HandleFunc("GET /api/dashboard-data", a.handleDashboardData)
	mux.HandleFunc("GET /api/history-data", a.handleHistoryData)
	mux.HandleFunc("GET /api/account-names", a.handleAccountNames)
	mux.HandleFunc("POST /api/accounts/bulk-update", a.handleBulkUpdate)
	mux.HandleFunc("GET /api/accounts", a.handleGetAccounts)
	mux.HandleFunc("POST /api/accounts", a.handleUpdateAccount)
	mux.HandleFunc("DELETE /api/accounts/{account_name}", a.handleDeleteAccount)

	mux.HandleFunc("POST /api/ban-account", a.handleBanAccount)
	mux.HandleFunc("POST /api/unban-account", a.handleUnbanAccount)
	mux.HandleFunc("POST /api/reset-change", a.handleResetChange)
	mux.HandleFunc("GET /api/auto-reset-log", a.handleAutoResetLog)
	mux.HandleFunc("GET /api/status", a.handleStatus)

	mux.HandleFunc("GET /api/groups", a.handleGetGroups)
	mux.HandleFunc("POST /api/groups", a.handleCreateGroup)
	mux.HandleFunc("PUT /api/groups/{group_id}", a.handleUpdateGroup)
	mux.HandleFunc("DELETE /api/groups/{group_id}", a.handleDeleteGroup)

	mux.HandleFunc("GET /api/days-tracker-entries", a.handleGetDaysTracker)
	mux.HandleFunc("POST /api/days-tracker-entries", a.handleUpsertDaysTracker)
	mux.HandleFunc("PATCH /api/days-tracker-entries/{account_name}", a.handlePatchDaysTracker)
	mux.HandleFunc("DELETE /api/days-tracker-entries/{account_name}", a.handleDeleteDaysTracker)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h := w.Header()
			h.Set("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0")
			h.Set("Pragma", "no-cache")
			h.Set("Expires", "0")
			// Lets the launcher distinguish this backend from an unrelated
			// program (or the legacy Python server) that happens to use 8080.
			h.Set(serverHeaderName, serverHeaderValue)
			w = &apiNoCacheWriter{ResponseWriter: w}
		}
		defer func() {
			if rec := recover(); rec != nil {
				a.log.Errorf("请求处理异常 %s %s: %v", r.Method, r.URL.Path, rec)
				if strings.HasPrefix(r.URL.Path, "/api/") {
					writeJSONError(w, http.StatusInternalServerError, "服务器内部错误")
				} else {
					http.Error(w, "服务器内部错误", http.StatusInternalServerError)
				}
			}
		}()
		mux.ServeHTTP(w, r)
	})
}

func (a *App) serveHTML(w http.ResponseWriter, name string) {
	data, err := htmlFS.ReadFile(name)
	if err != nil {
		http.Error(w, "页面文件缺失", http.StatusInternalServerError)
		a.log.Errorf("读取页面文件失败 %s: %v", name, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(data)
}

// ---------------------------------------------------------------------------
// JSON / request helpers
// ---------------------------------------------------------------------------

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]any{"error": message})
}

func decodeJSONBody(r *http.Request, dst any) error {
	if r.Body == nil {
		return errors.New("empty request body")
	}
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, 16<<20))
	dec.UseNumber()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("multiple JSON values")
		}
		return err
	}
	return nil
}

func decodeJSONObject(r *http.Request) (map[string]any, error) {
	var data map[string]any
	if err := decodeJSONBody(r, &data); err != nil {
		return nil, err
	}
	if data == nil {
		return nil, errors.New("JSON body must be an object")
	}
	return data, nil
}

// decodeOptionalJSONObject is the lenient variant used by endpoints that
// accept an omitted body: an empty body or literal null means "{}".  Anything
// else must still be a single JSON object.
func decodeOptionalJSONObject(r *http.Request) (map[string]any, error) {
	if r.Body == nil {
		return map[string]any{}, nil
	}
	defer r.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return map[string]any{}, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var data map[string]any
	if err := dec.Decode(&data); err != nil {
		return nil, err
	}
	if data == nil {
		return map[string]any{}, nil
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, errors.New("multiple JSON values")
		}
		return nil, err
	}
	return data, nil
}

func stringField(data map[string]any, key string) (string, bool) {
	v, ok := data[key]
	if !ok || v == nil {
		return "", false
	}
	s, ok := v.(string)
	return s, ok
}

func int64Field(data map[string]any, key string) (int64, bool, error) {
	v, ok := data[key]
	if !ok || v == nil {
		return 0, false, nil
	}
	switch n := v.(type) {
	case json.Number:
		i, err := n.Int64()
		if err == nil {
			return i, true, nil
		}
		f, ferr := n.Float64()
		if ferr == nil {
			return int64(f), true, nil
		}
		return 0, true, err
	case float64:
		return int64(n), true, nil
	case int64:
		return n, true, nil
	default:
		return 0, true, fmt.Errorf("invalid number for %s", key)
	}
}

// ---------------------------------------------------------------------------
// API handlers: records & dashboard
// ---------------------------------------------------------------------------

func (a *App) handleRecord(w http.ResponseWriter, r *http.Request) {
	data, err := decodeJSONObject(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "无效的请求数据")
		return
	}
	accountName, ok := stringField(data, "account_name")
	if !ok || accountName == "" {
		writeJSONError(w, http.StatusBadRequest, "缺少必要参数")
		return
	}
	quantity, present, qtyErr := int64Field(data, "quantity")
	if !present || qtyErr != nil {
		writeJSONError(w, http.StatusBadRequest, "缺少必要参数")
		return
	}
	windowTitle := ""
	if s, ok := stringField(data, "window_title"); ok {
		windowTitle = s
	}
	update, changed, err := a.applyRecord(r.Context(), accountName, quantity, windowTitle)
	if err != nil {
		a.log.Errorf("记录数据时出错: %v", err)
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	payload := map[string]any{
		"account_name": accountName,
		"new_quantity": update.NewQuantity,
		"new_change":   update.NewChange,
		"last_update":  update.LastUpdate,
		"total_gold":   update.TotalGold,
		"total_change": update.TotalChange,
	}
	a.hub.Publish("update_single_account", payload)
	a.hub.Publish("data_updated", nil)
	if changed {
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": "数据已记录", "changed": true})
		return
	}
	a.log.Infof("账号 %s 的金条数未变化，已更新时间戳并推送刷新信号。", accountName)
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": "数据已同步", "changed": false})
}

func (a *App) handleDashboardData(w http.ResponseWriter, r *http.Request) {
	data, err := a.fetchDashboardData(r.Context())
	if err != nil {
		a.log.Errorf("获取仪表板数据时出错: %v", err)
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, data)
}

// handleDashboardState aggregates everything the main panel needs in one
// round-trip: accounts, per-account dashboard data, hero-return data and the
// frontend meta.  Its side effects match GET /api/accounts: weekly auto-reset
// first (errors only logged), then expired bans are lifted.  It publishes no
// events.
func (a *App) handleDashboardState(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if _, err := a.checkAndAutoReset(ctx); err != nil {
		a.log.Errorf("自动复位检查失败: %v", err)
	}
	if err := a.autoUnbanAccounts(ctx); err != nil {
		a.log.Errorf("自动解封账号时出错: %v", err)
	}
	// Match the hero-return handler: second precision keeps the returned "now"
	// and hero_return.remaining_seconds mutually consistent.
	now := nowBeijing().Truncate(time.Second)
	accounts, err := a.getAccountsData(ctx)
	if err != nil {
		a.log.Errorf("获取账号信息时出错: %v", err)
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	dashboard, err := a.fetchDashboardData(ctx)
	if err != nil {
		a.log.Errorf("获取仪表板数据时出错: %v", err)
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	heroReturn, err := a.getHeroReturnDataAt(ctx, now)
	if err != nil {
		a.log.Errorf("获取英雄回归数据时出错: %v", err)
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"accounts":    accounts,
		"dashboard":   dashboard,
		"hero_return": heroReturn,
		"meta":        metaResponse(),
	})
}

func (a *App) handleHistoryData(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, ok := parseBoundedInt(q.Get("page"), 1, 1, 1_000_000)
	if !ok {
		writeJSONError(w, http.StatusBadRequest, "page 参数无效：应为 1~1000000 的整数")
		return
	}
	perPage, ok := parseBoundedInt(q.Get("per_page"), 20, 1, 100)
	if !ok {
		writeJSONError(w, http.StatusBadRequest, "per_page 参数无效：应为 1~100 的整数")
		return
	}
	dateFilter := strings.TrimSpace(q.Get("date"))
	if dateFilter != "" {
		if _, err := time.ParseInLocation("2006-01-02", dateFilter, beijingZone); err != nil {
			writeJSONError(w, http.StatusBadRequest, "date 参数格式应为 YYYY-MM-DD")
			return
		}
	}
	data, err := a.getHistoryData(r.Context(), page, perPage, q.Get("account_name"), dateFilter)
	if err != nil {
		a.log.Errorf("获取历史数据时出错: %v", err)
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, data)
}

func (a *App) handleAccountNames(w http.ResponseWriter, r *http.Request) {
	// Include names that only exist in old records (imported/legacy databases)
	// so the history filter can still select them. UNION already de-duplicates.
	rows, err := a.db.QueryContext(r.Context(),
		"SELECT account_name FROM accounts UNION SELECT account_name FROM records ORDER BY account_name ASC")
	if err != nil {
		a.log.Errorf("获取账号名称列表时出错: %v", err)
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	names := make([]string, 0)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			a.log.Errorf("获取账号名称列表时出错: %v", err)
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, names)
}

func (a *App) handleGetAccounts(w http.ResponseWriter, r *http.Request) {
	if _, err := a.checkAndAutoReset(r.Context()); err != nil {
		a.log.Errorf("自动复位检查失败: %v", err)
	}
	if err := a.autoUnbanAccounts(r.Context()); err != nil {
		a.log.Errorf("自动解封账号时出错: %v", err)
	}
	data, err := a.getAccountsData(r.Context())
	if err != nil {
		a.log.Errorf("获取账号信息时出错: %v", err)
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, data)
}

func (a *App) handleUpdateAccount(w http.ResponseWriter, r *http.Request) {
	data, err := decodeJSONObject(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "无效的请求数据")
		return
	}
	accountName, ok := stringField(data, "account_name")
	if !ok || accountName == "" {
		writeJSONError(w, http.StatusBadRequest, "缺少账号名称")
		return
	}
	if err := a.updateAccount(r.Context(), data); err != nil {
		a.log.Errorf("更新账号信息时出错: %v", err)
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	a.publishDataUpdated()
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": "账号信息已更新"})
}

func (a *App) handleBulkUpdate(w http.ResponseWriter, r *http.Request) {
	data, err := decodeJSONObject(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "缺少必要参数或参数格式不正确")
		return
	}
	rawNames, ok := data["account_names"]
	namesAny, namesOK := rawNames.([]any)
	updates, updatesOK := data["updates"].(map[string]any)
	if !ok || !namesOK || !updatesOK || len(namesAny) == 0 {
		a.log.Errorf("Bulk update failed due to invalid parameters.")
		writeJSONError(w, http.StatusBadRequest, "缺少必要参数或参数格式不正确")
		return
	}
	accountNames := make([]string, 0, len(namesAny))
	for _, raw := range namesAny {
		name, ok := raw.(string)
		if !ok {
			writeJSONError(w, http.StatusBadRequest, "缺少必要参数或参数格式不正确")
			return
		}
		accountNames = append(accountNames, name)
	}
	count, err := a.bulkUpdateAccounts(r.Context(), accountNames, updates)
	if errors.Is(err, errNoValidFields) {
		writeJSONError(w, http.StatusBadRequest, "没有有效的更新字段")
		return
	}
	if err != nil {
		a.log.Errorf("批量更新账号时发生严重错误: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "服务器内部错误: "+err.Error())
		return
	}
	a.log.Infof("批量更新了 %d 个账号。", count)
	a.publishDataUpdated()
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true, "message": fmt.Sprintf("成功更新 %d 个账号。", count),
		"updated": count, "requested": len(accountNames),
	})
}

func (a *App) handleDeleteAccount(w http.ResponseWriter, r *http.Request) {
	accountName := r.PathValue("account_name")
	deleted, err := a.deleteAccount(r.Context(), accountName)
	if err != nil {
		a.log.Errorf("删除账号时出错: %v", err)
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	a.log.Infof("已删除账号 %s，删除了 %d 条历史记录", accountName, deleted)
	a.publishDataUpdated()
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"message": fmt.Sprintf("已删除账号 %s 及其 %d 条历史记录", accountName, deleted),
	})
}

func (a *App) handleBanAccount(w http.ResponseWriter, r *http.Request) {
	data, err := decodeJSONObject(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "无效的请求数据")
		return
	}
	accountName, ok := stringField(data, "account_name")
	if !ok || accountName == "" {
		writeJSONError(w, http.StatusBadRequest, "缺少 account_name 参数")
		return
	}
	now := nowBeijing()
	unban := time.Date(now.Year(), now.Month(), now.Day()+3, 3, 0, 0, 0, beijingZone)
	unbanStr := unban.Format(timeLayout)
	if _, err := a.db.ExecContext(r.Context(),
		"UPDATE accounts SET banned_until = ? WHERE account_name = ?", unbanStr, accountName); err != nil {
		a.log.Errorf("封禁账号时出错: %v", err)
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	a.log.Infof("账号 %s 已被封禁，解封时间: %s", accountName, unbanStr)
	a.publishDataUpdated()
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "banned_until": unbanStr})
}

func (a *App) handleUnbanAccount(w http.ResponseWriter, r *http.Request) {
	data, err := decodeJSONObject(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "无效的请求数据")
		return
	}
	accountName, ok := stringField(data, "account_name")
	if !ok || accountName == "" {
		writeJSONError(w, http.StatusBadRequest, "缺少 account_name 参数")
		return
	}
	if _, err := a.db.ExecContext(r.Context(),
		"UPDATE accounts SET banned_until = NULL WHERE account_name = ?", accountName); err != nil {
		a.log.Errorf("解封账号时出错: %v", err)
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	a.log.Infof("账号 %s 已被手动解封。", accountName)
	a.publishDataUpdated()
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (a *App) handleResetChange(w http.ResponseWriter, r *http.Request) {
	timestamp, err := a.resetChange(r.Context())
	if err != nil {
		a.log.Errorf("重置变化时出错: %v", err)
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	a.hub.Publish("data_updated", nil)
	a.log.Infof("已重置变化基准时间: %s（变化从此重新累计）", timestamp)
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": "已重置变化（变化从此刻重新累计）"})
}

func (a *App) handleAutoResetLog(w http.ResponseWriter, r *http.Request) {
	data, err := a.getAutoResetLog(r.Context())
	if err != nil {
		a.log.Errorf("获取自动复位日志时出错: %v", err)
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, data)
}

func (a *App) handleStatus(w http.ResponseWriter, r *http.Request) {
	_, err := os.Stat(a.dbPath)
	writeJSON(w, http.StatusOK, map[string]any{
		"is_initialized": err == nil,
		"sse_clients":    a.hub.clientCount(),
	})
}

// ---------------------------------------------------------------------------
// API handlers: groups
// ---------------------------------------------------------------------------

func (a *App) handleGetGroups(w http.ResponseWriter, r *http.Request) {
	data, err := a.getGroups(r.Context())
	if err != nil {
		a.log.Errorf("获取分组列表时出错: %v", err)
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, data)
}

func (a *App) handleCreateGroup(w http.ResponseWriter, r *http.Request) {
	data, err := decodeJSONObject(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "无效的请求数据")
		return
	}
	name, ok := stringField(data, "name")
	if !ok || name == "" {
		writeJSONError(w, http.StatusBadRequest, "分组名称不能为空")
		return
	}
	var notes any = ""
	if v, exists := data["notes"]; exists {
		notes = v
	}
	id, err := a.createGroup(r.Context(), name, notes)
	if isUniqueConstraint(err) {
		writeJSONError(w, http.StatusConflict, "该分组名称已存在")
		return
	}
	if err != nil {
		a.log.Errorf("创建分组时出错: %v", err)
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	a.publishDataUpdated()
	writeJSON(w, http.StatusCreated, map[string]any{"success": true, "message": "分组已创建", "id": id})
}

func (a *App) groupIDFromRequest(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("group_id"), 10, 64)
	if err != nil {
		return 0, false
	}
	return id, true
}

func (a *App) handleUpdateGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := a.groupIDFromRequest(r)
	if !ok {
		writeJSONError(w, http.StatusNotFound, "未找到指定的分组")
		return
	}
	data, err := decodeJSONObject(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "无效的请求数据")
		return
	}
	name, ok := stringField(data, "name")
	if !ok || name == "" {
		writeJSONError(w, http.StatusBadRequest, "分组名称不能为空")
		return
	}
	var notes any // old code: notes = data.get('notes') -> None when omitted
	if v, exists := data["notes"]; exists {
		notes = v
	}
	rows, renamed, err := a.updateGroup(r.Context(), id, name, notes)
	if isUniqueConstraint(err) {
		writeJSONError(w, http.StatusConflict, "该分组名称已存在")
		return
	}
	if err != nil {
		a.log.Errorf("更新分组时出错: %v", err)
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if rows == 0 {
		writeJSONError(w, http.StatusNotFound, "未找到指定的分组")
		return
	}
	a.publishDataUpdated()
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": "分组已更新", "renamed_accounts": renamed})
}

func (a *App) handleDeleteGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := a.groupIDFromRequest(r)
	if !ok {
		writeJSONError(w, http.StatusNotFound, "未找到指定的分组")
		return
	}
	deleted, err := a.deleteGroup(r.Context(), id)
	if err != nil {
		a.log.Errorf("删除分组时出错: %v", err)
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if deleted == 0 {
		writeJSONError(w, http.StatusNotFound, "未找到指定的分组")
		return
	}
	a.log.Infof("已删除分组 ID: %d，并解散了其成员的分组。", id)
	a.publishDataUpdated()
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": "分组已删除"})
}

// ---------------------------------------------------------------------------
// API handlers: days tracker
// ---------------------------------------------------------------------------

func (a *App) handleGetDaysTracker(w http.ResponseWriter, r *http.Request) {
	data, err := a.getDaysTrackerEntries(r.Context())
	if err != nil {
		a.log.Errorf("获取天数追踪条目时出错: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "获取天数追踪条目失败")
		return
	}
	writeJSON(w, http.StatusOK, data)
}

func (a *App) handleUpsertDaysTracker(w http.ResponseWriter, r *http.Request) {
	data, err := decodeJSONObject(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "无效的请求数据")
		return
	}
	accountName, ok := stringField(data, "account_name")
	startDate, dateOK := stringField(data, "start_date")
	accountName = strings.TrimSpace(accountName)
	startDate = strings.TrimSpace(startDate)
	if !ok || accountName == "" || !dateOK || startDate == "" {
		writeJSONError(w, http.StatusBadRequest, "缺少必要参数: account_name 或 start_date")
		return
	}
	if utf8.RuneCountInString(accountName) > 60 {
		writeJSONError(w, http.StatusBadRequest, "角色名称不能超过 60 个字符")
		return
	}
	if _, err := time.ParseInLocation("2006-01-02", startDate, beijingZone); err != nil {
		writeJSONError(w, http.StatusBadRequest, "start_date 格式应为 YYYY-MM-DD")
		return
	}
	notes := ""
	if v, exists := data["notes"]; exists && v != nil {
		s, ok := v.(string)
		if !ok {
			writeJSONError(w, http.StatusBadRequest, "notes 必须是字符串")
			return
		}
		notes = s
	}
	if utf8.RuneCountInString(notes) > 200 {
		writeJSONError(w, http.StatusBadRequest, "备注不能超过 200 个字符")
		return
	}
	if err := a.upsertDaysTrackerEntry(r.Context(), accountName, startDate, notes); err != nil {
		a.log.Errorf("保存天数追踪条目时出错: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "保存天数追踪条目失败")
		return
	}
	a.publishDataUpdated()
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": "天数追踪条目已保存"})
}

// handlePatchDaysTracker partially updates an entry.  Only the fields present
// in the request are written, so "设为今日" (start_date only) cannot clobber a
// notes value edited in another tab.
func (a *App) handlePatchDaysTracker(w http.ResponseWriter, r *http.Request) {
	accountName := strings.TrimSpace(r.PathValue("account_name"))
	if accountName == "" {
		writeJSONError(w, http.StatusBadRequest, "缺少 account_name")
		return
	}
	data, err := decodeJSONObject(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "无效的请求数据")
		return
	}
	var startDate, notes *string
	if v, exists := data["start_date"]; exists {
		s, ok := v.(string)
		s = strings.TrimSpace(s)
		if !ok || s == "" {
			writeJSONError(w, http.StatusBadRequest, "start_date 格式应为 YYYY-MM-DD")
			return
		}
		if _, err := time.ParseInLocation("2006-01-02", s, beijingZone); err != nil {
			writeJSONError(w, http.StatusBadRequest, "start_date 格式应为 YYYY-MM-DD")
			return
		}
		startDate = &s
	}
	if v, exists := data["notes"]; exists && v != nil {
		s, ok := v.(string)
		if !ok {
			writeJSONError(w, http.StatusBadRequest, "notes 必须是字符串")
			return
		}
		if utf8.RuneCountInString(s) > 200 {
			writeJSONError(w, http.StatusBadRequest, "备注不能超过 200 个字符")
			return
		}
		notes = &s
	}
	if startDate == nil && notes == nil {
		writeJSONError(w, http.StatusBadRequest, "至少提供 start_date 或 notes")
		return
	}
	updated, err := a.patchDaysTrackerEntry(r.Context(), accountName, startDate, notes)
	if err != nil {
		a.log.Errorf("更新天数追踪条目时出错: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "更新天数追踪条目失败")
		return
	}
	if !updated {
		writeJSONError(w, http.StatusNotFound, "未找到指定账号的条目")
		return
	}
	a.publishDataUpdated()
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": "天数追踪条目已更新"})
}

func (a *App) handleDeleteDaysTracker(w http.ResponseWriter, r *http.Request) {
	accountName := r.PathValue("account_name")
	deleted, err := a.deleteDaysTrackerEntry(r.Context(), accountName)
	if err != nil {
		a.log.Errorf("删除天数追踪条目时出错: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "删除天数追踪条目失败")
		return
	}
	if deleted == 0 {
		writeJSONError(w, http.StatusNotFound, "未找到指定账号的条目")
		return
	}
	a.publishDataUpdated()
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": "天数追踪条目已删除"})
}

// ---------------------------------------------------------------------------
// Server lifecycle
// ---------------------------------------------------------------------------

func runServer(baseDir string, dbPath string, port int) int {
	logger := newLogger("server", baseDir, true)
	app, err := newApp(baseDir, dbPath, port, logger)
	if err != nil {
		logger.Errorf("服务器初始化失败: %v", err)
		return 1
	}
	defer app.close()
	addr := fmt.Sprintf("0.0.0.0:%d", port)
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		logger.Errorf("Web服务器启动失败（端口 %d）: %v", port, err)
		return 1
	}
	server := &http.Server{
		Handler:           app.routes(),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	logger.Info("金条管家 v1.5 服务器启动")
	logger.Infof("仪表板: http://localhost:%d", port)
	logger.Infof("历史记录: http://localhost:%d/history", port)
	logger.Info("使用标准多线程服务器启动...")

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	done := make(chan struct{})
	go func() {
		select {
		case <-sigCh:
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = server.Shutdown(ctx)
		case <-done:
		}
	}()
	err = server.Serve(listener)
	close(done)
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Errorf("Web服务器异常退出: %v", err)
		return 1
	}
	return 0
}

func defaultDBPath(baseDir string) string {
	return filepath.Join(baseDir, "records.db")
}
