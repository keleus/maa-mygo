package ui

import (
	"fmt"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/shift"
)

var planColors = []s.Color{
	s.LightDark(s.Hex("#087e74"), s.Hex("#56d4bd")),
	s.LightDark(s.Hex("#5468b8"), s.Hex("#a7b9ff")),
	s.LightDark(s.Hex("#bb7423"), s.Hex("#efbb70")),
	s.LightDark(s.Hex("#a34f75"), s.Hex("#ec9bc2")),
	s.LightDark(s.Hex("#578541"), s.Hex("#aad58f")),
}

func planColor(i int) s.Color { return planColors[i%len(planColors)] }

const minutesPerDay = 24 * 60

// Matching happens at the start of each minute. First match wins, including
// when two periods share an endpoint or a night shift wraps through midnight.
type dayCoverage struct {
	owner                  [minutesPerDay]int // 0 for a gap, otherwise one-based plan index
	gaps, overlaps         int
	firstGap, firstOverlap int
}

func shiftCoverage(t *shift.Table) dayCoverage {
	day := dayCoverage{firstOverlap: -1}
	var shared [minutesPerDay]bool
	for i, plan := range t.Plans {
		cover := func(start, end int) {
			for m := start; m <= end; m++ {
				if day.owner[m] == 0 {
					day.owner[m] = i + 1
				} else if day.owner[m] != i+1 && !shared[m] {
					shared[m] = true
					day.overlaps++
				}
			}
		}
		for _, period := range plan.Periods {
			// A second-precision start rounds up to the first eligible
			// minute. Both endpoints are inclusive, exactly as in CoversClock.
			from, to := (period[0].ClockSeconds()+59)/60, period[1].ClockSeconds()/60
			if period.CrossesMidnight() {
				cover(from, minutesPerDay-1)
				cover(0, to)
			} else {
				cover(from, to)
			}
		}
		if day.overlaps == minutesPerDay {
			break
		}
	}
	for i, idx := range day.owner {
		if idx == 0 {
			if day.gaps == 0 {
				day.firstGap = i
			}
			day.gaps++
		}
		if shared[i] && day.firstOverlap == -1 {
			day.firstOverlap = i
		}
	}
	return day
}

func shiftTimeline(table *shift.Table, now func() time.Time) {
	day := shiftCoverage(table)
	ui.Column().Style(s.NoShrink(true), s.Gap(4)).Children(func() {
		bar := ui.Box().Label("全天排班时段").Style(s.Height(18), s.NoShrink(true))
		ui.Watch(now, func(_, _ time.Time) { bar.Repaint() })
		bar.Draw(func(p *ui.Painter, r ui.Rect) {
			w := r.W / minutesPerDay
			for start := 0; start < minutesPerDay; {
				end := start + 1
				for end < minutesPerDay && day.owner[end] == day.owner[start] {
					end++
				}
				color := line
				if id := day.owner[start]; id > 0 {
					color = planColor(id - 1)
				}
				p.Fill(ui.Rect{X: r.X + float32(start)*w, Y: r.Y + 4, W: max(1, float32(end-start)*w-1), H: 10}, color, 3)
				start = end
			}
			at := ui.Untrack(now)
			x := r.X + float32(at.Hour()*60+at.Minute())*w
			p.Fill(ui.Rect{X: x - 2, Y: r.Y, W: 4, H: r.H}, paper, 2)
			p.Fill(ui.Rect{X: x - 1, Y: r.Y, W: 2, H: r.H}, s.Palette.Text, 1)
		})
		ui.Row().Style(s.Justify(s.SpaceBetween)).Children(func() {
			for _, h := range []string{"00:00", "06:00", "12:00", "18:00", "24:00"} {
				ui.Text(h).Style(muted, s.FontSize(11))
			}
		})
		if day.gaps > 0 || day.overlaps > 0 {
			var text string
			if day.gaps > 0 {
				text = fmt.Sprintf("空档 %d 分钟，首处 %02d:%02d，期间跳过基建。", day.gaps, day.firstGap/60, day.firstGap%60)
			}
			if day.overlaps > 0 {
				text += fmt.Sprintf("重叠 %d 分钟，首处 %02d:%02d，按表中顺序选第一班。", day.overlaps, day.firstOverlap/60, day.firstOverlap%60)
			}
			ui.Text(text).Style(muted, s.TextColor(s.Palette.Warning))
		}
	})
}
