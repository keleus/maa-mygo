// Package update installs MaaCore and its resource layers independently from
// the MaaMac client.  Every downloaded layer is immutable; installation.json
// is the only active pointer and is replaced only after an out-of-process
// runtime probe succeeds.
package update

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"

	"github.com/keleus/maa-mygo/internal/store"
)

const (
	actionCheck         = "check"
	actionSetup         = "setup"
	actionInstall       = "install"
	actionResources     = "resources"
	actionRollback      = "rollback"
	actionInstallCoreML = "install-coreml"
	actionBuildCoreML   = "build-coreml"
	actionOfficialCore  = "use-official-core"
	actionAutoCore      = "auto-core"
	actionAutoResources = "auto-resources"
	actionAutoAll       = "auto-all"
)

var runMu sync.Mutex

type Options struct {
	AutoCoreML      bool                                  // Explicit user preference. Never inferred from an update channel.
	CompileProgress func(message string, done, total int) // Only Ninja reports a numerical total.
	// QueueCoreML hands a committed weight change to the desktop scheduler.
	// It must not wait for the build: the current update still owns runMu.
	// Short-lived CLI callers leave this nil and build synchronously.
	QueueCoreML func()
}

// Run performs one runtime update operation.  home must be the already chosen
// MaaMac data directory; Run never reads settings.json and never updates the
// MaaMac client.  Cancellation is honored through metadata requests, downloads,
// extraction, delta reconstruction, and the runtime probe.
func Run(ctx context.Context, home, action, channel string, log func(string)) error {
	return RunWithOptions(ctx, home, action, channel, Options{}, log)
}

func RunWithOptions(ctx context.Context, home, action, channel string, opts Options, log func(string)) error {
	if ctx == nil {
		return errors.New("更新上下文不能为空")
	}
	if log == nil {
		log = func(string) {}
	}
	if err := validateAction(action); err != nil {
		return err
	}
	if err := validateChannel(channel); err != nil {
		return err
	}
	clean, err := validateHome(home)
	if err != nil {
		return err
	}
	if err := contextError(ctx); err != nil {
		return err
	}

	// The application lock serializes other processes.  This mutex also keeps
	// two callers in one process from publishing interleaved layer sets.
	runMu.Lock()
	defer runMu.Unlock()

	u := updater{ctx: ctx, home: clean, channel: channel, log: log, cfg: configForRun, autoCoreML: opts.AutoCoreML, compileProgress: opts.CompileProgress, queueCoreML: opts.QueueCoreML}
	return u.run(action)
}

func validateAction(action string) error {
	switch action {
	case actionCheck, actionSetup, actionInstall, actionResources, actionRollback,
		actionAutoCore, actionAutoResources, actionAutoAll, actionBuildCoreML, actionInstallCoreML, actionOfficialCore:
		return nil
	default:
		return fmt.Errorf("不支持的运行库更新操作 %q", action)
	}
}

func validateChannel(channel string) error {
	switch channel {
	case "stable", "beta", "alpha":
		return nil
	default:
		return errors.New("MaaCore 渠道应为 stable、beta 或 alpha")
	}
}

