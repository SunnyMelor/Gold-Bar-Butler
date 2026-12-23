package main

import (
	"fmt"
	"math"
	"strings"

	"github.com/lxn/walk"
	"github.com/lxn/win"
)

// The launcher's colours live in launcher_theme.go as two palettes (light and
// dark). launcherView.paint obtains the active palette once per frame and
// passes it to every drawing helper, so toggling the theme repaints the whole
// window - canvas, cards, text, buttons, status tones and log - consistently.

const (
	textLeft   = win.DT_LEFT | win.DT_VCENTER | win.DT_SINGLELINE | win.DT_NOPREFIX
	textCenter = win.DT_CENTER | win.DT_VCENTER | win.DT_SINGLELINE | win.DT_NOPREFIX
	textRight  = win.DT_RIGHT | win.DT_VCENTER | win.DT_SINGLELINE | win.DT_NOPREFIX
)

// themeToggleID is the hit-test id of the header's day/night switch.
const themeToggleID = "theme"

type viewHit struct {
	id     string
	bounds walk.Rectangle
}

type launcherFonts struct {
	brand, brandSub, badge         *walk.Font
	section, meta                  *walk.Font
	cardLabel, cardValue, cardSub  *walk.Font
	button, utilButton, toggle     *walk.Font
	toggleSub, logTitle, log, foot *walk.Font
	logEmpty                       *walk.Font
}

type launcherView struct {
	ui      *LauncherUI
	cw      *walk.CustomWidget
	logo    *walk.Bitmap
	fonts   launcherFonts
	dpi     int
	hover   string
	pressed string
	hits    []viewHit
}

func newLauncherView(ui *LauncherUI, logo *walk.Bitmap) (*launcherView, error) {
	v := &launcherView{ui: ui, logo: logo, dpi: 96}
	fonts := []struct {
		dst   **walk.Font
		size  int
		style walk.FontStyle
		text  string
	}{
		{&v.fonts.brand, 19, walk.FontBold, "brand"},
		{&v.fonts.brandSub, 8, 0, "brand subtitle"},
		{&v.fonts.badge, 8, walk.FontBold, "badge"},
		{&v.fonts.section, 9, walk.FontBold, "section"},
		{&v.fonts.meta, 8, 0, "meta"},
		{&v.fonts.cardLabel, 9, 0, "card label"},
		{&v.fonts.cardValue, 13, walk.FontBold, "card value"},
		{&v.fonts.cardSub, 8, 0, "card subtitle"},
		{&v.fonts.button, 10, walk.FontBold, "button"},
		{&v.fonts.utilButton, 9, walk.FontBold, "utility button"},
		{&v.fonts.toggle, 9, walk.FontBold, "toggle"},
		{&v.fonts.toggleSub, 8, 0, "toggle subtitle"},
		{&v.fonts.logTitle, 10, walk.FontBold, "log title"},
		{&v.fonts.log, 8, 0, "log"},
		{&v.fonts.foot, 8, 0, "footer"},
		{&v.fonts.logEmpty, 9, 0, "empty log"},
	}
	for _, f := range fonts {
		font, err := walk.NewFont("Microsoft YaHei UI", f.size, f.style)
		if err != nil {
			return nil, fmt.Errorf("创建字体 %s 失败: %w", f.text, err)
		}
		*f.dst = font
	}
	return v, nil
}

func (v *launcherView) px(n int) int {
	dpi := v.dpi
	if dpi <= 0 {
		dpi = 96
	}
	return (n*dpi + 48) / 96
}

// theme returns the theme currently selected in the UI model. It is read-only
// from the paint path and defaults to light for a bare view.
func (v *launcherView) theme() launcherThemeID {
	if v.ui != nil {
		return v.ui.theme
	}
	return launcherThemeLight
}

func (v *launcherView) invalidate() {
	if v.cw != nil {
		v.cw.Invalidate()
	}
}

// themeToggleLabel is the header button's label: the theme a click switches
// to. It is a pure function so the day/night wording is easy to assert.
func themeToggleLabel(current launcherThemeID) string {
	if current == launcherThemeDark {
		return "白天"
	}
	return "黑夜"
}

