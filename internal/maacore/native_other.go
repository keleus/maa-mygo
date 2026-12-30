//go:build !darwin || !arm64

package maacore

import "errors"

func loadAPI(string) (*api, error) {
	return nil, errors.New("MaaCore 需要 Apple Silicon 版 macOS")
}

func (c *Core) ProbeCoreML() error {
	return errors.New("Core ML 需要 Apple Silicon 版 macOS")
}
