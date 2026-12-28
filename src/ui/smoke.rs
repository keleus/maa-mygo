//! Opt-in integration harness run by scripts/test-ui.sh with an isolated data directory.
mod background;
mod copilot;
mod history;
mod planning;
use super::*;
use gpui_component::input::{Enter, Escape, MoveDown, MoveUp};
use shift::Action as Period;
use stages::Target;

thread_local! {
    static ROWS: std::cell::RefCell<HashMap<&'static str, Vec<Bounds<Pixels>>>> = Default::default();
}

pub(super) fn observe_row(key: &'static str, row: Div) -> Div {
    row.on_children_prepainted(move |cells, _, _| {
        ROWS.with_borrow_mut(|rows| {
            rows.insert(key, cells);
        });
    })
}

fn row_cells(key: &'static str) -> Result<Vec<Bounds<Pixels>>> {
    ROWS.with_borrow(|rows| rows.get(key).cloned())
        .with_context(|| format!("未显示控件 · {key}"))
}

#[derive(Clone, Copy, PartialEq)]
enum DropAt {
    Target,
    Outside,
    Escape,
    Rejected,
}

enum Interaction {
    Planning,
    Click(Act),
    Type(&'static str, &'static str),
    ImportShift,
    PasteShift,
    ReuseShift,
    RawShift,
    LoadLegacyShift,
    ImportLegacyShift,
    TypePeriod((usize, usize, usize), &'static str),
    CheckPeriods([&'static str; 6]),
    RejectPeriod,
    Resize(f32, f32),
    CheckShiftScroll,
    Key(Box<dyn Action>),
    CheckStage(&'static str),
    CheckTool(Tool),
    MeasureInspector,
    CheckInspector,
    CheckDropdown(&'static str, serde_json::Value),
    StartScan,
    VerifyScan,
    CheckLaunch,
    Drag(&'static str, usize, usize, DropAt),
}
use Interaction::*;

pub(super) fn start(view: &Entity<Desktop>, handle: AnyWindowHandle, cx: &mut App) {
    let Ok(suite) = std::env::var("MAA_MAC_SMOKE") else {
        return;
    };
    if !home().join(".ui-test").is_file() {
        return;
    }
    let weak = view.downgrade();
    cx.spawn(async move |cx| {
        let result = match suite.as_str() {
            "background" => background::run(&weak, handle, cx).await,
            "copilot" => copilot::run(&weak, handle, cx).await,
            "daily" => history::run(&weak, handle, cx).await,
            "planning" => planning::run(&weak, handle, cx).await,
            "notifications" => planning::notifications(&weak, handle, cx).await,
            _ => run(&weak, handle, cx, suite == "recruit").await,
        };
        if let Err(error) = result {
            eprintln!("界面测试失败 · {error:#}");
            let _ = weak.update(cx, |ui, _| {
                ui.service.waiting.clear();
                ui.service.cancel();
            });
        } else if let Err(error) = std::fs::write(home().join("passed"), "ok") {
            eprintln!("无法记录测试结果 · {error}");
        } else if suite == "background" {
            // This suite ends with the menu bar disabled. Closing the last
            // window must now exit the process without a separate Quit.
            let _ = cx.update(|app| app.dispatch_action(&menu::CloseWindow));
            return;
        }
        // Leave GPUI's window and entity updates before asking AppKit to quit.
        let _ = cx.update(|app| app.quit());
    })
    .detach();
}

async fn run(
    weak: &WeakEntity<Desktop>,
    handle: AnyWindowHandle,
    cx: &mut AsyncApp,
    recruit: bool,
) -> Result<()> {
    ensure!(model::background_test(), "界面测试要求后台模式");
    let actions = if recruit {
        vec![
            Click(Act::SkipGuide),
            Click(Act::Page(Queue)),
            Click(Act::Select(2)),
            MeasureInspector,
            Click(Act::Expand("recruit_limit")),
            CheckInspector,
            Key(Box::new(Escape)),
            CheckDropdown("recruit_limit", json!(null)),
            Click(Act::Expand("recruit_limit")),
            Key(Box::new(MoveDown)),
            Key(Box::new(MoveDown)),
            Key(Box::new(Enter { secondary: false })),
            CheckDropdown("recruit_limit", json!(2)),
            Click(Act::Save),
        ]
    } else {
        crate::service::check_conflicts()?;
        vec![
            Click(Act::Guide(Step::Runtime)),
            Click(Act::Choice("core-channel", "beta")),
            Click(Act::Guide(Step::Device)),
            Click(Act::Guide(Step::Permissions)),
            Click(Act::Guide(Step::Test)),
            Click(Act::Guide(Step::Complete)),
            Click(Act::Guide(Step::Welcome)),
            Click(Act::SkipGuide),
            Planning,
            Click(Act::Page(Results)),
            CheckTool(Tool::Operators),
            CheckTool(Tool::Depot),
            CheckTool(Tool::Recruit),
            CheckTool(Tool::Video),
            Click(Act::Report(None)),
            Click(Act::Page(Queue)),
            Click(Act::Browse(Target::Primary, false)),
            Type("aux-stage-search", "ce-6"),
            Key(Box::new(Enter { secondary: false })),
            CheckStage("CE-6"),
            Click(Act::Browse(Target::Primary, false)),
            Type("aux-stage-search", "1-7"),
            Key(Box::new(Escape)),
            CheckStage("CE-6"),
            Click(Act::NewProfile),
            Click(Act::ProfileSource(profile::Source::Current)),
            Click(Act::Save),
            Click(Act::Page(Queue)),
            Click(Act::Select(1)),
            Type("task-times", "9"),
            Click(Act::Save),
            Click(Act::Browse(Target::Primary, false)),
            Type("aux-stage-search", "ls-"),
            Key(Box::new(MoveDown)),
            Key(Box::new(MoveDown)),
            Key(Box::new(MoveUp)),
            Key(Box::new(Enter { secondary: false })),
            CheckStage("LS-6"),
            Click(Act::Browse(Target::Backup, false)),
            Type("aux-stage-search", "r8-11"),
            Key(Box::new(Enter { secondary: false })),
            Drag(crate::editor::FIGHT_STAGES, 1, 0, DropAt::Target),
            CheckStage("R8-11"),
            Click(Act::Edit(Edit::Move(crate::editor::FIGHT_STAGES, 0, 1))),
            CheckStage("LS-6"),
            Click(Act::InspectorTab(2)),
            Click(Act::Material("30012".into())),
            Click(Act::TaskDetails),
            Click(Act::TaskDay(6)),
            Click(Act::Confirm),
            Drag("", 1, 3, DropAt::Outside),
            Drag("", 1, 3, DropAt::Target),
            Drag("", 3, 1, DropAt::Target),
            Click(Act::Page(Timers)),
            Click(Act::Timer),
            Click(Act::Day(1, 0)),
            Click(Act::Once(1)),
            Click(Act::Choice("policy", "interrupt")),
            Click(Act::Dismiss),
            Click(Act::Choice("policy", "skip")),
            Click(Act::Page(Device)),
            Type("address", "127.0.0.1:6610"),
            Click(Act::Preset(device::BLUESTACK)),
            StartScan,
            VerifyScan,
            Click(Act::Flag("launch-bluestacks", true)),
            Click(Act::Flag("launch-hidden", true)),
            CheckLaunch,
            Click(Act::Flag("launch-hidden", false)),
            Click(Act::Flag("bluestacks-fullscreen", false)),
            Click(Act::Choice("touch", "MacPlayTools")),
            Click(Act::Choice("client", "YoStarJP")),
            Click(Act::Page(Queue)),
            Click(Act::ChooseTask),
            Click(Act::Add("Stock")),
            Click(Act::Browse(Target::Stock, false)),
            Type("aux-stage-search", "12-17-hard"),
            Key(Box::new(Enter { secondary: false })),
            Click(Act::Material("30012".into())),
            Type("target-0", "64"),
            Type("budget-medicine-0", "2"),
            Click(Act::Save),
            Click(Act::Browse(Target::StockRow(0), false)),
            Type("aux-stage-search", "1-7"),
            Key(Box::new(Enter { secondary: false })),
            Click(Act::Browse(Target::StockRow(0), false)),
            Type("aux-stage-search", "12-17-hard"),
            Key(Box::new(Enter { secondary: false })),
            Click(Act::Page(Results)),
            Click(Act::Page(Updates)),
            Click(Act::Client),
            Click(Act::Flag("auto-client", false)),
            Click(Act::Flag("auto-client", true)),
            Click(Act::Choice("core-channel", "stable")),
            Click(Act::Choice("core-channel", "alpha")),
            Click(Act::Page(Profiles)),
            Click(Act::Flag("dark", true)),
            Click(Act::Flag("bar", true)),
            Click(Act::Profile(0)),
            Click(Act::Page(Queue)),
            Click(Act::Select(2)),
            MeasureInspector,
            Click(Act::Expand("recruit_limit")),
            CheckInspector,
            Key(Box::new(Escape)),
            CheckDropdown("recruit_limit", json!(null)),
            Click(Act::Expand("recruit_limit")),
            Key(Box::new(MoveDown)),
            Key(Box::new(MoveDown)),
            Key(Box::new(Enter { secondary: false })),
            CheckDropdown("recruit_limit", json!(2)),
            Click(Act::Edit(Edit::Toggle("select", json!(3)))),
            Click(Act::InspectorTab(1)),
            Click(Act::Edit(Edit::Toggle("first_tags", json!("先锋干员")))),
            Click(Act::InspectorTab(2)),
            Click(Act::Edit(Edit::Nested("recruitment_time", "3", json!(460)))),
            Click(Act::InspectorTab(3)),
            Click(Act::RecruitTag("高级资深干员".into())),
            Click(Act::RecruitTag("狙击干员".into())),
            Click(Act::Select(3)),
            Type("mood", "36"),
            Click(Act::Save),
            Click(Act::Expand("drones")),
            Click(Act::Edit(Edit::Set("drones", json!("Money")))),
            Click(Act::InspectorTab(1)),
            Click(Act::Edit(Edit::Toggle("facility", json!("Training")))),
            Drag("facility", 1, 0, DropAt::Target),
            Click(Act::InspectorTab(0)),
            Click(Act::Choice("mode", "#10000")),
            Click(Act::Edit(Edit::Set(
                "filename",
                json!("builtin://153_layout_3_times_a_day.json"),
            ))),
            Click(Act::Edit(Edit::Set("plan_index", json!(1)))),
            Click(Act::Flag("cycle_plan", true)),
            Click(Act::Shift(Period::Open)),
            Click(Act::Shift(Period::Add(0))),
            Click(Act::Shift(Period::Add(1))),
            Click(Act::Shift(Period::Add(2))),
            Click(Act::Shift(Period::Lock)),
            TypePeriod((0, 0, 0), "23:30"),
            CheckPeriods(["23:30", "07:29", "07:30", "15:29", "15:30", "23:29"]),
            Click(Act::Shift(Period::Offset(60))),
            CheckPeriods(["00:30", "08:29", "08:30", "16:29", "16:30", "00:29"]),
            Click(Act::Save),
            Click(Act::Flag("plan_by_time", true)),
            ImportShift,
            PasteShift,
            Click(Act::Edit(Edit::Set("plan_index", json!(1)))),
            Click(Act::Flag("plan_by_time", true)),
            Click(Act::Raw),
            RawShift,
            Click(Act::Raw),
            LoadLegacyShift,
            ImportLegacyShift,
            ReuseShift,
            Click(Act::Shift(Period::Open)),
            TypePeriod((0, 0, 0), "01:30"),
            Click(Act::Shift(Period::Lock)),
            TypePeriod((1, 0, 1), "25:00"),
            RejectPeriod,
            TypePeriod((1, 0, 1), "17:12"),
            Click(Act::Shift(Period::Add(1))),
            Click(Act::Shift(Period::Remove(1, 1))),
            CheckPeriods(["01:30", "09:29", "09:30", "17:12", "17:30", "01:29"]),
            Click(Act::Save),
            Resize(960., 620.),
            Click(Act::Shift(Period::Open)),
            Click(Act::Shift(Period::Offset(-60))),
            Click(Act::Shift(Period::Add(0))),
            Click(Act::Shift(Period::Add(1))),
            Click(Act::Shift(Period::Add(2))),
            CheckShiftScroll,
            Key(Box::new(Escape)),
            Resize(1160., 774.),
            Click(Act::Select(4)),
            Click(Act::Flag("visit_friends_once", true)),
            Click(Act::InspectorTab(1)),
            Click(Act::Edit(Edit::Toggle("buy_first", json!("家具零件")))),
            Click(Act::Select(6)),
            Click(Act::Expand("theme")),
            Click(Act::Choice("theme", "Sami")),
            Click(Act::InspectorTab(1)),
            MeasureInspector,
            Click(Act::Expand("squad")),
            Type("aux-select-squad", "突击战术"),
            CheckInspector,
            Key(Box::new(Enter { secondary: false })),
            CheckDropdown("squad", json!("突击战术分队")),
            Click(Act::InspectorTab(0)),
            Click(Act::Choice("mode", "#5")),
            Click(Act::InspectorTab(2)),
            Click(Act::Edit(Edit::Toggle(
                "expected_collapsal_paradigms",
                json!("去量化"),
            ))),
            Click(Act::InspectorTab(0)),
            Click(Act::Choice("theme", "BlackFlow")),
            Click(Act::Choice("mode", "#30003")),
            Click(Act::InspectorTab(2)),
            Click(Act::Edit(Edit::Add(
                "blackflow_start_animals",
                json!("swaddled_feathered_serpent"),
            ))),
            Click(Act::Edit(Edit::Reward(64))),
            Click(Act::Flag("blackflow_start_utopia", true)),
            Click(Act::InspectorTab(1)),
            Type("aux-operator-core_char_list", "维什"),
            Click(Act::Edit(Edit::Add(
                "core_char_list",
                json!({"name":"维什戴尔","use_support":true}),
            ))),
            Click(Act::InspectorTab(3)),
            Click(Act::Add("OperProgress")),
            Type("aux-operator-plans", "阿米娅"),
            Click(Act::Edit(Edit::Add(
                "plans",
                json!({"name":"阿米娅","role":"Caster","elite":2,"skill_level":7}),
            ))),
            Click(Act::Edit(Edit::Item(
                "plans",
                0,
                "skill_mastery",
                json!([0, 0, 3]),
            ))),
            Click(Act::Add("Copilot")),
            Type("task-filename", "42"),
            Click(Act::Edit(Edit::Script(vec![]))),
            Click(Act::Edit(Edit::Script(vec!["maa://s14".into()]))),
            Type("nav-0", "of-1"),
            Click(Act::Edit(Edit::Item(
                "copilot_list",
                0,
                "is_raid",
                json!(true),
            ))),
            Click(Act::InspectorTab(1)),
            Click(Act::Flag("formation", true)),
            Click(Act::Edit(Edit::Add(
                "user_additional",
                json!({"name":"芬","skill":1}),
            ))),
            Click(Act::Add("Reclamation")),
            Click(Act::Choice("theme", "RelaunchAnchor")),
            Click(Act::Add("StrongholdProtocol")),
            Click(Act::Choice("mode", "badge")),
            Click(Act::Choice("target", "#6")),
            Click(Act::Page(History)),
        ]
    };
    let mut inspector = None;
    for (i, act) in actions.into_iter().enumerate() {
        Timer::after(Duration::from_millis(if matches!(act, VerifyScan) {
            1100
        } else if matches!(act, Key(_) | CheckStage(_)) {
            400
        } else {
            180
        }))
        .await;
        if let Planning = act {
            planning::run(weak, handle, cx)
                .await
                .context("编排与配置")?;
            continue;
        }
        if let Drag(key, from, to, drop_at) = act {
            drag(weak, handle, cx, key, from, to, drop_at)
                .await
                .with_context(|| format!("第 {} 步", i + 1))?;
            continue;
        }
        handle
            .update(cx, |_, window, cx| {
                // macOS may defer redraws for a test window covered by another app.
                window.refresh();
                window.draw(cx).clear();
                weak.update(cx, |ui, cx| -> Result<()> {
                    let native = test_view(window)?.window().context("找不到测试窗口")?;
                    ensure!(
                        !native.isVisible() && !native.isKeyWindow(),
                        "测试窗口不应显示或成为活动窗口"
                    );
                    if i == 0 && !recruit {
                        ensure!(ui.settings.onboarding == Step::Welcome);
                        ui.dispatch(Act::Run(Mode::Queue), window, cx);
                        ensure!(ui.notice.is_some() && ui.service.waiting.is_empty());
                    }
                    match act {
                        Drag(..) | Planning => unreachable!(),
                        CheckTool(tool) => {
                            ensure!(ui.service.waiting.is_empty() && ui.service.active.is_none());
                            let before = json!(ui.profile());
                            let saved = std::fs::read(home().join("settings.json"))?;
                            let file = (tool == Tool::Video).then(|| home().join(".ui-test"));
                            // Take the job synchronously, before the worker tick. No device is contacted.
                            ui.dispatch(Act::Recognize(tool, file), window, cx);
                            let dispatched = ui.service.waiting.pop_front();
                            let Some(Job::Run(job, Mode::Recognition)) = dispatched else {
                                anyhow::bail!("未产生独立识别作业 · {:?}", ui.notice);
                            };
                            ensure!(ui.page == Results && ui.report == Some(tool));
                            ensure!(
                                job.id == ui.profile().id
                                    && job.tasks.len() == 1
                                    && job.tasks[0].enabled
                            );
                            ensure!(Tool::for_task(&job.tasks[0].kind) == Some(tool));
                            ensure!(
                                job.timers.is_empty()
                                    && !job.back_home
                                    && !job.notify
                                    && job.device.launch.is_empty()
                            );
                            ensure!(
                                json!(ui.profile()) == before
                                    && std::fs::read(home().join("settings.json"))? == saved
                            );
                        }

                        Click(action) => {
                            if let Act::Select(index) = &action {
                                ensure!(
                                    *index < ui.profile().tasks.len(),
                                    "测试任务不存在 · {index}"
                                );
                            }
                            ui.dispatch(action, window, cx);
                            ensure!(Settings::load(&home())?.onboarding == ui.settings.onboarding);
                        }
                        Type(id, text) => {
                            let state = ui
                                .inputs
                                .get(id)
                                .with_context(|| format!("{:?} 页面缺少控件 {id}", ui.page))?
                                .0
                                .clone();
                            state.update(cx, |s, cx| s.set_value(text, window, cx));
                        }
                        ReuseShift => {
                            let previous = ui.task().unwrap().params.clone();
                            let path = previous["filename"].as_str().context("缺少副本路径")?;
                            let input = ui
                                .inputs
                                .get("task-filename")
                                .context("缺少排班表输入框")?
                                .0
                                .clone();
                            input.update(cx, |s, cx| s.set_value(path.to_owned(), window, cx));
                            ui.dispatch(Act::Save, window, cx);
                            ensure!(ui.task().unwrap().params == previous);
                            ensure!(
                                Settings::load(&home())?.current().tasks[ui.selected].params
                                    == previous
                            );
                        }
                        LoadLegacyShift => {
                            let file = ui.task().unwrap().params["filename"].clone();
                            let source = home().join("user/外部排班表.json");
                            std::fs::copy(file.as_str().unwrap(), &source)?;
                            ui.settings.current_mut().tasks[ui.selected].params["filename"] =
                                json!(source);
                            ui.settings.save(&home())?;
                            ui.reset_fields();
                        }
                        ImportShift | PasteShift | RawShift | ImportLegacyShift => {
                            let key = if ui.raw { "raw" } else { "task-filename" };
                            let input = ui.inputs.get(key).context("缺少排班表输入框")?.0.clone();
                            let previous = ui.task().unwrap().params.clone();
                            let original = std::fs::read(previous["filename"].as_str().unwrap())?;
                            let source = home().join("user/外部排班表.json");
                            if matches!(act, ImportShift) {
                                // Exercise the native picker's completion without opening a dialog.
                                let saved = std::fs::read(home().join("settings.json"))?;
                                std::fs::write(&source, "{}")?;
                                ui.path_picked(key, &input, &source, window, cx);
                                ensure!(ui.notice.take().is_some());
                                ensure!(ui.task().unwrap().params == previous);
                                ensure!(std::fs::read(home().join("settings.json"))? == saved);
                                std::fs::write(&source, &original)?;
                                ui.path_picked(key, &input, &source, window, cx);
                            } else if matches!(act, ImportLegacyShift) {
                                ensure!(
                                    input.read(cx).value() == source.to_string_lossy().as_ref()
                                );
                                ui.dispatch(
                                    Act::Edit(Edit::Set("filename", json!(source))),
                                    window,
                                    cx,
                                );
                            } else {
                                std::fs::write(&source, &original)?;
                                let text = if ui.raw {
                                    let mut raw = previous.clone();
                                    raw["filename"] = json!(source);
                                    raw.to_string()
                                } else {
                                    source.to_string_lossy().into_owned()
                                };
                                input.update(cx, |s, cx| s.set_value(text, window, cx));
                                ui.dispatch(Act::Save, window, cx);
                            }
                            ensure!(std::fs::read(&source)? == original);
                            std::fs::remove_file(&source)?;
                            let restored = Settings::load(&home())?;
                            let params = &restored.current().tasks[ui.selected].params;
                            ensure!(*params == ui.task().unwrap().params);
                            ensure!(params["filename"] != previous["filename"]);
                            if matches!(act, ImportLegacyShift | RawShift) {
                                ensure!(
                                    params["plan_index"] == 1 && params["plan_by_time"] == true
                                );
                            } else {
                                ensure!(
                                    params["plan_index"] == 0 && params["plan_by_time"] == false
                                );
                            }
                            let path = std::path::Path::new(params["filename"].as_str().unwrap());
                            ensure!(crate::choices::is_shift_copy(path));
                            ensure!(std::fs::read(path)? == original);
                            // A late callback on the old field must not replace this selection.
                            ui.path_picked(key, &input, &source, window, cx);
                            if matches!(act, PasteShift) {
                                ui.dispatch(
                                    Act::Edit(Edit::Set("filename", serde_json::Value::Null)),
                                    window,
                                    cx,
                                );
                                ensure!(ui.task().unwrap().params["filename"].is_null());
                                ensure!(path.is_file());
                                ui.dispatch(
                                    Act::Edit(Edit::Set("filename", json!(path))),
                                    window,
                                    cx,
                                );
                                ensure!(ui.task().unwrap().params["filename"] == json!(path));
                            }
                        }
                        TypePeriod(node, text) => {
                            let editor = ui.shift_editor.as_ref().context("时段编辑器已关闭")?;
                            let state = editor.inputs.get(&node).context("缺少时间输入框")?;
                            state.update(cx, |s, cx| {
                                s.focus(window, cx);
                                s.set_value(text, window, cx);
                            });
                        }
                        Resize(width, height) => window.resize(size(px(width), px(height))),
                        CheckShiftScroll => {
                            let editor = ui.shift_editor.as_ref().context("缺少时段编辑器")?;
                            let scroll = &editor.scroll;
                            ensure!(
                                scroll.max_offset().height > px(0.)
                                    && scroll.bounds().size.height > px(100.)
                                    && scroll.bounds().bottom()
                                        < window.viewport_size().height - px(70.),
                                "小窗口的排班表不可滚动 · {:?} {:?}",
                                scroll.bounds(),
                                scroll.max_offset()
                            );
                            let input = &editor.inputs[&(2, 1, 1)];
                            input.update(cx, |s, cx| s.focus(window, cx));
                        }
                        CheckPeriods(expected) => {
                            let editor = ui.shift_editor.as_ref().context("缺少时段编辑器")?;
                            let bounds = editor.scroll.bounds();
                            ensure!(
                                bounds.size.height > px(100.)
                                    && bounds.bottom() < window.viewport_size().height - px(70.),
                                "时段列表布局异常 · {bounds:?}"
                            );
                            ensure!(editor.inputs.len() == expected.len());
                            for (n, time) in expected.iter().enumerate() {
                                let value = editor.inputs[&(n / 2, 0, n % 2)].read(cx).value();
                                ensure!(
                                    value.as_str() == *time,
                                    "时段 {n} 显示 {value}，预期 {time}"
                                );
                            }
                        }
                        RejectPeriod => {
                            let file = ui.task().unwrap().params["filename"]
                                .as_str()
                                .context("未切换到本地副本")?
                                .to_owned();
                            ensure!(
                                std::path::Path::new(&file)
                                    .starts_with(home().join("custom_infrast"))
                            );
                            let before = std::fs::read(&file)?;
                            ui.dispatch(Act::Save, window, cx);
                            ensure!(ui.shift_editor.is_some() && ui.notice.take().is_some());
                            ensure!(std::fs::read(&file)? == before);
                        }
                        Key(action) => {
                            let id = ui
                                .dropdown
                                .open
                                .map(|k| format!("aux-select-{k}"))
                                .unwrap_or_else(|| "aux-stage-search".into());
                            if let Some((search, _)) = ui.inputs.get(&id) {
                                search.update(cx, |state, cx| state.focus(window, cx));
                            }
                            window.dispatch_action(action, cx)
                        }
                        StartScan => {
                            ensure!(ui.bluestacks_ports == ["127.0.0.1:6610"], "未读取模拟实例");
                            let file = home().join("test-adb");
                            ensure!(file.is_file());
                            let state = ui.inputs.get("adb").context("缺少 ADB 输入框")?.0.clone();
                            state.update(cx, |s, cx| {
                                s.set_value(file.to_string_lossy().to_string(), window, cx)
                            });
                            ui.dispatch(Act::Detect, window, cx);
                            ensure!(ui.scan.running);
                        }
                        VerifyScan => {
                            ensure!(!ui.scan.running && !ui.scan.bad, "{}", ui.scan.text);
                            ensure!(ui.scan.online == ["127.0.0.1:6610"]);
                        }
                        CheckLaunch => {
                            ensure!(ui.service.waiting.is_empty() && ui.service.active.is_none());
                            let before = json!(ui.profile());
                            // Take the pending request before the worker tick. Never open an app.
                            ui.dispatch(Act::Run(Mode::LaunchGame), window, cx);
                            let Some(Job::Run(job, Mode::LaunchGame)) =
                                ui.service.waiting.pop_front()
                            else {
                                anyhow::bail!("未产生独立启动请求 · {:?}", ui.notice);
                            };
                            ensure!(
                                job.device.bluestacks()
                                    && job.device.bluestacks_fullscreen
                                    && job.device.hidden_launch()
                            );
                            ensure!(job.device.address == "127.0.0.1:6610");
                            ensure!(job.tasks.is_empty() && job.timers.is_empty());
                            ensure!(!job.back_home && !job.notify && json!(ui.profile()) == before);
                        }
                        MeasureInspector | CheckInspector => {
                            let handle = &ui.inspector_scroll;
                            let layout = (
                                handle.bounds_for_item(0).context("找不到任务表单")?,
                                handle.offset(),
                                handle.max_offset(),
                            );
                            if matches!(act, MeasureInspector) {
                                inspector = Some(layout);
                            } else {
                                ensure!(ui.dropdown.open.is_some());
                                ensure!(
                                    inspector == Some(layout),
                                    "下拉框挤动控件 · {inspector:?} -> {layout:?}"
                                );
                            }
                        }
                        CheckDropdown(key, expected) => {
                            ensure!(ui.dropdown.open.is_none(), "选项菜单未关闭");
                            if !expected.is_null() {
                                ensure!(
                                    ui.task().unwrap().params[key] == expected,
                                    "未选中 {expected}"
                                );
                            }
                        }
                        CheckStage(expected) => {
                            ensure!(ui.picker.target.is_none(), "关卡选择未完成 · {expected}");
                            ensure!(
                                ui.profile().tasks.get(1).context("缺少作战任务")?.params["stage"]
                                    == expected
                            );
                        }
                    }
                    ensure!(ui.notice.is_none(), "{:?}", ui.notice);
                    Ok(())
                })?
            })
            .and_then(|result| result)
            .with_context(|| format!("第 {} 步", i + 1))?;
    }
    if recruit {
        let stored = Settings::load(&home())?;
        let task = stored.current().tasks.get(2).context("缺少公开招募任务")?;
        ensure!(task.kind == "Recruit" && task.params["recruit_limit"] == 2);
        return Ok(());
    }
    background::run(weak, handle, cx).await?;
    weak.update(cx, |ui, _| -> Result<()> {
        ensure!(
            !ui.service.error && ui.service.status.contains("参数已通过核心验证"),
            "{}",
            ui.service.status
        );
        let stored = Settings::load(&home())?;
        ensure!(stored.profiles.len() == 2);
        ensure!(stored.dark);
        ensure!(stored.core_channel == Channel::Alpha);
        ensure!(!stored.auto_core);
        ensure!(ui.service.installed.active.core == crate::update::installed()?.active.core);
        ensure!(stored.onboarding == Step::Complete);
        ensure!(
            ui.service
                .check(ui.profile(), Mode::Verify)
                .context("缺少验证结果")?
                .0
        );
        ensure!(ui.service.check(ui.profile(), Mode::Connect).is_none());
        let first = &stored.profiles[0];
        let second = &stored.profiles[1];
        ensure!(
            first.tasks.len() >= 11 && second.tasks.len() >= 2,
            "测试任务缺失"
        );
        ensure!(second.timers.len() >= 2, "缺少定时计划");
        let stock = second.tasks.last().context("缺少补货任务")?;
        ensure!(second.device.address == "127.0.0.1:6610");
        ensure!(first.tasks[1].params["stage"] == "CE-6");
        ensure!(first.tasks[1].params.get("times").is_none());
        ensure!(first.tasks[1].params["series"] == 0);
        ensure!(first.tasks[2].params["recruitment_time"]["3"] == 460);
        ensure!(first.tasks[2].params["recruit_limit"] == 2);
        ensure!(first.tasks[2].params["first_tags"][0] == "先锋干员");
        ensure!(first.tasks[3].params["threshold"] == 0.36);
        ensure!(first.tasks[3].params["facility"][0] == "Trade");
        ensure!(first.tasks[3].params["plan_index"] == 1);
        let shift = &first.tasks[3].params;
        ensure!(shift["cycle_plan"] == true && shift["plan_by_time"] == true);
        let saved = crate::data::read(shift["filename"].as_str().context("缺少排班表路径")?)
            .context("排班表未保存")?;
        ensure!(saved["plans"][0]["period"] == json!([["01:30", "09:29"]]));
        ensure!(saved["plans"][1]["period"] == json!([["09:30", "17:12"]]));
        ensure!(saved["plans"][2]["period"] == json!([["17:30", "01:29"]]));
        ensure!(first.tasks[4].params["blacklist"] == json!([]));
        ensure!(first.tasks[6].params["blackflow_start_rewards"] == 64);
        ensure!(first.tasks[7].params["plans"][0]["skill_mastery"] == json!([0, 0, 3]));
        ensure!(first.tasks[8].params["copilot_list"][0]["nav_name_override"] == "OF-1");
        ensure!(first.tasks[8].params["copilot_list"][0]["is_raid"] == true);
        ensure!(first.tasks[9].params["mode"] == 16);
        ensure!(first.tasks[10].params["target"] == 6);
        ensure!(stock.params["plans"][0]["medicine"] == 2);
        ensure!(stock.params["plans"][0]["target"] == 64);
        ensure!(first.tasks[1].params.get("backup_stages").is_none());
        second.check_run()?;
        ensure!(second.tasks[1].params["stage"] == "LS-6");
        ensure!(second.tasks[1].params["times"] == 9);
        ensure!(second.tasks[1].params["backup_stages"] == json!(["R8-11"]));
        ensure!(stock.params["plans"][0]["stage"] == "12-17-HARD");
        ensure!(!second.tasks[1].days[6]);
        ensure!(second.tasks[1].params["drops"]["30012"] == 1);
        ensure!(second.device.client == "YoStarJP");
        ensure!(second.scheduled_start == model::ScheduledStart::Skip);
        ensure!(first.device.client == "Official");
        ensure!(second.timers[1].once && !second.timers[1].days[0]);
        ensure!(second.timers.iter().all(|t| !t.enabled));
        ensure!(stock.params["plans"][0]["item"] == "30012");
        Ok(())
    })?
}

// Route synthetic events straight to this test window's GPUI view. No global
// mouse movement, accessibility privileges or system-wide event injection.
fn test_view(w: &Window) -> Result<objc2::rc::Retained<objc2_app_kit::NSView>> {
    use raw_window_handle::{HasWindowHandle, RawWindowHandle};
    let RawWindowHandle::AppKit(raw) = HasWindowHandle::window_handle(w)
        .map_err(|e| anyhow::anyhow!("{e:?}"))?
        .as_raw()
    else {
        anyhow::bail!("需要原生 macOS 窗口")
    };
    // SAFETY: GPUI supplies its live NSView on the main thread. Retain it only
    // for this gesture and release it before the test window is closed.
    unsafe { objc2::rc::Retained::retain(raw.ns_view.as_ptr().cast()) }.context("无法获取测试视图")
}

// Native clicks and drags go straight to the hidden view. They never
// enter the system event queue or change the user's cursor.
fn mouse_event(
    view: &objc2_app_kit::NSView,
    height: Pixels,
    kind: objc2_app_kit::NSEventType,
    at: Point<Pixels>,
) -> Result<()> {
    use objc2_app_kit::{NSEvent, NSEventModifierFlags, NSEventType};
    use objc2_foundation::NSPoint;
    let window = view.window().context("测试窗口未打开")?;
    ensure!(!window.isVisible() && !window.isKeyWindow());
    let location = NSPoint::new(f32::from(at.x) as f64, f32::from(height - at.y) as f64);
    // Synthetic NSEvents report buttonNumber 0 even for RightMouseDown.
    // GPUI maps macOS Control-click to the same right-button events.
    let (kind, modifiers) = match kind {
        NSEventType::RightMouseDown => (NSEventType::LeftMouseDown, NSEventModifierFlags::Control),
        NSEventType::RightMouseUp => (NSEventType::LeftMouseUp, NSEventModifierFlags::Control),
        _ => (kind, NSEventModifierFlags::empty()),
    };
    let event = NSEvent::mouseEventWithType_location_modifierFlags_timestamp_windowNumber_context_eventNumber_clickCount_pressure(
        kind, location, modifiers, 0., window.windowNumber(), None, 1, 1, 1.
    ).context("创建测试事件失败")?;
    match kind {
        NSEventType::LeftMouseDown => view.mouseDown(&event),
        NSEventType::LeftMouseUp => view.mouseUp(&event),
        _ => view.mouseDragged(&event),
    }
    Ok(())
}

async fn drag(
    weak: &WeakEntity<Desktop>,
    handle: AnyWindowHandle,
    cx: &mut AsyncApp,
    key: &str,
    from: usize,
    to: usize,
    drop_at: DropAt,
) -> Result<()> {
    use objc2_app_kit::NSEventType;
    let draw = |cx: &mut AsyncApp| {
        handle.update(cx, |_, w, cx| {
            w.refresh();
            w.draw(cx).clear();
        })
    };
    draw(cx)?;
    let (view, height) = handle.update(cx, |_, w, _| (test_view(w), w.viewport_size().height))?;
    let view = view?;
    let bounds =
        |i| reorder::observed(key, i).with_context(|| format!("无法定位第 {i} 项 · {key}"));
    let rows = |cx: &mut AsyncApp| {
        weak.update(cx, |ui, _| {
            if key.is_empty() {
                json!(ui.profile().tasks)
            } else if key == battle::LIST {
                json!(ui.profile().copilot.items)
            } else if key == timers::LIST {
                json!(ui.profile().timers)
            } else {
                serde_json::Value::Array(
                    crate::editor::ordered_values(&ui.task().unwrap().params, key).into_owned(),
                )
            }
        })
    };
    let before = rows(cx)?;
    let source = bounds(from)?;
    let target = bounds(to)?;
    let grab = if key.is_empty() {
        point(px(-35.), px(-9.))
    } else if key == timers::LIST {
        timers::cells(from)?[0].center() - source.center() + point(px(-2.), px(-5.))
    } else {
        Point::default()
    };
    let mut at = source.center() + grab;
    let send = |kind, at: Point<Pixels>, cx: &mut AsyncApp| -> Result<()> {
        mouse_event(&view, height, kind, at)?;
        draw(cx)?;
        Ok(())
    };
    send(NSEventType::LeftMouseDown, at, cx)?;
    at.y += px(9.);
    send(NSEventType::LeftMouseDragged, at, cx)?;
    ensure!(
        cx.update(|cx| cx.has_active_drag())?,
        "未能开始拖拽 {key} {source:?}"
    );
    at = target.center() + grab;
    send(NSEventType::LeftMouseDragged, at, cx)?;
    ensure!(rows(cx)? == before, "拖动时提前保存了列表");
    ensure!(
        (bounds(from)?.top() - target.top()).abs() < px(1.) && bounds(to)?.top() != target.top(),
        "拖拽未让位 · {key} · {source:?} -> {target:?} · 实际 {:?} {:?}",
        bounds(from)?,
        bounds(to)?
    );
    if key.is_empty() || key == timers::LIST {
        Timer::after(Duration::from_millis(185)).await;
        draw(cx)?;
        ensure!(rows(cx)? == before, "拖动预览不应改变原队列");
        for index in from.min(to)..=from.max(to) {
            let slot = bounds(index)?;
            let card = reorder::observed("visible-card", index).context("未绘制任务卡片")?;
            ensure!(
                (card.top() - slot.top()).abs() < px(1.)
                    && (card.left() - slot.left()).abs() < px(1.)
                    && card.size == slot.size,
                "拖动卡片未对齐 · {index} · {card:?} vs {slot:?}"
            );
        }
    }
    if drop_at == DropAt::Outside {
        at.x = px(18.);
        send(NSEventType::LeftMouseDragged, at, cx)?;
        ensure!(bounds(from)? == source, "离开列表未还原位置");
    } else if drop_at == DropAt::Escape {
        handle.update(cx, |_, w, cx| {
            w.dispatch_keystroke(Keystroke::parse("escape").unwrap(), cx);
        })?;
        draw(cx)?;
        ensure!(
            !cx.update(|cx| cx.has_active_drag())? && bounds(from)? == source,
            "Esc 未取消拖动"
        );
    }
    send(NSEventType::LeftMouseUp, at, cx)?;
    let mut expected = before;
    if drop_at == DropAt::Target {
        let list = expected.as_array_mut().unwrap();
        let moved = list.remove(from);
        list.insert(to, moved);
    }
    ensure!(
        !cx.update(|cx| cx.has_active_drag())? && rows(cx)? == expected,
        "松手后顺序错误 · {key} · {from} 到 {to}"
    );
    Ok(())
}
