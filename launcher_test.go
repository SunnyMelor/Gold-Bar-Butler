package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"
)

func portFromURL(t *testing.T, raw string) int {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	return port
}

func TestProbeServerNeedsPointerHeader(t *testing.T) {
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"is_initialized":true}`))
	}))
	defer foreign.Close()
	ours := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(serverHeaderName, serverHeaderValue)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"is_initialized":true}`))
	}))
	defer ours.Close()

	l := &Launcher{ctx: context.Background(), healthClient: &http.Client{Timeout: time.Second}}
	l.port = portFromURL(t, foreign.URL)
	if l.probeServer() {
		t.Fatal("probeServer accepted a foreign server without the GoldBar marker header")
	}
	l.port = portFromURL(t, ours.URL)
	if !l.probeServer() {
		t.Fatal("probeServer rejected the GoldBar backend")
	}
}

func TestEnsureServerRejectsPortConflict(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	l, _ := newUploadTestLauncher(t, port)
	l.ctx = context.Background()
	l.healthClient = &http.Client{Timeout: 500 * time.Millisecond}
	l.exePath = `Z:\definitely-does-not-exist\goldbar.exe`
	if l.ensureServerRunning() {
		t.Fatal("ensureServerRunning accepted a port occupied by a foreign listener")
	}
	l.stateMu.Lock()
	cmd := l.serverCmd
	l.stateMu.Unlock()
	if cmd != nil {
		t.Fatal("ensureServerRunning spawned a server despite the port conflict")
	}
}

func TestPostRecordRejectsForeignServer(t *testing.T) {
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer foreign.Close()
	l := &Launcher{
		port:       portFromURL(t, foreign.URL),
		httpClient: &http.Client{Timeout: 2 * time.Second},
	}
	ok, err := l.postRecord(context.Background(), "角色", 1, "")
	if ok {
		t.Fatal("postRecord accepted a 200 response from a foreign service without marker header")
	}
	if err == nil {
		t.Fatal("expected a descriptive error for a foreign service on the backend port")
	}
}

// newScannerTestLauncher returns a launcher whose scanner image name cannot be
// found by Toolhelp, so the tasklist fallback (faked per test) decides whether
// the scanner is running. The scanner executable path deliberately does not
// exist: reaching the launch branch would fail the test instead of triggering
// a real UAC prompt.
func newScannerTestLauncher(t *testing.T) *Launcher {
	t.Helper()
	l, _ := newUploadTestLauncher(t, 0)
	l.scannerName = "goldbar_fake_admin_scanner.exe"
	l.scannerExe = filepath.Join(l.oxxnDir, "my_rust_project.exe")
	l.keepalive = true
	l.ctx = context.Background()
	t.Cleanup(func() {
		if l.ctx != nil {
			// stopUploadWatcher is safe to call even if no watcher was started.
			l.stopUploadWatcher()
		}
	})
	return l
}

func readAppLog(t *testing.T, l *Launcher) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(l.baseDir, "logs", "app.log"))
	if err != nil {
		if os.IsNotExist(err) {
			return ""
		}
		t.Fatalf("read app.log: %v", err)
	}
	return string(data)
}

func TestStartScannerRecognisesRunningScannerViaTasklistFallback(t *testing.T) {
	l := newScannerTestLauncher(t)
	withFakeTasklist(t, func(name string) (string, error) {
		if name != l.scannerName {
			t.Errorf("tasklist queried for %q, want %q", name, l.scannerName)
		}
		return "\"goldbar_fake_admin_scanner.exe\",\"4242\",\"Console\",\"1\",\"2 K\"\r\n", nil
	})
	// The fallback reports the scanner as running. startScanner must trust it
	// and must NOT try to launch the (nonexistent) scanner executable again.
	if !l.startScanner(true) {
		t.Fatal("startScanner did not recognise the scanner reported by the tasklist fallback")
	}
	l.stateMu.Lock()
	wasRunning := l.scannerWasRunning
	l.stateMu.Unlock()
	if !wasRunning {
		t.Fatal("startScanner did not mark the detected scanner as running")
	}
	if log := readAppLog(t, l); !strings.Contains(log, "扫描器已在运行中") {
		t.Fatalf("startScanner did not log that the scanner is already running:\n%s", log)
	}
}

func TestMonitorTickRecognisesRunningScannerViaTasklistFallback(t *testing.T) {
	l := newScannerTestLauncher(t)
	withFakeTasklist(t, func(string) (string, error) {
		return "\"goldbar_fake_admin_scanner.exe\",\"4242\",\"Console\",\"1\",\"2 K\"\r\n", nil
	})
	l.monitorTick()
	l.stateMu.Lock()
	wasRunning := l.scannerWasRunning
	restarts := l.scannerRestartCount
	l.stateMu.Unlock()
	if !wasRunning || restarts != 0 {
		t.Fatalf("monitorTick: scannerWasRunning=%v restartCount=%d, want true/0", wasRunning, restarts)
	}
	if log := readAppLog(t, l); strings.Contains(log, "意外停止") {
		t.Fatalf("monitorTick falsely reported the running scanner as stopped:\n%s", log)
	}
}

func TestStartScannerDoesNotLaunchWhenProbeFails(t *testing.T) {
	l := newScannerTestLauncher(t)
	withFakeTasklist(t, func(string) (string, error) {
		return "", errors.New("simulated tasklist failure")
	})
	if l.startScanner(true) {
		t.Fatal("startScanner reported success even though the probe failed")
	}
	l.stateMu.Lock()
	busy := l.scannerBusy
	last := l.lastScannerStart
	l.stateMu.Unlock()
	if busy || !last.IsZero() {
		t.Fatalf("startScanner entered the launch path after a failed probe: busy=%v lastStart=%v", busy, last)
	}
	log := readAppLog(t, l)
	if !strings.Contains(log, "无法确认扫描器当前是否在运行") {
		t.Fatalf("startScanner did not explain the failed probe:\n%s", log)
	}
	if strings.Contains(log, "找不到") {
		t.Fatalf("startScanner reached the missing-executable branch instead of stopping on the failed probe:\n%s", log)
	}
}

