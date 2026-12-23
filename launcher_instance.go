package main

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// launcherWindowTitle is shared by the Win32 window and the single-instance
// activation path. Keeping it in one place means a second launch always finds
// the window that belongs to the launcher already running on this port.
const launcherWindowTitle = "金条管家 · 简洁启动器"

const (
	launcherInstanceWait = 12 * time.Second
	swRestore            = 9
)

var (
	findWindowW          = user32DLL.NewProc("FindWindowW")
	showWindowW          = user32DLL.NewProc("ShowWindow")
	setForegroundWindowW = user32DLL.NewProc("SetForegroundWindow")
	bringWindowToTopW    = user32DLL.NewProc("BringWindowToTop")
	allowSetForegroundW  = user32DLL.NewProc("AllowSetForegroundWindow")
	setWindowPosW        = user32DLL.NewProc("SetWindowPos")
	getWindowTextLengthW = user32DLL.NewProc("GetWindowTextLengthW")
	getWindowTextW       = user32DLL.NewProc("GetWindowTextW")
)

const (
	swpNoSize      = 0x0001
	swpNoMove      = 0x0002
	swpShowWindow  = 0x0040
	hwndTopmost    = ^uintptr(0)
	hwndNotTopmost = ^uintptr(1)
)

// activateExistingLauncher is a variable so tests can observe the "bring the
// existing window forward" decision without touching a real desktop window.
var activateExistingLauncher = bringExistingLauncherToFront

// launcherInstanceGuard owns the per-port mutex held for the whole lifetime of
// the launcher. It prevents two launcher windows from fighting over the same
// backend: the old build allowed that, and closing the older window could kill
// the newer window's server after it had just been started.
//
// The closing event distinguishes "already open" from "in the middle of
// shutting down". A second launch normally activates the existing window and
// exits; during shutdown it waits for the mutex to be released, then starts
// normally instead of briefly running a second supervisor over the same port.
type launcherInstanceGuard struct {
	mutex   windows.Handle
	closing windows.Handle
	port    int
}

func launcherInstanceObjectNames(port int) (mutexName, closingName string) {
	return fmt.Sprintf(`Local\GoldbarButlerLauncherMutex-%d`, port),
		fmt.Sprintf(`Local\GoldbarButlerLauncherClosing-%d`, port)
}

// acquireLauncherInstance returns (nil, false) when another live launcher owns
// the port. On a non-"already exists" system error it fails open (nil, true):
// a broken mutex API must not make the application impossible to start.
func acquireLauncherInstance(port int, wait time.Duration) (*launcherInstanceGuard, bool) {
	mutexName, eventName := launcherInstanceObjectNames(port)
	mutexPtr, err := windows.UTF16PtrFromString(mutexName)
	if err != nil {
		return nil, true
	}
	eventPtr, err := windows.UTF16PtrFromString(eventName)
	if err != nil {
		return nil, true
	}
	deadline := time.Now().Add(wait)
	for {
		mutex, mutexErr := windows.CreateMutex(nil, false, mutexPtr)
		if mutexErr == nil {
			closing, eventErr := windows.CreateEvent(nil, 1, 0, eventPtr)
			if eventErr != nil && closing != 0 {
				if errors.Is(eventErr, windows.ERROR_ALREADY_EXISTS) {
					// The previous instance closes the event before releasing
					// the mutex. Defensively start each owner unsignaled.
					_ = windows.ResetEvent(closing)
				} else {
					_ = windows.CloseHandle(closing)
					closing = 0
				}
			}
			return &launcherInstanceGuard{mutex: mutex, closing: closing, port: port}, true
		}
		if mutex != 0 {
			_ = windows.CloseHandle(mutex)
		}
		if !errors.Is(mutexErr, windows.ERROR_ALREADY_EXISTS) {
			return nil, true
		}

		closingSignaled := false
		if event, openErr := windows.OpenEvent(windows.SYNCHRONIZE, false, eventPtr); openErr == nil {
			if result, _ := windows.WaitForSingleObject(event, 0); result == windows.WAIT_OBJECT_0 {
				closingSignaled = true
			}
			_ = windows.CloseHandle(event)
		}
		if closingSignaled && time.Now().Before(deadline) {
			time.Sleep(100 * time.Millisecond)
			continue
		}

		// An idle existing launcher, or one still awaiting its exit
		// confirmation, should simply come back to the foreground.
		activateExistingLauncher()
		return nil, false
	}
}

