package host

import (
	"github.com/keleus/maa-mygo/internal/store"
	"testing"
)

func TestSystemActionsRequireKnownTargets(t *testing.T) {
	for _, address := range []string{"emulator-0", "emulator--1", "[::1]:65536", "example.org:5555", "127.0.0.1:0", "device"} {
		if _, _, err := target(map[string]any{"address": address}); err == nil {
			t.Fatal(address)
		}
	}
	for _, address := range []string{"emulator-5554", "[::1]:5566", "127.0.0.1:5555", "localhost:5500"} {
		if _, _, err := target(map[string]any{"address": address}); err != nil {
			t.Fatal(address)
		}
	}
	if _, _, err := target(map[string]any{"address": "localhost:5555", "touch": "MacPlayTools"}); err == nil {
		t.Fatal("accepted iOS")
	}
	for _, line := range []string{"", "1", "123\n124", "-3", "bad", "\n"} {
		if _, err := listener(line); err == nil {
			t.Fatal(line)
		}
	}
	if pid, err := listener("123\n123\n"); err != nil || pid != 123 {
		t.Fatal(pid, err)
	}
	if allowedPlayer("", "/Applications/Unrelated.app", "", "") || allowedPlayer("/Applications/BlueStacks.app", "/Applications/MuMuPlayer.app", "", "") || !allowedPlayer("", "/Applications/BlueStacks.app", "", "") {
		t.Fatal("app validation")
	}
}

func TestTestModeNeverActsOnHost(t *testing.T) {
	t.Setenv("MAA_MAC_TEST", "1")
	if !store.TestMode() {
		t.Fatal("missing guard")
	}
	// Only invalid synthetic targets can reach here, even with a broken guard.
	if Perform(t.Context(), "close_emulator", nil) == nil || RequestNotifications(t.Context()) == nil {
		t.Fatal("unexpected host action")
	}
	if err := Notify(t.Context(), "test"); err != nil {
		t.Fatal(err)
	}
	PreventSleep(t.Context(), true)()
}