func TestMonitorTickDoesNotAutoRestartOnFailedProbe(t *testing.T) {
	l := newScannerTestLauncher(t)
	l.stateMu.Lock()
	l.scannerWasRunning = true
	l.stateMu.Unlock()
	withFakeTasklist(t, func(string) (string, error) {
		return "", errors.New("simulated tasklist failure")
	})
	l.monitorTick()
	// A failed probe means "unknown", not "stopped": no auto-restart may be
	// scheduled and scannerWasRunning must be preserved for a later recovery.
	time.Sleep(50 * time.Millisecond)
	l.stateMu.Lock()
	restarts := l.scannerRestartCount
	wasRunning := l.scannerWasRunning
	l.stateMu.Unlock()
	if restarts != 0 || !wasRunning {
		t.Fatalf("monitorTick auto-restarted on a failed probe: restartCount=%d scannerWasRunning=%v", restarts, wasRunning)
	}
	log := readAppLog(t, l)
	if !strings.Contains(log, "检测扫描器进程失败") {
		t.Fatalf("monitorTick did not log the failed probe:\n%s", log)
	}
	if strings.Contains(log, "意外停止") {
		t.Fatalf("monitorTick treated a failed probe as an unexpected stop:\n%s", log)
	}
}

func TestMonitorTickSuppressesAutoRestartAfterHotkeyConflict(t *testing.T) {
	l := newScannerTestLauncher(t)
	l.stateMu.Lock()
	l.scannerWasRunning = true
	l.hotkeyConflictAt = time.Now()
	l.stateMu.Unlock()
	withFakeTasklist(t, func(string) (string, error) {
		return gbkInfoLine, nil // scanner is genuinely gone
	})
	l.monitorTick()
	time.Sleep(50 * time.Millisecond)
	l.stateMu.Lock()
	restarts := l.scannerRestartCount
	l.stateMu.Unlock()
	if restarts != 0 {
		t.Fatalf("monitorTick scheduled %d auto-restarts after a hotkey conflict; restarting cannot free F9", restarts)
	}
}

