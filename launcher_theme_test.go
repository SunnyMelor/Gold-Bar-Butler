package main

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/lxn/walk"
)

// c returns the walk.Color for a 0xRRGGBB hex literal.
func hexColor(t *testing.T, hex string) walk.Color {
	t.Helper()
	hex = strings.TrimPrefix(strings.TrimSpace(hex), "#")
	if len(hex) != 6 {
		t.Fatalf("hexColor(%q): want 6 hex digits", hex)
	}
	var r, g, b byte
	for i, dst := range []*byte{&r, &g, &b} {
		v := 0
		for _, ch := range hex[i*2 : i*2+2] {
			v *= 16
			switch {
			case ch >= '0' && ch <= '9':
				v += int(ch - '0')
			case ch >= 'a' && ch <= 'f':
				v += int(ch-'a') + 10
			case ch >= 'A' && ch <= 'F':
				v += int(ch-'A') + 10
			default:
				t.Fatalf("hexColor(%q): bad digit %q", hex, ch)
			}
		}
		*dst = byte(v)
	}
	return walk.RGB(r, g, b)
}

// TestLightPaletteIsUnchanged pins every light-theme colour to the values the
// launcher shipped with before the dark theme was added. The light theme must
// stay pixel-for-pixel the same.
func TestLightPaletteIsUnchanged(t *testing.T) {
	want := launcherPalette{
		Canvas:          walk.RGB(0xf5, 0xf4, 0xfa),
		Card:            walk.RGB(0xff, 0xff, 0xfe),
		Border:          walk.RGB(0xe4, 0xe3, 0xef),
		BorderStrong:    walk.RGB(0xc4, 0xc1, 0xdc),
		Shadow:          walk.RGB(0xed, 0xec, 0xf4),
		Ink:             walk.RGB(0x2b, 0x2c, 0x34),
		Muted:           walk.RGB(0x6f, 0x71, 0x7b),
		Subtle:          walk.RGB(0x94, 0x95, 0xa2),
		Primary:         walk.RGB(0x62, 0x46, 0xea),
		PrimaryHover:    walk.RGB(0x56, 0x3a, 0xd8),
		PrimaryDown:     walk.RGB(0x47, 0x2f, 0xbb),
		PrimarySoft:     walk.RGB(0xed, 0xea, 0xfd),
		OnPrimary:       walk.RGB(0xff, 0xff, 0xfe),
		DarkAction:      walk.RGB(0x2b, 0x2c, 0x34),
		DarkActionHover: walk.RGB(0x3c, 0x3d, 0x48),
		DarkActionDown:  walk.RGB(0x1d, 0x1e, 0x25),
		OnDarkAction:    walk.RGB(0xff, 0xff, 0xfe),
		Hover:           walk.RGB(0xf7, 0xf6, 0xfc),
		Down:            walk.RGB(0xee, 0xeb, 0xfb),
		OnDisabledFill:  walk.RGB(0xff, 0xff, 0xfe),
		Gold:            walk.RGB(0x2c, 0xb6, 0x7d),
		GoldSoft:        walk.RGB(0xef, 0xed, 0xfa),
		GoldBorder:      walk.RGB(0xd1, 0xd1, 0xe9),
		GoldInk:         walk.RGB(0x4e, 0x50, 0x60),
		Success:         walk.RGB(0x2c, 0xb6, 0x7d),
		SuccessSoft:     walk.RGB(0xe7, 0xf7, 0xf0),
		Warning:         walk.RGB(0xa6, 0x6a, 0x0e),
		WarningSoft:     walk.RGB(0xfb, 0xf2, 0xdf),
		Error:           walk.RGB(0xe4, 0x58, 0x58),
		ErrorSoft:       walk.RGB(0xfd, 0xee, 0xee),
		ErrorHover:      walk.RGB(0xff, 0xf6, 0xf6),
		ErrorBorder:     walk.RGB(0xf5, 0xce, 0xce),
		ErrorInk:        walk.RGB(0xb8, 0x36, 0x36),
		MutedSoft:       walk.RGB(0xef, 0xee, 0xf6),
		LogServer:       walk.RGB(0x72, 0x6d, 0x8c),
		LogNormal:       walk.RGB(0x3c, 0x3d, 0x4a),
		SwitchOff:       walk.RGB(0xd1, 0xd1, 0xe9),
		DisabledFill:    walk.RGB(0xdf, 0xdc, 0xf2),
		DisabledInk:     walk.RGB(0xa9, 0xa7, 0xba),
	}
	if got := paletteFor(launcherThemeLight); got != want {
		t.Fatalf("light palette changed:\n got  %+v\n want %+v", got, want)
	}
}

