package daily

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Period selects the calendar window for LoadReport.
type Period int

const (
	PeriodDay Period = iota
	PeriodWeek
	PeriodMonth
	PeriodYear
	PeriodAll
)

const (
	minDate = "0001-01-01"
	maxDate = "9999-12-31"
)

var weekdaysZH = [7]string{"一", "二", "三", "四", "五", "六", "日"}

// Range returns the inclusive [from, to] YYYY-MM-DD bounds for anchor.
func (p Period) Range(anchor string) (string, string, error) {
	d, err := parseDate(anchor)
	if err != nil {
		return "", "", err
	}
	switch p {
	case PeriodDay:
		return anchor, anchor, nil
	case PeriodWeek:
		daysFromMonday := (int(d.Weekday()) + 6) % 7
		first := d.AddDate(0, 0, -daysFromMonday)
		last := first.AddDate(0, 0, 6)
		return first.Format(time.DateOnly), last.Format(time.DateOnly), nil
	case PeriodMonth:
		first := time.Date(d.Year(), d.Month(), 1, 0, 0, 0, 0, time.UTC)
		last := time.Date(d.Year(), d.Month()+1, 0, 0, 0, 0, 0, time.UTC)
		return first.Format(time.DateOnly), last.Format(time.DateOnly), nil
	case PeriodYear:
		first := time.Date(d.Year(), time.January, 1, 0, 0, 0, 0, time.UTC)
		last := time.Date(d.Year(), time.December, 31, 0, 0, 0, 0, time.UTC)
		return first.Format(time.DateOnly), last.Format(time.DateOnly), nil
	case PeriodAll:
		return minDate, anchor, nil
	default:
		return "", "", fmt.Errorf("未知统计周期: %d", p)
	}
}

// Next moves anchor to the adjacent period boundary.
func (p Period) Next(anchor string, forward bool) (string, error) {
	if p == PeriodAll {
		if _, err := parseDate(anchor); err != nil {
			return "", err
		}
		return anchor, nil
	}
	from, to, err := p.Range(anchor)
	if err != nil {
		return "", err
	}
	if forward {
		if to >= maxDate {
			return anchor, nil
		}
		d, _ := parseDate(to)
		return d.AddDate(0, 0, 1).Format(time.DateOnly), nil
	}
	if from <= minDate {
		return anchor, nil
	}
	d, _ := parseDate(from)
	return d.AddDate(0, 0, -1).Format(time.DateOnly), nil
}

// Totals aggregates combat sessions.
type Totals struct {
	Times    uint64
	Rounds   uint64
	Sanity   uint64
	Medicine uint64
	Expiring uint64
	Stones   uint64
	Seconds  uint64
	Drops    map[string]uint64
	Open     int

	timedRounds  uint64
	timedSeconds uint64
}

// Add folds one session into t.
func (t *Totals) Add(s Session) {
	t.Times += uint64(s.Times)
	t.Rounds += uint64(s.Rounds)
	t.Sanity += uint64(s.Sanity)
	t.Medicine += uint64(s.MedicinesUsed)
	t.Expiring += uint64(s.ExpiringMedicinesUsed)
	t.Stones += uint64(s.StonesUsed)
	if s.EndTime != nil {
		if s.EndTime.After(s.StartTime) {
			secs := uint64(s.EndTime.Sub(s.StartTime) / time.Second)
			t.Seconds += secs
			// Consumption alone (e.g. a stopped refill) is not a settlement.
			if s.Rounds > 0 {
				t.timedSeconds += secs
				t.timedRounds += uint64(s.Rounds)
			}
		}
	} else {
		t.Open++
	}
	for id, qty := range s.Drops {
		if qty > 0 {
			if t.Drops == nil {
				t.Drops = make(map[string]uint64)
			}
			t.Drops[id] += uint64(qty)
		}
	}
}

// Average returns the rounded average seconds per settled round.
func (t Totals) Average() (uint64, bool) {
	if t.timedRounds == 0 {
		return 0, false
	}
	return (t.timedSeconds + t.timedRounds/2) / t.timedRounds, true
}