// headerLayout computes the header's right-aligned controls for a given client
// width. The theme switch is always present; the "本地优先 · 离线可用" badge
// sits to its left and is dropped when there is not enough room, so the two
// never overlap the brand block at narrow widths. It is a pure function so
// the 700 px minimum-width layout can be asserted without a real window.
func headerLayout(width, margin, brandX int, px func(int) int) (themeRect, badgeRect walk.Rectangle, showBadge bool) {
	themeW := px(88)
	themeH := px(30)
	themeRect = walk.Rectangle{X: width - margin - themeW, Y: px(24), Width: themeW, Height: themeH}
	badgeW := px(150)
	badgeRect = walk.Rectangle{X: themeRect.X - px(8) - badgeW, Y: px(24), Width: badgeW, Height: px(30)}
	contentW := width - 2*margin
	showBadge = contentW > px(520) && badgeRect.X >= brandX+px(160)
	return themeRect, badgeRect, showBadge
}

func (v *launcherView) paint(canvas *walk.Canvas, _ walk.Rectangle) error {
	// Do not use canvas.BoundsPixels() here: in PaintBuffered mode the canvas
	// is backed by a memory DC, whose HORZRES/VERTRES report the desktop
	// dimensions rather than our widget's size. Query the widget itself.
	// The first layout-time paint can arrive before AssignTo has populated cw.
	if v.cw == nil {
		return nil
	}
	bounds := v.cw.ClientBoundsPixels()
	v.dpi = v.cw.DPI()
	w, h := bounds.Width, bounds.Height
	v.hits = v.hits[:0]
	if w <= 0 || h <= 0 {
		return nil
	}
	pal := paletteFor(v.theme())
	v.fillRect(canvas, walk.Rectangle{X: 0, Y: 0, Width: w, Height: h}, pal.Canvas)

	margin := v.px(26)
	gap := v.px(12)
	contentW := w - 2*margin
	if contentW < v.px(420) {
		margin = v.px(16)
		contentW = w - 2*margin
	}

	// ------------------------------------------------------------------ header
	logoSize := v.px(42)
	logoTop := v.px(19)
	if v.logo != nil {
		_ = canvas.DrawImageStretchedPixels(v.logo, walk.Rectangle{
			X: margin, Y: logoTop, Width: logoSize, Height: logoSize,
		})
	} else {
		v.fillRound(canvas, walk.Rectangle{X: margin, Y: logoTop, Width: logoSize, Height: logoSize}, v.px(10), pal.GoldSoft)
		v.text(canvas, "金", v.fonts.brand, pal.GoldInk, walk.Rectangle{
			X: margin, Y: logoTop, Width: logoSize, Height: logoSize,
		}, textCenter)
	}
	brandX := margin + logoSize + v.px(14)
	v.text(canvas, "金条管家", v.fonts.brand, pal.Ink,
		walk.Rectangle{X: brandX, Y: v.px(15), Width: v.px(280), Height: v.px(34)}, textLeft)
	v.text(canvas, "简洁启动器  ·  v1.5", v.fonts.brandSub, pal.Muted,
		walk.Rectangle{X: brandX + v.px(1), Y: v.px(47), Width: v.px(260), Height: v.px(18)}, textLeft)

	// Theme switch and status badge, both right-aligned in the header. The
	// switch is drawn (and registered as a hit target) before the badge so it
	// stays clickable at every supported width.
	themeRect, badgeRect, showBadge := headerLayout(w, margin, brandX, v.px)
	v.drawThemeToggle(canvas, themeRect, pal)
	if showBadge {
		v.fillRound(canvas, badgeRect, v.px(15), pal.GoldSoft)
		v.roundBorder(canvas, badgeRect, v.px(15), pal.GoldBorder)
		v.fillEllipse(canvas, badgeRect.X+v.px(14), badgeRect.Y+badgeRect.Height/2-v.px(3), v.px(6), v.px(6), pal.Gold)
		v.text(canvas, "本地优先  ·  离线可用", v.fonts.badge, pal.GoldInk,
			walk.Rectangle{X: badgeRect.X + v.px(26), Y: badgeRect.Y, Width: badgeRect.Width - v.px(36), Height: badgeRect.Height}, textLeft)
	}

	// ------------------------------------------------------------ status cards
	sectionY := v.px(88)
	v.text(canvas, "服务状态", v.fonts.section, pal.Ink,
		walk.Rectangle{X: margin, Y: sectionY, Width: v.px(180), Height: v.px(20)}, textLeft)
	v.text(canvas, "每 3 秒自动检测", v.fonts.meta, pal.Muted,
		walk.Rectangle{X: w - margin - v.px(220), Y: sectionY, Width: v.px(220), Height: v.px(20)}, textRight)

	cardTop := v.px(115)
	cardH := v.px(112)
	cardW := (contentW - 2*gap) / 3
	heartbeatText := "已启用"
	heartbeatTone := toneSuccess
	if !v.ui.heartbeat {
		heartbeatText = "已禁用"
		heartbeatTone = toneMuted
	}
	cards := []struct {
		label string
		value string
		sub   string
		tone  statusTone
	}{
		{"Web 面板", v.ui.serverText, fmt.Sprintf("127.0.0.1:%d", v.ui.launcher.port), v.ui.serverTone},
		{"OCR 扫描器", v.ui.scannerText, "F9 快捷识别", v.ui.scannerTone},
		{"智能保活", heartbeatText, "3 秒心跳检测", heartbeatTone},
	}
	for i, card := range cards {
		x := margin + i*(cardW+gap)
		rect := walk.Rectangle{X: x, Y: cardTop, Width: cardW, Height: cardH}
		if i == 2 {
			rect.Width = contentW - 2*(cardW+gap) // absorb integer rounding on the right
		}
		v.drawCard(canvas, rect, v.px(12), pal)
		v.text(canvas, card.label, v.fonts.cardLabel, pal.Muted,
			walk.Rectangle{X: x + v.px(16), Y: cardTop + v.px(13), Width: cardW - v.px(48), Height: v.px(20)}, textLeft)
		ring := v.px(18)
		rx := x + rect.Width - v.px(26) - ring
		ry := cardTop + v.px(14)
		v.fillEllipse(canvas, rx, ry, ring, ring, toneSoftColor(card.tone, pal))
		dot := v.px(7)
		v.fillEllipse(canvas, rx+(ring-dot)/2, ry+(ring-dot)/2, dot, dot, toneColor(card.tone, pal))
		v.text(canvas, card.value, v.fonts.cardValue, pal.Ink,
			walk.Rectangle{X: x + v.px(16), Y: cardTop + v.px(37), Width: rect.Width - v.px(32), Height: v.px(28)}, textLeft)
		v.text(canvas, card.sub, v.fonts.cardSub, pal.Muted,
			walk.Rectangle{X: x + v.px(16), Y: cardTop + v.px(76), Width: rect.Width - v.px(32), Height: v.px(18)}, textLeft)
	}

	// ----------------------------------------------------------- primary actions
	actionTop := cardTop + cardH + v.px(18)
	actionH := v.px(44)
	startW := v.px(174)
	openW := v.px(152)
	startLabel := "一键启动"
	if v.ui.starting {
		startLabel = "正在启动..."
	}
	v.drawButton(canvas, pal, "start", walk.Rectangle{X: margin, Y: actionTop, Width: startW, Height: actionH},
		startLabel, buttonPrimary, !v.ui.starting)
	openLabel := "打开面板"
	if v.ui.opening {
		openLabel = "准备面板..."
	}
	openRect := walk.Rectangle{X: margin + startW + gap, Y: actionTop, Width: openW, Height: actionH}
	v.drawButton(canvas, pal, "open", openRect, openLabel, buttonDark, !v.ui.opening)
	hintX := openRect.X + openRect.Width + v.px(20)
	hintW := w - margin - hintX
	if hintW >= v.px(150) {
		v.text(canvas, "在默认浏览器中打开面板", v.fonts.section, pal.Ink,
			walk.Rectangle{X: hintX, Y: actionTop + v.px(2), Width: hintW, Height: v.px(20)}, textRight)
		v.text(canvas, "自动准备服务，无需手动输入网址", v.fonts.meta, pal.Muted,
			walk.Rectangle{X: hintX, Y: actionTop + v.px(23), Width: hintW, Height: v.px(18)}, textRight)
	}
	// Make the whole action row from the button through the explanatory hint
	// clickable. Users naturally click the "在默认浏览器中打开面板" label, and
	// a missed click there previously gave no feedback at all.
	v.hits = append(v.hits, viewHit{id: "open", bounds: walk.Rectangle{
		X: openRect.X, Y: actionTop, Width: w - margin - openRect.X, Height: actionH,
	}})

	// ---------------------------------------------------------- utility actions
	utilTop := actionTop + actionH + v.px(12)
	utilH := v.px(34)
	stopW := v.px(120)
	restartW := v.px(146)
	exportW := v.px(114)
	ux := margin
	v.drawButton(canvas, pal, "stop", walk.Rectangle{X: ux, Y: utilTop, Width: stopW, Height: utilH},
		"停止服务", buttonDanger, true)
	ux += stopW + v.px(8)
	v.drawButton(canvas, pal, "restart", walk.Rectangle{X: ux, Y: utilTop, Width: restartW, Height: utilH},
		"重启扫描器", buttonOutline, true)
	ux += restartW + v.px(8)
	v.drawButton(canvas, pal, "export", walk.Rectangle{X: ux, Y: utilTop, Width: exportW, Height: utilH},
		"导出日志", buttonOutline, true)

	// --------------------------------------------------------- keepalive switch
	switchW := v.px(42)
	switchH := v.px(24)
	switchX := w - margin - switchW
	switchY := utilTop + (utilH-switchH)/2
	labelW := v.px(142)
	labelX := switchX - v.px(12) - labelW
	hitRect := walk.Rectangle{X: labelX, Y: utilTop - v.px(3), Width: labelW + v.px(12) + switchW, Height: utilH + v.px(6)}
	v.hits = append(v.hits, viewHit{id: "keepalive", bounds: hitRect})
	v.text(canvas, "智能保活", v.fonts.toggle, pal.Ink,
		walk.Rectangle{X: labelX, Y: utilTop + v.px(1), Width: labelW, Height: v.px(17)}, textRight)
	v.text(canvas, "3 秒心跳检测", v.fonts.toggleSub, pal.Muted,
		walk.Rectangle{X: labelX, Y: utilTop + v.px(17), Width: labelW, Height: v.px(16)}, textRight)
	trackColor := pal.SwitchOff
	if v.ui.heartbeat {
		trackColor = pal.Primary
	}
	if v.hover == "keepalive" {
		if v.ui.heartbeat {
			trackColor = pal.PrimaryHover
		} else {
			trackColor = pal.BorderStrong
		}
	}
	v.fillRound(canvas, walk.Rectangle{X: switchX, Y: switchY, Width: switchW, Height: switchH}, switchH/2, trackColor)
	knob := switchH - v.px(6)
	knobX := switchX + v.px(3)
	if v.ui.heartbeat {
		knobX = switchX + switchW - v.px(3) - knob
	}
	knobY := switchY + v.px(3)
	v.fillEllipse(canvas, knobX, knobY+v.px(1), knob, knob, pal.BorderStrong)
	v.fillEllipse(canvas, knobX, knobY, knob, knob, pal.Card)

	// -------------------------------------------------------------- running log
	footerTop := h - v.px(31)
	logTop := utilTop + utilH + v.px(18)
	logBottom := footerTop - v.px(7)
	if logBottom-logTop < v.px(96) {
		logBottom = logTop + v.px(96)
	}
	logH := logBottom - logTop
	logRect := walk.Rectangle{X: margin, Y: logTop, Width: contentW, Height: logH}
	v.drawCard(canvas, logRect, v.px(12), pal)
	headerH := v.px(42)
	v.text(canvas, "运行日志", v.fonts.logTitle, pal.Ink,
		walk.Rectangle{X: margin + v.px(18), Y: logTop + v.px(9), Width: v.px(100), Height: v.px(24)}, textLeft)
	liveRect := walk.Rectangle{X: margin + v.px(92), Y: logTop + v.px(12), Width: v.px(54), Height: v.px(18)}
	v.fillRound(canvas, liveRect, v.px(9), pal.SuccessSoft)
	v.fillEllipse(canvas, liveRect.X+v.px(9), liveRect.Y+liveRect.Height/2-v.px(2), v.px(4), v.px(4), pal.Success)
	v.text(canvas, "实时", v.fonts.meta, pal.Success,
		walk.Rectangle{X: liveRect.X + v.px(17), Y: liveRect.Y, Width: liveRect.Width - v.px(20), Height: liveRect.Height}, textLeft)
	v.text(canvas, v.ui.clock, v.fonts.meta, pal.Muted,
		walk.Rectangle{X: margin + contentW - v.px(150), Y: logTop + v.px(9), Width: v.px(132), Height: v.px(24)}, textRight)
	v.fillRect(canvas, walk.Rectangle{X: margin + 1, Y: logTop + headerH, Width: contentW - 2, Height: 1}, pal.Border)

	contentTop := logTop + headerH + v.px(10)
	contentBottom := logTop + logH - v.px(11)
	lineH := v.px(19)
	maxLines := (contentBottom - contentTop) / lineH
	if maxLines < 1 {
		maxLines = 1
	}
	lines := v.ui.logLines
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	if len(lines) == 0 {
		v.text(canvas, "暂无运行日志，点击「一键启动」开始。", v.fonts.logEmpty, pal.Muted,
			walk.Rectangle{X: margin + v.px(18), Y: contentTop, Width: contentW - v.px(36), Height: lineH}, textLeft)
	} else {
		for i, line := range lines {
			line = strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(line))
			v.text(canvas, line, v.fonts.log, logLineColor(line, pal),
				walk.Rectangle{X: margin + v.px(18), Y: contentTop + i*lineH, Width: contentW - v.px(36), Height: lineH}, textLeft)
		}
	}

	// ------------------------------------------------------------------ footer
	statusTone := toneMuted
	if v.ui.serverTone == toneError || v.ui.scannerTone == toneError {
		statusTone = toneError
	} else if v.ui.serverTone == toneSuccess && v.ui.scannerTone == toneSuccess {
		statusTone = toneSuccess
	} else if v.ui.serverTone == toneWarning || v.ui.scannerTone == toneWarning {
		statusTone = toneWarning
	}
	dot := v.px(6)
	v.fillEllipse(canvas, margin+v.px(3), footerTop+(v.px(24)-dot)/2, dot, dot, toneColor(statusTone, pal))
	status := strings.TrimSpace(v.ui.statusText)
	if status == "" {
		status = "就绪"
	}
	v.text(canvas, status, v.fonts.foot, pal.Muted,
		walk.Rectangle{X: margin + v.px(16), Y: footerTop, Width: contentW - v.px(310), Height: v.px(24)}, textLeft)
	v.text(canvas, "v1.5  ·  所有数据仅保存在本机", v.fonts.foot, pal.Muted,
		walk.Rectangle{X: w - margin - v.px(270), Y: footerTop, Width: v.px(270), Height: v.px(24)}, textRight)

	return nil
}

