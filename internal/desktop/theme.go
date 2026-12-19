package desktop

import (
	"fmt"
	"time"

	"gemini-bridge/internal/bridge"

	"github.com/egoist/mygo/ui"
)

// Obsidian Slate + Luminous Cyan + Violet Security + Emerald/Amber Semantic Palette
var (
	colCanvas       = ui.Hex("#090c12")
	colRail         = ui.Hex("#0c1119")
	colHeader       = ui.Hex("#0e131d")
	colSurface      = ui.Hex("#121925")
	colSurfaceHover = ui.Hex("#192335")
	colSurfaceSel   = ui.Hex("#14263d")
	colElevated     = ui.Hex("#172031")
	colCodeBg       = ui.Hex("#0a0e16")
	colCodeHeader   = ui.Hex("#111825")

	colBorder       = ui.Hex("#1c2637")
	colBorderStrong = ui.Hex("#2b3a52")
	colDivider      = ui.Hex("#162030")

	colTextPrimary = ui.Hex("#f1f5f9")
	colTextBody    = ui.Hex("#cbd5e1")
	colTextSec     = ui.Hex("#94a3b8")
	colTextMuted   = ui.Hex("#64748b")

	colAccent       = ui.Hex("#38bdf8")
	colAccentSolid  = ui.Hex("#0ea5e9")
	colAccentHover  = ui.Hex("#0284c7")
	colAccentBg     = ui.Hex("#0c2135")
	colAccentBorder = ui.Hex("#1e4b73")

	colViolet       = ui.Hex("#c4b5fd")
	colVioletBright = ui.Hex("#a78bfa")
	colVioletSolid  = ui.Hex("#7c3aed")
	colVioletBg     = ui.Hex("#1a1430")
	colVioletBorder = ui.Hex("#4a2d84")

	colEmerald      = ui.Hex("#34d399")
	colEmeraldSolid = ui.Hex("#10b981")
	colEmeraldText  = ui.Hex("#a7f3d0")
	colEmeraldBg    = ui.Hex("#0a251c")
	colEmeraldBord  = ui.Hex("#14533c")

	colAmber       = ui.Hex("#fbbf24")
	colAmberText   = ui.Hex("#fde68a")
	colAmberBg     = ui.Hex("#271c0b")
	colAmberBorder = ui.Hex("#614312")

	colOrange     = ui.Hex("#fb923c")
	colOrangeText = ui.Hex("#fed7aa")
	colOrangeBg   = ui.Hex("#2a180c")

	colDanger       = ui.Hex("#fb7185")
	colDangerSolid  = ui.Hex("#e11d48")
	colDangerText   = ui.Hex("#fecdd3")
	colDangerDim    = ui.Hex("#f4a3b4")
	colDangerBg     = ui.Hex("#29121a")
	colDangerChip   = ui.Hex("#4a1424")
	colDangerBorder = ui.Hex("#6e1d34")

	colTealText   = ui.Hex("#5eead4")
	colTealBg     = ui.Hex("#0e282a")
	colTealBorder = ui.Hex("#1a4d50")
)

// Shared transitions keep hover / selection changes smooth without feeling slow.
var (
	hoverTransition = ui.ElementTransition{
		Colors:   true,
		Shadows:  true,
		Duration: 130 * time.Millisecond,
	}
	cardTransition = ui.ElementTransition{
		Colors:   true,
		Shadows:  true,
		Duration: 170 * time.Millisecond,
		Enter:    &ui.Motion{Y: 10},
		Exit:     &ui.Motion{Y: -6},
	}
	modalTransition = ui.ElementTransition{
		Duration: 150 * time.Millisecond,
		Enter:    &ui.Motion{Y: 8, Scale: 0.97},
		Exit:     &ui.Motion{Y: 6, Scale: 0.98},
	}
)

