package main

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestLauncherInstanceGuardRejectsSecondInstance(t *testing.T) {
	port := freeLocalPort(t)
	oldActivate := activateExistingLauncher
	var activated atomic.Int32
	activateExistingLauncher = func() bool {
		activated.Add(1)
		return true
	}
	t.Cleanup(func() { activateExistingLauncher = oldActivate })

	first, ok := acquireLauncherInstance(port, 80*time.Millisecond)
	if !ok || first == nil {
		t.Fatalf("first acquireLauncherInstance = (%v, %v), want guard, true", first, ok)
	}
	defer first.Close()

	started := time.Now()
	second, ok := acquireLauncherInstance(port, 80*time.Millisecond)
	if ok || second != nil {
		if second != nil {
			second.Close()
		}
		t.Fatalf("second acquireLauncherInstance = (%v, %v), want nil, false", second, ok)
	}
	if activated.Load() != 1 {
		t.Fatalf("existing launcher activation calls = %d, want 1", activated.Load())
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("second instance check took %v; should reject an idle owner promptly", elapsed)
	}
}

func TestLauncherInstanceGuardWaitsForClosingOwner(t *testing.T) {
	port := freeLocalPort(t)
	oldActivate := activateExistingLauncher
	var activated atomic.Int32
	activateExistingLauncher = func() bool {
		activated.Add(1)
		return true
	}
	t.Cleanup(func() { activateExistingLauncher = oldActivate })

	first, ok := acquireLauncherInstance(port, 80*time.Millisecond)
	if !ok || first == nil {
		t.Fatalf("first acquireLauncherInstance = (%v, %v), want guard, true", first, ok)
	}
	first.SignalClosing()
	go func() {
		time.Sleep(250 * time.Millisecond)
		first.Close()
	}()

	started := time.Now()
	second, ok := acquireLauncherInstance(port, 3*time.Second)
	if !ok || second == nil {
		t.Fatalf("second acquireLauncherInstance = (%v, %v), want guard, true", second, ok)
	}
	second.Close()
	if activated.Load() != 0 {
		t.Fatalf("waiting instance activated the closing launcher %d times", activated.Load())
	}
	if elapsed := time.Since(started); elapsed < 150*time.Millisecond {
		t.Fatalf("second instance acquired after %v, before the closing owner released the mutex", elapsed)
	}
}

func TestRunningBackendPIDRecognisesBackendFromAnotherCopy(t *testing.T) {
	port := freeLocalPort(t)
	startHelperBackend(t, port)
	l := testLauncherForPort(t, port)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a second extracted copy: same executable basename, different
	// folder. The strict image-path check cannot match, but the helper server
	// identifies itself with X-Goldbar-Server: go.
	l.exePath = filepath.Join(`C:\another-goldbar-copy`, filepath.Base(exe))

	got, err := l.runningBackendPID()
	if err != nil {
		t.Fatalf("runningBackendPID: %v", err)
	}
	want, err := listenerPIDsOnPort(port)
	if err != nil {
		t.Fatalf("listenerPIDsOnPort: %v", err)
	}
	if len(want) == 0 || got != want[0] {
		t.Fatalf("runningBackendPID = %d, want listener %v", got, want)
	}
}

func TestDashboardWindowTitleIsSpecific(t *testing.T) {
	if !isDashboardWindowTitle("金条管家 v1.5 - 主面板 - Google Chrome") {
		t.Fatal("dashboard browser title was not recognised")
	}
	if isDashboardWindowTitle(launcherWindowTitle) {
		t.Fatal("launcher title must not be mistaken for a browser dashboard window")
	}
	if isDashboardWindowTitle("金条管家 v1.5 - 历史记录 - Google Chrome") {
		t.Fatal("a non-dashboard page title was accepted")
	}
}

func TestServerLogMessageStripsDuplicatePrefix(t *testing.T) {
	got := serverLogMessage("2026-12-23 08:26:32 - [server] - INFO - 仪表板: http://localhost:8080")
	want := "仪表板: http://localhost:8080"
	if got != want {
		t.Fatalf("serverLogMessage = %q, want %q", got, want)
	}
	if got := serverLogMessage("[Server] 已经整理好的行"); got != "[Server] 已经整理好的行" {
		t.Fatalf("non-logger line changed: %q", got)
	}
}

