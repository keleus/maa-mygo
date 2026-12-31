package device

import (
	"context"
	"errors"
	"fmt"
	"image/png"
	"strconv"
	"strings"
	"time"
)

type BattleWatch struct {
	env         *env
	d           deviceConfig
	pkg         string
	blocked     stalledFrame
	since, last time.Time
}

func NewBattleWatch(values map[string]any) *BattleWatch {
	d, err := parseDevice(values, false)
	if err != nil || d.play() || androidGames[d.client] == "" {
		return nil
	}
	return &BattleWatch{env: defaultEnv(), d: d, pkg: androidGames[d.client]}
}

type stalledFrame struct {
	bootID, pid, tid, checksum, size string
	width, height                    uint64
}

func positiveNumber(s string) bool {
	n, err := strconv.ParseUint(s, 10, 32)
	return err == nil && n > 0
}

func validBootID(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		if !((b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '-') {
			return false
		}
	}
	return true
}

func parseSizeLine(line, prefix string) (uint64, uint64, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(line), prefix)
	if !ok {
		return 0, 0, false
	}
	wStr, hStr, ok := strings.Cut(strings.TrimSpace(rest), "x")
	if !ok {
		return 0, 0, false
	}
	w, err1 := strconv.ParseUint(wStr, 10, 32)
	h, err2 := strconv.ParseUint(hStr, 10, 32)
	if err1 != nil || err2 != nil || w < 320 || h < 320 || w > 16384 || h > 16384 {
		return 0, 0, false
	}
	return w, h, true
}

func parseWMSize(lines []string) (w, h uint64, consumed int) {
	hasPhysical := false
	hasOverride := false
	for consumed < len(lines) {
		line := strings.TrimSpace(lines[consumed])
		if strings.HasPrefix(line, "Physical size:") {
			if hasPhysical {
				return 0, 0, 0
			}
			pw, ph, ok := parseSizeLine(line, "Physical size:")
			if !ok {
				return 0, 0, 0
			}
			hasPhysical = true
			if !hasOverride {
				w, h = pw, ph
			}
			consumed++
			continue
		}
		if strings.HasPrefix(line, "Override size:") {
			if hasOverride {
				return 0, 0, 0
			}
			ow, oh, ok := parseSizeLine(line, "Override size:")
			if !ok {
				return 0, 0, 0
			}
			hasOverride = true
			w, h = ow, oh
			consumed++
			continue
		}
		break
	}
	if !hasPhysical {
		return 0, 0, 0
	}
	return w, h, consumed
}

// Raw screencap writes a 12-byte (pre-API 29) or 16-byte (API 29+) header
// followed by width*height*bpp pixels.
func validRawFrameSize(size, w, h uint64) bool {
	pixels := w * h
	for _, bpp := range [4]uint64{2, 3, 4, 8} {
		body := pixels * bpp
		if size == body+12 || size == body+16 {
			return true
		}
	}
	return false
}

// Only an uninterruptible Unity graphics wait counts. A static menu, a
// paused game, a failed capture and a disconnected ADB are not evidence.
func parseStall(text, pkg string) stalledFrame {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) < 6 {
		return stalledFrame{}
	}
	bootID := strings.TrimSpace(lines[0])
	pid := strings.TrimSpace(lines[1])
	if !validBootID(bootID) || !positiveNumber(pid) {
		return stalledFrame{}
	}
	thread := strings.Fields(lines[2])
	if len(thread) != 3 || !positiveNumber(thread[0]) || thread[1] != "D" || !strings.HasPrefix(strings.Trim(thread[2], "[]"), "UnityGfxDevice") {
		return stalledFrame{}
	}
	w, h, consumed := parseWMSize(lines[3:])
	if consumed == 0 || 3+consumed+2 > len(lines) {
		return stalledFrame{}
	}
	frame := strings.Fields(lines[3+consumed])
	if len(frame) != 2 || !positiveNumber(frame[0]) || !positiveNumber(frame[1]) {
		return stalledFrame{}
	}
	frameSize, err := strconv.ParseUint(frame[1], 10, 64)
	if err != nil || !validRawFrameSize(frameSize, w, h) {
		return stalledFrame{}
	}
	focusLines := lines[3+consumed+1:]
	for _, line := range focusLines {
		trimmed := strings.TrimSpace(line)
		if looksLikeDisplayHeader(trimmed) {
			if _, ok := parseDisplayID(trimmed); !ok {
				return stalledFrame{}
			}
			continue
		}
		if strings.HasPrefix(trimmed, "mCurrentFocus=") || strings.HasPrefix(trimmed, "mFocusedApp=") {
			continue
		}
		return stalledFrame{}
	}
	if !isFocused(strings.Join(focusLines, "\n"), pkg) {
		return stalledFrame{}
	}
	return stalledFrame{bootID, pid, thread[0], frame[0], frame[1], w, h}
}

func (w *BattleWatch) verifyDevice(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := w.env.checkADBFile(w.d.adb); err != nil {
		return err
	}
	if w.d.avdName != "" {
		return w.env.checkAVD(ctx, w.d)
	}
	return nil
}

