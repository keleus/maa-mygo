package ui

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/assets"
	"github.com/keleus/maa-mygo/internal/avdscreen"
	"github.com/keleus/maa-mygo/internal/device"
)

// ViewerSpec configures an independent AVD game viewer subprocess.
type ViewerSpec struct {
	Icon      []byte `json:"-"`
	Home      string `json:"home"`
	ProfileID string `json:"profile_id"`
	Profile   string `json:"profile_name"`
	AVDName   string `json:"avd_name"`
	Address   string `json:"address"`
	ADB       string `json:"adb"`
	Client    string `json:"client"`
	Title     string `json:"title"`
	Control   bool   `json:"control"`
}

// ViewerCommand is sent line-by-line from the main MaaMyGO process to a running
// viewer subprocess over stdin.
type ViewerCommand struct {
	Op      string `json:"op"` // "focus", "control", "icon", "close"
	Enabled bool   `json:"enabled,omitempty"`
}

func mapContainPoint(px, py, boxW, boxH float32, imgW, imgH int) (int, int, bool) {
	if boxW <= 0 || boxH <= 0 || imgW <= 0 || imgH <= 0 {
		return 0, 0, false
	}
	scale := min(float64(boxW)/float64(imgW), float64(boxH)/float64(imgH))
	drawW := float64(imgW) * scale
	drawH := float64(imgH) * scale
	offX := (float64(boxW) - drawW) / 2
	offY := (float64(boxH) - drawH) / 2
	rx := (float64(px) - offX) / scale
	ry := (float64(py) - offY) / scale
	if rx < 0 || ry < 0 || rx >= float64(imgW) || ry >= float64(imgH) {
		return 0, 0, false
	}
	return int(rx), int(ry), true
}

type viewerTouchOp struct {
	kind       string // "touch", "key", "text", "tap", "swipe", "app"
	keyboard   context.Context
	grpc       bool
	x, y       int32
	x2, y2, ms int
	pressure   int32
	key        string
}

type viewerApp struct {
	spec ViewerSpec

	rootCtx    context.Context
	rootCancel context.CancelFunc

	mu                      sync.Mutex
	grpcClient              *device.GRPCClient
	visible                 atomic.Bool
	reconnect               chan struct{}
	inputCh                 chan viewerTouchOp
	frameReady              chan viewerFrame
	currentFrame            viewerFrame
	display                 avdscreen.Display
	geometry                *ui.Signal[viewerGeometry]
	extraTurns              int
	collapsed               *ui.Signal[bool]
	lastFit                 mygo.Rectangle
	lastRail, preferredEdge int
	notice                  *ui.Signal[string]
	dismissNotice           func()
	appsOpen                *ui.Signal[bool]
	packages                *ui.Signal[*[]string]
	appsStatus              *ui.Signal[string]
	appsLoading             bool
	gameIcon                *ui.Bitmap

	win        *mygo.Window
	post       func(func())
	bmp        *ui.Bitmap
	frameRev   *ui.Signal[uint64]
	statusText *ui.Signal[string]
	modeBadge  *ui.Signal[string]
	control    *ui.Signal[bool]
	hasFrame   *ui.Signal[bool]

	// Cancel queued keystrokes on disconnect or return to read-only.
	keyboardCtx  context.Context
	stopKeyboard context.CancelFunc
	composing    bool
	caret        ui.Point

	// Pointer state (UI thread only)
	pressing      bool
	downX, downY  int
	lastX, lastY  int
	downAt        time.Time
	lastMoveSent  time.Time
	viewportEl    ui.Element
	viewportReady bool
}

