package maacore

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"time"
)

const (
	Width  = 1280
	Height = 720
	bgrLen = Width * Height * 3
	pngCap = 4 << 20
)

func (c *Core) checkIdle() error {
	if err := c.ready(); err != nil {
		return err
	}
	if c.Running() {
		return errors.New("请等待当前任务执行完成")
	}
	return nil
}

// An async ID acknowledges submission only. Wait for its matching completion
// and preserve unrelated task callbacks for Next. Never retry a timed-out tap.
func (c *Core) waitCall(ctx context.Context, id int32, operation string) error {
	if id <= 0 {
		return fmt.Errorf("核心拒绝 %s", operation)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for {
		raw, err := c.inbox.read(ctx)
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("%s 回调超时，执行结果未知 · %w", operation, err)
		}
		if err != nil {
			return err
		}
		switch raw.code {
		case 0, 1:
			c.inbox.bytes.Add(-int64(len(raw.data)))
			return errors.New("核心内部错误")
		case 4:
			e, err := c.inbox.decode(raw)
			if err != nil {
				return err
			}
			if e.Data["async_call_id"] != json.Number(strconv.FormatInt(int64(id), 10)) {
				continue
			}
			details, _ := e.Data["details"].(map[string]any)
			if e.Data["what"] != operation || details["ret"] != true {
				return fmt.Errorf("%s 执行失败", operation)
			}
			return nil
		default:
			if len(c.pending) >= maxEvents {
				c.inbox.fail()
				return errOverflow
			}
			c.pending = append(c.pending, raw)
		}
	}
}

func (c *Core) Click(ctx context.Context, x, y int32) error {
	if x < 0 || x >= Width || y < 0 || y >= Height {
		return errors.New("点击位置超出 1280 × 720 画面")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := c.checkIdle(); err != nil {
		return err
	}
	click, err := c.api.click()
	if err != nil {
		return err
	}
	return c.waitCall(ctx, click(c.handle, x, y, 0), "Click")
}

// Screenshot requests a fresh capture and returns a caller-owned frame.
func (c *Core) Screenshot(ctx context.Context, format string) ([]byte, error) {
	return c.screenshot(ctx, format, false)
}

// BorrowScreenshot requests a fresh capture with the lifetime of BorrowCachedFrame.
func (c *Core) BorrowScreenshot(ctx context.Context, format string) ([]byte, error) {
	return c.screenshot(ctx, format, true)
}

func (c *Core) screenshot(ctx context.Context, format string, borrow bool) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := c.checkIdle(); err != nil {
		return nil, err
	}
	if format != "png" && format != "bgr" {
		return nil, errors.New("截图路径请使用 .png 或 .bgr 后缀")
	}
	capture, err := c.api.capture()
	if err != nil {
		return nil, err
	}
	if err := c.waitCall(ctx, capture(c.handle, 0), "Screencap"); err != nil {
		return nil, err
	}
	return c.cachedFrame(format, borrow)
}

// CachedFrame reads an existing frame without replacing a task's last capture.
// The caller owns the returned "png" or packed "bgr" bytes.
func (c *Core) CachedFrame(format string) ([]byte, error) {
	return c.cachedFrame(format, false)
}

// BorrowCachedFrame reads the same frame into mutable worker storage. Consume
// it on the owner thread before the next BorrowCachedFrame or BorrowScreenshot
// call (even one that fails) or Close, including through any copy of this Core.
func (c *Core) BorrowCachedFrame(format string) ([]byte, error) {
	return c.cachedFrame(format, true)
}

func (c *Core) cachedFrame(format string, borrow bool) ([]byte, error) {
	if err := c.checkIdle(); err != nil {
		return nil, err
	}
	var get imageFunc
	var err error
	var capacity int
	switch format {
	case "png":
		get, err = c.api.getPNG()
		capacity = pngCap
	case "bgr":
		get, err = c.api.getBGR()
		capacity = bgrLen
	default:
		return nil, errors.New("截图路径请使用 .png 或 .bgr 后缀")
	}
	if err != nil {
		return nil, err
	}
	var buf []byte
	if borrow && len(c.frame) >= capacity {
		buf = c.frame[:capacity]
	} else {
		buf = make([]byte, capacity)
		if borrow {
			c.frame = buf
		}
	}
	n := get(c.handle, &buf[0], uint64(capacity))
	runtime.KeepAlive(buf)
	if n == 0 || n > uint64(capacity) {
		return nil, errors.New("读取截图失败")
	}
	buf = buf[:n:n]
	if format == "bgr" {
		if n != bgrLen {
			return nil, errors.New("核心返回的 BGR 截图大小不符")
		}
	} else if len(buf) < 32 || !bytes.HasPrefix(buf, []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")) ||
		binary.BigEndian.Uint32(buf[16:20]) != Width || binary.BigEndian.Uint32(buf[20:24]) != Height ||
		!bytes.HasSuffix(buf, []byte("IEND\xaeB\x60\x82")) {
		return nil, errors.New("核心返回的 PNG 截图无效或尺寸不符")
	}
	return buf, nil
}

// SetParams replaces the complete native parameters for a queued or running
// task. The worker validates changes and merges patches before calling it.
func (c *Core) SetParams(id int32, params map[string]any) error {
	if err := c.ready(); err != nil {
		return err
	}
	if id <= 0 {
		return errors.New("任务编号无效或任务已停止")
	}
	args, err := encodeParams(params)
	if err != nil {
		return err
	}
	set, err := c.api.setParams()
	if err != nil {
		return err
	}
	if set(c.handle, id, args) == 0 {
		return fmt.Errorf("任务 %d 已结束或核心拒绝修改参数", id)
	}
	return nil
}
