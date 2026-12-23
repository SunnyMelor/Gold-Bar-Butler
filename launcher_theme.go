package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"github.com/lxn/walk"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

// launcherThemeID identifies one of the launcher's two colour themes. The zero
// value is the light theme on purpose: any unreadable/missing preference falls
// back to the look the launcher has always had.
type launcherThemeID int

const (
	launcherThemeLight launcherThemeID = iota
	launcherThemeDark
)

// launcherPalette is the complete colour set used to paint the launcher. The
// launcher used to read package-level colour variables directly; moving them
// into a palette means a theme switch repaints every surface (canvas, cards,
// text, buttons, status tones, log) from one consistent snapshot instead of
// leaving a few controls on the old colours.
type launcherPalette struct {
	// Surfaces and structure.
	Canvas       walk.Color // window background
	Card         walk.Color // cards, log surface, neutral button fill
	Border       walk.Color // card outlines / dividers
	BorderStrong walk.Color // emphasised outlines and hover edges
	Shadow       walk.Color // one-pixel card underlay

	// Text.
	Ink    walk.Color // headings and primary text
	Muted  walk.Color // body / secondary text
	Subtle walk.Color // muted status dot

	// Primary action ("一键启动") and the second main action ("打开面板").
	Primary         walk.Color
	PrimaryHover    walk.Color
	PrimaryDown     walk.Color
	PrimarySoft     walk.Color
	OnPrimary       walk.Color // text on Primary
	DarkAction      walk.Color // fill of the "打开面板" action
	DarkActionHover walk.Color
	DarkActionDown  walk.Color
	OnDarkAction    walk.Color // text on DarkAction
	Hover           walk.Color // outline button hover
	Down            walk.Color // outline button pressed
	OnDisabledFill  walk.Color // text on a disabled filled button

	// Brand/status accents.
	Gold        walk.Color // badge dot
	GoldSoft    walk.Color // badge / fallback logo background
	GoldBorder  walk.Color // badge outline
	GoldInk     walk.Color // badge text
	Success     walk.Color
	SuccessSoft walk.Color
	Warning     walk.Color
	WarningSoft walk.Color
	Error       walk.Color
	ErrorSoft   walk.Color
	ErrorHover  walk.Color
	ErrorBorder walk.Color
	ErrorInk    walk.Color

	MutedSoft    walk.Color
	LogServer    walk.Color
	LogNormal    walk.Color
	SwitchOff    walk.Color
	DisabledFill walk.Color
	DisabledInk  walk.Color
}

