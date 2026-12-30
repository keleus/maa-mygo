package rest

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/keleus/maa-mygo/internal/maacore"
	"github.com/keleus/maa-mygo/internal/vision"
)

const (
	frameWidth  = 1280
	frameHeight = 720
)

type point struct {
	x, y int
}

type rect struct {
	x, y, w, h int
}

type hit struct {
	x, y, score int
}

type rgbImage struct {
	w, h int
	pix  []byte // tightly packed RGB, length == w * h * 3
}

func newRGBImage(w, h int) *rgbImage {
	return &rgbImage{w: w, h: h, pix: make([]byte, w*h*3)}
}

// frameFromBGR converts the borrowed frame in place. The result has the same
// lifetime as the input.
func frameFromBGR(bgr []byte) (*rgbImage, error) {
	if len(bgr) != frameWidth*frameHeight*3 {
		return nil, errors.New("宿舍画面尺寸不符")
	}
	for i := 0; i < len(bgr); i += 3 {
		bgr[i], bgr[i+2] = bgr[i+2], bgr[i]
	}
	return &rgbImage{w: frameWidth, h: frameHeight, pix: bgr}, nil
}

func (img *rgbImage) pixel(x, y int) (r, g, b byte) {
	i := (y*img.w + x) * 3
	return img.pix[i], img.pix[i+1], img.pix[i+2]
}

func (img *rgbImage) crop(x, y, w, h int) *rgbImage {
	out := newRGBImage(w, h)
	for row := 0; row < h; row++ {
		srcStart := ((y+row)*img.w + x) * 3
		dstStart := row * w * 3
		copy(out.pix[dstStart:dstStart+w*3], img.pix[srcStart:srcStart+w*3])
	}
	return out
}

func (img *rgbImage) replace(src *rgbImage, dx, dy int) {
	for row := 0; row < src.h; row++ {
		dstY := dy + row
		if dstY < 0 || dstY >= img.h {
			continue
		}
		srcStart := row * src.w * 3
		dstStart := (dstY*img.w + dx) * 3
		copy(img.pix[dstStart:dstStart+src.w*3], src.pix[srcStart:srcStart+src.w*3])
	}
}

// resizeTriangle performs bilinear (triangle filter) upscaling/resampling,
// matching Rust imageops::resize(..., FilterType::Triangle).
func (img *rgbImage) resizeTriangle(dstW, dstH int) *rgbImage {
	out := newRGBImage(dstW, dstH)
	if img.w == 0 || img.h == 0 || dstW == 0 || dstH == 0 {
		return out
	}
	xScale := float64(img.w) / float64(dstW)
	yScale := float64(img.h) / float64(dstH)
	for dy := 0; dy < dstH; dy++ {
		sy := (float64(dy)+0.5)*yScale - 0.5
		if sy < 0 {
			sy = 0
		}
		y0 := int(math.Floor(sy))
		y1 := y0 + 1
		if y0 >= img.h-1 {
			y0 = img.h - 1
			y1 = img.h - 1
		}
		fy := sy - float64(y0)
		wy0 := 1.0 - fy
		wy1 := fy

		for dx := 0; dx < dstW; dx++ {
			sx := (float64(dx)+0.5)*xScale - 0.5
			if sx < 0 {
				sx = 0
			}
			x0 := int(math.Floor(sx))
			x1 := x0 + 1
			if x0 >= img.w-1 {
				x0 = img.w - 1
				x1 = img.w - 1
			}
			fx := sx - float64(x0)
			wx0 := 1.0 - fx
			wx1 := fx

			w00 := wx0 * wy0
			w10 := wx1 * wy0
			w01 := wx0 * wy1
			w11 := wx1 * wy1

			i00 := (y0*img.w + x0) * 3
			i10 := (y0*img.w + x1) * 3
			i01 := (y1*img.w + x0) * 3
			i11 := (y1*img.w + x1) * 3
			dst := (dy*dstW + dx) * 3
			for c := 0; c < 3; c++ {
				v := float64(img.pix[i00+c])*w00 +
					float64(img.pix[i10+c])*w10 +
					float64(img.pix[i01+c])*w01 +
					float64(img.pix[i11+c])*w11
				out.pix[dst+c] = clampByte(math.Round(v))
			}
		}
	}
	return out
}

func clampByte(v float64) byte {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return byte(v)
}

