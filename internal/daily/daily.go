// Package daily records per-profile combat history in MaaWpfGui v1 format
// (results/<profile-id>/DailyReport/YYYY-MM-DD.json) and computes summaries
// and drop-cost rankings on demand.
package daily

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	formatVersion    = 1
	maxDailyFileSize = 16 << 20
	maxStageBytes    = 256
	maxItemIDBytes   = 128
	maxProfileIDLen  = 128
)

var (
	zoneUTC8 = time.FixedZone("UTC+8", 8*3600)
	zoneUTC9 = time.FixedZone("UTC+9", 9*3600)
	zoneEN   = time.FixedZone("UTC-7", -7*3600)
)

// ServerTime converts t to the fixed server timezone for client.
func ServerTime(t time.Time, client string) time.Time {
	switch client {
	case "YoStarEN":
		return t.In(zoneEN)
	case "YoStarJP", "YoStarKR":
		return t.In(zoneUTC9)
	default:
		return t.In(zoneUTC8)
	}
}

// GameDay returns the YYYY-MM-DD game day for t in client's server timezone.
// Game days roll over at 04:00 server time.
func GameDay(t time.Time, client string) string {
	return ServerTime(t, client).Add(-4 * time.Hour).Format(time.DateOnly)
}

// Session mirrors the v1 DailyReport session schema used by MaaWpfGui and Rust MaaMac.
type Session struct {
	Stage                 string            `json:"stage"`
	StartTime             time.Time         `json:"startTime"`
	EndTime               *time.Time        `json:"endTime"`
	Times                 uint32            `json:"times"`
	Rounds                uint32            `json:"rounds"`
	Sanity                uint32            `json:"sanity"`
	MedicinesUsed         uint32            `json:"medicinesUsed"`
	ExpiringMedicinesUsed uint32            `json:"expiringMedicinesUsed"`
	StonesUsed            uint32            `json:"stonesUsed"`
	Drops                 map[string]uint32 `json:"drops"`
}

// Empty reports whether the session recorded no battles, drops, or supplies.
func (s Session) Empty() bool {
	return s.Times == 0 &&
		len(s.Drops) == 0 &&
		s.MedicinesUsed == 0 &&
		s.ExpiringMedicinesUsed == 0 &&
		s.StonesUsed == 0
}

func (s Session) clone() Session {
	out := s
	out.StartTime = s.StartTime.UTC().Round(0)
	if s.EndTime != nil {
		end := s.EndTime.UTC().Round(0)
		out.EndTime = &end
	}
	out.Drops = make(map[string]uint32, len(s.Drops))
	for k, v := range s.Drops {
		out.Drops[k] = v
	}
	return out
}

type dayFile struct {
	Version  uint32    `json:"version"`
	Sessions []Session `json:"sessions"`
}

type rawDayFile struct {
	Version  *uint32      `json:"version"`
	Sessions []rawSession `json:"sessions"`
}

type rawSession struct {
	Stage                 *string           `json:"stage"`
	StartTime             *time.Time        `json:"startTime"`
	EndTime               *time.Time        `json:"endTime"`
	Times                 *uint32           `json:"times"`
	Rounds                uint32            `json:"rounds"`
	Sanity                *uint32           `json:"sanity"`
	MedicinesUsed         uint32            `json:"medicinesUsed"`
	ExpiringMedicinesUsed uint32            `json:"expiringMedicinesUsed"`
	StonesUsed            uint32            `json:"stonesUsed"`
	Drops                 map[string]uint32 `json:"drops"`
}

func hasControl(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func validProfileID(id string) bool {
	if id == "" || len(id) > maxProfileIDLen {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_'
		if !ok {
			return false
		}
	}
	return true
}

func validateHome(home string) (string, error) {
	if strings.TrimSpace(home) == "" || !filepath.IsAbs(home) || strings.ContainsRune(home, 0) {
		return "", errors.New("数据目录路径无效")
	}
	clean := filepath.Clean(home)
	info, err := os.Lstat(clean)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err == nil && !info.IsDir() {
		return "", errors.New("数据目录无效或为符号链接")
	}
	return clean, nil
}

// Directory returns <home>/results/<profileID>/DailyReport after validating path safety.
func Directory(home, profileID string) (string, error) {
	root, err := validateHome(home)
	if err != nil {
		return "", err
	}
	if !validProfileID(profileID) {
		return "", errors.New("配置 ID 路径无效")
	}
	return filepath.Join(root, "results", profileID, "DailyReport"), nil
}

func checkDirNoSymlink(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, fmt.Errorf("%s 应为目录，不能为符号链接或文件", filepath.Base(path))
	}
	return true, nil
}

func existingDailyDir(home, profileID string) (string, bool, error) {
	root, err := validateHome(home)
	if err != nil {
		return "", false, err
	}
	if !validProfileID(profileID) {
		return "", false, errors.New("配置 ID 路径无效")
	}
	cur := root
	for _, step := range []string{"", "results", profileID, "DailyReport"} {
		if step != "" {
			cur = filepath.Join(cur, step)
		}
		ok, err := checkDirNoSymlink(cur)
		if err != nil {
			return "", false, err
		}
		if !ok {
			return "", false, nil
		}
	}
	return cur, true, nil
}

