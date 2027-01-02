package ui

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var pageSymbols = map[page]*ui.SVG{
	queuePage:       stack,
	executionPage:   glyph("M21 12A9 9 0 1 1 3 12A9 9 0 1 1 21 12 M10 8l6 4-6 4Z"),
	battlePage:      glyph("M3 4l4 1 12 13-2 2L4 7Z M14 20l6-6 M17 17l4 4 M14 8l3-3 4-1-1 4-4 4 M9 16l-4 4-2-2 4-4 M4 14l6 6"),
	timersPage:      glyph("M6 5h12q3 0 3 3v10q0 3-3 3H6q-3 0-3-3V8q0-3 3-3 M8 3v4M16 3v4M3 10h18 M8 14h2 M14 14h2 M8 17h2"),
	historyPage:     glyph("M3 11A9 9 0 1 1 6 19 M3 5v6h6 M12 7v5l4 2"),
	resultsPage:     glyph("M3 9V5q0-2 2-2h4 M15 3h4q2 0 2 2v4 M21 15v4q0 2-2 2h-4 M9 21H5q-2 0-2-2v-4 M7 12l3 3 7-7"),
	devicePage:      glyph("M7 5H4q-2 0-2 2v9q0 2 2 2h7 M4 21h7 M8 18v3 M9 5h7q2 0 2 2 M15 9h5q2 0 2 2v9q0 1-2 1h-5q-1 0-1-1v-9q0-2 1-2 M17 18h2"),
	avdPage:         glyph("M8 2h8q2 0 2 2v16q0 2-2 2H8q-2 0-2-2V4q0-2 2-2 M10 18h4 M10 7l5 3-5 3Z"),
	preferencesPage: glyph("M3 6h5M12 6h9 M3 12h10M17 12h4 M3 18h3M10 18h11 M12 6a2 2 0 1 1-4 0 2 2 0 1 1 4 0 M17 12a2 2 0 1 1-4 0 2 2 0 1 1 4 0 M10 18a2 2 0 1 1-4 0 2 2 0 1 1 4 0"),
	updatesPage:     glyph("M12 3v12 M7 10l5 5 5-5 M4 15v3q0 3 3 3h10q3 0 3-3v-3"),
}

// Only rebuild the navigation when its layout changes. A focused
// field, an open picker or a partially scrolled list stays mounted.
func (a *desktop) navigation() {
	size := ui.Current().Size()
	type layout struct{ rail, short bool }
	ui.DynamicOn(func() layout {
		bounds := size.Get()
		return layout{rail: bounds.Width < 1060, short: bounds.Height < 710}
	}, func(mode layout) {
		rail := mode.rail
		box := ui.Column().Label("主导航").Style(s.Width(156), s.NoShrink(true), s.Padding(6, 12), s.Gap(5))
		height, padding := float32(42), s.Padding(8, 14, 4, 14)
		if rail {
			height = 49
			if mode.short {
				height = 44
			}
			box.Style(s.Width(84), s.Padding(0, 7), s.Gap(2))
		} else if mode.short {
			// Leave the status bar clear at the 600 pt minimum height.
			height, padding = 36, s.Padding(4, 14, 1, 14)
			box.Style(s.Gap(3))
		}
		box.Children(func() {
			for _, p := range pages {
				if p.id == devicePage {
					ui.Spacer()
				}
				if p.id == queuePage || p.id == historyPage || p.id == devicePage {
					if !rail {
						group := map[page]string{queuePage: "任务", historyPage: "数据", devicePage: "设置"}[p.id]
						ui.Text(group).Style(muted, padding, s.FontWeight(s.Medium), s.NoShrink(true))
					} else if p.id != queuePage {
						ui.Row().Style(s.Height(9), s.Padding(0, 14), s.NoShrink(true)).Children(func() {
							ui.Box().Style(s.Height(1), flex, s.Background(line))
						})
					}
				}
				on := func() bool { return a.page.Get() == p.id }
				button := ui.Button("").Label(p.label).Checked(on).Tooltip(p.label+" · "+ui.ShortcutText(ui.Cmd, p.key)).
					Style(s.Height(height), s.NoShrink(true), s.Justify(s.Start), s.Padding(0, 14), s.Gap(11), s.BorderWidth(0), s.Radius(21),
						s.TextColor(s.Palette.TextMuted), s.Background(s.Transparent), s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
						s.Checked(s.Background(soft), s.TextColor(ink), s.FontWeight(s.Semibold))).
					OnClick(func() { a.page.Set(p.id) })
				fontSize := float32(14)
				if rail {
					fontSize = 11.5
					button.Style(s.Direction(s.Vertical), s.Radius(16), s.Padding(0), s.Justify(s.Center), s.Gap(3))
				}
				button.Children(func() {
					ui.Icon(pageSymbols[p.id]).Style(s.Width(19), s.Height(19))
					ui.Text(p.label).Style(s.FontSize(fontSize), s.SingleLine(true))
				})
			}
		})
	})
}

func taskTabs(index *ui.Signal[int], label string, names ...string) {
	tabs := ui.Tabs(index, names...)
	tabs.Label(label).Style(s.Height(36), s.NoShrink(true), s.Gap(2), s.BorderWidth(0, 0, 1, 0), s.BorderColor(line))
	for i := range names {
		tabs.Choice(i).Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Padding(0, 2), s.Justify(s.Center), s.FontSize(13),
			s.Hover(s.Background(tint)), s.Checked(s.TextColor(ink)))
	}
}
