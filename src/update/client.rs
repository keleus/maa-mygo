//! GitHub metadata is read independently of the game queue. A download is
//! explicit, and only a second, confirmed action can replace the running app.
use super::*;
use crate::model::{Onboarding, Settings, background_test};
use std::{ffi::CString, os::unix::ffi::OsStrExt, thread::JoinHandle};

pub const REPO: &str = "keleus/maa-mac";
const CURRENT: &str = env!("CARGO_PKG_VERSION");
const BUNDLE: &str = "local.maamac.desktop";

pub fn repository(settings: &Settings) -> &str {
    if settings.app_repo.is_empty() {
        REPO
    } else {
        &settings.app_repo
    }
}

#[derive(Debug)]
pub struct Release {
    pub tag: String,
    pub newer: bool,
    pub downloadable: bool,
    pub notes: String,
}

fn filename(tag: &str) -> String {
    format!("MaaMac-{tag}-macos-{}.dmg", std::env::consts::ARCH)
}

fn parse(repo: &str, r: &Value, current: &str) -> Result<Release> {
    let tag = tag(r)?;
    let v = version(tag)?;
    ensure!(
        r["draft"] == false
            && r["prerelease"] == false
            && v.pre.is_empty()
            && v.build.is_empty()
            && tag == format!("v{v}"),
        "发布标签应为稳定版 v主版本.次版本.修订号"
    );
    let name = filename(tag);
    let downloadable = r["assets"]
        .as_array()
        .context("发布信息缺少附件列表")?
        .iter()
        .any(|a| {
            a["name"] == name
                && a["state"] == "uploaded"
                && a["browser_download_url"]
                    == format!("https://github.com/{repo}/releases/download/{tag}/{name}")
                && a["size"]
                    .as_u64()
                    .is_some_and(|n| (1..1 << 30).contains(&n))
                && a["digest"]
                    .as_str()
                    .and_then(|s| s.strip_prefix("sha256:"))
                    .is_some_and(|s| s.len() == 64 && s.bytes().all(|b| b.is_ascii_hexdigit()))
        });
    let notes = r["body"]
        .as_str()
        .unwrap_or_default()
        .split_whitespace()
        .collect::<Vec<_>>()
        .join(" ")
        .chars()
        .take(160)
        .collect();
    Ok(Release {
        tag: tag.to_owned(),
        newer: v > version(current)?,
        downloadable,
        notes,
    })
}

pub fn check(repo: &str) -> Result<Option<Release>> {
    ensure!(valid_repo(repo), "GitHub 仓库应写作 owner/repository");
    let url = format!("https://api.github.com/repos/{repo}/releases");
    let stop = AtomicBool::new(false);
    match remote_with_stop(&format!("{url}/latest"), &stop) {
        Ok(r) => Ok(Some(parse(repo, &r, CURRENT)?)),
        Err(e) if e.is::<ReleaseNotFound>() => {
            // A private or missing repository also returns 404 for /latest.
            let list = remote_with_stop(&format!("{url}?per_page=1"), &stop)?;
            ensure!(list.is_array(), "无法读取发布列表");
            Ok(None)
        }
        Err(e) => Err(e),
    }
}

type Response = Result<Option<Release>, String>;

#[derive(Default)]
pub struct State {
    repo: String,
    last: Option<Instant>,
    worker: Option<JoinHandle<Response>>,
    pub result: Option<Response>,
    pub prepared: Option<Prepared>,
    pub download_error: Option<String>,
}

