//! A single queue arbitrates manual runs, schedules and runtime maintenance.
pub mod execution;
use crate::engine::progress;
use crate::{
    completion::{AfterAction, AfterQueue, GRACE_SECONDS},
    engine::{COPILOT_COMPLETED, COPILOT_CURRENT, Mode, QUEUE_COMPLETED, Request},
    model::{Profile, ScheduledStart, Settings, home},
    push, rest,
    update::{self, Action, Channel, Installation},
};
use anyhow::{Context, Result, ensure};
use chrono::Local;
use execution::Execution;
use std::{
    collections::VecDeque,
    fs::{self, OpenOptions},
    io::{BufRead, BufReader, Write},
    process::{Command, Stdio},
    sync::{
        Arc,
        atomic::{AtomicBool, Ordering},
        mpsc::{self, Receiver, Sender},
    },
    thread,
    time::{Duration, Instant},
};

#[derive(Clone)]
pub enum Job {
    Run(Box<Profile>, Mode),
    Update(Action, Channel),
}
impl Job {
    pub fn title(&self) -> String {
        match self {
            Self::Run(p, mode) if mode.uses_completion() => {
                let title = match mode {
                    Mode::Scheduled => "定时运行",
                    Mode::Temporary(_) => "临时启动",
                    _ => "执行队列",
                };
                let mut text = format!("{} · {title}", p.name);
                if p.after_queue != AfterQueue::NONE {
                    text.push_str(&format!(" · 完成后{}", p.after_queue.label()));
                }
                text
            }
            Self::Run(p, m) => format!(
                "{} · {}",
                p.name,
                match m {
                    Mode::Rest(_) => "智能休息轮换",
                    Mode::Verify => "验证队列",
                    Mode::BattleVerify => "验证作业",
                    Mode::Battle => "执行作业",
                    Mode::Connect => "测试连接",
                    Mode::LaunchGame => "只启动明日方舟",
                    _ => "执行任务",
                }
            ),
            Self::Update(a, channel) => match a {
                Action::Check => return format!("检查更新 · {}", channel.label()),
                Action::Install => return format!("安装核心 · {}", channel.label()),
                Action::Setup => return format!("准备核心与游戏资源 · {}", channel.label()),
                Action::Resource => "同步资源",
                Action::Rollback => "回退版本",
                Action::App(..) => "客户端更新",
                Action::Auto(..) => "自动更新",
            }
            .into(),
        }
    }
}
enum Message {
    Info(String),
    Node(uuid::Uuid, progress::Status),
    EmulatorClosed(String, AfterAction),
    Rest(rest::Plan),
    CopilotCompleted(usize),
    CopilotCurrent(Option<usize>),
    PushFailure(String),
    Transfer(update::Transfer),
    ClientReady(update::client::Prepared),
    End(Result<Finished>),
}
enum Finished {
    Done(String),
    Stopped,
    // The worker ran device tasks and exited successfully. The resident
    // service owns the countdown and arbitrates any newly queued work.
    HostAction,
}
// A check belongs to the exact device, runtime and (for verification) task list tested.
struct Check {
    id: uuid::Uuid,
    runtime: update::Runtime,
    device: crate::model::Device,
    tasks: Option<serde_json::Value>,
    passed: bool,
    message: String,
}
impl Check {
    fn new(p: &Profile, mode: Mode, rt: &update::Runtime, passed: bool, message: String) -> Self {
        Self {
            id: p.id,
            runtime: rt.clone(),
            device: p.device.clone(),
            tasks: (mode == Mode::Verify).then(|| serde_json::json!((&p.tasks, p.back_home))),
            passed,
            message: if passed {
                message
            } else {
                message
                    .rsplit_once("Error: ")
                    .map_or(message.clone(), |(_, text)| text.to_owned())
            },
        }
    }
    fn matches(&self, p: &Profile, rt: &update::Runtime) -> bool {
        self.id == p.id
            && &self.runtime == rt
            && self.device == p.device
            && self
                .tasks
                .as_ref()
                .is_none_or(|t| *t == serde_json::json!((&p.tasks, p.back_home)))
    }
}

pub struct Service {
    connection: Option<Check>,
    verification: Option<Check>,
    pub installed: Installation,
    pub waiting: VecDeque<Job>,
    pub active: Option<Job>,
    copilot_current: Option<usize>,
    pub run: Option<Execution>,
    pub logs: VecDeque<(String, String)>,
    pub status: String,
    pub error: bool,
    pub runtime_error: Option<String>,
    pub core_result: Option<(Channel, bool, String)>,
    pub transfer: Option<update::Transfer>,
    pub client: update::client::State,
    pub revisits: Vec<rest::Revisit>,
    planned: Option<rest::Revisit>,
    pending: Option<(AfterAction, Instant)>,
    stop: Arc<AtomicBool>,
    rx: Receiver<Message>,
    tx: Sender<Message>,
    last_check: Option<Instant>,
    last_minute: i64,
}
impl Service {
    pub fn new() -> Result<Self> {
        let (tx, rx) = mpsc::channel();
        let installed = update::installed()?;
        let mut s = Self {
            installed,
            connection: None,
            verification: None,
            waiting: VecDeque::new(),
            active: None,
            copilot_current: None,
            run: None,
            logs: VecDeque::new(),
            status: String::new(),
            error: false,
            runtime_error: None,
            core_result: None,
            transfer: None,
            client: Default::default(),
            revisits: Vec::new(),
            planned: None,
            pending: None,
            stop: Arc::default(),
            rx,
            tx,
            last_check: None,
            last_minute: -1,
        };
        if let Ok(text) = fs::read_to_string(home().join("history.log")) {
            s.logs = text
                .lines()
                .rev()
                .take(300)
                .filter_map(|l| l.split_once('\t').map(|(t, m)| (t.into(), m.into())))
                .collect();
        }
        s.status = if s.installed.active.ready() {
            "就绪"
        } else {
            "请先安装 MaaCore"
        }
        .into();
        Ok(s)
    }
    pub fn log(&mut self, msg: impl Into<String>) {
        self.status = self.record(msg.into());
        self.error = false;
    }
    // A delayed push failure belongs in history, never in the current job's
    // status or error flag. Another job may already be running.
    fn record(&mut self, msg: String) -> String {
        let text = msg.replace(['\r', '\n', '\t'], " ");
        let now = Local::now().format("%m-%d %H:%M:%S").to_string();
        let path = home().join("history.log");
        if path.metadata().is_ok_and(|m| m.len() > 2 << 20) {
            let _ = fs::rename(&path, home().join("history.previous.log"));
        }
        if let Ok(mut file) = OpenOptions::new().create(true).append(true).open(&path) {
            let _ = writeln!(file, "{now}\t{text}");
        }
        self.logs.push_front((now, text.clone()));
        self.logs.truncate(500);
        text
    }
    pub fn fail(&mut self, msg: impl Into<String>) {
        self.log(msg);
        self.error = true;
    }
    fn job_log(&mut self, text: impl Into<String>) {
        self.log(text);
        if let Some(run) = &mut self.run
            && run.status == progress::Status::Running
        {
            run.logs.push_front(self.logs[0].clone());
        }
    }

