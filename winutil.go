package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	shell32DLL    = windows.NewLazySystemDLL("shell32.dll")
	shellExecuteW = shell32DLL.NewProc("ShellExecuteW")
	kernel32DLL   = windows.NewLazySystemDLL("kernel32.dll")
	beepProc      = kernel32DLL.NewProc("Beep")
	user32DLL     = windows.NewLazySystemDLL("user32.dll")
	enumWindows   = user32DLL.NewProc("EnumWindows")
	getWindowPID  = user32DLL.NewProc("GetWindowThreadProcessId")
)

const (
	// createNoWindow is CREATE_NO_WINDOW: helpers such as tasklist must never
	// flash a console window on the user's screen.
	createNoWindow = 0x08000000

	// tasklistTimeout bounds a single fallback probe. On the target machine
	// tasklist takes roughly 0.5 s; the timeout keeps a hung probe from
	// stalling the 3 s monitor loop for long.
	tasklistTimeout = 3 * time.Second

	// tasklistCacheTTL deduplicates the probes made by one logical operation
	// (stopScanner -> terminateProcesses -> polling loop) so stopping or
	// starting the scanner does not spawn tasklist ten times in a row. It is
	// shorter than the 3 s monitor interval, so live status stays fresh, and
	// termination paths call invalidateProcessCache explicitly.
	tasklistCacheTTL = 1500 * time.Millisecond
)

var errEmptyImageName = errors.New("empty image name")

// shellExecute wraps ShellExecuteW. A return value > 32 means success; the
// values 0..32 are legacy error codes (e.g. 5 = access denied / UAC cancelled).
func shellExecute(verb, file, params, directory string, show int) int {
	verbPtr, err := windows.UTF16PtrFromString(verb)
	if err != nil {
		return 0
	}
	filePtr, err := windows.UTF16PtrFromString(file)
	if err != nil {
		return 0
	}
	var paramsPtr, dirPtr *uint16
	if params != "" {
		paramsPtr, _ = windows.UTF16PtrFromString(params)
	}
	if directory != "" {
		dirPtr, _ = windows.UTF16PtrFromString(directory)
	}
	r1, _, _ := shellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verbPtr)),
		uintptr(unsafe.Pointer(filePtr)),
		uintptr(unsafe.Pointer(paramsPtr)),
		uintptr(unsafe.Pointer(dirPtr)),
		uintptr(show),
	)
	return int(r1)
}

// openURL hands url to Windows' default handler through ShellExecuteW and, if
// that fails, through url.dll's protocol handler. It is kept as the generic
// last-resort opener; the dashboard flow uses resolveDefaultBrowser and
// openURLWithShell so it can create a new browser window explicitly.
func openURL(url string) bool {
	_, err := openURLWithShell(url)
	return err == nil
}

// openURLWithShell tries ShellExecuteW("open", url) first and url.dll's
// FileProtocolHandler as an independent second path. It returns the method
// that accepted the URL, or an error naming both failures.
func openURLWithShell(url string) (string, error) {
	res := shellExecute("open", url, "", "", 1)
	if res > 32 {
		return "ShellExecute", nil
	}
	shellErr := fmt.Errorf("ShellExecuteW 返回 %d", res)
	cmd := exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", url)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("%v；rundll32 回退失败: %w", shellErr, err)
	}
	go func() { _ = cmd.Wait() }()
	return "rundll32", nil
}

// ---------------------------------------------------------------------------
// Default http browser resolution and dashboard launch
// ---------------------------------------------------------------------------

// browserFamily tells how a browser must be invoked to open a URL in a new
// visible window.
type browserFamily int

const (
	browserFamilyUnknown browserFamily = iota
	browserFamilyChromium
	browserFamilyFirefox
)

func (f browserFamily) String() string {
	switch f {
	case browserFamilyChromium:
		return "chromium"
	case browserFamilyFirefox:
		return "firefox"
	default:
		return "unknown"
	}
}

// defaultBrowser is the default http handler resolved from the registry.
type defaultBrowser struct {
	ProgID  string // UrlAssociations\http\UserChoice -> ProgId (e.g. ChromeHTML)
	Command string // raw shell\open\command template from the registry
	ExePath string // executable parsed out of Command
	Family  browserFamily
}

