package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The launcher is frequently started "as administrator" so the OCR scanner can
// register F9 without an extra UAC round-trip. A browser started directly from
// that high-integrity token (Chrome --new-window, ShellExecuteW or rundll32)
// either exits while Chrome cannot read the user's profile (Crashpad/AppData
// denied) or is silently forwarded to the existing medium-integrity Chrome as
// a background tab. That is why "打开面板" appeared to do nothing for the user
// while unit tests on a normal token passed.
//
// The fix is to route the browser launch through a de-elevated channel:
// `runas /trustlevel:0x20000` (invoked through hidden Windows PowerShell, which
// passes the command to runas without Go's backslash-escaped quotes) starts
// `cmd.exe /c start <url>` as a Basic User. PowerShell's own ShellExecute then
// hands the URL to the normal user-context browser; the regular
// restore/foreground pass below makes the window visible.
const limitedTokenLaunchMethod = "runas-limited-cmd-start"

var (
	// Seams so tests can exercise the elevated branch without starting runas
	// or touching a real browser.
	processIsElevated           = func() bool { return windows.GetCurrentProcessToken().IsElevated() }
	processHighIntegrity        = currentProcessHighIntegrity
	launchBrowserLimited        = launchBrowserWithLimitedToken
	waitForLimitedBrowserWindow = waitForLimitedLaunchWindow
)

// limitedBrowserMainWait is how long the limited-token path waits for the
// target page title (主面板) to show up after handing the URL to the shell.
// If the browser re-used an existing window and stayed on another page, we
// still fall back to focusing that window after this grace period.
var limitedBrowserMainWait = 3500 * time.Millisecond

// SECURITY_MANDATORY_HIGH_RID: any token at or above this integrity level can
// hit the same Chrome-profile access denial as a UAC-elevated token. Some
// machines run the launcher High even when TokenElevation reports 0 (for
// example when UAC is disabled or the whole shell is elevated), so checking
// IsElevated alone missed the real user's launcher. We check both.
const securityMandatoryHighRID uint32 = 0x3000

func tokenIntegrityRID(token windows.Token) (uint32, bool) {
	var n uint32
	_ = windows.GetTokenInformation(token, windows.TokenIntegrityLevel, nil, 0, &n)
	if n == 0 {
		return 0, false
	}
	buf := make([]byte, n)
	if err := windows.GetTokenInformation(token, windows.TokenIntegrityLevel, &buf[0], n, &n); err != nil {
		return 0, false
	}
	tml := (*windows.Tokenmandatorylabel)(unsafe.Pointer(&buf[0]))
	if tml.Label.Sid == nil || !tml.Label.Sid.IsValid() {
		return 0, false
	}
	count := tml.Label.Sid.SubAuthorityCount()
	if count == 0 {
		return 0, false
	}
	return tml.Label.Sid.SubAuthority(uint32(count - 1)), true
}

func integrityRIDIsHigh(rid uint32) bool {
	return rid >= securityMandatoryHighRID
}

// currentProcessHighIntegrity reports whether this process runs at High or
// System integrity, even if TokenElevation is 0.
func currentProcessHighIntegrity() bool {
	rid, ok := tokenIntegrityRID(windows.GetCurrentProcessToken())
	return ok && integrityRIDIsHigh(rid)
}

// useLimitedTokenLaunch reports whether the browser should be opened through
// the de-elevated runas helper. Elevated launchers must use it; the env hook
// lets us exercise the exact same production path from a normal test token.
func useLimitedTokenLaunch() bool {
	if processIsElevated() || processHighIntegrity() {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("GOLDBAR_FORCE_LIMITED_OPEN"))) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}

