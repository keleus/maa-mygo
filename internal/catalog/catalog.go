// Package catalog provides task metadata, typed field parsing/display,
// and offline parameter validation for all 22 MaaMac task kinds.
package catalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"strconv"
	"strings"

	"github.com/keleus/maa-mygo/assets"
)

// Field describes one configurable parameter of a task spec.
type Field struct {
	Key, Title, Type, Hint string
}

// Spec describes a task kind and its ordered field metadata.
type Spec struct {
	Kind, Title, Hint string
	Fields            []Field
}

var (
	specs     []Spec
	specIndex map[string]int
)

func init() {
	parsed, idx, err := parseSpecs(assets.Tasks)
	if err != nil {
		panic("catalog: 无法解析内嵌任务目录: " + err.Error())
	}
	specs = parsed
	specIndex = idx
}

func parseSpecs(raw []byte) ([]Spec, map[string]int, error) {
	var list []Spec
	idx := make(map[string]int)

	for lineNo, rawLine := range strings.Split(string(raw), "\n") {
		line := strings.TrimRight(rawLine, "\r")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "|", 4)
		if len(parts) < 3 {
			return nil, nil, fmt.Errorf("第 %d 行格式无效", lineNo+1)
		}
		key, title, ty := parts[0], parts[1], parts[2]
		hint := ""
		if len(parts) == 4 {
			hint = parts[3]
		}
		if kind, ok := strings.CutPrefix(key, "@"); ok {
			if kind == "" {
				return nil, nil, fmt.Errorf("第 %d 行缺少任务类型", lineNo+1)
			}
			if _, dup := idx[kind]; dup {
				return nil, nil, fmt.Errorf("第 %d 行任务类型重复: %s", lineNo+1, kind)
			}
			idx[kind] = len(list)
			list = append(list, Spec{
				Kind:  kind,
				Title: title,
				Hint:  ty,
			})
		} else {
			if len(list) == 0 {
				return nil, nil, fmt.Errorf("第 %d 行字段缺少所属任务", lineNo+1)
			}
			last := &list[len(list)-1]
			last.Fields = append(last.Fields, Field{
				Key:   key,
				Title: title,
				Type:  ty,
				Hint:  hint,
			})
		}
	}
	return list, idx, nil
}

func cloneSpec(s Spec) Spec {
	if len(s.Fields) > 0 {
		fields := make([]Field, len(s.Fields))
		copy(fields, s.Fields)
		s.Fields = fields
	} else {
		s.Fields = nil
	}
	return s
}

// Specs returns all task specs in the exact order defined in assets/tasks.txt.
func Specs() []Spec {
	out := make([]Spec, len(specs))
	for i, s := range specs {
		out[i] = cloneSpec(s)
	}
	return out
}

// Lookup returns the spec for the given task kind, if known.
func Lookup(kind string) (Spec, bool) {
	i, ok := specIndex[kind]
	if !ok {
		return Spec{}, false
	}
	return cloneSpec(specs[i]), true
}

// Parse converts user text into a typed parameter value according to field.Type.
// Following Rust Field::parse semantics, blank input returns (nil, nil).
func Parse(field Field, text string) (any, error) {
	v := strings.TrimSpace(text)
	if v == "" {
		return nil, nil
	}

	var val any
	switch field.Type {
	case "text", "path":
		val = v
	case "strings":
		pieces := splitPieces(v)
		out := make([]any, len(pieces))
		for i, p := range pieces {
			out[i] = p
		}
		val = out
	case "numbers":
		pieces := splitPieces(v)
		out := make([]any, len(pieces))
		for i, p := range pieces {
			n, err := parseStrictInt32(p)
			if err != nil {
				return nil, fmt.Errorf("%s格式不正确：请输入整数", field.Title)
			}
			out[i] = n
		}
		val = out
	case "int":
		n, err := parseStrictInt32(v)
		if err != nil {
			return nil, errors.New("请输入整数")
		}
		val = n
	case "ratio":
		if strings.ContainsRune(v, '_') {
			return nil, fmt.Errorf("%s格式不正确", field.Title)
		}
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return nil, fmt.Errorf("%s格式不正确", field.Title)
		}
		val = f
	case "array", "object", "bool":
		decoded, err := decodeSingleJSON(v)
		if err != nil {
			return nil, errors.New("JSON 格式有误")
		}
		val = decoded
	default:
		return nil, errors.New("不支持的字段类型")
	}

	if err := checkField(field, val); err != nil {
		return nil, err
	}
	return val, nil
}

// Display formats a parameter value into editable text matching Rust Field::display.
func Display(field Field, val any) string {
	if isNull(val) {
		return ""
	}
	switch field.Type {
	case "strings", "numbers":
		arr, ok := asSlice(val)
		if !ok || len(arr) == 0 {
			return ""
		}
		parts := make([]string, len(arr))
		for i, item := range arr {
			if s, ok := item.(string); ok {
				parts[i] = s
			} else {
				parts[i] = formatCompact(item)
			}
		}
		return strings.Join(parts, ", ")
	case "text", "path":
		if s, ok := val.(string); ok {
			return s
		}
		return ""
	default:
		return formatCompact(val)
	}
}

