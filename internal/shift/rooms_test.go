package shift

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func draftWithRooms(t *testing.T, data string) *Draft {
	t.Helper()
	name := filepath.Join(t.TempDir(), "original.json")
	writeFixture(t, name, []byte(data))
	d, err := Open(name)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestStaffingPreservesUneditedBytes(t *testing.T) {
	input := strings.ReplaceAll(`{
    "title": "测试", "author": "排班人", "description": "保留说明",
    "plans": [
       {"name": "A", "description":"长班", "period" : [ [ "7:1", "24:00" ] ],
        "rooms": { "trading" : [
           { "operators" :  [ "甲", "乙" ], "product":"LMD", "skip": false, "autofill" : true, "extra":9007199254740993 },
           { "operators" :  [ "甲", "乙" ], "product":"LMD", "skip": false, "autofill" : true, "extra":9007199254740993 }
        ], "manufacture":[{"operators":[]}] }
       },
       {"name": "B", "rooms": {"power": [ { "operators" :  [ "甲", "乙" ] } ]}}
    ],
    "extra": {"operators" :  [ "甲", "乙" ], "value": 1.002e+300}
}
`, "\n", "\r\n")
	d := draftWithRooms(t, input)
	info := d.Staffing()
	if info.Author != "排班人" || info.Description != "保留说明" || len(info.Plans) != 2 || info.Plans[0].Description != "长班" || len(info.Plans[0].Rooms) != 3 {
		t.Fatalf("staffing metadata: %+v", info)
	}
	rooms := info.Plans[0].Rooms
	r := rooms[0]
	if r.Facility != "trading" || r.Product != "LMD" || r.Number != 1 || !r.CanSkip() || !r.CanAutofill() || !r.Autofill || r.Skip || !slices.Equal(r.Operators, []string{"甲", "乙"}) || rooms[1].Number != 2 || rooms[2].CanSkip() || rooms[2].CanAutofill() {
		t.Fatal(rooms)
	}
	if data, err := d.withRooms(rooms); err != nil || string(data) != input {
		t.Fatal("reading rooms changed original bytes", err)
	}
	r.Operators = []string{"丙", "甲", "复合\"名字"}
	r.Skip, r.Autofill = true, false
	path, err := d.Clone().SaveManagedCopy(t.TempDir(), r)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(input, `[ "甲", "乙" ]`, `["丙","甲","复合\"名字"]`, 1)
	want = strings.Replace(want, `"skip": false`, `"skip": true`, 1)
	want = strings.Replace(want, `"autofill" : true`, `"autofill" : false`, 1)
	if got, err := os.ReadFile(path); err != nil || string(got) != want {
		t.Fatalf("changed unrelated bytes: %v\n%s", err, got)
	}
	if got, err := os.ReadFile(d.Source()); err != nil || string(got) != input || !bytes.Equal(got, d.Original()) {
		t.Fatal("saved over original")
	}
	if _, err := draftWithRooms(t, input).SaveManagedCopy(t.TempDir(), r); err == nil {
		t.Fatal("accepted a room from another source")
	}
	if _, err := d.SaveManagedCopy(t.TempDir(), r, r); err == nil {
		t.Fatal("accepted overlapping room edits")
	}
}

func TestStaffingAndPeriodsShareOneSnapshot(t *testing.T) {
	d := draftWithRooms(t, `{"plans":[{"name":"早","rooms":{"trading":[{"operators":["甲"]}]}},{"name":"晚","rooms":{"power":[{"operators":["乙"]}]}}]}`)
	roster := d.Staffing()
	first, last := roster.Plans[0].Rooms[0], roster.Plans[1].Rooms[0]
	first.Operators, last.Operators = nil, []string{"丙", "丁"}
	first.Autofill = true // The key was not present, leave it absent.
	copy := d.Clone()
	if err := copy.Add(0); err != nil {
		t.Fatal(err)
	}
	path, err := copy.SaveManagedCopy(t.TempDir(), last, first)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if d.HasPeriods() || !saved.HasPeriods() || !slices.Equal(saved.Table.Plans[0].Periods, copy.Table.Plans[0].Periods) {
		t.Fatal("period insertion or isolation failed")
	}
	rows := saved.Staffing().Plans
	if len(rows[0].Rooms) != 1 || len(rows[0].Rooms[0].Operators) != 0 || rows[0].Rooms[0].CanAutofill() || !slices.Equal(rows[1].Rooms[0].Operators, last.Operators) {
		t.Fatal("room patch shifted after period insertion", rows)
	}
}

func TestStaffingLeavesAmbiguousAndExtendedRoomsReadOnly(t *testing.T) {
	input := `{"plans":[{"rooms":{"trading":[
          {"operators":null}, {"operators":["甲",null]}, {"operators":[{"name":"甲"}]},
          {"operators":["甲"],"operators":["乙"]}, {"operators":"甲"}, null,
          {"operators":["乙"],"autofill":null,"skip":"false"}]}}]}`
	d := draftWithRooms(t, input)
	rooms := d.Staffing().Plans[0].Rooms
	if len(rooms) != 1 || rooms[0].Number != 7 || rooms[0].CanSkip() || rooms[0].CanAutofill() {
		t.Fatalf("unsupported room layout treated as plain strings: %+v", rooms)
	}
	rooms[0].Operators = []string{"丙"}
	data, err := d.withRooms(rooms)
	want := strings.Replace(input, `["乙"],"autofill"`, `["丙"],"autofill"`, 1)
	if err != nil || string(data) != want {
		t.Fatal(string(data), err)
	}
}
