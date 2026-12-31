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
	"github.com/keleus/maa-mygo/internal/device"
)

// ViewerSpec configures an independent AVD game viewer subprocess.
type ViewerSpec struct {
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
	kind       string // "touch", "key", "tap", "swipe"
	x, y       int32
	x2, y2, ms int
	pressure   int32
	key        string
}

type viewerApp struct {
	spec ViewerSpec

	rootCtx    context.Context
	rootCancel context.CancelFunc

	mu         sync.Mutex
	grpcClient *device.GRPCClient
	frameW     int
	frameH     int
	rotation   int
	usingGRPC  bool

	visible    atomic.Bool
	reconnect  chan struct{}
	inputCh    chan viewerTouchOp
	frameReady chan device.GRPCFrame

	win        *mygo.Window
	post       func(func())
	bmp        *ui.Bitmap
	frameRev   *ui.Signal[uint64]
	statusText *ui.Signal[string]
	modeBadge  *ui.Signal[string]
	control    *ui.Signal[bool]
	hasFrame   *ui.Signal[bool]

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
	ctx, cancel := context.WithCancel(context.Background())
	v := &viewerApp{
		spec:       spec,
		rootCtx:    ctx,
		rootCancel: cancel,
		reconnect:  make(chan struct{}, 1),
		inputCh:    make(chan viewerTouchOp, 64),
		frameReady: make(chan device.GRPCFrame, 1),
		frameRev:   ui.NewSignal[uint64](0),
		statusText: ui.NewSignal("正在连接 AVD 画面…"),
		modeBadge:  ui.NewSignal("连接中"),
		control:    ui.NewSignal(spec.Control),
		hasFrame:   ui.NewSignal(false),
	}
	v.visible.Store(true)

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
			{Role: mygo.RoleWindowMenu, Label: "窗口"},
		}))
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:           title,
			Width:           960,
			Height:          584,
			MinWidth:        480,
			MinHeight:       320,
			BackgroundColor: "#0f1416",
			Content:         ui.View(v.view),
		})
		v.win = win
		win.OnMinimize(func() { v.visible.Store(false); v.triggerReconnect() })
		win.OnHide(func() { v.visible.Store(false); v.triggerReconnect() })
		win.OnRestore(func() { v.visible.Store(true); v.triggerReconnect() })
		win.OnShow(func() { v.visible.Store(true); v.triggerReconnect() })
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

func (v *viewerApp) applyDockIcon() {
	if v.spec.Home == "" || v.spec.ProfileID == "" {
		return
	}
	if pngData, err := device.ReadProfileIcon(v.spec.Home, v.spec.ProfileID); err == nil && len(pngData) > 0 {
		_ = mygo.App.Dock.SetIcon(pngData)
	}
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
				v.control.Set(cmd.Enabled)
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
	if v.post != nil {
		v.post(fn)
		return
	}
	mygo.RunOnMain(fn)
}

func (v *viewerApp) setStatus(badge, text string) {
	v.postUI(func() {
		v.modeBadge.Set(badge)
		v.statusText.Set(text)
	})
}

