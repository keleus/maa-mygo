package maacore

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/png"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"
)

const (
	avdConfig    = "MaaMyGOAVD"
	avdPNGConfig = "MaaMyGOAVDPNG"
)

// An empty raw command still leaves MaaCore waiting for a connection for
// five seconds. Decline that probe immediately on the PNG-only profile.
const declineRaw = "/usr/bin/nc -z -w 1 127.0.0.1 [NcPort]"

func preferAVD(d device) bool {
	port, ok := strings.CutPrefix(d.address, "emulator-")
	n, err := strconv.Atoi(port)
	return ok && err == nil && strconv.Itoa(n) == port && n >= 5554 && n <= 5682 && n%2 == 0 &&
		!d.play() && d.touch != "MaaFwAdb" && !d.gzip
}

// MaaCore blocks on its RawByNc socket, whereas it polls command stdout
// continuously. The command only passes the core's loopback port to this
// worker via a private FIFO. Each request gets a fresh emulator frame.
type avdCapture struct {
	dir      string
	pipe     *os.File
	cancel   context.CancelFunc
	done     chan struct{}
	fallback atomic.Bool

	// Owned by the single serial capture goroutine.
	display avdScreen
	checked time.Time
	raw     []byte
	retryAt time.Time
	backoff time.Duration
}

func prepareAVD(home string, loaded []string, load func(string) uint8) *avdCapture {
	dir, err := os.MkdirTemp("", "maa-avd-")
	if err != nil {
		return nil
	}
	a := &avdCapture{dir: dir}
	path := a.fifo()
	if !filepath.IsAbs(path) || strings.ContainsAny(path, "'\r\n[]") {
		a.close()
		return nil
	}
	profiles := []map[string]string{
		{"configName": avdConfig, "baseConfig": "CompatMac", "ncAddress": "", "screencapRawWithGzip": "", "screencapEncode": "",
			"screencapRawByNC": "echo [NcPort] > '" + path + "'"},
		{"configName": avdPNGConfig, "baseConfig": "CompatMac", "ncAddress": "", "screencapRawWithGzip": "", "screencapRawByNC": declineRaw},
	}
	if !loadProfiles(home, loaded, load, profiles) {
		a.close()
		return nil
	}
	return a
}

func (a *avdCapture) fifo() string { return filepath.Join(a.dir, "port") }

func (a *avdCapture) start(d device) bool {
	if a.pipe != nil {
		return true
	}
	if unix.Mkfifo(a.fifo(), 0600) != nil {
		return false
	}
	// Hold the write end open between requests. On Darwin a nonblocking
	// FIFO may return EAGAIN before the first command writes its port.
	pipe, err := os.OpenFile(a.fifo(), os.O_RDWR, 0)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.pipe, a.cancel, a.done = pipe, cancel, make(chan struct{})
	go func() {
		defer close(a.done)
		scan := bufio.NewScanner(pipe)
		for scan.Scan() && ctx.Err() == nil {
			port, err := strconv.ParseUint(scan.Text(), 10, 16)
			if err != nil || port < 1024 {
				continue
			}
			dialer := net.Dialer{Timeout: time.Second}
			conn, err := dialer.DialContext(ctx, "tcp4", "127.0.0.1:"+scan.Text())
			if err != nil {
				continue
			}
			conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if frame := a.capture(ctx, d); frame != nil {
				_, _ = conn.Write(frame)
			}
			conn.Close()
		}
	}()
	return true
}

func (a *avdCapture) close() {
	if a.pipe != nil {
		a.cancel()
		// Wake a blocking read after AsstDestroy has stopped all writers.
		_, _ = a.pipe.WriteString("\n")
		<-a.done
		a.pipe.Close()
	}
	os.RemoveAll(a.dir)
}

func (a *avdCapture) capture(ctx context.Context, d device) []byte {
	if !time.Now().Before(a.retryAt) {
		if frame := a.native(ctx, d); frame != nil {
			a.backoff = 0
			a.fallback.Store(false)
			return frame
		}
		// A one-off console timeout must not slow down the rest of the run.
		// Only probe on demand, less frequently on incompatible emulators.
		a.backoff = min(time.Minute, max(2*time.Second, 2*a.backoff))
		a.retryAt = time.Now().Add(a.backoff)
		a.fallback.Store(true)
	}
	// Keep the same connection and convert the fallback PNG to RawByNc.
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, d.adb, "-s", d.address, "exec-out", "screencap", "-p").Output()
	if err != nil {
		return nil
	}
	img := decodeAVD(bytes.NewReader(data))
	if img == nil {
		return nil
	}
	return a.pack(img, avdScreen{w: img.Bounds().Dx(), h: img.Bounds().Dy()})
}