func (img *rgbImage) encodePNG() ([]byte, error) {
	rgba := image.NewRGBA(image.Rect(0, 0, img.w, img.h))
	for y := 0; y < img.h; y++ {
		for x := 0; x < img.w; x++ {
			src := (y*img.w + x) * 3
			dst := y*rgba.Stride + x*4
			rgba.Pix[dst] = img.pix[src]
			rgba.Pix[dst+1] = img.pix[src+1]
			rgba.Pix[dst+2] = img.pix[src+2]
			rgba.Pix[dst+3] = 255
		}
	}
	var buf bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := encoder.Encode(&buf, rgba); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func decodePNGFile(path string) (*rgbImage, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	decoded, err := png.Decode(f)
	if err != nil {
		return nil, err
	}
	return toRGBImage(decoded), nil
}

func toRGBImage(src image.Image) *rgbImage {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	out := newRGBImage(w, h)
	switch typed := src.(type) {
	case *image.NRGBA:
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				si := typed.PixOffset(b.Min.X+x, b.Min.Y+y)
				di := (y*w + x) * 3
				out.pix[di] = typed.Pix[si]
				out.pix[di+1] = typed.Pix[si+1]
				out.pix[di+2] = typed.Pix[si+2]
			}
		}
	case *image.RGBA:
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				si := typed.PixOffset(b.Min.X+x, b.Min.Y+y)
				di := (y*w + x) * 3
				out.pix[di] = typed.Pix[si]
				out.pix[di+1] = typed.Pix[si+1]
				out.pix[di+2] = typed.Pix[si+2]
			}
		}
	default:
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				c := color.NRGBAModel.Convert(src.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
				di := (y*w + x) * 3
				out.pix[di] = c.R
				out.pix[di+1] = c.G
				out.pix[di+2] = c.B
			}
		}
	}
	return out
}

type templates struct {
	rooms [2]*rgbImage
	faces [3]*rgbImage
}

func loadTemplates(layers []string, client string) (*templates, error) {
	read := func(name string) (*rgbImage, error) {
		rel := filepath.Join("resource", "template", "InfrastPic", filepath.FromSlash(name)+".png")
		var found string
		for i := len(layers) - 1; i >= 0 && found == ""; i-- {
			base := layers[i]
			roots := []string{filepath.Join(base, "resource", "global", client), base}
			for _, root := range roots {
				candidate := filepath.Join(root, rel)
				if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
					found = candidate
					break
				}
			}
		}
		if found == "" {
			return nil, fmt.Errorf("缺少基建模板 %s", name)
		}
		img, err := decodePNGFile(found)
		if err != nil {
			return nil, err
		}
		if img.w < 10 || img.w > 150 || img.h < 10 || img.h > 70 {
			return nil, errors.New("宿舍模板尺寸不支持")
		}
		return img, nil
	}

	var t templates
	var err error
	for i, name := range [2]string{"Facilities/DormMini", "Facilities/Dorm"} {
		if t.rooms[i], err = read(name); err != nil {
			return nil, err
		}
	}
	for i, name := range [3]string{"Smiley/SmileyOnRest", "Smiley/SmileyOnWork", "Smiley/SmileyOnDistract"} {
		if t.faces[i], err = read(name); err != nil {
			return nil, err
		}
	}
	return &t, nil
}

func (t *templates) roomsList(frame *rgbImage) ([]point, error) {
	rois := [2]rect{
		{232, 213, 690, 434},
		{400, 220, 880, 500},
	}
	for i, tmpl := range t.rooms {
		found := matchTemplate(frame, tmpl, rois[i], 1, 22)
		if len(found) == 0 {
			continue
		}
		slices.SortStableFunc(found, func(a, b hit) int {
			return cmp.Compare(a.y, b.y)
		})
		if len(found) > 4 {
			return nil, errors.New("宿舍位置不明确")
		}
		for j := 1; j < len(found); j++ {
			if found[j].y-found[j-1].y < 55 {
				return nil, errors.New("宿舍位置不明确")
			}
		}
		pts := make([]point, len(found))
		for j, h := range found {
			pts[j] = point{x: h.x + tmpl.w/2, y: h.y + tmpl.h/2}
		}
		return pts, nil
	}
	return nil, errors.New("未识别到宿舍入口")
}

type card struct {
	tired    bool
	portrait *rgbImage
}

func (c card) same(other card) bool {
	a := c.portrait.pix
	b := other.portrait.pix
	if len(a) != len(b) {
		return false
	}
	var sum int
	for i := range a {
		sum += absDiffByte(a[i], b[i])
	}
	return sum < 14*len(a)
}

