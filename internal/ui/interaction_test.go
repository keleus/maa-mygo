package ui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func checkWidth(t *testing.T, tt *ui.Tester, width float32) {
	t.Helper()
	for _, el := range tt.AccessAll() {
		r := el.UnclippedBounds
		if r.X < -1 || r.X+r.W > width+1 || (!el.Offscreen && el.Bounds.W+1 < r.W) {
			t.Errorf("%q clipped horizontally: %v vs %v", el.Name, r, el.Bounds)
		}
	}
}

func TestNavigationAtMinimumHeight(t *testing.T) {
	b := newService()
	_, tt := mount(t, b.snapshot(), b.actions())
	tt.SetTitleBar(ui.TitleBar{Left: 80, Height: 66, Bottom: 40})
	for _, w := range []float32{900, 1059, 1060, 1344} {
		tt.Resize(w, 600)
		for _, p := range pages {
			r := find(t, tt, p.label)
			if r.Y < 70 || r.Y+r.H > 560 {
				t.Errorf("%g: %s overlaps title or status bar %v", w, p.label, r)
			}
		}
		checkWidth(t, tt, w)
	}
}