func ensureDailyDir(home, profileID string) (string, error) {
	root, err := validateHome(home)
	if err != nil {
		return "", err
	}
	if !validProfileID(profileID) {
		return "", errors.New("配置 ID 路径无效")
	}
	if ok, err := checkDirNoSymlink(root); err != nil {
		return "", err
	} else if !ok {
		if err := os.MkdirAll(root, 0o700); err != nil {
			return "", err
		}
	}
	cur := root
	for _, step := range []string{"results", profileID, "DailyReport"} {
		cur = filepath.Join(cur, step)
		ok, err := checkDirNoSymlink(cur)
		if err != nil {
			return "", err
		}
		if !ok {
			if err := os.Mkdir(cur, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
				return "", err
			}
			if ok2, err := checkDirNoSymlink(cur); err != nil || !ok2 {
				if err != nil {
					return "", err
				}
				return "", fmt.Errorf("无法创建目录 %s", filepath.Base(cur))
			}
		}
	}
	return cur, nil
}

func parseDate(s string) (time.Time, error) {
	if len(s) != len(time.DateOnly) {
		return time.Time{}, fmt.Errorf("日期格式有误: %q", s)
	}
	t, err := time.Parse(time.DateOnly, s)
	if err != nil || t.Format(time.DateOnly) != s {
		return time.Time{}, fmt.Errorf("日期格式有误: %q", s)
	}
	return t.UTC(), nil
}

func dayKey(path string) (string, bool) {
	base := filepath.Base(path)
	if !strings.HasSuffix(base, ".json") {
		return "", false
	}
	key := strings.TrimSuffix(base, ".json")
	if _, err := parseDate(key); err != nil {
		return "", false
	}
	return key, true
}

func validateSession(s Session) error {
	y := s.StartTime.Year()
	if y < 1 || y > 9999 || len(s.Stage) > maxStageBytes || hasControl(s.Stage) {
		return errors.New("日报包含无效关卡或物品编号")
	}
	for k := range s.Drops {
		if k == "" || len(k) > maxItemIDBytes || hasControl(k) {
			return errors.New("日报包含无效关卡或物品编号")
		}
	}
	return nil
}

