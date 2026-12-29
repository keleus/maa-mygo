package workbench

import (
	"bufio"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/store"
)

// RunWithHistory records a command-line queue in the same journal as the
// desktop. The caller holds the instance lock for the whole operation.
func RunWithHistory(home, profile string, report func(string), run func(func(string)) error) error {
	var h history
	h.load(home)
	started := time.Now()
	h.record("开始 · 命令行运行 · " + profile)
	err := run(h.logger(report))
	h.finish(resultTitle("命令行运行", err), started)
	return err
}

func (h *history) logger(report func(string)) func(string) {
	return func(line string) {
		if strings.TrimSpace(line) == "" {
			return
		}
		h.jobLine(line)
		if report != nil {
			report(line)
		}
	}
}

func (h *history) finish(title string, started time.Time) {
	h.jobLine(title + " · 总耗时 " + time.Since(started).Round(time.Millisecond).String())
}

type history struct {
	run    *Execution
	mu     sync.Mutex
	path   string
	day    string
	items  []string
	notify func()
}

func (h *history) load(home string) {
	h.path = filepath.Join(home, "history.log")
	h.refresh(time.Now())
}

func (h *history) paths() []string {
	return []string{filepath.Join(filepath.Dir(h.path), "history.previous.log"), h.path}
}

// Retain three local calendar dates, including today. Also read the previous
// size-based archive until its last entry expires.
func (h *history) refresh(now time.Time) {
	h.day = now.Format(time.DateOnly)
	cutoff := now.AddDate(0, 0, -2).Format(time.DateOnly)
	h.items = nil
	for _, path := range h.paths() {
		h.read(path, cutoff, now)
	}
}

func (h *history) read(path, cutoff string, now time.Time) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return
	}
	start := len(h.items)
	changed := false
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		stamp, _, ok := strings.Cut(line, "\t")
		// Old timestamps lack a year. Match only dates in the retention
		// window, including a possible December/January boundary.
		if len(stamp) == len("01-02 15:04:05") {
			changed = true
			for i := range 3 {
				date := now.AddDate(0, 0, -i).Format(time.DateOnly)
				if date[5:] == stamp[:5] && info.ModTime().In(now.Location()).Format(time.DateOnly) >= date {
					line = date[:5] + line
					stamp = date[:5] + stamp
					break
				}
			}
		}
		if _, err := time.Parse(time.DateTime, stamp); !ok || err != nil || stamp[:10] < cutoff || stamp[:10] > h.day || !utf8.ValidString(line) {
			changed = true
			continue
		}
		h.items = append(h.items, line)
	}
	// A partial read must never overwrite the original history.
	if scanner.Err() != nil || !changed {
		return
	}
	if len(h.items) == start {
		_ = os.Remove(path)
	} else {
		_ = store.ReplaceDocument(path, []byte(strings.Join(h.items[start:], "\n")+"\n"))
	}
}

func (h *history) expire(now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.rollover(now)
}

func (h *history) rollover(now time.Time) {
	if h.day < now.Format(time.DateOnly) {
		h.refresh(now)
		h.invalidate()
	}
}

func (h *history) snapshot() ([]string, *Execution) {
	h.mu.Lock()
	defer h.mu.Unlock()
	// Published entries are immutable. Only append or replace the entire
	// slice on rollover, so a new log line never copies three days of data.
	return h.items[:len(h.items):len(h.items)], h.run
}

var flattenLine = strings.NewReplacer("\n", " ", "\r", " ", "\t", " ")

func (h *history) invalidate() {
	if h.notify != nil {
		h.notify()
	}
}

// Scheduler messages outside the active job belong only in general history.
func (h *history) record(text string)  { h.write(text, false) }
func (h *history) jobLine(text string) { h.write(text, true) }

func (h *history) write(text string, job bool) {
	text = flattenLine.Replace(strings.TrimSpace(text))
	if text == "" {
		return
	}
	runes := []rune(text)
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	h.rollover(now)
	stamp := now.Format(time.DateTime) + "\t"
	if job && h.run != nil && h.run.State == model.Running {
		run := *h.run
		run.Lines = append(run.Lines, stamp+text)
		h.run = &run
	}
	line := stamp + string(runes[:min(len(runes), 3000)])
	h.items = append(h.items, line)
	h.invalidate()
	info, err := os.Lstat(h.path)
	if err == nil && !info.Mode().IsRegular() || err != nil && !errors.Is(err, os.ErrNotExist) {
		return
	}
	f, err := os.OpenFile(h.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(line + "\n")
}

func (h *history) clear() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, path := range h.paths() {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	h.items = nil
	if h.run != nil && h.run.State != model.Running {
		h.run = nil
	}
	h.invalidate()
	return nil
}
