package rest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/plan"
	"github.com/keleus/maa-mygo/internal/vision"
)

func TestBuildPlanBatching(t *testing.T) {
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	check := func(waiting int, mins []int) (int, int, bool) {
		ts := make([]time.Time, len(mins))
		for i, m := range mins {
			ts[i] = now.Add(time.Duration(m) * time.Minute)
		}
		p, ok := BuildPlan("task-id", waiting, ts)
		if !ok {
			return 0, 0, false
		}
		return int(p.At.Sub(now) / time.Minute), p.Beds, true
	}

	cases := []struct {
		waiting  int
		mins     []int
		wantMin  int
		wantBeds int
		wantOK   bool
	}{
		{1, []int{30, 20}, 20, 1, true},
		{2, []int{20, 30, 55}, 30, 2, true},
		{5, []int{20, 30, 80, 81, 92}, 80, 3, true},
		{2, []int{0, 0, 10}, 0, 2, true},
		{1, []int{10, 10, 20}, 10, 2, true}, // simultaneous ties kept in Ready/Beds
		{1, nil, 0, 0, false},
		{0, []int{10}, 0, 0, false},
	}
	for _, tc := range cases {
		gotMin, gotBeds, ok := check(tc.waiting, tc.mins)
		if ok != tc.wantOK || (ok && (gotMin != tc.wantMin || gotBeds != tc.wantBeds)) {
			t.Fatalf("waiting=%d mins=%v: got (%d,%d,%v), want (%d,%d,%v)",
				tc.waiting, tc.mins, gotMin, gotBeds, ok, tc.wantMin, tc.wantBeds, tc.wantOK)
		}
	}
}

func TestPlanJSONSnakeCase(t *testing.T) {
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	p, ok := BuildPlan("00000000-0000-0000-0000-000000000000", 2, []time.Time{
		now.Add(10 * time.Minute),
		now.Add(20 * time.Minute),
		now.Add(30 * time.Minute),
		now.Add(40 * time.Minute),
		now.Add(50 * time.Minute),
	})
	if !ok {
		t.Fatal("expected plan")
	}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"task", "at", "waiting", "beds", "rooms", "ready", "last_rotation"} {
		if _, exists := obj[key]; !exists {
			t.Fatalf("missing snake_case json key %q in %s", key, raw)
		}
	}
	if obj["last_rotation"] != nil {
		t.Fatalf("expected null last_rotation, got %v", obj["last_rotation"])
	}
	rot := now.Add(5 * time.Minute)
	p.LastRotation = &rot
	raw2, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Plan
	if err := json.Unmarshal(raw2, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Task != p.Task || !decoded.At.Equal(p.At) || decoded.Waiting != 2 || decoded.Beds != 2 || decoded.Rooms != 1 || len(decoded.Ready) != 2 || decoded.LastRotation == nil || !decoded.LastRotation.Equal(rot) {
		t.Fatalf("round-trip mismatch: %+v", decoded)
	}
}

func TestEnabledModesAndRequirements(t *testing.T) {
	for _, mode := range []any{0, 10000, 20000, json.Number("10000")} {
		task := model.NewTask("Infrast")
		task.Params["mode"] = mode
		if Enabled(task) {
			t.Fatalf("mode=%v should require explicit smart_rest opt-in", mode)
		}
		task.Params["smart_rest"] = true
		if !Enabled(task) {
			t.Fatalf("mode=%v with smart_rest and Dorm should be enabled", mode)
		}
		task.Enabled = false
		if Enabled(task) {
			t.Fatalf("disabled task must not be enabled")
		}
		task.Enabled = true
		task.Params["facility"] = []any{"Trade"}
		if Enabled(task) {
			t.Fatalf("task without Dorm must not be enabled")
		}
		task.Params["facility"] = []string{"Trade", "Dorm"}
		if !Enabled(task) {
			t.Fatalf("[]string facility containing Dorm should be enabled")
		}
	}
	fight := model.NewTask("Fight")
	fight.Params["smart_rest"] = true
	fight.Params["facility"] = []any{"Dorm"}
	if Enabled(fight) {
		t.Fatal("non-Infrast task must not be enabled")
	}
}

func TestAvoidTimersCutsAndFollowsEdits(t *testing.T) {
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.Local).UTC()
	at := func(m int) time.Time { return now.Add(time.Duration(m) * time.Minute) }

	s := model.Default()
	other := model.BlankProfile("另一设备")
	other.Tasks = []model.Task{model.NewTask("Infrast")}
	tm := model.NewTimer("11:00")
	tm.Enabled = true
	other.Timers = []model.Timer{tm}
	s.Profiles = append(s.Profiles, other)

	batch := func(mins ...int) *Plan {
		ts := make([]time.Time, len(mins))
		for i, m := range mins {
			ts[i] = at(m)
		}
		p, ok := BuildPlan("task-id", 3, ts)
		if !ok {
			t.Fatal("expected plan")
		}
		return p
	}

	p := batch(35, 10, 20, 90, 100)
	if !p.AvoidTimers(s, now) || !p.At.Equal(at(20)) || p.Beds != 2 {
		t.Fatalf("unexpected cut: at=%v beds=%d", p.At, p.Beds)
	}
	// Queue stayed busy until the boundary (10:30).
	if p.AvoidTimers(s, at(30)) {
		t.Fatal("should fail once now reaches safety boundary")
	}
	if batch(30, 35, 40).AvoidTimers(s, now) {
		t.Fatal("all candidates inside safety window should fail")
	}
	if batch(35, 45).AvoidTimers(s, at(20)) {
		t.Fatal("no immediate retry for bed three")
	}

	stalled := batch(10, 35)
	last := at(10)
	stalled.LastRotation = &last
	if stalled.AvoidTimers(s, at(11)) {
		t.Fatal("must not back up to or before LastRotation")
	}

	tied := batch(29, 29, 30)
	if !tied.AvoidTimers(s, now) || !tied.At.Equal(at(29)) || tied.Beds != 2 {
		t.Fatalf("tied completions failed: at=%v beds=%d", tied.At, tied.Beds)
	}

	s.Profiles[1].Timers[0].Time = "10:45"
	if !p.AvoidTimers(s, now) || !p.At.Equal(at(10)) || p.Beds != 1 {
		t.Fatalf("did not follow tightened timer: at=%v beds=%d", p.At, p.Beds)
	}

	s.Profiles[1].Timers[0].Enabled = false
	if !p.AvoidTimers(s, now) || !p.At.Equal(at(35)) || p.Beds != 3 {
		t.Fatalf("did not restore full batch after disabling timer: at=%v beds=%d", p.At, p.Beds)
	}
}

