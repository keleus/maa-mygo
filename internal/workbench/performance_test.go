package workbench

import (
	"testing"
	"time"

	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/worker"
)

func BenchmarkIdleStatus(b *testing.B) {
	s := newService(b.TempDir(), nil, model.Default(), worker.Runner{})
	defer s.close()
	s.journal.items = make([]string, 500)
	b.ReportAllocs()
	for b.Loop() {
		if len(s.snapshot().Lines) != 500 {
			b.Fatal("history")
		}
	}
}

func BenchmarkIdleTick(b *testing.B) {
	cfg := model.Default()
	cfg.AutoCore, cfg.AutoResource, cfg.AutoClient = false, false, false
	cfg.Profiles[0].Timers = nil
	s := newService(b.TempDir(), nil, cfg, worker.Runner{})
	defer s.close()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	b.ReportAllocs()
	for b.Loop() {
		s.tick(now)
		now = now.Add(time.Minute)
	}
}
