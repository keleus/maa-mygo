package shift

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func clockTime(hour, minute, second int) time.Time {
	return time.Date(2026, 12, 29, hour, minute, second, 0, time.Local)
}

func writeFixture(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSelectCrossDayDayEndLegacyAndBoundaries(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "schedule.json")
	writeFixture(t, path, []byte(`{
		"title": "三班倒",
		"plans": [
			{"name": "夜班", "period": [["23:30", "06:59"]]},
			{"name": "早班", "period": [["7:0", "15:59:00"], ["21:5:3", "22:0:0"]]},
			{"name": "晚班", "period": [["16:00", "21:05"], ["22:01", "24:00"]]}
		]
	}`))

	cases := []struct {
		name string
		at   time.Time
		want int
		err  error
	}{
		{"night start", clockTime(23, 30, 0), 0, nil},
		{"night midnight", clockTime(0, 0, 0), 0, nil},
		{"night end inclusive second", clockTime(6, 59, 59), 0, nil},
		{"legacy unpadded start", clockTime(7, 0, 0), 1, nil},
		{"legacy whole end minute", clockTime(15, 59, 59), 1, nil},
		{"evening start", clockTime(16, 0, 0), 2, nil},
		{"21:05 covered by evening not 21:05:03", clockTime(21, 5, 59), 2, nil},
		{"21:06 covered by legacy second start", clockTime(21, 6, 0), 1, nil},
		{"22:00 covered by legacy 22:0:0", clockTime(22, 0, 59), 1, nil},
		{"22:01 evening second period", clockTime(22, 1, 0), 2, nil},
		{"23:29 evening before night", clockTime(23, 29, 59), 2, nil},
		{"23:30 first matching plan wins over 24:00", clockTime(23, 30, 0), 0, nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Select(path, tc.at)
			if tc.err != nil {
				if !errors.Is(err, tc.err) {
					t.Fatalf("got err %v, want %v", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("Select(%s) = %d, want %d", tc.at.Format("15:04:05"), got, tc.want)
			}
		})
	}

	// 24:00 as start normalizes to 00:00, and 24:00 as end covers 23:59:59.
	fullPath := filepath.Join(dir, "full-day.json")
	writeFixture(t, fullPath, []byte(`{"plans":[{"period":[["24:00","24:00"]]}]}`))
	for _, at := range []time.Time{clockTime(0, 0, 0), clockTime(12, 34, 56), clockTime(23, 59, 59)} {
		got, err := Select(fullPath, at)
		if err != nil || got != 0 {
			t.Fatalf("full-day Select(%s) = (%d, %v), want (0, nil)", at.Format("15:04:05"), got, err)
		}
	}

	// Uncovered gap returns ErrNoMatchingPlan.
	gapPath := filepath.Join(dir, "gap.json")
	writeFixture(t, gapPath, []byte(`{"plans":[{"period":[["08:00","12:00"]]}]}`))
	if got, err := Select(gapPath, clockTime(12, 1, 0)); !errors.Is(err, ErrNoMatchingPlan) || got != -1 {
		t.Fatalf("gap Select = (%d, %v), want (-1, ErrNoMatchingPlan)", got, err)
	}

	// Read-only Select tolerates broken individual period entries just like Rust Shift::read.
	tolerantPath := filepath.Join(dir, "tolerant.json")
	writeFixture(t, tolerantPath, []byte(`{"plans":[null,{"period":[["bad","12:00"],["10:00","11:00"]]}]}`))
	if got, err := Select(tolerantPath, clockTime(10, 30, 0)); err != nil || got != 1 {
		t.Fatalf("tolerant Select = (%d, %v), want (1, nil)", got, err)
	}
}

func TestSelectErrors(t *testing.T) {
	dir := t.TempDir()
	if _, err := Select("", clockTime(12, 0, 0)); err == nil {
		t.Fatal("expected error for empty path")
	}
	if _, err := Select(filepath.Join(dir, "missing.json"), clockTime(12, 0, 0)); err == nil {
		t.Fatal("expected error for missing file")
	}
	if _, err := Select(dir, clockTime(12, 0, 0)); err == nil {
		t.Fatal("expected error for directory path")
	}
	for name, content := range map[string]string{
		"bad.json":         "not JSON",
		"empty-plans.json": `{"plans":[]}`,
		"no-plans.json":    `{"title":"无方案"}`,
		"trailing.json":    `{"plans":[{"period":[["00:00","24:00"]]}]} trailing`,
	} {
		p := filepath.Join(dir, name)
		writeFixture(t, p, []byte(content))
		if _, err := Select(p, clockTime(12, 0, 0)); err == nil {
			t.Fatalf("%s: expected error", name)
		}
	}

	oversize := filepath.Join(dir, "oversize.json")
	f, err := os.Create(oversize)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(MaxFileSize + 1); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()
	if _, err := Select(oversize, clockTime(12, 0, 0)); err == nil {
		t.Fatal("expected error for >32MB file")
	}
}

func TestParseTimeAndLabels(t *testing.T) {
	for _, invalid := range []string{
		"",
		"   ",
		"25:00",
		"24:01",
		"24:00:00",
		"12:60",
		"12:34:60",
		"18:2",
		"12:34:5",
		"-1:00",
		"+1:00",
		"007:00",
		":00",
		"08:00:",
		"00:00:00:00",
	} {
		if _, ok := ParseTime(invalid, true); ok {
			t.Fatalf("ParseTime(%q, true) unexpectedly succeeded", invalid)
		}
		if _, ok := ParseTime(invalid, false); ok {
			t.Fatalf("ParseTime(%q, false) unexpectedly succeeded", invalid)
		}
	}

	dayEnd, ok := ParseTime(" 24:00 ", true)
	if !ok || !dayEnd.IsDayEnd() || dayEnd.String() != "24:00" {
		t.Fatalf("unexpected dayEnd: %+v ok=%v", dayEnd, ok)
	}
	h, m, s := dayEnd.Clock()
	if h != 23 || m != 59 || s != 0 {
		t.Fatalf("dayEnd.Clock() = %d:%d:%d, want 23:59:0", h, m, s)
	}
	dayStart, ok := ParseTime("24:00", false)
	if !ok || dayStart.IsDayEnd() || dayStart.String() != "00:00" {
		t.Fatalf("unexpected dayStart: %+v ok=%v", dayStart, ok)
	}
	singleHour, ok := ParseTime("7:05", false)
	if !ok || singleHour.String() != "07:05" {
		t.Fatalf("ParseTime(7:05) = %+v ok=%v", singleHour, ok)
	}
	withSec, ok := ParseTime("16:00:10", false)
	if !ok || !withSec.HasSeconds() || withSec.String() != "16:00:10" {
		t.Fatalf("ParseTime(16:00:10) = %+v ok=%v", withSec, ok)
	}

	nightStart, _ := ParseTime("23:30", false)
	nightEnd, _ := ParseTime("06:59", true)
	dayEndStart, _ := ParseTime("12:00", false)
	plan := Plan{
		Name: "夜班",
		Periods: []Period{
			{nightStart, nightEnd},
			{dayEndStart, dayEnd},
		},
	}
	wantLabel := "夜班  23:30–次日 06:59  12:00–24:00"
	if got := plan.Label(); got != wantLabel {
		t.Fatalf("Label() = %q, want %q", got, wantLabel)
	}
}

func TestC10UnknownBytesPreservationAndMinimalDiff(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	path := filepath.Join(home, "custom_infrast", "本地.json")
	original := strings.ReplaceAll(`{
    "title" : "夜间 22:15", "fraction": 0.20000000000000001,
    "big_int": 9007199254740993, "escaped": "\u4e2d\u6587\/keep",
    "plans" : [
        { "rooms" : { "period" : [ [ "22:15", "06:00" ] ], "power": [{"operators":["甲","乙"]}] },
          "period" : [ [ "22:15", "06:00" ], ["8:00","10:00"] ],
          "extra_unknown": { "z": 1, "a": [true, null, -0.0, 1e+100] } },
        {"period": null}, { }, {"name": "还未排班"}
    ],
    "trailing_unknown": "keep me verbatim"
}`, "\n", "\r\n")

	writeFixture(t, path, []byte(original))
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}

	draft, err := OpenManaged(home, path, path)
	if err != nil {
		t.Fatal(err)
	}
	if draft.CopyOnly {
		t.Fatal("expected managed copy to be editable in place")
	}
	if dirty, err := draft.Dirty(); err != nil || dirty {
		t.Fatalf("fresh draft Dirty() = (%v, %v), want (false, nil)", dirty, err)
	}

	// Edit a single endpoint; every other byte (including rooms.period, title "22:15",
	// legacy "8:00", CRLF, float literal, key order, unicode escapes) must remain untouched.
	newTime, ok := ParseTime("23:15", false)
	if !ok {
		t.Fatal("ParseTime failed")
	}
	if err := draft.Set(0, 0, 0, newTime, false); err != nil {
		t.Fatal(err)
	}
	if dirty, err := draft.Dirty(); err != nil || !dirty {
		t.Fatalf("edited draft Dirty() = (%v, %v), want (true, nil)", dirty, err)
	}
	if err := draft.Save(); err != nil {
		t.Fatal(err)
	}

	gotBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	expected := strings.Replace(original, `"22:15", "06:00" ],`, `"23:15", "06:00" ],`, 1)
	if string(gotBytes) != expected {
		t.Fatalf("single-edit output mismatch:\ngot:\n%s\nwant:\n%s", gotBytes, expected)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Fatalf("permissions = %o, want 640", info.Mode().Perm())
	}

	// Now remove a row from plan 0 and add rows to null, empty, and missing-period plans.
	reopened, err := OpenManaged(home, path, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := reopened.Remove(0, 0); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		if err := reopened.Add(i); err != nil {
			t.Fatal(err)
		}
	}
	if err := reopened.Save(); err != nil {
		t.Fatal(err)
	}

	finalRaw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Unknown bytes must still survive verbatim in the raw file.
	for _, needle := range []string{
		`"fraction": 0.20000000000000001`,
		`"big_int": 9007199254740993`,
		`"escaped": "\u4e2d\u6587\/keep"`,
		`"extra_unknown": { "z": 1, "a": [true, null, -0.0, 1e+100] }`,
		`"trailing_unknown": "keep me verbatim"`,
		`"rooms" : { "period" : [ [ "22:15", "06:00" ] ]`,
		"\r\n",
	} {
		if !strings.Contains(string(finalRaw), needle) {
			t.Fatalf("unknown bytes %q lost after structural period edit:\n%s", needle, finalRaw)
		}
	}

	var parsed map[string]any
	if err := json.Unmarshal(finalRaw, &parsed); err != nil {
		t.Fatalf("output is not valid JSON: %v", err)
	}
	plans := parsed["plans"].([]any)
	checkPeriod := func(idx int, wantJSON string) {
		t.Helper()
		raw, err := json.Marshal(plans[idx].(map[string]any)["period"])
		if err != nil {
			t.Fatal(err)
		}
		if string(raw) != wantJSON {
			t.Fatalf("plan[%d].period = %s, want %s", idx, raw, wantJSON)
		}
	}
	checkPeriod(0, `[["08:00","10:00"]]`)
	checkPeriod(1, `[["06:00","11:59"]]`)
	checkPeriod(2, `[["12:00","17:59"]]`)
	checkPeriod(3, `[["18:00","23:59"]]`)
	if plans[3].(map[string]any)["name"] != "还未排班" {
		t.Fatalf("plan[3].name altered: %v", plans[3])
	}
}