// TestDarkPaletteUsesHappyHuesTokens checks the exact colours the user
// supplied for the dark theme.
func TestDarkPaletteUsesHappyHuesTokens(t *testing.T) {
	pal := paletteFor(launcherThemeDark)
	cases := []struct {
		name string
		got  walk.Color
		want string
	}{
		{"Background", pal.Canvas, "16161a"},
		{"Headline", pal.Ink, "fffffe"},
		{"Paragraph", pal.Muted, "94a1b2"},
		{"Button", pal.Primary, "7f5af0"},
		{"Button text", pal.OnPrimary, "fffffe"},
		{"Stroke", pal.Border, "010101"},
		{"Main", pal.Ink, "fffffe"},
		{"Highlight", pal.Primary, "7f5af0"},
		{"Secondary", pal.Subtle, "72757e"},
		{"Tertiary", pal.Success, "2cb67d"},
		// The second main action ("打开面板") uses the same Button tokens in
		// the dark theme; success/badge accents keep the tertiary green.
		{"打开面板 button", pal.DarkAction, "7f5af0"},
		{"打开面板 button text", pal.OnDarkAction, "fffffe"},
		{"success accent", pal.Gold, "2cb67d"},
	}
	for _, tc := range cases {
		if want := hexColor(t, tc.want); tc.got != want {
			t.Errorf("dark %s = #%02x%02x%02x, want #%s", tc.name, tc.got.R(), tc.got.G(), tc.got.B(), tc.want)
		}
	}
}