// launcherLightPalette is exactly the palette the launcher shipped with: the
// Light Happy Hues tokens (#fffffe, #2b2c34, #6246ea, #d1d1e9, #e45858, plus
// the #2cb67d green) with restrained cards and muted secondary text.
var launcherLightPalette = launcherPalette{
	Canvas:          walk.RGB(0xf5, 0xf4, 0xfa), // #d1d1e9 at low tint
	Card:            walk.RGB(0xff, 0xff, 0xfe), // #fffffe
	Border:          walk.RGB(0xe4, 0xe3, 0xef),
	BorderStrong:    walk.RGB(0xc4, 0xc1, 0xdc),
	Shadow:          walk.RGB(0xed, 0xec, 0xf4),
	Ink:             walk.RGB(0x2b, 0x2c, 0x34), // #2b2c34
	Muted:           walk.RGB(0x6f, 0x71, 0x7b),
	Subtle:          walk.RGB(0x94, 0x95, 0xa2),
	Primary:         walk.RGB(0x62, 0x46, 0xea), // #6246ea
	PrimaryHover:    walk.RGB(0x56, 0x3a, 0xd8),
	PrimaryDown:     walk.RGB(0x47, 0x2f, 0xbb),
	PrimarySoft:     walk.RGB(0xed, 0xea, 0xfd),
	OnPrimary:       walk.RGB(0xff, 0xff, 0xfe),
	DarkAction:      walk.RGB(0x2b, 0x2c, 0x34), // #2b2c34 ink-filled "打开面板"
	DarkActionHover: walk.RGB(0x3c, 0x3d, 0x48),
	DarkActionDown:  walk.RGB(0x1d, 0x1e, 0x25),
	OnDarkAction:    walk.RGB(0xff, 0xff, 0xfe),
	Hover:           walk.RGB(0xf7, 0xf6, 0xfc),
	Down:            walk.RGB(0xee, 0xeb, 0xfb),
	OnDisabledFill:  walk.RGB(0xff, 0xff, 0xfe),
	Gold:            walk.RGB(0x2c, 0xb6, 0x7d), // #2cb67d
	GoldSoft:        walk.RGB(0xef, 0xed, 0xfa),
	GoldBorder:      walk.RGB(0xd1, 0xd1, 0xe9), // #d1d1e9
	GoldInk:         walk.RGB(0x4e, 0x50, 0x60),
	Success:         walk.RGB(0x2c, 0xb6, 0x7d), // #2cb67d
	SuccessSoft:     walk.RGB(0xe7, 0xf7, 0xf0),
	Warning:         walk.RGB(0xa6, 0x6a, 0x0e),
	WarningSoft:     walk.RGB(0xfb, 0xf2, 0xdf),
	Error:           walk.RGB(0xe4, 0x58, 0x58), // #e45858
	ErrorSoft:       walk.RGB(0xfd, 0xee, 0xee),
	ErrorHover:      walk.RGB(0xff, 0xf6, 0xf6),
	ErrorBorder:     walk.RGB(0xf5, 0xce, 0xce),
	ErrorInk:        walk.RGB(0xb8, 0x36, 0x36),
	MutedSoft:       walk.RGB(0xef, 0xee, 0xf6),
	LogServer:       walk.RGB(0x72, 0x6d, 0x8c),
	LogNormal:       walk.RGB(0x3c, 0x3d, 0x4a),
	SwitchOff:       walk.RGB(0xd1, 0xd1, 0xe9), // #d1d1e9
	DisabledFill:    walk.RGB(0xdf, 0xdc, 0xf2),
	DisabledInk:     walk.RGB(0xa9, 0xa7, 0xba),
}

