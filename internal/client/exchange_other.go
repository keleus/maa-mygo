//go:build !darwin

package client

import "errors"

func exchange(first, second string) error { return errors.New("客户端替换仅支持 macOS") }