    fn running_queue(&mut self) -> Option<&mut Execution> {
        self.run
            .as_mut()
            .filter(|run| run.status == progress::Status::Running)
    }

    pub fn clear(&mut self) {
        if self.running_queue().is_none() {
            self.run = None;
        }
        self.logs.clear();
        let _ = fs::remove_file(home().join("history.log"));
    }
    pub fn check(&self, p: &Profile, mode: Mode) -> Option<(bool, &str)> {
        let last = match mode {
            Mode::Connect => self.connection.as_ref(),
            Mode::Verify => self.verification.as_ref(),
            _ => None,
        }?;
        last.matches(p, &self.installed.active)
            .then_some((last.passed, last.message.as_str()))
    }
    pub fn enqueue(&mut self, mut job: Job) -> Result<()> {
        if let Job::Run(ref mut p, mode) = job {
            if mode.runs_tasks() || matches!(mode, Mode::Verify | Mode::BattleVerify) {
                p.check_run()?;
            }
            if !mode.is_user_queue() {
                p.push.clear();
            }
            p.after_queue = mode.completion(p);
            p.after_queue.check(&p.device)?;
            if mode == Mode::LaunchGame {
                p.device.validate()?;
                ensure!(p.device.bluestacks(), "请先开启蓝叠 Desktop 自动启动");
            }
            ensure!(self.installed.active.ready(), "请先在更新中心安装 MaaCore");
            match mode {
                Mode::Connect => self.connection = None,
                Mode::Verify => self.verification = None,
                _ => (),
            }
            if matches!(self.active, Some(Job::Update(Action::Auto(..), _))) {
                self.stop.store(true, Ordering::Relaxed);
            }
        } else {
            ensure!(
                !self
                    .active
                    .iter()
                    .chain(&self.waiting)
                    .any(|j| matches!(j, Job::Update(..))),
                "已有更新正在进行或等待"
            );
        }
        self.log(format!("已排队 · {}", job.title()));
        self.waiting.push_back(job);
        Ok(())
    }
    fn dispatch_scheduled(&mut self, profiles: Vec<Profile>) {
        let mut priority = 0;
        for p in profiles {
            let busy = self.active.is_some() || !self.waiting.is_empty();
            let policy = p.scheduled_start;
            if busy && policy == ScheduledStart::Skip {
                self.log(format!("已按忙时策略跳过 · {}", p.name));
                continue;
            }
            // A disabled or inapplicable replacement must never stop the active task.
            if policy == ScheduledStart::Interrupt && busy {
                let mut preview = p.clone();
                let events = crate::calendar::events(&self.installed.active);
                let calendar =
                    crate::calendar::Calendar::new(&events, &p.device.client, chrono::Utc::now());
                calendar.apply(&mut preview, |_| {});
                if crate::data::expand(&preview, false).is_empty() {
                    self.log(format!("今日无适用任务，保留当前队列 · {}", p.name));
                    continue;
                }
            }
            if let Err(e) = self.enqueue(Job::Run(Box::new(p), Mode::Scheduled)) {
                self.fail(format!("定时启动失败 · {e:#}"));
                continue;
            }
            if policy == ScheduledStart::Interrupt {
                let job = self.waiting.pop_back().expect("enqueue appended a job");
                self.waiting.insert(priority, job);
                priority += 1;
                if matches!(self.active, Some(Job::Run(_, mode)) if mode.runs_tasks())
                    && !self.stop.load(Ordering::Relaxed)
                {
                    self.cancel();
                }
            }
        }
    }
    pub fn cancel(&mut self) {
        if self.active.is_some() {
            let countdown = self.countdown();
            self.stop.store(true, Ordering::Relaxed);
            if let Some((action, _)) = countdown {
                self.job_log(format!("已取消{}", action.label()));
            } else {
                self.job_log("正在停止当前任务…");
            }
        }
    }
    fn start(&mut self, job: Job, prevent_sleep: bool) {
        if let Job::Run(p, mode) = &job
            && (mode.runs_tasks() || *mode == Mode::LaunchGame)
        {
            // Another account on this emulator or a newer base run supersedes the observation.
            self.revisits.retain(|r| {
                r.device.address != p.device.address
                    || (r.profile == p.id
                        && !p.tasks.iter().any(|t| {
                            t.enabled
                                && matches!(t.kind.as_str(), "Infrast" | "CloseDown" | "StartUp")
                        }))
            });
        }
        let tx = self.tx.clone();
        let runtime = self.installed.active.clone();
        self.stop = Arc::default();
        let stop = self.stop.clone();
        if let Some(run) = Execution::new(&job) {
            self.run = Some(run);
        }
        self.active = Some(job.clone());
        self.job_log(format!("开始 · {}", job.title()));
        thread::spawn(move || {
            let result = std::panic::catch_unwind(|| match job {
                Job::Run(p, mode) => execute(
                    Request {
                        runtime,
                        profile: (*p).without_push(),
                        mode,
                    },
                    &stop,
                    &tx,
                    prevent_sleep,
                ),
                Job::Update(action, channel) => {
                    update::run_with_stop(action, channel, &stop, |event| {
                        let _ = tx.send(match event {
                            update::Progress::Prepared(app) => Message::ClientReady(app),
                            update::Progress::Step(msg) => Message::Info(msg),
                            update::Progress::Transfer(t) => Message::Transfer(t),
                        });
                    })
                    .map(Finished::Done)
                }
            })
            .unwrap_or_else(|_| Err(anyhow::anyhow!("后台作业异常退出")));
            let _ = tx.send(Message::End(result));
        });
    }
    pub fn countdown(&self) -> Option<(AfterAction, u64)> {
        let (action, deadline) = self.pending?;
        (action.power() && !self.stop.load(Ordering::Relaxed)).then(|| {
            let remaining = deadline.saturating_duration_since(Instant::now());
            (action, remaining.as_secs_f64().ceil() as u64)
        })
    }

    fn prepare_action(&mut self, text: String, action: AfterAction) {
        let grace = if action.power() { GRACE_SECONDS } else { 0 };
        self.pending = Some((action, Instant::now() + Duration::from_secs(grace)));
        self.job_log(format!("{text}，准备{}", action.label()));
    }

