package ui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/device"
	"github.com/keleus/maa-mygo/internal/workbench"
)

func TestAVDListExitExternalInstance(t *testing.T) {
	t.Setenv("ANDROID_AVD_HOME", t.TempDir())
	b := newService()
	actions := b.actions()
	external := device.AVDTarget{Name: "Studio", Address: "emulator-5562", ADB: "/sdk/adb"}
	var closed atomic.Bool
	actions.RunningAVDs = func(context.Context, string) ([]device.AVDTarget, error) {
		if closed.Load() {
			return nil, nil
		}
		return []device.AVDTarget{external}, nil
	}
	actions.RunningAVDInfo = func(_ context.Context, target device.AVDTarget) device.AVDInfo {
		if target != external {
			return device.AVDInfo{}
		}
		return device.AVDInfo{Android: "13", API: 33, ABI: "x86_64"}
	}
	actions.CloseAVD = func(_ context.Context, target device.AVDTarget, _ func(string)) error {
		if target != external {
			return errors.New("unexpected exit target")
		}
		closed.Store(true)
		return nil
	}
	a, tt := mount(t, b.snapshot(), actions)
	click(t, tt, "AVD 管理")
	waitText(t, tt, "运行中 · emulator-5562")
	waitText(t, tt, "Android 13 · API 33 · x86_64")
	if tt.HasText("重命名 Studio") {
		t.Fatal("offered rename for unregistered emulator")
	}
	if !tt.HasText("本机 AVD · 1") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "退出 Studio emulator-5562")
	waitForCheck(t, a, tt)
	waitText(t, tt, "本机 AVD · 0")
	if !closed.Load() || tt.HasText("运行中 · emulator-5562") || a.doc.Peek().changed() {
		t.Fatal(tt.Texts())
	}
}

