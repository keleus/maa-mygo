//go:build darwin && arm64

package vision

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// Headless CoreGraphics + CoreText text renderer for generating synthetic
// in-memory / t.TempDir() test samples using macOS system fonts without
// creating any windows or touching AppKit.
var (
	renderOnce sync.Once
	renderErr  error

	cgColorSpaceCreateDeviceRGB func() uintptr
	cgColorSpaceRelease         func(uintptr)
	cgBitmapContextCreate       func(data unsafe.Pointer, w, h, bpc, bpr, space uintptr, info uint32) uintptr
	cgContextRelease            func(uintptr)
	cgContextSetRGBFillColor    func(ctx uintptr, r, g, b, a float64)
	cgContextFillRect           func(ctx uintptr, rect cgRect)
	cgContextSetTextPosition    func(ctx uintptr, x, y float64)

	ctFontCreateWithName           func(name objc.ID, size float64, matrix unsafe.Pointer) uintptr
	ctLineCreateWithAttributedStr  func(attrStr objc.ID) uintptr
	ctLineGetTypographicBounds     func(line uintptr, ascent, descent, leading *float64) float64
	ctLineDraw                     func(line, ctx uintptr)
	cfRelease                      func(uintptr)
	kCTFontAttributeName           objc.ID
	kCTForegroundColorFromCtxAttr  objc.ID
	kCFBooleanTrue                 objc.ID
	clsNSAttributedString          objc.ID
	selInitWithStringAttributes    objc.SEL
	selDictionaryWithObjectsForKey objc.SEL
	msgInitStrAttrs                func(objc.ID, objc.SEL, objc.ID, objc.ID) objc.ID
	msgDictWithObjsKeys            func(objc.ID, objc.SEL, unsafe.Pointer, unsafe.Pointer, uintptr) objc.ID
)

func loadTestRenderer(t *testing.T) {
	t.Helper()
	if err := loadVision(); err != nil {
		t.Fatalf("loadVision: %v", err)
	}
	renderOnce.Do(func() {
		open := func(path string) (uintptr, error) {
			return purego.Dlopen(path, purego.RTLD_GLOBAL|purego.RTLD_NOW)
		}
		cf, err := open("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation")
		if err != nil {
			renderErr = err
			return
		}
		cg, err := open("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics")
		if err != nil {
			renderErr = err
			return
		}
		ct, err := open("/System/Library/Frameworks/CoreText.framework/CoreText")
		if err != nil {
			renderErr = err
			return
		}
		objcLib, err := open("/usr/lib/libobjc.A.dylib")
		if err != nil {
			renderErr = err
			return
		}
		msgSendPtr, err := purego.Dlsym(objcLib, "objc_msgSend")
		if err != nil {
			renderErr = err
			return
		}

		purego.RegisterLibFunc(&cfRelease, cf, "CFRelease")
		purego.RegisterLibFunc(&cgColorSpaceCreateDeviceRGB, cg, "CGColorSpaceCreateDeviceRGB")
		purego.RegisterLibFunc(&cgColorSpaceRelease, cg, "CGColorSpaceRelease")
		purego.RegisterLibFunc(&cgBitmapContextCreate, cg, "CGBitmapContextCreate")
		purego.RegisterLibFunc(&cgContextRelease, cg, "CGContextRelease")
		purego.RegisterLibFunc(&cgContextSetRGBFillColor, cg, "CGContextSetRGBFillColor")
		purego.RegisterLibFunc(&cgContextFillRect, cg, "CGContextFillRect")
		purego.RegisterLibFunc(&cgContextSetTextPosition, cg, "CGContextSetTextPosition")

		purego.RegisterLibFunc(&ctFontCreateWithName, ct, "CTFontCreateWithName")
		purego.RegisterLibFunc(&ctLineCreateWithAttributedStr, ct, "CTLineCreateWithAttributedString")
		purego.RegisterLibFunc(&ctLineGetTypographicBounds, ct, "CTLineGetTypographicBounds")
		purego.RegisterLibFunc(&ctLineDraw, ct, "CTLineDraw")

		readSymbolID := func(lib uintptr, name string) (objc.ID, error) {
			sym, err := purego.Dlsym(lib, name)
			if err != nil {
				return 0, err
			}
			ptr := *(*unsafe.Pointer)(unsafe.Pointer(&sym))
			return *(*objc.ID)(ptr), nil
		}
		if kCTFontAttributeName, err = readSymbolID(ct, "kCTFontAttributeName"); err != nil {
			renderErr = err
			return
		}
		if kCTForegroundColorFromCtxAttr, err = readSymbolID(ct, "kCTForegroundColorFromContextAttributeName"); err != nil {
			renderErr = err
			return
		}
		if kCFBooleanTrue, err = readSymbolID(cf, "kCFBooleanTrue"); err != nil {
			renderErr = err
			return
		}

		clsNSAttributedString = objc.ID(objc.GetClass("NSAttributedString"))
		selInitWithStringAttributes = objc.RegisterName("initWithString:attributes:")
		selDictionaryWithObjectsForKey = objc.RegisterName("initWithObjects:forKeys:count:")
		purego.RegisterFunc(&msgInitStrAttrs, msgSendPtr)
		purego.RegisterFunc(&msgDictWithObjsKeys, msgSendPtr)
	})
	if renderErr != nil {
		t.Fatalf("loadTestRenderer: %v", renderErr)
	}
}

