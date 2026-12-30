// Package results handles Windows OperBoxData.json roster import and
// human-readable summaries of per-profile recognition/result files.
package results

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/keleus/maa-mygo/internal/store"
)

const (
	maxRosterBytes     = 8 << 20
	maxResultBytes     = 16 << 20
	maxResourceBytes   = 32 << 20
	maxSyncMarkerBytes = 1 << 20
	maxProfileIDLen    = 128
)

var utf8BOM = []byte{0xef, 0xbb, 0xbf}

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
	if clean == "/" {
		return "", errors.New("数据目录路径无效")
	}
	info, err := os.Lstat(clean)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err == nil && !info.IsDir() {
		return "", errors.New("数据目录无效或为符号链接")
	}
	return clean, nil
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

func checkRegularOrMissing(path string) (os.FileInfo, bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() {
		return nil, false, fmt.Errorf("%s 应为普通文件，不能为符号链接", filepath.Base(path))
	}
	return info, true, nil
}

func existingProfileDir(home, profileID string) (string, bool, error) {
	root, err := validateHome(home)
	if err != nil {
		return "", false, err
	}
	if !validProfileID(profileID) {
		return "", false, errors.New("配置 ID 路径无效")
	}
	cur := root
	for _, step := range []string{"", "results", profileID} {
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

func ensureProfileDir(home, profileID string) (string, error) {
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
		if ok2, err := checkDirNoSymlink(root); err != nil || !ok2 {
			if err != nil {
				return "", err
			}
			return "", errors.New("数据目录无效")
		}
	}
	cur := root
	for _, step := range []string{"results", profileID} {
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

func writeJSONAtomic(path string, value any) error {
	if _, _, err := checkRegularOrMissing(path); err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(value); err != nil {
		return err
	}
	dirPath := filepath.Dir(path)
	f, err := os.CreateTemp(dirPath, ".maamac-result-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err = f.Chmod(0o600); err == nil {
		_, err = f.Write(buf.Bytes())
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if _, _, err := checkRegularOrMissing(path); err != nil {
		return err
	}
	if err = os.Rename(tmp, path); err != nil {
		return err
	}
	dir, openErr := os.Open(dirPath)
	if openErr != nil {
		return openErr
	}
	syncErr := dir.Sync()
	closeErr := dir.Close()
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}

// readLayerResource reads <layer>/resource/<name> without following symlinks.
// Returns (nil, false, nil) when the layer or file does not exist.
func readLayerResource(layer, name string, limit int64) ([]byte, bool, error) {
	if strings.TrimSpace(layer) == "" {
		return nil, false, nil
	}
	if strings.ContainsRune(layer, 0) {
		return nil, false, errors.New("资源层路径无效")
	}
	root := filepath.Clean(layer)
	ok, err := checkDirNoSymlink(root)
	if err != nil {
		return nil, false, fmt.Errorf("资源层路径无效 · %w", err)
	}
	if !ok {
		return nil, false, nil
	}
	resDir := filepath.Join(root, "resource")
	ok, err = checkDirNoSymlink(resDir)
	if err != nil {
		return nil, false, fmt.Errorf("资源层路径无效 · %w", err)
	}
	if !ok {
		return nil, false, nil
	}
	file := filepath.Join(resDir, name)
	_, exists, err := checkRegularOrMissing(file)
	if err != nil {
		return nil, false, fmt.Errorf("资源文件 %s 无效 · %w", name, err)
	}
	if !exists {
		return nil, false, nil
	}
	data, err := store.ReadDocument(file, limit)
	if err != nil {
		return nil, false, fmt.Errorf("读取资源文件 %s 失败 · %w", name, err)
	}
	return data, true, nil
}

// loadKnownChars reads the highest-precedence layer's resource/battle_data.json
// character table, matching Rust's reverse-layer lookup.
func loadKnownChars(layers []string) (map[string]struct{}, error) {
	for i := len(layers) - 1; i >= 0; i-- {
		data, exists, err := readLayerResource(layers[i], "battle_data.json", maxResourceBytes)
		if err != nil {
			return nil, err
		}
		if !exists {
			continue
		}
		var doc struct {
			Chars map[string]json.RawMessage `json:"chars"`
		}
		if err := decodeStrictJSON(bytes.TrimPrefix(data, utf8BOM), &doc); err != nil {
			continue
		}
		if doc.Chars != nil {
			known := make(map[string]struct{}, len(doc.Chars))
			for id := range doc.Chars {
				known[id] = struct{}{}
			}
			return known, nil
		}
	}
	return nil, nil
}

// LoadItemIndex merges resource/item_index.json across layers in order
// (later layers override earlier ones).
func LoadItemIndex(layers []string) (map[string]string, error) {
	var items map[string]string
	for _, layer := range layers {
		data, exists, err := readLayerResource(layer, "item_index.json", maxResourceBytes)
		if err != nil {
			return nil, err
		}
		if !exists {
			continue
		}
		var raw map[string]json.RawMessage
		if err := decodeStrictJSON(bytes.TrimPrefix(data, utf8BOM), &raw); err != nil {
			continue
		}
		if items == nil {
			items = make(map[string]string, len(raw))
		}
		for id, entryRaw := range raw {
			var info struct {
				Name string `json:"name"`
			}
			if json.Unmarshal(entryRaw, &info) != nil {
				continue
			}
			if name := sanitizeText(info.Name); name != "" {
				items[id] = name
			}
		}
	}
	return items, nil
}

func decodeStrictJSON(data []byte, dst any) error {
	if !utf8.Valid(data) || !validSurrogates(data) {
		return errors.New("无效的 Unicode 字符")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return errors.New("JSON 末尾有多余内容")
	}
	return nil
}

// validSurrogates rejects lone UTF-16 escape surrogates before encoding/json
// can silently turn them into U+FFFD.
func validSurrogates(data []byte) bool {
	for i := 0; i+1 < len(data); i++ {
		if data[i] != '\\' {
			continue
		}
		i++
		if data[i] != 'u' || i+4 >= len(data) {
			continue
		}
		ch, err := strconv.ParseUint(string(data[i+1:i+5]), 16, 16)
		if err != nil {
			return false
		}
		i += 4
		if ch < 0xd800 || ch > 0xdfff {
			continue
		}
		if ch > 0xdbff || i+6 >= len(data) || data[i+1] != '\\' || data[i+2] != 'u' {
			return false
		}
		low, err := strconv.ParseUint(string(data[i+3:i+7]), 16, 16)
		if err != nil || low < 0xdc00 || low > 0xdfff {
			return false
		}
		i += 6
	}
	return true
}

func parseStrictUint64(raw json.RawMessage) (uint64, error) {
	s := strings.TrimSpace(string(raw))
	if s == "" || s[0] < '0' || s[0] > '9' {
		return 0, errors.New("需要非负整数")
	}
	if len(s) > 1 && s[0] == '0' {
		return 0, errors.New("需要非负整数")
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, errors.New("需要非负整数")
		}
	}
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0, errors.New("数值超出范围")
	}
	return n, nil
}

func parseAnyUint64(v any) (uint64, bool) {
	switch n := v.(type) {
	case json.Number:
		u, err := parseStrictUint64(json.RawMessage(n))
		return u, err == nil
	case uint64:
		return n, true
	case int64:
		return uint64(n), n >= 0
	case int:
		return uint64(n), n >= 0
	}
	return 0, false
}

func sanitizeText(s string) string {
	if !utf8.ValidString(s) {
		return ""
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if !hasControl(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.IsControl(r) {
			b.WriteByte(' ')
		} else {
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}
