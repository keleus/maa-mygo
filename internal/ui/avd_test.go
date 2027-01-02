package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/keleus/maa-mygo/internal/device"
	"github.com/keleus/maa-mygo/internal/workbench"
)

func TestAVDSetupOnlyUsesChosenAPK(t *testing.T) {
	b := newService()
	b.ready = false
	actions := b.actions()
	actions.CreateAVD = func(_ context.Context, req device.AVDSetup, _ func(string)) error {
		if req.Mode != device.AVDTablet {
			b.requests <- "unexpected mode " + req.Mode
			return nil
		}
		if req.GooglePlay {
			b.requests <- "setup-play " + req.APK
			return nil
		}
		b.requests <- "setup-avd " + req.APK
		return nil
	}
	a, tt := mount(t, b.snapshot(), actions)
	click(t, tt, "设备连接")
	click(t, tt, "打开 AVD 管理")
	click(t, tt, "新建 AVD")
	if !tt.HasText("查看 Android SDK 许可协议") || !tt.HasText("可选，留空只安装模拟器") {
		t.Fatal(tt.Texts())
	}
	a.avdEdit.Peek().apk.Set("/tmp/selected.apk")
	tt.Resize(360, 600)
	tt.Frame()
	checkWidth(t, tt, 360)
	tt.Resize(960, 620)
	click(t, tt, "取消")
	if len(b.requests) != 0 {
		t.Fatal("cancel dispatched an installation")
	}
	click(t, tt, "打开 AVD 管理")
	click(t, tt, "新建 AVD")
	if tt.HasText("selected.apk") {
		t.Fatal("stale APK selection")
	}
	click(t, tt, "同意协议并安装")
	waitForCheck(t, a, tt)
	b.expect(t, "setup-avd ")
	click(t, tt, "新建 AVD")
	a.avdEdit.Peek().apk.Set("/tmp/国服 游戏.apk")
	tt.Frame()
	if !tt.HasText("国服 游戏.apk") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "移除选择")
	if a.avdEdit.Peek().apk.Peek() != "" {
		t.Fatal("selection not cleared")
	}
	click(t, tt, "包含 Google Play 商店和服务")
	if !tt.HasText("Google Play 版") {
		t.Fatal(tt.Texts())
	}
	a.avdEdit.Peek().apk.Set("/tmp/final.apk")
	tt.Frame()
	click(t, tt, "同意协议并安装")
	waitForCheck(t, a, tt)
	b.expect(t, "setup-play /tmp/final.apk")
}

func TestBoundAVDInstall(t *testing.T) {
	b := newService()
	p := &b.settings.Profiles[0]
	p.Device["address"], p.Device["avd_name"] = "emulator-5564", "Test_CN"
	a, tt := mount(t, b.snapshot(), b.actions())
	click(t, tt, "设备连接")
	click(t, tt, "打开 AVD 管理")
	if !tt.HasText("新建 AVD") {
		t.Fatal("cannot add a second AVD")
	}
	click(t, tt, "安装或更新游戏")
	if !tt.HasText("Test_CN") || tt.HasText("同意协议并安装") {
		t.Fatal(tt.Texts())
	}
	a.avdEdit.Peek().apk.Set("/tmp/chosen.apk")
	tt.Frame()
	click(t, tt, "首次安装")
	waitForCheck(t, a, tt)
	b.expect(t, "install-apk /tmp/chosen.apk")
}

func TestBoundAVDUpdatesRequireConfirmation(t *testing.T) {
	b := newService()
	p := &b.settings.Profiles[0]
	p.Device["address"], p.Device["avd_name"] = "emulator-5564", "Test_CN"
	actions := b.actions()
	actions.CheckAPK = func(ctx context.Context, path string, log func(string)) (workbench.APKUpdate, error) {
		b.requests <- "check " + path
		return workbench.APKUpdate{Summary: "Test_CN · 220 → 221", Apply: func(context.Context, func(string)) error { b.requests <- "apply"; return nil }}, nil
	}
	a, tt := mount(t, b.snapshot(), actions)
	click(t, tt, "设备连接")
	for _, confirm := range []string{"取消", "确认更新"} {
		click(t, tt, "打开 AVD 管理")
		click(t, tt, "安装或更新游戏")
		a.avdEdit.Peek().apk.Set("/tmp/更新.apk")
		tt.Frame()
		click(t, tt, "更新游戏 APK…")
		waitForCheck(t, a, tt)
		b.expect(t, "check /tmp/更新.apk")
		if len(b.requests) != 0 || !tt.HasText("Test_CN · 220 → 221") {
			t.Fatal(tt.Texts())
		}
		click(t, tt, confirm)
		waitForCheck(t, a, tt)
		if confirm == "确认更新" {
			b.expect(t, "apply")
		}
		if len(b.requests) != 0 {
			t.Fatal("unexpected installation")
		}
	}
	click(t, tt, "打开 AVD 管理")
	click(t, tt, "安装或更新游戏")
	click(t, tt, "游戏内更新设置…")
	if len(b.requests) != 0 {
		t.Fatal("opened settings without confirmation")
	}
	click(t, tt, "打开设置")
	waitForCheck(t, a, tt)
	b.expect(t, "apk-settings ")
}

