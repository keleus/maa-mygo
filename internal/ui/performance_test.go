package ui

import (
	"fmt"
	"testing"

	"github.com/keleus/maa-mygo/internal/model"
)

func BenchmarkLoadDraft(b *testing.B) {
	for _, n := range []int{1, 20} {
		b.Run(fmt.Sprintf("%dProfiles", n), func(b *testing.B) {
			f := newService()
			for len(f.settings.Profiles) < n {
				f.settings.Profiles = append(f.settings.Profiles, model.Default().Profiles[0])
			}
			view := f.snapshot()
			b.ReportAllocs()
			for b.Loop() {
				d := load(view)
				if d.queue().current() == nil || d.changed() {
					b.Fatal("invalid draft")
				}
			}
		})
	}
}