// scrcpy may add virtual displays. Only display 0 matches the console frame.
var avdDisplay = regexp.MustCompile(`mOverrideDisplayInfo=DisplayInfo\{[^\n]*, displayId 0, [^\n]*real ([0-9]+) x ([0-9]+), [^\n]*rotation ([0-3]),`)

type avdScreen struct{ w, h, rotation int }

func parseAVDScreen(display string) avdScreen {
	m := avdDisplay.FindStringSubmatch(display)
	if m == nil {
		return avdScreen{}
	}
	w, _ := strconv.Atoi(m[1])
	h, _ := strconv.Atoi(m[2])
	return avdScreen{w, h, int(m[3][0] - '0')}
}

func (s avdScreen) matches(img image.Image) bool {
	w, h := s.w, s.h
	if s.rotation%2 == 1 {
		w, h = h, w
	}
	return img.Bounds() == image.Rect(0, 0, w, h)
}

func (a *avdCapture) native(parent context.Context, d device) []byte {
	dir, err := os.MkdirTemp(a.dir, "shot-")
	if err != nil {
		return nil
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(parent, 1500*time.Millisecond)
	defer cancel()

	// Cache orientation only. Overlap the once-per-second refresh with
	// the console PNG transfer, and recheck a mismatched frame immediately.
	query := func() *exec.Cmd {
		return exec.CommandContext(ctx, d.adb, "-s", d.address, "shell", "dumpsys display | grep 'mOverrideDisplayInfo='")
	}
	refresh := time.Since(a.checked) >= time.Second
	var display bytes.Buffer
	var cmd *exec.Cmd
	if refresh {
		cmd = query()
		cmd.Stdout = &display
		if cmd.Start() != nil {
			return nil
		}
	}
	result, err := exec.CommandContext(ctx, d.adb, "-s", d.address, "emu", "screenrecord", "screenshot", dir).Output()
	if refresh {
		if cmd.Wait() != nil {
			return nil
		}
		a.display, a.checked = parseAVDScreen(display.String()), time.Now()
	}
	if err != nil || strings.TrimSpace(string(result)) != "OK" {
		return nil
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 || !files[0].Type().IsRegular() || !strings.HasSuffix(files[0].Name(), ".png") {
		return nil
	}
	f, err := os.Open(filepath.Join(dir, files[0].Name()))
	if err != nil {
		return nil
	}
	defer f.Close()
	img := decodeAVD(f)
	if img == nil {
		return nil
	}
	if !refresh && !a.display.matches(img) {
		info, err := query().Output()
		if err != nil {
			return nil
		}
		a.display, a.checked = parseAVDScreen(string(info)), time.Now()
	}
	return a.pack(img, a.display)
}

func decodeAVD(r io.ReadSeeker) image.Image {
	const limit = 64 << 20
	cfg, err := png.DecodeConfig(io.LimitReader(r, limit))
	if err != nil || cfg.Width > 8192 || cfg.Height > 8192 || cfg.Width*cfg.Height > 16<<20 {
		return nil
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return nil
	}
	img, err := png.Decode(io.LimitReader(r, limit))
	if err != nil {
		return nil
	}
	return img
}

// RawByNc consumes a 16-byte Android screencap header and tightly packed
// RGBA_8888 pixels. Rotate straight into the reusable socket write buffer.
func (a *avdCapture) pack(img image.Image, s avdScreen) []byte {
	if !s.matches(img) {
		return nil
	}
	var pix []byte
	switch im := img.(type) {
	case *image.NRGBA:
		pix = im.Pix
	case *image.RGBA:
		pix = im.Pix
	default:
		return nil
	}
	w, h := s.w, s.h
	n := 16 + w*h*4
	if cap(a.raw) < n {
		a.raw = make([]byte, n)
	}
	a.raw = a.raw[:n]
	for i, v := range [...]int{w, h, 1, 1} {
		binary.LittleEndian.PutUint32(a.raw[4*i:], uint32(v))
	}
	dst := a.raw[16:]
	if s.rotation == 0 {
		copy(dst, pix)
		return a.raw
	}
	sw, sh := img.Bounds().Dx(), img.Bounds().Dy()
	for y := range sh {
		for x := range sw {
			var i int
			switch s.rotation {
			case 1:
				i = (sw-1-x)*w + y
			case 2:
				i = (sh-1-y)*w + sw - 1 - x
			case 3:
				i = x*w + sh - 1 - y
			}
			j := (y*sw + x) * 4
			copy(dst[i*4:i*4+4], pix[j:j+4])
		}
	}
	return a.raw
}