// RunViewer runs an independent native macOS viewer window for one AVD.
// It owns its own Dock icon (via mygo.App.Dock.SetIcon) and streams frames
// directly from EmulatorController gRPC (falling back to ADB preview when an
// already-running AVD was launched without -grpc).
func RunViewer(spec ViewerSpec, commands io.Reader) error {
	if os.Getenv("MAA_MAC_TEST") == "1" || os.Getenv("MAA_MAC_SMOKE") == "1" {
		return errors.New("测试模式禁止打开游戏窗口")
	}
	if strings.TrimSpace(spec.Address) == "" || strings.TrimSpace(spec.ADB) == "" {
		return errors.New("缺少 AVD 连接参数")
	}
	title := strings.TrimSpace(spec.Title)
	if title == "" {
		title = "明日方舟 · " + spec.AVDName
	}
	v := newViewerApp(spec)
	mygo.App.SetName(title)
	mygo.App.WhenReady(func() {
		v.applyDockIcon()
		mygo.App.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
			{Label: title, Submenu: []*mygo.MenuItem{
				{Role: mygo.RoleHide, Label: "隐藏 " + title},
				{Role: mygo.RoleHideOthers, Label: "隐藏其他应用"},
				mygo.Separator(),
				{Role: mygo.RoleQuit, Label: "关闭画面窗口"},
			}},
			{Label: "编辑", Submenu: []*mygo.MenuItem{{Role: mygo.RolePaste, Label: "粘贴"}}},
			{Role: mygo.RoleWindowMenu, Label: "窗口"},
		}))
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:           title,
			Width:           960 + viewerRail,
			Height:          540,
			MinWidth:        280,
			MinHeight:       320,
			BackgroundColor: "#0f1416",
			Content:         ui.View(v.view),
		})
		v.win = win
		win.OnLeaveFullScreen(v.fitWindow)
		win.OnMinimize(func() { v.visible.Store(false); v.triggerReconnect() })
		win.OnHide(func() { v.visible.Store(false); v.triggerReconnect() })
		win.OnRestore(func() { v.visible.Store(true); v.fitWindow(); v.triggerReconnect() })
		win.OnShow(func() { v.visible.Store(true); v.fitWindow(); v.triggerReconnect() })
		win.OnClosed(func() {
			v.shutdown()
			mygo.App.Quit()
		})
		mygo.App.OnActivate(func(visible bool) {
			if !visible && v.win != nil {
				v.win.Show()
			}
		})
		go v.streamLoop()
		go v.inputLoop()
		if commands != nil {
			go v.readCommands(commands)
		}
	})
	return mygo.App.Run()
}

func newViewerApp(spec ViewerSpec) *viewerApp {
	ctx, cancel := context.WithCancel(context.Background())
	v := &viewerApp{
		spec:       spec,
		rootCtx:    ctx,
		rootCancel: cancel,
		reconnect:  make(chan struct{}, 1),
		inputCh:    make(chan viewerTouchOp, 64),
		frameReady: make(chan viewerFrame, 1),
		geometry:   ui.NewSignal(viewerGeometry{}),
		collapsed:  ui.NewSignal(false), lastRail: viewerRail, notice: ui.NewSignal(""),
		appsOpen:   ui.NewSignal(false),
		packages:   ui.NewSignal(new([]string)),
		appsStatus: ui.NewSignal(""),
		frameRev:   ui.NewSignal[uint64](0),
		statusText: ui.NewSignal("正在连接 AVD 画面…"),
		modeBadge:  ui.NewSignal("连接中"),
		control:    ui.NewSignal(spec.Control),
		hasFrame:   ui.NewSignal(false),
	}
	v.visible.Store(true)

	return v
}

func (v *viewerApp) applyDockIcon() {
	_ = mygo.App.Dock.SetIcon(viewerIcon(v.spec))
}

func viewerIcon(spec ViewerSpec) []byte {
	if len(spec.Icon) > 0 {
		return spec.Icon
	}
	if spec.Home != "" {
		for _, key := range []string{device.AVDIconID(spec.AVDName), spec.ProfileID} {
			if data, err := device.ReadProfileIcon(spec.Home, key); err == nil && len(data) > 0 {
				return data
			}
		}
	}
	return assets.AppIcon
}

func (v *viewerApp) shutdown() {
	v.rootCancel()
	v.mu.Lock()
	if v.grpcClient != nil {
		v.grpcClient.Close()
		v.grpcClient = nil
	}
	v.mu.Unlock()
}

func (v *viewerApp) triggerReconnect() {
	v.cancelKeyboard()
	v.endGesture()
	v.hasFrame.Set(false)
	select {
	case v.reconnect <- struct{}{}:
	default:
	}
}

