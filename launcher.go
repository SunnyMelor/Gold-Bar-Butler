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

	"golang.org/x/sys/windows"
)

const (
	serverHeaderName   = "X-GoldBar-Server"
	serverHeaderValue  = "go"
	maxRestartAttempts = 3
	uacGracePeriod     = 20 * time.Second
	serverStartTimeout = 15 * time.Second
	// hotkeyConflictWindow is how long a scanner "热键注册失败" log line keeps
	// being shown as the scanner status when the scanner is not running.
	hotkeyConflictWindow = 2 * time.Minute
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
	instance    *launcherInstanceGuard

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	lifecycleMu sync.Mutex

	stateMu               sync.Mutex
	serverCmd             *exec.Cmd
	serverJob             windows.Handle
	serverPID             uint32
	serverAdopted         bool
	serverStart           time.Time
	serverExpected        bool
	serverConflictLog     bool
	startActive           bool
	startGen              uint64
	scannerWasRunning     bool
	scannerRestartCount   int
	lastScannerStart      time.Time
	scannerBusy           bool
	scannerProbeWarn      bool
	hotkeyConflictAt      time.Time
	keepalive             bool
	autoRestartSuppressed bool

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
		l.ui.appendServerLine("[Server] " + serverLogMessage(line))
	}
}

// serverLogMessage strips the server logger's timestamp and "[server] - INFO -"
// prefix for the small launcher log pane. The timestamp is already supplied by
// the pane, and keeping two copies makes each line hard to scan.
func serverLogMessage(line string) string {
	line = strings.TrimSpace(strings.TrimRight(line, "\r"))
	if len(line) < 20 || line[0] < '0' || line[0] > '9' {
		return line
	}
	if i := strings.Index(line, " - "); i >= 0 {
		rest := line[i+len(" - "):]
		if j := strings.Index(rest, "] - "); j >= 0 {
			rest = rest[j+len("] - "):]
			if k := strings.Index(rest, " - "); k >= 0 {
				return rest[k+len(" - "):]
			}
		}
	}
	return line
}