// relativeLuminance implements WCAG 2.x relative luminance for a walk.Color.
func relativeLuminance(c walk.Color) float64 {
	lin := func(v byte) float64 {
		s := float64(v) / 255.0
		if s <= 0.03928 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(c.R()) + 0.7152*lin(c.G()) + 0.0722*lin(c.B())
}

func contrastRatio(a, b walk.Color) float64 {
	la, lb := relativeLuminance(a), relativeLuminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// TestDarkPaletteContrast guards the readability of every dark-theme text
// pair. 4.5:1 is the WCAG AA threshold for normal text; headings and the
// large "+." icon accents use the same or stricter thresholds.
func TestDarkPaletteContrast(t *testing.T) {
	pal := paletteFor(launcherThemeDark)
	cases := []struct {
		name        string
		fg, bg      walk.Color
		minContrast float64
	}{
		{"headline on background", pal.Ink, pal.Canvas, 7},
		{"headline on card", pal.Ink, pal.Card, 7},
		{"paragraph on background", pal.Muted, pal.Canvas, 4.5},
		{"paragraph on card", pal.Muted, pal.Card, 4.5},
		{"paragraph on hover", pal.Muted, pal.Hover, 4.5},
		{"button text on button", pal.OnPrimary, pal.Primary, 4.5},
		{"打开面板 text on button", pal.OnDarkAction, pal.DarkAction, 4.5},
		{"success text on success pill", pal.Success, pal.SuccessSoft, 4.5},
		{"success accent on background", pal.Success, pal.Canvas, 4.5},
		{"badge text on badge", pal.GoldInk, pal.GoldSoft, 4.5},
		{"warning text on warning pill", pal.Warning, pal.WarningSoft, 4.5},
		{"warning on background", pal.Warning, pal.Canvas, 4.5},
		{"error text on error pill", pal.ErrorInk, pal.ErrorSoft, 4.5},
		{"error on error pill", pal.Error, pal.ErrorSoft, 4.5},
		{"error on background", pal.Error, pal.Canvas, 4.5},
		{"server log on card", pal.LogServer, pal.Card, 4.5},
		{"normal log on card", pal.LogNormal, pal.Card, 4.5},
		{"disabled outline text", pal.DisabledInk, pal.MutedSoft, 4.5},
		// Non-text accents (status dots, switch track, sun/moon icon) need 3:1.
		{"secondary dot on background", pal.Subtle, pal.Canvas, 3},
		{"button accent on background", pal.Primary, pal.Canvas, 3},
		{"button accent on card", pal.Primary, pal.Card, 3},
	}
	for _, tc := range cases {
		if got := contrastRatio(tc.fg, tc.bg); got+0.005 < tc.minContrast {
			t.Errorf("dark contrast %s = %.2f:1, want >= %.1f:1", tc.name, got, tc.minContrast)
		}
	}
}

// TestPaletteHasNoZeroColors catches a forgotten field: an unset walk.Color is
// black, which would silently hide controls in one of the themes.
func TestPaletteHasNoZeroColors(t *testing.T) {
	for _, theme := range []launcherThemeID{launcherThemeLight, launcherThemeDark} {
		pal := reflect.ValueOf(paletteFor(theme))
		typ := pal.Type()
		for i := 0; i < pal.NumField(); i++ {
			if pal.Field(i).Uint() == 0 {
				t.Errorf("theme %d palette field %s is unset (black)", theme, typ.Field(i).Name)
			}
		}
	}
}

func TestPaletteForFallsBackToLight(t *testing.T) {
	if got := paletteFor(launcherThemeID(99)); got != launcherLightPalette {
		t.Fatal("unknown theme did not fall back to the light palette")
	}
	if got := paletteFor(launcherThemeDark); got != launcherDarkPalette {
		t.Fatal("paletteFor(dark) did not return the dark palette")
	}
}

func TestToggleLauncherTheme(t *testing.T) {
	if got := toggleLauncherTheme(launcherThemeLight); got != launcherThemeDark {
		t.Fatalf("toggle(light) = %v, want dark", got)
	}
	if got := toggleLauncherTheme(launcherThemeDark); got != launcherThemeLight {
		t.Fatalf("toggle(dark) = %v, want light", got)
	}
	// Toggling twice is the identity.
	if got := toggleLauncherTheme(toggleLauncherTheme(launcherThemeDark)); got != launcherThemeDark {
		t.Fatalf("toggle(toggle(dark)) = %v, want dark", got)
	}
}

func TestParseLauncherTheme(t *testing.T) {
	cases := []struct {
		in   string
		want launcherThemeID
		ok   bool
	}{
		{"dark", launcherThemeDark, true},
		{"DARK", launcherThemeDark, true},
		{" dark \n", launcherThemeDark, true},
		{"light", launcherThemeLight, true},
		{" Light ", launcherThemeLight, true},
		{"", launcherThemeLight, false},
		{"sepia", launcherThemeLight, false},
		{"night", launcherThemeLight, false},
	}
	for _, tc := range cases {
		got, ok := parseLauncherTheme(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("parseLauncherTheme(%q) = (%v, %v), want (%v, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
	for _, theme := range []launcherThemeID{launcherThemeLight, launcherThemeDark} {
		if got, ok := parseLauncherTheme(launcherThemeKey(theme)); !ok || got != theme {
			t.Errorf("launcherThemeKey(%v) = %q does not round-trip", theme, launcherThemeKey(theme))
		}
	}
}

// TestLauncherConfigPathLivesUnderUserConfig ensures the preference is stored
// below %APPDATA%\GoldbarButler and never in the project folder or records.db.
func TestLauncherConfigPathLivesUnderUserConfig(t *testing.T) {
	appData := t.TempDir()
	t.Setenv("APPDATA", appData)
	path, err := launcherConfigPath()
	if err != nil {
		t.Fatalf("launcherConfigPath: %v", err)
	}
	want := filepath.Join(appData, "GoldbarButler", "launcher.json")
	if path != want {
		t.Fatalf("launcherConfigPath() = %q, want %q", path, want)
	}
	if strings.Contains(strings.ToLower(path), "records.db") {
		t.Fatalf("theme preference must not use records.db: %q", path)
	}
	if !strings.HasPrefix(strings.ToLower(path), strings.ToLower(appData)+string(filepath.Separator)) {
		t.Fatalf("theme preference %q is not below the user config directory %q", path, appData)
	}
	if got := launcherConfigPathIn(`D:\profile\AppData\Roaming`); got != filepath.Join(`D:\profile\AppData\Roaming`, "GoldbarButler", "launcher.json") {
		t.Fatalf("launcherConfigPathIn = %q", got)
	}
}

func TestLauncherThemeRoundTripUnderAppData(t *testing.T) {
	appData := t.TempDir()
	t.Setenv("APPDATA", appData)

	if got := loadLauncherTheme(); got != launcherThemeLight {
		t.Fatalf("fresh profile theme = %v, want light", got)
	}
	if err := saveLauncherTheme(launcherThemeDark); err != nil {
		t.Fatalf("saveLauncherTheme(dark): %v", err)
	}
	if got := loadLauncherTheme(); got != launcherThemeDark {
		t.Fatalf("theme after saving dark = %v, want dark", got)
	}
	path := filepath.Join(appData, "GoldbarButler", "launcher.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read preference: %v", err)
	}
	var prefs launcherPreferences
	if err := json.Unmarshal(data, &prefs); err != nil {
		t.Fatalf("preference is not valid JSON: %v\n%s", err, data)
	}
	if prefs.Theme != "dark" {
		t.Fatalf("stored theme = %q, want dark", prefs.Theme)
	}
	// Only the preference file may exist in the config directory: the
	// temporary file used for the atomic write must be gone.
	if entries, err := os.ReadDir(filepath.Dir(path)); err != nil {
		t.Fatalf("read config dir: %v", err)
	} else if len(entries) != 1 || entries[0].Name() != "launcher.json" {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("unexpected files in config dir after save: %v", names)
	}

	// Switching back must overwrite the existing file atomically.
	if err := saveLauncherTheme(launcherThemeLight); err != nil {
		t.Fatalf("saveLauncherTheme(light): %v", err)
	}
	if got := loadLauncherTheme(); got != launcherThemeLight {
		t.Fatalf("theme after saving light = %v, want light", got)
	}
}

func TestLoadLauncherThemeToleratesBrokenPreferences(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "GoldbarButler", "launcher.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		data string
		want launcherThemeID
	}{
		{"empty file", "", launcherThemeLight},
		{"invalid json", "{not json", launcherThemeLight},
		{"wrong type", `{"theme":42}`, launcherThemeLight},
		{"unknown value", `{"theme":"sepia"}`, launcherThemeLight},
		{"empty object", `{}`, launcherThemeLight},
		{"dark", `{"theme":"dark"}`, launcherThemeDark},
		{"dark with other fields", `{"theme":"dark","other":true}`, launcherThemeDark},
		{"whitespace value", `{"theme":"  Dark  "}`, launcherThemeDark},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(tc.data), 0o644); err != nil {
				t.Fatal(err)
			}
			if got := loadLauncherThemeFile(path); got != tc.want {
				t.Fatalf("loadLauncherThemeFile(%q) = %v, want %v", tc.data, got, tc.want)
			}
		})
	}
	if got := loadLauncherThemeFile(filepath.Join(dir, "does-not-exist.json")); got != launcherThemeLight {
		t.Fatalf("missing file theme = %v, want light", got)
	}
}

