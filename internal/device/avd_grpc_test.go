package device

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/h2c"
)

func TestAVDGRPCPortAndDiscoveryINI(t *testing.T) {
	for serial, want := range map[string]int{
		"emulator-5554": 8554,
		"emulator-5556": 8555,
		"emulator-5564": 8559,
		"emulator-5682": 8618,
	} {
		if got, ok := AVDGRPCPort(serial); !ok || got != want {
			t.Fatalf("AVDGRPCPort(%q) = (%d, %v), want %d", serial, got, ok, want)
		}
	}
	for _, bad := range []string{"127.0.0.1:5555", "emulator-5555", "emulator-5552", ""} {
		if _, ok := AVDGRPCPort(bad); ok {
			t.Fatalf("expected invalid AVDGRPCPort(%q)", bad)
		}
	}
	ini := "port.serial=5564\ngrpc.port=8559\ngrpc.token=secret-token\n"
	ep, ok := parseDiscoveryINI(ini, "5564")
	if !ok || ep.Port != 8559 || ep.Token != "secret-token" {
		t.Fatalf("parseDiscoveryINI = %+v, %v", ep, ok)
	}
	if _, ok := parseDiscoveryINI(ini, "5554"); ok {
		t.Fatal("matched wrong serial port")
	}
}

func TestViewToPanelRotations(t *testing.T) {
	// Portrait 720x1280
	if x, y := ViewToPanel(10, 20, 720, 1280, 0); x != 10 || y != 20 {
		t.Fatalf("rot0 = (%d, %d)", x, y)
	}
	// Landscape 1280x720 (ROTATION_90): panel is 720x1280
	if x, y := ViewToPanel(0, 0, 1280, 720, 1); x != 0 || y != 1279 {
		t.Fatalf("rot1 top-left = (%d, %d), want (0, 1279)", x, y)
	}
	if x, y := ViewToPanel(1279, 719, 1280, 720, 1); x != 719 || y != 0 {
		t.Fatalf("rot1 bottom-right = (%d, %d), want (719, 0)", x, y)
	}
	// Reverse portrait 180°
	if x, y := ViewToPanel(10, 20, 720, 1280, 2); x != 709 || y != 1259 {
		t.Fatalf("rot2 = (%d, %d)", x, y)
	}
	// Reverse landscape 270°
	if x, y := ViewToPanel(0, 0, 1280, 720, 3); x != 719 || y != 0 {
		t.Fatalf("rot3 top-left = (%d, %d), want (719, 0)", x, y)
	}
}

func writeGRPCMsg(w io.Writer, payload []byte) {
	var hdr [5]byte
	binary.BigEndian.PutUint32(hdr[1:5], uint32(len(payload)))
	_, _ = w.Write(hdr[:])
	_, _ = w.Write(payload)
}

func encodeTestImageReply(format, w, h, rot int, seq uint32, pixels []byte) []byte {
	var rotMsg []byte
	rotMsg = appendProtoVarint(rotMsg, 1, uint64(rot))
	var fmtMsg []byte
	fmtMsg = appendProtoVarint(fmtMsg, 1, uint64(format))
	fmtMsg = appendProtoBytes(fmtMsg, 2, rotMsg)
	fmtMsg = appendProtoVarint(fmtMsg, 3, uint64(w))
	fmtMsg = appendProtoVarint(fmtMsg, 4, uint64(h))
	var imgMsg []byte
	imgMsg = appendProtoBytes(imgMsg, 1, fmtMsg)
	imgMsg = appendProtoBytes(imgMsg, 4, pixels)
	imgMsg = appendProtoVarint(imgMsg, 5, uint64(seq))
	return imgMsg
}