    fn finish_queue(&mut self, settings: &Settings, editing: bool) {
        let Some((action, deadline)) = self.pending else {
            return;
        };
        let Some(Job::Run(profile, mode @ (Mode::Queue | Mode::Temporary(_) | Mode::Scheduled))) =
            self.active.as_ref()
        else {
            self.pending = None;
            return;
        };
        let saved_after = match mode {
            Mode::Temporary(saved) => *saved,
            _ => profile.after_queue,
        };
        let reason = if self.stop.load(Ordering::Relaxed) {
            Some("用户已取消")
        } else if !self.waiting.is_empty() {
            Some("还有任务等待运行")
        } else if action.power() && editing {
            Some("有未保存的编辑或待确认操作")
        } else if !settings.profiles.iter().any(|p| {
            p.id == profile.id && mode.completion(p) == saved_after && p.device == profile.device
        }) {
            Some("配置已更改")
        } else {
            None
        };
        if let Some(reason) = reason {
            self.pending = None;
            let text = format!(
                "{} · 队列已完成，跳过{} · {reason}",
                profile.name,
                action.label()
            );
            let _ = self.tx.send(Message::End(Ok(Finished::Done(text))));
            return;
        }
        if Instant::now() < deadline {
            return;
        }
        self.pending = None;
        let (name, device) = (profile.name.clone(), profile.device.clone());
        let next = if action == AfterAction::CloseEmulator {
            profile.after_queue.power_action()
        } else {
            None
        };
        // For unattended runs the final log entry must distinguish an accepted
        // quit request from a confirmed exit.
        let wait_for_exit = next.is_some() || *mode == Mode::Scheduled;
        let (tx, stop) = (self.tx.clone(), self.stop.clone());
        thread::spawn(move || {
            let result = std::panic::catch_unwind(|| action.perform(&device, &stop, wait_for_exit))
                .unwrap_or_else(|_| Err(anyhow::anyhow!("完成后操作异常退出")))
                .with_context(|| format!("{name} · 队列已完成，{}失败", action.label()));
            let message = match (result, next) {
                (Ok(text), Some(power)) => {
                    Message::EmulatorClosed(format!("{name} · {text}"), power)
                }
                (result, _) => {
                    Message::End(result.map(|text| Finished::Done(format!("{name} · {text}"))))
                }
            };
            let _ = tx.send(message);
        });
    }

    fn same_battle_row(&self, profile: &Profile, index: usize) -> bool {
        let Some(Job::Run(run, Mode::Battle)) = &self.active else {
            return false;
        };
        let rows = &run.copilot.items;
        !self.stop.load(Ordering::Relaxed)
            && run.copilot.multi
            && run.id == profile.id
            && rows.len() == profile.copilot.items.len()
            && rows
                .get(index)
                .is_some_and(|row| row.checked && Some(row) == profile.copilot.items.get(index))
    }

    pub fn current_battle_row(&self, profile: &Profile) -> Option<usize> {
        self.copilot_current
            .filter(|&i| self.same_battle_row(profile, i))
    }

    fn copilot_completed(&mut self, settings: &mut Settings, index: usize) {
        let Some(Job::Run(run, Mode::Battle)) = &self.active else {
            return;
        };
        let Some(id) = settings.profiles.iter().position(|p| p.id == run.id) else {
            return;
        };
        if !self.same_battle_row(&settings.profiles[id], index) {
            return;
        }
        let mut next = settings.clone();
        next.profiles[id].copilot.items[index].checked = false;
        match next.save(&home()) {
            Ok(()) => *settings = next,
            Err(e) => self.fail(format!("未能保存作业通关进度 · {e:#}")),
        }
    }

    pub fn tick(&mut self, settings: &mut Settings, editing: bool) -> bool {
        let mut changed = self.client.tick(settings);
        while let Ok(msg) = self.rx.try_recv() {
            changed = true;
            match msg {
                Message::CopilotCompleted(row) => self.copilot_completed(settings, row),
                Message::CopilotCurrent(row) => self.copilot_current = row,
                Message::PushFailure(text) => {
                    self.record(text);
                }
                Message::Rest(plan) => {
                    if let Some(Job::Run(p, mode)) = &self.active
                        && mode.runs_queue()
                    {
                        self.planned = rest::Revisit::new(p, plan);
                    }
                }
                Message::EmulatorClosed(text, power) => {
                    // Recheck the full profile, queued work and cancellation in
                    // finish_queue before showing or completing the countdown.
                    self.prepare_action(text, power);
                }
                Message::Node(id, status) => {
                    if let Some(run) = self.running_queue() {
                        run.update(id, status);
                    }
                }
                Message::Info(m) => {
                    self.transfer = None;
                    self.job_log(m);
                }
                Message::Transfer(t) => self.transfer = Some(t),
                Message::ClientReady(app) => {
                    if app.repo == update::client::repository(settings)
                        && !self.stop.load(Ordering::Relaxed)
                    {
                        self.client.prepared = Some(app);
                    }
                }
                Message::End(r) => {
                    self.transfer = None;
                    self.copilot_current = None;
                    if let Some(revisit) = self.planned.take()
                        && matches!(r, Ok(Finished::Done(_)))
                        && !self.stop.load(Ordering::Relaxed)
                        && let Some(Job::Run(p, _)) = &self.active
                        && p.after_queue == AfterQueue::NONE
                        && !p.tasks.iter().any(|t| t.enabled && t.kind == "CloseDown")
                        && revisit.source(settings, chrono::Utc::now()).is_some()
                    {
                        self.revisits.push(revisit);
                        self.revisits.sort_by_key(|v| v.plan.at);
                    }
                    if let Some(Job::Run(profile, mode)) = &mut self.active
                        && mode.is_user_queue()
                        && !profile.push.is_empty()
                    {
                        let tx = self.tx.clone();
                        // Use the worker's outcome. A Stop click can arrive
                        // after it finished but before the next UI tick.
                        let event = match &r {
                            Ok(Finished::Stopped) => push::Event::Stopped,
                            Ok(_) => push::Event::Success,
                            Err(_) => push::Event::Failed,
                        };
                        push::dispatch(profile, settings, event, move |text| {
                            let _ = tx.send(Message::PushFailure(text));
                        });
                        // A host action can finish a second time. Send once at
                        // worker completion, before the Mac can sleep or quit.
                        profile.push.clear();
                    }
                    if matches!(r, Ok(Finished::HostAction))
                        && let Some(Job::Run(profile, mode)) = &self.active
                        && let Some(action) = mode.completion(profile).host_action()
                    {
                        self.prepare_action(format!("{} · 队列已完成", profile.name), action);
                        continue;
                    }
                    let failed = matches!(r, Err(_) | Ok(Finished::HostAction));
                    self.job_log(match &r {
                        Ok(Finished::Done(text)) => text.clone(),
                        Ok(Finished::Stopped) => "任务已停止".into(),
                        Ok(Finished::HostAction) => "队列状态已变化，已跳过完成后动作".into(),
                        Err(e) => format!("{e:#}"),
                    });
                    if let Some(run) = self.running_queue() {
                        run.finish(&r);
                    }
                    self.error = failed;
                    let job = self.active.take();
                    if let Some(Job::Update(Action::App(repo, _), _)) = &job
                        && repo == update::client::repository(settings)
                    {
                        self.client.download_error = self.error.then(|| self.status.clone());
                    }
                    if let Some(Job::Update(
                        Action::Check
                        | Action::Install
                        | Action::Setup
                        | Action::Auto(true, _)
                        | Action::Rollback,
                        channel,
                    )) = &job
                    {
                        self.core_result = Some((*channel, self.error, self.status.clone()));
                    }
                    if matches!(
                        job,
                        Some(Job::Update(
                            Action::Setup
                                | Action::Install
                                | Action::Resource
                                | Action::Auto(..)
                                | Action::Rollback,
                            _
                        ))
                    ) {
                        self.runtime_error = self.error.then(|| self.status.clone());
                    }
                    if let Some(Job::Run(p, mode @ (Mode::Connect | Mode::Verify))) = job.as_ref() {
                        let result = Check::new(
                            p,
                            *mode,
                            &self.installed.active,
                            !self.error,
                            self.status.clone(),
                        );
                        if *mode == Mode::Connect {
                            self.connection = Some(result);
                        } else {
                            self.verification = Some(result);
                        }
                    }
                    if let Some(Job::Run(p, mode)) = job
                        && mode.is_user_queue()
                        && p.notify
                    {
                        notify(&self.status);
                    }
                    match update::installed() {
                        Ok(i) => self.installed = i,
                        Err(e) => self.fail(e.to_string()),
                    }
                }
            }
        }
        let now = Local::now();
        let minute = now.timestamp() / 60;
        if !crate::model::background_test() && minute != self.last_minute {
            changed = true;
            self.last_minute = minute;
            for text in settings.profiles.iter().filter_map(|p| p.reminder(now)) {
                notify(&text);
            }
            match settings.claim(now, &home()) {
                Ok(profiles) => self.dispatch_scheduled(profiles),
                Err(e) => self.fail(format!("无法保存定时状态 · {e}")),
            }
        }
        let utc = now.to_utc();
        let before = self.revisits.len();
        self.revisits.retain(|r| r.source(settings, utc).is_some());
        changed |= self.revisits.len() != before;
        if self.active.is_none()
            && self.waiting.is_empty()
            && !crate::model::background_test()
            && self.revisits.first().is_some_and(|r| r.plan.at <= utc)
        {
            let visit = self.revisits.remove(0);
            if let Some(job) = visit.job(settings, utc)
                && let Err(e) = self.enqueue(Job::Run(Box::new(job), Mode::Rest(visit.plan.rooms)))
            {
                self.fail(format!("智能休息未启动 · {e:#}"));
            }
            changed = true;
        }
        if self.pending.is_some() {
            self.finish_queue(settings, editing);
            changed = true;
        }
        if self.active.is_none()
            && self.waiting.is_empty()
            && !crate::model::background_test()
            && self.installed.active.ready()
            && settings.onboarding == crate::model::Onboarding::Complete
            && (settings.auto_core || settings.auto_resource)
            && self.last_check.is_none_or(|t| {
                t.elapsed() >= Duration::from_secs(settings.update_hours as u64 * 3600)
            })
        {
            self.last_check = Some(Instant::now());
            self.waiting.push_back(Job::Update(
                Action::Auto(settings.auto_core, settings.auto_resource),
                settings.core_channel,
            ));
        }
        if self.active.is_none()
            && let Some(job) = self.waiting.pop_front()
        {
            if matches!(
                job,
                Job::Update(Action::Resource | Action::Setup | Action::Auto(..), _)
            ) {
                self.last_check = Some(Instant::now());
            }
            self.start(job, settings.prevent_sleep);
            changed = true;
        }
        changed
    }
}

