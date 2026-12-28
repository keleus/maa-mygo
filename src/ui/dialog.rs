//! Confirm a specific operation without moving the page or allowing a second
//! click on the original control to perform it.
use super::*;
use gpui_component::input::{Enter, Escape};

// A long imported name must not push consequences out of the dialog.
fn short_name(name: &str) -> String {
    let name = name.replace(['\r', '\n', '\t'], " ");
    if let Some((end, _)) = name.char_indices().nth(32) {
        format!("{}…", &name[..end])
    } else {
        name
    }
}

pub(super) struct TaskDraft {
    pub(super) id: uuid::Uuid,
    pub(super) name: Entity<InputState>,
    pub(super) days: [bool; 7],
}

impl TaskDraft {
    fn render(&self, p: Palette, cx: &Context<Desktop>) -> Div {
        let mut days = row().gap_1p5();
        for (i, label) in WEEKDAYS.into_iter().enumerate() {
            days = days.child(
                button(format!("weekday-{i}"), label, Act::TaskDay(i), p, cx)
                    .flex_1()
                    .px_0()
                    .when(self.days[i], |s| {
                        s.bg(rgb(p.soft)).text_color(rgb(p.accent))
                    }),
            );
        }
        #[cfg(feature = "ui-smoke")]
        let days = smoke::observe_row("task-days", days);
        col()
            .gap_2()
            .child(
                row()
                    .gap_2()
                    .child(strong("任务别名", 13., p.ink))
                    .child(txt("留空使用默认名称", 12., p.muted)),
            )
            .child(Input::new(&self.name).small().h(px(34.)))
            .child(strong("任务周计划", 13., p.ink).mt_2())
            .child(days)
            .child(txt(
                "按区服 04:00 换日。「仅运行此项」会忽略星期限制。",
                12.,
                p.muted,
            ))
    }
}

pub(super) struct Dialog {
    pub(super) action: Act,
    pub(super) task: Option<TaskDraft>,
    title: String,
    detail: String,
    accept: &'static str,
    focus: FocusHandle,
}

impl Dialog {
    fn new(
        action: Act,
        title: impl Into<String>,
        detail: impl Into<String>,
        accept: &'static str,
        cx: &App,
    ) -> Self {
        Self {
            action,
            title: title.into(),
            detail: detail.into(),
            accept,
            task: None,
            focus: cx.focus_handle(),
        }
    }

    pub(super) fn power(action: Act, profile: &Profile, cx: &App) -> Self {
        let (title, accept) = if profile.after_queue.contains(AfterAction::Shutdown) {
            ("队列完成后关闭 Mac？", "运行并关机")
        } else {
            ("队列完成后让 Mac 睡眠？", "运行并睡眠")
        };
        Self::new(
            action,
            title,
            format!(
                "「{}」成功后依次执行{}。电源操作前有 {} 秒倒计时，可取消。请先保存工作。任务出错、停止或仍有其他任务等待时会跳过电源操作。",
                short_name(&profile.name),
                profile.after_queue.label(),
                crate::completion::GRACE_SECONDS
            ),
            accept,
            cx,
        )
    }

    pub(super) fn quit(cx: &App) -> Self {
        Self::new(
            Act::Quit,
            "退出 MaaMac？",
            "后台仍有任务。退出会停止当前任务，并取消所有等待中的任务。",
            "停止并退出",
            cx,
        )
    }

