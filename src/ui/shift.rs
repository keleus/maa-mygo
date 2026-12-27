//! A modal draft keeps partial input and linked changes out of the running queue.
use super::*;
use crate::choices::{ShiftDraft, ShiftTime};
use gpui_component::{input::Escape, scroll::ScrollableElement};

type Node = (usize, usize, usize); // plan, period, start/end

#[derive(Clone, Copy, Debug, PartialEq)]
pub(super) enum Action {
    Open,
    Lock,
    Offset(i64),
    Add(usize),
    Remove(usize, usize),
    SaveCopy,
}

pub(super) struct Editor {
    draft: ShiftDraft,
    shared: bool,
    linked: bool,
    focus: FocusHandle,
    pub(super) scroll: ScrollHandle,
    pub(super) inputs: HashMap<Node, Entity<InputState>>,
}

impl Desktop {
    pub(super) fn shift_action(
        &mut self,
        act: Act,
        w: &mut Window,
        cx: &mut Context<Self>,
    ) -> Result<()> {
        if act == Act::Shift(Action::Open) {
            self.flush(cx)?;
            self.reset_fields();
            let task = self.task().context("请先选择基建任务")?;
            ensure!(
                task.kind == "Infrast" && task.params["mode"] == 10000,
                "请先选择排班表模式"
            );
            let key = task.params["filename"].as_str().context("请先选择排班表")?;
            let draft = ShiftDraft::open(&self.service.installed.active, key)?;
            let mut editor = Editor {
                linked: draft.has_periods(),
                shared: draft.shared_by_profiles(&self.settings),
                draft,
                focus: cx.focus_handle(),
                scroll: ScrollHandle::new(),
                inputs: HashMap::new(),
            };
            editor.focus.focus(w);
            editor.build_inputs(w, cx);
            self.confirm = None;
            self.shift_editor = Some(editor);
            return Ok(());
        }
        let editor = self.shift_editor.as_mut().context("请重新打开时段编辑器")?;
        match act {
            Act::Discard => self.shift_editor = None,
            Act::Save | Act::Shift(Action::SaveCopy) => {
                editor.validate(None, cx)?;
                let copy =
                    editor.draft.copy_only || editor.shared || act == Act::Shift(Action::SaveCopy);
                editor.draft.save(&mut self.settings, self.selected, copy)?;
                self.shift_editor = None;
                self.reset_fields();
                self.service.status = if copy {
                    "已另存排班表并切换到本地副本"
                } else {
                    "排班时段已保存"
                }
                .into();
                self.service.error = false;
            }
            Act::Shift(Action::Lock) => {
                editor.validate(None, cx)?;
                editor.linked = !editor.linked;
            }
            Act::Shift(Action::Offset(minutes)) => {
                editor.validate(None, cx)?;
                editor.draft.offset(chrono::TimeDelta::minutes(minutes));
                editor.refresh(None, w, cx);
            }
            Act::Shift(Action::Add(i)) => {
                editor.draft.add(i);
                editor.build_inputs(w, cx);
                editor.scroll.scroll_to_item(i);
            }
            Act::Shift(Action::Remove(i, j)) => {
                editor.validate(Some((i, j)), cx)?;
                editor.draft.shift.plans[i].periods.remove(j);
                // Rebind shifted row indices without dropping unfinished edits in other plans.
                editor
                    .inputs
                    .retain(|&(plan, row, _), _| plan != i || row < j);
                editor.build_inputs(w, cx);
            }
            _ => anyhow::bail!("请先保存或取消排班时段编辑"),
        }
        Ok(())
    }
}

