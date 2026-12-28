//! A read-only view of one worker submission, independent of the live editor.
use super::*;
use crate::{engine::progress::Status, service::execution::Node};
use uuid::Uuid;

pub(super) struct View {
    seen: Option<Uuid>,
    pending: bool,
    pub(super) expanded: Option<Uuid>,
    current: Option<usize>,
    pipeline: ScrollHandle,
    pub(super) log: ListState,
    copied: Option<usize>,
}

impl Default for View {
    fn default() -> Self {
        Self {
            seen: None,
            pending: false,
            expanded: None,
            current: None,
            pipeline: ScrollHandle::new(),
            log: ListState::new(0, ListAlignment::Top, px(200.)),
            copied: None,
        }
    }
}

impl Desktop {
    // Observe actual admission, including windowless status-bar and timer
    // launches. Wait for drafts and modal interactions without activating a window.
    pub(super) fn follow_execution(&mut self, editing: bool) -> bool {
        let Some(run) = &self.service.run else {
            return false;
        };
        if self.execution.seen != Some(run.id) {
            self.execution = View {
                seen: Some(run.id),
                pending: true,
                ..Default::default()
            };
        }
        if !self.execution.pending
            || editing
            || self.settings.onboarding != Step::Complete
            || self.battle.loading.is_some()
            || self.picker.target.is_some()
            || self.dropdown.open.is_some()
            || self.queue_menu.is_some()
        {
            return false;
        }
        self.execution.pending = false;
        if run.status != Status::Running || self.page == Execution {
            return false;
        }
        self.page = Execution;
        self.notice = None;
        self.daily.open = false;
        self.battle.cancel();
        self.adding_task = false;
        self.reset_fields();
        true
    }

    pub(super) fn execution_action(&mut self, act: Act, cx: &mut Context<Self>) -> Result<()> {
        let run = self.service.run.as_ref().context("暂无队列执行记录")?;
        match act {
            Act::InspectNode(id) => {
                let index = run
                    .nodes
                    .iter()
                    .position(|n| n.task.id == id)
                    .context("队列已更新")?;
                if self.execution.expanded == Some(id) {
                    self.execution.expanded = None;
                } else {
                    self.execution.expanded = Some(id);
                    self.execution.pipeline.scroll_to_top_of_item(index);
                }
            }
            Act::LatestLog => self.execution.log.scroll_to(ListOffset::default()),
            Act::CopyLog => {
                let text = run
                    .logs
                    .iter()
                    .rev()
                    .map(|(time, msg)| format!("{time}  {msg}"))
                    .collect::<Vec<_>>()
                    .join("\n");
                cx.write_to_clipboard(ClipboardItem::new_string(text));
                self.execution.copied = Some(run.logs.len());
            }
            _ => unreachable!(),
        }
        Ok(())
    }

    pub(super) fn execution_header(&self, cx: &Context<Self>) -> Div {
        let p = self.palette;
        let Some(run) = &self.service.run else {
            return row();
        };
        let (label, color) = status_style(run.status, p);
        row()
            .justify_between()
            .flex_none()
            .h(px(83.))
            .gap_3()
            .child(
                col()
                    .gap_1()
                    .flex_1()
                    .min_w_0()
                    .child(
                        row()
                            .gap_3()
                            .child(strong("任务执行", 23., p.ink))
                            .child(strong(label, 13., color)),
                    )
                    .child(txt(run.title.clone(), 12.5, p.muted).truncate()),
            )
            .child(
                button("back-to-queue", "返回任务队列", Act::Page(Queue), p, cx)
                    .bg(rgb(p.card))
                    .border_1()
                    .border_color(rgb(p.line))
                    .h(px(36.)),
            )
            .when(run.status == Status::Running, |r| {
                r.child(
                    primary("stop", "■   停止", Act::Stop, p, cx)
                        .bg(rgb(p.danger))
                        .h(px(36.))
                        .px_4(),
                )
            })
    }

