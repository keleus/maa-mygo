package device

import (
	"context"
	"errors"
	"strings"

	"github.com/keleus/maa-mygo/internal/model"
)

// RunningAVDs reports only instances whose name was verified at the live
// console port. A partial error means unlisted names have unknown status.
func RunningAVDs(ctx context.Context, adb string) ([]AVDTarget, error) {
	return defaultEnv().runningAVDs(ctx, adb)
}

func (e *env) runningAVDs(ctx context.Context, adb string) ([]AVDTarget, error) {
	adb, err := e.avdADB(adb)
	if err != nil {
		return nil, err
	}
	r, err := e.run(ctx, e.adbTimeout, adb, "devices")
	if err != nil {
		return nil, err
	}
	if !r.Success || !strings.Contains(r.Text, "List of devices attached") {
		return nil, errors.New("无法读取 ADB 设备列表")
	}
	var targets []AVDTarget
	var incomplete error
	for _, entry := range parseDevices(r.Text) {
		if _, ok := model.AVDPort(entry.serial); !ok {
			continue
		}
		name, err := e.avdName(ctx, adb, entry.serial)
		if err != nil || !model.ValidAVDName(name) {
			incomplete = errors.New("部分模拟器尚未就绪，无法确认全部运行状态")
			continue
		}
		targets = append(targets, AVDTarget{Name: name, Address: entry.serial, ADB: adb})
	}
	return targets, incomplete
}