func readDayFile(path string) (dayFile, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return dayFile{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return dayFile{}, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxDailyFileSize {
		return dayFile{}, errors.New("请选择不超过 16 MB 的日报文件")
	}
	buf, err := io.ReadAll(io.LimitReader(f, maxDailyFileSize+1))
	if err != nil {
		return dayFile{}, err
	}
	if len(buf) > maxDailyFileSize {
		return dayFile{}, errors.New("请选择不超过 16 MB 的日报文件")
	}
	buf = bytes.TrimPrefix(buf, []byte{0xef, 0xbb, 0xbf})
	if !utf8.Valid(buf) {
		return dayFile{}, errors.New("日报 JSON 格式有误")
	}
	var raw rawDayFile
	dec := json.NewDecoder(bytes.NewReader(buf))
	if err := dec.Decode(&raw); err != nil {
		return dayFile{}, fmt.Errorf("日报 JSON 格式有误: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return dayFile{}, errors.New("日报 JSON 格式有误")
	}
	if raw.Version == nil || raw.Sessions == nil {
		return dayFile{}, errors.New("日报 JSON 格式有误")
	}
	if *raw.Version != formatVersion {
		return dayFile{}, fmt.Errorf("无法读取版本为 %d 的日报", *raw.Version)
	}
	sessions := make([]Session, 0, len(raw.Sessions))
	for _, r := range raw.Sessions {
		if r.Stage == nil || r.StartTime == nil || r.Times == nil || r.Sanity == nil {
			return dayFile{}, errors.New("日报 JSON 格式有误")
		}
		drops := make(map[string]uint32, len(r.Drops))
		for k, v := range r.Drops {
			drops[k] = v
		}
		var endTime *time.Time
		if r.EndTime != nil {
			t := r.EndTime.UTC().Round(0)
			endTime = &t
		}
		s := Session{
			Stage:                 *r.Stage,
			StartTime:             r.StartTime.UTC().Round(0),
			EndTime:               endTime,
			Times:                 *r.Times,
			Rounds:                r.Rounds,
			Sanity:                *r.Sanity,
			MedicinesUsed:         r.MedicinesUsed,
			ExpiringMedicinesUsed: r.ExpiringMedicinesUsed,
			StonesUsed:            r.StonesUsed,
			Drops:                 drops,
		}
		if err := validateSession(s); err != nil {
			return dayFile{}, err
		}
		sessions = append(sessions, s)
	}
	return dayFile{Version: *raw.Version, Sessions: sessions}, nil
}

func encodeDayFile(day dayFile) ([]byte, error) {
	out := dayFile{
		Version:  formatVersion,
		Sessions: make([]Session, len(day.Sessions)),
	}
	for i, s := range day.Sessions {
		c := s.clone()
		if err := validateSession(c); err != nil {
			return nil, err
		}
		out.Sessions[i] = c
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func checkRegularOrMissing(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s 应为普通文件，不能为符号链接", filepath.Base(path))
	}
	return nil
}

func writeAtomic(path string, data []byte) error {
	if err := checkRegularOrMissing(path); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".daily-write-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func lockExclusive(dir string) (*os.File, error) {
	lockPath := filepath.Join(dir, ".lock")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_WRONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, errors.New("日报锁文件无效")
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			f.Close()
			return nil, fmt.Errorf("无法锁定日报目录: %w", err)
		}
		break
	}
	return f, nil
}

func updateDay(home, profileID, date string, change func(*[]Session) error) error {
	if _, err := parseDate(date); err != nil {
		return err
	}
	dir, err := ensureDailyDir(home, profileID)
	if err != nil {
		return err
	}
	lock, err := lockExclusive(dir)
	if err != nil {
		return err
	}
	defer lock.Close()

	file := filepath.Join(dir, date+".json")
	var day dayFile
	if _, err := os.Lstat(file); errors.Is(err, os.ErrNotExist) {
		day = dayFile{Version: formatVersion, Sessions: []Session{}}
	} else if err != nil {
		return err
	} else {
		day, err = readDayFile(file)
		if err != nil {
			return fmt.Errorf("无法更新 %s 的日报，已保留原文件: %w", date, err)
		}
	}
	if err := change(&day.Sessions); err != nil {
		return err
	}
	payload, err := encodeDayFile(day)
	if err != nil {
		return err
	}
	return writeAtomic(file, payload)
}

// Save writes or updates one session in <date>.json under the directory lock.
// If index is nil or *index < 0, the session is appended (and *index is updated
// when non-nil). Otherwise slot *index is updated in place only if it still
// points to the same open session.
func Save(home, profileID, date string, index *int, session Session) error {
	if _, err := Directory(home, profileID); err != nil {
		return err
	}
	if _, err := parseDate(date); err != nil {
		return err
	}
	if session.Empty() {
		return nil
	}
	session = session.clone()
	if err := validateSession(session); err != nil {
		return err
	}
	var nextIdx int
	err := updateDay(home, profileID, date, func(rows *[]Session) error {
		if index != nil && *index >= 0 {
			i := *index
			if i >= len(*rows) || !(*rows)[i].StartTime.Equal(session.StartTime) || (*rows)[i].EndTime != nil {
				return errors.New("日报记录已被更改，保留原文件")
			}
			(*rows)[i] = session
			nextIdx = i
			return nil
		}
		*rows = append(*rows, session)
		nextIdx = len(*rows) - 1
		return nil
	})
	if err != nil {
		return err
	}
	if index != nil {
		*index = nextIdx
	}
	return nil
}

type sessionKey struct {
	startUnixNano int64
	stage         string
}

func makeSessionKey(s Session) sessionKey {
	return sessionKey{
		startUnixNano: s.StartTime.UTC().UnixNano(),
		stage:         s.Stage,
	}
}

// Import merges selected YYYY-MM-DD.json v1 files into the profile's DailyReport
// directory. Existing local entries win on duplicates and open session indices
// remain untouched.
func Import(home, profileID string, files []string) (string, error) {
	if _, err := Directory(home, profileID); err != nil {
		return "", err
	}
	count := 0
	skipped := 0
	var errs []string
	for _, file := range files {
		err := func() error {
			date, ok := dayKey(file)
			if !ok {
				return errors.New("文件名应为 YYYY-MM-DD.json")
			}
			incoming, err := readDayFile(file)
			if err != nil {
				return err
			}
			if len(incoming.Sessions) == 0 {
				return nil
			}
			return updateDay(home, profileID, date, func(rows *[]Session) error {
				keys := make(map[sessionKey]struct{}, len(*rows))
				for _, s := range *rows {
					keys[makeSessionKey(s)] = struct{}{}
				}
				for _, row := range incoming.Sessions {
					k := makeSessionKey(row)
					if !row.Empty() {
						if _, exists := keys[k]; !exists {
							keys[k] = struct{}{}
							*rows = append(*rows, row)
							count++
							continue
						}
					}
					skipped++
				}
				return nil
			})
		}()
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s · %v", filepath.Base(file), err))
		}
	}
	if len(files) > 0 && len(errs) == len(files) {
		return "", fmt.Errorf("日报导入失败 · %s", errs[0])
	}
	note := fmt.Sprintf("已导入 %d 条作战记录，跳过 %d 条重复或空记录", count, skipped)
	if len(errs) > 0 {
		note += fmt.Sprintf("。%d 个文件未导入 · %s", len(errs), errs[0])
	}
	return note, nil
}

func listDates(home, profileID, from, to string) ([]string, error) {
	dir, ok, err := existingDailyDir(home, profileID)
	if err != nil || !ok {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("无法打开作战日报目录: %w", err)
	}
	var out []string
	for _, entry := range entries {
		if key, ok := dayKey(entry.Name()); ok && key >= from && key <= to {
			out = append(out, key)
		}
	}
	sort.Strings(out)
	return out, nil
}
