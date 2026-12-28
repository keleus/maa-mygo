//! Host actions run in the resident service after the queue worker has exited.
//! Game closure stays in the worker, using the existing MaaCore connection.
use crate::{
    adb,
    model::{self, Device},
};
use anyhow::{Context, Result, bail, ensure};
use objc2_app_kit::NSRunningApplication;
use serde::{Deserialize, Serialize};
use std::{
    path::Path,
    sync::atomic::{AtomicBool, Ordering},
    time::{Duration, Instant},
};

pub const GRACE_SECONDS: u64 = 30;

#[derive(Debug, Default, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum AfterAction {
    #[default]
    None,
    CloseGame,
    CloseEmulator,
    Sleep,
    Shutdown,
}

// Keep the original string for single choices and store combinations in
// execution order. A profile can never request two different power actions.
#[derive(Debug, Default, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(try_from = "Selection", into = "Selection")]
pub struct AfterQueue {
    pub close_game: bool,
    pub close_emulator: bool,
    power: Option<AfterAction>,
}

#[derive(Serialize, Deserialize)]
#[serde(untagged)]
enum Selection {
    One(AfterAction),
    Many(Vec<AfterAction>),
}

impl From<AfterAction> for AfterQueue {
    fn from(action: AfterAction) -> Self {
        Self::NONE.toggled(action)
    }
}

impl TryFrom<Selection> for AfterQueue {
    type Error = &'static str;
    fn try_from(selection: Selection) -> Result<Self, Self::Error> {
        let actions = match selection {
            Selection::One(action) => return Ok(action.into()),
            Selection::Many(actions) => actions,
        };
        let mut result = Self::NONE;
        for action in actions {
            if action == AfterAction::None
                || (action.power() && result.power() && !result.contains(action))
            {
                return Err("完成后动作冲突");
            }
            if !result.contains(action) {
                result = result.toggled(action);
            }
        }
        Ok(result)
    }
}

impl From<AfterQueue> for Selection {
    fn from(after: AfterQueue) -> Self {
        let actions = after.actions().collect::<Vec<_>>();
        match actions.as_slice() {
            [] => Self::One(AfterAction::None),
            [action] => Self::One(*action),
            _ => Self::Many(actions),
        }
    }
}

impl AfterQueue {
    pub const NONE: Self = Self {
        close_game: false,
        close_emulator: false,
        power: None,
    };

    pub fn toggled(mut self, action: AfterAction) -> Self {
        match action {
            AfterAction::None => return Self::NONE,
            AfterAction::CloseGame => self.close_game = !self.close_game,
            AfterAction::CloseEmulator => self.close_emulator = !self.close_emulator,
            AfterAction::Sleep | AfterAction::Shutdown => {
                self.power = (self.power != Some(action)).then_some(action);
            }
        }
        self
    }

    pub fn toggle_checked(&mut self, action: AfterAction, device: &Device) -> Result<()> {
        let next = self.toggled(action);
        if next.close_emulator && !self.close_emulator {
            next.check(device)?;
        }
        *self = next;
        Ok(())
    }

    pub fn contains(self, action: AfterAction) -> bool {
        match action {
            AfterAction::None => self == Self::NONE,
            AfterAction::CloseGame => self.close_game,
            AfterAction::CloseEmulator => self.close_emulator,
            AfterAction::Sleep | AfterAction::Shutdown => self.power == Some(action),
        }
    }

    pub fn power(self) -> bool {
        self.power.is_some()
    }

    pub fn host_action(self) -> Option<AfterAction> {
        if self.close_emulator {
            Some(AfterAction::CloseEmulator)
        } else {
            self.power
        }
    }

    pub fn power_action(self) -> Option<AfterAction> {
        self.power
    }

    pub fn check(self, device: &Device) -> Result<()> {
        if self.close_emulator {
            target(device)?;
        }
        Ok(())
    }

    pub fn actions(self) -> impl Iterator<Item = AfterAction> {
        AfterAction::CHOICES
            .into_iter()
            .skip(1)
            .filter(move |&a| self.contains(a))
    }

    pub fn label(self) -> String {
        if self == Self::NONE {
            return AfterAction::None.label().into();
        }
        self.actions()
            .map(AfterAction::label)
            .collect::<Vec<_>>()
            .join(" → ")
    }
}

impl AfterAction {
    pub const CHOICES: [Self; 5] = [
        Self::None,
        Self::CloseGame,
        Self::CloseEmulator,
        Self::Sleep,
        Self::Shutdown,
    ];

