package device

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/http2"

	"github.com/keleus/maa-mygo/internal/model"
)

const (
	grpcServicePrefix = "/android.emulation.control.EmulatorController/"
	maxGRPCFrameBytes = 32 << 20
)

// GRPCFrame is a single decoded RGBA screen frame from Android Emulator gRPC.
type GRPCFrame struct {
	Image    *image.NRGBA
	Width    int
	Height   int
	Rotation int // 0=PORTRAIT, 1=LANDSCAPE, 2=REVERSE_PORTRAIT, 3=REVERSE_LANDSCAPE
	Seq      uint32
}

// GRPCEndpoint describes a verified loopback EmulatorController gRPC target.
type GRPCEndpoint struct {
	Port  int
	Token string
}

// GRPCClient is a minimal, pure-Go HTTP/2 client for Android Emulator's
// loopback EmulatorController gRPC service (zero cgo / external dependencies).
type GRPCClient struct {
	baseURL string
	token   string
	client  *http.Client
}

// NewGRPCClient creates a loopback-only HTTP/2 gRPC client for 127.0.0.1:port.
func NewGRPCClient(port int, token string) *GRPCClient {
	tr := &http2.Transport{
		AllowHTTP: true,
		DialTLSContext: func(ctx context.Context, network, addr string, _ *tls.Config) (net.Conn, error) {
			host, _, err := net.SplitHostPort(addr)
			if err != nil || host != "127.0.0.1" {
				return nil, errors.New("仅允许连接本机回环 gRPC 服务")
			}
			var d net.Dialer
			return d.DialContext(ctx, "tcp4", addr)
		},
	}
	return &GRPCClient{
		baseURL: fmt.Sprintf("http://127.0.0.1:%d%s", port, grpcServicePrefix),
		token:   strings.TrimSpace(token),
		client:  &http.Client{Transport: tr},
	}
}

func (c *GRPCClient) Close() {
	if tr, ok := c.client.Transport.(*http2.Transport); ok {
		tr.CloseIdleConnections()
	}
}

func (c *GRPCClient) newRequest(ctx context.Context, method string, payload []byte) (*http.Request, error) {
	framed := make([]byte, 5+len(payload))
	framed[0] = 0 // uncompressed
	binary.BigEndian.PutUint32(framed[1:5], uint32(len(payload)))
	copy(framed[5:], payload)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+method, bytes.NewReader(framed))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/grpc")
	req.Header.Set("TE", "trailers")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	return req, nil
}

func grpcStatusError(resp *http.Response) error {
	code := resp.Trailer.Get("Grpc-Status")
	if code == "" {
		code = resp.Header.Get("Grpc-Status")
	}
	if code == "" || code == "0" {
		return nil
	}
	msg := resp.Trailer.Get("Grpc-Message")
	if msg == "" {
		msg = resp.Header.Get("Grpc-Message")
	}
	if msg != "" {
		return fmt.Errorf("Emulator gRPC 错误 (%s): %s", code, msg)
	}
	return fmt.Errorf("Emulator gRPC 错误 (%s)", code)
}

