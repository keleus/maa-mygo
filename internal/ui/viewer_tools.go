package ui

import (
	"context"
	"errors"
	"image"
	"image/png"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/device"
)

func (v *viewerApp) prepareGameIcon() {
	var data []byte
	if v.spec.Home != "" && v.spec.ProfileID != "" {
		data, _ = device.ReadProfileIcon(v.spec.Home, v.spec.ProfileID)
	} else if v.spec.Client != "" {
		data = v.spec.Icon
	}
	if len(data) > 0 {
		v.gameIcon, _ = ui.DecodeBitmap(data)
	}
}

func (v *viewerApp) loadApps() { v.queryApps(0) }

func (v *viewerApp) queryApps(retries int) {
	if v.appsLoading {
		return
	}
	v.appsLoading = true
	v.appsStatus.Set("正在读取应用…")
	go func() {
		ctx, cancel := context.WithTimeout(v.rootCtx, 10*time.Second)
		defer cancel()
		apps, err := device.ViewerApps(ctx, v.target())
		v.postUI(func() {
			v.appsLoading = false
			if v.rootCtx.Err() != nil {
				return
			}
			if retries > 0 && (err != nil || len(apps) == 0) {
				ui.Current().After(3*time.Second, func() {
					if v.rootCtx.Err() == nil && len(*v.packages.Peek()) == 0 && v.visible.Load() {
						v.queryApps(retries - 1)
					}
				})
			}
			if err != nil {
				v.appsStatus.Set(err.Error())
				return
			}
			rank := func(pkg string) int {
				if device.AVDGameClient(pkg) != "" {
					return 0
				}
				if shortcutName(pkg) != pkg {
					return 1
				}
				return 2
			}
			slices.SortStableFunc(apps, func(a, b string) int { return rank(a) - rank(b) })
			v.packages.Set(&apps)
			if len(apps) == 0 {
				v.appsStatus.Set("未找到可启动的应用，请等 Android 就绪后刷新")
			} else {
				v.appsStatus.Set("")
			}
		})
	}()
}

func (v *viewerApp) launch(pkg string) {
	if !v.control.Peek() || pkg == "" {
		return
	}
	v.appsOpen.Set(false)
	v.sendOp(viewerTouchOp{kind: "app", key: pkg})
}

func (v *viewerApp) key(key string) {
	if !v.control.Peek() {
		return
	}
	v.appsOpen.Set(false)
	v.sendOp(viewerTouchOp{kind: "key", key: key})
}

func (v *viewerApp) appDesktop(panel ui.Element) {
	panel.Style(dialogWidth(590), s.MaxHeight(s.Percent(92)), s.Gap(12), s.Padding(16))
	ui.Row().Style(s.Gap(8), s.NoShrink(true)).Children(func() {
		ui.Text("应用桌面").Style(title, flex)
		ui.Button("刷新").Style(smallButton).OnClick(v.loadApps)
		ui.Button("关闭").Style(smallButton).OnClick(func() { v.appsOpen.Set(false) })
	})
	ui.Show(func() bool { return v.appsStatus.Get() != "" }, func() { ui.Text(v.appsStatus.Get).Style(muted) })
	ui.ScrollView().Style(s.MinHeight(0), s.MaxHeight(330), s.Gap(8)).Children(func() {
		ui.DynamicOn(v.packages.Get, func(packages *[]string) {
			ui.Row().Style(s.Wrap(true), s.Gap(8), s.NoShrink(true)).Children(func() {
				for _, pkg := range *packages {
					game := device.AVDGameClient(pkg) != ""
					label := shortcutName(pkg)
					if label == pkg {
						parts := strings.Split(pkg, ".")
						label = parts[len(parts)-1]
					}
					b := ui.Button("").Label("打开 "+pkg).Tooltip(pkg).Style(s.Width(126), s.Height(84), s.Padding(6), s.Gap(6), s.Direction(s.Vertical), s.Radius(12), s.Justify(s.Center), s.Align(s.Center)).Disabled(func() bool { return !v.control.Get() }).OnClick(func() { v.launch(pkg) })
					if game {
						b.Style(s.Background(soft), s.TextColor(ink))
					}
					b.Children(func() {
						if game && v.gameIcon != nil && (v.spec.Client == "" || device.AVDGameClient(pkg) == v.spec.Client) {
							ui.Image(v.gameIcon).Fit(ui.Contain).Style(s.Width(38), s.Height(38), s.Radius(8))
						} else {
							icon := robot
							if pkg == "com.android.settings" {
								icon = pageSymbols[preferencesPage]
							} else if game {
								icon = pageSymbols[battlePage]
							} else if pkg == "com.android.vending" {
								icon = pageSymbols[updatesPage]
							}
							ui.Icon(icon).Style(s.Width(29), s.Height(29))
						}
						ui.Text(label).Style(s.SingleLine(true), s.FontSize(12), s.MaxWidth(s.Fill))
					})
				}
			})
		})
	})
	ui.Row().Style(s.Gap(8), s.NoShrink(true), s.Align(s.Center)).Children(func() {
		ui.Text("将方舟放到 Android 主屏时，打开应用抽屉，长按图标再拖到主屏。").Style(muted, flex)
		ui.Button("应用抽屉").Style(smallButton).Disabled(func() bool { return !v.control.Get() }).OnClick(func() { v.key("AllApps") })
	})
}

