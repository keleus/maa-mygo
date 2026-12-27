//! Windows nightly releases do not contain a macOS runtime. For the Mac development
//! stream, trust only successful pushes to upstream's own release workflow. The
//! public download relay supplies bytes, never the version, size or expected digest.
use super::*;

// Only reuse checked metadata in this process. Manual checks always query upstream.
static CHECKED: std::sync::Mutex<Option<(Channel, Instant, Candidate)>> =
    std::sync::Mutex::new(None);
const REPOSITORY_ID: u64 = 384520418;
const BRANCH: &str = "dev-v2";
const ARTIFACT: &str = "MAA-macos-runtime-universal";

#[derive(Default, Debug, Copy, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Channel {
    #[default]
    Stable,
    Beta,
    Alpha,
}
impl Channel {
    pub fn parse(value: &str) -> Result<Self> {
        match value {
            "stable" => Ok(Self::Stable),
            "beta" => Ok(Self::Beta),
            "alpha" => Ok(Self::Alpha),
            _ => bail!("MaaCore 渠道应为 stable、beta 或 alpha"),
        }
    }
    pub fn key(self) -> &'static str {
        match self {
            Self::Stable => "stable",
            Self::Beta => "beta",
            Self::Alpha => "alpha",
        }
    }
    pub fn label(self) -> &'static str {
        match self {
            Self::Stable => "稳定版",
            Self::Beta => "公测版",
            Self::Alpha => "内测版",
        }
    }
    pub(super) fn for_install(self, stop: &AtomicBool) -> Result<Candidate> {
        check_stop(stop)?;
        if let Ok(checked) = CHECKED.lock()
            && let Some((channel, when, candidate)) = checked.as_ref()
            && *channel == self
            && when.elapsed() < Duration::from_secs(300)
        {
            return Ok(candidate.clone());
        }
        self.query(stop)
    }
    pub(super) fn resolve(self, stop: &AtomicBool) -> Result<Candidate> {
        if let Ok(mut checked) = CHECKED.lock() {
            *checked = None;
        }
        let result = self.query(stop)?;
        if let Ok(mut checked) = CHECKED.lock() {
            *checked = Some((self, Instant::now(), result.clone()));
        }
        Ok(result)
    }
    fn query(self, stop: &AtomicBool) -> Result<Candidate> {
        let release = match self {
            Self::Stable => release(UPSTREAM, stop)?,
            Self::Beta => {
                let info = remote_with_stop(&format!("{OTA}/version/beta.json"), stop)
                    .context("无法获取官网公测版本")?;
                let expected = mirror_tag(&info)?;
                let r = remote_with_stop(
                    &format!("https://api.github.com/repos/{UPSTREAM}/releases/tags/{expected}"),
                    stop,
                )
                .or_else(|_| mirrored_release(&info))?;
                ensure!(tag(&r)? == expected, "GitHub 的版本与官网公测清单不一致");
                r
            }
            Self::Alpha => {
                let build = Build::latest(stop).or_else(|error| {
                    check_stop(stop)?;
                    Build::backup_on_unavailable(error, chrono::Utc::now())
                })?;
                return Ok(Candidate::Development(build));
            }
        };
        let name = tag(&release)?;
        let v = version(name)?;
        ensure!(release["draft"] != true, "无法安装未发布的核心");
        ensure!(
            self != Self::Stable || (v.pre.is_empty() && release["prerelease"] != true),
            "稳定版渠道不能安装预发布核心"
        );
        ensure!(
            v.pre.is_empty()
                || v.pre.as_str().starts_with("beta")
                || v.pre.as_str().starts_with("rc"),
            "公测清单中的版本类型不符"
        );
        let file = format!("MAA-{name}-macos-runtime-universal.zip");
        let mac = release["assets"]
            .as_array()
            .and_then(|assets| assets.iter().find(|a| a["name"] == file))
            .with_context(|| {
                format!(
                    "{} {name} 尚未发布 macOS 运行库，已保留现有版本",
                    self.label()
                )
            })?;
        validate_digest(mac["digest"].as_str().unwrap_or(""))?;
        Ok(Candidate::Release(release))
    }
}
fn mirror_tag(info: &Value) -> Result<&str> {
    let v = info["version"].as_str().context("官网未返回版本号")?;
    version(v)?;
    ensure!(
        info["details"]["tag_name"] == v
            && info["details"]["html_url"]
                == format!("https://github.com/{UPSTREAM}/releases/tag/{v}"),
        "官网清单与官方发布仓库不符"
    );
    Ok(v)
}
pub(super) fn mirrored_release(info: &Value) -> Result<Value> {
    let tag = mirror_tag(info)?;
    let mut r = info["details"].clone();
    // The mirror omits GitHub's digest. Allow the exact package checked previously.
    if tag == "v6.23.5" {
        for a in r["assets"].as_array_mut().context("官网缺少发布附件")? {
            if a["name"] == "MAA-v6.23.5-macos-runtime-universal.zip" {
                a["digest"] = Value::from(
                    "sha256:30a5bd436f4312a1d26d9e5a58d916a8d35996658871c8213d81f0a3fac72760",
                );
            }
        }
    }
    Ok(r)
}
fn validate_digest(s: &str) -> Result<()> {
    ensure!(
        s.strip_prefix("sha256:")
            .is_some_and(|hex| hex.len() == 64 && hex.bytes().all(|b| b.is_ascii_hexdigit())),
        "GitHub 未提供有效的 SHA-256，已取消安装"
    );
    Ok(())
}
#[derive(Clone)]
pub(super) enum Candidate {
    Release(Value),
    Development(Build),
}
impl Candidate {
    pub(super) fn is_backup(&self) -> bool {
        matches!(self,Self::Development(b) if b.backup)
    }
    pub(super) fn description(&self) -> Result<String> {
        Ok(match self {
            Self::Release(r) => tag(r)?.to_string(),
            Self::Development(b) if b.backup => {
                format!("实时查询受限 · 已核验的备用构建 #{}", b.number)
            }
            Self::Development(b) => format!("macOS 构建 #{} · {}", b.number, &b.commit[..10]),
        })
    }
    pub(super) fn applicable(&self, rt: &Runtime) -> Result<bool> {
        if rt.core.is_empty() {
            return Ok(true);
        }
        Ok(match self {
            Self::Development(b) => {
                // Avoid installing the frozen snapshot over a later official release.
                (!b.backup || version(rt.compatibility_tag())? <= version("v6.23.5")?)
                    && rt.ci_run.is_none_or(|n| n < b.number)
            }
            Self::Release(r) => {
                let now = version(&rt.core)?;
                let target = version(tag(r)?)?;
                // A deliberate change of channel may go back to an earlier stable release.
                rt.ci_run.is_some()
                    || (!now.pre.is_empty() && target.pre.is_empty())
                    || target > now
            }
        })
    }
    pub(super) fn fetch(
        &self,
        folder: &Path,
        progress: &dyn Fn(Progress),
        stop: &AtomicBool,
    ) -> Result<(String, Option<u64>, PathBuf)> {
        let zip = folder.join("core.zip");
        match self {
            Self::Release(r) => {
                let v = tag(r)?;
                asset(
                    UPSTREAM,
                    r,
                    &format!("MAA-{v}-macos-runtime-universal.zip"),
                    &zip,
                    stop,
                    progress,
                )?;
                Ok((v.into(), None, zip))
            }
            Self::Development(b) => {
                let outer = folder.join("artifact.zip");
                let url = format!(
                    "https://nightly.link/{UPSTREAM}/actions/artifacts/{}.zip",
                    b.id
                );
                download(&url, &outer, b.size, stop, Some(b.size), Some(progress))?;
                progress(Progress::Step("正在核对 GitHub Actions 的 SHA-256…".into()));
                ensure!(
                    outer.metadata()?.len() == b.size && sha256(&outer)? == b.digest,
                    "内测包的大小或 SHA-256 与 GitHub 不符，未安装"
                );
                check_stop(stop)?;
                let v = extract_runtime(&outer, &zip, &b.commit)?;
                Ok((v, Some(b.number), zip))
            }
        }
    }
}

