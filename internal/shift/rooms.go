package shift

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"slices"
)

// Staffing describes only the editable parts of a plan. Opaque room formats
// remain in the original document, including their exact JSON representation.
type Staffing struct {
	Author, Description string
	Plans               []StaffingPlan
}

type StaffingPlan struct {
	Description string
	Rooms       []Room
}

type Room struct {
	Facility, Product         string
	Number                    int
	Operators                 []string
	Skip, Autofill            bool
	source                    *byte
	operators, skip, autofill span
}

func (r Room) CanSkip() bool     { return r.skip.end != 0 }
func (r Room) CanAutofill() bool { return r.autofill.end != 0 }

type member struct {
	key string
	span
}

// The document has already passed scanDocument. Use decoder offsets to find
// exact value tokens, so an edited room cannot alter an identically named
// operator in another room, large IDs, unknown fields or even whitespace.
func members(src []byte, parent span, kind json.Delim) []member {
	if parent.end == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(src[parent.start:parent.end]))
	if token, err := dec.Token(); err != nil || token != kind {
		return nil
	}
	var out []member
	seen := make(map[string]bool)
	var raw json.RawMessage
	for dec.More() {
		var key string
		if kind == '{' {
			token, err := dec.Token()
			if err != nil {
				return nil
			}
			key, _ = token.(string)
			// Preserve ambiguous objects as read-only.
			if seen[key] {
				return nil
			}
			seen[key] = true
		}
		if err := dec.Decode(&raw); err != nil {
			return nil
		}
		end := parent.start + int(dec.InputOffset())
		out = append(out, member{key, span{end - len(raw), end}})
	}
	return out
}

func fieldsOf(src []byte, parent span) map[string]span {
	fields := map[string]span{}
	for _, m := range members(src, parent, '{') {
		fields[m.key] = m.span
	}
	return fields
}

// Staffing is optional. A table that has no editable rooms can still use
// all of the time controls. It is loaded only when opening the editor.
func (d *Draft) Staffing() Staffing {
	src := d.original
	read := func(sp span, to any) bool {
		return sp.end > sp.start && src[sp.start] != 'n' && json.Unmarshal(src[sp.start:sp.end], to) == nil
	}
	root := fieldsOf(src, span{0, len(src)})
	var info Staffing
	read(root["author"], &info.Author)
	read(root["description"], &info.Description)
	info.Plans = make([]StaffingPlan, len(d.Table.Plans))
	plans := members(src, root["plans"], '[')
	if len(plans) != len(info.Plans) {
		return info
	}
	for i, p := range plans {
		plan := &info.Plans[i]
		fields := fieldsOf(src, p.span)
		read(fields["description"], &plan.Description)
		for _, g := range members(src, fields["rooms"], '{') {
			for n, room := range members(src, g.span, '[') {
				f := fieldsOf(src, room.span)
				r := Room{Facility: g.key, Number: n + 1, source: &src[0], operators: f["operators"]}
				// Decoding null into a string silently produces "". Keep mixed
				// or extended rosters opaque instead of losing their entries.
				var names []*string
				if !read(r.operators, &names) || slices.Contains(names, nil) {
					continue
				}
				for _, name := range names {
					r.Operators = append(r.Operators, *name)
				}
				read(f["product"], &r.Product)
				if read(f["skip"], &r.Skip) {
					r.skip = f["skip"]
				}
				if read(f["autofill"], &r.Autofill) {
					r.autofill = f["autofill"]
				}
				plan.Rooms = append(plan.Rooms, r)
			}
		}
	}
	return info
}

// Changes refer to positions in the opened file. Apply them before editing
// periods, whose insertion or removal can shift every following byte offset.
func (d *Draft) withRooms(rooms []Room) ([]byte, error) {
	if len(rooms) == 0 {
		return d.original, nil
	}
	type patch struct {
		span
		data []byte
	}
	var patches []patch
	for _, r := range rooms {
		if len(d.original) == 0 || r.source != &d.original[0] || r.operators.end == 0 {
			return nil, errors.New("房间不属于当前排班表，请重新打开")
		}
		var before []string
		if err := json.Unmarshal(d.original[r.operators.start:r.operators.end], &before); err != nil {
			return nil, err
		}
		if !slices.Equal(before, r.Operators) {
			values := r.Operators
			if values == nil {
				values = []string{}
			}
			encoded, err := json.Marshal(values)
			if err != nil {
				return nil, err
			}
			patches = append(patches, patch{r.operators, encoded})
		}
		addFlag := func(pos span, value bool) {
			if pos.end != 0 && (d.original[pos.start] == 't') != value {
				encoded, _ := json.Marshal(value)
				patches = append(patches, patch{pos, encoded})
			}
		}
		addFlag(r.skip, r.Skip)
		addFlag(r.autofill, r.Autofill)
	}
	if len(patches) == 0 {
		return d.original, nil
	}
	slices.SortFunc(patches, func(a, b patch) int { return cmp.Compare(a.start, b.start) })
	var out bytes.Buffer
	cursor := 0
	for _, p := range patches {
		if p.start < cursor || p.end > len(d.original) {
			return nil, errors.New("排班表的房间字段重复或已更改")
		}
		out.Write(d.original[cursor:p.start])
		out.Write(p.data)
		cursor = p.end
	}
	out.Write(d.original[cursor:])
	return out.Bytes(), nil
}
