//! One manual run. Draft inputs never enter the persistent editor's field map.
use super::*;
use chrono::Datelike;
use gpui_component::{input::Escape, scroll::ScrollableElement};

#[derive(Clone, Copy, Debug, PartialEq)]
pub(super) enum Action {
    Open,
    StepAt(usize),
    Today,
    Clear,
    NoMedicine,
    Extend(usize),
    Potion(usize),
    After(AfterAction),
    BackHome,
    Start,
}

use self::Action::*;
fn act(action: Action) -> Act {
    Act::Temporary(action)
}

struct Limits {
    medicine: Entity<InputState>,
    expiry: Entity<InputState>,
    times: Option<Entity<InputState>>,
}

pub(super) struct Draft {
    profile: Profile,
    saved_after: AfterQueue,
    today: Vec<bool>,
    limits: HashMap<usize, Limits>,
    no_medicine: bool,
    focus: FocusHandle,
    tasks_scroll: ScrollHandle,
    options_scroll: ScrollHandle,
}

impl Draft {
    fn new(mut profile: Profile, w: &mut Window, cx: &mut Context<Desktop>) -> Self {
        let day = crate::data::game_day(chrono::Utc::now(), &profile.device.client)
            .weekday()
            .num_days_from_monday() as usize;
        profile.timers.clear();
        let mut limits = HashMap::new();
        let mut today = vec![];
        for (i, task) in profile.tasks.iter_mut().enumerate() {
            task.enabled &= task.days[day];
            today.push(task.enabled);
            if !matches!(task.kind.as_str(), "Fight" | "Stock") {
                continue;
            }
            let mut field =
                |value: Option<&serde_json::Value>, hint: &'static str, default: &str| {
                    let initial = value.map_or_else(|| default.to_owned(), |n| n.to_string());
                    cx.new(|cx| {
                        InputState::new(w, cx)
                            .placeholder(hint)
                            .default_value(initial)
                    })
                };
            let stock = task.kind == "Stock";
            limits.insert(
                i,
                Limits {
                    // A stock plan may set a separate budget per material. A blank
                    // override preserves all of those individual limits.
                    medicine: if stock {
                        field(None, "沿用各项", "")
                    } else {
                        field(task.params.get("medicine"), "0", "0")
                    },
                    expiry: field(task.params.get("medicine_expire_days"), "0–7", "0"),
                    times: (!stock).then(|| field(task.params.get("times"), "不限", "")),
                },
            );
        }
        let focus = cx.focus_handle();
        focus.focus(w);
        Self {
            saved_after: profile.after_queue,
            profile,
            today,
            limits,
            no_medicine: false,
            focus,
            tasks_scroll: ScrollHandle::new(),
            options_scroll: ScrollHandle::new(),
        }
    }

    fn job(&self, cx: &App) -> Result<Profile> {
        let mut job = self.profile.clone();
        ensure!(job.enabled_count() > 0, "请至少勾选一个步骤");
        for (i, task) in job.tasks.iter_mut().enumerate().filter(|(_, t)| t.enabled) {
            // Explicitly checked rows also run outside their usual weekdays.
            task.days = [true; 7];
            if let Some(limits) = self.limits.get(&i) {
                let title = task.title();
                let number = |field: &Entity<InputState>, label: &str| -> Result<i32> {
                    field
                        .read(cx)
                        .value()
                        .trim()
                        .parse::<i32>()
                        .ok()
                        .filter(|n| *n >= 0)
                        .with_context(|| {
                            format!("第 {} 项「{}」的{label}应为非负整数", i + 1, title)
                        })
                };
                if let Some(times) = &limits.times {
                    if times.read(cx).value().trim().is_empty() {
                        task.params.as_object_mut().unwrap().remove("times");
                    } else {
                        let n = number(times, "作战次数")?;
                        ensure!(n > 0, "第 {} 项作战次数须大于 0，留空不限", i + 1);
                        task.params["times"] = json!(n);
                    }
                }
                let medicine = if self.no_medicine {
                    Some(0)
                } else if task.kind == "Stock" && limits.medicine.read(cx).value().trim().is_empty()
                {
                    None
                } else {
                    Some(number(&limits.medicine, "理智药上限")?)
                };
                let expiry = if self.no_medicine {
                    0
                } else {
                    number(&limits.expiry, "临期天数")?
                };
                ensure!(expiry <= 7, "第 {} 项临期天数须在 0 至 7 之间", i + 1);
                task.params["medicine_expire_days"] = json!(expiry);
                if self.no_medicine {
                    task.params["extend_medicine"] = json!(false);
                }
                if let Some(n) = medicine {
                    task.params["medicine"] = json!(n);
                    if task.kind == "Stock"
                        && let Some(plans) = task.params["plans"].as_array_mut()
                    {
                        for plan in plans.iter_mut().filter(|p| p.is_object()) {
                            plan["medicine"] = json!(n);
                        }
                    }
                }
            } else if task.kind == "Copilot" && self.no_medicine {
                task.params["use_sanity_potion"] = json!(false);
            }
        }
        job.tasks.retain(|t| t.enabled);
        job.check_run()?;
        job.after_queue.check(&job.device)?;
        Ok(job)
    }
}