func splitPieces(v string) []string {
	raw := strings.FieldsFunc(v, func(r rune) bool {
		return r == ',' || r == '，' || r == '\n'
	})
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func parseStrictInt32(s string) (int, error) {
	if strings.ContainsRune(s, '_') {
		return 0, errors.New("invalid integer")
	}
	n, err := strconv.ParseInt(s, 10, 32)
	if err != nil {
		return 0, err
	}
	return int(n), nil
}

func decodeSingleJSON(s string) (any, error) {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, errors.New("trailing data")
	}
	return v, nil
}

func formatCompact(v any) string {
	if v == nil {
		return "null"
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return fmt.Sprint(v)
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

func isNull(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Slice, reflect.Map, reflect.Pointer, reflect.Interface:
		return rv.IsNil()
	default:
		return false
	}
}

func asInt64(v any) (int64, bool) {
	switch x := v.(type) {
	case int:
		return int64(x), true
	case int8:
		return int64(x), true
	case int16:
		return int64(x), true
	case int32:
		return int64(x), true
	case int64:
		return x, true
	case uint:
		if uint64(x) <= math.MaxInt64 {
			return int64(x), true
		}
		return 0, false
	case uint8:
		return int64(x), true
	case uint16:
		return int64(x), true
	case uint32:
		return int64(x), true
	case uint64:
		if x <= math.MaxInt64 {
			return int64(x), true
		}
		return 0, false
	case json.Number:
		s := string(x)
		if s == "" || s[0] == '+' || strings.ContainsRune(s, '_') {
			return 0, false
		}
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return 0, false
		}
		return n, true
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) || math.Trunc(x) != x {
			return 0, false
		}
		if x < -0x1p63 || x >= 0x1p63 {
			return 0, false
		}
		return int64(x), true
	case float32:
		d := float64(x)
		if math.IsNaN(d) || math.IsInf(d, 0) || math.Trunc(d) != d {
			return 0, false
		}
		if d < -0x1p63 || d >= 0x1p63 {
			return 0, false
		}
		return int64(d), true
	default:
		return 0, false
	}
}

func asUint64(v any) (uint64, bool) {
	switch x := v.(type) {
	case uint:
		return uint64(x), true
	case uint8:
		return uint64(x), true
	case uint16:
		return uint64(x), true
	case uint32:
		return uint64(x), true
	case uint64:
		return x, true
	case int:
		if x >= 0 {
			return uint64(x), true
		}
		return 0, false
	case int8:
		if x >= 0 {
			return uint64(x), true
		}
		return 0, false
	case int16:
		if x >= 0 {
			return uint64(x), true
		}
		return 0, false
	case int32:
		if x >= 0 {
			return uint64(x), true
		}
		return 0, false
	case int64:
		if x >= 0 {
			return uint64(x), true
		}
		return 0, false
	case json.Number:
		s := string(x)
		if s == "" || s[0] == '+' || strings.ContainsRune(s, '_') {
			return 0, false
		}
		n, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			return 0, false
		}
		return n, true
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) || math.Trunc(x) != x {
			return 0, false
		}
		if x < 0 || x >= 0x1p64 {
			return 0, false
		}
		return uint64(x), true
	case float32:
		d := float64(x)
		if math.IsNaN(d) || math.IsInf(d, 0) || math.Trunc(d) != d {
			return 0, false
		}
		if d < 0 || d >= 0x1p64 {
			return 0, false
		}
		return uint64(d), true
	default:
		return 0, false
	}
}

func asFloat64(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return 0, false
		}
		return x, true
	case float32:
		d := float64(x)
		if math.IsNaN(d) || math.IsInf(d, 0) {
			return 0, false
		}
		return d, true
	case int:
		return float64(x), true
	case int8:
		return float64(x), true
	case int16:
		return float64(x), true
	case int32:
		return float64(x), true
	case int64:
		return float64(x), true
	case uint:
		return float64(x), true
	case uint8:
		return float64(x), true
	case uint16:
		return float64(x), true
	case uint32:
		return float64(x), true
	case uint64:
		return float64(x), true
	case json.Number:
		s := string(x)
		if s == "" || s[0] == '+' || strings.ContainsRune(s, '_') {
			return 0, false
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

func asSlice(v any) ([]any, bool) {
	if v == nil {
		return nil, false
	}
	if _, isBytes := v.([]byte); isBytes {
		return nil, false
	}
	if s, ok := v.([]any); ok {
		if s == nil {
			return nil, false
		}
		return s, true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Slice:
		if rv.IsNil() {
			return nil, false
		}
		out := make([]any, rv.Len())
		for i := range out {
			out[i] = rv.Index(i).Interface()
		}
		return out, true
	case reflect.Array:
		out := make([]any, rv.Len())
		for i := range out {
			out[i] = rv.Index(i).Interface()
		}
		return out, true
	default:
		return nil, false
	}
}

func asMap(v any) (map[string]any, bool) {
	if v == nil {
		return nil, false
	}
	if m, ok := v.(map[string]any); ok {
		if m == nil {
			return nil, false
		}
		return m, true
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Map && rv.Type().Key().Kind() == reflect.String {
		if rv.IsNil() {
			return nil, false
		}
		out := make(map[string]any, rv.Len())
		iter := rv.MapRange()
		for iter.Next() {
			out[iter.Key().String()] = iter.Value().Interface()
		}
		return out, true
	}
	return nil, false
}