func runLauncher(baseDir string, port int, autostart bool) int {
	guard, acquired := acquireLauncherInstance(port, launcherInstanceWait)
	if !acquired {
		// The existing launcher was brought to the foreground instead of
		// opening a second supervisor for the same port.
		return 0
	}
	defer guard.Close()

	_, _ = archiveOldLogs(baseDir)
	l, err := newLauncher(baseDir, port)
	if err != nil {
		showNativeError("启动失败", "启动器初始化失败: "+err.Error())
		return 1
	}
	l.instance = guard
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
	// The window's Closing handler already stops everything on the normal
	// path. This second, idempotent pass covers an exit that did not go
	// through that handler and guarantees the managed web port is released
	// before this process disappears.
	l.lifecycleMu.Lock()
	if l.serverCmd != nil || l.serverPID != 0 || l.serverJob != 0 || checkPort(l.port) {
		l.stopServer()
	}
	l.lifecycleMu.Unlock()
	// Cover exits that bypassed the window's Closing handler too. The normal
	// path has already stopped the scanner; stopScanner is idempotent and its
	// early return keeps the extra call cheap.
	if isProcessRunning(l.scannerName) {
		l.stopScanner()
	}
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
	// Do not derive this from l.ctx: shutdown cancels l.ctx first and still
	// needs a truthful health answer while deciding what is on the port.
	ctx, cancel := context.WithTimeout(context.Background(), 900*time.Millisecond)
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
	// Use the same reliable probe as start/stop: Toolhelp first, tasklist
	// fallback when Toolhelp cannot see an elevated scanner. A failed probe is
	// "unknown", never "stopped": auto-restarting on it could spawn a second
	// scanner whose F9 registration then fails.
	ids, detectErr := queryProcessIDs(l.scannerName)
	running := len(ids) > 0
	scannerStatus := "未启动"
	scannerTone := toneMuted
	var triggerAuto bool
	var restartNumber int
	var probeErrLog error
	l.stateMu.Lock()
	hotkeyRecent := !l.hotkeyConflictAt.IsZero() && now.Sub(l.hotkeyConflictAt) < hotkeyConflictWindow
	if running {
		l.scannerWasRunning = true
		l.scannerProbeWarn = false
		l.hotkeyConflictAt = time.Time{} // the scanner is alive; any old conflict line is stale
		scannerStatus, scannerTone = "运行中（管理员）", toneSuccess
	} else if detectErr != nil {
		if !l.scannerProbeWarn {
			l.scannerProbeWarn = true
			probeErrLog = detectErr
		}
		scannerStatus, scannerTone = "状态检测失败", toneError
	} else if l.scannerBusy {
		// A start or restart is waiting for UAC / process startup. Do not
		// mistake a slow UAC prompt for an unexpected crash and double-start.
		scannerStatus, scannerTone = "启动中...", toneWarning
	} else {
		inGrace := !l.lastScannerStart.IsZero() && now.Sub(l.lastScannerStart) < uacGracePeriod
		if inGrace {
			scannerStatus, scannerTone = "启动中...", toneWarning
		} else if hotkeyRecent {
			// The scanner most likely exited because F9 is already held by
			// another program (or another scanner instance). Restarting it
			// would just fail again, so show what is really wrong instead.
			scannerStatus, scannerTone = "热键 F9 被占用", toneWarning
		} else {
			scannerStatus, scannerTone = "未启动", toneMuted
			if l.keepalive && !l.autoRestartSuppressed && l.scannerWasRunning && l.scannerRestartCount < maxRestartAttempts {
				l.scannerWasRunning = false
				l.scannerRestartCount++
				restartNumber = l.scannerRestartCount
				triggerAuto = true
			}
		}
	}
	l.stateMu.Unlock()
	if probeErrLog != nil {
		l.logf("检测扫描器进程失败，已暂缓自动重启（避免重复启动）: %v", probeErrLog)
	}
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
	allowed := l.keepalive && !l.autoRestartSuppressed && l.scannerRestartCount == number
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
	l.stateMu.Lock()
	l.autoRestartSuppressed = false
	l.stateMu.Unlock()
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
		l.stateMu.Lock()
		tracked := l.serverCmd != nil || l.serverPID != 0 || l.serverJob != 0
		l.stateMu.Unlock()
		if l.probeServer() {
			if tracked {
				l.stateMu.Lock()
				l.serverExpected = true
				l.stateMu.Unlock()
				l.log("Web服务器已在运行中")
				return true
			}
			if l.adoptExistingServer() {
				return true
			}
			return l.reportServerPortConflict()
		}
		// The listener does not answer as our backend. If its PID is ours it
		// is a hung/orphaned old server from a previous launcher run; clean it
		// up instead of making the user hunt for a process that looks like the
		// app itself. Foreign services are never terminated.
		if tracked {
			l.log("Web服务器没有响应，正在清理后重新启动...")
			l.stopServer()
		} else if pid, pidErr := l.runningBackendPID(); pidErr == nil && pid != 0 {
			l.logf("发现无响应的旧Web服务器进程 (PID %d)，正在清理...", pid)
			l.stopOwnedServerPID(pid)
		} else if pidErr != nil {
			l.logf("查询端口 %d 的占用进程失败: %v", l.port, pidErr)
		}
		if checkPort(l.port) {
			return l.reportServerPortConflict()
		}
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
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	job, jobErr := newKillOnCloseJob()
	if jobErr != nil {
		l.logf("无法创建 Web 服务器自动清理作业（关闭时仍会主动结束）: %v", jobErr)
		job = 0
	}
	if err := cmd.Start(); err != nil {
		_ = readPipe.Close()
		_ = writePipe.Close()
		if job != 0 {
			_ = windows.CloseHandle(job)
		}
		l.logf("启动服务器失败: %v", err)
		if l.ui != nil {
			l.ui.error("启动失败", "无法启动 Web 服务器: "+err.Error())
		}
		return false
	}
	_ = writePipe.Close()
	if job != 0 {
		// A kill-on-close job means even a forced launcher termination (Task
		// Manager, crash) closes the job handle and Windows kills the backend.
		// That is what prevents an orphan from holding port 8080 afterwards.
		processHandle, openErr := windows.OpenProcess(
			windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.SYNCHRONIZE,
			false,
			uint32(cmd.Process.Pid),
		)
		var assignErr error
		if openErr != nil {
			assignErr = openErr
		} else {
			assignErr = windows.AssignProcessToJobObject(job, processHandle)
			_ = windows.CloseHandle(processHandle)
		}
		if assignErr != nil {
			l.logf("无法把 Web 服务器加入自动清理作业（关闭时仍会主动结束）: %v", assignErr)
			_ = windows.CloseHandle(job)
			job = 0
		}
	}
	now := time.Now()
	l.stateMu.Lock()
	l.serverCmd = cmd
	l.serverJob = job
	l.serverPID = uint32(cmd.Process.Pid)
	l.serverAdopted = false
	l.serverStart = now
	l.serverExpected = true
	l.stateMu.Unlock()
	l.rememberServerRecord(uint32(cmd.Process.Pid))
	l.log("Web服务器进程已启动")

	go l.readServerOutput(readPipe)
	go func() {
		waitErr := cmd.Wait()
		_ = readPipe.Close()
		l.stateMu.Lock()
		wasCurrent := l.serverCmd == cmd
		var jobToClose windows.Handle
		var pidToForget uint32
		if wasCurrent {
			jobToClose = l.serverJob
			pidToForget = l.serverPID
			l.serverCmd = nil
			l.serverJob = 0
			l.serverPID = 0
			l.serverAdopted = false
			l.serverExpected = false
		}
		l.stateMu.Unlock()
		if wasCurrent && jobToClose != 0 {
			_ = windows.CloseHandle(jobToClose)
		}
		if wasCurrent {
			removeServerRecord(l.baseDir, l.port, pidToForget)
		}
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
	l.stopServer()
	return false
}

// runningBackendPID locates the backend listener on our port only when it can
// be tied back to this executable. It is safe to call when the port is held by
// an unrelated service: that case returns 0.
func (l *Launcher) runningBackendPID() (uint32, error) {
	rec, err := readServerRecord(l.baseDir, l.port)
	if err != nil && !os.IsNotExist(err) {
		// A corrupt/stale record is only a hint and must not block process
		// discovery by image path.
		rec = serverRecord{}
	}
	pid, findErr := findOwnedServerPID(l.port, l.exePath, rec)
	if pid != 0 || findErr != nil {
		return pid, findErr
	}
	// A backend started from another extracted copy of 金条管家.exe has a
	// different image path, so the strict executable-path check above rejects
	// it. The server's identity header is stronger evidence than the folder it
	// happens to live in: an owned listener on this port that answers our
	// /api/status with X-Goldbar-Server: go is the same application.
	if !l.probeServer() {
		return 0, nil
	}
	pids, err := listenerPIDsOnPort(l.port)
	if err != nil {
		return 0, err
	}
	self := uint32(os.Getpid())
	ownName := filepath.Base(l.exePath)
	for _, candidate := range pids {
		if candidate == 0 || candidate == self {
			continue
		}
		image, pathErr := queryProcessImagePath(candidate)
		if pathErr != nil {
			continue
		}
		if strings.EqualFold(filepath.Base(image), ownName) {
			return candidate, nil
		}
	}
	return 0, nil
}

func (l *Launcher) rememberServerRecord(pid uint32) {
	rec := serverRecord{
		PID:       pid,
		Port:      l.port,
		ExePath:   l.exePath,
		BaseDir:   l.baseDir,
		StartedAt: time.Now().Format(time.RFC3339),
	}
	if err := writeServerRecord(rec); err != nil {
		l.logf("记录 Web 服务器进程信息失败: %v", err)
	}
}

// adoptExistingServer takes ownership of a backend left by an earlier
// launcher. Closing this launcher then stops that backend just like one it
// spawned itself.
func (l *Launcher) adoptExistingServer() bool {
	pid, err := l.runningBackendPID()
	if err != nil {
		l.logf("无法确认端口 %d 上的后端归属: %v", l.port, err)
		return false
	}
	if pid == 0 {
		l.logf("端口 %d 上有可响应的后端，但无法确认它属于本启动器。", l.port)
		return false
	}
	// Attach the adopted process to our own kill-on-close job as well. Then
	// even a crash or forced termination of this launcher cannot leave the
	// adopted backend behind. Older builds had no job, which is exactly how
	// the orphan this code path is cleaning up used to appear.
	var job windows.Handle
	if candidate, jobErr := newKillOnCloseJob(); jobErr != nil {
		l.logf("无法为已运行的 Web 服务器创建自动清理作业: %v", jobErr)
	} else {
		processHandle, openErr := windows.OpenProcess(
			windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.SYNCHRONIZE,
			false,
			pid,
		)
		var assignErr error
		if openErr != nil {
			assignErr = openErr
		} else {
			assignErr = windows.AssignProcessToJobObject(candidate, processHandle)
			_ = windows.CloseHandle(processHandle)
		}
		if assignErr != nil {
			l.logf("已接管 Web 服务器，但无法绑定自动清理作业（关闭时仍会主动结束）: %v", assignErr)
			_ = windows.CloseHandle(candidate)
		} else {
			job = candidate
		}
	}
	l.stateMu.Lock()
	l.serverCmd = nil
	l.serverJob = job
	l.serverPID = pid
	l.serverAdopted = true
	l.serverExpected = true
	l.serverStart = time.Time{}
	l.serverConflictLog = false
	l.stateMu.Unlock()
	l.rememberServerRecord(pid)
	l.logf("已接管上次运行遗留的 Web 服务器 (PID %d)", pid)
	return true
}

func (l *Launcher) stopOwnedServerPID(pid uint32) {
	if err := terminateProcessByPID(pid); err != nil {
		l.logf("结束旧 Web 服务器进程 (PID %d) 失败: %v", pid, err)
	}
	waitForPortReleased(l.port, 3*time.Second)
	removeServerRecord(l.baseDir, l.port, pid)
}

func (l *Launcher) reportServerPortConflict() bool {
	l.logf("Web服务器启动失败：端口 %d 已被其他程序占用。请关闭占用端口的程序后重试。", l.port)
	if l.ui != nil {
		l.ui.error("启动失败", fmt.Sprintf("端口 %d 已被其他程序占用。\n请关闭占用该端口的程序后重试。", l.port))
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
	ids, detectErr := queryProcessIDs(l.scannerName)
	if detectErr != nil {
		// Never launch a second elevated scanner just because the probe
		// failed: the duplicate's F9 registration would fail and it would
		// exit, which is exactly the restart loop this launcher must avoid.
		l.logf("启动扫描器失败：无法确认扫描器当前是否在运行（%v）。为避免重复启动，本次未执行启动，请稍后重试。", detectErr)
		if l.ui != nil {
			l.ui.setScannerStatus("状态检测失败", toneError)
			l.ui.error("启动失败", "无法确认扫描器当前是否在运行。\n为避免重复启动，本次已取消启动，请稍后重试。")
		}
		return false
	}
	if len(ids) > 0 {
		l.stateMu.Lock()
		l.scannerWasRunning = true
		if resetRestartCount {
			l.scannerRestartCount = 0
		}
		l.stateMu.Unlock()
		l.log("扫描器已在运行中")
		if l.ui != nil {
			l.ui.setScannerStatus("运行中（管理员）", toneSuccess)
		}
		l.startUploadWatcher()
		return true
	}
	if _, err := os.Stat(l.scannerExe); err != nil {
		l.logf("启动扫描器失败: 找不到 %s", l.scannerExe)
		if l.ui != nil {
			l.ui.setScannerStatus("启动失败：未找到程序", toneError)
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
	l.scannerProbeWarn = false
	l.hotkeyConflictAt = time.Time{} // a fresh start attempt supersedes old conflict hints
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
			l.ui.setScannerStatus("启动失败：请确认 UAC", toneError)
			l.ui.error("启动失败：请确认 UAC", "扫描器未能启动。\n如果弹出管理员权限确认，请点击“是”后重试；若没有弹窗，请检查是否被安全软件拦截。")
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
			l.ui.setScannerStatus("运行中（管理员）", toneSuccess)
		}
	}
	return false
}

func (l *Launcher) stopServer() {
	l.stateMu.Lock()
	cmd := l.serverCmd
	job := l.serverJob
	pid := l.serverPID
	l.serverCmd = nil
	l.serverJob = 0
	l.serverPID = 0
	l.serverAdopted = false
	l.serverExpected = false
	l.serverStart = time.Time{}
	l.stateMu.Unlock()

	tracked := cmd != nil || job != 0 || pid != 0
	killedByJob := false
	if job != 0 {
		// TerminateJobObject kills the process even if it has children. If the
		// launcher dies before this point, closing this handle does the same
		// thing because of JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE.
		if err := windows.TerminateJobObject(job, 1); err == nil {
			killedByJob = true
		} else {
			l.logf("终止 Web 服务器作业失败: %v", err)
		}
		_ = windows.CloseHandle(job)
	}
	if cmd != nil && cmd.Process != nil {
		if !killedByJob {
			_ = cmd.Process.Kill()
		}
	} else if pid != 0 && !killedByJob {
		if err := terminateProcessByPID(pid); err != nil {
			// The job or reader goroutine may already have reaped the process;
			// only report the error when the PID is demonstrably still alive.
			if _, stillAliveErr := queryProcessImagePath(pid); stillAliveErr == nil {
				l.logf("结束 Web 服务器进程 (PID %d) 失败: %v", pid, err)
			}
		}
	}

	if !tracked {
		if !checkPort(l.port) {
			l.log("Web服务器未在运行")
			return
		}
		// Last line of defence: if a previous launcher left a backend behind
		// and we never adopted it, terminate it now, but only after tying the
		// listening PID to this executable.
		if found, err := l.runningBackendPID(); err == nil && found != 0 {
			l.logf("发现仍在占用端口 %d 的 Web 服务器，正在结束 (PID %d)", l.port, found)
			pid = found
			if err := terminateProcessByPID(found); err != nil {
				l.logf("结束 Web 服务器进程 (PID %d) 失败: %v", found, err)
			}
			waitForPortReleased(l.port, 3*time.Second)
		} else {
			if err != nil {
				l.logf("查询端口 %d 的占用进程失败: %v", l.port, err)
			}
			if l.probeServer() {
				l.log("Web服务器不是由本启动器启动的，未停止。")
			} else {
				l.log("Web服务器未在运行（端口被其他程序占用）。")
			}
			return
		}
	} else if !waitForPortReleased(l.port, 3*time.Second) {
		// The tracked PID did not free the port (for example a surviving old
		// process owned the listener). Try the current socket owner if it is
		// provably ours, without ever touching a foreign service.
		if found, err := l.runningBackendPID(); err == nil && found != 0 && found != pid {
			if killErr := terminateProcessByPID(found); killErr != nil {
				l.logf("结束残留 Web 服务器进程 (PID %d) 失败: %v", found, killErr)
			}
			pid = found
			waitForPortReleased(l.port, 2*time.Second)
		}
	}

	if pid != 0 {
		removeServerRecord(l.baseDir, l.port, pid)
	}
	if !checkPort(l.port) {
		l.log("Web服务器已停止")
	} else if l.probeServer() {
		l.logf("停止 Web 服务器失败：端口 %d 仍被本程序占用，请重试或重启启动器。", l.port)
	} else {
		l.logf("Web服务器未在运行（端口 %d 被其他程序占用）。", l.port)
	}
}

// ensureServerForDashboard starts only the web backend when the user asks to
// open the panel. Unlike 一键启动 it never elevates for the scanner.
func (l *Launcher) ensureServerForDashboard() bool {
	if l.closing.Load() {
		return false
	}
	l.lifecycleMu.Lock()
	defer l.lifecycleMu.Unlock()
	if l.closing.Load() {
		return false
	}
	return l.ensureServerRunning()
}

func (l *Launcher) stopAllServices() {
	l.lifecycleMu.Lock()
	defer l.lifecycleMu.Unlock()
	l.stateMu.Lock()
	l.startActive = false
	l.startGen++
	l.scannerBusy = true
	// Explicitly stopping everything must also cancel a keep-alive restart
	// that was already queued by the monitor loop.
	l.autoRestartSuppressed = true
	l.scannerWasRunning = false
	l.scannerRestartCount = 0
	l.stateMu.Unlock()
	l.log("正在停止所有服务...")
	l.stopServer()
	// Release the web port first. Stopping the elevated scanner can require a
	// UAC prompt and must never keep the browser backend alive while the user
	// waits for it.
	l.stopScanner()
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
		allowed := l.keepalive && !l.autoRestartSuppressed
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
		l.ui.error("启动失败", "一个或多个服务未能成功运行。\n若扫描器未启动，请确认已在弹出的管理员权限（UAC）确认框中点击“是”。\n将自动为您导出日志文件以便分析问题。")
	}
	l.exportLogs(true)
	l.stateMu.Lock()
	if l.startGen == gen {
		l.startActive = false
	}
	l.stateMu.Unlock()
}

// noteHotkeyConflict surfaces the scanner's own "热键注册失败，可能已被其他
// 程序占用" log line in the launcher UI and app.log. The scanner exits right
// after that line, which used to look like an unexplained crash; in reality
// F9 is held by another program (or another scanner instance) and the scanner
// itself is fine. The hint is throttled so a retry loop cannot flood the log.
func (l *Launcher) noteHotkeyConflict() {
	now := time.Now()
	l.stateMu.Lock()
	recent := !l.hotkeyConflictAt.IsZero() && now.Sub(l.hotkeyConflictAt) < hotkeyConflictWindow
	l.hotkeyConflictAt = now
	l.stateMu.Unlock()
	if recent {
		return
	}
	l.log("提示：扫描器热键注册失败 —— F9 可能已被其他程序或另一个扫描器实例占用，这并不表示扫描器打不开。请关闭占用 F9 的程序后点击“重启扫描器”。")
	if l.ui != nil && !l.closing.Load() {
		l.ui.setScannerStatus("热键 F9 被占用", toneWarning)
	}
}

// ---------------------------------------------------------------------------
// Opening the dashboard in the default browser
// ---------------------------------------------------------------------------

// activeBrowserLogf receives the step-by-step diagnostics of the default
// "打开面板" pipeline. openDashboard points it at the launcher's own logger
// for the duration of the call, so app.log and the launcher's log pane record
// which browser was used, whether its window was restored and brought to the
// front, and why something failed. Tests that replace openURLForLauncher skip
// the pipeline (and this hook) entirely.
var activeBrowserLogf func(format string, args ...any)

// activeBrowserBatchDir is the writable directory used for the temporary
// restricted-token batch when the launcher itself runs elevated. openDashboard
// points it at <baseDir>/logs for the duration of the call.
var activeBrowserBatchDir string

// Seams for the dashboard browser-open pipeline. Production uses the real
// implementations; tests replace them to exercise the orchestration (default
// browser -> new-window launch -> ShellExecute fallback -> window focus)
// without reading the registry, starting a real browser or touching real
// desktop windows.
var (
	defaultBrowserResolver = func() (defaultBrowser, error) {
		return resolveDefaultBrowser(readRegistryString)
	}
	startBrowserLauncher = startBrowserProcess
	shellOpenURLFunc     = openURLWithShell
	// waitForLaunchedBrowserWindow focuses a window that appeared after the
	// launch first, so a previously minimized 金条管家 page (for example one
	// sitting on /hero-return) cannot steal focus from the new main-panel window.
	waitForLaunchedBrowserWindow = waitForNewDashboardWindow
	// snapshotWindowsBeforeLaunch records which top-level windows already
	// existed before we hand the URL to the browser. Tests replace it so they
	// never depend on the real desktop.
	snapshotWindowsBeforeLaunch = func() map[uintptr]struct{} {
		return snapshotBrowserWindowHandles()
	}
)

// dashboardWindowWaitTimeout bounds how long the launcher waits for the
// browser window to appear and come to the foreground after launching it.
const dashboardWindowWaitTimeout = 5 * time.Second

// browserOpenOutcome is the result of one "打开面板" attempt. It exists so the
// pipeline's decisions are observable in tests and can be logged precisely.
type browserOpenOutcome struct {
	OK          bool   // the URL was accepted by some browser launch path
	Browser     string // human-readable default browser name
	ProgID      string
	ExePath     string
	Method      string // how the URL was launched ("chromium --new-window", "ShellExecute", ...)
	Args        []string
	Launched    bool
	LaunchError error // direct new-window launch failure that triggered the fallback
	Window      browserWindowOutcome
	Err         error // set when every launch path failed
}

func browserMethodForFamily(family browserFamily) string {
	switch family {
	case browserFamilyChromium:
		return "chromium --new-window"
	case browserFamilyFirefox:
		return "firefox -new-window"
	default:
		return ""
	}
}

// openURLForLauncher launches the dashboard URL in the default browser and
// makes the resulting window visible. It stays a plain func(string) bool seam
// so existing tests can replace the whole browser hand-off (and so they never
// open a real browser window). The production implementation is
// openDashboardInBrowser below.
var openURLForLauncher = func(url string) bool {
	return openDashboardInBrowser(url, activeBrowserLogf, activeBrowserBatchDir).OK
}

// openDashboardInBrowser is the production "打开面板" pipeline:
//
//  1. Resolve the default http browser from the registry (UserChoice -> ProgId
//     -> shell\open\command).
//  2. For Chromium-family browsers start `<exe> --new-window <url>`; for
//     Firefox `-new-window <url>`. This creates a real new window even when
//     the existing browser is minimized, instead of only relying on
//     ShellExecuteW's "handed off" result code.
//  3. For unknown browsers, or when the direct launch fails, fall back to
//     ShellExecuteW(open, url) and then url.dll's protocol handler.
//  4. Poll top-level windows for up to dashboardWindowWaitTimeout: prefer any
//     browser window whose title contains 金条管家 (any page, not only 主面板),
//     otherwise the default browser's own window, otherwise a Chromium window;
//     restore it if minimized and bring it to the foreground.
//
// Every step is reported through logf (nil-safe). The returned OK only says
// the URL was handed to a browser; window focus is best-effort and reported
// separately in Window so the log never claims more than actually happened.
func openDashboardInBrowser(url string, logf func(format string, args ...any), batchDir ...string) browserOpenOutcome {
	log := func(format string, args ...any) {
		if logf != nil {
			logf(format, args...)
		}
	}
	var out browserOpenOutcome
	out.Browser = "系统默认浏览器"
	before := snapshotWindowsBeforeLaunch()
	tempDir := ""
	if len(batchDir) > 0 {
		tempDir = batchDir[0]
	}

	browser, resolveErr := defaultBrowserResolver()
	haveBrowser := resolveErr == nil && strings.TrimSpace(browser.ExePath) != ""
	if !haveBrowser {
		if resolveErr != nil {
			log("未能解析默认 http 浏览器关联（%v），改用系统 ShellExecute 打开面板。", resolveErr)
		} else {
			log("默认 http 浏览器关联为空，改用系统 ShellExecute 打开面板。")
		}
	} else {
		out.Browser = browser.displayName()
		out.ProgID = browser.ProgID
		out.ExePath = browser.ExePath
		log("已解析默认 http 浏览器: %s（%s，ProgId=%s）；注册命令: %s", out.Browser, browser.ExePath, browser.ProgID, browser.Command)
	}

	// When the launcher is elevated, starting Chrome/ShellExecute directly
	// inherits the administrator token. Chrome then ignores --new-window or
	// opens a background tab in the existing medium-integrity window, which
	// looks like "打开面板没反应" even though the process launch reported OK.
	// Use a restricted (Basic User) runas channel first so the browser opens
	// in the normal user context, then our window restore/focus pass below
	// brings it to the foreground.
	limitedLaunch := false
	if useLimitedTokenLaunch() {
		if processIsElevated() || processHighIntegrity() {
			log("检测到启动器以管理员身份运行：改用普通用户权限的浏览器启动通道（runas /trustlevel），避免浏览器被管理员上下文静默拦截。")
		} else {
			log("已启用普通用户权限的浏览器启动通道（runas /trustlevel，用于诊断/兼容模式）。")
		}
		if err := launchBrowserLimited(url, tempDir); err != nil {
			out.LaunchError = err
			log("普通用户权限打开浏览器失败（%v），继续尝试常规启动方式。", err)
		} else {
			out.OK = true
			out.Launched = true
			out.Method = limitedTokenLaunchMethod
			out.Args = []string{url}
			limitedLaunch = true
			log("已通过普通用户权限请求浏览器打开面板（%s）: %s", out.Method, url)
		}
	}

	if !out.OK && haveBrowser {
		if args, ok := browser.newWindowArgs(url); ok {
			out.Method = browserMethodForFamily(browser.Family)
			out.Args = args
			if err := startBrowserLauncher(browser.ExePath, args); err != nil {
				out.LaunchError = err
				out.Method, out.Args = "", nil
				log("用默认浏览器 %s 打开新窗口失败（%v），改用系统 ShellExecute 回退。", out.Browser, err)
			} else {
				out.OK = true
				out.Launched = true
				log("已用默认浏览器 %s 启动新窗口（%s）: %s %s", out.Browser, out.Method, browser.ExePath, strings.Join(args, " "))
			}
		} else {
			log("默认浏览器 %s 不是已知的 Chromium/Firefox 内核，改用系统 ShellExecute 打开。", out.Browser)
		}
	}

	if !out.OK {
		method, err := shellOpenURLFunc(url)
		if err != nil {
			out.Err = err
			log("打开面板失败: %v", err)
			return out
		}
		out.OK = true
		out.Launched = true
		out.Method = method
		log("已通过系统回退方式（%s）打开面板: %s", method, url)
	}

	// The browser has been launched at this point. Failure to find or focus a
	// window is best-effort and is logged honestly instead of being reported as
	// a failed launch.
	preferredExe := ""
	if haveBrowser {
		preferredExe = browser.ExePath
	}
	var window browserWindowOutcome
	if limitedLaunch {
		window = waitForLimitedBrowserWindow(preferredExe, dashboardWindowWaitTimeout, logf, before)
	} else {
		window = waitForLaunchedBrowserWindow(preferredExe, dashboardWindowWaitTimeout, logf, before)
	}
	out.Window = window
	if window.Found {
		label := "其他浏览器窗口"
		switch window.Kind {
		case browserWindowKindDashboard:
			label = "金条管家页面窗口"
		case browserWindowKindDefault:
			label = "默认浏览器窗口"
		}
		state := "未能取得前台焦点"
		if window.Foreground {
			state = "已前置"
		}
		if window.Restored {
			state = "已从最小化恢复并" + state
		}
		log("已找到%s（等待 %s）: %q；%s。", label, window.Wait.Round(10*time.Millisecond), window.Title, state)
	} else {
		log("浏览器已启动，但 %s 内未找到可前置的浏览器窗口（没有标题含「金条管家」的浏览器窗口，也没有可回退的默认浏览器/Chromium 窗口）；若浏览器未弹出请检查任务栏。", dashboardWindowWaitTimeout)
	}
	return out
}

func (l *Launcher) openDashboard() {
	if l.closing.Load() {
		return
	}
	l.log("收到打开面板请求，正在确认 Web 服务...")
	// The old handler launched the URL immediately even when the web server
	// was stopped, which only produced a browser error page and looked like
	// the button did nothing. Start/verify the backend first, then hand the
	// ready URL to the default browser.
	if !l.ensureServerForDashboard() {
		l.log("Web 服务未就绪，已取消打开面板。")
		return
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/", l.port)
	l.logf("正在默认浏览器中打开面板: %s", url)

	// Route the pipeline's detailed diagnostics into this launcher's log
	// (app.log + the log pane) while the replaceable openURLForLauncher seam
	// runs. The UI's "opening" guard serialises dashboard opens, so this hook
	// is only read and written by the one open flow.
	previous := activeBrowserLogf
	previousDir := activeBrowserBatchDir
	activeBrowserLogf = l.logf
	activeBrowserBatchDir = filepath.Join(l.baseDir, "logs")
	opened := openURLForLauncher(url)
	activeBrowserLogf = previous
	activeBrowserBatchDir = previousDir

	if opened {
		l.logf("打开面板流程完成: %s", url)
	} else {
		l.logf("无法打开默认浏览器，请手动访问: %s", url)
		if l.ui != nil {
			l.ui.error("无法打开浏览器", "未能启动默认浏览器。\n请手动访问: "+url)
		}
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
	if l.instance != nil {
		// Tell a launcher launched during this confirmation that we are on the
		// way out, so it waits for the mutex instead of activating this window.
		l.instance.SignalClosing()
	}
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