func readGRPCFrame(r io.Reader) ([]byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	if hdr[0] != 0 {
		return nil, errors.New("不支持压缩的 gRPC 帧")
	}
	n := binary.BigEndian.Uint32(hdr[1:5])
	if n > maxGRPCFrameBytes {
		return nil, errors.New("gRPC 帧超出大小限制")
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func (c *GRPCClient) unary(ctx context.Context, method string, payload []byte) ([]byte, error) {
	req, err := c.newRequest(ctx, method, payload)
	if err != nil {
		return nil, err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Emulator gRPC HTTP %d", resp.StatusCode)
	}
	msg, err := readGRPCFrame(resp.Body)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	if gErr := grpcStatusError(resp); gErr != nil {
		return nil, gErr
	}
	return msg, nil
}

// GetStatus queries EmulatorController.getStatus to verify the gRPC endpoint.
func (c *GRPCClient) GetStatus(ctx context.Context) (version string, booted bool, err error) {
	raw, err := c.unary(ctx, "getStatus", nil)
	if err != nil {
		return "", false, err
	}
	return decodeEmulatorStatus(raw)
}

// GetScreenshot fetches a single RGBA8888 screenshot for display 0.
func (c *GRPCClient) GetScreenshot(ctx context.Context, maxW, maxH int) (GRPCFrame, error) {
	raw, err := c.unary(ctx, "getScreenshot", encodeImageFormat(1, maxW, maxH, 0))
	if err != nil {
		return GRPCFrame{}, err
	}
	return decodeImageMessage(raw)
}

// StreamScreenshot subscribes to EmulatorController.streamScreenshot for display 0
// and invokes onFrame for each non-empty frame until ctx is cancelled or the stream ends.
func (c *GRPCClient) StreamScreenshot(ctx context.Context, maxW, maxH int, onFrame func(GRPCFrame)) error {
	req, err := c.newRequest(ctx, "streamScreenshot", encodeImageFormat(1, maxW, maxH, 0))
	if err != nil {
		return err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Emulator gRPC HTTP %d", resp.StatusCode)
	}
	br := bufio.NewReaderSize(resp.Body, 256<<10)
	for {
		msg, err := readGRPCFrame(br)
		if err != nil {
			if errors.Is(err, io.EOF) {
				if gErr := grpcStatusError(resp); gErr != nil {
					return gErr
				}
				return io.EOF
			}
			return err
		}
		frame, err := decodeImageMessage(msg)
		if err != nil || frame.Image == nil {
			continue
		}
		onFrame(frame)
	}
}

// SendTouch delivers a single-finger touch event in natural (unrotated) panel coordinates.
func (c *GRPCClient) SendTouch(ctx context.Context, x, y, id, pressure int32) error {
	_, err := c.unary(ctx, "sendTouch", encodeTouchEvent(x, y, id, pressure, 0))
	return err
}

// SendKey sends a W3C key press event (e.g. "GoBack", "GoHome", "AppSwitch").
func (c *GRPCClient) SendKey(ctx context.Context, key string) error {
	_, err := c.unary(ctx, "sendKey", encodeKeyboardEvent(key))
	return err
}

// ViewToPanel maps a pixel coordinate (x, y) on the upright rendered frame
// (imgW x imgH) to the display panel's natural unrotated pixel coordinates
// expected by EmulatorController.sendTouch. Rotation counts clockwise quarter
// turns applied to the original pixels, not Android Surface rotation values.
func ViewToPanel(x, y, imgW, imgH, rotation int) (int32, int32) {
	if imgW <= 0 || imgH <= 0 {
		return 0, 0
	}
	x = min(max(x, 0), imgW-1)
	y = min(max(y, 0), imgH-1)
	switch rotation {
	case 1: // 90° clockwise
		return int32(y), int32(imgW - 1 - x)
	case 2: // REVERSE_PORTRAIT (180°)
		return int32(imgW - 1 - x), int32(imgH - 1 - y)
	case 3: // 270° clockwise
		return int32(imgH - 1 - y), int32(x)
	default: // PORTRAIT (0°)
		return int32(x), int32(y)
	}
}

// DiscoverAVDGRPC locates and verifies the loopback gRPC endpoint for a running
// AVD after verifying the AVD identity on the configured serial port.
func DiscoverAVDGRPC(ctx context.Context, adb, serial, avdName string) (GRPCEndpoint, error) {
	return defaultEnv().discoverAVDGRPC(ctx, adb, serial, avdName)
}

func (e *env) discoverAVDGRPC(ctx context.Context, adb, serial, avdName string) (GRPCEndpoint, error) {
	if avdName != "" {
		if err := e.checkADBFile(adb); err != nil {
			return GRPCEndpoint{}, err
		}
		if err := e.checkAVD(ctx, deviceConfig{adb: adb, address: serial, avdName: avdName}); err != nil {
			return GRPCEndpoint{}, err
		}
	}
	consolePort, ok := model.AVDPort(serial)
	if !ok {
		return GRPCEndpoint{}, errors.New("仅支持 Android Emulator 序列号")
	}
	home := e.userHome()
	candidates := discoveryEndpoints(home, consolePort)
	if port, ok := AVDGRPCPort(serial); ok {
		token := readConsoleToken(home)
		candidates = append(candidates, GRPCEndpoint{Port: port, Token: token})
	}
	seen := map[int]bool{}
	var lastErr error
	for _, ep := range candidates {
		if ep.Port <= 0 || ep.Port > 65535 || seen[ep.Port] {
			continue
		}
		seen[ep.Port] = true
		probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		c := NewGRPCClient(ep.Port, ep.Token)
		_, _, err := c.GetStatus(probeCtx)
		c.Close()
		cancel()
		if err == nil {
			return ep, nil
		}
		lastErr = err
	}
	if lastErr != nil {
		return GRPCEndpoint{}, fmt.Errorf("未检测到 AVD gRPC 服务: %w", lastErr)
	}
	return GRPCEndpoint{}, errors.New("未检测到 AVD gRPC 服务")
}

func readConsoleToken(home string) string {
	if home == "" {
		return ""
	}
	data, err := readBoundedFile(filepath.Join(home, ".emulator_console_auth_token"), 4096)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func discoveryEndpoints(home, consolePort string) []GRPCEndpoint {
	var dirs []string
	if home != "" {
		dirs = append(dirs, filepath.Join(home, "Library", "Caches", "TemporaryItems", "avd", "running"))
	}
	if tmp := os.TempDir(); tmp != "" {
		dirs = append(dirs, filepath.Join(tmp, "avd", "running"))
	}
	var out []GRPCEndpoint
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasPrefix(name, "pid_") || !strings.HasSuffix(name, ".ini") {
				continue
			}
			data, err := readBoundedFile(filepath.Join(dir, name), 16<<10)
			if err != nil {
				continue
			}
			if ep, ok := parseDiscoveryINI(string(data), consolePort); ok {
				out = append(out, ep)
			}
		}
	}
	return out
}

func parseDiscoveryINI(text, wantSerialPort string) (GRPCEndpoint, bool) {
	var serialPort, token string
	var port int
	for line := range strings.SplitSeq(text, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(k) {
		case "port.serial":
			serialPort = strings.TrimSpace(v)
		case "grpc.port":
			port, _ = strconv.Atoi(strings.TrimSpace(v))
		case "grpc.token":
			token = strings.TrimSpace(v)
		}
	}
	if serialPort != wantSerialPort || port <= 0 || port > 65535 {
		return GRPCEndpoint{}, false
	}
	return GRPCEndpoint{Port: port, Token: token}, true
}

// CaptureFallbackFrame captures a single frame via ADB when an already-running
// AVD does not expose gRPC (e.g. launched before gRPC support was enabled).
func CaptureFallbackFrame(ctx context.Context, adb, serial, avdName string) (GRPCFrame, error) {
	e := defaultEnv()
	if err := e.checkADBFile(adb); err != nil {
		return GRPCFrame{}, err
	}
	if avdName != "" {
		if err := e.checkAVD(ctx, deviceConfig{adb: adb, address: serial, avdName: avdName}); err != nil {
			return GRPCFrame{}, err
		}
	}
	r, err := e.run(ctx, 4*time.Second, adb, "-s", serial, "exec-out", "screencap", "-p")
	if err != nil || !r.Success || len(r.Text) == 0 || len(r.Text) >= maxCommandOutput {
		if err != nil {
			return GRPCFrame{}, err
		}
		return GRPCFrame{}, errors.New("获取兼容预览截图失败")
	}
	img, err := png.Decode(strings.NewReader(r.Text))
	if err != nil {
		return GRPCFrame{}, err
	}
	b := img.Bounds()
	nrgba := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(nrgba, nrgba.Bounds(), img, b.Min, draw.Src)
	return GRPCFrame{Image: nrgba, Width: b.Dx(), Height: b.Dy()}, nil
}

// SendFallbackTap sends a tap via ADB input when gRPC is unavailable.
func SendFallbackTap(ctx context.Context, adb, serial, avdName string, x, y int) error {
	e := defaultEnv()
	if err := e.checkADBFile(adb); err != nil {
		return err
	}
	if avdName != "" {
		if err := e.checkAVD(ctx, deviceConfig{adb: adb, address: serial, avdName: avdName}); err != nil {
			return err
		}
	}
	_, err := e.run(ctx, 3*time.Second, adb, "-s", serial, "shell", "input", "tap", strconv.Itoa(x), strconv.Itoa(y))
	return err
}

// SendFallbackSwipe sends a swipe via ADB input when gRPC is unavailable.
func SendFallbackSwipe(ctx context.Context, adb, serial, avdName string, x1, y1, x2, y2, ms int) error {
	e := defaultEnv()
	if err := e.checkADBFile(adb); err != nil {
		return err
	}
	if avdName != "" {
		if err := e.checkAVD(ctx, deviceConfig{adb: adb, address: serial, avdName: avdName}); err != nil {
			return err
		}
	}
	_, err := e.run(ctx, 3*time.Second, adb, "-s", serial, "shell", "input", "swipe",
		strconv.Itoa(x1), strconv.Itoa(y1), strconv.Itoa(x2), strconv.Itoa(y2), strconv.Itoa(max(ms, 50)))
	return err
}

// SendFallbackKey sends an Android keyevent via ADB when gRPC is unavailable.
func SendFallbackKey(ctx context.Context, adb, serial, avdName, key string) error {
	code := map[string]string{
		"GoBack":        "KEYCODE_BACK",
		"Paste":         "KEYCODE_PASTE",
		"Enter":         "KEYCODE_ENTER",
		"Backspace":     "KEYCODE_DEL",
		"Delete":        "KEYCODE_FORWARD_DEL",
		"Tab":           "KEYCODE_TAB",
		"ArrowLeft":     "KEYCODE_DPAD_LEFT",
		"ArrowRight":    "KEYCODE_DPAD_RIGHT",
		"ArrowUp":       "KEYCODE_DPAD_UP",
		"ArrowDown":     "KEYCODE_DPAD_DOWN",
		"Home":          "KEYCODE_MOVE_HOME",
		"End":           "KEYCODE_MOVE_END",
		"GoHome":        "KEYCODE_HOME",
		"AppSwitch":     "KEYCODE_APP_SWITCH",
		"AllApps":       "KEYCODE_ALL_APPS",
		"VolumeUp":      "KEYCODE_VOLUME_UP",
		"VolumeDown":    "KEYCODE_VOLUME_DOWN",
		"VolumeMute":    "KEYCODE_VOLUME_MUTE",
		"Notifications": "KEYCODE_NOTIFICATION",
		"Settings":      "KEYCODE_SETTINGS",
	}[key]
	if code == "" {
		return nil
	}
	e := defaultEnv()
	if err := e.checkADBFile(adb); err != nil {
		return err
	}
	if avdName != "" {
		if err := e.checkAVD(ctx, deviceConfig{adb: adb, address: serial, avdName: avdName}); err != nil {
			return err
		}
	}
	r, err := e.run(ctx, 3*time.Second, adb, "-s", serial, "shell", "input", "keyevent", code)
	if err == nil && !r.Success {
		return errors.New("Android 未能处理按键")
	}
	return err
}

// --- Minimal protobuf wire codecs matching emulator_controller.proto ---

func appendProtoVarint(dst []byte, field uint32, v uint64) []byte {
	if v == 0 {
		return dst
	}
	dst = binary.AppendUvarint(dst, uint64(field<<3))
	return binary.AppendUvarint(dst, v)
}

func appendProtoBytes(dst []byte, field uint32, b []byte) []byte {
	if len(b) == 0 {
		return dst
	}
	dst = binary.AppendUvarint(dst, uint64(field<<3|2))
	dst = binary.AppendUvarint(dst, uint64(len(b)))
	return append(dst, b...)
}

func encodeImageFormat(format, width, height, display int) []byte {
	var b []byte
	b = appendProtoVarint(b, 1, uint64(format))
	if width > 0 {
		b = appendProtoVarint(b, 3, uint64(width))
	}
	if height > 0 {
		b = appendProtoVarint(b, 4, uint64(height))
	}
	if display > 0 {
		b = appendProtoVarint(b, 5, uint64(display))
	}
	return b
}

func encodeTouchEvent(x, y, id, pressure, display int32) []byte {
	var touch []byte
	touch = appendProtoVarint(touch, 1, uint64(uint32(x)))
	touch = appendProtoVarint(touch, 2, uint64(uint32(y)))
	touch = appendProtoVarint(touch, 3, uint64(uint32(id)))
	touch = appendProtoVarint(touch, 4, uint64(uint32(pressure)))
	var ev []byte
	// Always emit the Touch message even when x=y=id=pressure=0 (finger lift at 0,0).
	ev = binary.AppendUvarint(ev, uint64(1<<3|2))
	ev = binary.AppendUvarint(ev, uint64(len(touch)))
	ev = append(ev, touch...)
	if display > 0 {
		ev = appendProtoVarint(ev, 2, uint64(uint32(display)))
	}
	return ev
}

func encodeKeyboardEvent(key string) []byte {
	var b []byte
	b = appendProtoVarint(b, 2, 2) // KeyEventType.keypress = 2
	b = appendProtoBytes(b, 4, []byte(key))
	return b
}

func readProtoField(b []byte) (field uint32, wire uint8, val uint64, data []byte, rest []byte, ok bool) {
	tag, n := binary.Uvarint(b)
	if n <= 0 {
		return 0, 0, 0, nil, nil, false
	}
	b = b[n:]
	field = uint32(tag >> 3)
	wire = uint8(tag & 7)
	switch wire {
	case 0: // varint
		v, m := binary.Uvarint(b)
		if m <= 0 {
			return 0, 0, 0, nil, nil, false
		}
		return field, wire, v, nil, b[m:], true
	case 1: // 64-bit
		if len(b) < 8 {
			return 0, 0, 0, nil, nil, false
		}
		return field, wire, binary.LittleEndian.Uint64(b[:8]), b[:8], b[8:], true
	case 2: // length-delimited
		ln, m := binary.Uvarint(b)
		if m <= 0 || ln > uint64(len(b)-m) {
			return 0, 0, 0, nil, nil, false
		}
		end := m + int(ln)
		return field, wire, ln, b[m:end], b[end:], true
	case 5: // 32-bit
		if len(b) < 4 {
			return 0, 0, 0, nil, nil, false
		}
		return field, wire, uint64(binary.LittleEndian.Uint32(b[:4])), b[:4], b[4:], true
	default:
		return 0, 0, 0, nil, nil, false
	}
}

func decodeEmulatorStatus(b []byte) (version string, booted bool, err error) {
	for len(b) > 0 {
		field, wire, val, data, rest, ok := readProtoField(b)
		if !ok {
			return "", false, errors.New("EmulatorStatus 解析失败")
		}
		b = rest
		switch {
		case field == 1 && wire == 2:
			version = string(data)
		case field == 3 && wire == 0:
			booted = val != 0
		}
	}
	return version, booted, nil
}

func decodeRotation(b []byte) int {
	for len(b) > 0 {
		field, wire, val, _, rest, ok := readProtoField(b)
		if !ok {
			return 0
		}
		b = rest
		if field == 1 && wire == 0 {
			return int(val)
		}
	}
	return 0
}

func decodeImageFormat(b []byte) (format, width, height, rotation int) {
	for len(b) > 0 {
		field, wire, val, data, rest, ok := readProtoField(b)
		if !ok {
			return
		}
		b = rest
		switch {
		case field == 1 && wire == 0:
			format = int(val)
		case field == 2 && wire == 2:
			rotation = decodeRotation(data)
		case field == 3 && wire == 0:
			width = int(val)
		case field == 4 && wire == 0:
			height = int(val)
		}
	}
	return
}

func decodeImageMessage(b []byte) (GRPCFrame, error) {
	var format, w, h, depW, depH, rotation int
	var seq uint32
	var pix []byte
	for len(b) > 0 {
		field, wire, val, data, rest, ok := readProtoField(b)
		if !ok {
			return GRPCFrame{}, errors.New("Image 帧解析失败")
		}
		b = rest
		switch {
		case field == 1 && wire == 2:
			format, w, h, rotation = decodeImageFormat(data)
		case field == 2 && wire == 0:
			depW = int(val)
		case field == 3 && wire == 0:
			depH = int(val)
		case field == 4 && wire == 2:
			pix = data
		case field == 5 && wire == 0:
			seq = uint32(val)
		}
	}
	if w == 0 {
		w = depW
	}
	if h == 0 {
		h = depH
	}
	if w <= 0 || h <= 0 || w > 8192 || h > 8192 || len(pix) == 0 {
		return GRPCFrame{Seq: seq}, nil
	}
	switch format {
	case 0: // PNG
		img, err := png.Decode(bytes.NewReader(pix))
		if err != nil {
			return GRPCFrame{}, err
		}
		bounds := img.Bounds()
		nrgba := image.NewNRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
		draw.Draw(nrgba, nrgba.Bounds(), img, bounds.Min, draw.Src)
		return GRPCFrame{Image: nrgba, Width: bounds.Dx(), Height: bounds.Dy(), Rotation: rotation, Seq: seq}, nil
	case 1: // RGBA8888
		need := w * h * 4
		if len(pix) < need {
			return GRPCFrame{}, errors.New("RGBA8888 帧长度不足")
		}
		buf := make([]byte, need)
		copy(buf, pix[:need])
		return GRPCFrame{
			Image:    &image.NRGBA{Pix: buf, Stride: w * 4, Rect: image.Rect(0, 0, w, h)},
			Width:    w,
			Height:   h,
			Rotation: rotation,
			Seq:      seq,
		}, nil
	case 2: // RGB888
		need := w * h * 3
		if len(pix) < need {
			return GRPCFrame{}, errors.New("RGB888 帧长度不足")
		}
		buf := make([]byte, w*h*4)
		for i, j := 0, 0; i < need; i, j = i+3, j+4 {
			buf[j] = pix[i]
			buf[j+1] = pix[i+1]
			buf[j+2] = pix[i+2]
			buf[j+3] = 0xff
		}
		return GRPCFrame{
			Image:    &image.NRGBA{Pix: buf, Stride: w * 4, Rect: image.Rect(0, 0, w, h)},
			Width:    w,
			Height:   h,
			Rotation: rotation,
			Seq:      seq,
		}, nil
	default:
		return GRPCFrame{}, fmt.Errorf("不支持的帧格式 %d", format)
	}
}