// ---------------------------------------------------------------------------
// Browser window filtering, selection and restore/focus
// ---------------------------------------------------------------------------

const (
	chromeTestExe   = `C:\Program Files\Google\Chrome\Application\chrome.exe`
	edgeTestExe     = `C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`
	firefoxTestExe  = `C:\Program Files\Mozilla Firefox\firefox.exe`
	codeTestExe     = `C:\Users\Me\AppData\Local\Programs\Microsoft VS Code\Code.exe`
	launcherTestExe = `C:\Users\Me\Desktop\1\金条管家.exe`
)

func browserCandidate(hwnd uintptr, title, class, image string, visible, minimized bool) browserWindowInfo {
	return browserWindowInfo{
		HWND: hwnd, Title: title, ClassName: class, ImagePath: image,
		Visible: visible, Minimized: minimized,
	}
}

func TestIsGoldbarPageTitleAcceptsAnyPage(t *testing.T) {
	for _, title := range []string{
		"金条管家 v1.5 - 主面板 - Google Chrome",
		"金条管家 v1.5 - 英雄回归 - Google Chrome",
		"金条管家 v1.5 - 历史记录 - Google Chrome",
		"金条管家 v1.5 - 角色列表 - Mozilla Firefox",
		"金条管家",
	} {
		if !isGoldbarPageTitle(title) {
			t.Errorf("isGoldbarPageTitle(%q) = false, want true (any 金条管家 page must qualify)", title)
		}
	}
	for _, title := range []string{"", "Google Chrome", "新标签页 - Google Chrome", launcherWindowTitle, "金条管家 · 简洁启动器 - 主面板"} {
		if isGoldbarPageTitle(title) {
			t.Errorf("isGoldbarPageTitle(%q) = true, want false", title)
		}
	}
}

// TestSelectBrowserWindowFindsMinimizedHeroReturnWindow is the direct
// regression for the reported bug: Chrome was minimized on /hero-return with
// the title "金条管家 v1.5 - 英雄回归 - Google Chrome", and the old
// 主面板-only title match never found it.
func TestSelectBrowserWindowFindsMinimizedHeroReturnWindow(t *testing.T) {
	hero := browserCandidate(0x20, "金条管家 v1.5 - 英雄回归 - Google Chrome", chromeWidgetWinClass, chromeTestExe, true, true)
	candidates := []browserWindowInfo{
		browserCandidate(0x10, "新标签页 - Google Chrome", chromeWidgetWinClass, chromeTestExe, true, false),
		hero,
		// Electron apps also use Chrome_WidgetWin_1: the image name must keep
		// them out even when the title mentions the project.
		browserCandidate(0x30, "金条管家 - 项目 - Visual Studio Code", chromeWidgetWinClass, codeTestExe, true, false),
	}
	choice, ok := selectBrowserWindow(candidates, chromeTestExe)
	if !ok {
		t.Fatal("selectBrowserWindow found nothing; the minimized 英雄回归 window was missed")
	}
	if choice.Window.HWND != hero.HWND {
		t.Fatalf("selected hwnd %#x (%q), want the minimized hero-return window %#x", choice.Window.HWND, choice.Window.Title, hero.HWND)
	}
	if choice.Kind != browserWindowKindDashboard || choice.Tier != 1 {
		t.Fatalf("choice = %+v, want a dashboard-tier match", choice)
	}
}

func TestSelectBrowserWindowAcceptsAnyGoldbarRoute(t *testing.T) {
	for _, title := range []string{
		"金条管家 v1.5 - 主面板 - Google Chrome",
		"金条管家 v1.5 - 英雄回归 - Google Chrome",
		"金条管家 v1.5 - 历史记录 - Google Chrome",
		"金条管家 v1.5 - 角色列表 - Google Chrome",
	} {
		win := browserCandidate(0x40, title, chromeWidgetWinClass, chromeTestExe, true, true)
		choice, ok := selectBrowserWindow([]browserWindowInfo{win}, chromeTestExe)
		if !ok || choice.Window.HWND != win.HWND || choice.Kind != browserWindowKindDashboard {
			t.Errorf("title %q: choice=(%+v, %v), want dashboard selection", title, choice, ok)
		}
	}
}

