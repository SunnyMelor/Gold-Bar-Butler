package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	serverHeaderName   = "X-GoldBar-Server"
	serverHeaderValue  = "go"
	maxRestartAttempts = 3
	uacGracePeriod     = 20 * time.Second
	serverStartTimeout = 15 * time.Second
)

type Launcher struct {
	baseDir     string
	exePath     string
	oxxnDir     string
	scannerExe  string
	scannerName string
	port        int
	logger      *Logger
	ui          *LauncherUI

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	lifecycleMu sync.Mutex

	stateMu             sync.Mutex
	serverCmd           *exec.Cmd
	serverStart         time.Time
	serverExpected      bool
	serverConflictLog   bool
	startActive         bool
	startGen            uint64
	scannerWasRunning   bool
	scannerRestartCount int
	lastScannerStart    time.Time
	scannerBusy         bool
	keepalive           bool

	closing atomic.Bool

	uploadMu          sync.Mutex
	reportsSeeded     bool
	knownReports      map[string]struct{}
	transientAttempts map[string]int
	watcherCancel     context.CancelFunc
	watcherWG         sync.WaitGroup
	lastErrorBeep     time.Time
	logOffset         int64
	httpClient        *http.Client
	healthClient      *http.Client
	disableBeep       bool
}

func newLauncher(baseDir string, port int) (*Launcher, error) {
	exePath, err := os.Executable()
	if err != nil {
		return nil, err
	}
	exePath, _ = filepath.Abs(exePath)
	oxxnDir := filepath.Join(baseDir, "onnx")
	if _, statErr := os.Stat(oxxnDir); statErr != nil {
		alt := filepath.Join(baseDir, "oxxn")
		if _, altErr := os.Stat(alt); altErr == nil {
			oxxnDir = alt
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	uploadTransport := &http.Transport{
		Proxy:             nil, // always talk to the local backend directly; never use a system proxy
		DisableKeepAlives: true,
	}
	l := &Launcher{
		baseDir:           baseDir,
		exePath:           exePath,
		oxxnDir:           oxxnDir,
		scannerExe:        filepath.Join(oxxnDir, "my_rust_project.exe"),
		scannerName:       "my_rust_project.exe",
		port:              port,
		logger:            newLogger("launcher", baseDir, true),
		ctx:               ctx,
		cancel:            cancel,
		keepalive:         true,
		knownReports:      make(map[string]struct{}),
		transientAttempts: make(map[string]int),
		httpClient:        &http.Client{Timeout: 10 * time.Second, Transport: uploadTransport},
		healthClient:      &http.Client{Timeout: 900 * time.Millisecond, Transport: uploadTransport},
	}
	if info, statErr := os.Stat(filepath.Join(oxxnDir, "screenshot.log")); statErr == nil {
		// Tail from the current end instead of replaying the whole history on
		// every launcher start.
		l.logOffset = info.Size()
	}
	return l, nil
}

func (l *Launcher) log(message string) {
	if l.logger != nil {
		l.logger.Info(message)
	}
	if l.ui != nil {
		l.ui.appendLog(message)
	}
}

func (l *Launcher) logf(format string, args ...any) {
	l.log(fmt.Sprintf(format, args...))
}

func (l *Launcher) appendServerLine(line string) {
	if l.ui != nil {
		l.ui.appendServerLine("[Server] " + line)
	}
}

func runLauncher(baseDir string, port int, autostart bool) int {
	_, _ = archiveOldLogs(baseDir)
	l, err := newLauncher(baseDir, port)
	if err != nil {
		showNativeError("启动失败", "启动器初始化失败: "+err.Error())
		return 1
	}
	ui, err := newLauncherUI(l)
	if err != nil {
		showNativeError("启动失败", "启动器界面创建失败: "+err.Error())
		return 2
	}
	l.ui = ui
	defer l.shutdown()

	l.wg.Add(2)
	go func() { defer l.wg.Done(); l.monitorLoop() }()
	go func() { defer l.wg.Done(); l.clockLoop() }()

	l.log("简洁启动器已就绪 - 心跳检测功能已集成")
	if _, statErr := os.Stat(l.scannerExe); statErr == nil {
		l.log("运行环境检查通过（Go 原生程序，无需 Python）。")
	} else {
		l.logf("警告: 未找到扫描器 %s，请确认压缩包完整。", l.scannerExe)
	}
	if autostart {
		go func() {
			time.Sleep(400 * time.Millisecond)
			l.startAllServices()
		}()
	}
	ui.run()
	return 0
}

func (l *Launcher) shutdown() {
	l.closing.Store(true)
	l.cancel()
	l.stopUploadWatcher()
	l.wg.Wait()
	if l.httpClient != nil {
		l.httpClient.CloseIdleConnections()
		l.healthClient.CloseIdleConnections()
	}
}

func (l *Launcher) clockLoop() {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-l.ctx.Done():
			return
		case now := <-ticker.C:
			if l.ui != nil {
				l.ui.setClock(now.Format("15:04:05"))
			}
		}
	}
}

