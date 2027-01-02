// Package host contains the few operations that affect the host Mac. The
// resident service decides when a saved completion action is still applicable.
package host

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/keleus/maa-mygo/internal/device"
	"github.com/keleus/maa-mygo/internal/store"
)

func PreventSleep(ctx context.Context, enabled bool) func() {
	if !enabled || store.TestMode() || runtime.GOOS != "darwin" {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(ctx, "/usr/bin/caffeinate", "-i", "-w", strconv.Itoa(os.Getpid()))
	if err := cmd.Start(); err != nil {
		cancel()
		return func() {}
	}
	return func() { cancel(); _ = cmd.Wait() }
}

func Notify(ctx context.Context, text string) error {
	if store.TestMode() {
		return nil
	}
	return notification(ctx, text, false)
}

func RequestNotifications(ctx context.Context) error {
	if store.TestMode() {
		return errors.New("测试不会请求系统权限")
	}
	return notification(ctx, "", true)
}

func target(d map[string]any) (string, bool, error) {
	address, _ := d["address"].(string)
	if d["touch"] == "MacPlayTools" {
		return "", false, errors.New("PlayCover 没有安卓模拟器")
	}
	number, avd := strings.CutPrefix(address, "emulator-")
	if !avd {
		host, port, err := net.SplitHostPort(address)
		if err != nil || !slices.Contains([]string{"127.0.0.1", "::1", "localhost"}, host) {
			return "", false, errors.New("仅支持关闭指定的本地模拟器")
		}
		number = port
	}
	n, err := strconv.ParseUint(number, 10, 16)
	if err != nil || n == 0 || strconv.FormatUint(n, 10) != number {
		return "", false, errors.New("模拟器端口无效")
	}
	return number, avd, nil
}

func listener(output string) (int32, error) {
	fields := strings.Fields(output)
	if len(fields) > 0 {
		n, err := strconv.ParseInt(fields[0], 10, 32)
		if err == nil && n > 1 && !slices.ContainsFunc(fields, func(s string) bool { return s != fields[0] }) {
			return int32(n), nil
		}
	}
	return 0, errors.New("无法唯一确定模拟器进程")
}

func allowedPlayer(launch, bundle, exe, port string) bool {
	if bundle != "" {
		names := []string{"BlueStacks Desktop.app", "BlueStacks Air.app", "BlueStacks.app", "MuMuPlayer.app", "MuMuPlayer Pro.app", "MuMuPlayerPro.app"}
		return (launch == "" || filepath.Clean(launch) == bundle) && slices.Contains(names, filepath.Base(bundle))
	}
	if (launch != "" && launch != device.BlueStacksApp) || exe != "/Library/Application Support/BlueStacks_polar/bin/player" {
		return false
	}
	return slices.Contains(device.BlueStacksAddresses(), "127.0.0.1:"+port)
}

// Queue completion actions require a countdown and a fresh schedule check.
// AVD management can also request a confirmed close for one named instance.
func Perform(ctx context.Context, action string, d map[string]any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if store.TestMode() || runtime.GOOS != "darwin" {
		return errors.New("当前环境禁止执行系统操作")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	switch action {
	case "sleep":
		return exec.CommandContext(ctx, "/usr/bin/pmset", "sleepnow").Run()
	case "shutdown":
		return exec.CommandContext(ctx, "/usr/bin/osascript", "-e", `tell application "System Events" to shut down`).Run()
	case "close_emulator":
		port, avd, err := target(d)
		if err != nil {
			return err
		}
		if !avd {
			out, err := exec.CommandContext(ctx, "/usr/sbin/lsof", "-nP", "-a", "-iTCP:"+port, "-sTCP:LISTEN", "-t").Output()
			if err != nil {
				return errors.New("没有找到指定 ADB 端口的模拟器进程")
			}
			pid, err := listener(string(out))
			if err != nil {
				return err
			}
			launch, _ := d["launch"].(string)
			return closePlayer(ctx, pid, launch, port)
		}
		adb, _ := d["adb"].(string)
		address := "emulator-" + port
		if !filepath.IsAbs(adb) {
			return errors.New("请输入有效的 ADB 路径")
		}
		if err := device.CheckAVD(ctx, d); err != nil {
			return err
		}
		out, err := exec.CommandContext(ctx, adb, "-s", address, "emu", "kill").CombinedOutput()
		if err != nil || strings.Contains(string(out), "KO:") {
			return fmt.Errorf("模拟器 %s 未接受退出请求", address)
		}
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(400 * time.Millisecond):
			}
			out, err = exec.CommandContext(ctx, adb, "devices").Output()
			if err != nil || !strings.Contains(string(out), "List of devices attached") {
				return errors.New("无法确认模拟器已退出，已跳过后续操作")
			}
			if !slices.Contains(strings.Fields(string(out)), address) {
				return nil
			}
		}
	}
	return errors.New("未知完成后动作")
}