func TestSelectBrowserWindowExcludesLauncherNonBrowsersAndHiddenWindows(t *testing.T) {
	candidates := []browserWindowInfo{
		browserCandidate(0x50, launcherWindowTitle, `\o/ Walk_MainWindow_Class \o/`, launcherTestExe, true, false),
		browserCandidate(0x51, "金条管家", "CabinetWClass", `C:\Windows\explorer.exe`, true, false),
		browserCandidate(0x52, "金条管家 v1.5 - 主面板 - 记事本", "Notepad", `C:\Windows\System32\notepad.exe`, true, false),
		browserCandidate(0x53, "金条管家 v1.5 - 主面板 - Google Chrome", chromeWidgetWinClass, chromeTestExe, false, false),
	}
	if choice, ok := selectBrowserWindow(candidates, chromeTestExe); ok {
		t.Fatalf("selected %+v, want nothing (launcher/explorer/notepad/hidden must be ignored)", choice)
	}
	// The same title as a visible, minimized browser window is accepted.
	minimized := browserCandidate(0x54, "金条管家 v1.5 - 主面板 - Google Chrome", chromeWidgetWinClass, chromeTestExe, true, true)
	if choice, ok := selectBrowserWindow([]browserWindowInfo{minimized}, chromeTestExe); !ok || choice.Window.HWND != 0x54 {
		t.Fatalf("minimized browser window not selected: (%+v, %v)", choice, ok)
	}
}

func TestSelectBrowserWindowClassFallbackOnlyWithoutImage(t *testing.T) {
	// Image path unreadable: the browser window class is enough to accept a
	// 金条管家 page.
	classOnly := browserCandidate(0x60, "金条管家 v1.5 - 英雄回归 - Google Chrome", chromeWidgetWinClass, "", true, true)
	if choice, ok := selectBrowserWindow([]browserWindowInfo{classOnly}, ""); !ok || choice.Window.HWND != 0x60 {
		t.Fatalf("class-only browser window not selected: (%+v, %v)", choice, ok)
	}
	// Image path unreadable and non-browser class: rejected.
	unknownClass := browserCandidate(0x61, "金条管家 v1.5 - 主面板", "SomeOtherAppClass", "", true, false)
	if _, ok := selectBrowserWindow([]browserWindowInfo{unknownClass}, ""); ok {
		t.Fatal("window with no browser evidence was selected")
	}
	// A readable non-browser image is authoritative even if the class looks
	// like Chromium.
	electron := browserCandidate(0x62, "金条管家 - 项目 - Visual Studio Code", chromeWidgetWinClass, codeTestExe, true, false)
	if _, ok := selectBrowserWindow([]browserWindowInfo{electron}, ""); ok {
		t.Fatal("Electron window (Code.exe) was mistaken for a browser")
	}
}

func TestSelectBrowserWindowPrefersGoldbarPageOverDefaultBrowserPage(t *testing.T) {
	chromeSettings := browserCandidate(0x70, "设置 - Google Chrome", chromeWidgetWinClass, chromeTestExe, true, false)
	edgePage := browserCandidate(0x71, "金条管家 v1.5 - 角色列表 - Microsoft Edge", chromeWidgetWinClass, edgeTestExe, true, false)

	choice, ok := selectBrowserWindow([]browserWindowInfo{chromeSettings, edgePage}, chromeTestExe)
	if !ok || choice.Window.HWND != edgePage.HWND || choice.Kind != browserWindowKindDashboard {
		t.Fatalf("choice = (%+v, %v), want the 金条管家 page in Edge even though Chrome is the default", choice, ok)
	}
}

