//! Exercise AppKit's actual close delegate and the windowless service loop.
use super::*;
use objc2_app_kit::{NSApplication, NSApplicationActivationPolicy as Policy};
use objc2_foundation::MainThreadMarker;

// Sample this GUI process only. Physical footprint includes graphics memory
// and excludes the separate MaaCore worker. Never gate tests on noisy OS data.
fn footprint() -> Option<f64> {
    let mut info = std::mem::MaybeUninit::<libc::rusage_info_v0>::uninit();
    // SAFETY: RUSAGE_INFO_V0 fills a full rusage_info_v0 on success.
    unsafe {
        let rc = libc::proc_pid_rusage(
            libc::getpid(),
            libc::RUSAGE_INFO_V0,
            info.as_mut_ptr().cast(),
        );
        (rc == 0).then(|| info.assume_init().ri_phys_footprint as f64 / 1048576.)
    }
}

fn native_window(
    handle: AnyWindowHandle,
    cx: &mut AsyncApp,
) -> Result<objc2::rc::Retained<objc2_app_kit::NSWindow>> {
    handle.update(cx, |_, w, _| {
        let native = test_view(w)?.window().context("找不到测试窗口")?;
        ensure!(!native.isVisible() && !native.isKeyWindow());
        Ok(native)
    })?
}

fn check_background(cx: &AsyncApp) -> Result<()> {
    ensure!(cx.update(|cx| cx.windows().is_empty())?, "仍有 GPUI 窗口");
    let app = NSApplication::sharedApplication(MainThreadMarker::new().unwrap());
    ensure!(
        app.activationPolicy() == Policy::Accessory,
        "后台仍显示在程序坞"
    );
    Ok(())
}

