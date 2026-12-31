package device

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const (
	chromeQuery   = `dumpsys window | grep -oE 'Display: mDisplayId=[^[:space:]]*|mCurrentFocus=.*|mFocusedApp=.*|Embedded\{Caption of Task=[0-9]+\}, frame=\[Rect\([^)]*\)\]|Additional view container of Task=[0-9]+, frame=\[Rect\([^)]*\)\]'`
	fullscreenRow = `uiautomator dump --windows /dev/stdout | tr '>' '\n' | grep -F 'resource-id="com.android.systemui:id/window_state_fullscreen_row"'`
)

type rect struct {
	x, y, right, bottom uint32
}

func parsePair(value string) (uint32, uint32, bool) {
	a, b, ok := strings.Cut(value, ",")
	if !ok {
		return 0, 0, false
	}
	x, err1 := parseU16(strings.TrimSpace(a))
	y, err2 := parseU16(strings.TrimSpace(b))
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return uint32(x), uint32(y), true
}

func parseU16(s string) (uint16, error) {
	if s == "" {
		return 0, errors.New("empty")
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, errors.New("not unsigned integer")
		}
	}
	v, err := strconv.ParseUint(s, 10, 16)
	return uint16(v), err
}

func parseU32(s string) (uint32, error) {
	if s == "" {
		return 0, errors.New("empty")
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, errors.New("not unsigned integer")
		}
	}
	v, err := strconv.ParseUint(s, 10, 32)
	return uint32(v), err
}

func parseRect(value, separator string) (rect, bool) {
	start, end, ok := strings.Cut(value, separator)
	if !ok {
		return rect{}, false
	}
	x, y, ok1 := parsePair(start)
	right, bottom, ok2 := parsePair(end)
	if !ok1 || !ok2 || x >= right || y >= bottom {
		return rect{}, false
	}
	return rect{x: x, y: y, right: right, bottom: bottom}, true
}

func (r rect) contains(inner rect) bool {
	return r.x <= inner.x && r.y <= inner.y && r.right >= inner.right && r.bottom >= inner.bottom
}

func (r rect) menuButton() (uint32, uint32, bool) {
	height := r.bottom - r.y
	// Desktop 16 uses three square buttons (minimize, window state, close)
	// on the right edge of the Android caption, scaled with display density.
	if height < 20 || height > 160 || r.right-r.x < 8*height {
		return 0, 0, false
	}
	return r.right - 3*height/2, r.y + height/2, true
}

type bsWindow struct {
	task       uint32
	focus      string
	fullscreen bool
	caption    *rect
	menu       *rect
}

func (w bsWindow) equal(other bsWindow) bool {
	if w.task != other.task || w.focus != other.focus || w.fullscreen != other.fullscreen {
		return false
	}
	return equalRectPtr(w.caption, other.caption) && equalRectPtr(w.menu, other.menu)
}

func equalRectPtr(a, b *rect) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func parseWindow(text, pkg string) (bsWindow, bool) {
	lines := strings.Split(text, "\n")
	for i, raw := range lines {
		lines[i] = strings.TrimSuffix(raw, "\r")
	}

	d := parseDisplayFocus(text)
	if !d.appOK || !isFocusedWindow(d.focus, pkg) || !strings.HasPrefix(d.app, "mFocusedApp=ActivityRecord{") || !hasComponent(d.app, pkg) {
		return bsWindow{}, false
	}
	idx := strings.LastIndex(d.app, " t")
	if idx < 0 {
		return bsWindow{}, false
	}
	taskRaw, ok := strings.CutSuffix(d.app[idx+2:], "}")
	if !ok {
		return bsWindow{}, false
	}
	task, err := parseU32(taskRaw)
	if err != nil {
		return bsWindow{}, false
	}

	taskToken := fmt.Sprintf("#%d", task)
	var record string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "* Task{") {
			continue
		}
		matched := false
		for w := range strings.FieldsSeq(trimmed) {
			if w == taskToken {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		if record != "" && record != trimmed {
			return bsWindow{}, false
		}
		record = trimmed
	}
	if record == "" {
		return bsWindow{}, false
	}

	hasToken := func(tok string) bool {
		for w := range strings.FieldsSeq(record) {
			if w == tok {
				return true
			}
		}
		return false
	}
	hasAffinity := false
	for w := range strings.FieldsSeq(record) {
		if name, ok := strings.CutPrefix(w, "A="); ok {
			if _, p, ok := strings.Cut(name, ":"); ok && p == pkg {
				hasAffinity = true
				break
			}
		}
	}
	isFull := hasToken("mode=fullscreen")
	isFree := hasToken("mode=freeform")
	if !hasToken(taskToken) || !hasToken("visible=true") || !hasToken("type=standard") || !hasAffinity || isFull == isFree {
		return bsWindow{}, false
	}

	parseBounds := func(kind string) (*rect, bool) {
		prefix := kind + ", frame=[Rect("
		var hit rect
		found := false
		for _, line := range lines {
			rest, ok := strings.CutPrefix(strings.TrimSpace(line), prefix)
			if !ok {
				continue
			}
			inner, ok := strings.CutSuffix(rest, ")]")
			if !ok {
				return nil, false
			}
			r, ok := parseRect(inner, " - ")
			if !ok {
				return nil, false
			}
			if found && r != hit {
				return nil, false
			}
			hit = r
			found = true
		}
		if !found {
			return nil, true
		}
		return &hit, true
	}

	caption, ok := parseBounds(fmt.Sprintf("Embedded{Caption of Task=%d}", task))
	if !ok {
		return bsWindow{}, false
	}
	menu, ok := parseBounds(fmt.Sprintf("Additional view container of Task=%d", task))
	if !ok {
		return bsWindow{}, false
	}

	return bsWindow{
		task:       task,
		focus:      d.focus,
		fullscreen: isFull,
		caption:    caption,
		menu:       menu,
	}, true
}

