package transfer

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/keleus/maa-mygo/internal/copilot"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/store"
)

// ReadImport accepts a normal document selected by the user. In a test, even
// explicitly named files have to stay inside the isolated fixture directory.
func ReadImport(home, path string) ([]byte, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(filepath.Ext(absolute), ".json") {
		return nil, errors.New("请选择 JSON 配置文件")
	}
	if store.TestMode() {
		real, err := filepath.EvalSymlinks(absolute)
		if err != nil {
			return nil, err
		}
		rel, err := filepath.Rel(home, real)
		if err != nil || !filepath.IsLocal(rel) {
			return nil, errors.New("请选择测试目录内的 JSON 配置文件")
		}
	}
	return store.ReadDocument(absolute, maxImportBytes)
}

// ExportFile publishes a complete, sanitized profile without overwriting
// user files or administrative state such as installation.json.
func ExportFile(home, path string, profile model.Profile) error {
	path, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if !strings.EqualFold(filepath.Ext(path), ".json") {
		return errors.New("导出路径应以 .json 结尾")
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return err
	}
	target := filepath.Join(parent, filepath.Base(path))
	rel, err := filepath.Rel(home, target)
	if err != nil {
		return err
	}
	if store.TestMode() {
		if !filepath.IsLocal(rel) || filepath.Dir(rel) != "." || reserved(rel) {
			return errors.New("请导出到测试目录中的新文件")
		}
	} else if filepath.IsLocal(rel) {
		return errors.New("请在应用数据目录以外选择导出位置")
	}
	data, err := Export(profile)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(parent, ".maa-export-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err = os.Link(f.Name(), target); errors.Is(err, os.ErrExist) {
		return errors.New("导出文件已存在，请另选文件名")
	}
	return err
}

func reserved(name string) bool {
	switch strings.ToLower(name) {
	case "settings.json", "installation.json", "task-selection.json":
		return true
	}
	return false
}

// ImportAt preserves edited Windows operations from the sibling copilot
// directory only. Neither absolute paths nor arbitrary site IDs are opened.
func ImportAt(ctx context.Context, home, path string, current *model.Settings, data []byte) (*model.Settings, string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, "", err
	}
	dir := filepath.Join(filepath.Dir(absolute), "copilot")
	return importWithCopies(current, data, func(source string) (model.Entry, bool, error) {
		var empty model.Entry
		if err := ctx.Err(); err != nil {
			return empty, false, err
		}
		source = strings.TrimPrefix(strings.ReplaceAll(source, `\`, "/"), "config/")
		name, ok := strings.CutPrefix(source, "copilot/")
		if !ok || filepath.Base(name) != name || !strings.EqualFold(filepath.Ext(name), ".json") {
			return empty, false, nil
		}
		if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
			return empty, false, nil
		}
		content, err := ReadImport(home, filepath.Join(dir, name))
		if err != nil {
			return empty, false, nil
		}
		content = bytes.TrimSpace(bytes.TrimPrefix(content, []byte{0xef, 0xbb, 0xbf}))
		if len(content) == 0 || content[0] != '{' {
			return empty, false, nil
		}
		entries, err := copilot.Inspect(ctx, home, nil, string(content))
		if err != nil {
			return empty, false, err
		}
		if len(entries) != 1 {
			return empty, false, errors.New("Windows 本地作业文件内容无效")
		}
		return entries[0], true, nil
	})
}
