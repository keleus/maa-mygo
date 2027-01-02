package ui

import (
	"context"
	"errors"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/device"
)

// Android owns the text field. Keep only the candidate window position and
// let the Mac input method commit the final string, never its intermediate keys.
func (v *viewerApp) TextInputState() ui.TextInputState {
	return ui.TextInputState{Caret: ui.Rect{X: v.caret.X, Y: v.caret.Y, W: 1, H: 16}}
}
func (v *viewerApp) Compose(s string, _ int, _ bool, _, _ int) {
	v.composing = s != "" && v.canControl()
}
func (v *viewerApp) EndComposition()          { v.composing = false }
func (v *viewerApp) RefusesComposition() bool { return !v.canControl() }
func (v *viewerApp) InsertText(text string, _ bool, _, _ int) {
	v.EndComposition()
	if text != "" && v.canControl() {
		v.queueKeyboard("text", text)
	}
}

func (v *viewerApp) canControl() bool {
	return v.control.Peek() && v.hasFrame.Peek() && v.visible.Load() && !v.appsOpen.Peek() && v.rootCtx.Err() == nil
}

func (v *viewerApp) setControl(enabled bool) {
	if !enabled {
		v.endGesture()
		v.cancelKeyboard()
	}
	v.control.Set(enabled)
}

func (v *viewerApp) cancelKeyboard() {
	v.EndComposition()
	if v.stopKeyboard != nil {
		v.stopKeyboard()
		v.keyboardCtx = nil
		v.stopKeyboard = nil
	}
}

// macOS dispatches Edit menu commands before raw key events. Menu validation
// must never read the clipboard.
func (v *viewerApp) Command(name string, run bool) bool {
	if name != "paste" || !v.canControl() || v.composing {
		return false
	}
	if run {
		v.viewportEl.Focus()
		text := ui.Current().Clipboard().Text()
		if text == "" {
			v.notify("剪贴板中没有文本")
		} else {
			v.queueKeyboard("text", text)
		}
	}
	return true
}

var viewerKeys = map[ui.Key]string{
	ui.KeyEnter: "Enter", ui.KeyBackspace: "Backspace", ui.KeyDelete: "Delete",
	ui.KeyTab: "Tab", ui.KeyEscape: "GoBack", ui.KeyLeft: "ArrowLeft", ui.KeyRight: "ArrowRight",
	ui.KeyUp: "ArrowUp", ui.KeyDown: "ArrowDown", ui.KeyHome: "Home", ui.KeyEnd: "End",
}

func (v *viewerApp) handleKey(ev ui.KeyEvent) bool {
	if !v.canControl() || v.composing {
		return false
	}
	if ev.Mods == ui.Cmd && ev.Key == ui.KeyV {
		return v.Command("paste", !ev.Repeat)
	}
	if key := viewerKeys[ev.Key]; key != "" && ev.Mods == 0 {
		v.queueKeyboard("key", key)
		return true
	}
	return false // Printable keys arrive via InsertText, including shifted symbols.
}

func (v *viewerApp) queueKeyboard(kind, value string) {
	if len(value) > device.MaxViewerTextBytes {
		v.notify("文本过长，请分段粘贴")
		return
	}
	if v.keyboardCtx == nil {
		v.keyboardCtx, v.stopKeyboard = context.WithCancel(v.rootCtx)
	}
	op := viewerTouchOp{kind: kind, key: value, keyboard: v.keyboardCtx, grpc: v.currentFrame.grpc}
	select {
	case v.inputCh <- op:
	default:
		v.notify("输入过快，请检查输入框后重试")
	}
}

func (v *viewerApp) sendKeyboard(op viewerTouchOp, c *device.GRPCClient) {
	if op.keyboard.Err() != nil || !v.visible.Load() || op.grpc != (c != nil) {
		return
	}
	ctx, cancel := context.WithTimeout(op.keyboard, 3*time.Second)
	defer cancel()
	var err error
	switch {
	case op.kind == "text":
		err = device.SendViewerText(ctx, c, v.target(), op.key)
	case c != nil:
		if c.SendKey(ctx, op.key) != nil {
			err = errors.New("发送按键失败，请检查模拟器连接")
		}
	default:
		err = device.SendFallbackKey(ctx, v.spec.ADB, v.spec.Address, v.spec.AVDName, op.key)
	}
	if err != nil && op.keyboard.Err() == nil {
		v.postUI(func() { v.notify(err.Error()) })
	}
}
