//! Launch the configured BlueStacks Desktop instance only. ADB can become
//! reachable before Android has started the package manager or the desktop.
mod fullscreen;
use super::{Device, Runtime, log, stopped};
use crate::{adb, data, model};
use anyhow::{Context, Result, bail, ensure};
use std::{
    io,
    path::Path,
    thread,
    time::{Duration, Instant},
};

const BOOT_TIMEOUT: Duration = Duration::from_secs(90);
const DIRECT_GRACE: Duration = Duration::from_secs(8);
const FOCUS: &str = "dumpsys window | grep -E 'mCurrentFocus=|mFocusedApp='";

fn package(runtime: &Runtime, client: &str) -> Result<String> {
    runtime
        .layers()
        .iter()
        .rev()
        .find_map(|root| {
            let config = data::read(root.join("resource/config.json"))?;
            let name = config["packageName"][client].as_str()?;
            (name.contains('.')
                && name.split('.').all(|part| {
                    !part.is_empty() && part.bytes().all(|c| c.is_ascii_alphanumeric() || c == b'_')
                }))
            .then(|| name.to_owned())
        })
        .with_context(|| format!("MaaCore 资源中找不到 {client} 的安卓包名"))
}

fn launcher<'a>(output: &'a str, package: &str) -> Option<&'a str> {
    output.lines().map(str::trim).find(|line| {
        line.split_once('/').is_some_and(|(p, activity)| {
            p == package
                && !activity.is_empty()
                && activity
                    .bytes()
                    .all(|b| b.is_ascii_alphanumeric() || b == b'.' || b == b'_')
        })
    })
}

fn focused(output: &str, package: &str) -> bool {
    let mut focus = output
        .lines()
        .map(str::trim)
        .filter(|l| l.starts_with("mCurrentFocus="));
    focus.next().is_some_and(|line| {
        line.starts_with("mCurrentFocus=Window{") && has_component(line, package)
    }) && focus.next().is_none()
}

fn has_component(line: &str, package: &str) -> bool {
    line.split_whitespace()
        .any(|field| field.split_once('/').is_some_and(|(p, _)| p == package))
}

fn timed_out(e: &anyhow::Error) -> bool {
    e.downcast_ref::<io::Error>()
        .is_some_and(|e| e.kind() == io::ErrorKind::TimedOut)
}

fn wait(deadline: Instant, reason: &str) -> Result<()> {
    for _ in 0..5 {
        ensure!(!stopped(), "已停止");
        ensure!(
            Instant::now() < deadline,
            "等待{reason}超时，请检查蓝叠实例、调试开关和游戏状态"
        );
        thread::sleep(Duration::from_millis(100));
    }
    Ok(())
}

struct Player<'a> {
    device: &'a Device,
    deadline: Instant,
}