func TestAvoidTimersOverlappingWindows(t *testing.T) {
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.Local).UTC()
	at := func(m int) time.Time { return now.Add(time.Duration(m) * time.Minute) }

	s := model.Default()
	p, ok := BuildPlan("task-id", 3, []time.Time{at(25), at(40), at(65)})
	if !ok {
		t.Fatal("expected plan")
	}
	for _, clock := range []string{"11:00", "11:20"} {
		tm := model.NewTimer(clock)
		tm.Enabled = true
		s.Profiles[0].Timers = append(s.Profiles[0].Timers, tm)
		if !p.AvoidTimers(s, now) {
			t.Fatalf("clock=%s expected valid revisit", clock)
		}
		if clock == "11:00" {
			// 11:05 remains eligible unless the 11:00 job is still running.
			if !p.At.Equal(at(65)) || p.Beds != 3 {
				t.Fatalf("clock=11:00 got at=%v beds=%d", p.At, p.Beds)
			}
		} else {
			if !p.At.Equal(at(25)) || p.Beds != 1 {
				t.Fatalf("clock=11:20 got at=%v beds=%d", p.At, p.Beds)
			}
		}
	}
}

func TestCutoffCrossesMidnightAndRespectsEligibility(t *testing.T) {
	now := time.Date(2026, 12, 28, 23, 30, 0, 0, time.Local).UTC()
	s := model.Default()
	tm := &s.Profiles[0].Timers[0]
	tm.Time = "00:10"
	tm.Enabled = true
	tm.Once = true
	tm.Days = [7]bool{false, true, false, false, false, false, false} // Tuesday

	limit := Cutoff(s, now)
	want := now.Add(10 * time.Minute)
	if limit == nil || !limit.Equal(want) {
		t.Fatalf("got cutoff=%v, want %v", limit, want)
	}

	empty := []string{}
	tm.TaskIDs = &empty
	if got := Cutoff(s, now); got != nil {
		t.Fatalf("empty task_ids should have no cutoff, got %v", got)
	}

	tm.TaskIDs = nil
	nextDay := now.In(time.Local).AddDate(0, 0, 1).Format(time.DateOnly)
	tm.Last = &nextDay
	if got := Cutoff(s, now); got != nil {
		t.Fatalf("already-claimed date should have no cutoff, got %v", got)
	}
}

func TestRevisitValidationAndBinding(t *testing.T) {
	s := model.Default()
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	p := &s.Profiles[0]
	p.Notify = true
	p.Push["bark"] = map[string]any{"enabled": true, "target": "secret"}
	p.AfterQueue = model.Actions{"close_game"}
	var infrast *model.Task
	for i := range p.Tasks {
		if p.Tasks[i].Kind == "Infrast" {
			infrast = &p.Tasks[i]
			break
		}
	}
	infrast.Params["smart_rest"] = true
	id := infrast.ID

	// Reject malformed plans.
	validPlan, _ := BuildPlan(id, 1, []time.Time{now, now, now, now, now})
	badPlans := []Plan{
		func() Plan { q := *validPlan; q.Rooms = 0; return q }(),
		func() Plan { q := *validPlan; q.Rooms = 5; return q }(),
		func() Plan { q := *validPlan; q.Beds = 0; return q }(),
		func() Plan { q := *validPlan; q.Beds = 2; return q }(),
		func() Plan { q := *validPlan; q.Waiting = 0; return q }(),
		func() Plan { q := *validPlan; q.At = now.Add(time.Minute); return q }(),
		func() Plan {
			q := *validPlan
			q.Ready = []time.Time{now.Add(time.Minute), now}
			q.Beds = 2
			q.At = now
			return q
		}(),
		func() Plan { q := *validPlan; q.Task = "missing"; return q }(),
	}
	for i, bp := range badPlans {
		if _, err := NewRevisit(*p, bp); err == nil {
			t.Fatalf("bad plan %d unexpectedly accepted", i)
		}
	}

	visit, err := NewRevisit(*p, *validPlan)
	if err != nil {
		t.Fatal(err)
	}
	if !visit.Plan.At.Equal(now) || visit.Plan.Rooms != 1 || visit.Plan.Beds != 5 {
		t.Fatalf("unexpected exported visit.Plan: %+v", visit.Plan)
	}

	job, ok := visit.Job(s, now)
	if !ok {
		t.Fatal("expected revisit job")
	}
	if len(job.Tasks) != 1 || job.Tasks[0].ID != id {
		t.Fatalf("unexpected job tasks: %+v", job.Tasks)
	}
	if job.Tasks[0].Days != [7]bool{true, true, true, true, true, true, true} {
		t.Fatal("revisit task days must be enabled for every day")
	}
	if _, has := plan.Params(job.Tasks[0].Kind, job.Tasks[0].Params, job.Device)["smart_rest"]; has {
		t.Fatal("smart_rest must not leak into MaaCore params")
	}
	if len(job.Timers) != 0 || len(job.Push) != 0 || job.Notify || len(job.AfterQueue) != 0 {
		t.Fatal("job inherited timers, push, notify or after_queue")
	}

	// Expiry after 1 hour.
	if _, ok := visit.Job(s, now.Add(61*time.Minute)); ok {
		t.Fatal("revisit must expire after 1 hour")
	}
	if _, ok := visit.Job(s, now.Add(60*time.Minute)); !ok {
		t.Fatal("revisit at exact 1 hour boundary should still be valid")
	}

	// Device edit invalidates revisit; restoring makes it valid again.
	origAddress := s.Profiles[0].Device["address"]
	s.Profiles[0].Device["address"] = "other"
	if _, ok := visit.Job(s, now); ok {
		t.Fatal("device change must invalidate revisit")
	}
	s.Profiles[0].Device["address"] = origAddress
	if _, ok := visit.Job(s, now); !ok {
		t.Fatal("restoring device should make revisit valid again")
	}

	// Task parameter edit invalidates revisit even while still enabled.
	infrast.Params["mode"] = 10000
	if !Enabled(*infrast) {
		t.Fatal("task should still be enabled")
	}
	if _, ok := visit.Job(s, now); ok {
		t.Fatal("params change must invalidate revisit")
	}

	// Removing Dorm disables smart rest and invalidates revisit.
	infrast.Params["facility"] = []any{"Trade"}
	if Enabled(*infrast) {
		t.Fatal("removing Dorm should disable smart rest")
	}
	if _, ok := visit.Job(s, now); ok {
		t.Fatal("disabled smart rest must invalidate revisit")
	}
}

