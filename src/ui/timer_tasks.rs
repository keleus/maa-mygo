//! Edit one timer's task selection without modifying the live timer until Save.
use super::*;
use gpui_component::{
    input::{Enter, Escape},
    scroll::ScrollableElement,
};
use std::collections::BTreeSet;
use uuid::Uuid;

pub(super) struct Selection {
    index: usize,
    ids: Option<BTreeSet<Uuid>>,
    focus: FocusHandle,
    scroll: ScrollHandle,
}

impl Desktop {
    pub(super) fn timer_action(&mut self, act: Act) -> Result<()> {
        let editor = self.timer_tasks.as_mut().context("请先选择定时")?;
        match act {
            Act::Discard => self.timer_tasks = None,
            Act::AllTasks => editor.ids = None,
            Act::TimerTask(id) => {
                ensure!(
                    self.settings
                        .current()
                        .tasks
                        .iter()
                        .any(|task| task.id == id),
                    "任务已移除"
                );
                let ids = editor.ids.get_or_insert_with(BTreeSet::new);
                if !ids.remove(&id) {
                    ids.insert(id);
                }
            }
            Act::Save => {
                ensure!(
                    editor.ids.as_ref().is_none_or(|ids| !ids.is_empty()),
                    "请勾选具体任务，或选择「全部已启用」"
                );
                // The scheduler may have claimed a one-shot timer while the
                // picker was open. Update only its selection on the latest state.
                let mut next = self.settings.clone();
                let profile = next.current_mut();
                let timer = profile
                    .timers
                    .get_mut(editor.index)
                    .context("该定时已删除")?;
                timer.task_ids = editor.ids.clone();
                if timer.enabled {
                    profile.check_timer(&profile.timers[editor.index])?;
                }
                next.save(&home())?;
                self.settings = next;
                self.timer_tasks = None;
            }
            _ => anyhow::bail!("请先保存或取消定时任务选择"),
        }
        Ok(())
    }
}

impl Selection {
    pub(super) fn new(index: usize, timer: &model::Timer, w: &mut Window, cx: &App) -> Self {
        let focus = cx.focus_handle();
        focus.focus(w);
        Self {
            index,
            ids: timer.task_ids.clone(),
            focus,
            scroll: ScrollHandle::new(),
        }
    }

