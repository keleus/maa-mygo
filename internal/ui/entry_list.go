package ui

import (
	"fmt"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Lists in imported files may contain duplicate names. Binding each position
// to the current item avoids using a label as identity after a drag or edit.
// A nil update would be ambiguous, so unordered lists use a zero row limit
// for sorting and keep the edit and remove actions.
func entryList[T any](a *desktop, label, noun string, rows func() []T, update func([]T), describe func(T) string, edit func(int), limit int) {
	positions := ui.NewMemoFunc(func() []int {
		v := make([]int, len(rows()))
		for i := range v {
			v[i] = i
		}
		return v
	}, slices.Equal)
	reorder := func(indices []int, to int) {
		if !a.editorLocked() {
			update(ui.MoveItems(rows(), indices, to))
		}
	}
	sortable := limit > 0
	if !sortable {
		limit = 5
	}
	list := ui.List(positions, func(i int) int { return i }, func(i int, row ui.ListRow) {
		text := func() string {
			items := rows()
			if i >= len(items) {
				return ""
			}
			return describe(items[i])
		}
		name := fmt.Sprintf("第 %d 个%s", i+1, noun)
		row.Element().Label(name).OnDragMissed(func(ui.Point) {})
		ui.Row().Style(s.Height(38), s.Gap(5), s.Padding(0, 7), s.Radius(9), s.Background(tint)).Children(func() {
			if sortable {
				ui.Icon(stageGrip).Style(s.Width(16), s.Height(16), s.TextColor(s.Palette.TextMuted))
				ui.Text(fmt.Sprintf("%02d", i+1)).Style(muted)
			}
			ui.Text(text).Style(caption, flex, s.SingleLine(true)).Tooltip(text)
			if edit != nil {
				ui.Button("编辑").Label("编辑"+name).Style(smallButton, s.Padding(0, 6)).Disabled(a.editorLocked).OnClick(func() { edit(i) })
			}
			if sortable {
				iconButton("上移"+name, up, func() { reorder([]int{i}, i-1) }).Disabled(func() bool { return a.editorLocked() || i == 0 })
				iconButton("下移"+name, down, func() { reorder([]int{i}, i+2) }).Disabled(func() bool { return a.editorLocked() || i+1 >= len(rows()) })
			}
			iconButton("移除"+name, trash, func() {
				items := rows()
				if !a.editorLocked() && i < len(items) {
					update(slices.Delete(slices.Clone(items), i, i+1))
				}
			}).Disabled(a.editorLocked)
		})
	}).RowHeight(42).Label(label).SelectionColor(s.Transparent).Style(s.NoShrink(true), s.Height(func() float32 {
		return float32(min(limit, len(rows())) * 42)
	}))
	if sortable {
		list.Reorder(reorder)
	}
	ui.Watch(func() int { return len(rows()) }, func(n, prev int) {
		if prev > 0 && n > prev {
			list.ScrollTo(n-1, s.End)
		}
	})
}
