use super::*;
pub(super) fn card_height(window: &Window) -> Pixels {
    px(if window.viewport_size().height < px(700.) {
        52.
    } else {
        56.
    })
}

impl Desktop {
    fn sidebar(&self, window: &Window, cx: &Context<Self>) -> Div {
        let p = self.palette;
        let compact = window.viewport_size().height < px(700.);
        let mut rail = col()
            .w(px(192.))
            .flex_none()
            .h_full()
            .bg(rgb(p.rail))
            .px_3()
            .pb_4()
            .border_r_1()
            .border_color(rgb(p.line));
        rail = rail.child(div().h(px(45.)).flex_none()).child(
            row()
                .gap_2p5()
                .px_2()
                .mb(px(if compact { 12. } else { 24. }))
                .child(
                    row()
                        .justify_center()
                        .size(px(32.))
                        .rounded(px(10.))
                        .bg(rgb(p.solid))
                        .text_color(rgb(0xffffff))
                        .child(icon(I::Bot, 21.)),
                )
                .child(strong("MaaMac", 19., p.ink)),
        );
        for (i, (page, symbol, title)) in PAGES.iter().enumerate() {
            if *page == Queue || *page == Device {
                rail = rail.child(
                    txt(
                        if *page == Queue {
                            "工作台"
                        } else {
                            "管理"
                        },
                        11.5,
                        p.muted,
                    )
                    .px_2()
                    .mb_1p5()
                    .when(*page == Device, |d| {
                        d.mt(px(if compact { 12. } else { 20. }))
                    }),
                );
            }
            let active = self.page == *page;
            let page = *page;
            rail = rail.child(
                row()
                    .id(("nav", i))
                    .gap_2p5()
                    .h(px(37.))
                    .mb_1()
                    .flex_none()
                    .px_2p5()
                    .rounded(px(9.))
                    .cursor_pointer()
                    .text_color(rgb(if active { p.accent } else { p.ink }))
                    .hover(move |s| s.bg(rgb(p.tint)))
                    .when(active, |s| {
                        s.bg(rgb(p.card))
                            .font_weight(FontWeight::SEMIBOLD)
                            .shadow_sm()
                    })
                    .child(icon(symbol.clone(), 16.))
                    .child(*title)
                    .when(
                        page == Updates && self.service.client.available(&self.settings).is_some(),
                        |r| r.child(pill("新版", p)),
                    )
                    .on_click(
                        cx.listener(move |this, _, w, cx| this.dispatch(Act::Page(page), w, cx)),
                    ),
            );
        }
        rail = rail.child(
            row()
                .justify_between()
                .mt(px(if compact { 10. } else { 16. }))
                .px_2()
                .child(txt("我的配置", 11.5, p.muted))
                .child(glyph("new", I::Plus, Act::NewProfile, p, cx)),
        );
        let mut list = col()
            .id("profiles")
            .flex_1()
            .min_h_0()
            .overflow_y_scroll()
            .gap_1();
        for (i, profile) in self.settings.profiles.iter().enumerate() {
            let active = self.settings.selected == i;
            list = list.child(
                row()
                    .id(("profile", i))
                    .h(px(33.))
                    .flex_none()
                    .px_2p5()
                    .gap_2()
                    .cursor_pointer()
                    .rounded_md()
                    .hover(move |d| d.bg(rgb(p.tint)))
                    .when(active, |d| d.bg(rgb(p.soft)))
                    .child(div().size(px(7.)).rounded_full().bg(rgb(if active {
                        p.accent
                    } else {
                        p.muted
                    })))
                    .child(
                        txt(
                            profile.name.clone(),
                            13.,
                            if active { p.accent } else { p.ink },
                        )
                        .flex_1()
                        .truncate(),
                    )
                    .when(active, |d| {
                        d.child(icon(I::Check, 14.).text_color(rgb(p.accent)))
                    })
                    .on_click(
                        cx.listener(move |this, _, w, cx| this.dispatch(Act::Profile(i), w, cx)),
                    ),
            );
        }
        rail.child(list).child(divider(p)).child(
            row()
                .mt_3()
                .justify_between()
                .px_1()
                .child(txt(
                    format!("MaaMac  {}", env!("CARGO_PKG_VERSION")),
                    11.5,
                    p.muted,
                ))
                .child(glyph(
                    "theme",
                    if self.settings.dark { I::Sun } else { I::Moon },
                    Act::Flag("dark", !self.settings.dark),
                    p,
                    cx,
                )),
        )
    }
    fn header(&mut self, window: &mut Window, cx: &mut Context<Self>) -> Div {
        let p = self.palette;
        let title = PAGES.iter().find(|r| r.0 == self.page).unwrap().2;
        let show_profiles = self.settings.profiles.len() > 1 && self.page != Updates;
        let mut heading = row().gap_3().child(strong(title, 23., p.ink).flex_none());
        if show_profiles {
            let options = self
                .settings
                .profiles
                .iter()
                .enumerate()
                .map(|(i, pr)| (json!(i), pr.name.clone()))
                .collect();
            heading = heading.child(div().w(px(180.)).min_w_0().child(self.dropdown_field(
                dropdown::PROFILES,
                self.profile().name.clone(),
                &json!(self.settings.selected),
                options,
                window,
                cx,
            )));
        }
        let profile = self.profile();
        let busy = matches!(self.service.active, Some(Job::Run(..)));
        let mut actions = row().gap_2();
        if self.dirty {
            actions = actions.child(self.save_row(cx));
        }
        if self.page == History {
            actions = actions.child(self.history_tabs(cx));
        }
        if self.page == Battle {
            actions = actions.child(self.battle_actions(cx));
        }
        if self.page == Queue {
            actions = actions.child(
                button("verify", "验证队列", Act::Run(Mode::Verify), p, cx)
                    .bg(rgb(p.card))
                    .border_1()
                    .border_color(rgb(p.line))
                    .h(px(36.)),
            );
            if !busy && self.service.installed.active.ready() && !profile.tasks.is_empty() {
                actions = actions.child(
                    button(
                        "temporary",
                        "临时启动",
                        Act::Temporary(temporary::Action::Open),
                        p,
                        cx,
                    )
                    .bg(rgb(p.soft))
                    .text_color(rgb(p.accent))
                    .h(px(36.)),
                );
            }
            actions = actions.child(
                if busy {
                    primary("stop", "■   停止", Act::Stop, p, cx).bg(rgb(p.danger))
                } else if !self.service.installed.active.ready() {
                    primary("setup", "安装核心", Act::Page(Updates), p, cx)
                } else {
                    primary("start", "▶   开始运行", Act::Run(Mode::Queue), p, cx)
                }
                .h(px(36.))
                .px_4(),
            );
        }
        #[cfg(feature = "ui-smoke")]
        let actions = smoke::observe_row("header-actions", actions);
        row()
            .justify_between()
            .flex_none()
            .h(px(83.))
            .gap_3()
            .child(
                col().gap_1().flex_1().min_w_0().child(heading).child(
                    txt(
                        if self.page == Updates {
                            "所有配置共用核心、游戏资源和更新设置".to_owned()
                        } else if show_profiles {
                            format!(
                                "{}   ·   {}",
                                client_name(&profile.device.client),
                                profile.device.address
                            )
                        } else {
                            format!(
                                "{}   /   {}   ·   {}",
                                profile.name,
                                client_name(&profile.device.client),
                                profile.device.address
                            )
                        },
                        12.5,
                        p.muted,
                    )
                    .truncate(),
                ),
            )
            .child(actions)
    }
    fn queue(&mut self, window: &mut Window, cx: &mut Context<Self>) -> Div {
        let p = self.palette;
        let profile = self.profile().clone();
        let count = profile.enabled_count();
        let mut list = col()
            .id("queue")
            .track_scroll(&self.queue_scroll)
            .flex_1()
            .min_h_0()
            .overflow_y_scroll()
            .gap_2()
            .px_4()
            .py_3();
        let height = card_height(window);
        let sort = self.sort_list(None, profile.tasks.len());
        for (_, i) in sort.positions() {
            let t = &profile.tasks[i];
            let selected = i == self.selected && !self.adding_task;
            // GPUI keeps the switch's previous value under the card's ID.
            // A row number would animate from the previous occupant on drop.
            let task = task_card(t, selected, height, p)
                .id(t.id)
                .when(
                    self.queue_menu
                        .as_ref()
                        .is_some_and(|menu| menu.task == Some(t.id)),
                    |s| s.border_color(rgb(p.accent)),
                )
                .on_mouse_down(
                    MouseButton::Right,
                    cx.listener(move |this, e: &MouseDownEvent, w, cx| {
                        cx.stop_propagation();
                        this.show_task_menu(i, e.position, w, cx);
                    }),
                )
                .cursor_pointer()
                .hover(move |s| s.bg(rgb(p.tint)))
                .child(toggle("enabled", t.enabled, Act::Toggle(i), cx))
                .on_click(cx.listener(move |this, _, w, cx| this.dispatch(Act::Select(i), w, cx)));
            list = list.child(sort.slot(i, sort.handle(task, i, &t.title(), cx)));
        }
        let choosing = self.adding_task || profile.tasks.is_empty();
        if profile.tasks.is_empty() {
            list = list.child(
                col()
                    .items_center()
                    .justify_center()
                    .flex_1()
                    .gap_2()
                    .child(icon(I::GalleryVerticalEnd, 26.).text_color(rgb(p.muted)))
                    .child(strong("队列为空", 14., p.ink))
                    .child(txt("从右侧选择第一项任务", 12.5, p.muted)),
            );
        }
        let left = panel(p)
            .w(relative(0.43))
            .min_w(px(305.))
            .h_full()
            .child(
                row()
                    .h(px(56.))
                    .flex_none()
                    .px_4()
                    .gap_2()
                    .child(
                        col()
                            .gap_0p5()
                            .child(strong("执行顺序", 16., p.ink))
                            .when(!profile.tasks.is_empty(), |s| {
                                s.child(txt("拖动排序 · 右键操作", 11.5, p.muted))
                            }),
                    )
                    .child(div().flex_1())
                    .when(
                        !choosing && !self.showing_log && !self.service.run_logs.is_empty(),
                        |r| r.child(button("run-log", "日志", Act::RunLog(true), p, cx)),
                    )
                    .when(!choosing, |r| {
                        r.child(
                            button("add", "＋ 添加任务", Act::ChooseTask, p, cx)
                                .bg(rgb(p.soft))
                                .text_color(rgb(p.accent)),
                        )
                    }),
            )
            .child(divider(p))
            .child(list)
            .child(divider(p))
            .child(
                row()
                    .justify_between()
                    .px_4()
                    .h(px(52.))
                    .flex_none()
                    .child(pill(format!("已启用 {count} / {}", profile.tasks.len()), p))
                    .child(self.completion_picker(cx)),
            );
        let inspector = if self.showing_log && !choosing {
            self.run_log(cx)
        } else if choosing {
            self.task_chooser(window, cx)
        } else {
            self.inspector(window, cx)
        };
        let timer = self.settings.next(chrono::Local::now());
        let next = match (timer, self.service.revisits.first()) {
            (timer, Some(visit))
                if timer.as_ref().is_none_or(|(at, _)| {
                    visit.plan.at.with_timezone(&chrono::Local).naive_local() < *at
                }) =>
            {
                let name = self
                    .settings
                    .profiles
                    .iter()
                    .find(|p| p.id == visit.profile)
                    .map_or("", |p| &p.name);
                format!(
                    "{}  ·  {name} · 智能休息",
                    visit
                        .plan
                        .at
                        .with_timezone(&chrono::Local)
                        .format("%m/%d %H:%M")
                )
            }
            (Some((n, name)), _) => format!("{}  ·  {name}", n.format("%m/%d %H:%M")),
            _ => "尚未启用定时".into(),
        };
        let core = &self.service.installed.active;
        let status = row()
            .flex_none()
            .gap_3()
            .px_4()
            .h(px(48.))
            .bg(rgb(p.card))
            .border_1()
            .border_color(rgb(p.line))
            .rounded(px(12.))
            .child(icon(I::Calendar, 16.).text_color(rgb(p.accent)))
            .child(txt("下次运行", 12.5, p.muted))
            .child(strong(next, 12.5, p.ink).truncate().flex_1())
            .child(
                button("schedule", "管理定时", Act::Page(Timers), p, cx)
                    .h(px(26.))
                    .text_size(px(12.)),
            )
            .child(div().h(px(16.)).w(px(1.)).bg(rgb(p.line)))
            .child(txt(
                if core.ready() {
                    format!("MaaCore {}", core.core)
                } else {
                    "未安装核心".into()
                },
                12.,
                p.muted,
            ));
        col().flex_1().min_h_0().gap_3().child(status).child(
            row()
                .gap_4()
                .min_h_0()
                .flex_1()
                .items_start()
                .child(left)
                .child(inspector),
        )
    }
    fn run_log(&self, cx: &Context<Self>) -> Div {
        let p = self.palette;
        let service = &self.service;
        let mut list = col()
            .id(("run-log-list", service.run_number as usize))
            .flex_1()
            .min_h_0()
            .overflow_y_scroll()
            .px_4()
            .py_3()
            .gap_3();
        if service.run_logs.is_empty() {
            list = list.child(txt("等待运行日志…", 13., p.muted));
        }
        for (time, text) in &service.run_logs {
            list = list.child(
                row()
                    .flex_none()
                    .items_start()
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
                        txt(
                            text.clone(),
                            13.,
                            if text.contains("失败") || text.contains("Error:") {
                                p.danger
                            } else {
                                p.ink
                            },
                        )
                        .line_height(px(20.))
                        .flex_1()
                        .min_w_0(),
                    ),
            );
        }
        panel(p)
            .flex_1()
            .h_full()
            .min_w_0()
            .child(
                row()
                    .px_4()
                    .h(px(56.))
                    .flex_none()
                    .gap_2()
                    .child(
                        col()
                            .flex_1()
                            .min_w_0()
                            .child(strong("运行日志", 16., p.ink))
                            .child(txt(service.run_title.clone(), 12., p.muted).truncate()),
                    )
                    .child(button(
                        "back-to-task",
                        "任务设置",
                        Act::RunLog(false),
                        p,
                        cx,
                    )),
            )
            .child(divider(p))
            .child(list)
    }

    fn inspector(&mut self, window: &mut Window, cx: &mut Context<Self>) -> Div {
        let p = self.palette;
        let pane = panel(p).flex_1().h_full().min_w_0();
        let Some(t) = self.task().cloned() else {
            return pane.p_5().child(section("任务设置", "请选择一项任务", p));
        };
        let header = row()
            .h(px(56.))
            .flex_none()
            .px_4()
            .gap_2()
            .child(strong(t.label(), 16., p.ink))
            .child(txt(t.kind.clone(), 12., p.muted))
            .child(div().flex_1())
            .child(glyph("up", I::ArrowUp, Act::Move(-1), p, cx))
            .child(glyph("down", I::ArrowDown, Act::Move(1), p, cx))
            .child(glyph("copy", I::Copy, Act::Duplicate, p, cx))
            .child(remove_button("remove", Act::Remove, p, cx));
        let mut fields = col()
            .id(SharedString::from(format!(
                "inspector-{}-{}-{}-{}",
                t.kind, self.raw, self.selected, self.inspector_tab
            )))
            .min_h_0()
            .flex_1()
            .track_scroll(&self.inspector_scroll)
            .overflow_y_scroll()
            .on_scroll_wheel(cx.listener(|this, _, _, cx| {
                if this.dropdown.open.is_some() {
                    this.close_dropdown();
                    cx.notify();
                }
            }))
            .px_5()
            .py_4()
            .gap_3();
        if self.raw {
            fields = fields
                .child(txt("MaaCore 参数 · 区服与启用状态由配置决定", 12., p.muted))
                .child(self.input(
                    "raw",
                    &serde_json::to_string_pretty(&t.params).unwrap(),
                    "{}",
                    true,
                    window,
                    cx,
                ));
        } else {
            fields = fields.child(self.task_editor(&t, window, cx));
        }
        let restricted = t.days.contains(&false);
        let footer = row()
            .px_4()
            .gap_2()
            .h(px(52.))
            .flex_none()
            .child(
                button(
                    "json",
                    if self.raw { "表单" } else { "JSON" },
                    Act::Raw,
                    p,
                    cx,
                )
                .text_size(px(12.)),
            )
            .child(button("reset", "重置", Act::Reset, p, cx))
            .child(
                button("task-details", "别名与周计划", Act::TaskDetails, p, cx)
                    .when(restricted, |s| s.bg(rgb(p.soft)).text_color(rgb(p.accent)))
                    .tooltip(move |w, cx| {
                        gpui_component::tooltip::Tooltip::new(format!(
                            "任务周计划 · {}",
                            weekdays(&t.days)
                        ))
                        .build(w, cx)
                    }),
            )
            .child(div().flex_1())
            .child(button("single", "仅运行此项", Act::Single, p, cx).text_color(rgb(p.accent)));
        #[cfg(feature = "ui-smoke")]
        let footer = smoke::observe_row("task-footer", footer);
        pane.child(header)
            .child(divider(p))
            .child(fields)
            .child(divider(p))
            .child(footer)
    }
}
pub(super) fn task_card(t: &Task, selected: bool, height: Pixels, p: Palette) -> Div {
    let sym = match t.kind.as_str() {
        "Fight" => I::Map,
        "StartUp" => I::Sun,
        "Mall" => I::Inbox,
        "Infrast" => I::Building2,
        "Recruit" => I::CircleUser,
        "Award" => I::Star,
        "Roguelike" => I::Globe,
        "CloseDown" => I::Moon,
        _ => I::Frame,
    };
    let color = if !t.enabled {
        p.muted
    } else if selected {
        p.accent
    } else {
        p.ink
    };
    row()
        .gap_2p5()
        .flex_none()
        .px_3()
        .h(height)
        .rounded(px(11.))
        .border_1()
        .border_color(rgb(if selected { p.accent } else { p.line }))
        .bg(rgb(p.card))
        .when(selected, |s| s.bg(rgb(p.soft)))
        .child(
            row()
                .size(px(33.))
                .flex_none()
                .justify_center()
                .rounded(px(9.))
                .bg(rgb(if selected { p.card } else { p.tint }))
                .child(icon(sym, 17.).text_color(rgb(color))),
        )
        .child(
            col()
                .gap_1()
                .flex_1()
                .min_w_0()
                .child(strong(t.title(), 14., color).truncate())
                .child(txt(t.summary(), 11.5, p.muted).truncate()),
        )
}