func (v *viewerApp) readCommands(r io.Reader) {
	scan := bufio.NewScanner(r)
	for scan.Scan() {
		line := strings.TrimSpace(scan.Text())
		if line == "" {
			continue
		}
		var cmd ViewerCommand
		if json.Unmarshal([]byte(line), &cmd) != nil {
			continue
		}
		mygo.RunOnMain(func() {
			switch cmd.Op {
			case "focus":
				if v.win != nil {
					if v.win.IsMinimized() {
						v.win.Restore()
					}
					v.win.Show()
					v.win.Focus()
				}
			case "control":
				v.setControl(cmd.Enabled)
			case "icon":
				v.applyDockIcon()
			case "close":
				if v.win != nil {
					v.win.Close()
				} else {
					mygo.App.Quit()
				}
			}
		})
	}
	// Parent process exited or closed the control pipe. Close viewer cleanly
	// without touching the headless AVD.
	mygo.RunOnMain(func() {
		if v.win != nil {
			v.win.Close()
		} else {
			mygo.App.Quit()
		}
	})
}

func (v *viewerApp) postUI(fn func()) {
	v.mu.Lock()
	post := v.post
	v.mu.Unlock()
	if post != nil {
		post(fn)
		return
	}
	mygo.RunOnMain(fn)
}

func (v *viewerApp) setStatus(badge, text string) {
	v.postUI(func() {
		v.modeBadge.Set(badge)
		v.statusText.Set(text)
		switch badge {
		case "已断开", "等待 AVD", "已暂停", "连接中":
			v.cancelKeyboard()
			v.endGesture()
			v.hasFrame.Set(false)
		}
	})
}

func (v *viewerApp) pushFrame(frame viewerFrame) {
	if frame.Image == nil {
		return
	}

	// Drop stale unrendered frame to keep latency low.
	select {
	case <-v.frameReady:
	default:
	}
	select {
	case v.frameReady <- frame:
	default:
	}
	v.postUI(func() {
		select {
		case next := <-v.frameReady:
			v.currentFrame = next
			v.applyGeometry()
			if v.bmp == nil {
				v.queryApps(4)
				v.bmp = ui.NewBitmap(next.Image)
			} else {
				v.bmp.Update(next.Image)
			}
			if !v.hasFrame.Peek() {
				v.hasFrame.Set(true)
			}
			v.frameRev.Set(v.frameRev.Peek() + 1)
		default:
		}
	})
}

func (v *viewerApp) streamLoop() {
	for v.rootCtx.Err() == nil {
		if !v.visible.Load() {
			v.setStatus("已暂停", "窗口已隐藏，暂停画面流以节省资源")
			select {
			case <-v.rootCtx.Done():
				return
			case <-v.reconnect:
				continue
			case <-time.After(time.Second):
				continue
			}
		}

		v.setStatus("连接中", "正在连接 AVD "+v.spec.AVDName+"…")
		ep, err := device.DiscoverAVDGRPC(v.rootCtx, v.spec.ADB, v.spec.Address, v.spec.AVDName)
		if err == nil {
			v.runGRPCStream(ep)
			continue
		}
		if v.rootCtx.Err() != nil {
			return
		}
		// Fallback for already-running AVDs started without -grpc.
		v.runFallbackLoop()
	}
}

func (v *viewerApp) runGRPCStream(ep device.GRPCEndpoint) {
	streamCtx, cancel := context.WithCancel(v.rootCtx)
	defer cancel()
	client := device.NewGRPCClient(ep.Port, ep.Token)
	v.mu.Lock()
	if v.grpcClient != nil {
		v.grpcClient.Close()
	}
	v.grpcClient = client
	v.mu.Unlock()

	defer func() {
		v.mu.Lock()
		if v.grpcClient == client {
			v.grpcClient = nil
		}
		v.mu.Unlock()
		client.Close()
	}()

	v.postUI(func() { v.display = avdscreen.Display{} })
	go v.watchDisplay(streamCtx)
	v.setStatus("gRPC 实时", fmt.Sprintf("%s · %s", v.spec.AVDName, v.spec.Address))
	done := make(chan error, 1)
	go func() {
		done <- client.StreamScreenshot(streamCtx, 0, 0, func(f device.GRPCFrame) {
			if streamCtx.Err() == nil {
				v.pushFrame(viewerFrame{f, true})
			}
		})
	}()

	select {
	case <-v.rootCtx.Done():
		cancel()
		return
	case <-v.reconnect:
		cancel()
		<-done
		return
	case err := <-done:
		if v.rootCtx.Err() == nil {
			v.setStatus("已断开", fmt.Sprintf("画面流已断开（%v），2 秒后自动重连…", err))
			select {
			case <-v.rootCtx.Done():
			case <-v.reconnect:
			case <-time.After(2 * time.Second):
			}
		}
	}
}

