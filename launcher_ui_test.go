package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lxn/walk"
)

func TestThemeToggleLabelNamesTheTargetTheme(t *testing.T) {
	if got := themeToggleLabel(launcherThemeLight); got != "黑夜" {
		t.Fatalf("themeToggleLabel(light) = %q, want 黑夜", got)
	}
	if got := themeToggleLabel(launcherThemeDark); got != "白天" {
		t.Fatalf("themeToggleLabel(dark) = %q, want 白天", got)
	}
}

// TestHeaderLayoutKeepsThemeButtonAtMinWidth checks the header geometry that
// paints the theme switch: at the 700 px minimum width (logical, so 1050 px at
// 144 DPI) the theme button stays fully inside the header, right-aligned with
// the content margin, and the badge sits to its left without overlapping it.
// At narrower widths the badge is dropped while the theme button remains
// reachable.
func TestHeaderLayoutKeepsThemeButtonAtMinWidth(t *testing.T) {
	cases := []struct {
		name  string
		width int
		dpi   int
	}{
		{"min width 96dpi", 700, 96},
		{"default width 96dpi", 760, 96},
		{"min width 144dpi", 1050, 144},
		{"badge threshold 96dpi", 600, 96},
		{"narrow fallback", 500, 96},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			px := func(n int) int { return (n*tc.dpi + 48) / 96 }
			margin := px(26)
			if tc.width-2*margin < px(420) {
				margin = px(16)
			}
			brandX := margin + px(42) + px(14)
			themeRect, badgeRect, showBadge := headerLayout(tc.width, margin, brandX, px)

			if themeRect.Width != px(88) || themeRect.Height != px(30) {
				t.Fatalf("theme button size = %dx%d, want %dx%d", themeRect.Width, themeRect.Height, px(88), px(30))
			}
			if themeRect.Y != px(24) {
				t.Fatalf("theme button Y = %d, want %d", themeRect.Y, px(24))
			}
			if themeRect.X < 0 || themeRect.X+themeRect.Width > tc.width {
				t.Fatalf("theme button %+v is outside the %d px client area", themeRect, tc.width)
			}
			if want := tc.width - margin; themeRect.X+themeRect.Width != want {
				t.Fatalf("theme button right edge = %d, want content margin edge %d", themeRect.X+themeRect.Width, want)
			}
			if themeRect.X <= brandX+px(160) {
				t.Fatalf("theme button X=%d overlaps the brand block that ends around %d", themeRect.X, brandX+px(160))
			}
			if showBadge {
				if badgeRect.Width != px(150) || badgeRect.Height != px(30) {
					t.Fatalf("badge size = %dx%d, want %dx%d", badgeRect.Width, badgeRect.Height, px(150), px(30))
				}
				if badgeRect.X <= brandX+px(160) {
					t.Fatalf("badge X=%d overlaps the brand block at %d", badgeRect.X, brandX+px(160))
				}
				if want := themeRect.X - px(8); badgeRect.X+badgeRect.Width != want {
					t.Fatalf("badge right edge = %d, want %d (8 px gap to theme button)", badgeRect.X+badgeRect.Width, want)
				}
				if badgeRect.Y != themeRect.Y {
					t.Fatalf("badge Y=%d, theme button Y=%d; want the same header row", badgeRect.Y, themeRect.Y)
				}
			}
			if tc.width >= 700 && !showBadge {
				t.Fatalf("status badge hidden at supported width %d", tc.width)
			}
			if tc.width == 500 && showBadge {
				t.Fatalf("status badge shown despite insufficient width %d", tc.width)
			}
		})
	}
}

// TestThemeButtonMouseClickTogglesAndPersists drives the real custom-canvas
// mouse handling: the theme hit rectangle is registered by drawThemeToggle on
// every paint, a press/release inside it dispatches performAction("theme"),
// the UI theme changes immediately and the new value is written to the user
// config. No real window is created: paint/refresh are no-ops without cw/mw.
func TestThemeButtonMouseClickTogglesAndPersists(t *testing.T) {
	appData := t.TempDir()
	t.Setenv("APPDATA", appData)

	ui := &LauncherUI{theme: launcherThemeLight}
	hit := walk.Rectangle{X: 586, Y: 24, Width: 88, Height: 30}
	view := &launcherView{ui: ui, hits: []viewHit{{id: themeToggleID, bounds: hit}}}
	x, y := hit.X+hit.Width/2, hit.Y+hit.Height/2

	view.onMouseDown(x, y, walk.LeftButton)
	if view.pressed != themeToggleID {
		t.Fatalf("pressed = %q after mouse down on theme button, want %q", view.pressed, themeToggleID)
	}
	view.onMouseUp(x, y, walk.LeftButton)
	if ui.theme != launcherThemeDark {
		t.Fatalf("theme after first click = %v, want dark", ui.theme)
	}
	if got := loadLauncherTheme(); got != launcherThemeDark {
		t.Fatalf("persisted theme after first click = %v, want dark", got)
	}
	if view.hover != themeToggleID {
		t.Fatalf("hover = %q after click, want %q", view.hover, themeToggleID)
	}

	// The hit target survives the theme switch: a second click flips back and
	// persists light for the next launcher start.
	view.onMouseDown(x, y, walk.LeftButton)
	view.onMouseUp(x, y, walk.LeftButton)
	if ui.theme != launcherThemeLight {
		t.Fatalf("theme after second click = %v, want light", ui.theme)
	}
	if got := loadLauncherTheme(); got != launcherThemeLight {
		t.Fatalf("persisted theme after second click = %v, want light", got)
	}

	// Clicking outside any hit target must not change the theme.
	view.onMouseDown(1, 1, walk.LeftButton)
	view.onMouseUp(1, 1, walk.LeftButton)
	if ui.theme != launcherThemeLight {
		t.Fatalf("theme changed after an outside click: %v", ui.theme)
	}
}