// displayName returns a short human-readable name for the launcher log.
func (b defaultBrowser) displayName() string {
	switch strings.ToLower(normalizeImageName(b.ExePath)) {
	case "chrome.exe":
		return "Google Chrome"
	case "msedge.exe":
		return "Microsoft Edge"
	case "brave.exe":
		return "Brave"
	case "vivaldi.exe":
		return "Vivaldi"
	case "opera.exe", "launcher.exe":
		return "Opera"
	case "firefox.exe":
		return "Mozilla Firefox"
	case "waterfox.exe":
		return "Waterfox"
	case "librewolf.exe":
		return "LibreWolf"
	case "chromium.exe":
		return "Chromium"
	}
	if base := normalizeImageName(b.ExePath); base != "" {
		return base
	}
	if b.ProgID != "" {
		return b.ProgID
	}
	return "默认浏览器"
}

// newWindowArgs returns the arguments that ask this browser to open url in a
// new window. ok is false for browsers whose command-line interface is not
// known; callers then fall back to ShellExecute.
func (b defaultBrowser) newWindowArgs(url string) ([]string, bool) {
	switch b.Family {
	case browserFamilyChromium:
		return []string{"--new-window", url}, true
	case browserFamilyFirefox:
		return []string{"-new-window", url}, true
	default:
		return nil, false
	}
}

// browserFamilyForExe classifies a browser executable by image name. It covers
// the Chromium-family browsers the launcher is expected to meet (Chrome, Edge,
// Brave, Vivaldi, Opera and the common Chinese Chromium shells) plus Firefox
// and its well-known derivatives. Unknown executables are never passed
// --new-window; they go through ShellExecute instead.
func browserFamilyForExe(exePath string) browserFamily {
	base := strings.ToLower(normalizeImageName(exePath))
	switch base {
	case "chrome.exe", "msedge.exe", "brave.exe", "vivaldi.exe", "opera.exe", "chromium.exe",
		"thorium.exe", "yandex.exe", "arc.exe", "360chrome.exe", "360se.exe", "qqbrowser.exe",
		"sogouexplorer.exe", "ucbrowser.exe", "maxthon.exe", "theworld.exe", "2345explorer.exe",
		"quark.exe":
		return browserFamilyChromium
	case "firefox.exe", "waterfox.exe", "librewolf.exe", "floorp.exe", "palemoon.exe", "basilisk.exe":
		return browserFamilyFirefox
	case "launcher.exe":
		// Newer Opera installs register ...\Opera\...\launcher.exe.
		if strings.Contains(strings.ToLower(exePath), "opera") {
			return browserFamilyChromium
		}
	case "browser.exe":
		// Yandex Browser uses the generic image name inside its own folder.
		if strings.Contains(strings.ToLower(exePath), "yandex") {
			return browserFamilyChromium
		}
	}
	return browserFamilyUnknown
}