func buildAppTheme() *ui.Theme {
	t := ui.DarkTheme()
	t.Background = colCanvas
	t.Surface = colSurface
	t.SurfaceHover = colSurfaceHover
	t.SurfacePressed = colSurfaceSel
	t.Border = colBorderStrong
	t.Text = colTextPrimary
	t.TextMuted = colTextMuted
	t.Accent = colAccentSolid
	t.AccentHover = colAccent
	t.AccentPressed = colAccentHover
	t.AccentText = ui.Hex("#ffffff")
	t.InactiveAccent = colAccentBorder
	t.Danger = colDangerSolid
	t.Warning = colAmber
	t.Success = colEmeraldSolid
	t.Selection = ui.RGBA(56, 189, 248, 0.28)
	t.Focus = colAccent
	t.Radius = 8
	t.Spacing = 4
	t.FontSize = 13
	t.Scrollbar = ui.RGBA(148, 163, 184, 0.24)
	t.ScrollbarWidth = 8
	t.ScrollbarStyle = ui.ScrollbarStyle{
		TrackWidth: 12,
		ThumbWidth: 6,
		Radius:     3,
		MinLength:  32,
		Thumb:      ui.RGBA(148, 163, 184, 0.22),
		Hover:      ui.RGBA(148, 163, 184, 0.42),
		Active:     ui.RGBA(148, 163, 184, 0.58),
	}
	t.Inverse = colElevated
	t.InverseText = colTextPrimary
	t.TooltipDelay = 350 * time.Millisecond
	return t
}

// jobBadgeStyle maps every job status to its pill label and colors.
func jobBadgeStyle(status string) (label string, bg, fg, dot ui.Color) {
	switch status {
	case bridge.StatusPendingReview:
		return "待审批", colAmberBg, colAmberText, colAmber
	case bridge.StatusQueued:
		return "排队中", colVioletBg, colViolet, colVioletBright
	case bridge.StatusRunning:
		return "运行中", colAccentBg, ui.Hex("#bae6fd"), colAccent
	case bridge.StatusCompleted:
		return "已完成", colEmeraldBg, colEmeraldText, colEmerald
	case bridge.StatusFailed:
		return "失败", colDangerBg, colDangerText, colDanger
	case bridge.StatusTimeout:
		return "超时", colOrangeBg, colOrangeText, colOrange
	case bridge.StatusRejected:
		return "已拒绝", colDangerBg, colDangerText, colDanger
	case bridge.StatusCancelled:
		return "已取消", colSurface, colTextSec, colTextMuted
	case bridge.StatusExpired:
		return "已过期", colSurface, colTextSec, colTextMuted
	default:
		return status, colSurface, colTextSec, colTextMuted
	}
}

func jobStripeColor(status string) ui.Color {
	switch status {
	case bridge.StatusPendingReview:
		return colAmber
	case bridge.StatusQueued:
		return colVioletBright
	case bridge.StatusRunning:
		return colAccent
	case bridge.StatusCompleted:
		return colEmerald
	case bridge.StatusTimeout:
		return colOrange
	case bridge.StatusRejected, bridge.StatusFailed:
		return colDanger
	default:
		return colTextMuted
	}
}

// statusPillIcon is a status pill carrying an icon (or a dot when no icon is
// given) plus its text, so a state never relies on colour alone.
func statusPillIcon(c *ui.Context, icon *ui.SVG, label string, bg, fg, dot ui.Color) {
	ui.Row(c).
		AlignItems(ui.Center).
		Gap(5).
		Padding(3, 8).
		Radius(999).
		Background(bg).
		Border(1, dot.Alpha(0.32)).
		Children(func() {
			if icon != nil {
				ic := ui.Icon(c, icon).Size(11, 11).TextColor(dot)
				if label == "运行中" {
					ic.Opacity(0.45 + 0.55*ic.Loop("pulse", 1100*time.Millisecond, ui.Bounce(ui.EaseInOut)))
				}
			} else {
				d := ui.Box(c).Size(6, 6).Radius(999).Background(dot)
				if label == "运行中" {
					d.Opacity(0.45 + 0.55*d.Loop("pulse", 1100*time.Millisecond, ui.Bounce(ui.EaseInOut)))
				}
			}
			ui.Text(c, label).FontSize(10.5).FontWeight(600).TextColor(fg).SingleLine()
		})
}

