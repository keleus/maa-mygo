// Package shift parses, matches, and non-destructively edits infrastructure
// shift schedule JSON files.
package shift

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"
)

// MaxFileSize is the maximum allowed shift schedule file size (32 MB).
const MaxFileSize int64 = 32 << 20

// RuntimeFileSize is the smaller limit for documents submitted to MaaCore.
const RuntimeFileSize = 16 << 20

var (
	// ErrNoMatchingPlan indicates that no shift plan covers the requested time.
	ErrNoMatchingPlan = errors.New("当前时间不在排班表的任一时段内")
	// ErrExternallyModified indicates that the file on disk changed after Open.
	ErrExternallyModified = errors.New("排班表已在外部更改，请另存副本或重新打开")
	// ErrCopyOnly indicates that an in-place save was attempted on a builtin or external table.
	ErrCopyOnly = errors.New("请先将排班表另存到 MaaMac 配置目录")
	// ErrReadOnly indicates that the target shift copy is read-only.
	ErrReadOnly = errors.New("排班表副本为只读文件")
)

// Plan describes one shift option and its active time periods.
type Plan struct {
	Name    string
	Periods []Period
}

// Covers reports whether any period in p covers the wall-clock hour and minute
// of at (in at's location, matching at minute precision even for files with seconds).
func (p Plan) Covers(at time.Time) bool {
	return p.CoversClock(at.Hour(), at.Minute())
}

// CoversClock reports whether any period in p covers the given hour and minute.
func (p Plan) CoversClock(hour, minute int) bool {
	for _, period := range p.Periods {
		if period.CoversClock(hour, minute) {
			return true
		}
	}
	return false
}

// Label formats the plan name together with all its time intervals for display.
func (p Plan) Label() string {
	var b strings.Builder
	b.WriteString(p.Name)
	for _, period := range p.Periods {
		day := ""
		if period.CrossesMidnight() {
			day = "次日 "
		}
		fmt.Fprintf(&b, "  %s–%s%s", period[0].String(), day, period[1].String())
	}
	return b.String()
}

// Table is the parsed view of a shift schedule file.
type Table struct {
	Key   string
	Title string
	Plans []Plan
}

// HasPeriods reports whether any plan has at least one period.
func (t *Table) HasPeriods() bool {
	for _, p := range t.Plans {
		if len(p.Periods) > 0 {
			return true
		}
	}
	return false
}

// Select returns the 0-based index of the first plan covering now's wall-clock
// hour and minute, or ErrNoMatchingPlan.
func (t *Table) Select(now time.Time) (int, error) {
	for i, p := range t.Plans {
		if p.Covers(now) {
			return i, nil
		}
	}
	return -1, ErrNoMatchingPlan
}

