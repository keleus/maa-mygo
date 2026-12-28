//! Enumerate the user's ADB devices and, only for a specified TCP endpoint,
//! register the address that the emulator exposes. Never disconnect other clients.
use std::{
    fs, io,
    path::{Path, PathBuf},
    process::{Command, Stdio},
    time::{Duration, Instant},
};

#[derive(Default, Debug)]
pub struct Report {
    pub text: String,
    pub online: Vec<String>,
    pub bad: bool,
}
impl Report {
    fn error(text: impl Into<String>) -> Self {
        Self {
            text: text.into(),
            bad: true,
            ..Default::default()
        }
    }
}

pub fn tcp_address(address: &str) -> bool {
    let Some((host, port)) = address.rsplit_once(':') else {
        return false;
    };
    if !port.parse::<u16>().is_ok_and(|n| n > 0) || !port.bytes().all(|b| b.is_ascii_digit()) {
        return false;
    }
    if let Some(host) = host.strip_prefix('[').and_then(|s| s.strip_suffix(']')) {
        return host.parse::<std::net::Ipv6Addr>().is_ok();
    }
    !host.is_empty()
        && host.split('.').all(|part| {
            !part.is_empty()
                && !part.starts_with('-')
                && !part.ends_with('-')
                && part.bytes().all(|b| b.is_ascii_alphanumeric() || b == b'-')
        })
}

pub(crate) struct Reply {
    pub success: bool,
    pub text: String,
}
fn command(path: &str, args: &[&str], deadline: Instant) -> io::Result<Reply> {
    interruptible(path, args, deadline, || false)
}

pub(crate) fn interruptible(
    path: &str,
    args: &[&str],
    deadline: Instant,
    stopped: impl Fn() -> bool,
) -> io::Result<Reply> {
    if stopped() {
        return Err(io::ErrorKind::Interrupted.into());
    }
    if Instant::now() >= deadline {
        return Err(io::ErrorKind::TimedOut.into());
    }
    let mut child = Command::new(path)
        .args(args)
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .spawn()?;
    loop {
        if child.try_wait()?.is_some() {
            let out = child.wait_with_output()?;
            return Ok(Reply {
                success: out.status.success(),
                text: format!(
                    "{}\n{}",
                    String::from_utf8_lossy(&out.stdout),
                    String::from_utf8_lossy(&out.stderr)
                ),
            });
        }
        let cancel = stopped();
        if cancel || Instant::now() >= deadline {
            let _ = child.kill();
            let _ = child.wait();
            return Err(if cancel {
                io::ErrorKind::Interrupted
            } else {
                io::ErrorKind::TimedOut
            }
            .into());
        }
        std::thread::sleep(Duration::from_millis(75));
    }
}

fn devices(output: &str) -> Vec<(&str, &str)> {
    output
        .lines()
        .filter_map(|line| {
            let mut fields = line.split_whitespace();
            let serial = fields.next()?;
            let state = fields.next()?;
            matches!(state, "device" | "unauthorized" | "offline" | "authorizing")
                .then_some((serial, state))
        })
        .collect()
}
fn status<'a>(list: &[(&'a str, &'a str)], target: &str) -> Option<&'a str> {
    list.iter()
        .find_map(|&(serial, state)| (serial == target).then_some(state))
}

pub(crate) fn device_state<'a>(output: &'a str, target: &str) -> Option<&'a str> {
    status(&devices(output), target)
}