func TestBridgeScannerLogSurfacesHotkeyConflict(t *testing.T) {
	l := newScannerTestLauncher(t)
	logPath := filepath.Join(l.oxxnDir, "screenshot.log")
	old := "[old] 上一次运行的历史日志\n"
	if err := os.WriteFile(logPath, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	l.logOffset = int64(len(old))
	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("[12:06:49] 热键注册失败，可能已被其他程序占用\n"); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	l.bridgeScannerLog()

	log := readAppLog(t, l)
	if !strings.Contains(log, "[oxxn] [12:06:49] 热键注册失败") {
		t.Fatalf("scanner log line was not forwarded:\n%s", log)
	}
	if !strings.Contains(log, "提示：扫描器热键注册失败") || !strings.Contains(log, "F9 可能已被其他程序或另一个扫描器实例占用") {
		t.Fatalf("hotkey conflict was not surfaced as a visible hint:\n%s", log)
	}
	if !strings.Contains(log, "并不表示扫描器打不开") {
		t.Fatalf("hotkey hint does not clarify that the scanner is not failing to open:\n%s", log)
	}
	l.stateMu.Lock()
	at := l.hotkeyConflictAt
	l.stateMu.Unlock()
	if at.IsZero() {
		t.Fatal("hotkeyConflictAt was not recorded")
	}

	// The same conflict replayed within the window must not flood the log.
	before := strings.Count(log, "提示：扫描器热键注册失败")
	l.noteHotkeyConflict()
	after := strings.Count(readAppLog(t, l), "提示：扫描器热键注册失败")
	if after != before {
		t.Fatalf("hotkey hint was repeated within the throttle window: %d -> %d", before, after)
	}
}

// ---------------------------------------------------------------------------
// Default browser resolution and the "打开面板" pipeline
// ---------------------------------------------------------------------------

// fakeRegistryTable is an in-memory registry used by the browser resolution
// tests. Keys are "<root>|<path>|<value name>".
type fakeRegistryTable map[string]string

func registryLookupKey(root registry.Key, path, name string) string {
	return fmt.Sprintf("%d|%s|%s", root, path, name)
}

func (f fakeRegistryTable) set(root registry.Key, path, name, value string) {
	f[registryLookupKey(root, path, name)] = value
}

func (f fakeRegistryTable) lookup() registryStringReader {
	return func(root registry.Key, path, name string) (string, error) {
		if value, ok := f[registryLookupKey(root, path, name)]; ok {
			return value, nil
		}
		return "", errors.New("fake registry: value not found")
	}
}

func TestSplitWindowsCommandLine(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want []string
	}{
		{
			name: "quoted chrome command",
			in:   `"C:\Program Files\Google\Chrome\Application\chrome.exe" --single-argument %1`,
			want: []string{`C:\Program Files\Google\Chrome\Application\chrome.exe`, "--single-argument", "%1"},
		},
		{
			name: "quoted firefox command with quoted url placeholder",
			in:   `"C:\Program Files\Mozilla Firefox\firefox.exe" -osint -url "%1"`,
			want: []string{`C:\Program Files\Mozilla Firefox\firefox.exe`, "-osint", "-url", "%1"},
		},
		{
			name: "unquoted path without spaces",
			in:   `C:\Firefox\firefox.exe -osint -url "%1"`,
			want: []string{`C:\Firefox\firefox.exe`, "-osint", "-url", "%1"},
		},
		{
			name: "quoted chrome path with quoted placeholder",
			in:   `"C:\Program Files\Google\Chrome\Application\chrome.exe" "%1"`,
			want: []string{`C:\Program Files\Google\Chrome\Application\chrome.exe`, "%1"},
		},
		{
			name: "quoted flag value",
			in:   `"C:\apps\browser.exe" --profile="C:\Users\Me\My Profile"`,
			want: []string{`C:\apps\browser.exe`, `--profile=C:\Users\Me\My Profile`},
		},
		{
			name: "empty quoted argument is kept",
			in:   `"C:\apps\browser.exe" ""`,
			want: []string{`C:\apps\browser.exe`, ""},
		},
		{
			name: "backslashes that are not before a quote stay literal",
			in:   `C:\apps\nested\browser.exe --flag C:\some\path`,
			want: []string{`C:\apps\nested\browser.exe`, "--flag", `C:\some\path`},
		},
		{
			name: "escaped quote",
			in:   `"C:\apps\browser.exe" --title="say \"hi\""`,
			want: []string{`C:\apps\browser.exe`, `--title=say "hi"`},
		},
		{name: "empty", in: "", want: nil},
		{name: "whitespace only", in: " \t \r\n ", want: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := splitWindowsCommandLine(tc.in)
			if len(got) != len(tc.want) {
				t.Fatalf("splitWindowsCommandLine(%q) = %#v, want %#v", tc.in, got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Fatalf("splitWindowsCommandLine(%q)[%d] = %q, want %q", tc.in, i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestParseBrowserCommand(t *testing.T) {
	exe, args, ok := parseBrowserCommand(`"C:\Program Files\Google\Chrome\Application\chrome.exe" --single-argument %1`)
	if !ok || exe != `C:\Program Files\Google\Chrome\Application\chrome.exe` {
		t.Fatalf("parseBrowserCommand(chrome) = (%q, %v, %v)", exe, args, ok)
	}
	if len(args) != 2 || args[0] != "--single-argument" || args[1] != "%1" {
		t.Fatalf("parseBrowserCommand(chrome) args = %#v", args)
	}
	exe, _, ok = parseBrowserCommand(`"C:\Program Files\Mozilla Firefox\firefox.exe" -osint -url "%1"`)
	if !ok || exe != `C:\Program Files\Mozilla Firefox\firefox.exe` {
		t.Fatalf("parseBrowserCommand(firefox) = (%q, %v)", exe, ok)
	}
	for _, bad := range []string{"", "   ", `""`, `"" ""`} {
		if exe, _, ok := parseBrowserCommand(bad); ok {
			t.Errorf("parseBrowserCommand(%q) = (%q, ok); want failure", bad, exe)
		}
	}
}

func TestBrowserFamilyForExe(t *testing.T) {
	cases := map[string]browserFamily{
		`C:\Program Files\Google\Chrome\Application\chrome.exe`:                       browserFamilyChromium,
		`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`:                browserFamilyChromium,
		`C:\Program Files\BraveSoftware\Brave-Browser\Application\brave.exe`:          browserFamilyChromium,
		`C:\Users\Me\AppData\Local\Vivaldi\Application\vivaldi.exe`:                   browserFamilyChromium,
		`C:\Program Files\Opera\opera.exe`:                                            browserFamilyChromium,
		`C:\Users\Me\AppData\Local\Programs\Opera\launcher.exe`:                       browserFamilyChromium,
		`C:\Program Files\Chromium\Application\chromium.exe`:                          browserFamilyChromium,
		`C:\Program Files\Mozilla Firefox\firefox.exe`:                                browserFamilyFirefox,
		`C:\Program Files\Waterfox\waterfox.exe`:                                      browserFamilyFirefox,
		`C:\Program Files\LibreWolf\librewolf.exe`:                                    browserFamilyFirefox,
		`C:\Program Files\Some\launcher.exe`:                                          browserFamilyUnknown,
		`C:\Program Files\Yandex\YandexBrowser\Application\browser.exe`:               browserFamilyChromium,
		`C:\Program Files\Some\browser.exe`:                                           browserFamilyUnknown,
		`C:\Program Files\Google\Chrome\Application\chrome_proxy.exe`:                 browserFamilyUnknown,
		`C:\Program Files (x86)\Microsoft\EdgeWebView\Application\msedgewebview2.exe`: browserFamilyUnknown,
		`C:\Program Files\Internet Explorer\iexplore.exe`:                             browserFamilyUnknown,
		`C:\Windows\System32\notepad.exe`:                                             browserFamilyUnknown,
		``:                                                                            browserFamilyUnknown,
	}
	for exe, want := range cases {
		if got := browserFamilyForExe(exe); got != want {
			t.Errorf("browserFamilyForExe(%q) = %v, want %v", exe, got, want)
		}
	}
}

func TestDefaultBrowserNewWindowArgs(t *testing.T) {
	url := "http://127.0.0.1:8080/"
	chrome := defaultBrowser{ExePath: `C:\Program Files\Google\Chrome\Application\chrome.exe`, Family: browserFamilyChromium}
	if args, ok := chrome.newWindowArgs(url); !ok || len(args) != 2 || args[0] != "--new-window" || args[1] != url {
		t.Fatalf("chromium newWindowArgs = (%#v, %v), want [--new-window %s]", args, ok, url)
	}
	if got := chrome.displayName(); got != "Google Chrome" {
		t.Fatalf("chrome displayName = %q", got)
	}
	firefox := defaultBrowser{ExePath: `C:\Program Files\Mozilla Firefox\firefox.exe`, Family: browserFamilyFirefox}
	if args, ok := firefox.newWindowArgs(url); !ok || len(args) != 2 || args[0] != "-new-window" || args[1] != url {
		t.Fatalf("firefox newWindowArgs = (%#v, %v), want [-new-window %s]", args, ok, url)
	}
	if got := firefox.displayName(); got != "Mozilla Firefox" {
		t.Fatalf("firefox displayName = %q", got)
	}
	// Unknown browsers are never handed --new-window: they go through
	// ShellExecute instead.
	unknown := defaultBrowser{ExePath: `C:\Program Files\Internet Explorer\iexplore.exe`, Family: browserFamilyUnknown}
	if args, ok := unknown.newWindowArgs(url); ok || args != nil {
		t.Fatalf("unknown browser newWindowArgs = (%#v, %v), want fallback", args, ok)
	}
	if got := (defaultBrowser{ProgID: "SomeProgId"}).displayName(); got != "SomeProgId" {
		t.Fatalf("fallback displayName = %q, want SomeProgId", got)
	}
}

func TestResolveDefaultBrowserReadsChromeAssociation(t *testing.T) {
	table := fakeRegistryTable{}
	table.set(registry.CURRENT_USER, httpUserChoicePath, "ProgId", "ChromeHTML")
	table.set(registry.LOCAL_MACHINE, `Software\Classes\ChromeHTML\shell\open\command`, "",
		`"C:\Program Files\Google\Chrome\Application\chrome.exe" --single-argument %1`)

	got, err := resolveDefaultBrowser(table.lookup())
	if err != nil {
		t.Fatalf("resolveDefaultBrowser: %v", err)
	}
	if got.ProgID != "ChromeHTML" {
		t.Fatalf("ProgID = %q, want ChromeHTML", got.ProgID)
	}
	if got.ExePath != `C:\Program Files\Google\Chrome\Application\chrome.exe` {
		t.Fatalf("ExePath = %q", got.ExePath)
	}
	if got.Family != browserFamilyChromium {
		t.Fatalf("Family = %v, want chromium", got.Family)
	}
	if !strings.Contains(got.Command, "--single-argument %1") {
		t.Fatalf("Command = %q, want the raw registry template", got.Command)
	}
	if args, ok := got.newWindowArgs("http://127.0.0.1:8080/"); !ok || len(args) != 2 || args[0] != "--new-window" {
		t.Fatalf("newWindowArgs = (%#v, %v)", args, ok)
	}
}

func TestResolveDefaultBrowserPrefersPerUserAssociation(t *testing.T) {
	table := fakeRegistryTable{}
	table.set(registry.LOCAL_MACHINE, httpUserChoicePath, "ProgId", "MSEdgeHTM")
	table.set(registry.CURRENT_USER, httpUserChoicePath, "ProgId", "ChromeHTML")
	table.set(registry.CURRENT_USER, `Software\Classes\ChromeHTML\shell\open\command`, "",
		`"C:\Users\Me\AppData\Local\Google\Chrome\Application\chrome.exe" --single-argument %1`)
	table.set(registry.LOCAL_MACHINE, `Software\Classes\MSEdgeHTM\shell\open\command`, "",
		`"C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe" --single-argument %1`)

	got, err := resolveDefaultBrowser(table.lookup())
	if err != nil {
		t.Fatalf("resolveDefaultBrowser: %v", err)
	}
	if got.ProgID != "ChromeHTML" || got.Family != browserFamilyChromium {
		t.Fatalf("resolved %+v, want per-user ChromeHTML/chromium (HKCU before HKLM)", got)
	}
	if !strings.Contains(got.ExePath, `AppData\Local\Google\Chrome`) {
		t.Fatalf("ExePath = %q, want the per-user Chrome path", got.ExePath)
	}
}

func TestResolveDefaultBrowserFallsBackToHTTPSAndProtocolCommand(t *testing.T) {
	t.Run("https UserChoice when http is absent", func(t *testing.T) {
		table := fakeRegistryTable{}
		table.set(registry.CURRENT_USER, httpsUserChoicePath, "ProgId", "FirefoxURL-308046B0AF4A39CB")
		table.set(registry.LOCAL_MACHINE, `Software\Classes\FirefoxURL-308046B0AF4A39CB\shell\open\command`, "",
			`"C:\Program Files\Mozilla Firefox\firefox.exe" -osint -url "%1"`)
		got, err := resolveDefaultBrowser(table.lookup())
		if err != nil {
			t.Fatalf("resolveDefaultBrowser: %v", err)
		}
		if got.Family != browserFamilyFirefox {
			t.Fatalf("Family = %v, want firefox", got.Family)
		}
		if args, ok := got.newWindowArgs("http://127.0.0.1:8080/"); !ok || args[0] != "-new-window" {
			t.Fatalf("firefox newWindowArgs = (%#v, %v)", args, ok)
		}
	})
	t.Run("http shell open command when UserChoice is absent", func(t *testing.T) {
		table := fakeRegistryTable{}
		table.set(registry.CURRENT_USER, httpCommandPath, "",
			`"C:\Program Files\Google\Chrome\Application\chrome.exe" --single-argument %1`)
		got, err := resolveDefaultBrowser(table.lookup())
		if err != nil {
			t.Fatalf("resolveDefaultBrowser: %v", err)
		}
		if got.ProgID != "" || got.Family != browserFamilyChromium {
			t.Fatalf("resolved %+v, want the protocol handler command / chromium", got)
		}
		if got.ExePath != `C:\Program Files\Google\Chrome\Application\chrome.exe` {
			t.Fatalf("ExePath = %q", got.ExePath)
		}
	})
	t.Run("HKCR merged view for the ProgId command", func(t *testing.T) {
		table := fakeRegistryTable{}
		table.set(registry.CURRENT_USER, httpUserChoicePath, "ProgId", "ChromeHTML")
		table.set(registry.CLASSES_ROOT, `ChromeHTML\shell\open\command`, "",
			`"C:\Program Files\Google\Chrome\Application\chrome.exe" --single-argument %1`)
		got, err := resolveDefaultBrowser(table.lookup())
		if err != nil {
			t.Fatalf("resolveDefaultBrowser: %v", err)
		}
		if got.Family != browserFamilyChromium || got.ProgID != "ChromeHTML" {
			t.Fatalf("resolved %+v, want HKCR ChromeHTML/chromium", got)
		}
	})
}

func TestResolveDefaultBrowserSupportsUnknownAndRejectsInvalid(t *testing.T) {
	t.Run("unknown browser still resolves its executable", func(t *testing.T) {
		table := fakeRegistryTable{}
		table.set(registry.CURRENT_USER, httpUserChoicePath, "ProgId", "IE.HTTP")
		table.set(registry.CURRENT_USER, `Software\Classes\IE.HTTP\shell\open\command`, "",
			`"C:\Program Files\Internet Explorer\iexplore.exe" %1`)
		got, err := resolveDefaultBrowser(table.lookup())
		if err != nil {
			t.Fatalf("resolveDefaultBrowser: %v", err)
		}
		if got.Family != browserFamilyUnknown {
			t.Fatalf("Family = %v, want unknown for iexplore.exe", got.Family)
		}
		if _, ok := got.newWindowArgs("http://127.0.0.1:8080/"); ok {
			t.Fatal("unknown browser was given --new-window arguments")
		}
	})
	t.Run("invalid ProgId cannot escape its key and falls back to the protocol command", func(t *testing.T) {
		table := fakeRegistryTable{}
		table.set(registry.CURRENT_USER, httpUserChoicePath, "ProgId", `..\Evil`)
		table.set(registry.CURRENT_USER, httpCommandPath, "",
			`"C:\Program Files\Mozilla Firefox\firefox.exe" -osint -url "%1"`)
		got, err := resolveDefaultBrowser(table.lookup())
		if err != nil {
			t.Fatalf("resolveDefaultBrowser: %v", err)
		}
		if got.Family != browserFamilyFirefox || got.ExePath != `C:\Program Files\Mozilla Firefox\firefox.exe` {
			t.Fatalf("resolved %+v, want the protocol command fallback (Firefox)", got)
		}
	})
	t.Run("no association at all", func(t *testing.T) {
		if _, err := resolveDefaultBrowser(fakeRegistryTable{}.lookup()); err == nil {
			t.Fatal("resolveDefaultBrowser succeeded with an empty registry")
		}
	})
	t.Run("unparseable command", func(t *testing.T) {
		table := fakeRegistryTable{}
		table.set(registry.CURRENT_USER, httpCommandPath, "", `""`)
		if _, err := resolveDefaultBrowser(table.lookup()); err == nil {
			t.Fatal("resolveDefaultBrowser accepted an empty executable command")
		}
	})
}

// TestResolveDefaultBrowserRealRegistry is a read-only sanity check against
// the host registry: this is the code path the launcher runs in production.
// It skips when the host has no readable http association (e.g. a restricted
// test environment) instead of making the suite dependent on the machine.
func TestResolveDefaultBrowserRealRegistry(t *testing.T) {
	got, err := resolveDefaultBrowser(readRegistryString)
	if err != nil {
		t.Skipf("host default http browser could not be resolved: %v", err)
	}
	if strings.TrimSpace(got.ExePath) == "" || strings.TrimSpace(got.Command) == "" {
		t.Fatalf("resolveDefaultBrowser returned incomplete data: %+v", got)
	}
	t.Logf("host default browser: progID=%q exe=%q family=%v command=%q", got.ProgID, got.ExePath, got.Family, got.Command)
	if !strings.HasSuffix(strings.ToLower(got.ExePath), ".exe") {
		t.Fatalf("resolved executable %q does not look like an .exe", got.ExePath)
	}
}

// browserPipelineStub captures the calls made by openDashboardInBrowser and
// lets each test choose the outcome of every stage.
type browserPipelineStub struct {
	browser    defaultBrowser
	resolveErr error
	elevated   bool

	startCalls  int
	startedExe  string
	startedArgs []string
	startErr    error

	shellURLs   []string
	shellMethod string
	shellErr    error

	limitedCalls int
	limitedURL   string
	limitedErr   error

	waitCalls       int
	waitedPreferred string
	waitedTimeout   time.Duration
	window          browserWindowOutcome

	limitedWaitCalls int
	limitedWindow    browserWindowOutcome
}

// installBrowserPipelineStubs replaces the pipeline seams for one test.
func installBrowserPipelineStubs(t *testing.T, s *browserPipelineStub) {
	t.Helper()
	oldResolve := defaultBrowserResolver
	oldStart := startBrowserLauncher
	oldShell := shellOpenURLFunc
	oldWait := waitForLaunchedBrowserWindow
	oldBefore := snapshotWindowsBeforeLaunch
	oldElevated := processIsElevated
	oldHighIntegrity := processHighIntegrity
	oldLimited := launchBrowserLimited
	oldLimitedWait := waitForLimitedBrowserWindow
	t.Cleanup(func() {
		defaultBrowserResolver = oldResolve
		startBrowserLauncher = oldStart
		shellOpenURLFunc = oldShell
		waitForLaunchedBrowserWindow = oldWait
		snapshotWindowsBeforeLaunch = oldBefore
		processIsElevated = oldElevated
		processHighIntegrity = oldHighIntegrity
		launchBrowserLimited = oldLimited
		waitForLimitedBrowserWindow = oldLimitedWait
	})
	if s.shellMethod == "" {
		s.shellMethod = "ShellExecute"
	}
	defaultBrowserResolver = func() (defaultBrowser, error) { return s.browser, s.resolveErr }
	startBrowserLauncher = func(exe string, args []string) error {
		s.startCalls++
		s.startedExe = exe
		s.startedArgs = append([]string(nil), args...)
		return s.startErr
	}
	shellOpenURLFunc = func(url string) (string, error) {
		s.shellURLs = append(s.shellURLs, url)
		if s.shellErr != nil {
			return "", s.shellErr
		}
		return s.shellMethod, nil
	}
	snapshotWindowsBeforeLaunch = func() map[uintptr]struct{} { return nil }
	processIsElevated = func() bool { return s.elevated }
	processHighIntegrity = func() bool { return false }
	launchBrowserLimited = func(url, batchDir string) error {
		s.limitedCalls++
		s.limitedURL = url
		return s.limitedErr
	}
	waitForLaunchedBrowserWindow = func(preferredExe string, timeout time.Duration, _ func(string, ...any), _ map[uintptr]struct{}) browserWindowOutcome {
		s.waitCalls++
		s.waitedPreferred = preferredExe
		s.waitedTimeout = timeout
		return s.window
	}
	waitForLimitedBrowserWindow = func(preferredExe string, timeout time.Duration, _ func(string, ...any), _ map[uintptr]struct{}) browserWindowOutcome {
		s.limitedWaitCalls++
		s.waitedPreferred = preferredExe
		s.waitedTimeout = timeout
		return s.limitedWindow
	}
}

var chromeBrowserFixture = defaultBrowser{
	ProgID:  "ChromeHTML",
	Command: `"C:\Program Files\Google\Chrome\Application\chrome.exe" --single-argument %1`,
	ExePath: `C:\Program Files\Google\Chrome\Application\chrome.exe`,
	Family:  browserFamilyChromium,
}

var firefoxBrowserFixture = defaultBrowser{
	ProgID:  "FirefoxURL-308046B0AF4A39CB",
	Command: `"C:\Program Files\Mozilla Firefox\firefox.exe" -osint -url "%1"`,
	ExePath: `C:\Program Files\Mozilla Firefox\firefox.exe`,
	Family:  browserFamilyFirefox,
}

func captureBrowserLogs() (func(format string, args ...any), *[]string) {
	var lines []string
	return func(format string, args ...any) {
		lines = append(lines, fmt.Sprintf(format, args...))
	}, &lines
}

const dashboardTestURL = "http://127.0.0.1:8080/"

func TestOpenDashboardInBrowserUsesChromiumNewWindow(t *testing.T) {
	stub := &browserPipelineStub{
		browser: chromeBrowserFixture,
		window: browserWindowOutcome{
			Found: true, Title: "金条管家 v1.5 - 主面板 - Google Chrome",
			Kind: browserWindowKindDashboard, Foreground: true, Wait: 120 * time.Millisecond,
		},
	}
	installBrowserPipelineStubs(t, stub)
	logf, logs := captureBrowserLogs()

	out := openDashboardInBrowser(dashboardTestURL, logf)
	if !out.OK || !out.Launched {
		t.Fatalf("outcome = %+v, want OK/Launched", out)
	}
	if out.Browser != "Google Chrome" || out.ProgID != "ChromeHTML" || out.ExePath != chromeBrowserFixture.ExePath {
		t.Fatalf("resolved browser not reported: %+v", out)
	}
	if out.Method != "chromium --new-window" {
		t.Fatalf("Method = %q, want chromium --new-window", out.Method)
	}
	if stub.startCalls != 1 || stub.startedExe != chromeBrowserFixture.ExePath {
		t.Fatalf("start calls=%d exe=%q, want one chrome launch", stub.startCalls, stub.startedExe)
	}
	if len(stub.startedArgs) != 2 || stub.startedArgs[0] != "--new-window" || stub.startedArgs[1] != dashboardTestURL {
		t.Fatalf("started args = %#v, want [--new-window %s]", stub.startedArgs, dashboardTestURL)
	}
	if len(stub.shellURLs) != 0 {
		t.Fatalf("ShellExecute fallback was used after a successful launch: %v", stub.shellURLs)
	}
	if stub.waitCalls != 1 || stub.waitedPreferred != chromeBrowserFixture.ExePath {
		t.Fatalf("wait calls=%d preferred=%q, want one wait preferring the default browser", stub.waitCalls, stub.waitedPreferred)
	}
	if stub.waitedTimeout != 5*time.Second {
		t.Fatalf("window wait timeout = %v, want 5s", stub.waitedTimeout)
	}
	if !out.Window.Found || !out.Window.Foreground {
		t.Fatalf("window outcome = %+v, want found+foreground", out.Window)
	}
	joined := strings.Join(*logs, "\n")
	for _, want := range []string{
		"已解析默认 http 浏览器", "Google Chrome", "ChromeHTML",
		"已用默认浏览器 Google Chrome 启动新窗口", "chromium --new-window", "--new-window " + dashboardTestURL,
		"已找到金条管家页面窗口", "金条管家 v1.5 - 主面板 - Google Chrome", "已前置",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("logs missing %q:\n%s", want, joined)
		}
	}
}

func TestOpenDashboardInBrowserUsesFirefoxNewWindowFlag(t *testing.T) {
	stub := &browserPipelineStub{browser: firefoxBrowserFixture}
	installBrowserPipelineStubs(t, stub)
	out := openDashboardInBrowser(dashboardTestURL, nil)
	if !out.OK || out.Method != "firefox -new-window" {
		t.Fatalf("outcome = %+v, want firefox -new-window success", out)
	}
	if len(stub.startedArgs) != 2 || stub.startedArgs[0] != "-new-window" || stub.startedArgs[1] != dashboardTestURL {
		t.Fatalf("started args = %#v, want [-new-window %s]", stub.startedArgs, dashboardTestURL)
	}
	if stub.startedExe != firefoxBrowserFixture.ExePath {
		t.Fatalf("started exe = %q", stub.startedExe)
	}
}

func TestOpenDashboardInBrowserFallsBackToShellWhenNewWindowFails(t *testing.T) {
	stub := &browserPipelineStub{
		browser:  chromeBrowserFixture,
		startErr: errors.New("simulated CreateProcess failure"),
		window: browserWindowOutcome{
			Found: true, Title: "金条管家 v1.5 - 英雄回归 - Google Chrome",
			Kind: browserWindowKindDashboard, Restored: true, Foreground: true,
		},
	}
	installBrowserPipelineStubs(t, stub)
	logf, logs := captureBrowserLogs()

	out := openDashboardInBrowser(dashboardTestURL, logf)
	if !out.OK || !out.Launched {
		t.Fatalf("outcome = %+v, want fallback launch to succeed", out)
	}
	if out.Method != "ShellExecute" {
		t.Fatalf("Method = %q, want ShellExecute fallback", out.Method)
	}
	if out.LaunchError == nil || !strings.Contains(out.LaunchError.Error(), "simulated") {
		t.Fatalf("LaunchError = %v, want the direct-launch error", out.LaunchError)
	}
	if len(stub.shellURLs) != 1 || stub.shellURLs[0] != dashboardTestURL {
		t.Fatalf("ShellExecute URLs = %v, want [%s]", stub.shellURLs, dashboardTestURL)
	}
	// The default browser is still preferred for window lookup after fallback.
	if stub.waitedPreferred != chromeBrowserFixture.ExePath {
		t.Fatalf("waited preferred = %q, want chrome exe", stub.waitedPreferred)
	}
	joined := strings.Join(*logs, "\n")
	for _, want := range []string{"打开新窗口失败", "simulated CreateProcess failure", "ShellExecute", "已从最小化恢复并已前置"} {
		if !strings.Contains(joined, want) {
			t.Errorf("logs missing %q:\n%s", want, joined)
		}
	}
}

func TestOpenDashboardInBrowserFallsBackToShellForUnknownBrowser(t *testing.T) {
	stub := &browserPipelineStub{
		browser: defaultBrowser{
			ProgID:  "IE.HTTP",
			Command: `"C:\Program Files\Internet Explorer\iexplore.exe" %1`,
			ExePath: `C:\Program Files\Internet Explorer\iexplore.exe`,
			Family:  browserFamilyUnknown,
		},
	}
	installBrowserPipelineStubs(t, stub)
	logf, logs := captureBrowserLogs()

	out := openDashboardInBrowser(dashboardTestURL, logf)
	if !out.OK || out.Method != "ShellExecute" {
		t.Fatalf("outcome = %+v, want ShellExecute", out)
	}
	if stub.startCalls != 0 {
		t.Fatal("unknown browser was started directly instead of going through ShellExecute")
	}
	if len(stub.shellURLs) != 1 || stub.shellURLs[0] != dashboardTestURL {
		t.Fatalf("ShellExecute URLs = %v", stub.shellURLs)
	}
	// Even for an unknown browser the resolved exe is used as the window
	// preference so its window can still be brought forward.
	if stub.waitedPreferred != `C:\Program Files\Internet Explorer\iexplore.exe` {
		t.Fatalf("waited preferred = %q", stub.waitedPreferred)
	}
	if joined := strings.Join(*logs, "\n"); !strings.Contains(joined, "不是已知的 Chromium/Firefox 内核") {
		t.Errorf("logs do not explain the fallback:\n%s", joined)
	}
}

func TestOpenDashboardInBrowserUsesRundllFallbackAndFallsBackToShellOnResolveError(t *testing.T) {
	t.Run("resolution error falls back to rundll32", func(t *testing.T) {
		stub := &browserPipelineStub{
			resolveErr:  errors.New("simulated missing UserChoice"),
			shellMethod: "rundll32",
			window: browserWindowOutcome{
				Found: true, Title: "金条管家 v1.5 - 主面板 - Mozilla Firefox",
				Kind: browserWindowKindDashboard, Foreground: true,
			},
		}
		installBrowserPipelineStubs(t, stub)
		logf, logs := captureBrowserLogs()
		out := openDashboardInBrowser(dashboardTestURL, logf)
		if !out.OK || out.Method != "rundll32" {
			t.Fatalf("outcome = %+v, want rundll32 success", out)
		}
		if stub.startCalls != 0 {
			t.Fatalf("start was called %d times without a resolved browser", stub.startCalls)
		}
		if stub.waitedPreferred != "" {
			t.Fatalf("waited preferred = %q, want empty when resolution failed", stub.waitedPreferred)
		}
		joined := strings.Join(*logs, "\n")
		for _, want := range []string{"未能解析默认 http 浏览器", "simulated missing UserChoice", "rundll32", "已前置"} {
			if !strings.Contains(joined, want) {
				t.Errorf("logs missing %q:\n%s", want, joined)
			}
		}
	})
}

func TestOpenDashboardInBrowserReportsTotalFailure(t *testing.T) {
	stub := &browserPipelineStub{
		browser:  chromeBrowserFixture,
		startErr: errors.New("direct launch refused"),
		shellErr: errors.New("ShellExecuteW 返回 0；rundll32 回退失败: simulated"),
	}
	installBrowserPipelineStubs(t, stub)
	logf, logs := captureBrowserLogs()

	out := openDashboardInBrowser(dashboardTestURL, logf)
	if out.OK || out.Launched {
		t.Fatalf("outcome = %+v, want failure", out)
	}
	if out.Err == nil || !strings.Contains(out.Err.Error(), "ShellExecuteW 返回 0") {
		t.Fatalf("Err = %v, want the combined fallback error", out.Err)
	}
	if out.Method != "" {
		t.Fatalf("Method = %q on total failure, want empty", out.Method)
	}
	if stub.waitCalls != 0 {
		t.Fatalf("window wait ran %d times after every launch path failed", stub.waitCalls)
	}
	joined := strings.Join(*logs, "\n")
	for _, want := range []string{"打开新窗口失败", "打开面板失败", "ShellExecuteW 返回 0"} {
		if !strings.Contains(joined, want) {
			t.Errorf("logs missing %q:\n%s", want, joined)
		}
	}
}

func TestOpenDashboardInBrowserLogsUnconfirmedWindow(t *testing.T) {
	stub := &browserPipelineStub{browser: chromeBrowserFixture} // window.Found == false
	installBrowserPipelineStubs(t, stub)
	logf, logs := captureBrowserLogs()

	out := openDashboardInBrowser(dashboardTestURL, logf)
	if !out.OK {
		t.Fatalf("outcome = %+v, want OK (the browser was launched)", out)
	}
	if out.Window.Found {
		t.Fatalf("Window = %+v, want not found", out.Window)
	}
	joined := strings.Join(*logs, "\n")
	if !strings.Contains(joined, "未找到可前置的浏览器窗口") {
		t.Errorf("logs do not report the unconfirmed window:\n%s", joined)
	}
	if strings.Contains(joined, "已前置") {
		t.Errorf("logs claim the window was foregrounded when it was not:\n%s", joined)
	}
}

func TestOpenDashboardInBrowserLogsForegroundFailure(t *testing.T) {
	stub := &browserPipelineStub{
		browser: chromeBrowserFixture,
		window: browserWindowOutcome{
			Found: true, Title: "金条管家 v1.5 - 主面板 - Google Chrome",
			Kind: browserWindowKindDashboard, Restored: true, Foreground: false,
		},
	}
	installBrowserPipelineStubs(t, stub)
	logf, logs := captureBrowserLogs()

	out := openDashboardInBrowser(dashboardTestURL, logf)
	if !out.OK || out.Window.Foreground {
		t.Fatalf("outcome = %+v, want launched with unconfirmed foreground", out)
	}
	joined := strings.Join(*logs, "\n")
	for _, want := range []string{"已从最小化恢复并", "未能取得前台焦点"} {
		if !strings.Contains(joined, want) {
			t.Errorf("logs missing %q:\n%s", want, joined)
		}
	}
}

// TestOpenURLForLauncherDefaultSeamRunsPipeline verifies that the replaceable
// openURLForLauncher seam still runs the new default-browser pipeline when it
// has not been replaced by a test.
func TestOpenURLForLauncherDefaultSeamRunsPipeline(t *testing.T) {
	stub := &browserPipelineStub{
		browser: chromeBrowserFixture,
		window: browserWindowOutcome{
			Found: true, Title: "金条管家 v1.5 - 主面板 - Google Chrome",
			Kind: browserWindowKindDashboard, Foreground: true,
		},
	}
	installBrowserPipelineStubs(t, stub)

	if !openURLForLauncher(dashboardTestURL) {
		t.Fatal("default openURLForLauncher returned false for a successful launch")
	}
	if stub.startCalls != 1 || len(stub.startedArgs) != 2 || stub.startedArgs[0] != "--new-window" || stub.startedArgs[1] != dashboardTestURL {
		t.Fatalf("default seam did not launch --new-window: calls=%d args=%#v", stub.startCalls, stub.startedArgs)
	}
}

// TestOpenDashboardLogsBrowserAndWindowDetails runs the real openDashboard
// entry point with the browser/window seams stubbed: the detailed pipeline
// diagnostics must land in the launcher's app.log (and therefore in its log
// pane) alongside the usual start/open lines.
func TestOpenDashboardLogsBrowserAndWindowDetails(t *testing.T) {
	port := freeLocalPort(t)
	startHelperBackend(t, port)
	l := testLauncherForPort(t, port)
	defer l.stopServer()

	stub := &browserPipelineStub{
		browser: chromeBrowserFixture,
		window: browserWindowOutcome{
			Found: true, Title: "金条管家 v1.5 - 英雄回归 - Google Chrome",
			Kind: browserWindowKindDashboard, Restored: true, Foreground: true, Wait: 80 * time.Millisecond,
		},
	}
	installBrowserPipelineStubs(t, stub)

	l.openDashboard()

	if stub.startCalls != 1 || len(stub.startedArgs) != 2 || stub.startedArgs[0] != "--new-window" {
		t.Fatalf("openDashboard did not use the new-window pipeline: calls=%d args=%#v", stub.startCalls, stub.startedArgs)
	}
	if want := fmt.Sprintf("http://127.0.0.1:%d/", port); stub.startedArgs[1] != want {
		t.Fatalf("opened %q, want %q", stub.startedArgs[1], want)
	}
	log := readAppLog(t, l)
	for _, want := range []string{
		"正在默认浏览器中打开面板",
		"已解析默认 http 浏览器", "Google Chrome", "ChromeHTML",
		"已用默认浏览器 Google Chrome 启动新窗口", "chromium --new-window",
		"--new-window http://127.0.0.1:",
		"已找到金条管家页面窗口", "金条管家 v1.5 - 英雄回归 - Google Chrome",
		"已从最小化恢复并已前置",
		"打开面板流程完成",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("app.log missing %q:\n%s", want, log)
		}
	}
}

func TestOpenDashboardLogsFailureWithoutReplacingSeam(t *testing.T) {
	port := freeLocalPort(t)
	startHelperBackend(t, port)
	l := testLauncherForPort(t, port)
	defer l.stopServer()

	stub := &browserPipelineStub{
		browser:  chromeBrowserFixture,
		startErr: errors.New("direct launch refused"),
		shellErr: errors.New("ShellExecuteW 返回 0；rundll32 回退失败: simulated"),
	}
	installBrowserPipelineStubs(t, stub)

	l.openDashboard()

	log := readAppLog(t, l)
	for _, want := range []string{
		"用默认浏览器 Google Chrome 打开新窗口失败", "direct launch refused",
		"打开面板失败", "ShellExecuteW 返回 0",
		"无法打开默认浏览器，请手动访问",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("app.log missing %q:\n%s", want, log)
		}
	}
	if strings.Contains(log, "打开面板流程完成") {
		t.Errorf("failure path logged the success completion line:\n%s", log)
	}
}

// Real-machine regression: the launcher runs elevated (High integrity). A
// direct Chrome --new-window / ShellExecute from that token was silently
// ignored, so the elevated branch must use the de-elevated runas channel and
// focus the resulting (possibly existing) browser window.
func TestOpenDashboardInBrowserElevatedUsesLimitedTokenChannel(t *testing.T) {
	stub := &browserPipelineStub{
		browser:  chromeBrowserFixture,
		elevated: true,
		limitedWindow: browserWindowOutcome{
			Found: true, Title: "金条管家 v1.5 - 主面板 - Google Chrome",
			Kind: browserWindowKindDashboard, Restored: true, Foreground: true,
			Wait: 240 * time.Millisecond,
		},
	}
	installBrowserPipelineStubs(t, stub)
	logf, logs := captureBrowserLogs()

	out := openDashboardInBrowser(dashboardTestURL, logf, t.TempDir())
	if !out.OK || !out.Launched || out.Method != limitedTokenLaunchMethod {
		t.Fatalf("outcome = %+v, want OK/Launched via %s", out, limitedTokenLaunchMethod)
	}
	if stub.startCalls != 0 {
		t.Fatalf("elevated branch called startBrowserLauncher %d times; want 0 (direct high-token launch is unreliable)", stub.startCalls)
	}
	if stub.limitedCalls != 1 || stub.limitedURL != dashboardTestURL {
		t.Fatalf("limited launch calls=%d url=%q, want one %q", stub.limitedCalls, stub.limitedURL, dashboardTestURL)
	}
	if stub.shellURLs != nil && len(stub.shellURLs) != 0 {
		t.Fatalf("elevated limited launch unexpectedly fell back to ShellExecute: %v", stub.shellURLs)
	}
	if stub.limitedWaitCalls != 1 || stub.waitCalls != 0 {
		t.Fatalf("limitedWaitCalls=%d waitCalls=%d, want 1/0", stub.limitedWaitCalls, stub.waitCalls)
	}
	if !out.Window.Foreground || !out.Window.Restored {
		t.Fatalf("window outcome = %+v, want restored+foreground", out.Window)
	}
	log := strings.Join(*logs, "\n")
	for _, want := range []string{
		"检测到启动器以管理员身份运行", "runas /trustlevel", "普通用户权限",
		"已通过普通用户权限请求浏览器打开面板", "已找到金条管家页面窗口", "已从最小化恢复并已前置",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("logs missing %q:\n%s", want, log)
		}
	}
}

// If the de-elevated helper itself fails (policy disabled runas, timeout, …),
// keep the existing direct/ShellExecute fallbacks instead of giving up.
func TestOpenDashboardInBrowserElevatedLimitedFailureFallsBack(t *testing.T) {
	stub := &browserPipelineStub{
		browser:    chromeBrowserFixture,
		elevated:   true,
		limitedErr: errors.New("runas limited refused"),
		window: browserWindowOutcome{
			Found: true, Title: "金条管家 v1.5 - 主面板 - Google Chrome",
			Kind: browserWindowKindDashboard, Foreground: true, Wait: 120 * time.Millisecond,
		},
	}
	installBrowserPipelineStubs(t, stub)
	logf, logs := captureBrowserLogs()

	out := openDashboardInBrowser(dashboardTestURL, logf, t.TempDir())
	if !out.OK || out.Method != "chromium --new-window" {
		t.Fatalf("outcome = %+v, want fallback to chromium --new-window", out)
	}
	if stub.limitedCalls != 1 || stub.startCalls != 1 || stub.waitCalls != 1 {
		t.Fatalf("calls limited=%d start=%d wait=%d, want 1/1/1", stub.limitedCalls, stub.startCalls, stub.waitCalls)
	}
	log := strings.Join(*logs, "\n")
	for _, want := range []string{"普通用户权限打开浏览器失败", "runas limited refused", "已用默认浏览器 Google Chrome 启动新窗口"} {
		if !strings.Contains(log, want) {
			t.Errorf("logs missing %q:\n%s", want, log)
		}
	}
}