use crate::permission::notify;

fn execute(
    req: Request,
    stop: &AtomicBool,
    tx: &Sender<Message>,
    prevent_sleep: bool,
) -> Result<Finished> {
    let bytes = serde_json::to_vec(&req)?;
    let mut child = Command::new(std::env::current_exe()?)
        .arg("--worker")
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .spawn()?;
    let mut input = child.stdin.take().context("无法打开任务管道")?;
    input.write_all(&bytes)?;
    input.write_all(b"\n")?;
    let mut awake = if prevent_sleep && req.mode.runs_tasks() {
        Command::new("/usr/bin/caffeinate")
            .args(["-i", "-w", &child.id().to_string()])
            .spawn()
            .ok()
    } else {
        None
    };
    let output = child.stdout.take().unwrap();
    let errors = child.stderr.take().unwrap();
    let sender = tx.clone();
    let read = thread::spawn(move || {
        let mut completed = false;
        for l in BufReader::new(output).lines().map_while(Result::ok) {
            if let Some(text) = l.strip_prefix("@maa ") {
                let _ = sender.send(Message::Info(text.to_owned()));
            } else if let Some(payload) = l.strip_prefix(progress::PREFIX) {
                if let Ok((id, status)) = serde_json::from_str(payload) {
                    let _ = sender.send(Message::Node(id, status));
                }
            } else if let Some(payload) = l.strip_prefix(rest::PREFIX) {
                if let Ok(plan) = serde_json::from_str(payload) {
                    let _ = sender.send(Message::Rest(plan));
                }
            } else if l == QUEUE_COMPLETED {
                completed = true;
            } else if let Some(row) = l.strip_prefix(COPILOT_CURRENT) {
                let _ = sender.send(Message::CopilotCurrent(row.parse().ok()));
            } else if let Some(row) = l
                .strip_prefix(COPILOT_COMPLETED)
                .and_then(|s| s.parse().ok())
            {
                let _ = sender.send(Message::CopilotCompleted(row));
            }
        }
        completed
    });
    let err = thread::spawn(move || {
        let mut lines = VecDeque::new();
        for l in BufReader::new(errors).lines().map_while(Result::ok) {
            lines.push_back(l);
            if lines.len() > 6 {
                lines.pop_front();
            }
        }
        lines.into_iter().collect::<Vec<_>>().join(" ")
    });
    let begin = Instant::now();
    let mut cancel = None;
    let status = loop {
        if let Some(s) = child.try_wait()? {
            break s;
        }
        if (stop.load(Ordering::Relaxed)
            || !req.mode.runs_tasks() && begin.elapsed() > Duration::from_secs(120))
            && cancel.is_none()
        {
            let _ = input.write_all(b"stop\n");
            cancel = Some(Instant::now());
        }
        if cancel.is_some_and(|t| t.elapsed() > Duration::from_secs(10)) {
            let _ = child.kill();
        }
        thread::sleep(Duration::from_millis(150));
    };
    if let Some(ref mut a) = awake {
        let _ = a.kill();
        let _ = a.wait();
    }
    let completed = read.join().unwrap_or(false);
    let e = err.join().unwrap_or_default();
    if stop.load(Ordering::Relaxed) {
        if req.mode == Mode::LaunchGame {
            return Ok(Finished::Done("已停止等待游戏启动".into()));
        }
        ensure!(req.mode.runs_tasks(), "已取消检查");
        return Ok(Finished::Stopped);
    }
    ensure!(cancel.is_none(), "连接或验证超时");
    ensure!(status.success(), "{} · {} {}", req.profile.name, status, e);
    if completed && req.mode.completion(&req.profile).host_action().is_some() {
        return Ok(Finished::HostAction);
    }
    Ok(Finished::Done(format!(
        "{} · {}",
        req.profile.name,
        match req.mode {
            Mode::Connect => "连接测试成功",
            Mode::Verify => "参数已通过核心验证",
            Mode::BattleVerify => "作业已通过核心验证",
            Mode::LaunchGame => "明日方舟已打开，未执行任务队列",
            _ => "任务完成",
        }
    )))
}