func (w bsWindow) fullscreenButton(xml string) (uint32, uint32, bool) {
	if w.menu == nil {
		return 0, 0, false
	}
	const targetID = `resource-id="com.android.systemui:id/window_state_fullscreen_row"`
	var row string
	count := 0
	for line := range strings.SplitSeq(xml, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.Contains(line, targetID) {
			count++
			if count > 1 {
				return 0, 0, false
			}
			row = line
		}
	}
	if count != 1 || !strings.HasPrefix(strings.TrimLeft(row, " \t"), "<node ") {
		return 0, 0, false
	}
	required := []string{
		`package="com.android.systemui"`,
		`clickable="true"`,
		`enabled="true"`,
	}
	for _, attr := range required {
		found := false
		for w := range strings.FieldsSeq(row) {
			if w == attr {
				found = true
				break
			}
		}
		if !found {
			return 0, 0, false
		}
	}
	_, after, ok := strings.Cut(row, ` bounds="[`)
	if !ok {
		return 0, 0, false
	}
	bounds, _, ok := strings.Cut(after, `]"`)
	if !ok {
		return 0, 0, false
	}
	r, ok := parseRect(bounds, "][")
	if !ok || !w.menu.contains(r) {
		return 0, 0, false
	}
	return (r.x + r.right) / 2, (r.y + r.bottom) / 2, true
}

func (w bsWindow) ready() bool {
	return w.fullscreen && w.caption == nil && w.menu == nil
}

func (p *androidPlayer) window(ctx context.Context, pkg string) (bsWindow, error) {
	query := fmt.Sprintf(`set -o pipefail; dumpsys activity activities %s | grep -E '^ *\* Task\{' && %s`, pkg, chromeQuery)
	res, err := p.shell(ctx, query)
	if err != nil {
		return bsWindow{}, err
	}
	if res.Success {
		if win, ok := parseWindow(res.Text, pkg); ok {
			return win, nil
		}
	}
	return bsWindow{}, errors.New("无法确认前台方舟窗口，已停止窗口操作")
}

func (p *androidPlayer) pressChrome(ctx context.Context, pkg string, expected bsWindow, x, y uint32) error {
	current, err := p.window(ctx, pkg)
	if err != nil {
		return err
	}
	if !current.equal(expected) {
		return errors.New("前台窗口已变化，已取消全屏操作")
	}
	res, err := p.shell(ctx, "input", "tap", strconv.FormatUint(uint64(x), 10), strconv.FormatUint(uint64(y), 10))
	if err != nil {
		return err
	}
	if !res.Success {
		return errors.New("蓝叠窗口操作失败")
	}
	return nil
}

func (p *androidPlayer) fullscreen(ctx context.Context, pkg string) error {
	fullCtx, cancel := context.WithTimeout(ctx, p.env.fullscreenTimeout)
	defer cancel()

	win, err := p.window(fullCtx, pkg)
	if err != nil {
		return err
	}
	if win.ready() {
		p.log("明日方舟已全屏")
		return nil
	}
	if win.fullscreen || win.caption == nil {
		return errors.New("蓝叠窗口正在变化，请稍后重试")
	}
	if win.menu == nil {
		x, y, ok := win.caption.menuButton()
		if !ok {
			return errors.New("找不到蓝叠标题栏")
		}
		p.log("打开蓝叠窗口菜单")
		if err := p.pressChrome(fullCtx, pkg, win, x, y); err != nil {
			return err
		}
		if err := p.wait(fullCtx, "蓝叠窗口菜单"); err != nil {
			return err
		}
		menu, err := p.window(fullCtx, pkg)
		if err != nil {
			return err
		}
		if menu.task != win.task || menu.focus != win.focus || menu.fullscreen ||
			!equalRectPtr(menu.caption, win.caption) || menu.menu == nil {
			return errors.New("未找到方舟对应的蓝叠窗口菜单")
		}
		win = menu
	}

	row, err := p.shell(fullCtx, fullscreenRow)
	if err != nil {
		return err
	}
	if !row.Success {
		return errors.New("无法确认系统菜单的全屏按钮")
	}
	bx, by, ok := win.fullscreenButton(row.Text)
	if !ok {
		return errors.New("无法确认系统菜单的全屏按钮")
	}
	if err := p.pressChrome(fullCtx, pkg, win, bx, by); err != nil {
		return err
	}
	for {
		if err := p.wait(fullCtx, "方舟全屏"); err != nil {
			return err
		}
		current, err := p.window(fullCtx, pkg)
		if err != nil {
			return err
		}
		if current.task != win.task {
			return errors.New("游戏窗口已切换")
		}
		if current.ready() {
			p.log("明日方舟已切换至蓝叠全屏")
			return nil
		}
	}
}