func TestLinkedEditAndOffsetEveryMinuteRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rotate.json")
	original := `{"plans":[
		{"period":[["00:00","06:59"],["21:00","24:00"]]},
		{"period":[["7:00","20:59"]]},
		{"period":[["00:00","24:00"]]},
		{"period":[["22:05","04:14"]]}
	]}`
	writeFixture(t, path, []byte(original))

	before, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	draft, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}

	for _, minutes := range []int{-1441, -60, -15, 1, 15, 60, 117, 1440, 1501} {
		delta := time.Duration(minutes) * time.Minute
		draft.Offset(delta)
		rendered, err := draft.Render()
		if err != nil {
			t.Fatalf("Render(%d min): %v", minutes, err)
		}
		doc, err := scanDocument(rendered)
		if err != nil {
			t.Fatalf("scanDocument(%d min): %v", minutes, err)
		}
		after, err := buildTable(doc, path, "", false)
		if err != nil {
			t.Fatalf("buildTable(%d min): %v", minutes, err)
		}
		for pi := range before.Plans {
			for minute := 0; minute < 1440; minute++ {
				at := clockTime(minute/60, minute%60, 59)
				shifted := at.Add(delta)
				if before.Plans[pi].Covers(at) != after.Plans[pi].Covers(shifted) {
					t.Fatalf("plan %d offset %d min mismatch at %s -> %s (%s)",
						pi, minutes, at.Format("15:04"), shifted.Format("15:04"), after.Plans[pi].Label())
				}
			}
		}
		draft.Offset(-delta)
		back, err := draft.Render()
		if err != nil {
			t.Fatal(err)
		}
		// Exact byte-for-byte restoration including "24:00" and legacy "7:00".
		if string(back) != original {
			t.Fatalf("round-trip mismatch after %d min:\ngot:  %s\nwant: %s", minutes, back, original)
		}
	}

	// Linked edit across midnight preserving seconds and non-period fields.
	linkedPath := filepath.Join(dir, "linked.json")
	linkedSrc := `{"title":"夜班","plans":[{"period":[["23:30","04:44"],["12:00","15:59"]],"rooms":{"power":[{"operators":["甲","乙"]}]}},{"name":"日班","period":[["04:45","11:59"],["16:00:10","23:29:30"]]},{"name":"备用","drones":{"enable":false}}],"custom":{"keep":42}}`
	writeFixture(t, linkedPath, []byte(linkedSrc))
	ld, err := Open(linkedPath)
	if err != nil {
		t.Fatal(err)
	}
	t0030, _ := ParseTime("00:30", false)
	if err := ld.Set(0, 0, 0, t0030, true); err != nil {
		t.Fatal(err)
	}
	// Source untouched before Save.
	onDisk, _ := os.ReadFile(linkedPath)
	if string(onDisk) != linkedSrc {
		t.Fatal("source mutated before Save")
	}
	if err := ld.Save(); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(linkedPath)
	want := `{"title":"夜班","plans":[{"period":[["00:30","05:44"],["13:00","16:59"]],"rooms":{"power":[{"operators":["甲","乙"]}]}},{"name":"日班","period":[["05:45","12:59"],["17:00:10","00:29:30"]]},{"name":"备用","drones":{"enable":false}}],"custom":{"keep":42}}`
	if string(got) != want {
		t.Fatalf("linked save mismatch:\ngot:  %s\nwant: %s", got, want)
	}
	// Shift back via second-precision endpoint on the same Draft (tests d.original update after Save).
	t232930, _ := ParseTime("23:29:30", true)
	if err := ld.Set(1, 1, 1, t232930, true); err != nil {
		t.Fatal(err)
	}
	if err := ld.Save(); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(linkedPath)
	if string(got) != linkedSrc {
		t.Fatalf("second linked save mismatch:\ngot:  %s\nwant: %s", got, linkedSrc)
	}
}