impl Player<'_> {
    fn adb(&self, args: &[&str]) -> Result<adb::Reply> {
        let deadline = self.deadline.min(Instant::now() + Duration::from_secs(6));
        match adb::interruptible(&self.device.adb, args, deadline, stopped) {
            Ok(reply) => Ok(reply),
            Err(e) if e.kind() == io::ErrorKind::Interrupted => bail!("已停止"),
            Err(e) if e.kind() == io::ErrorKind::TimedOut => {
                Err(e).context("蓝叠 ADB 响应超时，请检查模拟器和端口")
            }
            Err(e) => Err(e).context("无法运行 ADB，请检查可执行文件路径"),
        }
    }

    fn shell(&self, cmd: &[&str]) -> Result<adb::Reply> {
        let mut args = vec!["-s", &self.device.address, "shell"];
        args.extend_from_slice(cmd);
        self.adb(&args)
    }

    fn online(&self) -> Result<bool> {
        let list = self.adb(&["devices"])?;
        ensure!(list.success, "无法读取 ADB 设备列表");
        match adb::device_state(&list.text, &self.device.address) {
            Some("device") => Ok(true),
            Some("unauthorized" | "authorizing") => {
                bail!("蓝叠尚未授权，请在模拟器中允许 ADB 调试")
            }
            _ => Ok(false),
        }
    }

    fn connect(&self) -> Result<bool> {
        if self.online()? {
            return Ok(true);
        }
        let result = self.adb(&["connect", &self.device.address])?;
        ensure!(
            !result.text.contains("failed to authenticate"),
            "请在蓝叠中允许 ADB 调试"
        );
        // The handshake may finish before the device appears in the list.
        // A refusal can also exit with code 0.
        Ok(self.online()?
            || result
                .text
                .lines()
                .any(|l| l.starts_with("connected to ") || l.starts_with("already connected to ")))
    }

    fn open(&self, instance: &str, package: Option<&str>) -> Result<()> {
        ensure!(
            Path::new(&self.device.launch).is_dir(),
            "找不到应用 · {}",
            self.device.launch
        );
        let vm = format!("--vm={instance}");
        let mut args = vec!["-g", "-n"];
        if model::background_test() || self.device.hidden_launch() {
            args.push("-j");
        }
        args.extend([
            self.device.launch.as_str(),
            "--args",
            "--player",
            "--guest",
            "--present=embed",
            "--chrome=mac",
            &vm,
        ]);
        let flag;
        if let Some(package) = package {
            flag = format!("--launch-package={package}");
            args.push(&flag);
            log(format!("启动蓝叠 {instance}，请求直接打开 {package}"));
        } else {
            log(format!("启动蓝叠 {instance}"));
        }
        let reply = adb::interruptible("/usr/bin/open", &args, self.deadline, stopped)
            .context("无法启动蓝叠")?;
        ensure!(reply.success, "启动蓝叠失败 · {}", reply.text.trim());
        Ok(())
    }

    fn android_ready(&self) -> Result<bool> {
        if !self.connect()? {
            return Ok(false);
        }
        let prop = self.shell(&["getprop", "sys.boot_completed"])?;
        if !prop.success || prop.text.trim() != "1" {
            return Ok(false);
        }
        let pm = self.shell(&["pm", "path", "android"])?;
        Ok(pm.success && pm.text.lines().any(|l| l.starts_with("package:")))
    }

    fn wait_android(&self) -> Result<()> {
        log(format!(
            "等待蓝叠 ADB 和 Android 就绪 · {}",
            self.device.address
        ));
        loop {
            match self.android_ready() {
                Ok(true) => return Ok(()),
                Ok(false) => (),
                // The port forward can accept TCP well before adbd can complete a handshake.
                Err(e) if timed_out(&e) => (),
                Err(e) => return Err(e),
            }
            wait(self.deadline, "蓝叠和 Android 就绪")?;
        }
    }

    fn game_open(&self, package: &str) -> Result<bool> {
        let focus = self.shell(&[FOCUS])?;
        Ok(focus.success && focused(&focus.text, package))
    }

    fn start_game(&self, package: &str, cold: bool) -> Result<()> {
        let path = self.shell(&["pm", "path", package])?;
        ensure!(
            path.success && path.text.lines().any(|l| l.starts_with("package:")),
            "蓝叠未安装 {package}，请检查实例和游戏区服"
        );
        let grace = Instant::now() + DIRECT_GRACE;
        loop {
            if self.game_open(package)? {
                log(format!("明日方舟已在前台 · {package}"));
                return Ok(());
            }
            if !cold || Instant::now() >= grace {
                break;
            }
            wait(self.deadline, "蓝叠直启游戏")?;
        }
        log(format!("通过 ADB 启动明日方舟 · {package}"));
        // Desktop can resolve a package-only intent yet refuse to launch it.
        // Ask the selected guest for its exported launcher component.
        let resolved = self.shell(&[
            "cmd",
            "package",
            "resolve-activity",
            "--brief",
            "-a",
            "android.intent.action.MAIN",
            "-c",
            "android.intent.category.LAUNCHER",
            "-p",
            package,
        ])?;
        let component = launcher(&resolved.text, package)
            .filter(|_| resolved.success)
            .with_context(|| format!("未找到 {package} 的启动入口"))?;
        if self.game_open(package)? {
            return Ok(());
        }
        let start = self.shell(&[
            "am",
            "start",
            "--activity-single-top",
            "-a",
            "android.intent.action.MAIN",
            "-c",
            "android.intent.category.LAUNCHER",
            "-n",
            component,
        ])?;
        ensure!(
            start.success && !start.text.contains("Error:") && !start.text.contains("Exception"),
            "无法启动 {package} · {}",
            start.text.trim()
        );
        while !self.game_open(package)? {
            wait(self.deadline, "明日方舟进入前台")?;
        }
        log(format!("明日方舟已在前台 · {package}"));
        Ok(())
    }
}

