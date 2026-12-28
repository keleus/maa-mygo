package host

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo"
)

var loadNotifications = sync.OnceValue(func() error {
	_, err := purego.Dlopen("/System/Library/Frameworks/UserNotifications.framework/UserNotifications", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	return err
})

func pool() func() {
	runtime.LockOSThread()
	autorelease := objc.ID(objc.GetClass("NSAutoreleasePool")).Send(objc.RegisterName("new"))
	return func() { autorelease.Send(objc.RegisterName("drain")); runtime.UnlockOSThread() }
}

func notification(ctx context.Context, text string, request bool) error {
	exe, err := os.Executable()
	if err != nil || filepath.Ext(filepath.Dir(filepath.Dir(filepath.Dir(exe)))) != ".app" || !mygo.App.IsReady() {
		return errors.New("请从应用包启动以使用本地通知")
	}
	if err := loadNotifications(); err != nil {
		return err
	}
	defer pool()()
	center := objc.ID(objc.GetClass("UNUserNotificationCenter")).Send(objc.RegisterName("currentNotificationCenter"))
	if center == 0 {
		return errors.New("系统通知服务不可用")
	}
	answer := make(chan bool, 1)
	if request {
		block := objc.NewBlock(func(_ objc.Block, ok bool, _ objc.ID) { answer <- ok })
		center.Send(objc.RegisterName("requestAuthorizationWithOptions:completionHandler:"), uintptr(7), uintptr(block))
		block.Release()
	} else {
		// ShowContext asks for authorization on its first call. Check the system
		// grant beforehand so a background timer never prompts for permission.
		block := objc.NewBlock(func(_ objc.Block, settings objc.ID) {
			status := uintptr(settings.Send(objc.RegisterName("authorizationStatus")))
			answer <- status == 2 || status == 3 || status == 4
		})
		center.Send(objc.RegisterName("getNotificationSettingsWithCompletionHandler:"), uintptr(block))
		block.Release()
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Minute):
		return errors.New("查询通知权限超时")
	case allowed := <-answer:
		if !allowed {
			return errors.New("未允许通知，请在系统设置中为 MaaMyGO 开启")
		}
		if request {
			return nil
		}
		return mygo.NewNotification(mygo.NotificationOptions{Title: "MaaMyGO", Body: text}).ShowContext(ctx)
	}
}

// Resolve the precise NSRunningApplication behind the listening PID. A
// process name or a bundle-wide quit command could close another instance.
func closePlayer(ctx context.Context, pid int32, launch, port string) error {
	defer pool()()
	app := objc.ID(objc.GetClass("NSRunningApplication")).Send(objc.RegisterName("runningApplicationWithProcessIdentifier:"), pid)
	if app == 0 {
		return errors.New("ADB 监听程序不是可控制的应用")
	}
	path := func(name string) string {
		url := app.Send(objc.RegisterName(name))
		if url == 0 {
			return ""
		}
		p := url.Send(objc.RegisterName("path"))
		if p == 0 {
			return ""
		}
		return objc.Send[string](p, objc.RegisterName("UTF8String"))
	}
	if !allowedPlayer(launch, path("bundleURL"), path("executableURL"), port) {
		return errors.New("端口对应的应用与所选模拟器不匹配")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !objc.Send[bool](app, objc.RegisterName("terminate")) {
		return errors.New("模拟器未接受退出请求")
	}
	for !objc.Send[bool](app, objc.RegisterName("isTerminated")) {
		select {
		case <-ctx.Done():
			return errors.New("无法确认模拟器已退出，已跳过后续操作")
		case <-time.After(250 * time.Millisecond):
		}
	}
	return nil
}