func TestExternalModificationReadOnlyAndNoClobber(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "shift.json")
	writeFixture(t, path, []byte(`{"plans":[{"period":[["05:00","06:59"]]}]}`))

	// 1. Same-length external modification rejected.
	draft, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	draft.Offset(15 * time.Minute)
	externalSameLen := []byte(`{"plans":[{"period":[["09:00","10:59"]]}]}`)
	writeFixture(t, path, externalSameLen)
	if err := draft.Save(); !errors.Is(err, ErrExternallyModified) {
		t.Fatalf("Save after same-length external edit = %v, want ErrExternallyModified", err)
	}
	got, _ := os.ReadFile(path)
	if !bytes.Equal(got, externalSameLen) {
		t.Fatalf("external file was overwritten: %s", got)
	}

	// 2. Different-length external modification rejected; SaveCopy still succeeds.
	externalDiffLen := []byte(`{"plans":[{"name":"外部修改","period":[["09:00","10:59"]]}]}`)
	writeFixture(t, path, externalDiffLen)
	if err := draft.Save(); !errors.Is(err, ErrExternallyModified) {
		t.Fatalf("Save after diff-length external edit = %v, want ErrExternallyModified", err)
	}
	copyDest := filepath.Join(dir, "copy.json")
	if err := draft.SaveCopy(copyDest); err != nil {
		t.Fatalf("SaveCopy failed: %v", err)
	}
	// SaveCopy must refuse to clobber an existing file.
	if err := draft.SaveCopy(copyDest); !errors.Is(err, os.ErrExist) {
		t.Fatalf("SaveCopy onto existing file = %v, want os.ErrExist", err)
	}

	// 3. External deletion rejected.
	delPath := filepath.Join(dir, "deleted.json")
	writeFixture(t, delPath, []byte(`{"plans":[{"period":[["05:00","06:59"]]}]}`))
	delDraft, err := Open(delPath)
	if err != nil {
		t.Fatal(err)
	}
	delDraft.Offset(10 * time.Minute)
	if err := os.Remove(delPath); err != nil {
		t.Fatal(err)
	}
	if err := delDraft.Save(); !errors.Is(err, ErrExternallyModified) {
		t.Fatalf("Save after delete = %v, want ErrExternallyModified", err)
	}

	// 4. External replacement with symlink pointing to identical content rejected.
	swapPath := filepath.Join(dir, "swap.json")
	otherPath := filepath.Join(dir, "other.json")
	raw := []byte(`{"plans":[{"period":[["05:00","06:59"]]}]}`)
	writeFixture(t, swapPath, raw)
	writeFixture(t, otherPath, raw)
	swapDraft, err := Open(swapPath)
	if err != nil {
		t.Fatal(err)
	}
	swapDraft.Offset(10 * time.Minute)
	if err := os.Remove(swapPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(otherPath, swapPath); err != nil {
		t.Fatal(err)
	}
	if err := swapDraft.Save(); !errors.Is(err, ErrExternallyModified) {
		t.Fatalf("Save after symlink swap = %v, want ErrExternallyModified", err)
	}

	// 5. Read-only file rejected with ErrReadOnly.
	roPath := filepath.Join(dir, "readonly.json")
	writeFixture(t, roPath, raw)
	roDraft, err := Open(roPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(roPath, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(roPath, 0o644) })
	roDraft.Offset(10 * time.Minute)
	if err := roDraft.Save(); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("Save on readonly file = %v, want ErrReadOnly", err)
	}
}

