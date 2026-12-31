package maacore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/keleus/maa-mygo/internal/store"
)

// Config contains the already verified installation layers, in load order.
// Layers[0] is the selected runtime directory containing libMaaCore.dylib.
// Device uses the v1 settings keys. Open takes a snapshot of its values.
type Config struct {
	Home, Version string
	Layers        []string
	Device        map[string]any
}

type device struct {
	client, touch, capture, adb, address string
	gpu, pause, lite, gzip               bool
	rawByNC                              bool
}

func parseDevice(values map[string]any) (device, error) {
	d := device{client: "Official", touch: "maatouch", capture: "MacSCK",
		adb: "/opt/homebrew/bin/adb", address: "127.0.0.1:5555"}
	for key, field := range map[string]*string{
		"client": &d.client, "touch": &d.touch, "capture": &d.capture,
		"adb": &d.adb, "address": &d.address,
	} {
		if v, present := values[key]; present {
			s, ok := v.(string)
			if !ok || strings.ContainsRune(s, 0) {
				return d, fmt.Errorf("设备选项 %s 无效", key)
			}
			*field = s
		}
	}
	for key, field := range map[string]*bool{
		"gpu": &d.gpu, "pause": &d.pause, "lite": &d.lite, "gzip": &d.gzip,
	} {
		if v, present := values[key]; present {
			b, ok := v.(bool)
			if !ok {
				return d, fmt.Errorf("设备选项 %s 无效", key)
			}
			*field = b
		}
	}
	if !slices.Contains([]string{"Official", "Bilibili", "txwy", "YoStarEN", "YoStarJP", "YoStarKR"}, d.client) {
		return d, errors.New("未知区服")
	}
	if !slices.Contains([]string{"MacPlayTools", "maatouch", "minitouch", "adb", "MaaFwAdb"}, d.touch) {
		return d, errors.New("未知触控方式")
	}
	if !slices.Contains([]string{"MacSCK", "MacBGR", "CompatMac"}, d.capture) {
		return d, errors.New("未知截图方式")
	}
	return d, nil
}

func (d device) play() bool { return d.touch == "MacPlayTools" }

func (d device) connectionConfig() string {
	if d.play() {
		return d.capture
	}
	if d.gzip {
		return "Compatible"
	}
	return "CompatMac"
}

// A Core owns one native handle. Copies share its lifetime.
type Core struct{ *instance }

type instance struct {
	home, resource string
	api            *api
	handle         uintptr
	token          uintptr
	version        string
	device         device
	inbox          *inbox
	pending        []rawEvent
	avd            *avdCapture
	frame          []byte // shared only by explicitly borrowed frames on the owner thread
	stopped        bool
}

var errClosed = errors.New("核心实例已关闭")

// Open loads the library and resources, without connecting or starting tasks.
func Open(cfg Config) (*Core, error) {
	if !filepath.IsAbs(cfg.Home) || strings.ContainsRune(cfg.Home, 0) ||
		strings.TrimLeft(cfg.Version, "v") == "" || len(cfg.Layers) == 0 {
		return nil, errors.New("核心目录或版本无效")
	}
	for _, layer := range cfg.Layers {
		if !filepath.IsAbs(layer) || strings.ContainsRune(layer, 0) {
			return nil, errors.New("资源目录无效")
		}
	}
	d, err := parseDevice(cfg.Device)
	if err != nil {
		return nil, err
	}
	a, err := loadAPI(filepath.Join(cfg.Layers[0], "libMaaCore.dylib"))
	if err != nil {
		return nil, err
	}
	return initialize(cfg, d, a)
}

