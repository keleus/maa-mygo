//go:build unix

package update

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCompilerCancellationStopsDescendants(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	dir := t.TempDir()
	done := make(chan error, 1)
	ready := make(chan struct{})
	go func() {
		done <- runCompiler(ctx, dir, []string{"PATH=/usr/bin:/bin", "HOME=" + dir, "MAA_MAC_HOME=" + dir}, func(s string, _, _ int) {
			if s == "ready" {
				close(ready)
			}
		}, "/bin/sh", "-c",
			`(sleep 0.5 && echo survived > marker) & echo 'MYGO ready'; wait`)
	}()
	select {
	case <-ready:
		cancel()
	case err := <-done:
		t.Fatal("no ready signal", err)
	case <-ctx.Done():
		t.Fatal("test command did not start")
	}
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal("cancel did not propagate", err)
	}
	time.Sleep(650 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(dir, "marker")); !os.IsNotExist(err) {
		t.Fatal("compiler descendant outlived cancellation")
	}
}

func TestCompilerOutputBoundedAndReadable(t *testing.T) {
	var messages []string
	var steps [][2]int
	out := compileLog{report: func(s string, done, total int) {
		messages = append(messages, s)
		steps = append(steps, [2]int{done, total})
	}}
	for _, piece := range []string{"MY", "GO 编", "译\n[1/280] part\n[14/280] more\n[15/280] ignore\n", "[280/280] end\nskill: reused key\n", "bars: converted key\n", "MaaCore build: 3.78s, ccache 276/278 hits, 2 misses\n", "ValueError: " + strings.Repeat("x", 65536)} {
		if n, err := out.Write([]byte(piece)); err != nil || n != len(piece) || len(out.partial) > 4096 {
			t.Fatal(n, err)
		}
	}
	out.flush()
	if len(messages) != 6 || messages[0] != "编译" || !strings.Contains(messages[5], "276/278") || len(out.reason) > 360 || !strings.Contains(out.reason, "ValueError") {
		t.Fatal(messages, out.reason)
	}
	if steps[1] != [2]int{14, 280} || steps[2] != [2]int{280, 280} || steps[5] != [2]int{} {
		t.Fatal("incorrect build progress", steps)
	}
}
