package shift

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

const maxJSONDepth = 1024

type span struct {
	start int
	end   int
}

type periodPairSpan struct {
	times [2]span
	raw   [2]string
}

type planSpan struct {
	isObject    bool
	obj         span
	fieldCount  int
	hasName     bool
	name        string
	hasPeriod   bool
	periodVal   span
	periodNull  bool
	periodValid bool
	pairs       []periodPairSpan
}

type docSpans struct {
	hasTitle       bool
	title          string
	hasPlansArray  bool
	duplicatePlans bool
	plans          []planSpan
}

type jsonScanner struct {
	src []byte
	pos int
}

func scanDocument(src []byte) (*docSpans, error) {
	if !utf8.Valid(src) {
		return nil, errors.New("排班表包含无效的 UTF-8 编码")
	}
	s := jsonScanner{src: src}
	s.skipWS()
	if s.pos >= len(s.src) || s.src[s.pos] != '{' {
		return nil, errors.New("排班表 JSON 格式有误")
	}
	s.pos++
	doc := &docSpans{}
	seenPlans := false
	s.skipWS()
	if s.pos < len(s.src) && s.src[s.pos] == '}' {
		s.pos++
		s.skipWS()
		if s.pos != len(s.src) {
			return nil, errors.New("排班表 JSON 末尾有多余内容")
		}
		return doc, nil
	}
	for {
		s.skipWS()
		keySpan, err := s.scanString()
		if err != nil {
			return nil, err
		}
		key, err := decodeJSONString(s.src[keySpan.start:keySpan.end])
		if err != nil {
			return nil, err
		}
		s.skipWS()
		if s.pos >= len(s.src) || s.src[s.pos] != ':' {
			return nil, errors.New("排班表 JSON 格式有误")
		}
		s.pos++
		s.skipWS()
		switch key {
		case "title":
			if s.pos < len(s.src) && s.src[s.pos] == '"' {
				valSpan, err := s.scanString()
				if err != nil {
					return nil, err
				}
				title, err := decodeJSONString(s.src[valSpan.start:valSpan.end])
				if err != nil {
					return nil, err
				}
				if strings.TrimSpace(title) != "" {
					doc.hasTitle = true
					doc.title = title
				} else {
					doc.hasTitle = false
					doc.title = ""
				}
			} else {
				if _, err := s.scanValue(1); err != nil {
					return nil, err
				}
				doc.hasTitle = false
				doc.title = ""
			}
		case "plans":
			if seenPlans {
				doc.duplicatePlans = true
			}
			seenPlans = true
			if s.pos < len(s.src) && s.src[s.pos] == '[' {
				plans, err := s.scanPlansArray()
				if err != nil {
					return nil, err
				}
				doc.hasPlansArray = true
				doc.plans = plans
			} else {
				if _, err := s.scanValue(1); err != nil {
					return nil, err
				}
				doc.hasPlansArray = false
				doc.plans = nil
			}
		default:
			if _, err := s.scanValue(1); err != nil {
				return nil, err
			}
		}
		s.skipWS()
		if s.pos >= len(s.src) {
			return nil, errors.New("排班表 JSON 格式有误")
		}
		if s.src[s.pos] == ',' {
			s.pos++
			continue
		}
		if s.src[s.pos] == '}' {
			s.pos++
			break
		}
		return nil, errors.New("排班表 JSON 格式有误")
	}
	s.skipWS()
	if s.pos != len(s.src) {
		return nil, errors.New("排班表 JSON 末尾有多余内容")
	}
	return doc, nil
}

func validateJSON(src []byte) error {
	if !utf8.Valid(src) {
		return errors.New("生成的排班表包含无效 UTF-8")
	}
	s := jsonScanner{src: src}
	if _, err := s.scanValue(0); err != nil {
		return err
	}
	s.skipWS()
	if s.pos != len(s.src) {
		return errors.New("生成的排班表末尾有多余内容")
	}
	return nil
}