impl Editor {
    fn build_inputs(&mut self, w: &mut Window, cx: &mut Context<Desktop>) {
        for (i, plan) in self.draft.shift.plans.iter().enumerate() {
            for (j, pair) in plan.periods.iter().enumerate() {
                for (side, time) in pair.iter().enumerate() {
                    let node = (i, j, side);
                    self.inputs.entry(node).or_insert_with(|| {
                        let input = cx.new(|cx| {
                            InputState::new(w, cx)
                                .placeholder("HH:MM")
                                .default_value(time.to_string())
                        });
                        cx.subscribe_in(&input, w, move |ui, input, ev: &InputEvent, w, cx| {
                            if !matches!(ev, InputEvent::Change) {
                                return;
                            }
                            let Some(editor) = ui.shift_editor.as_mut() else {
                                return;
                            };
                            if editor.inputs.get(&node) != Some(input) {
                                return;
                            }
                            ui.notice = None;
                            let text = input.read(cx).value();
                            if let Some(time) = ShiftTime::parse(&text, side == 1)
                                && time != editor.draft.shift.plans[i].periods[j][side]
                            {
                                editor.draft.set(node, time, editor.linked);
                                if editor.linked {
                                    editor.refresh(Some(node), w, cx);
                                }
                            }
                            cx.notify();
                        })
                        .detach();
                        input
                    });
                }
            }
        }
    }
    fn refresh(&self, active: Option<Node>, w: &mut Window, cx: &mut Context<Desktop>) {
        for (&node @ (i, j, side), state) in &self.inputs {
            if Some(node) == active {
                continue;
            }
            let value = self.draft.shift.plans[i].periods[j][side];
            // Ignore echoed Change events and never replace a partial edit.
            if ShiftTime::parse(&state.read(cx).value(), side == 1).is_some_and(|old| value != old)
            {
                state.update(cx, |s, cx| s.set_value(value.to_string(), w, cx));
            }
        }
    }
    fn validate(&self, removing: Option<(usize, usize)>, cx: &App) -> Result<()> {
        for (&(i, j, side), state) in &self.inputs {
            if removing != Some((i, j))
                && ShiftTime::parse(&state.read(cx).value(), side == 1)
                    != Some(self.draft.shift.plans[i].periods[j][side])
            {
                self.scroll.scroll_to_item(i);
                anyhow::bail!(
                    "「{}」第 {} 个时段的{}时间无效，请按 HH:MM 填写",
                    self.draft.shift.plans[i].name,
                    j + 1,
                    if side == 0 { "开始" } else { "结束" },
                );
            }
        }
        Ok(())
    }
    fn field(&self, node: Node, p: Palette, cx: &App) -> Div {
        let state = &self.inputs[&node];
        let invalid = ShiftTime::parse(&state.read(cx).value(), node.2 == 1).is_none();
        div()
            .w(px(106.))
            .flex_none()
            .rounded_md()
            .border_1()
            .border_color(if invalid {
                rgb(p.danger).into()
            } else {
                transparent_black()
            })
            .child(Input::new(state).small().h(px(32.)))
    }
    pub(super) fn render(
        &self,
        notice: Option<&str>,
        p: Palette,
        w: &Window,
        cx: &Context<Desktop>,
    ) -> impl IntoElement {
        let linked = self.linked;
        let ink = if linked { p.accent } else { p.muted };
        let lock = button("shift-lock", "", Act::Shift(Action::Lock), p, cx)
            .gap_1p5()
            .text_color(rgb(ink))
            .bg(rgb(if linked { p.soft } else { p.tint }))
            .child(lock_icon(linked, ink))
            .child(if linked {
                "已锁定间隔"
            } else {
                "独立编辑"
            });
        let header = row()
            .gap_3()
            .child(
                col()
                    .gap_1()
                    .flex_1()
                    .min_w_0()
                    .child(strong("编辑排班时段", 17., p.ink))
                    .child(txt(self.draft.shift.title.clone(), 12.5, p.muted).truncate()),
            )
            .child(lock);
        let mut controls = col().gap_2p5().p_5().flex_none().child(header);
        if self.draft.has_periods() {
            let mut offsets = row().gap_2().child(strong("整体偏移", 13., p.ink).flex_1());
            for (minutes, label) in [
                (-60, "−1 小时"),
                (-15, "−15 分钟"),
                (15, "＋15 分钟"),
                (60, "＋1 小时"),
            ] {
                offsets = offsets.child(
                    button(
                        format!("offset-{minutes}"),
                        label,
                        Act::Shift(Action::Offset(minutes)),
                        p,
                        cx,
                    )
                    .px_2p5()
                    .text_size(px(12.5))
                    .h(px(29.)),
                );
            }
            controls = controls
                .child(txt(
                    if linked {
                        "修改任一时间，所有班次会同步移动。点右上角的锁可单独修改。"
                    } else {
                        "只修改当前时间。点右上角的锁，改一个时间就能移动所有班次。"
                    },
                    12.5,
                    p.muted,
                ))
                .child(offsets);
        } else {
            controls = controls.child(txt(
                "点击「添加时段」为各班次设置起止时间，默认值按班次数均分全天。",
                12.5,
                p.muted,
            ));
        }
        let now = chrono::Local::now().time();
        let current = self
            .draft
            .shift
            .plans
            .iter()
            .position(|plan| plan.covers(now));
        let mut list = col()
            .id("shift-plans")
            .track_scroll(&self.scroll)
            .overflow_y_scroll()
            .min_h_0()
            .gap_2p5()
            .px_5()
            .py_3();
        for (i, plan) in self.draft.shift.plans.iter().enumerate() {
            let mut group = col()
                .gap_2()
                .flex_none()
                .rounded_lg()
                .p_3()
                .bg(rgb(p.tint))
                .child(
                    row()
                        .gap_2()
                        .child(strong(plan.name.clone(), 13., p.ink).min_w_0().truncate())
                        .when(current == Some(i), |r| r.child(pill("当前时段", p)))
                        .child(div().flex_1())
                        .child(
                            button(
                                format!("add-period-{i}"),
                                "＋ 添加时段",
                                Act::Shift(Action::Add(i)),
                                p,
                                cx,
                            )
                            .text_color(rgb(p.accent))
                            .text_size(px(12.))
                            .px_1()
                            .h(px(24.)),
                        ),
                );
            for (j, [start, end]) in plan.periods.iter().enumerate() {
                group = group.child(
                    row()
                        .gap_2()
                        .child(txt("开始", 12., p.muted))
                        .child(self.field((i, j, 0), p, cx))
                        .child(icon(I::ArrowRight, 14.).text_color(rgb(p.muted)))
                        .child(txt("结束", 12., p.muted))
                        .child(self.field((i, j, 1), p, cx))
                        .when(start.clock() > end.clock(), |r| r.child(pill("次日", p)))
                        .child(div().flex_1())
                        .child(glyph(
                            format!("remove-period-{i}-{j}"),
                            I::Delete,
                            Act::Shift(Action::Remove(i, j)),
                            p,
                            cx,
                        )),
                );
            }
            list = list.child(group);
        }
        let copy = self.draft.copy_only || self.shared;
        let footer = col()
            .flex_none()
            .gap_3()
            .px_5()
            .py_4()
            .child(txt(
                if self.shared {
                    "其他配置正在使用这份排班表。保存时会为当前任务另存副本。"
                } else if copy {
                    "保存时会将排班表导入 MaaMac，当前任务将使用副本。"
                } else {
                    "保存会更新共用此副本的所有任务。如需单独调整，请另存。"
                },
                12.,
                p.muted,
            ))
            .when_some(notice, |f, message| {
                f.child(txt(message.to_owned(), 12.5, p.danger))
            })
            .child(
                row()
                    .gap_2()
                    .justify_end()
                    .child(button("cancel-shift", "取消", Act::Discard, p, cx))
                    .when(!copy, |r| {
                        r.child(button(
                            "copy-shift",
                            "另存并使用",
                            Act::Shift(Action::SaveCopy),
                            p,
                            cx,
                        ))
                    })
                    .child(primary(
                        "save-shift",
                        if copy {
                            "保存副本并使用"
                        } else {
                            "保存到副本"
                        },
                        Act::Save,
                        p,
                        cx,
                    )),
            );
        let dialog = panel(p)
            .w(px(544.))
            .max_h((w.viewport_size().height - px(86.)).min(px(680.)))
            .shadow_lg()
            .child(controls)
            .child(divider(p))
            .child(
                col()
                    .relative()
                    .min_h_0()
                    .child(list)
                    .vertical_scrollbar(&self.scroll),
            )
            .child(divider(p))
            .child(footer);
        div()
            .id("shift-editor")
            .absolute()
            .inset_0()
            .occlude()
            .track_focus(&self.focus)
            .tab_group()
            .flex()
            .items_center()
            .justify_center()
            .bg(rgba(0x07121e66))
            .capture_key_down(cx.listener(|ui, e: &KeyDownEvent, w, cx| {
                if e.keystroke.key == "escape" {
                    cx.stop_propagation();
                    ui.dispatch(Act::Discard, w, cx);
                }
            }))
            .capture_action(cx.listener(|ui, _: &Escape, w, cx| {
                cx.stop_propagation();
                ui.dispatch(Act::Discard, w, cx);
            }))
            .child(dialog)
    }
}

// Match the inspector's monochrome icons in both themes.
fn lock_icon(linked: bool, color: u32) -> Div {
    div()
        .relative()
        .w(px(16.))
        .h(px(16.))
        .flex_none()
        .child(
            div()
                .absolute()
                .top_0()
                .left(px(if linked { 4. } else { 7. }))
                .w(px(8.))
                .h(px(8.))
                .rounded_t(px(5.))
                .border_2()
                .border_b_0()
                .border_color(rgb(color)),
        )
        .child(
            div()
                .absolute()
                .bottom_0()
                .left(px(1.))
                .w(px(14.))
                .h(px(10.))
                .rounded(px(3.))
                .border_2()
                .border_color(rgb(color)),
        )
}