// Bucket represents one chart bar or calendar slot in Report.
type Bucket struct {
	Label      string
	JumpPeriod Period
	JumpDate   string
	HasJump    bool
	Totals     Totals
}

// Report contains aggregated combat history for a Period.
type Report struct {
	Total    Totals
	Stages   map[string]*Totals
	Sessions []Session
	Buckets  []Bucket
	Calendar map[string]*Totals
	Warnings []string
	Days     int
}

func buildBuckets(period Period, from, to string) []Bucket {
	fromTime, _ := parseDate(from)
	toTime, _ := parseDate(to)
	months := (toTime.Year()-fromTime.Year())*12 + int(toTime.Month()) - int(fromTime.Month()) + 1
	if months < 1 {
		months = 1
	}
	width := (months + 23) / 24
	var n int
	switch period {
	case PeriodDay:
		n = 24
	case PeriodWeek, PeriodMonth:
		n = int(toTime.Sub(fromTime)/(24*time.Hour)) + 1
	case PeriodYear:
		n = 12
	case PeriodAll:
		n = (months + width - 1) / width
	}
	buckets := make([]Bucket, n)
	firstMonth := time.Date(fromTime.Year(), fromTime.Month(), 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < n; i++ {
		switch period {
		case PeriodDay:
			buckets[i].Label = fmt.Sprintf("%02d", (i+4)%24)
		case PeriodWeek:
			buckets[i].Label = weekdaysZH[i%7]
			buckets[i].JumpPeriod = PeriodDay
			buckets[i].JumpDate = fromTime.AddDate(0, 0, i).Format(time.DateOnly)
			buckets[i].HasJump = true
		case PeriodMonth:
			buckets[i].Label = fmt.Sprintf("%d", i+1)
			buckets[i].JumpPeriod = PeriodDay
			buckets[i].JumpDate = fromTime.AddDate(0, 0, i).Format(time.DateOnly)
			buckets[i].HasJump = true
		case PeriodYear:
			buckets[i].Label = fmt.Sprintf("%d月", i+1)
			buckets[i].JumpPeriod = PeriodMonth
			buckets[i].JumpDate = firstMonth.AddDate(0, i, 0).Format(time.DateOnly)
			buckets[i].HasJump = true
		case PeriodAll:
			d := firstMonth.AddDate(0, i*width, 0)
			buckets[i].Label = d.Format("06/01")
			if width == 1 {
				buckets[i].JumpPeriod = PeriodMonth
				buckets[i].JumpDate = d.Format(time.DateOnly)
				buckets[i].HasJump = true
			}
		}
	}
	return buckets
}

// LoadReport loads and aggregates DailyReport files for period anchored at anchor (YYYY-MM-DD).
func LoadReport(home, profileID, client string, period Period, anchor string) (*Report, error) {
	from, to, err := period.Range(anchor)
	if err != nil {
		return nil, err
	}
	dir, exists, err := existingDailyDir(home, profileID)
	if err != nil {
		return nil, err
	}
	var dates []string
	if exists {
		if period == PeriodDay {
			file := filepath.Join(dir, from+".json")
			if _, statErr := os.Lstat(file); statErr == nil {
				dates = []string{from}
			} else if !errors.Is(statErr, os.ErrNotExist) {
				return nil, statErr
			}
		} else {
			dates, err = listDates(home, profileID, from, to)
			if err != nil {
				return nil, err
			}
		}
	}
	if period == PeriodAll {
		if len(dates) > 0 {
			from = dates[0]
		} else {
			from = to
		}
	}
	report := &Report{
		Stages:   make(map[string]*Totals),
		Buckets:  buildBuckets(period, from, to),
		Calendar: make(map[string]*Totals),
	}
	fromTime, _ := parseDate(from)
	toTime, _ := parseDate(to)
	monthIndex := func(d time.Time) int {
		return (d.Year()-fromTime.Year())*12 + int(d.Month()) - int(fromTime.Month())
	}
	width := (monthIndex(toTime) + 24) / 24
	if width < 1 {
		width = 1
	}

	for _, date := range dates {
		file := filepath.Join(dir, date+".json")
		day, readErr := readDayFile(file)
		if readErr != nil {
			report.Warnings = append(report.Warnings, fmt.Sprintf("%s · %v", date, readErr))
			continue
		}
		hasNonEmpty := false
		dateTime, _ := parseDate(date)
		for _, session := range day.Sessions {
			if session.Empty() {
				continue
			}
			hasNonEmpty = true
			var idx int
			switch period {
			case PeriodDay:
				idx = (ServerTime(session.StartTime, client).Hour() + 20) % 24
			case PeriodWeek, PeriodMonth:
				idx = int(dateTime.Sub(fromTime) / (24 * time.Hour))
			case PeriodYear:
				cal := report.Calendar[date]
				if cal == nil {
					cal = &Totals{}
					report.Calendar[date] = cal
				}
				cal.Add(session)
				idx = int(dateTime.Month()) - 1
			case PeriodAll:
				idx = monthIndex(dateTime) / width
			}
			if idx >= 0 && idx < len(report.Buckets) {
				report.Buckets[idx].Totals.Add(session)
			}
			report.Total.Add(session)
			st := report.Stages[session.Stage]
			if st == nil {
				st = &Totals{}
				report.Stages[session.Stage] = st
			}
			st.Add(session)
			if period == PeriodDay {
				report.Sessions = append(report.Sessions, session)
			}
		}
		if hasNonEmpty {
			report.Days++
		}
	}
	sort.SliceStable(report.Sessions, func(i, j int) bool {
		return report.Sessions[i].StartTime.Before(report.Sessions[j].StartTime)
	})
	return report, nil
}

// Summary returns a Chinese plain-text combat summary ordered from the current
// game day (determined by now and client's 04:00 reset) back across days days.
// When days <= 0, it summarizes only the current game day.
func Summary(home, profileID, client string, now time.Time, days int) ([]string, error) {
	if days <= 0 {
		days = 1
	}
	dir, exists, err := existingDailyDir(home, profileID)
	if err != nil {
		return nil, err
	}
	today := GameDay(now, client)
	todayTime, err := parseDate(today)
	if err != nil {
		return nil, err
	}
	from := minDate
	if days <= 3650000 {
		fromTime := todayTime.AddDate(0, 0, -(days - 1))
		if fromTime.Year() >= 1 {
			from = fromTime.Format(time.DateOnly)
		}
	}

	var dates []string
	if exists {
		dates, err = listDates(home, profileID, from, today)
		if err != nil {
			return nil, err
		}
	}

	type dayRow struct {
		date   string
		total  Totals
		stages map[string]uint64
	}
	var rows []dayRow
	var overall Totals
	var warnings []string

	// Walk from current game day backwards to older days.
	for i := len(dates) - 1; i >= 0; i-- {
		date := dates[i]
		file := filepath.Join(dir, date+".json")
		day, readErr := readDayFile(file)
		if readErr != nil {
			warnings = append(warnings, fmt.Sprintf("提示 · %s 日报暂时无法读取（已保留原文件）· %v", date, readErr))
			continue
		}
		var dayTotal Totals
		stages := make(map[string]uint64)
		hasRecord := false
		for _, s := range day.Sessions {
			if s.Empty() {
				continue
			}
			hasRecord = true
			dayTotal.Add(s)
			overall.Add(s)
			if s.Stage != "" {
				stages[s.Stage] += uint64(s.Times)
			}
		}
		if hasRecord {
			rows = append(rows, dayRow{date: date, total: dayTotal, stages: stages})
		}
	}

	if len(rows) == 0 {
		var lines []string
		if days == 1 {
			lines = append(lines, fmt.Sprintf("%s 暂无作战记录", today))
		} else {
			lines = append(lines, fmt.Sprintf("近 %d 天（%s 至 %s）暂无作战记录", days, from, today))
		}
		lines = append(lines, warnings...)
		return lines, nil
	}

	var lines []string
	if days == 1 {
		lines = append(lines, fmt.Sprintf("%s 作战统计 · %s", today, formatTotalsSummary(overall)))
	} else {
		lines = append(lines, fmt.Sprintf("近 %d 天作战统计（%s 至 %s，有记录 %d 天）· %s",
			days, from, today, len(rows), formatTotalsSummary(overall)))
	}
	for _, r := range rows {
		parts := []string{
			r.date,
			fmt.Sprintf("实际 %d 场（%d 次结算）", r.total.Times, r.total.Rounds),
			fmt.Sprintf("理智 %d", r.total.Sanity),
		}
		if sup := FormatSupplies(r.total); sup != "" {
			parts = append(parts, sup)
		}
		if st := formatStages(r.stages); st != "" {
			parts = append(parts, "关卡 "+st)
		}
		if dr := FormatCounts(r.total.Drops, 5); dr != "" {
			parts = append(parts, "掉落 "+dr)
		}
		if r.total.Open > 0 {
			parts = append(parts, fmt.Sprintf("进行中 %d", r.total.Open))
		}
		lines = append(lines, strings.Join(parts, " · "))
	}
	if dr := FormatCounts(overall.Drops, 10); dr != "" {
		lines = append(lines, "累计掉落 · "+dr)
	}
	lines = append(lines, warnings...)
	return lines, nil
}

func formatTotalsSummary(t Totals) string {
	parts := []string{
		fmt.Sprintf("实际 %d 场（%d 次结算）", t.Times, t.Rounds),
		fmt.Sprintf("消耗理智 %d", t.Sanity),
	}
	if sup := FormatSupplies(t); sup != "" {
		parts = append(parts, sup)
	}
	if avg, ok := t.Average(); ok {
		parts = append(parts, "均耗时 "+FormatDuration(avg))
	}
	if t.Open > 0 {
		parts = append(parts, fmt.Sprintf("进行中 %d", t.Open))
	}
	return strings.Join(parts, " · ")
}

// FormatSupplies describes only supplies actually used.
func FormatSupplies(t Totals) string {
	var parts []string
	if med := t.Medicine + t.Expiring; med > 0 {
		if t.Expiring > 0 {
			parts = append(parts, fmt.Sprintf("理智药 %d（含临期 %d）", med, t.Expiring))
		} else {
			parts = append(parts, fmt.Sprintf("理智药 %d", med))
		}
	}
	if t.Stones > 0 {
		parts = append(parts, fmt.Sprintf("源石 %d", t.Stones))
	}
	return strings.Join(parts, "，")
}

// FormatDuration formats elapsed time to the two largest units.
func FormatDuration(sec uint64) string {
	if sec >= 3600 {
		return fmt.Sprintf("%d 小时 %d 分", sec/3600, sec%3600/60)
	}
	if sec >= 60 {
		return fmt.Sprintf("%d 分 %d 秒", sec/60, sec%60)
	}
	return fmt.Sprintf("%d 秒", sec)
}

func formatStages(stages map[string]uint64) string {
	if len(stages) == 0 {
		return ""
	}
	type kv struct {
		name  string
		times uint64
	}
	list := make([]kv, 0, len(stages))
	for name, times := range stages {
		list = append(list, kv{name: name, times: times})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].times != list[j].times {
			return list[i].times > list[j].times
		}
		return list[i].name < list[j].name
	})
	parts := make([]string, len(list))
	for i, item := range list {
		parts[i] = fmt.Sprintf("%s(%d)", item.name, item.times)
	}
	return strings.Join(parts, "、")
}

// FormatCounts lists positive counts by descending quantity, breaking ties by label.
func FormatCounts(drops map[string]uint64, limit int) string {
	if len(drops) == 0 {
		return ""
	}
	type kv struct {
		id  string
		qty uint64
	}
	list := make([]kv, 0, len(drops))
	for id, qty := range drops {
		if qty > 0 {
			list = append(list, kv{id: id, qty: qty})
		}
	}
	if len(list) == 0 {
		return ""
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].qty != list[j].qty {
			return list[i].qty > list[j].qty
		}
		return list[i].id < list[j].id
	})
	extra := 0
	if limit > 0 && len(list) > limit {
		extra = len(list) - limit
		list = list[:limit]
	}
	parts := make([]string, len(list))
	for i, item := range list {
		parts[i] = fmt.Sprintf("%s×%d", item.id, item.qty)
	}
	text := strings.Join(parts, "、")
	if extra > 0 {
		text += fmt.Sprintf(" 等 %d 种", len(list)+extra)
	}
	return text
}
