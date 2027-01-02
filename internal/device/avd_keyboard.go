package device

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

const MaxViewerTextBytes = 64 << 10

func printableASCII(text string) bool {
	for _, r := range text {
		if r < ' ' || r > '~' {
			return false
		}
	}
	return true
}

// SendViewerText sends a committed string, never a shell command assembled
// from it. Keep short logins out of the guest clipboard and avoid interpreting
// pasted newlines as Enter or tabs as focus changes.
func SendViewerText(ctx context.Context, c *GRPCClient, t AVDTarget, text string) error {
	if text == "" {
		return nil
	}
	if len(text) > MaxViewerTextBytes || !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return errors.New("文本无效或过长，请分段粘贴")
	}
	if c == nil {
		return sendADBText(ctx, t, text)
	}
	if len(text) <= 256 && printableASCII(text) {
		// KeyboardEvent.text is ASCII only. Don't also populate .key.
		if _, err := c.unary(ctx, "sendKey", appendProtoBytes(nil, 5, []byte(text))); err != nil {
			return errors.New("发送文字失败，请检查模拟器连接")
		}
		return nil
	}
	if err := c.preparePaste(ctx, text); err != nil {
		return errors.New("模拟器剪贴板尚未就绪，请重新粘贴")
	}
	return SendFallbackKey(ctx, t.ADB, t.Address, t.Name, "Paste")
}

// setClipboard only schedules an update. Never press Paste while the
// emulator is still reporting the previous contents.
func (c *GRPCClient) preparePaste(ctx context.Context, text string) error {
	clip := appendProtoBytes(nil, 1, []byte(text))
	if _, err := c.unary(ctx, "setClipboard", clip); err != nil {
		return err
	}
	for range 10 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
		current, err := c.unary(ctx, "getClipboard", nil)
		if err != nil {
			return err
		}
		if bytes.Equal(current, clip) {
			return nil
		}
	}
	return errors.New("模拟器剪贴板未更新")
}

func sendADBText(ctx context.Context, t AVDTarget, text string) error {
	if !printableASCII(text) || len(text) > 256 {
		return errors.New("兼容预览只支持短英文、数字和符号，请通过 AVD 管理重新启动模拟器后输入中文或长文本")
	}
	e := defaultEnv()
	d, err := t.config()
	if err != nil {
		return err
	}
	if err := e.checkADBFile(d.adb); err != nil {
		return err
	}
	if err := e.checkAVD(ctx, d); err != nil {
		return err
	}
	// Pass data only on stdin. Android's input text translates %s into
	// a space, so separate literal %s pairs across invocations.
	payload := strings.ReplaceAll(text, "%s", "%\ns") + "\n"
	const script = `while IFS= read -r line; do input text "$line" || exit 1; done`
	r, err := execCommandInput(ctx, 3*time.Second, strings.NewReader(payload), d.adb, "-s", d.address, "shell", "-T", script)
	if err != nil || !r.Success {
		return errors.New("无法通过 ADB 输入文字")
	}
	return nil
}