func (s *jsonScanner) scanPlansArray() ([]planSpan, error) {
	if s.pos >= len(s.src) || s.src[s.pos] != '[' {
		return nil, errors.New("排班表 JSON 格式有误")
	}
	s.pos++
	s.skipWS()
	if s.pos < len(s.src) && s.src[s.pos] == ']' {
		s.pos++
		return nil, nil
	}
	var plans []planSpan
	for {
		s.skipWS()
		if s.pos >= len(s.src) {
			return nil, errors.New("排班表 JSON 格式有误")
		}
		if s.src[s.pos] == '{' {
			ps, err := s.scanPlanObject()
			if err != nil {
				return nil, err
			}
			plans = append(plans, ps)
		} else {
			sp, err := s.scanValue(2)
			if err != nil {
				return nil, err
			}
			plans = append(plans, planSpan{isObject: false, obj: sp})
		}
		s.skipWS()
		if s.pos >= len(s.src) {
			return nil, errors.New("排班表 JSON 格式有误")
		}
		if s.src[s.pos] == ',' {
			s.pos++
			continue
		}
		if s.src[s.pos] == ']' {
			s.pos++
			return plans, nil
		}
		return nil, errors.New("排班表 JSON 格式有误")
	}
}

func (s *jsonScanner) scanPlanObject() (planSpan, error) {
	start := s.pos
	s.pos++ // skip '{'
	ps := planSpan{isObject: true, periodValid: true}
	s.skipWS()
	if s.pos < len(s.src) && s.src[s.pos] == '}' {
		s.pos++
		ps.obj = span{start, s.pos}
		return ps, nil
	}
	for {
		s.skipWS()
		keySpan, err := s.scanString()
		if err != nil {
			return planSpan{}, err
		}
		key, err := decodeJSONString(s.src[keySpan.start:keySpan.end])
		if err != nil {
			return planSpan{}, err
		}
		ps.fieldCount++
		s.skipWS()
		if s.pos >= len(s.src) || s.src[s.pos] != ':' {
			return planSpan{}, errors.New("排班表 JSON 格式有误")
		}
		s.pos++
		s.skipWS()
		switch key {
		case "name":
			if s.pos < len(s.src) && s.src[s.pos] == '"' {
				valSpan, err := s.scanString()
				if err != nil {
					return planSpan{}, err
				}
				name, err := decodeJSONString(s.src[valSpan.start:valSpan.end])
				if err != nil {
					return planSpan{}, err
				}
				ps.hasName = true
				ps.name = name
			} else {
				if _, err := s.scanValue(3); err != nil {
					return planSpan{}, err
				}
				ps.hasName = false
				ps.name = ""
			}
		case "period":
			ps.hasPeriod = true
			ps.periodNull = false
			ps.periodValid = true
			ps.pairs = nil
			if s.pos >= len(s.src) {
				return planSpan{}, errors.New("排班表 JSON 格式有误")
			}
			switch s.src[s.pos] {
			case 'n':
				valStart := s.pos
				if err := s.expectLiteral("null"); err != nil {
					return planSpan{}, err
				}
				ps.periodNull = true
				ps.periodVal = span{valStart, s.pos}
			case '[':
				valSpan, pairs, valid, err := s.scanPeriodArray()
				if err != nil {
					return planSpan{}, err
				}
				ps.periodVal = valSpan
				ps.pairs = pairs
				ps.periodValid = valid
			default:
				valSpan, err := s.scanValue(3)
				if err != nil {
					return planSpan{}, err
				}
				ps.periodVal = valSpan
				ps.periodValid = false
			}
		default:
			if _, err := s.scanValue(3); err != nil {
				return planSpan{}, err
			}
		}
		s.skipWS()
		if s.pos >= len(s.src) {
			return planSpan{}, errors.New("排班表 JSON 格式有误")
		}
		if s.src[s.pos] == ',' {
			s.pos++
			continue
		}
		if s.src[s.pos] == '}' {
			s.pos++
			ps.obj = span{start, s.pos}
			return ps, nil
		}
		return planSpan{}, errors.New("排班表 JSON 格式有误")
	}
}