#[cfg(feature = "ui-smoke")]
pub fn check_conflicts() -> Result<()> {
    // Exercise admission and ordering only. This isolated queue is never ticked.
    let mut q = Service::new()?;
    q.active = Some(Job::Run(Box::new(Profile::new("current")), Mode::Run));
    let scheduled = |name: &str, policy| {
        let mut p = Profile::new(name);
        p.scheduled_start = policy;
        p.after_queue = AfterAction::Shutdown.into();
        p
    };
    q.dispatch_scheduled(vec![
        scheduled("skip", ScheduledStart::Skip),
        scheduled("normal", ScheduledStart::Queue),
    ]);
    ensure!(q.waiting.len() == 1);
    ensure!(
        matches!(q.waiting.front(), Some(Job::Run(p, Mode::Scheduled)) if p.after_queue == AfterQueue::NONE)
    );
    ensure!(!q.stop.load(Ordering::Relaxed));
    let mut invalid = scheduled("invalid", ScheduledStart::Interrupt);
    invalid.tasks.clear();
    q.dispatch_scheduled(vec![invalid]);
    ensure!(!q.stop.load(Ordering::Relaxed));
    q.dispatch_scheduled(vec![
        scheduled("A", ScheduledStart::Interrupt),
        scheduled("B", ScheduledStart::Interrupt),
    ]);
    ensure!(q.stop.load(Ordering::Relaxed));
    ensure!(
        q.waiting.iter().map(Job::title).collect::<Vec<_>>()
            == ["A · 定时运行", "B · 定时运行", "normal · 定时运行"]
    );
    let mut up = Service::new()?;
    up.active = Some(Job::Update(Action::Resource, Channel::Stable));
    up.dispatch_scheduled(vec![scheduled("after", ScheduledStart::Interrupt)]);
    ensure!(!up.stop.load(Ordering::Relaxed));
    ensure!(up.waiting.len() == 1);
    let mut auto = Service::new()?;
    auto.active = Some(Job::Update(Action::Auto(false, true), Channel::Stable));
    auto.enqueue(Job::Run(Box::new(Profile::new("run")), Mode::Run))?;
    ensure!(auto.stop.load(Ordering::Relaxed));
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::{Check, Mode, Profile, update::Runtime};
    #[test]
    fn checks_are_scoped_to_runtime_profile_device_and_queue() {
        let mut p = Profile::new("A");
        let mut runtime = Runtime::default();
        let connected = Check::new(&p, Mode::Connect, &runtime, true, "connected".into());
        let verified = Check::new(&p, Mode::Verify, &runtime, true, "verified".into());
        assert!(verified.matches(&p, &runtime));
        assert!(!connected.matches(&p.duplicate("B".into()), &runtime));
        p.tasks[1].params["stage"] = serde_json::json!("R8-11");
        assert!(connected.matches(&p, &runtime));
        assert!(!verified.matches(&p, &runtime));
        p.device.client = "YoStarJP".into();
        assert!(!connected.matches(&p, &runtime));
        p.device.client = "Official".into();
        runtime.ota = "23".into();
        assert!(!connected.matches(&p, &runtime));
    }
}

#[cfg(test)]
mod completion_tests {
    use super::*;

    fn fixture(mode: Mode, action: impl Into<AfterQueue>) -> (Service, Settings) {
        let mut settings = Settings::default();
        settings.current_mut().after_queue = action.into();
        let mut queue = Service::new().unwrap();
        queue.active = Some(Job::Run(Box::new(settings.current().clone()), mode));
        (queue, settings)
    }

    #[test]
    fn scheduled_subset_closes_emulator_once_without_inheriting_manual_shutdown() {
        use chrono::TimeZone;
        let mut settings = Settings::default();
        let profile = settings.current_mut();
        profile.after_queue =
            AfterQueue::from(AfterAction::CloseEmulator).toggled(AfterAction::Shutdown);
        let mut timer = crate::model::Timer::new("15:00");
        timer.enabled = true;
        timer.once = true;
        timer.task_ids = Some([profile.tasks[0].id, profile.tasks[3].id].into());
        profile.timers = vec![timer.clone(), timer];
        let now = Local.with_ymd_and_hms(2026, 12, 28, 15, 0, 0).unwrap();
        let mut q = Service::new().unwrap();
        q.installed.active.core = "fixture".into();
        let root = q.installed.active.root();
        fs::create_dir_all(&root).unwrap();
        fs::write(root.join("libMaaCore.dylib"), []).unwrap();
        q.dispatch_scheduled(settings.claim(now, &home()).unwrap());
        assert_eq!(q.waiting.len(), 1);
        assert!(settings.current().after_queue.power());
        assert!(settings.current().timers.iter().all(|t| !t.enabled));
        assert!(q.status.contains("定时运行 · 完成后关闭模拟器") && !q.status.contains("关机"));
        // Simulate worker success without launching any device tasks.
        q.active = q.waiting.pop_front();
        let Some(Job::Run(p, Mode::Scheduled)) = &q.active else {
            panic!("定时未入队")
        };
        assert_eq!(
            p.tasks.iter().map(|t| t.kind.as_str()).collect::<Vec<_>>(),
            ["StartUp", "Infrast"]
        );
        assert_eq!(p.after_queue, AfterAction::CloseEmulator.into());
        q.tx.send(Message::End(Ok(Finished::HostAction))).unwrap();
        q.tick(&mut settings, false);
        let done = q.rx.recv_timeout(Duration::from_secs(3)).unwrap();
        assert!(
            matches!(&done, Message::End(Ok(Finished::Done(s))) if s.contains("测试已拦截 · 关闭模拟器"))
        );
        q.tx.send(done).unwrap();
        q.tick(&mut settings, false);
        assert!(q.active.is_none() && q.countdown().is_none() && q.rx.try_recv().is_err());
    }

