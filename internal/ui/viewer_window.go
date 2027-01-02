package ui

import (
	"math"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	viewerRail   = 48
	viewerHandle = 18
)

// Keep the user's preferred long edge even when a portrait window has to
// shrink to fit the display. Bounds include the native title bar.
func viewerBounds(current, area mygo.Rectangle, chromeW, chromeH, rail, edge int, g viewerGeometry) mygo.Rectangle {
	maxW, maxH := area.Width-chromeW-rail, area.Height-chromeH
	if maxW <= 0 || maxH <= 0 || g.width <= 0 || g.height <= 0 {
		return current
	}
	w, h := float64(g.width), float64(g.height)
	scale := min(float64(maxW)/w, float64(maxH)/h, max(float64(edge)/max(w, h), float64(320)/h, float64(280-rail)/w))
	width, height := int(math.Round(w*scale))+rail+chromeW, int(math.Round(h*scale))+chromeH
	x, y := current.X+(current.Width-width)/2, current.Y+(current.Height-height)/2
	return mygo.Rectangle{X: max(area.X, min(x, area.X+area.Width-width)), Y: max(area.Y, min(y, area.Y+area.Height-height)), Width: width, Height: height}
}

func (v *viewerApp) watchWindow() {
	c := ui.Current()
	var cancel func()
	schedule := func() {
		if cancel != nil {
			cancel()
		}
		cancel = c.After(140*time.Millisecond, v.fitWindow)
	}
	ui.Watch(v.geometry.Get, func(next, old viewerGeometry) {
		if next.width*old.height != old.width*next.height || old.width == 0 {
			schedule()
		}
	})
	ui.Watch(v.collapsed.Get, func(bool, bool) { schedule() })
	ui.OnCleanup(func() {
		if cancel != nil {
			cancel()
		}
	})
}

func (v *viewerApp) fitWindow() {
	win, g := v.win, v.geometry.Peek()
	if win == nil || !v.visible.Load() || win.IsFullScreen() || win.IsMinimized() || g.width == 0 || g.height == 0 {
		return
	}
	b := win.Bounds()
	cw, ch := win.ContentSize()
	if cw <= 0 || ch <= 0 {
		return
	}
	if v.lastFit.Width != b.Width || v.lastFit.Height != b.Height {
		v.preferredEdge = max(cw-v.lastRail, ch)
	}
	rail := viewerRail
	if v.collapsed.Peek() {
		rail = viewerHandle
	}
	target := viewerBounds(b, mygo.Screen.DisplayMatching(b).WorkArea, b.Width-cw, b.Height-ch, rail, v.preferredEdge, g)
	v.lastFit, v.lastRail = target, rail
	if target != b {
		v.endGesture()
		win.SetBounds(target)
	}
}
