use super::*;
actions!(
    maa_mac,
    [
        Quit,
        Save,
        RunQueue,
        StopRun,
        CheckQueue,
        NewProfile,
        ShowQueue,
        ShowBattle,
        ShowTimers,
        ShowHistory,
        Preferences,
        ShowUpdates,
        SetupGuide,
        HideApp,
        Minimize,
        CloseWindow
    ]
);

// Keyboard actions arrive while GPUI is already updating the window.
// Defer until that borrow ends and target only the originating window.
fn with_window(cx: &mut App, action: impl FnOnce(&mut Window, &mut App) + 'static) {
    if let Some(handle) = lifecycle::window(cx) {
        cx.defer(move |cx| {
            let _ = handle.update(cx, |_, window, cx| action(window, cx));
        });
    }
}

pub(super) fn install(cx: &mut App) {
    cx.on_action(|_: &Quit, cx| cx.defer(|cx| status::handle(status::Event::Quit, cx)));
    cx.on_action(|_: &HideApp, cx| cx.hide());
    cx.on_action(|_: &Minimize, cx| with_window(cx, |w, _| w.minimize_window()));
    cx.on_action(|_: &CloseWindow, cx| {
        with_window(cx, |w, cx| {
            if lifecycle::request_close(w, cx) {
                w.remove_window();
            }
        });
    });
    macro_rules! bind {
        ($key:literal, $action:ident, $perform:expr) => {
            cx.bind_keys([KeyBinding::new($key, $action, None)]);
            cx.on_action(|_: &$action, cx| {
                with_window(cx, |w, cx| {
                    lifecycle::desktop(cx).update(cx, |ui, cx| {
                        let action = ui.menu_action($perform);
                        ui.dispatch(action, w, cx);
                    });
                });
            });
        };
    }
    cx.bind_keys([
        KeyBinding::new("cmd-q", Quit, None),
        KeyBinding::new("cmd-h", HideApp, None),
        KeyBinding::new("cmd-m", Minimize, None),
        KeyBinding::new("cmd-w", CloseWindow, None),
    ]);
    bind!("cmd-s", Save, Act::Save);
    bind!("cmd-shift-r", RunQueue, Act::Run(Mode::Queue));
    bind!("cmd-.", StopRun, Act::Stop);
    bind!("cmd-shift-k", CheckQueue, Act::Run(Mode::Verify));
    bind!("cmd-n", NewProfile, Act::NewProfile);
    bind!("cmd-1", ShowQueue, Act::Page(Queue));
    bind!("cmd-5", ShowBattle, Act::Page(Battle));
    bind!("cmd-2", ShowTimers, Act::Page(Timers));
    bind!("cmd-3", ShowHistory, Act::Page(History));
    bind!("cmd-,", Preferences, Act::Page(Profiles));
    bind!("cmd-4", ShowUpdates, Act::Page(Updates));
    bind!("cmd-shift-i", SetupGuide, Act::Guide(Step::Welcome));
    cx.set_menus(vec![
        Menu {
            name: "MaaMac".into(),
            items: vec![
                MenuItem::action("初始化向导…", SetupGuide),
                MenuItem::action("配置管理…", Preferences),
                MenuItem::action("更新中心…", ShowUpdates),
                MenuItem::separator(),
                MenuItem::action("隐藏 MaaMac", HideApp),
                MenuItem::action("退出 MaaMac", Quit),
            ],
        },
        Menu {
            name: "任务".into(),
            items: vec![
                MenuItem::action("新建配置", NewProfile),
                MenuItem::action("保存更改", Save),
                MenuItem::separator(),
                MenuItem::action("验证当前队列或作业", CheckQueue),
                MenuItem::action("运行当前队列或作业", RunQueue),
                MenuItem::action("停止当前任务", StopRun),
            ],
        },
        Menu {
            name: "窗口".into(),
            items: vec![
                MenuItem::action("关闭窗口", CloseWindow),
                MenuItem::action("最小化", Minimize),
                MenuItem::separator(),
                MenuItem::action("任务队列", ShowQueue),
                MenuItem::action("自动战斗", ShowBattle),
                MenuItem::action("定时计划", ShowTimers),
                MenuItem::action("运行记录", ShowHistory),
            ],
        },
    ]);
}
impl Desktop {
    // Only window shortcuts follow the current screen. The status bar's
    // explicit queue command must keep targeting the daily queue.
    pub(super) fn menu_action(&self, action: Act) -> Act {
        match (self.page, action) {
            (Battle, Act::Run(mode @ (Mode::Queue | Mode::Verify))) => {
                Act::Battle(battle::Action::Run(mode == Mode::Verify))
            }
            (_, action) => action,
        }
    }

    pub(super) fn save_before_close(&mut self, cx: &mut Context<Self>) -> bool {
        if let Err(e) = self.flush(cx) {
            self.notice = Some(format!("{e:#}"));
            cx.notify();
            return false;
        }
        true
    }

    pub(super) fn can_quit(&mut self, cx: &mut Context<Self>) -> bool {
        if self.confirm.is_some() || !self.save_before_close(cx) {
            return false;
        }
        if self.service.active.is_some()
            || !self.service.waiting.is_empty()
            || !self.service.revisits.is_empty()
        {
            self.queue_menu = None;
            self.notice = None;
            self.close_dropdown();
            self.close_picker();
            self.confirm = Some(dialog::Dialog::quit(cx));
            cx.notify();
            return false;
        }
        true
    }
}