#[derive(Debug, Clone)]
pub(super) struct Build {
    backup: bool,
    number: u64,
    commit: String,
    id: u64,
    size: u64,
    digest: String,
}
fn trusted_run(run: &Value) -> bool {
    run["event"] == "push"
        && run["path"] == ".github/workflows/ci.yml"
        && run["head_branch"] == BRANCH
        && run["status"] == "completed"
        && run["conclusion"] == "success"
        && ["repository", "head_repository"]
            .iter()
            .all(|key| run[*key]["full_name"] == UPSTREAM && run[*key]["id"] == REPOSITORY_ID)
        && run["head_sha"]
            .as_str()
            .is_some_and(|s| s.len() == 40 && s.bytes().all(|b| b.is_ascii_hexdigit()))
        && run["run_number"].as_u64().is_some_and(|n| n > 0)
        && run["id"].as_u64().is_some_and(|n| n > 0)
}
impl Build {
    // A small signed snapshot of the GitHub metadata for the exact Mac build
    // tested with this release. It has no download authority after expiry.
    fn backup_on_unavailable(
        error: anyhow::Error,
        now: chrono::DateTime<chrono::Utc>,
    ) -> Result<Self> {
        if !error.is::<GithubUnavailable>() {
            return Err(error);
        }
        let snapshot: Value =
            serde_json::from_str(include_str!("../../assets/verified-macos-build.json"))?;
        let a = &snapshot["artifacts"][0];
        let created = a["created_at"]
            .as_str()
            .context("缺少发布时间")?
            .parse::<chrono::DateTime<chrono::Utc>>()?;
        let expiry = a["expires_at"]
            .as_str()
            .context("缺少过期时间")?
            .parse::<chrono::DateTime<chrono::Utc>>()?;
        if now < created || now >= expiry {
            return Err(error);
        }
        let mut build = Self::parse(&snapshot["run"], &snapshot)?;
        build.backup = true;
        Ok(build)
    }
    fn latest(stop: &AtomicBool) -> Result<Self> {
        let repo = format!("https://api.github.com/repos/{UPSTREAM}/actions");
        let runs = remote_with_stop(
            &format!(
                "{repo}/workflows/ci.yml/runs?branch={BRANCH}&event=push&status=success&per_page=5"
            ),
            stop,
        )
        .context("无法获取官方 macOS 内测构建")?;
        let run = runs["workflow_runs"]
            .as_array()
            .into_iter()
            .flatten()
            .filter(|r| trusted_run(r))
            .max_by_key(|r| r["run_number"].as_u64())
            .context("未找到符合条件的官方 macOS 内测构建")?;
        let id = run["id"].as_u64().context("构建编号无效")?;
        let artifacts = remote_with_stop(&format!("{repo}/runs/{id}/artifacts"), stop)?;
        Self::parse(run, &artifacts)
    }
    fn parse(run: &Value, artifacts: &Value) -> Result<Self> {
        ensure!(trusted_run(run), "内测构建来源不符");
        let a = artifacts["artifacts"]
            .as_array()
            .into_iter()
            .flatten()
            .find(|a| a["name"] == ARTIFACT && a["expired"] == false)
            .context("该次构建的 macOS 运行库缺失或已过期")?;
        let workflow = &a["workflow_run"];
        let id = a["id"].as_u64().context("内测附件编号无效")?;
        ensure!(
            id > 0
                && workflow["id"] == run["id"]
                && workflow["head_sha"] == run["head_sha"]
                && workflow["head_branch"] == BRANCH
                && workflow["repository_id"] == REPOSITORY_ID
                && workflow["head_repository_id"] == REPOSITORY_ID
                && a["archive_download_url"]
                    == format!(
                        "https://api.github.com/repos/{UPSTREAM}/actions/artifacts/{id}/zip"
                    ),
            "附件与官方开发分支的构建记录不符"
        );
        let size = a["size_in_bytes"].as_u64().context("缺少内测包大小")?;
        ensure!((1..1 << 30).contains(&size), "内测包大小异常");
        let digest = a["digest"].as_str().unwrap_or("");
        validate_digest(digest)?;
        Ok(Self {
            backup: false,
            number: run["run_number"].as_u64().context("构建序号缺失")?,
            commit: run["head_sha"].as_str().context("缺少提交编号")?.into(),
            id,
            size,
            digest: digest.into(),
        })
    }
}

