package ui

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/device"
)

var (
	railFold    = glyph("M5 6l6 6-6 6M12 6l6 6-6 6")
	railExpand  = glyph("M16 5l-7 7 7 7")
	railPointer = glyph("M4 3l16 9-7 1-3 7z")
	railLock    = glyph("M6 10h12q2 0 2 2v7q0 2-2 2H6q-2 0-2-2v-7q0-2 2-2 M8 10V7a4 4 0 0 1 8 0v3 M12 14v3")
	railApps    = glyph("M4 4h6v6H4z M14 4h6v6h-6z M4 14h6v6H4z M14 14h6v6h-6z")
	railRotate  = glyph("M20 4v6h-6 M20 10a8.2 8.2 0 1 0 0 5")
	railCamera  = glyph("M3 7h4l2-3h6l2 3h4v13H3z M16 13a4 4 0 1 1-8 0 4 4 0 1 1 8 0")
	railFull    = glyph("M4 10V4h6 M14 4h6v6 M20 14v6h-6 M10 20H4v-6")
	railMore    = glyph("M5 11a1 1 0 1 1 0 2 1 1 0 1 1 0-2 M12 11a1 1 0 1 1 0 2 1 1 0 1 1 0-2 M19 11a1 1 0 1 1 0 2 1 1 0 1 1 0-2")
	railBack    = glyph("M18 4L5 12l13 8z")
	railHome    = glyph("M20 12a8 8 0 1 1-16 0 8 8 0 1 1 16 0")
	railRecent  = glyph("M7 5h10q2 0 2 2v10q0 2-2 2H7q-2 0-2-2V7q0-2 2-2")
)

func railButton(label string, icon *ui.SVG, action func()) ui.Element {
	b := ui.Button("").Label(label).Tooltip(label).Style(
		s.Width(34), s.Height(34), s.NoShrink(true), s.MinWidth(0), s.Padding(0), s.Radius(9), s.BorderWidth(0),
		s.Background(s.Transparent), s.TextColor(s.Hex("#c3cfd4")),
		s.Hover(s.Background(s.Hex("#304047")), s.TextColor(s.Hex("#ffffff"))))
	if action != nil {
		b.OnClick(action)
	}
	if icon != nil {
		b.Children(func() { ui.Icon(icon).Style(s.Width(19), s.Height(19)) })
	}
	return b
}

func (v *viewerApp) toolbar() {
	size := ui.Current().Size()
	readOnly := func() bool { return !v.control.Get() }
	toggle := func() { v.endGesture(); v.collapsed.Set(!v.collapsed.Peek()) }
	bg := s.Of(s.Background(s.Hex("#172126")), s.Align(s.Center), s.NoShrink(true))
	divider := func() { ui.Box().Style(s.Width(22), s.Height(1), s.Background(s.Hex("#34434a")), s.NoShrink(true)) }
	ui.Show(v.collapsed.Get, func() {
		ui.Column().Style(bg, s.Width(viewerHandle), s.Justify(s.Center)).Children(func() {
			railButton("展开侧栏", railExpand, toggle).Style(s.Width(viewerHandle), s.Height(60), s.Radius(5))
		})
	}, func() {
		ui.Column().Style(bg, s.Width(viewerRail), s.Padding(7, 0), s.Gap(3)).Children(func() {
			railButton("收起侧栏", railFold, toggle).Style(s.Height(26), s.TextColor(s.Hex("#92a6ae")))
			ui.DynamicOn(v.control.Get, func(control bool) {
				label, icon, fg, bg := "接管操作", railLock, "#ffd18c", "#483929"
				if control {
					label, icon, fg, bg = "切回只读", railPointer, "#7eecd6", "#1c403f"
				}
				railButton(label, icon, func() { v.setControl(!control) }).Style(s.Background(s.Hex(bg)), s.TextColor(s.Hex(fg))).Tooltip(func() string { return label + " · " + v.modeBadge.Get() + "\n" + v.statusText.Get() })
			})
			divider()
			ui.Show(func() bool {
				return size.Get().Height >= 370 && device.ViewerGame(*v.packages.Get(), v.spec.Client) != ""
			}, func() {
				game := device.ViewerGame(*v.packages.Peek(), v.spec.Client)
				b := railButton("启动方舟", nil, func() { v.launch(game) }).Disabled(readOnly)
				b.Children(func() {
					if v.gameIcon != nil && v.spec.Client == device.AVDGameClient(game) {
						ui.Image(v.gameIcon).Fit(ui.Contain).Style(s.Width(25), s.Height(25), s.Radius(6))
					} else {
						ui.Icon(pageSymbols[battlePage]).Style(s.Width(20), s.Height(20))
					}
				})
			})
			railButton("应用", railApps, func() { v.cancelKeyboard(); v.appsOpen.Set(true); v.loadApps() }).Tooltip("应用桌面")
			railButton("旋转", railRotate, func() { v.turn(v.extraTurns + 1) }).Tooltip("顺时针旋转 90°")
			ui.Show(func() bool { return size.Get().Height >= 450 }, func() {
				railButton("截图", railCamera, v.saveScreen).Disabled(func() bool { return !v.hasFrame.Get() })
				railButton("全屏", railFull, func() {
					if v.win != nil {
						v.win.ToggleFullScreen()
					}
				})
			})
			railButton("工具", railMore, nil).Menu(v.toolsMenu)
			ui.Spacer()
			divider()
			railButton("返回", railBack, func() { v.key("GoBack") }).Disabled(readOnly)
			railButton("主屏", railHome, func() { v.key("GoHome") }).Disabled(readOnly)
			railButton("最近", railRecent, func() { v.key("AppSwitch") }).Disabled(readOnly).Tooltip("最近应用")
		})
	})
}