    pub fn label(self) -> &'static str {
        match self {
            Self::None => "不操作",
            Self::CloseGame => "关闭明日方舟",
            Self::CloseEmulator => "关闭模拟器",
            Self::Sleep => "Mac 睡眠",
            Self::Shutdown => "Mac 关机",
        }
    }

    pub fn power(self) -> bool {
        matches!(self, Self::Sleep | Self::Shutdown)
    }

    pub fn cancel_label(self) -> &'static str {
        match self {
            Self::Sleep => "取消睡眠",
            Self::Shutdown => "取消关机",
            _ => "取消操作",
        }
    }

    pub fn perform(
        self,
        device: &Device,
        stop: &AtomicBool,
        wait_for_exit: bool,
    ) -> Result<String> {
        ensure!(self.power() || self == Self::CloseEmulator, "无系统操作");
        AfterQueue::from(self).check(device)?;
        let stopped = || stop.load(Ordering::Relaxed);
        ensure!(!stopped(), "操作已取消");
        // Never request automation permission, touch a running app or send
        // emulator commands in any test, including the native window harness.
        if model::background_test() {
            return Ok(format!("测试已拦截 · {}", self.label()));
        }
        let deadline = Instant::now() + Duration::from_secs(60);
        let run = |program: &str, args: &[&str]| -> Result<String> {
            let reply = adb::interruptible(program, args, deadline, stopped)?;
            ensure!(reply.success, "{}", reply.text.trim());
            Ok(reply.text)
        };
        match self {
            Self::CloseEmulator => match target(device)? {
                Target::Avd => {
                    let response = run(&device.adb, &["-s", &device.address, "emu", "kill"])?;
                    ensure!(!response.contains("KO:"), "{}", response.trim());
                    if wait_for_exit {
                        wait_for_emulator(deadline, stopped, || {
                            let list = run(&device.adb, &["devices"])?;
                            ensure!(
                                list.contains("List of devices attached"),
                                "无法确认模拟器已断开"
                            );
                            Ok(!list.lines().any(|line| {
                                line.split_whitespace().next() == Some(device.address.as_str())
                            }))
                        })?;
                    }
                }
                Target::Local(port) => {
                    // Resolve only the process listening on the selected ADB
                    // port. Never quit every instance of a bundle by name.
                    let output = run(
                        "/usr/sbin/lsof",
                        &["-nP", "-a", &format!("-iTCP:{port}"), "-sTCP:LISTEN", "-t"],
                    )
                    .context("未找到当前 ADB 端口的模拟器进程")?;
                    let pid = listener(&output)?;
                    objc2::rc::autoreleasepool(|_| -> Result<()> {
                        let app = emulator_app(device, pid)?;
                        ensure!(!stopped(), "操作已取消");
                        ensure!(app.terminate(), "模拟器未接受退出请求");
                        if wait_for_exit {
                            wait_for_emulator(deadline, stopped, || Ok(app.isTerminated()))?;
                        }
                        Ok(())
                    })?;
                }
            },
            Self::Sleep => {
                run("/usr/bin/pmset", &["sleepnow"])?;
            }
            Self::Shutdown => {
                run(
                    "/usr/bin/osascript",
                    &["-e", r#"tell application "System Events" to shut down"#],
                )
                .context("无法请求关机，请检查 macOS「隐私与安全性 → 自动化」权限")?;
            }
            Self::None | Self::CloseGame => unreachable!(),
        }
        if self == Self::CloseEmulator && wait_for_exit {
            return Ok("模拟器已退出".into());
        }
        Ok(format!("已请求{}", self.label()))
    }
}

fn wait_for_emulator(
    deadline: Instant,
    stopped: impl Fn() -> bool,
    mut exited: impl FnMut() -> Result<bool>,
) -> Result<()> {
    loop {
        ensure!(!stopped(), "操作已取消");
        ensure!(Instant::now() < deadline, "等待模拟器退出超时，未确认退出");
        if exited()? {
            return Ok(());
        }
        std::thread::sleep(Duration::from_millis(250));
    }
}

#[derive(Debug, PartialEq, Eq)]
enum Target {
    Avd,
    Local(u16),
}

