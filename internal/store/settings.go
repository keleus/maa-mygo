package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/keleus/maa-mygo/internal/model"
)

const maxSettings = 64 << 20

// SettingsFile is used only by the process holding instance.lock. Retain the
// last read bytes so an external edit or broken file is never silently reset.
type SettingsFile struct {
	home     string
	original []byte
}

func LoadSettings(home string) (*SettingsFile, *model.Settings, error) {
	f := &SettingsFile{home: home}
	data, err := ReadDocument(f.path(), maxSettings)
	if errors.Is(err, os.ErrNotExist) {
		return f, model.Default(), nil
	}
	if err != nil {
		return nil, nil, err
	}
	s, err := model.Decode(data)
	if err != nil {
		return nil, nil, fmt.Errorf("配置无效，已保留原文件 · %w", err)
	}
	f.original = data
	return f, s, nil
}

func (f *SettingsFile) path() string { return filepath.Join(f.home, "settings.json") }

func (f *SettingsFile) Save(settings *model.Settings) error {
	data, err := model.Encode(settings)
	if err != nil {
		return err
	}
	if len(data) > maxSettings {
		return errors.New("配置过大，未保存")
	}
	current, err := ReadDocument(f.path(), maxSettings)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if (err == nil) != (f.original != nil) || !bytes.Equal(current, f.original) {
		return errors.New("配置文件已被外部修改，请重新打开后再编辑")
	}
	if bytes.Equal(data, current) {
		return nil
	}
	if err := ReplaceDocument(f.path(), data); err != nil {
		return fmt.Errorf("保存配置失败 · %w", err)
	}
	f.original = data
	return nil
}

func (f *SettingsFile) selections() map[string]string {
	data, err := ReadDocument(filepath.Join(f.home, "task-selection.json"), 1<<20)
	m := make(map[string]string)
	if err == nil && json.Unmarshal(data, &m) == nil && m != nil {
		return m
	}
	return map[string]string{}
}

func (f *SettingsFile) Selection(p model.Profile) string {
	id := f.selections()[p.ID]
	if p.TaskIndex(id) >= 0 {
		return id
	}
	if len(p.Tasks) > 0 {
		return p.Tasks[0].ID
	}
	return ""
}

func (f *SettingsFile) Remember(profileID, taskID string) error {
	m := f.selections()
	if m[profileID] == taskID {
		return nil
	}
	if taskID == "" {
		delete(m, profileID)
	} else {
		m[profileID] = taskID
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return ReplaceDocument(filepath.Join(f.home, "task-selection.json"), append(data, '\n'))
}
