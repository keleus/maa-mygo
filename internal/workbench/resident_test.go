package workbench

import (
	"slices"
	"testing"
	"time"
)

func TestHistoryPublication(t *testing.T) {
	s, _ := clockFixture(t)
	h := &s.journal
	h.items = make([]string, 500)
	h.items[0] = "first"
	original := s.snapshot().Lines
	if &original[0] != &s.snapshot().Lines[0] {
		t.Fatal("unchanged history was copied")
	}
	h.record("second")
	h.record("third")
	if len(s.changes) != 1 {
		t.Fatal("changes did not coalesce")
	}
	<-s.changes
	next := s.snapshot().Lines
	if len(next) != 500 || original[0] != "first" || slices.Equal(original, next) {
		t.Fatal("invalidated snapshot was overwritten")
	}
	if err := h.clear(); err != nil {
		t.Fatal(err)
	}
	if len(s.changes) != 1 || len(s.snapshot().Lines) != 0 || next[499] == "" {
		t.Fatal("clear reused a published slice")
	}
}

func TestIdleDeadlineAndClaimIsolation(t *testing.T) {
	s, now := clockFixture(t)
	earlier := now.Add(-time.Minute)
	_, prior, _ := s.claim(earlier)
	if at := s.tick(earlier); !at.Equal(now.Truncate(time.Minute)) {
		t.Fatal("expected next minute", at)
	}
	_, after, retry := s.claim(now)
	if retry || after.Profiles[0].Timers[0].Last == nil || prior.Profiles[0].Timers[0].Last != nil {
		t.Fatal("old settings snapshot mutated")
	}
	s.editor.saved.AutoClient = true
	s.editor.saved.UpdateHours = 1
	s.maintenance.started("auto-client", now.Add(-time.Hour+2*time.Second))
	if at := s.tick(now); !at.Equal(now.Add(2 * time.Second)) {
		t.Fatal("delayed maintenance", at)
	}
}

func TestIndexEviction(t *testing.T) {
	s := toolService(t)
	idx := &s.catalog
	original := idx.stageCatalog(s.editor.home)
	idx.operations(s.editor.home)
	idx.expire(idx.used.Add(time.Minute))
	if idx.stages != original {
		t.Fatal("active catalog evicted")
	}
	idx.expire(idx.used.Add(5 * time.Minute))
	if idx.stages != nil || idx.library != nil {
		t.Fatal("expired catalog retained")
	}
	if idx.stageCatalog(s.editor.home) == original {
		t.Fatal("expected reloaded catalog")
	}
	idx.clear()
	if idx.stages != nil {
		t.Fatal("catalog retained on trim")
	}
}
