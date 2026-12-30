// Package maacore owns the MaaCore ABI inside a short-lived worker process.
// MaaCore's resources are process-global. Use one configuration per process,
// and keep the calling goroutine on the same runtime.LockOSThread from Open
// through Close. The native callback only copies events into a bounded inbox.
package maacore

import (
	"fmt"
	"sync"
)

// Signatures follow AsstCaller.h. Native pointers are opaque. Strings and
// writable image buffers are borrowed only for the duration of a call.
type api struct {
	version     func() string
	setUserDir  func(string) uint8
	setStatic   func(int32, string) uint8
	load        func(string) uint8
	create      func(uintptr, uintptr) uintptr
	setInstance func(uintptr, int32, string) uint8
	connect     func(uintptr, string, string, string) uint8
	appendTask  func(uintptr, string, string) int32
	start       func(uintptr) uint8
	stop        func(uintptr) uint8
	running     func(uintptr) uint8
	backToHome  func(uintptr) uint8
	destroy     func(uintptr)
	callback    uintptr

	capture   func() (captureFunc, error)
	click     func() (clickFunc, error)
	getPNG    func() (imageFunc, error)
	getBGR    func() (imageFunc, error)
	setParams func() (paramsFunc, error)
	evalOCR   func() (ocrFunc, error)
	frameOCR  func() (frameOCRFunc, error)
}

type captureFunc = func(uintptr, uint8) int32
type clickFunc = func(uintptr, int32, int32, uint8) int32
type imageFunc = func(uintptr, *byte, uint64) uint64
type paramsFunc = func(uintptr, int32, string) uint8

type resolver func(name string, target any) error

func optional[F any](lookup resolver, name string) func() (F, error) {
	return sync.OnceValues(func() (F, error) {
		var fn F
		err := lookup(name, &fn)
		if err != nil {
			return fn, fmt.Errorf("当前核心不支持 %s · %w", name, err)
		}
		return fn, nil
	})
}

func bind(lookup resolver, callback uintptr) (*api, error) {
	a := &api{callback: callback}
	for _, symbol := range []struct {
		name   string
		target any
	}{
		{"AsstGetVersion", &a.version},
		{"AsstSetUserDir", &a.setUserDir},
		{"AsstSetStaticOption", &a.setStatic},
		{"AsstLoadResource", &a.load},
		{"AsstCreateEx", &a.create},
		{"AsstSetInstanceOption", &a.setInstance},
		{"AsstConnect", &a.connect},
		{"AsstAppendTask", &a.appendTask},
		{"AsstStart", &a.start},
		{"AsstStop", &a.stop},
		{"AsstRunning", &a.running},
		{"AsstBackToHome", &a.backToHome},
		{"AsstDestroy", &a.destroy},
	} {
		if err := lookup(symbol.name, symbol.target); err != nil {
			return nil, fmt.Errorf("无法加载核心符号 %s · %w", symbol.name, err)
		}
	}
	// Older runtimes can still run queues without control or image support.
	a.capture = optional[captureFunc](lookup, "AsstAsyncScreencap")
	a.click = optional[clickFunc](lookup, "AsstAsyncClick")
	a.getPNG = optional[imageFunc](lookup, "AsstGetImage")
	a.getBGR = optional[imageFunc](lookup, "AsstGetImageBgr")
	a.setParams = optional[paramsFunc](lookup, "AsstSetTaskParams")
	a.evalOCR = optional[ocrFunc](lookup, "AsstEvalOcr")
	a.frameOCR = optional[frameOCRFunc](lookup, "MaaMyGOFrameOcrV1")
	return a, nil
}