// drawThemeToggle paints the header's day/night switch: a moon when the
// launcher is light (click -> dark) and a sun when it is dark (click -> light),
// each followed by the name of the theme the click selects. The button
// registers its own hit target on every paint, so mouse hover/press feedback
// and clicks follow the same walk-based hit testing as the other controls.
func (v *launcherView) drawThemeToggle(canvas *walk.Canvas, rect walk.Rectangle, pal launcherPalette) {
	hot := v.hover == themeToggleID
	down := hot && v.pressed == themeToggleID
	fill, border, ink := pal.Card, pal.Border, pal.Muted
	if hot {
		fill, border, ink = pal.Hover, pal.BorderStrong, pal.Ink
	}
	if down {
		fill, ink = pal.Down, pal.Ink
	}
	radius := rect.Height / 2
	v.fillRound(canvas, rect, radius, fill)
	v.roundBorder(canvas, rect, radius, border)

	theme := v.theme()
	iconSize := v.px(14)
	iconX := rect.X + v.px(13)
	iconY := rect.Y + (rect.Height-iconSize)/2
	if theme == launcherThemeDark {
		v.drawSunIcon(canvas, iconX, iconY, iconSize, pal.Primary)
	} else {
		v.drawMoonIcon(canvas, iconX, iconY, iconSize, pal.Primary, fill)
	}
	labelX := iconX + iconSize + v.px(6)
	v.text(canvas, themeToggleLabel(theme), v.fonts.toggle, ink,
		walk.Rectangle{X: labelX, Y: rect.Y, Width: rect.X + rect.Width - v.px(10) - labelX, Height: rect.Height}, textLeft)
	v.hits = append(v.hits, viewHit{id: themeToggleID, bounds: rect})
}

