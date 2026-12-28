mod add_task;
mod battle;
mod daily;
mod dashboard;
mod device;
mod dialog;
mod dropdown;
mod editor;
mod guide;
mod lifecycle;
mod menu;
mod notifications;
mod pages;
mod profile;
mod queue_menu;
mod recognition;
mod reorder;
mod roster;
mod shift;
#[cfg(feature = "ui-smoke")]
mod smoke;
mod stages;
mod status;
mod temporary;
mod timer_tasks;
mod timers;
mod tools;
mod widgets;
use crate::{
    catalog,
    completion::{AfterAction, AfterQueue},
    editor::Edit,
    engine::Mode,
    model::{self, Onboarding as Step, Profile, Settings, Task, home},
    push::Channel as PushChannel,
    service::{Job, Service},
    update::{Action as Update, Channel, valid_repo},
};
use anyhow::{Context as _, Result, ensure};
use gpui::{prelude::*, *};
use gpui_component::{
    Icon, IconName as I, Root, Sizable, Theme, ThemeMode,
    input::{Input, InputEvent, InputState},
    switch::Switch,
};
use gpui_component_assets::Assets;
pub use lifecycle::start;
use recognition::Tool;
use serde_json::json;
use std::{collections::HashMap, time::Duration};
use widgets::*;

#[derive(Clone, Copy, PartialEq, Eq, Debug)]
enum Page {
    Queue,
    Battle,
    Timers,
    Results,
    History,
    Device,
    Updates,
    Profiles,
}
use Page::*;
const PAGES: [(Page, I, &str); 8] = [
    (Queue, I::LayoutDashboard, "任务队列"),
    (Battle, I::BookOpen, "自动战斗"),
    (Timers, I::Calendar, "定时计划"),
    (Results, I::Frame, "识别工具"),
    (History, I::SquareTerminal, "运行记录"),
    (Device, I::Settings2, "设备连接"),
    (Updates, I::GitHub, "更新中心"),
    (Profiles, I::User, "配置管理"),
];
#[derive(Clone, Debug, PartialEq)]
enum Act {
    Guide(Step),
    SkipGuide,
    RefreshPermissions,
    RequestScreen,
    RequestNotifications,
    TogglePush(PushChannel, bool),
    TestPush(PushChannel),

