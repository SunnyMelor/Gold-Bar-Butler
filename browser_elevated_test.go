package main

import (
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestIntegrityRIDHighThresholdAndTokenReadable(t *testing.T) {
	if integrityRIDIsHigh(0x1000) || integrityRIDIsHigh(0x2000) {
		t.Fatal("Low/Medium integrity must not be treated as high")
	}
	if !integrityRIDIsHigh(0x3000) || !integrityRIDIsHigh(0x4000) {
		t.Fatal("High/System integrity must be treated as high")
	}
	// The real token read must succeed on every supported Windows process and
	// its result must agree with currentProcessHighIntegrity().
	rid, ok := tokenIntegrityRID(windows.GetCurrentProcessToken())
	if !ok || rid == 0 {
		t.Fatalf("tokenIntegrityRID failed: rid=%#x ok=%v", rid, ok)
	}
	if got, want := currentProcessHighIntegrity(), integrityRIDIsHigh(rid); got != want {
		t.Fatalf("currentProcessHighIntegrity() = %v, want %v for RID %#x", got, want, rid)
	}
}

func TestUseLimitedTokenLaunchHonoursElevationAndDiagnosticEnv(t *testing.T) {
	old := processIsElevated
	oldHigh := processHighIntegrity
	t.Cleanup(func() { processIsElevated = old; processHighIntegrity = oldHigh })
	processIsElevated = func() bool { return false }
	processHighIntegrity = func() bool { return false }
	t.Setenv("GOLDBAR_FORCE_LIMITED_OPEN", "")
	if useLimitedTokenLaunch() {
		t.Fatal("normal token without diagnostic env must use the direct path")
	}
	t.Setenv("GOLDBAR_FORCE_LIMITED_OPEN", "1")
	if !useLimitedTokenLaunch() {
		t.Fatal("diagnostic env must enable the limited-token path")
	}
	processIsElevated = func() bool { return true }
	t.Setenv("GOLDBAR_FORCE_LIMITED_OPEN", "")
	if !useLimitedTokenLaunch() {
		t.Fatal("elevated launcher must always use the limited-token path")
	}
	// Some machines run High without TokenElevation=1 (UAC disabled / whole
	// shell elevated); High integrity alone must trigger the limited path.
	processIsElevated = func() bool { return false }
	processHighIntegrity = func() bool { return true }
	if !useLimitedTokenLaunch() {
		t.Fatal("High-integrity launcher must use the limited-token path even if IsElevated() is false")
	}
}

func TestElevatedLaunchScriptUsesRunasWithoutEscapedQuotes(t *testing.T) {
	url := "http://127.0.0.1:8080/"
	script := limitedLaunchPowerShellScript(url)
	for _, want := range []string{
		"runas.exe", "/trustlevel:0x20000", "cmd.exe /c start " + url,
		"$ErrorActionPreference = 'Stop'", "$LASTEXITCODE",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("PowerShell/runas script missing %q: %s", want, script)
		}
	}
	// Go's os/exec escapes embedded quotes as \" and runas cannot parse that;
	// the production target string must therefore contain no double quotes.
	if strings.Contains(script, `\"`) {
		t.Fatalf("runas target must not contain backslash-escaped quotes: %s", script)
	}
	if !strings.HasSuffix(strings.ToLower(runasExecutable()), "runas.exe") {
		t.Fatalf("runasExecutable = %q, want runas.exe", runasExecutable())
	}
	if !strings.HasSuffix(strings.ToLower(powershellExecutable()), "powershell.exe") {
		t.Fatalf("powershellExecutable = %q, want powershell.exe", powershellExecutable())
	}
}