// launcherDarkPalette is the user's Happy Hues "Dark" card:
//
//	Background #16161a   Headline #fffffe   Paragraph #94a1b2
//	Button     #7f5af0   Button text #fffffe
//	Stroke     #010101   Main #fffffe       Highlight #7f5af0
//	Secondary  #72757e   Tertiary #2cb67d
//
// A handful of extra dark surfaces (Card/Hover/Down, soft status tints and
// error/warning tones) are derived in the same hues so the whole launcher can
// be themed without hard-coded light colours leaking through. The text pairs
// are checked for contrast in launcher_theme_test.go.
var launcherDarkPalette = launcherPalette{
	Canvas:          walk.RGB(0x16, 0x16, 0x1a), // #16161a Background
	Card:            walk.RGB(0x21, 0x21, 0x29), // raised surface from the same hue
	Border:          walk.RGB(0x01, 0x01, 0x01), // #010101 Stroke
	BorderStrong:    walk.RGB(0x72, 0x75, 0x7e), // #72757e Secondary
	Shadow:          walk.RGB(0x10, 0x10, 0x14),
	Ink:             walk.RGB(0xff, 0xff, 0xfe), // #fffffe Headline
	Muted:           walk.RGB(0x94, 0xa1, 0xb2), // #94a1b2 Paragraph
	Subtle:          walk.RGB(0x72, 0x75, 0x7e), // #72757e Secondary
	Primary:         walk.RGB(0x7f, 0x5a, 0xf0), // #7f5af0 Button / Highlight
	PrimaryHover:    walk.RGB(0x91, 0x72, 0xf5), // lilac lift, same hue
	PrimaryDown:     walk.RGB(0x69, 0x47, 0xdb),
	PrimarySoft:     walk.RGB(0x28, 0x23, 0x42),
	OnPrimary:       walk.RGB(0xff, 0xff, 0xfe), // #fffffe Button text
	DarkAction:      walk.RGB(0x7f, 0x5a, 0xf0), // #7f5af0 Button
	DarkActionHover: walk.RGB(0x91, 0x72, 0xf5),
	DarkActionDown:  walk.RGB(0x69, 0x47, 0xdb),
	OnDarkAction:    walk.RGB(0xff, 0xff, 0xfe), // #fffffe Button text
	Hover:           walk.RGB(0x26, 0x26, 0x30),
	Down:            walk.RGB(0x2e, 0x2a, 0x46),
	OnDisabledFill:  walk.RGB(0x8b, 0x8f, 0xa0),
	Gold:            walk.RGB(0x2c, 0xb6, 0x7d), // #2cb67d Tertiary
	GoldSoft:        walk.RGB(0x16, 0x30, 0x27),
	GoldBorder:      walk.RGB(0x27, 0x59, 0x46),
	GoldInk:         walk.RGB(0x8f, 0xe6, 0xbd),
	Success:         walk.RGB(0x2c, 0xb6, 0x7d), // #2cb67d
	SuccessSoft:     walk.RGB(0x16, 0x30, 0x27),
	Warning:         walk.RGB(0xf2, 0xb8, 0x4b),
	WarningSoft:     walk.RGB(0x3a, 0x2f, 0x1a),
	Error:           walk.RGB(0xff, 0x6b, 0x6b),
	ErrorSoft:       walk.RGB(0x3a, 0x1f, 0x24),
	ErrorHover:      walk.RGB(0x47, 0x26, 0x2c),
	ErrorBorder:     walk.RGB(0x77, 0x35, 0x3c),
	ErrorInk:        walk.RGB(0xff, 0x9c, 0x9c),
	MutedSoft:       walk.RGB(0x24, 0x24, 0x2c),
	LogServer:       walk.RGB(0xb4, 0xa6, 0xff),
	LogNormal:       walk.RGB(0xc9, 0xce, 0xda),
	SwitchOff:       walk.RGB(0x3c, 0x3f, 0x4a),
	DisabledFill:    walk.RGB(0x2b, 0x2b, 0x34),
	DisabledInk:     walk.RGB(0x8b, 0x8f, 0xa0),
}

// paletteFor returns the palette for theme. Unknown values fall back to the
// light theme, mirroring the persistence loader.
func paletteFor(theme launcherThemeID) launcherPalette {
	if theme == launcherThemeDark {
		return launcherDarkPalette
	}
	return launcherLightPalette
}

// toggleLauncherTheme flips between the two launcher themes.
func toggleLauncherTheme(theme launcherThemeID) launcherThemeID {
	if theme == launcherThemeDark {
		return launcherThemeLight
	}
	return launcherThemeDark
}

// launcherThemeKey is the on-disk name of a theme.
func launcherThemeKey(theme launcherThemeID) string {
	if theme == launcherThemeDark {
		return "dark"
	}
	return "light"
}

// parseLauncherTheme parses the persisted theme name. Only the two documented
// values are accepted so a hand-edited or corrupt file cannot pick something
// unexpected.
func parseLauncherTheme(value string) (launcherThemeID, bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "dark":
		return launcherThemeDark, true
	case "light":
		return launcherThemeLight, true
	default:
		return launcherThemeLight, false
	}
}

// ---------------------------------------------------------------------------
// Persistence: %APPDATA%\GoldbarButler\launcher.json
// ---------------------------------------------------------------------------
//
// The preference deliberately lives in the per-user roaming profile rather
// than next to the executable or in records.db: the project folder may be
// read-only / extracted from a zip, and the theme is UI state, not user data.
// Every failure is tolerated: the launcher keeps its in-memory theme when the
// file cannot be read or written and simply starts with the light theme when
// the preference is missing.

