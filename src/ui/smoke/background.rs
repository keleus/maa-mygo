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
    reopened.update(cx, |_, w, cx| {
        w.dispatch_keystroke(Keystroke::parse("cmd-w").unwrap(), cx);
    })?;
    check_background(cx)?;
    ensure!(draft.upgrade().is_none(), "已取消的草稿输入框仍驻留");

    // Synchronously intercept the queued run before the next service tick.
    // No game or device is contacted. The fake active job also tests Stop.
    cx.update(|cx| -> Result<()> {
        status::handle(status::Event::Run, cx);
        weak.update(cx, |ui, _| -> Result<()> {
            let Some(Job::Run(profile, Mode::Run)) = ui.service.waiting.pop_front() else {
                anyhow::bail!("后台未将当前配置加入队列")
            };
            ensure!(profile.id == ui.profile().id && profile.run_limit_minutes == 17);
            ui.service.active = Some(Job::Run(profile, Mode::Run));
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
        ensure!(
            ui.notice
                .as_deref()
                .is_some_and(|s| s.contains("退出 MaaMac"))
        );
        ensure!(ui.can_quit(cx), "再次确认退出无效");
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
