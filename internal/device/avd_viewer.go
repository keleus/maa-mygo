package device

import (
	"context"
	"errors"
	"slices"

	"github.com/keleus/maa-mygo/internal/avdscreen"
)

func (e *env) viewerDevice(t AVDTarget) (deviceConfig, error) {
	if e.testMode() {
		return deviceConfig{}, errors.New("测试模式禁止操作模拟器")
	}
	d, err := t.config()
	if err != nil {
		return d, err
	}
	if err := e.checkADBFile(d.adb); err != nil {
		return d, err
	}
	return d, nil
}

// AVDDisplay reads logical display 0. EmulatorController reports the
// accelerometer, which can stay in portrait when a game requests landscape.
func AVDDisplay(ctx context.Context, t AVDTarget) avdscreen.Display {
	e := defaultEnv()
	d, err := e.viewerDevice(t)
	if err != nil || e.checkAVD(ctx, d) != nil {
		return avdscreen.Display{}
	}
	r, err := e.run(ctx, e.adbTimeout, d.adb, "-s", d.address, "shell", avdscreen.Query)
	if err != nil || !r.Success {
		return avdscreen.Display{}
	}
	return avdscreen.Parse(r.Text)
}

// ViewerApps never starts a missing device or changes a task profile.
func ViewerApps(ctx context.Context, t AVDTarget) ([]string, error) {
	e := defaultEnv()
	d, err := e.viewerDevice(t)
	if err != nil {
		return nil, err
	}
	return e.launchers(ctx, d)
}

func OpenViewerApp(ctx context.Context, t AVDTarget, pkg string) error {
	e := defaultEnv()
	d, err := e.viewerDevice(t)
	if err != nil {
		return err
	}
	return e.launchAVDApp(ctx, d, pkg)
}

// Prefer the profile's game when multiple regional clients are installed.
func ViewerGame(packages []string, client string) string {
	if pkg := androidGames[client]; pkg != "" && slices.Contains(packages, pkg) {
		return pkg
	}
	for _, pkg := range packages {
		if AVDGameClient(pkg) != "" {
			return pkg
		}
	}
	return ""
}
