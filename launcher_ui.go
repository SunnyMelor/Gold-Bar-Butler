package main

import (
	"fmt"
	"strings"

	"github.com/lxn/walk"
	. "github.com/lxn/walk/declarative"
	"github.com/lxn/win"
)

type statusTone int

const (
	toneMuted statusTone = iota
	toneSuccess
	toneWarning
	toneError
)

func toneColor(tone statusTone) walk.Color {
	switch tone {
	case toneSuccess:
		return walk.RGB(21, 128, 61)
	case toneWarning:
		return walk.RGB(180, 83, 9)
	case toneError:
		return walk.RGB(185, 28, 28)
	default:
		return walk.RGB(100, 116, 139)
	}
}

type LauncherUI struct {
	launcher        *Launcher
	mw              *walk.MainWindow
	serverStatus    *walk.Label
	scannerStatus   *walk.Label
	heartbeatStatus *walk.Label
	logText         *walk.TextEdit
	statusText      *walk.Label
	clockText       *walk.Label
	keepaliveCB     *walk.CheckBox
	logLines        []string
}

func newLauncherUI(l *Launcher) (*LauncherUI, error) {
	ui := &LauncherUI{launcher: l, logLines: make([]string, 0, 64)}
	// rsrc embeds the .ico group resource; the exact numeric ID depends on
	// whether a manifest precedes it, so probe the small ID range.
	var appIcon *walk.Icon
	for id := 1; id <= 12; id++ {
		if ic, err := walk.NewIconFromResourceId(id); err == nil {
			appIcon = ic
			break
		}
	}
	if err := (MainWindow{
		AssignTo: &ui.mw,
		Title:    "金条管家 v1.4 - 简洁启动器",
		Icon:     appIcon,
		Size:     Size{Width: 680, Height: 660},
		MinSize:  Size{Width: 640, Height: 600},
		Font:     Font{Family: "Microsoft YaHei UI", PointSize: 9},
		Layout: VBox{
			Margins: Margins{Left: 20, Top: 16, Right: 20, Bottom: 12},
			Spacing: 10,
		},
		Children: []Widget{
			Composite{
				Layout: VBox{MarginsZero: true, Spacing: 2},
				Children: []Widget{
					Label{
						Text:      "金条管家 v1.4",
						Font:      Font{Family: "Microsoft YaHei UI", PointSize: 20, Bold: true},
						TextColor: walk.RGB(30, 58, 138),
					},
					Label{
						Text:      "简洁启动器 · 心跳检测 · 智能保活",
						TextColor: walk.RGB(100, 116, 139),
					},
				},
			},
			GroupBox{
				Title:         "服务状态",
				MinSize:       Size{Width: 620, Height: 0},
				StretchFactor: 1,
				Layout: VBox{
					Margins: Margins{Left: 14, Top: 10, Right: 14, Bottom: 10},
					Spacing: 8,
				},
				Children: []Widget{
					Composite{
						Layout: HBox{MarginsZero: true, Spacing: 8},
						Children: []Widget{
							Label{Text: "Web服务器:", MinSize: Size{Width: 140, Height: 0}, Font: Font{Family: "Microsoft YaHei UI", PointSize: 10}},
							Label{
								AssignTo:  &ui.serverStatus,
								Text:      "● 未启动",
								Font:      Font{Family: "Microsoft YaHei UI", PointSize: 10, Bold: true},
								TextColor: toneColor(toneMuted),
							},
							HSpacer{},
						},
					},
					Composite{
						Layout: HBox{MarginsZero: true, Spacing: 8},
						Children: []Widget{
							Label{Text: "扫描器:", MinSize: Size{Width: 140, Height: 0}, Font: Font{Family: "Microsoft YaHei UI", PointSize: 10}},
							Label{
								AssignTo:  &ui.scannerStatus,
								Text:      "● 未启动",
								Font:      Font{Family: "Microsoft YaHei UI", PointSize: 10, Bold: true},
								TextColor: toneColor(toneMuted),
							},
							HSpacer{},
						},
					},
					Composite{
						Layout: HBox{MarginsZero: true, Spacing: 8},
						Children: []Widget{
							Label{Text: "心跳检测:", MinSize: Size{Width: 140, Height: 0}, Font: Font{Family: "Microsoft YaHei UI", PointSize: 10}},
							Label{
								AssignTo:  &ui.heartbeatStatus,
								Text:      "● 已启用",
								Font:      Font{Family: "Microsoft YaHei UI", PointSize: 10, Bold: true},
								TextColor: toneColor(toneSuccess),
							},
							HSpacer{},
						},
					},
				},
			},
			GroupBox{
				Title: "服务控制",
				Layout: VBox{
					Margins: Margins{Left: 14, Top: 10, Right: 14, Bottom: 10},
					Spacing: 8,
				},
				Children: []Widget{
					Composite{
						Layout: HBox{MarginsZero: true, Spacing: 8},
						Children: []Widget{
							PushButton{
								Text:          "一键启动",
								StretchFactor: 1,
								OnClicked:     func() { go ui.launcher.startAllServices() },
							},
							PushButton{
								Text:          "停止所有",
								StretchFactor: 1,
								OnClicked:     func() { go ui.launcher.stopAllServices() },
							},
						},
					},
					Composite{
						Layout: HBox{MarginsZero: true, Spacing: 8},
						Children: []Widget{
							PushButton{
								Text:          "打开面板",
								StretchFactor: 1,
								OnClicked:     func() { ui.launcher.openDashboard() },
							},
							PushButton{
								Text:          "重启扫描器",
								StretchFactor: 1,
								OnClicked:     func() { go ui.launcher.restartScanner(true) },
							},
							PushButton{
								Text:          "导出日志",
								StretchFactor: 1,
								OnClicked:     func() { go ui.launcher.exportLogs(true) },
							},
						},
					},
					CheckBox{
						AssignTo: &ui.keepaliveCB,
						Text:     "智能保活（心跳检测间隔：3 秒）",
						Checked:  true,
						OnClicked: func() {
							ui.launcher.toggleKeepalive(ui.keepaliveCB.Checked())
						},
					},
				},
			},
			GroupBox{
				Title:         "运行日志",
				StretchFactor: 1,
				Layout: VBox{
					Margins: Margins{Left: 10, Top: 8, Right: 10, Bottom: 10},
					Spacing: 4,
				},
				Children: []Widget{
					TextEdit{
						AssignTo:      &ui.logText,
						ReadOnly:      true,
						VScroll:       true,
						StretchFactor: 1,
						MinSize:       Size{Width: 0, Height: 170},
						Font:          Font{Family: "Microsoft YaHei UI", PointSize: 9},
						TextColor:     walk.RGB(30, 41, 59),
					},
				},
			},
			Composite{
				Layout: HBox{MarginsZero: true, Spacing: 8},
				Children: []Widget{
					Label{
						AssignTo:      &ui.statusText,
						Text:          "就绪",
						StretchFactor: 1,
						EllipsisMode:  EllipsisEnd,
						TextColor:     walk.RGB(51, 65, 85),
					},
					Label{
						AssignTo:  &ui.clockText,
						Text:      "--:--:--",
						TextColor: walk.RGB(100, 116, 139),
					},
				},
			},
		},
	}.Create()); err != nil {
		return nil, err
	}
	_ = ui.clockText.SetText(nowBeijing().Format("15:04:05"))

	ui.mw.Closing().Attach(func(canceled *bool, reason walk.CloseReason) {
		if ui.launcher.closing.Load() {
			return
		}
		if !ui.launcher.confirmExit() {
			*canceled = true
		}
	})

	// Center the window on the primary monitor.
	sw := int(win.GetSystemMetrics(win.SM_CXSCREEN))
	sh := int(win.GetSystemMetrics(win.SM_CYSCREEN))
	width, height := 680, 660
	if sw > 0 && sh > 0 {
		x := (sw - width) / 2
		y := (sh - height) / 2
		if x < 0 {
			x = 0
		}
		if y < 0 {
			y = 0
		}
		_ = ui.mw.SetBounds(walk.Rectangle{X: x, Y: y, Width: width, Height: height})
	}
	return ui, nil
}