// drawMoonIcon draws a crescent from two GDI ellipses: a filled disc and a
// background-coloured disc cutting into its upper right. Drawing the icon
// with primitives avoids depending on the UI font carrying the U+263E glyph.
func (v *launcherView) drawMoonIcon(canvas *walk.Canvas, x, y, size int, color, cutout walk.Color) {
	if size <= 0 {
		return
	}
	v.fillEllipse(canvas, x, y, size, size, color)
	cut := (size*13 + 7) / 14
	v.fillEllipse(canvas, x+size*3/14, y-size/7, cut, cut, cutout)
}

// drawSunIcon draws a small filled sun: a central disc plus eight ray dots.
func (v *launcherView) drawSunIcon(canvas *walk.Canvas, x, y, size int, color walk.Color) {
	if size <= 0 {
		return
	}
	core := size * 6 / 10
	if core < 2 {
		core = 2
	}
	v.fillEllipse(canvas, x+(size-core)/2, y+(size-core)/2, core, core, color)
	dot := v.px(2)
	if dot < 2 {
		dot = 2
	}
	cx, cy := float64(x+size/2), float64(y+size/2)
	radius := float64(size)/2 - float64(dot)/2
	for i := 0; i < 8; i++ {
		angle := float64(i) * math.Pi / 4
		px := int(math.Round(cx+radius*math.Cos(angle))) - dot/2
		py := int(math.Round(cy+radius*math.Sin(angle))) - dot/2
		v.fillEllipse(canvas, px, py, dot, dot, color)
	}
}

