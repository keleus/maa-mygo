package plan

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

// The same private overlays are loaded by the macOS client. Only declarations
// are appended for verification. No probe is executed by this package.
func (v *Verification) recruitProbes(slot int) []string {
	if v.probes == nil {
		v.probes = make(map[string]any)
	}
	y, height := 300, 144
	if slot >= 2 {
		y, height = 444, 276
	}
	roi := []int{slot % 2 * 640, y, 640, height}
	var names []string
	for _, s := range []struct {
		state string
		probe map[string]any
	}{
		{"Running", map[string]any{"baseTask": "RecruitNow", "roi": roi}},
		{"Empty", map[string]any{"baseTask": "StartRecruit", "roi": roi}},
		{"Done", map[string]any{"baseTask": "RecruitFinish", "template": "RecruitFinish.png", "roi": roi}},
		{"Locked", map[string]any{"algorithm": "OcrDetect", "roi": roi, "text": []string{"办公室", "辦公室", "Office", "事務室", "사무실"}}},
		{"Unknown", map[string]any{"algorithm": "JustReturn"}},
	} {
		name := fmt.Sprintf("MaaMacRecruitSlot%d%s", slot, s.state)
		s.probe["action"], s.probe["postDelay"], s.probe["next"] = "DoNothing", 0, []string{}
		v.probes[name] = s.probe
		names = append(names, name)
	}
	return names
}

func hasDorm(v any) bool {
	switch a := v.(type) {
	case []string:
		return slices.Contains(a, "Dorm")
	case []any:
		return slices.Contains(a, "Dorm")
	}
	return false
}

func (v *Verification) dormProbes() {
	if v.probes == nil {
		v.probes = make(map[string]any)
	}
	v.probes["MaaMacRestVisible"] = map[string]any{"baseTask": "InfrastEnterOperList", "action": "DoNothing", "next": []string{}, "postDelay": 0}
	v.probes["MaaMacRestDetails"] = map[string]any{"baseTask": "InfrastStationedInfo", "next": []string{"MaaMacRestVisible"}}
	v.probes["MaaMacRestBack"] = map[string]any{"baseTask": "ReturnButton", "next": []string{}, "onErrorNext": []string{}, "postDelay": 1200}
	v.probes["MaaMacRestMore"] = map[string]any{"algorithm": "JustReturn", "action": "Swipe", "specificRect": []int{1010, 350, 2, 2}, "rectMove": []int{710, 350, 2, 2}, "specialParams": []int{600}, "postDelay": 900}
	v.probes["MaaMacRestBottom"] = map[string]any{"algorithm": "JustReturn", "action": "Swipe", "specificRect": []int{1050, 558, 2, 2}, "rectMove": []int{1050, 220, 2, 2}, "specialParams": []int{500}, "postDelay": 1000}
}

// Overlay stages extra probes outside the immutable selected runtime layers.
// On success the caller owns removal of the nonempty directory, if any.
func (v Verification) Overlay(home string) (string, error) {
	if len(v.probes) == 0 {
		return "", nil
	}
	data, err := json.Marshal(v.probes)
	if err != nil {
		return "", err
	}
	root, err := os.MkdirTemp(home, ".verify-*")
	if err != nil {
		return "", err
	}
	dir := filepath.Join(root, "resource", "tasks")
	if err = os.MkdirAll(dir, 0700); err == nil {
		err = os.WriteFile(filepath.Join(dir, "tasks.json"), data, 0600)
	}
	if err != nil {
		os.RemoveAll(root)
		return "", err
	}
	return root, nil
}