const (
	launcherConfigDirName  = "GoldbarButler"
	launcherConfigFileName = "launcher.json"
	// launcherBaseConfigFileName is the writable fallback used when the
	// Windows user config directory rejects writes (corporate policy, ACLs,
	// Controlled Folder Access, or a process token that cannot write Roaming).
	// It lives next to records.db/logs, which the launcher already writes.
	launcherBaseConfigFileName = "launcher.json"
)

// launcherPreferences is the JSON document stored in launcher.json. It is a
// struct rather than a bare string so future launcher preferences can be
// added without invalidating existing theme files.
type launcherPreferences struct {
	Theme string `json:"theme,omitempty"`
}

// launcherConfigPathIn returns the preference file path below a config root.
// os.UserConfigDir() is %APPDATA% on Windows; accepting the root as an
// argument keeps the location rule unit-testable without touching the real
// user profile.
func launcherConfigPathIn(configDir string) string {
	return filepath.Join(configDir, launcherConfigDirName, launcherConfigFileName)
}

// launcherThemePathForBase returns the program-directory fallback file, or
// "" when baseDir is unknown (for example in the standalone theme tests).
func launcherThemePathForBase(baseDir string) string {
	baseDir = strings.TrimSpace(baseDir)
	if baseDir == "" {
		return ""
	}
	return filepath.Join(baseDir, launcherBaseConfigFileName)
}

// launcherConfigPath returns the absolute preference file path. It never
// points into the project directory and never uses records.db.
func launcherConfigPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", errors.New("用户配置目录不可用")
	}
	return launcherConfigPathIn(dir), nil
}

// loadLauncherTheme reads the persisted theme. Any failure - missing APPDATA,
// missing/corrupt file, unknown value - yields the light theme: a preference
// must never stop the launcher from starting.
func loadLauncherTheme() launcherThemeID {
	path, err := launcherConfigPath()
	if err != nil {
		return launcherThemeLight
	}
	return loadLauncherThemeFile(path)
}

// loadLauncherThemeFile is loadLauncherTheme for an explicit path (used by
// tests and by the UI after a write).
func loadLauncherThemeFile(path string) launcherThemeID {
	if theme, ok := readLauncherThemeFile(path); ok {
		return theme
	}
	return launcherThemeLight
}

// readLauncherThemeFile reports whether path contains a valid preference. It
// separates "valid light" from "missing / corrupt" so the caller can fall back
// to the other storage location.
func readLauncherThemeFile(path string) (launcherThemeID, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return launcherThemeLight, false
	}
	var prefs launcherPreferences
	if err := json.Unmarshal(data, &prefs); err != nil {
		return launcherThemeLight, false
	}
	if theme, ok := parseLauncherTheme(prefs.Theme); ok {
		return theme, true
	}
	return launcherThemeLight, false
}

// loadLauncherThemeForBase loads the theme the launcher should start with.
// The program-directory file is preferred because on some machines the
// elevated launcher token can write logs/ and records.db in the app folder but
// is denied access to %APPDATA%; %APPDATA%\GoldbarButler\launcher.json remains
// the fallback for installs where the app folder is read-only.
func loadLauncherThemeForBase(baseDir string) launcherThemeID {
	if path := launcherThemePathForBase(baseDir); path != "" {
		if theme, ok := readLauncherThemeFile(path); ok {
			return theme
		}
	}
	return loadLauncherTheme()
}

// saveLauncherThemeForBase persists to both locations when possible. It
// succeeds if at least one write succeeds: this is what makes the choice
// survive a restart even when %APPDATA% is denied for the running launcher.
func saveLauncherThemeForBase(baseDir string, theme launcherThemeID) error {
	appErr := saveLauncherTheme(theme)
	var baseErr error
	if path := launcherThemePathForBase(baseDir); path != "" {
		baseErr = saveLauncherThemeFile(path, theme)
	}
	if appErr == nil || baseErr == nil {
		return nil
	}
	return fmt.Errorf("用户配置目录: %v；程序目录: %w", appErr, baseErr)
}

