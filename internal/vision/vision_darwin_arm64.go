//go:build darwin && arm64

package vision

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"structs"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

const (
	platformSupported    = true
	nsUTF8StringEncoding = 4
)

// cgRect matches CoreGraphics CGRect on darwin/arm64 (four float64 HFA fields).
type cgRect struct {
	_          structs.HostLayout
	x, y, w, h float64
}

var (
	visionOnce sync.Once
	visionErr  error

	poolPush func() uintptr
	poolPop  func(uintptr)

	msgID              func(objc.ID, objc.SEL) objc.ID
	msgVoid            func(objc.ID, objc.SEL)
	msgSetID           func(objc.ID, objc.SEL, objc.ID)
	msgSetBool         func(objc.ID, objc.SEL, bool)
	msgInitBytesLen    func(objc.ID, objc.SEL, unsafe.Pointer, uintptr) objc.ID
	msgInitBytesLenEnc func(objc.ID, objc.SEL, unsafe.Pointer, uintptr, uintptr) objc.ID
	msgInitObjectsCnt  func(objc.ID, objc.SEL, unsafe.Pointer, uintptr) objc.ID
	msgInitDataOpts    func(objc.ID, objc.SEL, objc.ID, objc.ID) objc.ID
	msgPerformErr      func(objc.ID, objc.SEL, objc.ID, unsafe.Pointer) bool
	msgUInt            func(objc.ID, objc.SEL) uintptr
	msgIDWithUInt      func(objc.ID, objc.SEL, uintptr) objc.ID
	msgRect            func(objc.ID, objc.SEL) cgRect
	msgFloat32         func(objc.ID, objc.SEL) float32
	msgUTF8String      func(objc.ID, objc.SEL) string

	clsNSString               objc.ID
	clsNSData                 objc.ID
	clsNSArray                objc.ID
	clsNSDictionary           objc.ID
	clsVNRecognizeTextRequest objc.ID
	clsVNImageRequestHandler  objc.ID

	selAlloc                     objc.SEL
	selInit                      objc.SEL
	selRelease                   objc.SEL
	selInitWithBytesLen          objc.SEL
	selInitWithBytesLenEnc       objc.SEL
	selInitWithObjectsCount      objc.SEL
	selSetRecognitionLanguages   objc.SEL
	selSetUsesLanguageCorrection objc.SEL
	selInitWithDataOptions       objc.SEL
	selPerformRequestsError      objc.SEL
	selCancel                    objc.SEL
	selResults                   objc.SEL
	selCount                     objc.SEL
	selObjectAtIndex             objc.SEL
	selTopCandidates             objc.SEL
	selBoundingBox               objc.SEL
	selString                    objc.SEL
	selConfidence                objc.SEL
	selUTF8String                objc.SEL
	selLocalizedDescription      objc.SEL
)

