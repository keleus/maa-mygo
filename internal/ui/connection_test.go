package ui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/keleus/maa-mygo/internal/device"
	"github.com/keleus/maa-mygo/internal/model"
)

func TestAVDConnectionModes(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ANDROID_AVD_HOME", root)
	for _, name := range []string{"Alpha", "Beta", "Broken"} {
		if err := os.WriteFile(filepath.Join(root, name+".ini"), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	b := newService()
	dev := b.settings.Profiles[0].Device
	dev["launch"], dev["bluestacks_fullscreen"] = "/Applications/Example.app", true
	actions := b.actions()
	actions.ResolveAVD = func(_ context.Context, name, adb string, _ func(string)) (device.AVDTarget, error) {
		b.requests <- "resolve " + name
		if name == "Broken" {
			return device.AVDTarget{}, errors.New("未找到 ADB")
		}
		serial := map[string]string{"Alpha": "emulator-5554", "Beta": "emulator-5556"}[name]
		return device.AVDTarget{Name: name, Address: serial, ADB: "/sdk/platform-tools/adb"}, nil
	}
	a, tt := mount(t, b.snapshot(), actions)
	click(t, tt, "设备连接")
	replace(t, tt, "连接地址或设备序列号", "127.0.0.1:7788")
	replace(t, tt, "ADB 可执行文件", "/custom/adb")
	click(t, tt, "内置 AVD")
	click(t, tt, "取消")
	if len(b.requests) != 0 || !tt.HasText("127.0.0.1:7788") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "内置 AVD")
	tt.Resize(360, 600)
	tt.Frame()
	checkWidth(t, tt, 360)
	click(t, tt, "选择 Alpha")
	waitForCheck(t, a, tt)
	b.expect(t, "resolve Alpha")
	checkWidth(t, tt, 360)
	tt.Resize(960, 620)
	tt.Frame()
	if !tt.HasText("emulator-5554") || tt.HasText("ADB 可执行文件") || tt.HasText("启动应用") || dev["avd_name"] != "" {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "选择 AVD")
	click(t, tt, "选择 Broken")
	waitForCheck(t, a, tt)
	b.expect(t, "resolve Broken")
	if !tt.HasText("未找到 ADB") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "取消")
	if !tt.HasText("emulator-5554") {
		t.Fatal("failure replaced previous selection")
	}
	click(t, tt, "在后台启动模拟器")
	click(t, tt, "保存")
	got := b.settings.Profiles[0].Device
	if got["avd_name"] != "Alpha" || got["launch"] != "" || got["adb"] != "/sdk/platform-tools/adb" || got["bluestacks_fullscreen"] != false || got["launch_hidden"] != true {
		t.Fatal(got)
	}
	data, err := model.Encode(b.settings)
	if err != nil {
		t.Fatal(err)
	}
	b.settings, err = model.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	a, tt = mount(t, b.snapshot(), actions)
	click(t, tt, "设备连接")
	click(t, tt, "打开 AVD 管理")
	click(t, tt, "选择 Beta")
	click(t, tt, "使用此 AVD")
	waitForCheck(t, a, tt)
	b.expect(t, "resolve Beta")
	click(t, tt, "保存")
	if b.settings.Profiles[0].Device["avd_name"] != "Beta" {
		t.Fatal("switch lost")
	}
	click(t, tt, "ADB 调试")
	click(t, tt, "保存")
	got = b.settings.Profiles[0].Device
	if got["avd_name"] != "" || got["launch"] != "/Applications/Example.app" || got["address"] != "127.0.0.1:7788" || got["adb"] != "/custom/adb" || got["bluestacks_fullscreen"] != true || got["launch_hidden"] != false || b.settings.Profiles[0].ADBDebug != (model.ADBDebug{}) {
		t.Fatal(got)
	}
}

func TestAVDLegacyConnectionAndPlayCover(t *testing.T) {
	t.Setenv("ANDROID_AVD_HOME", t.TempDir())
	b := newService()
	d := b.settings.Profiles[0].Device
	d["avd_name"], d["address"] = "Legacy", "emulator-5564"
	_, tt := mount(t, b.snapshot(), b.actions())
	click(t, tt, "设备连接")
	if !tt.HasText("Legacy") || tt.HasText("ADB 可执行文件") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "ADB 调试")
	if !tt.HasText("emulator-5564") || !tt.HasText("ADB 可执行文件") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "内置 AVD")
	if !tt.HasText("未发现本机虚拟机") || !tt.HasText("新建 AVD") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "取消")
	click(t, tt, "放弃")
	click(t, tt, "放弃更改")
	click(t, tt, "PlayCover")
	if tt.HasText("内置 AVD") || !tt.HasText("截图方式") {
		t.Fatal(tt.Texts())
	}
	replace(t, tt, "连接地址", "localhost:1717")
	click(t, tt, "保存")
	if b.settings.Profiles[0].Device["avd_name"] != "" {
		t.Fatal("PlayCover retained AVD")
	}
}