func validateHome(home string) (string, error) {
	if !filepath.IsAbs(home) {
		return "", errors.New("更新目录必须是绝对路径")
	}
	home = filepath.Clean(home)
	info, err := os.Lstat(home)
	if err != nil {
		return "", fmt.Errorf("更新目录不可用: %w", err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("更新目录必须是普通目录，不能是符号链接")
	}
	return home, nil
}

type updater struct {
	ctx             context.Context
	home            string
	channel         string
	log             func(string)
	cfg             runtimeConfig
	autoCoreML      bool
	queueCoreML     func()
	compileProgress func(string, int, int)
}

func (u *updater) run(action string) error {
	state, err := u.installation()
	if err != nil {
		return err
	}
	if action == actionCheck {
		return u.check(state.Active)
	}

	tx := transaction{}
	defer tx.finish()
	next := cloneRuntime(state.Active)
	switch action {
	case actionInstallCoreML:
		if err := u.installCoreML(&next, &tx); err != nil {
			return err
		}
	case actionBuildCoreML:
		if err := u.buildCoreML(&next, &tx); err != nil {
			return err
		}
	case actionOfficialCore:
		if next.OfficialCore() == next.Core {
			return errors.New("当前未使用 Core ML 加速核心")
		}
		next.Core = next.OfficialCore()
	case actionRollback:
		if state.Previous == nil {
			return errors.New("暂无可回退版本")
		}
		next = cloneRuntime(*state.Previous)
	case actionInstall:
		if err := u.updateCore(&next, false, &tx); err != nil {
			return err
		}
	case actionSetup:
		if !u.coreReady(next) || runtimeChannel(next) != u.channel {
			if err := u.updateCore(&next, false, &tx); err != nil {
				return fmt.Errorf("安装核心失败: %w", err)
			}
		}
		if err := u.updateResources(&next, &tx); err != nil {
			return err
		}
	case actionResources:
		if err := u.updateResources(&next, &tx); err != nil {
			return err
		}
	case actionAutoCore:
		if err := u.updateCore(&next, true, &tx); err != nil {
			return err
		}
	case actionAutoResources:
		if err := u.updateResources(&next, &tx); err != nil {
			return err
		}
	case actionAutoAll:
		// The selected channel always wins, including when the active runtime
		// is an Alpha build.  There is intentionally no Alpha protection here.
		if err := u.updateCore(&next, true, &tx); err != nil {
			return err
		}
		if err := u.updateResources(&next, &tx); err != nil {
			return err
		}
	}
	if err := contextError(u.ctx); err != nil {
		return err
	}
	// The desktop checks for a first build after pending maintenance, even
	// when offline. A short-lived CLI invocation has no scheduler.
	auto := u.autoCoreML && next.CIRun != nil && action != actionRollback && action != actionBuildCoreML && action != actionInstallCoreML && action != actionOfficialCore
	first := auto && u.queueCoreML == nil && !state.HasBuiltCoreML()
	if runtimeEqual(next, state.Active) {
		// A same-version repair changes directory contents without changing the
		// pointer.  It must still pass the exact probe, and a failure must swap
		// the former directory back before staging is cleaned.
		if len(tx.undos) != 0 {
			u.log("正在验证修复后的核心和资源兼容性…")
			if _, err := next.Layers(u.home); err != nil {
				return err
			}
			if err := u.probe(next); err != nil {
				return err
			}
		}
		u.log("运行库已是最新")
		tx.commit()
		if first {
			return u.optimizeChangedWeights(store.Runtime{}, next)
		}
		return nil
	}
	u.log("正在验证核心和资源兼容性…")
	if err := u.activate(state, next); err != nil {
		return err
	}
	tx.commit()
	u.cleanup(next, state.Active)
	u.log(fmt.Sprintf("已就绪 · %s / %s", runtimeLabel(next), runtimeResourceVersion(next)))
	if first {
		return u.optimizeChangedWeights(store.Runtime{}, next)
	}
	if auto {
		// Start a separate transaction. A bad model or cancelled build must never
		// roll back the just-verified official update.
		return u.optimizeChangedWeights(state.Active, next)
	}
	return nil
}

func (u *updater) installation() (store.Installation, error) {
	state, err := store.ReadInstallation(u.home)
	if errors.Is(err, store.ErrNoCore) {
		return store.Installation{}, nil
	}
	return state, err
}

func (u *updater) check(current store.Runtime) error {
	u.log("正在检查 MaaCore " + channelLabel(u.channel) + "…")
	candidate, err := u.resolveCandidate(current)
	if err != nil {
		return err
	}
	note := "可安装"
	if u.coreReady(current) {
		applicable, err := candidate.applicable(current, u.channel)
		if err != nil {
			return err
		}
		if applicable {
			note = "可更新"
		} else {
			note = "已是最新"
		}
	}
	if candidate.backup {
		if note == "已是最新" {
			note = "保留当前版本"
		} else {
			note = "可手动安装"
		}
	}
	resource := "暂时无法查询"
	if latest, err := u.latestResourceVersion(); err == nil {
		resource = latest
	}
	u.log(fmt.Sprintf("%s · %s · %s / 资源 %s", channelLabel(u.channel), candidate.description(), note, resource))
	return contextError(u.ctx)
}

func (u *updater) activate(old store.Installation, next store.Runtime) error {
	if err := next.Validate(); err != nil {
		return err
	}
	if _, err := next.Layers(u.home); err != nil {
		return err
	}
	if err := u.probe(next); err != nil {
		return err
	}
	if err := contextError(u.ctx); err != nil {
		return err
	}
	var previous *store.Runtime
	if u.runtimeReady(old.Active) {
		copy := cloneRuntime(old.Active)
		previous = &copy
	}
	state := store.Installation{Active: cloneRuntime(next), Previous: previous,
		CoreMLBuilt: old.HasBuiltCoreML() || next.IsLocalCoreML()}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := atomicWrite(filepath.Join(u.home, "installation.json"), data); err != nil {
		return fmt.Errorf("提交安装清单失败，已保留现有版本: %w", err)
	}
	return nil
}

func (u *updater) probe(next store.Runtime) error {
	data, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if probeRuntimeForRun != nil {
		return probeRuntimeForRun(u.ctx, u.home, next)
	}
	binary, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(u.ctx, binary, "--probe-runtime", string(data))
	cmd.Stdout = io.Discard
	var stderr cappedBuffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if contextError(u.ctx) != nil {
			return contextError(u.ctx)
		}
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = err.Error()
		}
		return fmt.Errorf("MaaCore 未通过加载验证: %s", message)
	}
	return nil
}