func loadVision() error {
	visionOnce.Do(func() {
		objcLib, err := purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_GLOBAL|purego.RTLD_NOW)
		if err != nil {
			visionErr = fmt.Errorf("vision: 加载 libobjc 失败 · %w", err)
			return
		}
		if _, err := purego.Dlopen("/System/Library/Frameworks/Foundation.framework/Foundation", purego.RTLD_GLOBAL|purego.RTLD_NOW); err != nil {
			visionErr = fmt.Errorf("vision: 加载 Foundation 失败 · %w", err)
			return
		}
		if _, err := purego.Dlopen("/System/Library/Frameworks/Vision.framework/Vision", purego.RTLD_GLOBAL|purego.RTLD_NOW); err != nil {
			visionErr = fmt.Errorf("vision: 加载 Vision 失败 · %w", err)
			return
		}

		msgSendPtr, err := purego.Dlsym(objcLib, "objc_msgSend")
		if err != nil {
			visionErr = fmt.Errorf("vision: 解析 objc_msgSend 失败 · %w", err)
			return
		}
		pushPtr, err := purego.Dlsym(objcLib, "objc_autoreleasePoolPush")
		if err != nil {
			visionErr = fmt.Errorf("vision: 解析 objc_autoreleasePoolPush 失败 · %w", err)
			return
		}
		popPtr, err := purego.Dlsym(objcLib, "objc_autoreleasePoolPop")
		if err != nil {
			visionErr = fmt.Errorf("vision: 解析 objc_autoreleasePoolPop 失败 · %w", err)
			return
		}

		purego.RegisterFunc(&poolPush, pushPtr)
		purego.RegisterFunc(&poolPop, popPtr)

		purego.RegisterFunc(&msgID, msgSendPtr)
		purego.RegisterFunc(&msgVoid, msgSendPtr)
		purego.RegisterFunc(&msgSetID, msgSendPtr)
		purego.RegisterFunc(&msgSetBool, msgSendPtr)
		purego.RegisterFunc(&msgInitBytesLen, msgSendPtr)
		purego.RegisterFunc(&msgInitBytesLenEnc, msgSendPtr)
		purego.RegisterFunc(&msgInitObjectsCnt, msgSendPtr)
		purego.RegisterFunc(&msgInitDataOpts, msgSendPtr)
		purego.RegisterFunc(&msgPerformErr, msgSendPtr)
		purego.RegisterFunc(&msgUInt, msgSendPtr)
		purego.RegisterFunc(&msgIDWithUInt, msgSendPtr)
		purego.RegisterFunc(&msgRect, msgSendPtr)
		purego.RegisterFunc(&msgFloat32, msgSendPtr)
		purego.RegisterFunc(&msgUTF8String, msgSendPtr)

		lookupClass := func(name string) (objc.ID, error) {
			c := objc.GetClass(name)
			if c == 0 {
				return 0, fmt.Errorf("vision: 未找到 Objective-C 类 %s", name)
			}
			return objc.ID(c), nil
		}
		for _, pair := range []struct {
			name string
			dst  *objc.ID
		}{
			{"NSString", &clsNSString},
			{"NSData", &clsNSData},
			{"NSArray", &clsNSArray},
			{"NSDictionary", &clsNSDictionary},
			{"VNRecognizeTextRequest", &clsVNRecognizeTextRequest},
			{"VNImageRequestHandler", &clsVNImageRequestHandler},
		} {
			c, err := lookupClass(pair.name)
			if err != nil {
				visionErr = err
				return
			}
			*pair.dst = c
		}

		selAlloc = objc.RegisterName("alloc")
		selInit = objc.RegisterName("init")
		selRelease = objc.RegisterName("release")
		selInitWithBytesLen = objc.RegisterName("initWithBytes:length:")
		selInitWithBytesLenEnc = objc.RegisterName("initWithBytes:length:encoding:")
		selInitWithObjectsCount = objc.RegisterName("initWithObjects:count:")
		selSetRecognitionLanguages = objc.RegisterName("setRecognitionLanguages:")
		selSetUsesLanguageCorrection = objc.RegisterName("setUsesLanguageCorrection:")
		selInitWithDataOptions = objc.RegisterName("initWithData:options:")
		selPerformRequestsError = objc.RegisterName("performRequests:error:")
		selCancel = objc.RegisterName("cancel")
		selResults = objc.RegisterName("results")
		selCount = objc.RegisterName("count")
		selObjectAtIndex = objc.RegisterName("objectAtIndex:")
		selTopCandidates = objc.RegisterName("topCandidates:")
		selBoundingBox = objc.RegisterName("boundingBox")
		selString = objc.RegisterName("string")
		selConfidence = objc.RegisterName("confidence")
		selUTF8String = objc.RegisterName("UTF8String")
		selLocalizedDescription = objc.RegisterName("localizedDescription")
	})
	return visionErr
}

func releaseObj(id objc.ID) {
	if id != 0 {
		msgVoid(id, selRelease)
	}
}

func newNSString(s string) objc.ID {
	raw := msgID(clsNSString, selAlloc)
	if raw == 0 {
		return 0
	}
	if len(s) == 0 {
		return msgID(raw, selInit)
	}
	id := msgInitBytesLenEnc(raw, selInitWithBytesLenEnc, unsafe.Pointer(unsafe.StringData(s)), uintptr(len(s)), nsUTF8StringEncoding)
	runtime.KeepAlive(s)
	return id
}

func newSingleNSArray(item objc.ID) objc.ID {
	raw := msgID(clsNSArray, selAlloc)
	if raw == 0 {
		return 0
	}
	elem := item
	arr := msgInitObjectsCnt(raw, selInitWithObjectsCount, unsafe.Pointer(&elem), 1)
	runtime.KeepAlive(&elem)
	return arr
}

func nsErrorMessage(nsErr objc.ID) string {
	if nsErr == 0 {
		return "未知错误"
	}
	desc := msgID(nsErr, selLocalizedDescription)
	if desc == 0 {
		return "未知错误"
	}
	s := msgUTF8String(desc, selUTF8String)
	if s == "" {
		return "未知错误"
	}
	return s
}

