//! Low-level control on the worker thread. Resolve these symbols on demand so
//! an older runtime can still run the ordinary task queue.
use super::{Core, Handle, Outcome, Profile, Runtime, Task, stopped};
use crate::catalog;
use anyhow::{Context, Result, bail, ensure};
use serde::Deserialize;
use serde_json::{Map, Value, json};
use std::{
    collections::HashMap,
    ffi::{CString, c_char, c_void},
    io::{self, BufRead, Write},
    path::{Path, PathBuf},
    sync::mpsc::{self, RecvTimeoutError, TryRecvError},
    thread,
    time::{Duration, Instant},
};

// ControlScaleProxy uses the same logical coordinates as the preview cache.
const WIDTH: i32 = 1280;
const HEIGHT: i32 = 720;
const BGR_LEN: usize = (WIDTH * HEIGHT * 3) as usize;
type Capture = unsafe extern "C" fn(Handle, u8) -> i32;
type Click = unsafe extern "C" fn(Handle, i32, i32, u8) -> i32;
type Image = unsafe extern "C" fn(Handle, *mut c_void, u64) -> u64;
type SetParams = unsafe extern "C" fn(Handle, i32, *const c_char) -> u8;

#[derive(Clone, Copy)]
pub(super) enum Format {
    Png,
    Bgr,
}

impl Format {
    fn for_path(path: &Path) -> Result<Self> {
        match path.extension().and_then(|s| s.to_str()) {
            Some("png") => Ok(Self::Png),
            Some("bgr") => Ok(Self::Bgr),
            _ => bail!("截图路径请使用 .png 或 .bgr 后缀"),
        }
    }

    fn check(self, data: &[u8]) -> Result<()> {
        match self {
            Self::Png => ensure!(
                data.starts_with(b"\x89PNG\r\n\x1a\n\0\0\0\rIHDR")
                    && data.get(16..20) == Some(WIDTH.to_be_bytes().as_slice())
                    && data.get(20..24) == Some(HEIGHT.to_be_bytes().as_slice())
                    && data.ends_with(b"IEND\xaeB\x60\x82"),
                "核心返回的 PNG 截图无效或尺寸不符"
            ),
            Self::Bgr => ensure!(data.len() == BGR_LEN, "核心返回的 BGR 截图大小不符"),
        }
        Ok(())
    }
}

fn check_point(x: i32, y: i32) -> Result<()> {
    ensure!(
        (0..WIDTH).contains(&x) && (0..HEIGHT).contains(&y),
        "点击位置超出 1280 × 720 画面"
    );
    Ok(())
}

impl Core {
    // Called only between task batches. An async id acknowledges submission,
    // not success. Do not read a previous cached frame or retry a tap on timeout.
    fn wait_call(&self, id: i32, operation: &str) -> Result<()> {
        ensure!(id > 0, "核心拒绝 {operation}");
        let begin = Instant::now();
        loop {
            ensure!(!stopped(), "已停止");
            ensure!(
                begin.elapsed() < Duration::from_secs(15),
                "{operation} 回调超时，执行结果未知"
            );
            match self.rx.recv_timeout(Duration::from_millis(100)) {
                Ok((0 | 1, _)) => bail!("核心内部错误"),
                Ok((4, data)) if data["async_call_id"] == id => {
                    ensure!(
                        data["what"] == operation && data["details"]["ret"] == true,
                        "{operation} 执行失败"
                    );
                    return Ok(());
                }
                Err(RecvTimeoutError::Disconnected) => bail!("核心回调已断开"),
                _ => (),
            }
        }
    }

    fn check_idle(&self) -> Result<()> {
        ensure!(!stopped(), "已停止");
        ensure!(
            unsafe { (self.api.AsstRunning)(self.handle) } == 0,
            "请等待当前任务执行完成"
        );
        Ok(())
    }

    pub(super) fn click(&self, x: i32, y: i32) -> Result<()> {
        check_point(x, y)?;
        self.check_idle()?;
        // SAFETY: AsstCaller.h uses signed 32-bit coordinates and uint8_t block.
        let id = unsafe { self.api.lib.get::<Click>(b"AsstAsyncClick\0")?(self.handle, x, y, 0) };
        self.wait_call(id, "Click")
    }

    pub(super) fn screenshot(&self, format: Format) -> Result<Vec<u8>> {
        self.check_idle()?;
        let id = unsafe { self.api.lib.get::<Capture>(b"AsstAsyncScreencap\0")?(self.handle, 0) };
        self.wait_call(id, "Screencap")?;
        self.cached_frame(format)
    }

    // Only read after a successful screenshot or a task that captured the
    // desired page. A fresh preview request would replace that exact frame.
    pub(super) fn cached_frame(&self, format: Format) -> Result<Vec<u8>> {
        self.check_idle()?;
        let symbol = match format {
            Format::Png => c"AsstGetImage",
            Format::Bgr => c"AsstGetImageBgr",
        };
        // SAFETY: both getters have the same ABI. The buffer stays writable
        // throughout the synchronous copy. AsstSize is uint64_t, including -1.
        let get = unsafe { self.api.lib.get::<Image>(symbol.to_bytes_with_nul())? };
        let capacity = match format {
            Format::Png => 4 * 1024 * 1024,
            Format::Bgr => BGR_LEN,
        };
        let mut bytes = vec![0u8; capacity];
        let size = unsafe { get(self.handle, bytes.as_mut_ptr().cast(), bytes.len() as u64) };
        ensure!((1..=bytes.len() as u64).contains(&size), "读取截图失败");
        bytes.truncate(size as usize);
        format.check(&bytes)?;
        Ok(bytes)
    }

