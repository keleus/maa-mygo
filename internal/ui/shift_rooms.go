package ui

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/shift"
)

type shiftRequest struct {
	task      *taskDraft
	rule      string
	tab, plan int
}

type shiftDocument struct {
	draft *shift.Draft
	staff shift.Staffing
}

type roomDraft struct {
	room           shift.Room
	names          *ui.Signal[string]
	skip, autofill *ui.Signal[bool]
}

var roomTypes = map[string]string{
	"trading": "贸易站", "manufacture": "制造站", "power": "发电站", "dormitory": "宿舍",
	"control": "控制中枢", "meeting": "会客室", "hire": "办公室", "processing": "加工站", "training": "训练室", "recycle": "回收站",
}

var products = map[string]string{"LMD": "龙门币", "Pure Gold": "赤金", "Battle Record": "作战记录", "Orundum": "合成玉", "Originium Shard": "源石碎片", "Chip": "芯片"}

func roomName(room shift.Room) string {
	return fmt.Sprintf("%s %d", cmp.Or(roomTypes[room.Facility], facilityName(room.Facility)), room.Number)
}

func newRoomDrafts(staff shift.Staffing) [][]roomDraft {
	rows := make([][]roomDraft, len(staff.Plans))
	for i, plan := range staff.Plans {
		for _, r := range plan.Rooms {
			rows[i] = append(rows[i], roomDraft{r, ui.NewSignal(strings.Join(r.Operators, ", ")), ui.NewSignal(r.Skip), ui.NewSignal(r.Autofill)})
		}
	}
	return rows
}

func (e *shiftEditor) editedRooms() []shift.Room {
	var edits []shift.Room
	for _, plan := range e.rooms {
		for _, row := range plan {
			r := row.room
			changed := row.names.Peek() != strings.Join(r.Operators, ", ")
			if !changed && row.skip.Peek() == r.Skip && row.autofill.Peek() == r.Autofill {
				continue
			}
			if changed {
				r.Operators = splitList(row.names.Peek())
			}
			r.Skip, r.Autofill = row.skip.Peek(), row.autofill.Peek()
			edits = append(edits, r)
		}
	}
	return edits
}

func (a *desktop) shiftRoomForm(e *shiftEditor, locked func() bool) {
	staff := e.staff
	var codes []string
	for i := range staff.Plans {
		codes = append(codes, strconv.Itoa(i))
	}
	query := ui.NewSignal("")
	ui.Row().Style(s.Gap(8), s.NoShrink(true)).Children(func() {
		ui.SelectNamed(e.roomPlan, codes, func(key string) string {
			i, _ := strconv.Atoi(key)
			return fmt.Sprintf("%d · %s", i+1, e.draft.Table.Plans[i].Name)
		}).Label("选择编辑班次").Style(input, flex, s.Basis(0), s.MinWidth(0)).Disabled(locked)
		ui.SearchField(query).Label("搜索房间或干员").Placeholder("房间或干员").Style(searchInput, flex, s.Basis(0))
	})
	ui.Text("按进驻顺序填写干员名，用逗号分隔。只修改当前班的房间。").Style(muted, s.NoShrink(true))
	ui.DynamicOn(e.roomPlan.Get, func(key string) {
		i, _ := strconv.Atoi(key)
		plan := staff.Plans[i]
		ui.ScrollView().Style(flex, s.Gap(9)).Children(func() {
			if plan.Description != "" {
				ui.Text(plan.Description).Style(muted, s.TextColor(ink), s.NoShrink(true))
			}
			if staff.Description != "" || staff.Author != "" {
				expanded := ui.NewSignal(false)
				ui.Button(func() string {
					if expanded.Get() {
						return "收起排班说明"
					}
					if staff.Author != "" {
						return "排班说明 · " + staff.Author
					}
					return "展开排班说明"
				}).Style(smallButton, s.NoShrink(true)).OnClick(func() { expanded.Set(!expanded.Peek()) })
				ui.Show(expanded, func() { ui.Text(staff.Description).Style(muted, s.NoShrink(true)).Selectable() })
			}
			rows := e.rooms[i]
			if len(rows) == 0 {
				ui.Text("这个班次没有可编辑的房间干员列表。原有字段将保留。").Style(muted)
				return
			}
			filtered := ui.NewMemoFunc(func() []int {
				needle := strings.ToLower(strings.TrimSpace(query.Get()))
				var selected []int
				for j, row := range rows {
					r := row.room
					// Match the opened roster so typing into a filtered result
					// never makes that room disappear under the cursor.
					text := roomName(r) + " " + r.Facility + " " + strings.Join(r.Operators, " ") + " " + products[r.Product]
					if strings.Contains(strings.ToLower(text), needle) {
						selected = append(selected, j)
					}
				}
				return selected
			}, slices.Equal)
			ui.Show(func() bool { return len(filtered.Get()) == 0 }, func() { ui.Text("当前班次没有匹配的房间或干员").Style(muted) })
			ui.For(filtered, func(j int) int { return j }, func(j int) {
				row := rows[j]
				r := row.room
				name := roomName(r)
				ui.Column().Style(s.NoShrink(true), s.Gap(7), s.Padding(10), s.Background(tint), s.Radius(10)).Children(func() {
					ui.Row().Style(s.Gap(10), s.Wrap(true)).Children(func() {
						ui.Text(name).Style(caption, s.TextColor(ink), s.NoShrink(true))
						if r.Product != "" {
							ui.Text(cmp.Or(products[r.Product], r.Product)).Style(muted)
						}
						ui.Spacer()
						if r.CanAutofill() {
							ui.Switch(row.autofill, "自动补位").Label(name + "自动补位").Disabled(locked)
						}
						if r.CanSkip() {
							ui.Switch(row.skip, "跳过").Label("跳过" + name).Disabled(locked)
						}
					})
					field := a.textField(row.names).Placeholder("填写干员名称")
					field.Label(name+"干员").ReadOnly(locked).Style(input, s.NoShrink(true), s.When(row.skip.Get, s.TextColor(s.Palette.TextMuted)))
				})
			})
		})
	})
}