func TestOpenRejectsMalformedDocumentsAndPeriods(t *testing.T) {
	dir := t.TempDir()
	cases := map[string]string{
		"not-json":         `not JSON`,
		"empty-plans":      `{"plans":[]}`,
		"null-plan":        `{"plans":[null]}`,
		"short-pair":       `{"plans":[{"period":[["12:00"]]}]}`,
		"long-pair":        `{"plans":[{"period":[["12:00","13:00","other"]]}]}`,
		"bad-time":         `{"plans":[{"period":[["oops","12:00"]]}]}`,
		"out-of-range":     `{"plans":[{"period":[["23:00","25:00"]]}]}`,
		"string-period":    `{"plans":[{"period":"12:00"}]}`,
		"dup-plans":        `{"plans":[{"period":[]}],"plans":[{"period":[]}]}`,
		"lone-surrogate":   `{"title":"\ud800","plans":[{"period":[]}]}`,
		"trailing-comma":   `{"plans":[{"period":[["08:00","12:00"],]}]}`,
		"trailing-garbage": `{"plans":[{"period":[]}]} 123`,
	}
	for name, content := range cases {
		p := filepath.Join(dir, name+".json")
		writeFixture(t, p, []byte(content))
		if _, err := Open(p); err == nil {
			t.Fatalf("%s: Open unexpectedly succeeded", name)
		}
	}
}