func (v *viewerApp) turn(extra int) {
	v.extraTurns = extra & 3
	v.applyGeometry()
}

func (v *viewerApp) toolsMenu(m *ui.Menu) {
	m.Item("跟随 Android 方向").Checked(v.extraTurns == 0).OnClick(func() { v.turn(0) })
	m.Item("逆时针旋转 90°").OnClick(func() { v.turn(v.extraTurns - 1) })
	m.Item("切换全屏").OnClick(func() {
		if v.win != nil {
			v.win.ToggleFullScreen()
		}
	})
	m.Item("粘贴文本 ⌘V").Disabled(!v.Command("paste", false)).OnClick(func() { v.Command("paste", true) })
	m.Item("保存截图…").Disabled(!v.hasFrame.Peek()).OnClick(v.saveScreen)
	m.Separator()
	for _, k := range []struct{ label, key string }{{"应用抽屉", "AllApps"}, {"系统设置", "Settings"}, {"通知栏", "Notifications"}, {"提高音量", "VolumeUp"}, {"降低音量", "VolumeDown"}, {"静音 / 取消静音", "VolumeMute"}} {
		m.Item(k.label).Disabled(!v.control.Peek()).OnClick(func() { v.key(k.key) })
	}
	m.Separator()
	m.Item("重连画面").OnClick(v.triggerReconnect)
	m.Item("适配窗口大小").OnClick(v.fitWindow)
}

func (v *viewerApp) notify(message string) {
	if v.dismissNotice != nil {
		v.dismissNotice()
	}
	v.notice.Set(message)
	v.dismissNotice = ui.Current().After(4*time.Second, func() { v.notice.Set("") })
}

func viewerSnapshot(src *image.NRGBA, turns int) *image.NRGBA {
	if turns == 0 {
		return src
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	if turns%2 != 0 {
		w, h = h, w
	}
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			sx, sy := device.ViewToPanel(x, y, w, h, turns)
			dst.SetNRGBA(x, y, src.NRGBAAt(int(sx), int(sy)))
		}
	}
	return dst
}

func (v *viewerApp) saveScreen() {
	frame, turns := v.currentFrame.Image, v.geometry.Peek().render
	if frame == nil {
		return
	}
	win := v.win
	go func() {
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: win, Title: "保存模拟器截图", DefaultPath: v.spec.AVDName + time.Now().Format("-20060102-150405.png"), Filters: []mygo.FileFilter{{Name: "PNG", Extensions: []string{"png"}}}, CreateDirectories: true})
		if err == nil && path == "" {
			return
		}
		if err == nil {
			err = writeViewerSnapshot(path, frame, turns)
		}
		v.postUI(func() {
			if err != nil {
				v.notify("截图失败 · " + err.Error())
			} else {
				v.notify("截图已保存 · " + path)
			}
		})
	}()
}

func writeViewerSnapshot(path string, frame *image.NRGBA, turns int) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return errors.New("请使用未占用的文件名")
	}
	if err != nil {
		return err
	}
	err = png.Encode(f, viewerSnapshot(frame, turns))
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}
