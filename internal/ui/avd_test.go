package ui

import (
	"context"
	"testing"

	"github.com/keleus/maa-mygo/internal/workbench"
)

func TestAVDSetupOnlyUsesChosenAPK(t *testing.T) {
	b := newService()
	b.ready = false
	a, tt := mount(t, b.snapshot(), b.actions())
	click(t, tt, "设备连接")
	click(t, tt, "一键安装 AVD")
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
	click(t, tt, "一键安装 AVD")
	if tt.HasText("selected.apk") {
		t.Fatal("stale APK selection")
	}
	click(t, tt, "同意协议并安装")
	waitForCheck(t, a, tt)
	b.expect(t, "setup-avd ")
	click(t, tt, "一键安装 AVD")
	a.avdEdit.Peek().apk.Set("/tmp/国服 游戏.apk")
	tt.Frame()
	if !tt.HasText("国服 游戏.apk") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "移除选择")
	if a.avdEdit.Peek().apk.Peek() != "" {
		t.Fatal("selection not cleared")
	}
	a.avdEdit.Peek().apk.Set("/tmp/final.apk")
	tt.Frame()
	click(t, tt, "同意协议并安装")
	waitForCheck(t, a, tt)
	b.expect(t, "setup-avd /tmp/final.apk")
}

func TestBoundAVDInstall(t *testing.T) {
	b := newService()
	p := &b.settings.Profiles[0]
	p.Device["address"], p.Device["avd_name"] = "emulator-5564", "Test_CN"
	a, tt := mount(t, b.snapshot(), b.actions())
	click(t, tt, "设备连接")
	if tt.HasText("一键安装 AVD") {
		t.Fatal("must not create a duplicate AVD")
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
	click(t, tt, "安装或更新游戏")
	click(t, tt, "游戏内更新设置…")
	if len(b.requests) != 0 {
		t.Fatal("opened settings without confirmation")
	}
	click(t, tt, "打开设置")
	waitForCheck(t, a, tt)
	b.expect(t, "apk-settings ")
}