func TestSelectBrowserWindowFallsBackToDefaultBrowserWindow(t *testing.T) {
	firefox := browserCandidate(0x80, "Mozilla Firefox", "MozillaWindowClass", firefoxTestExe, true, false)
	chromeMinimized := browserCandidate(0x81, "设置 - Google Chrome", chromeWidgetWinClass, chromeTestExe, true, true)
	edge := browserCandidate(0x82, "新建标签页 - Microsoft Edge", chromeWidgetWinClass, edgeTestExe, true, false)
	candidates := []browserWindowInfo{firefox, chromeMinimized, edge}

	choice, ok := selectBrowserWindow(candidates, chromeTestExe)
	if !ok || choice.Window.HWND != chromeMinimized.HWND {
		t.Fatalf("chrome default: choice=(%+v, %v), want the minimized Chrome window", choice, ok)
	}
	if choice.Kind != browserWindowKindDefault {
		t.Fatalf("Kind = %q, want %q", choice.Kind, browserWindowKindDefault)
	}

	choice, ok = selectBrowserWindow(candidates, edgeTestExe)
	if !ok || choice.Window.HWND != edge.HWND || choice.Kind != browserWindowKindDefault {
		t.Fatalf("edge default: choice=(%+v, %v), want the Edge window", choice, ok)
	}

	// Firefox default only matches its own window (tier 2), not Chrome/Edge.
	choice, ok = selectBrowserWindow(candidates, firefoxTestExe)
	if !ok || choice.Window.HWND != firefox.HWND || choice.Kind != browserWindowKindDefault {
		t.Fatalf("firefox default: choice=(%+v, %v), want the Firefox window", choice, ok)
	}
}

func TestSelectBrowserWindowChromiumFallbackRules(t *testing.T) {
	firefox := browserCandidate(0x90, "Mozilla Firefox", "MozillaWindowClass", firefoxTestExe, true, false)
	edge := browserCandidate(0x91, "新建标签页 - Microsoft Edge", chromeWidgetWinClass, edgeTestExe, true, false)
	notepad := browserCandidate(0x92, "无标题 - 记事本", "Notepad", `C:\Windows\System32\notepad.exe`, true, false)

	// Default browser is Chromium (Chrome) but no Chrome window exists: fall
	// back to another Chromium browser window.
	choice, ok := selectBrowserWindow([]browserWindowInfo{firefox, notepad, edge}, chromeTestExe)
	if !ok || choice.Window.HWND != edge.HWND || choice.Kind != browserWindowKindOther {
		t.Fatalf("chromium fallback: choice=(%+v, %v), want Edge as other-browser", choice, ok)
	}
	// Default browser is Firefox: do not jump to an unrelated Chromium window.
	if choice, ok := selectBrowserWindow([]browserWindowInfo{edge, firefox}, firefoxTestExe); !ok || choice.Window.HWND != firefox.HWND {
		t.Fatalf("firefox preferred: choice=(%+v, %v), want Firefox", choice, ok)
	}
	// Default browser is Firefox and no Firefox window exists: a Chromium
	// window must not be grabbed as a fallback.
	if choice, ok := selectBrowserWindow([]browserWindowInfo{edge, notepad}, firefoxTestExe); ok {
		t.Fatalf("firefox preferred, only Edge open: selected %+v, want nothing", choice)
	}
	// Default browser could not be resolved: any Chromium window may be used
	// to make the launched page visible, but Firefox is not treated as a
	// Chromium fallback.
	if choice, ok := selectBrowserWindow([]browserWindowInfo{firefox, edge}, ""); !ok || choice.Window.HWND != edge.HWND {
		t.Fatalf("unresolved default: choice=(%+v, %v), want Edge", choice, ok)
	}
	if _, ok := selectBrowserWindow([]browserWindowInfo{firefox}, ""); ok {
		t.Fatal("Firefox was chosen as a Chromium fallback")
	}
}

