package ui

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/assets"
	"github.com/keleus/maa-mygo/internal/avdscreen"
	"github.com/keleus/maa-mygo/internal/device"
)

func TestViewerOrientation(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		w, h, sensor, logical int
		grpc                  bool
		extra                 int
		want                  viewerGeometry
	}{
		{"portrait", 720, 1280, 0, 0, true, 0, viewerGeometry{720, 1280, 0, 0, true}},
		{"game", 720, 1280, 0, 1, true, 0, viewerGeometry{1280, 720, 3, 3, true}},
		{"other landscape", 720, 1280, 0, 3, true, 0, viewerGeometry{1280, 720, 1, 1, true}},
		{"upside down", 720, 1280, 0, 2, true, 0, viewerGeometry{720, 1280, 2, 2, true}},
		{"pre-rotated", 1280, 720, 1, 1, true, 0, viewerGeometry{1280, 720, 0, 3, true}},
		{"stale metadata", 1280, 720, 0, 1, true, 0, viewerGeometry{1280, 720, 0, 3, true}},
		{"sensor only", 1280, 720, 1, 0, true, 0, viewerGeometry{720, 1280, 1, 0, true}},
		{"manual", 720, 1280, 0, 1, true, 1, viewerGeometry{720, 1280, 0, 0, true}},
		{"adb", 1280, 720, 0, 1, false, 0, viewerGeometry{1280, 720, 0, 0, false}},
		{"adb manual", 1280, 720, 0, 1, false, 1, viewerGeometry{720, 1280, 1, 1, false}},
	} {
		d := avdscreen.Display{Width: 720, Height: 1280, Rotation: tc.logical}
		if tc.logical%2 == 1 {
			d.Width, d.Height = d.Height, d.Width
		}
		f := viewerFrame{device.GRPCFrame{Width: tc.w, Height: tc.h, Rotation: tc.sensor}, tc.grpc}
		if got := frameGeometry(f, d, tc.extra); got != tc.want {
			t.Errorf("%s got %v want %v", tc.name, got, tc.want)
		}
	}
}

func TestViewerDisplayAndTouch(t *testing.T) {
	v := newViewerApp(ViewerSpec{AVDName: "Sample", Control: true, Client: "Official"})
	defer v.shutdown()
	v.appsLoading = true // no real adb
	v.packages.Set(&[]string{"com.android.settings", "com.hypergryph.arknights"})
	v.display = avdscreen.Display{Width: 160, Height: 90, Rotation: 1}
	v.modeBadge.Set("gRPC 实时")
	v.statusText.Set("Sample · emulator-5554")
	tt := ui.NewTester(v.view, 960+viewerRail, 540)
	defer tt.Close()
	src := image.NewNRGBA(image.Rect(0, 0, 90, 160))
	for y := range 160 {
		for x := range 90 {
			c := color.NRGBA{A: 255}
			if x >= 45 {
				c.R = 255
			}
			if y >= 80 {
				c.G = 255
			}
			src.SetNRGBA(x, y, c)
		}
	}
	v.pushFrame(viewerFrame{device.GRPCFrame{Image: src, Width: 90, Height: 160}, true})
	tt.Frame()
	tt.Frame()
	screen := tt.Image()
	for _, pt := range []image.Point{{60, 60}, {900, 60}, {60, 480}, {900, 480}} {
		c := screen.RGBAAt(pt.X, pt.Y)
		if (c.R > 127) != (pt.Y < 270) || (c.G > 127) != (pt.X > 480) {
			t.Fatalf("wrong orientation at %v: %v", pt, c)
		}
	}
	tt.ClickAt(ui.Point{X: 60, Y: 60})
	if len(v.inputCh) != 2 {
		t.Fatal("missing touch down/up", len(v.inputCh))
	}
	for _, pressure := range []int32{512, 0} {
		op := <-v.inputCh
		if op.x != 79 || op.y != 10 || op.pressure != pressure {
			t.Fatal("incorrect input", op)
		}
	}
	click(t, tt, "旋转")
	if g := v.geometry.Peek(); g.render != 0 || g.width != 90 {
		t.Fatal(g)
	}
	tt.ClickAt(ui.Point{X: 60, Y: 60})
	if len(v.inputCh) != 0 {
		t.Fatal("letterbox sent touch")
	}
	click(t, tt, "工具")
	if err := tt.ChooseMenuItem("跟随 Android 方向"); err != nil {
		t.Fatal(err)
	}
	if v.geometry.Peek().render != 3 {
		t.Fatal(v.geometry.Peek())
	}
	click(t, tt, "启动方舟")
	if len(v.inputCh) != 1 || (<-v.inputCh).key != "com.hypergryph.arknights" {
		t.Fatal("wrong launcher")
	}
	click(t, tt, "切回只读")
	click(t, tt, "应用")
	if !tt.HasText("明日方舟 官服") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "关闭")
	v.key("GoHome")
	v.launch("com.android.settings")
	if len(v.inputCh) != 0 {
		t.Fatal("read-only sent input")
	}
	click(t, tt, "收起侧栏")
	if got := v.viewportEl.Bounds().W; got != 960+viewerRail-viewerHandle {
		t.Fatal("collapsed viewport", got)
	}
	click(t, tt, "展开侧栏")
	tt.Resize(352, 540)
	tt.Frame()
	click(t, tt, "应用")
	checkWidth(t, tt, 352)
	click(t, tt, "关闭")
	tt.Resize(480, 320)
	tt.Frame()
	checkWidth(t, tt, 480)
	click(t, tt, "接管操作")
	click(t, tt, "最近")
	if len(v.inputCh) != 1 || (<-v.inputCh).key != "AppSwitch" {
		t.Fatal("navigation unavailable at minimum height")
	}
	if len(tt.Untracked()) != 0 || len(tt.OwnedWrites()) != 0 {
		t.Fatal(tt.Untracked(), tt.OwnedWrites())
	}
}

