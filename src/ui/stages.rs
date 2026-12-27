//! A single editable combobox for the primary stage, alternatives and stock plans.
//! Search text stays local until a row is chosen or the user presses Return.
use super::*;
use crate::stages::{Menu as StageMenu, Stage, manual_code, normalize};
use gpui_component::input::{Enter, Escape, MoveDown, MoveUp};
use gpui_component::scroll::ScrollableElement;
use std::{cell::Cell, rc::Rc};

#[derive(Clone, Copy, Debug, PartialEq)]
pub(super) enum Target {
    Primary,
    Backup,
    Stock,
    StockRow(usize),
}

#[derive(Default)]
pub(super) struct Picker {
    pub target: Option<Target>,
    activities: bool,
    only_open: bool,
    cursor: Option<usize>,
    scroll: ScrollHandle,
    bounds: Rc<Cell<Bounds<Pixels>>>,
}

impl Picker {
    pub(super) fn changed(&mut self) {
        self.cursor = None;
        self.scroll.set_offset(Point::default());
    }
}

struct Row {
    code: String,
    label: String,
    info: String,
    group: String,
    closed: bool,
    disabled: bool,
}
impl Row {
    fn from(s: &Stage) -> Self {
        Self {
            code: s.code.clone(),
            label: s.display().to_owned(),
            info: s
                .required
                .as_ref()
                .map_or_else(|| s.detail.clone(), |v| format!("需 MaaCore {v}")),
            group: s.group.clone(),
            closed: !s.open,
            disabled: s.required.is_some(),
        }
    }
}

fn rows(menu: &StageMenu, main: &[Stage], picker: &Picker, query: &str) -> Vec<Row> {
    let q = query.trim().to_ascii_lowercase();
    let exact = normalize(query);
    let mut result = vec![];
    let mut seen = std::collections::HashSet::new();
    let candidates = menu.events.iter().chain(
        menu.permanent
            .iter()
            .chain(main)
            .filter(|_| !picker.activities),
    );
    for item in candidates {
        if item.code.is_empty() && picker.target != Some(Target::Primary) {
            continue;
        }
        if (picker.only_open && !item.open) || !item.matches(&q) && item.code != exact {
            continue;
        }
        if seen.insert(item.code.clone()) {
            result.push(Row::from(item));
        }
    }
    if !q.is_empty() {
        result.sort_by_key(|r| {
            if r.code.eq_ignore_ascii_case(&exact) {
                0
            } else if r.code.to_ascii_lowercase().starts_with(&q) {
                1
            } else {
                2
            }
        });
        if !picker.activities
            && manual_code(&exact)
            && !menu
                .events
                .iter()
                .chain(&menu.permanent)
                .chain(main)
                .any(|r| r.code.eq_ignore_ascii_case(&exact))
            && (result.is_empty()
                || exact.contains('-') && exact.chars().last().is_some_and(|c| c.is_ascii_digit()))
        {
            result.insert(
                0,
                Row {
                    code: exact.clone(),
                    label: exact,
                    info: "直接使用此编号".into(),
                    group: "手动输入".into(),
                    closed: false,
                    disabled: false,
                },
            );
        }
    }
    result
}

