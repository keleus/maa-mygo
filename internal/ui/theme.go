package ui

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var (
	paper       = s.LightDark(s.Hex("#ffffff"), s.Hex("#20252b"))
	soft        = s.LightDark(s.Hex("#e0f3ee"), s.Hex("#173b37"))
	line        = s.LightDark(s.Hex("#dfe6ea"), s.Hex("#343b42"))
	ink         = s.LightDark(s.Hex("#007669"), s.Hex("#63dcc3"))
	tint        = s.LightDark(s.Hex("#f4f7f9"), s.Hex("#2a3138"))
	muted       = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	caption     = s.Of(s.FontSize(13), s.FontWeight(s.Medium))
	title       = s.Of(s.FontSize(17), s.FontWeight(s.Semibold))
	flex        = s.Of(s.Grow(1), s.MinWidth(0), s.MinHeight(0))
	panel       = s.Of(s.Background(paper), s.Radius(15), s.BorderWidth(1), s.BorderColor(line), s.Overflow(s.Clip))
	panelHead   = s.Of(s.Height(60), s.NoShrink(true), s.Padding(0, 18), s.Gap(9), s.BorderWidth(0, 0, 1, 0), s.BorderColor(line))
	panelFoot   = s.Of(s.Height(50), s.NoShrink(true), s.Padding(0, 18), s.Gap(8), s.BorderWidth(1, 0, 0, 0), s.BorderColor(line))
	control     = s.Of(s.Height(32), s.Radius(8), s.FontSize(13), s.FontWeight(s.Medium), s.Padding(0, 13))
	smallButton = s.Of(control, s.Padding(0, 9), s.Height(28), s.FontSize(12))
	input       = s.Of(s.Height(34), s.Radius(8), s.Padding(6, 10), s.FontSize(14), s.Background(paper), s.BorderWidth(1), s.BorderColor(s.Palette.Border))
)

func dialogWidth(width float32) s.Attr {
	// MyGo centers dialogs inside a padded backdrop.
	return s.Of(s.Width(width), s.MaxWidth(s.Fill))
}

func theme(dark bool) *ui.Theme {
	t := ui.LightTheme().WithAccent(s.Hex("#087c70"))
	t.Background, t.Surface = s.Hex("#f5f7f9"), s.Hex("#ffffff")
	t.SurfaceHover, t.SurfacePressed = s.Hex("#edf2f4"), s.Hex("#e0e8eb")
	t.Text, t.TextMuted = s.Hex("#192734"), s.Hex("#607181")
	t.Border, t.Danger = s.Hex("#ced9df"), s.Hex("#ae4035")
	if dark {
		t = ui.DarkTheme().WithAccent(s.Hex("#58d7bc"))
		t.Background, t.Surface = s.Hex("#15181c"), s.Hex("#262d34")
		t.SurfaceHover, t.SurfacePressed = s.Hex("#313941"), s.Hex("#3e4851")
		t.Text, t.TextMuted = s.Hex("#ebf0f3"), s.Hex("#a1acb7")
		t.Border, t.Danger = s.Hex("#414b55"), s.Hex("#ff9286")
	}
	t.FontSize, t.Radius = 13, 8
	return t
}

func glyph(path string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" width="24" height="24"><path fill="none" stroke="#000" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" d="` + path + `"/></svg>`))
}

var (
	chevron   = glyph("M6 9l6 6 6-6")
	robot     = glyph("M12 3v4 M10 3h4 M7 7h10q3 0 3 3v7q0 3-3 3H7q-3 0-3-3v-7q0-3 3-3 M8.5 12v2 M15.5 12v2 M2 12v3 M22 12v3")
	moon      = glyph("M20.5 15A9 9 0 0 1 9 3.5 9 9 0 1 0 20.5 15Z")
	sun       = glyph("M12 2v2 M12 20v2 M2 12h2 M20 12h2 M5 5l1.5 1.5 M17.5 17.5 19 19 M5 19l1.5-1.5 M17.5 6.5 19 5 M17 12a5 5 0 1 1-10 0 5 5 0 1 1 10 0")
	up        = glyph("M12 20V4 M5 11l7-7 7 7")
	down      = glyph("M12 4v16 M5 13l7 7 7-7")
	duplicate = glyph("M9 9h11v12H9z M15 6V3H4v12h2")
	trash     = glyph("M3 6h18 M9 6V3h6v3 M6 6l1 15h10l1-15 M10 10v7 M14 10v7")
	stack     = glyph("M3 6h2 M9 6h12 M3 12h2 M9 12h12 M3 18h2 M9 18h12")
)

func iconButton(label string, image *ui.SVG, action func()) ui.Element {
	return ui.Button("").Label(label).Tooltip(label).Style(
		s.Width(30), s.Height(30), s.Padding(0), s.Radius(7), s.BorderWidth(0),
		s.Background(s.Transparent), s.TextColor(s.Palette.TextMuted),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
	).OnClick(action).Children(func() {
		ui.Icon(image).Style(s.Width(16), s.Height(16))
	})
}
