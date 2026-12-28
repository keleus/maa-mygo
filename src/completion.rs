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
pub enum AfterQueue {
    #[default]
    None,
    CloseGame,
    CloseEmulator,
    Sleep,
    Shutdown,
}

impl AfterQueue {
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

    pub fn on_host(self) -> bool {
        self.power() || self == Self::CloseEmulator
    }

    pub fn check(self, device: &Device) -> Result<()> {
        if self == Self::CloseEmulator {
            target(device)?;
        }
        Ok(())
    }

    pub fn perform(self, device: &Device, stop: &AtomicBool) -> Result<String> {
        ensure!(self.on_host(), "无系统操作");
        self.check(device)?;
        let stopped = || stop.load(Ordering::Relaxed);
        ensure!(!stopped(), "操作已取消");
        // Never request automation permission, touch a running app or send
        // emulator commands in any test, including the native window harness.
        if model::background_test() {
            return Ok(format!("测试已拦截 · {}", self.label()));
        }
        let run = |program: &str, args: &[&str]| -> Result<String> {
            let reply = adb::interruptible(
                program,
                args,
                Instant::now() + Duration::from_secs(60),
                stopped,
            )?;
            ensure!(reply.success, "{}", reply.text.trim());
            Ok(reply.text)
        };
        match self {
            Self::CloseEmulator => match target(device)? {
                Target::Avd => {
                    let response = run(&device.adb, &["-s", &device.address, "emu", "kill"])?;
                    ensure!(!response.contains("KO:"), "{}", response.trim());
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
        Ok(format!("已请求{}", self.label()))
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
        assert_eq!(loaded.current().after_queue, AfterQueue::None);
        for action in [
            AfterQueue::CloseGame,
            AfterQueue::CloseEmulator,
            AfterQueue::Sleep,
            AfterQueue::Shutdown,
        ] {
            settings.current_mut().after_queue = action;
            settings.save(&model::home()).unwrap();
            assert_eq!(
                Settings::load(&model::home())
                    .unwrap()
                    .current()
                    .after_queue,
                action
            );
            assert_eq!(Profile::blank("另一套").after_queue, AfterQueue::None);
        }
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
            AfterQueue::CloseEmulator,
            AfterQueue::Shutdown,
            AfterQueue::Sleep,
        ] {
            let skipped = action.perform(&d, &AtomicBool::new(false)).unwrap();
            assert!(skipped.contains("测试已拦截"));
            assert!(action.perform(&d, &AtomicBool::new(true)).is_err());
        }
    }
}