    pub(super) fn render(
        &self,
        ui: &Desktop,
        w: &Window,
        cx: &Context<Desktop>,
    ) -> impl IntoElement {
        let profile = ui.profile();
        let p = ui.palette;
        let timer = &profile.timers[self.index];
        let all = self.ids.is_none();
        let selected = |task: &Task| self.ids.as_ref().is_some_and(|ids| ids.contains(&task.id));
        let count = profile
            .tasks
            .iter()
            .filter(|t| t.enabled && (all || selected(t)))
            .count();
        let header = col()
            .flex_none()
            .gap_3()
            .px_5()
            .pt_5()
            .pb_3()
            .child(
                row()
                    .gap_2()
                    .child(strong("选择执行任务", 17., p.ink))
                    .child(pill(timer.time.clone(), p))
                    .child(div().flex_1())
                    .child(txt(format!("可执行 {count} 项"), 12.5, p.muted)),
            )
            .child(
                row()
                    .id("all-timer-tasks")
                    .p_3()
                    .rounded_lg()
                    .gap_3()
                    .border_1()
                    .border_color(rgb(if all { p.accent } else { p.line }))
                    .when(all, |r| r.bg(rgb(p.soft)))
                    .cursor_pointer()
                    .hover(move |r| r.border_color(rgb(p.accent)))
                    .child(icon(I::GalleryVerticalEnd, 18.).text_color(rgb(p.accent)))
                    .child(
                        col()
                            .flex_1()
                            .min_w_0()
                            .gap_1()
                            .child(strong("全部已启用", 14., p.ink))
                            .child(txt("自动包含以后启用的任务。", 12., p.muted)),
                    )
                    .when(all, |r| {
                        r.child(icon(I::Check, 17.).text_color(rgb(p.accent)))
                    })
                    .on_click(cx.listener(|this, _, w, cx| this.dispatch(Act::AllTasks, w, cx))),
            )
            .child(
                row()
                    .gap_2()
                    .child(strong("指定任务", 13., p.ink))
                    .child(txt("勾选后只执行所选任务", 12., p.muted)),
            );
        let mut rows = col()
            .id("scheduled-task-choices")
            .track_scroll(&self.scroll)
            .overflow_y_scroll()
            .min_h_0()
            .px_5()
            .gap_1p5()
            .pb_3();
        let row_height = if w.viewport_size().height < px(700.) {
            46.
        } else {
            50.
        };
        if profile.tasks.is_empty() {
            rows = rows.child(txt("当前队列为空，请先添加任务。", 13., p.muted).py_3());
        }
        for (i, task) in profile.tasks.iter().enumerate() {
            let id = task.id;
            let checked = selected(task);
            let ink = if task.enabled { p.ink } else { p.muted };
            rows = rows.child(
                row()
                    .id(("scheduled-task", i))
                    .flex_none()
                    .h(px(row_height))
                    .gap_2p5()
                    .px_3()
                    .border_1()
                    .border_color(rgb(if checked { p.accent } else { p.line }))
                    .when(checked, |r| r.bg(rgb(p.soft)))
                    .rounded_lg()
                    .cursor_pointer()
                    .hover(move |r| r.border_color(rgb(p.accent)))
                    .child(txt(format!("{:02}", i + 1), 12., p.muted).min_w(px(18.)))
                    .child(
                        col()
                            .min_w_0()
                            .flex_1()
                            .gap_0p5()
                            .child(strong(task.title(), 13.5, ink).truncate())
                            .child(txt(task.summary(), 12., p.muted).truncate()),
                    )
                    .when(!task.enabled, |r| r.child(txt("已关闭", 12., p.muted)))
                    .child(
                        row()
                            .flex_none()
                            .size(px(17.))
                            .rounded(px(4.))
                            .justify_center()
                            .border_1()
                            .border_color(rgb(if checked { p.solid } else { p.muted }))
                            .when(checked, |r| {
                                r.bg(rgb(p.solid))
                                    .child(icon(I::Check, 13.).text_color(rgb(0xffffff)))
                            }),
                    )
                    .on_click(
                        cx.listener(move |this, _, w, cx| this.dispatch(Act::TimerTask(id), w, cx)),
                    ),
            );
        }
        let footer = col()
            .flex_none()
            .p_4()
            .gap_3()
            .child(txt(
                "按队列顺序运行，跳过已关闭或不符合任务周计划的项目。",
                12.,
                p.muted,
            ))
            .when_some(ui.notice.as_ref(), |r, note| {
                r.child(txt(note.clone(), 12.5, p.danger))
            })
            .child(
                row()
                    .justify_end()
                    .gap_2()
                    .child(button(
                        "cancel-timer-selection",
                        "取消",
                        Act::Discard,
                        p,
                        cx,
                    ))
                    .child(primary(
                        "save-timer-selection",
                        "保存选择",
                        Act::Save,
                        p,
                        cx,
                    )),
            );
        let dialog = panel(p)
            .w(px(492.))
            .max_h((w.viewport_size().height - px(80.)).min(px(676.)))
            .shadow_lg()
            .child(header)
            .child(
                col()
                    .relative()
                    .min_h_0()
                    .child(rows)
                    .vertical_scrollbar(&self.scroll),
            )
            .child(divider(p))
            .child(footer);
        div()
            .id("timer-task-picker")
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
                let action = match e.keystroke.key.as_str() {
                    "escape" => Act::Discard,
                    "enter" => Act::Save,
                    _ => return,
                };
                cx.stop_propagation();
                ui.dispatch(action, w, cx);
            }))
            .capture_action(cx.listener(|ui, _: &Escape, w, cx| {
                cx.stop_propagation();
                ui.dispatch(Act::Discard, w, cx);
            }))
            .capture_action(cx.listener(|ui, _: &Enter, w, cx| {
                cx.stop_propagation();
                ui.dispatch(Act::Save, w, cx);
            }))
            .child(dialog)
    }
}

pub(super) fn summary(profile: &Profile, timer: &model::Timer) -> String {
    let Some(ids) = &timer.task_ids else {
        return format!("全部已启用 · {} 项", profile.enabled_count());
    };
    // The position disambiguates identical display names in the summary.
    // Only the stable ID participates in scheduling.
    let mut counts = HashMap::new();
    for task in &profile.tasks {
        *counts.entry(task.title()).or_insert(0) += 1;
    }
    let names = profile
        .tasks
        .iter()
        .enumerate()
        .filter(|(_, t)| ids.contains(&t.id))
        .map(|(i, task)| {
            let mut label = task.title();
            if counts[&label] > 1 {
                label = format!("{:02} {label}", i + 1);
            }
            if !task.enabled {
                label.push_str("（已关闭）");
            }
            label
        })
        .collect::<Vec<_>>();
    if names.is_empty() {
        "请重新选择任务".into()
    } else {
        format!("指定任务 · {}", names.join("、"))
    }
}