// jobStatusIcon gives every job status a distinct glyph.
func jobStatusIcon(status string) *ui.SVG {
	switch status {
	case bridge.StatusPendingReview:
		return icoClock
	case bridge.StatusQueued:
		return icoLayers
	case bridge.StatusRunning:
		return icoPlay
	case bridge.StatusCompleted:
		return icoCheck
	case bridge.StatusFailed:
		return icoAlert
	case bridge.StatusTimeout:
		return icoClock
	case bridge.StatusRejected:
		return icoBan
	case bridge.StatusCancelled:
		return icoBan
	case bridge.StatusExpired:
		return icoClock
	default:
		return nil
	}
}

func jobStatusPill(c *ui.Context, status string) {
	label, bg, fg, dot := jobBadgeStyle(status)
	statusPillIcon(c, jobStatusIcon(status), label, bg, fg, dot)
}

func tinyBadge(c *ui.Context, label string, bg, fg ui.Color) {
	ui.Box(c).Padding(1, 7).Radius(999).Background(bg).Children(func() {
		ui.Text(c, label).FontSize(9.5).FontWeight(700).TextColor(fg).SingleLine()
	})
}

func sessionTag(c *ui.Context, session string) {
	if session == "" {
		return
	}
	ui.Row(c).
		AlignItems(ui.Center).
		Padding(2, 7).
		Radius(5).
		Background(colTealBg).
		Border(1, colTealBorder).
		Children(func() {
			ui.Text(c, session).FontSize(10.5).Font("monospace").TextColor(colTealText).SingleLine()
		})
}

func kbd(c *ui.Context, mods ui.Modifiers, key ui.Key) {
	label := ui.ShortcutText(mods, key)
	if label == "" {
		return
	}
	ui.Box(c).
		Padding(1, 5).
		Radius(4).
		Background(colCodeBg).
		Border(1, colBorder).
		Children(func() {
			ui.Text(c, label).FontSize(9.5).Font("monospace").TextColor(colTextMuted).SingleLine()
		})
}

type pillBtnStyle struct {
	bg         ui.Color
	bgHover    ui.Color
	bgPressed  ui.Color
	border     ui.Color
	fg         ui.Color
	padV, padH float32
	radius     float32
	fontSize   float32
	iconSize   float32
}

func ghostBtnStyle() pillBtnStyle {
	return pillBtnStyle{
		bg:        colSurface,
		bgHover:   colSurfaceHover,
		bgPressed: colSurfaceSel,
		border:    colBorderStrong,
		fg:        colTextBody,
		padV:      6,
		padH:      11,
		radius:    8,
		fontSize:  12,
		iconSize:  13,
	}
}

func primaryBtnStyle() pillBtnStyle {
	return pillBtnStyle{
		bg:        colAccentSolid,
		bgHover:   colAccent,
		bgPressed: colAccentHover,
		border:    colAccent,
		fg:        ui.Hex("#ffffff"),
		padV:      6,
		padH:      12,
		radius:    8,
		fontSize:  12,
		iconSize:  13,
	}
}

func emeraldBtnStyle() pillBtnStyle {
	return pillBtnStyle{
		bg:        colEmeraldSolid,
		bgHover:   colEmerald,
		bgPressed: ui.Hex("#059669"),
		border:    colEmerald,
		fg:        ui.Hex("#042318"),
		padV:      7,
		padH:      14,
		radius:    8,
		fontSize:  12,
		iconSize:  13,
	}
}