fn check(target: &str, mut run: impl FnMut(&[&str]) -> io::Result<Reply>) -> io::Result<Report> {
    let mut listing = run(&["devices"])?;
    if !listing.success {
        return Ok(Report::error(
            "无法读取设备列表，请检查 ADB 路径和服务状态。",
        ));
    }
    let tcp = tcp_address(target);
    let mut hint = String::new();
    if tcp
        && matches!(
            status(&devices(&listing.text), target),
            None | Some("offline")
        )
    {
        // adb connect can return exit code 0 even for "failed to connect".
        hint = run(&["connect", target])?.text.to_lowercase();
        for attempt in 0..=3 {
            if attempt > 0 {
                std::thread::sleep(Duration::from_millis(150));
            }
            listing = run(&["devices"])?;
            if !listing.success {
                return Ok(Report::error("连接后无法读取设备列表，请重新检测。"));
            }
            // An emulator may register briefly as offline during the ADB handshake.
            if !(hint.starts_with("connected to ") || hint.starts_with("already connected to "))
                || !matches!(
                    status(&devices(&listing.text), target),
                    None | Some("offline")
                )
            {
                break;
            }
        }
    }
    let entries = devices(&listing.text);
    let online: Vec<_> = entries
        .iter()
        .filter(|(_, s)| *s == "device")
        .map(|(k, _)| k.to_string())
        .collect();
    let mut report = Report {
        online,
        ..Default::default()
    };
    let current = status(&entries, target);
    let mut notes = Vec::new();
    if current == Some("device") {
        notes.push(format!("已连接 {target}。"));
    } else if current.is_none() && tcp {
        report.bad = true;
        let why = if hint.contains("refused") {
            "连接被拒绝。请打开模拟器的 Android 调试，核对端口并按提示重启模拟器。"
        } else if hint.contains("timed out") || hint.contains("timeout") {
            "连接超时，请检查模拟器状态及端口。"
        } else if hint.contains("authenticate") || hint.contains("unauthorized") {
            "等待授权，请在设备上允许调试后重试。"
        } else {
            "尚未连接。请核对模拟器中显示的 ADB 地址和调试开关。"
        };
        notes.push(format!("{target} {why}"));
    }
    for (serial, state) in entries {
        if state == "device" || (current == Some("device") && serial != target) {
            continue;
        }
        report.bad = true;
        notes.push(if state == "offline" {
            format!("{serial} 已离线，请检查模拟器状态后重试。")
        } else {
            format!("{serial} 未授权，请解锁设备并允许 USB 调试后重试。")
        });
    }
    if !report.online.is_empty() && (current != Some("device") || report.online.len() > 1) {
        notes.push(format!(
            "发现 {} 台在线设备，点击地址即可选用。",
            report.online.len()
        ));
    }
    if notes.is_empty() {
        notes.push("未发现在线设备。请启用 ADB 调试，也可手动填写地址后重试。".into());
    }
    report.text = notes.join(" ");
    Ok(report)
}
pub fn detect(path: &str, target: &str) -> Report {
    let deadline = Instant::now() + Duration::from_secs(12);
    match check(target, |args| command(path, args, deadline)) {
        Ok(report) => report,
        Err(e) if e.kind() == io::ErrorKind::TimedOut => {
            Report::error(format!("连接 {target} 超时，请检查设备状态与端口后重试。"))
        }
        Err(_) => Report::error("无法运行 ADB，请确认已选择可执行的 ADB 文件。"),
    }
}

// BlueStacks Android Desktop stores the effective port separately for each instance.
// Only read its port settings. No network probing or enumeration of unrelated ports.
fn instance_port(conf: &str) -> Option<(&str, u16)> {
    let mut fallback = None;
    for line in conf.lines() {
        let Some((key, value)) = line.split_once('=') else {
            continue;
        };
        let Some(name) = key
            .strip_prefix("bst.instance.")
            .and_then(|k| k.strip_suffix(".adb_port"))
        else {
            continue;
        };
        let Ok(port) = value.trim().trim_matches('"').parse::<u16>() else {
            continue;
        };
        if port == 0 {
            continue;
        }
        if let Some(name) = name.strip_suffix(".status") {
            return Some((name, port));
        }
        fallback = Some((name, port));
    }
    fallback
}
pub(crate) struct Instance {
    pub name: String,
    pub port: u16,
    adb_disabled: bool,
    matches_file: bool,
}

