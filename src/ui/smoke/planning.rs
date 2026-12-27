//! Drive the profile dialog, queue picker and per-time task selection in a
//! hidden GPUI window. No timers are enabled and no jobs should be enqueued.
use super::*;

struct WindowTest<'a> {
    ui: &'a WeakEntity<Desktop>,
    handle: AnyWindowHandle,
    cx: &'a mut AsyncApp,
}

impl WindowTest<'_> {
    fn frame<T>(
        &mut self,
        f: impl FnOnce(&mut Desktop, &mut Window, &mut Context<Desktop>) -> Result<T>,
    ) -> Result<T> {
        self.handle.update(self.cx, |_, w, cx| {
            let native = test_view(w)?.window().context("找不到测试窗口")?;
            ensure!(!native.isVisible() && !native.isKeyWindow());
            w.refresh();
            w.draw(cx).clear();
            self.ui.update(cx, |ui, cx| {
                ensure!(ui.service.waiting.is_empty() && ui.service.active.is_none());
                ensure!(
                    ui.settings
                        .profiles
                        .iter()
                        .flat_map(|p| &p.timers)
                        .all(|t| !t.enabled)
                );
                f(ui, w, cx)
            })?
        })?
    }

    fn click(&mut self, act: Act) -> Result<()> {
        self.frame(|ui, w, cx| {
            ui.dispatch(act.clone(), w, cx);
            ensure!(ui.notice.is_none(), "{act:?} · {:?}", ui.notice);
            Ok(())
        })
    }

    async fn key(&mut self, key: impl Action) -> Result<()> {
        self.frame(|_, w, cx| {
            w.dispatch_action(Box::new(key), cx);
            Ok(())
        })?;
        Timer::after(Duration::from_millis(60)).await;
        Ok(())
    }

    async fn check_columns(&mut self, width: f32, height: f32) -> Result<()> {
        self.handle
            .update(self.cx, |_, w, _| w.resize(size(px(width), px(height))))?;
        Timer::after(Duration::from_millis(120)).await;
        self.frame(|ui, w, _| {
            ensure!(w.viewport_size() == size(px(width), px(height)));
            let visible = ui.queue_scroll.bounds();
            for (index, left, right) in [
                (1, "StartUp", "Fight"),
                (2, "Recruit", "Infrast"),
                (3, "Mall", "Award"),
                (4, "SwitchTheme", "CloseDown"),
            ] {
                let row = reorder::observed("", index).context("未绘制任务队列")?;
                let a = add_task::tile(left)?;
                let b = add_task::tile(right)?;
                // With an odd number of physical pixels, one column must
                // receive the remaining pixel. The row edges must coincide.
                ensure!(
                    (a.size.width - b.size.width).abs() <= px(1. / w.scale_factor())
                        && a.size.height == b.size.height
                        && a.top() == b.top()
                        && a.right() < b.left()
                        && a.top() == row.top()
                        && a.bottom() == row.bottom()
                        && row.bottom() <= visible.bottom(),
                    "左右卡片未对齐 · {width} × {height} · {row:?} · {a:?} · {b:?}"
                );
            }
            Ok(())
        })
    }

    fn click_at(&mut self, locate: impl FnOnce() -> Result<Point<Pixels>>) -> Result<()> {
        use objc2_app_kit::NSEventType;
        let (view, height) = self.handle.update(self.cx, |_, w, cx| {
            w.refresh();
            w.draw(cx).clear();
            (test_view(w), w.viewport_size().height)
        })?;
        let view = view?;
        let at = locate()?;
        mouse_event(&view, height, NSEventType::LeftMouseDown, at)?;
        mouse_event(&view, height, NSEventType::LeftMouseUp, at)
    }
}

