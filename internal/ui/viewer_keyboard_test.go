package ui

import (
	"image"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/device"
)

func TestViewerKeyboardAndPaste(t *testing.T) {
	v := newViewerApp(ViewerSpec{})
	defer v.shutdown()
	v.appsLoading = true
	tt := ui.NewTester(v.view, 960+viewerRail, 540)
	defer tt.Close()
	point := ui.Point{X: 200, Y: 180}
	frame := viewerFrame{device.GRPCFrame{Image: image.NewNRGBA(image.Rect(0, 0, 160, 90)), Width: 160, Height: 90}, true}
	v.pushFrame(frame)
	tt.Frame()
	tt.SetClipboard("012345")
	tt.ClickAt(point)
	tt.Type("ignored")
	tt.Key(ui.Cmd, ui.KeyV)
	tt.Key(0, ui.KeyEnter)
	if v.Command("paste", false) || len(v.inputCh) != 0 {
		t.Fatal("read-only accepted input")
	}
	click(t, tt, "接管操作")
	tt.ClickAt(point)
	if len(v.inputCh) != 2 {
		t.Fatal("no tap")
	}
	<-v.inputCh
	<-v.inputCh
	if active, _ := tt.TextInputActive(); !active {
		t.Fatal("viewport did not take focus")
	}
	expect := func(kind, value string) viewerTouchOp {
		t.Helper()
		if len(v.inputCh) != 1 {
			t.Fatalf("%s: got %d events", kind, len(v.inputCh))
		}
		op := <-v.inputCh
		if op.kind != kind || op.key != value || op.keyboard == nil || op.keyboard.Err() != nil || !op.grpc {
			t.Fatalf("incorrect %s event", kind)
		}
		return op
	}
	tt.Key(0, ui.KeyA)
	tt.Type("a")
	expect("text", "a")
	tt.Type("0+%s !")
	expect("text", "0+%s !")
	tt.Compose("ni", 2)
	tt.Key(0, ui.KeyEnter)
	if len(v.inputCh) != 0 {
		t.Fatal("leaked composition")
	}
	tt.Type("你")
	expect("text", "你")
	tt.Key(0, ui.KeyBackspace)
	expect("key", "Backspace")
	tt.Key(0, ui.KeyLeft)
	expect("key", "ArrowLeft")
	tt.Key(0, ui.KeyEnter)
	expect("key", "Enter")
	tt.Key(0, ui.KeyTab)
	expect("key", "Tab")
	tt.Key(0, ui.KeyEscape)
	expect("key", "GoBack")
	tt.Key(ui.Cmd, ui.KeyV)
	expect("text", "012345")
	tt.SetClipboard("中文\n测试")
	if !tt.Command("paste") {
		t.Fatal("paste menu disabled")
	}
	expect("text", "中文\n测试")
	click(t, tt, "工具")
	if err := tt.ChooseMenuItem("粘贴文本 ⌘V"); err != nil {
		t.Fatal(err)
	}
	expect("text", "中文\n测试")
	tt.Type("a")
	queued := expect("text", "a")
	click(t, tt, "切回只读")
	if queued.keyboard.Err() == nil {
		t.Fatal("queued key survived release")
	}
	click(t, tt, "接管操作")
	tt.ClickAt(point)
	if len(v.inputCh) != 2 {
		t.Fatal("no tap")
	}
	<-v.inputCh
	<-v.inputCh
	tt.SetClipboard(strings.Repeat("1", device.MaxViewerTextBytes+1))
	tt.Key(ui.Cmd, ui.KeyV)
	if len(v.inputCh) != 0 {
		t.Fatal("oversize paste")
	}
	tt.Type("b")
	queued = expect("text", "b")
	v.setStatus("已断开", "断开")
	tt.Frame()
	tt.Type("c")
	if queued.keyboard.Err() == nil || v.Command("paste", false) || len(v.inputCh) != 0 {
		t.Fatal("input during disconnect")
	}
	v.pushFrame(frame)
	tt.Frame()
	tt.Type("d")
	expect("text", "d")
	click(t, tt, "应用")
	if v.Command("paste", false) {
		t.Fatal("paste during apps dialog")
	}
}