func TestSelectBrowserWindowMainPanelAndVisibilityTieBreaks(t *testing.T) {
	hero := browserCandidate(0xA0, "金条管家 v1.5 - 英雄回归 - Google Chrome", chromeWidgetWinClass, chromeTestExe, true, false)
	mainPanel := browserCandidate(0xA1, "金条管家 v1.5 - 主面板 - Google Chrome", chromeWidgetWinClass, chromeTestExe, true, false)
	history := browserCandidate(0xA2, "金条管家 v1.5 - 历史记录 - Google Chrome", chromeWidgetWinClass, chromeTestExe, true, false)

	// A visible 主面板 window wins over another visible 金条管家 page.
	choice, ok := selectBrowserWindow([]browserWindowInfo{hero, mainPanel, history}, chromeTestExe)
	if !ok || choice.Window.HWND != mainPanel.HWND {
		t.Fatalf("choice=(%+v, %v), want the 主面板 window", choice, ok)
	}
	// Without a 主面板 window, z-order decides: the first candidate wins.
	choice, ok = selectBrowserWindow([]browserWindowInfo{hero, history}, chromeTestExe)
	if !ok || choice.Window.HWND != hero.HWND {
		t.Fatalf("choice=(%+v, %v), want the first (topmost) 金条管家 window", choice, ok)
	}
	// Two 主面板 windows: the non-minimized (newly opened) one wins.
	mainMinimized := browserCandidate(0xA3, "金条管家 v1.5 - 主面板 - Google Chrome", chromeWidgetWinClass, chromeTestExe, true, true)
	mainVisible := browserCandidate(0xA4, "金条管家 v1.5 - 主面板 - Google Chrome", chromeWidgetWinClass, chromeTestExe, true, false)
	choice, ok = selectBrowserWindow([]browserWindowInfo{mainMinimized, mainVisible}, chromeTestExe)
	if !ok || choice.Window.HWND != mainVisible.HWND {
		t.Fatalf("choice=(%+v, %v), want the visible main panel, not the minimized one", choice, ok)
	}
	// Within the default-browser tier a non-minimized window is preferred.
	chromeMinimized := browserCandidate(0xB0, "设置 - Google Chrome", chromeWidgetWinClass, chromeTestExe, true, true)
	chromeVisible := browserCandidate(0xB1, "新标签页 - Google Chrome", chromeWidgetWinClass, chromeTestExe, true, false)
	choice, ok = selectBrowserWindow([]browserWindowInfo{chromeMinimized, chromeVisible}, chromeTestExe)
	if !ok || choice.Window.HWND != chromeVisible.HWND {
		t.Fatalf("choice=(%+v, %v), want the visible Chrome window", choice, ok)
	}
}

// withWindowFocusStubs replaces the window snapshot and focus seams for one
// test and shortens the poll intervals.
func withWindowFocusStubs(t *testing.T, snap func(map[uint32]string) []browserWindowInfo, bring func(uintptr) windowFocusResult) {
	t.Helper()
	oldSnapshot, oldBring := snapshotBrowserWindows, bringWindowToFront
	oldPoll, oldRetry := browserFocusPollInterval, browserFocusRetryInterval
	snapshotBrowserWindows = snap
	bringWindowToFront = bring
	browserFocusPollInterval = 10 * time.Millisecond
	browserFocusRetryInterval = 20 * time.Millisecond
	t.Cleanup(func() {
		snapshotBrowserWindows = oldSnapshot
		bringWindowToFront = oldBring
		browserFocusPollInterval = oldPoll
		browserFocusRetryInterval = oldRetry
	})
}

func TestWaitForDashboardWindowRestoresMinimizedGoldbarWindow(t *testing.T) {
	hero := browserCandidate(0x20, "金条管家 v1.5 - 英雄回归 - Google Chrome", chromeWidgetWinClass, chromeTestExe, true, true)
	withWindowFocusStubs(t, func(map[uint32]string) []browserWindowInfo {
		return []browserWindowInfo{hero}
	}, func(hwnd uintptr) windowFocusResult {
		if hwnd != hero.HWND {
			return windowFocusResult{}
		}
		return windowFocusResult{Restored: true, Foreground: true}
	})

	out := waitForDashboardWindow(chromeTestExe, 500*time.Millisecond, nil)
	if !out.Found || !out.Restored || !out.Foreground {
		t.Fatalf("outcome = %+v, want found + restored + foreground", out)
	}
	if out.Kind != browserWindowKindDashboard || out.Title != hero.Title {
		t.Fatalf("outcome = %+v, want the hero-return window", out)
	}
}