func (s *jsonScanner) scanPeriodArray() (span, []periodPairSpan, bool, error) {
	start := s.pos
	s.pos++ // skip '['
	s.skipWS()
	if s.pos < len(s.src) && s.src[s.pos] == ']' {
		s.pos++
		return span{start, s.pos}, nil, true, nil
	}
	var pairs []periodPairSpan
	allValid := true
	for {
		s.skipWS()
		if s.pos >= len(s.src) {
			return span{}, nil, false, errors.New("排班表 JSON 格式有误")
		}
		if s.src[s.pos] == '[' {
			pair, ok, err := s.scanPeriodPair()
			if err != nil {
				return span{}, nil, false, err
			}
			if ok {
				pairs = append(pairs, pair)
			} else {
				allValid = false
			}
		} else {
			if _, err := s.scanValue(4); err != nil {
				return span{}, nil, false, err
			}
			allValid = false
		}
		s.skipWS()
		if s.pos >= len(s.src) {
			return span{}, nil, false, errors.New("排班表 JSON 格式有误")
		}
		if s.src[s.pos] == ',' {
			s.pos++
			continue
		}
		if s.src[s.pos] == ']' {
			s.pos++
			return span{start, s.pos}, pairs, allValid, nil
		}
		return span{}, nil, false, errors.New("排班表 JSON 格式有误")
	}
}

func (s *jsonScanner) scanPeriodPair() (periodPairSpan, bool, error) {
	s.pos++ // skip '['
	s.skipWS()
	if s.pos < len(s.src) && s.src[s.pos] == ']' {
		s.pos++
		return periodPairSpan{}, false, nil
	}
	var pair periodPairSpan
	count := 0
	validPair := true
	for {
		s.skipWS()
		if s.pos >= len(s.src) {
			return periodPairSpan{}, false, errors.New("排班表 JSON 格式有误")
		}
		if s.src[s.pos] == '"' {
			sp, err := s.scanString()
			if err != nil {
				return periodPairSpan{}, false, err
			}
			if count < 2 {
				str, err := decodeJSONString(s.src[sp.start:sp.end])
				if err != nil {
					return periodPairSpan{}, false, err
				}
				pair.times[count] = sp
				pair.raw[count] = str
			} else {
				validPair = false
			}
		} else {
			if _, err := s.scanValue(5); err != nil {
				return periodPairSpan{}, false, err
			}
			validPair = false
		}
		count++
		s.skipWS()
		if s.pos >= len(s.src) {
			return periodPairSpan{}, false, errors.New("排班表 JSON 格式有误")
		}
		if s.src[s.pos] == ',' {
			s.pos++
			continue
		}
		if s.src[s.pos] == ']' {
			s.pos++
			return pair, validPair && count == 2, nil
		}
		return periodPairSpan{}, false, errors.New("排班表 JSON 格式有误")
	}
}

func (s *jsonScanner) skipWS() {
	for s.pos < len(s.src) {
		switch s.src[s.pos] {
		case ' ', '\t', '\r', '\n':
			s.pos++
		default:
			return
		}
	}
}

func (s *jsonScanner) scanValue(depth int) (span, error) {
	if depth > maxJSONDepth {
		return span{}, errors.New("排班表 JSON 嵌套过深")
	}
	s.skipWS()
	if s.pos >= len(s.src) {
		return span{}, errors.New("排班表 JSON 格式有误")
	}
	start := s.pos
	switch s.src[s.pos] {
	case '"':
		return s.scanString()
	case '{':
		s.pos++
		s.skipWS()
		if s.pos < len(s.src) && s.src[s.pos] == '}' {
			s.pos++
			return span{start, s.pos}, nil
		}
		for {
			s.skipWS()
			if _, err := s.scanString(); err != nil {
				return span{}, err
			}
			s.skipWS()
			if s.pos >= len(s.src) || s.src[s.pos] != ':' {
				return span{}, errors.New("排班表 JSON 格式有误")
			}
			s.pos++
			if _, err := s.scanValue(depth + 1); err != nil {
				return span{}, err
			}
			s.skipWS()
			if s.pos >= len(s.src) {
				return span{}, errors.New("排班表 JSON 格式有误")
			}
			if s.src[s.pos] == ',' {
				s.pos++
				continue
			}
			if s.src[s.pos] == '}' {
				s.pos++
				return span{start, s.pos}, nil
			}
			return span{}, errors.New("排班表 JSON 格式有误")
		}
	case '[':
		s.pos++
		s.skipWS()
		if s.pos < len(s.src) && s.src[s.pos] == ']' {
			s.pos++
			return span{start, s.pos}, nil
		}
		for {
			if _, err := s.scanValue(depth + 1); err != nil {
				return span{}, err
			}
			s.skipWS()
			if s.pos >= len(s.src) {
				return span{}, errors.New("排班表 JSON 格式有误")
			}
			if s.src[s.pos] == ',' {
				s.pos++
				continue
			}
			if s.src[s.pos] == ']' {
				s.pos++
				return span{start, s.pos}, nil
			}
			return span{}, errors.New("排班表 JSON 格式有误")
		}
	case 't':
		if err := s.expectLiteral("true"); err != nil {
			return span{}, err
		}
		return span{start, s.pos}, nil
	case 'f':
		if err := s.expectLiteral("false"); err != nil {
			return span{}, err
		}
		return span{start, s.pos}, nil
	case 'n':
		if err := s.expectLiteral("null"); err != nil {
			return span{}, err
		}
		return span{start, s.pos}, nil
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		if err := s.scanNumber(); err != nil {
			return span{}, err
		}
		return span{start, s.pos}, nil
	default:
		return span{}, errors.New("排班表 JSON 格式有误")
	}
}