    #[test]
    fn scheduled_power_requires_consent_and_rechecks_it_during_countdown() {
        for power in [AfterAction::Sleep, AfterAction::Shutdown] {
            let (mut q, mut s) = fixture(Mode::Scheduled, power);
            assert_eq!(s.current().scheduled_after(), AfterQueue::NONE);
            s.current_mut().scheduled_power = true;
            assert!(!s.current().duplicate("副本".into()).scheduled_power);
            q.active = Some(Job::Run(Box::new(s.current().clone()), Mode::Scheduled));
            q.tx.send(Message::End(Ok(Finished::HostAction))).unwrap();
            q.tick(&mut s, false);
            assert!(matches!(q.countdown(), Some((a, 1..=GRACE_SECONDS)) if a == power));
            s.current_mut().scheduled_power = false;
            q.tick(&mut s, false);
            q.tick(&mut s, false);
            assert!(
                q.active.is_none() && q.countdown().is_none() && q.status.contains("配置已更改")
            );
        }
    }

    #[test]
    fn queued_work_or_profile_changes_skip_unattended_emulator_exit() {
        for case in ["waiting", "device", "setting", "stopped"] {
            let (mut q, mut s) = fixture(Mode::Scheduled, AfterAction::CloseEmulator);
            match case {
                "waiting" => q
                    .waiting
                    .push_back(Job::Run(Box::new(Profile::new("later")), Mode::Run)),
                "device" => s.current_mut().device.address = "emulator-5554".into(),
                "setting" => s.current_mut().after_queue = AfterQueue::NONE,
                "stopped" => q.cancel(),
                _ => unreachable!(),
            }
            q.tx.send(Message::End(Ok(Finished::HostAction))).unwrap();
            q.tick(&mut s, false);
            q.waiting.clear();
            q.tick(&mut s, false);
            assert!(
                q.active.is_none() && q.status.contains("跳过关闭模拟器"),
                "{case}"
            );
        }
    }

    #[test]
    fn only_a_successful_full_queue_can_begin_a_countdown() {
        for mode in [
            Mode::Verify,
            Mode::BattleVerify,
            Mode::Run,
            Mode::Battle,
            Mode::Connect,
            Mode::LaunchGame,
            Mode::Probe,
        ] {
            let (mut q, mut s) = fixture(mode, AfterAction::Shutdown);
            q.tx.send(Message::End(Ok(Finished::HostAction))).unwrap();
            q.tick(&mut s, false);
            assert!(q.pending.is_none() && q.active.is_none());
        }
        for result in [
            Err(anyhow::anyhow!("失败")),
            Ok(Finished::Done("无可执行任务".into())),
        ] {
            let (mut q, mut s) = fixture(Mode::Queue, AfterAction::Shutdown);
            q.tx.send(Message::End(result)).unwrap();
            q.tick(&mut s, false);
            assert!(q.pending.is_none() && q.active.is_none());
        }
        for action in [AfterAction::Shutdown, AfterAction::Sleep] {
            let (mut q, mut s) = fixture(Mode::Queue, action);
            q.tx.send(Message::End(Ok(Finished::HostAction))).unwrap();
            q.tick(&mut s, false);
            assert!(q.countdown().is_some_and(|(a, seconds)| a == action
                && seconds > 0
                && seconds <= GRACE_SECONDS));
            q.cancel();
            q.tick(&mut s, false);
            q.tick(&mut s, false);
            assert!(q.pending.is_none() && q.active.is_none() && q.status.contains("用户已取消"));
        }
    }

    #[test]
    fn another_job_a_draft_or_a_changed_profile_cancels_power() {
        for case in ["waiting", "editing", "device", "setting", "stopped"] {
            let (mut q, mut s) = fixture(Mode::Queue, AfterAction::Shutdown);
            match case {
                "waiting" => q
                    .waiting
                    .push_back(Job::Run(Box::new(Profile::new("later")), Mode::Run)),
                "device" => s.current_mut().device.address = "emulator-5554".into(),
                "setting" => s.current_mut().after_queue = AfterQueue::NONE,
                "stopped" => q.cancel(),
                _ => (),
            }
            q.tx.send(Message::End(Ok(Finished::HostAction))).unwrap();
            q.tick(&mut s, case == "editing");
            assert!(q.countdown().is_none(), "{case}");
            // Never execute the placeholder waiting job.
            q.waiting.clear();
            q.tick(&mut s, false);
            assert!(
                q.active.is_none() && q.status.contains("跳过"),
                "{case} · {}",
                q.status
            );
        }
    }

    #[test]
    fn emulator_finishes_before_power_and_can_still_be_cancelled() {
        for (power, changed) in [
            (AfterAction::Shutdown, false),
            (AfterAction::Sleep, false),
            (AfterAction::Shutdown, true),
        ] {
            let actions = AfterQueue::from(power).toggled(AfterAction::CloseEmulator);
            let (mut q, mut s) = fixture(Mode::Queue, actions);
            q.tx.send(Message::End(Ok(Finished::HostAction))).unwrap();
            q.tick(&mut s, false);
            assert!(q.countdown().is_none());
            let closed = q.rx.recv_timeout(Duration::from_secs(3)).unwrap();
            assert!(matches!(&closed, Message::EmulatorClosed(text, a)
                if text.contains("测试已拦截 · 关闭模拟器") && *a == power));
            q.tx.send(closed).unwrap();
            q.tick(&mut s, false);
            assert!(matches!(q.countdown(), Some((action, 1..=GRACE_SECONDS)) if action == power));
            if changed {
                // Removing only the emulator action invalidates the original plan.
                s.current_mut().after_queue = power.into();
                q.tick(&mut s, false);
                q.tick(&mut s, false);
                assert!(q.status.contains("配置已更改"));
            } else {
                q.pending.as_mut().unwrap().1 = Instant::now();
                q.tick(&mut s, false);
                let done = q.rx.recv_timeout(Duration::from_secs(3)).unwrap();
                q.tx.send(done).unwrap();
                q.tick(&mut s, false);
                assert!(
                    q.status
                        .contains(&format!("测试已拦截 · {}", power.label()))
                );
            }
            assert!(q.countdown().is_none() && q.active.is_none() && !q.error);
        }
    }

    #[test]
    fn temporary_power_checks_the_saved_baseline_but_runs_the_override() {
        let saved = AfterQueue::from(AfterAction::CloseGame);
        let (mut q, mut s) = fixture(Mode::Temporary(saved), AfterAction::Sleep);
        s.current_mut().after_queue = saved;
        q.tx.send(Message::End(Ok(Finished::HostAction))).unwrap();
        q.tick(&mut s, false);
        assert!(matches!(
            q.countdown(),
            Some((AfterAction::Sleep, 1..=GRACE_SECONDS))
        ));
        assert!(q.active.as_ref().unwrap().title().contains("临时启动"));
        s.current_mut().after_queue = AfterAction::Sleep.into();
        q.tick(&mut s, false);
        q.tick(&mut s, false);
        assert!(q.status.contains("配置已更改") && q.active.is_none() && q.countdown().is_none());
    }