func TestManagedCopiesSymlinksUntitledTitleAndSharedWith(t *testing.T) {
	home := t.TempDir()

	// Builtin and external files are CopyOnly.
	layer1 := filepath.Join(home, "layer1")
	layer2 := filepath.Join(home, "layer2")
	writeFixture(t, filepath.Join(layer1, "resource", "custom_infrast", "base.json"),
		[]byte(`{"title":"旧版","plans":[{"name":"早"}]}`))
	writeFixture(t, filepath.Join(layer2, "resource", "custom_infrast", "base.json"),
		[]byte(`{"title":"排班/测试","plans":[{"name":"早","rooms":{}},{"name":"晚"}]}`))

	resolved, err := ResolvePath([]string{layer1, layer2}, "builtin://base.json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(resolved, layer2) {
		t.Fatalf("ResolvePath picked %s, want layer2", resolved)
	}
	for _, bad := range []string{"", "builtin://", "builtin://../base.json", "builtin://a/base.json", "builtin://base.txt", "builtin://missing.json"} {
		if _, err := ResolvePath([]string{layer1, layer2}, bad); err == nil {
			t.Fatalf("ResolvePath(%q) unexpectedly succeeded", bad)
		}
	}

	builtinDraft, err := OpenManaged(home, "builtin://base.json", resolved)
	if err != nil {
		t.Fatal(err)
	}
	if !builtinDraft.CopyOnly || builtinDraft.HasPeriods() {
		t.Fatalf("unexpected builtinDraft state: CopyOnly=%v HasPeriods=%v", builtinDraft.CopyOnly, builtinDraft.HasPeriods())
	}
	if err := builtinDraft.Save(); !errors.Is(err, ErrCopyOnly) {
		t.Fatalf("builtin Save = %v, want ErrCopyOnly", err)
	}
	if err := builtinDraft.Add(0); err != nil {
		t.Fatal(err)
	}
	if err := builtinDraft.Add(1); err != nil {
		t.Fatal(err)
	}
	builtinDraft.Offset(-30 * time.Minute)
	copyPath, err := builtinDraft.SaveManagedCopy(home)
	if err != nil {
		t.Fatal(err)
	}
	if !IsCopy(home, copyPath) {
		t.Fatalf("expected IsCopy(%q) == true", copyPath)
	}
	if !strings.HasPrefix(filepath.Base(copyPath), "排班测试-") {
		t.Fatalf("unexpected sanitized filename: %s", filepath.Base(copyPath))
	}
	copyDraft, err := OpenManaged(home, copyPath, copyPath)
	if err != nil {
		t.Fatal(err)
	}
	if copyDraft.CopyOnly {
		t.Fatal("managed copy should not be CopyOnly")
	}
	if copyDraft.Table.Plans[0].Periods[0][0].String() != "23:30" || copyDraft.Table.Plans[1].Periods[0][1].String() != "23:29" {
		t.Fatalf("unexpected copied periods: %+v", copyDraft.Table.Plans)
	}

	// SharedWith detects same key and canonical alias, ignores builtin://.
	if !copyDraft.SharedWith([]string{"builtin://base.json", copyPath}) {
		t.Fatal("SharedWith missed direct key match")
	}
	alias := filepath.Join(home, "alias.json")
	if err := os.Symlink(copyPath, alias); err != nil {
		t.Fatal(err)
	}
	if !copyDraft.SharedWith([]string{alias}) {
		t.Fatal("SharedWith missed canonical symlink match")
	}
	if copyDraft.SharedWith([]string{"builtin://base.json"}) {
		t.Fatal("SharedWith false positive on builtin://")
	}

	// Symlink inside custom_infrast is treated as CopyOnly and imported as regular file.
	outside := filepath.Join(home, "outside.json")
	outsideContent := []byte("{\n  \"title\": \"\",\n  \"plans\": [{\"period\": [[\"22:00\", \"06:00\"]]}]\n}")
	writeFixture(t, outside, outsideContent)
	linkInDir := filepath.Join(home, "custom_infrast", "夜班-轮换.json")
	if err := os.Symlink(outside, linkInDir); err != nil {
		t.Fatal(err)
	}
	if IsCopy(home, linkInDir) {
		t.Fatal("symlink inside custom_infrast must not be treated as managed copy")
	}
	linkDraft, err := OpenManaged(home, linkInDir, linkInDir)
	if err != nil {
		t.Fatal(err)
	}
	if !linkDraft.CopyOnly {
		t.Fatal("symlink draft must be CopyOnly")
	}
	imported1, err := linkDraft.CopyOriginalToManaged(home)
	if err != nil {
		t.Fatal(err)
	}
	importedBytes, _ := os.ReadFile(imported1)
	if !bytes.Equal(importedBytes, outsideContent) {
		t.Fatal("imported copy did not preserve original bytes verbatim")
	}

	// Repeated copies of an untitled table keep readable title without accumulating UUID suffixes.
	cur := imported1
	for i := 0; i < 2; i++ {
		d, err := OpenManaged(home, cur, cur)
		if err != nil {
			t.Fatal(err)
		}
		if d.Table.Title != "夜班-轮换" {
			t.Fatalf("iteration %d: title = %q, want 夜班-轮换", i, d.Table.Title)
		}
		cur, err = d.SaveManagedCopy(home)
		if err != nil {
			t.Fatal(err)
		}
	}

	// Refuses SaveManagedCopy when custom_infrast itself is a symlink.
	badHome := t.TempDir()
	realDir := filepath.Join(badHome, "elsewhere")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realDir, filepath.Join(badHome, "custom_infrast")); err != nil {
		t.Fatal(err)
	}
	if _, err := copyDraft.SaveManagedCopy(badHome); err == nil {
		t.Fatal("expected error when custom_infrast is a symlink")
	}
}

