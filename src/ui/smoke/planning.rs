//! Drive the profile dialog, queue picker and per-time task selection in a
//! hidden GPUI window. No timers are enabled and no jobs should be enqueued.
use super::*;

pub(super) struct WindowTest<'a> {
    pub(super) ui: &'a WeakEntity<Desktop>,
    pub(super) handle: AnyWindowHandle,
    pub(super) cx: &'a mut AsyncApp,
}

impl WindowTest<'_> {
    pub(super) fn frame<T>(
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

    pub(super) fn click(&mut self, act: Act) -> Result<()> {
        self.frame(|ui, w, cx| {
            ui.dispatch(act.clone(), w, cx);
            ensure!(ui.notice.is_none(), "{act:?} · {:?}", ui.notice);
            Ok(())
        })
    }

    pub(super) async fn key(&mut self, key: impl Action) -> Result<()> {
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

    pub(super) fn click_at(
        &mut self,
        locate: impl FnOnce() -> Result<Point<Pixels>>,
    ) -> Result<()> {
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

    fn right_click(&mut self, index: usize) -> Result<()> {
        use objc2_app_kit::NSEventType;
        let (view, height, at) = self.frame(|ui, w, _| {
            let at = reorder::observed("", index)
                .context("未画出任务卡片")?
                .center();
            ensure!(
                ui.queue_scroll.bounds().contains(&at),
                "目标卡片超出可见区域 · {at:?}"
            );
            Ok((test_view(w)?, w.viewport_size().height, at))
        })?;
        mouse_event(&view, height, NSEventType::RightMouseDown, at)?;
        mouse_event(&view, height, NSEventType::RightMouseUp, at)?;
        self.frame(|ui, _, _| {
            let menu = ui.queue_menu.as_ref().with_context(|| {
                format!(
                    "右键未打开任务菜单 · {index} · {at:?} · {} · {:?}",
                    ui.selected, ui.notice
                )
            })?;
            ensure!(menu.task == Some(ui.profile().tasks[index].id) && ui.dragging.is_none());
            Ok(())
        })
    }

    fn stroke(&mut self, key: &str) -> Result<()> {
        self.handle.update(self.cx, |_, w, cx| {
            w.refresh();
            w.draw(cx).clear();
            w.dispatch_keystroke(Keystroke::parse(key).unwrap(), cx);
        })
    }

    // Count selectable items from the top (positive) or bottom (negative).
    fn task_command(&mut self, index: usize, position: i32) -> Result<()> {
        self.right_click(index)?;
        for _ in 0..position.unsigned_abs() {
            self.stroke(if position > 0 { "down" } else { "up" })?;
        }
        self.stroke("enter")
    }

    async fn check_task_details(&mut self) -> Result<()> {
        self.click(Act::Select(2))?;
        let initial = self.frame(|ui, _, _| {
            ensure!(ui.task().is_some_and(|t| t.kind == "Recruit"));
            Ok(json!(ui.settings))
        })?;
        let mut button = None;
        for tab in 0..5 {
            self.click(Act::InspectorTab(tab))?;
            self.frame(|ui, _, _| {
                let scroll = &ui.inspector_scroll;
                ensure!(
                    scroll.bounds_for_item(0).is_some()
                        && scroll.bounds_for_item(1).is_none()
                        && !ui.inputs.contains_key("alias"),
                    "公开招募标签 {tab} 重复显示任务设置"
                );
                let cells = row_cells("task-footer")?;
                ensure!(
                    cells.len() == 5
                        && cells.windows(2).all(|c| c[0].right() <= c[1].left())
                        && cells[4].right() <= scroll.bounds().right()
                        && cells[2].top() >= scroll.bounds().bottom()
                        && *button.get_or_insert(cells[2]) == cells[2],
                    "任务底栏溢出或位置变化 · {cells:?}"
                );
                Ok(())
            })?;
        }
        self.click_at(|| Ok(row_cells("task-footer")?[2].center()))?;
        self.frame(|ui, w, cx| {
            let draft = ui
                .confirm
                .as_ref()
                .and_then(|d| d.task.as_ref())
                .context("底栏未打开别名与周计划")?;
            ensure!(draft.id == ui.profile().tasks[2].id && draft.days == [true; 7]);
            draft
                .name
                .update(cx, |s, cx| s.set_value("未保存的别名", w, cx));
            Ok(())
        })?;
        self.click_at(|| Ok(row_cells("task-days")?[6].center()))?;
        self.frame(|ui, _, _| {
            ensure!(
                ui.confirm
                    .as_ref()
                    .and_then(|d| d.task.as_ref())
                    .is_some_and(|t| !t.days[6])
            );
            ensure!(json!(ui.settings) == initial && json!(Settings::load(&home())?) == initial);
            Ok(())
        })?;
        self.stroke("escape")?;
        self.frame(|ui, _, _| {
            ensure!(ui.confirm.is_none() && ui.inspector_tab == 4 && json!(ui.settings) == initial);
            Ok(())
        })?;
        self.click(Act::Select(1))?;
        self.task_command(2, 4)?;
        self.frame(|ui, w, cx| {
            let draft = ui
                .confirm
                .as_ref()
                .and_then(|d| d.task.as_ref())
                .context("右键未打开别名与周计划")?;
            ensure!(draft.id == ui.profile().tasks[2].id && draft.name.read(cx).value().is_empty());
            draft
                .name
                .update(cx, |s, cx| s.set_value("  周一招募  ", w, cx));
            Ok(())
        })?;
        for day in 0..7 {
            self.click_at(|| Ok(row_cells("task-days")?[day].center()))?;
        }
        self.key(Enter { secondary: false }).await?;
        self.frame(|ui, _, _| {
            ensure!(
                ui.confirm.is_some() && ui.notice.as_deref().is_some_and(|s| s.contains("至少"))
            );
            ensure!(json!(Settings::load(&home())?) == initial);
            Ok(())
        })?;
        self.click_at(|| Ok(row_cells("task-days")?[0].center()))?;
        self.key(menu::Save).await?;
        self.frame(|ui, _, _| {
            let saved = Settings::load(&home())?;
            let task = &saved.current().tasks[2];
            ensure!(ui.confirm.is_none() && task.name == "周一招募");
            ensure!(task.days == [true, false, false, false, false, false, false]);
            ensure!(json!(saved) == json!(ui.settings));
            Ok(())
        })?;
        // The same entry is available for the raw editor. Blank restores
        // the default task name, keeping the rest of the queue untouched.
        self.click(Act::Raw)?;
        let original = self.frame(|ui, w, cx| {
            let before = ui.text_value("raw", cx);
            let mut params = ui.task().unwrap().params.clone();
            params["times"] = json!(2);
            ui.inputs["raw"]
                .0
                .update(cx, |s, cx| s.set_value(params.to_string(), w, cx));
            Ok(before)
        })?;
        self.click_at(|| Ok(row_cells("task-footer")?[2].center()))?;
        self.frame(|ui, w, cx| {
            ensure!(Settings::load(&home())?.current().tasks[2].params["times"] == 2);
            let draft = ui
                .confirm
                .as_ref()
                .and_then(|d| d.task.as_ref())
                .context("JSON 模式未打开别名与周计划")?;
            ensure!(draft.name.read(cx).value() == "周一招募" && draft.days[0]);
            draft.name.update(cx, |s, cx| s.set_value("", w, cx));
            Ok(())
        })?;
        for day in 1..7 {
            self.click(Act::TaskDay(day))?;
        }
        self.click(Act::Confirm)?;
        self.frame(|ui, w, cx| {
            ensure!(ui.raw && ui.task().unwrap().params["times"] == 2);
            ui.inputs["raw"]
                .0
                .update(cx, |s, cx| s.set_value(original, w, cx));
            Ok(())
        })?;
        self.click(Act::Save)?;
        self.frame(|ui, _, _| {
            ensure!(
                ui.raw
                    && json!(ui.settings) == initial
                    && json!(Settings::load(&home())?) == initial
            );
            Ok(())
        })?;
        self.click(Act::Select(1))?;
        self.click(Act::ChooseTask)
    }

    async fn timer_layout(&mut self, width: f32, height: f32) -> Result<()> {
        self.handle
            .update(self.cx, |_, w, _| w.resize(size(px(width), px(height))))?;
        Timer::after(Duration::from_millis(120)).await;
        self.frame(|ui, w, _| {
            ensure!(w.viewport_size() == size(px(width), px(height)));
            let viewport = ui.timers_scroll.bounds();
            for i in 0..3 {
                let row = reorder::observed(timers::LIST, i).context("未显示定时")?;
                let cells = timers::cells(i)?;
                ensure!(row.size.height <= px(62.) && viewport.contains(&row.center()));
                ensure!(
                    cells.len() == if width < 1120. { 8 } else { 9 }
                        && cells
                            .windows(2)
                            .all(|pair| pair[0].right() <= pair[1].left())
                        && cells
                            .iter()
                            .all(|cell| cell.top() >= row.top() && cell.bottom() <= row.bottom())
                        && cells[6].size.width >= px(160.)
                        && cells.last().unwrap().right() <= row.right(),
                    "定时控件溢出或挤压 · {width} × {height} · {row:?} · {cells:?}"
                );
            }
            Ok(())
        })
    }

    fn scroll_timers(&mut self) -> Result<()> {
        use objc2_app_kit::NSEventType;
        let original = self.frame(|ui, _, _| {
            let p = ui.settings.current_mut();
            p.timers
                .extend((0..9).map(|hour| model::Timer::new(&format!("{hour:02}:30"))));
            let id = p.timers[0].id;
            ui.settings.save(&home())?;
            ui.reset_fields();
            Ok(id)
        })?;
        // Hold the pointer at the edge until the first/last timer is fully
        // visible. Don't scroll past the list into the settings below it.
        for (from, to) in [(0, 11), (11, 0)] {
            let (view, height, viewport) = self.frame(|ui, w, _| {
                Ok((
                    test_view(w)?,
                    w.viewport_size().height,
                    ui.timers_scroll.bounds(),
                ))
            })?;
            let grab = timers::cells(from)?[0].center();
            ensure!(
                viewport.contains(&grab),
                "拖拽把手不可见 · {grab:?} · {viewport:?}"
            );
            let edge = point(
                grab.x,
                if from == 0 {
                    viewport.bottom() - px(6.)
                } else {
                    viewport.top() + px(6.)
                },
            );
            mouse_event(&view, height, NSEventType::LeftMouseDown, grab)?;
            mouse_event(&view, height, NSEventType::LeftMouseDragged, edge)?;
            for _ in 0..100 {
                self.handle.update(self.cx, |_, w, cx| {
                    w.refresh();
                    w.draw(cx).clear();
                })?;
            }
            mouse_event(&view, height, NSEventType::LeftMouseUp, edge)?;
            self.frame(|ui, _, _| {
                let rows = &ui.profile().timers;
                ensure!(
                    rows[to].id == original
                        && json!(rows) == json!(Settings::load(&home())?.current().timers),
                    "滚动后定时未到达目标位置 · {from} → {to} · {:?} · {:?}",
                    ui.timers_scroll.offset(),
                    ui.notice
                );
                Ok(())
            })?;
        }
        Ok(())
    }

    async fn check_timer_rows(&mut self) -> Result<()> {
        let saved = self.frame(|ui, w, cx| {
            let saved = ui.settings.clone();
            for (i, time) in ["09:00", "21:00", "15:00"].iter().enumerate() {
                ui.inputs[&format!("timer-{i}")]
                    .0
                    .update(cx, |s, cx| s.set_value(*time, w, cx));
            }
            Ok(saved)
        })?;
        self.click(Act::Save)?;
        self.timer_layout(1120., 700.).await?;
        self.timer_layout(1160., 774.).await?;
        self.click_at(|| {
            let days = timers::cells(1)?[3];
            Ok(point(days.left() + px(13.), days.center().y))
        })?;
        self.click_at(|| Ok(timers::cells(1)?[4].center()))?;
        let marked = self.frame(|ui, _, _| {
            let t = &mut ui.settings.current_mut().timers[1];
            ensure!(!t.days[0] && t.once && t.task_ids.is_some());
            t.last = chrono::NaiveDate::from_ymd_opt(2025, 5, 19);
            ui.settings.save(&home())?;
            Ok(json!(ui.profile().timers[1]))
        })?;
        for drop_at in [DropAt::Escape, DropAt::Outside, DropAt::Target] {
            drag(self.ui, self.handle, self.cx, timers::LIST, 1, 0, drop_at).await?;
        }
        ensure!(json!(Settings::load(&home())?.current().timers[0]) == marked);
        self.click_at(|| Ok(timers::cells(0)?[6].center()))?;
        self.frame(|ui, _, _| {
            ensure!(ui.timer_tasks.is_some());
            Ok(())
        })?;
        self.stroke("escape")?;
        self.click_at(|| Ok(timers::cells(0)?.last().unwrap().center()))?;
        self.frame(|ui, _, _| {
            ensure!(
                ui.confirm
                    .as_ref()
                    .is_some_and(|d| d.action == Act::RemoveTimer(0))
            );
            Ok(())
        })?;
        self.stroke("escape")?;
        self.timer_layout(960., 620.).await?;
        self.frame(|ui, w, cx| {
            ui.inputs["timer-1"]
                .0
                .update(cx, |s, cx| s.set_value("25:72", w, cx));
            Ok(())
        })?;
        drag(
            self.ui,
            self.handle,
            self.cx,
            timers::LIST,
            0,
            2,
            DropAt::Rejected,
        )
        .await?;
        self.frame(|ui, _, cx| {
            ensure!(ui.notice.is_some() && ui.dirty && ui.text_value("timer-1", cx) == "25:72");
            ensure!(json!(Settings::load(&home())?.current().timers[0]) == marked);
            Ok(())
        })?;
        self.click(Act::Discard)?;
        drag(
            self.ui,
            self.handle,
            self.cx,
            timers::LIST,
            0,
            1,
            DropAt::Target,
        )
        .await?;
        self.click(Act::SortTimers)?;
        self.frame(|ui, w, cx| {
            let list = &ui.profile().timers;
            ensure!(list[0].time == "09:00" && list[1].time == "15:00" && json!(list[2]) == marked);
            // A pending time must be saved to its original row before moving.
            ui.inputs["timer-2"]
                .0
                .update(cx, |s, cx| s.set_value("15:00", w, cx));
            Ok(())
        })?;
        self.click(Act::MoveTimer(2, 1))?;
        self.click(Act::SortTimers)?;
        self.frame(|ui, _, cx| {
            let disk = Settings::load(&home())?;
            let list = &disk.current().timers;
            ensure!(list[1].time == "15:00" && list[1].last.is_none() && list[1].once);
            ensure!(
                list[2].time == "15:00" && !list[2].once && ui.text_value("timer-1", cx) == "15:00"
            );
            Ok(())
        })?;
        self.scroll_timers()?;
        self.frame(|ui, _, _| {
            saved.save(&home())?;
            ui.use_profiles(saved);
            Ok(())
        })?;
        self.timer_layout(1160., 774.).await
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
    test.click(Act::Temporary(temporary::Action::Open))?;
    test.frame(|ui, _, _| {
        ui.temporary
            .as_ref()
            .context("临时启动未打开")?
            .check_layout()
    })?;
    test.stroke("escape")?;
    let compact = test.frame(|ui, _, _| {
        ensure!(ui.temporary.is_none() && json!(ui.settings) == json!(initial));
        Ok(ui.queue_scroll.bounds())
    })?;
    test.click_at(|| Ok(compact.bottom_right() + point(px(-50.), px(26.))))?;
    test.frame(|ui, _, _| {
        ensure!(
            ui.queue_menu
                .as_ref()
                .is_some_and(|menu| menu.task.is_none()),
            "未打开完成后菜单"
        );
        Ok(())
    })?;
    // Select several actions without reopening the menu. Power choices
    // replace one another and clicking a checked action clears only that row.
    let mut expected = AfterQueue::NONE;
    for (moves, action) in [
        (2, AfterAction::CloseGame),
        (3, AfterAction::CloseEmulator),
        (5, AfterAction::Shutdown),
        (4, AfterAction::Sleep),
        (2, AfterAction::CloseGame),
        (1, AfterAction::None),
    ] {
        for _ in 0..moves {
            test.stroke("down")?;
        }
        test.stroke("enter")?;
        expected = expected.toggled(action);
        test.frame(|ui, _, _| {
            ensure!(ui.queue_scroll.bounds() == compact);
            ensure!(
                ui.queue_menu.is_some() == (action != AfterAction::None),
                "完成后菜单状态不符 · {action:?}"
            );
            ensure!(
                Settings::load(&home())?.current().after_queue == expected,
                "未保存完成后选项 · {action:?} · {:?}",
                ui.notice
            );
            Ok(())
        })?;
    }
    test.check_task_details().await?;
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
    test.right_click(0)?;
    test.stroke("escape")?;
    test.frame(|ui, _, _| {
        ensure!(
            ui.queue_menu.is_none() && ui.selected == 1 && json!(ui.settings) == json!(initial)
        );
        Ok(())
    })?;
    // A command on another card must not lose an invalid draft or affect
    // either the selected card or the intended target.
    test.frame(|ui, w, cx| {
        ui.inputs["task-times"]
            .0
            .update(cx, |s, cx| s.set_value("bad", w, cx));
        Ok(())
    })?;
    test.task_command(0, 5)?; // Duplicate
    test.frame(|ui, _, cx| {
        ensure!(ui.selected == 1 && ui.dirty && ui.notice.is_some());
        ensure!(ui.text_value("task-times", cx) == "bad" && json!(ui.settings) == json!(initial));
        Ok(())
    })?;
    test.click(Act::Discard)?;
    // The third menu item toggles a different card, without dragging it.
    for enabled in [false, true] {
        test.task_command(0, 3)?;
        test.frame(|ui, _, _| {
            ensure!(
                ui.queue_menu.is_none()
                    && ui.selected == 0
                    && ui.profile().tasks[0].enabled == enabled,
                "右键启停操作未应用到正确卡片 · {:?}",
                ui.notice
            );
            Ok(())
        })?;
    }
    let bounds = test.frame(|ui, _, _| Ok(ui.queue_scroll.bounds()))?;
    test.task_command(1, -1)?; // Delete
    test.frame(|ui, _, _| {
        ensure!(ui.confirm.as_ref().is_some_and(|d| d.action == Act::Remove));
        Ok(())
    })?;
    test.click_at(|| {
        let card = reorder::observed("", 0).context("未找到第一张卡片")?;
        Ok(point(card.right() - px(27.), card.center().y))
    })?;
    test.click(Act::Remove)?;
    test.click(Act::Page(History))?;
    test.key(menu::Save).await?;
    test.frame(|ui, _, _| {
        ensure!(ui.confirm.as_ref().is_some_and(|d| d.action == Act::Remove));
        ensure!(ui.page == Queue && ui.selected == 1 && ui.queue_scroll.bounds() == bounds);
        ensure!(json!(ui.settings) == json!(initial));
        Ok(())
    })?;
    test.stroke("escape")?;
    test.frame(|ui, _, _| {
        ensure!(ui.confirm.is_none() && json!(Settings::load(&home())?) == json!(initial));
        Ok(())
    })?;
    test.task_command(1, 8)?; // Move to top
    test.frame(|ui, _, _| {
        ensure!(ui.selected == 0 && ui.profile().tasks[0].id == initial.current().tasks[1].id);
        Ok(())
    })?;
    test.task_command(0, 6)?; // Move down (Move up is disabled at the top)
    test.frame(|ui, _, _| {
        ensure!(ui.selected == 1 && json!(ui.settings) == json!(initial));
        Ok(())
    })?;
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
    // Switch from the header with the native keyboard. Invalid edits must
    // stay on their original card, valid edits must survive the round trip.
    test.frame(|ui, w, cx| {
        ui.inputs["task-times"]
            .0
            .update(cx, |s, cx| s.set_value("bad", w, cx));
        Ok(())
    })?;
    test.click(Act::Expand(dropdown::PROFILES))?;
    test.stroke("up")?;
    test.stroke("enter")?;
    test.frame(|ui, _, cx| {
        ensure!(
            ui.notice.is_some()
                && ui.settings.selected == 1
                && ui.text_value("task-times", cx) == "bad"
        );
        Ok(())
    })?;
    test.click(Act::Discard)?;
    test.frame(|ui, w, cx| {
        ui.inputs["task-times"]
            .0
            .update(cx, |s, cx| s.set_value("4", w, cx));
        Ok(())
    })?;
    test.click(Act::Expand(dropdown::PROFILES))?;
    test.stroke("up")?;
    test.stroke("enter")?;
    ensure!(Settings::load(&home())?.selected == 0);
    test.click(Act::Expand(dropdown::PROFILES))?;
    test.stroke("down")?;
    test.stroke("enter")?;
    test.frame(|ui, _, _| {
        ensure!(ui.settings.selected == 1 && ui.profile().tasks[0].params["times"] == 4);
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
    test.click(Act::AfterQueue(AfterAction::CloseEmulator))?;
    test.click(Act::AfterQueue(AfterAction::Shutdown))?;
    test.click(Act::Page(Timers))?;
    test.click(Act::Flag("scheduled-power", true))?;
    test.frame(|ui, _, _| {
        ensure!(
            ui.confirm.is_some()
                && ui.profile().scheduled_after() == AfterAction::CloseEmulator.into()
        );
        Ok(())
    })?;
    test.stroke("escape")?;
    ensure!(!Settings::load(&home())?.current().scheduled_power);
    test.click(Act::Flag("scheduled-power", true))?;
    test.click(Act::Confirm)?;
    ensure!(
        Settings::load(&home())?
            .current()
            .scheduled_after()
            .contains(AfterAction::Shutdown)
    );
    test.click(Act::Page(Queue))?;
    test.click(Act::AfterQueue(AfterAction::Sleep))?;
    ensure!(!Settings::load(&home())?.current().scheduled_power);
    test.click(Act::AfterQueue(AfterAction::None))?;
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
    test.check_timer_rows().await?;
    test.click(Act::Page(Queue))?;
    drag(weak, handle, test.cx, "", 1, 0, DropAt::Target).await?;
    test.task_command(0, 5)?; // Duplicate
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
    test.click(Act::RemoveTimer(0))?;
    test.stroke("escape")?;
    test.frame(|ui, _, _| {
        ensure!(ui.confirm.is_none() && ui.profile().timers.len() == 3);
        Ok(())
    })?;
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
    test.task_command(0, 4)?; // Alias and weekly schedule
    test.frame(|ui, w, cx| {
        let name = ui
            .confirm
            .as_ref()
            .and_then(|d| d.task.as_ref().map(|draft| &draft.name))
            .context("未显示任务别名")?;
        name.update(cx, |s, cx| s.set_value("  早班  ", w, cx));
        Ok(())
    })?;
    test.key(Enter { secondary: false }).await?;
    ensure!(Settings::load(&home())?.current().tasks[0].name == "早班");
    test.click(Act::Reset)?;
    test.stroke("enter")?;
    let inspector = test.frame(|ui, _, _| {
        let task = &ui.profile().tasks[0];
        ensure!(!task.enabled && task.params["facility"] == json!([]));
        let original = &ui.settings.profiles[1].tasks[0];
        ensure!(original.enabled && original.params["facility"] == json!(["Trade"]));
        Ok(ui.inspector_scroll.bounds())
    })?;
    // Click the red × in the inspector header. It must open a modal
    // without deleting the card or shifting the layout under the pointer.
    test.click_at(|| Ok(inspector.top_right() - point(px(30.), px(29.))))?;
    test.frame(|ui, _, _| {
        ensure!(ui.confirm.as_ref().is_some_and(|d| d.action == Act::Remove));
        ensure!(ui.profile().tasks.len() == 3 && ui.inspector_scroll.bounds() == inspector);
        Ok(())
    })?;
    test.click(Act::Confirm)?;
    test.frame(|ui, _, _| {
        ensure!(ui.profile().tasks.len() == 2 && ui.task().is_some_and(|t| t.name != "早班"));
        Ok(())
    })?;
    // Return only this isolated fixture to its starting state for other suites.
    test.click(Act::Delete)?;
    test.click(Act::Confirm)?;
    test.click(Act::Profile(1))?;
    test.click(Act::Delete)?;
    test.click(Act::Confirm)?;
    test.click(Act::Page(Queue))?;
    test.click(Act::Select(1))?;
    ensure!(json!(Settings::load(&home())?) == json!(initial));
    Ok(())
}

pub(super) async fn notifications(
    weak: &WeakEntity<Desktop>,
    handle: AnyWindowHandle,
    cx: &mut AsyncApp,
) -> Result<()> {
    use PushChannel::{Bark, Webhook};
    ensure!(model::background_test());
    let mut test = WindowTest {
        ui: weak,
        handle,
        cx,
    };
    test.click(Act::SkipGuide)?;
    test.click(Act::Page(Profiles))?;
    test.frame(|ui, w, cx| {
        ensure!(!ui.profile().notify && ui.profile().push.is_empty());
        ui.dispatch(Act::TogglePush(Bark, true), w, cx);
        ensure!(ui.notice.is_some() && ui.profile().push.is_empty());
        Ok(())
    })?;
    let (base, received) = crate::push::mock::endpoint(200, r#"{"code":200}"#);
    let link = format!("{base}/localTestKey/示例?group=old");
    test.frame(|ui, w, cx| {
        for (field, value) in [
            ("push-bark", link),
            ("push-webhook", "https://example.invalid/hook".into()),
        ] {
            let (input, _) = ui.inputs.get(field).context("未显示推送地址输入框")?;
            input.update(cx, |s, cx| s.set_value(value, w, cx));
        }
        Ok(())
    })?;
    test.click(Act::TestPush(Bark))?;
    let start = std::time::Instant::now();
    loop {
        let done = test.frame(|ui, _, _| {
            ensure!(ui.profile().push.values().all(|d| !d.enabled));
            let pending = ui.push_tests.get(&Bark).context("测试发送状态丢失")?;
            if let Some(Err(error)) = &pending.result {
                anyhow::bail!("测试发送失败 · {error}");
            }
            Ok(pending.result.is_some())
        })?;
        if done {
            break;
        }
        ensure!(start.elapsed() < Duration::from_secs(10), "测试发送超时");
        Timer::after(Duration::from_millis(50)).await;
    }
    let (request, body) = received
        .join()
        .map_err(|_| anyhow::anyhow!("模拟接收端失败"))?;
    ensure!(request == "POST /push HTTP/1.1" && body["device_key"] == "localTestKey");
    ensure!(
        body["body"]
            .as_str()
            .is_some_and(|s| s.contains("测试通知"))
    );
    test.click(Act::TogglePush(Bark, true))?;
    test.click(Act::TogglePush(Webhook, true))?;
    test.click(Act::TogglePush(Webhook, false))?;
    let saved = Settings::load(&home())?;
    let p = saved.current();
    ensure!(p.push[&Bark].enabled && !p.push[&Webhook].enabled && !p.notify);
    ensure!(p.push[&Bark].target == format!("{base}/localTestKey"));
    test.click(Act::NewProfile)?;
    test.click(Act::ProfileSource(profile::Source::Current))?;
    test.click(Act::Save)?;
    test.click(Act::Page(Profiles))?;
    test.frame(|ui, _, cx| {
        ensure!(ui.push_tests.is_empty() && ui.profile().push.is_empty());
        ensure!(ui.inputs["push-bark"].0.read(cx).value().is_empty());
        Ok(())
    })?;
    test.click(Act::Profile(0))?;
    test.frame(|ui, w, cx| {
        ui.inputs["push-bark"]
            .0
            .update(cx, |s, cx| s.set_value("", w, cx));
        Ok(())
    })?;
    test.click(Act::Save)?;
    ensure!(!Settings::load(&home())?.current().push.contains_key(&Bark));
    Ok(())
}