type textDraw struct {
	text     string
	x, y     float64 // top-left pixel center
	fontName string
	fontSize float64
}

func renderSamplePNG(t *testing.T, name string, w, h int, darkBG bool, items []textDraw) []byte {
	t.Helper()
	loadTestRenderer(t)

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	pool := poolPush()
	defer poolPop(pool)

	pix := make([]byte, w*h*4)
	space := cgColorSpaceCreateDeviceRGB()
	if space == 0 {
		t.Fatal("CGColorSpaceCreateDeviceRGB failed")
	}
	defer cgColorSpaceRelease(space)

	const kCGImageAlphaPremultipliedLast = 1
	ctx := cgBitmapContextCreate(unsafe.Pointer(&pix[0]), uintptr(w), uintptr(h), 8, uintptr(w*4), space, kCGImageAlphaPremultipliedLast)
	if ctx == 0 {
		t.Fatal("CGBitmapContextCreate failed")
	}
	defer cgContextRelease(ctx)

	if darkBG {
		cgContextSetRGBFillColor(ctx, 0.12, 0.13, 0.15, 1)
	} else {
		cgContextSetRGBFillColor(ctx, 1, 1, 1, 1)
	}
	cgContextFillRect(ctx, cgRect{x: 0, y: 0, w: float64(w), h: float64(h)})

	if darkBG {
		cgContextSetRGBFillColor(ctx, 1, 1, 1, 1)
	} else {
		cgContextSetRGBFillColor(ctx, 0, 0, 0, 1)
	}

	for _, item := range items {
		fontName := item.fontName
		if fontName == "" {
			fontName = "HelveticaNeue-Bold"
		}
		nsFontName := newNSString(fontName)
		font := ctFontCreateWithName(nsFontName, item.fontSize, nil)
		releaseObj(nsFontName)
		if font == 0 {
			t.Fatalf("CTFontCreateWithName(%q) failed", fontName)
		}

		keys := [2]objc.ID{kCTFontAttributeName, kCTForegroundColorFromCtxAttr}
		vals := [2]objc.ID{objc.ID(font), kCFBooleanTrue}
		attrs := msgDictWithObjsKeys(
			msgID(clsNSDictionary, selAlloc),
			selDictionaryWithObjectsForKey,
			unsafe.Pointer(&vals[0]),
			unsafe.Pointer(&keys[0]),
			2,
		)
		runtime.KeepAlive(&keys)
		runtime.KeepAlive(&vals)

		nsText := newNSString(item.text)
		attrStr := msgInitStrAttrs(msgID(clsNSAttributedString, selAlloc), selInitWithStringAttributes, nsText, attrs)
		line := ctLineCreateWithAttributedStr(attrStr)

		var ascent, descent, leading float64
		lineW := ctLineGetTypographicBounds(line, &ascent, &descent, &leading)
		cgY := float64(h) - item.y
		cgContextSetTextPosition(ctx, item.x-lineW/2, cgY-(ascent-descent)/2)
		ctLineDraw(line, ctx)

		cfRelease(line)
		releaseObj(attrStr)
		releaseObj(nsText)
		releaseObj(attrs)
		cfRelease(font)
	}
	runtime.KeepAlive(pix)

	img := &image.RGBA{
		Pix:    pix,
		Stride: w * 4,
		Rect:   image.Rect(0, 0, w, h),
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}

	samplePath := filepath.Join(t.TempDir(), name+".png")
	if err := os.WriteFile(samplePath, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("write temp sample: %v", err)
	}
	data, err := os.ReadFile(samplePath)
	if err != nil {
		t.Fatalf("read temp sample: %v", err)
	}
	return data
}