func TestDraftAddRemoveAndBounds(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bounds.json")
	writeFixture(t, path, []byte(`{"plans":[{"period":[["23:00","23:59"]]}]}`))
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Add(0); err != nil {
		t.Fatal(err)
	}
	// Continuing after 23:59 wraps cleanly to 00:00..00:59.
	if got := d.Table.Plans[0].Periods[1]; got[0].String() != "00:00" || got[1].String() != "00:59" {
		t.Fatalf("wrapped Add period = %v, want 00:00..00:59", got)
	}
	// Removing all periods writes "period": [] (not null).
	if err := d.Remove(0, 1); err != nil {
		t.Fatal(err)
	}
	if err := d.Remove(0, 0); err != nil {
		t.Fatal(err)
	}
	rendered, err := d.Render()
	if err != nil {
		t.Fatal(err)
	}
	if string(rendered) != `{"plans":[{"period":[]}]}` {
		t.Fatalf("empty period render = %s", rendered)
	}

	// Out-of-bounds checks.
	if err := d.Add(-1); err == nil {
		t.Fatal("expected error for negative planIdx")
	}
	if err := d.Add(1); err == nil {
		t.Fatal("expected error for out-of-range planIdx")
	}
	if err := d.Remove(0, 0); err == nil {
		t.Fatal("expected error for empty periods Remove")
	}
	t0, _ := ParseTime("08:00", false)
	if err := d.Set(0, 0, 0, t0, false); err == nil {
		t.Fatal("expected error for out-of-range Set")
	}
	if err := d.Add(0); err != nil {
		t.Fatal(err)
	}
	if err := d.Set(0, 0, 2, t0, false); err == nil {
		t.Fatal("expected error for invalid side")
	}
}