fn extract_runtime(outer: &Path, zip: &Path, commit: &str) -> Result<String> {
    let mut archive = zip::ZipArchive::new(File::open(outer)?)?;
    ensure!(archive.len() == 1, "内测构建应只包含一个运行库");
    let mut item = archive.by_index(0)?;
    ensure!(
        item.is_file() && !item.is_symlink() && item.size() > 0 && item.size() < 1 << 30,
        "无效的运行库附件"
    );
    let v = item
        .name()
        .strip_prefix("MAA-")
        .and_then(|s| s.strip_suffix("-macos-runtime-universal.zip"))
        .context("附件中没有 macOS 通用运行库")?
        .to_owned();
    version(&v)?;
    if let Some((_, hash)) = v.rsplit_once("-g") {
        ensure!(
            hash.len() >= 7 && commit.starts_with(hash),
            "运行库版本与构建提交不符"
        );
    }
    let length = item.size();
    ensure!(
        io::copy(
            &mut item.by_ref().take(length + 1),
            &mut File::create_new(zip)?
        )? == length,
        "运行库附件不完整"
    );
    Ok(v)
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;
    use std::io::Write;
    fn runtime(v: &str, run: Option<u64>) -> Runtime {
        Runtime {
            core: v.into(),
            ci_run: run,
            ..Default::default()
        }
    }
    fn candidate() -> (Value, Value) {
        let repo = json!({"full_name":UPSTREAM,"id":REPOSITORY_ID});
        let sha = "ab".repeat(20);
        let run = json!({"id":1234,"event":"push","head_branch":BRANCH,"path":".github/workflows/ci.yml",
            "status":"completed","conclusion":"success","head_sha":sha,"run_number":73,"repository":repo,"head_repository":repo});
        let assets = json!({"artifacts":[{"name":ARTIFACT,"id":4567,"size_in_bytes":4123,"expired":false,
            "archive_download_url":format!("https://api.github.com/repos/{UPSTREAM}/actions/artifacts/4567/zip"),
            "workflow_run":{"id":1234,"head_branch":BRANCH,"head_sha":sha,"repository_id":REPOSITORY_ID,"head_repository_id":REPOSITORY_ID},
            "digest":format!("sha256:{}","ab".repeat(32))}]});
        (run, assets)
    }
    #[test]
    fn verified_backup_is_bounded_and_never_masks_bad_metadata() {
        let now = "2026-12-27T14:00:00Z".parse().unwrap();
        let b = Build::backup_on_unavailable(GithubUnavailable.into(), now).unwrap();
        assert!(b.backup);
        assert_eq!(b.number, 19764);
        assert_eq!(b.id, 17973913863);
        assert_eq!(
            b.digest,
            "sha256:8c97d53af0e30bcb2d5b136253d22a2f19022a6313f688e5fad046f064cb2106"
        );
        let c = Candidate::Development(b);
        assert!(c.applicable(&runtime("v6.23.5", None)).unwrap());
        assert!(!c.applicable(&runtime("v6.24.0", None)).unwrap());
        assert!(
            !c.applicable(&runtime("v6.23.5-78-gcceee890c2", Some(19764)))
                .unwrap()
        );
        assert!(Build::backup_on_unavailable(anyhow::anyhow!("invalid sha"), now).is_err());
        assert!(
            Build::backup_on_unavailable(
                GithubUnavailable.into(),
                "2027-03-28T00:00:00Z".parse().unwrap()
            )
            .is_err()
        );
    }
    #[test]
    fn migration_preserves_defaults_and_roundtrips_channel() {
        let mut settings: crate::model::Settings =
            serde_json::from_value(json!({"auto_core":true})).unwrap();
        assert_eq!(settings.core_channel, Channel::Stable);
        let rt: Runtime = serde_json::from_value(json!({"core":"v6.23.5"})).unwrap();
        assert_eq!(rt.channel(), Channel::Stable);
        let tmp = tempfile::tempdir().unwrap();
        for channel in [Channel::Stable, Channel::Beta, Channel::Alpha] {
            settings.core_channel = channel;
            settings.save(tmp.path()).unwrap();
            let reloaded = crate::model::Settings::load(tmp.path()).unwrap();
            assert_eq!(reloaded.core_channel, channel);
            assert!(reloaded.auto_core);
            assert_eq!(Channel::parse(channel.key()).unwrap(), channel);
        }
        assert!(Channel::parse("typo").is_err());
    }
    #[test]
    fn matches_only_upstream_ci_pushes_and_verifiable_archives() {
        let (run, assets) = candidate();
        assert_eq!(Build::parse(&run, &assets).unwrap().number, 73);
        for (key, bad) in [
            ("event", "pull_request"),
            ("head_branch", "test"),
            ("status", "in_progress"),
            ("conclusion", "failure"),
            ("path", "other.yml"),
            ("head_sha", "bad"),
        ] {
            let mut changed = run.clone();
            changed[key] = json!(bad);
            assert!(Build::parse(&changed, &assets).is_err(), "{key}");
        }
        let mut fork = run.clone();
        fork["head_repository"]["id"] = json!(123);
        assert!(Build::parse(&fork, &assets).is_err());
        for (key, bad) in [
            ("name", json!("MAA-windows")),
            ("expired", json!(true)),
            ("digest", json!("sha256:001")),
            (
                "archive_download_url",
                json!("https://example.invalid/archive"),
            ),
            ("size_in_bytes", json!(0)),
        ] {
            let mut changed = assets.clone();
            changed["artifacts"][0][key] = bad;
            assert!(Build::parse(&run, &changed).is_err(), "{key}");
        }
        let mut other = assets.clone();
        other["artifacts"][0]["workflow_run"]["id"] = json!(4444);
        assert!(Build::parse(&run, &other).is_err());
    }
    #[test]
    fn channel_switch_and_reinstall_use_release_or_ci_order_as_appropriate() {
        let (run, assets) = candidate();
        let alpha = Candidate::Development(Build::parse(&run, &assets).unwrap());
        let stable = Candidate::Release(json!({"tag_name":"v6.23.5"}));
        let beta = Candidate::Release(json!({"tag_name":"v6.24.0-beta.2"}));
        let stable_rt = runtime("v6.23.5", None);
        assert!(!stable.applicable(&stable_rt).unwrap());
        assert!(beta.applicable(&stable_rt).unwrap());
        assert!(alpha.applicable(&stable_rt).unwrap());
        let pre = runtime("v6.24.0-beta.2", None);
        assert!(stable.applicable(&pre).unwrap());
        assert_eq!(pre.channel(), Channel::Beta);
        let dev = runtime("v6.23.5-78-gababababab", Some(73));
        assert_eq!(dev.channel(), Channel::Alpha);
        assert_eq!(dev.compatibility_tag(), "v6.23.5");
        assert!(stable.applicable(&dev).unwrap());
        assert!(!alpha.applicable(&dev).unwrap());
        assert!(
            !alpha
                .applicable(&runtime("v6.23.5-82-g00000000", Some(79)))
                .unwrap()
        );
        assert!(
            alpha
                .applicable(&runtime("v6.23.5-77-g01010101", Some(72)))
                .unwrap()
        );
    }
    #[test]
    fn relay_archive_must_contain_one_mac_runtime_for_the_matching_commit() {
        for (names, ok) in [
            (
                vec!["MAA-v6.23.5-78-gababababab-macos-runtime-universal.zip"],
                true,
            ),
            (
                vec!["MAA-v6.23.5-78-gcccccccccc-macos-runtime-universal.zip"],
                false,
            ),
            (vec!["../MAA-v6.23.5-macos-runtime-universal.zip"], false),
            (vec!["MAA-v6.23.5-win-x64.zip"], false),
            (
                vec!["MAA-v6.23.5-macos-runtime-universal.zip", "extra.txt"],
                false,
            ),
        ] {
            let temp = tempfile::tempdir().unwrap();
            let path = temp.path().join("ci.zip");
            let mut z = zip::ZipWriter::new(File::create(&path).unwrap());
            for filename in names {
                z.start_file(filename, zip::write::SimpleFileOptions::default())
                    .unwrap();
                z.write_all(b"inner").unwrap();
            }
            z.finish().unwrap();
            let out = temp.path().join("core.zip");
            assert_eq!(extract_runtime(&path, &out, &"ab".repeat(20)).is_ok(), ok);
            assert_eq!(out.exists(), ok);
        }
    }
    #[test]
    fn mirror_only_accepts_matching_official_tags_and_digests() {
        let info = json!({"version":"v6.23.5","details":{"tag_name":"v6.23.5","html_url":format!("https://github.com/{UPSTREAM}/releases/tag/v6.23.5"),
            "assets":[{"name":"MAA-v6.23.5-macos-runtime-universal.zip"}]}});
        validate_digest(
            mirrored_release(&info).unwrap()["assets"][0]["digest"]
                .as_str()
                .unwrap(),
        )
        .unwrap();
        let mut mismatch = info.clone();
        mismatch["version"] = json!("v6.23.6");
        assert!(mirrored_release(&mismatch).is_err());
        mismatch = info;
        mismatch["details"]["html_url"] = json!("https://example.invalid");
        assert!(mirrored_release(&mismatch).is_err());
    }
}
