package maacore

import (
	"fmt"
	"sync"

	"github.com/ebitengine/purego"
)

// purego callback slots are finite and never reclaimed. Pass only a numeric
// cookie to MaaCore, so it never retains a Go pointer across calls.
var nativeCallback = sync.OnceValue(func() uintptr {
	return purego.NewCallback(receive)
})

func loadAPI(path string) (*api, error) {
	// Keep the library mapped through process exit. Its global destructors
	// and background threads may outlive the individual AsstHandle.
	lib, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, fmt.Errorf("加载 MaaCore 失败 · %w", err)
	}
	return bind(func(name string, target any) error {
		ptr, err := purego.Dlsym(lib, name)
		if err != nil {
			return err
		}
		purego.RegisterFunc(target, ptr)
		return nil
	}, nativeCallback())
}
