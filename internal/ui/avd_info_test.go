package ui

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/keleus/maa-mygo/internal/device"
)

func TestAVDDisplayNameAndSpecs(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ANDROID_AVD_HOME", root)
	for _, id := range []string{"Alpha", "Beta"} {
		dir := filepath.Join(root, id+".avd")
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, id+".ini"), []byte("path="+dir+"\ntarget=android-35\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "config.ini"), []byte("avd.id="+id+"\nabi.type=arm64-v8a\nhw.cpu.ncore=4\nhw.ramSize=4096\nhw.lcd.width=720\nhw.lcd.height=1280\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	b := newService()
	dev := b.settings.Profiles[0].Device
	dev["avd_name"], dev["address"] = "Alpha", "emulator-5554"
	actions := b.actions()
	actions.RenameAVD = device.RenameAVD
	actions.RunningAVDs = func(context.Context, string) ([]device.AVDTarget, error) { return nil, nil }
	actions.StartAVD = func(_ context.Context, name, adb string, hidden bool, log func(string)) error {
		b.requests <- "start " + name
		return nil
	}
	a, tt := mount(t, b.snapshot(), actions)
	click(t, tt, "AVD 管理")
	waitText(t, tt, "已停止")
	if !tt.HasText("Android 15 · API 35 · arm64-v8a") || !tt.HasText("4 核 · 4 GB 内存 · 720 × 1280") {
		t.Fatal(tt.Texts())
	}
	tt.Resize(360, 600)
	tt.Frame()
	waitText(t, tt, "已停止")
	checkWidth(t, tt, 360)
	click(t, tt, "重命名 Alpha")
	replace(t, tt, "显示名称", "取消该名称")
	click(t, tt, "取消")
	if device.LocalAVDInfo("Alpha").DisplayName != "Alpha" {
		t.Fatal("cancel changed the name")
	}
	tt.Resize(1160, 774)
	tt.Frame()
	click(t, tt, "重命名 Alpha")
	replace(t, tt, "显示名称", "Beta")
	if !tt.HasText("此名称已被其他 AVD 使用") {
		t.Fatal(tt.Texts())
	}
	replace(t, tt, "显示名称", "国服 主号")
	click(t, tt, "保存名称")
	waitText(t, tt, "当前配置 · 国服 主号")
	waitText(t, tt, "已停止")
	if a.doc.Peek().changed() || dev["avd_name"] != "Alpha" {
		t.Fatal("changed binding")
	}
	click(t, tt, "启动 Alpha")
	waitForCheck(t, a, tt)
	b.expect(t, "start Alpha")
	click(t, tt, "设备连接")
	if !tt.HasText("国服 主号") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "选择 AVD")
	if !tt.HasText("国服 主号") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "取消")
	click(t, tt, "打开 AVD 管理")
	click(t, tt, "重命名 Alpha")
	tt.Resize(360, 600)
	tt.Frame()
	checkWidth(t, tt, 360)
	click(t, tt, "恢复为实例 ID")
	click(t, tt, "保存名称")
	waitText(t, tt, "当前配置 · Alpha")
	checkWidth(t, tt, 360)
	click(t, tt, "关闭")
	if device.LocalAVDInfo("Alpha").DisplayName != "Alpha" {
		t.Fatal("reset not saved")
	}
}

func TestAVDDisplaySettings(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ANDROID_AVD_HOME", root)
	dir := filepath.Join(root, "Alpha.avd")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Alpha.ini"), []byte("path="+dir+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.ini"), []byte("avd.id=Alpha\nhw.lcd.width=720\nhw.lcd.height=1280\nhw.lcd.density=240\n"), 0600); err != nil {
		t.Fatal(err)
	}
	b := newService()
	ac := b.actions()
	mode := device.AVDTablet
	ac.SetDefaultAVDMode = func(value string) error { mode = value; return nil }
	ac.DefaultAVDMode = func() string { return mode }
	ac.CreateAVD = func(_ context.Context, req device.AVDSetup, _ func(string)) error { b.requests <- req.Mode; return nil }
	ac.RunningAVDs = func(context.Context, string) ([]device.AVDTarget, error) { return nil, nil }
	ac.SetAVDMode = func(_ context.Context, id, adb, val string, _ func(string)) error {
		b.requests <- id + " " + val
		return nil
	}
	ac.SetAVDInstanceIcon = func(_ context.Context, id, path string, _ func(string)) error {
		b.requests <- id + " " + path
		return nil
	}
	ac.AVDInstanceIcon = func(string) []byte { return []byte("placeholder") }
	ac.AVDLauncher = ac.SetAVDMode
	a, tt := mount(t, b.snapshot(), ac)
	click(t, tt, "AVD 管理")
	waitText(t, tt, "已停止")
	click(t, tt, "默认模式")
	if err := tt.ChooseMenuItem("竖屏手机"); err != nil {
		t.Fatal(err)
	}
	click(t, tt, "新建 AVD")
	click(t, tt, "同意协议并安装")
	waitForCheck(t, a, tt)
	b.expect(t, device.AVDPhone)
	waitText(t, tt, "已停止")
	click(t, tt, "显示与图标 Alpha")
	if !tt.HasText("创建 AVD 快捷方式…") || !tt.HasText("更换图标…") {
		t.Fatal(tt.Texts())
	}
	tt.Resize(360, 600)
	tt.Frame()
	checkWidth(t, tt, 360)
	click(t, tt, "恢复默认图标")
	waitForCheck(t, a, tt)
	b.expect(t, "Alpha ")
	click(t, tt, "横屏平板")
	click(t, tt, "应用显示模式")
	waitForCheck(t, a, tt)
	b.expect(t, "Alpha tablet")
}