    pub(super) fn render(
        &self,
        ui: &Desktop,
        w: &mut Window,
        cx: &Context<Desktop>,
    ) -> impl IntoElement {
        if !self.focus.contains_focused(w, cx) && self.task.is_none() {
            self.focus.focus(w);
        }
        let p = ui.palette;
        let editing = self.task.is_some();
        let mut accept = primary("dialog-accept", self.accept, Act::Confirm, p, cx);
        if !editing {
            accept = accept.bg(rgb(0xc53f35));
        }
        let content = panel(p)
            .w(px(414.))
            .p_5()
            .gap_3()
            .shadow_lg()
            .child(
                row()
                    .gap_2()
                    .when(!editing, |r| {
                        r.child(icon(I::TriangleAlert, 19.).text_color(rgb(p.danger)))
                    })
                    .child(
                        strong(self.title.clone(), 17., p.ink)
                            .flex_1()
                            .min_w_0()
                            .truncate(),
                    )
                    .when(editing, |r| r.child(txt(self.detail.clone(), 12., p.muted))),
            )
            .map(|d| match &self.task {
                Some(task) => d.child(task.render(p, cx)),
                None => d.child(
                    txt(self.detail.clone(), 13., p.muted)
                        .line_height(px(20.))
                        .line_clamp(5),
                ),
            })
            .when_some(ui.notice.as_ref(), |d, text| {
                d.child(txt(text.clone(), 12.5, p.danger))
            })
            .child(
                row()
                    .mt_1()
                    .justify_end()
                    .gap_2()
                    .child(button("dialog-cancel", "取消", Act::Dismiss, p, cx).min_w(px(74.)))
                    .child(accept.min_w(px(74.))),
            );
        div()
            .id("confirm-dialog")
            .absolute()
            .inset_0()
            .occlude()
            .track_focus(&self.focus)
            .tab_group()
            .flex()
            .items_center()
            .justify_center()
            .bg(rgba(0x07121e66))
            .capture_key_down(cx.listener(move |ui, ev: &KeyDownEvent, w, cx| {
                let action = match ev.keystroke.key.as_str() {
                    "escape" => Act::Dismiss,
                    "enter" if !editing && !ev.is_held => Act::Confirm,
                    _ => return,
                };
                cx.stop_propagation();
                ui.dispatch(action, w, cx);
            }))
            .capture_action(cx.listener(|ui, _: &Escape, w, cx| {
                cx.stop_propagation();
                ui.dispatch(Act::Dismiss, w, cx);
            }))
            .capture_action(cx.listener(|ui, _: &Enter, w, cx| {
                cx.stop_propagation();
                ui.dispatch(Act::Confirm, w, cx);
            }))
            .child(content)
    }
}

impl Desktop {
    pub(super) fn countdown_dialog(
        &self,
        action: AfterAction,
        seconds: u64,
        w: &mut Window,
        cx: &Context<Self>,
    ) -> impl IntoElement {
        let p = self.palette;
        self.countdown_focus.focus(w);
        let name = match &self.service.active {
            Some(Job::Run(profile, mode)) if mode.uses_completion() => short_name(&profile.name),
            _ => short_name(&self.profile().name),
        };
        div()
            .id("power-countdown")
            .absolute()
            .inset_0()
            .occlude()
            .track_focus(&self.countdown_focus)
            .flex()
            .items_center()
            .justify_center()
            .bg(rgba(0x07121e66))
            .capture_key_down(cx.listener(|ui, ev: &KeyDownEvent, w, cx| {
                if ev.keystroke.key == "escape" {
                    cx.stop_propagation();
                    ui.dispatch(Act::Stop, w, cx);
                }
            }))
            .child(
                panel(p)
                    .w(px(386.))
                    .p_5()
                    .gap_3()
                    .shadow_lg()
                    .child(strong(
                        format!("{seconds} 秒后 {}", action.label()),
                        18.,
                        p.ink,
                    ))
                    .child(
                        txt(
                            format!("「{name}」的队列已完成。请保存工作，按 Esc 可取消本次操作。"),
                            13.,
                            p.muted,
                        )
                        .line_height(px(20.)),
                    )
                    .child(row().justify_end().child(primary(
                        "cancel-power",
                        action.cancel_label(),
                        Act::Stop,
                        p,
                        cx,
                    ))),
            )
    }

