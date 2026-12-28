use anyhow::{Context, Result, ensure};
use chrono::{DateTime, Datelike, Duration, Local, NaiveDate, NaiveTime, Timelike};
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};
use std::{
    collections::{BTreeMap, BTreeSet, HashMap, HashSet},
    fs,
    io::Write,
    path::{Path, PathBuf},
};
use uuid::Uuid;

use crate::{catalog, completion::AfterQueue, push};

pub fn background_test() -> bool {
    cfg!(test)
        || std::env::var_os("MAA_MAC_TEST").is_some()
        || std::env::var_os("MAA_MAC_SMOKE").is_some()
}

// Check before creating the instance lock or loading settings, including in
// subprocesses. A test invocation must never fall back to the production home.
pub fn validate_test_home() -> Result<()> {
    if background_test() {
        let dir =
            PathBuf::from(std::env::var_os("MAA_MAC_HOME").context("测试缺少临时 MAA_MAC_HOME")?);
        ensure!(
            dir.is_absolute() && !dir.is_symlink(),
            "测试目录必须是独立的绝对路径"
        );
        let root = dir.canonicalize()?;
        ensure!(
            root.parent() == Some(std::env::temp_dir().canonicalize()?.as_path())
                && root
                    .file_name()
                    .and_then(|s| s.to_str())
                    .is_some_and(|n| n.starts_with("maamac-test-"))
                && root.join(".maamac-test").is_file()
                && !root.join("settings.json").is_symlink(),
            "请使用 scripts/test_support.py 创建临时测试目录"
        );
    }
    Ok(())
}

#[cfg(test)]
pub fn home() -> PathBuf {
    // Unit tests may run in parallel, including when the caller exported
    // MAA_MAC_HOME. Each test thread owns a private, auto-cleaned directory.
    thread_local! {
        static DIR: tempfile::TempDir = tempfile::Builder::new().prefix("maamac-unit-").tempdir().expect("临时测试目录");
    }
    DIR.with(|dir| dir.path().to_path_buf())
}

#[cfg(not(test))]
pub fn home() -> PathBuf {
    std::env::var_os("MAA_MAC_HOME")
        .map(PathBuf::from)
        .unwrap_or_else(|| {
            PathBuf::from(std::env::var_os("HOME").expect("HOME"))
                .join("Library/Application Support/MaaMac")
        })
}