    pub(super) fn set_task_params(&self, id: i32, p: &Profile, task: &Task) -> Result<()> {
        ensure!(id > 0 && !stopped(), "任务编号无效或任务已停止");
        catalog::validate(task)?;
        let args = CString::new(serde_json::to_vec(&p.params(task))?)?;
        // SAFETY: pass the complete task parameters, borrowed until return.
        let ok = unsafe {
            self.api.lib.get::<SetParams>(b"AsstSetTaskParams\0")?(self.handle, id, args.as_ptr())
        };
        ensure!(ok != 0, "任务 {id} 已结束或核心拒绝修改参数");
        Ok(())
    }
}

#[derive(Deserialize)]
#[serde(tag = "op", rename_all = "snake_case", deny_unknown_fields)]
enum Command {
    Screenshot {
        path: PathBuf,
    },
    Click {
        x: i32,
        y: i32,
    },
    Append {
        kind: String,
        #[serde(default)]
        params: Map<String, Value>,
    },
    SetParams {
        id: i32,
        params: Map<String, Value>,
    },
    Start,
    Wait,
    Stop,
    Quit,
}

// A patch only replaces the named top-level fields. In particular, changing
// times must not reset the task's medicine, tag, or reporting settings.
fn patched(mut task: Task, patch: Map<String, Value>, running: bool) -> Result<Task> {
    let spec = catalog::spec(&task.kind).context("未知任务")?;
    ensure!(
        !matches!(task.kind.as_str(), "Stock" | "UserDataUpdate"),
        "组合任务请通过普通队列运行"
    );
    for (key, value) in patch {
        ensure!(
            spec.fields.iter().any(|f| f.key == key),
            "{} 没有参数 {key}",
            task.kind
        );
        ensure!(
            !matches!(
                key.as_str(),
                "backup_stages"
                    | "inventory_target"
                    | "extend_medicine"
                    | "visit_friends_once"
                    | "credit_fight_once"
                    | "plan_by_time"
                    | "cycle_plan"
                    | "assist_operbox"
                    | "use_imported_roster"
                    | "recruit_limit"
            ),
            "{key} 需要使用普通队列"
        );
        if running {
            ensure!(
                task.kind == "Fight"
                    && matches!(
                        key.as_str(),
                        "times"
                            | "series"
                            | "medicine"
                            | "medicine_expire_days"
                            | "stone"
                            | "drops"
                    ),
                "运行中不支持修改 {}.{key}",
                task.kind
            );
        }
        task.params[key] = value;
    }
    catalog::validate(&task)?;
    Ok(task)
}

fn reply(value: Value) -> Result<()> {
    let mut out = io::stdout().lock();
    writeln!(out, "@control {value}")?;
    out.flush()?;
    Ok(())
}

pub fn session(runtime: &Runtime, profile: &Profile) -> Result<()> {
    let core = Core::open(runtime, &profile.device, false, false)?;
    core.connect(&profile.device)?;
    let (tx, rx) = mpsc::sync_channel(1);
    // Keep all FFI calls on one thread. The reader never owns a core handle.
    thread::spawn(move || {
        for line in io::stdin().lock().lines() {
            if tx.send(line).is_err() {
                break;
            }
        }
    });
    let result = control_loop(&core, profile.clone(), rx);
    if unsafe { (core.api.AsstRunning)(core.handle) } != 0 {
        unsafe { (core.api.AsstStop)(core.handle) };
    }
    result
}

struct Batch {
    begin: Instant,
    outcome: Outcome,
    done: bool,
}

impl Batch {
    fn poll(&mut self, core: &Core, profile: &Profile) -> Result<()> {
        let limit = u64::from(profile.run_limit_minutes) * 60;
        ensure!(
            limit == 0 || self.begin.elapsed().as_secs() < limit,
            "已达到此配置的执行时限"
        );
        self.done = core.poll(profile, &mut self.outcome)?;
        Ok(())
    }
}