func TestWaitForDashboardWindowPollsUntilWindowAppears(t *testing.T) {
	hero := browserCandidate(0x20, "金条管家 v1.5 - 主面板 - Google Chrome", chromeWidgetWinClass, chromeTestExe, true, false)
	notepad := browserCandidate(0x21, "无标题 - 记事本", "Notepad", `C:\Windows\System32\notepad.exe`, true, false)
	var polls int
	withWindowFocusStubs(t, func(map[uint32]string) []browserWindowInfo {
		polls++
		if polls < 3 {
			return []browserWindowInfo{notepad}
		}
		return []browserWindowInfo{hero}
	}, func(hwnd uintptr) windowFocusResult {
		return windowFocusResult{Foreground: hwnd == hero.HWND}
	})

	out := waitForDashboardWindow(chromeTestExe, 2*time.Second, nil)
	if !out.Found || !out.Foreground || out.Title != hero.Title {
		t.Fatalf("outcome = %+v, want the window that appeared on poll %d", out, polls)
	}
	if polls < 3 {
		t.Fatalf("window found after only %d polls; the loop did not keep polling", polls)
	}
}

func TestWaitForDashboardWindowRetriesFocusUntilForeground(t *testing.T) {
	hero := browserCandidate(0x20, "金条管家 v1.5 - 主面板 - Google Chrome", chromeWidgetWinClass, chromeTestExe, true, true)
	var attempts int
	withWindowFocusStubs(t, func(map[uint32]string) []browserWindowInfo {
		return []browserWindowInfo{hero}
	}, func(hwnd uintptr) windowFocusResult {
		attempts++
		if attempts == 1 {
			return windowFocusResult{Restored: true, Foreground: false}
		}
		return windowFocusResult{Restored: false, Foreground: true}
	})

	out := waitForDashboardWindow(chromeTestExe, 2*time.Second, nil)
	if !out.Found || !out.Foreground {
		t.Fatalf("outcome = %+v, want foreground after a retry", out)
	}
	if !out.Restored {
		t.Fatal("Restored was lost across the retry (the first attempt restored the window)")
	}
	if attempts != 2 {
		t.Fatalf("focus attempts = %d, want 2", attempts)
	}
}

func TestWaitForDashboardWindowFallsBackToDefaultBrowserWindow(t *testing.T) {
	firefox := browserCandidate(0x30, "Mozilla Firefox", "MozillaWindowClass", firefoxTestExe, true, false)
	chromeSettings := browserCandidate(0x31, "设置 - Google Chrome", chromeWidgetWinClass, chromeTestExe, true, true)
	var focused []uintptr
	withWindowFocusStubs(t, func(map[uint32]string) []browserWindowInfo {
		return []browserWindowInfo{firefox, chromeSettings}
	}, func(hwnd uintptr) windowFocusResult {
		focused = append(focused, hwnd)
		return windowFocusResult{Restored: hwnd == chromeSettings.HWND, Foreground: true}
	})

	out := waitForDashboardWindow(chromeTestExe, 500*time.Millisecond, nil)
	if !out.Found || out.Kind != browserWindowKindDefault || out.Title != chromeSettings.Title {
		t.Fatalf("outcome = %+v, want the default Chrome window fallback", out)
	}
	if !out.Restored || !out.Foreground {
		t.Fatalf("outcome = %+v, want restored + foreground", out)
	}
	if len(focused) != 1 || focused[0] != chromeSettings.HWND {
		t.Fatalf("focused hwnds = %v, want [%#x]", focused, chromeSettings.HWND)
	}
}

func TestWaitForDashboardWindowTimesOut(t *testing.T) {
	withWindowFocusStubs(t, func(map[uint32]string) []browserWindowInfo {
		return nil
	}, func(uintptr) windowFocusResult {
		t.Error("bringWindowToFront called without a candidate window")
		return windowFocusResult{}
	})
	start := time.Now()
	out := waitForDashboardWindow(chromeTestExe, 60*time.Millisecond, nil)
	elapsed := time.Since(start)
	if out.Found || out.Foreground {
		t.Fatalf("outcome = %+v, want not found", out)
	}
	if elapsed < 50*time.Millisecond {
		t.Fatalf("wait returned after %v, before the 60ms timeout", elapsed)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("wait took %v, want it to respect the timeout", elapsed)
	}
	if out.Wait <= 0 {
		t.Fatalf("outcome.Wait = %v, want the measured wait duration", out.Wait)
	}
}