func dangerBtnStyle() pillBtnStyle {
	return pillBtnStyle{
		bg:        colDangerBg,
		bgHover:   ui.Hex("#3d1624"),
		bgPressed: ui.Hex("#4a1a2b"),
		border:    colDangerBorder,
		fg:        colDangerText,
		padV:      7,
		padH:      13,
		radius:    8,
		fontSize:  12,
		iconSize:  13,
	}
}

func violetBtnStyle() pillBtnStyle {
	return pillBtnStyle{
		bg:        colVioletBg,
		bgHover:   ui.Hex("#251b43"),
		bgPressed: ui.Hex("#2e2254"),
		border:    colVioletBorder,
		fg:        colViolet,
		padV:      6,
		padH:      11,
		radius:    8,
		fontSize:  12,
		iconSize:  13,
	}
}

func amberBtnStyle() pillBtnStyle {
	return pillBtnStyle{
		bg:        colAmberBg,
		bgHover:   ui.Hex("#33250e"),
		bgPressed: ui.Hex("#3f2d11"),
		border:    colAmberBorder,
		fg:        colAmberText,
		padV:      6,
		padH:      11,
		radius:    8,
		fontSize:  12,
		iconSize:  13,
	}
}

func iconActionBtn(c *ui.Context, key string, icon *ui.SVG, label string, st pillBtnStyle, tooltip string, onClick func()) {
	actionBtn(c, key, icon, label, st, tooltip, false, false, onClick)
}

func actionBtn(c *ui.Context, key string, icon *ui.SVG, label string, st pillBtnStyle, tooltip string, disabled, busy bool, onClick func()) {
	btn := ui.ButtonBase(c.Key(key)).
		Row().
		MinHeight(32).
		AlignItems(ui.Center).
		Justify(ui.Center).
		Gap(6).
		Padding(st.padV, st.padH).
		Radius(st.radius).
		Background(st.bg).
		Border(1, st.border).
		Cursor(ui.CursorPointer).
		Label(defaultStr(label, tooltip))
	if tooltip != "" {
		btn.Tooltip(tooltip)
	}
	switch {
	case disabled:
		btn.Opacity(0.5).Disabled(true)
	case btn.Pressed():
		btn.Background(st.bgPressed)
	case btn.Hovered():
		btn.Background(st.bgHover)
	}
	if !disabled {
		btn.Transition(hoverTransition)
	}
	btn.Children(func() {
		if busy {
			ui.Spinner(c).Size(st.iconSize, st.iconSize).TextColor(st.fg)
		} else if icon != nil {
			ui.Icon(c, icon).Size(st.iconSize, st.iconSize).TextColor(st.fg)
		}
		if label != "" {
			ui.Text(c, label).FontSize(st.fontSize).FontWeight(600).TextColor(st.fg).SingleLine()
		}
	})
	if !disabled && onClick != nil {
		btn.OnClick(onClick)
	}
}

func miniIconBtn(c *ui.Context, key string, icon *ui.SVG, label string, fg ui.Color, tooltip string, onClick func()) {
	miniBtn(c, key, icon, label, fg, tooltip, false, false, onClick)
}

func miniBtn(c *ui.Context, key string, icon *ui.SVG, label string, fg ui.Color, tooltip string, disabled, busy bool, onClick func()) {
	btn := ui.ButtonBase(c.Key(key)).
		Row().
		AlignItems(ui.Center).
		Gap(4).
		Padding(4, 8).
		Radius(6).
		Background(colSurface).
		Border(1, colBorder).
		Cursor(ui.CursorPointer).
		Label(defaultStr(label, tooltip))
	if tooltip != "" {
		btn.Tooltip(tooltip)
	}
	switch {
	case disabled:
		btn.Opacity(0.5).Disabled(true)
	case btn.Pressed():
		btn.Background(colSurfaceSel).BorderColor(colAccentBorder)
	case btn.Hovered():
		btn.Background(colSurfaceHover).BorderColor(colBorderStrong)
	}
	if !disabled {
		btn.Transition(hoverTransition)
	}
	btn.Children(func() {
		if busy {
			ui.Spinner(c).Size(12, 12).TextColor(fg)
		} else if icon != nil {
			ui.Icon(c, icon).Size(12, 12).TextColor(fg)
		}
		if label != "" {
			ui.Text(c, label).FontSize(11).FontWeight(500).TextColor(fg).SingleLine()
		}
	})
	if !disabled && onClick != nil {
		btn.OnClick(onClick)
	}
}