func TestParseSecondsAndMatchTemplate(t *testing.T) {
	if sec, ok := parseSeconds("02：10:03"); !ok || sec != 7803 {
		t.Fatalf("parseSeconds(02：10:03) = (%d, %v)", sec, ok)
	}
	if sec, ok := parseSeconds(" 00 : 00 : 00 "); !ok || sec != 0 {
		t.Fatalf("parseSeconds with spaces = (%d, %v)", sec, ok)
	}
	for _, bad := range []string{"", "02:10", "01:60:00", "25:18:10", "00:00:0O", "10:30:00x", "1:02:03", "01:02:03:04"} {
		if _, ok := parseSeconds(bad); ok {
			t.Fatalf("parseSeconds(%q) should fail", bad)
		}
	}

	frame := newRGBImage(128, 90)
	icon := solidRGB(20, 20, 80, 210, 120)
	frame.replace(icon, 20, 10)
	frame.replace(icon, 20, 50)
	got := matchTemplate(frame, icon, rect{0, 0, 128, 90}, 1, 12)
	want := []hit{{x: 20, y: 10, score: 0}, {x: 20, y: 50, score: 0}}
	if !slices.Equal(got, want) {
		t.Fatalf("matchTemplate got %+v, want %+v", got, want)
	}
}

func TestExtendCardsRequiresOverlap(t *testing.T) {
	makeCard := func(v byte) card {
		return card{tired: true, portrait: solidRGB(4, 4, v, v, v)}
	}
	seen := []card{makeCard(25), makeCard(50), makeCard(75)}
	if err := extendCards(&seen, []card{makeCard(50), makeCard(75), makeCard(110)}); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 4 {
		t.Fatalf("expected 4 cards after overlap extend, got %d", len(seen))
	}
	if err := extendCards(&seen, []card{makeCard(50), makeCard(75), makeCard(110)}); err == nil {
		t.Fatal("stuck scroll with full overlap must fail")
	}
	if err := extendCards(&seen, []card{makeCard(150), makeCard(180)}); err == nil {
		t.Fatal("skipped page with zero overlap must fail")
	}
}

func TestFrameFromBGR(t *testing.T) {
	if _, err := frameFromBGR(make([]byte, 100)); err == nil {
		t.Fatal("wrong size BGR must fail")
	}
	bgr := make([]byte, frameWidth*frameHeight*3)
	bgr[0], bgr[1], bgr[2] = 10, 20, 30
	copy(bgr[len(bgr)-3:], []byte{40, 50, 60})
	img, err := frameFromBGR(bgr)
	if err != nil {
		t.Fatal(err)
	}
	r, g, b := img.pixel(0, 0)
	if r != 30 || g != 20 || b != 10 {
		t.Fatalf("expected RGB (30,20,10), got (%d,%d,%d)", r, g, b)
	}
	if &img.pix[0] != &bgr[0] || !slices.Equal(bgr[len(bgr)-3:], []byte{60, 50, 40}) {
		t.Fatal("frame was not converted in place through its final pixel")
	}
	portrait := img.crop(0, 0, 1, 1)
	clear(bgr)
	if !slices.Equal(portrait.pix, []byte{30, 20, 10}) {
		t.Fatal("portrait retained borrowed frame storage")
	}
}

func TestTemplatesLoadLayerAndClientOverride(t *testing.T) {
	base := t.TempDir()
	override := t.TempDir()
	stageSyntheticTemplates(t, base, "")

	// Place a distinct DormMini in override's client-specific folder.
	customMini := solidRGB(30, 22, 200, 120, 240)
	writeTemplatePNG(t, filepath.Join(override, "resource", "global", "YoStarEN", "resource", "template", "InfrastPic", "Facilities", "DormMini.png"), customMini)

	tmpls, err := loadTemplates([]string{base, override}, "YoStarEN")
	if err != nil {
		t.Fatal(err)
	}
	if tmpls.rooms[0].w != 30 || tmpls.rooms[0].h != 22 {
		t.Fatalf("expected client override template 30x22, got %dx%d", tmpls.rooms[0].w, tmpls.rooms[0].h)
	}

	// Reject unsupported template dimensions.
	badLayer := t.TempDir()
	writeTemplatePNG(t, filepath.Join(badLayer, "resource", "template", "InfrastPic", "Facilities", "DormMini.png"), solidRGB(5, 5, 255, 255, 255))
	if _, err := loadTemplates([]string{base, badLayer}, "Official"); err == nil {
		t.Fatal("oversized/undersized template should fail")
	}

	// Missing templates fail cleanly.
	if _, err := loadTemplates([]string{t.TempDir()}, "Official"); err == nil {
		t.Fatal("missing templates should fail")
	}
}