fn target(device: &Device) -> Result<Target> {
    ensure!(!device.play(), "PlayCover 没有可关闭的安卓模拟器");
    let address = device.address.as_str();
    if let Some(number) = address.strip_prefix("emulator-")
        && number.bytes().all(|b| b.is_ascii_digit())
        && number.parse::<u16>().is_ok_and(|n| n > 0)
    {
        return Ok(Target::Avd);
    }
    if let Some(("127.0.0.1" | "localhost" | "[::1]", port)) = address.rsplit_once(':')
        && port.bytes().all(|b| b.is_ascii_digit())
        && let Ok(port) = port.parse::<u16>()
        && port != 0
    {
        ensure!(
            device.launch.is_empty() || matches_app(device, &device.launch),
            "只支持关闭蓝叠、MuMu 和 Android Studio 模拟器，请检查启动应用"
        );
        return Ok(Target::Local(port));
    }
    bail!("只能关闭本机模拟器，请选择本机 ADB 端口或 emulator- 开头的虚拟设备")
}

fn matches_player(device: &Device, executable: &str) -> bool {
    (device.launch.is_empty() || device.launch == model::BLUESTACKS_APP)
        && executable == "/Library/Application Support/BlueStacks_polar/bin/player"
}

fn matches_app(device: &Device, bundle: &str) -> bool {
    let path = Path::new(bundle);
    (device.launch.is_empty() || path == Path::new(&device.launch))
        && matches!(
            path.file_name().and_then(|n| n.to_str()),
            Some(
                "BlueStacks Desktop.app"
                    | "BlueStacks Air.app"
                    | "BlueStacks.app"
                    | "MuMuPlayer.app"
                    | "MuMuPlayer Pro.app"
                    | "MuMuPlayerPro.app"
            )
        )
}

fn emulator_app(device: &Device, pid: i32) -> Result<objc2::rc::Retained<NSRunningApplication>> {
    let app = NSRunningApplication::runningApplicationWithProcessIdentifier(pid)
        .context("此 ADB 端口不属于可控制的模拟器应用")?;
    let bundle = app.bundleURL().and_then(|u| u.path());
    let matched = if let Some(bundle) = bundle {
        matches_app(device, &bundle.to_string())
    } else {
        // BlueStacks Desktop's launcher execs the player
        // outside the .app. Accept that binary only when
        // its own instance settings also match this port.
        app.executableURL()
            .and_then(|u| u.path())
            .is_some_and(|executable| {
                matches_player(device, &executable.to_string())
                    && adb::bluestacks_instance(&device.address).is_ok()
            })
    };
    ensure!(matched, "端口对应的应用与模拟器不匹配");
    Ok(app)
}

// Only control a newly launched app when the configured local ADB port
// identifies the exact player. A running instance may be in active use.
pub(crate) fn new_player(
    device: &Device,
    since: std::time::SystemTime,
    stopped: fn() -> bool,
) -> Result<objc2::rc::Retained<NSRunningApplication>> {
    ensure!(
        !model::background_test() && device.hidden_launch(),
        "未请求后台启动"
    );
    let Target::Local(port) = target(device)? else {
        bail!("未指定本地端口")
    };
    let result = adb::interruptible(
        "/usr/sbin/lsof",
        &["-nP", "-a", &format!("-iTCP:{port}"), "-sTCP:LISTEN", "-t"],
        Instant::now() + Duration::from_secs(2),
        stopped,
    )?;
    ensure!(result.success, "未找到已启动的实例");
    let app = emulator_app(device, listener(&result.text)?)?;
    ensure!(
        app.launchDate().is_some_and(|d| d.timeIntervalSince1970()
            >= since
                .duration_since(std::time::UNIX_EPOCH)
                .unwrap_or_default()
                .as_secs_f64()),
        "已有实例"
    );
    Ok(app)
}