func initialize(cfg Config, d device, a *api) (*Core, error) {
	version := a.version()
	if version == "" {
		return nil, errors.New("核心未返回版本")
	}
	// The r3 directory identifies an add-on. Its MaaCore still reports
	// the exact upstream version, unlike locally rebuilt or older cores.
	expected := strings.TrimSuffix(cfg.Version, store.PrebuiltCoreMLSuffix)
	if strings.TrimLeft(version, "v") != strings.TrimLeft(expected, "v") {
		return nil, fmt.Errorf("版本不符，核心为 %s", version)
	}
	userDir := filepath.Join(cfg.Home, "core-data")
	if err := os.MkdirAll(userDir, 0700); err != nil {
		return nil, err
	}
	if a.setUserDir(userDir) == 0 {
		return nil, errors.New("无法设置数据目录")
	}
	if d.gpu && a.setStatic(2, "webgpu:0") == 0 {
		return nil, errors.New("WebGPU 不可用")
	}
	var loaded []string
	if err := loadResources(cfg.Layers, d, func(path string) uint8 {
		loaded = append(loaded, path)
		return a.load(path)
	}); err != nil {
		return nil, err
	}
	var avd *avdCapture
	if preferRawByNC(cfg.Device, d) {
		d.rawByNC = loadCaptureProfiles(cfg.Home, loaded, a.load)
	} else if preferAVD(d) {
		avd = prepareAVD(cfg.Home, loaded, a.load)
	}
	q, token := registerInbox()
	handle := a.create(a.callback, token)
	if handle == 0 {
		if avd != nil {
			avd.close()
		}
		sinks.Delete(token)
		return nil, errors.New("无法创建核心实例")
	}
	c := &Core{&instance{home: cfg.Home, resource: cfg.Layers[0], api: a, handle: handle, token: token, inbox: q, version: version, device: d, avd: avd}}
	flag := func(b bool) string {
		if b {
			return "1"
		}
		return "0"
	}
	for _, option := range []struct {
		key   int32
		value string
	}{
		{2, d.touch}, {3, flag(d.pause)}, {4, flag(!d.play() && d.lite)}, {6, d.client},
	} {
		if a.setInstance(handle, option.key, option.value) == 0 {
			c.Close()
			return nil, fmt.Errorf("核心拒绝设备选项 %d", option.key)
		}
	}
	return c, nil
}