func TestAVDListStartViewAndExit(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ANDROID_AVD_HOME", root)
	for _, name := range []string{"Alpha", "Beta"} {
		if err := os.WriteFile(filepath.Join(root, name+".ini"), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	b := newService()
	actions := b.actions()
	first := device.AVDTarget{Name: "Alpha", Address: "emulator-5554", ADB: "/sdk/adb"}
	second := device.AVDTarget{Name: "Beta", Address: "emulator-5560", ADB: "/sdk/adb"}
	var running, failed atomic.Bool
	var scans atomic.Int32
	actions.RunningAVDs = func(context.Context, string) ([]device.AVDTarget, error) {
		scans.Add(1)
		if failed.Load() {
			return nil, errors.New("读取状态失败")
		}
		if running.Load() {
			return []device.AVDTarget{first, second}, nil
		}
		return []device.AVDTarget{first}, nil
	}
	actions.StartAVD = func(_ context.Context, name, adb string, hidden bool, _ func(string)) error {
		b.requests <- "start " + name
		running.Store(true)
		return nil
	}
	actions.ViewAVD = func(target device.AVDTarget, control bool) error {
		if !control {
			t.Error("idle viewer should be interactive")
		}
		b.requests <- "view " + target.Name + " " + target.Address
		return nil
	}
	actions.CloseAVD = func(_ context.Context, target device.AVDTarget, _ func(string)) error {
		b.requests <- "close " + target.Name + " " + target.Address
		running.Store(false)
		return nil
	}
	a, tt := mount(t, b.snapshot(), actions)
	click(t, tt, "设备连接")
	click(t, tt, "打开 AVD 管理")
	waitText(t, tt, "运行中 · emulator-5554")
	if !tt.HasText("已停止") || len(b.requests) != 0 {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "查看 Alpha emulator-5554")
	b.expect(t, "view Alpha emulator-5554")
	click(t, tt, "启动 Beta")
	waitForCheck(t, a, tt)
	b.expect(t, "start Beta")
	waitText(t, tt, "运行中 · emulator-5560")
	tt.Resize(360, 600)
	tt.Frame()
	checkWidth(t, tt, 360)
	click(t, tt, "退出 Beta emulator-5560")
	waitForCheck(t, a, tt)
	b.expect(t, "close Beta emulator-5560")
	waitText(t, tt, "已停止")
	if !tt.HasText("运行中 · emulator-5554") || a.avdEdit.Peek() == nil || a.doc.Peek().changed() || len(b.requests) != 0 {
		t.Fatal(tt.Texts())
	}
	failed.Store(true)
	tt.Advance(5 * time.Second)
	waitText(t, tt, "状态未知")
	if tt.HasText("已停止") || !tt.HasText("读取状态失败") {
		t.Fatal(tt.Texts())
	}
	failed.Store(false)
	tt.Advance(5 * time.Second)
	waitText(t, tt, "运行中 · emulator-5554")
	click(t, tt, "关闭")
	before := scans.Load()
	tt.Advance(10 * time.Second)
	if scans.Load() != before {
		t.Fatal("polled after list closed")
	}
}

func TestAVDSidebarManagement(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ANDROID_AVD_HOME", root)
	b := newService()
	actions := b.actions()
	target := device.AVDTarget{Name: "Alpha", Address: "emulator-5554", ADB: "/sdk/adb"}
	var scans atomic.Int32
	actions.RunningAVDs = func(context.Context, string) ([]device.AVDTarget, error) {
		scans.Add(1)
		return nil, nil
	}
	actions.ResolveAVD = func(context.Context, string, string, func(string)) (device.AVDTarget, error) { return target, nil }
	actions.AVDApps = func(context.Context, string, string, func(string)) (device.AVDApps, error) {
		return device.AVDApps{Target: target, Packages: []string{"com.android.settings"}}, nil
	}
	a, tt := mount(t, b.snapshot(), actions)
	tt.Resize(1160, 774)
	click(t, tt, "AVD 管理")
	waitText(t, tt, "未发现本机虚拟机")
	if a.page.Peek() != avdPage || a.modal() || a.doc.Peek().changed() {
		t.Fatal("sidebar should show a standalone management page")
	}
	click(t, tt, "新建 AVD")
	click(t, tt, "取消")
	if err := os.WriteFile(filepath.Join(root, "Alpha.ini"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	click(t, tt, "刷新")
	waitText(t, tt, "已停止")
	click(t, tt, "选择 Alpha")
	click(t, tt, "启动并查看应用")
	waitForCheck(t, a, tt)
	waitText(t, tt, "创建 Mac 快捷方式…")
	click(t, tt, "关闭")
	click(t, tt, "使用此 AVD")
	waitForCheck(t, a, tt)
	waitText(t, tt, "当前配置 · Alpha")
	waitText(t, tt, "已停止")
	if a.modal() || !a.doc.Peek().changed() || b.settings.Profiles[0].Device["avd_name"] != "" {
		t.Fatal("binding should only change the draft")
	}
	click(t, tt, "设备连接")
	if !tt.HasText(target.Address) {
		t.Fatal(tt.Texts())
	}
	before := scans.Load()
	tt.Advance(10 * time.Second)
	if scans.Load() != before {
		t.Fatal("list continued scanning after navigation")
	}
	tt.Key(ui.Cmd, ui.Key9)
	waitText(t, tt, "当前配置 · Alpha")
}

func TestScheduledAVDViewWhileBusy(t *testing.T) {
	t.Setenv("ANDROID_AVD_HOME", t.TempDir())
	b := newService()
	actions := b.actions()
	target := device.AVDTarget{Name: "Scheduled", Address: "emulator-5564", ADB: "/sdk/adb"}
	var scans atomic.Int32
	actions.RunningAVDs = func(context.Context, string) ([]device.AVDTarget, error) {
		scans.Add(1)
		return []device.AVDTarget{target}, nil
	}
	actions.ViewAVD = func(got device.AVDTarget, control bool) error {
		if got != target || control {
			t.Fatalf("unexpected scheduled viewer: %v control=%v", got, control)
		}
		b.requests <- "view"
		return nil
	}
	actions.CloseAVD = func(context.Context, device.AVDTarget, func(string)) error {
		t.Fatal("closed running task's AVD")
		return nil
	}
	a, tt := mount(t, b.snapshot(), actions)
	a.live.Set(workbench.Status{Busy: true, Title: "定时运行"})
	tt.Frame()
	click(t, tt, "AVD 管理")
	waitText(t, tt, "运行中 · emulator-5564")
	click(t, tt, "刷新")
	waitText(t, tt, "运行中 · emulator-5564")
	if scans.Load() < 2 {
		t.Fatal("refresh blocked")
	}
	if x, ok := tt.AccessNamed("退出 Scheduled emulator-5564"); !ok || !x.Disabled {
		t.Fatal("exit must stay disabled")
	}
	click(t, tt, "查看 Scheduled emulator-5564")
	b.expect(t, "view")
	click(t, tt, "设备连接")
	click(t, tt, "打开 AVD 管理")
	waitText(t, tt, "运行中 · emulator-5564")
	click(t, tt, "查看 Scheduled emulator-5564")
	b.expect(t, "view")
}