// squareIconBtn is an icon-only button used in headers.
func squareIconBtn(c *ui.Context, key string, icon *ui.SVG, label, tooltip string, fg ui.Color, onClick func()) {
	btn := ui.ButtonBase(c.Key(key)).
		Size(32, 32).
		Radius(8).
		AlignItems(ui.Center).
		Justify(ui.Center).
		Background(colSurface).
		Border(1, colBorderStrong).
		Label(label).
		Cursor(ui.CursorPointer)
	if tooltip != "" {
		btn.Tooltip(tooltip)
	}
	switch {
	case btn.Pressed():
		btn.Background(colSurfaceSel).BorderColor(colAccent)
	case btn.Hovered():
		btn.Background(colSurfaceHover).BorderColor(colAccentBorder)
	}
	btn.Transition(hoverTransition)
	btn.Children(func() {
		ui.Icon(c, icon).Size(14, 14).TextColor(fg)
	}).OnClick(onClick)
}

func metaChip(c *ui.Context, key, label, val string, accent ui.Color, onCopy func()) {
	chip := ui.Row(c.Key(key)).
		AlignItems(ui.Center).
		Gap(6).
		Padding(4, 9).
		Radius(6).
		Background(colCodeBg).
		Border(1, colBorder).
		MaxWidthPercent(100).
		Shrink(1).
		MinWidth(0)
	if onCopy != nil {
		chip.Cursor(ui.CursorPointer).Tooltip("点击复制 " + label).Label("复制 " + label)
		if chip.Hovered() {
			chip.BorderColor(colBorderStrong).Background(colSurfaceHover)
		}
		chip.Transition(hoverTransition)
	}
	chip.Children(func() {
		ui.Text(c, label).FontSize(10).FontWeight(600).TextColor(colTextMuted).SingleLine()
		valText := ui.Text(c, val).FontSize(11.5).Font("monospace").TextColor(accent).
			SingleLine().TruncateMiddle().Shrink(1).MinWidth(0)
		if valText.Truncated() {
			valText.Tooltip(val)
		}
	})
	if onCopy != nil {
		chip.OnClick(onCopy)
	}
}

func sectionLabel(c *ui.Context, title string, rightText string) {
	ui.Row(c).AlignItems(ui.Center).Padding(0, 4).Children(func() {
		ui.Text(c, title).FontSize(10.5).FontWeight(700).LetterSpacing(0.6).TextColor(colTextMuted).SingleLine()
		ui.Box(c).Grow(1)
		if rightText != "" {
			ui.Text(c, rightText).FontSize(10.5).Font("monospace").TextColor(colTextMuted).SingleLine()
		}
	})
}

