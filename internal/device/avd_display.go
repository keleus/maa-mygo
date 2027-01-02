package device

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/keleus/maa-mygo/internal/model"
)

const (
	AVDTablet = "tablet"
	AVDPhone  = "phone"
)

type avdPanel struct {
	width, height, density int
	orientation            string
}

var avdPanels = map[string]avdPanel{
	AVDTablet: {1280, 720, 160, "landscape"},
	AVDPhone:  {720, 1280, 240, "portrait"},
}

func (p avdPanel) properties() map[string]string {
	return map[string]string{
		"hw.lcd.width":          strconv.Itoa(p.width),
		"hw.lcd.height":         strconv.Itoa(p.height),
		"hw.lcd.density":        strconv.Itoa(p.density),
		"hw.initialOrientation": p.orientation,
	}
}

// Instance icons follow the registration ID through display-name changes.
// The encoded key is also safe for long IDs and IDs containing dots.
func AVDIconID(id string) string {
	sum := sha256.Sum256([]byte(id))
	return fmt.Sprintf("instance-%x", sum[:24])
}

func SetAVDMode(ctx context.Context, id, adb, mode string) error {
	e := defaultEnv()
	if e.testMode() {
		return errors.New("测试模式禁止更改 AVD 显示模式")
	}
	return e.setAVDMode(ctx, id, adb, mode)
}

func (e *env) setAVDMode(ctx context.Context, id, adb, mode string) error {
	panel, ok := avdPanels[mode]
	if !ok || !model.ValidAVDName(id) {
		return errors.New("AVD 或显示模式无效")
	}
	running, err := e.runningAVDs(ctx, adb)
	if err != nil {
		return fmt.Errorf("无法确认 AVD 已停止 · %w", err)
	}
	for _, t := range running {
		if t.Name == id {
			return errors.New("请先退出该 AVD，再切换显示模式")
		}
	}
	return updateAVDConfig(id, panel.properties(), func(path string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		// A booting emulator may not have registered with ADB yet.
		for _, lock := range []string{"hardware-qemu.ini.lock", "userdata-qemu.img.lock"} {
			if _, err := os.Lstat(filepath.Join(filepath.Dir(path), lock)); !os.IsNotExist(err) {
				return errors.New("AVD 文件仍在使用，请稍后重试")
			}
		}
		return nil
	})
}