func TestTemplatesRoomsAndPageDetection(t *testing.T) {
	layer := t.TempDir()
	stageSyntheticTemplates(t, layer, "")
	tmpls, err := loadTemplates([]string{layer}, "Official")
	if err != nil {
		t.Fatal(err)
	}

	// 4 rooms with DormMini.
	im := solidRGB(frameWidth, frameHeight, 45, 45, 45)
	for i := 0; i < 4; i++ {
		im.replace(tmpls.rooms[0], 600, 300+75*i)
	}
	pts, err := tmpls.roomsList(im)
	if err != nil || len(pts) != 4 {
		t.Fatalf("expected 4 rooms, got %v err=%v", pts, err)
	}

	// Fallback to Dorm template when DormMini is absent.
	imDorm := solidRGB(frameWidth, frameHeight, 45, 45, 45)
	imDorm.replace(tmpls.rooms[1], 500, 280)
	imDorm.replace(tmpls.rooms[1], 500, 360)
	pts, err = tmpls.roomsList(imDorm)
	if err != nil || len(pts) != 2 {
		t.Fatalf("expected 2 Dorm rooms, got %v err=%v", pts, err)
	}

	// Reject rooms too close vertically (< 55px).
	imClose := solidRGB(frameWidth, frameHeight, 45, 45, 45)
	imClose.replace(tmpls.rooms[0], 600, 300)
	imClose.replace(tmpls.rooms[0], 600, 340)
	if _, err := tmpls.roomsList(imClose); err == nil {
		t.Fatal("close rooms should be rejected")
	}

	// Operator page: 2 tired + 8 rested + 1 pinned blue-selected card (ignored).
	pageImg := solidRGB(frameWidth, frameHeight, 45, 45, 45)
	for i := 0; i < 10; i++ {
		x := 440 + 145*(i/2)
		y := 305 + 280*(i%2)
		faceIdx := 0
		if i < 2 {
			faceIdx = i + 1
		}
		pageImg.replace(tmpls.faces[faceIdx], x, y)
		pageImg.replace(solidRGB(90, 76, byte(20+i*20), 60, 80), x+6, y-180)
	}
	// Mark card 0 with a blue selection strip so it is ignored.
	pageImg.replace(solidRGB(10, 160, 20, 120, 220), 440-18, 305-220)

	cards, err := tmpls.page(pageImg)
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 9 {
		t.Fatalf("expected 9 non-selected cards, got %d", len(cards))
	}
	tired := 0
	for _, c := range cards {
		if c.tired {
			tired++
		}
	}
	if tired != 1 {
		t.Fatalf("expected 1 tired card after ignoring blue-selected card, got %d", tired)
	}
}

func TestScanBedsOCRAndFullBarFallback(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	topFrame := solidRGB(frameWidth, frameHeight, 30, 30, 30)
	// Row 1 (index 1, bar=285) has a full mood bar and no OCR text -> 0s.
	paintFullMoodBar(topFrame, 285)

	var seenPNG []byte
	var seenLang string
	mockOCR := func(ctx context.Context, pngBytes []byte, lang string) ([]vision.Text, error) {
		seenPNG = pngBytes
		seenLang = lang
		return []vision.Text{
			{Value: "00:23:45", X: 640, Y: 120, Confidence: 0.95}, // slot 0
			{Value: "01:00:00", X: 640, Y: 360, Confidence: 0.50}, // low confidence -> ignored, falls back to full bar
			{Value: "02:23:45", X: 640, Y: 600, Confidence: 0.90}, // slot 2
			{Value: "99:99:99", X: 640, Y: -10, Confidence: 0.99}, // invalid negative Y ignored
		}, nil
	}

	got, err := scanBeds(context.Background(), topFrame, false, now, ops{recognize: mockOCR})
	if err != nil {
		t.Fatal(err)
	}
	if seenLang != "en-US" {
		t.Fatalf("expected en-US, got %q", seenLang)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(seenPNG))
	if err != nil || cfg.Width != 1280 || cfg.Height != 720 {
		t.Fatalf("unexpected OCR PNG dimensions: %+v err=%v", cfg, err)
	}
	wantSecs := []time.Duration{23*time.Minute + 45*time.Second, 0, 2*time.Hour + 23*time.Minute + 45*time.Second}
	for i, w := range wantSecs {
		if !got[i].Equal(now.Add(w)) {
			t.Fatalf("slot %d: got %v, want %v", i, got[i], now.Add(w))
		}
	}

	// Missing clock and non-full bar must fail (never treat empty bed as ready).
	emptyFrame := solidRGB(frameWidth, frameHeight, 30, 30, 30)
	_, err = scanBeds(context.Background(), emptyFrame, true, now, ops{recognize: func(context.Context, []byte, string) ([]vision.Text, error) {
		return []vision.Text{{Value: "00:10:00", X: 640, Y: 180, Confidence: 0.9}}, nil
	}})
	if err == nil {
		t.Fatal("unreadable/empty bed must return an error")
	}
}