pub(super) async fn run(
    weak: &WeakEntity<Desktop>,
    handle: AnyWindowHandle,
    cx: &mut AsyncApp,
) -> Result<()> {
    ensure!(model::background_test());
    let mut test = WindowTest {
        ui: weak,
        handle,
        cx,
    };
    let initial = test.frame(|ui, w, cx| {
        if ui.settings.onboarding != Step::Complete {
            ui.dispatch(Act::SkipGuide, w, cx);
        }
        Ok(ui.settings.clone())
    })?;
    test.click(Act::Page(Queue))?;
    test.click(Act::ChooseTask)?;
    test.check_columns(960., 620.).await?;
    test.check_columns(1160., 774.).await?;
    test.click(Act::ChooseTask)?;
    drag(weak, handle, test.cx, "", 1, 3, DropAt::Escape).await?;
    // Move the enabled Fight card past the disabled Mall card and back.
    // The full task records, including each switch value, must follow the cards.
    ensure!(initial.current().tasks[1].enabled && !initial.current().tasks[4].enabled);
    drag(weak, handle, test.cx, "", 1, 4, DropAt::Target).await?;
    // A click on the displaced switch must now edit Mall at its new index.
    for enabled in [true, false] {
        test.click_at(|| {
            let card = reorder::observed("", 3).context("未找到换位后的信用收支卡片")?;
            Ok(point(card.right() - px(27.), card.center().y))
        })?;
        test.frame(|ui, _, _| {
            let tasks = &ui.profile().tasks;
            ensure!(tasks[3].id == initial.current().tasks[4].id && tasks[3].enabled == enabled);
            ensure!(tasks[4].id == initial.current().tasks[1].id && tasks[4].enabled);
            Ok(())
        })?;
        Timer::after(Duration::from_millis(180)).await;
    }
    drag(weak, handle, test.cx, "", 4, 1, DropAt::Target).await?;
    test.cx.update(|cx| cx.dispatch_action(&menu::NewProfile))?;
    test.frame(|ui, _, _| {
        ensure!(ui.profile_draft.is_some(), "新建配置菜单未打开选择框");
        Ok(())
    })?;
    test.key(Escape).await?;
    test.frame(|ui, _, _| {
        ensure!(ui.profile_draft.is_none() && json!(ui.settings) == json!(initial));
        Ok(())
    })?;
    test.click(Act::NewProfile)?;
    test.frame(|ui, w, cx| {
        let input = &ui.profile_draft.as_ref().unwrap().name;
        input.update(cx, |s, cx| {
            s.set_value(initial.current().name.clone(), w, cx)
        });
        Ok(())
    })?;
    test.key(Enter { secondary: false }).await?;
    test.frame(|ui, w, cx| {
        ensure!(
            ui.notice.as_deref().is_some_and(|s| s.contains("同名")),
            "没有提示同名配置"
        );
        ensure!(json!(Settings::load(&home())?) == json!(initial));
        let input = &ui.profile_draft.as_ref().unwrap().name;
        input.update(cx, |s, cx| s.set_value("  三班  ", w, cx));
        Ok(())
    })?;
    test.key(Enter { secondary: false }).await?;
    test.frame(|ui, w, cx| {
        let p = ui.profile();
        ensure!(ui.page == Queue && p.name == "三班" && p.tasks.is_empty() && p.timers.is_empty());
        let search = &ui
            .inputs
            .get("aux-task-search")
            .context("空队列未提供添加面板")?
            .0;
        search.update(cx, |s, cx| {
            s.focus(w, cx);
            s.set_value("FiGhT", w, cx);
        });
        Ok(())
    })?;
    test.key(Enter { secondary: false }).await?;
    test.frame(|ui, _, _| {
        let t = ui.task().context("未按搜索结果添加任务")?;
        ensure!(
            t.kind == "Fight"
                && !t.enabled
                && t.params.get("stage").is_none()
                && t.params["series"] == 0
                && t.params.get("times").is_none()
                && !ui.inputs.contains_key("aux-task-search")
        );
        Ok(())
    })?;
    test.click(Act::ChooseTask)?;
    test.frame(|ui, w, cx| {
        ui.inputs["aux-task-search"]
            .0
            .update(cx, |s, cx| s.focus(w, cx));
        Ok(())
    })?;
    test.key(Escape).await?;
    test.frame(|ui, _, _| {
        ensure!(!ui.adding_task && ui.profile().tasks.len() == 1);
        Ok(())
    })?;
    test.click(Act::ChooseTask)?;
    test.click_at(|| Ok(add_task::tile("Infrast")?.center()))?;
    let base = test.frame(|ui, _, _| {
        let task = ui.task().context("未选中新任务")?;
        ensure!(ui.inspector_tab == 1 && !task.enabled && task.params["facility"] == json!([]));
        Ok(task.id)
    })?;
    test.click(Act::Edit(Edit::Toggle("facility", json!("Trade"))))?;
    test.click(Act::Toggle(1))?;
    test.click(Act::Toggle(0))?;
    test.click(Act::Page(Timers))?;
    for _ in 0..3 {
        test.click(Act::Timer)?;
    }
    test.click(Act::TimerTasks(1))?;
    test.click(Act::TimerTask(base))?;
    test.key(Escape).await?;
    test.frame(|ui, _, _| {
        ensure!(ui.timer_tasks.is_none() && ui.profile().timers[1].task_ids.is_none());
        Ok(())
    })?;
    test.click(Act::TimerTasks(1))?;
    test.click(Act::TimerTask(base))?;
    test.click(Act::TimerTask(base))?;
    test.key(Enter { secondary: false }).await?;
    test.frame(|ui, _, _| {
        ensure!(
            ui.timer_tasks.is_some() && ui.notice.is_some(),
            "不应把空选择保存为全部任务"
        );
        ensure!(
            Settings::load(&home())?.current().timers[1]
                .task_ids
                .is_none()
        );
        Ok(())
    })?;
    test.click(Act::TimerTask(base))?;
    test.key(Enter { secondary: false }).await?;
    let stored = Settings::load(&home())?;
    let timers = &stored.current().timers;
    ensure!(
        timers.iter().map(|t| t.time.as_str()).collect::<Vec<_>>() == ["08:00", "12:00", "18:00"]
    );
    ensure!(timers[0].task_ids.is_none() && timers[2].task_ids.is_none());
    ensure!(timers[1].task_ids == Some([base].into()));
    test.click(Act::Page(Queue))?;
    drag(weak, handle, test.cx, "", 1, 0, DropAt::Target).await?;
    test.click(Act::Duplicate)?;
    test.click(Act::NewProfile)?;
    test.click(Act::ProfileSource(profile::Source::Current))?;
    test.click(Act::Save)?;
    test.frame(|ui, _, _| {
        let p = ui.profile();
        ensure!(p.name == "三班 副本" && p.tasks[0].id != base && p.tasks.len() == 3);
        ensure!(
            p.timers[1].task_ids == Some([p.tasks[0].id].into()),
            "复制后指定的任务错误"
        );
        ensure!(
            timer_tasks::summary(p, &p.timers[1]) == "指定任务 · 01 基建换班",
            "同名任务应能按队列位置区分"
        );
        Ok(())
    })?;
    test.click(Act::Page(Timers))?;
    test.click(Act::TimerTasks(1))?;
    test.click(Act::AllTasks)?;
    test.click(Act::Save)?;
    test.frame(|ui, _, _| {
        ensure!(ui.profile().timers[1].task_ids.is_none());
        ensure!(ui.settings.profiles[1].timers[1].task_ids == Some([base].into()));
        Ok(())
    })?;
    test.click(Act::Page(Queue))?;
    test.click(Act::Select(0))?;
    test.click(Act::Reset)?;
    test.click(Act::Reset)?;
    test.frame(|ui, _, _| {
        let task = &ui.profile().tasks[0];
        ensure!(!task.enabled && task.params["facility"] == json!([]));
        let original = &ui.settings.profiles[1].tasks[0];
        ensure!(original.enabled && original.params["facility"] == json!(["Trade"]));
        Ok(())
    })?;
    // Return only this isolated fixture to its starting state for other suites.
    test.click(Act::Delete)?;
    test.click(Act::Delete)?;
    test.click(Act::Profile(1))?;
    test.click(Act::Delete)?;
    test.click(Act::Delete)?;
    test.click(Act::Page(Queue))?;
    test.click(Act::Select(1))?;
    ensure!(json!(Settings::load(&home())?) == json!(initial));
    Ok(())
}
