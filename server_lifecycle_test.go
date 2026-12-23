package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// TestHelperGoldbarServerProcess is not a normal unit test. It is the tiny
// marker-emitting backend used by the adoption tests below, running in a
// separate process so it has its own PID and executable identity.
func TestHelperGoldbarServerProcess(t *testing.T) {
	if os.Getenv("GOLDBAR_HELPER_SERVER") != "1" {
		return
	}
	port, err := strconv.Atoi(os.Getenv("GOLDBAR_HELPER_PORT"))
	if err != nil {
		t.Fatalf("bad helper port: %v", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(serverHeaderName, serverHeaderValue)
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"is_initialized":true}`)
	})
	srv := &http.Server{Addr: fmt.Sprintf("127.0.0.1:%d", port), Handler: mux}
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		t.Fatalf("helper server: %v", err)
	}
}

func freeLocalPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func startHelperBackend(t *testing.T, port int) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestHelperGoldbarServerProcess$")
	cmd.Env = append(os.Environ(),
		"GOLDBAR_HELPER_SERVER=1",
		"GOLDBAR_HELPER_PORT="+strconv.Itoa(port),
	)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	})

	client := &http.Client{Timeout: 300 * time.Millisecond, Transport: &http.Transport{Proxy: nil}}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, reqErr := client.Get(fmt.Sprintf("http://127.0.0.1:%d/api/status", port))
		if reqErr == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK && resp.Header.Get(serverHeaderName) == serverHeaderValue {
				return
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatalf("helper backend on port %d did not start", port)
}

func testLauncherForPort(t *testing.T, port int) *Launcher {
	t.Helper()
	l, _ := newUploadTestLauncher(t, port)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	l.exePath = exe
	l.healthClient = &http.Client{
		Timeout:   time.Second,
		Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
	}
	l.ctx = context.Background()
	return l
}

func TestListenerPIDsOnPortReportsIPv4(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	ids, err := listenerPIDsOnPort(port)
	if err != nil {
		t.Fatalf("listenerPIDsOnPort: %v", err)
	}
	want := uint32(os.Getpid())
	for _, id := range ids {
		if id == want {
			return
		}
	}
	t.Fatalf("listenerPIDsOnPort(%d) = %v, want current PID %d", port, ids, want)
}

func TestListenerPIDsOnPortReportsIPv6(t *testing.T) {
	ln, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skipf("IPv6 loopback is unavailable: %v", err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	ids, err := listenerPIDsOnPort(port)
	if err != nil {
		t.Fatalf("listenerPIDsOnPort: %v", err)
	}
	want := uint32(os.Getpid())
	for _, id := range ids {
		if id == want {
			return
		}
	}
	t.Fatalf("listenerPIDsOnPort(%d) = %v, want current PID %d", port, ids, want)
}

func TestKillOnCloseJobTerminatesChild(t *testing.T) {
	job, err := newKillOnCloseJob()
	if err != nil {
		t.Fatalf("newKillOnCloseJob: %v", err)
	}
	cmd := exec.Command("cmd.exe", "/d", "/c", "ping -n 30 127.0.0.1 >nul")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	if err := cmd.Start(); err != nil {
		_ = windows.CloseHandle(job)
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		select {
		case <-done:
		case <-time.After(time.Second):
		}
	})
	h, err := windows.OpenProcess(
		windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.SYNCHRONIZE,
		false,
		uint32(cmd.Process.Pid),
	)
	if err != nil {
		_ = windows.CloseHandle(job)
		t.Fatalf("OpenProcess: %v", err)
	}
	if err := windows.AssignProcessToJobObject(job, h); err != nil {
		_ = windows.CloseHandle(h)
		_ = windows.CloseHandle(job)
		t.Fatalf("AssignProcessToJobObject: %v", err)
	}
	_ = windows.CloseHandle(h)

	// Closing the last handle to a kill-on-close job must terminate the child
	// even though nobody called TerminateProcess.
	if err := windows.CloseHandle(job); err != nil {
		t.Fatalf("CloseHandle(job): %v", err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("child survived closing the kill-on-close job")
	}
}

func TestAdoptExistingBackendAndStop(t *testing.T) {
	port := freeLocalPort(t)
	startHelperBackend(t, port)
	l := testLauncherForPort(t, port)
	if !l.probeServer() {
		t.Fatal("helper backend did not pass probeServer")
	}
	if !l.adoptExistingServer() {
		t.Fatal("adoptExistingServer rejected the owned backend")
	}
	l.stateMu.Lock()
	pid := l.serverPID
	adopted := l.serverAdopted
	l.stateMu.Unlock()
	if !adopted || pid == 0 {
		t.Fatalf("adoption did not record ownership: adopted=%v pid=%d", adopted, pid)
	}
	rec, err := readServerRecord(l.baseDir, port)
	if err != nil {
		t.Fatalf("read server record: %v", err)
	}
	if rec.PID != pid || rec.Port != port {
		t.Fatalf("server record = %+v, want PID %d port %d", rec, pid, port)
	}

	l.stopServer()
	if checkPort(port) {
		t.Fatalf("port %d still accepts connections after stopServer", port)
	}
	if _, err := readServerRecord(l.baseDir, port); !os.IsNotExist(err) {
		t.Fatalf("server record still exists after stopServer: %v", err)
	}
}

func TestOpenDashboardStartsWithOwnedBackendThenOpensBrowser(t *testing.T) {
	port := freeLocalPort(t)
	startHelperBackend(t, port)
	l := testLauncherForPort(t, port)
	defer l.stopServer()

	oldOpen := openURLForLauncher
	var opened string
	openURLForLauncher = func(url string) bool {
		opened = url
		return true
	}
	t.Cleanup(func() { openURLForLauncher = oldOpen })

	l.openDashboard()
	want := fmt.Sprintf("http://127.0.0.1:%d/", port)
	if opened != want {
		t.Fatalf("browser opened %q, want %q", opened, want)
	}
}

func TestStopAllSuppressesQueuedAutoRestart(t *testing.T) {
	l := newScannerTestLauncher(t)
	l.ui = nil
	withFakeTasklist(t, func(string) (string, error) { return "", nil })
	l.stateMu.Lock()
	l.keepalive = true
	l.scannerWasRunning = true
	l.scannerRestartCount = 0
	l.scannerBusy = false
	l.stateMu.Unlock()

	l.stopAllServices()
	l.stateMu.Lock()
	suppressed := l.autoRestartSuppressed
	l.stateMu.Unlock()
	if !suppressed {
		t.Fatal("stopAllServices did not suppress queued keep-alive restarts")
	}
	l.autoRestartScanner(0)
	if log := readAppLog(t, l); strings.Contains(log, "自动重启扫描器") {
		t.Fatalf("autoRestartScanner ran after stopAllServices:\n%s", log)
	}
}