func (u *LauncherUI) run() {
	if u.mw != nil {
		u.mw.Run()
	}
}

// dispatch runs fn on the walk message-loop goroutine.  It is safe to call
// from background goroutines and from UI event handlers alike.
func (u *LauncherUI) dispatch(fn func()) {
	if u == nil || u.mw == nil {
		return
	}
	u.mw.Synchronize(fn)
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
		if len(u.logLines) > 50 {
			u.logLines = u.logLines[len(u.logLines)-50:]
		}
		if u.logText != nil {
			_ = u.logText.SetText(strings.Join(u.logLines, "\r\n"))
			u.logText.ScrollToCaret()
		}
		if updateStatus && u.statusText != nil {
			status := []rune(message)
			if len(status) > 52 {
				status = append(status[:49], []rune("...")...)
			}
			_ = u.statusText.SetText(string(status))
		}
	})
}

func (u *LauncherUI) setServerStatus(text string, tone statusTone) {
	u.dispatch(func() {
		if u.serverStatus != nil {
			_ = u.serverStatus.SetText("● " + text)
			u.serverStatus.SetTextColor(toneColor(tone))
		}
	})
}

func (u *LauncherUI) setScannerStatus(text string, tone statusTone) {
	u.dispatch(func() {
		if u.scannerStatus != nil {
			_ = u.scannerStatus.SetText("● " + text)
			u.scannerStatus.SetTextColor(toneColor(tone))
		}
	})
}

func (u *LauncherUI) setHeartbeatEnabled(enabled bool) {
	u.dispatch(func() {
		if u.heartbeatStatus == nil {
			return
		}
		if enabled {
			_ = u.heartbeatStatus.SetText("● 已启用")
			u.heartbeatStatus.SetTextColor(toneColor(toneSuccess))
		} else {
			_ = u.heartbeatStatus.SetText("● 已禁用")
			u.heartbeatStatus.SetTextColor(toneColor(toneError))
		}
	})
}

func (u *LauncherUI) setClock(text string) {
	u.dispatch(func() {
		if u.clockText != nil {
			_ = u.clockText.SetText(text)
		}
	})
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
	result := walk.MsgBox(u.mw, "退出", "确定要退出启动器吗？\n\n注意：这将停止所有正在运行的服务。",
		walk.MsgBoxOKCancel|walk.MsgBoxIconQuestion)
	return result == idOK
}

func showNativeError(title, message string) {
	walk.MsgBox(nil, title, message, walk.MsgBoxOK|walk.MsgBoxIconError)
}