// ---------------------------------------------------------------------------
// Health probing and supervising
// ---------------------------------------------------------------------------

func (l *Launcher) probeServer() bool {
	ctx, cancel := context.WithTimeout(l.ctx, 900*time.Millisecond)
	defer cancel()
	url := fmt.Sprintf("http://127.0.0.1:%d/api/status", l.port)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	resp, err := l.healthClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	return resp.StatusCode == http.StatusOK && resp.Header.Get(serverHeaderName) == serverHeaderValue
}

func (l *Launcher) monitorLoop() {
	// First status update happens promptly after the window starts.
	l.monitorTick()
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-l.ctx.Done():
			return
		case <-ticker.C:
			l.monitorTick()
		}
	}
}

func (l *Launcher) monitorTick() {
	if l.closing.Load() {
		return
	}
	listening := checkPort(l.port)
	serverStatus := "未启动"
	serverTone := toneMuted
	if listening {
		if l.probeServer() {
			serverStatus, serverTone = "运行中", toneSuccess
			l.stateMu.Lock()
			l.serverConflictLog = false
			l.stateMu.Unlock()
		} else {
			serverStatus, serverTone = "端口被占用", toneError
			l.stateMu.Lock()
			if !l.serverConflictLog {
				l.serverConflictLog = true
				l.stateMu.Unlock()
				l.logf("Web端口 %d 已被其他程序占用，请关闭占用端口的程序后重试。", l.port)
			} else {
				l.stateMu.Unlock()
			}
		}
	} else {
		l.stateMu.Lock()
		cmd, started, expected := l.serverCmd, l.serverStart, l.serverExpected
		l.serverConflictLog = false
		l.stateMu.Unlock()
		if expected && cmd != nil && !started.IsZero() {
			if time.Since(started) < serverStartTimeout {
				serverStatus, serverTone = "正在启动...", toneWarning
			} else {
				serverStatus, serverTone = "启动失败", toneError
			}
		}
	}
	if l.ui != nil {
		l.ui.setServerStatus(serverStatus, serverTone)
	}

	now := time.Now()
	running := isProcessRunning(l.scannerName)
	scannerStatus := "未启动"
	scannerTone := toneMuted
	var triggerAuto bool
	var restartNumber int
	l.stateMu.Lock()
	if running {
		l.scannerWasRunning = true
		scannerStatus, scannerTone = "运行中", toneSuccess
	} else if l.scannerBusy {
		// A start or restart is waiting for UAC / process startup. Do not
		// mistake a slow UAC prompt for an unexpected crash and double-start.
		scannerStatus, scannerTone = "启动中...", toneWarning
	} else {
		inGrace := !l.lastScannerStart.IsZero() && now.Sub(l.lastScannerStart) < uacGracePeriod
		if inGrace {
			scannerStatus, scannerTone = "启动中...", toneWarning
		} else {
			scannerStatus, scannerTone = "未启动", toneMuted
			if l.keepalive && l.scannerWasRunning && l.scannerRestartCount < maxRestartAttempts {
				l.scannerWasRunning = false
				l.scannerRestartCount++
				restartNumber = l.scannerRestartCount
				triggerAuto = true
			}
		}
	}
	l.stateMu.Unlock()
	if l.ui != nil {
		l.ui.setScannerStatus(scannerStatus, scannerTone)
	}
	if triggerAuto {
		l.log("检测到扫描器意外停止，将自动重启...")
		go l.autoRestartScanner(restartNumber)
	}
}

