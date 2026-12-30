//go:build maacore_integration

package update

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/keleus/maa-mygo/internal/store"
)

// Use a private prewarmed tool cache. All Git, uv and replay work stays offline.
func TestCompileLocalCoreML(t *testing.T) {
	if os.Getenv("MAA_MAC_CORE_TEST") != "local-coreml" || os.Getenv("MAA_MAC_TEST") != "1" {
		t.Skip("use scripts/verify-local-coreml.py")
	}
	home, err := store.PreviewHome()
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("HOME") != filepath.Join(home, "user") || os.Getenv("CFFIXED_USER_HOME") != os.Getenv("HOME") {
		t.Fatal("requires isolated_test")
	}
	state := func() store.Installation {
		s, err := store.ReadInstallation(home)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	original := state().Active
	if original.CICommit == "" || original.Core != original.OfficialCore() || original.Resource != "" || original.OTA != "" {
		t.Fatal("need a verified, unmodified Alpha base")
	}
	oldProbe := probeRuntimeForRun
	defer func() { probeRuntimeForRun = oldProbe }()
	probeRuntimeForRun = func(ctx context.Context, dir string, next store.Runtime) error {
		raw, _ := json.Marshal(next)
		cmd := exec.CommandContext(ctx, filepath.Join(home, "maa-mygo"), "--probe-runtime", string(raw))
		cmd.Dir = home
		data, err := cmd.CombinedOutput()
		t.Log(strings.TrimSpace(string(data)))
		return err
	}
	var log bytes.Buffer
	u := updater{ctx: t.Context(), home: home, channel: "alpha", cfg: configForRun, autoCoreML: true, log: func(s string) { t.Log(s); log.WriteString(s + "\n") }}
	started := time.Now()
	if err := u.run(actionBuildCoreML); err != nil {
		t.Fatal(err)
	}
	t.Logf("本机编译到切换共 %.2f 秒，源码和工具已缓存", time.Since(started).Seconds())
	if os.Getenv("MYGO_TEST_COLD_BUILD") == "1" && strings.Count(log.String(), "模型已重新转换") != len(modelWeights) {
		t.Fatal("expected a fresh conversion of all five models")
	}
	first := state().Active
	if first.OfficialCore() != original.Core || first.Core == original.Core || !strings.Contains(log.String(), "回放通过") {
		t.Fatal("local build not active")
	}
	// A valid ModelProto appended doc_string exercises a changed digest without
	// changing replay classifications. The script may supply new trained weights.
	selected := modelWeights[0]
	if key := os.Getenv("MYGO_TEST_CHANGE"); key != "" {
		for _, spec := range modelWeights {
			if spec.key == key {
				selected = spec
			}
		}
		if key != selected.key {
			t.Fatal("unknown test model", key)
		}
	}
	base := filepath.Join(home, "runtime", original.Core, "resource", selected.file)
	input, err := os.ReadFile(base)
	if err != nil {
		t.Fatal(err)
	}
	changed := append(bytes.Clone(input), 0x32, 3, 'o', 't', 'a')
	if variant, err := os.ReadFile(filepath.Join(home, "variant.onnx")); err == nil {
		changed = variant
	}
	if bytes.Equal(input, changed) {
		t.Fatal("expected different weights")
	}
	after := cloneRuntime(first)
	after.Resource = "2099-12-31 00:00:00"
	overlay := filepath.Join(home, "resources", after.Resource, "resource", selected.file)
	dir := filepath.Dir(overlay)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(overlay, changed, 0600); err != nil {
		t.Fatal(err)
	}
	if err := u.activate(state(), after); err != nil {
		t.Fatal(err)
	}
	log.Reset()
	started = time.Now()
	if err := u.optimizeChangedWeights(first, after); err != nil {
		t.Fatal(err)
	}
	t.Logf("检测变动到切换共 %.2f 秒，源码和工具已缓存", time.Since(started).Seconds())
	second := state().Active
	if second.Core == first.Core || second.Resource != after.Resource || !strings.Contains(log.String(), "已更新"+selected.label+"权重") {
		t.Fatal("overlay did not get a matching runtime")
	}
	for _, spec := range modelWeights {
		line := spec.label + "模型已复用缓存"
		if spec == selected {
			line = spec.label + "模型已重新转换"
		}
		if !strings.Contains(log.String(), line) {
			t.Fatal("incorrect per-model reuse", line)
		}
	}
	for _, version := range []string{original.Core, first.Core, second.Core} {
		retained, err := os.ReadFile(filepath.Join(home, "runtime", version, "resource", selected.file))
		if err != nil || !bytes.Equal(retained, input) {
			t.Fatal("overlay leaked into immutable base", version, err)
		}
	}
	if err := u.run(actionRollback); err != nil || !runtimeEqual(state().Active, after) {
		t.Fatal("rollback failed", err)
	}
	if err := u.run(actionRollback); err != nil || !runtimeEqual(state().Active, second) {
		t.Fatal("restoring optimized overlay failed", err)
	}
	cmd := exec.CommandContext(t.Context(), filepath.Join(home, "maa-mygo"), "--use-official-core")
	cmd.Dir = home
	if data, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("official switch failed: %v, %s", err, data)
	}
	final := state()
	if final.Active.Core != original.Core || final.Active.Resource != after.Resource ||
		final.Previous == nil || !runtimeEqual(*final.Previous, second) {
		t.Fatal("official switch lost the resource layer or the previous optimized build")
	}
}
