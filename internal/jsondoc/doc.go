// Package jsondoc handles the strictly typed JSON shared with the Rust client.
package jsondoc

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strconv"
	"unicode/utf8"
)

// Decode preserves generic JSON numbers and rejects trailing input.
func Decode(data []byte, dst any) error {
	if !utf8.Valid(data) || !validSurrogates(data) {
		return errors.New("无效的 Unicode 字符")
	}
	return decodeValue(data, dst)
}

func decodeValue(data []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(new(json.RawMessage)); err != io.EOF {
		return errors.New("JSON 末尾有多余内容")
	}
	return nil
}

// Fields decodes a typed v1 object. As in Rust, it is case-sensitive, rejects duplicate known fields and
// distinguishes missing fields from null. Arbitrary maps (notably params)
// deliberately keep ordinary JSON map semantics, including last-key-wins.
func Fields(data []byte, fields map[string]any, required ...string) error {
	if !utf8.Valid(data) || !validSurrogates(data) {
		return errors.New("无效的 Unicode 字符")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	start, err := dec.Token()
	if err != nil || start != json.Delim('{') {
		return errors.New("需要 JSON 对象")
	}
	seen := map[string]bool{}
	for dec.More() {
		token, err := dec.Token()
		if err != nil {
			return errors.New("JSON 字段格式有误")
		}
		key, ok := token.(string)
		var raw json.RawMessage
		if !ok || dec.Decode(&raw) != nil {
			return errors.New("JSON 字段格式有误")
		}
		dst, known := fields[key]
		if !known {
			continue
		}
		if seen[key] {
			return fmt.Errorf("字段 %s 重复", key)
		}
		seen[key] = true
		if bytes.Equal(raw, []byte("null")) {
			// Nullable fields are pointers in the model, so their destinations
			// are pointers to pointers. Ordinary scalars must reject null.
			if reflect.TypeOf(dst).Elem().Kind() != reflect.Pointer {
				return fmt.Errorf("字段 %s 不能为 null", key)
			}
		}
		if days, ok := dst.(*[7]bool); ok {
			var values []*bool
			if json.Unmarshal(raw, &values) != nil || len(values) != len(days) {
				return errors.New("星期必须恰好有七个布尔值")
			}
			for i, v := range values {
				if v == nil {
					return errors.New("星期不能为 null")
				}
				days[i] = *v
			}
		} else if err := decodeValue(raw, dst); err != nil {
			// Keys come from the schema. Do not echo incoming strings, in
			// particular malformed push destinations, in error messages.
			return fmt.Errorf("字段 %s 格式有误: %w", key, err)
		}
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') {
		return errors.New("JSON 对象不完整")
	}
	for _, key := range required {
		if !seen[key] {
			return fmt.Errorf("缺少字段 %s", key)
		}
	}
	return nil
}

// encoding/json replaces lone UTF-16 surrogates with U+FFFD. Reject those
// inputs before decoding, while allowing actual U+FFFD and escaped backslashes.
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