impl Desktop {
    pub(super) fn close_picker(&mut self) {
        self.picker.target = None;
        self.picker.changed();
        self.inputs.remove("aux-stage-search");
    }
    pub(super) fn browse(
        &mut self,
        target: Target,
        activities: bool,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        let same = self.picker.target == Some(target) && self.picker.activities == activities;
        self.close_picker();
        if same {
            return;
        }
        self.picker.target = Some(target);
        self.picker.activities = activities;
        self.picker.bounds = Default::default();
        let _ = self.input(
            "aux-stage-search",
            "",
            "输入关卡编号、活动名或掉落材料",
            false,
            window,
            cx,
        );
        let input = self.inputs["aux-stage-search"].0.downgrade();
        window.on_next_frame(move |window, cx| {
            let _ = input.update(cx, |state, cx| state.focus(window, cx));
        });
    }
    fn popup_rows(&self, cx: &App) -> Vec<Row> {
        let menu = self
            .index
            .menu(&self.profile().device.client, chrono::Utc::now());
        rows(
            &menu,
            &self.index.main,
            &self.picker,
            &self.text_value("aux-stage-search", cx),
        )
    }
    fn move_stage(&mut self, delta: isize, cx: &mut Context<Self>) {
        let list = self.popup_rows(cx);
        if list.is_empty() {
            return;
        }
        let len = list.len();
        let mut i = self
            .picker
            .cursor
            .unwrap_or(if delta > 0 { len - 1 } else { 0 });
        for _ in 0..len {
            i = (i as isize + delta).rem_euclid(len as isize) as usize;
            if !list[i].disabled {
                self.picker.cursor = Some(i);
                let mut previous = "";
                let mut scroll_to = usize::from(
                    self.text_value("aux-stage-search", cx).is_empty()
                        && self
                            .index
                            .menu(&self.profile().device.client, chrono::Utc::now())
                            .events
                            .is_empty(),
                );
                for row in list.iter().take(i + 1) {
                    if previous != row.group {
                        previous = &row.group;
                        scroll_to += 1;
                    }
                    scroll_to += 1;
                }
                self.picker.scroll.scroll_to_item(scroll_to - 1);
                cx.notify();
                return;
            }
        }
    }
    pub(super) fn commit_stage(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        let entries = self.popup_rows(cx);
        let choice = self.picker.cursor.and_then(|i| entries.get(i)).or_else(|| {
            if self.text_value("aux-stage-search", cx).is_empty() {
                None
            } else {
                entries.first()
            }
        });
        if let Some(row) = choice.filter(|r| !r.disabled) {
            self.dispatch(Act::Stage(row.code.clone()), window, cx);
        } else if self.text_value("aux-stage-search", cx).is_empty() {
            self.close_picker();
            cx.notify();
        }
    }
    pub(super) fn stage_field(
        &mut self,
        target: Target,
        code: &str,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) -> Div {
        let p = self.palette;
        let active = self.picker.target == Some(target);
        let menu = self
            .index
            .menu(&self.profile().device.client, chrono::Utc::now());
        let primary = target == Target::Primary;
        let ranked = primary
            && self
                .task()
                .is_some_and(|t| !crate::editor::values(&t.params["backup_stages"]).is_empty());
        let mut body = col().gap_1p5().min_w_0().flex_none().w_full();
        if primary {
            let label = if ranked {
                "首选关卡"
            } else {
                "作战关卡"
            };
            body = body.child(
                row()
                    .gap_2()
                    .child(strong(label, 13., p.ink).flex_1())
                    .child(txt(
                        super::dashboard::client_name(&self.profile().device.client).to_owned(),
                        12.,
                        p.muted,
                    )),
            );
        }
        let mut field = col().relative().w_full().flex_none();
        if active {
            let input = self
                .input(
                    "aux-stage-search",
                    "",
                    "输入关卡编号、活动名或掉落材料",
                    false,
                    window,
                    cx,
                )
                .prefix(icon(I::Search, 15.).text_color(rgb(p.muted)))
                .cleanable(true)
                .suffix(glyph("close-picker", I::ChevronUp, Act::CloseStage, p, cx));
            let bounds = self.picker.bounds.clone();
            let weak = cx.weak_entity();
            field = field.child(
                div()
                    .relative()
                    .h(px(35.))
                    .w_full()
                    .capture_action(cx.listener(|this, _: &Escape, _, cx| {
                        cx.stop_propagation();
                        this.close_picker();
                        cx.notify();
                    }))
                    .capture_action(cx.listener(|this, _: &Enter, w, cx| {
                        cx.stop_propagation();
                        this.commit_stage(w, cx);
                    }))
                    .capture_action(cx.listener(|this, _: &MoveDown, _, cx| {
                        cx.stop_propagation();
                        this.move_stage(1, cx);
                    }))
                    .capture_action(cx.listener(|this, _: &MoveUp, _, cx| {
                        cx.stop_propagation();
                        this.move_stage(-1, cx);
                    }))
                    .child(input)
                    .child(
                        canvas(
                            move |b, window, _| {
                                if bounds.replace(b) != b {
                                    window.on_next_frame(move |_, cx| {
                                        let _ = weak.update(cx, |_, cx| cx.notify());
                                    });
                                }
                            },
                            |_, _, _, _| {},
                        )
                        .absolute()
                        .top_0()
                        .left_0()
                        .size_full(),
                    ),
            );
            let input_bounds = self.picker.bounds.get();
            let above = input_bounds.origin.y;
            let below = window.viewport_size().height - input_bounds.bottom();
            let flip = below < px(362.) && above > below;
            let height = ((if flip { above } else { below }) - px(96.)).clamp(px(100.), px(272.));
            let popup = self.stage_popup(&menu, code, window, height, cx);
            field = field.child(
                deferred(
                    anchored()
                        .anchor(if flip {
                            Corner::BottomLeft
                        } else {
                            Corner::TopLeft
                        })
                        .offset(point(px(0.), px(if flip { -5. } else { 37. })))
                        .snap_to_window_with_margin(px(8.))
                        .child(popup),
                )
                .with_priority(3),
            );
        } else {
            let selected = menu
                .events
                .iter()
                .chain(&menu.permanent)
                .chain(&self.index.main)
                .find(|s| s.code == code);
            let (title, extra) = if target == Target::Backup {
                ("添加备用关卡", "可与首选一起排序")
            } else if !primary && code.is_empty() {
                ("选择补货关卡", "可输入编号")
            } else {
                selected.map_or((code, ""), |s| (s.display(), s.detail.as_str()))
            };
            let button = row()
                .id(SharedString::from(format!("stage-{target:?}")))
                .h(px(35.))
                .px_2p5()
                .gap_2()
                .w_full()
                .rounded_md()
                .border_1()
                .border_color(rgb(p.line))
                .bg(rgb(p.card))
                .cursor_pointer()
                .hover(move |s| s.border_color(rgb(p.accent)))
                .child(
                    icon(
                        if target == Target::Backup {
                            I::Plus
                        } else {
                            I::Map
                        },
                        15.,
                    )
                    .text_color(rgb(p.accent)),
                )
                .child(
                    strong(title.to_owned(), 13., p.ink)
                        .truncate()
                        .max_w(relative(0.55)),
                )
                .child(txt(extra.to_owned(), 12., p.muted).flex_1().truncate())
                .child(icon(I::ChevronDown, 15.).text_color(rgb(p.muted)))
                .on_click(cx.listener(move |this, _, w, cx| {
                    this.dispatch(Act::Browse(target, false), w, cx)
                }));
            field = field.child(button);
        }
        body = body.child(field);
        if primary {
            let has_events = !menu.events.is_empty();
            let ready = self.service.installed.active.ready();
            let updating = matches!(self.service.active, Some(Job::Update(..)));
            let mut line = row()
                .gap_1p5()
                .flex_none()
                .child(icon(I::Calendar, 14.).text_color(rgb(if has_events {
                    p.accent
                } else {
                    p.muted
                })))
                .child(
                    txt(
                        format!("活动  ·  {}", menu.summary),
                        12.,
                        if has_events { p.accent } else { p.muted },
                    )
                    .flex_1()
                    .truncate(),
                )
                .child(
                    button(
                        "active-stages",
                        if has_events {
                            "选活动关卡"
                        } else {
                            "查看活动"
                        },
                        Act::Browse(Target::Primary, true),
                        p,
                        cx,
                    )
                    .h(px(24.))
                    .text_size(px(12.))
                    .px_2()
                    .text_color(rgb(p.accent))
                    .bg(rgb(p.soft)),
                );
            if updating {
                line = line.child(txt("同步中…", 12., p.muted));
            } else {
                line = line.child(
                    button(
                        "refresh-events",
                        if ready { "刷新" } else { "去安装" },
                        if ready {
                            Act::Update(Update::Resource)
                        } else {
                            Act::Page(Updates)
                        },
                        p,
                        cx,
                    )
                    .h(px(24.))
                    .px_2()
                    .text_size(px(12.))
                    .text_color(rgb(p.accent)),
                );
            }
            body = body.child(line);
            if let Some(required) = menu
                .events
                .iter()
                .find(|item| item.code == code)
                .and_then(|item| item.required.as_ref())
            {
                body = body.child(txt(
                    format!("此关卡需要 MaaCore {required} 或更高版本"),
                    12.,
                    p.danger,
                ));
            } else if !ranked
                && !self
                    .index
                    .calendar(&self.profile().device.client)
                    .open(code)
            {
                body = body.child(txt("当前关卡未开放，可改选或添加备用关卡", 12., p.danger));
            }
        }
        body
    }