func TestLauncherThemePersistenceWithoutAppData(t *testing.T) {
	t.Setenv("APPDATA", "")
	if got := loadLauncherTheme(); got != launcherThemeLight {
		t.Fatalf("theme without APPDATA = %v, want light", got)
	}
	if err := saveLauncherTheme(launcherThemeDark); err == nil {
		t.Fatal("saveLauncherTheme succeeded without a config directory")
	}
}

// TestSaveLauncherThemeToleratesDirectoryFailure models a config directory that
// cannot be created (a file occupies its place). The error is reported to the
// caller, the preference is simply not persisted, and nothing panics.
func TestSaveLauncherThemeToleratesDirectoryFailure(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "GoldbarButler")
	if err := os.WriteFile(blocker, []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("APPDATA", dir)
	path, err := launcherConfigPath()
	if err != nil {
		t.Fatalf("launcherConfigPath: %v", err)
	}
	if err := saveLauncherTheme(launcherThemeDark); err == nil {
		t.Fatal("saveLauncherTheme succeeded even though the config directory is a file")
	}
	if got := loadLauncherTheme(); got != launcherThemeLight {
		t.Fatalf("theme after failed save = %v, want light default", got)
	}
	// The failed write must not leave temp files beside the blocker.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "GoldbarButler" {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("unexpected files left after failed save: %v", names)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("preference file exists despite the directory failure")
	}
}