type buttonKind int

const (
	buttonPrimary buttonKind = iota
	buttonDark
	buttonOutline
	buttonDanger
)

func (v *launcherView) drawButton(canvas *walk.Canvas, pal launcherPalette, id string, rect walk.Rectangle, label string, kind buttonKind, enabled bool) {
	hot := enabled && v.hover == id
	down := hot && v.pressed == id
	fill, border, ink := pal.Card, pal.Border, pal.Ink
	switch kind {
	case buttonPrimary:
		fill, border, ink = pal.Primary, pal.Primary, pal.OnPrimary
		if hot {
			fill, border = pal.PrimaryHover, pal.PrimaryHover
		}
		if down {
			fill, border = pal.PrimaryDown, pal.PrimaryDown
		}
	case buttonDark:
		fill, border, ink = pal.DarkAction, pal.DarkAction, pal.OnDarkAction
		if hot {
			fill, border = pal.DarkActionHover, pal.DarkActionHover
		}
		if down {
			fill, border = pal.DarkActionDown, pal.DarkActionDown
		}
	case buttonOutline:
		if hot {
			fill, border = pal.Hover, pal.BorderStrong
		}
		if down {
			fill = pal.Down
		}
	case buttonDanger:
		border, ink = pal.ErrorBorder, pal.ErrorInk
		if hot {
			fill, border = pal.ErrorHover, pal.ErrorBorder
		}
		if down {
			fill = pal.ErrorSoft
		}
	}
	if !enabled {
		fill, border, ink = pal.DisabledFill, pal.DisabledFill, pal.OnDisabledFill
		if kind == buttonOutline || kind == buttonDanger {
			fill, border, ink = pal.MutedSoft, pal.Border, pal.DisabledInk
		}
	}
	radius := v.px(10)
	if kind == buttonOutline || kind == buttonDanger {
		radius = v.px(9)
	}
	v.fillRound(canvas, rect, radius, fill)
	if kind == buttonOutline || kind == buttonDanger || enabled && (kind == buttonPrimary || kind == buttonDark) {
		v.roundBorder(canvas, rect, radius, border)
	}
	font := v.fonts.button
	if kind == buttonOutline || kind == buttonDanger {
		font = v.fonts.utilButton
	}
	v.text(canvas, label, font, ink, rect, textCenter)
	if enabled {
		v.hits = append(v.hits, viewHit{id: id, bounds: rect})
	}
}