// page detects operator mood cards in the unstationed list. The game pins the
// current room's selected cards even with the unstationed filter, so cards with
// a blue selection strip on their left edge are ignored.
func (t *templates) page(frame *rgbImage) ([]card, error) {
	type candidate struct {
		score int
		x, y  int
		tired bool
	}
	var cards []candidate
	for i, face := range t.faces {
		for _, roiY := range [2]int{280, 560} {
			for _, h := range matchTemplate(frame, face, rect{400, roiY, 880, 80}, 100, 24) {
				if h.x < 408 || h.x+117 > frameWidth {
					continue
				}
				blue := 0
				for row := h.y - 220; row < h.y-60; row++ {
					for col := h.x - 18; col < h.x-8; col++ {
						r, g, b := frame.pixel(col, row)
						if int(b) > int(r)+30 && g > r && b > g {
							blue++
						}
					}
				}
				if blue < 800 {
					cards = append(cards, candidate{score: h.score, x: h.x, y: h.y, tired: i != 0})
				}
			}
		}
	}
	// White outlines overlap across face templates. Use the closest colour
	// match for a card and reject ties between different moods.
	slices.SortFunc(cards, func(a, b candidate) int {
		if c := cmp.Compare(a.score, b.score); c != 0 {
			return c
		}
		if c := cmp.Compare(a.x, b.x); c != 0 {
			return c
		}
		if c := cmp.Compare(a.y, b.y); c != 0 {
			return c
		}
		return compareBool(a.tired, b.tired)
	})

	var unique []candidate
	for _, c := range cards {
		dupIdx := -1
		for idx, u := range unique {
			if absDiffInt(u.x, c.x) < 60 && absDiffInt(u.y, c.y) < 60 {
				dupIdx = idx
				break
			}
		}
		if dupIdx >= 0 {
			prev := unique[dupIdx]
			if prev.tired != c.tired && c.score <= prev.score+2 {
				return nil, errors.New("心情标识不明确")
			}
			continue
		}
		unique = append(unique, c)
	}
	if len(unique) == 0 || len(unique) > 12 {
		return nil, errors.New("未识别到未进驻干员")
	}
	slices.SortStableFunc(unique, func(a, b candidate) int {
		if c := cmp.Compare(a.x/32, b.x/32); c != 0 {
			return c
		}
		return cmp.Compare(a.y, b.y)
	})
	out := make([]card, len(unique))
	for i, u := range unique {
		out[i] = card{
			tired:    u.tired,
			portrait: frame.crop(u.x+6, u.y-180, 90, 76),
		}
	}
	return out, nil
}

// extendCards appends newly revealed cards after verifying sequence overlap
// with the previous page so a stuck scroll or skipped page is never miscounted.
func extendCards(cards *[]card, page []card) error {
	existing := *cards
	maxOverlap := min(len(page), len(existing))
	overlap := 0
	for n := maxOverlap; n >= 0; n-- {
		matched := true
		base := len(existing) - n
		for i := 0; i < n; i++ {
			if !existing[base+i].same(page[i]) {
				matched = false
				break
			}
		}
		if matched {
			overlap = n
			break
		}
	}
	if len(existing) > 0 && (overlap == 0 || overlap >= len(page)) {
		return errors.New("未能确认未进驻列表翻页")
	}
	*cards = append(existing, page[overlap:]...)
	return nil
}

type sample struct {
	offset  int
	r, g, b byte
}