func codeBlockCard(c *ui.Context, key, title, subtitle, body string, dotColor, borderColor, bodyBg, bodyColor ui.Color, maxHeight float32, onCopy func()) {
	if maxHeight <= 0 {
		maxHeight = 240
	}
	ui.Column(c.Key(key)).
		Radius(10).
		Background(bodyBg).
		Border(1, borderColor).
		Clip().
		Children(func() {
			ui.Row(c).
				Padding(8, 12).
				Gap(8).
				AlignItems(ui.Center).
				Background(colCodeHeader).
				BorderWidth(0, 0, 1, 0).
				BorderColor(borderColor).
				Children(func() {
					ui.Box(c).Size(7, 7).Radius(999).Background(dotColor)
					ui.Text(c, title).FontSize(11).FontWeight(700).TextColor(dotColor).SingleLine()
					if subtitle != "" {
						ui.Text(c, subtitle).FontSize(10.5).Font("monospace").TextColor(colTextMuted).SingleLine()
					}
					ui.Box(c).Grow(1)
					if onCopy != nil {
						miniIconBtn(c, key+"-copy", icoCopy, "复制", colTextSec, "复制到剪贴板", onCopy)
					}
				})
			ui.Scroll(c.Key(key+"-body")).
				MaxHeight(maxHeight).
				Padding(12, 14).
				Children(func() {
					ui.Text(c, body).FontSize(12).LineHeight(1.45).Font("monospace").TextColor(bodyColor).Selectable()
				})
		})
}

// ── Policy tri-state control ───────────────────────────────────────────

func policyIndex(p string) int {
	switch p {
	case bridge.PolicyAllow:
		return 0
	case bridge.PolicyReview:
		return 1
	default:
		return 2
	}
}

func policyLabel(p string) string {
	switch p {
	case bridge.PolicyAllow:
		return "Allow"
	case bridge.PolicyReview:
		return "Review"
	default:
		return "Deny"
	}
}

// policyVisual is how one policy state looks in the tri-state control:
// emerald for Allow, amber for Review, neutral slate for Deny.
type policyVisual struct {
	icon   *ui.SVG
	label  string
	tip    string
	bg     ui.Color
	border ui.Color
	fg     ui.Color
	accent ui.Color
}

func policyVisualFor(p string) policyVisual {
	switch p {
	case bridge.PolicyAllow:
		return policyVisual{icoCheck, "Allow", "直接放行", colEmeraldBg, colEmeraldBord, colEmeraldText, colEmerald}
	case bridge.PolicyReview:
		return policyVisual{icoClock, "Review", "需要人工审批", colAmberBg, colAmberBorder, colAmberText, colAmber}
	default:
		return policyVisual{icoBan, "Deny", "拒绝（默认）", colSurfaceHover, colBorderStrong, colTextPrimary, colTextSec}
	}
}

// policyControl renders the unified Allow / Review / Deny segmented control.
// The selected segment takes the semantic colour of its state, so the
// current policy reads at a glance; every segment carries an icon and a label.
func policyControl(c *ui.Context, key, current string, disabled bool, onPick func(string)) {
	currentIdx := policyIndex(current)
	ui.Row(c.Key(key)).
		AlignItems(ui.Center).
		Gap(2).
		Padding(2).
		Radius(8).
		Background(colCodeBg).
		Border(1, colBorder).
		Children(func() {
			for i, p := range []string{bridge.PolicyAllow, bridge.PolicyReview, bridge.PolicyDeny} {
				i, p := i, p
				v := policyVisualFor(p)
				active := i == currentIdx
				btn := ui.ButtonBase(c.Key(fmt.Sprintf("%s-%d", key, i))).
					Row().
					AlignItems(ui.Center).
					Justify(ui.Center).
					Gap(4).
					Padding(4, 8).
					Radius(6).
					Background(ui.Transparent).
					Border(1, ui.Transparent).
					Cursor(ui.CursorPointer).
					Label(fmt.Sprintf("执行策略 %s（%s）", v.label, v.tip))
				if active {
					btn.Background(v.bg).BorderColor(v.border)
				}
				if disabled {
					btn.Opacity(0.5).Disabled(true)
				} else {
					if btn.Pressed() {
						btn.Background(v.bg)
					} else if btn.Hovered() && !active {
						btn.Background(colSurface)
					}
					btn.Transition(hoverTransition)
				}
				btn.Children(func() {
					iconCol := colTextMuted
					fg := colTextMuted
					weight := 500
					if active {
						iconCol, fg, weight = v.accent, v.fg, 700
					}
					ui.Icon(c, v.icon).Size(11, 11).TextColor(iconCol)
					ui.Text(c, v.label).FontSize(10.5).FontWeight(weight).TextColor(fg).SingleLine()
				})
				if !disabled && !active && onPick != nil {
					btn.OnClick(func() { onPick(p) })
				}
			}
		})
}