fn control_loop(
    core: &Core,
    mut profile: Profile,
    input: mpsc::Receiver<io::Result<String>>,
) -> Result<()> {
    profile.tasks.clear();
    let mut ids = HashMap::new();
    let mut batch: Option<Batch> = None;
    reply(json!({"ready":true,"width":WIDTH,"height":HEIGHT}))?;
    loop {
        let line = if let Some(active) = batch.as_mut().filter(|b| !b.done) {
            active.poll(core, &profile)?;
            match input.try_recv() {
                Ok(line) => line?,
                Err(TryRecvError::Empty) => continue,
                Err(TryRecvError::Disconnected) => bail!("控制输入已关闭，请在 start 后发送 wait"),
            }
        } else {
            let Ok(line) = input.recv() else { break };
            line?
        };
        if line.trim().is_empty() {
            continue;
        }
        let command: Command = serde_json::from_str(&line).context("控制指令格式有误")?;
        match command {
            Command::Quit | Command::Stop => {
                reply(json!({"closing":true}))?;
                break;
            }
            Command::Wait => {
                let mut active = batch.take().context("未启动任务")?;
                while !active.done {
                    active.poll(core, &profile)?;
                }
                profile.tasks.clear();
                ids.clear();
                reply(json!({"completed":true}))?;
            }
            Command::SetParams { id, params } => {
                ensure!(!batch.as_ref().is_some_and(|b| b.done), "任务已结束");
                let index: usize = *ids.get(&id).context("未知任务编号")?;
                let task = &profile.tasks[index];
                // CustomTask::set_params adds another ProcessTask on each call.
                ensure!(task.kind != "Custom", "自定义流程不支持重复设置参数");
                ensure!(!params.is_empty(), "请指定要修改的参数");
                let updated = patched(task.clone(), params, batch.is_some())?;
                core.set_task_params(id, &profile, &updated)?;
                profile.tasks[index] = updated;
                reply(json!({"updated":id}))?;
            }
            _ if batch.is_some() => bail!("请先发送 wait 等待本批任务结束"),
            Command::Start => {
                ensure!(!ids.is_empty(), "控制队列为空");
                core.start()?;
                batch = Some(Batch {
                    begin: Instant::now(),
                    outcome: Outcome::default(),
                    done: false,
                });
                reply(json!({"started":true}))?;
            }
            Command::Append { kind, params } => {
                let task = patched(Task::new(&kind), params, false)?;
                let id = core.append(&profile, &task)?;
                ids.insert(id, profile.tasks.len());
                profile.tasks.push(task);
                reply(json!({"id":id}))?;
            }
            Command::Click { x, y } => {
                core.click(x, y)?;
                reply(json!({"clicked":[x,y]}))?;
            }
            Command::Screenshot { path } => {
                let format = Format::for_path(&path)?;
                let dir = path
                    .parent()
                    .filter(|p| !p.as_os_str().is_empty())
                    .unwrap_or(Path::new("."));
                let mut file = tempfile::NamedTempFile::new_in(dir)?;
                file.write_all(&core.screenshot(format)?)?;
                file.persist_noclobber(&path)
                    .context("保存截图失败，请使用未占用的路径")?;
                reply(json!({"saved":path,"width":WIDTH,"height":HEIGHT}))?;
            }
        }
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn click_uses_preview_bounds() {
        for (x, y) in [(0, 0), (1279, 719)] {
            check_point(x, y).unwrap();
        }
        for (x, y) in [(-1, 0), (0, -1), (1280, 0), (0, 720)] {
            assert!(check_point(x, y).is_err());
        }
        for line in [
            r#"{"op":"click","x":1}"#,
            r#"{"op":"click","x":1,"y":2,"repeat":2}"#,
            r#"{"op":"click","x":1.2,"y":2}"#,
        ] {
            assert!(serde_json::from_str::<Command>(line).is_err());
        }
    }

    #[test]
    fn rejects_wrong_or_truncated_frames() {
        let data = vec![0u8; BGR_LEN];
        Format::Bgr.check(&data).unwrap();
        assert!(Format::Bgr.check(&data[1..]).is_err());
        assert!(Format::Png.check(&data).is_err());
        assert!(Format::Png.check(b"\x89PNG\r\n\x1a\n").is_err());
        assert!(Format::for_path(Path::new("wrong.jpg")).is_err());
    }

    fn patch(task: &Task, params: Value, running: bool) -> Result<Task> {
        patched(task.clone(), params.as_object().unwrap().clone(), running)
    }

    #[test]
    fn live_patch_preserves_unrelated_fields_and_validates_changes() {
        let task = patch(
            &Task::new("Fight"),
            json!({"medicine": 2, "stage": "1-7"}),
            false,
        )
        .unwrap();
        let next = patch(&task, json!({"times": 1}), true).unwrap();
        assert_eq!(next.params["medicine"], 2);
        assert_eq!(next.params["stage"], "1-7");
        assert_eq!(next.params["times"], 1);
        assert!(task.params.get("times").is_none());
        assert_eq!(next.params["series"], 0);
        for params in [
            json!({"stage":"CE-6"}),
            json!({"times":0}),
            json!({"series":11}),
            json!({"timse":3}),
        ] {
            assert!(patch(&task, params, true).is_err());
        }
    }

    #[test]
    fn direct_tasks_do_not_silently_bypass_client_limits() {
        let task = Task::new("Recruit");
        assert!(patch(&task, json!({"recruit_limit":2}), false).is_err());
        assert!(patch(&task, json!({"times":2}), true).is_err());
        let read_only = patch(&task, json!({"times":0,"expedite":true}), false).unwrap();
        let args = Profile::new("测试").params(&read_only);
        assert_eq!(args["expedite"], false);
        assert_eq!(args["confirm"], json!([]));
    }
}
