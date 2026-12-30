package maacore

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/ebitengine/purego"
	"github.com/keleus/maa-mygo/internal/store"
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

// ProbeCoreML runs only in the disposable runtime probe. The adapter requires
// Core ML for each graph and returns one bit per successful finite prediction.
func (c *Core) ProbeCoreML() error {
	lib, err := purego.Dlopen(filepath.Join(c.resource, store.CoreMLAdapter), purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return fmt.Errorf("加载 Core ML 适配层失败 · %w", err)
	}
	defer purego.Dlclose(lib)
	ptr, err := purego.Dlsym(lib, "MaaMyGOOrtPrepareV3")
	if err != nil {
		return fmt.Errorf("缺少 r3 五模型验证接口 · %w", err)
	}
	var prepare func() uint32
	purego.RegisterFunc(&prepare, ptr)
	if mask := prepare(); mask != 0x1f {
		var missing []string
		for i, label := range []string{"技能", "朝向", "血条", "文字检测", "文字识别"} {
			if mask&(1<<i) == 0 {
				missing = append(missing, label)
			}
		}
		return fmt.Errorf("Core ML 五模型试运行失败 · %s", strings.Join(missing, "、"))
	}
	return nil
}
