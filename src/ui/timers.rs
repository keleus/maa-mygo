//! Compact schedule rows. Only the grip starts a drag, so selecting a time or
//! clicking the day buttons never moves a schedule.
use super::*;
use gpui_component::tooltip::Tooltip;

pub(super) const LIST: &str = "profile-timers";
const COMPACT_HEIGHT: f32 = 62.;

#[cfg(feature = "ui-smoke")]
thread_local! {
    static CELLS: std::cell::RefCell<HashMap<usize, Vec<Bounds<Pixels>>>> = Default::default();
}
#[cfg(feature = "ui-smoke")]
pub(super) fn cells(index: usize) -> Result<Vec<Bounds<Pixels>>> {
    CELLS
        .with_borrow(|rows| rows.get(&index).cloned())
        .context("找不到定时控件")
}

/// A frozen copy for the floating preview. The preview has the same geometry
/// as a live row and never shares the time editor or its keyboard focus.
pub(super) struct Card {
    timer: model::Timer,
    summary: String,
    available: bool,
    next: String,
}

struct Controls<'a, 'app> {
    index: usize,
    time: Input,
    sort: &'a reorder::SortList,
    cx: &'a Context<'app, Desktop>,
}

fn grip(p: Palette) -> Div {
    let dots = || {
        col()
            .gap(px(3.))
            .children((0..3).map(|_| div().size(px(3.)).rounded_full().bg(rgb(p.muted))))
    };
    row()
        .flex_none()
        .w(px(24.))
        .h(px(36.))
        .rounded_md()
        .justify_center()
        .gap(px(3.))
        .child(dots())
        .child(dots())
}

impl Card {
    pub(super) fn dragged(ui: &Desktop, index: usize, cx: &App) -> Self {
        let mut card = Self::new(ui.profile(), index, chrono::Local::now());
        card.timer.time = ui.text_value(&format!("timer-{index}"), cx);
        card
    }

    fn new(profile: &Profile, index: usize, now: chrono::DateTime<chrono::Local>) -> Self {
        let timer = &profile.timers[index];
        let available = profile.has_tasks_for(timer);
        let next = if !timer.enabled {
            "定时已关闭".into()
        } else if !available {
            "无可执行任务".into()
        } else {
            timer.next(now).map_or("暂无下次运行".into(), |at| {
                format!("下次 {}", at.format("%m/%d %H:%M"))
            })
        };
        Self {
            timer: timer.clone(),
            summary: timer_tasks::summary(profile, timer),
            available,
            next,
        }
    }