func TestGRPCClientLoopbackH2C(t *testing.T) {
	var mu sync.Mutex
	var gotTouches [][]byte
	var gotKeys [][]byte

	mux := http.NewServeMux()
	mux.HandleFunc(grpcServicePrefix+"getStatus", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Set("Trailer", "Grpc-Status, Grpc-Message")
		if r.Header.Get("Authorization") != "Bearer tok-123" {
			w.Header().Set("Grpc-Status", "16")
			w.Header().Set("Grpc-Message", "unauthenticated")
			return
		}
		var status []byte
		status = appendProtoBytes(status, 1, []byte("37.3.10"))
		status = appendProtoVarint(status, 3, 1)
		writeGRPCMsg(w, status)
		w.Header().Set("Grpc-Status", "0")
	})
	mux.HandleFunc(grpcServicePrefix+"getScreenshot", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Set("Trailer", "Grpc-Status")
		pixels := []byte{
			255, 0, 0, 255, 0, 255, 0, 255,
			0, 0, 255, 255, 255, 255, 0, 255,
		}
		writeGRPCMsg(w, encodeTestImageReply(1, 2, 2, 1, 7, pixels))
		w.Header().Set("Grpc-Status", "0")
	})
	mux.HandleFunc(grpcServicePrefix+"streamScreenshot", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Set("Trailer", "Grpc-Status")
		flusher := w.(http.Flusher)
		// Empty inactive frame should be ignored by StreamScreenshot.
		writeGRPCMsg(w, encodeTestImageReply(1, 0, 0, 0, 0, nil))
		flusher.Flush()
		// Valid RGB888 frame (2x1).
		writeGRPCMsg(w, encodeTestImageReply(2, 2, 1, 1, 1, []byte{10, 20, 30, 40, 50, 60}))
		flusher.Flush()
		w.Header().Set("Grpc-Status", "0")
	})
	mux.HandleFunc(grpcServicePrefix+"sendTouch", func(w http.ResponseWriter, r *http.Request) {
		msg, err := readGRPCFrame(r.Body)
		if err != nil {
			t.Errorf("read touch: %v", err)
		}
		mu.Lock()
		gotTouches = append(gotTouches, msg)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Set("Trailer", "Grpc-Status")
		writeGRPCMsg(w, nil)
		w.Header().Set("Grpc-Status", "0")
	})
	mux.HandleFunc(grpcServicePrefix+"sendKey", func(w http.ResponseWriter, r *http.Request) {
		msg, err := readGRPCFrame(r.Body)
		if err != nil {
			t.Errorf("read key: %v", err)
		}
		mu.Lock()
		gotKeys = append(gotKeys, msg)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Set("Trailer", "Grpc-Status")
		writeGRPCMsg(w, nil)
		w.Header().Set("Grpc-Status", "0")
	})

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h2c.NewHandler(mux, &http2.Server{})}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	port := ln.Addr().(*net.TCPAddr).Port
	bad := NewGRPCClient(port, "wrong")
	defer bad.Close()
	if _, _, err := bad.GetStatus(t.Context()); err == nil || !strings.Contains(err.Error(), "16") {
		t.Fatalf("expected unauthenticated error, got %v", err)
	}

	c := NewGRPCClient(port, "tok-123")
	defer c.Close()
	ver, booted, err := c.GetStatus(t.Context())
	if err != nil || ver != "37.3.10" || !booted {
		t.Fatalf("GetStatus = (%q, %v, %v)", ver, booted, err)
	}
	frame, err := c.GetScreenshot(t.Context(), 0, 0)
	if err != nil || frame.Width != 2 || frame.Height != 2 || frame.Rotation != 1 || frame.Seq != 7 {
		t.Fatalf("GetScreenshot = %+v, %v", frame, err)
	}
	if got := frame.Image.NRGBAAt(0, 0); got != (color.NRGBA{255, 0, 0, 255}) {
		t.Fatalf("pixel (0,0) = %v", got)
	}

	var streamed []GRPCFrame
	if err := c.StreamScreenshot(t.Context(), 0, 0, func(f GRPCFrame) { streamed = append(streamed, f) }); err != nil && err != io.EOF {
		t.Fatalf("StreamScreenshot = %v", err)
	}
	if len(streamed) != 1 || streamed[0].Width != 2 || streamed[0].Height != 1 || streamed[0].Image.NRGBAAt(1, 0) != (color.NRGBA{40, 50, 60, 255}) {
		t.Fatalf("streamed = %+v", streamed)
	}

	if err := c.SendTouch(t.Context(), 0, 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := c.SendKey(t.Context(), "GoBack"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(gotTouches) != 1 || len(gotTouches[0]) == 0 {
		t.Fatalf("expected non-empty TouchEvent for (0,0,0,0) lift, got %x", gotTouches)
	}
	if len(gotKeys) != 1 || !bytes.Contains(gotKeys[0], []byte("GoBack")) {
		t.Fatalf("unexpected key payload: %x", gotKeys)
	}
}

func makeTestPNGBytes(t *testing.T, w, h int, c color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetNRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestProfileIconStorageAndAPKFallback(t *testing.T) {
	home := t.TempDir()
	const profileID = "profile-1234"
	if HasProfileIcon(home, profileID) {
		t.Fatal("unexpected icon before save")
	}

	// PNG file import
	pngFile := filepath.Join(home, "source.png")
	if err := os.WriteFile(pngFile, makeTestPNGBytes(t, 64, 64, color.NRGBA{10, 120, 200, 255}), 0600); err != nil {
		t.Fatal(err)
	}
	if err := SaveProfileIconFromFile(home, profileID, pngFile); err != nil {
		t.Fatal(err)
	}
	if !HasProfileIcon(home, profileID) {
		t.Fatal("expected icon after PNG save")
	}
	raw, err := ReadProfileIcon(home, profileID)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := png.Decode(bytes.NewReader(raw))
	if err != nil || decoded.Bounds().Dx() != 64 {
		t.Fatalf("decoded saved icon = %v, %v", decoded, err)
	}

	// ICNS file import
	icnsPNG := makeTestPNGBytes(t, 128, 128, color.NRGBA{200, 50, 30, 255})
	var icns bytes.Buffer
	icns.WriteString("icns")
	_ = binary.Write(&icns, binary.BigEndian, uint32(8+8+len(icnsPNG)))
	icns.WriteString("ic07")
	_ = binary.Write(&icns, binary.BigEndian, uint32(8+len(icnsPNG)))
	icns.Write(icnsPNG)
	icnsFile := filepath.Join(home, "game.icns")
	if err := os.WriteFile(icnsFile, icns.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if err := SaveProfileIconFromFile(home, profileID, icnsFile); err != nil {
		t.Fatal(err)
	}
	raw, err = ReadProfileIcon(home, profileID)
	if err != nil {
		t.Fatal(err)
	}
	if img, err := png.Decode(bytes.NewReader(raw)); err != nil || img.Bounds().Dx() != 128 {
		t.Fatalf("decoded icns icon = %v, %v", img, err)
	}

	// Clear
	if err := ClearProfileIcon(home, profileID); err != nil || HasProfileIcon(home, profileID) {
		t.Fatalf("ClearProfileIcon = %v, has=%v", err, HasProfileIcon(home, profileID))
	}

	// APK extraction fallback (res/mipmap-xxxhdpi/ic_launcher.png)
	apkFile := filepath.Join(home, "arknights.apk")
	f, err := os.Create(apkFile)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for name, content := range map[string][]byte{
		"AndroidManifest.xml":                     []byte("placeholder"),
		"res/mipmap-hdpi/ic_launcher.png":         makeTestPNGBytes(t, 48, 48, color.NRGBA{1, 1, 1, 255}),
		"res/mipmap-xxxhdpi/ic_launcher.png":      makeTestPNGBytes(t, 192, 192, color.NRGBA{9, 99, 199, 255}),
		"res/mipmap-xxxhdpi/ic_launcher_back.png": makeTestPNGBytes(t, 192, 192, color.NRGBA{0, 0, 0, 255}),
	} {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if z.Close() != nil || f.Close() != nil {
		t.Fatal("close apk fixture")
	}
	if err := CacheProfileIconFromAPK(home, profileID, apkFile); err != nil {
		t.Fatal(err)
	}
	raw, err = ReadProfileIcon(home, profileID)
	if err != nil {
		t.Fatal(err)
	}
	if img, err := png.Decode(bytes.NewReader(raw)); err != nil || img.Bounds().Dx() != 192 {
		t.Fatalf("extracted APK icon = %v, %v", img, err)
	}
	if err := ExtractInstalledAVDIcon(context.Background(), home, avdProfile(), nil); err == nil {
		// Without testMode it fails on ADB check; ensure testMode blocks cleanly too.
		t.Fatal("expected error without real AVD")
	}
	t.Setenv("MAA_MAC_TEST", "1")
	if err := ExtractInstalledAVDIcon(context.Background(), home, avdProfile(), nil); err == nil || !strings.Contains(err.Error(), "禁止") {
		t.Fatalf("expected test isolation error, got %v", err)
	}
}

// The fake accepts a fixed command and records stdin separately, so a test
// fails if any typed text is interpolated into an adb command.
func keyboardTarget(t *testing.T) AVDTarget {
	t.Helper()
	home := t.TempDir()
	t.Setenv("MAA_MAC_TEST", "1")
	t.Setenv("MAA_MAC_HOME", home)
	adb := filepath.Join(home, "fake-adb")
	script := `#!/bin/sh
[ "$1" = -s ] && [ "$2" = emulator-5554 ] || exit 1
if [ "$3 $4 $5" = "emu avd name" ]; then
 printf 'Sample\nOK\n'
 exit 0
fi
printf '%s\n' "$@" >> "$MAA_MAC_HOME/args"
cat >> "$MAA_MAC_HOME/input"
`
	if err := os.WriteFile(adb, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return AVDTarget{Name: "Sample", Address: "emulator-5554", ADB: adb}
}

func TestViewerADBKeyboard(t *testing.T) {
	target := keyboardTarget(t)
	home := filepath.Dir(target.ADB)
	bad := target
	bad.Name = "Different"
	if err := SendViewerText(t.Context(), nil, bad, "1"); err == nil {
		t.Fatal("wrong AVD")
	}
	for _, s := range []string{"中文", "a\nb", strings.Repeat("a", 257), "a\x00b"} {
		if err := SendViewerText(t.Context(), nil, target, s); err == nil {
			t.Fatal("unsafe fallback")
		}
	}
	if _, err := os.Stat(filepath.Join(home, "args")); !os.IsNotExist(err) {
		t.Fatal("unexpected adb command")
	}
	text := "1234 %s $HOME ' \" ; & \\"
	if err := SendViewerText(t.Context(), nil, target, text); err != nil {
		t.Fatal(err)
	}
	args, err := os.ReadFile(filepath.Join(home, "args"))
	if err != nil || bytes.Contains(args, []byte("1234")) || !bytes.Contains(args, []byte("shell\n-T\n")) {
		t.Fatal("unexpected adb args", err)
	}
	got, err := os.ReadFile(filepath.Join(home, "input"))
	if err != nil || string(got) != strings.ReplaceAll(text, "%s", "%\ns")+"\n" {
		t.Fatal("incorrect stdin", err)
	}
}

func TestViewerClipboardAndKeyboardRPC(t *testing.T) {
	target := keyboardTarget(t)
	var mu sync.Mutex
	var events []string
	var clip []byte
	stale := true
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		payload, err := readGRPCFrame(r.Body)
		if err != nil {
			t.Error(err)
		}
		mu.Lock()
		defer mu.Unlock()
		method := strings.TrimPrefix(r.URL.Path, grpcServicePrefix)
		events = append(events, method)
		var reply []byte
		switch method {
		case "sendKey":
			if !bytes.Equal(payload, appendProtoBytes(nil, 5, []byte("019a!%s"))) {
				t.Error("expected only KeyboardEvent.text")
			}
		case "setClipboard":
			if !bytes.Equal(payload, appendProtoBytes(nil, 1, []byte("中文\n"))) {
				t.Error("expected ClipData.text")
			}
			clip = payload
		case "getClipboard":
			reply = clip
			if stale {
				reply = appendProtoBytes(nil, 1, []byte("old"))
				stale = false
			}
		default:
			t.Error("unexpected RPC")
		}
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Set("Trailer", "Grpc-Status")
		writeGRPCMsg(w, reply)
		w.Header().Set("Grpc-Status", "0")
	})
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h2c.NewHandler(handler, &http2.Server{})}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()
	c := NewGRPCClient(ln.Addr().(*net.TCPAddr).Port, "test")
	defer c.Close()
	for _, s := range []string{"019a!%s", "中文\n"} {
		if err := SendViewerText(t.Context(), c, target, s); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(events, ",") != "sendKey,setClipboard,getClipboard,getClipboard" {
		t.Fatal(events)
	}
	args, err := os.ReadFile(filepath.Join(filepath.Dir(target.ADB), "args"))
	if err != nil || string(args) != "-s\nemulator-5554\nshell\ninput\nkeyevent\nKEYCODE_PASTE\n" {
		t.Fatal("expected one paste", err)
	}
}