    fn stage_popup(
        &self,
        menu: &StageMenu,
        chosen: &str,
        window: &Window,
        height: Pixels,
        cx: &Context<Self>,
    ) -> impl IntoElement + use<> {
        let p = self.palette;
        let query = self.text_value("aux-stage-search", cx);
        let filtered = rows(menu, &self.index.main, &self.picker, &query);
        let size = self.picker.bounds.get().size.width;
        let width = if size > px(100.) {
            size
        } else {
            px(385.).min(window.viewport_size().width * 0.37)
        };
        let mut list = col()
            .id("stage-options")
            .track_scroll(&self.picker.scroll)
            .max_h(height)
            .overflow_y_scroll()
            .px_1p5()
            .py_1()
            .gap_0p5();
        let empty = menu.events.is_empty() && query.is_empty();
        if empty {
            list = list.child(
                col()
                    .px_2()
                    .py_1p5()
                    .gap_1()
                    .flex_none()
                    .child(strong("活动关卡", 12., p.muted))
                    .child(txt(menu.empty.clone(), 12., p.muted).truncate()),
            );
        }
        if filtered.is_empty() && !empty {
            list = list.child(
                txt(
                    if self.picker.activities {
                        "没有匹配的活动关卡，可切换至全部关卡"
                    } else {
                        "无匹配项。请检查活动名称或输入关卡编号。"
                    },
                    12.,
                    p.muted,
                )
                .px_2()
                .py_3(),
            );
        }
        let mut prior = String::new();
        let cursor = self
            .picker
            .cursor
            .or_else(|| (!query.is_empty()).then_some(0));
        for (i, r) in filtered.iter().enumerate() {
            if prior != r.group {
                list = list.child(
                    strong(r.group.clone(), 11.5, p.muted)
                        .h(px(26.))
                        .pt_1()
                        .px_2()
                        .truncate()
                        .flex_none(),
                );
                prior = r.group.clone();
            }
            let code = r.code.clone();
            let selected = chosen == code && self.picker.target != Some(Target::Backup);
            let color = if r.disabled || r.closed {
                p.muted
            } else if selected {
                p.accent
            } else {
                p.ink
            };
            let option = row()
                .id(("stage-opt", i))
                .h(px(31.))
                .rounded_md()
                .gap_2()
                .px_2()
                .flex_none()
                .when(cursor == Some(i), |r| r.bg(rgb(p.soft)))
                .child(
                    strong(r.label.clone(), 13., color)
                        .truncate()
                        .max_w(relative(0.50)),
                )
                .child(txt(r.info.clone(), 12., p.muted).flex_1().truncate())
                .when(r.closed, |r| r.child(txt("今日未开", 11., p.muted)))
                .when(selected, |r| {
                    r.child(icon(I::Check, 14.).text_color(rgb(p.accent)))
                })
                .when(!r.disabled, |r| {
                    r.cursor_pointer()
                        .hover(move |s| s.bg(rgb(p.soft)))
                        .on_mouse_down(MouseButton::Left, |_, window, cx| {
                            window.prevent_default();
                            cx.stop_propagation();
                        })
                        .on_click(cx.listener(move |this, _, w, cx| {
                            cx.stop_propagation();
                            this.dispatch(Act::Stage(code.clone()), w, cx);
                        }))
                });
            list = list.child(option);
        }
        let bounds = self.picker.bounds.clone();
        let header = row()
            .h(px(34.))
            .flex_none()
            .gap_2()
            .px_2p5()
            .child(strong(
                if self.picker.activities {
                    "活动关卡"
                } else {
                    "全部关卡"
                },
                12.,
                p.ink,
            ))
            .child(txt(format!("{} 项", filtered.len()), 11.5, p.muted).flex_1())
            .child(
                button(
                    "events-filter",
                    if self.picker.activities {
                        "查看全部"
                    } else {
                        "活动关卡"
                    },
                    Act::FilterEvents,
                    p,
                    cx,
                )
                .px_2()
                .h(px(23.))
                .text_size(px(11.5))
                .text_color(rgb(p.accent)),
            )
            .when(!self.picker.activities, |r| {
                r.child(
                    button(
                        "open-filter",
                        if self.picker.only_open {
                            "显示未开放"
                        } else {
                            "只看今日开放"
                        },
                        Act::OpenStages,
                        p,
                        cx,
                    )
                    .h(px(23.))
                    .px_2()
                    .text_size(px(11.5)),
                )
            });
        col()
            .id("stages-menu")
            .occlude()
            .w(width)
            .rounded_lg()
            .bg(rgb(p.card))
            .shadow_lg()
            .border_1()
            .border_color(rgb(p.line))
            .child(header)
            .child(divider(p))
            .child(
                col()
                    .relative()
                    .child(list)
                    .vertical_scrollbar(&self.picker.scroll),
            )
            .child(divider(p))
            .child(
                txt("↑ ↓ 选择     回车确认     Esc 取消", 11.5, p.muted)
                    .px_3()
                    .py_1p5()
                    .flex_none(),
            )
            .on_mouse_down_out(cx.listener(move |this, ev: &MouseDownEvent, _, cx| {
                if !bounds.get().contains(&ev.position) {
                    this.close_picker();
                    cx.notify();
                }
            }))
    }
    pub(super) fn stage_filter(
        &mut self,
        activities: bool,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if activities {
            self.picker.activities = !self.picker.activities;
        } else {
            self.picker.only_open = !self.picker.only_open;
        }
        self.picker.changed();
        if let Some((state, _)) = self.inputs.get("aux-stage-search") {
            state.read(cx).focus_handle(cx).focus(window);
        }
    }
}
#[cfg(test)]
mod tests {
    use super::{Picker, Target, rows};
    #[test]
    fn keyboard_choices_respect_filters_and_explicit_codes() {
        let index = crate::data::Index::default();
        let monday = "2026-02-02T10:00:00Z".parse().unwrap();
        let menu = index.menu("Official", monday);
        let mut picker = Picker {
            target: Some(Target::Primary),
            ..Default::default()
        };
        let find = |picker: &Picker, q: &str| rows(&menu, &[], picker, q);
        assert_eq!(find(&picker, "上次")[0].code, "");
        assert_eq!(find(&picker, "龙门币")[0].code, "CE-6");
        assert_eq!(find(&picker, " zt-11 ")[0].code, "ZT-11");
        assert_eq!(find(&picker, "zt-11")[0].group, "手动输入");
        assert!(find(&picker, "ce-6")[0].closed);
        picker.only_open = true;
        assert!(find(&picker, "CE-6").is_empty());
        picker.target = Some(Target::Backup);
        assert!(!find(&picker, "").iter().any(|r| r.code.is_empty()));
        picker.activities = true;
        assert!(find(&picker, "ZT-11").is_empty());
    }
}
