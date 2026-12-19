package desktop

import "github.com/egoist/mygo/ui"

// Viewport breakpoints. The window can be resized down to 960×600, where the
// full sidebar, the five onboarding cards and the default split limits no
// longer fit; below these thresholds the layout switches to its compact form.
const (
	sidebarFullW = 214
	sidebarRailW = 60

	railBreakW  = 1100 // below this the sidebar collapses to an icon rail
	shortBreakH = 700  // below this the onboarding guide uses the stepper form

	defaultVW = 1360
	defaultVH = 860
)

// viewport holds the layout decisions derived from the window size for one
// render pass. It is measured once per frame in renderRoot and read by the
// page renderers, so every page reacts to the same breakpoints.
type viewport struct {
	W, H float32

	Rail    bool // sidebar collapsed to icons
	Short   bool // not enough height for the full onboarding cards
	Compact bool // Rail || Short

	PadV, PadH float32 // page padding
	ContentW   float32 // page content width: window minus sidebar and padding
}

// measure derives the layout mode from the root size in DIPs. A zero size
// (a standalone element rendered by a test) falls back to the default window.
func measure(c *ui.Context) viewport {
	w, h := c.Size()
	if w <= 0 || h <= 0 {
		w, h = defaultVW, defaultVH
	}
	vp := viewport{W: w, H: h}
	vp.Rail = w < railBreakW
	vp.Short = h < shortBreakH
	vp.Compact = vp.Rail || vp.Short
	vp.PadV, vp.PadH = 16, 18
	side := float32(sidebarFullW)
	if vp.Compact {
		vp.PadV, vp.PadH = 12, 14
	}
	if vp.Rail {
		side = sidebarRailW
	}
	vp.ContentW = w - side - 2*vp.PadH
	return vp
}

// pagePadding is the outer padding of a page for the current viewport.
func (a *App) pagePadding() []float32 {
	return []float32{a.vp.PadV, a.vp.PadH}
}

// splitLimits picks the pane limits for the current viewport so both panes
// always fit: the compact limits are small enough for 960×600 with the rail.
func (a *App) splitLimits(full, compact ui.SplitLimits) ui.SplitLimits {
	if a.vp.Compact {
		return compact
	}
	return full
}

// modalScrollMax is the scrollable body height of a dialog: whatever the
// window leaves once the dialog header, footer and margins are taken.
func (a *App) modalScrollMax() float32 {
	h := a.vp.H
	if h <= 0 {
		h = defaultVH
	}
	max := h - 190
	if max < 200 {
		max = 200
	}
	if max > 520 {
		max = 520
	}
	return max
}

// hintText renders a secondary explanatory line that gives way (with a
// tooltip carrying the full text) instead of pushing the layout wider.
func hintText(c *ui.Context, text string, size float32, color ui.Color) {
	t := ui.Text(c, text).FontSize(size).TextColor(color).SingleLine().Shrink(1).MinWidth(0)
	if t.Truncated() {
		t.Tooltip(text)
	}
}

// pathText renders a long filesystem path on one line, keeping the drive
// letter and the file name visible, with the full path in a tooltip.
func pathText(c *ui.Context, path string, size float32, color ui.Color) {
	t := ui.Text(c, path).FontSize(size).Font("monospace").TextColor(color).
		SingleLine().TruncateMiddle().Shrink(1).MinWidth(0)
	if t.Truncated() {
		t.Tooltip(path)
	}
}
