package workbench

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/keleus/maa-mygo/internal/store"
)

const maxHistory = 2 << 20

type history struct {
	mu        sync.Mutex
	path      string
	items     []string
	published []string
	notify    func()
}

func (h *history) load(home string) {
	h.path = filepath.Join(home, "history.log")
	if b, err := store.ReadDocument(h.path, maxHistory+16384); err == nil {
		rows := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
		for _, line := range rows[max(0, len(rows)-500):] {
			if strings.Contains(line, "\t") {
				h.items = append(h.items, strings.Clone(line))
			}
		}
	}
}

func (h *history) lines() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.published == nil {
		h.published = slices.Clone(h.items)
	}
	return h.published
}

var flattenLine = strings.NewReplacer("\n", " ", "\r", " ", "\t", " ")

func (h *history) invalidate() {
	h.published = nil
	if h.notify != nil {
		h.notify()
	}
}

func (h *history) record(text string) {
	text = flattenLine.Replace(strings.TrimSpace(text))
	if text == "" {
		return
	}
	runes := []rune(text)
	line := time.Now().Format("01-02 15:04:05") + "\t" + string(runes[:min(len(runes), 3000)])
	h.mu.Lock()
	defer h.mu.Unlock()
	h.items = append(h.items, line)
	h.invalidate()
	if len(h.items) > 500 {
		h.items[0] = ""
		h.items = h.items[len(h.items)-500:]
	}
	info, err := os.Lstat(h.path)
	if err == nil {
		if !info.Mode().IsRegular() {
			return
		}
		if info.Size() > maxHistory {
			if err := os.Rename(h.path, filepath.Join(filepath.Dir(h.path), "history.previous.log")); err != nil {
				return
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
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
	for _, path := range []string{h.path, filepath.Join(filepath.Dir(h.path), "history.previous.log")} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	h.items = nil
	h.invalidate()
	return nil
}
