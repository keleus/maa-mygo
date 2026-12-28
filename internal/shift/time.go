package shift

import (
	"fmt"
	"strings"
	"time"
)

type timeKind uint8

const (
	timeMinute timeKind = iota
	timeSecond
	timeDayEnd
)

// Time represents a shift period endpoint at minute precision (HH:MM),
// second precision (HH:MM:SS), or the end-of-day sentinel 24:00.
type Time struct {
	kind   timeKind
	hour   int
	minute int
	second int
}

// DayEndTime returns the 24:00 end-of-day sentinel.
func DayEndTime() Time {
	return Time{kind: timeDayEnd, hour: 23, minute: 59}
}

// MinuteTime constructs a minute-precision shift time (HH:MM).
func MinuteTime(hour, minute int) (Time, bool) {
	if hour < 0 || hour > 23 || minute < 0 || minute > 59 {
		return Time{}, false
	}
	return Time{kind: timeMinute, hour: hour, minute: minute}, true
}

// SecondTime constructs a second-precision shift time (HH:MM:SS).
func SecondTime(hour, minute, second int) (Time, bool) {
	if hour < 0 || hour > 23 || minute < 0 || minute > 59 || second < 0 || second > 59 {
		return Time{}, false
	}
	return Time{kind: timeSecond, hour: hour, minute: minute, second: second}, true
}

// ParseTime strictly parses user editor input so a partially typed minute or
// second does not shift other fields. When end is true, "24:00" parses as
// DayEnd; otherwise it normalizes to 00:00.
func ParseTime(text string, end bool) (Time, bool) {
	text = strings.TrimSpace(text)
	_, rest, ok := strings.Cut(text, ":")
	if !ok {
		return Time{}, false
	}
	for i := 0; i < len(text); i++ {
		c := text[i]
		if (c < '0' || c > '9') && c != ':' {
			return Time{}, false
		}
	}
	for part := range strings.SplitSeq(rest, ":") {
		if len(part) != 2 {
			return Time{}, false
		}
	}
	return parseFileTime(text, end)
}

// parseFileTime accepts legacy unpadded hours, minutes, and seconds from files.
func parseFileTime(text string, end bool) (Time, bool) {
	if text == "24:00" {
		if end {
			return DayEndTime(), true
		}
		return Time{kind: timeMinute}, true
	}
	hStr, rest, ok := strings.Cut(text, ":")
	if !ok {
		return Time{}, false
	}
	h, ok := parseDigits(hStr, 23)
	if !ok {
		return Time{}, false
	}
	if mStr, sStr, hasSec := strings.Cut(rest, ":"); hasSec {
		m, ok1 := parseDigits(mStr, 59)
		s, ok2 := parseDigits(sStr, 59)
		if !ok1 || !ok2 {
			return Time{}, false
		}
		return Time{kind: timeSecond, hour: h, minute: m, second: s}, true
	}
	m, ok := parseDigits(rest, 59)
	if !ok {
		return Time{}, false
	}
	return Time{kind: timeMinute, hour: h, minute: m}, true
}

func parseDigits(s string, maxVal int) (int, bool) {
	if len(s) < 1 || len(s) > 2 {
		return 0, false
	}
	val := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		val = val*10 + int(c-'0')
	}
	if val > maxVal {
		return 0, false
	}
	return val, true
}

// IsDayEnd reports whether t is the 24:00 sentinel.
func (t Time) IsDayEnd() bool { return t.kind == timeDayEnd }

// HasSeconds reports whether t carries explicit second precision.
func (t Time) HasSeconds() bool { return t.kind == timeSecond }

// Clock returns the wall-clock hour, minute, and second. The existing schedule
// format includes both endpoint minutes, so 24:00 maps to 23:59:00 and even a
// full-day period survives rotation.
func (t Time) Clock() (hour, minute, second int) {
	if t.kind == timeDayEnd {
		return 23, 59, 0
	}
	return t.hour, t.minute, t.second
}

// ClockSeconds returns the wall-clock seconds since midnight [0, 86399].
func (t Time) ClockSeconds() int {
	h, m, s := t.Clock()
	return h*3600 + m*60 + s
}

// Shifted returns t rotated by delta around the 24-hour clock.
func (t Time) Shifted(delta time.Duration) Time {
	deltaSec := int64(delta / time.Second)
	oldSec := int64(t.ClockSeconds())
	newSec := ((oldSec+deltaSec)%86400 + 86400) % 86400
	if newSec == oldSec {
		return t
	}
	h := int(newSec / 3600)
	m := int((newSec % 3600) / 60)
	s := int(newSec % 60)
	if t.kind != timeSecond && deltaSec%60 == 0 {
		return Time{kind: timeMinute, hour: h, minute: m}
	}
	return Time{kind: timeSecond, hour: h, minute: m, second: s}
}

// String formats t as HH:MM, HH:MM:SS, or 24:00.
func (t Time) String() string {
	switch t.kind {
	case timeDayEnd:
		return "24:00"
	case timeSecond:
		return fmt.Sprintf("%02d:%02d:%02d", t.hour, t.minute, t.second)
	default:
		return fmt.Sprintf("%02d:%02d", t.hour, t.minute)
	}
}

// Period is an inclusive [start, end] time interval, possibly crossing midnight.
type Period [2]Time

// CrossesMidnight reports whether the period wraps past midnight.
func (p Period) CrossesMidnight() bool {
	return p[0].ClockSeconds() > p[1].ClockSeconds()
}

// CoversClock reports whether the period covers the given wall-clock hour and
// minute. Matching always runs at minute precision, even for files with seconds.
func (p Period) CoversClock(hour, minute int) bool {
	if hour < 0 || hour > 23 || minute < 0 || minute > 59 {
		return false
	}
	at := hour*3600 + minute*60
	a := p[0].ClockSeconds()
	b := p[1].ClockSeconds()
	if a <= b {
		return a <= at && at <= b
	}
	return at >= a || at <= b
}