func (l *Launcher) autoRestartScanner(number int) {
	if l.closing.Load() {
		return
	}
	l.lifecycleMu.Lock()
	defer l.lifecycleMu.Unlock()
	if l.closing.Load() {
		return
	}
	l.stateMu.Lock()
	allowed := l.keepalive && l.scannerRestartCount == number
	l.stateMu.Unlock()
	if !allowed {
		return
	}
	l.logf("自动重启扫描器 (第%d次)", number)
	l.restartScannerLocked(false)
}

func (l *Launcher) toggleKeepalive(enabled bool) {
	l.stateMu.Lock()
	l.keepalive = enabled
	l.stateMu.Unlock()
	if enabled {
		l.log("智能保活已启用 (心跳检测: 3秒间隔)")
	} else {
		l.log("智能保活已禁用")
	}
	if l.ui != nil {
		l.ui.setHeartbeatEnabled(enabled)
	}
}

// ---------------------------------------------------------------------------
// Start / stop lifecycle
// ---------------------------------------------------------------------------

func (l *Launcher) startAllServices() {
	if l.closing.Load() {
		return
	}
	l.lifecycleMu.Lock()
	defer l.lifecycleMu.Unlock()
	if l.closing.Load() {
		return
	}
	l.stateMu.Lock()
	if l.startActive {
		l.stateMu.Unlock()
		l.log("服务已在运行中，无需重复启动。")
		return
	}
	l.stateMu.Unlock()

	l.log("正在启动所有服务...")
	if !l.ensureServerRunning() {
		return
	}
	if l.closing.Load() {
		return
	}
	l.stateMu.Lock()
	if l.closing.Load() {
		l.stateMu.Unlock()
		return
	}
	gen := l.startGen + 1
	l.startGen = gen
	l.stateMu.Unlock()

	if !l.startScanner(true) {
		// Server may still be running; leave it usable and let the user retry.
		return
	}
	l.stateMu.Lock()
	l.startActive = true
	l.stateMu.Unlock()
	l.log("所有服务启动命令已发送！请观察状态指示灯。")
	time.AfterFunc(30*time.Second, func() { l.checkStartupSuccess(gen) })
}