func TestInspectFirstRunMultiPageAndNoRotate(t *testing.T) {
	layer := t.TempDir()
	stageSyntheticTemplates(t, layer, "")
	tmpls, err := loadTemplates([]string{layer}, "Official")
	if err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	dormFrame := makeDormFrame(tmpls, 2)
	detailFrame := solidRGB(frameWidth, frameHeight, 30, 30, 30)
	page1 := makeOperatorPage(tmpls, []opCard{
		{id: 1, tired: true}, {id: 2, tired: true}, {id: 3, tired: true}, {id: 4, tired: true},
		{id: 5, tired: true}, {id: 6, tired: true},
	})
	page2 := makeOperatorPage(tmpls, []opCard{
		{id: 5, tired: true}, {id: 6, tired: true}, {id: 7, tired: true}, {id: 8, tired: false},
	})

	dev := &fakeDevice{
		frames: [][]byte{
			toBGR(dormFrame),   // initial count
			toBGR(dormFrame),   // room 0
			toBGR(detailFrame), // room 0 top
			toBGR(detailFrame), // room 0 bottom
			toBGR(dormFrame),   // room 1
			toBGR(detailFrame), // room 1 top
			toBGR(detailFrame), // room 1 bottom
			toBGR(page1),       // operator page 1 (all 6 tired, < 10 beds -> scroll)
			toBGR(page2),       // operator page 2 (overlap 2, 1 more tired + 1 rested -> waiting=7)
		},
	}

	ocrCalls := 0
	ocrResults := [][]vision.Text{
		// room 0 top (3 beds): 15m, 30m, 45m
		{{Value: "00:15:00", Y: 120, Confidence: 0.9}, {Value: "00:30:00", Y: 360, Confidence: 0.9}, {Value: "00:45:00", Y: 600, Confidence: 0.9}},
		// room 0 bottom (2 beds): 20m, 50m
		{{Value: "00:20:00", Y: 180, Confidence: 0.9}, {Value: "00:50:00", Y: 540, Confidence: 0.9}},
		// room 1 top (3 beds): 60m, 70m, 80m
		{{Value: "01:00:00", Y: 120, Confidence: 0.9}, {Value: "01:10:00", Y: 360, Confidence: 0.9}, {Value: "01:20:00", Y: 600, Confidence: 0.9}},
		// room 1 bottom (2 beds): 90m, 100m
		{{Value: "01:30:00", Y: 180, Confidence: 0.9}, {Value: "01:40:00", Y: 540, Confidence: 0.9}},
	}
	var sleeps []time.Duration
	o := ops{
		now: func() time.Time { return now },
		sleep: func(_ context.Context, d time.Duration) error {
			sleeps = append(sleeps, d)
			return nil
		},
		recognize: func(context.Context, []byte, string) ([]vision.Text, error) {
			res := ocrResults[ocrCalls]
			ocrCalls++
			return res, nil
		},
	}

	task := model.NewTask("Infrast")
	task.Params["smart_rest"] = true
	var logs []string
	got, err := inspect(context.Background(), []string{layer}, "Official", task, 2, false, nil, dev, func(s string) {
		logs = append(logs, s)
	}, o)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatal("expected plan")
	}
	// Sorted times: 15, 20, 30, 45, 50, 60, 70, 80, 90, 100.
	// Window [15m, 75m] covers 7 beds (15..70), waiting == 7 => at = +70m, beds = 7, rooms = 2.
	if got.Task != task.ID || got.Waiting != 7 || got.Beds != 7 || got.Rooms != 2 || !got.At.Equal(now.Add(70*time.Minute)) || got.LastRotation != nil {
		t.Fatalf("unexpected plan: %+v", got)
	}
	if dev.rotateCalls != 0 {
		t.Fatalf("first Inspect must never call Rotate, called %d times", dev.rotateCalls)
	}
	if len(dev.clicks) != 2 || len(sleeps) != 2 || sleeps[0] != 1800*time.Millisecond {
		t.Fatalf("unexpected clicks=%v sleeps=%v", dev.clicks, sleeps)
	}
	if lastStep := dev.steps[len(dev.steps)-1]; !slices.Equal(lastStep, []string{"InfrastBegin"}) {
		t.Fatalf("expected final InfrastBegin restore, got %v", lastStep)
	}
	if !slices.ContainsFunc(logs, func(s string) bool { return strings.Contains(s, "待休息 7 人") }) {
		t.Fatalf("expected summary log, got %v", logs)
	}
}

func TestInspectZeroRoomsDiscoveryRules(t *testing.T) {
	layer := t.TempDir()
	stageSyntheticTemplates(t, layer, "")
	tmpls, err := loadTemplates([]string{layer}, "Official")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)

	// Mode 0 with rooms=0 skips without touching device.
	task0 := model.NewTask("Infrast")
	task0.Params["mode"] = 0
	dev0 := &fakeDevice{}
	var logs []string
	p, err := inspect(context.Background(), []string{layer}, "Official", task0, 0, false, nil, dev0, func(s string) { logs = append(logs, s) }, ops{now: func() time.Time { return now }})
	if err != nil || p != nil || len(dev0.steps) != 0 {
		t.Fatalf("mode 0 with 0 rooms should skip cleanly: p=%v err=%v steps=%v", p, err, dev0.steps)
	}

	// Mode 10000 with rooms=0 discovers rooms on initial inspect.
	task10k := model.NewTask("Infrast")
	task10k.Params["mode"] = json.Number("10000")
	dev10k := makeOneRoomDevice(tmpls, false)
	p, err = inspect(context.Background(), []string{layer}, "Official", task10k, 0, false, nil, dev10k, nil, fastOps(now, false))
	if err != nil || p == nil || p.Rooms != 1 {
		t.Fatalf("mode 10000 initial inspect should discover 1 room: p=%+v err=%v", p, err)
	}
}