// saveLauncherTheme persists theme under %APPDATA%. It creates the config
// directory when needed and writes atomically through a temp file in the same
// directory, so a crash or a failed write never leaves a half-written file.
func saveLauncherTheme(theme launcherThemeID) error {
	path, err := launcherConfigPath()
	if err != nil {
		return err
	}
	return saveLauncherThemeFile(path, theme)
}

// saveLauncherThemeFile is saveLauncherTheme for an explicit path.
func saveLauncherThemeFile(path string, theme launcherThemeID) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建配置目录失败: %w", err)
	}
	data, err := json.MarshalIndent(launcherPreferences{Theme: launcherThemeKey(theme)}, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, "launcher-*.tmp")
	if err != nil {
		return fmt.Errorf("创建临时配置失败: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("写入主题配置失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("写入主题配置失败: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("写入主题配置失败: %w", err)
	}
	cleanup = false
	return nil
}

// ---------------------------------------------------------------------------
// Native title bar (DWM)
// ---------------------------------------------------------------------------

const (
	// DWMWA_USE_IMMERSIVE_DARK_MODE is 20 on Windows 10 2004+/11; the same
	// attribute was 19 on the first Windows 10 1903 builds, so both are tried.
	dwmwaUseImmersiveDarkMode       = 20
	dwmwaUseImmersiveDarkModeLegacy = 19
	// Windows 11 22H2+ accepts explicit caption / text colours, which lets
	// the title bar use the exact launcher background and headline colours
	// instead of the system's generic dark chrome.
	dwmwaCaptionColor = 35
	dwmwaTextColor    = 36
	// DWMWA_COLOR_DEFAULT restores the system colour when the theme returns
	// to light.
	dwmColorDefault = 0xFFFFFFFF
)

var (
	dwmapiDLL              = windows.NewLazySystemDLL("dwmapi.dll")
	dwmSetWindowAttributeW = dwmapiDLL.NewProc("DwmSetWindowAttribute")
)

// dwmSetUint32 calls DwmSetWindowAttribute with a DWORD value and reports
// whether DWM accepted it. Failure is expected on older Windows builds and is
// never fatal.
func dwmSetUint32(hwnd uintptr, attribute, value uint32) bool {
	if hwnd == 0 {
		return false
	}
	r1, _, _ := dwmSetWindowAttributeW.Call(
		hwnd,
		uintptr(attribute),
		uintptr(unsafe.Pointer(&value)),
		unsafe.Sizeof(value),
	)
	return int32(r1) >= 0
}

// applyLauncherTitleBarTheme asks DWM to paint the native title bar to match
// theme. It is best-effort: every DWM call is allowed to fail (unsupported
// Windows version, DWM disabled, window already gone) and the client area is
// themed by walk regardless.
func applyLauncherTitleBarTheme(hwnd uintptr, theme launcherThemeID) {
	if hwnd == 0 {
		return
	}
	dark := uint32(0)
	if theme == launcherThemeDark {
		dark = 1
	}
	if !dwmSetUint32(hwnd, dwmwaUseImmersiveDarkMode, dark) {
		_ = dwmSetUint32(hwnd, dwmwaUseImmersiveDarkModeLegacy, dark)
	}
	caption, text := uint32(dwmColorDefault), uint32(dwmColorDefault)
	if theme == launcherThemeDark {
		pal := paletteFor(theme)
		caption = uint32(pal.Canvas)
		text = uint32(pal.Ink)
	}
	_ = dwmSetUint32(hwnd, dwmwaCaptionColor, caption)
	_ = dwmSetUint32(hwnd, dwmwaTextColor, text)
	// Ask the non-client area to repaint after the attribute change. This is
	// a plain invalidation on purpose: SetWindowPos(SWP_FRAMECHANGED) was
	// observed to block intermittently on a window whose thread was not
	// pumping messages, and DWM repaints the frame from the invalidated
	// region without it. RedrawWindow without RDW_UPDATENOW returns at once.
	win.RedrawWindow(win.HWND(hwnd), nil, 0, win.RDW_FRAME|win.RDW_INVALIDATE)
}