func (l *Launcher) ensureServerRunning() bool {
	if checkPort(l.port) {
		if l.probeServer() {
			l.stateMu.Lock()
			l.serverExpected = true
			l.stateMu.Unlock()
			l.log("Web服务器已在运行中")
			return true
		}
		l.logf("Web服务器启动失败：端口 %d 已被其他程序占用。请关闭占用端口的程序后重试。", l.port)
		if l.ui != nil {
			l.ui.error("启动失败", fmt.Sprintf("端口 %d 已被其他程序占用。\n请关闭占用该端口的程序后重试。", l.port))
		}
		return false
	}

	l.log("正在启动Web服务器...")
	readPipe, writePipe, err := os.Pipe()
	if err != nil {
		l.logf("启动服务器失败: %v", err)
		return false
	}
	cmd := exec.Command(l.exePath, "--server", "--port", strconv.Itoa(l.port), "--base", l.baseDir)
	cmd.Dir = l.baseDir
	cmd.Stdout = writePipe
	cmd.Stderr = writePipe
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	if err := cmd.Start(); err != nil {
		_ = readPipe.Close()
		_ = writePipe.Close()
		l.logf("启动服务器失败: %v", err)
		if l.ui != nil {
			l.ui.error("启动失败", "无法启动 Web 服务器: "+err.Error())
		}
		return false
	}
	_ = writePipe.Close()
	now := time.Now()
	l.stateMu.Lock()
	l.serverCmd = cmd
	l.serverStart = now
	l.serverExpected = true
	l.stateMu.Unlock()
	l.log("Web服务器进程已启动")

	go l.readServerOutput(readPipe)
	go func() {
		waitErr := cmd.Wait()
		_ = readPipe.Close()
		l.stateMu.Lock()
		wasCurrent := l.serverCmd == cmd
		if wasCurrent {
			l.serverCmd = nil
			l.serverExpected = false
		}
		l.stateMu.Unlock()
		if wasCurrent && !l.closing.Load() {
			if waitErr != nil && !errors.Is(waitErr, os.ErrProcessDone) {
				l.logf("Web服务器进程已退出: %v", waitErr)
			} else {
				l.log("Web服务器进程已退出")
			}
		}
	}()

	deadline := time.Now().Add(serverStartTimeout)
	for time.Now().Before(deadline) {
		if l.closing.Load() {
			return false
		}
		if l.probeServer() {
			l.log("Web服务器已就绪")
			return true
		}
		l.stateMu.Lock()
		exited := l.serverCmd == nil
		l.stateMu.Unlock()
		if exited {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	l.log("Web服务器启动失败（等待超时），请查看日志。")
	if l.ui != nil {
		l.ui.error("启动失败", "Web 服务器未能正常启动，请导出日志查看原因。")
	}
	l.stateMu.Lock()
	cmdToStop := l.serverCmd
	l.serverCmd = nil
	l.serverExpected = false
	l.stateMu.Unlock()
	if cmdToStop != nil && cmdToStop.Process != nil {
		_ = cmdToStop.Process.Kill()
	}
	return false
}

func (l *Launcher) readServerOutput(r io.ReadCloser) {
	defer r.Close()
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if strings.TrimSpace(line) != "" {
			l.appendServerLine(line)
		}
	}
}

func (l *Launcher) startScanner(resetRestartCount bool) bool {
	if isProcessRunning(l.scannerName) {
		l.stateMu.Lock()
		l.scannerWasRunning = true
		if resetRestartCount {
			l.scannerRestartCount = 0
		}
		l.stateMu.Unlock()
		l.log("扫描器已在运行中")
		if l.ui != nil {
			l.ui.setScannerStatus("运行中", toneSuccess)
		}
		l.startUploadWatcher()
		return true
	}
	if _, err := os.Stat(l.scannerExe); err != nil {
		l.logf("启动扫描器失败: 找不到 %s", l.scannerExe)
		if l.ui != nil {
			l.ui.setScannerStatus("启动失败", toneError)
			l.ui.error("启动失败", "找不到扫描器程序:\n"+l.scannerExe)
		}
		return false
	}

	l.log("正在启动 Rust 扫描器 (onnx)...")
	l.stateMu.Lock()
	if resetRestartCount {
		l.scannerRestartCount = 0
	}
	l.scannerWasRunning = true
	l.lastScannerStart = time.Now()
	l.scannerBusy = true
	l.stateMu.Unlock()
	if l.ui != nil {
		l.ui.setScannerStatus("启动中...", toneWarning)
	}
	// Run the scanner elevated, with its working directory set to onnx/ and
	// its console hidden, exactly like the original launcher.
	result := shellExecute("runas", l.scannerExe, "", l.oxxnDir, 0)
	if result <= 32 {
		l.logf("启动扫描器失败: ShellExecute 返回 %d（可能取消了 UAC 确认）", result)
		l.stateMu.Lock()
		l.scannerWasRunning = false
		l.lastScannerStart = time.Time{}
		l.scannerBusy = false
		l.stateMu.Unlock()
		if l.ui != nil {
			l.ui.setScannerStatus("启动失败", toneError)
			l.ui.error("启动失败", "扫描器未能启动。\n如果弹出管理员权限确认，请点击“是”后重试。")
		}
		return false
	}
	l.stateMu.Lock()
	l.scannerBusy = false
	l.stateMu.Unlock()
	l.log("Rust 扫描器已启动（若弹出 UAC 请点击确认）")
	l.startUploadWatcher()
	return true
}

// stopScanner stops the elevated scanner. Direct TerminateProcess works when
// the launcher is elevated; otherwise it falls back to an elevated taskkill
// (one UAC prompt), which is the only reliable way to stop a runas process
// from a normal-integrity launcher.
func (l *Launcher) stopScanner() bool {
	l.stopUploadWatcher()
	l.stateMu.Lock()
	wasRunning := l.scannerWasRunning
	l.scannerWasRunning = false
	l.lastScannerStart = time.Time{}
	l.scannerBusy = true
	l.stateMu.Unlock()
	ids := processIDsByName(l.scannerName)
	if len(ids) == 0 {
		l.stateMu.Lock()
		l.scannerBusy = false
		l.stateMu.Unlock()
		l.log("扫描器未在运行")
		if l.ui != nil {
			l.ui.setScannerStatus("未启动", toneMuted)
		}
		return true
	}
	remaining, _ := terminateProcesses(l.scannerName)
	killed := remaining == 0
	if !killed {
		l.log("扫描器以管理员身份运行，正在请求管理员权限停止...")
		killed = terminateWithTaskkill(l.scannerName)
	}
	if killed {
		l.stateMu.Lock()
		l.scannerBusy = false
		l.stateMu.Unlock()
		l.log("扫描器已停止")
		if l.ui != nil {
			l.ui.setScannerStatus("未启动", toneMuted)
		}
		return true
	}
	l.stateMu.Lock()
	l.scannerBusy = false
	l.stateMu.Unlock()
	l.log("停止扫描器失败：未能获得管理员权限或扫描器无响应。")
	if wasRunning && l.ui != nil {
		// Tell the truth: if it is still alive, keep showing it as running.
		if isProcessRunning(l.scannerName) {
			l.ui.setScannerStatus("运行中", toneSuccess)
		}
	}
	return false
}

func (l *Launcher) stopServer() {
	l.stateMu.Lock()
	cmd := l.serverCmd
	l.serverCmd = nil
	l.serverExpected = false
	l.serverStart = time.Time{}
	l.stateMu.Unlock()
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
		for i := 0; i < 20 && checkPort(l.port); i++ {
			time.Sleep(50 * time.Millisecond)
		}
		l.log("Web服务器已停止")
		return
	}
	if checkPort(l.port) {
		if l.probeServer() {
			l.log("Web服务器不是由本启动器启动的，未停止。")
		} else {
			l.log("Web服务器未在运行（端口被其他程序占用）。")
		}
	} else {
		l.log("Web服务器未在运行")
	}
}