func (g *launcherInstanceGuard) SignalClosing() {
	if g != nil && g.closing != 0 {
		_ = windows.SetEvent(g.closing)
	}
}

func (g *launcherInstanceGuard) Close() {
	if g == nil {
		return
	}
	// Close the event first: the next owner creates it only after it has
	// acquired the mutex, so it must never inherit the old signaled state.
	if g.closing != 0 {
		_ = windows.CloseHandle(g.closing)
		g.closing = 0
	}
	if g.mutex != 0 {
		_ = windows.CloseHandle(g.mutex)
		g.mutex = 0
	}
}

func bringExistingLauncherToFront() bool {
	title, err := windows.UTF16PtrFromString(launcherWindowTitle)
	if err != nil {
		return false
	}
	hwnd, _, _ := findWindowW.Call(0, uintptr(unsafe.Pointer(title)))
	if hwnd == 0 {
		return false
	}
	forceWindowToForeground(hwnd)
	return true
}

func windowTitleText(hwnd uintptr) string {
	length, _, _ := getWindowTextLengthW.Call(hwnd)
	if length == 0 {
		return ""
	}
	buf := make([]uint16, length+1)
	_, _, _ = getWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return windows.UTF16ToString(buf)
}

// isDashboardWindowTitle reports whether title is the main panel page. Since
// the browser-open fix it is only a preference (tie-break) inside
// selectBrowserWindow: any 金条管家 page is accepted, because the user's
// Chrome was parked on /hero-return ("金条管家 v1.5 - 英雄回归 - Google
// Chrome") and never matched the old 主面板-only filter.
func isDashboardWindowTitle(title string) bool {
	return strings.Contains(title, "金条管家") &&
		strings.Contains(title, "主面板") &&
		!strings.Contains(title, "简洁启动器")
}

// ---------------------------------------------------------------------------
// Browser window discovery, selection and focus
// ---------------------------------------------------------------------------

const (
	chromeWidgetWinClass = "Chrome_WidgetWin_1"
	firefoxWindowClass   = "MozillaWindowClass"

	browserWindowKindDashboard = "dashboard"       // a 金条管家 page in any browser
	browserWindowKindDefault   = "default-browser" // another page of the default browser
	browserWindowKindOther     = "other-browser"   // fallback browser window
)

// browserWindowInfo is a snapshot of one top-level window plus the facts the
// selection rules need. Keeping it a plain struct makes window filtering and
// ranking testable without a real desktop.
type browserWindowInfo struct {
	HWND      uintptr
	Title     string
	ClassName string
	PID       uint32
	ImagePath string // owning process image path, "" when it could not be read
	Visible   bool
	Minimized bool
}

// browserWindowChoice is a selected window and the rule that matched it.
type browserWindowChoice struct {
	Window browserWindowInfo
	Kind   string
	Tier   int
}

// isLauncherOwnWindowTitle reports whether title is the launcher's own window
// (or a secondary Windows dialog titled after it), which must never be
// mistaken for the browser dashboard.
func isLauncherOwnWindowTitle(title string) bool {
	return strings.Contains(title, "简洁启动器") || title == launcherWindowTitle
}

// isGoldbarPageTitle reports whether a browser window title shows any 金条管家
// page: 主面板, 英雄回归, 历史记录, 角色列表, ... The launcher's own window is
// excluded. This is the acceptance rule for "find the browser window showing
// the app", replacing the old requirement that the title also contain 主面板.
func isGoldbarPageTitle(title string) bool {
	return strings.Contains(title, "金条管家") && !isLauncherOwnWindowTitle(title)
}

// browserWindowClassFamily maps a top-level window class to a browser family.
func browserWindowClassFamily(className string) browserFamily {
	switch className {
	case chromeWidgetWinClass:
		return browserFamilyChromium
	case firefoxWindowClass:
		return browserFamilyFirefox
	}
	return browserFamilyUnknown
}

// browserWindowFamily decides whether a top-level window belongs to a browser,
// and which family. The process image is authoritative when it could be read,
// because Chrome_WidgetWin_1 is also used by Electron apps (VS Code, Discord,
// ...). The window class is only a fallback for windows whose image path is
// unreadable.
func browserWindowFamily(w browserWindowInfo) browserFamily {
	if strings.TrimSpace(w.ImagePath) != "" {
		return browserFamilyForExe(w.ImagePath)
	}
	return browserWindowClassFamily(w.ClassName)
}