func (v *viewerApp) runFallbackLoop() {

	v.setStatus("兼容预览", v.spec.AVDName+" 未启用 gRPC，正在使用低帧率兼容预览（重启 AVD 可启用流畅实时画面）")
	ticker := time.NewTicker(450 * time.Millisecond)
	defer ticker.Stop()
	probeGRPC := time.NewTicker(10 * time.Second)
	defer probeGRPC.Stop()

	for {
		if !v.visible.Load() || v.rootCtx.Err() != nil {
			return
		}
		frame, err := device.CaptureFallbackFrame(v.rootCtx, v.spec.ADB, v.spec.Address, v.spec.AVDName)
		if err == nil {
			v.pushFrame(viewerFrame{frame, false})
		} else if v.rootCtx.Err() == nil {
			v.setStatus("等待 AVD", fmt.Sprintf("等待 %s 就绪：%v", v.spec.AVDName, err))
		}
		select {
		case <-v.rootCtx.Done():
			return
		case <-v.reconnect:
			return
		case <-probeGRPC.C:
			if ep, err := device.DiscoverAVDGRPC(v.rootCtx, v.spec.ADB, v.spec.Address, v.spec.AVDName); err == nil {
				v.runGRPCStream(ep)
				return
			}
		case <-ticker.C:
		}
	}
}

func (v *viewerApp) sendOp(op viewerTouchOp) {
	select {
	case v.inputCh <- op:
	default:
		// Never block the UI thread; drop stale intermediate move events.
		if op.kind == "touch" && op.pressure > 0 {
			return
		}
		select {
		case dropped := <-v.inputCh:
			if dropped.keyboard != nil && dropped.keyboard.Err() == nil {
				v.notify("输入过快，请检查输入框后重试")
			}
		default:
		}
		select {
		case v.inputCh <- op:
		default:
		}
	}
}

func (v *viewerApp) inputLoop() {
	for {
		select {
		case <-v.rootCtx.Done():
			return
		case op := <-v.inputCh:
			v.mu.Lock()
			c := v.grpcClient
			v.mu.Unlock()
			if op.keyboard != nil {
				v.sendKeyboard(op, c)
				continue
			}
			ctx, cancel := context.WithTimeout(v.rootCtx, 2*time.Second)
			switch op.kind {
			case "touch":
				if c != nil {
					_ = c.SendTouch(ctx, op.x, op.y, 0, op.pressure)
				}
			case "app":
				cancel()
				ctx, cancel = context.WithTimeout(v.rootCtx, 12*time.Second)
				if err := device.OpenViewerApp(ctx, v.target(), op.key); err != nil {
					v.postUI(func() { v.notify(err.Error()) })
				}
			case "key":
				if c != nil && (op.key == "GoBack" || op.key == "GoHome") {
					_ = c.SendKey(ctx, op.key)
				} else {
					if err := device.SendFallbackKey(ctx, v.spec.ADB, v.spec.Address, v.spec.AVDName, op.key); err != nil {
						v.postUI(func() { v.notify(err.Error()) })
					}
				}
			case "tap":
				_ = device.SendFallbackTap(ctx, v.spec.ADB, v.spec.Address, v.spec.AVDName, int(op.x), int(op.y))
			case "swipe":
				_ = device.SendFallbackSwipe(ctx, v.spec.ADB, v.spec.Address, v.spec.AVDName, int(op.x), int(op.y), op.x2, op.y2, op.ms)
			}
			cancel()
		}
	}
}

