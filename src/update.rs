//! Managed, immutable releases. A single atomic pointer selects the active set.
mod channel;
use crate::model::{home, write_json};
use anyhow::{Context, Result, bail, ensure};
pub use channel::Channel;
use semver::Version;
use serde::{Deserialize, Serialize};
use serde_json::Value;
use sha2::{Digest, Sha256};
use std::{
    fs::{self, File},
    io::{self, Read},
    path::{Component, Path, PathBuf},
    process::{Command, Stdio},
    sync::atomic::{AtomicBool, Ordering},
    time::{Duration, Instant},
};

const UPSTREAM: &str = "MaaAssistantArknights/MaaAssistantArknights";
const RESOURCE: &str = "https://raw.githubusercontent.com/MaaAssistantArknights/MaaResource/main/resource/version.json";
const ARCHIVE: &str =
    "https://codeload.github.com/MaaAssistantArknights/MaaResource/zip/refs/heads/main";
const OTA: &str = "https://api.maa.plus/MaaAssistantArknights/api";
#[derive(Default, Clone, Debug, Serialize, Deserialize, PartialEq)]
#[serde(default)]
pub struct Runtime {
    pub core: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub ci_run: Option<u64>,
    pub base: String,
    pub resource: String,
    pub ota: String,
}
#[derive(Default, Clone, Debug, Serialize, Deserialize)]
pub struct Installation {
    pub active: Runtime,
    pub previous: Option<Runtime>,
}
impl Runtime {
    pub fn channel(&self) -> Channel {
        if self.ci_run.is_some() {
            Channel::Alpha
        } else if version(&self.core).is_ok_and(|v| !v.pre.is_empty()) {
            Channel::Beta
        } else {
            Channel::Stable
        }
    }
    pub fn core_label(&self) -> String {
        match self.ci_run {
            Some(n) => format!("内测版 #{n} · {}", self.core),
            None => format!("{} · {}", self.channel().label(), self.core),
        }
    }
    // git describe labels are newer than the base tag, unlike SemVer prereleases.
    pub fn compatibility_tag(&self) -> &str {
        if self.ci_run.is_some()
            && let Some((left, _)) = self.core.rsplit_once("-g")
            && let Some((base, n)) = left.rsplit_once('-')
            && n.parse::<u64>().is_ok()
            && version(base).is_ok()
        {
            return base;
        }
        &self.core
    }

    pub fn root(&self) -> PathBuf {
        home().join("runtime").join(&self.core)
    }
    pub fn layers(&self) -> Vec<PathBuf> {
        let mut layers = vec![self.root()];
        if !self.resource.is_empty() {
            layers.push(home().join("resources").join(&self.resource));
        }
        if !self.ota.is_empty() {
            layers.push(home().join("ota").join(&self.ota));
        }
        layers
    }
    pub fn ready(&self) -> bool {
        !self.core.is_empty() && self.root().join("libMaaCore.dylib").is_file()
    }
    pub fn version(&self) -> &str {
        if self.resource.is_empty() {
            &self.base
        } else {
            &self.resource
        }
    }
    pub fn valid(&self) -> Result<()> {
        version(&self.core)?;
        for s in [&self.resource, &self.base, &self.ota] {
            ensure!(
                s.is_empty() || s.chars().all(|c| c.is_ascii_digit() || " -_:".contains(c)),
                "非法资源版本"
            );
        }
        Ok(())
    }
}
fn pointer() -> PathBuf {
    home().join("installation.json")
}
pub fn installed() -> Result<Installation> {
    let s: Installation = match fs::read(pointer()) {
        Err(e) if e.kind() == io::ErrorKind::NotFound => return Ok(Installation::default()),
        Ok(bytes) => serde_json::from_slice(&bytes)?,
        Err(e) => return Err(e.into()),
    };
    s.active.valid()?;
    if let Some(prev) = &s.previous {
        prev.valid()?;
    }
    Ok(s)
}
fn version(tag: &str) -> Result<Version> {
    Ok(Version::parse(tag.strip_prefix('v').unwrap_or(tag))?)
}
#[derive(Debug)]
struct GithubUnavailable;
impl std::fmt::Display for GithubUnavailable {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.write_str("GitHub 接口暂不可用或已限流，请稍后重试。")
    }
}
impl std::error::Error for GithubUnavailable {}
fn check_stop(stop: &AtomicBool) -> Result<()> {
    ensure!(!stop.load(Ordering::Relaxed), "已取消更新");
    Ok(())
}

