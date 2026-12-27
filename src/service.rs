//! A single queue arbitrates manual runs, schedules and runtime maintenance.
use crate::{
    engine::{Mode, Request},
    model::{Profile, ScheduledStart, Settings, home},
    update::{self, Action, Channel, Installation},
};
use anyhow::{Context, Result, ensure};
use chrono::Local;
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
            Self::Run(p, m) => format!(
                "{} · {}",
                p.name,
                match m {
                    Mode::Verify => "验证队列",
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
                Action::App(_) => "客户端更新",
                Action::Auto(..) => "自动更新",
            }
            .into(),
        }
    }
}
enum Message {
    Info(String),
    Transfer(update::Transfer),
    End(Result<String>),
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
    pub logs: VecDeque<(String, String)>,
    pub status: String,
    pub error: bool,
    pub runtime_error: Option<String>,
    pub core_result: Option<(Channel, bool, String)>,
    pub transfer: Option<update::Transfer>,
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
            logs: VecDeque::new(),
            status: String::new(),
            error: false,
            runtime_error: None,
            core_result: None,
            transfer: None,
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
        let text = msg.into().replace(['\r', '\n', '\t'], " ");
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
        self.status = text;
        self.error = false;
    }
    pub fn fail(&mut self, msg: impl Into<String>) {
        self.log(msg);
        self.error = true;
    }
    pub fn clear(&mut self) {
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
    pub fn enqueue(&mut self, job: Job) -> Result<()> {
        if let Job::Run(ref p, mode) = job {
            if matches!(mode, Mode::Verify | Mode::Run) {
                p.check_run()?;
            }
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
            if let Err(e) = self.enqueue(Job::Run(Box::new(p), Mode::Run)) {
                self.fail(format!("定时启动失败 · {e:#}"));
                continue;
            }
            if policy == ScheduledStart::Interrupt {
                let job = self.waiting.pop_back().expect("enqueue appended a job");
                self.waiting.insert(priority, job);
                priority += 1;
                if matches!(self.active, Some(Job::Run(_, Mode::Run)))
                    && !self.stop.load(Ordering::Relaxed)
                {
                    self.cancel();
                }
            }
        }
    }
    pub fn cancel(&mut self) {
        if self.active.is_some() {
            self.stop.store(true, Ordering::Relaxed);
            self.log("正在停止当前任务…");
        }
    }
    fn start(&mut self, job: Job, prevent_sleep: bool) {
        let tx = self.tx.clone();
        let runtime = self.installed.active.clone();
        self.stop = Arc::default();
        let stop = self.stop.clone();
        self.log(format!("开始 · {}", job.title()));
        self.active = Some(job.clone());
        thread::spawn(move || {
            let result = std::panic::catch_unwind(|| match job {
                Job::Run(p, mode) => execute(
                    Request {
                        runtime,
                        profile: *p,
                        mode,
                    },
                    &stop,
                    &tx,
                    prevent_sleep,
                ),
                Job::Update(action, channel) => {
                    update::run_with_stop(action, channel, &stop, |event| {
                        let _ = tx.send(match event {
                            update::Progress::Step(msg) => Message::Info(msg),
                            update::Progress::Transfer(t) => Message::Transfer(t),
                        });
                    })
                }
            })
            .unwrap_or_else(|_| Err(anyhow::anyhow!("后台作业异常退出")));
            let _ = tx.send(Message::End(result));
        });
    }
    pub fn tick(&mut self, settings: &mut Settings) -> bool {
        let mut changed = false;
        while let Ok(msg) = self.rx.try_recv() {
            changed = true;
            match msg {
                Message::Info(m) => {
                    self.transfer = None;
                    self.log(m);
                }
                Message::Transfer(t) => self.transfer = Some(t),
                Message::End(r) => {
                    self.transfer = None;
                    let job = self.active.take();
                    match r {
                        Ok(text) => self.log(text),
                        Err(e) => self.fail(format!("{e:#}")),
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
                    if let Some(Job::Run(p, Mode::Run)) = job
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
) -> Result<String> {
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
    let mut awake = if prevent_sleep && req.mode == Mode::Run {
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
        for l in BufReader::new(output).lines().map_while(Result::ok) {
            if let Some(text) = l.strip_prefix("@maa ") {
                let _ = sender.send(Message::Info(text.to_owned()));
            }
        }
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
            || req.mode != Mode::Run && begin.elapsed() > Duration::from_secs(120))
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
    let _ = read.join();
    let e = err.join().unwrap_or_default();
    if stop.load(Ordering::Relaxed) {
        if req.mode == Mode::LaunchGame {
            return Ok("已停止等待游戏启动".into());
        }
        ensure!(req.mode == Mode::Run, "已取消检查");
        return Ok("任务已停止".into());
    }
    ensure!(cancel.is_none(), "连接或验证超时");
    ensure!(status.success(), "{} · {} {}", req.profile.name, status, e);
    Ok(format!(
        "{} · {}",
        req.profile.name,
        match req.mode {
            Mode::Connect => "连接测试成功",
            Mode::Verify => "参数已通过核心验证",
            Mode::LaunchGame => "明日方舟已打开，未执行任务队列",
            _ => "任务完成",
        }
    ))
}

#[cfg(feature = "ui-smoke")]
pub fn check_conflicts() -> Result<()> {
    // Exercise admission and ordering only. This isolated queue is never ticked.
    let mut q = Service::new()?;
    q.active = Some(Job::Run(Box::new(Profile::new("current")), Mode::Run));
    let scheduled = |name: &str, policy| {
        let mut p = Profile::new(name);
        p.scheduled_start = policy;
        p
    };
    q.dispatch_scheduled(vec![
        scheduled("skip", ScheduledStart::Skip),
        scheduled("normal", ScheduledStart::Queue),
    ]);
    ensure!(q.waiting.len() == 1);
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
            == ["A · 执行任务", "B · 执行任务", "normal · 执行任务"]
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