func TestViewerScreenshotOrientation(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 3, 2))
	for i := range 6 {
		src.SetNRGBA(i%3, i/3, color.NRGBA{R: uint8('A' + i), A: 255})
	}
	for turns, want := range []string{"ABCDEF", "DAEBFC", "FEDCBA", "CFBEAD"} {
		img := viewerSnapshot(src, turns)
		for i := range want {
			if img.Pix[i*4] != want[i] {
				t.Fatal(turns, img.Pix)
			}
		}
	}
	path := filepath.Join(t.TempDir(), "game.png")
	if err := writeViewerSnapshot(path, src, 3); err != nil {
		t.Fatal(err)
	}
	if err := writeViewerSnapshot(path, src, 0); err == nil {
		t.Fatal("overwrote existing file")
	}
	if st, err := os.Stat(path); err != nil || st.Size() == 0 {
		t.Fatal(err)
	}
}

func TestViewerWindowFitsWorkArea(t *testing.T) {
	area := mygo.Rectangle{X: -1440, Y: 25, Width: 1440, Height: 828}
	start := mygo.Rectangle{X: -1020, Y: 190, Width: 1008, Height: 568}
	portrait := viewerBounds(start, area, 0, 28, viewerRail, 960, viewerGeometry{width: 720, height: 1280})
	if portrait.Height != 828 || portrait.Width != 498 || portrait.Y != 25 {
		t.Fatal(portrait)
	}
	wide := viewerBounds(portrait, area, 0, 28, viewerRail, 960, viewerGeometry{width: 1280, height: 720})
	if wide.Width != 1008 || wide.Height != 568 || wide.X+wide.Width > 0 {
		t.Fatal(wide)
	}
	folded := viewerBounds(wide, area, 0, 28, viewerHandle, 960, viewerGeometry{width: 1280, height: 720})
	if folded.Width != 978 || folded.Height != wide.Height {
		t.Fatal(folded)
	}
}

func TestViewerInstanceIconPrecedence(t *testing.T) {
	home := t.TempDir()
	spec := ViewerSpec{Home: home, ProfileID: "profile", AVDName: "test.device"}
	if !bytes.Equal(viewerIcon(spec), assets.AppIcon) {
		t.Fatal("missing default icon")
	}
	save := func(key string, red uint8) {
		src := image.NewNRGBA(image.Rect(0, 0, 4, 4))
		src.SetNRGBA(1, 1, color.NRGBA{R: red, A: 255})
		var data bytes.Buffer
		if err := png.Encode(&data, src); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(home, "sample.png")
		if err := os.WriteFile(path, data.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		if err := device.SaveProfileIconFromFile(home, key, path); err != nil {
			t.Fatal(err)
		}
	}
	save(spec.ProfileID, 32)
	profile := viewerIcon(spec)
	key := device.AVDIconID(spec.AVDName)
	save(key, 255)
	instance := viewerIcon(spec)
	if bytes.Equal(instance, profile) || bytes.Equal(profile, assets.AppIcon) {
		t.Fatal("missing independent icon")
	}
	spec.Icon = []byte("app")
	if string(viewerIcon(spec)) != "app" {
		t.Fatal("changed app shortcut icon")
	}
	spec.Icon = nil
	spec.AVDName = "other"
	if !bytes.Equal(viewerIcon(spec), profile) {
		t.Fatal("changed other instance")
	}
	spec.AVDName = "test.device"
	if err := device.ClearProfileIcon(home, key); err != nil || !bytes.Equal(viewerIcon(spec), profile) {
		t.Fatal("did not restore profile", err)
	}
}