func TestAVDManagerMultipleDevices(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ANDROID_AVD_HOME", root)
	for _, name := range []string{"Alpha", "Beta", "Test_" + strings.Repeat("x", 80)} {
		if err := os.WriteFile(filepath.Join(root, name+".ini"), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	b := newService()
	p := &b.settings.Profiles[0]
	p.Device["address"], p.Device["avd_name"] = "emulator-5564", "Alpha"
	actions := b.actions()
	target := device.AVDTarget{Name: "Beta", Address: "emulator-5566", ADB: "/sdk/platform-tools/adb"}
	actions.AVDApps = func(_ context.Context, name, adb string, _ func(string)) (device.AVDApps, error) {
		b.requests <- "apps " + name
		return device.AVDApps{Target: target, Packages: []string{"com.android.settings", "org.example.game"}}, nil
	}
	actions.AVDShortcut = func(_ context.Context, t device.AVDTarget, pkg, path string, _ func(string)) error {
		b.requests <- "shortcut " + t.Name + " " + t.Address + " " + pkg + " " + path
		return nil
	}
	actions.CreateAVD = func(_ context.Context, req device.AVDSetup, _ func(string)) error {
		b.requests <- fmt.Sprintf("create %s %t", req.Name, req.Bind)
		return nil
	}
	actions.CloseAVD = func(_ context.Context, target device.AVDTarget, _ func(string)) error {
		b.requests <- "close " + target.Name + " " + target.Address
		return nil
	}
	actions.ViewAVD = func(t device.AVDTarget, control bool) error { b.requests <- "view " + t.Name; return nil }
	a, tt := mount(t, b.snapshot(), actions)
	click(t, tt, "设备连接")
	click(t, tt, "打开 AVD 管理")
	if !tt.HasText("本机 AVD · 3") || len(b.requests) != 0 {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "选择 Beta")
	click(t, tt, "启动并查看应用")
	waitForCheck(t, a, tt)
	b.expect(t, "apps Beta")
	if !tt.HasText("Beta · emulator-5566") || !tt.HasText("创建 Mac 快捷方式…") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "打开模拟器画面")
	b.expect(t, "view Beta")
	d := a.avdEdit.Peek()
	a.post(func() { a.saveAVDShortcut(d, "org.example.game", "/tmp/App.app") })
	tt.Frame()
	waitForCheck(t, a, tt)
	b.expect(t, "shortcut Beta emulator-5566 org.example.game /tmp/App.app")
	if b.settings.Profiles[0].Device["avd_name"] != "Alpha" {
		t.Fatal("browsing changed profile")
	}
	tt.Resize(360, 600)
	tt.Frame()
	checkWidth(t, tt, 360)
	click(t, tt, "返回列表")
	checkWidth(t, tt, 360)
	tt.Resize(960, 620)
	tt.Frame()
	click(t, tt, "新建 AVD")
	replace(t, tt, "新 AVD 名称", "Beta")
	if !tt.HasText("已存在同名虚拟机") {
		t.Fatal(tt.Texts())
	}
	replace(t, tt, "新 AVD 名称", "New_3")
	click(t, tt, "同意协议并安装")
	waitForCheck(t, a, tt)
	b.expect(t, "create New_3 false")
	click(t, tt, "选择 Beta")
	click(t, tt, "启动并查看应用")
	waitForCheck(t, a, tt)
	b.expect(t, "apps Beta")
	click(t, tt, "绑定设置")
	click(t, tt, "保存绑定")
	got := b.settings.Profiles[0].Device
	if got["avd_name"] != "Beta" || got["address"] != target.Address || got["adb"] != target.ADB {
		t.Fatal(got)
	}
	click(t, tt, "打开 AVD 管理")
	click(t, tt, "启动并查看应用")
	waitForCheck(t, a, tt)
	b.expect(t, "apps Beta")
	click(t, tt, "关闭模拟器")
	if len(b.requests) != 0 {
		t.Fatal("closed without asking")
	}
	click(t, tt, "确认关闭")
	waitForCheck(t, a, tt)
	b.expect(t, "close Beta emulator-5566")
	click(t, tt, "解除绑定")
	click(t, tt, "确认解除")
	if b.settings.Profiles[0].Device["avd_name"] != "" {
		t.Fatal("still bound")
	}
	if _, err := os.Stat(filepath.Join(root, "Beta.ini")); err != nil {
		t.Fatal(err)
	}
}
