package workbench

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/keleus/maa-mygo/internal/shift"
)

const rotationData = `{"title":"三班表","plans":[{"name":"早班","period":[["06:00","14:00"]],"rooms":{"Trade":[{"operators":["测试"]}]}},{"name":"晚班"}],"extra":9007199254740993}`

func TestShiftLibraryResolvesActiveLayersAndIndependentCopies(t *testing.T) {
	home := t.TempDir()
	lib := NewShiftLibrary(home)
	external := toolFile(t, home, "outside/未命名.json", rotationData)
	copyPath, err := lib.Import(external)
	if err != nil || copyPath == external || !shift.IsCopy(home, copyPath) {
		t.Fatal(copyPath, err)
	}
	if data, err := os.ReadFile(copyPath); err != nil || string(data) != rotationData {
		t.Fatal("import was not byte exact", err)
	}
	if items := lib.List(t.Context()); len(items) != 1 || items[0].Path != copyPath || !strings.Contains(items[0].Summary, "早班") {
		t.Fatal("local editing without a core", items)
	}
	toolRuntime(t, home, "101")
	toolFile(t, home, "runtime/v6.23.5/resource/custom_infrast/day.json", rotationData)
	override := toolFile(t, home, "resources/101/resource/custom_infrast/day.json", strings.Replace(rotationData, "三班表", "新版本", 1))
	toolFile(t, home, "resources/101/resource/custom_infrast/broken.json", `{"plans":[]}`)
	alias := filepath.Join(filepath.Dir(override), "link.json")
	if err := os.Symlink(external, alias); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{alias, "builtin://link.json", "builtin://../day.json", "builtin://broken.json", ""} {
		if _, err := lib.Preview(ref); err == nil {
			t.Errorf("accepted %q", ref)
		}
	}
	if rows := lib.List(t.Context()); len(rows) != 2 {
		t.Fatal("layer duplicates or invalid files", rows)
	}
	const key = "builtin://day.json"
	preview, err := lib.Preview(key)
	if err != nil || preview.Title != "新版本" || preview.Key != key {
		t.Fatal(preview, err)
	}
	d, err := lib.Open(key)
	if err != nil || !d.CopyOnly {
		t.Fatal(d, err)
	}
	snapshot := d.Clone()
	snapshot.Offset(15 * time.Minute)
	if d.Table.Plans[0].Periods[0][0].String() != "06:00" {
		t.Fatal("periods shared across editor snapshots")
	}
	result, err := lib.SaveCopy(snapshot)
	if err != nil || result == copyPath || result == override {
		t.Fatal(result, err)
	}
	if data, err := os.ReadFile(result); err != nil || !strings.Contains(string(data), "06:15") || !strings.Contains(string(data), "9007199254740993") || !strings.Contains(string(data), "测试") {
		t.Fatal("copy dropped rooms, times or extension data", string(data), err)
	}
	if data, err := os.ReadFile(override); err != nil || !strings.Contains(string(data), "06:00") {
		t.Fatal("original changed", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := lib.List(ctx); len(got) != 0 {
		t.Fatal("cancelled scan returned results", got)
	}
}

func TestShiftPreviewDoesNotAdvanceCursor(t *testing.T) {
	home := t.TempDir()
	lib := NewShiftLibrary(home)
	const key = "builtin://day.json"
	if n := lib.Next("daily", key, 1, 3); n != 1 {
		t.Fatal(n)
	}
	const progress = `{"builtin://day.json#1":5}`
	path := toolFile(t, home, "results/daily/Shifts.json", progress)
	for range 2 {
		if n := lib.Next("daily", key, 1, 3); n != 2 {
			t.Fatal(n)
		}
	}
	if n := lib.Next("daily", key, 0, 3); n != 0 {
		t.Fatal("independent start indices", n)
	}
	if n := lib.Next("other", key, 1, 3); n != 1 {
		t.Fatal("shared cursor across profiles", n)
	}
	if lib.Next("daily", key, 1, 0) != -1 || lib.Next("daily", key, 5, 3) != -1 || lib.Next("../", key, 0, 3) != -1 {
		t.Fatal("invalid cursor accepted")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != progress {
		t.Fatal("preview advanced cursor", err)
	}
}

func TestShiftLibraryRejectsOversizedAndInvalidPeriods(t *testing.T) {
	home := t.TempDir()
	lib := NewShiftLibrary(home)
	path := toolFile(t, home, "invalid.json", `{"plans":[{"period":[["09:00","bad"]]}]}`)
	if _, err := lib.Import(path); err == nil {
		t.Fatal("invalid periods imported")
	}
	if _, err := os.Stat(filepath.Join(home, "custom_infrast")); !os.IsNotExist(err) {
		t.Fatal("failed import left a managed copy")
	}
	if err := os.Truncate(path, shift.RuntimeFileSize+1); err != nil {
		t.Fatal(err)
	}
	if _, err := lib.Open(path); err == nil || !strings.Contains(err.Error(), "16 MB") {
		t.Fatal("runtime size limit not enforced", err)
	}
}