func TestInspectRevisitConservativeRecheckAndRotation(t *testing.T) {
	layer := t.TempDir()
	stageSyntheticTemplates(t, layer, "")
	tmpls, err := loadTemplates([]string{layer}, "Official")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	task := model.NewTask("Infrast")
	task.Params["smart_rest"] = true
	task.Params["mode"] = 10000

	// 1. Before safety window: immediately skips without touching device.
	beforeNow := now
	devBefore := &fakeDevice{}
	p, err := inspect(context.Background(), []string{layer}, "Official", task, 1, true, &beforeNow, devBefore, nil, fastOps(now, false))
	if err != nil || p != nil || len(devBefore.steps) != 0 {
		t.Fatalf("should skip inside safety window: p=%v err=%v steps=%v", p, err, devBefore.steps)
	}

	// 2. Conservative recheck: all beds still in the future -> reschedules WITHOUT rotating.
	devFuture := makeOneRoomDevice(tmpls, false)
	after := now.Add(30 * time.Minute)
	p, err = inspect(context.Background(), []string{layer}, "Official", task, 1, true, &after, devFuture, nil, fastOps(now, false))
	if err != nil || p == nil || devFuture.rotateCalls != 0 || p.LastRotation != nil {
		t.Fatalf("future beds should reschedule without rotation: p=%+v err=%v rotates=%d", p, err, devFuture.rotateCalls)
	}

	// 3. Ready bed + waiting operator -> rotates dorm-only and reschedules with LastRotation.
	devRotate := makeOneRoomDevice(tmpls, true)
	// Append second scan frames after rotation (all future now).
	devRotate.frames = append(devRotate.frames, makeOneRoomDevice(tmpls, false).frames...)
	devRotate.rotateResult = 1
	callCount := 0
	oRotate := ops{
		now:   func() time.Time { return now },
		sleep: func(context.Context, time.Duration) error { return nil },
		recognize: func(context.Context, []byte, string) ([]vision.Text, error) {
			callCount++
			if callCount <= 2 {
				// First scan: slot 0 ready (00:00:00), rest future.
				if callCount == 1 {
					return []vision.Text{
						{Value: "00:00:00", Y: 120, Confidence: 0.9},
						{Value: "00:20:00", Y: 360, Confidence: 0.9},
						{Value: "00:30:00", Y: 600, Confidence: 0.9},
					}, nil
				}
				return []vision.Text{
					{Value: "00:40:00", Y: 180, Confidence: 0.9},
					{Value: "00:50:00", Y: 540, Confidence: 0.9},
				}, nil
			}
			// Second scan after rotation: all beds future.
			if callCount == 3 {
				return []vision.Text{
					{Value: "00:25:00", Y: 120, Confidence: 0.9},
					{Value: "00:35:00", Y: 360, Confidence: 0.9},
					{Value: "00:45:00", Y: 600, Confidence: 0.9},
				}, nil
			}
			return []vision.Text{
				{Value: "00:55:00", Y: 180, Confidence: 0.9},
				{Value: "01:05:00", Y: 540, Confidence: 0.9},
			}, nil
		},
	}
	p, err = inspect(context.Background(), []string{layer}, "Official", task, 1, true, &after, devRotate, nil, oRotate)
	if err != nil || p == nil {
		t.Fatalf("expected post-rotation plan, got p=%v err=%v", p, err)
	}
	if devRotate.rotateCalls != 1 {
		t.Fatalf("expected 1 Rotate call, got %d", devRotate.rotateCalls)
	}
	if devRotate.lastRotateTask.Name != "智能休息 · 仅轮换宿舍" ||
		devRotate.lastRotateTask.Params["mode"] != 0 ||
		devRotate.lastRotateTask.Params["drones"] != "_NotUse" ||
		devRotate.lastRotateTask.Params["dorm_notstationed_enabled"] != true ||
		devRotate.lastRotateTask.Params["dorm_trust_enabled"] != false {
		t.Fatalf("unexpected dorm-only rotate task: %+v", devRotate.lastRotateTask)
	}
	if p.LastRotation == nil || !p.LastRotation.Equal(now) || !p.At.Equal(now.Add(25*time.Minute)) {
		t.Fatalf("unexpected post-rotation plan: %+v", p)
	}

	// 4. After rotation, if beds are STILL ready (plan.At <= now), stop repeating.
	devStuck := makeOneRoomDevice(tmpls, true)
	devStuck.frames = append(devStuck.frames, makeOneRoomDevice(tmpls, true).frames...)
	devStuck.rotateResult = 1
	var stuckLogs []string
	p, err = inspect(context.Background(), []string{layer}, "Official", task, 1, true, &after, devStuck, func(s string) { stuckLogs = append(stuckLogs, s) }, fastOps(now, true))
	if err != nil || p != nil || devStuck.rotateCalls != 1 {
		t.Fatalf("stuck ready bed after rotation must return nil plan: p=%v err=%v rotates=%d", p, err, devStuck.rotateCalls)
	}
	if !slices.ContainsFunc(stuckLogs, func(s string) bool { return strings.Contains(s, "停止重复安排") }) {
		t.Fatalf("expected stop-repeat log, got %v", stuckLogs)
	}

	// 5. Even for mode 10000, Rotate returning 0 rooms skips follow-up scan.
	devZeroAfter := makeOneRoomDevice(tmpls, true)
	devZeroAfter.rotateResult = 0
	p, err = inspect(context.Background(), []string{layer}, "Official", task, 1, true, &after, devZeroAfter, nil, fastOps(now, true))
	if err != nil || p != nil || devZeroAfter.rotateCalls != 1 {
		t.Fatalf("rotate returning 0 rooms should skip follow-up scan: p=%v err=%v rotates=%d", p, err, devZeroAfter.rotateCalls)
	}

	// 6. Crossing safety window during recheck skips rotation.
	devCross := makeOneRoomDevice(tmpls, true)
	clock := now
	cutoff := now.Add(5 * time.Second)
	oCross := fastOps(now, true)
	oCross.now = func() time.Time { return clock }
	oCross.sleep = func(context.Context, time.Duration) error {
		clock = clock.Add(10 * time.Second) // crosses cutoff during recheck
		return nil
	}
	p, err = inspect(context.Background(), []string{layer}, "Official", task, 1, true, &cutoff, devCross, nil, oCross)
	if err != nil || p != nil || devCross.rotateCalls != 0 {
		t.Fatalf("crossing safety window during recheck must skip rotation: p=%v err=%v rotates=%d", p, err, devCross.rotateCalls)
	}
}