func runasExecutable() string {
	if root := strings.TrimSpace(os.Getenv("SystemRoot")); root != "" {
		p := filepath.Join(root, "System32", "runas.exe")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return "runas.exe"
}

func powershellExecutable() string {
	if root := strings.TrimSpace(os.Getenv("SystemRoot")); root != "" {
		p := filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return "powershell.exe"
}

// isLocalDashboardURL restricts the elevated helper to the local panel URL
// shapes the launcher itself produces. PowerShell receives the URL inside a
// single-quoted string, so quotes/whitespace/shell metacharacters are rejected.
func isLocalDashboardURL(url string) bool {
	url = strings.TrimSpace(url)
	if !strings.HasPrefix(url, "http://127.0.0.1:") && !strings.HasPrefix(url, "http://localhost:") {
		return false
	}
	for _, r := range url {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case strings.ContainsRune(":/._-", r):
		default:
			return false
		}
	}
	return true
}

// limitedLaunchPowerShellScript is the exact script executed by the hidden
// PowerShell child: it calls runas with a single target string (no embedded
// quotes, which runas cannot parse when escaped by Go's os/exec).
func limitedLaunchPowerShellScript(url string) string {
	runas := runasExecutable()
	runas = strings.ReplaceAll(runas, "'", "''")
	return `$ErrorActionPreference = 'Stop'; & '` + runas +
		`' /trustlevel:0x20000 'cmd.exe /c start ` + url + `'; if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }`
}

// launchBrowserWithLimitedToken starts the browser through the de-elevated
// channel at Basic User trust level. The unused batchDir argument is kept for
// compatibility with the previous implementation's callers/tests.
func launchBrowserWithLimitedToken(url, _ string) error {
	url = strings.TrimSpace(url)
	if !isLocalDashboardURL(url) {
		return fmt.Errorf("拒绝通过普通权限通道打开非本地面板地址: %q", url)
	}
	script := limitedLaunchPowerShellScript(url)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, powershellExecutable(),
		"-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden",
		"-ExecutionPolicy", "Bypass", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	if err := cmd.Run(); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return fmt.Errorf("普通用户权限启动浏览器超时")
		}
		return fmt.Errorf("普通用户权限启动浏览器失败: %w", err)
	}
	return nil
}

// waitForLimitedLaunchWindow focuses the browser after the de-elevated channel
// handed the URL to Chrome. A new window (Chrome was closed) is focused
// immediately; otherwise we wait briefly for the existing browser window to
// show the target 主面板 title, then focus any 金条管家 / default browser window.
func waitForLimitedLaunchWindow(preferredExe string, timeout time.Duration, logf func(format string, args ...any), before map[uintptr]struct{}) browserWindowOutcome {
	start := time.Now()
	deadline := start.Add(timeout)
	fallbackDeadline := start.Add(limitedBrowserMainWait)
	if fallbackDeadline.After(deadline) {
		fallbackDeadline = deadline
	}
	imageCache := make(map[uint32]string)
	var (
		outcome        browserWindowOutcome
		nextFocus      time.Time
		loggedFallback bool
	)
	for {
		candidates := snapshotBrowserWindows(imageCache)
		fresh := make([]browserWindowInfo, 0, len(candidates))
		for _, w := range candidates {
			if _, existed := before[w.HWND]; !existed {
				fresh = append(fresh, w)
			}
		}
		var choice browserWindowChoice
		chosen := false
		if c, ok := selectBrowserWindow(fresh, preferredExe); ok {
			choice, chosen = c, true
		} else if c, ok := selectBrowserWindow(candidates, preferredExe); ok {
			// A 主面板 title means the URL opened (or the window was already
			// showing the dashboard); focus it straight away.
			if isDashboardWindowTitle(c.Window.Title) {
				choice, chosen = c, true
			} else if !time.Now().Before(fallbackDeadline) {
				if logf != nil && !loggedFallback {
					logf("等待目标页面标题超时，回退聚焦已有的浏览器窗口。")
					loggedFallback = true
				}
				choice, chosen = c, true
			}
		}
		if chosen && !time.Now().Before(nextFocus) {
			focus := bringWindowToFront(choice.Window.HWND)
			outcome.Found = true
			outcome.Title = choice.Window.Title
			outcome.Kind = choice.Kind
			outcome.Restored = outcome.Restored || focus.Restored
			if focus.Foreground {
				outcome.Foreground = true
				outcome.Wait = time.Since(start)
				return outcome
			}
			nextFocus = time.Now().Add(browserFocusRetryInterval)
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			outcome.Wait = time.Since(start)
			return outcome
		}
		sleep := browserFocusPollInterval
		if remaining < sleep {
			sleep = remaining
		}
		time.Sleep(sleep)
	}
}