pub(super) fn prepare(d: &mut Device, runtime: &Runtime, start_game: bool) -> Result<()> {
    ensure!(d.bluestacks(), "请在设备连接页开启蓝叠 Desktop 自动启动");
    let instance = adb::bluestacks_instance(&d.address)?;
    d.address = format!("127.0.0.1:{}", instance.port);
    let package = start_game
        .then(|| package(runtime, &d.client))
        .transpose()?;
    let begin = Instant::now();
    let player = Player {
        device: d,
        deadline: begin + BOOT_TIMEOUT,
    };
    let cold = match player.connect() {
        Ok(connected) => !connected,
        // A booting VM can already accept TCP while ADB is still stalled.
        Err(e) if timed_out(&e) => false,
        Err(e) => return Err(e),
    };
    let since = std::time::SystemTime::now();
    if cold {
        player.open(&instance.name, package.as_deref())?;
    }
    player.wait_android()?;
    ensure!(
        adb::bluestacks_instance(&d.address)?.name == instance.name,
        "蓝叠实例端口已变化，请在设备连接页重新选择"
    );
    let desktop = player.shell(&["pm", "path", "com.bluestacks.polaris"])?;
    ensure!(
        desktop.success && desktop.text.lines().any(|s| s.starts_with("package:")),
        "该端口未连接蓝叠 Desktop，请核对设备地址"
    );
    log(format!(
        "蓝叠 {} 已就绪 · {:.1} 秒",
        instance.name,
        begin.elapsed().as_secs_f32()
    ));
    if cold {
        super::minimize::new_player(d, since);
    }
    if let Some(package) = package {
        player.start_game(&package, cold)?;
        if d.bluestacks_fullscreen {
            player
                .fullscreen(&package)
                .context("请在蓝叠窗口菜单中选择「全屏」，或在设备连接页关闭自动全屏后重试")?;
        }
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    const GAME: &str = "com.hypergryph.arknights";

    #[test]
    fn only_a_resolved_component_in_the_requested_client_can_start() {
        let component = "com.hypergryph.arknights/com.u8.sdk.U8UnityContext";
        assert_eq!(
            launcher(&format!("priority=0\n{component}\n"), GAME),
            Some(component)
        );
        for invalid in [
            "No activity found",
            "com.hypergryph.arknights.bilibili/.Main",
            "com.hypergryph.arknights/",
            "com.hypergryph.arknights/.Main --display 1",
            "com.hypergryph.arknights/.Main;foo",
        ] {
            assert_eq!(launcher(invalid, GAME), None);
        }
    }

    #[test]
    fn focused_app_alone_cannot_hide_an_overlay_or_another_client() {
        let window = "mCurrentFocus=Window{aaa u0 com.hypergryph.arknights/.Main}";
        let app = "mFocusedApp=ActivityRecord{bbb u0 com.hypergryph.arknights/.Main t7}";
        assert!(focused(&format!("  {window}\n  {app}"), GAME));
        assert!(!focused(&format!("mCurrentFocus=null\n{app}"), GAME));
        assert!(!focused(
            &format!("mCurrentFocus=Window{{abc u0 SystemDialog}}\n{app}"),
            GAME
        ));
        assert!(!focused(
            &window.replace("arknights/", "arknights.bilibili/"),
            GAME
        ));
    }

    #[test]
    fn resolves_package_from_active_resource_layers_and_rejects_invalid_values() {
        let runtime = Runtime {
            core: "core".into(),
            ota: "ota".into(),
            ..Runtime::default()
        };
        let layers = runtime.layers();
        for (dir, json) in layers.iter().zip([
            r#"{"packageName":{"Official":"com.hypergryph.arknights","YoStarEN":"com.YoStarEN.Arknights"}}"#,
            r#"{"packageName":{"Official":"com.test.official","Bilibili":"com.bad;bad"}}"#,
        ]) {
            std::fs::create_dir_all(dir.join("resource")).unwrap();
            std::fs::write(dir.join("resource/config.json"), json).unwrap();
        }
        assert_eq!(package(&runtime, "Official").unwrap(), "com.test.official");
        assert_eq!(
            package(&runtime, "YoStarEN").unwrap(),
            "com.YoStarEN.Arknights"
        );
        assert!(package(&runtime, "Bilibili").is_err());
        assert!(package(&runtime, "unknown").is_err());
    }
}