    Page(Page),
    Battle(battle::Action),
    Daily(daily::Action),
    Profile(usize),
    NewProfile,
    ProfileSource(profile::Source),
    Delete,
    RunLog(bool),
    Select(usize),
    Toggle(usize),
    ChooseTask,
    Add(&'static str),
    Duplicate,
    TaskDetails,
    Remove,
    Move(i32),
    Reorder(usize, usize),
    Save,
    Discard,
    Raw,
    Reset,
    Flag(&'static str, bool),
    Choice(&'static str, &'static str),
    Pick(String),
    Timer,
    SortTimers,
    MoveTimer(usize, usize),
    Temporary(temporary::Action),
    TimerTasks(usize),
    TimerTask(uuid::Uuid),
    AllTasks,
    RemoveTimer(usize),
    Day(usize, usize),
    TaskDay(usize),
    Enable(usize),
    Once(usize),
    Run(Mode),
    AfterQueue(AfterAction),
    Single,
    FromHere,
    Stop,
    CancelRest(uuid::Uuid),
    ClearWaiting,
    Update(Update),
    Client,
    Releases,
    InstallClient(String),
    Clear,
    Reveal(&'static str),
    Open(&'static str),
    Import,
    Export,
    Quick(&'static str),
    Recognize(Tool, Option<std::path::PathBuf>),
    Report(Option<Tool>),
    CopyVideo,
    ImportRoster,
    ViewRoster(bool),
    Detect,
    Address(String),
    Stage(String),
    Browse(stages::Target, bool),
    CloseStage,
    FilterEvents,
    OpenStages,
    Edit(Edit),
    Shift(shift::Action),
    InspectorTab(usize),
    Expand(&'static str),
    MultiFile,
    Preset(&'static str),
    RecruitTag(String),
    EventPlan(String, String),
    Material(String),
    Forget(String),
    Confirm,
    Quit,
    Dismiss,
}
struct Desktop {
    settings: Settings,
    battle: battle::State,
    roster: roster::State,
    daily: daily::State,
    scan: device::Scan,
    permissions: crate::permission::Permissions,
    push_tests: std::collections::BTreeMap<PushChannel, notifications::Test>,
    guide_scroll: ScrollHandle,
    dragging: Option<reorder::Preview>,
    card_press: Option<Point<Pixels>>,
    queue_scroll: ScrollHandle,
    inspector_scroll: ScrollHandle,
    status_bar: Option<status::Bar>,
    next_tick: gpui::Task<()>,
    index: crate::data::Index,
    picker: stages::Picker,
    inspector_tab: usize,
    shift_editor: Option<shift::Editor>,
    profile_draft: Option<profile::Draft>,
    temporary: Option<temporary::Draft>,
    timer_tasks: Option<timer_tasks::Selection>,
    timers_scroll: ScrollHandle,
    dropdown: dropdown::Dropdown,
    recruit_tags: Vec<String>,
    emulator: Option<&'static str>,
    bluestacks_ports: Vec<String>,
    stock_stage: String,
    service: Service,
    page: Page,
    report: Option<Tool>,
    selected: usize,
    showing_log: bool,
    adding_task: bool,
    raw: bool,
    inputs: HashMap<String, (Entity<InputState>, String)>,
    dirty: bool,
    confirm: Option<dialog::Dialog>,
    countdown_focus: FocusHandle,
    queue_menu: Option<queue_menu::Menu>,
    notice: Option<String>,
    palette: Palette,
}
fn theme(dark: bool) -> ThemeMode {
    if dark {
        ThemeMode::Dark
    } else {
        ThemeMode::Light
    }
}
impl Desktop {
    fn new(settings: Settings, service: Service, cx: &mut Context<Self>) -> Self {
        let selected = usize::from(settings.current().tasks.len() > 1);
        let mut this = Self {
            status_bar: None,
            battle: Default::default(),
            roster: Default::default(),
            daily: Default::default(),
            next_tick: gpui::Task::ready(()),
            palette: Palette::new(settings.dark),
            index: Default::default(),
            picker: Default::default(),
            inspector_tab: 0,
            shift_editor: None,
            profile_draft: None,
            temporary: None,
            timer_tasks: None,
            timers_scroll: ScrollHandle::new(),
            dropdown: Default::default(),
            recruit_tags: vec![],
            emulator: None,
            bluestacks_ports: vec![],
            stock_stage: String::new(),
            scan: Default::default(),
            permissions: Default::default(),
            push_tests: Default::default(),
            guide_scroll: Default::default(),
            dragging: None,
            card_press: None,
            queue_scroll: Default::default(),
            inspector_scroll: Default::default(),
            settings,
            service,
            page: Queue,
            report: Some(Tool::Depot),
            selected,
            showing_log: false,
            adding_task: false,
            raw: false,
            inputs: HashMap::new(),
            dirty: false,
            confirm: None,
            countdown_focus: cx.focus_handle(),
            queue_menu: None,
            notice: None,
        };
        this.sync_status(cx);
        this
    }
    fn profile(&self) -> &Profile {
        self.settings.current()
    }
    fn task(&self) -> Option<&Task> {
        self.profile().tasks.get(self.selected)
    }
    fn reset_fields(&mut self) {
        self.close_dropdown();
        self.close_picker();
        self.stock_stage.clear();
        self.inputs.clear();
        self.dirty = false;
    }
    fn flush(&mut self, cx: &App) -> Result<()> {
        self.commit_fields(cx, None)
    }
    fn commit_fields(
        &mut self,
        cx: &App,
        selected_shift: Option<&serde_json::Value>,
    ) -> Result<()> {
        ensure!(self.confirm.is_none(), "请先完成或取消当前操作");
        ensure!(self.shift_editor.is_none(), "请先保存或取消排班时段编辑");
        ensure!(self.profile_draft.is_none(), "请先完成或取消新建配置");
        ensure!(self.temporary.is_none(), "请先完成或取消临时启动");
        ensure!(self.timer_tasks.is_none(), "请先保存或取消定时任务选择");
        let mut next = self.settings.clone();
        let mut changed = false;
        for (key, (state, original)) in &self.inputs {
            // A selection replaces a partially typed path, even if it was invalid.
            if selected_shift.is_some() && key == "task-filename" {
                continue;
            }
            let txt = state.read(cx).value().to_string();
            if key.starts_with("aux-") || txt == *original {
                continue;
            }
            changed = true;
            let v = txt.trim();
            let p = next.current_mut();
            if let Some(channel) = notifications::channel(key) {
                p.set_push_target(channel, v)?;
                continue;
            }
            match key.as_str() {
                "battle-nav" => {
                    let entry = p
                        .copilot
                        .items
                        .get_mut(self.battle.selected)
                        .context("作业列表已更新")?;
                    entry.nav_name_override = crate::stages::normalize(v);
                }
                "task-loop_times" if self.page == Battle => {
                    let n = if v.is_empty() {
                        1
                    } else {
                        v.parse::<i32>().context("循环次数应为正整数")?
                    };
                    p.copilot.edit(Edit::Set("loop_times", json!(n)))?;
                }
                "name" => p.name = v.into(),
                "remind" => p.reminder_minutes = v.parse().context("提醒时间请填写分钟数")?,
                "run-limit" => {
                    p.run_limit_minutes = v.parse().context("执行时限请填写分钟数，0 表示不限")?
                }
                "address" => p.device.address = v.into(),
                "adb" => p.device.adb = v.into(),
                "launch" => p.device.launch = v.into(),
                "wait" => p.device.wait_seconds = v.parse().context("等待时间请填写秒数")?,
                "repo" => {
                    ensure!(v.is_empty() || valid_repo(v), "请填写 owner/repository");
                    next.app_repo = v.into();
                }
                "interval" => next.update_hours = v.parse().context("间隔需要整数")?,
                "raw" => {
                    let task = &mut p.tasks[self.selected];
                    task.params = serde_json::from_str(v).context("任务 JSON 格式有误")?;
                    ensure!(task.params.is_object(), "参数应为 JSON 对象");
                    for f in &catalog::spec(&task.kind).unwrap().fields {
                        if let Some(value) = task.params.get(f.key) {
                            f.check(value)?;
                        }
                    }
                }
                _ if key.starts_with("timer-") => {
                    let i = key[6..].parse::<usize>()?;
                    p.timers[i].time = v.into();
                    p.timers[i].last = None;
                }
                "mood" => {
                    let n = v.parse::<u32>().context("请填写 0 至 100 的心情百分比")?;
                    ensure!(n <= 100, "心情阈值最高为 100%");
                    p.tasks[self.selected].params["threshold"] = json!(n as f64 / 100.);
                }
                "step-stage" => p.tasks[self.selected].params["details"]["stage_name"] = json!(v),
                "shop-exclude" => {
                    let items = v
                        .split([',', '，', '；', ';', '\n'])
                        .map(str::trim)
                        .filter(|s| !s.is_empty())
                        .collect::<Vec<_>>();
                    p.tasks[self.selected].params["params"]["event_shop"]["blacklist"] =
                        json!(items);
                }
                _ if key.starts_with("nav-") => {
                    let i = key[4..].parse::<usize>()?;
                    crate::editor::edit(
                        &mut p.tasks[self.selected],
                        Edit::Item(
                            "copilot_list",
                            i,
                            "nav_name_override",
                            if v.is_empty() {
                                json!(null)
                            } else {
                                json!(crate::stages::normalize(v))
                            },
                        ),
                    )?;
                }
                _ if key.starts_with("budget-") => {
                    let (k, i) = key[7..].split_once('-').context("库存计划编号错误")?;
                    let i = i.parse::<usize>()?;
                    let row = p.tasks[self.selected].params["plans"]
                        .get_mut(i)
                        .context("库存计划已更新")?;
                    if v.is_empty() {
                        row.as_object_mut().context("库存计划格式错误")?.remove(k);
                    } else {
                        let n = v.parse::<u32>().context("理智药和源石上限需为非负整数")?;
                        ensure!(n <= i32::MAX as u32, "上限超出范围");
                        row[k] = json!(n);
                    }
                }
                _ if key.starts_with("target-") => {
                    let n = v.parse::<u32>().context("数量需要正整数")?;
                    ensure!(n > 0 && n <= i32::MAX as u32, "数量需要正整数");
                    let t = &mut p.tasks[self.selected];
                    let id = &key[7..];
                    if t.kind == "Stock" {
                        let i = id.parse::<usize>()?;
                        t.params["plans"][i]["target"] = json!(n);
                    } else {
                        t.params["drops"][id] = json!(n);
                    }
                }
                _ if key.starts_with("task-") => {
                    let task = &mut p.tasks[self.selected];
                    let f = catalog::spec(&task.kind)
                        .unwrap()
                        .fields
                        .iter()
                        .find(|f| f.key == &key[5..])
                        .unwrap();
                    if let Some(value) = f.parse(v).with_context(|| f.title)? {
                        if f.key == "filename" && task.kind.contains("Copilot") {
                            task.params[f.key] = json!(crate::copilot::canonical(v)?);
                        } else {
                            crate::editor::edit(task, Edit::Set(f.key, value))?;
                        }
                    } else if f.ty == "numbers" || f.ty == "strings" {
                        task.params[f.key] = json!([]);
                    } else {
                        task.params.as_object_mut().unwrap().remove(f.key);
                    }
                }
                _ => (),
            }
        }
        if let Some(key) = selected_shift {
            let task = &mut next.current_mut().tasks[self.selected];
            crate::editor::edit(task, Edit::Set("filename", key.clone()))?;
            changed = true;
        }
        if changed {
            // The file dialog, a pasted path and advanced JSON share one import
            // transaction. Don't reimport on unrelated edits to older profiles.
            if self.task().is_some_and(|t| {
                t.kind == "Infrast"
                    && (selected_shift.is_some()
                        || next.current().tasks[self.selected].params["filename"]
                            != t.params["filename"])
            }) {
                crate::choices::save_shift_selection(&mut next, self.selected)?;
                self.inputs.remove("task-filename");
                self.inputs.remove("raw");
            } else {
                next.save(&home())?;
            }
            if self.settings.current().id != next.current().id
                || self.settings.current().device != next.current().device
            {
                self.scan = Default::default();
            }
            self.settings = next;
        }
        self.dirty = false;
        Ok(())
    }
    fn path_picked(
        &mut self,
        key: &str,
        input: &Entity<InputState>,
        path: &std::path::Path,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        // Changing profile or task replaces the input while the dialog is open.
        if self.inputs.get(key).is_none_or(|(state, _)| state != input) {
            return;
        }
        if key == "task-filename" && self.task().is_some_and(|t| t.kind == "Infrast") {
            let Some(path) = path.to_str() else {
                self.notice = Some("排班表路径无法识别，请重命名后再选择".into());
                cx.notify();
                return;
            };
            self.dispatch(Act::Edit(Edit::Set("filename", json!(path))), window, cx);
        } else {
            input.update(cx, |s, cx| {
                s.set_value(path.to_string_lossy().to_string(), window, cx)
            });
        }
    }
    fn dispatch(&mut self, act: Act, window: &mut Window, cx: &mut Context<Self>) {
        self.queue_menu = None;
        if self.service.countdown().is_some() && self.confirm.is_none() && act != Act::Stop {
            return;
        }
        // Weekday taps change only the open task draft. A save shortcut
        // must never accept a destructive confirmation.
        let act = match (&mut self.confirm, act) {
            (Some(dialog), Act::TaskDay(i)) => {
                if let Some(day) = dialog.task.as_mut().and_then(|t| t.days.get_mut(i)) {
                    *day = !*day;
                    self.notice = None;
                    cx.notify();
                }
                return;
            }
            (Some(dialog), Act::Save) if dialog.task.is_some() => Act::Confirm,
            (Some(_), act @ (Act::Confirm | Act::Dismiss | Act::Stop)) => act,
            (Some(_), _) | (None, Act::TaskDay(_)) => return,
            (None, act) => act,
        };
        self.notice = None;
        let old = (
            self.page,
            self.selected,
            self.raw,
            self.inspector_tab,
            self.profile().id,
        );
        if let Err(e) = self.apply(act, window, cx) {
            self.notice = Some(format!("{e:#}"));
        }
        if old
            != (
                self.page,
                self.selected,
                self.raw,
                self.inspector_tab,
                self.profile().id,
            )
        {
            self.inspector_scroll = ScrollHandle::new();
        }
        self.sync_status(cx);
        cx.notify();
    }
    fn apply(&mut self, act: Act, window: &mut Window, cx: &mut Context<Self>) -> Result<()> {
        if act == Act::Stop {
            self.service.cancel();
            return Ok(());
        }
        if act == Act::Dismiss {
            self.confirm = None;
            return Ok(());
        }
        let confirmed = act == Act::Confirm;
        let act = if confirmed {
            if let Some(draft) = self.confirm.as_ref().and_then(|d| d.task.as_ref()) {
                ensure!(draft.days.contains(&true), "周计划至少需要选择一天");
                let mut next = self.settings.clone();
                let task = next
                    .current_mut()
                    .tasks
                    .get_mut(self.selected)
                    .filter(|task| task.id == draft.id)
                    .context("任务列表已更新，请取消后重试")?;
                task.name = draft.name.read(cx).value().trim().into();
                task.days = draft.days;
                next.save(&home())?;
                self.settings = next;
                self.confirm = None;
                return Ok(());
            }
            let Some(dialog) = self.confirm.take() else {
                return Ok(());
            };
            dialog.action
        } else {
            act
        };
        if self.settings.onboarding != Step::Complete
            && matches!(
                act,
                Act::NewProfile
                    | Act::Page(_)
                    | Act::Run(Mode::Run | Mode::Queue | Mode::LaunchGame)
                    | Act::Single
                    | Act::FromHere
                    | Act::Battle(_)
                    | Act::Daily(_)
                    | Act::Recognize(..)
                    | Act::Report(_)
            )
        {
            anyhow::bail!("请先完成或跳过初始化向导");
        }
        if self.temporary.is_some() || matches!(act, Act::Temporary(_)) {
            return self.temporary_action(act, confirmed, window, cx);
        }
        if matches!(act, Act::Shift(_)) || self.shift_editor.is_some() {
            return self.shift_action(act, window, cx);
        }
        if self.timer_tasks.is_some() {
            return self.timer_action(act);
        }
        if act == Act::NewProfile || self.profile_draft.is_some() {
            return self.profile_action(act, window, cx);
        }
        match &act {
            Act::Expand(key) => {
                self.toggle_dropdown(key, window, cx);
                return Ok(());
            }
            Act::RecruitTag(tag) => {
                if self.recruit_tags.contains(tag) {
                    self.recruit_tags.retain(|t| t != tag);
                } else {
                    ensure!(self.recruit_tags.len() < 5, "最多选择五个标签");
                    self.recruit_tags.push(tag.clone());
                }
                return Ok(());
            }
            Act::MultiFile => {
                self.flush(cx)?;
                let selected = self.selected;
                let profile = self.profile().id;
                let kind = self.task().context("请先选择作业任务")?.kind.clone();
                let paths = cx.prompt_for_paths(PathPromptOptions {
                    files: true,
                    directories: false,
                    multiple: true,
                    prompt: Some("添加作业".into()),
                });
                let weak = cx.entity().downgrade();
                window
                    .spawn(cx, async move |cx| {
                        if let Ok(Ok(Some(files))) = paths.await
                            && !files.is_empty()
                        {
                            let _ = cx.update(|w, cx| {
                                let _ = weak.update(cx, |this, cx| {
                                    if this.selected == selected
                                        && this.profile().id == profile
                                        && this.task().is_some_and(|t| t.kind == kind)
                                    {
                                        let entries = files
                                            .into_iter()
                                            .map(|p| p.to_string_lossy().into_owned())
                                            .collect();
                                        this.dispatch(Act::Edit(Edit::Script(entries)), w, cx);
                                    }
                                });
                            });
                        }
                    })
                    .detach();
                return Ok(());
            }
            Act::SkipGuide => {
                // Leave an incomplete form only on explicit skip. Valid edits are kept.
                if self.flush(cx).is_err() && self.settings.onboarding == Step::Device {
                    self.reset_fields();
                    self.notice = Some("设备输入不完整，已保留上一次的有效设置。".into());
                }
                return self.go_to(Step::Complete, cx);
            }
            Act::Guide(step) => return self.go_to(*step, cx),
            Act::RefreshPermissions => {
                self.refresh_permissions();
                return Ok(());
            }
            Act::RequestScreen => {
                ensure!(
                    self.profile().device.needs_screen_capture(),
                    "当前连接方式无需屏幕录制权限"
                );
                self.permissions.screen = Some(crate::permission::request_screen());
                return Ok(());
            }
            Act::RequestNotifications => {
                self.permissions.check_notifications(true);
                return Ok(());
            }
            Act::Browse(target, activities) => {
                self.close_dropdown();
                self.browse(*target, *activities, window, cx);
                return Ok(());
            }
            Act::CloseStage => {
                self.close_picker();
                return Ok(());
            }
            Act::FilterEvents | Act::OpenStages => {
                self.stage_filter(matches!(act, Act::FilterEvents), window, cx);
                return Ok(());
            }
            Act::Stage(code) if self.picker.target == Some(stages::Target::Stock) => {
                self.stock_stage = code.clone();
                self.close_picker();
                return Ok(());
            }
            Act::Save if self.picker.target.is_some() => {
                self.commit_stage(window, cx);
                if self.picker.target.is_some() {
                    anyhow::bail!("请选择关卡或按 Esc 取消输入");
                }
                return Ok(());
            }
            _ => (),
        }
        if matches!(act, Act::Discard) {
            self.reset_fields();
            return Ok(());
        }
        if let Act::Pick(key) = act {
            let input = self.inputs.get(&key).context("请重新选择文件")?.0.clone();
            let weak = cx.entity().downgrade();
            let prompt =
                if key == "task-filename" && self.task().is_some_and(|t| t.kind == "Infrast") {
                    "导入排班表"
                } else {
                    "选择"
                };
            let dialog = cx.prompt_for_paths(PathPromptOptions {
                files: true,
                directories: key == "launch",
                multiple: false,
                prompt: Some(prompt.into()),
            });
            window
                .spawn(cx, async move |cx| {
                    if let Ok(Ok(Some(paths))) = dialog.await
                        && let Some(path) = paths.first()
                    {
                        let _ = cx.update(|window, cx| {
                            let _ = weak.update(cx, |ui, cx| {
                                ui.path_picked(&key, &input, path, window, cx);
                            });
                        });
                    }
                })
                .detach();
            return Ok(());
        }
        if let Act::Edit(Edit::Set("filename", key)) = &act
            && self.page == Queue
            && self.task().is_some_and(|t| t.kind == "Infrast")
        {
            self.commit_fields(cx, Some(key))?;
            self.confirm = None;
            self.reset_fields();
            return Ok(());
        }
        self.flush(cx)?;
        if let Act::Recognize(tool, ref file) = act {
            return self.recognize(tool, file.as_deref(), window, cx);
        }
        if !confirmed && self.ask(&act, window, cx)? {
            return Ok(());
        }
        if let Act::Daily(action) = act {
            return self.daily_action(action, cx);
        }
        if let Act::Battle(action) = act {
            return self.battle_action(action, window, cx);
        }
        if self.page == Battle {
            match &act {
                Act::Edit(edit) => return self.battle_edit(edit.clone()),
                Act::Flag(
                    key @ ("formation"
                    | "assist_operbox"
                    | "add_trust"
                    | "ignore_requirements"
                    | "use_sanity_potion"),
                    value,
                ) => {
                    return self.battle_edit(Edit::Set(key, json!(value)));
                }
                _ => (),
            }
        }
        if matches!(
            act,
            Act::Page(_)
                | Act::Profile(_)
                | Act::Delete
                | Act::Select(_)
                | Act::Add(_)
                | Act::Remove
                | Act::Quick(_)
                | Act::Reset
                | Act::Raw
        ) {
            self.inspector_tab = 0;
            self.recruit_tags.clear();
        }
        if matches!(act, Act::Profile(_) | Act::Delete) {
            self.emulator = None;
        }
        self.close_dropdown();
        let show_editor = matches!(
            act,
            Act::Select(_)
                | Act::ChooseTask
                | Act::Add(_)
                | Act::Quick(_)
                | Act::Duplicate
                | Act::Remove
                | Act::Reset
        );
        let leave_picker = matches!(
            act,
            Act::Page(_)
                | Act::Profile(_)
                | Act::Delete
                | Act::Select(_)
                | Act::Add(_)
                | Act::Quick(_)
                | Act::Reorder(..)
                | Act::Report(_)
        );
        let mut next = self.settings.clone();
        let mut selection = self.selected;
        let mut deleted_profile = None;
        let p = next.current_mut();
        let mut save = true;
        match act {
            Act::TogglePush(channel, enabled) => {
                if let Some(destination) = p.push.get_mut(&channel) {
                    if enabled {
                        channel.normalize(&destination.target)?;
                    }
                    destination.enabled = enabled;
                } else {
                    ensure!(!enabled, "请先填写 {} 推送地址", channel.label());
                }
            }
            Act::TestPush(channel) => {
                self.test_push(channel, cx)?;
                save = false;
            }
            Act::ImportRoster => return self.choose_roster(cx),
            Act::ViewRoster(imported) => {
                self.roster.show_imported = imported;
                self.inputs.remove("aux-filter");
                return Ok(());
            }
            Act::CopyVideo => {
                let file = home()
                    .join("results")
                    .join(p.id.to_string())
                    .join("VideoRecognition.json");
                ensure!(file.is_file(), "找不到录像作业");
                cx.write_to_clipboard(ClipboardItem::new_string(
                    file.to_string_lossy().into_owned(),
                ));
                self.service.log("已复制录像作业路径");
                save = false;
            }
            Act::Report(tool) => {
                self.page = Results;
                self.report = tool;
                self.raw = false;
                save = false;
            }
            Act::Page(page) => {
                self.daily.open = false;
                if page != Battle {
                    self.battle.cancel();
                }
                self.page = page;
                self.raw = false;
                save = false;
            }
            Act::Profile(i) => {
                ensure!(i < next.profiles.len(), "该配置已不存在，请重新选择");
                next.selected = i;
                selection = 0;
                self.raw = false;
            }
            Act::Delete => {
                ensure!(next.profiles.len() > 1, "需要保留一套配置");
                deleted_profile = Some(next.current().id);
                next.profiles.remove(next.selected);
                next.selected = 0;
                selection = 0;
            }
            Act::RunLog(show) => {
                self.showing_log = show;
                self.adding_task = false;
                save = false;
            }
            Act::Select(i) => {
                selection = i;
                self.raw = false;
                save = false;
            }
            Act::Toggle(i) => p.tasks[i].enabled = !p.tasks[i].enabled,
            Act::ChooseTask => {
                self.adding_task = !self.adding_task;
                self.page = Queue;
                save = false;
            }
            Act::Add(kind) => {
                p.tasks.push(Task::draft(kind));
                if kind == "Infrast" {
                    self.inspector_tab = 1;
                }
                selection = p.tasks.len() - 1;
                self.page = Queue;
                self.raw = false;
            }
            Act::Duplicate => {
                let task = p.tasks[selection].duplicate();
                selection += 1;
                p.tasks.insert(selection, task);
            }
            Act::Remove => {
                p.remove_task(selection);
                selection = selection.min(p.tasks.len().saturating_sub(1));
                self.raw = false;
            }
            Act::Move(diff) => {
                let to = selection
                    .saturating_add_signed(diff as isize)
                    .min(p.tasks.len() - 1);
                p.tasks.swap(selection, to);
                selection = to;
            }
            Act::Reorder(from, to) => {
                ensure!(
                    from < p.tasks.len() && to < p.tasks.len(),
                    "任务列表已更新，请重试"
                );
                let item = p.tasks.remove(from);
                p.tasks.insert(to, item);
                if from != self.selected {
                    self.inspector_tab = 0;
                    self.recruit_tags.clear();
                    self.inspector_scroll = ScrollHandle::new();
                }
                selection = to;
                self.raw = false;
            }
            Act::Save => {
                self.service.status = "更改已保存".into();
                self.service.error = false;
            }
            Act::Raw => {
                self.raw = !self.raw;
                save = false;
            }
            Act::Reset => {
                let t = &mut p.tasks[selection];
                t.params = catalog::draft_params(&t.kind);
                t.enabled = false;
            }
            Act::Flag(k, on) => match k {
                "notify" => p.notify = on,
                "scheduled-power" => {
                    ensure!(
                        !on || confirmed && p.after_queue.power(),
                        "请先确认定时电源操作"
                    );
                    p.scheduled_power = on;
                }
                "back" => p.back_home = on,
                "sleep" => next.prevent_sleep = on,
                "launch-hidden" => p.device.launch_hidden = on,
                "gpu" => p.device.gpu = on,
                "pause" => p.device.pause = on,
                "lite" => p.device.lite = on,
                "gzip" => p.device.gzip = on,
                "launch-bluestacks" => {
                    ensure!(
                        device::desktop_controls(&p.device, self.emulator),
                        "请先选择 BlueStacks Desktop 并清空其他启动路径"
                    );
                    if on {
                        self.emulator = Some(device::BLUESTACK);
                        self.bluestacks_ports = crate::adb::bluestacks();
                        p.device.address =
                            crate::adb::preset_address(&p.device.address, &self.bluestacks_ports);
                        p.device.launch = model::BLUESTACKS_APP.into();
                        p.device.bluestacks_fullscreen = true;
                    } else {
                        p.device.clear_bluestacks();
                    }
                }
                "bluestacks-fullscreen" => {
                    ensure!(p.device.bluestacks(), "仅 BlueStacks Desktop 支持窗口操作");
                    p.device.bluestacks_fullscreen = on;
                }
                "dark" => next.dark = on,
                "bar" => next.menu_bar = on,
                "res" => next.auto_resource = on,
                "core" => next.auto_core = on,
                "auto-client" => next.auto_client = on,
                _ => p.tasks[selection].params[k] = json!(on),
            },
            Act::Choice(k, v) => {
                match k {
                    "core-channel" => {
                        ensure!(
                            !self.service.active.iter().chain(&self.service.waiting).any(
                                |j| matches!(
                                    j,
                                    Job::Update(
                                        Update::Check
                                            | Update::Install
                                            | Update::Setup
                                            | Update::Auto(true, _),
                                        _
                                    )
                                )
                            ),
                            "请等待当前核心更新完成或取消后切换渠道"
                        );
                        next.core_channel = Channel::parse(v)?;
                        self.service.core_result = None;
                        self.service.runtime_error = None;
                    }
                    "client" => p.device.client = v.into(),
                    "touch" => {
                        if v == "MacPlayTools" {
                            p.device.clear_bluestacks();
                            self.emulator = None;
                            self.bluestacks_ports.clear();
                        }
                        p.device.touch = v.into();
                    }
                    "capture" => p.device.capture = v.into(),
                    "policy" => {
                        p.scheduled_start = match v {
                            "skip" => model::ScheduledStart::Skip,
                            "interrupt" => model::ScheduledStart::Interrupt,
                            _ => model::ScheduledStart::Queue,
                        }
                    }
                    _ => {
                        let t = &mut p.tasks[selection];
                        let value = if let Some(n) = v.strip_prefix('#') {
                            json!(n.parse::<i32>()?)
                        } else {
                            json!(v)
                        };
                        crate::editor::edit(t, Edit::Set(k, value))?;
                    }
                }
            }
            Act::Timer => {
                let time = [8, 12, 18]
                    .into_iter()
                    .chain(0..24)
                    .map(|h| format!("{h:02}:00"))
                    .find(|time| p.timers.iter().all(|t| t.time != *time))
                    .unwrap_or_else(|| "08:00".into());
                p.timers.push(model::Timer::new(&time));
                self.timers_scroll.scroll_to_item(p.timers.len());
            }
            // flush() validated and committed time edits at their old indices.
            // Move complete records so one-shot state, last run and task IDs
            // all follow the row. Equal HH:MM values keep their manual order.
            Act::SortTimers => p.timers.sort_by(|a, b| a.time.cmp(&b.time)),
            Act::MoveTimer(from, to) => {
                ensure!(
                    from < p.timers.len() && to < p.timers.len(),
                    "定时列表已更新，请重试"
                );
                let timer = p.timers.remove(from);
                p.timers.insert(to, timer);
            }
            Act::TimerTasks(i) => {
                let timer = p.timers.get(i).context("该定时已删除")?;
                self.timer_tasks = Some(timer_tasks::Selection::new(i, timer, window, cx));
                save = false;
            }
            Act::RemoveTimer(i) => {
                p.timers.remove(i);
            }
            Act::Enable(i) => {
                if !p.timers[i].enabled {
                    p.check_timer(&p.timers[i])?;
                }
                p.timers[i].enabled = !p.timers[i].enabled;
            }
            Act::Once(i) => p.timers[i].once = !p.timers[i].once,
            Act::Day(i, d) => p.timers[i].days[d] = !p.timers[i].days[d],
            Act::AfterQueue(action) => {
                let previous = p.after_queue.power_action();
                p.after_queue.toggle_checked(action, &p.device)?;
                if previous != p.after_queue.power_action() {
                    p.scheduled_power = false;
                }
            }
            Act::Run(_) | Act::Single | Act::FromHere => {
                if self.settings.onboarding != Step::Complete {
                    ensure!(
                        self.service.active.is_none() && self.service.waiting.is_empty(),
                        "请等待当前操作结束"
                    );
                }
                let mode = if let Act::Run(m) = act { m } else { Mode::Run };
                let mut job = p.clone();
                if mode == Mode::LaunchGame {
                    job.tasks.clear();
                    job.timers.clear();
                    job.notify = false;
                    job.back_home = false;
                }
                if matches!(act, Act::Single) {
                    job.tasks = vec![p.tasks[selection].clone()];
                    job.tasks[0].enabled = true;
                    job.tasks[0].days = [true; 7];
                } else if act == Act::FromHere {
                    job.tasks.drain(..selection);
                }
                if !self.service.installed.active.ready() {
                    self.page = Updates;
                    self.reset_fields();
                    anyhow::bail!("请先安装官方运行库");
                }
                if mode == Mode::Connect
                    && job.device.needs_screen_capture()
                    && !crate::permission::screen_granted()
                {
                    anyhow::bail!(
                        "系统截图需要屏幕录制权限，请在「初始化向导 → 系统权限」授权，或改用兼容截图"
                    );
                }
                self.service.enqueue(Job::Run(Box::new(job), mode))?;
                if self.page == Queue && mode.runs_tasks() {
                    self.adding_task = false;
                    self.showing_log = true;
                }
                save = false;
            }
            Act::Quit if confirmed => {
                self.service.cancel();
                self.service.waiting.clear();
                cx.quit();
                return Ok(());
            }
            Act::CancelRest(id) => {
                self.service.revisits.retain(|r| r.profile != id);
                self.service.log("已取消本次智能休息轮换");
                save = false;
            }
            Act::ClearWaiting => {
                self.service.waiting.clear();
                save = false;
            }
            Act::Update(action) => {
                if let Update::App(repo, tag) = &action {
                    ensure!(
                        repo == crate::update::client::repository(&next)
                            && self
                                .service
                                .client
                                .available(&next)
                                .is_some_and(|r| r.tag == *tag && r.downloadable),
                        "发布信息已变化，请重新检查"
                    );
                    self.service.client.download_error = None;
                }
                self.service
                    .enqueue(Job::Update(action, next.core_channel))?;
                save = false;
            }
            Act::Client => {
                self.service.client.refresh(&next);
                save = false;
            }
            Act::Clear => {
                self.service.clear();
                save = false;
            }
            Act::Releases => {
                let repo = crate::update::client::repository(&next);
                ensure!(valid_repo(repo), "请填写 owner/repository");
                cx.open_url(&format!("https://github.com/{repo}/releases"));
                save = false;
            }
            Act::InstallClient(tag) if confirmed => {
                ensure!(
                    self.service.active.is_none()
                        && self.service.waiting.is_empty()
                        && self.service.revisits.is_empty(),
                    "请等任务结束，或先取消等待中的任务和智能休息轮换"
                );
                let now = chrono::Local::now();
                ensure!(
                    next.next(now)
                        .is_none_or(|(t, _)| t > now.naive_local() + chrono::Duration::minutes(1)),
                    "定时任务即将运行，请稍后再安装"
                );
                let prepared = self
                    .service
                    .client
                    .prepared
                    .as_mut()
                    .context("请先下载更新")?;
                prepared.install(&next, &tag)?;
                cx.quit();
                return Ok(());
            }
            Act::Reveal(folder) => {
                let dir = if folder == "results" {
                    home().join(folder).join(p.id.to_string())
                } else {
                    home().join(folder)
                };
                std::fs::create_dir_all(&dir)?;
                std::process::Command::new("/usr/bin/open")
                    .arg(dir)
                    .spawn()?;
                save = false;
            }
            Act::Open(url) => {
                cx.open_url(url);
                save = false;
            }
            Act::Export => {
                let dir = home().join("exports");
                let path = dir.join(format!(
                    "profile-{}-{}.json",
                    p.id,
                    chrono::Local::now().format("%Y%m%d-%H%M%S")
                ));
                model::write_json(&path, &p.clone().without_push())?;
                cx.reveal_path(&path);
                save = false;
            }
            Act::Import => {
                let dialog = cx.prompt_for_paths(PathPromptOptions {
                    files: true,
                    directories: false,
                    multiple: false,
                    prompt: Some("导入 MaaMac 或 Windows 配置".into()),
                });
                cx.spawn(async move |weak, cx| {
                    if let Ok(Ok(Some(paths))) = dialog.await
                        && let Some(path) = paths.first()
                    {
                        let _ = weak.update(cx, |ui, cx| {
                            if let Err(e) = ui.import(path, cx) {
                                ui.notice = Some(format!("{e:#}"));
                            }
                            cx.notify();
                        });
                    }
                })
                .detach();
                save = false;
            }
            Act::Detect => {
                p.device.validate()?;
                self.detect_devices(cx);
                save = false;
            }
            Act::Address(address) => p.device.address = address,
            Act::Stage(stage)
                if matches!(self.picker.target, Some(stages::Target::StockRow(_))) =>
            {
                let Some(stages::Target::StockRow(i)) = self.picker.target else {
                    unreachable!()
                };
                ensure!(!stage.is_empty(), "请指定关卡");
                crate::editor::edit(
                    &mut p.tasks[selection],
                    Edit::Item("plans", i, "stage", json!(stage)),
                )?;
            }
            Act::Stage(stage) => crate::editor::choose_fight_stage(
                &mut p.tasks[selection],
                stage,
                self.picker.target == Some(stages::Target::Backup),
            )?,
            Act::InspectorTab(i) => {
                self.inspector_tab = i;
                save = false;
            }
            Act::Preset(name) => {
                self.emulator = Some(name);
                p.device.touch = "maatouch".into();
                if name == device::BLUESTACK {
                    self.bluestacks_ports = crate::adb::bluestacks();
                    p.device.address =
                        crate::adb::preset_address(&p.device.address, &self.bluestacks_ports);
                } else {
                    p.device.clear_bluestacks();
                    self.bluestacks_ports.clear();
                }
                if name == "Android Studio"
                    && let Some(addr) = self.scan.online.iter().find(|s| s.starts_with("emulator-"))
                {
                    p.device.address = addr.clone();
                }
                if p.device.adb.is_empty()
                    && let Some(adb) = model::find_adb()
                {
                    p.device.adb = adb;
                }
            }
            Act::Edit(change) => {
                let t = &mut p.tasks[selection];
                if let Edit::Add(k, v) = &change
                    && let Some(name) = v["name"].as_str()
                {
                    self.index.choices.check_role(&t.params, k, name)?;
                }
                crate::editor::edit(t, change)?;
            }
            Act::EventPlan(ref item, _) | Act::Material(ref item) | Act::Forget(ref item) => {
                let t = &mut p.tasks[selection];
                let add = !matches!(act, Act::Forget(_));
                let n = if add {
                    self.text_value("aux-count", cx)
                        .parse::<u32>()
                        .context("请填写目标数量")?
                } else {
                    1
                };
                ensure!(n > 0 && n <= i32::MAX as u32, "数量应为正整数");
                if t.kind == "Stock" {
                    let stage = if let Act::EventPlan(_, stage) = &act {
                        stage.clone()
                    } else {
                        self.stock_stage.clone()
                    };
                    ensure!(!add || !stage.is_empty(), "请填写关卡");
                    let plans = t.params["plans"]
                        .as_array_mut()
                        .context("库存目标格式有误")?;
                    if !add {
                        plans.retain(|plan| plan["item"] != *item);
                    } else if let Some(plan) = plans.iter_mut().find(|p| p["item"] == *item) {
                        plan["target"] = json!(n);
                        plan["stage"] = json!(stage);
                    } else {
                        plans.push(json!({"item":item,"target":n,"stage":stage}));
                    }
                } else {
                    if add {
                        t.params["drops"][item] = json!(n);
                    } else if let Some(o) = t
                        .params
                        .get_mut("drops")
                        .and_then(serde_json::Value::as_object_mut)
                    {
                        o.remove(item);
                    }
                }
            }
            Act::Quick(what) => {
                let mut t = if what == "标签识别" {
                    Tool::Recruit.task(None)?
                } else {
                    let mut t = Task::new("Custom");
                    t.params = json!({"task_names":[what]});
                    t
                };
                t.enabled = false;
                p.tasks.push(t);
                selection = p.tasks.len() - 1;
                self.page = Queue;
                self.raw = false;
            }
            _ => (),
        }
        if save {
            next.save(&home())?;
            if let Some(id) = deleted_profile {
                self.service
                    .waiting
                    .retain(|j| !matches!(j, Job::Run(p, _) if p.id == id));
            }
            if next.dark != self.settings.dark {
                self.palette = Palette::new(next.dark);
                Theme::change(theme(next.dark), Some(window), cx);
                Theme::global_mut(cx).colors.primary = rgb(0x088777).into();
            }
            if self.profile().id != next.current().id {
                self.use_profiles(next);
                return Ok(());
            }
            if self.profile().device != next.current().device {
                self.scan = Default::default();
            }
            self.settings = next;
        }
        if show_editor {
            self.showing_log = false;
        }
        if leave_picker {
            self.adding_task = false;
        }
        if selection != self.selected && self.page == Queue {
            self.queue_scroll.scroll_to_item(selection);
        }
        self.selected = selection;
        self.reset_fields();
        Ok(())
    }
    fn import(&mut self, path: &std::path::Path, cx: &App) -> Result<()> {
        let (next, note) = crate::import::load(&self.settings, path)?;
        next.save(&home())?;
        self.use_profiles(next);
        self.service.log(note);
        self.sync_status(cx);
        Ok(())
    }
}
