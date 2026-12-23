package main

import (
	"bytes"
	_ "embed"
	"fmt"
	"image/png"
	"strings"
	"sync/atomic"

	"github.com/lxn/walk"
	. "github.com/lxn/walk/declarative"
	"github.com/lxn/win"
)

//go:embed assets/logo-256.png
var launcherLogoPNG []byte

type statusTone int

const (
	toneMuted statusTone = iota
	toneSuccess
	toneWarning
	toneError
)

// toneColor and toneSoftColor resolve a status tone inside the active palette
// so success/warning/error stay legible in both the light and the dark theme.
func toneColor(tone statusTone, pal launcherPalette) walk.Color {
	switch tone {
	case toneSuccess:
		return pal.Success
	case toneWarning:
		return pal.Warning
	case toneError:
		return pal.Error
	default:
		return pal.Subtle
	}
}

func toneSoftColor(tone statusTone, pal launcherPalette) walk.Color {
	switch tone {
	case toneSuccess:
		return pal.SuccessSoft
	case toneWarning:
		return pal.WarningSoft
	case toneError:
		return pal.ErrorSoft
	default:
		return pal.MutedSoft
	}
}

type LauncherUI struct {
	launcher *Launcher
	mw       *walk.MainWindow
	view     *launcherView
	logo     *walk.Bitmap
	closed   atomic.Bool

	// theme is owned by the UI goroutine: it is loaded before the window is
	// created and only changed from performAction/toggleTheme on that thread.
	theme launcherThemeID

	serverText  string
	serverTone  statusTone
	scannerText string
	scannerTone statusTone
	heartbeat   bool
	statusText  string
	clock       string
	logLines    []string
	starting    bool
	opening     bool
}

func newLauncherUI(l *Launcher) (*LauncherUI, error) {
	ui := &LauncherUI{
		launcher:    l,
		theme:       loadLauncherThemeForBase(l.baseDir),
		serverText:  "未启动",
		serverTone:  toneMuted,
		scannerText: "未启动",
		scannerTone: toneMuted,
		heartbeat:   true,
		statusText:  "就绪",
		clock:       nowBeijing().Format("15:04:05"),
		logLines:    make([]string, 0, 64),
	}
	var logo *walk.Bitmap
	if img, err := png.Decode(bytes.NewReader(launcherLogoPNG)); err == nil {
		if bmp, bmpErr := walk.NewBitmapFromImage(img); bmpErr == nil {
			logo = bmp
			ui.logo = bmp
		}
	}
	view, err := newLauncherView(ui, logo)
	if err != nil {
		if logo != nil {
			logo.Dispose()
		}
		return nil, err
	}
	ui.view = view

	// rsrc embeds the .ico group resource; the exact numeric ID depends on
	// whether a manifest precedes it, so probe the small ID range.
	var appIcon *walk.Icon
	for id := 1; id <= 12; id++ {
		if ic, iconErr := walk.NewIconFromResourceId(id); iconErr == nil {
			appIcon = ic
			break
		}
	}
	const (
		winWidth  = 760
		winHeight = 720
	)
	if err := (MainWindow{
		AssignTo: &ui.mw,
		Title:    launcherWindowTitle,
		Icon:     appIcon,
		Size:     Size{Width: winWidth, Height: winHeight},
		MinSize:  Size{Width: 700, Height: 660},
		Font:     Font{Family: "Microsoft YaHei UI", PointSize: 9},
		Layout: VBox{
			MarginsZero: true,
			Spacing:     0,
		},
		Children: []Widget{
			CustomWidget{
				AssignTo:            &view.cw,
				PaintMode:           PaintBuffered,
				InvalidatesOnResize: true,
				PaintPixels:         view.paint,
				OnMouseMove:         view.onMouseMove,
				OnMouseDown:         view.onMouseDown,
				OnMouseUp:           view.onMouseUp,
			},
		},
	}.Create()); err != nil {
		if logo != nil {
			logo.Dispose()
		}
		return nil, err
	}
	// The persisted theme is applied to the native title bar as soon as the
	// window exists; the client area already uses it because ui.theme was
	// loaded before the custom widget was created. Starting() fires right
	// before walk enters the message loop, so re-apply it there too: some
	// Windows builds ignore DWM attributes set before the first show.
	applyLauncherTitleBarTheme(uintptr(ui.mw.Handle()), ui.theme)
	ui.mw.Starting().Attach(func() {
		applyLauncherTitleBarTheme(uintptr(ui.mw.Handle()), ui.theme)
	})
	// A paint can arrive during layout before AssignTo has populated
	// view.cw; that one is skipped in paint(). Repaint now that it is set.
	view.cw.Invalidate()

	ui.mw.Closing().Attach(func(canceled *bool, reason walk.CloseReason) {
		if ui.launcher.closing.Load() {
			return
		}
		if !ui.launcher.confirmExit() {
			*canceled = true
		}
	})

	// Center on the primary monitor.
	sw := int(win.GetSystemMetrics(win.SM_CXSCREEN))
	sh := int(win.GetSystemMetrics(win.SM_CYSCREEN))
	if sw > 0 && sh > 0 {
		x := (sw - winWidth) / 2
		y := (sh - winHeight) / 2
		if x < 0 {
			x = 0
		}
		if y < 0 {
			y = 0
		}
		_ = ui.mw.SetBounds(walk.Rectangle{X: x, Y: y, Width: winWidth, Height: winHeight})
	}
	return ui, nil
}