    fn render(&self, p: Palette, compact: bool, controls: Option<Controls<'_, '_>>) -> Div {
        let t = &self.timer;
        let active = controls.as_ref().map(|c| (c.index, c.cx));
        let mut days = row().flex_none().gap(px(if compact { 3. } else { 4. }));
        for (d, label) in WEEKDAYS.into_iter().enumerate() {
            let selected = t.days[d];
            let day = row()
                .id(("weekday", d))
                .w(px(if compact { 26. } else { 28. }))
                .h(px(28.))
                .justify_center()
                .rounded(px(7.))
                .bg(rgb(if selected { p.soft } else { p.tint }))
                .child(strong(
                    label,
                    12.5,
                    if selected { p.accent } else { p.muted },
                ))
                .when_some(active, |day, (i, cx)| {
                    day.cursor_pointer().hover(|s| s.opacity(0.72)).on_click(
                        cx.listener(move |ui, _, w, cx| ui.dispatch(Act::Day(i, d), w, cx)),
                    )
                });
            days = days.child(day);
        }
        let repeat = row()
            .id("repeat")
            .flex_none()
            .w(px(68.))
            .h(px(28.))
            .justify_center()
            .rounded(px(7.))
            .bg(rgb(p.tint))
            .child(strong(
                if t.once { "仅下次" } else { "每周重复" },
                12.5,
                p.ink,
            ))
            .when_some(active, |r, (i, cx)| {
                let hint = if t.once {
                    "改为每周重复"
                } else {
                    "改为仅执行下一次"
                };
                r.cursor_pointer()
                    .hover(|s| s.opacity(0.72))
                    .tooltip(move |w, cx| Tooltip::new(hint).build(w, cx))
                    .on_click(cx.listener(move |ui, _, w, cx| ui.dispatch(Act::Once(i), w, cx)))
            });
        let status = || {
            txt(
                self.next.clone(),
                12.,
                if t.enabled && !self.available {
                    p.danger
                } else {
                    p.muted
                },
            )
            .flex_none()
        };
        let color = if self.available { p.accent } else { p.danger };
        let scope = row()
            .id("task-scope")
            .min_w_0()
            .flex_1()
            .gap_1()
            .px_1()
            .h(px(if compact { 46. } else { 32. }))
            .rounded(px(7.))
            .text_color(rgb(color))
            .child(icon(I::GalleryVerticalEnd, 14.))
            .child(
                col()
                    .min_w_0()
                    .flex_1()
                    .gap_0p5()
                    .child(
                        strong(self.summary.replace(['\n', '\r'], " "), 12.5, color)
                            .w_full()
                            .text_ellipsis()
                            .line_clamp(1),
                    )
                    .when(compact, |c| c.child(status())),
            )
            .child(icon(I::ChevronRight, 14.))
            .when_some(active, |el, (i, cx)| {
                let hint = format!("选择任务 · {}", self.summary);
                el.cursor_pointer()
                    .hover(move |s| s.bg(rgb(p.tint)))
                    .tooltip(move |w, cx| Tooltip::new(hint.clone()).build(w, cx))
                    .on_click(
                        cx.listener(move |ui, _, w, cx| ui.dispatch(Act::TimerTasks(i), w, cx)),
                    )
            });
        let mut line = row()
            .w_full()
            .flex_none()
            .h(px(if compact { COMPACT_HEIGHT } else { 54. }))
            .px_2()
            .gap(px(if compact { 8. } else { 10. }))
            .bg(rgb(p.card))
            .border_1()
            .border_color(rgb(p.line))
            .rounded(px(11.));
        let time = div().flex_none().w(px(74.));
        let remove;
        if let Some(Controls {
            index: i,
            time: input,
            sort,
            cx,
        }) = controls
        {
            let handle = sort
                .grip(grip(p), i, &t.time, cx)
                .when(sort.can_drag(), |g| {
                    g.hover(move |s| s.bg(rgb(p.tint)))
                        .tooltip(|w, cx| Tooltip::new("拖动调整显示顺序").build(w, cx))
                })
                .when(!sort.can_drag(), |g| g.opacity(0.35));
            line = line
                .child(handle)
                .child(toggle("enabled", t.enabled, Act::Enable(i), cx))
                .child(time.child(input.h(px(30.))));
            remove = remove_button("remove", Act::RemoveTimer(i), p, cx).into_any_element();
        } else {
            line = line
                .child(grip(p))
                .child(Switch::new("enabled").small().checked(t.enabled))
                .child(time.child(strong(t.time.clone(), 14., p.ink).pl_2().truncate()));
            remove = row()
                .size(px(28.))
                .justify_center()
                .child(remove_icon())
                .into_any_element();
        }
        line.child(days)
            .child(repeat)
            .child(div().flex_none().w(px(1.)).h(px(22.)).bg(rgb(p.line)))
            .child(scope)
            .when(!compact, |line| {
                line.child(status().w(px(116.)).text_right())
            })
            .child(remove)
    }

    pub(super) fn preview(&self, p: Palette, height: Pixels) -> Div {
        self.render(p, height == px(COMPACT_HEIGHT), None)
            .border_color(rgb(p.accent))
    }
}

impl Desktop {
    pub(super) fn timer_list(
        &mut self,
        body: Stateful<Div>,
        profile: &Profile,
        w: &mut Window,
        cx: &mut Context<Self>,
    ) -> Stateful<Div> {
        let p = self.palette;
        let timers = &profile.timers;
        let count = timers.iter().filter(|t| t.enabled).count();
        let sort = self.sort_list(Some(LIST), timers.len());
        let toolbar = row()
            .flex_none()
            .gap_2()
            .pb_1()
            .child(
                col()
                    .gap_1()
                    .flex_1()
                    .min_w_0()
                    .child(strong(
                        format!("当前配置 · 已启用 {count} / {}", timers.len()),
                        15.,
                        p.ink,
                    ))
                    .child(txt(
                        "按 Mac 本地时间运行，同一分钟触发的任务合并执行。休眠或退出期间不补跑。",
                        12.,
                        p.muted,
                    )),
            )
            .when(sort.can_drag(), |r| {
                r.child(
                    button("sort-timers", "按时间排序", Act::SortTimers, p, cx)
                        .bg(rgb(p.card))
                        .child(icon(I::SortAscending, 14.))
                        .tooltip(|w, cx| Tooltip::new("从早到晚排列，仅调整显示顺序").build(w, cx)),
                )
            })
            .child(primary("add-timer", "＋ 新增时间", Act::Timer, p, cx));
        let mut body = body
            .track_scroll(&self.timers_scroll)
            .gap_2()
            .child(toolbar);
        let compact = w.viewport_size().width < px(1120.);
        let now = chrono::Local::now();
        for (_, i) in sort.positions() {
            let card = Card::new(profile, i, now);
            let time = self.input(
                &format!("timer-{i}"),
                &card.timer.time,
                "08:30",
                false,
                w,
                cx,
            );
            let line = card.render(
                p,
                compact,
                Some(Controls {
                    index: i,
                    time,
                    sort: &sort,
                    cx,
                }),
            );
            #[cfg(feature = "ui-smoke")]
            let line = line.on_children_prepainted(move |children, _, _| {
                CELLS.with_borrow_mut(|rows| {
                    rows.insert(i, children);
                });
            });
            body = body.child(sort.slot(i, line.id(card.timer.id)));
        }
        body
    }
}