// selectBrowserWindow picks which top-level window to bring forward after the
// dashboard URL has been handed to the browser. candidates should be in
// EnumWindows z-order (topmost first); preferredExe is the executable path of
// the default browser resolved from the registry (may be empty).
//
// Ranking:
//  1. a browser window showing any 金条管家 page (not only 主面板), because the
//     user's Chrome may be on /hero-return while the new window opens;
//  2. a window of the default browser process on any other page;
//  3. a fallback Chromium window: another Chromium window when the default
//     browser is Chromium-family, or any Chromium window when the default
//     browser could not be resolved at all.
//
// Within a tier a main-panel window is preferred, then a non-minimized window,
// then the first in z-order. A minimized window on a 金条管家 page is still
// selected (that is the bug being fixed): the focus step restores it.
func selectBrowserWindow(candidates []browserWindowInfo, preferredExe string) (browserWindowChoice, bool) {
	preferred := strings.ToLower(normalizeImageName(preferredExe))
	allowChromiumFallback := preferred == "" || browserFamilyForExe(preferredExe) == browserFamilyChromium

	var (
		best       browserWindowChoice
		bestTier   int
		bestMain   bool
		bestIconic bool
		found      bool
	)
	for _, w := range candidates {
		if w.HWND == 0 || strings.TrimSpace(w.Title) == "" {
			continue
		}
		if !w.Visible && !w.Minimized {
			continue
		}
		if isLauncherOwnWindowTitle(w.Title) {
			continue
		}
		if browserWindowFamily(w) == browserFamilyUnknown {
			continue
		}
		imageBase := strings.ToLower(normalizeImageName(w.ImagePath))
		var (
			tier int
			kind string
		)
		switch {
		case isGoldbarPageTitle(w.Title):
			tier, kind = 1, browserWindowKindDashboard
		case preferred != "" && imageBase == preferred:
			tier, kind = 2, browserWindowKindDefault
		case allowChromiumFallback && browserWindowFamily(w) == browserFamilyChromium:
			tier, kind = 3, browserWindowKindOther
		default:
			continue
		}
		mainPanel := isDashboardWindowTitle(w.Title)
		better := !found || tier < bestTier
		if !better && tier == bestTier {
			switch {
			case mainPanel && !bestMain:
				better = true
			case mainPanel == bestMain && !w.Minimized && bestIconic:
				better = true
			}
		}
		if better {
			found = true
			best = browserWindowChoice{Window: w, Kind: kind, Tier: tier}
			bestTier, bestMain, bestIconic = tier, mainPanel, w.Minimized
		}
	}
	return best, found
}

var (
	isWindowVisibleW     = user32DLL.NewProc("IsWindowVisible")
	isIconicW            = user32DLL.NewProc("IsIconic")
	getClassNameW        = user32DLL.NewProc("GetClassNameW")
	getForegroundWindowW = user32DLL.NewProc("GetForegroundWindow")
)