func TestSaveLauncherThemeCreatesNestedDirectories(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a", "b", "launcher.json")
	if err := saveLauncherThemeFile(path, launcherThemeDark); err != nil {
		t.Fatalf("saveLauncherThemeFile: %v", err)
	}
	if got := loadLauncherThemeFile(path); got != launcherThemeDark {
		t.Fatalf("loadLauncherThemeFile = %v, want dark", got)
	}
}

// TestApplyLauncherTitleBarThemeIsSafeWithoutWindow documents that the DWM
// helper is best-effort: an invalid/zero handle must be a no-op rather than a
// crash, because it is also called on the window-creation path.
func TestApplyLauncherTitleBarThemeIsSafeWithoutWindow(t *testing.T) {
	applyLauncherTitleBarTheme(0, launcherThemeDark)
	applyLauncherTitleBarTheme(0, launcherThemeLight)
}

// The elevated launcher can be denied access to %APPDATA%\GoldbarButler (the
// reported "主题没保存" bug) while the program directory next to records.db and
// logs stays writable. Saving must fall back there and survive a restart.
func TestLauncherThemePersistsInBaseDirWhenAppDataDenied(t *testing.T) {
	appData := t.TempDir()
	if err := os.WriteFile(filepath.Join(appData, "GoldbarButler"), []byte("blocker"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("APPDATA", appData)
	baseDir := t.TempDir()

	if err := saveLauncherThemeForBase(baseDir, launcherThemeDark); err != nil {
		t.Fatalf("saveLauncherThemeForBase with blocked AppData: %v", err)
	}
	path := filepath.Join(baseDir, "launcher.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("fallback preference file missing: %v", err)
	}
	var prefs launcherPreferences
	if err := json.Unmarshal(data, &prefs); err != nil || prefs.Theme != "dark" {
		t.Fatalf("fallback preference = %q (err=%v), want dark", data, err)
	}
	// Simulates restarting the launcher: only the base directory is needed.
	if got := loadLauncherThemeForBase(baseDir); got != launcherThemeDark {
		t.Fatalf("theme after simulated restart = %v, want dark", got)
	}
	// Switching back must persist too (both directions, not just dark).
	if err := saveLauncherThemeForBase(baseDir, launcherThemeLight); err != nil {
		t.Fatalf("save light fallback: %v", err)
	}
	if got := loadLauncherThemeForBase(baseDir); got != launcherThemeLight {
		t.Fatalf("theme after switching back = %v, want light", got)
	}
	// AppData is still blocked and untouched; the old loader remains light.
	if got := loadLauncherTheme(); got != launcherThemeLight {
		t.Fatalf("AppData-only loader = %v, want light fallback", got)
	}
}

// When both stores exist, the program-directory file wins; a corrupt fallback
// file must not mask a valid AppData preference.
func TestLauncherThemeBaseDirWinsAndCorruptFallbackIsIgnored(t *testing.T) {
	appData := t.TempDir()
	t.Setenv("APPDATA", appData)
	if err := saveLauncherTheme(launcherThemeDark); err != nil {
		t.Fatalf("save AppData dark: %v", err)
	}
	baseDir := t.TempDir()
	basePath := filepath.Join(baseDir, "launcher.json")
	if err := saveLauncherThemeFile(basePath, launcherThemeLight); err != nil {
		t.Fatalf("save base light: %v", err)
	}
	if got := loadLauncherThemeForBase(baseDir); got != launcherThemeLight {
		t.Fatalf("loadLauncherThemeForBase = %v, want the base-dir light preference", got)
	}
	if err := os.WriteFile(basePath, []byte("{not-json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := loadLauncherThemeForBase(baseDir); got != launcherThemeDark {
		t.Fatalf("loadLauncherThemeForBase with corrupt base file = %v, want AppData dark fallback", got)
	}
}
