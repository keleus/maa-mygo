//! Runs only in a short-lived child. MaaCore's resource registry is process-global.
//! Keeping each job in its own process also isolates crashes and channel changes.
mod bluestacks;
mod combat;
mod control;
mod copilot;
mod dorm;
mod minimize;
pub mod progress;
mod recruit;
mod vision;
pub use control::session;

use crate::{
    catalog,
    completion::AfterQueue,
    model::{Device, Profile, Task, home, write_json},
    update::Runtime,
};
use anyhow::{Context, Result, bail, ensure};
use libloading::Library;
use serde::{Deserialize, Serialize};
use serde_json::Value;
use std::{
    cell::Cell,
    ffi::{CStr, CString, c_char, c_void},
    fs,
    io::{self, BufRead, Write},
    path::Path,
    process::Command,
    sync::{
        atomic::{AtomicBool, Ordering},
        mpsc::{self, Receiver, Sender},
    },
    thread,
    time::{Duration, Instant},
};

type Handle = *mut c_void;
type Callback = unsafe extern "C" fn(i32, *const c_char, *mut c_void);
type Event = (i32, Value);
static STOP: AtomicBool = AtomicBool::new(false);

#[derive(Debug, Serialize, Deserialize, Clone, Copy, PartialEq)]
pub enum Mode {
    /// Manual queue with the saved settings.
    Queue,
    /// One or more timers claimed for the same profile and minute.
    Scheduled,
    /// Manual one-off queue. Keep the saved completion choice for the
    /// service's change check, separate from the requested actions.
    Temporary(AfterQueue),
    Rest(usize),
    /// An explicit run on the standalone Copilot screen.
    Battle,
    /// Verify a standalone operation without replacing the daily queue check.
    BattleVerify,
    /// A standalone recognition tool does not replace the queue view.
    Recognition,
    Run,
    Verify,
    Connect,
    LaunchGame,
    Probe,
}
impl Mode {
    pub fn uses_completion(self) -> bool {
        matches!(self, Self::Queue | Self::Temporary(_) | Self::Scheduled)
    }

    pub fn completion(self, profile: &Profile) -> AfterQueue {
        match self {
            Self::Queue | Self::Temporary(_) => profile.after_queue,
            Self::Scheduled => profile.scheduled_after(),
            _ => AfterQueue::NONE,
        }
    }

    pub fn is_user_queue(self) -> bool {
        self.uses_completion() || self == Self::Run
    }

    pub fn runs_queue(self) -> bool {
        self.is_user_queue() || matches!(self, Self::Rest(_))
    }

    pub fn runs_tasks(self) -> bool {
        self.runs_queue() || matches!(self, Self::Battle | Self::Recognition)
    }
}

// Distinct from human-readable @maa log lines, which may contain user data.
pub const QUEUE_COMPLETED: &str = "@maamac:queue-completed";
pub const COPILOT_COMPLETED: &str = "@maamac:copilot-completed:";
pub const COPILOT_CURRENT: &str = "@maamac:copilot-current:";
#[derive(Debug, Serialize, Deserialize)]
pub struct Request {
    pub runtime: Runtime,
    pub profile: Profile,
    pub mode: Mode,
}