func TestEscapedJSONSurrogatesMultilineInsertAndNoOpSave(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pretty.json")
	original := "{\r\n  \"title\": \"表情 \\ud83d\\ude00\",\r\n  \"pl\\u0061ns\": [\r\n    {\r\n      \"name\": \"早班\"\r\n    },\r\n    {\r\n      \"peri\\u006fd\": [[\"\\u00308:00\", \"12:00\"]]\r\n    }\r\n  ]\r\n}\r\n"
	writeFixture(t, path, []byte(original))

	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if d.Table.Title != "表情 😀" {
		t.Fatalf("Title = %q, want 表情 😀", d.Table.Title)
	}
	// Saving without changes leaves exact bytes untouched.
	if err := d.Save(); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	if string(raw) != original {
		t.Fatal("no-op Save altered bytes")
	}

	// Add period to pretty-printed plan 0; plan 1's escaped time remains untouched.
	if err := d.Add(0); err != nil {
		t.Fatal(err)
	}
	if err := d.Save(); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	want := "{\r\n  \"title\": \"表情 \\ud83d\\ude00\",\r\n  \"pl\\u0061ns\": [\r\n    {\r\n      \"period\": [[\"00:00\",\"11:59\"]],\r\n      \"name\": \"早班\"\r\n    },\r\n    {\r\n      \"peri\\u006fd\": [[\"\\u00308:00\", \"12:00\"]]\r\n    }\r\n  ]\r\n}\r\n"
	if string(got) != want {
		t.Fatalf("multiline insert mismatch:\ngot:\n%q\nwant:\n%q", got, want)
	}

	// Non-minute delta turns Minute into Second, while zero delta preserves DayEnd.
	dayEnd := DayEndTime()
	if shifted := dayEnd.Shifted(24 * time.Hour); !shifted.IsDayEnd() || shifted.String() != "24:00" {
		t.Fatalf("DayEnd + 24h = %+v, want DayEnd", shifted)
	}
	m, _ := MinuteTime(8, 0)
	if shifted := m.Shifted(15 * time.Second); !shifted.HasSeconds() || shifted.String() != "08:00:15" {
		t.Fatalf("08:00 + 15s = %+v, want 08:00:15", shifted)
	}

	// Invalid UTF-8 bytes rejected on both Select and Open.
	badUTF8 := filepath.Join(dir, "bad-utf8.json")
	writeFixture(t, badUTF8, []byte{0xff, 0xfe, '{', '}'})
	if _, err := Select(badUTF8, clockTime(12, 0, 0)); err == nil {
		t.Fatal("Select accepted invalid UTF-8")
	}
	if _, err := Open(badUTF8); err == nil {
		t.Fatal("Open accepted invalid UTF-8")
	}
}