// ResolvePath resolves a builtin:// shift reference against layered resource
// directories (later layers take precedence) or returns a direct path as-is.
func ResolvePath(layers []string, ref string) (string, error) {
	if ref == "" {
		return "", errors.New("未选择排班表")
	}
	if name, builtin := strings.CutPrefix(ref, "builtin://"); builtin {
		if name == "" || name == "." || name == ".." || filepath.Base(name) != name ||
			strings.ContainsAny(name, `/\`) || !strings.HasSuffix(name, ".json") {
			return "", errors.New("排班表名称无效")
		}
		for _, root := range slices.Backward(layers) {
			dir := filepath.Join(root, "resource", "custom_infrast")
			if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
				continue
			}
			candidate := filepath.Join(dir, name)
			if info, err := os.Lstat(candidate); err == nil && info.Mode().IsRegular() {
				return candidate, nil
			}
		}
		return "", errors.New("当前资源版本未提供此排班表，请重新选择")
	}
	return ref, nil
}

// IsCopy reports whether path is a non-symlink regular file directly inside
// <home>/custom_infrast (where custom_infrast itself is not a symlink).
func IsCopy(home, path string) bool {
	if home == "" || path == "" {
		return false
	}
	dir := filepath.Join(home, "custom_infrast")
	dirInfo, err := os.Lstat(dir)
	if err != nil || !dirInfo.IsDir() {
		return false
	}
	parent := filepath.Dir(path)
	parentInfo, err := os.Lstat(parent)
	if err != nil || !parentInfo.IsDir() {
		return false
	}
	if !os.SameFile(dirInfo, parentInfo) {
		return false
	}
	fileInfo, err := os.Lstat(path)
	if err != nil || !fileInfo.Mode().IsRegular() {
		return false
	}
	return true
}

// Read parses a shift schedule from a resolved file path in tolerant read-only
// mode (invalid individual period entries are skipped, matching Rust Shift::read).
func Read(path string) (*Table, error) {
	return ReadManaged("", "", path)
}

// ReadManaged keeps the original reference and hides generated UUID suffixes
// for managed copies. Its matching rules are identical to Read.
func ReadManaged(home, key, path string) (*Table, error) {
	if path == "" {
		return nil, errors.New("未选择排班表")
	}
	_, data, err := readShiftFile(path)
	if err != nil {
		return nil, err
	}
	doc, err := scanDocument(data)
	if err != nil {
		return nil, err
	}
	return buildTable(doc, path, key, IsCopy(home, path))
}

// Select reads the shift schedule at the already-resolved real path and returns
// the 0-based index of the first plan covering now's wall-clock time.
func Select(path string, now time.Time) (int, error) {
	tbl, err := Read(path)
	if err != nil {
		return -1, err
	}
	return tbl.Select(now)
}

// Draft is a private editable working copy of a shift schedule. The source file
// remains untouched until Save, SaveCopy, or SaveManagedCopy is called.
type Draft struct {
	source   string // canonical path of the opened file
	keyPath  string // original path used to open (for external swap detection)
	original []byte // exact bytes read at open (or last successful in-place save)

	Table    Table
	CopyOnly bool
}

// Open loads a resolved shift schedule file into an editable Draft with strict
// period validation. Files opened with Open allow in-place Save (guarded by
// external-modification checks).
func Open(path string) (*Draft, error) {
	return openDraft("", path, path, false)
}

// OpenManaged loads a shift schedule file with MaaMac managed-copy semantics:
// builtin:// references and files outside <home>/custom_infrast (including
// symlinks) are marked CopyOnly, and untitled copies strip their trailing UUID.
func OpenManaged(home, key, resolvedPath string) (*Draft, error) {
	return openDraft(home, key, resolvedPath, true)
}

func openDraft(home, key, path string, managed bool) (*Draft, error) {
	if path == "" {
		return nil, errors.New("未选择排班表")
	}
	source, data, err := readShiftFile(path)
	if err != nil {
		return nil, err
	}
	doc, err := scanDocument(data)
	if err != nil {
		return nil, err
	}
	if doc.duplicatePlans {
		return nil, errors.New("排班表包含重复的 plans 字段")
	}
	isCopy := managed && IsCopy(home, path)
	tbl, err := buildTable(doc, path, key, isCopy)
	if err != nil {
		return nil, err
	}
	// The read-only preview tolerates broken periods. Never write that filtered
	// list back over an unrecognized entry or extra fields.
	for i, plan := range tbl.Plans {
		ps := doc.plans[i]
		if !ps.isObject || !ps.periodValid || len(ps.pairs) != len(plan.Periods) {
			return nil, fmt.Errorf("「%s」的 period 格式有误，请检查每个时段的开始和结束时间", plan.Name)
		}
	}
	copyOnly := false
	if managed {
		copyOnly = strings.HasPrefix(key, "builtin://") || !isCopy
	}
	return &Draft{
		source:   source,
		keyPath:  path,
		original: data,
		Table:    *tbl,
		CopyOnly: copyOnly,
	}, nil
}

// Clone creates an independent set of editable periods. All drafts can share
// the immutable original JSON because Save replaces that buffer wholesale.
func (d *Draft) Clone() *Draft {
	copy := *d
	copy.Table.Plans = slices.Clone(d.Table.Plans)
	for i := range copy.Table.Plans {
		copy.Table.Plans[i].Periods = slices.Clone(d.Table.Plans[i].Periods)
	}
	return &copy
}

// Source returns the canonical path of the opened shift file.
func (d *Draft) Source() string { return d.source }

// Original returns a copy of the exact bytes loaded from disk (or last saved).
func (d *Draft) Original() []byte { return bytes.Clone(d.original) }

// HasPeriods reports whether any plan currently has at least one period.
func (d *Draft) HasPeriods() bool { return d.Table.HasPeriods() }

// SharedWith reports whether this managed draft refers to the same underlying
// file as any of the given Infrast filename references from other profiles.
func (d *Draft) SharedWith(otherRefs []string) bool {
	if d.CopyOnly {
		return false
	}
	for _, ref := range otherRefs {
		if ref == "" {
			continue
		}
		if d.Table.Key != "" && ref == d.Table.Key {
			return true
		}
		if !strings.HasPrefix(ref, "builtin://") {
			if resolved, err := filepath.EvalSymlinks(ref); err == nil && resolved == d.source {
				return true
			}
		}
	}
	return false
}

// Offset shifts every period endpoint in every plan by delta.
func (d *Draft) Offset(delta time.Duration) {
	for i := range d.Table.Plans {
		for row := range d.Table.Plans[i].Periods {
			for side := 0; side < 2; side++ {
				d.Table.Plans[i].Periods[row][side] = d.Table.Plans[i].Periods[row][side].Shifted(delta)
			}
		}
	}
}

// FillDayGaps preserves every existing period's start time and extends or trims
// its end time to the minute immediately before the next period's effective
// start time around the 24-hour clock, eliminating all gaps and overlaps.
func (d *Draft) FillDayGaps() error {
	type entry struct {
		plan, row int
		startMin  int
	}
	var entries []entry
	for i, plan := range d.Table.Plans {
		for j, period := range plan.Periods {
			// A second-precision start rounds up to the first covered minute,
			// matching CoversClock (with 23:59:xx wrapping to 00:00).
			startMin := ((period[0].ClockSeconds() + 59) / 60) % 1440
			entries = append(entries, entry{plan: i, row: j, startMin: startMin})
		}
	}
	if len(entries) == 0 {
		return errors.New("排班表尚未设置时段")
	}
	slices.SortStableFunc(entries, func(a, b entry) int {
		return a.startMin - b.startMin
	})
	for k := 1; k < len(entries); k++ {
		if entries[k].startMin == entries[k-1].startMin {
			return errors.New("存在相同的开始时间，请先错开各时段的开始时间")
		}
	}
	for k, e := range entries {
		nextStart := entries[(k+1)%len(entries)].startMin
		endMin := (nextStart - 1 + 1440) % 1440
		end := &d.Table.Plans[e.plan].Periods[e.row][1]
		if end.ClockSeconds() != endMin*60 {
			*end = Time{kind: timeMinute, hour: endMin / 60, minute: endMin % 60}
		}
	}
	return nil
}

// Set updates one period endpoint (side 0 = start, side 1 = end). When linked
// is true, every endpoint across all plans shifts by the same clock delta first.
func (d *Draft) Set(planIdx, rowIdx, side int, t Time, linked bool) error {
	if planIdx < 0 || planIdx >= len(d.Table.Plans) {
		return errors.New("排班方案下标越界")
	}
	periods := d.Table.Plans[planIdx].Periods
	if rowIdx < 0 || rowIdx >= len(periods) {
		return errors.New("时段下标越界")
	}
	if side != 0 && side != 1 {
		return errors.New("时段端点下标无效")
	}
	old := periods[rowIdx][side]
	if linked {
		delta := time.Duration(t.ClockSeconds()-old.ClockSeconds()) * time.Second
		d.Offset(delta)
	}
	d.Table.Plans[planIdx].Periods[rowIdx][side] = t
	return nil
}

// Add appends a new suggested period to planIdx. For a plan without periods, it
// offers a non-overlapping slice of the 24-hour day; otherwise it continues one
// minute after the last period's end for one hour.
func (d *Draft) Add(planIdx int) error {
	count := len(d.Table.Plans)
	if planIdx < 0 || planIdx >= count {
		return errors.New("排班方案下标越界")
	}
	plan := &d.Table.Plans[planIdx]
	var startMin, endMin int
	if len(plan.Periods) > 0 {
		lastEnd := plan.Periods[len(plan.Periods)-1][1]
		startMin = lastEnd.ClockSeconds()/60 + 1
		endMin = startMin + 59
	} else {
		startMin = planIdx * 1440 / count
		endMin = (planIdx+1)*1440/count - 1
		if endMin < 0 {
			endMin = 0
		}
	}
	at := func(m int) Time {
		m = ((m % 1440) + 1440) % 1440
		return Time{kind: timeMinute, hour: m / 60, minute: m % 60}
	}
	plan.Periods = append(plan.Periods, Period{at(startMin), at(endMin)})
	return nil
}

// Remove deletes period rowIdx from planIdx.
func (d *Draft) Remove(planIdx, rowIdx int) error {
	if planIdx < 0 || planIdx >= len(d.Table.Plans) {
		return errors.New("排班方案下标越界")
	}
	periods := d.Table.Plans[planIdx].Periods
	if rowIdx < 0 || rowIdx >= len(periods) {
		return errors.New("时段下标越界")
	}
	d.Table.Plans[planIdx].Periods = slices.Delete(periods, rowIdx, rowIdx+1)
	return nil
}

// Render produces the updated JSON bytes by replacing only the changed period
// tokens in the original file bytes.
func (d *Draft) Render() ([]byte, error) {
	return renderDocument(d.original, d.Table.Plans)
}

// Dirty reports whether the rendered document differs from the original bytes.
func (d *Draft) Dirty() (bool, error) {
	rendered, err := d.Render()
	if err != nil {
		return false, err
	}
	return !bytes.Equal(rendered, d.original), nil
}

// Save writes the edited document back in place to the source file, refusing if
// the draft is CopyOnly, if the path was externally replaced, if the file is
// read-only, or if the file's bytes changed on disk since Open/last Save.
func (d *Draft) Save() error {
	if d.CopyOnly {
		return ErrCopyOnly
	}
	rendered, err := d.Render()
	if err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(d.keyPath)
	if err != nil || resolved != d.source {
		return ErrExternallyModified
	}
	if bytes.Equal(rendered, d.original) {
		return nil
	}
	if err := writeFile(d.source, rendered, d.original); err != nil {
		return err
	}
	d.original = rendered
	return nil
}

// SaveCopy renders the draft and atomically writes it to destPath without
// overwriting an existing file.
func (d *Draft) SaveCopy(destPath string) error {
	rendered, err := d.Render()
	if err != nil {
		return err
	}
	return writeFile(destPath, rendered, nil)
}

// SaveManagedCopy renders the draft and saves it as a new non-clobbering copy
// inside <home>/custom_infrast, returning the created file path.
func (d *Draft) SaveManagedCopy(home string, rooms ...Room) (string, error) {
	source, err := d.withRooms(rooms)
	if err != nil {
		return "", err
	}
	rendered, err := renderDocument(source, d.Table.Plans)
	if err != nil {
		return "", err
	}
	return writeManagedCopy(home, d.Table.Title, rendered)
}

// CopyOriginalToManaged writes the exact unedited original bytes as a new
// managed copy inside <home>/custom_infrast (for importing an external table).
func (d *Draft) CopyOriginalToManaged(home string) (string, error) {
	return writeManagedCopy(home, d.Table.Title, d.original)
}

func buildTable(doc *docSpans, path, key string, isCopy bool) (*Table, error) {
	if !doc.hasPlansArray || len(doc.plans) == 0 {
		return nil, errors.New("排班表缺少方案")
	}
	title := doc.title
	if !doc.hasTitle {
		var ok bool
		title, ok = fileTitle(path, isCopy)
		if !ok {
			return nil, errors.New("排班表缺少标题")
		}
	} else if isCopy {
		// An optional local label lives in the managed filename. Keep the
		// author's title intact, including characters unsafe in filenames.
		stem := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		if label, ok := copyLabel(stem); ok && label != sanitizeCopyTitle(title) {
			title = label
		}
	}
	plans := make([]Plan, 0, len(doc.plans))
	for i, ps := range doc.plans {
		name := ps.name
		if !ps.hasName {
			name = fmt.Sprintf("第 %d 班", i+1)
		}
		var periods []Period
		for _, pair := range ps.pairs {
			t0, ok0 := parseFileTime(pair.raw[0], false)
			t1, ok1 := parseFileTime(pair.raw[1], true)
			if ok0 && ok1 {
				periods = append(periods, Period{t0, t1})
			}
		}
		plans = append(plans, Plan{Name: name, Periods: periods})
	}
	return &Table{Key: key, Title: title, Plans: plans}, nil
}

func fileTitle(path string, isCopy bool) (string, bool) {
	base := filepath.Base(path)
	if base == "" || base == "." || base == "/" || base == string(filepath.Separator) {
		return "", false
	}
	stem := base
	if dot := strings.LastIndexByte(base, '.'); dot > 0 {
		stem = base[:dot]
	}
	if isCopy {
		if name, ok := copyLabel(stem); ok {
			return name, true
		}
	}
	return stem, true
}

func copyLabel(stem string) (string, bool) {
	const uuidLen = 36
	if len(stem) > uuidLen+1 {
		split := len(stem) - uuidLen
		prefix, id := stem[:split], stem[split:]
		if name, ok := strings.CutSuffix(prefix, "-"); ok && isHyphenatedUUID(id) {
			return name, true
		}
	}
	return "", false
}

func isHyphenatedUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
				return false
			}
		}
	}
	return true
}

func sanitizeCopyTitle(title string) string {
	var b strings.Builder
	count := 0
	for _, r := range title {
		if count >= 40 {
			break
		}
		count++
		if unicode.IsControl(r) || r == '/' || r == ':' || r == '\\' {
			continue
		}
		b.WriteRune(r)
	}
	name := strings.TrimSpace(b.String())
	name = strings.TrimLeft(name, ".")
	name = strings.TrimSpace(name)
	if name == "" {
		return "排班表"
	}
	return name
}

// ValidateCopyLabel accepts an empty label to retain the original title.
func ValidateCopyLabel(label string) error {
	label = strings.TrimSpace(label)
	if label != "" && sanitizeCopyTitle(label) != label {
		return errors.New("副本名限 40 个字符，不能以点开头或包含斜杠、冒号和控制字符")
	}
	return nil
}

func newUUIDv4() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

func writeManagedCopy(home, title string, data []byte) (string, error) {
	if len(data) > RuntimeFileSize {
		return "", errors.New("排班表超过 16 MB，无法用于基建换班")
	}
	if home == "" {
		return "", errors.New("未指定配置目录")
	}
	dir := filepath.Join(home, "custom_infrast")
	if info, err := os.Lstat(dir); err == nil {
		if !info.IsDir() {
			return "", errors.New("排班表副本目录不能是符号链接")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	id, err := newUUIDv4()
	if err != nil {
		return "", err
	}
	name := sanitizeCopyTitle(title)
	dest := filepath.Join(dir, fmt.Sprintf("%s-%s.json", name, id))
	if err := writeFile(dest, data, nil); err != nil {
		return "", fmt.Errorf("无法保存排班表副本: %w", err)
	}
	return dest, nil
}

func readShiftFile(path string) (string, []byte, error) {
	source, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", nil, fmt.Errorf("找不到排班表: %w", err)
	}
	f, err := os.OpenFile(source, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", nil, fmt.Errorf("无法读取排班表: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", nil, fmt.Errorf("无法读取排班表: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() > MaxFileSize {
		return "", nil, errors.New("请选择不超过 32 MB 的排班表文件")
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxFileSize+1))
	if err != nil {
		return "", nil, fmt.Errorf("无法读取排班表: %w", err)
	}
	if int64(len(data)) > MaxFileSize {
		return "", nil, errors.New("请选择不超过 32 MB 的排班表文件")
	}
	return source, data, nil
}

func writeFile(path string, data, original []byte) error {
	if path == "" {
		return errors.New("排班表没有上级目录")
	}
	dir := filepath.Dir(path)
	if dir == "" {
		return errors.New("排班表没有上级目录")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".maamac-shift-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}

	if original != nil {
		info, err := os.Lstat(path)
		if err != nil {
			_ = tmp.Close()
			if errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("%w: 找不到排班表副本", ErrExternallyModified)
			}
			return err
		}
		if !info.Mode().IsRegular() {
			_ = tmp.Close()
			return ErrExternallyModified
		}
		if info.Mode().Perm()&0o222 == 0 {
			_ = tmp.Close()
			return ErrReadOnly
		}
		if err := tmp.Chmod(info.Mode().Perm()); err != nil {
			_ = tmp.Close()
			return err
		}
		if info.Size() != int64(len(original)) {
			_ = tmp.Close()
			return ErrExternallyModified
		}
		current, err := readRegularNoFollow(path, info)
		if err != nil {
			_ = tmp.Close()
			return err
		}
		if !bytes.Equal(current, original) {
			_ = tmp.Close()
			return ErrExternallyModified
		}
		if err := tmp.Close(); err != nil {
			return err
		}
		if err := os.Rename(tmpName, path); err != nil {
			return err
		}
		keep = true
		return nil
	}

	if err := tmp.Close(); err != nil {
		return err
	}
	// Atomic noclobber creation: fail with os.ErrExist if path already exists.
	if err := os.Link(tmpName, path); err != nil {
		return err
	}
	_ = os.Remove(tmpName)
	keep = true
	return nil
}

func readRegularNoFollow(path string, expected os.FileInfo) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, ErrExternallyModified
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(expected, info) {
		return nil, ErrExternallyModified
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxFileSize+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > MaxFileSize {
		return nil, ErrExternallyModified
	}
	return data, nil
}