func (l *Launcher) stopAllServices() {
	l.lifecycleMu.Lock()
	defer l.lifecycleMu.Unlock()
	l.stateMu.Lock()
	l.startActive = false
	l.startGen++
	l.scannerBusy = true
	l.stateMu.Unlock()
	l.log("正在停止所有服务...")
	l.stopScanner()
	l.stopServer()
	l.stateMu.Lock()
	l.scannerBusy = false
	l.stateMu.Unlock()
	l.log("所有服务已停止")
	if l.ui != nil {
		status := "未启动"
		tone := toneMuted
		if checkPort(l.port) {
			status, tone = "端口被占用", toneError
		}
		l.ui.setServerStatus(status, tone)
		l.ui.setScannerStatus("未启动", toneMuted)
	}
}

func (l *Launcher) restartScanner(manual bool) {
	if l.closing.Load() {
		return
	}
	l.lifecycleMu.Lock()
	defer l.lifecycleMu.Unlock()
	if l.closing.Load() {
		return
	}
	l.restartScannerLocked(manual)
}

func (l *Launcher) restartScannerLocked(manual bool) {
	l.log("正在重启扫描器...")
	l.stateMu.Lock()
	l.scannerBusy = true
	l.stateMu.Unlock()
	l.stopScanner()
	select {
	case <-l.ctx.Done():
		l.stateMu.Lock()
		l.scannerBusy = false
		l.stateMu.Unlock()
		return
	case <-time.After(2 * time.Second):
	}
	if l.closing.Load() {
		l.stateMu.Lock()
		l.scannerBusy = false
		l.stateMu.Unlock()
		return
	}
	if !manual {
		l.stateMu.Lock()
		allowed := l.keepalive
		l.stateMu.Unlock()
		if !allowed {
			l.stateMu.Lock()
			l.scannerBusy = false
			l.stateMu.Unlock()
			return
		}
	}
	l.startScanner(manual)
	l.log("扫描器重启请求已发送")
}