func (v *viewerApp) handlePointer(ev ui.PointerEvent) {
	if !v.canControl() {
		return
	}
	if !v.viewportReady {
		return
	}
	g := v.geometry.Peek()
	fw, fh, rot, grpcMode := g.width, g.height, g.input, g.grpc
	if fw <= 0 || fh <= 0 {
		return
	}
	b := v.viewportEl.Bounds()
	ix, iy, inside := mapContainPoint(ev.X, ev.Y, b.W, b.H, fw, fh)
	if inside && !grpcMode {
		x, y := device.ViewToPanel(ix, iy, fw, fh, rot)
		ix, iy = int(x), int(y)
	}

	switch ev.Kind {
	case ui.PointerPress:
		if ev.Button != 0 || !inside {
			return
		}
		v.viewportEl.Focus()
		v.caret = ui.Point{X: b.X + ev.X, Y: b.Y + ev.Y}
		v.pressing = true
		v.downX, v.downY = ix, iy
		v.lastX, v.lastY = ix, iy
		v.downAt = time.Now()
		v.lastMoveSent = v.downAt
		if grpcMode {
			px, py := device.ViewToPanel(ix, iy, fw, fh, rot)
			v.sendOp(viewerTouchOp{kind: "touch", x: px, y: py, pressure: 512})
		}
	case ui.PointerMove:
		if !v.pressing {
			return
		}
		if inside {
			v.lastX, v.lastY = ix, iy
		}
		if grpcMode && time.Since(v.lastMoveSent) >= 16*time.Millisecond {
			v.lastMoveSent = time.Now()
			px, py := device.ViewToPanel(v.lastX, v.lastY, fw, fh, rot)
			v.sendOp(viewerTouchOp{kind: "touch", x: px, y: py, pressure: 512})
		}
	case ui.PointerRelease, ui.PointerCancel:
		if !v.pressing {
			return
		}
		v.pressing = false
		if inside {
			v.lastX, v.lastY = ix, iy
		}
		if grpcMode {
			px, py := device.ViewToPanel(v.lastX, v.lastY, fw, fh, rot)
			v.sendOp(viewerTouchOp{kind: "touch", x: px, y: py, pressure: 0})
		} else if ev.Kind != ui.PointerCancel {
			dx := v.lastX - v.downX
			dy := v.lastY - v.downY
			if dx*dx+dy*dy < 256 && time.Since(v.downAt) < 400*time.Millisecond {
				v.sendOp(viewerTouchOp{kind: "tap", x: int32(v.lastX), y: int32(v.lastY)})
			} else {
				ms := int(time.Since(v.downAt).Milliseconds())
				v.sendOp(viewerTouchOp{kind: "swipe", x: int32(v.downX), y: int32(v.downY), x2: v.lastX, y2: v.lastY, ms: ms})
			}
		}
	}
}

func (v *viewerApp) view() {
	v.mu.Lock()
	v.post = ui.Current().Post
	v.mu.Unlock()
	v.prepareGameIcon()
	v.watchWindow()
	ui.Row().Style(s.Align(s.Stretch), s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Hex("#0f1416"))).Children(func() {
		// Live game frame viewport
		box := ui.Box().Style(flex, s.Basis(0), s.Overflow(s.Clip), s.Align(s.Center), s.Justify(s.Center), s.Background(s.Hex("#090c0d"))).TextClient(v).OnKey(v.handleKey).OnPointer(v.handlePointer)
		v.viewportEl = box
		v.viewportReady = true
		box.Children(func() {
			ui.Show(func() bool { return v.notice.Get() != "" }, func() {
				ui.Text(v.notice.Get).Style(s.Position(s.Absolute), s.Top(14), s.MaxWidth(s.Percent(90)), s.Background(s.Hex("#233339")), s.TextColor(s.Hex("#edf6f6")), s.Padding(8, 12), s.Radius(8), s.FontSize(12), s.ZIndex(1))
			})
			ui.Show(func() bool { return v.hasFrame.Get() }, func() {
				ui.Image(func() ui.ImageSource {
					_ = v.frameRev.Get()
					if v.bmp == nil {
						return nil
					}
					return v.bmp
				}).Fit(ui.Contain).Style(s.Dynamic(v.frameStyle))
			}, func() {
				ui.Text(func() string { return v.statusText.Get() }).Style(
					s.FontSize(13),
					s.TextColor(s.Hex("#8ca0a5")),
				)
			})
		})
		v.toolbar()
	})
	ui.Dialog(v.appsOpen, v.appDesktop)
}