    pub(super) fn execution_page(&mut self, cx: &Context<Self>) -> Div {
        let p = self.palette;
        let Some(run) = &self.service.run else {
            return col();
        };
        let view = &mut self.execution;
        let current = run.nodes.iter().position(|n| n.status == Status::Running);
        if current != view.current && view.expanded.is_none() {
            if let Some(index) = current {
                view.pipeline.scroll_to_item(index);
            }
            view.current = current;
        }
        let done = run
            .nodes
            .iter()
            .filter(|n| n.status == Status::Completed)
            .count();
        let mut pipeline = col()
            .id("pipeline")
            .track_scroll(&view.pipeline)
            .flex_1()
            .min_h_0()
            .overflow_y_scroll()
            .px_3()
            .py_2();
        for (i, node) in run.nodes.iter().enumerate() {
            pipeline = pipeline.child(node_row(
                node,
                i,
                i + 1 == run.nodes.len(),
                view.expanded == Some(node.task.id),
                p,
                cx,
            ));
        }
        let left = panel(p)
            .w(relative(0.41))
            .min_w(px(296.))
            .h_full()
            .child(
                row()
                    .h(px(60.))
                    .flex_none()
                    .px_4()
                    .justify_between()
                    .child(
                        col()
                            .gap_0p5()
                            .child(strong("执行流程", 16., p.ink))
                            .child(txt("点击节点查看本次配置", 11.5, p.muted)),
                    )
                    .child(pill(format!("完成 {done} / {}", run.nodes.len()), p)),
            )
            .child(divider(p))
            .child(pipeline);

        // Insert at the head without moving the reader if they scrolled back.
        // GPUI measures and lays out only the visible variable-height rows.
        let old = view.log.item_count();
        let count = run.logs.len();
        if count > old {
            let top = view.log.logical_scroll_top();
            view.log.splice(0..0, count - old);
            if top.item_ix == 0 && top.offset_in_item == px(0.) {
                view.log.scroll_to(ListOffset::default());
            }
        }
        let log = list(
            view.log.clone(),
            cx.processor(|ui, index, _, _| {
                let entry = ui.service.run.as_ref().and_then(|run| run.logs.get(index));
                entry
                    .map_or_else(div, |(time, text)| log_line(time, text, ui.palette))
                    .into_any_element()
            }),
        )
        .flex_1()
        .min_h_0()
        .w_full();
        let right = panel(p)
            .flex_1()
            .min_w_0()
            .h_full()
            .child(
                row()
                    .h(px(60.))
                    .flex_none()
                    .px_4()
                    .gap_2()
                    .child(
                        col()
                            .flex_1()
                            .gap_0p5()
                            .child(strong("运行日志", 16., p.ink))
                            .child(txt(format!("本次共 {count} 条"), 11.5, p.muted)),
                    )
                    .child(button("latest-log", "回到最新", Act::LatestLog, p, cx))
                    .child(button(
                        "copy-log",
                        if view.copied == Some(count) {
                            "已复制"
                        } else {
                            "复制全部"
                        },
                        Act::CopyLog,
                        p,
                        cx,
                    )),
            )
            .child(divider(p))
            .child(log);
        let body = row()
            .gap_4()
            .min_h_0()
            .flex_1()
            .items_start()
            .child(left)
            .child(right);
        #[cfg(feature = "ui-smoke")]
        let body = smoke::observe_row("execution", body);
        body
    }
}

fn status_style(status: Status, p: Palette) -> (&'static str, u32) {
    match status {
        Status::Waiting => ("等待中", p.muted),
        Status::Running => ("执行中", p.accent),
        Status::Completed => ("已完成", p.accent),
        Status::Skipped => ("已跳过", p.muted),
        Status::Failed => ("执行失败", p.danger),
        Status::Stopped => ("已停止", p.muted),
        Status::Unstarted => ("未执行", p.muted),
    }
}

