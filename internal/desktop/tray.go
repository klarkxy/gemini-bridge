package desktop

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"log"
	"math"

	"gemini-bridge/internal/bridge"

	"github.com/egoist/mygo"
)

func (a *App) setupTray() {
	armItem := &mygo.MenuItem{
		ID:      "armed",
		Label:   "Armed（启用网关）",
		Type:    mygo.MenuItemCheckbox,
		Checked: a.svc != nil && a.svc.Snapshot().Armed,
		Click: func(item *mygo.MenuItem, _ *mygo.Window) {
			armed := item.Checked
			a.post(func() { a.setArmed(armed) })
		},
	}
	pendingItem := &mygo.MenuItem{
		ID:    "pending",
		Label: "待审批 (0)",
		Click: func(*mygo.MenuItem, *mygo.Window) {
			a.post(func() {
				a.showWindow()
				a.goTasks(taskTabPending)
				a.invalidateWindow()
			})
		},
	}
	runningItem := &mygo.MenuItem{
		ID:    "running",
		Label: "运行中任务 (0)",
		Click: func(*mygo.MenuItem, *mygo.Window) {
			a.post(func() {
				a.showWindow()
				a.goTasks(taskTabRunning)
				a.invalidateWindow()
			})
		},
	}
	strictItem := &mygo.MenuItem{
		ID:      "strict",
		Label:   "严格模式",
		Type:    mygo.MenuItemCheckbox,
		Checked: a.svc != nil && a.svc.Snapshot().Auth.Strict,
		Click: func(item *mygo.MenuItem, _ *mygo.Window) {
			strict := item.Checked
			a.post(func() { a.setStrict(strict) })
		},
	}

	menu := mygo.NewMenu([]*mygo.MenuItem{
		{
			ID:    "show-window",
			Label: "显示主窗口",
			Click: func(*mygo.MenuItem, *mygo.Window) {
				a.post(func() {
					a.showWindow()
					a.invalidateWindow()
				})
			},
		},
		armItem,
		pendingItem,
		runningItem,
		mygo.Separator(),
		strictItem,
		mygo.Separator(),
		{
			ID:    "quit",
			Label: "退出程序",
			Click: func(*mygo.MenuItem, *mygo.Window) {
				a.post(a.requestQuit)
			},
		},
	})

	tray, err := mygo.NewTray(mygo.TrayOptions{
		ID:      "gemini-bridge",
		Icon:    buildTrayIconPNG(),
		ToolTip: "gemini-bridge",
		Menu:    menu,
	})
	if err != nil {
		log.Printf("tray init failed: %v", err)
		return
	}

	tray.OnClick(func() {
		a.showWindow()
		a.invalidateWindow()
	})

	a.tray = tray
	a.trayArmItem = armItem
	a.trayPendingItem = pendingItem
	a.trayRunningItem = runningItem
	a.trayStrictItem = strictItem
	a.syncChrome()
}

// applyTrayChrome refreshes tray menu items and tooltip from a snapshot and
// its computed chrome state. UI thread only.
func (a *App) applyTrayChrome(snap bridge.Snapshot, chrome chromeState) {
	if a.tray == nil {
		return
	}
	if a.trayArmItem != nil {
		a.trayArmItem.SetChecked(chrome.Armed)
		a.trayArmItem.SetLabel(chrome.ArmLabel)
	}
	if a.trayPendingItem != nil {
		a.trayPendingItem.SetLabel(chrome.PendingLabel)
	}
	if a.trayRunningItem != nil {
		a.trayRunningItem.SetLabel(chrome.RunningLabel)
		a.trayRunningItem.SetEnabled(chrome.RunningEnabled)
	}
	if a.trayStrictItem != nil {
		a.trayStrictItem.SetChecked(snap.Auth.Strict)
	}
	a.tray.SetToolTip(chrome.Tooltip)
}

// buildTrayIconPNG draws a crisp 32x32 rounded terminal badge PNG in memory (no external asset required).
func buildTrayIconPNG() []byte {
	const size = 32
	img := image.NewNRGBA(image.Rect(0, 0, size, size))

	bg := color.NRGBA{R: 16, G: 20, B: 28, A: 255}
	border := color.NRGBA{R: 56, G: 189, B: 248, A: 255}
	glyph := color.NRGBA{R: 74, G: 222, B: 128, A: 255}

	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			d := roundedRectSDF(float64(x)+0.5, float64(y)+0.5, 2, 2, size-4, size-4, 8)
			if d <= 0 {
				if d > -1.8 {
					img.SetNRGBA(x, y, border)
				} else {
					img.SetNRGBA(x, y, bg)
				}
			}
		}
	}

	drawThickLine(img, 8.5, 10.5, 15, 16, 2.2, glyph)
	drawThickLine(img, 15, 16, 8.5, 21.5, 2.2, glyph)
	drawThickLine(img, 17, 21.5, 23.5, 21.5, 2.2, glyph)

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func roundedRectSDF(px, py, x, y, w, h, r float64) float64 {
	cx := x + w/2
	cy := y + h/2
	hx := w/2 - r
	hy := h/2 - r
	dx := math.Abs(px-cx) - hx
	dy := math.Abs(py-cy) - hy
	ox := math.Max(dx, 0)
	oy := math.Max(dy, 0)
	return math.Hypot(ox, oy) + math.Min(math.Max(dx, dy), 0) - r
}

func drawThickLine(img *image.NRGBA, x1, y1, x2, y2, thickness float64, c color.NRGBA) {
	dx := x2 - x1
	dy := y2 - y1
	lenSq := dx*dx + dy*dy
	if lenSq == 0 {
		return
	}
	half := thickness / 2
	bounds := img.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			px := float64(x) + 0.5
			py := float64(y) + 0.5
			t := ((px-x1)*dx + (py-y1)*dy) / lenSq
			if t < 0 {
				t = 0
			} else if t > 1 {
				t = 1
			}
			cx := x1 + t*dx
			cy := y1 + t*dy
			if math.Hypot(px-cx, py-cy) <= half {
				img.SetNRGBA(x, y, c)
			}
		}
	}
}