impl State {
    pub fn checking(&self) -> bool {
        self.worker.is_some()
    }
    pub fn available(&self, settings: &Settings) -> Option<&Release> {
        if self.repo != repository(settings) {
            return None;
        }
        self.result
            .as_ref()?
            .as_ref()
            .ok()?
            .as_ref()
            .filter(|r| r.newer)
    }
    pub fn refresh(&mut self, settings: &Settings) {
        let repo = repository(settings).to_owned();
        if self.checking() && self.repo == repo {
            return;
        }
        if self.repo != repo {
            *self = Self::default();
        }
        self.repo = repo.clone();
        self.last = Some(Instant::now());
        self.download_error = None;
        self.worker = Some(std::thread::spawn(move || {
            if background_test() {
                return Ok(None);
            }
            check(&repo).map_err(|e| format!("{e:#}"))
        }));
    }
    pub fn tick(&mut self, settings: &Settings) -> bool {
        let mut changed = false;
        if !self.repo.is_empty() && self.repo != repository(settings) {
            *self = Self::default();
            changed = true;
        }
        if self.worker.as_ref().is_some_and(|w| w.is_finished()) {
            let result = self
                .worker
                .take()
                .unwrap()
                .join()
                .unwrap_or_else(|_| Err("检查更新失败".into()));
            if let Ok(release) = &result
                && let Some(p) = &self.prepared
                && !release
                    .as_ref()
                    .is_some_and(|r| r.newer && r.tag == p.tag && r.downloadable)
            {
                self.prepared = None;
            }
            self.result = Some(result);
            changed = true;
        }
        if !background_test()
            && settings.auto_client
            && settings.onboarding == Onboarding::Complete
            && !self.checking()
            && self.last.is_none_or(|t| {
                t.elapsed() >= Duration::from_secs(3600 * u64::from(settings.update_hours))
            })
        {
            self.refresh(settings);
            changed = true;
        }
        changed
    }
}

fn bundle() -> Result<PathBuf> {
    let exe = std::env::current_exe()?;
    let app = exe.ancestors().nth(3).context("无法定位运行中的应用")?;
    ensure!(
        app.extension().is_some_and(|v| v == "app")
            && exe == app.join("Contents/MacOS/maa-mac")
            && !app.starts_with("/Volumes")
            && !app
                .components()
                .any(|c| c.as_os_str() == "AppTranslocation"),
        "请先从发布页下载 DMG，把 MaaMac 拖入「应用程序」再打开"
    );
    Ok(app.to_owned())
}

fn verify_app(app: &Path, expected: &str) -> Result<()> {
    ensure!(app.is_dir() && !app.is_symlink(), "应用目录无效");
    for (key, value) in [
        ("CFBundleIdentifier", BUNDLE),
        ("CFBundleShortVersionString", expected),
        ("CFBundleExecutable", "maa-mac"),
    ] {
        let out = Command::new("/usr/bin/plutil")
            .args(["-extract", key, "raw", "-o", "-"])
            .arg(app.join("Contents/Info.plist"))
            .output()?;
        ensure!(
            out.status.success() && String::from_utf8_lossy(&out.stdout).trim() == value,
            "应用标识、版本或可执行文件不符"
        );
    }
    ensure!(
        Command::new("/usr/bin/codesign")
            .args(["--verify", "--deep", "--strict"])
            .arg(app)
            .output()?
            .status
            .success(),
        "应用签名校验失败"
    );
    let binary = app.join("Contents/MacOS/maa-mac");
    // Release builds are single-architecture Mach-O binaries. Read the 64-bit
    // header directly so end users do not need Xcode's lipo command.
    let mut header = [0; 8];
    ensure!(
        !binary.is_symlink() && binary.is_file(),
        "客户端可执行文件无效"
    );
    File::open(binary)?.read_exact(&mut header)?;
    let cpu = if cfg!(target_arch = "aarch64") {
        0x0100000c_u32
    } else {
        0x01000007_u32
    };
    ensure!(
        header[..4] == 0xfeedfacf_u32.to_le_bytes() && header[4..] == cpu.to_le_bytes(),
        "客户端架构不匹配"
    );
    Ok(())
}

fn copy_image(file: &Path, candidate: &Path, expected: &str) -> Result<()> {
    let mount = tempfile::tempdir()?;
    let attached = Command::new("/usr/bin/hdiutil")
        .args([
            "attach",
            "-readonly",
            "-nobrowse",
            "-noautoopen",
            "-mountpoint",
        ])
        .arg(mount.path())
        .arg(file)
        .stdin(Stdio::null())
        .output()?;
    ensure!(attached.status.success(), "无法挂载更新镜像");
    let result = (|| {
        let source = mount.path().join("MaaMac.app");
        verify_app(&source, expected)?;
        ensure!(
            Command::new("/usr/bin/ditto")
                .arg(source)
                .arg(candidate)
                .output()?
                .status
                .success(),
            "复制新版应用失败"
        );
        verify_app(candidate, expected)
    })();
    let detached = Command::new("/usr/bin/hdiutil")
        .arg("detach")
        .arg(mount.path())
        .output()?;
    ensure!(
        detached.status.success(),
        "无法卸载更新镜像，请在 Finder 中推出 MaaMac"
    );
    result
}