fn instances(dir: &Path) -> Vec<Instance> {
    let mut found = vec![];
    for file in fs::read_dir(dir).into_iter().flatten().flatten() {
        if file.path().extension().is_none_or(|x| x != "conf")
            || !file.file_type().is_ok_and(|f| f.is_file())
            || !file.metadata().is_ok_and(|m| m.len() < 1 << 20)
        {
            continue;
        }
        let file_path = file.path();
        if let Some(name) = file_path.file_stem().and_then(|n| n.to_str())
            && name
                .bytes()
                .all(|b| b.is_ascii_alphanumeric() || b == b'_' || b == b'-')
            && let Ok(conf) = fs::read_to_string(&file_path)
            && let Some((owner, port)) = instance_port(&conf)
        {
            let key = format!("bst.instance.{name}.enable_adb_access");
            let adb_disabled = conf.lines().any(|l| {
                l.split_once('=')
                    .is_some_and(|(k, v)| k == key && v.trim().trim_matches('"') == "0")
            });
            found.push(Instance {
                name: name.into(),
                port,
                adb_disabled,
                matches_file: name == owner,
            });
        }
    }
    found
}
fn instance_addresses(dir: &Path) -> Vec<String> {
    let mut found: Vec<_> = instances(dir)
        .into_iter()
        .map(|i| format!("127.0.0.1:{}", i.port))
        .collect();
    found.sort();
    found.dedup();
    found
}
fn instance_dir() -> Option<PathBuf> {
    std::env::var_os("HOME")
        .map(PathBuf::from)
        .map(|p| p.join("Library/Application Support/BlueStacks_polar/instances"))
}
pub fn bluestacks() -> Vec<String> {
    instance_dir()
        .map(|dir| instance_addresses(&dir))
        .unwrap_or_default()
}
pub(crate) fn bluestacks_instance(address: &str) -> anyhow::Result<Instance> {
    let dir = instance_dir().ok_or_else(|| anyhow::anyhow!("无法定位蓝叠实例目录"))?;
    select_instance(&dir, address)
}
fn select_instance(dir: &Path, address: &str) -> anyhow::Result<Instance> {
    let mut matching = instances(dir).into_iter().filter(|i| {
        address == format!("127.0.0.1:{}", i.port) || address == format!("localhost:{}", i.port)
    });
    let instance = matching.next().ok_or_else(|| {
        anyhow::anyhow!("地址 {address} 未匹配蓝叠 Desktop 实例，请在设备连接页重新选择蓝叠端口")
    })?;
    anyhow::ensure!(
        matching.next().is_none(),
        "多个蓝叠实例使用 {address}，请核对实例端口"
    );
    anyhow::ensure!(
        instance.matches_file,
        "蓝叠实例名称与配置文件不匹配，请核对实例"
    );
    anyhow::ensure!(
        !instance.adb_disabled,
        "请先在蓝叠「设置 → 高级」打开 Android 调试"
    );
    Ok(instance)
}
pub fn preset_address(current: &str, ports: &[String]) -> String {
    if (current.is_empty() || current == "127.0.0.1:5555")
        && let [only] = ports
    {
        return only.clone();
    }
    current.to_string()
}