impl Desktop {
    pub(super) fn temporary_action(
        &mut self,
        action: Act,
        confirmed: bool,
        w: &mut Window,
        cx: &mut Context<Self>,
    ) -> Result<()> {
        if action == act(Open) && self.temporary.is_none() {
            ensure!(
                self.page == Queue && self.settings.onboarding == Step::Complete,
                "请先打开任务队列"
            );
            self.flush(cx)?;
            ensure!(!self.profile().tasks.is_empty(), "请先添加任务");
            self.reset_fields();
            self.temporary = Some(Draft::new(self.profile().clone(), w, cx));
            return Ok(());
        }
        let draft = self.temporary.as_mut().context("请重新打开临时启动")?;
        let profile = &mut draft.profile;
        match action {
            Act::Discard => self.temporary = None,
            Act::Temporary(StepAt(i)) => {
                let t = profile.tasks.get_mut(i).context("任务不存在")?;
                t.enabled = !t.enabled;
            }
            Act::Temporary(Today | Clear) => {
                for (task, &today) in profile.tasks.iter_mut().zip(&draft.today) {
                    task.enabled = action == act(Today) && today;
                }
            }
            Act::Temporary(NoMedicine) => draft.no_medicine = !draft.no_medicine,
            Act::Temporary(Extend(i) | Potion(i)) => {
                let key = if action == act(Extend(i)) {
                    "extend_medicine"
                } else {
                    "use_sanity_potion"
                };
                let t = profile.tasks.get_mut(i).context("任务不存在")?;
                t.params[key] = json!(t.params[key] != true);
            }
            Act::Temporary(BackHome) => profile.back_home = !profile.back_home,
            Act::Temporary(After(choice)) => {
                profile
                    .after_queue
                    .toggle_checked(choice, &profile.device)?;
            }
            Act::Temporary(Start) => {
                let saved = self.settings.current();
                ensure!(
                    saved.id == profile.id
                        && saved.device == profile.device
                        && saved.after_queue == draft.saved_after,
                    "配置已变更，请重新打开临时启动"
                );
                let job = draft.job(cx)?;
                if job.after_queue.power() && !confirmed {
                    self.confirm = Some(dialog::Dialog::power(action, &job, cx));
                    return Ok(());
                }
                self.service
                    .enqueue(Job::Run(Box::new(job), Mode::Temporary(draft.saved_after)))?;
                self.temporary = None;
                self.adding_task = false;
                self.showing_log = true;
            }
            _ => anyhow::bail!("请先完成或取消临时启动"),
        }
        Ok(())
    }
}

impl Draft {
    fn steps(&self, p: Palette, cx: &Context<Desktop>) -> Div {
        let mut list = col()
            .id("temporary-tasks")
            .track_scroll(&self.tasks_scroll)
            .overflow_y_scroll()
            .flex_1()
            .min_h_0()
            .gap_1p5()
            .pr_3();
        for (i, t) in self.profile.tasks.iter().enumerate() {
            let checked = t.enabled;
            let detail = if t.kind == "Fight" {
                t.params["stage"]
                    .as_str()
                    .filter(|s| !s.is_empty())
                    .unwrap_or("上次作战")
                    .to_owned()
            } else {
                t.summary()
            };
            list = list.child(
                row()
                    .id(("temporary-step", i))
                    .flex_none()
                    .h(px(52.))
                    .gap_2()
                    .px_3()
                    .rounded_lg()
                    .border_1()
                    .border_color(rgb(if checked { p.accent } else { p.line }))
                    .when(checked, |r| r.bg(rgb(p.soft)))
                    .cursor_pointer()
                    .hover(move |r| r.border_color(rgb(p.accent)))
                    .child(txt(format!("{:02}", i + 1), 12., p.muted))
                    .child(
                        col()
                            .flex_1()
                            .min_w_0()
                            .child(strong(t.title(), 13.5, p.ink).truncate())
                            .child(txt(detail, 12., p.muted).truncate()),
                    )
                    .when(!self.today[i], |r| r.child(txt("计划外", 11.5, p.muted)))
                    .child(
                        row()
                            .flex_none()
                            .size(px(17.))
                            .justify_center()
                            .rounded(px(4.))
                            .border_1()
                            .border_color(rgb(if checked { p.solid } else { p.muted }))
                            .when(checked, |r| {
                                r.bg(rgb(p.solid))
                                    .child(icon(I::Check, 13.).text_color(rgb(0xffffff)))
                            }),
                    )
                    .on_click(cx.listener(move |ui, _, w, cx| ui.dispatch(act(StepAt(i)), w, cx))),
            );
        }
        col()
            .w(px(318.))
            .h_full()
            .gap_2()
            .child(
                row()
                    .gap_2()
                    .pr_3()
                    .child(strong("执行步骤", 14., p.ink))
                    .child(pill(format!("已选 {}", self.profile.enabled_count()), p))
                    .child(div().flex_1())
                    .child(
                        button("temporary-today", "按今日计划", act(Today), p, cx)
                            .px_2()
                            .h(px(28.)),
                    )
                    .child(
                        button("temporary-clear", "清空", act(Clear), p, cx)
                            .px_2()
                            .h(px(28.)),
                    ),
            )
            .child(txt(
                "按原顺序执行，手动勾选可覆盖开关和周计划。",
                12.,
                p.muted,
            ))
            .child(
                col()
                    .flex_1()
                    .min_h_0()
                    .relative()
                    .child(list)
                    .vertical_scrollbar(&self.tasks_scroll),
            )
    }