func (s *jsonScanner) expectLiteral(lit string) error {
	if s.pos+len(lit) > len(s.src) || string(s.src[s.pos:s.pos+len(lit)]) != lit {
		return errors.New("排班表 JSON 格式有误")
	}
	s.pos += len(lit)
	return nil
}

func (s *jsonScanner) scanString() (span, error) {
	if s.pos >= len(s.src) || s.src[s.pos] != '"' {
		return span{}, errors.New("排班表 JSON 格式有误")
	}
	start := s.pos
	s.pos++
	for s.pos < len(s.src) {
		c := s.src[s.pos]
		if c == '"' {
			s.pos++
			return span{start, s.pos}, nil
		}
		if c < 0x20 {
			return span{}, errors.New("排班表 JSON 字符串包含非法控制字符")
		}
		if c == '\\' {
			s.pos++
			if s.pos >= len(s.src) {
				return span{}, errors.New("排班表 JSON 格式有误")
			}
			switch s.src[s.pos] {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
				s.pos++
			case 'u':
				if s.pos+5 > len(s.src) {
					return span{}, errors.New("排班表 JSON Unicode 转义无效")
				}
				u16, err := strconv.ParseUint(string(s.src[s.pos+1:s.pos+5]), 16, 16)
				if err != nil {
					return span{}, errors.New("排班表 JSON Unicode 转义无效")
				}
				s.pos += 5
				if u16 >= 0xDC00 && u16 <= 0xDFFF {
					return span{}, errors.New("排班表 JSON 包含孤立代理项")
				}
				if u16 >= 0xD800 && u16 <= 0xDBFF {
					if s.pos+6 > len(s.src) || s.src[s.pos] != '\\' || s.src[s.pos+1] != 'u' {
						return span{}, errors.New("排班表 JSON 包含孤立代理项")
					}
					low, err := strconv.ParseUint(string(s.src[s.pos+2:s.pos+6]), 16, 16)
					if err != nil || low < 0xDC00 || low > 0xDFFF {
						return span{}, errors.New("排班表 JSON 包含孤立代理项")
					}
					s.pos += 6
				}
			default:
				return span{}, errors.New("排班表 JSON 转义字符无效")
			}
			continue
		}
		s.pos++
	}
	return span{}, errors.New("排班表 JSON 字符串未闭合")
}