func (v *launcherView) drawCard(canvas *walk.Canvas, rect walk.Rectangle, radius int, pal launcherPalette) {
	// A one-pixel lower edge gives the flat surface a little depth without
	// the heavy drop shadows of the old launcher.
	shadow := rect
	shadow.Y += v.px(2)
	shadow.Height = rect.Height
	v.fillRound(canvas, shadow, radius, pal.Shadow)
	v.fillRound(canvas, rect, radius, pal.Card)
	v.roundBorder(canvas, rect, radius, pal.Border)
}

func (v *launcherView) hitAt(x, y int) string {
	for i := len(v.hits) - 1; i >= 0; i-- {
		r := v.hits[i].bounds
		if x >= r.X && x < r.X+r.Width && y >= r.Y && y < r.Y+r.Height {
			return v.hits[i].id
		}
	}
	return ""
}

func (v *launcherView) onMouseMove(x, y int, _ walk.MouseButton) {
	id := v.hitAt(x, y)
	if id == v.hover {
		return
	}
	v.hover = id
	if v.cw != nil {
		if id == "" {
			v.cw.SetCursor(walk.CursorArrow())
		} else {
			v.cw.SetCursor(walk.CursorHand())
		}
		v.cw.Invalidate()
	}
}

func (v *launcherView) onMouseDown(x, y int, button walk.MouseButton) {
	if button != walk.LeftButton {
		return
	}
	if id := v.hitAt(x, y); id != "" {
		v.pressed = id
		v.invalidate()
	}
}