func TestFillDayGaps(t *testing.T) {
	assertFullCoverage := func(t *testing.T, tbl *Table) {
		t.Helper()
		for m := 0; m < 1440; m++ {
			matches := 0
			for _, p := range tbl.Plans {
				if p.CoversClock(m/60, m%60) {
					matches++
				}
			}
			if matches != 1 {
				t.Fatalf("minute %02d:%02d covered by %d plans, want 1", m/60, m%60, matches)
			}
		}
	}

	dir := t.TempDir()

	// 1. Classic narrow 2-hour windows (e.g. yituliu 3-shift schedule).
	path := filepath.Join(dir, "yituliu.json")
	raw := `{"title":"243三换","plans":[
		{"name":"A班","period":[["08:00","10:00"]],"rooms":{"Mfg":[{"operators":["干员A"]}]}},
		{"name":"B班","period":[["14:00","16:00"]]},
		{"name":"C班","period":[["20:00","22:00"]]}
	]}`
	writeFixture(t, path, []byte(raw))
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.FillDayGaps(); err != nil {
		t.Fatal(err)
	}
	want := [][2]string{{"08:00", "13:59"}, {"14:00", "19:59"}, {"20:00", "07:59"}}
	for i, w := range want {
		got := d.Table.Plans[i].Periods[0]
		if got[0].String() != w[0] || got[1].String() != w[1] {
			t.Fatalf("plan %d = %s..%s, want %s..%s", i, got[0], got[1], w[0], w[1])
		}
	}
	assertFullCoverage(t, &d.Table)
	rendered, err := d.Render()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rendered), "干员A") || !strings.Contains(string(rendered), `"19:59"`) {
		t.Fatalf("unexpected rendered JSON: %s", rendered)
	}
	// Idempotent on an already seamless table.
	if err := d.FillDayGaps(); err != nil {
		t.Fatal(err)
	}
	rendered2, err := d.Render()
	if err != nil || string(rendered2) != string(rendered) {
		t.Fatalf("second FillDayGaps was not idempotent: %v", err)
	}

	// 2. Unsorted plans + overlapping periods + multi-period plan + unscheduled plan.
	path2 := filepath.Join(dir, "mixed.json")
	raw2 := `{"title":"混合","plans":[
		{"name":"夜","period":[["20:00","09:30"]]},
		{"name":"早午","period":[["08:00","15:00"],["18:00","18:30"]]},
		{"name":"中","period":[["14:00","16:00"]]},
		{"name":"备用"}
	]}`
	writeFixture(t, path2, []byte(raw2))
	d2, err := Open(path2)
	if err != nil {
		t.Fatal(err)
	}
	if err := d2.FillDayGaps(); err != nil {
		t.Fatal(err)
	}
	if got := d2.Table.Plans[0].Periods[0]; got[0].String() != "20:00" || got[1].String() != "07:59" {
		t.Fatalf("plan 0 = %v", got)
	}
	if got := d2.Table.Plans[1].Periods[0]; got[0].String() != "08:00" || got[1].String() != "13:59" {
		t.Fatalf("plan 1[0] = %v", got)
	}
	if got := d2.Table.Plans[2].Periods[0]; got[0].String() != "14:00" || got[1].String() != "17:59" {
		t.Fatalf("plan 2 = %v", got)
	}
	if got := d2.Table.Plans[1].Periods[1]; got[0].String() != "18:00" || got[1].String() != "19:59" {
		t.Fatalf("plan 1[1] = %v", got)
	}
	if len(d2.Table.Plans[3].Periods) != 0 {
		t.Fatalf("empty plan should remain empty: %v", d2.Table.Plans[3].Periods)
	}
	assertFullCoverage(t, &d2.Table)

	// 3. Single plan, 24:00 preservation, and second-precision starts (including 23:59:30 & 08:00:30..08:00:45).
	t0800, _ := MinuteTime(8, 0)
	t1000, _ := MinuteTime(10, 0)
	dSingle := &Draft{Table: Table{Plans: []Plan{{Name: "单班", Periods: []Period{{t0800, t1000}}}}}}
	if err := dSingle.FillDayGaps(); err != nil {
		t.Fatal(err)
	}
	if got := dSingle.Table.Plans[0].Periods[0]; got[0].String() != "08:00" || got[1].String() != "07:59" {
		t.Fatalf("single plan = %v", got)
	}
	assertFullCoverage(t, &dSingle.Table)

	t0000, _ := MinuteTime(0, 0)
	dDayEnd := &Draft{Table: Table{Plans: []Plan{{Name: "全天", Periods: []Period{{t0000, DayEndTime()}}}}}}
	if err := dDayEnd.FillDayGaps(); err != nil {
		t.Fatal(err)
	}
	if !dDayEnd.Table.Plans[0].Periods[0][1].IsDayEnd() {
		t.Fatalf("24:00 sentinel was overwritten: %v", dDayEnd.Table.Plans[0].Periods[0][1])
	}

	t235930, _ := SecondTime(23, 59, 30)
	t080030, _ := SecondTime(8, 0, 30)
	t080045, _ := SecondTime(8, 0, 45)
	dSec := &Draft{Table: Table{Plans: []Plan{
		{Name: "跨零秒", Periods: []Period{{t235930, t0800}}},
		{Name: "同分秒", Periods: []Period{{t080030, t080045}}},
	}}}
	if err := dSec.FillDayGaps(); err != nil {
		t.Fatal(err)
	}
	assertFullCoverage(t, &dSec.Table)

	// 4. Empty table and duplicate start times fail atomically.
	dEmpty := &Draft{Table: Table{Plans: []Plan{{Name: "空"}}}}
	if err := dEmpty.FillDayGaps(); err == nil {
		t.Fatal("expected error on empty periods")
	}

	dDup := &Draft{Table: Table{Plans: []Plan{
		{Name: "A", Periods: []Period{{t0800, t1000}}},
		{Name: "B", Periods: []Period{{t0800, t1000}}},
	}}}
	if err := dDup.FillDayGaps(); err == nil {
		t.Fatal("expected error on duplicate start times")
	}
	if dDup.Table.Plans[0].Periods[0][1] != t1000 || dDup.Table.Plans[1].Periods[0][1] != t1000 {
		t.Fatal("duplicate start error mutated draft")
	}
}