func TestRecognizeCoordinateProjection(t *testing.T) {
	// Render at 640x360 (half of 1280x720) to verify normalized projection to
	// 1280x720 top-left coordinates regardless of source resolution.
	sample := renderSamplePNG(t, "coords", 640, 360, false, []textDraw{
		{text: "ALPHA", x: 100, y: 60, fontSize: 28},  // -> (200, 120)
		{text: "BETA", x: 540, y: 60, fontSize: 28},   // -> (1080, 120)
		{text: "GAMMA", x: 100, y: 300, fontSize: 28}, // -> (200, 600)
		{text: "DELTA", x: 540, y: 300, fontSize: 28}, // -> (1080, 600)
	})

	texts, err := Recognize(context.Background(), sample, "en-US")
	if err != nil {
		t.Fatalf("Recognize: %v", err)
	}

	want := map[string][2]float64{
		"ALPHA": {200, 120},
		"BETA":  {1080, 120},
		"GAMMA": {200, 600},
		"DELTA": {1080, 600},
	}
	found := make(map[string]Text, len(want))
	for _, item := range texts {
		key := strings.ToUpper(strings.TrimSpace(item.Value))
		if _, ok := want[key]; ok {
			found[key] = item
		}
	}
	for label, pos := range want {
		got, ok := found[label]
		if !ok {
			t.Fatalf("missing %q in results %+v", label, texts)
		}
		if math.Abs(got.X-pos[0]) > 40 || math.Abs(got.Y-pos[1]) > 30 {
			t.Fatalf("%q projected to (%.1f, %.1f), want near (%.1f, %.1f)", label, got.X, got.Y, pos[0], pos[1])
		}
		if got.Confidence < 0.7 || got.Confidence > 1.0 {
			t.Fatalf("%q confidence = %v, want in [0.7, 1.0]", label, got.Confidence)
		}
	}
}

func TestRecognizeDormClocks(t *testing.T) {
	// Legacy narrow image input: 3 stacked rows scaled 4x -> 480x624.
	clocks := []string{"01:23:45", "00:45:10", "05:12:30"}
	const rowH = 52 * 4
	items := make([]textDraw, len(clocks))
	for i, c := range clocks {
		items[i] = textDraw{
			text:     c,
			x:        240,
			y:        float64(i*rowH + rowH/2),
			fontName: "Menlo-Bold",
			fontSize: 64,
		}
	}
	sample := renderSamplePNG(t, "dorm-clocks", 480, len(clocks)*rowH, true, items)

	texts, err := Recognize(context.Background(), sample, "en-US")
	if err != nil {
		t.Fatalf("Recognize dorm strip: %v", err)
	}

	got := make([]string, len(clocks))
	for _, item := range texts {
		row := int(item.Y * float64(len(clocks)) / 720.0)
		if item.Confidence >= 0.7 && row >= 0 && row < len(got) {
			got[row] = strings.ReplaceAll(strings.TrimSpace(item.Value), " ", "")
		}
	}
	for i, want := range clocks {
		if got[i] != want {
			t.Fatalf("row %d: got %q, want %q (all texts: %+v)", i, got[i], want, texts)
		}
	}
}