func TestIsLocalDashboardURLRejectsUnsafeTargets(t *testing.T) {
	for _, ok := range []string{
		"http://127.0.0.1:8080/",
		"http://127.0.0.1:18088/",
		"http://localhost:8080/history",
	} {
		if !isLocalDashboardURL(ok) {
			t.Errorf("isLocalDashboardURL(%q) = false, want true", ok)
		}
	}
	for _, bad := range []string{
		"",
		"https://example.com/",
		"http://127.0.0.1.evil.example:8080/",
		"http://127.0.0.1:8080/'; calc.exe; '",
		"http://127.0.0.1:8080/?a=1&calc.exe",
		"http://127.0.0.1:8080/\r\ncalc.exe",
		"file:///C:/Windows/win.ini",
	} {
		if isLocalDashboardURL(bad) {
			t.Errorf("isLocalDashboardURL(%q) = true, want false", bad)
		}
	}
	if err := launchBrowserWithLimitedToken("https://example.com/", t.TempDir()); err == nil {
		t.Fatal("limited launch accepted a non-local URL")
	}
}

// After the de-elevated launch, an already-running Chrome window (on another
// page) must not be focused until its title shows the target 主面板, otherwise
// the user would only see the old page and think nothing happened.
func TestWaitForLimitedLaunchWindowWaitsForMainPanelTitle(t *testing.T) {
	oldPage := browserCandidate(0x90, "金条管家 v1.5 - 角色列表 - Google Chrome", chromeWidgetWinClass, chromeTestExe, true, true)
	mainPage := oldPage
	mainPage.Title = "金条管家 v1.5 - 主面板 - Google Chrome"
	before := map[uintptr]struct{}{oldPage.HWND: {}}
	oldGrace := limitedBrowserMainWait
	limitedBrowserMainWait = 400 * time.Millisecond
	t.Cleanup(func() { limitedBrowserMainWait = oldGrace })

	var polls int
	var focused []uintptr
	withWindowFocusStubs(t, func(map[uint32]string) []browserWindowInfo {
		polls++
		if polls < 3 {
			return []browserWindowInfo{oldPage}
		}
		return []browserWindowInfo{mainPage}
	}, func(hwnd uintptr) windowFocusResult {
		focused = append(focused, hwnd)
		return windowFocusResult{Restored: true, Foreground: true}
	})

	out := waitForLimitedLaunchWindow(chromeTestExe, 2*time.Second, nil, before)
	if !out.Found || !out.Foreground || !out.Restored || out.Title != mainPage.Title {
		t.Fatalf("outcome = %+v, want restored+foreground main panel", out)
	}
	if polls < 3 {
		t.Fatalf("only %d polls; window was focused before its title became 主面板", polls)
	}
	if len(focused) != 1 || focused[0] != mainPage.HWND {
		t.Fatalf("focused hwnds = %v, want only the 主面板 window", focused)
	}
}

// If the target title never appears (e.g. Chrome opened a background tab and
// kept another page active), after the grace period we still restore/focus the
// existing 金条管家 window so the user sees the app rather than silence.
func TestWaitForLimitedLaunchWindowFallsBackToExistingAfterGrace(t *testing.T) {
	oldPage := browserCandidate(0x91, "金条管家 v1.5 - 历史记录 - Google Chrome", chromeWidgetWinClass, chromeTestExe, true, true)
	before := map[uintptr]struct{}{oldPage.HWND: {}}
	oldGrace := limitedBrowserMainWait
	limitedBrowserMainWait = 60 * time.Millisecond
	t.Cleanup(func() { limitedBrowserMainWait = oldGrace })

	var focused []uintptr
	withWindowFocusStubs(t, func(map[uint32]string) []browserWindowInfo {
		return []browserWindowInfo{oldPage}
	}, func(hwnd uintptr) windowFocusResult {
		focused = append(focused, hwnd)
		return windowFocusResult{Restored: true, Foreground: hwnd == oldPage.HWND}
	})

	start := time.Now()
	out := waitForLimitedLaunchWindow(chromeTestExe, time.Second, nil, before)
	elapsed := time.Since(start)
	if !out.Found || !out.Foreground || !out.Restored || out.Title != oldPage.Title {
		t.Fatalf("outcome = %+v, want restored existing window fallback", out)
	}
	if elapsed < limitedBrowserMainWait {
		t.Fatalf("fallback focused after %v, before grace %v", elapsed, limitedBrowserMainWait)
	}
	if len(focused) == 0 || focused[0] != oldPage.HWND {
		t.Fatalf("focused hwnds = %v, want existing window", focused)
	}
}