// Each runtime/resource/OTA layer carries its own platform and region patches.
// Apply iOS immediately after its parent, before the next override.
func loadResources(roots []string, d device, load func(string) uint8) error {
	loadPath := func(path string, optional bool) error {
		if optional {
			entry, err := os.Stat(path)
			if os.IsNotExist(err) || err == nil && !entry.IsDir() {
				return nil
			}
			if err != nil {
				return err
			}
		}
		if load(path) == 0 {
			return fmt.Errorf("加载资源失败 · %s", path)
		}
		return nil
	}
	for _, root := range roots {
		for i, layer := range []string{root, filepath.Join(root, "resource", "global", d.client)} {
			if err := loadPath(layer, i != 0); err != nil {
				return err
			}
			if d.play() {
				if err := loadPath(filepath.Join(layer, "resource", "platform_diff", "iOS"), true); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (c *Core) closed() bool { return c == nil || c.instance == nil || c.handle == 0 }

// Once callbacks have been lost, fail before submitting further work. Stop
// and Close remain available so the worker can always clean up.
func (c *Core) ready() error {
	if c.closed() {
		return errClosed
	}
	if c.inbox.overflowed() {
		return errOverflow
	}
	return nil
}

// Close stops active work and destroys the handle exactly once. Callback
// routing stays valid until AsstDestroy returns, including on setup errors.
func (c *Core) Close() {
	if c.closed() {
		return
	}
	if c.Running() && !c.stopped {
		c.stopped = true
		c.api.stop(c.handle)
	}
	c.api.destroy(c.handle)
	if c.avd != nil {
		c.avd.close()
		c.avd = nil
	}
	sinks.Delete(c.token)
	c.handle = 0
	c.inbox = nil
	c.pending = nil
	c.frame = nil
}

func (c *Core) Version() string { return c.version }

func (c *Core) Connect() error {
	return c.ConnectWithLog(context.Background(), nil)
}

// ConnectWithLog probes capture before any tasks start. Never replay a task
// or a device action to recover from a failed connection.
func (c *Core) ConnectWithLog(ctx context.Context, log func(string)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := c.ready(); err != nil {
		return err
	}
	d := c.device
	if d.address == "" || strings.HasPrefix(d.address, "-") || strings.IndexFunc(d.address, func(r rune) bool {
		return !(r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || strings.ContainsRune("_:.-[]", r))
	}) != -1 {
		return errors.New("请输入有效设备序列号或 IP:端口")
	}
	if !d.play() {
		if !filepath.IsAbs(d.adb) || strings.ContainsAny(d.adb, "\"'\x60$\n\r;&|<>") {
			return errors.New("请填写有效的 ADB 绝对路径")
		}
		if info, err := os.Stat(d.adb); err != nil || !info.Mode().IsRegular() {
			return errors.New("找不到 ADB，请检查设备设置")
		}
		// CompatMac and Compatible substitute [Adb] directly into a shell
		// command. MaaFw takes the literal executable path. Only quote the
		// validated local copy, leaving the saved path usable for exec.
		if d.touch != "MaaFwAdb" && strings.ContainsAny(d.adb, " \t()[]*?\\{}") {
			d.adb = "'" + d.adb + "'"
		}
	}
	config := d.connectionConfig()
	if c.avd != nil || d.rawByNC {
		profile, label := rawConfig, "蓝叠截图 · RawByNc"
		config = pngConfig
		available := true
		if c.avd != nil {
			profile, label = avdConfig, "AVD 原生截图 · RawByNc"
			config = avdPNGConfig
			available = c.avd.start(c.device)
		}
		if available && c.api.connect(c.handle, d.adb, d.address, profile) != 0 {
			if log != nil {
				if c.avd != nil && c.avd.fallback.Load() {
					label = "AVD 原生截图不可用，回退到 ADB PNG"
				}
				log(label)
			}
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := c.ready(); err != nil {
			return err
		}
		if log != nil {
			log(label + " 连接失败，回退到 PNG 截图")
		}
	}
	if c.api.connect(c.handle, d.adb, d.address, config) == 0 {
		return errors.New("连接失败，请检查设备地址、游戏窗口及截图权限")
	}
	return nil
}

func encodeParams(params map[string]any) (string, error) {
	if params == nil {
		return "{}", nil
	}
	b, err := json.Marshal(params)
	return string(b), err
}

// Append passes the complete, caller-validated MaaCore parameters. It works
// offline and never calls Connect or Start.
func (c *Core) Append(kind string, params map[string]any) (int32, error) {
	if err := c.ready(); err != nil {
		return 0, err
	}
	if kind == "" || strings.ContainsRune(kind, 0) {
		return 0, errors.New("任务类型无效")
	}
	args, err := encodeParams(params)
	if err != nil {
		return 0, err
	}
	id := c.api.appendTask(c.handle, kind, args)
	if id <= 0 {
		if kind == "Copilot" || kind == "SSSCopilot" || kind == "ParadoxCopilot" {
			if reason := c.precheckError(); reason != nil {
				return 0, reason
			}
		}
		return 0, fmt.Errorf("核心拒绝了「%s」，请检查参数和资源", kind)
	}
	return id, nil
}

func (c *Core) Start() error {
	if err := c.ready(); err != nil {
		return err
	}
	c.stopped = false
	if c.api.start(c.handle) == 0 {
		return errors.New("无法开始执行")
	}
	return nil
}

func (c *Core) Stop() error {
	if c.closed() {
		return errClosed
	}
	if c.stopped {
		return nil
	}
	c.stopped = true
	if c.api.stop(c.handle) == 0 {
		return errors.New("无法停止执行")
	}
	return nil
}

func (c *Core) Running() bool {
	return !c.closed() && c.api.running(c.handle) != 0
}

func (c *Core) BackToHome() error {
	if err := c.ready(); err != nil {
		return err
	}
	if c.api.backToHome(c.handle) == 0 {
		return errors.New("返回主页失败")
	}
	return nil
}
