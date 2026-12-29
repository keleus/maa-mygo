package workbench

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func (h *history) lines() []string { lines, _ := h.snapshot(); return lines }

func TestHistoryRetentionAndLegacyRollover(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2027, 1, 1, 9, 30, 0, 0, time.Local)
	h := history{path: filepath.Join(home, "history.log")}
	previous := filepath.Join(home, "history.previous.log")
	for path, data := range map[string]string{
		previous: "12-29 23:59:59\texpired\n12-30 00:00:00\toldest\n",
		h.path:   "12-31 00:01:02\tyesterday\n2027-01-01 09:00:00\ttoday\n",
	} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, now, now); err != nil {
			t.Fatal(err)
		}
	}
	h.refresh(now)
	original := h.lines()
	if len(original) != 3 || original[0] != "2026-12-30 00:00:00\toldest" || original[1] != "2026-12-31 00:01:02\tyesterday" {
		t.Fatal(original)
	}
	b, err := os.ReadFile(previous)
	if err != nil || string(b) != original[0]+"\n" {
		t.Fatal("expired entry on disk", err)
	}
	h.expire(now.AddDate(0, 0, 1))
	if len(h.lines()) != 2 || original[0] != "2026-12-30 00:00:00\toldest" {
		t.Fatal("rollover modified published lines")
	}
	if _, err := os.Stat(previous); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("archive not removed", err)
	}
	h.expire(now.AddDate(0, 0, 2))
	b, err = os.ReadFile(h.path)
	if err != nil || string(b) != original[2]+"\n" {
		t.Fatal("expired current file entry", err)
	}
	h.expire(now.AddDate(0, 0, 3))
	if len(h.lines()) != 0 {
		t.Fatal("stale history after three days")
	}
	if _, err := os.Stat(h.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("empty file not removed", err)
	}
}

func TestHistoryReloadBeyondSizeRotationAndDisplayLimit(t *testing.T) {
	home := t.TempDir()
	var h history
	h.load(home)
	h.record("first\nline")
	text := strings.Repeat("界", 1800)
	for range 510 {
		h.record(text)
	}
	h.record("last")
	var reloaded history
	reloaded.load(home)
	lines := reloaded.lines()
	if len(lines) != 512 || !strings.HasSuffix(lines[0], "\tfirst line") || !strings.HasSuffix(lines[511], "\tlast") {
		t.Fatalf("incomplete history, got %d lines", len(lines))
	}
	if err := reloaded.clear(); err != nil {
		t.Fatal(err)
	}
	h.load(home)
	if len(h.lines()) != 0 {
		t.Fatal("history returned after clearing")
	}
}

func TestHistoryIgnoresLinks(t *testing.T) {
	home := t.TempDir()
	target := filepath.Join(home, "private")
	if err := os.WriteFile(target, []byte("sentinel"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(home, "history.log")); err != nil {
		t.Fatal(err)
	}
	var h history
	h.load(home)
	h.record("record")
	if err := h.clear(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "sentinel" {
		t.Fatal("followed symlink", err)
	}
}

func TestCommandRunHistory(t *testing.T) {
	home := t.TempDir()
	var reported []string
	failure := errors.New("模拟失败")
	err := RunWithHistory(home, "早班", func(line string) { reported = append(reported, line) }, func(log func(string)) error {
		log("作战进度")
		return failure
	})
	if !errors.Is(err, failure) || len(reported) != 1 || reported[0] != "作战进度" {
		t.Fatal("command status or output changed")
	}
	var h history
	h.load(home)
	got := h.lines()
	if len(got) != 3 || !strings.Contains(got[0], "早班") || !strings.Contains(got[1], "作战进度") || !strings.Contains(got[2], "命令行运行失败 · 模拟失败 · 总耗时") {
		t.Fatal(got)
	}
}