type cappedBuffer struct{ bytes.Buffer }

func (b *cappedBuffer) Write(p []byte) (int, error) {
	const limit = 64 << 10
	n := len(p)
	if b.Len() < limit {
		left := limit - b.Len()
		if len(p) > left {
			p = p[:left]
		}
		_, _ = b.Buffer.Write(p)
	}
	return n, nil
}

func atomicWrite(path string, data []byte) error {
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return errors.New("installation.json 不是普通文件")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".maamac-installation-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (u *updater) runtimeReady(rt store.Runtime) bool {
	if rt.Core == "" || rt.Validate() != nil {
		return false
	}
	_, err := rt.Layers(u.home)
	return err == nil
}

func (u *updater) coreReady(rt store.Runtime) bool {
	if rt.Core == "" || rt.Validate() != nil {
		return false
	}
	root := filepath.Join(u.home, "runtime")
	dir := filepath.Join(root, rt.Core)
	for _, path := range []string{root, dir} {
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return false
		}
	}
	info, err := os.Lstat(filepath.Join(dir, "libMaaCore.dylib"))
	return err == nil && info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0
}

func runtimeResourceVersion(rt store.Runtime) string {
	if rt.Resource != "" {
		return rt.Resource
	}
	return rt.Base
}

func cloneRuntime(rt store.Runtime) store.Runtime {
	copy := rt
	if rt.CIRun != nil {
		n := *rt.CIRun
		copy.CIRun = &n
	}
	return copy
}

func runtimeEqual(a, b store.Runtime) bool { return reflect.DeepEqual(a, b) }

func runtimeChannel(rt store.Runtime) string {
	if rt.CIRun != nil {
		return "alpha"
	}
	v, err := parseVersion(rt.Core)
	if err == nil && len(v.pre) != 0 {
		return "beta"
	}
	return "stable"
}

func runtimeLabel(rt store.Runtime) string {
	return rt.Label()
}

func channelLabel(channel string) string {
	switch channel {
	case "beta":
		return "公测版"
	case "alpha":
		return "内测版"
	default:
		return "稳定版"
	}
}

func contextError(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("已取消更新: %w", err)
	}
	return nil
}

func (u *updater) cleanup(active, previous store.Runtime) {
	keep := map[string]map[string]bool{
		"runtime":   {},
		"resources": {},
		"ota":       {},
	}
	for _, rt := range []store.Runtime{active, previous} {
		if rt.Core != "" {
			keep["runtime"][rt.Core] = true
			keep["runtime"][rt.OfficialCore()] = true
		}
		if rt.Resource != "" {
			keep["resources"][rt.Resource] = true
		}
		if rt.OTA != "" {
			keep["ota"][rt.OTA] = true
		}
	}
	for _, layer := range []string{"runtime", "resources", "ota"} {
		root := filepath.Join(u.home, layer)
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if strings.HasPrefix(name, ".") || keep[layer][name] {
				continue
			}
			path := filepath.Join(root, name)
			info, err := os.Lstat(path)
			if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || !managed(path) {
				continue
			}
			if err := os.RemoveAll(path); err != nil {
				u.log("旧运行库层清理失败，稍后重试 · " + err.Error())
			}
		}
	}
}

type transaction struct {
	undos     []func() error
	cleanups  []func()
	committed bool
}

func (t *transaction) add(undo func() error) {
	if undo != nil {
		t.undos = append(t.undos, undo)
	}
}

func (t *transaction) cleanup(cleanup func()) {
	if cleanup != nil {
		t.cleanups = append(t.cleanups, cleanup)
	}
}

func (t *transaction) finish() {
	undoFailed := false
	if !t.committed {
		for i := len(t.undos) - 1; i >= 0; i-- {
			if err := t.undos[i](); err != nil {
				undoFailed = true
			}
		}
	}
	// A swapped-out active directory may still be inside staging when an undo
	// fails.  Preserve every staging directory for manual recovery rather than
	// deleting the last good bytes.
	if undoFailed {
		return
	}
	for i := len(t.cleanups) - 1; i >= 0; i-- {
		t.cleanups[i]()
	}
}

func (t *transaction) commit() { t.committed = true }