fn node_row(
    node: &Node,
    i: usize,
    last: bool,
    expanded: bool,
    p: Palette,
    cx: &Context<Desktop>,
) -> Stateful<Div> {
    let (label, color) = status_style(node.status, p);
    let id = node.task.id;
    let running = node.status == Status::Running;
    let marker = row()
        .size(px(26.))
        .flex_none()
        .rounded_full()
        .justify_center()
        .bg(rgb(if running {
            p.solid
        } else if node.status == Status::Completed {
            p.soft
        } else {
            p.tint
        }))
        .text_color(rgb(if running { 0xffffff } else { color }))
        .text_size(px(12.))
        .font_weight(FontWeight::SEMIBOLD)
        .child(match node.status {
            Status::Completed => icon(I::Check, 15.).into_any_element(),
            Status::Failed => icon(I::Close, 15.).into_any_element(),
            _ => (i + 1).to_string().into_any_element(),
        });
    let line = |show: bool| div().w(px(2.)).when(show, |d| d.bg(rgb(p.line)));
    let rail = col()
        .flex_none()
        .items_center()
        .child(line(i > 0).h(px(20.)).flex_none())
        .child(marker)
        .child(line(!last).flex_1());
    let caption = row()
        .h(px(58.))
        .gap_2()
        .px_2p5()
        .rounded(px(9.))
        .when(running, |r| r.bg(rgb(p.soft)))
        .when(expanded && !running, |r| r.bg(rgb(p.tint)))
        .child(
            col()
                .flex_1()
                .min_w_0()
                .gap_1()
                .child(strong(node.task.title(), 13.5, p.ink).truncate())
                .child(txt(node.task.summary(), 11.5, p.muted).truncate()),
        )
        .child(strong(label, 12., color).flex_none())
        .child(
            icon(
                if expanded {
                    I::ChevronDown
                } else {
                    I::ChevronRight
                },
                14.,
            )
            .text_color(rgb(p.muted)),
        );
    let content = col()
        .flex_1()
        .min_w_0()
        .py_1()
        .child(caption)
        .when(expanded, |d| d.child(configuration(&node.task, p)));
    let node = div()
        .flex()
        .flex_row()
        .flex_none()
        .gap_2()
        .child(rail)
        .child(content);
    #[cfg(feature = "ui-smoke")]
    let node = if i == 0 {
        smoke::observe_row("first-node", node)
    } else {
        node
    };
    node.id(("run-node", i))
        .cursor_pointer()
        .hover(move |d| d.bg(rgb(p.tint)).rounded_lg())
        .on_click(cx.listener(move |ui, _, w, cx| ui.dispatch(Act::InspectNode(id), w, cx)))
}

fn configuration(task: &Task, p: Palette) -> Div {
    let mut details = col()
        .gap_2()
        .px_2p5()
        .py_3()
        .child(strong(
            format!("{} · 本次配置（只读）", task.label()),
            12.,
            p.ink,
        ))
        .child(setting("周计划", weekdays(&task.days), p));
    let fields = catalog::spec(&task.kind).map_or(&[][..], |spec| spec.fields.as_slice());
    for field in fields {
        let Some(value) = task.params.get(field.key) else {
            continue;
        };
        let text = match value {
            serde_json::Value::Bool(on) => if *on { "开启" } else { "关闭" }.into(),
            serde_json::Value::String(s) => s.clone(),
            _ => field.display(&task.params),
        };
        details = details.child(setting(field.title, text, p));
    }
    // Keep custom JSON keys that don't have a catalog entry.
    if let Some(params) = task.params.as_object() {
        for (key, value) in params {
            if !fields.iter().any(|f| f.key == key) {
                details = details.child(setting(key, value.to_string(), p));
            }
        }
    }
    details
}

fn setting(name: &str, value: String, p: Palette) -> Div {
    row()
        .items_start()
        .gap_2()
        .child(txt(name.to_owned(), 12., p.muted).w(relative(0.44)))
        .child(
            txt(
                if value.is_empty() {
                    "未设置".into()
                } else {
                    value
                },
                12.,
                p.ink,
            )
            .flex_1()
            .min_w_0(),
        )
}

fn log_line(time: &str, text: &str, p: Palette) -> Div {
    let color = if text.contains("失败") || text.contains("Error:") {
        p.danger
    } else {
        p.ink
    };
    row()
        .items_start()
        .px_4()
        .py_2()
        .gap_3()
        .child(
            txt(
                time.split_whitespace().last().unwrap_or(time).to_owned(),
                12.,
                p.muted,
            )
            .font_family("Menlo")
            .line_height(px(20.))
            .flex_none(),
        )
        .child(
            txt(text.to_owned(), 13., color)
                .line_height(px(20.))
                .flex_1()
                .min_w_0(),
        )
}