pub fn write_json(path: &Path, data: &impl Serialize) -> Result<()> {
    let parent = path.parent().context("没有上级目录")?;
    fs::create_dir_all(parent)?;
    let mut temp = tempfile::NamedTempFile::new_in(parent)?;
    serde_json::to_writer_pretty(&mut temp, data)?;
    writeln!(temp)?;
    temp.as_file().sync_all()?;
    temp.persist(path)?;
    Ok(())
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct Task {
    #[serde(default = "Uuid::new_v4")]
    pub id: Uuid,
    pub kind: String,
    pub enabled: bool,
    pub params: Value,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub name: String,
    #[serde(default = "every_day")]
    pub days: [bool; 7],
}

fn every_day() -> [bool; 7] {
    [true; 7]
}

impl Task {
    pub fn draft(kind: &str) -> Self {
        Self::with_params(kind, false, catalog::draft_params(kind))
    }
    pub fn new(kind: &str) -> Self {
        Self::with_params(kind, true, catalog::defaults(kind))
    }
    fn with_params(kind: &str, enabled: bool, params: Value) -> Self {
        Self {
            id: Uuid::new_v4(),
            kind: kind.into(),
            enabled,
            params,
            name: String::new(),
            days: every_day(),
        }
    }
    pub fn duplicate(&self) -> Self {
        Self {
            id: Uuid::new_v4(),
            enabled: false,
            ..self.clone()
        }
    }
    pub fn title(&self) -> String {
        if self.name.is_empty() {
            self.label().to_owned()
        } else {
            self.name.clone()
        }
    }
    pub fn label(&self) -> &'static str {
        catalog::label(&self.kind)
    }
    pub fn summary(&self) -> String {
        let p = &self.params;
        let s = |key: &str, fallback: &str| {
            p[key]
                .as_str()
                .filter(|s| !s.is_empty())
                .unwrap_or(fallback)
                .to_owned()
        };
        let n = |key: &str| p[key].as_i64().unwrap_or_default();
        match self.kind.as_str() {
            "Fight" => format!(
                "{}  ·  {}  ·  理智药 {}",
                p["stage"]
                    .as_str()
                    .map(|s| crate::stages::annihilation_name(s).unwrap_or(s))
                    .filter(|s| !s.is_empty())
                    .unwrap_or("上次作战"),
                p["times"]
                    .as_i64()
                    .map_or("不限次数".into(), |x| format!("{x} 次")),
                n("medicine")
            ),
            "StartUp" => s(
                "account_name",
                if p["start_game_enabled"] == true {
                    "自动启动游戏"
                } else {
                    "当前账号"
                },
            ),
            "Infrast" if !p["facility"].as_array().is_some_and(|a| !a.is_empty()) => {
                "请选择换班设施".into()
            }
            "Infrast" => format!(
                "{} 个设施  ·  {}% 心情阈值",
                p["facility"].as_array().map_or(0, Vec::len),
                (p["threshold"].as_f64().unwrap_or(0.3) * 100.).round()
            ),
            "Recruit" => {
                if n("times") == 0 {
                    "仅识别标签".into()
                } else if n("recruit_limit") > 0 {
                    format!("{} 次  ·  同时最多 {} 个", n("times"), n("recruit_limit"))
                } else {
                    format!(
                        "{} 次  ·  {}",
                        n("times"),
                        if p["refresh"] == true {
                            "自动刷新"
                        } else {
                            "保留标签"
                        }
                    )
                }
            }
            "Mall" => [
                ("visit_friends", "访问好友"),
                ("shopping", "信用购物"),
                ("credit_fight", "助战"),
            ]
            .iter()
            .filter_map(|(k, v)| (p[*k] == true).then_some(*v))
            .collect::<Vec<_>>()
            .join(" · "),
            "Award" => [
                ("award", "日常与周常"),
                ("mail", "邮件"),
                ("recruit", "限定寻访"),
                ("orundum", "合成玉"),
                ("mining", "挖矿"),
                ("specialaccess", "特许"),
                ("signinevent", "签到"),
            ]
            .iter()
            .filter_map(|(k, v)| (p[*k] == true).then_some(*v))
            .collect::<Vec<_>>()
            .join(" · "),
            "Roguelike" => {
                let theme = s("theme", "Phantom");
                let name = match theme.as_str() {
                    "Phantom" => "傀影",
                    "Mizuki" => "水月",
                    "Sami" => "萨米",
                    "Sarkaz" => "萨卡兹",
                    "JieGarden" => "界园",
                    "BlackFlow" => "黑流",
                    _ => &theme,
                };
                let mode = crate::editor::rogue_modes(&theme)
                    .into_iter()
                    .find(|(m, _)| *m == n("mode"))
                    .map_or("自定义", |(_, s)| s);
                format!("{name}  ·  {mode}  ·  {} 局", n("starts_count"))
            }
            "Stock" | "OperProgress" => {
                format!("{} 项计划", crate::editor::values(&p["plans"]).len())
            }
            "Copilot" | "ParadoxCopilot" if p["filename"].is_null() => format!(
                "{} 份作业",
                crate::editor::values(&p[crate::editor::script_key(&self.kind)]).len()
            ),
            "Copilot" | "SSSCopilot" | "ParadoxCopilot" | "VideoRecognition" => {
                s("filename", "请设置文件或列表")
            }
            _ => catalog::description(&self.kind).into(),
        }
    }
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct Timer {
    // Keeps controls attached to the same row across a reorder, even for
    // duplicate times. Schedules on disk need no extra field or migration.
    #[serde(skip, default = "Uuid::new_v4")]
    pub id: Uuid,
    pub enabled: bool,
    pub time: String,
    pub days: [bool; 7],
    #[serde(default)]
    pub once: bool,
    #[serde(default)]
    pub last: Option<NaiveDate>,
    // Missing on legacy timers. An empty explicit selection must never
    // broaden into "all" when its last task is removed.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub task_ids: Option<BTreeSet<Uuid>>,
}

impl Timer {
    pub fn new(time: &str) -> Self {
        Self {
            id: Uuid::new_v4(),
            enabled: false,
            time: time.into(),
            days: [true; 7],
            once: false,
            last: None,
            task_ids: None,
        }
    }
    pub fn includes(&self, task: &Task) -> bool {
        task.enabled
            && self
                .task_ids
                .as_ref()
                .is_none_or(|ids| ids.contains(&task.id))
    }
    pub fn valid(&self) -> Result<()> {
        let t = NaiveTime::parse_from_str(&self.time, "%H:%M")
            .context("请填写 24 小时制时间，例如 08:30")?;
        ensure!(
            self.time == t.format("%H:%M").to_string(),
            "时间请写作 HH:MM"
        );
        ensure!(self.days.contains(&true), "至少选择一天");
        Ok(())
    }
    fn applies(&self, date: NaiveDate) -> bool {
        self.enabled
            && self.last != Some(date)
            && self.days[date.weekday().num_days_from_monday() as usize]
    }
    pub fn due(&self, now: DateTime<Local>) -> bool {
        self.applies(now.date_naive()) && self.time == now.format("%H:%M").to_string()
    }
    pub fn next(&self, now: DateTime<Local>) -> Option<chrono::NaiveDateTime> {
        let time = NaiveTime::parse_from_str(&self.time, "%H:%M").ok()?;
        let minute = now.naive_local().with_second(0)?.with_nanosecond(0)?;
        (0..=7)
            .map(|d| now.date_naive() + Duration::days(d))
            .find(|&date| self.applies(date) && date.and_time(time) >= minute)
            .map(|d| d.and_time(time))
    }
}

pub const BLUESTACKS_APP: &str = "/Applications/BlueStacks Desktop.app";

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
#[serde(default)]
pub struct Device {
    pub client: String,
    pub touch: String,
    pub address: String,
    pub adb: String,
    pub capture: String,
    pub gpu: bool,
    pub pause: bool,
    pub lite: bool,
    pub gzip: bool,
    pub launch: String,
    pub launch_hidden: bool,
    pub bluestacks_fullscreen: bool,
    pub wait_seconds: u32,
}
pub fn find_adb() -> Option<String> {
    let android_sdk = std::env::var_os("HOME")
        .map(|h| PathBuf::from(h).join("Library/Android/sdk/platform-tools/adb"));
    [
        "/opt/homebrew/bin/adb",
        "/usr/local/bin/adb",
        "/Library/Application Support/BlueStacks_polar/MacOS/hd-adb",
        "/Applications/BlueStacks.app/Contents/MacOS/hd-adb",
        "/Applications/BlueStacks.app/Contents/MacOS/adb",
        "/Applications/MuMuPlayer.app/Contents/MacOS/adb",
        "/Applications/MuMuPlayer Pro.app/Contents/MacOS/adb",
        "/Applications/MuMuPlayerPro.app/Contents/MacOS/adb",
        "/Applications/NoxAppPlayer.app/Contents/MacOS/adb",
    ]
    .into_iter()
    .map(PathBuf::from)
    .chain(android_sdk)
    .find(|p| p.is_file())
    .map(|p| p.to_string_lossy().into_owned())
}
impl Default for Device {
    fn default() -> Self {
        let adb = find_adb().unwrap_or_else(|| "/opt/homebrew/bin/adb".into());
        Self {
            client: "Official".into(),
            touch: "maatouch".into(),
            address: "127.0.0.1:5555".into(),
            adb,
            capture: "MacSCK".into(),
            gpu: false,
            pause: false,
            lite: false,
            gzip: false,
            launch: String::new(),
            launch_hidden: false,
            bluestacks_fullscreen: false,
            wait_seconds: 10,
        }
    }
}
impl Device {
    pub fn hidden_launch(&self) -> bool {
        self.launch_hidden && !self.play() && !self.launch.is_empty()
    }

    pub fn bluestacks(&self) -> bool {
        !self.play() && Path::new(&self.launch).file_name() == Path::new(BLUESTACKS_APP).file_name()
    }

    pub fn clear_bluestacks(&mut self) {
        if self.bluestacks() {
            self.launch.clear();
        }
        self.bluestacks_fullscreen = false;
    }

    pub fn play(&self) -> bool {
        self.touch == "MacPlayTools"
    }
    pub fn needs_screen_capture(&self) -> bool {
        self.play() && self.capture == "MacSCK"
    }
    pub fn config(&self) -> &str {
        if self.play() {
            &self.capture
        } else if self.gzip {
            "Compatible"
        } else {
            "CompatMac"
        }
    }
    pub fn server(&self) -> &str {
        match self.client.as_str() {
            "YoStarEN" => "US",
            "YoStarJP" => "JP",
            "YoStarKR" => "KR",
            "txwy" => "CN",
            _ => "CN",
        }
    }
    pub fn validate(&self) -> Result<()> {
        ensure!(
            [
                "Official", "Bilibili", "txwy", "YoStarEN", "YoStarJP", "YoStarKR"
            ]
            .contains(&self.client.as_str()),
            "未知区服"
        );
        ensure!(
            ["MacPlayTools", "maatouch", "minitouch", "adb", "MaaFwAdb"]
                .contains(&self.touch.as_str()),
            "未知触控方式"
        );
        ensure!(
            ["MacSCK", "MacBGR", "CompatMac"].contains(&self.capture.as_str()),
            "未知截图方式"
        );
        ensure!(
            !self.address.is_empty()
                && !self.address.starts_with('-')
                && self
                    .address
                    .chars()
                    .all(|c| c.is_ascii_alphanumeric() || "_:.-[]".contains(c)),
            "请输入有效设备序列号或 IP:端口"
        );
        ensure!(self.wait_seconds <= 600, "等待时间不能超过 600 秒");
        ensure!(
            self.launch.is_empty()
                || (self.launch.starts_with('/') && self.launch.ends_with(".app")),
            "启动路径应指向 .app"
        );
        if !self.play() {
            ensure!(
                self.adb.starts_with('/')
                    && !self
                        .adb
                        .contains(['"', '\'', '`', '$', '\n', '\r', ';', '&', '|', '<', '>']),
                "请填写有效的 ADB 绝对路径"
            );
        }
        Ok(())
    }
}

#[derive(Debug, Default, Clone, Copy, Serialize, Deserialize, PartialEq, Eq)]
#[serde(rename_all = "snake_case")]
pub enum ScheduledStart {
    #[default]
    Queue,
    Skip,
    Interrupt,
}
impl ScheduledStart {
    pub fn key(self) -> &'static str {
        match self {
            Self::Queue => "queue",
            Self::Skip => "skip",
            Self::Interrupt => "interrupt",
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct Profile {
    pub id: Uuid,
    pub name: String,
    pub device: Device,
    pub tasks: Vec<Task>,
    #[serde(default, skip_serializing_if = "crate::copilot::Book::empty")]
    pub copilot: crate::copilot::Book,
    pub timers: Vec<Timer>,
    #[serde(default)]
    pub notify: bool,
    #[serde(default, skip_serializing_if = "BTreeMap::is_empty")]
    pub push: BTreeMap<push::Channel, push::Destination>,
    #[serde(default)]
    pub back_home: bool,
    #[serde(default)]
    pub after_queue: AfterQueue,
    /// Existing power choices were confirmed per manual run only.
    #[serde(default)]
    pub scheduled_power: bool,
    #[serde(default)]
    pub run_limit_minutes: u32,
    #[serde(default)]
    pub scheduled_start: ScheduledStart,
    #[serde(default)]
    pub reminder_minutes: u32,
}
impl Profile {
    /// Only the first-run example gets a starter queue and a sample time.
    pub fn new(name: &str) -> Self {
        let tasks = [
            "StartUp",
            "Fight",
            "Recruit",
            "Infrast",
            "Mall",
            "Award",
            "Roguelike",
        ]
        .into_iter()
        .map(|k| {
            let mut t = Task::new(k);
            t.enabled = matches!(k, "StartUp" | "Fight" | "Recruit" | "Infrast" | "Award");
            t
        })
        .collect();
        Self {
            tasks,
            timers: vec![Timer::new("08:00")],
            ..Self::blank(name)
        }
    }
    pub fn blank(name: &str) -> Self {
        Self {
            id: Uuid::new_v4(),
            name: name.into(),
            device: Device::default(),
            tasks: vec![],
            copilot: Default::default(),
            timers: vec![],
            notify: false,
            push: BTreeMap::new(),
            back_home: false,
            after_queue: AfterQueue::NONE,
            scheduled_power: false,
            run_limit_minutes: 0,
            scheduled_start: ScheduledStart::Queue,
            reminder_minutes: 0,
        }
    }
    /// Push credentials belong only in the original, local profile. Strip
    /// them from exported files, new profiles, imports and worker requests.
    pub fn without_push(mut self) -> Self {
        self.push.clear();
        self
    }
    pub fn set_push_target(&mut self, channel: push::Channel, input: &str) -> Result<()> {
        if input.trim().is_empty() {
            self.push.remove(&channel);
        } else {
            let target = channel.normalize(input)?;
            self.push.entry(channel).or_default().target = target.into();
        }
        Ok(())
    }
    pub fn duplicate(&self, name: String) -> Self {
        let mut copy = self.clone().without_push();
        copy.id = Uuid::new_v4();
        copy.name = name;
        copy.scheduled_power = false;
        let mut ids = HashMap::new();
        for task in &mut copy.tasks {
            let old = task.id;
            task.id = Uuid::new_v4();
            ids.insert(old, task.id);
        }
        for t in &mut copy.timers {
            t.enabled = false;
            t.last = None;
            if let Some(selected) = &mut t.task_ids {
                *selected = selected
                    .iter()
                    .filter_map(|id| ids.get(id).copied())
                    .collect();
            }
        }
        copy
    }
    pub fn remove_task(&mut self, index: usize) {
        let id = self.tasks.remove(index).id;
        for timer in &mut self.timers {
            if let Some(ids) = &mut timer.task_ids
                && ids.remove(&id)
                && ids.is_empty()
            {
                timer.enabled = false;
            }
        }
    }
    pub fn scheduled_after(&self) -> AfterQueue {
        if !self.scheduled_power
            && let Some(power) = self.after_queue.power_action()
        {
            self.after_queue.toggled(power)
        } else {
            self.after_queue
        }
    }

    pub fn has_tasks_for(&self, timer: &Timer) -> bool {
        self.tasks.iter().any(|task| timer.includes(task))
    }
    // Traverse the queue once, so simultaneous timers keep user order and
    // overlapping selections run only once. Never edit the persisted queue.
    fn scheduled_run(&self, timers: &[&Timer]) -> Self {
        let mut job = self.clone();
        job.timers.clear();
        job.tasks
            .retain(|task| timers.iter().any(|timer| timer.includes(task)));
        job
    }
    pub fn check_timer(&self, timer: &Timer) -> Result<()> {
        timer.valid()?;
        ensure!(
            self.has_tasks_for(timer),
            "请为此定时选择至少一项已启用的任务"
        );
        self.scheduled_run(&[timer]).check_run()
    }
    pub fn enabled_count(&self) -> usize {
        self.tasks.iter().filter(|t| t.enabled).count()
    }
    pub fn reminder(&self, now: DateTime<Local>) -> Option<String> {
        if self.reminder_minutes == 0 {
            return None;
        }
        let when = now + Duration::minutes(i64::from(self.reminder_minutes));
        self.timers
            .iter()
            .any(|t| t.due(when) && self.has_tasks_for(t))
            .then(|| format!("{} 将在 {} 运行", self.name, when.format("%H:%M")))
    }
    pub(crate) fn validate_task_ids(&self) -> Result<()> {
        let mut ids = HashSet::new();
        ensure!(
            self.tasks.iter().all(|t| ids.insert(t.id)),
            "配置「{}」中有重复的任务 ID",
            self.name
        );
        Ok(())
    }
    pub fn validate(&self) -> Result<()> {
        ensure!(!self.name.trim().is_empty(), "配置名称不能为空");
        ensure!(self.reminder_minutes <= 120, "提前提醒应为 0 至 120 分钟");
        ensure!(self.run_limit_minutes <= 10080, "最长执行时间不能超过 7 天");
        self.device.validate()?;
        for timer in &self.timers {
            timer.valid()?;
        }
        self.validate_task_ids()?;
        self.copilot.validate()?;
        for task in &self.tasks {
            ensure!(
                task.days.contains(&true),
                "「{}」至少需要选择一天",
                task.title()
            );
            ensure!(
                catalog::known(&task.kind) && task.params.is_object(),
                "未知任务或参数类型错误 · {}",
                task.kind
            );
        }
        Ok(())
    }
    pub fn check_run(&self) -> Result<()> {
        self.validate()?;
        ensure!(self.enabled_count() > 0, "请至少启用一项任务");
        for task in self.tasks.iter().filter(|t| t.enabled) {
            catalog::validate(task).with_context(|| task.label())?;
        }
        Ok(())
    }
    pub fn params(&self, t: &Task) -> Value {
        let mut p = t.params.clone();
        if matches!(t.kind.as_str(), "StartUp" | "CloseDown" | "Fight") {
            p["client_type"] = json!(self.device.client);
        }
        if matches!(t.kind.as_str(), "Fight" | "Recruit") {
            p["server"] = json!(self.device.server());
        }
        if let Some(o) = p.as_object_mut() {
            o.remove("enable");
            o.remove("backup_stages");
            if t.kind == "Fight" {
                // Older cards can omit series. MaaCore would otherwise use a single run.
                o.entry("series")
                    .or_insert_with(|| json!(catalog::default_series("Fight")));
            }
            for key in [
                "visit_friends_once",
                "credit_fight_once",
                "plan_by_time",
                "cycle_plan",
                "smart_rest",
                "extend_medicine",
                "inventory_target",
                "assist_operbox",
                "use_imported_roster",
            ] {
                o.remove(key);
            }
            if t.kind == "Infrast" && t.params["mode"] != 10000 {
                o.remove("plan_index");
                o.remove("filename");
            }
            if t.kind == "Recruit" {
                o.remove("recruit_limit");
                for (flag, k) in [
                    ("preserve_enabled", "preserve_tags"),
                    ("prefer_enabled", "first_tags"),
                ] {
                    if o.remove(flag) == Some(json!(false)) {
                        o.insert(k.into(), json!([]));
                    }
                }
            }
            if t.kind == "Recruit" && t.params["times"] == 0 {
                o.insert("confirm".into(), json!([]));
                for key in ["refresh", "expedite", "set_time"] {
                    o.insert(key.into(), json!(false));
                }
            }
            if crate::roster::needed(t) {
                o.insert(
                    "operbox_data_path".into(),
                    json!(crate::roster::selected(self.id, &t.params)),
                );
            }
            if t.kind == "Copilot" && t.params["formation"] != true {
                for key in [
                    "formation_index",
                    "user_additional",
                    "support_unit_usage",
                    "support_unit_name",
                    "add_trust",
                    "ignore_requirements",
                    "operbox_data_path",
                ] {
                    o.remove(key);
                }
            }
            if t.kind == "Copilot" && t.params["support_unit_usage"] != 2 {
                o.remove("support_unit_name");
            }
            if t.kind == "Roguelike" {
                o.retain(|k, _| crate::editor::rogue_active(&t.params, k));
                for k in [
                    "monthly_squad_auto_iterate",
                    "monthly_squad_check_comms",
                    "deep_exploration_auto_iterate",
                ] {
                    if crate::editor::rogue_active(&t.params, k) {
                        o.entry(k).or_insert(json!(true));
                    }
                }
                for (flag, prefix) in [
                    ("blackflow_flight", ""),
                    ("blackflow_prep_flight", "collectible_mode_"),
                ] {
                    if o.remove(flag) == Some(json!(true)) {
                        o.insert(format!("{prefix}squad"), json!("特勤分队"));
                        o.insert(format!("{prefix}roles"), json!("稳扎稳打"));
                        o.insert(
                            format!("{prefix}core_char_list"),
                            json!([{"name":"机械师","use_support":false}]),
                        );
                    }
                }
            }
        }
        p
    }
}

#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Onboarding {
    #[default]
    Welcome,
    Runtime,
    Device,
    Permissions,
    Test,
    Complete,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(default)]
pub struct Settings {
    pub onboarding: Onboarding,
    pub version: u32,
    pub profiles: Vec<Profile>,
    pub selected: usize,
    pub auto_resource: bool,
    pub auto_core: bool,
    pub core_channel: crate::update::Channel,
    pub app_repo: String,
    pub auto_client: bool,
    pub dark: bool,
    pub menu_bar: bool,
    pub prevent_sleep: bool,
    pub update_hours: u32,
}
impl Default for Settings {
    fn default() -> Self {
        Self {
            onboarding: Onboarding::default(),
            version: 1,
            profiles: vec![Profile::new("日常托管")],
            selected: 0,
            auto_resource: true,
            auto_core: false,
            core_channel: Default::default(),
            app_repo: String::new(),
            auto_client: true,
            dark: false,
            menu_bar: false,
            prevent_sleep: true,
            update_hours: 6,
        }
    }
}
impl Settings {
    pub fn current(&self) -> &Profile {
        &self.profiles[self.selected]
    }
    pub fn current_mut(&mut self) -> &mut Profile {
        &mut self.profiles[self.selected]
    }
    pub fn validate(&self) -> Result<()> {
        ensure!(
            self.version == 1 && self.selected < self.profiles.len(),
            "配置版本或索引不正确"
        );
        ensure!(
            (1..=168).contains(&self.update_hours),
            "更新间隔应为 1 至 168 小时"
        );
        let (mut ids, mut names) = (HashSet::new(), HashSet::new());
        for p in &self.profiles {
            p.validate()?;
            ensure!(
                ids.insert(p.id) && names.insert(p.name.trim()),
                "配置名称或 ID 重复"
            );
        }
        Ok(())
    }
    pub fn load(dir: &Path) -> Result<Self> {
        let path = dir.join("settings.json");
        let s: Self = match fs::read(&path) {
            Ok(b) => serde_json::from_slice(&b)
                .with_context(|| format!("无法读取 {}，已保留原文件", path.display()))?,
            Err(e) if e.kind() == std::io::ErrorKind::NotFound => Self::default(),
            Err(e) => return Err(e.into()),
        };
        s.validate()?;
        Ok(s)
    }
    pub fn save(&self, dir: &Path) -> Result<()> {
        self.validate()?;
        write_json(&dir.join("settings.json"), self)
    }
    // Commit claims before dispatch so a relaunch in the same minute cannot replay a job.
    pub fn claim(&mut self, now: DateTime<Local>, dir: &Path) -> Result<Vec<Profile>> {
        if !self
            .profiles
            .iter()
            .any(|p| p.timers.iter().any(|t| t.due(now)))
        {
            return Ok(vec![]);
        }
        let mut next = self.clone();
        let mut jobs = vec![];
        for p in &mut next.profiles {
            let due: Vec<_> = p.timers.iter().filter(|t| t.due(now)).collect();
            if due.is_empty() {
                continue;
            }
            let job = p.scheduled_run(&due);
            for t in &mut p.timers {
                if t.due(now) {
                    t.last = Some(now.date_naive());
                    if t.once {
                        t.enabled = false;
                    }
                }
            }
            if !job.tasks.is_empty() {
                jobs.push(job);
            }
        }
        next.save(dir)?;
        *self = next;
        Ok(jobs)
    }
    pub fn next(&self, now: DateTime<Local>) -> Option<(chrono::NaiveDateTime, &str)> {
        self.profiles
            .iter()
            .flat_map(|p| {
                p.timers
                    .iter()
                    .filter(move |t| p.has_tasks_for(t))
                    .filter_map(move |t| t.next(now).map(|n| (n, p.name.as_str())))
            })
            .min_by_key(|j| j.0)
    }
}

#[cfg(test)]
#[test]
fn unit_tests_get_private_homes_even_without_an_explicit_override() {
    let dir = home();
    assert!(dir.starts_with(std::env::temp_dir()));
    assert!(background_test());
    let other = std::thread::spawn(|| {
        let d = home();
        assert!(d.exists());
        assert_eq!(d, home());
        d
    })
    .join()
    .unwrap();
    assert_ne!(dir, other);
    assert!(!other.exists());
}
