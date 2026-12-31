package workbench

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/keleus/maa-mygo/internal/catalog"
	"github.com/keleus/maa-mygo/internal/daily"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/push"
	"github.com/keleus/maa-mygo/internal/rest"
	"github.com/keleus/maa-mygo/internal/store"
	"github.com/keleus/maa-mygo/internal/worker"
)

const toolOperation = `{"stage_name":"main_01-07","doc":{"title":"主线作业"},"opers":[{"name":"棘刺"}],"actions":[{"type":"SpeedUp"}]}`

func toolFile(t *testing.T, home, rel, text string) string {
	t.Helper()
	path := filepath.Join(home, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func toolService(t *testing.T) *service {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MAA_MAC_HOME", home)
	t.Setenv("MAA_MAC_TEST", "1")
	file, cfg, err := store.LoadSettings(home)
	if err != nil {
		t.Fatal(err)
	}
	p := &cfg.Profiles[0]
	p.Notify, p.BackHome, p.ScheduledPower = true, true, true
	p.AfterQueue, p.ReminderMinutes = model.Actions{"close_game", "sleep"}, 5
	p.Device["launch"], p.Device["launch_hidden"], p.Device["bluestacks_fullscreen"] = filepath.Join(home, "Example.app"), true, true
	p.Push = map[string]any{"bark": map[string]any{"enabled": true, "target": "fixture-credential"}}
	if err := file.Save(cfg); err != nil {
		t.Fatal(err)
	}
	s := newService(home, file, cfg, worker.Runner{})
	s.performRun = func(context.Context, model.Profile, string, *rest.Revisit, func(string)) error {
		t.Fatal("unexpected worker request")
		return nil
	}
	t.Cleanup(s.close)
	return s
}

func TestOneShotToolsDoNotInheritAutomation(t *testing.T) {
	s := toolService(t)
	video := toolFile(t, s.editor.home, "sample.mp4", "fixture")
	if err := s.perform(t.Context(), "copilot-add", toolOperation, nil); err != nil {
		t.Fatal(err)
	}
	before := s.editor.settings()
	calls := 0
	for _, tc := range []struct{ action, arg, kind, mode string }{
		{"recognize", "Depot", "Depot", "Run"}, {"recognize", "OperBox", "OperBox", "Run"},
		{"recognize", "Recruit", "Recruit", "Run"}, {"video", video, "VideoRecognition", "Run"},
		{"copilot-verify", "", "Copilot", "Verify"}, {"copilot-run", "", "Copilot", "Run"},
	} {
		s.performRun = func(ctx context.Context, p model.Profile, mode string, visit *rest.Revisit, log func(string)) error {
			calls++
			if mode != tc.mode || visit != nil || p.ID != before.Profiles[0].ID || len(p.Tasks) != 1 || p.Tasks[0].Kind != tc.kind || !p.Tasks[0].Enabled {
				t.Fatalf("%s forwarded incorrect task or mode", tc.action)
			}
			if p.Notify || p.BackHome || p.ScheduledPower || p.ReminderMinutes != 0 || len(p.Push)+len(p.Timers)+len(p.AfterQueue) != 0 ||
				p.Device["launch"] != "" || p.Device["launch_hidden"] != false || p.Device["bluestacks_fullscreen"] != false {
				t.Fatalf("%s inherited automatic actions", tc.kind)
			}
			task := p.Tasks[0]
			if err := catalog.Validate(task.Kind, task.Params); err != nil {
				t.Fatal(err)
			}
			switch tc.kind {
			case "Recruit":
				want := map[string]any{"times": 0, "select": []any{}, "confirm": []any{}, "refresh": false, "force_refresh": false,
					"expedite": false, "set_time": false, "report_to_penguin": false, "report_to_yituliu": false}
				if !reflect.DeepEqual(task.Params, want) {
					t.Fatalf("unsafe recruitment params: %#v", task.Params)
				}
			case "VideoRecognition":
				if task.Params["filename"] != video {
					t.Fatal("lost local video path")
				}
			case "Copilot":
				if task.Params["filename"] != before.Profiles[0].Copilot.Single.Filename {
					t.Fatal("wrong operation")
				}
			}
			p.Device["address"] = "changed"
			return nil
		}
		if err := s.perform(t.Context(), tc.action, tc.arg, nil); err != nil {
			t.Fatalf("%s: %v", tc.action, err)
		}
	}
	if calls != 6 || !reflect.DeepEqual(before, s.editor.settings()) {
		t.Fatal("one-shot request modified the saved profile or ran extra tasks")
	}
}

func TestToolBoundariesAndCancellation(t *testing.T) {
	s := toolService(t)
	outside := toolFile(t, t.TempDir(), "outside.json", toolOperation)
	link := filepath.Join(s.editor.home, "alias.json")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ action, arg string }{
		{"recognize", "StartUp"}, {"recognize", "VideoRecognition"}, {"video", "sample.mp4"}, {"video", link},
		{"copilot-add", "maa://1\n" + outside}, {"copilot-add", link}, {"copilot-add", "maa://1"},
		{"import", outside}, {"import-roster", link}, {"import-daily", outside}, {"export", "relative.json"},
		{"daily", "365"}, {"request-notifications", ""}, {"test-push", ""}, {"detect-adb", ""},
		{"scheduled", ""}, {"rest", ""}, {"copilot-fetch", ""}, {"copilot-queue", ""},
	} {
		if err := s.perform(t.Context(), tc.action, tc.arg, nil); err == nil {
			t.Fatalf("allowed %s %q", tc.action, tc.arg)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.perform(ctx, "copilot-add", toolOperation, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: %v", err)
	}
	if strings.Contains(strings.Join(s.snapshot().Lines, "\n"), "fixture-credential") {
		t.Fatal("credential found in history")
	}
}

func TestToolBookSelectionAndDisabledQueue(t *testing.T) {
	s := toolService(t)
	home := s.editor.home
	path := toolFile(t, home, "mine.json", toolOperation)
	add := func(source string) {
		t.Helper()
		if err := s.perform(t.Context(), "copilot-add", source, nil); err != nil {
			t.Fatal(err)
		}
	}
	add(path)
	p := s.editor.settings().Profiles[0]
	if p.Copilot.Multi || p.Copilot.Single == nil || !strings.HasPrefix(p.Copilot.Single.Filename, "local://") {
		t.Fatal("single operation was not cached")
	}
	if err := s.perform(t.Context(), "copilot-queue", "", nil); err != nil {
		t.Fatal(err)
	}
	current := s.editor.settings().Profiles[0]
	if len(current.Tasks) != len(p.Tasks)+1 || current.Tasks[len(p.Tasks)].Enabled || current.Tasks[len(p.Tasks)].Params["filename"] != p.Copilot.Single.Filename {
		t.Fatal("queued operation must be an independent, disabled snapshot")
	}
	toolFile(t, home, "copilot/1.json", toolOperation)
	toolFile(t, home, "copilot/2.json", strings.ReplaceAll(toolOperation, "主线作业", "第二份"))
	add("maa://1 maa://2 maa://1")
	book := s.editor.settings().Profiles[0].Copilot
	if !book.Multi || len(book.Items) != 2 || book.Items[0].Checked || book.Items[1].Checked || book.Single == nil {
		t.Fatal("batch import lost the single operation, duplicated or selected a candidate")
	}
	if err := s.perform(t.Context(), "copilot-run", "", nil); err == nil {
		t.Fatal("ran unchecked operations")
	}
	if _, err := s.editor.configure(func(cfg *model.Settings) error {
		cfg.Profiles[0].Copilot.Items[0].Checked = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	add("maa://1")
	book = s.editor.settings().Profiles[0].Copilot
	if len(book.Items) != 2 || !book.Items[0].Checked || book.Items[1].Checked {
		t.Fatal("reimport changed existing selection")
	}
}

func TestToolRestoreWindowsRowsAndConcurrentEdits(t *testing.T) {
	s := toolService(t)
	id := uint32(17)
	row := model.Entry{Filename: "maa://17", WindowsID: &id, Kind: "Normal", IsRaid: true, NavNameOverride: "EX-1", Checked: true}
	other := row
	other.Checked, other.IsRaid = false, false
	if _, err := s.editor.configure(func(cfg *model.Settings) error {
		cfg.Profiles[0].Copilot = model.Book{Multi: true, Single: &row, Items: []model.Entry{row, other}, Options: map[string]any{}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	initial := s.editor.settings()
	if err := s.perform(t.Context(), "copilot-fetch", "", nil); err == nil || !reflect.DeepEqual(initial, s.editor.settings()) {
		t.Fatal("missing cache should fail atomically without network access")
	}
	toolFile(t, s.editor.home, "copilot/17.json", toolOperation)
	if _, err := s.editor.configure(func(cfg *model.Settings) error {
		stamp := "2026-01-01"
		cfg.Profiles[0].Timers[0].Last = &stamp
		cfg.Profiles = append(cfg.Profiles, model.BlankProfile("另一个配置"))
		cfg.Selected = 1
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.tool(t.Context(), initial, initial.Profiles[0], "copilot-fetch", "", nil); err != nil {
		t.Fatal(err)
	}
	updated := s.editor.settings()
	book := updated.Profiles[0].Copilot
	if updated.Selected != 1 || updated.Profiles[0].Timers[0].Last == nil || !updated.Profiles[1].Copilot.IsZero() ||
		book.Single.WindowsID != nil || book.Single.Title != "主线作业" || len(book.Items) != 2 ||
		book.Items[0].WindowsID != nil || !book.Items[0].Checked || !book.Items[0].IsRaid || book.Items[0].NavNameOverride != "EX-1" ||
		book.Items[1].WindowsID != nil || book.Items[1].Checked || book.Items[1].IsRaid {
		t.Fatal("restore lost timer claims, selection, order, difficulty or navigation")
	}
	if err := s.tool(t.Context(), initial, initial.Profiles[0], "copilot-add", toolOperation, nil); err == nil || !reflect.DeepEqual(updated, s.editor.settings()) {
		t.Fatal("stale load replaced a newer book")
	}
}

func TestToolImportExportAndDaily(t *testing.T) {
	s := toolService(t)
	home := s.editor.home
	exported := filepath.Join(home, "export.json")
	if err := s.perform(t.Context(), "export", exported, nil); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(exported)
	if err != nil || strings.Contains(string(data), "fixture-credential") {
		t.Fatal("export failed or leaked push credentials")
	}
	if err := s.perform(t.Context(), "export", exported, nil); err == nil {
		t.Fatal("export overwrote an existing file")
	}
	if err := s.perform(t.Context(), "import", exported, nil); err != nil {
		t.Fatal(err)
	}
	cfg := s.editor.settings()
	if len(cfg.Profiles) != 2 || cfg.Selected != 1 || cfg.Profiles[0].ID == cfg.Profiles[1].ID || len(cfg.Profiles[1].Push) != 0 ||
		len(cfg.Profiles[1].AfterQueue) != 0 || cfg.Profiles[1].Device["launch"] != "" || cfg.Profiles[1].Timers[0].Enabled {
		t.Fatal("import did not create a separate sanitized profile")
	}
	now := time.Now().UTC()
	day := daily.GameDay(now, "Official")
	file := toolFile(t, home, day+".json", fmt.Sprintf(`{"version":1,"sessions":[{"startTime":%q,"stage":"1-7","times":2,"rounds":1,"sanity":12,"drops":{}}]}`, now.Format(time.RFC3339)))
	if err := s.perform(t.Context(), "import-daily", file, nil); err != nil {
		t.Fatal(err)
	}
	var lines []string
	if err := s.perform(t.Context(), "daily", "7", func(line string) { lines = append(lines, line) }); err != nil {
		t.Fatal(err)
	}
	if report := strings.Join(lines, "\n"); !strings.Contains(report, "1-7") || !strings.Contains(report, "实际 2 场") {
		t.Fatalf("wrong report: %s", report)
	}
}

func TestBarkTestProfileIsolatesOneEnabledDevice(t *testing.T) {
	p := model.BlankProfile("fixture")
	devices := []push.Destination{{Enabled: true, Target: "first"}, {Enabled: true, Target: "second"}, {Target: "disabled"}}
	push.SetDestinations(&p, push.Bark, devices)
	push.SetDestinations(&p, push.Webhook, []push.Destination{{Enabled: true, Target: "webhook"}})
	before := p.Clone()
	selected, err := barkTestProfile(p, "2")
	if err != nil || len(selected.Push) != 1 || !reflect.DeepEqual(push.Destinations(selected, push.Bark), devices[1:2]) || !reflect.DeepEqual(p, before) {
		t.Fatal("test must isolate the selected device without changing saved opt-ins", err)
	}
	for _, arg := range []string{"0", "3", "4", "invalid"} {
		if _, err := barkTestProfile(p, arg); err == nil {
			t.Fatal("invalid or disabled test target", arg)
		}
	}
}

func TestOneShotToolDoesNotBootAVD(t *testing.T) {
	p := model.BlankProfile("avd")
	p.Device["address"], p.Device["avd_name"] = "emulator-5564", "Test_CN"
	job := singleToolProfile(p, model.NewTask("Depot"))
	if job.Device["avd_name"] != "" || p.Device["avd_name"] != "Test_CN" {
		t.Fatal("incorrect tool startup settings")
	}
}