func (u *LauncherUI) run() {
	if u.mw != nil {
		u.mw.Run()
	}
	u.closed.Store(true)
	if u.logo != nil {
		u.logo.Dispose()
		u.logo = nil
		u.view.logo = nil
	}
}

// dispatch runs fn on the walk message-loop goroutine. It is safe to call
// from background goroutines and from UI event handlers alike.
func (u *LauncherUI) dispatch(fn func()) {
	if u == nil || u.mw == nil || u.closed.Load() {
		return
	}
	u.mw.Synchronize(fn)
}

func (u *LauncherUI) refresh() {
	if u.view != nil {
		u.view.invalidate()
	}
}

func (u *LauncherUI) appendLog(message string) {
	u.appendLogWithStatus(message, true)
}

func (u *LauncherUI) appendServerLine(message string) {
	u.appendLogWithStatus(message, false)
}

func (u *LauncherUI) appendLogWithStatus(message string, updateStatus bool) {
	u.dispatch(func() {
		line := fmt.Sprintf("[%s] %s", nowBeijing().Format("15:04:05"), message)
		u.logLines = append(u.logLines, line)
		if len(u.logLines) > 80 {
			u.logLines = append([]string(nil), u.logLines[len(u.logLines)-80:]...)
		}
		if updateStatus {
			u.statusText = strings.TrimSpace(message)
		}
		u.refresh()
	})
}

func (u *LauncherUI) setServerStatus(text string, tone statusTone) {
	u.dispatch(func() {
		u.serverText = text
		u.serverTone = tone
		u.refresh()
	})
}

func (u *LauncherUI) setScannerStatus(text string, tone statusTone) {
	u.dispatch(func() {
		u.scannerText = text
		u.scannerTone = tone
		u.refresh()
	})
}

func (u *LauncherUI) setHeartbeatEnabled(enabled bool) {
	u.dispatch(func() {
		u.heartbeat = enabled
		u.refresh()
	})
}

func (u *LauncherUI) setClock(text string) {
	u.dispatch(func() {
		u.clock = text
		u.refresh()
	})
}

// performAction is called on the UI goroutine from the custom canvas. All
// lifecycle work runs off the UI thread so UAC prompts and server starts do
// not freeze the window.
func (u *LauncherUI) performAction(id string) {
	switch id {
	case "start":
		if u.starting {
			return
		}
		u.starting = true
		u.refresh()
		go func() {
			u.launcher.startAllServices()
			u.dispatch(func() {
				u.starting = false
				u.refresh()
			})
		}()
	case "open":
		// Allow this while 一键启动 is still bringing the backend up. The
		// lifecycle mutex serialises the work; previously the button was
		// disabled for the whole startup and looked like it did nothing.
		if u.opening {
			return
		}
		u.opening = true
		u.refresh()
		go func() {
			u.launcher.openDashboard()
			u.dispatch(func() {
				u.opening = false
				u.refresh()
			})
		}()
	case "stop":
		go u.launcher.stopAllServices()
	case "restart":
		go u.launcher.restartScanner(true)
	case "export":
		go u.launcher.exportLogs(true)
	case "keepalive":
		u.heartbeat = !u.heartbeat
		u.refresh()
		u.launcher.toggleKeepalive(u.heartbeat)
	case "theme":
		u.toggleTheme()
	}
}

// toggleTheme flips the whole launcher between the light and dark palettes.
// It runs on the UI goroutine: the new palette is picked up by the next paint
// (all surfaces are drawn from the same launcherPalette), the native title bar
// is switched through DWM best-effort, and the choice is persisted to
// %APPDATA%\GoldbarButler\launcher.json. A persistence failure is reported in
// the log but does not roll the visual switch back: the user still gets the
// theme they clicked for this session, and the next launch falls back to the
// last successfully saved value.
func (u *LauncherUI) toggleTheme() {
	if u == nil {
		return
	}
	next := toggleLauncherTheme(u.theme)
	u.theme = next
	if u.mw != nil {
		applyLauncherTitleBarTheme(uintptr(u.mw.Handle()), next)
	}
	// Queue the full-window repaint before touching the disk so the theme
	// switch is immediate even if the preference file is slow to write.
	u.refresh()
	baseDir := ""
	if u.launcher != nil {
		baseDir = u.launcher.baseDir
	}
	if err := saveLauncherThemeForBase(baseDir, next); err != nil {
		if u.launcher != nil {
			u.launcher.logf("保存主题设置失败（本次切换已生效，重启后可能无法保留）: %v", err)
		}
	}
}

func (u *LauncherUI) info(title, message string) {
	u.dispatch(func() {
		walk.MsgBox(u.mw, title, message, walk.MsgBoxOK|walk.MsgBoxIconInformation)
	})
}

func (u *LauncherUI) error(title, message string) {
	u.dispatch(func() {
		walk.MsgBox(u.mw, title, message, walk.MsgBoxOK|walk.MsgBoxIconError)
	})
}

// confirmExit runs synchronously on the UI thread and returns true when the
// user accepts closing the launcher.
func (u *LauncherUI) confirmExit() bool {
	const idOK = 1
	result := walk.MsgBox(u.mw, "退出金条管家",
		"退出后会停止 Web 面板与扫描器，并释放 8080 端口。\n\n确定要退出吗？",
		walk.MsgBoxOKCancel|walk.MsgBoxIconQuestion)
	return result == idOK
}

func showNativeError(title, message string) {
	walk.MsgBox(nil, title, message, walk.MsgBoxOK|walk.MsgBoxIconError)
}