// matchTemplate finds non-overlapping template matches in roi by mean absolute
// colour error on non-masked pixels, using bright anchors and distributed
// subsampling to reject unrelated positions early.
func matchTemplate(frame, icon *rgbImage, roi rect, mask byte, limit int) []hit {
	if roi.x < 0 || roi.y < 0 || roi.w <= 0 || roi.h <= 0 ||
		roi.x+roi.w > frame.w || roi.y+roi.h > frame.h ||
		icon.w <= 0 || icon.h <= 0 || icon.w > roi.w || icon.h > roi.h {
		return nil
	}
	var samples []sample
	for v := 0; v < icon.h; v++ {
		for u := 0; u < icon.w; u++ {
			r, g, b := icon.pixel(u, v)
			if (int(r)+int(g)+int(b))/3 >= int(mask) {
				samples = append(samples, sample{
					offset: (v*frame.w + u) * 3,
					r:      r,
					g:      g,
					b:      b,
				})
			}
		}
	}
	if len(samples) < 24 {
		return nil
	}

	step := len(samples) / 24
	bright := slices.Clone(samples)
	slices.SortFunc(bright, func(a, b sample) int {
		sumA := int(a.r) + int(a.g) + int(a.b)
		sumB := int(b.r) + int(b.g) + int(b.b)
		return cmp.Compare(sumB, sumA)
	})
	anchorSpan := max(len(bright)/12, 4)
	anchorStep := max(len(bright)/48, 1)
	anchors := make([]sample, 0, 4)
	for i := 0; i < anchorSpan && i < len(bright) && len(anchors) < 4; i += anchorStep {
		anchors = append(anchors, bright[i])
	}

	data := frame.pix
	type scored struct {
		score, col, row int
	}
	var candidates []scored
	anchorLimit := 4 * 3 * 60
	coarseLimit := 24 * 3 * (limit + 5)
	denom := len(samples) * 3

	for row := roi.y; row <= roi.y+roi.h-icon.h; row++ {
		for col := roi.x; col <= roi.x+roi.w-icon.w; col++ {
			start := (row*frame.w + col) * 3
			anchorErr := 0
			for _, s := range anchors {
				a := start + s.offset
				anchorErr += absDiffByte(data[a], s.r) + absDiffByte(data[a+1], s.g) + absDiffByte(data[a+2], s.b)
			}
			if anchorErr > anchorLimit {
				continue
			}

			coarseErr := 0
			for k, idx := 0, 0; k < 24 && idx < len(samples); k, idx = k+1, idx+step {
				s := samples[idx]
				a := start + s.offset
				coarseErr += absDiffByte(data[a], s.r) + absDiffByte(data[a+1], s.g) + absDiffByte(data[a+2], s.b)
			}
			if coarseErr > coarseLimit {
				continue
			}

			totalErr := 0
			for _, s := range samples {
				a := start + s.offset
				totalErr += absDiffByte(data[a], s.r) + absDiffByte(data[a+1], s.g) + absDiffByte(data[a+2], s.b)
			}
			score := totalErr / denom
			if score <= limit {
				candidates = append(candidates, scored{score: score, col: col, row: row})
			}
		}
	}

	slices.SortFunc(candidates, func(a, b scored) int {
		if c := cmp.Compare(a.score, b.score); c != 0 {
			return c
		}
		if c := cmp.Compare(a.col, b.col); c != 0 {
			return c
		}
		return cmp.Compare(a.row, b.row)
	})

	var hits []hit
	for _, c := range candidates {
		overlaps := false
		for _, h := range hits {
			if absDiffInt(c.col, h.x) < icon.w && absDiffInt(c.row, h.y) < icon.h {
				overlaps = true
				break
			}
		}
		if !overlaps {
			hits = append(hits, hit{x: c.col, y: c.row, score: c.score})
		}
	}
	return hits
}

func parseSeconds(s string) (int64, bool) {
	normalized := strings.ReplaceAll(strings.ReplaceAll(s, "：", ":"), " ", "")
	parts := strings.Split(normalized, ":")
	if len(parts) != 3 {
		return 0, false
	}
	var vals [3]int64
	for i, part := range parts {
		if len(part) != 2 || part[0] < '0' || part[0] > '9' || part[1] < '0' || part[1] > '9' {
			return 0, false
		}
		v, err := strconv.ParseInt(part, 10, 64)
		if err != nil {
			return 0, false
		}
		vals[i] = v
	}
	h, m, sec := vals[0], vals[1], vals[2]
	if h >= 24 || m >= 60 || sec >= 60 {
		return 0, false
	}
	return 3600*h + 60*m + sec, true
}

type recognizeFunc func(ctx context.Context, png []byte, language string) ([]vision.Text, error)