pub(super) async fn run(
    weak: &WeakEntity<Desktop>,
    handle: AnyWindowHandle,
    cx: &mut AsyncApp,
) -> Result<()> {
    ensure!(model::background_test());
    handle.update(cx, |_, w, cx| {
        weak.update(cx, |ui, cx| {
            if ui.settings.onboarding != Step::Complete {
                ui.dispatch(Act::SkipGuide, w, cx);
            }
            if !ui.settings.menu_bar {
                ui.dispatch(Act::Flag("bar", true), w, cx);
            }
            ui.dispatch(Act::Page(Profiles), w, cx);
        })?;
        w.refresh();
        w.draw(cx).clear();
        Ok::<_, anyhow::Error>(())
    })??;
    let input = weak.update(cx, |ui, _| ui.inputs["run-limit"].0.downgrade())?;
    let type_limit = |value: &'static str, cx: &mut AsyncApp| {
        handle.update(cx, |_, w, cx| {
            input.update(cx, |s, cx| s.set_value(value, w, cx))
        })?
    };
    type_limit("invalid", cx)?;
    native_window(handle, cx)?.performClose(None);
    ensure!(
        weak.update(cx, |ui, _| ui.notice.is_some())?,
        "无效输入未阻止关闭"
    );
    type_limit("17", cx)?;
    let root = handle.read::<Root, _, _>(cx, |r, _| r.downgrade())?;
    let native = native_window(handle, cx)?;
    let old_window = objc2::rc::Weak::from_retained(&native);
    Timer::after(Duration::from_millis(300)).await;
    let before = footprint();
    native.performClose(None);
    drop(native);
    check_background(cx)?;
    ensure!(Settings::load(&home())?.current().run_limit_minutes == 17);
    Timer::after(Duration::from_millis(300)).await;
    for _ in 0..20 {
        if old_window.load().is_none() {
            break;
        }
        Timer::after(Duration::from_millis(50)).await;
    }
    if let (Some(open), Some(closed)) = (before, footprint()) {
        println!(
            "MaaMac physical footprint · hidden window {open:.1} MiB · background {closed:.1} MiB"
        );
    }
    ensure!(root.upgrade().is_none(), "根视图仍驻留");
    ensure!(input.upgrade().is_none(), "输入控件仍驻留");
    ensure!(old_window.load().is_none(), "AppKit 窗口未释放");
    weak.update(cx, |ui, _| -> Result<()> {
        ensure!(ui.index.items.is_empty() && ui.inputs.is_empty());
        ui.status_bar
            .as_ref()
            .context("菜单栏图标被释放")?
            .test_action();
        Ok(())
    })??;
    for _ in 0..50 {
        Timer::after(Duration::from_millis(50)).await;
        if cx.update(|cx| lifecycle::window(cx).is_some())? {
            break;
        }
    }
    let reopened = cx
        .update(|cx| lifecycle::window(cx))?
        .context("菜单栏未重建窗口")?;
    ensure!(handle != reopened);
    native_window(reopened, cx)?;
    weak.update(cx, |ui, _| -> Result<()> {
        ensure!(
            ui.page == Timers && ui.index.items.is_empty(),
            "重建后未直接进入定时页面，或提前加载了游戏索引"
        );
        Ok(())
    })??;
    // A modal can own fields outside the normal page input map. Refuse to
    // close over the draft, then verify that even its discarded field dies.
    let draft = reopened
        .update(cx, |_, w, cx| {
            weak.update(cx, |ui, cx| {
                ui.dispatch(Act::NewProfile, w, cx);
                ui.profile_draft.as_ref().map(|d| d.name.downgrade())
            })
        })??
        .context("新建配置未打开")?;
    native_window(reopened, cx)?.performClose(None);
    reopened.update(cx, |_, w, cx| {
        weak.update(cx, |ui, cx| -> Result<()> {
            ensure!(
                ui.profile_draft.is_some() && ui.notice.is_some(),
                "未保护草稿"
            );
            ui.dispatch(Act::Discard, w, cx);
            Ok(())
        })?
    })??;
    reopened.update(cx, |_, w, cx| {
        w.dispatch_keystroke(Keystroke::parse("cmd-1").unwrap(), cx);
    })?;
    reopened.update(cx, |_, w, cx| {
        w.refresh();
        w.draw(cx).clear();
    })?;
    ensure!(
        weak.update(cx, |ui, _| ui.page == Queue && !ui.index.items.is_empty())?,
        "重建后快捷键未生效或未按需加载游戏索引"
    );
    temporary_launch(weak, reopened, cx)?;
    // Inspect every job synchronously, before a service tick can start it.
    reopened.update(cx, |_, w, cx| {
        weak.update(cx, |ui, cx| -> Result<()> {
            ui.dispatch(Act::AfterQueue(AfterAction::Shutdown), w, cx);
            ui.dispatch(Act::AfterQueue(AfterAction::CloseEmulator), w, cx);
            ensure!(ui.profile().after_queue.label() == "关闭模拟器 → Mac 关机");
            ui.dispatch(Act::Run(Mode::Queue), w, cx);
            ensure!(ui.confirm.is_some() && ui.service.waiting.is_empty());
            ui.dispatch(Act::Dismiss, w, cx);
            ui.dispatch(Act::Select(1), w, cx);
            let tasks = ui.profile().tasks.clone();
            for (act, mode) in [
                (Act::Single, Mode::Run),
                (Act::FromHere, Mode::Run),
                (Act::Run(Mode::Verify), Mode::Verify),
                (Act::Run(Mode::Connect), Mode::Connect),
            ] {
                ui.dispatch(act.clone(), w, cx);
                let Some(Job::Run(job, actual)) = ui.service.waiting.pop_front() else {
                    anyhow::bail!("未捕获 {act:?} · {:?}", ui.notice);
                };
                ensure!(ui.service.waiting.is_empty() && ui.confirm.is_none());
                ensure!(actual == mode && job.after_queue == AfterQueue::NONE);
                match act {
                    Act::Single => ensure!(job.tasks.len() == 1 && job.tasks[0].id == tasks[1].id),
                    Act::FromHere => ensure!(json!(job.tasks) == json!(&tasks[1..])),
                    _ => ensure!(json!(job.tasks) == json!(tasks)),
                }
            }
            ensure!(ui.profile().after_queue.label() == "关闭模拟器 → Mac 关机");
            Ok(())
        })?
    })??;
    reopened.update(cx, |_, w, cx| {
        w.dispatch_keystroke(Keystroke::parse("cmd-w").unwrap(), cx);
    })?;
    check_background(cx)?;
    ensure!(draft.upgrade().is_none(), "已取消的草稿输入框仍驻留");

    // A successful real worker must report completion to the resident service.
    // Replace every device, task and notification setting before admission.
    let fixture = home().join("fake-adb");
    ensure!(fixture.is_file() && !fixture.is_symlink());
    let saved = weak.update(cx, |ui, cx| {
        let saved = ui.settings.clone();
        let mut test = saved.clone();
        ui.page = Queue;
        test.prevent_sleep = false;
        let mut profile = Profile::blank("模拟设备");
        profile.device.adb = fixture.to_string_lossy().into_owned();
        profile.device.address = "fixture".into();
        profile.device.touch = "adb".into();
        profile.notify = false;
        profile.after_queue = AfterAction::Shutdown.into();
        let mut task = Task::new("Custom");
        task.params = json!({"task_names": ["Stop"]});
        profile.tasks.push(task);
        *test.current_mut() = profile;
        ui.use_profiles(test);
        ui.sync_status(cx);
        saved
    })?;

    // Even a windowless menu-bar request must show the power confirmation.
    ensure!(
        weak.update(cx, |ui, _| ui.status_bar.as_ref().unwrap().run_title())?
            .contains("Mac 关机"),
        "后台运行菜单未说明完成后动作"
    );
    cx.update(|cx| status::handle(status::Event::Run, cx))?;
    let power = cx
        .update(|cx| lifecycle::window(cx))?
        .context("未打开关机确认弹窗")?;
    native_window(power, cx)?;
    power.update(cx, |_, w, cx| -> Result<()> {
        weak.update(cx, |ui, _| -> Result<()> {
            ensure!(
                ui.confirm
                    .as_ref()
                    .is_some_and(|d| d.action == Act::Run(Mode::Queue)),
                "菜单栏运行时缺少关机确认 · {:?}",
                ui.notice
            );
            ensure!(ui.service.waiting.is_empty() && ui.service.active.is_none());
            Ok(())
        })??;
        w.refresh();
        w.draw(cx).clear();
        w.dispatch_keystroke(Keystroke::parse("escape").unwrap(), cx);
        Ok(())
    })??;
    ensure!(weak.update(cx, |ui, _| ui.confirm.is_none()
        && ui.service.waiting.is_empty())?);
    // Close the window during a full run, then cancel from its countdown.
    power.update(cx, |_, w, cx| {
        w.dispatch_keystroke(Keystroke::parse("cmd-shift-r").unwrap(), cx);
    })?;
    power.update(cx, |_, w, cx| -> Result<()> {
        weak.update(cx, |ui, cx| -> Result<()> {
            ensure!(
                ui.confirm
                    .as_ref()
                    .is_some_and(|d| d.action == Act::Run(Mode::Queue)),
                "快捷键运行时缺少关机确认 · {:?}",
                ui.notice
            );
            ui.dispatch(Act::Confirm, w, cx);
            ensure!(ui.page != Execution, "尚未开始的任务不应覆盖上次执行");
            let job = ui.service.waiting.front().context("确认后未创建完整队列")?;
            ensure!(
                matches!(job, Job::Run(p, Mode::Queue) if p.after_queue == AfterAction::Shutdown.into()
                && p.device.adb == fixture.to_string_lossy() && p.device.address == "fixture"
                && json!(p.tasks) == json!(ui.profile().tasks))
            );
            Ok(())
        })?
    })??;
    native_window(power, cx)?.performClose(None);
    check_background(cx)?;
    for _ in 0..400 {
        Timer::after(Duration::from_millis(100)).await;
        if cx.update(|cx| lifecycle::window(cx).is_some())? {
            break;
        }
        weak.update(cx, |ui, _| -> Result<()> {
            ensure!(
                ui.service.active.is_some() || !ui.service.waiting.is_empty(),
                "队列未进入倒计时 · {}",
                ui.service.status
            );
            Ok(())
        })??;
    }
    let countdown = cx
        .update(|cx| lifecycle::window(cx))?
        .context("后台完成时未重新显示倒计时")?;
    native_window(countdown, cx)?;
    countdown.update(cx, |_, w, cx| -> Result<()> {
        weak.update(cx, |ui, _| -> Result<()> {
            ensure!(matches!(
                ui.service.countdown(),
                Some((AfterAction::Shutdown, 1..=30))
            ));
            Ok(())
        })??;
        w.refresh();
        w.draw(cx).clear();
        w.dispatch_keystroke(Keystroke::parse("escape").unwrap(), cx);
        Ok(())
    })??;
    countdown.update(cx, |_, w, cx| -> Result<()> {
        weak.update(cx, |ui, cx| -> Result<()> {
            ui.service.tick(&mut ui.settings, false);
            ui.service.tick(&mut ui.settings, false);
            ensure!(
                ui.service.active.is_none()
                    && ui.service.countdown().is_none()
                    && ui.service.status.contains("用户已取消"),
                "倒计时取消失败 · {}",
                ui.service.status
            );
            let run = ui.service.run.as_ref().context("手动队列缺少执行记录")?;
            ensure!(ui.page == Execution && run.nodes.len() == 1);
            ensure!(
                run.nodes[0].status == crate::engine::progress::Status::Completed,
                "未收到节点完成回调 · {:?} · {:?}",
                run.nodes[0].status,
                run.logs
            );
            ensure!(run.logs.back().unwrap().1.starts_with("开始 · 模拟设备"));
            ui.dispatch(Act::Page(Timers), w, cx);
            // Submit the same isolated worker as a scheduled subset, without
            // enabling a timer. The displayed profile must remain unchanged.
            let mut scheduled = ui.profile().clone();
            scheduled.name = "夜间计划".into();
            scheduled.after_queue = AfterQueue::NONE;
            scheduled.tasks[0].name = "定时节点".into();
            scheduled.tasks.push(Task::draft("Fight"));
            ui.service
                .enqueue(Job::Run(Box::new(scheduled), Mode::Scheduled))?;
            ensure!(ui.page == Timers);
            Ok(())
        })?
    })??;
    for _ in 0..400 {
        Timer::after(Duration::from_millis(100)).await;
        if weak.update(cx, |ui, _| {
            ui.service.active.is_none() && ui.service.waiting.is_empty()
        })? {
            break;
        }
    }
    let mut test = planning::WindowTest {
        ui: weak,
        handle: countdown,
        cx,
    };
    let id = test.frame(|ui, _, _| {
        let run = ui.service.run.as_ref().context("定时队列缺少执行记录")?;
        ensure!(ui.page == Execution && run.title == "夜间计划 · 定时运行");
        ensure!(run.nodes.len() == 1 && run.nodes[0].task.title() == "定时节点");
        ensure!(run.nodes[0].status == crate::engine::progress::Status::Completed);
        ensure!(run.logs.iter().all(|(_, line)| !line.contains("模拟设备")));
        ensure!(ui.profile().name == "模拟设备" && ui.execution.expanded.is_none());
        let panes = row_cells("execution")?;
        ensure!(panes[0].right() < panes[1].left() && panes[0].size.height > px(200.));
        Ok(run.nodes[0].task.id)
    })?;
    test.click_at(|| Ok(row_cells("first-node")?[0].center()))?;
    test.frame(|ui, _, _| {
        ensure!(ui.execution.expanded == Some(id) && ui.page == Execution);
        ensure!(ui.execution.log.item_count() == ui.service.run.as_ref().unwrap().logs.len());
        ensure!(ui.execution.log.bounds_for_item(0).is_some());
        ensure!(ui.inputs.is_empty() && !ui.dirty);
        Ok(())
    })?;
    test.click(Act::Page(Queue))?;
    test.click(Act::Page(Execution))?;
    countdown.update(cx, |_, w, cx| -> Result<()> {
        weak.update(cx, |ui, cx| -> Result<()> {
            ensure!(ui.execution.expanded == Some(id));
            ui.use_profiles(saved);
            ui.dispatch(Act::AfterQueue(AfterAction::None), w, cx);
            ensure!(ui.profile().after_queue == AfterQueue::NONE);
            Ok(())
        })?
    })??;
    native_window(countdown, cx)?.performClose(None);
    check_background(cx)?;

    // Synchronously intercept the queued run before the next service tick.
    // No game or device is contacted. The fake active job also tests Stop.
    cx.update(|cx| -> Result<()> {
        status::handle(status::Event::Run, cx);
        weak.update(cx, |ui, _| -> Result<()> {
            let Some(Job::Run(profile, Mode::Queue)) = ui.service.waiting.pop_front() else {
                anyhow::bail!("后台未将当前配置加入队列")
            };
            ensure!(profile.id == ui.profile().id && profile.run_limit_minutes == 17);
            ui.service.active = Some(Job::Run(profile, Mode::Queue));
            Ok(())
        })??;
        status::handle(status::Event::Stop, cx);
        ensure!(weak.update(cx, |ui, _| ui.service.status.contains("正在停止"))?);
        Ok(())
    })??;
    check_background(cx)?;

    // An explicit quit must warn before interrupting a job. Closing the
    // warning window instead should just put the same job back in the tray.
    cx.update(|cx| status::handle(status::Event::Quit, cx))?;
    let warning = cx
        .update(|cx| lifecycle::window(cx))?
        .context("后台退出未显示任务提示")?;
    weak.update(cx, |ui, cx| -> Result<()> {
        ensure!(ui.confirm.as_ref().is_some_and(|d| d.action == Act::Quit));
        ensure!(!ui.can_quit(cx), "重复退出不应绕过确认弹窗");
        Ok(())
    })??;
    native_window(warning, cx)?.performClose(None);
    check_background(cx)?;
    ensure!(weak.update(cx, |ui, _| ui.service.active.take().is_some())?);

    // Queue offline validation and close immediately. The same service must
    // start the worker and consume its result while no window exists.
    cx.update(|cx| status::handle(status::Event::History, cx))?;
    let history = cx
        .update(|cx| lifecycle::window(cx))?
        .context("未打开运行记录")?;
    history.update(cx, |_, w, cx| {
        weak.update(cx, |ui, cx| -> Result<()> {
            ensure!(ui.page == History && ui.index.items.is_empty());
            ui.dispatch(Act::Run(Mode::Verify), w, cx);
            ensure!(
                ui.service.waiting.len() == 1,
                "未开始离线验证 · {:?}",
                ui.notice
            );
            Ok(())
        })?
    })??;
    native_window(history, cx)?.performClose(None);
    check_background(cx)?;
    for _ in 0..80 {
        Timer::after(Duration::from_millis(250)).await;
        let done = weak.update(cx, |ui, _| {
            ui.service.active.is_none() && ui.service.waiting.is_empty()
        })?;
        if done {
            break;
        }
    }
    check_background(cx)?;
    weak.update(cx, |ui, _| -> Result<()> {
        ensure!(
            ui.service
                .check(ui.profile(), Mode::Verify)
                .is_some_and(|v| v.0),
            "后台验证失败 · {}",
            ui.service.status
        );
        ensure!(
            ui.inputs.is_empty() && ui.index.items.is_empty(),
            "后台意外加载界面"
        );
        Ok(())
    })??;
    cx.update(|cx| status::handle(status::Event::Show, cx))?;
    let restored = cx
        .update(|cx| lifecycle::window(cx))?
        .context("未恢复主窗口")?;
    native_window(restored, cx)?;
    cx.update(|cx| status::handle(status::Event::Show, cx))?;
    ensure!(cx.update(|cx| cx.windows())? == [restored], "重复创建窗口");
    restored.update(cx, |_, w, cx| {
        weak.update(cx, |ui, cx| -> Result<()> {
            ensure!(ui.page == History);
            ui.dispatch(Act::Flag("bar", false), w, cx);
            ensure!(ui.status_bar.is_none() && ui.can_quit(cx));
            Ok(())
        })?
    })?
}