func windowClassName(hwnd uintptr) string {
	var buf [256]uint16
	n, _, _ := getClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

var (
	browserWindowCallbackOnce sync.Once
	browserWindowCallback     uintptr
	browserWindowMu           sync.Mutex
	browserWindowCollector    []browserWindowInfo
)

// collectBrowserWindow is the EnumWindows callback for window snapshots. It
// only gathers cheap per-window facts (title, class, PID, visibility); the
// process image lookup happens after EnumWindows returns.
func collectBrowserWindow(hwnd, _ uintptr) uintptr {
	visible := false
	if r, _, _ := isWindowVisibleW.Call(hwnd); r != 0 {
		visible = true
	}
	minimized := false
	if r, _, _ := isIconicW.Call(hwnd); r != 0 {
		minimized = true
	}
	if !visible && !minimized {
		return 1
	}
	title := windowTitleText(hwnd)
	if strings.TrimSpace(title) == "" {
		return 1
	}
	info := browserWindowInfo{
		HWND:      hwnd,
		Title:     title,
		ClassName: windowClassName(hwnd),
		Visible:   visible,
		Minimized: minimized,
	}
	if r, _, _ := getWindowPID.Call(hwnd, uintptr(unsafe.Pointer(&info.PID))); r == 0 {
		info.PID = 0
	}
	browserWindowCollector = append(browserWindowCollector, info)
	return 1
}

// snapshotBrowserWindows enumerates the current desktop's visible (or
// minimized) titled top-level windows in EnumWindows z-order and attaches the
// owning process image path. imageCache (optional, caller-owned) avoids
// re-querying the same PID on every poll of the wait loop. It is a package
// variable so the focus loop can be tested without a real desktop.
var snapshotBrowserWindows = snapshotBrowserWindowsReal

func snapshotBrowserWindowsReal(imageCache map[uint32]string) []browserWindowInfo {
	browserWindowCallbackOnce.Do(func() {
		browserWindowCallback = windows.NewCallback(collectBrowserWindow)
	})
	browserWindowMu.Lock()
	browserWindowCollector = browserWindowCollector[:0]
	r1, _, _ := enumWindows.Call(browserWindowCallback, 0)
	list := append([]browserWindowInfo(nil), browserWindowCollector...)
	browserWindowMu.Unlock()
	if r1 == 0 {
		return nil
	}
	for i := range list {
		pid := list[i].PID
		if pid == 0 {
			continue
		}
		if imageCache != nil {
			if cached, ok := imageCache[pid]; ok {
				list[i].ImagePath = cached
				continue
			}
		}
		image, err := queryProcessImagePath(pid)
		if err != nil {
			image = ""
		}
		if imageCache != nil {
			imageCache[pid] = image
		}
		list[i].ImagePath = image
	}
	return list
}

// windowFocusResult reports what bringing a window forward actually achieved.
type windowFocusResult struct {
	Restored   bool // the window was minimized and ShowWindow(SW_RESTORE) un-minimized it
	Foreground bool // the window was verified as GetForegroundWindow afterwards
}

// browserWindowOutcome reports the result of the browser-window wait loop.
type browserWindowOutcome struct {
	Found      bool
	Title      string
	Kind       string
	Restored   bool
	Foreground bool
	Wait       time.Duration
}

// Package variables so tests can shorten the waits; production uses the
// values below.
var (
	// browserFocusPollInterval is how often the top-level window list is
	// re-read while waiting for the browser window to appear.
	browserFocusPollInterval = 150 * time.Millisecond
	// browserFocusRetryInterval is the minimum gap between foreground
	// attempts for a window that was found but did not become foreground.
	browserFocusRetryInterval = 500 * time.Millisecond
)

// bringWindowToFront is a package variable so tests can observe the
// restore/focus request without touching a real desktop window.
var bringWindowToFront = bringWindowToFrontReal

// bringWindowToFrontReal restores hwnd if (and only if) it is minimized, then
// asks Windows to bring it to the foreground. Restoring only iconic windows
// matters: ShowWindow(SW_RESTORE) on a maximized browser would un-maximize it.
// SetForegroundWindow is often refused for a process that does not own the
// foreground; the standard TOPMOST show/hide pair is used as a fallback, and
// the result is verified with GetForegroundWindow instead of being assumed.
func bringWindowToFrontReal(hwnd uintptr) windowFocusResult {
	var result windowFocusResult
	if hwnd == 0 {
		return result
	}
	if r, _, _ := isIconicW.Call(hwnd); r != 0 {
		_, _, _ = showWindowW.Call(hwnd, swRestore)
		if r2, _, _ := isIconicW.Call(hwnd); r2 == 0 {
			result.Restored = true
		}
	}
	var pid uint32
	if r, _, _ := getWindowPID.Call(hwnd, uintptr(unsafe.Pointer(&pid))); r != 0 && pid != 0 {
		_, _, _ = allowSetForegroundW.Call(uintptr(pid))
	}
	if r, _, _ := setForegroundWindowW.Call(hwnd); r != 0 {
		_, _, _ = bringWindowToTopW.Call(hwnd)
		if foregroundWindowIs(hwnd) {
			result.Foreground = true
			return result
		}
	} else {
		_, _, _ = bringWindowToTopW.Call(hwnd)
	}
	flags := uintptr(swpNoSize | swpNoMove | swpShowWindow)
	_, _, _ = setWindowPosW.Call(hwnd, hwndTopmost, 0, 0, 0, 0, flags)
	_, _, _ = setWindowPosW.Call(hwnd, hwndNotTopmost, 0, 0, 0, 0, flags)
	// Give the foreground lock a moment to settle before reporting.
	for i := 0; i < 5; i++ {
		if foregroundWindowIs(hwnd) {
			result.Foreground = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	return result
}

func foregroundWindowIs(hwnd uintptr) bool {
	r, _, _ := getForegroundWindowW.Call()
	return r != 0 && r == hwnd
}

// waitForDashboardWindow polls the top-level windows until a suitable browser
// window is found and brought forward, or timeout elapses. It returns what was
// found and achieved so the caller can log it honestly. The polling runs on
// the caller's goroutine (openDashboard's worker goroutine), never on the UI
// thread.
func waitForDashboardWindow(preferredExe string, timeout time.Duration, _ func(format string, args ...any)) browserWindowOutcome {
	start := time.Now()
	deadline := start.Add(timeout)
	imageCache := make(map[uint32]string)
	var (
		outcome   browserWindowOutcome
		nextFocus time.Time
	)
	for {
		candidates := snapshotBrowserWindows(imageCache)
		if choice, ok := selectBrowserWindow(candidates, preferredExe); ok {
			outcome.Found = true
			outcome.Title = choice.Window.Title
			outcome.Kind = choice.Kind
			if !time.Now().Before(nextFocus) {
				focus := bringWindowToFront(choice.Window.HWND)
				outcome.Restored = outcome.Restored || focus.Restored
				if focus.Foreground {
					outcome.Foreground = true
					outcome.Wait = time.Since(start)
					return outcome
				}
				nextFocus = time.Now().Add(browserFocusRetryInterval)
			}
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

// newBrowserWindowGrace is how long the launcher looks for a freshly created
// browser window before falling back to focusing an already-open one. It is a
// variable so tests can shorten it.
var newBrowserWindowGrace = 3 * time.Second

func snapshotBrowserWindowHandles() map[uintptr]struct{} {
	list := snapshotBrowserWindows(make(map[uint32]string))
	out := make(map[uintptr]struct{}, len(list))
	for _, w := range list {
		if w.HWND != 0 {
			out[w.HWND] = struct{}{}
		}
	}
	return out
}

// waitForNewDashboardWindow is the focus half of "打开面板". It first looks for
// a browser window that did not exist before launch (the --new-window result)
// and brings that forward. Only if no new browser window appears within
// newBrowserWindowGrace does it fall back to an already-existing 金条管家 /
// default-browser window (for example when ShellExecute reused the current
// window instead of creating a new one).
//
// Preferring the new window is essential: if Chrome was minimized on
// /hero-return, that old window matches "any 金条管家 page" immediately, while
// the fresh 主面板 window needs a moment to appear. Focusing the old window
// first would show the wrong page even though the new window opened correctly.
func waitForNewDashboardWindow(preferredExe string, timeout time.Duration, logf func(format string, args ...any), before map[uintptr]struct{}) browserWindowOutcome {
	start := time.Now()
	deadline := start.Add(timeout)
	fallbackDeadline := start.Add(newBrowserWindowGrace)
	if fallbackDeadline.After(deadline) {
		fallbackDeadline = deadline
	}
	imageCache := make(map[uint32]string)
	var (
		outcome        browserWindowOutcome
		nextFocus      time.Time
		fallback       browserWindowChoice
		haveFallback   bool
		sawFresh       bool
		loggedFallback bool
		freshBuffer    = make([]browserWindowInfo, 0, 16)
	)
	for {
		candidates := snapshotBrowserWindows(imageCache)
		freshBuffer = freshBuffer[:0]
		for _, w := range candidates {
			if _, existed := before[w.HWND]; !existed {
				freshBuffer = append(freshBuffer, w)
			}
		}

		var choice browserWindowChoice
		chosen := false
		if c, ok := selectBrowserWindow(freshBuffer, preferredExe); ok {
			// Focus the new window as soon as it exists. Even if its title is
			// still "新标签页" for a moment, it is the window that will show the
			// freshly requested 主面板 URL.
			choice, chosen, sawFresh = c, true, true
		} else {
			if c, ok := selectBrowserWindow(candidates, preferredExe); ok {
				fallback, haveFallback = c, true
			}
			if haveFallback && !sawFresh && !time.Now().Before(fallbackDeadline) {
				if logf != nil && !loggedFallback {
					logf("尚未出现新的浏览器窗口，回退聚焦已有的浏览器窗口。")
					loggedFallback = true
				}
				choice, chosen = fallback, true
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

// forceWindowToForeground is the single-instance activation helper. It shares
// the same restore+foreground logic as the browser focus path.
func forceWindowToForeground(hwnd uintptr) {
	_ = bringWindowToFrontReal(hwnd)
}