func (v *launcherView) onMouseUp(x, y int, button walk.MouseButton) {
	if button != walk.LeftButton {
		return
	}
	pressed := v.pressed
	v.pressed = ""
	v.hover = v.hitAt(x, y)
	if pressed != "" && pressed == v.hover {
		v.ui.performAction(pressed)
	}
	v.invalidate()
}

func (v *launcherView) fillRect(canvas *walk.Canvas, rect walk.Rectangle, color walk.Color) {
	brush, err := walk.NewSolidColorBrush(color)
	if err != nil {
		return
	}
	defer brush.Dispose()
	_ = canvas.FillRectanglePixels(brush, rect)
}

func (v *launcherView) fillRound(canvas *walk.Canvas, rect walk.Rectangle, radius int, color walk.Color) {
	if radius < 0 {
		radius = 0
	}
	if radius*2 > rect.Width {
		radius = rect.Width / 2
	}
	if radius*2 > rect.Height {
		radius = rect.Height / 2
	}
	brush, err := walk.NewSolidColorBrush(color)
	if err != nil {
		return
	}
	defer brush.Dispose()
	_ = canvas.FillRoundedRectanglePixels(brush, rect, walk.Size{Width: radius * 2, Height: radius * 2})
}

func (v *launcherView) roundBorder(canvas *walk.Canvas, rect walk.Rectangle, radius int, color walk.Color) {
	if radius*2 > rect.Width {
		radius = rect.Width / 2
	}
	if radius*2 > rect.Height {
		radius = rect.Height / 2
	}
	pen, err := walk.NewCosmeticPen(walk.PenSolid, color)
	if err != nil {
		return
	}
	defer pen.Dispose()
	_ = canvas.DrawRoundedRectanglePixels(pen, rect, walk.Size{Width: radius * 2, Height: radius * 2})
}

func (v *launcherView) fillEllipse(canvas *walk.Canvas, x, y, w, h int, color walk.Color) {
	if w <= 0 || h <= 0 {
		return
	}
	brush, err := walk.NewSolidColorBrush(color)
	if err != nil {
		return
	}
	defer brush.Dispose()
	_ = canvas.FillEllipsePixels(brush, walk.Rectangle{X: x, Y: y, Width: w, Height: h})
}

func (v *launcherView) text(canvas *walk.Canvas, s string, font *walk.Font, color walk.Color, rect walk.Rectangle, align uint32) {
	if s == "" || rect.Width <= 0 || rect.Height <= 0 || font == nil {
		return
	}
	format := walk.DrawTextFormat(align) | walk.DrawTextFormat(win.DT_END_ELLIPSIS)
	_ = canvas.DrawTextPixels(s, font, color, rect, format)
}

// logLineColor returns the semantic colour of one log line within pal. Error
// and warning tones stay recognisable in both themes.
func logLineColor(line string, pal launcherPalette) walk.Color {
	switch {
	case strings.Contains(line, "失败"), strings.Contains(line, "错误"), strings.Contains(line, "无法"):
		return pal.Error
	case strings.Contains(line, "警告"), strings.Contains(line, "占用"), strings.Contains(line, "请确认"):
		return pal.Warning
	case strings.Contains(line, "[Server]"):
		return pal.LogServer
	default:
		return pal.LogNormal
	}
}
