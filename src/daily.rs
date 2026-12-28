//! Per-profile combat history. Keep the v1 field names used by MaaWpfGui's
//! data/DailyReport/YYYY-MM-DD.json. Other periods are derived on demand.
mod ranking;
mod summary;
use crate::model::{home, write_json};
use anyhow::{Context, Result, ensure};
use chrono::{DateTime, Datelike, NaiveDate, Utc};
pub use ranking::Ranking;
use serde::{Deserialize, Serialize};
use std::{
    collections::BTreeMap,
    fs,
    path::{Path, PathBuf},
};
pub use summary::{Period, Report, Totals};
use uuid::Uuid;

pub fn directory(id: Uuid) -> PathBuf {
    home()
        .join("results")
        .join(id.to_string())
        .join("DailyReport")
}

#[derive(Debug, Clone, Default, Serialize, Deserialize, PartialEq)]
#[serde(rename_all = "camelCase")]
pub struct Session {
    pub stage: String,
    pub start_time: DateTime<Utc>,
    pub end_time: Option<DateTime<Utc>>,
    pub times: u32,
    #[serde(default)]
    pub rounds: u32,
    pub sanity: u32,
    #[serde(default)]
    pub medicines_used: u32,
    #[serde(default)]
    pub expiring_medicines_used: u32,
    #[serde(default)]
    pub stones_used: u32,
    #[serde(default)]
    pub drops: BTreeMap<String, u32>,
}

impl Session {
    pub fn empty(&self) -> bool {
        self.times == 0
            && self.drops.is_empty()
            && self.medicines_used == 0
            && self.expiring_medicines_used == 0
            && self.stones_used == 0
    }
}

#[derive(Serialize, Deserialize)]
struct Day {
    version: u32,
    sessions: Vec<Session>,
}

fn read(file: &Path) -> Result<Day> {
    let metadata = file.symlink_metadata()?;
    ensure!(
        metadata.is_file() && metadata.len() <= 16 << 20,
        "请选择不超过 16 MB 的日报文件"
    );
    let buf = fs::read(file)?;
    let day: Day = serde_json::from_slice(buf.strip_prefix(b"\xef\xbb\xbf").unwrap_or(&buf))
        .context("日报 JSON 格式有误")?;
    ensure!(day.version == 1, "无法读取版本为 {} 的日报", day.version);
    ensure!(
        day.sessions
            .iter()
            .all(|s| (1..=9999).contains(&s.start_time.year())
                && s.stage.len() <= 256
                && !s.stage.chars().any(char::is_control)
                && s.drops
                    .keys()
                    .all(|k| !k.is_empty() && k.len() <= 128 && !k.chars().any(char::is_control))),
        "日报包含无效关卡或物品编号"
    );
    Ok(day)
}

fn day_key(file: &Path) -> Option<NaiveDate> {
    let key = file.file_name()?.to_str()?.strip_suffix(".json")?;
    let day = NaiveDate::parse_from_str(key, "%Y-%m-%d").ok()?;
    (day.to_string() == key && key.len() == 10).then_some(day)
}

// A worker may publish a settlement while a Windows file is being imported.
// Never replace a damaged/unsupported file with an empty day, and append new
// sessions without changing the indices of open sessions.
fn update<T>(
    id: Uuid,
    date: NaiveDate,
    change: impl FnOnce(&mut Vec<Session>) -> Result<T>,
) -> Result<T> {
    let dir = directory(id);
    fs::create_dir_all(&dir)?;
    let lock = fs::OpenOptions::new()
        .write(true)
        .create(true)
        .truncate(false)
        .open(dir.join(".lock"))?;
    fs2::FileExt::lock_exclusive(&lock)?;
    let file = dir.join(format!("{date}.json"));
    let mut day = if file.try_exists()? {
        read(&file).with_context(|| format!("无法更新 {date} 的日报，已保留原文件"))?
    } else {
        Day {
            version: 1,
            sessions: vec![],
        }
    };
    let result = change(&mut day.sessions)?;
    write_json(&file, &day)?;
    Ok(result)
}

pub fn save(id: Uuid, date: NaiveDate, index: &mut Option<usize>, session: &Session) -> Result<()> {
    if session.empty() {
        return Ok(());
    }
    *index = Some(update(id, date, |rows| {
        if let Some(i) = *index {
            let current = rows
                .get_mut(i)
                .filter(|s| s.start_time == session.start_time && s.end_time.is_none())
                .context("日报记录已被更改，保留原文件")?;
            current.clone_from(session);
            Ok(i)
        } else {
            rows.push(session.clone());
            Ok(rows.len() - 1)
        }
    })?);
    Ok(())
}

/// Select only the files the user picked. Data already recorded locally wins
/// on a duplicate. Preserve the source game date even when switching servers.
pub fn import(id: Uuid, files: &[PathBuf]) -> Result<String> {
    let mut count = 0;
    let mut skipped = 0;
    let mut errors = Vec::new();
    for file in files {
        let result = (|| -> Result<()> {
            let date = day_key(file).context("文件名应为 YYYY-MM-DD.json")?;
            let incoming = read(file)?;
            if !incoming.sessions.is_empty() {
                update(id, date, |rows| {
                    let mut keys = rows
                        .iter()
                        .map(|s| (s.start_time, s.stage.clone()))
                        .collect::<std::collections::HashSet<_>>();
                    let mut added = 0;
                    for row in incoming.sessions {
                        if !row.empty() && keys.insert((row.start_time, row.stage.clone())) {
                            rows.push(row);
                            added += 1;
                        } else {
                            skipped += 1;
                        }
                    }
                    Ok(added)
                })
                .map(|n| count += n)?;
            }
            Ok(())
        })();
        if let Err(e) = result {
            errors.push(format!(
                "{} · {e:#}",
                file.file_name().unwrap_or_default().to_string_lossy()
            ));
        }
    }
    if errors.len() == files.len()
        && let Some(error) = errors.first()
    {
        anyhow::bail!("日报导入失败 · {error}");
    }
    let mut note = format!("已导入 {count} 条作战记录，跳过 {skipped} 条重复或空记录");
    if let Some(error) = errors.first() {
        note.push_str(&format!("。{} 个文件未导入 · {error}", errors.len()));
    }
    Ok(note)
}

#[cfg(test)]
mod tests;