func recognizeSync(ctx context.Context, png []byte, language string) ([]Text, error) {
	if err := loadVision(); err != nil {
		return nil, err
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if len(png) == 0 {
		return nil, errors.New("vision: 图片数据为空")
	}

	// Autorelease pools are thread-local in Objective-C; keep this goroutine
	// pinned to a single OS thread until the pool has been popped.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	pool := poolPush()
	defer poolPop(pool)

	req := msgID(msgID(clsVNRecognizeTextRequest, selAlloc), selInit)
	if req == 0 {
		return nil, errors.New("vision: 创建 VNRecognizeTextRequest 失败")
	}
	defer releaseObj(req)

	if language != "" {
		langStr := newNSString(language)
		if langStr == 0 {
			return nil, errors.New("vision: 构造语言标识失败")
		}
		defer releaseObj(langStr)

		langs := newSingleNSArray(langStr)
		if langs == 0 {
			return nil, errors.New("vision: 构造语言列表失败")
		}
		defer releaseObj(langs)

		msgSetID(req, selSetRecognitionLanguages, langs)
	}
	msgSetBool(req, selSetUsesLanguageCorrection, false)

	data := msgInitBytesLen(msgID(clsNSData, selAlloc), selInitWithBytesLen, unsafe.Pointer(&png[0]), uintptr(len(png)))
	runtime.KeepAlive(png)
	if data == 0 {
		return nil, errors.New("vision: 构造 NSData 失败")
	}
	defer releaseObj(data)

	opts := msgID(msgID(clsNSDictionary, selAlloc), selInit)
	if opts == 0 {
		return nil, errors.New("vision: 构造选项字典失败")
	}
	defer releaseObj(opts)

	handler := msgInitDataOpts(msgID(clsVNImageRequestHandler, selAlloc), selInitWithDataOptions, data, opts)
	if handler == 0 {
		return nil, errors.New("vision: 创建 VNImageRequestHandler 失败")
	}
	defer releaseObj(handler)

	reqs := newSingleNSArray(req)
	if reqs == 0 {
		return nil, errors.New("vision: 构造请求列表失败")
	}
	defer releaseObj(reqs)

	// Serialize cancellation with request cleanup so -[VNRequest cancel] can
	// never touch a released object. Deferred after releaseObj(req) so it runs
	// before releaseObj(req).
	if ctx != nil && ctx.Done() != nil {
		var (
			cancelMu    sync.Mutex
			reqFinished bool
		)
		stopCancel := context.AfterFunc(ctx, func() {
			cancelMu.Lock()
			defer cancelMu.Unlock()
			if reqFinished {
				return
			}
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			p := poolPush()
			defer poolPop(p)
			msgVoid(req, selCancel)
		})
		defer func() {
			stopCancel()
			cancelMu.Lock()
			reqFinished = true
			cancelMu.Unlock()
		}()
	}

	var nsErr objc.ID
	ok := msgPerformErr(handler, selPerformRequestsError, reqs, unsafe.Pointer(&nsErr))
	runtime.KeepAlive(&nsErr)
	if !ok {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		return nil, fmt.Errorf("vision: 识别失败 · %s", nsErrorMessage(nsErr))
	}

	results := msgID(req, selResults)
	if results == 0 {
		return nil, nil
	}
	count := msgUInt(results, selCount)
	if count == 0 {
		return nil, nil
	}

	out := make([]Text, 0, count)
	for i := range count {
		obs := msgIDWithUInt(results, selObjectAtIndex, i)
		if obs == 0 {
			continue
		}
		cands := msgIDWithUInt(obs, selTopCandidates, 1)
		if cands == 0 || msgUInt(cands, selCount) == 0 {
			continue
		}
		cand := msgIDWithUInt(cands, selObjectAtIndex, 0)
		if cand == 0 {
			continue
		}
		strID := msgID(cand, selString)
		if strID == 0 {
			continue
		}
		val := msgUTF8String(strID, selUTF8String)
		box := msgRect(obs, selBoundingBox)
		conf := msgFloat32(cand, selConfidence)
		out = append(out, Text{
			Value:      val,
			X:          (box.x + box.w/2) * 1280,
			Y:          (1 - (box.y + box.h/2)) * 720,
			Confidence: float64(conf),
		})
	}
	return out, nil
}
