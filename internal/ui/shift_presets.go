package ui

import (
	"regexp"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/shift"
)

var hourLabel = regexp.MustCompile(`(?i)(?:^|[[:space:]])([0-9]{1,2})[[:space:]]*h\b`)

// Offer the ratio only when every plan explicitly supplies an hour count
// and those counts cover exactly one day. Never infer one from plan count,
// a layout code (e.g. 153) or a 36-hour rotation.
func labelledHours(table *shift.Table, staff shift.Staffing) []int {
	var hours []int
	total := 0
	for i, plan := range table.Plans {
		label := plan.Name
		if i < len(staff.Plans) {
			label += " " + staff.Plans[i].Description
		}
		n := 0
		for _, m := range hourLabel.FindAllStringSubmatch(label, -1) {
			h, _ := strconv.Atoi(m[1])
			if h < 1 || h > 24 || n != 0 && h != n {
				return nil
			}
			n = h
		}
		if n == 0 {
			return nil
		}
		total += n
		hours = append(hours, n)
	}
	if total != 24 {
		return nil
	}
	return hours
}

func (e *shiftEditor) fillDay(hours []int) {
	if e.draft.HasPeriods() {
		return
	}
	plans := e.draft.Table.Plans
	if len(plans) == 0 || len(plans) > minutesPerDay {
		return
	}
	start := 0
	for i := range plans {
		end := (i + 1) * minutesPerDay / len(plans)
		if len(hours) == len(plans) {
			end = start + hours[i]*60
		}
		begin, _ := shift.MinuteTime(start/60, start%60)
		last, _ := shift.MinuteTime((end-1)/60, (end-1)%60)
		period := shift.Period{begin, last}
		plans[i].Periods = []shift.Period{period}
		e.plans[i].Set([]*periodFields{newPeriodFields(period)})
		start = end
	}
	e.linked.Set(true)
	e.changed()
}

func (e *shiftEditor) presets(locked func() bool) {
	ui.Text("尚未设置时段。可从零点开始排满一天，再平移到首班开始时间。").Style(muted, s.NoShrink(true))
	ui.Row().Style(s.Gap(8), s.Wrap(true), s.NoShrink(true)).Children(func() {
		if hours := labelledHours(&e.draft.Table, e.staff); hours != nil {
			var labels []string
			for _, n := range hours {
				labels = append(labels, strconv.Itoa(n))
			}
			ui.Button("按 "+strings.Join(labels, " / ")+" 小时生成").Style(smallButton, s.TextColor(ink), s.Background(soft), s.BorderWidth(0)).
				Disabled(locked).OnClick(func() { e.fillDay(hours) })
		}
		ui.Button("均分全天").Style(smallButton).Disabled(func() bool { return locked() || len(e.plans) > minutesPerDay }).OnClick(func() { e.fillDay(nil) })
	})
}
