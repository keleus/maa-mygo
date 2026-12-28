//go:build maacore_integration

package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/store"
	"github.com/keleus/maa-mygo/internal/workbench"
	"github.com/keleus/maa-mygo/internal/worker"
)

// Run only through scripts/test-mygo.py, which seeds a disposable v1
// profile and a private clone of the active runtime. apptest owns the desktop.
func TestClientRoundTrip(t *testing.T) {
	binary := os.Getenv("MAA_MAC_BIN")
	if !filepath.IsAbs(binary) || os.Getenv("MAA_MAC_TEST") != "1" {
		t.Skip("requires an isolated application binary")
	}
	home, err := store.PreviewHome()
	if err != nil || filepath.Join(home, "user") != os.Getenv("HOME") {
		t.Fatal("test home required", err)
	}
	lock, err := store.Lock(home)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	file, s, err := store.LoadSettings(home)
	if err != nil {
		t.Fatal(err)
	}
	p := s.Profiles[s.Selected]
	if len(p.Tasks) != 2 || p.Tasks[0].ID != taskA || p.Tasks[1].ID != taskB || len(p.Push) == 0 {
		t.Fatal("missing synthetic fixture")
	}
	path := filepath.Join(home, "settings.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	runner := worker.Runner{Binary: binary, Lock: lock}
	appended := make(chan string, 16)
	verify := func(ctx context.Context, rt store.Runtime, profile model.Profile, log func(string)) error {
		if len(profile.Push) != 0 || len(profile.Tasks) != 1 || profile.Tasks[0].ID != taskA ||
			profile.Tasks[0].Params["times"] != json.Number("3") {
			return errors.New("invalid worker snapshot")
		}
		return runner.Verify(ctx, rt, profile, func(line string) { appended <- line; log(line) })
	}
	initial, actions := workbench.New(home, file, s, verify)
	if !initial.CoreReady {
		t.Fatal(initial.CoreError)
	}
	a, tt := mount(t, initial, actions)
	first, second := find(t, tt, "第 1 项 · 同名"), find(t, tt, "第 2 项 · 同名")
	tt.Drag(second.Center(), ui.Point{X: first.Center().X, Y: first.Y + 5})
	click(t, tt, "第 2 项 · 同名")
	replace(t, tt, "作战次数", "3")
	if err := tt.RightClick("第 2 项 · 同名"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("只验证此项"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(35 * time.Second)
	for a.busy() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
		tt.Frame()
	}
	if a.busy() || !tt.HasText("离线验证通过") {
		a.stop()
		t.Fatal("worker did not verify", tt.Texts())
	}
	close(appended)
	var got []string
	for line := range appended {
		got = append(got, line)
	}
	if !slices.Equal(got, []string{"已载入 " + initial.CoreLabel, "已验证 · Fight", "队列验证通过，未连接设备或执行任务"}) {
		t.Fatal("unexpected core requests", got)
	}
	if data, err := os.ReadFile(path); err != nil || !bytes.Equal(before, data) {
		t.Fatal("offline verification changed settings")
	}
	click(t, tt, "保存")
	if !tt.HasText("配置已保存") {
		t.Fatal(tt.Texts())
	}
	again, saved, err := store.LoadSettings(home)
	if err != nil {
		t.Fatal(err)
	}
	p = saved.Profiles[saved.Selected]
	if len(p.Tasks) != 2 || p.Tasks[0].ID != taskB || p.Tasks[0].Enabled || p.Tasks[1].ID != taskA || !p.Tasks[1].Enabled ||
		p.Tasks[1].Params["times"] != json.Number("3") || again.Selection(p) != taskA || len(p.Push) == 0 {
		t.Fatal("save lost IDs, selection or unrelated fields")
	}
	reopened, _ := workbench.New(home, again, saved, verify)
	_, tt2 := mount(t, reopened, actions)
	if !tt2.HasExactText("3") || reopened.TaskID != taskA {
		t.Fatal(fmt.Sprintf("selection after reopen %q", reopened.TaskID))
	}
}