// splitWindowsCommandLine tokenises a Windows command line template.
// CommandLineToArgvW-compatible backslash/quote rules are implemented for the
// cases that occur in browser registration commands: quoted executable paths
// with spaces, unquoted paths without spaces, and quoted URL placeholders
// (%1 / "%1"). An unquoted path containing spaces splits at the spaces, just
// as it would for Windows itself.
func splitWindowsCommandLine(s string) []string {
	var (
		args     []string
		cur      strings.Builder
		inQuotes bool
		hasToken bool
	)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\':
			j := i
			for j < len(s) && s[j] == '\\' {
				j++
			}
			n := j - i
			if j < len(s) && s[j] == '"' {
				cur.WriteString(strings.Repeat(`\`, n/2))
				if n%2 == 0 {
					inQuotes = !inQuotes
				} else {
					cur.WriteByte('"')
				}
				i = j // the loop increment moves past the quote
			} else {
				cur.WriteString(strings.Repeat(`\`, n))
				i = j - 1
			}
			hasToken = true
		case c == '"':
			inQuotes = !inQuotes
			hasToken = true
		case (c == ' ' || c == '\t' || c == '\r' || c == '\n') && !inQuotes:
			if hasToken {
				args = append(args, cur.String())
				cur.Reset()
				hasToken = false
			}
		default:
			cur.WriteByte(c)
			hasToken = true
		}
	}
	if hasToken {
		args = append(args, cur.String())
	}
	return args
}

// parseBrowserCommand extracts the executable and its template arguments from
// a shell\open\command value such as
//
//	"C:\Program Files\Google\Chrome\Application\chrome.exe" --single-argument %1
//
// The template arguments are returned for diagnostics; the dashboard launch
// builds its own --new-window / -new-window arguments instead of reusing them.
func parseBrowserCommand(command string) (exe string, args []string, ok bool) {
	fields := splitWindowsCommandLine(strings.TrimSpace(command))
	if len(fields) == 0 {
		return "", nil, false
	}
	exe = strings.Trim(strings.TrimSpace(fields[0]), `"`)
	if exe == "" {
		return "", nil, false
	}
	return exe, fields[1:], true
}

// registryStringReader reads one registry string value. It is a function type
// so resolveDefaultBrowser can be unit-tested against a fake table without
// reading the host's registry.
type registryStringReader func(root registry.Key, path, name string) (string, error)

// readRegistryString reads a REG_SZ / REG_EXPAND_SZ value from the real
// registry and expands environment variables for REG_EXPAND_SZ values.
func readRegistryString(root registry.Key, path, name string) (string, error) {
	key, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
	if err != nil {
		return "", err
	}
	defer key.Close()
	value, valueType, err := key.GetStringValue(name)
	if err != nil {
		return "", err
	}
	value = strings.TrimSpace(value)
	if valueType == registry.EXPAND_SZ && value != "" {
		value = expandWindowsEnvVars(value)
	}
	return value, nil
}

// expandWindowsEnvVars expands %VAR% references using the Win32 API.
func expandWindowsEnvVars(value string) string {
	src, err := windows.UTF16PtrFromString(value)
	if err != nil {
		return value
	}
	n, _ := windows.ExpandEnvironmentStrings(src, nil, 0)
	if n == 0 {
		return value
	}
	buf := make([]uint16, n)
	n2, err := windows.ExpandEnvironmentStrings(src, &buf[0], n)
	if err != nil || n2 == 0 || int(n2) > len(buf) {
		return value
	}
	return windows.UTF16ToString(buf)
}

const (
	httpUserChoicePath  = `Software\Microsoft\Windows\Shell\Associations\UrlAssociations\http\UserChoice`
	httpsUserChoicePath = `Software\Microsoft\Windows\Shell\Associations\UrlAssociations\https\UserChoice`
	httpCommandPath     = `Software\Classes\http\shell\open\command`
)

// progIDCommandRoots is the lookup order for a ProgId's open command: the
// per-user registration first (a per-user Chrome/Edge install registers there),
// then the machine registration, then the merged HKCR view.
var progIDCommandRoots = []struct {
	root registry.Key
	path string
}{
	{registry.CURRENT_USER, `Software\Classes\$PROGID$\shell\open\command`},
	{registry.LOCAL_MACHINE, `Software\Classes\$PROGID$\shell\open\command`},
	{registry.CLASSES_ROOT, `$PROGID$\shell\open\command`},
}

func lookupDefaultHTTPProgID(lookup registryStringReader) (string, error) {
	var lastErr error
	for _, root := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		for _, path := range []string{httpUserChoicePath, httpsUserChoicePath} {
			progID, err := lookup(root, path, "ProgId")
			if err == nil && strings.TrimSpace(progID) != "" {
				return strings.TrimSpace(progID), nil
			}
			if err != nil {
				lastErr = err
			}
		}
	}
	if lastErr == nil {
		lastErr = errors.New("未找到 http 的 UrlAssociations UserChoice/ProgId")
	}
	return "", lastErr
}

func lookupProgIDCommand(lookup registryStringReader, progID string) (string, error) {
	progID = strings.TrimSpace(progID)
	if progID == "" || strings.ContainsAny(progID, `\/`) || strings.Contains(progID, "..") {
		return "", fmt.Errorf("无效的 ProgId: %q", progID)
	}
	var lastErr error
	for _, candidate := range progIDCommandRoots {
		command, err := lookup(candidate.root, strings.Replace(candidate.path, "$PROGID$", progID, 1), "")
		if err == nil && strings.TrimSpace(command) != "" {
			return strings.TrimSpace(command), nil
		}
		if err != nil {
			lastErr = err
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("未找到 %s 的 shell\\open\\command", progID)
	}
	return "", lastErr
}

// resolveDefaultBrowser resolves Windows' default http browser:
//
//	UrlAssociations\http\UserChoice -> ProgId -> <ProgId>\shell\open\command
//
// HKCU is preferred over HKLM (per-user browser installs). When UserChoice or
// the ProgId command is missing it falls back to the protocol's own
// http\shell\open\command handler. The lookup function is injectable for
// tests; pass nil to use the real registry.
func resolveDefaultBrowser(lookup registryStringReader) (defaultBrowser, error) {
	if lookup == nil {
		lookup = readRegistryString
	}
	progID, progErr := lookupDefaultHTTPProgID(lookup)
	var (
		command string
		cmdErr  error
	)
	if progID != "" {
		command, cmdErr = lookupProgIDCommand(lookup, progID)
	}
	if command == "" {
		for _, candidate := range []struct {
			root registry.Key
			path string
		}{
			{registry.CURRENT_USER, httpCommandPath},
			{registry.LOCAL_MACHINE, httpCommandPath},
			{registry.CLASSES_ROOT, `http\shell\open\command`},
		} {
			value, err := lookup(candidate.root, candidate.path, "")
			if err == nil && strings.TrimSpace(value) != "" {
				command = strings.TrimSpace(value)
				break
			}
		}
	}
	if command == "" {
		if progErr != nil {
			return defaultBrowser{}, fmt.Errorf("未找到默认 http 浏览器: %w", progErr)
		}
		if cmdErr != nil {
			return defaultBrowser{}, fmt.Errorf("未找到默认浏览器 %s 的打开命令: %w", progID, cmdErr)
		}
		return defaultBrowser{}, errors.New("未找到默认 http 浏览器的打开命令")
	}
	exe, _, ok := parseBrowserCommand(command)
	if !ok {
		return defaultBrowser{}, fmt.Errorf("无法解析默认浏览器命令: %q", command)
	}
	return defaultBrowser{
		ProgID:  progID,
		Command: command,
		ExePath: exe,
		Family:  browserFamilyForExe(exe),
	}, nil
}

// startBrowserProcess starts a browser executable detached from the launcher
// and reaps it asynchronously. It is a variable so tests can capture the exact
// command without starting a real browser.
var startBrowserProcess = startDetachedProcess

// startDetachedProcess launches exe with args and returns as soon as the
// process exists; the browser may keep running for hours, so Wait happens in
// the background. The working directory is the browser's own folder, matching
// what Explorer does when it starts the default browser.
func startDetachedProcess(exe string, args []string) error {
	exe = strings.TrimSpace(exe)
	if exe == "" {
		return errors.New("浏览器路径为空")
	}
	cmd := exec.Command(exe, args...)
	if dir := filepath.Dir(exe); dir != "" && dir != "." {
		cmd.Dir = dir
	}
	// startDetachedProcess is only called for known GUI browsers (Chromium /
	// Firefox families). Do not pass HideWindow / CREATE_NO_WINDOW here: a
	// cold-started browser may honour SW_HIDE from STARTUPINFO and open its
	// first window invisibly. Let the browser choose its normal show state;
	// unknown handlers go through ShellExecute instead of this path.
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func playBeep(freq, durationMS uintptr) {
	_, _, _ = beepProc.Call(freq, durationMS)
}

func checkPort(port int) bool {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 500*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// normalizeImageName trims surrounding whitespace/quotes and any directory
// component so " C:\\x\\my_rust_project.exe " and "my_rust_project.exe"
// compare equal. Windows image names are case-insensitive; callers use
// strings.EqualFold for the comparison itself.
func normalizeImageName(name string) string {
	name = strings.TrimSpace(name)
	name = strings.Trim(name, `"'`)
	name = strings.TrimSpace(name)
	if i := strings.LastIndexAny(name, `\/`); i >= 0 {
		name = name[i+1:]
	}
	return name
}

// toolhelpProcessIDs enumerates processes with a Toolhelp snapshot. It is a
// fast syscall and the primary probe, but its view depends on the caller's
// integrity level: from a Low/Medium process it may only enumerate same- or
// lower-integrity processes (measured on the target machine: a Low process
// saw 67 entries, a Medium one 491, and an elevated scanner was missing from
// the Low view). Callers therefore must not treat an empty result as proof
// that the process is absent.
func toolhelpProcessIDs(exeName string) []uint32 {
	want := normalizeImageName(exeName)
	if want == "" {
		return nil
	}
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil || snapshot == windows.InvalidHandle {
		return nil
	}
	defer windows.CloseHandle(snapshot)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	ids := make([]uint32, 0)
	if err := windows.Process32First(snapshot, &entry); err != nil {
		return nil
	}
	for {
		name := windows.UTF16ToString(entry.ExeFile[:])
		if strings.EqualFold(name, want) {
			ids = append(ids, entry.ProcessID)
		}
		if err := windows.Process32Next(snapshot, &entry); err != nil {
			break
		}
	}
	return ids
}

// windowPIDCollector accumulates distinct process IDs while EnumWindows is
// walking the top-level windows. Access is serialised by windowProbeMu because
// the EnumWindows callback does not carry a per-call context.
type windowPIDCollector struct {
	seen map[uint32]struct{}
	pids []uint32
}

var (
	windowPIDCallbackOnce sync.Once
	windowPIDCallback     uintptr
	windowProbeMu         sync.Mutex
	windowProbeCollector  windowPIDCollector
)

// collectWindowPID is the EnumWindows callback. Every top-level window belongs
// to some process; GetWindowThreadProcessId works across integrity levels, so
// this gives a low-integrity launcher a way to learn the PID of an elevated
// scanner that Toolhelp/tasklist omit. Hidden windows are included, which is
// required because the scanner runs with its console hidden.
func collectWindowPID(hwnd, _ uintptr) uintptr {
	var pid uint32
	if r1, _, _ := getWindowPID.Call(hwnd, uintptr(unsafe.Pointer(&pid))); r1 != 0 && pid != 0 {
		if _, ok := windowProbeCollector.seen[pid]; !ok {
			windowProbeCollector.seen[pid] = struct{}{}
			windowProbeCollector.pids = append(windowProbeCollector.pids, pid)
		}
	}
	return 1 // continue enumerating
}

// enumerateWindowProcessIDs returns one PID for every process that owns a
// top-level window on the current desktop. EnumWindows includes invisible
// windows. The caller must still verify each PID's image name because many
// unrelated windows (explorer, IME, background helpers) are present.
func enumerateWindowProcessIDs() ([]uint32, error) {
	windowPIDCallbackOnce.Do(func() {
		windowPIDCallback = windows.NewCallback(collectWindowPID)
	})
	windowProbeMu.Lock()
	defer windowProbeMu.Unlock()
	windowProbeCollector = windowPIDCollector{seen: make(map[uint32]struct{})}
	r1, _, lastErr := enumWindows.Call(windowPIDCallback, 0)
	if r1 == 0 {
		if lastErr != nil {
			return nil, fmt.Errorf("EnumWindows 失败: %w", lastErr)
		}
		return nil, errors.New("EnumWindows 失败")
	}
	return append([]uint32(nil), windowProbeCollector.pids...), nil
}

// queryProcessImagePath returns the full executable path of pid. Unlike
// opening the process for termination, PROCESS_QUERY_LIMITED_INFORMATION is
// granted across integrity levels on the target systems, so this works from a
// Low-integrity launcher for an elevated scanner.
func queryProcessImagePath(pid uint32) (string, error) {
	if pid == 0 {
		return "", errors.New("invalid pid 0")
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf[:size]), nil
}

// The two functions below are variables so tests can simulate a low-integrity
// view of the window/process table without creating real elevated processes.
var (
	enumerateWindowPIDs    = enumerateWindowProcessIDs
	lookupProcessImagePath = queryProcessImagePath
)

// windowProcessIDsByName matches the image path of every process owning a
// top-level window against exeName. This is the fallback that works when the
// launcher itself runs at Low integrity: both Toolhelp and tasklist only see
// processes at or below the caller's integrity level, but window enumeration
// plus PROCESS_QUERY_LIMITED_INFORMATION still see the High-integrity scanner
// (it owns a hidden "global_hotkey_app" window and a hidden console window).
func windowProcessIDsByName(exeName string) ([]uint32, error) {
	want := normalizeImageName(exeName)
	if want == "" {
		return nil, errEmptyImageName
	}
	pids, err := enumerateWindowPIDs()
	if err != nil {
		return nil, err
	}
	ids := make([]uint32, 0, 1)
	for _, pid := range pids {
		imagePath, pathErr := lookupProcessImagePath(pid)
		if pathErr != nil {
			// Protected/system processes reject even a limited query; that is
			// not an error for our target and must not fail the whole probe.
			continue
		}
		if strings.EqualFold(normalizeImageName(imagePath), want) {
			ids = append(ids, pid)
		}
	}
	return ids, nil
}

// parseTasklistCSV extracts the PIDs of exeName from the output of
//
//	tasklist /FI "IMAGENAME eq <exeName>" /FO CSV /NH
//
// The parser is deliberately tolerant: tasklist prints a localised,
// non-CSV "信息: 没有运行的任务匹配指定标准。" (or "INFO: No tasks are
// running...") line when nothing matches, and the OEM code page means the
// bytes of that line are not valid UTF-8. Only well-formed CSV rows whose
// first field equals exeName and whose second field is a positive decimal
// PID are accepted, so INFO/ERROR lines, headers, blank lines and rows for
// other image names can never be mistaken for a running process. Matching is
// case-insensitive with surrounding whitespace/quotes ignored.
func parseTasklistCSV(output, exeName string) []uint32 {
	want := normalizeImageName(exeName)
	if want == "" {
		return nil
	}
	reader := csv.NewReader(strings.NewReader(output))
	reader.FieldsPerRecord = -1 // rows may legitimately have 5 fields; INFO lines 1
	reader.TrimLeadingSpace = true
	reader.LazyQuotes = true // never abort on a stray quote in a localised message
	reader.ReuseRecord = true

	ids := make([]uint32, 0, 2)
	var seen map[uint32]struct{}
	for {
		record, err := reader.Read()
		if err != nil {
			break
		}
		if len(record) < 2 {
			continue
		}
		if !strings.EqualFold(normalizeImageName(record[0]), want) {
			continue
		}
		pid, convErr := strconv.ParseUint(strings.TrimSpace(record[1]), 10, 32)
		if convErr != nil || pid == 0 {
			continue
		}
		id := uint32(pid)
		if seen == nil {
			seen = make(map[uint32]struct{}, 2)
		}
		if _, duplicate := seen[id]; duplicate {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids
}

// runTasklist runs the read-only `tasklist` query. It is a package variable so
// unit tests can substitute canned output without touching the host's process
// table.
var runTasklist = executeTasklist

// tasklistExePath prefers the system copy of tasklist.exe over anything that
// happens to be first on PATH.
func tasklistExePath() string {
	if root := os.Getenv("SystemRoot"); root != "" {
		p := filepath.Join(root, "System32", "tasklist.exe")
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	return "tasklist.exe"
}

// executeTasklist runs tasklist fully hidden and with a hard timeout. Stdout
// is kept as opaque bytes: on a Chinese Windows the INFO line is GBK-encoded,
// which is harmless because only ASCII CSV rows are interpreted.
func executeTasklist(exeName string) (string, error) {
	name := normalizeImageName(exeName)
	if name == "" {
		return "", errEmptyImageName
	}
	ctx, cancel := context.WithTimeout(context.Background(), tasklistTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, tasklistExePath(), "/FI", "IMAGENAME eq "+name, "/FO", "CSV", "/NH")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	cmd.WaitDelay = 500 * time.Millisecond
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = io.Discard

	if err := cmd.Run(); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return stdout.String(), fmt.Errorf("tasklist 查询 %s 超时（%s）: %w", name, tasklistTimeout, err)
		}
		return stdout.String(), fmt.Errorf("tasklist 查询 %s 失败: %w", name, err)
	}
	return stdout.String(), nil
}

type tasklistCacheEntry struct {
	ids []uint32
	at  time.Time
}

var (
	tasklistCacheMu sync.Mutex
	tasklistCache   = make(map[string]tasklistCacheEntry)
)

func tasklistCacheKey(exeName string) string {
	return strings.ToLower(normalizeImageName(exeName))
}

func cachedTasklistIDs(exeName string) ([]uint32, bool) {
	key := tasklistCacheKey(exeName)
	if key == "" {
		return nil, false
	}
	tasklistCacheMu.Lock()
	defer tasklistCacheMu.Unlock()
	entry, ok := tasklistCache[key]
	if !ok || time.Since(entry.at) > tasklistCacheTTL {
		return nil, false
	}
	return append([]uint32(nil), entry.ids...), true
}

func rememberTasklistIDs(exeName string, ids []uint32) {
	key := tasklistCacheKey(exeName)
	if key == "" {
		return
	}
	tasklistCacheMu.Lock()
	tasklistCache[key] = tasklistCacheEntry{ids: append([]uint32(nil), ids...), at: time.Now()}
	tasklistCacheMu.Unlock()
}

// invalidateProcessCache drops cached tasklist results. Termination paths
// call it before polling so they observe the real process table instead of a
// pre-kill snapshot.
func invalidateProcessCache() {
	tasklistCacheMu.Lock()
	tasklistCache = make(map[string]tasklistCacheEntry)
	tasklistCacheMu.Unlock()
}

// queryProcessIDs returns the PIDs of the named image. Toolhelp is tried
// first: it is one fast syscall and covers same-integrity processes. When it
// reports no match, the window-based probe is consulted because a
// Low-integrity launcher can see the hidden windows of the elevated (runas)
// scanner even though Toolhelp and tasklist omit that process. tasklist
// remains a final fallback for Medium/High callers and window-less scanners.
//
// A non-nil error means the fallback probe itself failed, so an empty ids
// slice is then NOT proof that the process is absent. Callers that must not
// risk launching a duplicate (startScanner, the keep-alive monitor) check the
// error instead of treating it as "stopped".
func queryProcessIDs(exeName string) ([]uint32, error) {
	if ids := toolhelpProcessIDs(exeName); len(ids) > 0 {
		return ids, nil
	}
	want := normalizeImageName(exeName)
	if want == "" {
		return nil, errEmptyImageName
	}
	// A Low-integrity launcher cannot enumerate a High-integrity scanner with
	// Toolhelp or tasklist, but it can enumerate the scanner's hidden windows
	// and query the owning PID's image path. Try that before the tasklist
	// fallback so detection works even when the launcher runs at Low.
	windowIDs, windowErr := windowProcessIDsByName(want)
	if len(windowIDs) > 0 {
		return windowIDs, nil
	}
	if ids, ok := cachedTasklistIDs(want); ok {
		if len(ids) == 0 && windowErr != nil {
			return nil, windowErr
		}
		return ids, nil
	}
	output, err := runTasklist(want)
	if err != nil {
		return nil, err
	}
	ids := parseTasklistCSV(output, want)
	if len(ids) == 0 && windowErr != nil {
		// Both views failed (or tasklist simply cannot see the elevated
		// process). Do not let an empty tasklist result override a failed
		// window probe: callers treat an error as "unknown", not "stopped".
		return nil, windowErr
	}
	rememberTasklistIDs(want, ids)
	return ids, nil
}

// processIDsByName is the single source of truth for the launcher's status,
// start, stop and keep-alive paths.
func processIDsByName(exeName string) []uint32 {
	ids, _ := queryProcessIDs(exeName)
	return ids
}

func isProcessRunning(exeName string) bool {
	return len(processIDsByName(exeName)) > 0
}

// terminateProcesses tries to terminate every matching process directly.
// Returns how many processes still appear to be alive afterwards. If any
// remain, the caller may request an elevated taskkill through UAC because the
// scanner runs with administrator rights.
func terminateProcesses(exeName string) (remaining int, denied bool) {
	invalidateProcessCache()
	ids := processIDsByName(exeName)
	if len(ids) == 0 {
		return 0, false
	}
	for _, pid := range ids {
		h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pid)
		if err != nil {
			denied = true
			continue
		}
		if err := windows.TerminateProcess(h, 1); err != nil {
			denied = true
		}
		_ = windows.CloseHandle(h)
	}
	// Drop the pre-kill snapshot so the polls below observe the real table.
	invalidateProcessCache()
	// Give Windows a moment to reap the processes.
	for i := 0; i < 10; i++ {
		remaining = len(processIDsByName(exeName))
		if remaining == 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	return remaining, denied
}

func terminateWithTaskkill(exeName string) bool {
	// ShellExecute returns only the UAC/launch result, so poll for exit.
	res := shellExecute("runas", "taskkill.exe", "/F /IM "+normalizeImageName(exeName), "", 0)
	if res <= 32 {
		return false
	}
	invalidateProcessCache()
	for i := 0; i < 30; i++ {
		if !isProcessRunning(exeName) {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return !isProcessRunning(exeName)
}
