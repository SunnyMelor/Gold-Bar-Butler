package main

import (
	"context"
	"encoding/csv"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

func extractServerName(windowTitle string) string {
	if windowTitle != "" && strings.Contains(windowTitle, " - ") && strings.Contains(windowTitle, " - 明日之后") {
		parts := strings.Split(windowTitle, " - ")
		if len(parts) >= 3 {
			return strings.TrimSpace(parts[len(parts)-2])
		}
	}
	return "未知服务器"
}

func (a *App) progress(percent int, message string) {
	a.hub.Publish("export_progress", map[string]any{"percent": percent, "message": message})
}

// runExport is the Go equivalent of the old Socket.IO start_export handler.
// It emits the same progress/finished events, writes the same CSV content and
// returns the same relative path in the completion event.
func (a *App) runExport() {
	a.exportMu.Lock()
	defer a.exportMu.Unlock()

	a.log.Info("收到CSV导出请求，开始处理...")
	exportFinished := func(success bool, path, errText string) {
		if success {
			a.hub.Publish("export_finished", map[string]any{"success": true, "path": path})
		} else {
			a.hub.Publish("export_finished", map[string]any{"success": false, "error": errText})
		}
	}
	ctx := context.Background()

	a.progress(5, "正在初始化...")
	accounts, err := a.getAccountsData(ctx)
	if err != nil {
		a.log.Errorf("生成CSV时出错: %v", err)
		exportFinished(false, "", err.Error())
		return
	}
	if len(accounts) == 0 {
		a.log.Warn("没有可导出的数据")
		exportFinished(false, "", "没有可导出的数据")
		return
	}

	sort.SliceStable(accounts, func(i, j int) bool {
		return naturalLess(accounts[i].AccountName, accounts[j].AccountName)
	})
	totalAccounts := len(accounts)
	a.log.Infof("成功获取并排序 %d 条账号数据。", totalAccounts)
	a.progress(15, fmt.Sprintf("已获取并排序 %d 条账号数据...", totalAccounts))
	time.Sleep(100 * time.Millisecond)

	if err := os.MkdirAll(filepath.Join(a.baseDir, "downloads"), 0o755); err != nil {
		a.log.Errorf("生成CSV时出错: %v", err)
		exportFinished(false, "", err.Error())
		return
	}
	filename := "金条数据_" + nowBeijing().Format("20060102_150405") + ".csv"
	relativePath := filepath.Join("downloads", filename)
	absPath := filepath.Join(a.baseDir, "downloads", filename)

	a.progress(25, "正在生成CSV文件...")
	time.Sleep(100 * time.Millisecond)

	file, err := os.Create(absPath)
	if err != nil {
		a.log.Errorf("生成CSV时出错: %v", err)
		exportFinished(false, "", err.Error())
		return
	}
	writeErr := func() error {
		defer file.Close()
		if _, err := file.Write([]byte{0xEF, 0xBB, 0xBF}); err != nil {
			return err
		}
		w := csv.NewWriter(file)
		w.UseCRLF = true
		if err := w.Write([]string{"服务器", "角色名称", "金条数", "状态"}); err != nil {
			return err
		}
		a.progress(35, "表头已生成，正在填充数据...")
		time.Sleep(100 * time.Millisecond)
		for i, account := range accounts {
			serverName := extractServerName(account.WindowTitle)
			status := ""
			if account.BannedUntil != nil && *account.BannedUntil != "" {
				status = "封禁中"
			}
			if err := w.Write([]string{
				serverName,
				account.AccountName,
				strconv.FormatInt(account.GoldQuantity, 10),
				status,
			}); err != nil {
				return err
			}
			progress := 35 + int(float64(i+1)/float64(totalAccounts)*55)
			if i%10 == 0 || i == totalAccounts-1 {
				a.progress(progress, fmt.Sprintf("正在处理: %s (%d/%d)", account.AccountName, i+1, totalAccounts))
				time.Sleep(10 * time.Millisecond)
			}
		}
		w.Flush()
		return w.Error()
	}()
	if writeErr != nil {
		a.log.Errorf("生成CSV时出错: %v", writeErr)
		exportFinished(false, "", writeErr.Error())
		return
	}

	a.progress(95, "数据写入完成，正在完成导出...")
	time.Sleep(100 * time.Millisecond)
	a.log.Infof("数据已成功导出到: %s", relativePath)
	a.progress(100, "导出完成！")
	exportFinished(true, relativePath, "")
}

// runInitialization mirrors the first-run progress dialog flow.  In the Go
// server the database is always prepared before the listener starts, so the
// dashboard normally skips this, but keeping the event contract means an old
// in-memory page or manual trigger behaves exactly like before.
func (a *App) runInitialization() {
	ctx := context.Background()
	a.hub.Publish("initialization_progress", map[string]any{"percent": 5, "message": "正在准备环境..."})
	time.Sleep(500 * time.Millisecond)
	if err := a.initDatabase(ctx); err != nil {
		a.log.Errorf("数据库初始化过程中出错: %v", err)
		a.hub.Publish("initialization_failed", map[string]any{"error": err.Error()})
		return
	}
	steps := []struct {
		percent int
		message string
	}{
		{20, "创建核心记录表 (records)..."},
		{40, "创建账号信息表 (accounts)..."},
		{60, "创建分组信息表 (groups)..."},
		{70, "创建自动复位日志表..."},
		{75, "创建天数追踪表..."},
		{80, "创建查询索引..."},
		{90, "检查并更新表结构..."},
	}
	for _, step := range steps {
		a.hub.Publish("initialization_progress", map[string]any{"percent": step.percent, "message": step.message})
		time.Sleep(500 * time.Millisecond)
	}
	a.log.Info("数据库初始化成功。")
	a.hub.Publish("initialization_progress", map[string]any{"percent": 100, "message": "初始化完成！"})
	a.hub.Publish("initialization_finished", nil)
}
