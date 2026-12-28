//go:build !darwin

package host

import (
	"context"
	"errors"
)

func notification(context.Context, string, bool) error {
	return errors.New("系统通知仅支持 macOS")
}
func closePlayer(context.Context, int32, string, string) error {
	return errors.New("仅支持 macOS 模拟器")
}