func (l *Launcher) checkStartupSuccess(gen uint64) {
	if l.closing.Load() {
		return
	}
	l.stateMu.Lock()
	relevant := l.startActive && l.startGen == gen
	l.stateMu.Unlock()
	if !relevant {
		return
	}
	serverOK := l.probeServer()
	scannerOK := isProcessRunning(l.scannerName)
	if serverOK && scannerOK {
		l.log("所有服务均已成功启动。")
		return
	}
	l.log("启动失败：一个或多个服务未能成功运行。")
	if l.ui != nil {
		l.ui.error("启动失败", "一个或多个服务未能成功运行。\n将自动为您导出日志文件以便分析问题。")
	}
	l.exportLogs(true)
	l.stateMu.Lock()
	if l.startGen == gen {
		l.startActive = false
	}
	l.stateMu.Unlock()
}

// ---------------------------------------------------------------------------
// Buttons and shutdown confirmation
// ---------------------------------------------------------------------------

func (l *Launcher) openDashboard() {
	url := fmt.Sprintf("http://localhost:%d", l.port)
	if openURL(url) {
		l.logf("已打开主面板: %s", url)
	} else {
		l.logf("无法打开浏览器，请手动访问: %s", url)
	}
}

func (l *Launcher) exportLogs(showMessage bool) {
	l.log("正在导出日志文件...")
	appLog := filepath.Join(l.baseDir, "logs", "app.log")
	if _, err := os.Stat(appLog); err != nil {
		l.log("警告: 未找到日志文件 app.log，已跳过。")
	}
	path, err := exportLogs(l.baseDir)
	if err != nil {
		l.logf("导出日志失败: %v", err)
		if showMessage && l.ui != nil {
			l.ui.error("导出失败", "导出日志时发生错误: "+err.Error())
		}
		return
	}
	l.logf("日志导出成功！已保存至: %s", path)
	if showMessage && l.ui != nil {
		l.ui.info("导出成功", "日志已成功导出到 "+path)
	}
}

// confirmExit runs on the window's UI thread. Returning false cancels close.
func (l *Launcher) confirmExit() bool {
	if l.ui == nil {
		return true
	}
	if !l.ui.confirmExit() {
		return false
	}
	l.closing.Store(true)
	l.stateMu.Lock()
	l.keepalive = false
	l.stateMu.Unlock()
	l.cancel()
	l.log("正在关闭启动器...")
	l.stopAllServices()
	return true
}

// ---------------------------------------------------------------------------
// Small helper used by tests and diagnostics
// ---------------------------------------------------------------------------

func (l *Launcher) statusSnapshot() (server, scanner string) {
	if l.probeServer() {
		server = "running"
	} else if checkPort(l.port) {
		server = "conflict"
	} else {
		server = "stopped"
	}
	if isProcessRunning(l.scannerName) {
		scanner = "running"
	} else {
		scanner = "stopped"
	}
	return
}