// Use the actual toolbar button, then inspect and remove every queued job
// inside the same synchronous UI update, before a worker can be started.
fn temporary_launch(
    weak: &WeakEntity<Desktop>,
    handle: AnyWindowHandle,
    cx: &mut AsyncApp,
) -> Result<()> {
    use temporary::Action::*;
    let mut test = planning::WindowTest {
        ui: weak,
        handle,
        cx,
    };
    let before = test.frame(|ui, _, _| Ok(ui.settings.clone()))?;
    let disk = std::fs::read(home().join("settings.json"))?;
    test.click_at(|| {
        let buttons = row_cells("header-actions")?;
        ensure!(buttons.len() == 3);
        Ok(buttons[1].center())
    })?;
    test.frame(|ui, w, cx| {
        let draft = ui.temporary.as_ref().context("工具栏未打开临时启动")?;
        draft.check_layout()?;
        draft.set_fight("2", "8", w, cx);
        ui.dispatch(Act::Temporary(Start), w, cx);
        ensure!(
            ui.notice.as_deref().is_some_and(|n| n.contains("临期天数"))
                && ui.service.waiting.is_empty()
        );
        ui.dispatch(Act::Temporary(Clear), w, cx);
        ui.dispatch(Act::Temporary(Start), w, cx);
        ensure!(ui.notice.is_some() && ui.service.waiting.is_empty());
        ui.dispatch(Act::Temporary(Today), w, cx);
        ui.temporary.as_ref().unwrap().set_fight("2", "1", w, cx);
        ui.dispatch(Act::Temporary(Extend(1)), w, cx);
        ui.dispatch(Act::Temporary(StepAt(0)), w, cx);
        ui.dispatch(Act::Temporary(StepAt(4)), w, cx);
        ui.dispatch(Act::Temporary(After(AfterAction::CloseEmulator)), w, cx);
        ui.dispatch(Act::Temporary(After(AfterAction::Shutdown)), w, cx);
        ui.dispatch(Act::Temporary(Start), w, cx);
        ensure!(
            ui.confirm.is_some() && ui.service.waiting.is_empty(),
            "缺少临时关机确认 · {:?}",
            ui.notice
        );
        Ok(())
    })?;
    handle.update(test.cx, |_, w, cx| {
        w.refresh();
        w.draw(cx).clear();
        w.dispatch_keystroke(Keystroke::parse("escape").unwrap(), cx);
    })?;
    test.frame(|ui, w, cx| {
        ensure!(ui.confirm.is_none() && ui.temporary.is_some());
        ui.dispatch(Act::Temporary(Start), w, cx);
        ui.dispatch(Act::Confirm, w, cx);
        let Some(Job::Run(job, Mode::Temporary(saved))) = ui.service.waiting.pop_front() else {
            anyhow::bail!("未拦截临时队列 · {:?}", ui.notice);
        };
        ensure!(saved == AfterQueue::NONE && job.after_queue.label() == "关闭模拟器 → Mac 关机");
        ensure!(
            job.timers.is_empty()
                && job.tasks.len() == 5
                && job.tasks[0].kind == "Fight"
                && job.tasks[3].kind == "Mall"
                && job.tasks.iter().all(|t| t.enabled && t.days == [true; 7])
        );
        let fight = &job.tasks[0].params;
        ensure!(
            fight["medicine"] == 2
                && fight["medicine_expire_days"] == 1
                && fight["times"] == 3
                && fight["extend_medicine"] == true
        );
        ensure!(ui.page == Queue && ui.temporary.is_none() && json!(ui.settings) == json!(before));
        // Simulate a long run from the intercepted submission. No worker or
        // post-queue action is started by this fixture.
        ui.service.run =
            crate::service::execution::Execution::new(&Job::Run(job, Mode::Temporary(saved)));
        let run = ui.service.run.as_mut().unwrap();
        run.logs = (0..650)
            .map(|i| ("12-28 12:30:00".into(), format!("日志 {i}")))
            .collect();
        ensure!(!ui.follow_execution(true) && ui.page == Queue);
        ensure!(ui.follow_execution(false) && ui.page == Execution);
        Ok(())
    })?;
    test.click_at(|| Ok(row_cells("first-node")?[1].center()))?;
    test.frame(|ui, _, _| {
        let run = ui.service.run.as_mut().unwrap();
        ensure!(ui.execution.expanded == Some(run.nodes[0].task.id));
        ensure!(run.nodes[0].task.params["medicine"] == 2);
        ensure!(row_cells("first-node")?[1].size.height > px(180.));
        let logs = &ui.execution.log;
        ensure!(logs.item_count() == 650 && logs.bounds_for_item(0).is_some());
        logs.scroll_to(ListOffset {
            item_ix: 520,
            offset_in_item: px(0.),
        });
        run.logs
            .push_front(("12-28 12:30:01".into(), "新增日志".into()));
        Ok(())
    })?;
    test.frame(|ui, w, cx| {
        let logs = &ui.execution.log;
        ensure!(logs.item_count() == 651 && logs.bounds_for_item(521).is_some());
        ui.dispatch(Act::LatestLog, w, cx);
        Ok(())
    })?;
    test.frame(|ui, w, cx| {
        ensure!(ui.execution.log.bounds_for_item(0).is_some());
        ui.dispatch(Act::Page(Queue), w, cx);
        ensure!(!ui.follow_execution(false) && ui.page == Queue);
        ui.service.run = None;
        ui.dispatch(Act::Temporary(Open), w, cx);
        ui.dispatch(Act::Temporary(After(AfterAction::Sleep)), w, cx);
        Ok(())
    })?;
    handle.update(test.cx, |_, w, cx| {
        w.refresh();
        w.draw(cx).clear();
        w.dispatch_keystroke(Keystroke::parse("escape").unwrap(), cx);
    })?;
    test.frame(|ui, w, cx| {
        ensure!(
            ui.temporary.is_none()
                && ui.service.waiting.is_empty()
                && json!(ui.settings) == json!(before)
        );
        let p = ui.settings.current_mut();
        p.after_queue = AfterAction::Shutdown.into();
        let mut stock = Task::new("Stock");
        stock.enabled = true;
        stock.params = json!({"medicine":4, "extend_medicine":true, "medicine_expire_days":5,
            "plans":[{"stage":"1-7","item":"30012","target":3,"medicine":2,"stone":1}]});
        p.tasks.push(stock);
        ui.dispatch(Act::Temporary(Open), w, cx);
        ui.dispatch(Act::Temporary(NoMedicine), w, cx);
        ui.dispatch(Act::Temporary(After(AfterAction::None)), w, cx);
        ui.dispatch(Act::Temporary(Start), w, cx);
        let Some(Job::Run(job, Mode::Temporary(saved))) = ui.service.waiting.pop_front() else {
            anyhow::bail!("未拦截禁药队列 · {:?}", ui.notice);
        };
        ensure!(saved.power() && job.after_queue == AfterQueue::NONE && ui.confirm.is_none());
        let plan = &job.tasks.last().unwrap().params;
        ensure!(
            plan["medicine"] == 0
                && plan["medicine_expire_days"] == 0
                && plan["extend_medicine"] == false
                && plan["plans"][0]["medicine"] == 0
                && plan["plans"][0]["stone"] == 1
        );
        ensure!(std::fs::read(home().join("settings.json"))? == disk);
        ui.use_profiles(before);
        Ok(())
    })
}