pub(super) fn client_name(s: &str) -> &str {
    match s {
        "Official" => "官服",
        "Bilibili" => "B 服",
        "YoStarEN" => "美服",
        "YoStarJP" => "日服",
        "YoStarKR" => "韩服",
        "txwy" => "繁中服",
        _ => s,
    }
}
impl Render for Desktop {
    fn render(&mut self, window: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let p = self.palette;
        let countdown = self.service.countdown().filter(|_| self.confirm.is_none());
        if countdown.is_some() {
            self.queue_menu = None;
            self.close_dropdown();
            self.close_picker();
        }
        self.update_drag(window, cx);
        if self.settings.onboarding != Step::Complete
            || matches!(self.page, Queue | Results | Battle)
            || (self.page == History && self.daily.open)
        {
            self.index.reload(&self.service.installed.active);
        }
        if self.settings.onboarding != Step::Complete {
            return self
                .guide(window, cx)
                .when_some(self.confirm.as_ref(), |root, dialog| {
                    root.child(dialog.render(self, window, cx))
                })
                .when_some(countdown, |root, (action, seconds)| {
                    root.child(self.countdown_dialog(action, seconds, window, cx))
                });
        }
        let body = match self.page {
            Queue => self.queue(window, cx).into_any_element(),
            Battle => self.battle_page(window, cx).into_any_element(),
            _ => self.pages(window, cx).into_any_element(),
        };
        let active = self.service.active.is_some();
        let main = col()
            .flex_1()
            .min_w_0()
            .h_full()
            .px_6()
            .pt_3()
            .child(self.header(window, cx));
        let notice = self.notice.as_ref().filter(|_| {
            self.shift_editor.is_none()
                && self.profile_draft.is_none()
                && self.temporary.is_none()
                && self.timer_tasks.is_none()
                && self.confirm.is_none()
        });
        let status = row()
            .id("status")
            .h(px(45.))
            .flex_none()
            .gap_2()
            .cursor_pointer()
            .child(
                div()
                    .size(px(7.))
                    .rounded_full()
                    .bg(rgb(if self.service.error {
                        p.danger
                    } else if active {
                        0xd19938
                    } else {
                        p.accent
                    })),
            )
            .child(
                txt(
                    self.service.status.clone(),
                    12.,
                    if self.service.error {
                        p.danger
                    } else {
                        p.muted
                    },
                )
                .flex_1()
                .truncate(),
            )
            .when(!self.service.waiting.is_empty(), |r| {
                r.child(pill(format!("{} 项等待", self.service.waiting.len()), p))
            })
            .child(txt("运行记录", 12., p.muted))
            .child(icon(I::ChevronRight, 13.).text_color(rgb(p.muted)))
            .on_click(cx.listener(|this, _, w, cx| this.dispatch(Act::Page(History), w, cx)));
        row()
            .size_full()
            .items_start()
            .bg(rgb(p.bg))
            .text_color(rgb(p.ink))
            .text_size(px(14.))
            .font_family(".AppleSystemUIFont")
            .when_some(self.dragging.as_ref(), |root, preview| {
                root.track_focus(&preview.focus)
            })
            .on_drag_move(cx.listener(|_, _: &DragMoveEvent<reorder::Drag>, _, cx| cx.notify()))
            .on_drop(cx.listener(|this, data: &reorder::Drag, w, cx| this.drop_item(data, w, cx)))
            .capture_key_down(cx.listener(|this, e: &KeyDownEvent, w, cx| {
                if this.dragging.is_some() && e.keystroke.key == "escape" {
                    cx.stop_active_drag(w);
                    this.dragging = None;
                    cx.stop_propagation();
                    cx.notify();
                }
            }))
            .child(self.sidebar(window, cx))
            .child(main.child(body).child(status))
            .when_some(notice, |root, note| {
                root.child(
                    row()
                        .id("notice")
                        .absolute()
                        .bottom(px(44.))
                        .right(px(24.))
                        .occlude()
                        .max_w(px(530.))
                        .px_3()
                        .py_2()
                        .gap_2()
                        .shadow_md()
                        .rounded_lg()
                        .bg(rgb(p.card))
                        .border_1()
                        .border_color(rgb(p.line))
                        .child(icon(I::TriangleAlert, 16.).text_color(rgb(p.danger)))
                        .child(txt(note.clone(), 13., p.ink).min_w_0().line_height(px(19.)))
                        .child(glyph("close", I::Close, Act::Dismiss, p, cx)),
                )
            })
            .when_some(self.queue_menu.as_ref(), |root, menu| {
                root.child(menu.render())
            })
            .when_some(self.temporary.as_ref(), |root, draft| {
                root.child(draft.render(self, window, cx))
            })
            .when_some(self.confirm.as_ref(), |root, dialog| {
                root.child(dialog.render(self, window, cx))
            })
            .when_some(countdown, |root, (action, seconds)| {
                root.child(self.countdown_dialog(action, seconds, window, cx))
            })
            .when_some(self.shift_editor.as_ref(), |root, editor| {
                root.child(editor.render(self.notice.as_deref(), p, window, cx))
            })
            .when_some(self.profile_draft.as_ref(), |root, draft| {
                root.child(draft.render(self, cx))
            })
            .when_some(self.timer_tasks.as_ref(), |root, picker| {
                root.child(picker.render(self, window, cx))
            })
    }
}
