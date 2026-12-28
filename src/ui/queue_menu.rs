//! A single menu above the scroll view. Right-clicking never commits a draft
//! or changes selection. Resolve the target by ID when a command is chosen.
use super::*;
use gpui_component::menu::{PopupMenu, PopupMenuItem};
use uuid::Uuid;

pub(super) struct Menu {
    pub(super) task: Option<Uuid>,
    position: Point<Pixels>,
    popup: Entity<PopupMenu>,
    _dismiss: Subscription,
}

impl Menu {
    pub(super) fn render(&self) -> impl IntoElement {
        div().absolute().inset_0().occlude().child(
            anchored()
                .position(self.position)
                .anchor(if self.task.is_some() {
                    Corner::TopLeft
                } else {
                    Corner::BottomRight
                })
                .snap_to_window_with_margin(px(8.))
                .child(self.popup.clone()),
        )
    }
}

impl Desktop {
    pub(super) fn completion_picker(&self, cx: &Context<Self>) -> impl IntoElement {
        let p = self.palette;
        let current = self.profile().after_queue;
        let color = if current.power() { p.danger } else { p.accent };
        let label = current.label();
        let scheduled = self.profile().scheduled_after().label();
        let summary = match current.actions().count() {
            0 | 1 => label.clone(),
            3 => format!(
                "3 项 · {}",
                if current.contains(AfterAction::Shutdown) {
                    "关机"
                } else {
                    "睡眠"
                }
            ),
            _ => current
                .actions()
                .map(|a| match a {
                    AfterAction::CloseGame => "关游戏",
                    AfterAction::CloseEmulator => "关模拟器",
                    AfterAction::Sleep => "睡眠",
                    AfterAction::Shutdown => "关机",
                    AfterAction::None => unreachable!(),
                })
                .collect::<Vec<_>>()
                .join("→"),
        };
        row()
            .id("after-queue")
            .gap_1p5()
            .px_2()
            .h(px(30.))
            .rounded(px(8.))
            .cursor_pointer()
            .bg(rgb(p.tint))
            .hover(move |s| s.bg(rgb(p.soft)))
            .child(txt("完成后", 12., p.muted))
            .child(strong(summary, 12.5, color))
            .child(icon(I::ChevronsUpDown, 13.).text_color(rgb(p.muted)))
            .tooltip(move |w, cx| {
                gpui_component::tooltip::Tooltip::new(format!(
                    "手动运行 · {label}\n定时运行 · {scheduled}"
                ))
                .build(w, cx)
            })
            .on_click(cx.listener(|ui, _, w, cx| {
                cx.stop_propagation();
                ui.show_completion_menu(w, cx);
            }))
    }

    fn show_completion_menu(&mut self, w: &mut Window, cx: &mut Context<Self>) {
        let profile = self.profile().id;
        let current = self.profile().after_queue;
        let weak = cx.weak_entity();
        let popup = PopupMenu::build(w, cx, |mut menu, _, _| {
            menu = menu.min_w(px(206.));
            for action in AfterAction::CHOICES {
                if action == AfterAction::CloseGame {
                    menu = menu.separator().label("手动和定时运行 · 可多选");
                } else if action == AfterAction::Sleep {
                    menu = menu.separator().label("电源操作 · 定时需单独开启");
                }
                let weak = weak.clone();
                menu = menu.item(
                    PopupMenuItem::new(action.label())
                        .checked(current.contains(action))
                        .on_click(move |_, w, cx| {
                            let _ = weak.update(cx, |ui, cx| {
                                if ui.page == Queue && ui.profile().id == profile {
                                    ui.dispatch(Act::AfterQueue(action), w, cx);
                                    // PopupMenu dismisses itself on every selection. Refresh
                                    // the checks in place so another choice needs one click.
                                    if action != AfterAction::None && ui.notice.is_none() {
                                        ui.show_completion_menu(w, cx);
                                    }
                                }
                            });
                        }),
                );
            }
            menu
        });
        let position = self.queue_scroll.bounds().bottom_right() - point(px(16.), px(2.));
        self.open_queue_menu(None, position, popup, w, cx);
    }

    pub(super) fn show_task_menu(
        &mut self,
        index: usize,
        position: Point<Pixels>,
        w: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if self.dragging.is_some() || self.confirm.is_some() {
            return;
        }
        let profile = self.profile();
        let Some(task) = profile.tasks.get(index) else {
            return;
        };
        let id = task.id;
        let profile_id = profile.id;
        let last = profile.tasks.len() - 1;
        let first = index == 0;
        let end = index == last;
        let busy = matches!(self.service.active, Some(Job::Run(..)));
        let empty = !profile.tasks[index..].iter().any(|t| t.enabled);
        let toggle = if task.enabled {
            "停用任务"
        } else {
            "启用任务"
        };
        let weak = cx.weak_entity();
        let danger = self.palette.danger;
        let item = |text: &'static str, action: Act, disabled: bool| {
            let weak = weak.clone();
            let button = if action == Act::Remove {
                PopupMenuItem::element(move |_, _| {
                    row()
                        .gap_1()
                        .text_color(rgb(danger))
                        .child(icon(I::Close, 14.))
                        .child(text)
                })
            } else {
                PopupMenuItem::new(text)
            };
            button.disabled(disabled).on_click(move |_, w, cx| {
                if disabled {
                    return;
                }
                let _ = weak.update(cx, |ui, cx| {
                    if ui.page != Queue
                        || ui.profile().id != profile_id
                        || ui
                            .profile()
                            .tasks
                            .get(index)
                            .is_none_or(|task| task.id != id)
                    {
                        return;
                    }
                    if ui.selected != index || ui.adding_task {
                        ui.dispatch(Act::Select(index), w, cx);
                        if ui.notice.is_some() || ui.selected != index {
                            return;
                        }
                    }
                    ui.dispatch(action.clone(), w, cx);
                });
            })
        };
        let popup = PopupMenu::build(w, cx, |menu, _, _| {
            menu.min_w(px(176.))
                .item(item("仅运行此项", Act::Single, busy))
                .item(item("从此处开始运行", Act::FromHere, busy || empty))
                .separator()
                .item(item(toggle, Act::Toggle(index), false))
                .item(item("别名与周计划…", Act::TaskDetails, false))
                .item(item("复制任务", Act::Duplicate, false))
                .separator()
                .item(item("上移", Act::Move(-1), first))
                .item(item("下移", Act::Move(1), end))
                .item(item("移到顶部", Act::Reorder(index, 0), first))
                .item(item("移到底部", Act::Reorder(index, last), end))
                .separator()
                .item(item("重置参数…", Act::Reset, false))
                .item(item("删除任务…", Act::Remove, false))
        });
        self.open_queue_menu(Some(id), position, popup, w, cx);
    }

    fn open_queue_menu(
        &mut self,
        task: Option<Uuid>,
        position: Point<Pixels>,
        popup: Entity<PopupMenu>,
        w: &mut Window,
        cx: &mut Context<Self>,
    ) {
        self.close_dropdown();
        self.close_picker();
        self.card_press = None;
        popup.focus_handle(cx).focus(w);
        let dismiss = cx.subscribe(&popup, |ui, _, _: &DismissEvent, cx| {
            ui.queue_menu = None;
            cx.notify();
        });
        self.queue_menu = Some(Menu {
            task,
            position,
            popup,
            _dismiss: dismiss,
        });
        cx.notify();
    }
}