func (v *viewerApp) pushFrame(frame device.GRPCFrame) {
	if frame.Image == nil {
		return
	}
	v.mu.Lock()
	v.frameW, v.frameH, v.rotation = frame.Width, frame.Height, frame.Rotation
	v.mu.Unlock()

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
			if v.bmp == nil {
				v.bmp = ui.NewBitmap(next.Image)
				v.hasFrame.Set(true)
			} else {
				v.bmp.Update(next.Image)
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
	v.usingGRPC = true
	v.mu.Unlock()

	defer func() {
		v.mu.Lock()
		if v.grpcClient == client {
			v.grpcClient = nil
			v.usingGRPC = false
		}
		v.mu.Unlock()
		client.Close()
	}()

	v.setStatus("gRPC 实时", fmt.Sprintf("%s · %s（关闭此窗口不影响后台托管）", v.spec.AVDName, v.spec.Address))
	done := make(chan error, 1)
	go func() {
		done <- client.StreamScreenshot(streamCtx, 0, 0, v.pushFrame)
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
	v.mu.Lock()
	v.usingGRPC = false
	v.mu.Unlock()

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
			v.pushFrame(frame)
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
		case <-v.inputCh:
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
			ctx, cancel := context.WithTimeout(v.rootCtx, 2*time.Second)
			v.mu.Lock()
			c := v.grpcClient
			v.mu.Unlock()
			switch op.kind {
			case "touch":
				if c != nil {
					_ = c.SendTouch(ctx, op.x, op.y, 0, op.pressure)
				}
			case "key":
				if c != nil {
					_ = c.SendKey(ctx, op.key)
				} else {
					_ = device.SendFallbackKey(ctx, v.spec.ADB, v.spec.Address, v.spec.AVDName, op.key)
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
	if !v.control.Peek() {
		return
	}
	if !v.viewportReady {
		return
	}
	v.mu.Lock()
	fw, fh, rot, grpcMode := v.frameW, v.frameH, v.rotation, v.usingGRPC
	v.mu.Unlock()
	if fw <= 0 || fh <= 0 {
		return
	}
	b := v.viewportEl.Bounds()
	ix, iy, inside := mapContainPoint(ev.X, ev.Y, b.W, b.H, fw, fh)

	switch ev.Kind {
	case ui.PointerPress:
		if ev.Button != 0 || !inside {
			return
		}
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
		} else {
			dx := v.lastX - v.downX
			dy := v.lastY - v.downY
			if dx*dx+dy*dy < 256 {
				v.sendOp(viewerTouchOp{kind: "tap", x: int32(v.lastX), y: int32(v.lastY)})
			} else {
				ms := int(time.Since(v.downAt).Milliseconds())
				v.sendOp(viewerTouchOp{kind: "swipe", x: int32(v.downX), y: int32(v.downY), x2: v.lastX, y2: v.lastY, ms: ms})
			}
		}
	}
}

func (v *viewerApp) view() {
	v.post = ui.Current().Post
	ui.Column().Style(s.Grow(1), s.Background(s.Hex("#0f1416"))).Children(func() {
		// Compact top toolbar
		ui.Row().Style(
			s.NoShrink(true),
			s.Align(s.Center),
			s.Padding(8, 12),
			s.Gap(8),
			s.Background(s.Hex("#172023")),
		).Children(func() {
			ui.Text(func() string { return v.modeBadge.Get() }).Style(
				s.FontSize(11),
				s.FontWeight(s.Semibold),
				s.TextColor(s.Hex("#9ce5d7")),
				s.Background(s.Hex("#1f3335")),
				s.Padding(3, 8),
				s.Radius(6),
			)
			ui.Text(func() string { return v.statusText.Get() }).Style(
				flex,
				s.SingleLine(true),
				s.FontSize(12),
				s.TextColor(s.Hex("#c4d1d4")),
			)
			ui.Button(func() string {
				if v.control.Get() {
					return "接管操作中（点此切回只读）"
				}
				return "只读模式（点此接管操作）"
			}).Style(smallButton).OnClick(func() {
				next := !v.control.Peek()
				if !next && v.pressing {
					v.pressing = false
					v.mu.Lock()
					fw, fh, rot, grpcMode := v.frameW, v.frameH, v.rotation, v.usingGRPC
					v.mu.Unlock()
					if grpcMode {
						px, py := device.ViewToPanel(v.lastX, v.lastY, fw, fh, rot)
						v.sendOp(viewerTouchOp{kind: "touch", x: px, y: py, pressure: 0})
					}
				}
				v.control.Set(next)
			})
			ui.Button("返回").Style(smallButton).Disabled(func() bool { return !v.control.Get() }).OnClick(func() {
				v.sendOp(viewerTouchOp{kind: "key", key: "GoBack"})
			})
			ui.Button("主屏").Style(smallButton).Disabled(func() bool { return !v.control.Get() }).OnClick(func() {
				v.sendOp(viewerTouchOp{kind: "key", key: "GoHome"})
			})
			ui.Button("重连").Style(smallButton).OnClick(v.triggerReconnect)
		})

		// Live game frame viewport
		box := ui.Box().Style(flex, s.Align(s.Center), s.Justify(s.Center), s.Background(s.Hex("#090c0d"))).OnPointer(v.handlePointer)
		v.viewportEl = box
		v.viewportReady = true
		box.Children(func() {
			ui.Show(func() bool { return v.hasFrame.Get() }, func() {
				ui.Image(func() ui.ImageSource {
					_ = v.frameRev.Get()
					if v.bmp == nil {
						return nil
					}
					return v.bmp
				}).Fit(ui.Contain).Style(s.Width(s.Fill), s.Height(s.Fill))
			}, func() {
				ui.Text(func() string { return v.statusText.Get() }).Style(
					s.FontSize(13),
					s.TextColor(s.Hex("#8ca0a5")),
				)
			})
		})
	})
}
