package model

import (
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/keleus/maa-mygo/internal/jsondoc"
)

// Book is the saved Copilot workspace. It contains references, never loaded
// operation files or transient execution IDs.
type Book struct {
	Multi          bool           `json:"multi"`
	Single         *Entry         `json:"single"`
	Items          []Entry        `json:"items"`
	Options        map[string]any `json:"options"`
	SkipAdditional bool           `json:"skip_additional"`
}

type Entry struct {
	Filename        string  `json:"filename"`
	Stage           string  `json:"stage"`
	Title           string  `json:"title"`
	Kind            string  `json:"kind"`
	Checked         bool    `json:"checked"`
	IsRaid          bool    `json:"is_raid"`
	NavNameOverride string  `json:"nav_name_override,omitempty"`
	WindowsID       *uint32 `json:"windows_id,omitempty"`
}

func defaultBook() Book { return Book{Items: []Entry{}, Options: map[string]any{}} }

func (b Book) IsZero() bool {
	return !b.Multi && b.Single == nil && len(b.Items) == 0 && len(b.Options) == 0 && !b.SkipAdditional
}

func (b Book) clone() Book {
	b.Options = cloneMap(b.Options)
	b.Items = slices.Clone(b.Items)
	if b.Single != nil {
		e := *b.Single
		b.Single = &e
	}
	for _, e := range b.entries() {
		if e.WindowsID != nil {
			id := *e.WindowsID
			e.WindowsID = &id
		}
	}
	return b
}

func (b Book) entries() []*Entry {
	rows := make([]*Entry, 0, len(b.Items)+1)
	for i := range b.Items {
		rows = append(rows, &b.Items[i])
	}
	if b.Single != nil {
		rows = append(rows, b.Single)
	}
	return rows
}

func (b *Book) UnmarshalJSON(data []byte) error {
	v := defaultBook()
	if err := jsondoc.Fields(data, map[string]any{
		"multi": &v.Multi, "single": &v.Single, "items": &v.Items, "options": &v.Options,
		"skip_additional": &v.SkipAdditional,
	}); err != nil {
		return err
	}
	*b = v
	return nil
}

func (e *Entry) UnmarshalJSON(data []byte) error {
	var v Entry
	if err := jsondoc.Fields(data, map[string]any{
		"filename": &v.Filename, "stage": &v.Stage, "title": &v.Title, "kind": &v.Kind,
		"checked": &v.Checked, "is_raid": &v.IsRaid, "nav_name_override": &v.NavNameOverride,
		"windows_id": &v.WindowsID,
	}, "filename", "stage", "title", "kind", "checked", "is_raid"); err != nil {
		return err
	}
	*e = v
	return nil
}

func (b Book) validate() error {
	if len(b.Items) > 200 {
		return errors.New("作业列表不能超过 200 项")
	}
	for _, e := range b.entries() {
		if !slices.Contains([]string{"Normal", "Paradox", "Sss"}, e.Kind) || !utf8.ValidString(e.Title) || !utf8.ValidString(e.Stage) {
			return errors.New("作业类型或名称有误")
		}
		nav := e.NavNameOverride
		if !utf8.ValidString(nav) || utf8.RuneCountInString(nav) > 96 || strings.IndexFunc(nav, unicode.IsControl) >= 0 || strings.ContainsAny(nav, ":',.()|[]?，。【】｛｝；：") {
			return errors.New("导航关卡名无效")
		}
		id, ok := singleSource(e.Filename)
		if !ok {
			return errors.New("请重新导入无效作业")
		}
		if e.WindowsID != nil && (*e.WindowsID == 0 || !strings.HasPrefix(e.Filename, "local://") && id != *e.WindowsID) {
			return errors.New("Windows 作业编号与来源不符")
		}
	}
	if !validJSONValue(b.Options, 0) {
		return errors.New("自动战斗设置格式错误")
	}
	for key, v := range b.Options {
		var valid bool
		switch key {
		case "loop_times":
			valid = integerIn(v, 1, 9999)
		case "formation_index":
			valid = integerIn(v, 0, 4)
		case "support_unit_usage":
			valid = integerIn(v, 0, 3)
		case "formation", "use_sanity_potion", "assist_operbox", "use_imported_roster", "add_trust", "ignore_requirements":
			_, valid = v.(bool)
		case "support_unit_name":
			_, valid = v.(string)
		case "user_additional":
			var rows []any
			rows, valid = v.([]any)
			for _, row := range rows {
				oper, _ := row.(map[string]any)
				name, _ := oper["name"].(string)
				if strings.TrimSpace(name) == "" {
					valid = false
				}
				if skill, ok := oper["skill"]; ok && !integerIn(skill, 0, 3) {
					valid = false
				}
				if module, ok := oper["module"]; ok && !integerIn(module, -1, 5) {
					valid = false
				}
			}
		}
		if !valid {
			return errors.New("自动战斗设置含无效选项")
		}
	}
	return nil
}

// A saved row can refer to a local file or one operation, never a set. This
// check is purely syntactic and performs no network or filesystem access.
func singleSource(input string) (uint32, bool) {
	s := strings.TrimSpace(input)
	if s == "" || strings.ContainsRune(s, 0) || !utf8.ValidString(s) {
		return 0, false
	}
	for _, prefix := range []string{"{", "/", "builtin://", "local://"} {
		if strings.HasPrefix(s, prefix) {
			return 0, true
		}
	}
	s = strings.ToLower(s)
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
		u, err := url.Parse(s)
		if err != nil || !slices.Contains([]string{"zoot.plus", "www.zoot.plus", "prts.plus", "www.prts.plus"}, u.Hostname()) {
			return 0, false
		}
		route := u.EscapedPath()
		if strings.HasPrefix(u.Fragment, "/") {
			route, _, _ = strings.Cut(u.EscapedFragment(), "?")
		}
		kind, id, ok := strings.Cut(strings.Trim(route, "/"), "/")
		if ok {
			switch kind {
			case "operation", "copilot":
				return sourceNumber(id)
			case "operation-set", "set":
				return 0, false
			}
		}
		for pair := range strings.SplitSeq(u.RawQuery, "&") {
			key, value, _ := strings.Cut(pair, "=")
			key, _ = url.QueryUnescape(key)
			switch key {
			case "operationid", "copilotid", "operation":
				v, _ := url.QueryUnescape(value)
				return sourceNumber(v)
			case "operationsetid", "setid", "operation-set":
				return 0, false
			}
		}
		return 0, false
	}
	prefixed := strings.HasPrefix(s, "maa://") || strings.HasPrefix(s, "prts://")
	if prefixed {
		_, s, _ = strings.Cut(s, "://")
	}
	set := strings.HasPrefix(s, "s")
	if set {
		s = strings.TrimPrefix(s[1:], "/")
	}
	if !prefixed && !digits(s) {
		return 0, true
	}
	if set {
		return 0, false
	}
	return sourceNumber(s)
}

func digits(s string) bool {
	return s != "" && strings.IndexFunc(s, func(r rune) bool { return r < '0' || r > '9' }) < 0
}

func sourceNumber(s string) (uint32, bool) {
	n, err := strconv.ParseUint(s, 10, 32)
	return uint32(n), digits(s) && err == nil && n > 0
}
