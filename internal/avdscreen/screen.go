// Package avdscreen reads the logical orientation of Android's main display.
package avdscreen

import (
	"regexp"
	"strconv"
)

type Display struct {
	Width, Height, Rotation int
}

const Query = "dumpsys display | grep 'mOverrideDisplayInfo='"

// A virtual display created by another viewer must never drive touch mapping.
var primary = regexp.MustCompile(`mOverrideDisplayInfo=DisplayInfo\{[^\n]*, displayId 0, [^\n]*real ([0-9]+) x ([0-9]+), [^\n]*rotation ([0-3]),`)

func Parse(display string) Display {
	m := primary.FindStringSubmatch(display)
	if m == nil {
		return Display{}
	}
	w, _ := strconv.Atoi(m[1])
	h, _ := strconv.Atoi(m[2])
	if w <= 0 || h <= 0 || w > 16384 || h > 16384 {
		return Display{}
	}
	return Display{w, h, int(m[3][0] - '0')}
}