    fn options(&self, p: Palette, cx: &Context<Desktop>) -> Div {
        let after = self.profile.after_queue;
        let mut choices = row().gap_1p5();
        let mut power = row().gap_1p5();
        for (i, a) in AfterAction::CHOICES.into_iter().enumerate() {
            let color = if a.power() { p.danger } else { p.accent };
            let choice = button(
                format!("temporary-after-{i}"),
                a.label(),
                act(After(a)),
                p,
                cx,
            )
            .px_2()
            .h(px(30.))
            .text_size(px(12.5))
            .when(after.contains(a), |b| {
                b.bg(rgb(p.soft))
                    .text_color(rgb(color))
                    .border_1()
                    .border_color(rgb(color))
                    .child(icon(I::Check, 13.))
            });
            if a.power() {
                power = power.child(choice);
            } else {
                choices = choices.child(choice);
            }
        }
        let mut list = col()
            .id("temporary-options")
            .track_scroll(&self.options_scroll)
            .overflow_y_scroll()
            .flex_1()
            .min_h_0()
            .gap_3()
            .pr_3()
            .pb_2()
            .child(
                row()
                    .h(px(28.))
                    .flex_none()
                    .gap_2()
                    .child(strong("完成后", 14., p.ink))
                    .child(txt("可多选，睡眠和关机二选一", 12., p.muted)),
            )
            .child(col().gap_1p5().flex_none().child(choices).child(power));
        if !after.close_game && !after.close_emulator {
            list = list.child(
                row()
                    .justify_between()
                    .flex_none()
                    .child(txt("完成后返回游戏主页", 13., p.ink))
                    .child(toggle(
                        "temporary-home",
                        self.profile.back_home,
                        act(BackHome),
                        cx,
                    )),
            );
        }
        list = list.child(divider(p)).child(
            row()
                .justify_between()
                .flex_none()
                .child(strong("作战与用药", 14., p.ink))
                .child(
                    row()
                        .gap_2()
                        .child(txt("本次不用理智药", 12.5, p.ink))
                        .child(toggle(
                            "temporary-no-medicine",
                            self.no_medicine,
                            act(NoMedicine),
                            cx,
                        )),
                ),
        );
        let mut any = false;
        for (i, t) in self
            .profile
            .tasks
            .iter()
            .enumerate()
            .filter(|(_, t)| t.enabled)
        {
            let title = format!("{:02}  {}", i + 1, t.title());
            if t.kind == "Copilot" {
                any = true;
                if !self.no_medicine {
                    list = list.child(
                        row()
                            .flex_none()
                            .gap_2()
                            .child(strong(title, 13., p.ink).flex_1().truncate())
                            .child(txt("使用理智药", 12., p.muted))
                            .child(toggle(
                                format!("temporary-potion-{i}"),
                                t.params["use_sanity_potion"] == true,
                                act(Potion(i)),
                                cx,
                            )),
                    );
                }
                continue;
            }
            let Some(limits) = self.limits.get(&i) else {
                continue;
            };
            any = true;
            let field = |label: &'static str, input: &Entity<InputState>| {
                col()
                    .gap_1()
                    .flex_1()
                    .min_w_0()
                    .child(txt(label, 12., p.muted))
                    .child(Input::new(input).small().h(px(31.)))
            };
            let stock = t.kind == "Stock";
            let mut fields = row().gap_2();
            if let Some(times) = &limits.times {
                fields = fields.child(field("作战次数", times));
            }
            if !self.no_medicine {
                fields = fields
                    .child(field(
                        if stock {
                            "每项理智药上限"
                        } else {
                            "理智药上限"
                        },
                        &limits.medicine,
                    ))
                    .child(field("临期天数 (0–7)", &limits.expiry));
            }
            let mut card = col()
                .flex_none()
                .gap_2()
                .p_3()
                .rounded_lg()
                .bg(rgb(p.tint))
                .child(strong(title, 13., p.ink).truncate());
            if !stock || !self.no_medicine {
                card = card.child(fields);
            }
            if !self.no_medicine {
                card = card.child(
                    row()
                        .justify_between()
                        .child(txt("活动不足两天时用本周到期的药", 12., p.muted))
                        .child(toggle(
                            format!("temporary-extend-{i}"),
                            t.params["extend_medicine"] == true,
                            act(Extend(i)),
                            cx,
                        )),
                );
                if stock {
                    card = card.child(txt(
                        "上限留空沿用各项设置，填写后覆盖所有材料。",
                        12.,
                        p.muted,
                    ));
                }
            }
            let stones = t.params["stone"].as_u64().unwrap_or(0) > 0
                || t.params["plans"]
                    .as_array()
                    .is_some_and(|v| v.iter().any(|plan| plan["stone"].as_u64().unwrap_or(0) > 0));
            if stones {
                card = card.child(txt("已允许使用源石，本次沿用原上限。", 12., p.danger));
            }
            list = list.child(card);
        }
        if !any {
            list = list.child(txt(
                "选中理智作战、库存保持或自动战斗后，可在此调整用药。",
                12.5,
                p.muted,
            ));
        } else if self.no_medicine {
            list = list.child(txt("已停用本次普通和临期理智药。", 12., p.muted));
        }
        col()
            .flex_1()
            .min_w_0()
            .h_full()
            .relative()
            .child(list)
            .vertical_scrollbar(&self.options_scroll)
    }

    pub(super) fn render(
        &self,
        ui: &Desktop,
        w: &mut Window,
        cx: &Context<Desktop>,
    ) -> impl IntoElement {
        let p = ui.palette;
        if ui.confirm.is_none() && !self.focus.contains_focused(w, cx) {
            self.focus.focus(w);
        }
        let dialog = panel(p)
            .w(px(784.))
            .h((w.viewport_size().height - px(56.)).min(px(660.)))
            .shadow_lg()
            .child(
                row()
                    .flex_none()
                    .p_5()
                    .gap_3()
                    .child(strong("临时启动", 18., p.ink))
                    .child(pill("仅本次生效", p))
                    .child(
                        txt(self.profile.name.clone(), 13., p.muted)
                            .flex_1()
                            .min_w_0()
                            .truncate(),
                    )
                    .child(glyph("temporary-close", I::Close, Act::Discard, p, cx)),
            )
            .child(divider(p))
            .child(
                row()
                    .flex_1()
                    .min_h_0()
                    .p_4()
                    .gap_3()
                    .child(self.steps(p, cx))
                    .child(div().w(px(1.)).h_full().bg(rgb(p.line)))
                    .child(self.options(p, cx)),
            )
            .child(divider(p))
            .when_some(ui.notice.as_ref(), |d, note| {
                d.child(
                    txt(note.clone(), 12.5, p.danger)
                        .px_5()
                        .pt_2()
                        .line_clamp(2),
                )
            })
            .child(
                row()
                    .flex_none()
                    .p_4()
                    .gap_2()
                    .child(
                        txt(
                            format!("完成后 · {}", self.profile.after_queue.label()),
                            12.5,
                            if self.profile.after_queue.power() {
                                p.danger
                            } else {
                                p.muted
                            },
                        )
                        .flex_1()
                        .min_w_0()
                        .truncate(),
                    )
                    .child(button("temporary-cancel", "取消", Act::Discard, p, cx))
                    .child(primary("temporary-start", "运行一次", act(Start), p, cx)),
            );
        div()
            .id("temporary-launch")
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

#[cfg(feature = "ui-smoke")]
impl Draft {
    pub(super) fn check_layout(&self) -> Result<()> {
        let left = self.tasks_scroll.bounds();
        let right = self.options_scroll.bounds();
        ensure!(
            left.size.height > px(240.)
                && right.size.height > px(260.)
                && left.right() < right.left()
                && right.size.width > px(340.),
            "临时启动布局异常 · {left:?} · {right:?}"
        );
        Ok(())
    }

    pub(super) fn set_fight(&self, medicine: &str, expiry: &str, w: &mut Window, cx: &mut App) {
        let fields = &self.limits[&1];
        for (field, text) in [
            (&fields.medicine, medicine),
            (&fields.expiry, expiry),
            (fields.times.as_ref().unwrap(), "3"),
        ] {
            field.update(cx, |s, cx| s.set_value(text.to_owned(), w, cx));
        }
    }
}