    pub(super) fn ask(
        &mut self,
        act: &Act,
        w: &mut Window,
        cx: &mut Context<Self>,
    ) -> Result<bool> {
        let profile = self.profile();
        let (title, detail, accept) = match act {
            Act::Run(Mode::Queue)
                if profile.after_queue.power() && self.service.installed.active.ready() =>
            {
                profile.check_run()?;
                self.confirm = Some(Dialog::power(act.clone(), profile, cx));
                self.close_dropdown();
                self.close_picker();
                return Ok(true);
            }
            Act::Battle(battle::Action::FromQueue)
                if self.task().is_some_and(crate::copilot::is_batch)
                    && !profile.copilot.items.is_empty() =>
            {
                (
                    "载入队列中的作业列表？",
                    "将替换当前配置的多作业列表和战斗设置，保留单份作业和任务队列。".into(),
                    "替换列表",
                )
            }
            Act::Battle(battle::Action::Clear(unchecked)) => (
                if *unchecked {
                    "移除未勾选作业？"
                } else {
                    "清空作业列表？"
                },
                "仅修改当前配置的多作业列表，单份作业、文件和日常队列会保留。".into(),
                "确认移除",
            ),
            Act::Battle(battle::Action::Rate(id, like)) => (
                "提交作业评价？",
                format!(
                    "将向作业站提交作业 {id} 的「{}」评价。",
                    if *like { "赞" } else { "踩" }
                ),
                "提交评价",
            ),
            Act::Delete => (
                "删除配置？",
                format!(
                    "将删除「{}」及关联定时，并取消该配置的等待任务。正在执行的游戏任务会继续，已有识别结果会保留。",
                    short_name(&profile.name)
                ),
                "删除配置",
            ),
            Act::Remove => {
                let task = self.task().context("请先选择任务")?;
                let affected = profile
                    .timers
                    .iter()
                    .filter(|timer| {
                        timer.enabled
                            && timer
                                .task_ids
                                .as_ref()
                                .is_some_and(|ids| ids.len() == 1 && ids.contains(&task.id))
                    })
                    .count();
                let mut detail = format!(
                    "将从队列中删除第 {} 项「{}」及其参数。",
                    self.selected + 1,
                    short_name(&task.title())
                );
                if affected > 0 {
                    detail.push_str(&format!("仅指定这项任务的 {affected} 个定时也会停用。"));
                }
                ("删除任务？", detail, "删除任务")
            }
            Act::RemoveTimer(i) => (
                "删除定时？",
                format!(
                    "将删除「{}」中第 {} 个定时（{}），任务队列会保留。",
                    short_name(&profile.name),
                    i + 1,
                    profile.timers.get(*i).context("该定时已删除")?.time
                ),
                "删除定时",
            ),
            Act::Clear => (
                "清空运行记录？",
                "将清空本地运行记录，识别结果和核心日志会保留。".into(),
                "清空记录",
            ),
            Act::ClearWaiting => (
                "清除等待任务？",
                "将取消所有等待中的任务，当前任务会继续运行。".into(),
                "清除等待",
            ),
            Act::Reset => (
                "重置任务？",
                format!(
                    "将清除「{}」的已设参数并停用此任务，保留别名和周计划。",
                    short_name(&self.task().context("请先选择任务")?.title())
                ),
                "重置任务",
            ),
            Act::InstallClient(tag) => (
                "安装更新并重启 MaaMac？",
                format!(
                    "将用已校验的 {tag} 覆盖当前应用，保留配置、运行记录和核心资源。重启期间不会执行定时任务。"
                ),
                "安装并重启",
            ),
            Act::Update(Update::Rollback) => (
                "回退核心与资源？",
                "所有配置都将切换到上一次安装的核心与游戏资源。".into(),
                "回退版本",
            ),
            Act::Flag("scheduled-power", true) => {
                let power = profile
                    .after_queue
                    .power_action()
                    .context("请先选择睡眠或关机")?;
                (
                    if power == AfterAction::Shutdown {
                        "允许定时任务完成后关机？"
                    } else {
                        "允许定时任务完成后睡眠？"
                    },
                    format!(
                        "「{}」的所有定时任务成功后将执行{}。每次运行前不再询问，电源操作前有 {} 秒可取消。请先保存工作。",
                        short_name(&profile.name),
                        profile.after_queue.label(),
                        crate::completion::GRACE_SECONDS
                    ),
                    "允许定时执行",
                )
            }
            Act::Choice("policy", "interrupt") => (
                "启用优先执行？",
                "定时到点时会停止正在执行的游戏任务，优先运行此配置。".into(),
                "启用优先执行",
            ),
            Act::TaskDetails => (
                "别名与周计划",
                format!(
                    "第 {} 项 · {}",
                    self.selected + 1,
                    self.task().context("请先选择任务")?.label()
                ),
                "保存",
            ),
            _ => return Ok(false),
        };
        let mut dialog = Dialog::new(act.clone(), title, detail, accept, cx);
        if act == &Act::TaskDetails {
            // flush() already saved the underlying form. Rebuild its input
            // baselines even if the user dismisses this independent draft.
            self.reset_fields();
            let task = self.task().context("请先选择任务")?;
            let name = cx.new(|cx| {
                InputState::new(w, cx)
                    .placeholder(task.label())
                    .default_value(task.name.clone())
            });
            name.update(cx, |s, cx| s.focus(w, cx));
            dialog.task = Some(TaskDraft {
                id: task.id,
                name,
                days: task.days,
            });
        } else {
            self.close_dropdown();
            self.close_picker();
        }
        self.confirm = Some(dialog);
        Ok(true)
    }
}