func TestInspectScanErrorRestoresAndContextCancels(t *testing.T) {
	layer := t.TempDir()
	stageSyntheticTemplates(t, layer, "")
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	task := model.NewTask("Infrast")

	// Non-fatal scan error (blank frame -> no dorms found) restores InfrastBegin and returns nil, nil.
	blank := toBGR(solidRGB(frameWidth, frameHeight, 10, 10, 10))
	devSkip := &fakeDevice{frames: [][]byte{blank}}
	var logs []string
	p, err := inspect(context.Background(), []string{layer}, "Official", task, 1, false, nil, devSkip, func(s string) { logs = append(logs, s) }, fastOps(now, false))
	if err != nil || p != nil {
		t.Fatalf("non-fatal scan error should skip cleanly: p=%v err=%v", p, err)
	}
	if len(devSkip.steps) < 2 || !slices.Equal(devSkip.steps[len(devSkip.steps)-1], []string{"InfrastBegin"}) {
		t.Fatalf("expected InfrastBegin restore after scan error, steps=%v", devSkip.steps)
	}

	// If restoring InfrastBegin fails, return an error.
	devRestoreFail := &fakeDevice{
		frames:   [][]byte{blank},
		failStep: 2, // 1st InfrastBegin succeeds, 2nd restore fails
	}
	if _, err := inspect(context.Background(), []string{layer}, "Official", task, 1, false, nil, devRestoreFail, nil, fastOps(now, false)); err == nil {
		t.Fatal("failed InfrastBegin restore must return error")
	}

	// Context cancellation aborts immediately without restoring.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	devCancel := &fakeDevice{}
	if _, err := inspect(ctx, []string{layer}, "Official", task, 1, false, nil, devCancel, nil, fastOps(now, false)); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if len(devCancel.steps) != 0 {
		t.Fatalf("canceled inspect must not call Device.Step, got %v", devCancel.steps)
	}
}

func TestResourcesContainsExpectedProbes(t *testing.T) {
	res := Resources()
	for _, key := range []string{"MaaMacRestVisible", "MaaMacRestDetails", "MaaMacRestBack", "MaaMacRestMore", "MaaMacRestBottom"} {
		if _, ok := res[key]; !ok {
			t.Fatalf("missing resource key %q", key)
		}
	}
}

// --- synthetic test helpers ---

type fakeDevice struct {
	frames         [][]byte
	frame          []byte
	frameIdx       int
	steps          [][]string
	clicks         [][2]int32
	rotateCalls    int
	rotateResult   int
	lastRotateTask model.Task
	failStep       int
}

func (f *fakeDevice) Step(entries []string) error {
	f.steps = append(f.steps, slices.Clone(entries))
	if f.failStep > 0 && len(f.steps) == f.failStep {
		return errors.New("step failed")
	}
	return nil
}

func (f *fakeDevice) BorrowBGR() ([]byte, error) {
	if f.frameIdx >= len(f.frames) {
		return nil, errors.New("no more scripted frames")
	}
	f.frame = append(f.frame[:0], f.frames[f.frameIdx]...)
	f.frameIdx++
	return f.frame, nil
}

func (f *fakeDevice) Click(x, y int32) error {
	f.clicks = append(f.clicks, [2]int32{x, y})
	return nil
}

func (f *fakeDevice) Rotate(task model.Task) (int, error) {
	f.rotateCalls++
	f.lastRotateTask = task
	return f.rotateResult, nil
}

func fastOps(now time.Time, ready bool) ops {
	call := 0
	return ops{
		now:   func() time.Time { return now },
		sleep: func(context.Context, time.Duration) error { return nil },
		recognize: func(context.Context, []byte, string) ([]vision.Text, error) {
			call++
			if call%2 == 1 {
				first := "00:15:00"
				if ready {
					first = "00:00:00"
				}
				return []vision.Text{
					{Value: first, Y: 120, Confidence: 0.95},
					{Value: "00:25:00", Y: 360, Confidence: 0.95},
					{Value: "00:35:00", Y: 600, Confidence: 0.95},
				}, nil
			}
			return []vision.Text{
				{Value: "00:45:00", Y: 180, Confidence: 0.95},
				{Value: "00:55:00", Y: 540, Confidence: 0.95},
			}, nil
		},
	}
}

func makeOneRoomDevice(tmpls *templates, _ bool) *fakeDevice {
	dorm := makeDormFrame(tmpls, 1)
	detail := solidRGB(frameWidth, frameHeight, 30, 30, 30)
	page := makeOperatorPage(tmpls, []opCard{
		{id: 1, tired: true},
		{id: 2, tired: false},
	})
	return &fakeDevice{
		frames: [][]byte{
			toBGR(dorm),
			toBGR(dorm),
			toBGR(detail),
			toBGR(detail),
			toBGR(page),
		},
	}
}

func makeDormFrame(tmpls *templates, count int) *rgbImage {
	im := solidRGB(frameWidth, frameHeight, 45, 45, 45)
	for i := 0; i < count; i++ {
		im.replace(tmpls.rooms[0], 600, 260+75*i)
	}
	return im
}

type opCard struct {
	id    int
	tired bool
}

func makeOperatorPage(tmpls *templates, cards []opCard) *rgbImage {
	im := solidRGB(frameWidth, frameHeight, 45, 45, 45)
	for i, c := range cards {
		x := 440 + 145*(i/2)
		y := 305 + 280*(i%2)
		faceIdx := 0
		if c.tired {
			faceIdx = 1
		}
		im.replace(tmpls.faces[faceIdx], x, y)
		im.replace(solidRGB(90, 76, byte(20+c.id*23), byte(40+c.id*17), byte(60+c.id*13)), x+6, y-180)
	}
	return im
}

func stageSyntheticTemplates(t *testing.T, layer, client string) {
	t.Helper()
	base := layer
	if client != "" {
		base = filepath.Join(layer, "resource", "global", client)
	}
	dir := filepath.Join(base, "resource", "template", "InfrastPic")

	dormMini := solidRGB(36, 24, 50, 50, 50)
	dormMini.replace(solidRGB(24, 8, 230, 200, 80), 6, 8)
	writeTemplatePNG(t, filepath.Join(dir, "Facilities", "DormMini.png"), dormMini)

	dorm := solidRGB(44, 28, 50, 50, 50)
	dorm.replace(solidRGB(28, 10, 80, 220, 230), 8, 9)
	writeTemplatePNG(t, filepath.Join(dir, "Facilities", "Dorm.png"), dorm)

	writeTemplatePNG(t, filepath.Join(dir, "Smiley", "SmileyOnRest.png"), solidRGB(24, 24, 110, 235, 120))
	writeTemplatePNG(t, filepath.Join(dir, "Smiley", "SmileyOnWork.png"), solidRGB(24, 24, 240, 175, 60))
	writeTemplatePNG(t, filepath.Join(dir, "Smiley", "SmileyOnDistract.png"), solidRGB(24, 24, 235, 70, 70))
}

