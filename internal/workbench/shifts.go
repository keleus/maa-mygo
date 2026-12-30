package workbench

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/keleus/maa-mygo/internal/plan"
	"github.com/keleus/maa-mygo/internal/shift"
)

// ShiftLibrary is independent of queue persistence. Reading a table, previewing
// a rotation or editing a copy never changes the saved queue or its cursor.
type ShiftLibrary struct{ home string }

func NewShiftLibrary(home string) *ShiftLibrary { return &ShiftLibrary{home} }

func (l *ShiftLibrary) List(ctx context.Context) []Result {
	_, layers := activeResources(l.home)
	files := make(map[string]string)
	collect := func(dir string, builtin bool) {
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() {
			return
		}
		entries, _ := os.ReadDir(dir)
		for _, f := range entries {
			if ctx.Err() != nil {
				return
			}
			name := f.Name()
			if !f.Type().IsRegular() || !strings.HasSuffix(name, ".json") || strings.ContainsAny(name, "\\\r\n") {
				continue
			}
			path := filepath.Join(dir, name)
			key := path
			if builtin {
				key = "builtin://" + name
			}
			files[key] = path
		}
	}
	for _, layer := range layers {
		collect(filepath.Join(layer, "resource", "custom_infrast"), true)
	}
	collect(filepath.Join(l.home, "custom_infrast"), false)
	var rows []Result
	modified := make(map[string]time.Time)
	for key, path := range files {
		if ctx.Err() != nil {
			return nil
		}
		table, err := l.read(key, path)
		if err != nil {
			continue
		}
		detail := filepath.Base(path)
		if !strings.HasPrefix(key, "builtin://") {
			if info, err := os.Lstat(path); err == nil {
				modified[key] = info.ModTime()
				detail = info.ModTime().Format("01/02 15:04:05") + " · " + table.Plans[0].Label()
			}
		}
		rows = append(rows, Result{Name: table.Title, Path: key, Summary: fmt.Sprintf("%d 班 · %s", len(table.Plans), detail)})
	}
	slices.SortFunc(rows, func(a, b Result) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), modified[b.Path].Compare(modified[a.Path]), cmp.Compare(a.Path, b.Path))
	})
	return rows
}

func (l *ShiftLibrary) resolve(key string) (string, error) {
	var layers []string
	if strings.HasPrefix(key, "builtin://") {
		_, layers = activeResources(l.home)
	}
	return shift.ResolvePath(layers, key)
}

// Verification rejects symlinks and files larger than 16 MiB. Use the same
// limit here so choosing a table cannot offer an unusable file to the runner.
func checkShiftFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("找不到排班表 · %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() > shift.RuntimeFileSize {
		return fmt.Errorf("请选择不超过 16 MB 的排班表文件，不能使用符号链接")
	}
	return nil
}

func (l *ShiftLibrary) read(key, path string) (*shift.Table, error) {
	if err := checkShiftFile(path); err != nil {
		return nil, err
	}
	return shift.ReadManaged(l.home, key, path)
}

func (l *ShiftLibrary) Preview(key string) (*shift.Table, error) {
	path, err := l.resolve(key)
	if err != nil {
		return nil, err
	}
	return l.read(key, path)
}

func (l *ShiftLibrary) Next(profileID, key string, initial, count int) int {
	return plan.NextShift(l.home, profileID, key, initial, count)
}

func (l *ShiftLibrary) Open(key string) (*shift.Draft, error) {
	path, err := l.resolve(key)
	if err != nil {
		return nil, err
	}
	if err := checkShiftFile(path); err != nil {
		return nil, err
	}
	return shift.OpenManaged(l.home, key, path)
}

func (l *ShiftLibrary) Import(path string) (string, error) {
	d, err := l.Open(path)
	if err != nil {
		return "", err
	}
	return d.CopyOriginalToManaged(l.home)
}

// Always use a new file. Other task drafts, queued runs and even a worker
// already running may reference the old copy by its absolute pathname.
func (l *ShiftLibrary) SaveCopy(d *shift.Draft, rooms ...shift.Room) (string, error) {
	return d.SaveManagedCopy(l.home, rooms...)
}