func (w *BattleWatch) verifyScreenshot(ctx context.Context, width, height uint64) error {
	if err := w.env.checkADBFile(w.d.adb); err != nil {
		return err
	}
	r, err := w.env.run(ctx, 5*time.Second, w.d.adb, "-s", w.d.address, "exec-out", "screencap", "-p")
	if err != nil || !r.Success || len(r.Text) == 0 || len(r.Text) >= maxCommandOutput {
		return errors.New("无法获取完整截图，取消重启")
	}
	img, err := png.Decode(strings.NewReader(r.Text))
	if err != nil {
		return errors.New("截图解码失败，取消重启")
	}
	b := img.Bounds()
	dx, dy := uint64(b.Dx()), uint64(b.Dy())
	if !((dx == width && dy == height) || (dx == height && dy == width)) {
		return errors.New("截图尺寸与设备不符，取消重启")
	}
	return nil
}

func (w *BattleWatch) shell(ctx context.Context, command string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := w.env.checkADBFile(w.d.adb); err != nil {
		return "", err
	}
	r, err := w.env.run(ctx, 3*time.Second, w.d.adb, "-s", w.d.address, "shell", command)
	if err != nil {
		return "", err
	}
	if !r.Success {
		return "", errors.New("ADB 命令失败")
	}
	return r.Text, nil
}

func (w *BattleWatch) sample(ctx context.Context) stalledFrame {
	if err := w.verifyDevice(ctx); err != nil {
		return stalledFrame{}
	}
	// Avoid transferring a screenshot or touching MaaCore's cached image.
	// In the normal case only pidof, boot_id and ps run on the guest.
	cmd := `p=$(pidof ` + w.pkg + `) || exit 1; b=$(cat /proc/sys/kernel/random/boot_id) || exit 1; echo "$b"; echo "$p"; ps -T -p "$p" -o TID,S,COMM | grep -E ' D +.*UnityGfxDevice' || exit 0; wm size || exit 1; screencap | cksum; ` + focusQuery
	text, err := w.shell(ctx, cmd)
	if err != nil {
		return stalledFrame{}
	}
	return parseStall(text, w.pkg)
}

func (w *BattleWatch) Reset() {
	w.blocked = stalledFrame{}
	w.last = time.Time{}
}

func (w *BattleWatch) Frozen(ctx context.Context) bool {
	now := w.env.now()
	if !w.last.IsZero() && now.Sub(w.last) < 15*time.Second {
		return false
	}
	s := w.sample(ctx)
	if s != w.blocked || now.Sub(w.last) > 25*time.Second {
		w.since = now
		w.blocked = s
	}
	w.last = now
	return s.pid != "" && now.Sub(w.since) >= 90*time.Second
}

// Restart only after MaaCore has stopped. Resolve the launcher before the
// destructive step and recheck the same device identity, foreground process and frame.
func (w *BattleWatch) Restart(ctx context.Context) error {
	if err := w.verifyDevice(ctx); err != nil {
		return err
	}
	resolved, err := w.shell(ctx, "cmd package resolve-activity --brief -a android.intent.action.MAIN -c android.intent.category.LAUNCHER -p "+w.pkg)
	if err != nil {
		return err
	}
	component := parseLauncher(resolved, w.pkg)
	if component == "" {
		return errors.New("找不到游戏启动入口")
	}
	if w.blocked.pid == "" || w.env.now().Sub(w.since) < 90*time.Second || w.env.now().Sub(w.last) > 25*time.Second || w.sample(ctx) != w.blocked {
		return errors.New("游戏状态已变化或无法确认，取消重启")
	}
	if err := w.verifyScreenshot(ctx, w.blocked.width, w.blocked.height); err != nil {
		return err
	}
	// One targeted Android request, never a shell command supplied by a user.
	text, err := w.shell(ctx, "am start -S -n "+component)
	if err != nil {
		return err
	}
	if strings.Contains(text, "Error") || strings.Contains(text, "Exception") {
		return fmt.Errorf("无法重启 %s", w.pkg)
	}
	return nil
}

// Ready requires the same device session, a new process and the selected game's own focused window.
func (w *BattleWatch) Ready(ctx context.Context) bool {
	if err := w.verifyDevice(ctx); err != nil {
		return false
	}
	text, err := w.shell(ctx, `b=$(cat /proc/sys/kernel/random/boot_id) || exit 1; echo "$b"; p=$(pidof `+w.pkg+`) || exit 1; echo "$p"; `+focusQuery)
	if err != nil {
		return false
	}
	bootID, afterBoot, ok := strings.Cut(strings.TrimSpace(text), "\n")
	if !ok {
		return false
	}
	bootID = strings.TrimSpace(bootID)
	pid, rest, ok := strings.Cut(afterBoot, "\n")
	pid = strings.TrimSpace(pid)
	return ok && bootID == w.blocked.bootID && positiveNumber(pid) && pid != w.blocked.pid && isFocused(rest, w.pkg)
}