pub struct Prepared {
    stage: tempfile::TempDir,
    pub repo: String,
    pub tag: String,
    current: PathBuf,
}

pub(super) fn download_release(
    repo: &str,
    selected: &str,
    progress: &dyn Fn(Progress),
    stop: &AtomicBool,
) -> Result<String> {
    let current = bundle()?;
    verify_app(&current, CURRENT)?;
    let r = release(repo, stop)?;
    let info = parse(repo, &r, CURRENT)?;
    ensure!(
        info.newer && info.tag == selected && info.downloadable,
        "发布内容已变化，请重新检查更新"
    );
    progress(Progress::Step(format!("正在下载 MaaMac {selected}…")));
    let tmp = stage("updates")?;
    let file = tmp.path().join("update.dmg");
    asset(repo, &r, &filename(selected), &file, stop, progress)?;
    check_stop(stop)?;
    progress(Progress::Step("正在校验 DMG 和签名身份…".into()));
    let candidate = tmp.path().join("MaaMac.app");
    copy_image(&file, &candidate, &selected[1..])?;
    verify_continuity(&current, &candidate)?;
    fs::remove_file(file)?;
    check_stop(stop)?;
    progress(Progress::Prepared(Prepared {
        stage: tmp,
        repo: repo.to_owned(),
        tag: selected.to_owned(),
        current,
    }));
    Ok(format!("MaaMac {selected} 已就绪，请在更新中心安装并重启"))
}

fn swap(old: &Path, new: &Path) -> Result<()> {
    let a = CString::new(old.as_os_str().as_bytes())?;
    let b = CString::new(new.as_os_str().as_bytes())?;
    // SAFETY: both paths remain live and NUL-terminated during the syscall.
    if unsafe { libc::renamex_np(a.as_ptr(), b.as_ptr(), libc::RENAME_SWAP) } != 0 {
        return Err(io::Error::last_os_error())
            .context("无法原子替换应用，请从发布页下载 DMG 手动安装");
    }
    Ok(())
}

impl Prepared {
    pub fn install(&mut self, settings: &Settings, selected: &str) -> Result<()> {
        ensure!(
            !background_test()
                && self.current == bundle()?
                && self.repo == repository(settings)
                && self.tag == selected
                && version(selected)? > version(CURRENT)?,
            "更新目标已变化，请重新检查"
        );
        let candidate = self.stage.path().join("MaaMac.app");
        verify_app(&self.current, CURRENT)?;
        verify_app(&candidate, &self.tag[1..])?;
        verify_continuity(&self.current, &candidate)?;
        self.replace(|app| {
            verify_app(&app.current, &app.tag[1..])?;
            relaunch(&app.current)
        })
    }

    fn replace(&mut self, after_swap: impl FnOnce(&Self) -> Result<()>) -> Result<()> {
        let candidate = self.stage.path().join("MaaMac.app");
        swap(&self.current, &candidate)?;
        if let Err(error) = after_swap(self) {
            if let Err(rollback) = swap(&self.current, &candidate) {
                self.stage.disable_cleanup(true);
                bail!(
                    "安装失败 · {error:#}，回退失败 · {rollback:#}，原应用保留在 {}",
                    candidate.display()
                );
            }
            return Err(error).context("安装失败，已恢复原应用");
        }
        Ok(())
    }
}