// The reported scenario: Chrome is minimized on /hero-return before the user
// clicks 打开面板. --new-window creates a fresh 主面板 window a moment later.
// The focus loop must wait for (and focus) that new window instead of grabbing
// the old hero-return window simply because it already matches 金条管家.
func TestWaitForNewDashboardWindowPrefersFreshWindowOverExistingHeroWindow(t *testing.T) {
	oldHero := browserCandidate(0x70, "金条管家 v1.5 - 英雄回归 - Google Chrome", chromeWidgetWinClass, chromeTestExe, true, true)
	freshMain := browserCandidate(0x71, "金条管家 v1.5 - 主面板 - Google Chrome", chromeWidgetWinClass, chromeTestExe, true, false)
	before := map[uintptr]struct{}{oldHero.HWND: {}}
	oldGrace := newBrowserWindowGrace
	newBrowserWindowGrace = 500 * time.Millisecond
	t.Cleanup(func() { newBrowserWindowGrace = oldGrace })

	var polls int
	var focused []uintptr
	withWindowFocusStubs(t, func(map[uint32]string) []browserWindowInfo {
		polls++
		if polls < 3 {
			return []browserWindowInfo{oldHero}
		}
		return []browserWindowInfo{oldHero, freshMain}
	}, func(hwnd uintptr) windowFocusResult {
		focused = append(focused, hwnd)
		if hwnd != freshMain.HWND {
			t.Errorf("focused hwnd %#x, want the fresh main-panel window %#x", hwnd, freshMain.HWND)
		}
		return windowFocusResult{Foreground: true}
	})

	out := waitForNewDashboardWindow(chromeTestExe, 2*time.Second, nil, before)
	if !out.Found || !out.Foreground || out.Title != freshMain.Title {
		t.Fatalf("outcome = %+v, want the fresh main-panel window", out)
	}
	if polls < 3 {
		t.Fatalf("only %d polls; loop did not wait for the new window", polls)
	}
	if len(focused) != 1 || focused[0] != freshMain.HWND {
		t.Fatalf("focused hwnds = %v, want [%#x]", focused, freshMain.HWND)
	}
}

// When the browser reuses an existing window (ShellExecute fallback, or a
// Chromium build that refuses --new-window), there is no fresh HWND. After the
// grace period the existing 金条管家 window is still restored and focused.
func TestWaitForNewDashboardWindowFallsBackToExistingAfterGrace(t *testing.T) {
	oldHero := browserCandidate(0x72, "金条管家 v1.5 - 英雄回归 - Google Chrome", chromeWidgetWinClass, chromeTestExe, true, true)
	before := map[uintptr]struct{}{oldHero.HWND: {}}
	oldGrace := newBrowserWindowGrace
	newBrowserWindowGrace = 60 * time.Millisecond
	t.Cleanup(func() { newBrowserWindowGrace = oldGrace })

	var focused []uintptr
	withWindowFocusStubs(t, func(map[uint32]string) []browserWindowInfo {
		return []browserWindowInfo{oldHero}
	}, func(hwnd uintptr) windowFocusResult {
		focused = append(focused, hwnd)
		return windowFocusResult{Restored: hwnd == oldHero.HWND, Foreground: hwnd == oldHero.HWND}
	})

	start := time.Now()
	out := waitForNewDashboardWindow(chromeTestExe, time.Second, nil, before)
	elapsed := time.Since(start)
	if !out.Found || !out.Foreground || !out.Restored || out.Title != oldHero.Title {
		t.Fatalf("outcome = %+v, want restored existing hero window fallback", out)
	}
	if elapsed < newBrowserWindowGrace {
		t.Fatalf("fallback focused the old window after %v, before the grace period %v", elapsed, newBrowserWindowGrace)
	}
	if len(focused) == 0 || focused[0] != oldHero.HWND {
		t.Fatalf("focused hwnds = %v, want the existing hero window after grace", focused)
	}
}

func TestBringWindowToFrontRealZeroHandleIsSafe(t *testing.T) {
	if got := bringWindowToFrontReal(0); got.Restored || got.Foreground {
		t.Fatalf("bringWindowToFrontReal(0) = %+v, want zero result", got)
	}
	// forceWindowToForeground is used by the single-instance activation path;
	// it must not panic on an invalid handle either.
	forceWindowToForeground(0)
}