    #[test]
    fn failed_emulator_close_never_starts_power() {
        let actions = AfterQueue::from(AfterAction::Shutdown).toggled(AfterAction::CloseEmulator);
        let (mut q, mut s) = fixture(Mode::Queue, actions);
        s.current_mut().device.address = "remote".into();
        q.active = Some(Job::Run(Box::new(s.current().clone()), Mode::Queue));
        q.tx.send(Message::End(Ok(Finished::HostAction))).unwrap();
        q.tick(&mut s, false);
        let failed = q.rx.recv_timeout(Duration::from_secs(3)).unwrap();
        assert!(matches!(failed, Message::End(Err(_))));
        q.tx.send(failed).unwrap();
        q.tick(&mut s, false);
        assert!(q.error && q.active.is_none() && q.countdown().is_none());
    }

    #[test]
    fn deadline_performs_the_selected_action_once_in_test_mode() {
        for action in [
            AfterAction::CloseEmulator,
            AfterAction::Shutdown,
            AfterAction::Sleep,
        ] {
            let (mut q, s) = fixture(Mode::Queue, action);
            q.pending = Some((action, Instant::now()));
            q.finish_queue(&s, false);
            q.finish_queue(&s, false);
            let result = q.rx.recv_timeout(Duration::from_secs(3)).unwrap();
            let Message::End(Ok(Finished::Done(message))) = result else {
                panic!("未拦截系统操作")
            };
            assert!(message.contains("测试已拦截") && message.contains(action.label()));
            assert!(q.rx.try_recv().is_err() && q.pending.is_none());
        }
    }
}

#[cfg(test)]
mod push_tests {
    use super::*;
    use push::{Channel::Webhook, mock::endpoint};

    fn fixture(mode: Mode, base: &str) -> (Service, Settings) {
        let mut s = Settings::default();
        let profile = s.current_mut();
        profile
            .set_push_target(Webhook, &format!("{base}/privateHook"))
            .unwrap();
        profile.push.get_mut(&Webhook).unwrap().enabled = true;
        let mut service = Service::new().unwrap();
        service.active = Some(Job::Run(Box::new(profile.clone()), mode));
        (service, s)
    }

    #[test]
    fn auxiliary_jobs_never_retain_push_destinations() {
        let mut service = Service::new().unwrap();
        // Check admission only. No job or device connection is started.
        service.installed.active.core = "fixture".into();
        let root = service.installed.active.root();
        fs::create_dir_all(&root).unwrap();
        fs::write(root.join("libMaaCore.dylib"), []).unwrap();
        let mut profile = Profile::new("测试");
        profile.device.launch = crate::model::BLUESTACKS_APP.into();
        profile
            .set_push_target(Webhook, "https://example.invalid/hook")
            .unwrap();
        profile.push.get_mut(&Webhook).unwrap().enabled = true;
        for mode in [
            Mode::Connect,
            Mode::Verify,
            Mode::BattleVerify,
            Mode::LaunchGame,
            Mode::Probe,
        ] {
            service
                .enqueue(Job::Run(Box::new(profile.clone()), mode))
                .unwrap();
            assert!(
                matches!(service.waiting.pop_front(), Some(Job::Run(job, _)) if job.push.is_empty())
            );
        }
    }

    #[test]
    fn reports_only_a_summary_for_success_failure_and_stop() {
        for (mode, status) in [
            (Mode::Queue, "success"),
            (Mode::Scheduled, "success"),
            (Mode::Run, "failed"),
            (Mode::Run, "stopped"),
        ] {
            let (base, received) = endpoint(204, "");
            let (mut service, mut s) = fixture(mode, &base);
            let result = match status {
                "failed" => Err(anyhow::anyhow!("sensitive /device/path")),
                "stopped" => Ok(Finished::Stopped),
                _ => Ok(Finished::Done("sensitive local status".into())),
            };
            service.tx.send(Message::End(result)).unwrap();
            // A late cancel must not change an already reported success.
            service.cancel();
            service.tick(&mut s, false);
            assert!(service.active.is_none());
            assert_eq!(service.error, status == "failed");
            let (_, data) = received.join().unwrap();
            assert_eq!(data["profile"], s.current().name);
            assert_eq!(data["status"], status);
            assert!(!data.to_string().contains("sensitive"));
        }
    }

    #[test]
    fn send_once_before_power_countdown_even_if_later_cancelled() {
        let (base, received) = endpoint(204, "");
        let (mut service, mut s) = fixture(Mode::Queue, &base);
        s.current_mut().after_queue = AfterAction::Sleep.into();
        service.active = Some(Job::Run(Box::new(s.current().clone()), Mode::Queue));
        service
            .tx
            .send(Message::End(Ok(Finished::HostAction)))
            .unwrap();
        service.tick(&mut s, false);
        assert!(service.countdown().is_some());
        let (_, data) = received.join().unwrap();
        assert_eq!(data["status"], "success");
        assert!(matches!(service.active.as_ref(), Some(Job::Run(job, _)) if job.push.is_empty()));
        service.cancel();
        service.tick(&mut s, false);
        service.tick(&mut s, false);
        assert!(service.active.is_none());
        assert!(s.current().push[&Webhook].enabled);
    }

    #[test]
    fn push_failure_does_not_replace_a_task_result_or_log_secrets() {
        let (base, received) = endpoint(503, "privateHook");
        let (mut service, mut s) = fixture(Mode::Run, &base);
        service
            .tx
            .send(Message::End(Ok(Finished::Done("任务完成".into()))))
            .unwrap();
        service.tick(&mut s, false);
        received.join().unwrap();
        let start = Instant::now();
        while !service
            .logs
            .iter()
            .any(|(_, line)| line.contains("HTTP 503"))
        {
            assert!(start.elapsed() < Duration::from_secs(3));
            thread::sleep(Duration::from_millis(5));
            service.tick(&mut s, false);
        }
        assert_eq!(service.status, "任务完成");
        assert!(!service.error);
        let history = fs::read_to_string(home().join("history.log")).unwrap();
        assert!(history.contains("Webhook") && !history.contains("privateHook"));
    }
}

#[cfg(test)]
mod copilot_tests {
    use super::*;
    use crate::copilot::{Entry, Kind};

    fn fixture(mode: Mode) -> (Service, Settings) {
        let mut settings = Settings::default();
        let p = settings.current_mut();
        let mut row = Entry::new(
            "maa://123".into(),
            "1-7".into(),
            "普通".into(),
            Kind::Normal,
        );
        p.copilot.multi = true;
        p.copilot.items.push(row.clone());
        row.is_raid = true;
        p.copilot.items.push(row);
        let mut service = Service::new().unwrap();
        service.active = Some(Job::Run(Box::new(p.copilot.run(p).unwrap()), mode));
        (service, settings)
    }

    fn report(service: &mut Service, settings: &mut Settings, i: usize) {
        service.tx.send(Message::CopilotCompleted(i)).unwrap();
        assert!(service.tick(settings, false));
    }