// scanBeds reads three bed cards above the fold (bottom == false) or the final
// two cards after scrolling (bottom == true). An unreadable or empty bed is
// never treated as ready unless its full mood bar is verified.
func scanBeds(ctx context.Context, frame *rgbImage, bottom bool, now time.Time, o ops) ([]time.Time, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	now = normalizeTime(now)
	var rows [][2]int
	if bottom {
		rows = [][2]int{{410, 457}, {549, 596}}
	} else {
		rows = [][2]int{{146, 192}, {285, 332}, {425, 472}}
	}

	// MaaCore stretches every input to 1280×720. Center each clock on a
	// full-size canvas to preserve both aspect ratio and the row mapping.
	strip := newRGBImage(1280, 720)
	boxes := make([][4]int, len(rows))
	tryLines := o.lines != nil
	allowFile := true
	for i, row := range rows {
		clock := frame.crop(1085, row[1]-17, 120, 34)
		// Skip the speculative pass on a full bar or a nearly uniform crop.
		// Only the original scan can decide readiness on these pages.
		if tryLines {
			visible, strong := clock.clockContrast()
			tryLines = visible && !fullMoodBar(frame, row[0])
			allowFile = allowFile && strong
		}
		boxes[i] = [4]int{400, (2*i+1)*360/len(rows) - 68, 480, 136}
		strip.replace(clock.resizeTriangle(480, 136), boxes[i][0], boxes[i][1])
	}
	encode := sync.OnceValues(strip.encodePNG)
	if tryLines {
		input := maacore.LineFrame{RGB: strip.pix}
		if allowFile {
			input.PNG = encode
		}
		words, err := vision.CoreLines(ctx, o.lines, input, boxes)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err == nil && len(words) == len(rows) {
			if clocks := positiveClocks(words, now); clocks != nil {
				return clocks, nil
			}
		}
	}
	pngBytes, err := encode()
	if err != nil {
		return nil, err
	}
	texts, err := o.recognize(ctx, pngBytes, "en-US")
	if err != nil {
		return nil, fmt.Errorf("宿舍倒计时识别失败: %w", err)
	}
	times := make([]*int64, len(rows))
	for _, item := range texts {
		if item.Confidence < 0.7 || math.IsNaN(item.Y) || math.IsInf(item.Y, 0) || item.Y < 0 || item.Y >= 720 {
			continue
		}
		i := int(math.Floor(item.Y * float64(len(rows)) / 720.0))
		if i < 0 || i >= len(rows) {
			continue
		}
		if sec, ok := parseSeconds(item.Value); ok {
			v := sec
			times[i] = &v
		}
	}

	out := make([]time.Time, len(rows))
	for i, row := range rows {
		var sec int64
		if times[i] != nil {
			sec = *times[i]
		} else if fullMoodBar(frame, row[0]) {
			sec = 0
		} else {
			return nil, errors.New("床位空缺或倒计时不完整")
		}
		out[i] = now.Add(time.Duration(sec) * time.Second)
	}
	return out, nil
}

// The file ABI reloads both models for every request, so restrict speculative
// file batches to bright, high-contrast digits. Neither result can authorize
// a bed rotation. A real OCR result is still required.
func (img *rgbImage) clockContrast() (visible, strong bool) {
	lo, hi := 3*255, 0
	for i := 0; i < len(img.pix); i += 3 {
		value := int(img.pix[i]) + int(img.pix[i+1]) + int(img.pix[i+2])
		lo, hi = min(lo, value), max(hi, value)
		if hi >= 3*200 && hi-lo >= 3*80 {
			return true, true
		}
	}
	return hi-lo >= 3*8, false
}

// A fast pass may schedule future checks only. Never infer an available bed
// from a blank, zero, ambiguous or low-confidence single-line observation.
func positiveClocks(words []vision.Text, now time.Time) []time.Time {
	clocks := make([]time.Time, len(words))
	for i, word := range words {
		sec, ok := parseSeconds(word.Value)
		if !ok || sec <= 0 || !(word.Confidence >= .99 && word.Confidence <= 1) {
			return nil
		}
		clocks[i] = now.Add(time.Duration(sec) * time.Second)
	}
	return clocks
}

func fullMoodBar(frame *rgbImage, bar int) bool {
	lit := func(y int) int {
		count := 0
		for x := 981; x < 1186; x++ {
			r, g, b := frame.pixel(x, y)
			if r > 200 && g > 200 && b > 200 {
				count++
			}
		}
		return count
	}
	for y := bar - 1; y <= bar+1; y++ {
		if lit(y) >= 203 && lit(y-8) < 180 && lit(y+8) < 180 {
			return true
		}
	}
	return false
}

func absDiffByte(a, b byte) int {
	if a >= b {
		return int(a - b)
	}
	return int(b - a)
}

func absDiffInt(a, b int) int {
	if a >= b {
		return a - b
	}
	return b - a
}

func compareBool(a, b bool) int {
	switch {
	case !a && b:
		return -1
	case a && !b:
		return 1
	default:
		return 0
	}
}