func TestHitAtUsesLastRegisteredTarget(t *testing.T) {
	// paint() draws the theme switch before the cards/buttons; hitAt walks
	// the slice backwards so the top-most painted target wins, matching the
	// previous behaviour for the keepalive hit area.
	view := &launcherView{hits: []viewHit{
		{id: themeToggleID, bounds: walk.Rectangle{X: 10, Y: 10, Width: 50, Height: 30}},
		{id: "keepalive", bounds: walk.Rectangle{X: 40, Y: 10, Width: 60, Height: 30}},
	}}
	if got := view.hitAt(15, 20); got != themeToggleID {
		t.Fatalf("hitAt outside overlap = %q, want %q", got, themeToggleID)
	}
	if got := view.hitAt(50, 20); got != "keepalive" {
		t.Fatalf("hitAt in overlap = %q, want keepalive", got)
	}
	if got := view.hitAt(200, 200); got != "" {
		t.Fatalf("hitAt empty area = %q, want no hit", got)
	}
}

// TestToggleThemeToleratesPersistenceFailure: when the config directory cannot
// be created, clicking the theme button must still switch the window in
// memory, report the failure in the launcher log, and leave the previous
// persisted value untouched for the next start.
func TestToggleThemeToleratesPersistenceFailure(t *testing.T) {
	appData := t.TempDir()
	// A file where the GoldbarButler directory should be makes MkdirAll fail.
	if err := os.WriteFile(filepath.Join(appData, "GoldbarButler"), []byte("blocker"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("APPDATA", appData)

	baseDir := t.TempDir()
	// Block the program-directory fallback too, otherwise the toggle would
	// legitimately persist there (the fallback that fixes the real reported
	// bug when %APPDATA% is denied for the elevated launcher).
	blocker := filepath.Join(baseDir, "launcher.json")
	if err := os.MkdirAll(blocker, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocker, "block"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	logger := newLogger("launcher", baseDir, false)
	l := &Launcher{baseDir: baseDir, logger: logger}
	ui := &LauncherUI{launcher: l, theme: launcherThemeLight}
	l.ui = ui

	ui.toggleTheme()
	if ui.theme != launcherThemeDark {
		t.Fatalf("theme after toggle = %v, want dark (in-memory switch must still happen)", ui.theme)
	}
	if log := readAppLog(t, l); !strings.Contains(log, "保存主题设置失败") {
		t.Fatalf("persistence failure was not logged:\n%s", log)
	}
	if got := loadLauncherTheme(); got != launcherThemeLight {
		t.Fatalf("persisted theme = %v after failed save, want light default", got)
	}
	// The UI keeps working: another click switches back without panicking.
	ui.toggleTheme()
	if ui.theme != launcherThemeLight {
		t.Fatalf("theme after second toggle = %v, want light", ui.theme)
	}
}

// Real-machine regression: the launcher is elevated and Windows denies writes
// to %APPDATA%\GoldbarButler. Clicking 黑夜 must still save to the program
// directory and come back dark after a restart.
func TestThemeButtonClickPersistsInBaseDirWhenAppDataDenied(t *testing.T) {
	appData := t.TempDir()
	if err := os.WriteFile(filepath.Join(appData, "GoldbarButler"), []byte("blocker"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("APPDATA", appData)
	baseDir := t.TempDir()
	logger := newLogger("launcher", baseDir, false)
	l := &Launcher{baseDir: baseDir, logger: logger}
	ui := &LauncherUI{launcher: l, theme: launcherThemeLight}
	l.ui = ui
	hit := walk.Rectangle{X: 630, Y: 24, Width: 88, Height: 30}
	view := &launcherView{ui: ui, hits: []viewHit{{id: themeToggleID, bounds: hit}}}
	x, y := hit.X+hit.Width/2, hit.Y+hit.Height/2

	view.onMouseDown(x, y, walk.LeftButton)
	view.onMouseUp(x, y, walk.LeftButton)
	if ui.theme != launcherThemeDark {
		t.Fatalf("theme after click = %v, want dark", ui.theme)
	}
	if got := loadLauncherThemeForBase(baseDir); got != launcherThemeDark {
		t.Fatalf("persisted theme after click = %v, want dark from the base-dir fallback", got)
	}
	if _, err := os.Stat(filepath.Join(baseDir, "launcher.json")); err != nil {
		t.Fatalf("base-dir preference file was not created: %v", err)
	}
	if log := readAppLog(t, l); strings.Contains(log, "保存主题设置失败") {
		t.Fatalf("theme save unexpectedly reported failure:\n%s", log)
	}
	// A second click flips back and persists light there too.
	view.onMouseDown(x, y, walk.LeftButton)
	view.onMouseUp(x, y, walk.LeftButton)
	if got := loadLauncherThemeForBase(baseDir); got != launcherThemeLight {
		t.Fatalf("persisted theme after second click = %v, want light", got)
	}
}