func (s *jsonScanner) scanNumber() error {
	if s.pos < len(s.src) && s.src[s.pos] == '-' {
		s.pos++
	}
	if s.pos >= len(s.src) {
		return errors.New("排班表 JSON 数字格式有误")
	}
	if s.src[s.pos] == '0' {
		s.pos++
	} else if s.src[s.pos] >= '1' && s.src[s.pos] <= '9' {
		s.pos++
		for s.pos < len(s.src) && s.src[s.pos] >= '0' && s.src[s.pos] <= '9' {
			s.pos++
		}
	} else {
		return errors.New("排班表 JSON 数字格式有误")
	}
	if s.pos < len(s.src) && s.src[s.pos] == '.' {
		s.pos++
		if s.pos >= len(s.src) || s.src[s.pos] < '0' || s.src[s.pos] > '9' {
			return errors.New("排班表 JSON 数字格式有误")
		}
		for s.pos < len(s.src) && s.src[s.pos] >= '0' && s.src[s.pos] <= '9' {
			s.pos++
		}
	}
	if s.pos < len(s.src) && (s.src[s.pos] == 'e' || s.src[s.pos] == 'E') {
		s.pos++
		if s.pos < len(s.src) && (s.src[s.pos] == '+' || s.src[s.pos] == '-') {
			s.pos++
		}
		if s.pos >= len(s.src) || s.src[s.pos] < '0' || s.src[s.pos] > '9' {
			return errors.New("排班表 JSON 数字格式有误")
		}
		for s.pos < len(s.src) && s.src[s.pos] >= '0' && s.src[s.pos] <= '9' {
			s.pos++
		}
	}
	return nil
}

func decodeJSONString(raw []byte) (string, error) {
	if bytes.IndexByte(raw, '\\') < 0 {
		return string(raw[1 : len(raw)-1]), nil
	}
	var out string
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", err
	}
	return out, nil
}

// renderDocument edits only the JSON tokens whose shift periods changed,
// keeping unknown fields, room data, key order, whitespace, number literals,
// line endings, and repeated time strings elsewhere intact byte-for-byte.
func renderDocument(source []byte, plans []Plan) ([]byte, error) {
	doc, err := scanDocument(source)
	if err != nil {
		return nil, err
	}
	if doc.duplicatePlans || !doc.hasPlansArray || len(doc.plans) != len(plans) {
		return nil, errors.New("排班方案数量有误")
	}
	var out bytes.Buffer
	out.Grow(len(source))
	cursor := 0
	replace := func(sp span, replacement []byte) error {
		if sp.start < cursor || sp.end < sp.start || sp.end > len(source) {
			return errors.New("无法定位排班时段")
		}
		out.Write(source[cursor:sp.start])
		out.Write(replacement)
		cursor = sp.end
		return nil
	}

	for i, ps := range doc.plans {
		plan := plans[i]
		if !ps.isObject || !ps.periodValid {
			return nil, fmt.Errorf("「%s」的 period 格式有误，请检查每个时段的开始和结束时间", plan.Name)
		}
		if len(ps.pairs) == len(plan.Periods) {
			for row, pair := range ps.pairs {
				edited := plan.Periods[row]
				for side := 0; side < 2; side++ {
					oldTime, ok := parseFileTime(pair.raw[side], side == 1)
					if !ok || oldTime.ClockSeconds() != edited[side].ClockSeconds() {
						encoded, err := json.Marshal(edited[side].String())
						if err != nil {
							return nil, err
						}
						if err := replace(pair.times[side], encoded); err != nil {
							return nil, err
						}
					}
				}
			}
			continue
		}

		// Adding or removing a row only changes this plan's period array.
		rows := make([][2]string, len(plan.Periods))
		for row, period := range plan.Periods {
			rows[row] = [2]string{period[0].String(), period[1].String()}
		}
		encoded, err := json.Marshal(rows)
		if err != nil {
			return nil, err
		}
		if ps.hasPeriod {
			if err := replace(ps.periodVal, encoded); err != nil {
				return nil, err
			}
		} else {
			after := source[ps.obj.start+1 : ps.obj.end]
			trimmed := bytes.TrimLeft(after, " \t\r\n")
			indent := after[:len(after)-len(trimmed)]
			comma := ""
			if ps.fieldCount > 0 {
				comma = ","
			}
			var inserted bytes.Buffer
			inserted.WriteByte('{')
			inserted.Write(indent)
			inserted.WriteString(`"period": `)
			inserted.Write(encoded)
			inserted.WriteString(comma)
			if err := replace(span{ps.obj.start, ps.obj.start + 1}, inserted.Bytes()); err != nil {
				return nil, err
			}
		}
	}

	out.Write(source[cursor:])
	result := out.Bytes()
	if err := validateJSON(result); err != nil {
		return nil, fmt.Errorf("生成的排班表格式有误: %w", err)
	}
	return result, nil
}