#[derive(Clone, Copy, Debug)]
pub struct Transfer {
    received: u64,
    total: Option<u64>,
}
impl Transfer {
    pub fn fraction(&self) -> Option<f32> {
        self.total
            .filter(|n| *n > 0)
            .map(|n| (self.received as f32 / n as f32).min(1.))
    }
    pub fn label(&self) -> String {
        let size = |n: u64| n as f64 / (1024. * 1024.);
        match (self.total, self.fraction()) {
            (Some(total), Some(ratio)) => format!(
                "{:.1} / {:.1} MiB  ·  {}%",
                size(self.received),
                size(total),
                (ratio * 100.).floor() as u32
            ),
            _ => format!("已下载 {:.1} MiB", size(self.received)),
        }
    }
}
pub enum Progress {
    Step(String),
    Transfer(Transfer),
}
fn part_bytes(parts: &[(PathBuf, u64)]) -> u64 {
    parts
        .iter()
        .map(|(path, cap)| {
            path.metadata()
                .map(|m| m.len().min(*cap))
                .unwrap_or_default()
        })
        .sum()
}
fn curl(url: &str, path: &Path, limit: u64, stop: &AtomicBool) -> Result<()> {
    download(url, path, limit, stop, None, None)
}

// Only verified release metadata provides a total. A safety cap is never a file size.
fn download(
    url: &str,
    path: &Path,
    limit: u64,
    stop: &AtomicBool,
    total: Option<u64>,
    progress: Option<&dyn Fn(Progress)>,
) -> Result<()> {
    check_stop(stop)?;
    // Public CI archives are large and the relay redirects to range-capable object storage.
    // Keep all transfers in one cancellable process, with a strict size cap on every part.
    let split =
        total.is_some_and(|size| size >= 64 << 20) && url.starts_with("https://nightly.link/");
    let mut parts = vec![];
    let count = if split { 4 } else { 1 };
    let errors = tempfile::NamedTempFile::new()?;
    let responses = tempfile::NamedTempFile::new()?;
    let mut request = Command::new("/usr/bin/curl");
    request.arg("-q");
    if split {
        request.args(["--parallel", "--parallel-max", "4", "--fail-early"]);
    }
    for n in 0..count {
        let start = limit * n / count;
        let end = limit * (n + 1) / count;
        let dest = if split {
            path.with_extension(format!("part{n}"))
        } else {
            path.to_owned()
        };
        if n > 0 {
            request.arg("--next");
        }
        if split {
            request.args(["--range", &format!("{start}-{}", end - 1)]);
        }
        request
            .args([
                "--fail",
                "--silent",
                "--show-error",
                "--write-out",
                "%{response_code}\n",
                "--location",
                "--proto",
                "=https",
                "--proto-redir",
                "=https",
                "--max-time",
                if limit > (16 << 20) { "1800" } else { "40" },
                "--connect-timeout",
                "15",
                "--retry",
                "2",
                "--retry-max-time",
                "90",
                "--max-filesize",
                &(end - start).to_string(),
                "-A",
                concat!("maa-mac/", env!("CARGO_PKG_VERSION")),
                "-o",
            ])
            .arg(&dest)
            .arg(url);
        parts.push((dest, end - start));
    }
    let mut child = request
        .stdin(Stdio::null())
        .stderr(Stdio::from(errors.reopen()?))
        .stdout(Stdio::from(responses.reopen()?))
        .spawn()?;
    let mut sampled = Instant::now();
    let mut last = None;
    let status = loop {
        if let Some(exit) = child.try_wait()? {
            break exit;
        }
        if stop.load(Ordering::Relaxed) {
            let _ = child.kill();
            let _ = child.wait();
            bail!("已取消更新");
        }
        if let Some(send) = progress
            && sampled.elapsed() >= Duration::from_millis(350)
        {
            sampled = Instant::now();
            let received = part_bytes(&parts);
            if last != Some(received) {
                last = Some(received);
                send(Progress::Transfer(Transfer { received, total }));
            }
        }
        std::thread::sleep(Duration::from_millis(100));
    };
    let codes = fs::read_to_string(responses.path())?;
    let mut statuses = codes
        .lines()
        .filter_map(|code| code.trim().parse::<u16>().ok());
    if url.starts_with("https://api.github.com/")
        && (statuses
            .clone()
            .any(|code| matches!(code, 403 | 429 | 500 | 502 | 503 | 504))
            || (status.success()
                && (statuses.clone().next().is_none_or(|code| code == 0)
                    || !path.metadata().is_ok_and(|m| m.len() > 0))))
    {
        return Err(GithubUnavailable.into());
    }
    ensure!(
        status.success(),
        "下载失败 · {} · {}",
        url,
        fs::read_to_string(errors.path()).unwrap_or_default().trim()
    );
    ensure!(
        statuses.clone().count() == parts.len()
            && statuses.all(|code| if split {
                code == 206
            } else {
                (200..300).contains(&code)
            }),
        "服务器没有返回完整的下载内容"
    );
    if split {
        let mut complete = File::create_new(path)?;
        for (part, size) in parts {
            check_stop(stop)?;
            ensure!(part.metadata()?.len() == size, "内测包分段大小不符");
            ensure!(
                io::copy(&mut File::open(&part)?, &mut complete)? == size,
                "内测包分段读取失败"
            );
            fs::remove_file(part)?;
        }
    }
    ensure!(path.metadata()?.len() > 0, "服务器返回了空文件，请稍后重试");
    ensure!(path.metadata()?.len() <= limit, "文件超出大小限制");
    Ok(())
}
pub(crate) fn remote(url: &str) -> Result<Value> {
    remote_with_stop(url, &AtomicBool::new(false))
}
fn remote_with_stop(url: &str, stop: &AtomicBool) -> Result<Value> {
    let t = tempfile::NamedTempFile::new()?;
    curl(url, t.path(), 8 << 20, stop)?;
    Ok(serde_json::from_reader(File::open(t.path())?)?)
}
fn timestamp(data: &Value) -> Result<String> {
    let raw = data["last_updated"].as_str().context("缺少资源版本")?;
    let time = chrono::NaiveDateTime::parse_from_str(raw, "%Y-%m-%d %H:%M:%S%.f")?;
    Ok(time.format("%Y-%m-%d %H:%M:%S").to_string())
}
fn local_version(path: &Path) -> Result<String> {
    timestamp(&serde_json::from_reader(File::open(
        path.join("resource/version.json"),
    )?)?)
}
pub fn valid_repo(repo: &str) -> bool {
    let parts: Vec<_> = repo.split('/').collect();
    parts.len() == 2
        && parts.iter().all(|s| {
            !s.is_empty()
                && !matches!(*s, "." | "..")
                && s.chars()
                    .all(|c| c.is_ascii_alphanumeric() || "._-".contains(c))
        })
}
fn release(repo: &str, stop: &AtomicBool) -> Result<Value> {
    ensure!(valid_repo(repo), "GitHub 仓库应写作 owner/repository");
    let result = remote_with_stop(
        &format!("https://api.github.com/repos/{repo}/releases/latest"),
        stop,
    );
    if repo != UPSTREAM || result.is_ok() {
        return result;
    }
    let info = remote_with_stop(&format!("{OTA}/version/stable.json"), stop)?;
    channel::mirrored_release(&info)
}
fn tag(r: &Value) -> Result<&str> {
    let v = r["tag_name"].as_str().context("GitHub 没有返回版本")?;
    version(v)?;
    Ok(v)
}
fn sha256(file: &Path) -> Result<String> {
    let mut h = Sha256::new();
    io::copy(&mut File::open(file)?, &mut h)?;
    Ok(format!("sha256:{:x}", h.finalize()))
}
fn asset(
    repo: &str,
    release: &Value,
    name: &str,
    path: &Path,
    stop: &AtomicBool,
    progress: &dyn Fn(Progress),
) -> Result<()> {
    let asset = release["assets"]
        .as_array()
        .context("缺少发布附件")?
        .iter()
        .find(|a| a["name"] == name)
        .with_context(|| format!("未找到 {name}"))?;
    let digest = asset["digest"]
        .as_str()
        .context("GitHub 未提供 SHA-256，已取消安装")?;
    let size = asset["size"].as_u64().context("缺少文件大小")?;
    ensure!(size > 0 && size < 1 << 30, "发布包大小异常");
    let url = format!(
        "https://github.com/{repo}/releases/download/{}/{name}",
        tag(release)?
    );
    ensure!(asset["browser_download_url"] == url, "发布附件地址不符");
    download(&url, path, size, stop, Some(size), Some(progress))?;
    progress(Progress::Step("正在验证发布包的 SHA-256…".into()));
    ensure!(
        path.metadata()?.len() == size && sha256(path)? == digest,
        "发布包 SHA-256 校验失败"
    );
    Ok(())
}
#[derive(PartialEq, Clone, Copy)]
enum Package {
    Core,
    Resource,
    App,
}
fn unpack(zip: &Path, to: &Path, kind: Package) -> Result<()> {
    let mut archive = zip::ZipArchive::new(File::open(zip)?)?;
    ensure!(archive.len() <= 100_000, "文件数量超出限制");
    let mut left = 2_u64 << 30;
    for i in 0..archive.len() {
        let mut item = archive.by_index(i)?;
        let enclosed = item.enclosed_name().context("归档路径不安全")?;
        // Official macOS MaaCore archives can omit the UTF-8 flag even for
        // Chinese filenames. zip then falls back to the historical CP437.
        let path = if kind == Package::App {
            enclosed.as_path()
        } else {
            std::str::from_utf8(item.name_raw())
                .map(Path::new)
                .unwrap_or(&enclosed)
        };
        ensure!(
            path.components().all(|c| matches!(c, Component::Normal(_))),
            "归档路径无效"
        );
        if item.is_dir() || item.is_symlink() {
            continue;
        }
        let relative: PathBuf = path.components().skip(1).collect();
        if relative.as_os_str().is_empty() {
            continue;
        }
        match kind {
            Package::Resource if !relative.starts_with("resource") => continue,
            Package::Core
                if !(relative.starts_with("resource")
                    || relative.components().count() == 1
                        && relative.extension().is_some_and(|e| e == "dylib")) =>
            {
                continue;
            }
            Package::App
                if !path.starts_with("MaaMac.app") || !relative.starts_with("Contents") =>
            {
                continue;
            }
            _ => (),
        }
        left = left.checked_sub(item.size()).context("解压超过 2 GB")?;
        let out = to.join(relative);
        fs::create_dir_all(out.parent().unwrap())?;
        let mut file = File::create_new(out)?;
        let size = item.size();
        ensure!(
            io::copy(&mut item.by_ref().take(size + 1), &mut file)? == size,
            "归档文件不完整"
        );
    }
    Ok(())
}
fn stage(dir: &str) -> Result<tempfile::TempDir> {
    let root = home().join(dir);
    fs::create_dir_all(&root)?;
    Ok(tempfile::tempdir_in(root)?)
}
fn publish(tmp: &Path, dest: &Path) -> Result<()> {
    if !dest.exists() {
        fs::rename(tmp, dest)?;
    }
    Ok(())
}
fn probe(next: &Runtime) -> Result<()> {
    next.valid()?;
    let r = Command::new(std::env::current_exe()?)
        .arg("--probe-runtime")
        .arg(serde_json::to_string(next)?)
        .output()?;
    ensure!(
        r.status.success(),
        "MaaCore 未通过加载验证 · {}",
        String::from_utf8_lossy(&r.stderr)
    );
    Ok(())
}
fn activate(next: Runtime) -> Result<()> {
    let prev = installed()?.active;
    if prev == next {
        return Ok(());
    }
    probe(&next)?;
    let state = Installation {
        active: next,
        previous: prev.ready().then_some(prev),
    };
    write_json(&pointer(), &state)?;
    // Only remove managed versions after the new pointer is durably committed.
    for dir in ["ota", "resources", "runtime"] {
        let Ok(entries) = fs::read_dir(home().join(dir)) else {
            continue;
        };
        for entry in entries.flatten() {
            let f = entry.path();
            if !f.is_dir() || f.is_symlink() || entry.file_name().to_string_lossy().starts_with('.')
            {
                continue;
            }
            if std::iter::once(&state.active)
                .chain(state.previous.iter())
                .flat_map(Runtime::layers)
                .any(|a| a == f)
            {
                continue;
            }
            if f.join(".maa-managed").is_file() {
                let _ = fs::remove_dir_all(f);
            }
        }
    }
    Ok(())
}
fn finish(dir: &Path, dest: &Path) -> Result<()> {
    fs::write(dir.join(".maa-managed"), b"")?;
    publish(dir, dest)
}
fn core(
    next: &mut Runtime,
    channel: Channel,
    automatic: bool,
    progress: &dyn Fn(Progress),
    stop: &AtomicBool,
) -> Result<()> {
    progress(Progress::Step(format!(
        "正在查询 MaaCore {}…",
        channel.label()
    )));
    let candidate = channel.for_install(stop)?;
    if automatic && candidate.is_backup() {
        bail!("GitHub 实时查询暂不可用，已跳过自动更新。可手动安装已核验的备用构建。");
    }
    let description = candidate.description()?;
    if next.ready() && !candidate.applicable(next)? {
        if candidate.is_backup() {
            bail!("实时检查受限，已安装的核心不低于备用构建，保持当前版本");
        }
        progress(Progress::Step(format!("核心已是最新 · {description}")));
        return Ok(());
    }
    let tmp = stage("runtime")?;
    progress(Progress::Step(format!(
        "正在下载{} · {description}",
        channel.label()
    )));
    let (tag, run, file) = candidate.fetch(tmp.path(), progress, stop)?;
    check_stop(stop)?;
    progress(Progress::Step("SHA-256 校验通过，正在解压…".into()));
    let dir = tmp.path().join("content");
    unpack(&file, &dir, Package::Core)?;
    ensure!(dir.join("libMaaCore.dylib").is_file(), "缺少核心");
    next.core = tag;
    next.ci_run = run;
    next.base = local_version(&dir)?;
    // If the previous channel already had a newer resource layer, reuse it when
    // returning from a development build that bundled those resources itself.
    if let Some(old) = installed()?.previous
        && old.resource > next.base
        && old.resource > next.resource
        && home()
            .join("resources")
            .join(&old.resource)
            .join("resource/version.json")
            .is_file()
    {
        next.resource = old.resource;
    }
    if next.resource <= next.base {
        next.resource.clear();
    }
    // Preserve the activity calendar across a core-only update. All layers are
    // probed together in a separate process before the active pointer changes.
    finish(&dir, &next.root())
}
fn resources(next: &mut Runtime, progress: &dyn Fn(Progress), stop: &AtomicBool) -> Result<()> {
    ensure!(next.ready(), "请先安装 MaaCore");
    progress(Progress::Step("正在检查 MaaResource…".into()));
    let latest = timestamp(&remote_with_stop(RESOURCE, stop)?)?;
    if latest.as_str() > next.version() {
        let tmp = stage("resources")?;
        let file = tmp.path().join("resource.zip");
        progress(Progress::Step(format!("正在下载资源 · {latest}")));
        download(ARCHIVE, &file, 512 << 20, stop, None, Some(progress))?;
        progress(Progress::Step("正在解压游戏资源…".into()));
        let dir = tmp.path().join("content");
        unpack(&file, &dir, Package::Resource)?;
        let actual = local_version(&dir)?;
        ensure!(
            actual >= latest
                && dir.join("resource/item_index.json").is_file()
                && dir.join("resource/tasks").is_dir(),
            "资源包不完整或版本落后"
        );
        let dest = home().join("resources").join(&actual);
        finish(&dir, &dest)?;
        next.resource = actual;
    }
    Ok(())
}
fn ota(next: &mut Runtime, stop: &AtomicBool) -> Result<()> {
    let tmp = stage("ota")?;
    let dir = tmp.path().join("content");
    let mut hash = Sha256::new();
    for client in ["", "YoStarEN", "YoStarJP", "YoStarKR", "txwy", "stages"] {
        let (remote, local) = match client {
            "" => (
                "resource/tasks.json".into(),
                "resource/tasks/tasks.json".into(),
            ),
            "stages" => (
                "gui/StageActivityV2.json".into(),
                "gui/StageActivityV2.json".into(),
            ),
            c => (
                format!("resource/global/{c}/resource/tasks.json"),
                format!("resource/global/{c}/resource/tasks/tasks.json"),
            ),
        };
        let out = dir.join(local);
        fs::create_dir_all(out.parent().unwrap())?;
        curl(&format!("{OTA}/{remote}"), &out, 16 << 20, stop)?;
        let bytes = fs::read(out)?;
        ensure!(
            serde_json::from_slice::<Value>(&bytes)?.is_object(),
            "活动数据格式错误"
        );
        hash.update(&bytes);
    }
    let id = u64::from_be_bytes(hash.finalize()[..8].try_into()?).to_string();
    finish(&dir, &home().join("ota").join(&id))?;
    next.ota = id;
    Ok(())
}
fn designated_requirement(path: &Path) -> Result<String> {
    let output = Command::new("/usr/bin/codesign")
        .args(["-d", "-r-"])
        .arg(path)
        .output()?;
    ensure!(output.status.success(), "无法读取应用签名");
    let result = String::from_utf8_lossy(&output.stdout).to_string()
        + &String::from_utf8_lossy(&output.stderr);
    result
        .lines()
        .find_map(|line| line.trim_start_matches("# ").strip_prefix("designated => "))
        .map(str::to_owned)
        .context("应用缺少签名身份")
}
fn verify_continuity(current: &Path, candidate: &Path) -> Result<()> {
    let dr = designated_requirement(current)?;
    // Development builds have no durable identity. Their hash changes on each build.
    if dr.starts_with("cdhash ") {
        return Ok(());
    }
    ensure!(
        Command::new("/usr/bin/codesign")
            .args(["--verify", "--strict"])
            .arg(format!("-R={dr}"))
            .arg(candidate)
            .output()?
            .status
            .success(),
        "客户端更新的签名与当前应用不匹配。请用原签名身份构建新版本，核心与资源仍可独立更新。"
    );
    if dr.contains("certificate leaf = H") {
        ensure!(
            designated_requirement(candidate)? == dr,
            "新版本没有沿用本机的固定签名规则"
        );
    }
    Ok(())
}
fn extract_app(file: &Path, app: &Path, tag: &str) -> Result<()> {
    use std::os::unix::fs::PermissionsExt;
    unpack(file, app, Package::App)?;
    fs::set_permissions(
        app.join("Contents/MacOS/maa-mac"),
        fs::Permissions::from_mode(0o755),
    )?;
    for (key, expected) in [
        ("CFBundleIdentifier", "local.maamac.desktop"),
        ("CFBundleShortVersionString", tag.trim_start_matches('v')),
    ] {
        let out = Command::new("/usr/bin/plutil")
            .args(["-extract", key, "raw", "-o", "-"])
            .arg(app.join("Contents/Info.plist"))
            .output()?;
        ensure!(
            out.status.success() && String::from_utf8_lossy(&out.stdout).trim() == expected,
            "新版本应用标识或版本不符"
        );
    }
    ensure!(
        Command::new("/usr/bin/codesign")
            .args(["--verify", "--deep", "--strict"])
            .arg(app)
            .status()?
            .success(),
        "新版本签名校验失败"
    );
    Ok(())
}
fn app(repo: &str, progress: &dyn Fn(Progress), stop: &AtomicBool) -> Result<String> {
    let r = release(repo, stop)?;
    let tag = tag(&r)?;
    if version(tag)? <= version(env!("CARGO_PKG_VERSION"))? {
        return Ok("客户端已是最新版本".into());
    }
    let name = format!("MaaMac-{tag}-macos-{}.zip", std::env::consts::ARCH);
    progress(Progress::Step(format!("下载客户端 · {tag}")));
    let tmp = stage("updates")?;
    let file = tmp.path().join("app.zip");
    asset(repo, &r, &name, &file, stop, progress)?;
    let app = tmp.path().join("MaaMac.app");
    extract_app(&file, &app, tag)?;
    let executable = std::env::current_exe()?;
    if let Some(bundle) = executable
        .ancestors()
        .nth(3)
        .filter(|p| p.extension().is_some_and(|e| e == "app"))
    {
        verify_continuity(bundle, &app)?;
    }
    let dest = home().join("updates").join(tag).join("MaaMac.app");
    fs::create_dir_all(dest.parent().unwrap())?;
    check_stop(stop)?;
    if dest.exists() {
        // Repeated requests must reveal the build we actually validated.
        let old = tmp.path().join("previous.app");
        fs::rename(&dest, &old)?;
        if let Err(e) = fs::rename(&app, &dest) {
            let _ = fs::rename(old, &dest);
            return Err(e.into());
        }
    } else {
        fs::rename(&app, &dest)?;
    }
    Command::new("/usr/bin/open").arg("-R").arg(dest).spawn()?;
    Ok(format!("{tag} 已校验，请退出后在 Finder 中替换原应用"))
}
#[derive(Clone, Debug, PartialEq)]
pub enum Action {
    Check,
    Install,
    Setup,
    Resource,
    Auto(bool, bool),
    Rollback,
    App(String),
}
pub fn run(action: Action, channel: Channel, progress: impl Fn(String)) -> Result<String> {
    run_with_stop(action, channel, &AtomicBool::new(false), |event| {
        if let Progress::Step(text) = event {
            progress(text)
        }
    })
}
pub fn run_with_stop(
    action: Action,
    channel: Channel,
    stop: &AtomicBool,
    progress: impl Fn(Progress),
) -> Result<String> {
    check_stop(stop)?;
    let old = installed()?;
    let mut next = old.active.clone();
    match action {
        Action::Check => {
            progress(Progress::Step(format!(
                "正在检查 MaaCore {}…",
                channel.label()
            )));
            let candidate = channel.resolve(stop)?;
            let note = if candidate.is_backup() {
                if !next.ready() || candidate.applicable(&next)? {
                    "可手动安装"
                } else {
                    "保留当前版本"
                }
            } else if !next.ready() {
                "可安装"
            } else if candidate.applicable(&next)? {
                "可更新"
            } else {
                "已是最新"
            };
            let resource = remote_with_stop(RESOURCE, stop)
                .and_then(|v| timestamp(&v))
                .unwrap_or_else(|_| "暂时无法查询".into());
            check_stop(stop)?;
            return Ok(format!(
                "{} · {} · {note}  /  资源 {resource}",
                channel.label(),
                candidate.description()?
            ));
        }
        Action::Rollback => next = old.previous.context("暂无可回退版本")?,
        Action::App(repo) => return app(&repo, &progress, stop),
        Action::Install => core(&mut next, channel, false, &progress, stop)?,
        Action::Resource | Action::Setup | Action::Auto(_, _) => {
            if action == Action::Setup && (!next.ready() || channel != next.channel()) {
                core(&mut next, channel, false, &progress, stop).context("安装核心失败")?;
            }
            let (c, r) = if let Action::Auto(c, r) = action {
                (c, r)
            } else {
                (false, true)
            };
            let mut errors = vec![];
            if c && let Err(e) = core(&mut next, channel, true, &progress, stop) {
                errors.push(format!("核心 · {e:#}"));
                next = old.active.clone();
            }
            if r && next.ready() {
                if let Err(e) = resources(&mut next, &progress, stop) {
                    errors.push(format!("资源 · {e:#}"));
                }
                progress(Progress::Step("同步活动关卡与各区服导航…".into()));
                if let Err(e) = ota(&mut next, stop) {
                    errors.push(format!("关卡 · {e:#}"));
                }
            }
            if !next.ready() {
                bail!("请先安装 MaaCore");
            }
            check_stop(stop)?;
            if !errors.is_empty() {
                if next != old.active {
                    activate(next)?;
                }
                bail!("{}", errors.join(" / "));
            }
        }
    }
    check_stop(stop)?;
    progress(Progress::Step("正在验证核心和资源兼容性…".into()));
    activate(next.clone())?;
    Ok(format!(
        "已就绪 · {}  /  {}",
        next.core_label(),
        next.version()
    ))
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::io::Write;
    fn fixture(path: &Path, names: &[&str]) {
        let mut z = zip::ZipWriter::new(File::create(path).unwrap());
        for n in names {
            z.start_file(*n, zip::write::SimpleFileOptions::default())
                .unwrap();
            z.write_all(b"sample").unwrap();
        }
        z.finish().unwrap();
    }
    #[test]
    fn package_layout_only_accepts_the_intended_payload() {
        let tmp = tempfile::tempdir().unwrap();
        let zip = tmp.path().join("archive.zip");
        fixture(
            &zip,
            &[
                "v1/resource/config.json",
                "v1/libMaaCore.dylib",
                "v1/bad.sh",
                "v1/sub/other.dylib",
            ],
        );
        for (dir, kind) in [("core", Package::Core), ("res", Package::Resource)] {
            let dest = tmp.path().join(dir);
            unpack(&zip, &dest, kind).unwrap();
            assert!(dest.join("resource/config.json").is_file());
            assert_eq!(
                dest.join("libMaaCore.dylib").is_file(),
                kind == Package::Core
            );
            assert!(!dest.join("bad.sh").exists());
            assert!(!dest.join("sub").exists());
        }
    }
    #[test]
    fn copilot_filenames_survive_unflagged_utf8_archives() {
        let tmp = tempfile::tempdir().unwrap();
        let zip = tmp.path().join("legacy.zip");
        let name = "resource/copilot/雷神工业/SSS_测试平台.json";
        fixture(&zip, &[&format!("v1/{name}")]);
        let mut data = fs::read(&zip).unwrap();
        // Clear bit 11 in both the local header and central directory.
        let directory = data.windows(4).position(|s| s == b"PK\x01\x02").unwrap();
        for offset in [6, directory + 8] {
            data[offset + 1] &= !8;
        }
        fs::write(&zip, data).unwrap();
        let dest = tmp.path().join("runtime");
        unpack(&zip, &dest, Package::Core).unwrap();
        assert_eq!(fs::read(dest.join(name)).unwrap(), b"sample");
    }
    #[test]
    fn malicious_archive_paths_fail_closed() {
        for name in ["../escape", "bundle/resource/../../escape", "/absolute"] {
            let tmp = tempfile::tempdir().unwrap();
            let zip = tmp.path().join("bad.zip");
            fixture(&zip, &[name]);
            assert!(unpack(&zip, &tmp.path().join("out"), Package::Resource).is_err());
            assert!(!tmp.path().join("escape").exists());
        }
    }
    #[test]
    fn versions_and_release_repository_are_validated() {
        assert!(valid_repo("example/maa-mac"));
        for bad in ["a", "https://github.com/x/y", "x/..", "/y", "x/a?b"] {
            assert!(!valid_repo(bad));
        }
        assert!(version("v6.10.0").unwrap() > version("v6.9.0").unwrap());
        assert!(version("../v6").is_err());
        assert!(timestamp(&serde_json::json!({"last_updated":"2026-99-99 00:00:00"})).is_err());
        let r = Runtime {
            core: "v6.23.5".into(),
            ota: "../ota".into(),
            ..Default::default()
        };
        assert!(r.valid().is_err());
    }
    #[test]
    fn cancelled_update_does_not_open_network_or_write_staging_files() {
        let dir = tempfile::tempdir().unwrap();
        let dest = dir.path().join("download.zip");
        let stop = AtomicBool::new(true);
        assert!(
            curl("https://example.invalid", &dest, 1024, &stop)
                .unwrap_err()
                .to_string()
                .contains("已取消")
        );
        assert!(!dest.exists());
        assert!(
            run_with_stop(Action::Resource, Channel::Stable, &stop, |_| panic!(
                "unexpected progress"
            ))
            .is_err()
        );
    }
    #[test]
    fn split_progress_counts_partial_downloads_before_the_final_archive_exists() {
        let tmp = tempfile::tempdir().unwrap();
        let parts: Vec<_> = (0..4)
            .map(|i| (tmp.path().join(i.to_string()), 10))
            .collect();
        assert_eq!(part_bytes(&parts), 0);
        fs::write(&parts[0].0, b"abc").unwrap();
        fs::write(&parts[3].0, b"123456789").unwrap();
        assert_eq!(part_bytes(&parts), 12);
    }
    #[test]
    fn transfers_never_turn_a_download_cap_into_a_percentage() {
        let mut transfer = Transfer {
            received: 3 << 20,
            total: None,
        };
        assert_eq!(transfer.label(), "已下载 3.0 MiB");
        transfer.total = Some(4 << 20);
        assert_eq!(transfer.fraction(), Some(0.75));
        assert!(transfer.label().ends_with("75%"));
        transfer.total = Some(0);
        assert!(transfer.fraction().is_none());
    }
    #[test]
    fn digest_matches_a_known_fixture() {
        let dir = tempfile::tempdir().unwrap();
        let path = dir.path().join("sample");
        fs::write(&path, b"abc").unwrap();
        assert_eq!(
            sha256(&path).unwrap(),
            "sha256:ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
        );
    }

    #[test]
    #[ignore = "requires scripts/package.sh output"]
    fn packaged_app_round_trip() {
        let dir = tempfile::tempdir().unwrap();
        let v = env!("CARGO_PKG_VERSION");
        let file = PathBuf::from(format!(
            "dist/MaaMac-v{v}-macos-{}.zip",
            std::env::consts::ARCH
        ));
        extract_app(&file, &dir.path().join("MaaMac.app"), &format!("v{v}")).unwrap();
        assert!(extract_app(&file, &dir.path().join("other.app"), "v99.0.0").is_err());
        let current = Path::new("dist/MaaMac.app");
        let extracted = dir.path().join("MaaMac.app");
        verify_continuity(current, &extracted).unwrap();
        if designated_requirement(current)
            .unwrap()
            .contains("certificate leaf = H")
        {
            assert!(
                Command::new("/usr/bin/codesign")
                    .args(["--force", "--sign", "-"])
                    .arg(&extracted)
                    .output()
                    .unwrap()
                    .status
                    .success()
            );
            assert!(verify_continuity(current, &extracted).is_err());
        }
    }
}