func writeTemplatePNG(t *testing.T, path string, img *rgbImage) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	data, err := img.encodePNG()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
}

func solidRGB(w, h int, r, g, b byte) *rgbImage {
	img := newRGBImage(w, h)
	for i := 0; i < len(img.pix); i += 3 {
		img.pix[i] = r
		img.pix[i+1] = g
		img.pix[i+2] = b
	}
	return img
}

func toBGR(img *rgbImage) []byte {
	bgr := make([]byte, len(img.pix))
	for i := 0; i < len(img.pix); i += 3 {
		bgr[i] = img.pix[i+2]
		bgr[i+1] = img.pix[i+1]
		bgr[i+2] = img.pix[i]
	}
	return bgr
}

func paintFullMoodBar(frame *rgbImage, barY int) {
	for x := 981; x < 1186; x++ {
		i := (barY*frame.w + x) * 3
		frame.pix[i], frame.pix[i+1], frame.pix[i+2] = 230, 230, 230
	}
}

// Verify that our PNG decoder handles standard RGBA/NRGBA images without alpha corruption.
func TestToRGBImageHandlesNRGBAAndPaletted(t *testing.T) {
	nrgba := image.NewNRGBA(image.Rect(0, 0, 12, 12))
	for y := 0; y < 12; y++ {
		for x := 0; x < 12; x++ {
			i := nrgba.PixOffset(x, y)
			nrgba.Pix[i], nrgba.Pix[i+1], nrgba.Pix[i+2], nrgba.Pix[i+3] = 123, 45, 67, 0
		}
	}
	rgb := toRGBImage(nrgba)
	r, g, b := rgb.pixel(3, 4)
	if r != 123 || g != 45 || b != 67 {
		t.Fatalf("expected unpremultiplied (123,45,67), got (%d,%d,%d)", r, g, b)
	}
}

func TestTemplatesPageRejectsAmbiguousMoodTie(t *testing.T) {
	faceA := solidRGB(24, 24, 180, 180, 180)
	faceB := solidRGB(24, 24, 181, 181, 181) // within score diff <= 2 of faceA
	tmpls := &templates{
		faces: [3]*rgbImage{faceA, faceB, solidRGB(24, 24, 235, 70, 70)},
	}
	im := solidRGB(frameWidth, frameHeight, 45, 45, 45)
	im.replace(faceA, 440, 305)
	if _, err := tmpls.page(im); err == nil || !strings.Contains(err.Error(), "心情标识不明确") {
		t.Fatalf("expected ambiguous mood error, got %v", err)
	}
}

func TestInspectRevisitZeroWaitingAndScanAnomalies(t *testing.T) {
	layer := t.TempDir()
	stageSyntheticTemplates(t, layer, "")
	tmpls, err := loadTemplates([]string{layer}, "Official")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	task := model.NewTask("Infrast")
	task.Params["smart_rest"] = true

	// Revisit with waiting == 0 skips rotation and returns nil plan.
	dorm := makeDormFrame(tmpls, 1)
	detail := solidRGB(frameWidth, frameHeight, 30, 30, 30)
	allRested := makeOperatorPage(tmpls, []opCard{{id: 1, tired: false}, {id: 2, tired: false}})
	devNoWait := &fakeDevice{
		frames: [][]byte{toBGR(dorm), toBGR(dorm), toBGR(detail), toBGR(detail), toBGR(allRested)},
	}
	p, err := inspect(context.Background(), []string{layer}, "Official", task, 1, true, nil, devNoWait, nil, fastOps(now, true))
	if err != nil || p != nil || devNoWait.rotateCalls != 0 {
		t.Fatalf("revisit with 0 waiting should not rotate: p=%v err=%v rotates=%d", p, err, devNoWait.rotateCalls)
	}

	// Expected room count mismatch skips cleanly after restoring InfrastBegin.
	devMismatch := &fakeDevice{frames: [][]byte{toBGR(makeDormFrame(tmpls, 2))}}
	var mismatchLogs []string
	p, err = inspect(context.Background(), []string{layer}, "Official", task, 1, false, nil, devMismatch, func(s string) {
		mismatchLogs = append(mismatchLogs, s)
	}, fastOps(now, false))
	if err != nil || p != nil || !slices.ContainsFunc(mismatchLogs, func(s string) bool { return strings.Contains(s, "宿舍数量与本次换班不符") }) {
		t.Fatalf("expected room count mismatch skip, p=%v err=%v logs=%v", p, err, mismatchLogs)
	}

	// Layout changing between initial count and room click skips cleanly.
	devLayoutChange := &fakeDevice{frames: [][]byte{toBGR(makeDormFrame(tmpls, 2)), toBGR(makeDormFrame(tmpls, 1))}}
	var layoutLogs []string
	p, err = inspect(context.Background(), []string{layer}, "Official", task, 2, false, nil, devLayoutChange, func(s string) {
		layoutLogs = append(layoutLogs, s)
	}, fastOps(now, false))
	if err != nil || p != nil || !slices.ContainsFunc(layoutLogs, func(s string) bool { return strings.Contains(s, "宿舍布局发生变化") }) {
		t.Fatalf("expected layout change skip, p=%v err=%v logs=%v", p, err, layoutLogs)
	}

	// Nil Device returns explicit error.
	if _, err := Inspect(context.Background(), []string{layer}, "Official", task, 1, false, nil, nil, nil); err == nil {
		t.Fatal("nil Device must fail")
	}
}
