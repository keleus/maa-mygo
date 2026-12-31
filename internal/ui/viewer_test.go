package ui

import (
	"strings"
	"testing"
)

func TestMapContainPoint(t *testing.T) {
	// 1280x720 landscape frame inside 960x720 box -> scale 0.75 -> 960x540 centered (y offset 90).
	if _, _, ok := mapContainPoint(480, 50, 960, 720, 1280, 720); ok {
		t.Fatal("top letterbox bar should not map inside image")
	}
	x, y, ok := mapContainPoint(480, 360, 960, 720, 1280, 720)
	if !ok || x != 640 || y != 360 {
		t.Fatalf("center = (%d, %d, %v), want (640, 360, true)", x, y, ok)
	}
	x, y, ok = mapContainPoint(0, 90, 960, 720, 1280, 720)
	if !ok || x != 0 || y != 0 {
		t.Fatalf("top-left = (%d, %d, %v), want (0, 0, true)", x, y, ok)
	}
	if _, _, ok := mapContainPoint(480, 631, 960, 720, 1280, 720); ok {
		t.Fatal("bottom letterbox bar should not map inside image")
	}
}

func TestRunViewerTestModeBlocked(t *testing.T) {
	t.Setenv("MAA_MAC_TEST", "1")
	err := RunViewer(ViewerSpec{AVDName: "Test", Address: "emulator-5564", ADB: "/fake/adb"}, nil)
	if err == nil || !strings.Contains(err.Error(), "禁止") {
		t.Fatalf("expected test mode block, got %v", err)
	}
}