// Function signatures are from include/AsstCaller.h, stable v6.23.5.
// Keep the library mapped until the process exits (Core owns global destructors).
macro_rules! api {
    ($($name:ident: fn($($arg:ty),*) $(-> $ret:ty)?),* $(,)?)=>{
        #[allow(non_snake_case)]
        struct Api { lib: &'static Library, $($name:unsafe extern "C" fn($($arg),*) $(-> $ret)?,)* }
        impl Api {
            fn open(path:&Path)->Result<Self> {
                // SAFETY: library is the selected, verified upstream macOS runtime.
                unsafe {
                    let lib:&'static Library=Box::leak(Box::new(Library::new(path)?));
                    Ok(Self {lib, $($name:*lib.get(concat!(stringify!($name),"\0").as_bytes())?,)*})
                }
            }
        }
    }
}
api! {
    AsstGetVersion:fn()->*const c_char,
    AsstSetUserDir:fn(*const c_char)->u8,
    AsstSetStaticOption:fn(i32,*const c_char)->u8,
    AsstLoadResource:fn(*const c_char)->u8,
    AsstCreateEx:fn(Callback,*mut c_void)->Handle,
    AsstSetInstanceOption:fn(Handle,i32,*const c_char)->u8,
    AsstConnect:fn(Handle,*const c_char,*const c_char,*const c_char)->u8,
    AsstAppendTask:fn(Handle,*const c_char,*const c_char)->i32,
    AsstStart:fn(Handle)->u8,AsstStop:fn(Handle)->u8,AsstRunning:fn(Handle)->u8,
    AsstBackToHome:fn(Handle)->u8,AsstDestroy:fn(Handle),
}

unsafe extern "C" fn callback(code: i32, details: *const c_char, context: *mut c_void) {
    if details.is_null() || context.is_null() {
        return;
    }
    // SAFETY: Core lends this string until return. The boxed sender outlives AsstDestroy.
    let bytes = unsafe { CStr::from_ptr(details) }.to_bytes();
    if code == 20001
        && !std::str::from_utf8(bytes)
            .is_ok_and(|s| copilot::relevant_start(s) || s.contains("StoneConfirm"))
        || code == 20002 && !std::str::from_utf8(bytes).is_ok_and(|s| s.contains(recruit::PREFIX))
    {
        return;
    }
    let data = serde_json::from_slice(bytes).unwrap_or(Value::Null);
    let tx = unsafe { &*context.cast::<Sender<Event>>() };
    let _ = tx.send((code, data));
}
struct Core {
    api: Api,
    handle: Handle,
    _tx: Box<Sender<Event>>,
    rx: Receiver<Event>,
    last_device_task: Cell<Option<&'static str>>,
    reading_dorm: Cell<bool>,
    track_copilot: bool,
    progress: progress::Tracker,
}
#[derive(Default)]
struct Outcome {
    failed: bool,
    completed: bool,
    reported_fight: Option<u64>,
    idle: Option<Instant>,
    inventory: Option<Value>,
    copilot: copilot::Progress,
    daily: combat::Collector,
    slots: recruit::Slots,
    dorms: usize,
}
impl Drop for Core {
    fn drop(&mut self) {
        // SAFETY: a successful create is paired with exactly one destroy on this thread.
        unsafe {
            (self.api.AsstDestroy)(self.handle);
        }
    }
}
fn log(msg: impl AsRef<str>) {
    let _ = writeln!(
        io::stdout().lock(),
        "@maa {}",
        msg.as_ref().replace(['\r', '\n'], " ")
    );
}

fn annihilation_result(what: &str, details: &Value) -> Option<String> {
    match what {
        // A missing to-do entry can also be a recognition miss. Only the
        // settlement screen below provides a numeric weekly limit.
        "AnnihilationEntryNotFound" => Some(
            "跳过 · 剿灭作战 · 游戏待办中未找到剿灭入口，可能已达本周合成玉上限或识别有误".into(),
        ),
        "StageDrops" => {
            let [earned, limit] =
                <[u64; 2]>::deserialize(details.get("annihilation_weekly_process")?).ok()?;
            (limit > 0 && earned >= limit)
                .then(|| format!("剿灭作战 · 本周合成玉已达上限（{earned}/{limit}），已停止连刷"))
        }
        _ => None,
    }
}

fn path_arg(p: &Path) -> Result<CString> {
    Ok(CString::new(p.as_os_str().as_encoded_bytes())?)
}
fn stopped() -> bool {
    STOP.load(Ordering::Relaxed)
}
impl Core {
    fn open(
        runtime: &Runtime,
        device: &Device,
        scan_recruit: bool,
        scan_dorm: bool,
    ) -> Result<Self> {
        runtime.valid()?;
        device.validate()?;
        ensure!(runtime.ready(), "请先在更新中心安装 MaaCore");
        let api = Api::open(&runtime.root().join("libMaaCore.dylib"))?;
        let user = home().join("core-data");
        fs::create_dir_all(&user)?;
        // SAFETY: C strings remain alive for each synchronous call. No handle exists yet.
        unsafe {
            let ptr = (api.AsstGetVersion)();
            ensure!(!ptr.is_null(), "核心未返回版本");
            let actual = CStr::from_ptr(ptr).to_string_lossy();
            ensure!(
                actual.trim_start_matches('v') == runtime.core.trim_start_matches('v'),
                "版本不符，核心为 {actual}"
            );
            log(format!("MaaCore {actual} · 正在加载资源"));
            ensure!(
                (api.AsstSetUserDir)(path_arg(&user)?.as_ptr()) != 0,
                "无法设置数据目录"
            );
            if device.gpu {
                ensure!(
                    (api.AsstSetStaticOption)(2, c"webgpu:0".as_ptr()) != 0,
                    "WebGPU 不可用"
                );
            }
            for root in runtime.layers() {
                let global = root.join("resource/global").join(&device.client);
                for layer in std::iter::once(root).chain(global.is_dir().then_some(global)) {
                    let ios = layer.join("resource/platform_diff/iOS");
                    for p in
                        std::iter::once(layer).chain((device.play() && ios.is_dir()).then_some(ios))
                    {
                        ensure!(
                            (api.AsstLoadResource)(path_arg(&p)?.as_ptr()) != 0,
                            "加载资源失败 · {}",
                            p.display()
                        );
                    }
                }
            }
            if scan_dorm {
                let layer = tempfile::tempdir()?;
                write_json(
                    &layer.path().join("resource/tasks/tasks.json"),
                    &dorm::resources(),
                )?;
                ensure!(
                    (api.AsstLoadResource)(path_arg(layer.path())?.as_ptr()) != 0,
                    "无法加载宿舍识别流程"
                );
            }
            if scan_recruit {
                let layer = tempfile::tempdir()?;
                write_json(
                    &layer.path().join("resource/tasks/tasks.json"),
                    &recruit::resources(),
                )?;
                ensure!(
                    (api.AsstLoadResource)(path_arg(layer.path())?.as_ptr()) != 0,
                    "无法加载招募位识别流程"
                );
            }
        }
        let (tx, rx) = mpsc::channel::<Event>();
        let mut tx = Box::new(tx);
        let handle =
            unsafe { (api.AsstCreateEx)(callback, (&mut *tx as *mut Sender<Event>).cast()) };
        ensure!(!handle.is_null(), "无法创建核心实例");
        let core = Self {
            api,
            handle,
            _tx: tx,
            rx,
            last_device_task: Cell::new(None),
            reading_dorm: Cell::new(false),
            track_copilot: false,
            progress: Default::default(),
        };
        for (k, v) in [
            (2, device.touch.as_str()),
            (3, if device.pause { "1" } else { "0" }),
            (
                4,
                if !device.play() && device.lite {
                    "1"
                } else {
                    "0"
                },
            ),
            (6, &device.client),
        ] {
            ensure!(
                unsafe { (core.api.AsstSetInstanceOption)(handle, k, CString::new(v)?.as_ptr()) }
                    != 0,
                "核心拒绝设备选项 {k}"
            );
        }
        Ok(core)
    }
    fn connect(&self, d: &Device) -> Result<()> {
        if !d.play() {
            ensure!(Path::new(&d.adb).is_file(), "找不到 ADB，请检查设备设置");
            if !d.lite && crate::adb::tcp_address(&d.address) {
                let report = crate::adb::detect(&d.adb, &d.address);
                // Some ADB versions canonicalize hostnames in the device list. Pass those
                // on to MaaCore even when their literal name isn't in the list.
                if report.bad && d.address.parse::<std::net::SocketAddr>().is_ok() {
                    anyhow::bail!("{}", report.text);
                }
                ensure!(!stopped(), "已停止");
            }
        }
        log(format!("连接 {} · {} / {}", d.address, d.touch, d.config()));
        let result = unsafe {
            (self.api.AsstConnect)(
                self.handle,
                CString::new(d.adb.as_str())?.as_ptr(),
                CString::new(d.address.as_str())?.as_ptr(),
                CString::new(d.config())?.as_ptr(),
            )
        };
        ensure!(result != 0, "连接失败，请检查设备地址、游戏窗口及截图权限");
        log("设备已连接");
        Ok(())
    }
    fn append(&self, p: &Profile, t: &Task) -> Result<i32> {
        let kind = CString::new(t.kind.as_str())?;
        let args = CString::new(serde_json::to_vec(&p.params(t))?)?;
        let id = unsafe { (self.api.AsstAppendTask)(self.handle, kind.as_ptr(), args.as_ptr()) };
        if id <= 0
            && let Some(node) = self.progress.current
        {
            progress::emit(node, progress::Status::Failed);
        }
        if id <= 0 && crate::copilot::is_task(&t.kind) {
            // MaaCore queues structured precheck errors on its callback thread.
            // Append failure ends this job before the normal event loop starts.
            let until = Instant::now() + Duration::from_millis(300);
            while let Ok((code, data)) = self
                .rx
                .recv_timeout(until.saturating_duration_since(Instant::now()))
            {
                if code == 20000
                    && let Some(reason) = copilot::error(&data)
                {
                    bail!("{} · {reason}", t.label());
                }
                if code == 20003
                    && let Some(detail) = copilot::progress(&data)
                {
                    log(detail);
                }
            }
        }
        ensure!(id > 0, "核心拒绝了「{}」，请检查参数和资源", t.label());
        self.progress.append(id);
        if t.kind != "VideoRecognition" {
            self.last_device_task
                .set(catalog::spec(&t.kind).map(|s| s.kind));
        }
        if !self.reading_dorm.get() {
            log(format!("已加入 · {}", t.title()));
        }
        Ok(id)
    }
    fn execute(&self, p: &Profile) -> Result<Outcome> {
        self.start()?;
        let mut outcome = Outcome::default();
        while !self.poll(p, &mut outcome)? {}
        Ok(outcome)
    }
    fn start(&self) -> Result<()> {
        ensure!(!stopped(), "已停止");
        ensure!(
            unsafe { (self.api.AsstStart)(self.handle) } != 0,
            "无法开始执行"
        );
        Ok(())
    }
    // A control session can apply commands between events, on the same thread
    // as the task queue. Only finish after both the callback and core idle.
    fn poll(&self, p: &Profile, outcome: &mut Outcome) -> Result<bool> {
        if stopped() {
            unsafe { (self.api.AsstStop)(self.handle) };
            bail!("已停止");
        }
        if let Ok((code, data)) = self.rx.recv_timeout(Duration::from_millis(100)) {
            let chain = data["taskchain"].as_str().unwrap_or("");
            let what = data["what"].as_str().unwrap_or("");
            let details = &data["details"];
            let title = catalog::label(chain);
            if matches!(code, 10000..=10002 | 10004)
                && let Some(key) = data["taskid"].as_i64().and_then(|n| i32::try_from(n).ok())
                && let Some((id, status)) = self.progress.callback(code, key)
            {
                progress::emit(id, status);
            }
            if chain == "Fight"
                && let Err(e) = outcome.daily.observe(p, code, &data, chrono::Utc::now())
            {
                log(format!("作战日报保存失败 · {e:#}"));
            }
            if crate::copilot::is_task(chain) {
                let previous = outcome.copilot.current();
                if let Some(row) = outcome.copilot.completed(code, &data) {
                    log(format!("作业列表 · 第 {} 项已通关", row + 1));
                    if self.track_copilot {
                        println!("{COPILOT_COMPLETED}{row}");
                    }
                }
                if self.track_copilot && outcome.copilot.current() != previous {
                    match outcome.copilot.current() {
                        Some(row) => println!("{COPILOT_CURRENT}{row}"),
                        None => println!("{COPILOT_CURRENT}-"),
                    }
                }
                match code {
                    20000 => {
                        if let Some(reason) = copilot::error(&data) {
                            log(reason);
                        }
                    }
                    20001 if details["task"] == "BattleStartAll" => log("自动战斗 · 开始行动"),
                    20003 => {
                        if let Some(detail) = copilot::progress(&data) {
                            log(detail);
                        }
                    }
                    _ => (),
                }
            }
            match code {
                0 | 1 => bail!("核心内部错误"),
                3 => outcome.completed = true,
                30000 => match crate::report::submit(p, &data) {
                    Ok(()) => log("识别数据汇报成功"),
                    Err(e) => log(format!("数据汇报未完成 · {e}")),
                },
                10000 => {
                    outcome.failed = true;
                    log(format!("执行失败 · {title}"));
                }
                10001 if !self.reading_dorm.get() => log(format!("正在执行 · {title}")),
                10002 if !self.reading_dorm.get() => {
                    // MaaCore also marks a skipped Fight as completed. Keep
                    // the specific reason as the final record for that task.
                    if !outcome
                        .reported_fight
                        .take()
                        .is_some_and(|id| data["taskid"] == id)
                    {
                        log(format!("执行完成 · {title}"));
                    }
                }
                10004 => bail!("任务已停止"),
                20002 => outcome.slots.record(details["task"].as_str().unwrap_or("")),
                20003 => {
                    let results = home().join("results").join(p.id.to_string());
                    match what {
                        "EnterFacility" if details["facility"] == "Dorm" => {
                            if let Some(index @ 0..=3) = details["index"].as_u64() {
                                outcome.dorms = outcome.dorms.max(index as usize + 1);
                            }
                        }
                        "DepotInfo" if details["done"] == true => {
                            let stock: Value = serde_json::from_str(
                                details["data"].as_str().context("无库存数据")?,
                            )?;
                            ensure!(
                                stock.as_object().is_some_and(|v| !v.is_empty()),
                                "未获得有效库存，已停止补货"
                            );
                            write_json(&results.join("Depot.json"), &stock)?;
                            write_json(
                                &results.join("DepotSync.json"),
                                &chrono::Utc::now().to_rfc3339(),
                            )?;
                            outcome.inventory = Some(stock);
                            log("库存快照已保存");
                        }
                        "Finished" | "VideoRecognition"
                            if chain == "VideoRecognition" && details["filename"].is_string() =>
                        {
                            let cache = home().join("core-data/cache/CombatRecord");
                            crate::data::store_video(&cache, &results, details)?;
                            log("录像作业已保存到当前配置的识别结果中");
                        }
                        "StageDrops"
                        | "RecruitResult"
                        | "VideoRecognition"
                        | "RecruitTagsDetected" => {
                            write_json(&results.join(format!("{what}.json")), details)?;
                            let info = if what == "StageDrops" {
                                if let Ok(mut stock) = crate::data::inventory(&results)
                                    && crate::data::inventory_delta(&mut stock, &details["drops"])?
                                {
                                    let file = results.join("Depot.json");
                                    if !results.join("DepotSync.json").exists() {
                                        let at: chrono::DateTime<chrono::Utc> =
                                            fs::metadata(&file)?.modified()?.into();
                                        write_json(
                                            &results.join("DepotSync.json"),
                                            &at.to_rfc3339(),
                                        )?;
                                    }
                                    write_json(&file, &stock)?;
                                }
                                details["stats"]
                                    .as_array()
                                    .into_iter()
                                    .flatten()
                                    .filter_map(|i| {
                                        Some(format!(
                                            "{} × {}",
                                            i["itemName"].as_str()?,
                                            i["quantity"]
                                        ))
                                    })
                                    .collect::<Vec<_>>()
                                    .join("，")
                            } else {
                                details.to_string().chars().take(200).collect()
                            };
                            log(format!("{what} · {info}"));
                        }
                        "FightTimes" | "UseMedicine" | "RoguelikeInvestment" => {
                            log(format!("{what} · {details}"))
                        }
                        _ if chain == "OperBox"
                            && details["done"] == true
                            && details["own_opers"].is_array() =>
                        {
                            write_json(&results.join("OperBox.json"), details)?
                        }
                        _ => (),
                    }
                    if chain == "Fight"
                        && let Some(reason) = annihilation_result(what, details)
                    {
                        log(reason);
                        outcome.reported_fight = data["taskid"].as_u64();
                    }
                }
                _ => (),
            }
        }
        if unsafe { (self.api.AsstRunning)(self.handle) } == 0 {
            if outcome.completed {
                ensure!(!outcome.failed, "部分任务执行失败，请查看日志");
                return Ok(true);
            }
            ensure!(
                outcome.idle.get_or_insert_with(Instant::now).elapsed() < Duration::from_secs(5),
                "执行结束但未收到完成回调"
            );
        }
        Ok(false)
    }
}
fn launch(p: &Profile) -> Result<()> {
    let d = &p.device;
    let auto = p
        .tasks
        .iter()
        .any(|t| t.enabled && t.kind == "StartUp" && t.params["start_game_enabled"] == true);
    let path = if !d.launch.is_empty() {
        d.launch.clone().into()
    } else if auto && d.play() {
        let id = match d.client.as_str() {
            "YoStarEN" => "com.YoStarEN.Arknights",
            "YoStarJP" => "com.YoStarJP.Arknights",
            "YoStarKR" => "com.YoStarKR.Arknights",
            "txwy" => "tw.txwy.ios.arknights",
            _ => "com.hypergryph.arknights",
        };
        std::path::PathBuf::from(std::env::var_os("HOME").context("HOME")?).join(format!(
            "Library/Containers/io.playcover.PlayCover/Applications/{id}.app"
        ))
    } else {
        return Ok(());
    };
    ensure!(path.is_dir(), "找不到应用 · {}", path.display());
    log(format!("启动应用，等待 {} 秒", d.wait_seconds));
    let since = std::time::SystemTime::now();
    let mut open = Command::new("/usr/bin/open");
    if d.hidden_launch() || crate::model::background_test() {
        open.args(["-g", "-j"]);
    }
    ensure!(open.arg(path).status()?.success(), "启动应用失败");
    for _ in 0..d.wait_seconds * 10 {
        ensure!(!stopped(), "已停止");
        thread::sleep(Duration::from_millis(100));
    }
    minimize::new_player(d, since);
    Ok(())
}

pub fn process(req: Request) -> Result<()> {
    process_request(req, false)
}

fn process_request(req: Request, track: bool) -> Result<()> {
    let Request {
        runtime,
        profile: mut p,
        mode,
    } = req;
    let after = mode.completion(&p);
    let original_mode = mode;
    let track_copilot = mode == Mode::Battle && p.copilot.multi;
    let battle_verify = mode == Mode::BattleVerify;
    let mode = match mode {
        Mode::BattleVerify => Mode::Verify,
        mode if mode.runs_tasks() => Mode::Run,
        other => other,
    };
    if matches!(mode, Mode::Run | Mode::Verify) {
        p.check_run()?;
        if mode == Mode::Run {
            if p.run_limit_minutes > 0 {
                let limit = u64::from(p.run_limit_minutes) * 60;
                thread::spawn(move || {
                    thread::sleep(Duration::from_secs(limit));
                    log("已达到此配置的执行时限，正在停止任务");
                    STOP.store(true, Ordering::Relaxed);
                    thread::sleep(Duration::from_secs(8));
                    std::process::exit(124);
                });
            }
            let events = crate::calendar::events(&runtime);
            let calendar =
                crate::calendar::Calendar::new(&events, &p.device.client, chrono::Utc::now());
            let submitted: Vec<_> = p
                .tasks
                .iter()
                .filter(|t| track && t.enabled)
                .map(|t| t.id)
                .collect();
            calendar.apply(&mut p, log);
            for id in submitted {
                if !p.tasks.iter().any(|t| t.id == id) {
                    progress::emit(id, progress::Status::Skipped);
                }
            }
            if p.tasks.is_empty() {
                log("今天没有符合计划的任务，未连接设备");
                return Ok(());
            }
        }
        let maps = std::cell::OnceCell::new();
        for t in p.tasks.iter_mut().filter(|t| t.enabled) {
            if crate::copilot::is_task(&t.kind) {
                let maps = maps.get_or_init(|| crate::copilot::Maps::load(&runtime));
                crate::copilot::resolve(t, &runtime, maps, &STOP).with_context(|| t.title())?;
            }
            if t.kind == "Infrast"
                && t.params["mode"] == 10000
                && (t.params["cycle_plan"] != true
                    || t.params["plan_by_time"] == true
                    || mode == Mode::Verify)
            {
                crate::choices::resolve_shift(&runtime, &mut t.params, mode == Mode::Verify)?;
            }
        }
    }
    let scan_recruit = matches!(mode, Mode::Run | Mode::Verify)
        && p.tasks.iter().any(|t| t.enabled && recruit::limited(t));
    let scan_dorm =
        matches!(mode, Mode::Run | Mode::Verify) && p.tasks.iter().any(crate::rest::enabled);
    let mut core = Core::open(&runtime, &p.device, scan_recruit, scan_dorm)?;
    core.track_copilot = track_copilot;
    if let Mode::Rest(rooms) = original_mode {
        ensure!(
            (1..=4).contains(&rooms) && p.tasks.len() == 1 && crate::rest::enabled(&p.tasks[0]),
            "智能休息任务已失效"
        );
        core.connect(&p.device)?;
        core.revisit(&runtime, &p, &p.tasks[0], rooms)?;
        if p.back_home && !stopped() {
            unsafe {
                (core.api.AsstBackToHome)(core.handle);
            }
        }
        return Ok(());
    }
    if mode == Mode::Probe {
        log("核心加载验证通过");
        return Ok(());
    }
    // This mode never expands or submits the user's task queue, even when
    // the profile contains a StartUp task with an account selection.
    if mode == Mode::LaunchGame {
        bluestacks::prepare(&mut p.device, &runtime, true)?;
        ensure!(!stopped(), "已停止");
        core.connect(&p.device)?;
        log("明日方舟已打开，未执行任务队列");
        return Ok(());
    }
    let mut tasks = crate::data::expand(&p, mode == Mode::Verify);
    if track {
        for task in p.tasks.iter().filter(|t| t.kind == "UserDataUpdate") {
            if !tasks.iter().any(|t| t.id == task.id) {
                progress::emit(task.id, progress::Status::Skipped);
            }
        }
    }
    if matches!(mode, Mode::Run | Mode::Verify) {
        crate::roster::preflight(p.id, &tasks, mode == Mode::Run)?;
    }
    if tasks.is_empty() && mode == Mode::Run {
        log("本周期内数据已同步，跳过识别");
        return Ok(());
    }
    if mode == Mode::Connect
        || mode == Mode::Run && !tasks.iter().all(|t| t.kind == "VideoRecognition")
    {
        ensure!(!stopped(), "已停止");
        if mode == Mode::Run && p.device.bluestacks() {
            // Only move the first task's launch forward. Later StartUp tasks
            // may deliberately follow a CloseDown or another task.
            let startup = tasks
                .first_mut()
                .filter(|t| t.kind == "StartUp" && t.params["start_game_enabled"] == true);
            bluestacks::prepare(&mut p.device, &runtime, startup.is_some())?;
            if let Some(task) = startup {
                task.params["start_game_enabled"] = Value::Bool(false);
            }
        } else if mode == Mode::Run {
            launch(&p)?;
        }
        ensure!(!stopped(), "已停止");
        core.connect(&p.device)?;
        if mode == Mode::Connect {
            return Ok(());
        }
    }
    let results = home().join("results").join(p.id.to_string());
    let mut pending = false;
    for task in &tasks {
        core.progress.current = track.then_some(task.id);
        if crate::rest::enabled(task) && mode == Mode::Run {
            if pending {
                core.execute(&p)?;
            }
            pending = false;
            core.append(&p, task)?;
            let result = core.execute(&p)?;
            if after == AfterQueue::NONE && !tasks.iter().any(|t| t.kind == "CloseDown") {
                core.plan_rest(&runtime, &p, task, result.dorms, false)?;
            } else {
                log("智能休息 · 队列设置了关闭或电源操作，跳过后续轮换");
            }
        } else if recruit::limited(task) {
            if pending && mode == Mode::Run {
                core.execute(&p)?;
            }
            core.recruit(&p, task, mode)?;
            pending = false;
        } else if task.kind == "Mall"
            && mode == Mode::Run
            && (task.params["visit_friends_once"] == true
                || task.params["credit_fight_once"] == true)
        {
            let day = crate::data::MallDay::load(&p);
            let plan = day.prepare(task);
            if plan.params["visit_friends"] == false
                && plan.params["credit_fight"] != true
                && plan.params["shopping"] == false
            {
                log("本区服今日信用任务已完成");
            } else {
                if pending {
                    core.execute(&p)?;
                }
                core.append(&p, &plan)?;
                core.execute(&p)?;
                day.complete(&plan)?;
                pending = false;
            }
        } else if task.kind == "Infrast"
            && task.params["mode"] == 10000
            && task.params["cycle_plan"] == true
            && task.params["plan_by_time"] != true
            && mode == Mode::Run
        {
            if pending {
                core.execute(&p)?;
            }
            pending = false;
            let mut shift = task.clone();
            let path = results.join("Shifts.json");
            let mut state = crate::data::read(&path)
                .filter(Value::is_object)
                .unwrap_or_else(|| serde_json::json!({}));
            let key = crate::choices::shift_key(&task.params);
            let count = crate::choices::resolve_shift(&runtime, &mut shift.params, false)?;
            let initial = task.params["plan_index"].as_u64().unwrap_or(0);
            let index = state[&key].as_u64().unwrap_or(initial) % count;
            shift.params["plan_index"] = serde_json::json!(index);
            core.append(&p, &shift)?;
            core.execute(&p)?;
            state[&key] = serde_json::json!((index + 1) % count);
            write_json(&path, &state)?;
        } else if task.kind == "Fight"
            && task.params["inventory_target"] == true
            && mode == Mode::Run
        {
            if pending {
                core.execute(&p)?;
            }
            let inventory = crate::data::inventory(&results)?;
            if let Some(plan) = crate::data::to_deficit(task, &inventory)? {
                core.append(&p, &plan)?;
                core.execute(&p)?;
            } else {
                log("指定材料已达目标库存，跳过本次作战");
            }
            pending = false;
        } else if task.kind == "Stock" {
            let refresh = task.params["update_depot"] != false;
            if refresh {
                core.append(&p, &Task::new("Depot"))?;
            }
            let stock = if mode == Mode::Verify {
                serde_json::json!({})
            } else if refresh {
                core.execute(&p)?
                    .inventory
                    .context("库存未成功识别，未开始补货")?
            } else {
                if pending {
                    core.execute(&p)?;
                }
                crate::data::inventory(&results)?
            };
            pending = false;
            for fight in catalog::stock_tasks(&task.params, &stock)? {
                if mode == Mode::Verify {
                    core.append(&p, &fight)?;
                    continue;
                }
                // Previous stages may also have dropped the next material.
                let current = crate::data::inventory(&results)?;
                let id = fight.params["drops"]
                    .as_object()
                    .and_then(|m| m.keys().next())
                    .context("库存目标缺失")?;
                let mut item = task.params.clone();
                item["plans"] = serde_json::json!(
                    crate::editor::values(&item["plans"])
                        .iter()
                        .filter(|row| row["item"] == *id && row["stage"] == fight.params["stage"])
                        .take(1)
                        .collect::<Vec<_>>()
                );
                if let Some(actual) = catalog::stock_tasks(&item, &current)?.first() {
                    core.append(&p, actual)?;
                    core.execute(&p)?;
                } else {
                    log("材料已由前序关卡补齐，跳过本项");
                }
            }
        } else if crate::roster::needed(task) {
            if pending && mode == Mode::Run {
                core.execute(&p)?;
            }
            crate::roster::require(p.id, &task.params)?;
            core.append(&p, task)?;
            pending = true;
        } else {
            core.append(&p, task)?;
            pending = true;
        }
        if let Some((id, status)) = core.progress.finish_entry() {
            progress::emit(id, status);
        }
    }
    if mode == Mode::Run {
        if pending {
            core.execute(&p)?;
        }
        ensure!(!stopped(), "已停止");
        // Calendar, inventory and daily-limit filters can leave a successful
        // run with no device work. Never turn that into a host action.
        if let Some(last) = core.last_device_task.get() {
            if after.close_game && last != "CloseDown" {
                log("队列完成 · 关闭明日方舟");
                core.append(&p, &Task::new("CloseDown"))?;
                core.execute(&p).context("队列已完成，关闭明日方舟失败")?;
            } else if p.back_home
                && last != "CloseDown"
                && !after.close_emulator
                && unsafe { (core.api.AsstBackToHome)(core.handle) } == 0
            {
                log("返回主页未成功");
            }
            if after.host_action().is_some() {
                ensure!(!stopped(), "已停止");
                println!("{QUEUE_COMPLETED}");
            }
        } else if after != AfterQueue::NONE {
            log("未执行设备任务，跳过完成后动作");
        }
    } else if battle_verify {
        log("作业验证通过，未连接设备或执行任务");
    } else {
        log("队列验证通过，未连接设备或执行任务");
    }
    Ok(())
}
pub fn worker() -> Result<()> {
    let mut line = String::new();
    io::stdin().read_line(&mut line)?;
    let req: Request = serde_json::from_str(&line)?;
    // EOF (including a parent crash) and an explicit stop request both cancel the job.
    thread::spawn(|| {
        let _ = io::stdin().lock().read_line(&mut String::new());
        STOP.store(true, Ordering::Relaxed);
        thread::sleep(Duration::from_secs(8));
        std::process::exit(130);
    });
    let track = req.mode.is_user_queue();
    process_request(req, track)
}

#[cfg(test)]
mod tests {
    use super::annihilation_result;
    use serde_json::json;

    #[test]
    fn only_a_valid_weekly_settlement_confirms_the_limit() {
        let result = |progress| {
            annihilation_result(
                "StageDrops",
                &json!({"annihilation_weekly_process": progress}),
            )
        };
        for progress in [
            json!(null),
            json!([1799, 1800]),
            json!([0, 0]),
            json!([-1, 1800]),
            json!(["1800", 1800]),
            json!([1800]),
            json!([1800, 1800, 0]),
        ] {
            assert_eq!(result(progress), None);
        }
        assert_eq!(
            annihilation_result("StageDrops", &json!({"stats": []})),
            None
        );
        assert_eq!(
            result(json!([1600, 1600])).as_deref(),
            Some("剿灭作战 · 本周合成玉已达上限（1600/1600），已停止连刷")
        );
        assert!(result(json!([1801, 1800])).unwrap().contains("1801/1800"));
    }
}