func TestRecruitEndToEndAllLocales(t *testing.T) {
	cases := []struct {
		client   string
		fontName string
		title    string
		slots    [4]string
		want     [4]string
	}{
		{
			client:   "YoStarEN",
			fontName: "HelveticaNeue-Bold",
			title:    "RECRUIT",
			slots:    [4]string{"Expedite", "Recruit Now", "Hire", "Expedite"},
			want:     [4]string{"Running", "Empty", "Done", "Running"},
		},
		{
			client:   "Official",
			fontName: "PingFangSC-Semibold",
			title:    "公开招募",
			slots:    [4]string{"立即招募", "开始招募", "聘用候选人", "开始招募"},
			want:     [4]string{"Running", "Empty", "Done", "Empty"},
		},
		{
			client:   "txwy",
			fontName: "PingFangTC-Semibold",
			title:    "公開招募",
			slots:    [4]string{"立即招募", "開始招募", "聘用候選人", ""},
			want:     [4]string{"Running", "Empty", "Done", ""},
		},
		{
			client:   "YoStarJP",
			fontName: "HiraginoSans-W6",
			title:    "公開求人",
			slots:    [4]string{"緊急招集", "求人開始", "候補者採用", ""},
			want:     [4]string{"Running", "Empty", "Done", ""},
		},
		{
			client:   "YoStarKR",
			fontName: "AppleSDGothicNeo-Bold",
			title:    "공개모집",
			slots:    [4]string{"즉시모집", "모집개시", "채용하기", ""},
			want:     [4]string{"Running", "Empty", "Done", ""},
		},
	}

	slotCenters := [4][2]float64{
		{300, 370},
		{900, 370},
		{300, 580},
		{900, 580},
	}

	for _, tc := range cases {
		t.Run(tc.client, func(t *testing.T) {
			draws := []textDraw{
				{text: tc.title, x: 150, y: 145, fontName: tc.fontName, fontSize: 38},
			}
			for i, label := range tc.slots {
				if label == "" {
					continue
				}
				draws = append(draws, textDraw{
					text:     label,
					x:        slotCenters[i][0],
					y:        slotCenters[i][1],
					fontName: tc.fontName,
					fontSize: 36,
				})
			}
			sample := renderSamplePNG(t, "recruit-"+tc.client, 1280, 720, true, draws)

			// Warm up the language model first so first-use model initialization
			// does not trip Recruit's strict 1-second budget.
			labels, _ := lookupRecruitLabels(tc.client)
			warmTexts, err := Recognize(context.Background(), sample, labels.language)
			if err != nil {
				t.Fatalf("warm Recognize(%s): %v", labels.language, err)
			}

			got := Recruit(context.Background(), sample, tc.client)
			if got != tc.want {
				t.Fatalf("Recruit(%s): got %v, want %v (warm texts: %+v)", tc.client, got, tc.want, warmTexts)
			}
		})
	}
}

func TestRecognizeBlankCorruptAndRepeatedCalls(t *testing.T) {
	// 1. Blank PNG should succeed with zero observations.
	blank := image.NewRGBA(image.Rect(0, 0, 128, 72))
	for y := range 72 {
		for x := range 128 {
			blank.SetRGBA(x, y, color.RGBA{R: 32, G: 32, B: 32, A: 255})
		}
	}
	var blankBuf bytes.Buffer
	if err := png.Encode(&blankBuf, blank); err != nil {
		t.Fatalf("encode blank png: %v", err)
	}
	texts, err := Recognize(context.Background(), blankBuf.Bytes(), "en-US")
	if err != nil {
		t.Fatalf("blank Recognize error: %v", err)
	}
	if len(texts) != 0 {
		t.Fatalf("blank Recognize got %+v, want empty", texts)
	}

	// 2. Corrupt image bytes should return an error cleanly without panicking.
	if _, err := Recognize(context.Background(), []byte("not a valid png image"), "en-US"); err == nil {
		t.Fatal("corrupt image should return an error")
	}

	// 3. Empty language falls back to Vision's default recognizer without error.
	sample := renderSamplePNG(t, "stress", 320, 120, false, []textDraw{
		{text: "01:23:45", x: 160, y: 60, fontName: "Menlo-Bold", fontSize: 40},
	})
	if res, err := Recognize(context.Background(), sample, ""); err != nil || len(res) == 0 || !strings.Contains(res[0].Value, "01:23:45") {
		t.Fatalf("empty language Recognize = (%+v, %v), want 01:23:45", res, err)
	}

	// 4. Repeated sequential, concurrent, and canceling calls verify
	// autorelease pool & native object lifecycle stability.
	for i := range 12 {
		ctx, cancel := context.WithCancel(context.Background())
		res, err := Recognize(ctx, sample, "en-US")
		cancel()
		if err != nil {
			t.Fatalf("iter %d: %v", i, err)
		}
		if len(res) == 0 || !strings.Contains(res[0].Value, "01:23:45") {
			t.Fatalf("iter %d: unexpected result %+v", i, res)
		}
	}

	// Trigger cancellation race against active Vision execution to ensure
	// -[VNRequest cancel] never touches a released request.
	for range 4 {
		ctx, cancel := context.WithCancel(context.Background())
		go cancel()
		_, _ = Recognize(ctx, sample, "en-US")
	}

	var wg sync.WaitGroup
	errCh := make(chan error, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := Recognize(context.Background(), sample, "en-US")
			if err != nil {
				errCh <- err
				return
			}
			if len(res) == 0 || !strings.Contains(res[0].Value, "01:23:45") {
				errCh <- os.ErrInvalid
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent Recognize failed: %v", err)
	}
}