#[cfg(test)]
mod tests {
    use super::*;
    const TCP: &str = "127.0.0.1:6610";
    fn ok(s: &str) -> io::Result<Reply> {
        Ok(Reply {
            success: true,
            text: s.into(),
        })
    }
    #[test]
    fn connects_only_the_requested_tcp_endpoint_and_rechecks_the_state() {
        let mut responses = [
            (
                vec!["devices"],
                "List of devices attached\nemulator-5554\tdevice",
            ),
            (vec!["connect", TCP], "connected to 127.0.0.1:6610"),
            (
                vec!["devices"],
                "List of devices attached\nemulator-5554\tdevice\n127.0.0.1:6610\tdevice",
            ),
        ]
        .into_iter();
        let result = check(TCP, |args| {
            let (expected, out) = responses.next().unwrap();
            assert_eq!(args, expected);
            ok(out)
        })
        .unwrap();
        assert!(!result.bad && result.text.contains("已连接"));
        assert_eq!(result.online, ["emulator-5554", TCP]);
        assert!(responses.next().is_none());
    }
    #[test]
    fn a_short_offline_handshake_is_rechecked_without_reconnecting() {
        let mut replies = [
            "",
            "connected to 127.0.0.1:6610",
            "127.0.0.1:6610\toffline",
            "127.0.0.1:6610\tdevice",
        ]
        .into_iter();
        let mut connects = 0;
        let result = check(TCP, |args| {
            if args[0] == "connect" {
                connects += 1;
            }
            ok(replies.next().unwrap())
        })
        .unwrap();
        assert_eq!(connects, 1);
        assert_eq!(result.online, [TCP]);
        assert!(!result.bad);
    }
    #[test]
    fn zero_status_does_not_hide_refusals_even_with_other_devices() {
        let result = check(TCP, |args| match args {
            ["devices"] => ok("id\tdevice\n"),
            ["connect", TCP] => ok("failed to connect to '127.0.0.1:6610': Connection refused"),
            _ => panic!("unexpected adb command"),
        })
        .unwrap();
        assert!(result.bad && result.text.contains("拒绝") && result.text.contains(TCP));
        assert_eq!(result.online, ["id"]);
    }
    #[test]
    fn serial_and_online_or_unauthorized_targets_do_not_connect() {
        for target in ["emulator-5554", "FA121A", "", TCP, "127.0.0.1:5555"] {
            let result = check(target, |args| {
                assert_eq!(args, ["devices"]);
                ok("serial1\toffline\n127.0.0.1:5555\tunauthorized\n127.0.0.1:6610\tdevice\n")
            })
            .unwrap();
            assert_eq!(result.online, [TCP]);
            if target == TCP {
                assert!(!result.bad)
            } else {
                assert!(result.bad && result.text.contains("USB") && result.text.contains("离线"));
            }
        }
    }
    #[test]
    fn checks_tcp_addresses_without_treating_serial_numbers_as_hosts() {
        for yes in [TCP, "localhost:4444", "abc.local:1", "[::1]:5555"] {
            assert!(tcp_address(yes));
        }
        for no in [
            "emulator-5554",
            "-x:123",
            "a:0",
            "localhost:",
            ":55",
            "usb:ABC",
            "1:65536",
            "a:b:22",
            "[not-ip]:1",
            "a:1/2",
        ] {
            assert!(!tcp_address(no));
        }
    }
    #[test]
    fn selects_a_single_bluestacks_instance_and_preserves_custom_addresses() {
        let tmp = tempfile::tempdir().unwrap();
        let f = tmp.path().join("Baklava64_u1.conf");
        fs::write(
            &f,
            "bst.instance.a.adb_port=\"5555\"\nbst.instance.a.status.adb_port=\"6610\"\n",
        )
        .unwrap();
        let ports = instance_addresses(tmp.path());
        assert_eq!(ports, [TCP]);
        assert_eq!(preset_address("127.0.0.1:5555", &ports), TCP);
        assert_eq!(preset_address("127.0.0.1:6620", &ports), "127.0.0.1:6620");
        fs::write(
            tmp.path().join("b.conf"),
            "bst.instance.b.adb_port=\"6620\"",
        )
        .unwrap();
        fs::write(
            tmp.path().join("ignore.conf"),
            "bst.instance.c.adb_port=\"84444\"",
        )
        .unwrap();
        let ports = instance_addresses(tmp.path());
        assert_eq!(ports, [TCP, "127.0.0.1:6620"]);
        assert_eq!(preset_address("127.0.0.1:5555", &ports), "127.0.0.1:5555");
    }

    #[test]
    fn launch_requires_one_local_matching_instance_with_debugging() {
        let tmp = tempfile::tempdir().unwrap();
        let dir = tmp.path();
        let path = dir.join("Baklava64_u1.conf");
        let conf = "bst.instance.Baklava64_u1.adb_port=\"5555\"\nbst.instance.Baklava64_u1.status.adb_port=\"6610\"\n";
        fs::write(&path, conf).unwrap();
        assert_eq!(select_instance(dir, TCP).unwrap().name, "Baklava64_u1");
        assert_eq!(select_instance(dir, "localhost:6610").unwrap().port, 6610);
        for addr in ["127.0.0.1:5555", "10.0.0.1:6610", "emulator-6610", ""] {
            assert!(select_instance(dir, addr).is_err());
        }
        fs::write(
            &path,
            format!("{conf}bst.instance.Baklava64_u1.enable_adb_access=\"0\""),
        )
        .unwrap();
        assert!(select_instance(dir, TCP).is_err());
        fs::write(&path, conf.replace("Baklava64_u1", "other")).unwrap();
        assert!(select_instance(dir, TCP).is_err());
        fs::write(&path, conf).unwrap();
        fs::write(
            dir.join("other.conf"),
            conf.replace("Baklava64_u1", "other"),
        )
        .unwrap();
        assert!(select_instance(dir, TCP).is_err());
    }
}