    #[test]
    fn current_operation_tracks_the_running_profile_until_stop_or_completion() {
        let (mut service, mut s) = fixture(Mode::Battle);
        service.tx.send(Message::CopilotCurrent(Some(1))).unwrap();
        assert!(service.tick(&mut s, false));
        assert_eq!(service.current_battle_row(s.current()), Some(1));
        assert_eq!(
            service.current_battle_row(&s.current().duplicate("副本".into())),
            None
        );
        s.current_mut().copilot.items.swap(0, 1);
        assert_eq!(service.current_battle_row(s.current()), None);
        s.current_mut().copilot.items.swap(0, 1);
        report(&mut service, &mut s, 1);
        assert_eq!(service.current_battle_row(s.current()), None);
        service.tx.send(Message::CopilotCurrent(Some(0))).unwrap();
        service.tick(&mut s, false);
        assert_eq!(service.current_battle_row(s.current()), Some(0));
        service.cancel();
        assert_eq!(service.current_battle_row(s.current()), None);
        service
            .tx
            .send(Message::End(Ok(Finished::Stopped)))
            .unwrap();
        service.tick(&mut s, false);
        assert_eq!(service.copilot_current, None);
    }

    #[test]
    fn a_confirmed_battle_updates_only_its_original_profile_and_row() {
        let (mut service, mut settings) = fixture(Mode::Battle);
        let other = settings.current().duplicate("副本".into());
        settings.profiles.push(other);
        settings.selected = 1;
        report(&mut service, &mut settings, 1);
        assert!(settings.current().copilot.items.iter().all(|v| v.checked));
        assert!(settings.profiles[0].copilot.items[0].checked);
        assert!(!settings.profiles[0].copilot.items[1].checked);
        let loaded = Settings::load(&home()).unwrap();
        assert_eq!(loaded.profiles[0].copilot, settings.profiles[0].copilot);
        report(&mut service, &mut settings, 0);
        assert!(!settings.profiles[0].copilot.items[0].checked);
    }

    #[test]
    fn checks_queues_stale_results_and_stops_never_clear_selected_rows() {
        for mode in [
            Mode::Verify,
            Mode::BattleVerify,
            Mode::Queue,
            Mode::Run,
            Mode::Connect,
        ] {
            let (mut service, mut settings) = fixture(mode);
            report(&mut service, &mut settings, 0);
            assert!(settings.current().copilot.items[0].checked);
        }
        for step in ["move", "remove", "change", "stop", "other", "invalid"] {
            let (mut service, mut s) = fixture(Mode::Battle);
            let b = &mut s.current_mut().copilot;
            match step {
                "move" => b.items.swap(0, 1),
                "remove" => {
                    b.items.remove(0);
                }
                "change" => b.items[0].nav_name_override = "EX-3".into(),
                "stop" => service.cancel(),
                "other" => s.current_mut().id = uuid::Uuid::new_v4(),
                _ => (),
            }
            report(
                &mut service,
                &mut s,
                if step == "invalid" { 200 } else { 0 },
            );
            assert!(
                s.current().copilot.items.iter().all(|r| r.checked),
                "{step}"
            );
        }
    }

    #[test]
    fn a_battle_check_preserves_the_daily_queue_verification() {
        let (mut service, mut settings) = fixture(Mode::BattleVerify);
        service.verification = Some(Check::new(
            settings.current(),
            Mode::Verify,
            &service.installed.active,
            true,
            "日常队列已验证".into(),
        ));
        service
            .tx
            .send(Message::End(Ok(Finished::Done("作业验证通过".into()))))
            .unwrap();
        service.tick(&mut settings, false);
        assert_eq!(
            service.check(settings.current(), Mode::Verify),
            Some((true, "日常队列已验证"))
        );
        assert!(settings.current().copilot.items.iter().all(|r| r.checked));
    }

    #[test]
    fn failed_progress_write_leaves_the_old_selection_in_memory() {
        let (mut service, mut s) = fixture(Mode::Battle);
        fs::create_dir(home().join("settings.json")).unwrap();
        report(&mut service, &mut s, 0);
        assert!(service.error && s.current().copilot.items[0].checked);
    }
}

#[cfg(test)]
mod rest_tests {
    use super::*;
    use chrono::Utc;

    fn fixture() -> (Service, Settings, rest::Plan) {
        let mut settings = Settings::default();
        let task = settings
            .current_mut()
            .tasks
            .iter_mut()
            .find(|t| t.kind == "Infrast")
            .unwrap();
        task.params["smart_rest"] = serde_json::json!(true);
        let plan = rest::plan(
            task.id,
            1,
            vec![Utc::now() + chrono::Duration::minutes(10); 5],
        )
        .unwrap();
        let mut q = Service::new().unwrap();
        q.active = Some(Job::Run(Box::new(settings.current().clone()), Mode::Queue));
        (q, settings, plan)
    }

    #[test]
    fn only_completed_runs_schedule_a_revisit_and_logs_follow_the_worker() {
        let (mut q, mut settings, plan) = fixture();
        let id = settings.current().id;
        settings.profiles.push(Profile::blank("另一套"));
        settings.selected = 1;
        q.run = Execution::new(q.active.as_ref().unwrap());
        q.log("无关历史");
        q.tx.send(Message::Info("读取宿舍".into())).unwrap();
        q.tx.send(Message::PushFailure("延迟推送".into())).unwrap();
        q.tx.send(Message::Rest(plan)).unwrap();
        q.tick(&mut settings, false);
        assert!(q.revisits.is_empty());
        q.tx.send(Message::End(Ok(Finished::Done("完成".into()))))
            .unwrap();
        q.tick(&mut settings, false);
        assert_eq!(q.revisits.len(), 1);
        assert_eq!(q.revisits[0].profile, id);
        assert_eq!(
            q.run
                .as_ref()
                .unwrap()
                .logs
                .iter()
                .map(|(_, s)| s.as_str())
                .collect::<Vec<_>>(),
            ["完成", "读取宿舍"]
        );
        assert_eq!(q.logs.len(), 4);
        settings.profiles[0].tasks.retain(|t| t.kind != "Infrast");
        q.tick(&mut settings, false);
        assert!(q.revisits.is_empty());
    }

    #[test]
    fn stopped_failed_or_closing_runs_leave_no_revisit() {
        for outcome in [
            Ok(Finished::Stopped),
            Err(anyhow::anyhow!("失败")),
            Ok(Finished::Done("完成".into())),
        ] {
            let (mut q, mut settings, plan) = fixture();
            if matches!(outcome, Ok(Finished::Done(_)))
                && let Some(Job::Run(p, _)) = &mut q.active
            {
                p.after_queue = AfterAction::CloseGame.into();
            }
            q.tx.send(Message::Rest(plan)).unwrap();
            q.tx.send(Message::End(outcome)).unwrap();
            q.tick(&mut settings, false);
            assert!(q.revisits.is_empty() && q.planned.is_none());
        }
    }
}
