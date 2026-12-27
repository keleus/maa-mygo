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
        ShowTimers,
        ShowHistory,
        Preferences,
        ShowUpdates,
        SetupGuide,
        HideApp,
        Minimize
    ]
);

pub(super) fn install(view: &Entity<Desktop>, window: &Window, cx: &mut App) {
    let handle = window.window_handle();
    let target = view.downgrade();
    cx.on_action(move |_: &Quit, cx| {
        let _ = target.update(cx, |ui, cx| {
            if ui.can_close(cx) {
                cx.quit();
            }
        });
    });
    cx.on_action(|_: &HideApp, cx| cx.hide());
    cx.on_action(move |_: &Minimize, cx| {
        let _ = handle.update(cx, |_, w, _| w.minimize_window());
    });
    macro_rules! bind {
        ($key:literal, $action:ident, $perform:expr) => {
            let target = view.downgrade();
            cx.bind_keys([KeyBinding::new($key, $action, None)]);
            cx.on_action(move |_: &$action, cx| {
                let _ = handle.update(cx, |_, w, cx| {
                    let _ = target.update(cx, |ui, cx| ui.dispatch($perform, w, cx));
                });
            });
        };
    }
    cx.bind_keys([
        KeyBinding::new("cmd-q", Quit, None),
        KeyBinding::new("cmd-h", HideApp, None),
        KeyBinding::new("cmd-m", Minimize, None),
    ]);
    bind!("cmd-s", Save, Act::Save);
    bind!("cmd-shift-r", RunQueue, Act::Run(Mode::Run));
    bind!("cmd-.", StopRun, Act::Stop);
    bind!("cmd-shift-k", CheckQueue, Act::Run(Mode::Verify));
    bind!("cmd-n", NewProfile, Act::NewProfile);
    bind!("cmd-1", ShowQueue, Act::Page(Queue));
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
                MenuItem::action("验证队列", CheckQueue),
                MenuItem::action("运行队列", RunQueue),
                MenuItem::action("停止当前任务", StopRun),
            ],
        },
        Menu {
            name: "窗口".into(),
            items: vec![
                MenuItem::action("最小化", Minimize),
                MenuItem::separator(),
                MenuItem::action("任务队列", ShowQueue),
                MenuItem::action("定时计划", ShowTimers),
                MenuItem::action("运行记录", ShowHistory),
            ],
        },
    ]);
}
impl Desktop {
    pub(super) fn can_close(&mut self, cx: &mut Context<Self>) -> bool {
        if let Err(e) = self.flush(cx) {
            self.notice = Some(format!("{e:#}"));
            cx.notify();
            return false;
        }
        if self.service.active.is_some()
            && self.notice.as_deref() != Some("后台任务仍在进行，再次关闭将中止任务并退出。")
        {
            self.notice = Some("后台任务仍在进行，再次关闭将中止任务并退出。".into());
            cx.notify();
            return false;
        }
        true
    }
}
