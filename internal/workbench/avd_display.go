package workbench

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/keleus/maa-mygo/internal/device"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/store"
)

func (s *service) defaultAVDMode() string {
	data, _ := store.ReadDocument(filepath.Join(s.editor.home, "avd-default-mode"), 32)
	if string(data) == device.AVDPhone {
		return device.AVDPhone
	}
	return device.AVDTablet
}

func (s *service) setDefaultAVDMode(mode string) error {
	if mode != device.AVDTablet && mode != device.AVDPhone {
		return errors.New("显示模式无效")
	}
	return store.ReplaceDocument(filepath.Join(s.editor.home, "avd-default-mode"), []byte(mode))
}

func (s *service) setAVDMode(ctx context.Context, id, adb, mode string, log func(string)) error {
	return s.manual(ctx, "avd-mode", log, func(ctx context.Context, log func(string)) error {
		return device.SetAVDMode(ctx, id, adb, mode)
	})
}

func (s *service) avdInstanceIcon(id string) []byte {
	data, _ := device.ReadProfileIcon(s.editor.home, device.AVDIconID(id))
	return data
}

func (s *service) setAVDInstanceIcon(ctx context.Context, id, path string, log func(string)) error {
	if !model.ValidAVDName(id) {
		return errors.New("AVD 标识无效")
	}
	return s.manual(ctx, "avd-instance-icon", log, func(ctx context.Context, log func(string)) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		key := device.AVDIconID(id)
		var err error
		if path == "" {
			err = device.ClearProfileIcon(s.editor.home, key)
		} else {
			err = device.SaveProfileIconFromFile(s.editor.home, key, path)
		}
		if err == nil {
			s.viewers.refreshInstanceIcon(id)
		}
		return err
	})
}

func (s *service) avdLauncher(ctx context.Context, id, adb, path string, log func(string)) error {
	return s.manual(ctx, "avd-launcher", log, func(ctx context.Context, log func(string)) error {
		target, err := device.ResolveAVD(ctx, s.editor.settings(), id, adb)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return device.CreateAVDLauncher(target, path, s.avdInstanceIcon(id))
	})
}