fn listener(output: &str) -> Result<i32> {
    let mut pids = output.split_whitespace().map(str::parse::<i32>);
    let pid = pids.next().context("未找到模拟器进程")??;
    ensure!(
        pid > 1 && pids.all(|n| n == Ok(pid)),
        "无法唯一确定模拟器实例，已跳过关闭"
    );
    Ok(pid)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::model::{Profile, Settings};

    #[test]
    fn after_queue_is_opt_in_and_local_to_the_profile() {
        let mut settings = Settings::default();
        let mut legacy = serde_json::to_value(&settings).unwrap();
        legacy["profiles"][0]
            .as_object_mut()
            .unwrap()
            .remove("after_queue");
        let loaded: Settings = serde_json::from_value(legacy).unwrap();
        assert_eq!(loaded.current().after_queue, AfterQueue::NONE);
        for action in [
            AfterAction::CloseGame,
            AfterAction::CloseEmulator,
            AfterAction::Sleep,
            AfterAction::Shutdown,
        ] {
            settings.current_mut().after_queue = action.into();
            settings.save(&model::home()).unwrap();
            assert_eq!(
                Settings::load(&model::home())
                    .unwrap()
                    .current()
                    .after_queue,
                action.into()
            );
            assert_eq!(Profile::blank("另一套").after_queue, AfterQueue::NONE);
        }
    }

    #[test]
    fn legacy_choices_and_combinations_have_stable_order() {
        use AfterAction::*;
        use serde_json::{from_value, json, to_value};
        for (action, value) in AfterAction::CHOICES.into_iter().zip([
            "none",
            "close_game",
            "close_emulator",
            "sleep",
            "shutdown",
        ]) {
            let after = from_value::<AfterQueue>(json!(value)).unwrap();
            assert_eq!(after, AfterQueue::from(action));
            assert_eq!(to_value(after).unwrap(), value);
        }
        let after = from_value::<AfterQueue>(json!([
            "shutdown",
            "close_emulator",
            "close_game",
            "close_game"
        ]))
        .unwrap();
        assert_eq!(after.label(), "关闭明日方舟 → 关闭模拟器 → Mac 关机");
        assert_eq!(
            to_value(after).unwrap(),
            json!(["close_game", "close_emulator", "shutdown"])
        );
        assert_eq!(
            after.toggled(Sleep).label(),
            "关闭明日方舟 → 关闭模拟器 → Mac 睡眠"
        );
        assert_eq!(after.toggled(Shutdown).label(), "关闭明日方舟 → 关闭模拟器");
        assert_eq!(after.toggled(None), AfterQueue::NONE);
        for bad in [
            json!(["sleep", "shutdown"]),
            json!(["none", "close_game"]),
            json!(["other"]),
        ] {
            assert!(from_value::<AfterQueue>(bad).is_err());
        }
    }

    #[test]
    fn emulator_exit_must_be_confirmed_before_power() {
        let later = Instant::now() + Duration::from_secs(3);
        assert!(wait_for_emulator(later, || true, || panic!("cancelled")).is_err());
        assert!(wait_for_emulator(Instant::now(), || false, || panic!("timed out")).is_err());
        assert!(wait_for_emulator(later, || false, || bail!("unavailable")).is_err());
        let mut attempts = 0;
        wait_for_emulator(
            later,
            || false,
            || {
                attempts += 1;
                Ok(attempts == 2)
            },
        )
        .unwrap();
        assert_eq!(attempts, 2);
    }

    #[test]
    fn close_emulator_only_accepts_a_local_android_target() {
        let mut d = Device::default();
        for bad in [
            "10.0.0.3:5555",
            "127.0.0.1:0",
            "127.0.0.1:+5555",
            "localhost:65536",
            "emulator-",
            "emulator-abc",
            "USB123",
            "other.local:5555",
        ] {
            d.address = bad.into();
            assert!(target(&d).is_err(), "{bad}");
        }
        d.address = "emulator-5554".into();
        assert_eq!(target(&d).unwrap(), Target::Avd);
        d.address = "127.0.0.1:6610".into();
        assert_eq!(target(&d).unwrap(), Target::Local(6610));
        assert!(matches_app(&d, model::BLUESTACKS_APP));
        assert!(!matches_app(&d, "/Applications/Other.app"));
        d.launch = model::BLUESTACKS_APP.into();
        assert!(!matches_app(&d, "/Applications/MuMuPlayer.app"));
        let player = "/Library/Application Support/BlueStacks_polar/bin/player";
        assert!(matches_player(&d, player));
        assert!(!matches_player(&d, "/tmp/player"));
        d.launch = "/Applications/Other.app".into();
        assert!(target(&d).is_err());
        assert!(!matches_player(&d, player));
        d.launch.clear();
        d.touch = "MacPlayTools".into();
        assert!(target(&d).is_err());
        assert_eq!(listener("203\n203\n").unwrap(), 203);
        for output in ["", "0", "-1", "203\n404", "203\nerror"] {
            assert!(listener(output).is_err());
        }
    }

    #[test]
    fn test_runs_never_issue_a_host_action() {
        let d = Device::default();
        for action in [
            AfterAction::CloseEmulator,
            AfterAction::Shutdown,
            AfterAction::Sleep,
        ] {
            let skipped = action.perform(&d, &AtomicBool::new(false), false).unwrap();
            assert!(skipped.contains("测试已拦截"));
            assert!(action.perform(&d, &AtomicBool::new(true), false).is_err());
        }
    }
}