func emptyState(c *ui.Context, icon *ui.SVG, title, sub string, actionLabel string, onAction func()) {
	ui.Column(c).
		Padding(32, 20).
		Gap(8).
		Radius(12).
		Background(colSurface).
		Border(1, colBorder).
		AlignItems(ui.Center).
		Children(func() {
			if icon != nil {
				ui.Icon(c, icon).Size(26, 26).TextColor(colTextMuted)
			}
			ui.Text(c, title).FontSize(13).FontWeight(600).TextColor(colTextBody)
			if sub != "" {
				ui.Text(c, sub).FontSize(11.5).TextColor(colTextMuted).TextAlign(ui.Center)
			}
			if actionLabel != "" && onAction != nil {
				ui.Box(c).Height(6)
				iconActionBtn(c, "empty-action-"+title, icoPlus, actionLabel, primaryBtnStyle(), "", onAction)
			}
		})
}

func infoBanner(c *ui.Context, bg, border, fg ui.Color, icon *ui.SVG, text string) {
	infoBannerLines(c, bg, border, fg, icon, text, 0)
}

// infoBannerLines is infoBanner with an optional line clamp; a clamped
// banner keeps the full text in a tooltip.
func infoBannerLines(c *ui.Context, bg, border, fg ui.Color, icon *ui.SVG, text string, maxLines int) {
	ui.Row(c).
		Padding(9, 12).
		Gap(9).
		AlignItems(func() ui.Align {
			if maxLines > 1 {
				return ui.Start
			}
			return ui.Center
		}()).
		Radius(9).
		Background(bg).
		Border(1, border).
		Children(func() {
			if icon != nil {
				ui.Icon(c, icon).Size(14, 14).TextColor(fg)
			}
			t := ui.Text(c, text).FontSize(11.5).TextColor(fg).Grow(1)
			if maxLines > 0 {
				t.MaxLines(maxLines)
				if t.Truncated() {
					t.Tooltip(text)
				}
			}
		})
}

// formFieldLabel renders a small field label used by modal forms.
func formFieldLabel(c *ui.Context, text, hint string) {
	ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
		ui.Text(c, text).FontSize(11.5).FontWeight(600).TextColor(colTextSec).SingleLine()
		if hint != "" {
			ui.Text(c, hint).FontSize(10.5).TextColor(colTextMuted).SingleLine()
		}
	})
}

func pageHeader(c *ui.Context, title, subtitle string, right func()) {
	ui.Row(c).AlignItems(ui.Center).Gap(12).Children(func() {
		ui.Column(c).Gap(3).Grow(1).Children(func() {
			ui.Text(c, title).FontSize(17).FontWeight(700).TextColor(colTextPrimary).SingleLine()
			if subtitle != "" {
				ui.Text(c, subtitle).FontSize(11.5).TextColor(colTextSec)
			}
		})
		if right != nil {
			right()
		}
	})
}

func errorText(c *ui.Context, msg string) {
	if msg == "" {
		return
	}
	ui.Row(c).
		Padding(7, 9).
		Gap(7).
		AlignItems(ui.Center).
		Radius(7).
		Background(colDangerBg).
		Border(1, colDangerBorder).
		Children(func() {
			ui.Icon(c, icoAlert).Size(12, 12).TextColor(colDanger)
			ui.Text(c, msg).FontSize(11).TextColor(colDangerText)
		})
}

func fmtCount(n int) string { return fmt.Sprintf("%d", n) }