fn relaunch(current: &Path) -> Result<()> {
    // The old process still owns the settings lock. Wait for its exit
    // before asking Launch Services to start the new bundle.
    Command::new("/bin/sh")
        .args([
            "-c",
            r#"while kill -0 "$1" 2>/dev/null; do /bin/sleep 0.2; done; exec /usr/bin/open "$2""#,
            "maamac-relaunch",
        ])
        .arg(std::process::id().to_string())
        .arg(current)
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .spawn()
        .context("无法安排重启")?;
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    fn release(tag: &str) -> Value {
        let name = filename(tag);
        json!({"tag_name":tag,"prerelease":false,"draft":false,"body":"新功能\n修复",
            "assets":[{"state":"uploaded", "size":128,"name":name,
            "browser_download_url":format!("https://github.com/{REPO}/releases/download/{tag}/{name}"),
            "digest":format!("sha256:{}", "a".repeat(64))}]})
    }

    #[test]
    fn only_new_stable_versions_are_offered() {
        let r = release("v0.10.0");
        let info = parse(REPO, &r, "0.9.0").unwrap();
        assert!(info.newer && info.downloadable);
        assert_eq!(info.notes, "新功能 修复");
        assert!(!parse(REPO, &r, "0.10.0").unwrap().newer);
        assert!(!parse(REPO, &r, "1.0.0").unwrap().newer);
        for bad in ["0.10.0", "v1.0.1-beta.1", "v1.0.0+abc", "../bad"] {
            assert!(parse(REPO, &release(bad), CURRENT).is_err());
        }
        for flag in ["prerelease", "draft"] {
            let mut bad = r.clone();
            bad[flag] = json!(true);
            assert!(parse(REPO, &bad, CURRENT).is_err());
        }
    }

    #[test]
    fn missing_or_mismatched_dmg_cannot_be_downloaded() {
        for (field, value) in [
            ("digest", json!(null)),
            ("size", json!(0)),
            ("name", json!("other.zip")),
            (
                "browser_download_url",
                json!("https://example.com/other.dmg"),
            ),
            ("state", json!("new")),
        ] {
            let mut r = release("v1.0.0");
            r["assets"][0][field] = value;
            assert!(!parse(REPO, &r, CURRENT).unwrap().downloadable);
        }
    }

    #[test]
    fn legacy_settings_default_to_this_repository_and_discard_stale_results() {
        let mut s: Settings = serde_json::from_value(json!({"app_repo":""})).unwrap();
        assert!(s.auto_client);
        assert_eq!(repository(&s), REPO);
        let mut state = State {
            repo: REPO.into(),
            result: Some(Ok(Some(parse(REPO, &release("v9.0.0"), CURRENT).unwrap()))),
            ..Default::default()
        };
        assert!(state.available(&s).is_some());
        s.app_repo = "other/client".into();
        assert!(state.available(&s).is_none());
        assert!(state.tick(&s));
        assert!(state.result.is_none());
    }

    #[test]
    fn atomic_install_rolls_back_failed_restart_without_touching_settings() {
        let dir = tempfile::tempdir().unwrap();
        let current = dir.path().join("MaaMac.app");
        let stage = tempfile::tempdir_in(dir.path()).unwrap();
        let candidate = stage.path().join("MaaMac.app");
        fs::create_dir(&current).unwrap();
        fs::create_dir(&candidate).unwrap();
        fs::write(current.join("old"), "old").unwrap();
        fs::write(candidate.join("new"), "new").unwrap();
        fs::write(dir.path().join("settings.json"), "untouched").unwrap();
        let mut pending = Prepared {
            stage,
            repo: REPO.into(),
            tag: "v9.0.0".into(),
            current: current.clone(),
        };
        assert!(
            pending
                .replace(|_| {
                    assert!(current.join("new").exists());
                    bail!("restart failed")
                })
                .is_err()
        );
        assert!(current.join("old").exists() && candidate.join("new").exists());
        pending.replace(|_| Ok(())).unwrap();
        assert!(current.join("new").exists() && candidate.join("old").exists());
        assert_eq!(
            fs::read(dir.path().join("settings.json")).unwrap(),
            b"untouched"
        );
    }

    #[test]
    #[ignore = "requires a signed DMG from scripts/dmg.sh"]
    fn signed_dmg_round_trip() {
        let tag = format!("v{CURRENT}");
        let file = PathBuf::from("dist").join(filename(&tag));
        let current = Path::new("dist/MaaMac.app");
        let dir = tempfile::tempdir().unwrap();
        let candidate = dir.path().join("MaaMac.app");
        copy_image(&file, &candidate, CURRENT).unwrap();
        verify_continuity(current, &candidate).unwrap();
        assert!(verify_app(&candidate, "99.0.0").is_err());
        assert!(
            Command::new("/usr/bin/codesign")
                .args(["--force", "--sign", "-"])
                .arg(&candidate)
                .output()
                .unwrap()
                .status
                .success()
        );
        assert!(verify_continuity(current, &candidate).is_err());
    }
}
