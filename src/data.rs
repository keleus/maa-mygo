//! Game data is versioned separately from the user's per-profile results.
use crate::{
    model::{Task, home, write_json},
    update::{self, Runtime},
};
use anyhow::{Context, Result, ensure};
use chrono::Utc;
use serde_json::{Value, json};
use std::{
    collections::BTreeMap,
    fs,
    path::{Path, PathBuf},
};

#[derive(Default)]
pub struct Index {
    pub choices: crate::choices::Choices,
    pub(crate) version: Runtime,
    pub items: BTreeMap<String, String>,
    pub(crate) events: Value,
    pub(crate) main: Vec<crate::stages::Stage>,
}
pub fn read(path: impl AsRef<Path>) -> Option<Value> {
    let file = fs::File::open(path).ok()?;
    if file.metadata().ok()?.len() > 32 << 20 {
        return None;
    }
    serde_json::from_reader(file).ok()
}
// The core sends the generated Copilot file's path, not the contents.
// Keep each profile's last successful result when the cache is replaced.
pub fn store_video(cache: &Path, results: &Path, details: &Value) -> Result<()> {
    let filename = details["filename"]
        .as_str()
        .context("录像结果缺少文件路径")?;
    let file = Path::new(filename)
        .canonicalize()
        .context("找不到录像生成的作业")?;
    ensure!(
        file.parent() == Some(cache.canonicalize()?.as_path())
            && file.extension().is_some_and(|s| s == "json"),
        "录像作业不在核心输出目录中"
    );
    let data = read(&file).context("无法读取录像作业")?;
    ensure!(
        data["stage_name"]
            .as_str()
            .is_some_and(|s| !s.trim().is_empty())
            && data["actions"].is_array(),
        "录像作业没有有效关卡或操作列表"
    );
    write_json(&results.join("VideoRecognition.json"), &data)
}

impl Index {
    pub fn reload(&mut self, rt: &Runtime) {
        if rt == &self.version {
            return;
        }
        self.version = rt.clone();
        let roots = rt.layers();
        self.events = crate::calendar::events(rt);
        self.items.clear();
        self.choices = crate::choices::Choices::load(&roots);
        for r in &roots {
            if let Some(Value::Object(items)) = read(r.join("resource/item_index.json")) {
                for (id, info) in items {
                    if let Some(name) = info["name"].as_str() {
                        self.items.insert(id, name.into());
                    }
                }
            }
        }
        let stages = roots
            .iter()
            .rev()
            .find_map(|r| read(r.join("resource/stages.json")))
            .unwrap_or_default();
        let overview = roots
            .iter()
            .rev()
            .find_map(|r| read(r.join("resource/Arknights-Tile-Pos/overview.json")))
            .unwrap_or_default();
        self.main = crate::stages::main_stages(&stages, &overview, &self.items);
    }
    pub fn calendar(&self, client: &str) -> crate::calendar::Calendar<'_> {
        crate::calendar::Calendar::new(&self.events, client, Utc::now())
    }
}

fn id(s: &str) -> Result<u32> {
    let n = s.parse::<u32>().context("作业编号应为正整数")?;
    ensure!(n > 0, "作业编号应为正整数");
    Ok(n)
}
fn download(n: u32) -> Result<PathBuf> {
    let file = home().join("copilot").join(format!("{n}.json"));
    if file.is_file() {
        return Ok(file);
    }
    let r = update::remote(&format!("https://prts.maa.plus/copilot/get/{n}"))?;
    let script: Value = serde_json::from_str(r["data"]["content"].as_str().context("未找到作业")?)?;
    ensure!(
        script["stage_name"].is_string() || script["stages"].is_array(),
        "作业格式错误"
    );
    write_json(&file, &script)?;
    Ok(file)
}
/// Convert a task copy so that cached paths never overwrite the user's URI.
pub fn resolve(t: &mut Task) -> Result<()> {
    if !matches!(t.kind.as_str(), "Copilot" | "ParadoxCopilot" | "SSSCopilot") {
        return Ok(());
    }
    let key = crate::editor::script_key(&t.kind);
    if let Some(items) = t.params[key].as_array() {
        ensure!(items.len() <= 200, "作业数量超过 200 项");
        let mut entries = vec![];
        for item in items {
            let filename = crate::editor::script_item(item).context("作业缺少路径")?;
            let mut single = Task::new(&t.kind);
            single.params["filename"] = json!(crate::editor::script(filename));
            resolve(&mut single)?;
            let mut options = item.as_object().cloned().unwrap_or_default();
            options.remove("filename");
            if let Some(set) = single.params[key].as_array() {
                for entry in set {
                    let mut entry = entry.clone();
                    entry
                        .as_object_mut()
                        .context("作业集格式错误")?
                        .extend(options.clone());
                    entries.push(entry);
                }
            } else {
                if t.kind == "ParadoxCopilot" && !options.contains_key("id") {
                    let n = filename
                        .strip_prefix("maa://")
                        .and_then(|s| s.parse::<i64>().ok())
                        .unwrap_or(-1);
                    options.insert("id".into(), json!(n));
                }
                options.insert("filename".into(), single.params["filename"].clone());
                entries.push(Value::Object(options));
            }
            ensure!(entries.len() <= 200, "展开作业集后超过 200 项");
        }
        t.params[key] = json!(entries);
        return Ok(());
    }
    let Some(code) = t.params["filename"]
        .as_str()
        .and_then(|s| s.strip_prefix("maa://"))
    else {
        return Ok(());
    };
    if let Some(code) = code.strip_prefix('s') {
        ensure!(t.kind != "SSSCopilot", "保全派驻需要单个作业");
        let n = id(code.trim_start_matches('/'))?;
        let file = home().join("copilot").join(format!("s{n}.json"));
        let ids = if let Some(ids) = read(&file) {
            ids
        } else {
            let r = update::remote(&format!("https://prts.maa.plus/set/get?id={n}"))?;
            r["data"]["copilot_ids"].clone()
        };
        let list = ids.as_array().context("未找到作业集")?;
        ensure!(
            !list.is_empty() && list.len() <= 200,
            "作业集为空或超过 200 项"
        );
        let mut entries = vec![];
        for value in list {
            let n = id(&value.to_string())?;
            let path = download(n)?;
            entries.push(json!({"id":n,"filename":path}));
        }
        write_json(&file, &ids)?;
        t.params.as_object_mut().unwrap().remove("filename");
        t.params[if t.kind == "Copilot" {
            "copilot_list"
        } else {
            "list"
        }] = json!(entries);
    } else {
        t.params["filename"] = json!(download(id(code)?)?);
    }
    Ok(())
}

/// Game days start at 04:00 server time. The EN client uses a fixed UTC−7 offset.
pub fn game_day(now: chrono::DateTime<Utc>, client: &str) -> chrono::NaiveDate {
    let offset = match client {
        "YoStarEN" => -7,
        "YoStarJP" | "YoStarKR" => 9,
        _ => 8,
    };
    (now + chrono::Duration::hours(offset - 4)).date_naive()
}
pub fn due(
    now: chrono::DateTime<Utc>,
    last: Option<chrono::DateTime<Utc>>,
    client: &str,
    interval: &str,
) -> bool {
    use chrono::Datelike;
    let Some(last) = last else {
        return true;
    };
    let today = game_day(now, client);
    let saved = game_day(last, client);
    match interval {
        "daily" => today > saved,
        "weekly" => today.iso_week() != saved.iso_week(),
        _ => true,
    }
}
pub fn expand(profile: &crate::model::Profile, verify: bool) -> Vec<Task> {
    let mut tasks = vec![];
    for task in profile.tasks.iter().filter(|t| t.enabled) {
        if task.kind != "UserDataUpdate" {
            tasks.push(task.clone());
            continue;
        }
        let dir = home().join("results").join(profile.id.to_string());
        for (key, kind) in [("operators", "OperBox"), ("depot", "Depot")] {
            if task.params[key] != true {
                continue;
            }
            let marker = if kind == "Depot" {
                read(dir.join("DepotSync.json"))
                    .and_then(|s| s.as_str()?.parse::<chrono::DateTime<Utc>>().ok())
            } else {
                None
            };
            let last = marker.or_else(|| {
                fs::metadata(dir.join(format!("{kind}.json")))
                    .and_then(|m| m.modified())
                    .ok()
                    .map(Into::into)
            });
            if verify
                || due(
                    Utc::now(),
                    last,
                    &profile.device.client,
                    task.params["interval"].as_str().unwrap_or("daily"),
                )
            {
                tasks.push(Task::new(kind));
            }
        }
    }
    tasks
}

/// Per-profile and per-server visit/credit-assist dates. Write only after a successful Mall chain.
pub struct MallDay {
    path: PathBuf,
    day: String,
    pub done: Value,
}
impl MallDay {
    pub fn load(profile: &crate::model::Profile) -> Self {
        let client = &profile.device.client;
        let path = home()
            .join("results")
            .join(profile.id.to_string())
            .join(format!("Mall-{client}.json"));
        let day = game_day(Utc::now(), client).to_string();
        let done = read(&path)
            .filter(Value::is_object)
            .unwrap_or_else(|| json!({}));
        Self { path, day, done }
    }
    pub fn prepare(&self, task: &Task) -> Task {
        let mut t = task.clone();
        for key in ["visit_friends", "credit_fight"] {
            if t.params[format!("{key}_once")] == true && self.done[key] == self.day {
                t.params[key] = json!(false);
            }
        }
        t
    }
    pub fn complete(mut self, task: &Task) -> Result<()> {
        for key in ["visit_friends", "credit_fight"] {
            if task.params[key].as_bool().unwrap_or(key == "visit_friends") {
                self.done[key] = json!(self.day);
            }
        }
        write_json(&self.path, &self.done)
    }
}

/// Keep the live estimate separate from the scanned-at marker used by periodic sync.
pub fn inventory_delta(stock: &mut Value, drops: &Value) -> Result<bool> {
    let mut changed = false;
    let map = stock.as_object_mut().context("库存数据不可用")?;
    for entry in crate::editor::values(drops) {
        let Some(id) = entry["itemId"].as_str().filter(|s| !s.is_empty()) else {
            continue;
        };
        let Some(n) = entry["quantity"].as_u64().filter(|n| *n > 0) else {
            continue;
        };
        let old = map
            .get(id)
            .map_or(Ok(0), |v| v.as_u64().context("库存数量异常"))?;
        map.insert(
            id.to_owned(),
            json!(old.checked_add(n).context("库存数量超出范围")?),
        );
        changed = true;
    }
    Ok(changed)
}
pub fn inventory(folder: &Path) -> Result<Value> {
    read(folder.join("Depot.json"))
        .filter(|v| v.as_object().is_some_and(|m| !m.is_empty()))
        .context("本配置没有库存快照，请先运行仓库识别或在库存保持中开启重新识别")
}
pub fn to_deficit(task: &Task, inventory: &Value) -> Result<Option<Task>> {
    ensure!(inventory.is_object(), "库存数据格式错误");
    let mut t = task.clone();
    let drops = t.params["drops"]
        .as_object_mut()
        .context("请设置目标库存")?;
    for (id, target) in drops.iter_mut() {
        let current = inventory
            .get(id)
            .map_or(Ok(0), |v| v.as_u64().context("库存数量异常"))?;
        let n = target.as_u64().context("库存目标应为正整数")?;
        *target = json!(n.saturating_sub(current));
    }
    drops.retain(|_, v| v != 0);
    Ok((!drops.is_empty()).then_some(t))
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn video_result_is_isolated_and_a_bad_export_keeps_the_snapshot() {
        let tmp = tempfile::tempdir().unwrap();
        let cache = tmp.path().join("cache/CombatRecord");
        let result = tmp.path().join("results").join("profile");
        let output = cache.join("MaaAI_demo.json");
        let sample =
            json!({"stage_name":"1-7","opers":[{"name":"芬"}],"actions":[{"type":"Deploy"}]});
        let info = json!({"filename":output});
        write_json(&output, &sample).unwrap();
        store_video(&cache, &result, &info).unwrap();
        let saved = result.join("VideoRecognition.json");
        assert_eq!(read(&saved), Some(sample.clone()));
        write_json(&output, &json!({})).unwrap();
        assert!(store_video(&cache, &result, &info).is_err());
        assert!(store_video(&cache, &result, &json!({"filename":saved})).is_err());
        assert_eq!(read(&saved), Some(sample));
    }

    #[test]
    fn mall_visit_and_support_have_independent_daily_markers() {
        let tmp = tempfile::tempdir().unwrap();
        let path = tmp.path().join("day.json");
        let day = |s: &str| MallDay {
            path: path.clone(),
            day: s.into(),
            done: read(&path).unwrap_or_else(|| json!({})),
        };
        let mut t = Task::new("Mall");
        t.params["visit_friends_once"] = json!(true);
        t.params["credit_fight_once"] = json!(true);
        let first = day("2026-12-26");
        assert_eq!(first.prepare(&t).params["visit_friends"], true);
        assert!(!path.exists());
        first.complete(&t).unwrap();
        t.params["credit_fight"] = json!(true);
        let second = day("2026-12-26").prepare(&t);
        assert_eq!(second.params["visit_friends"], false);
        assert_eq!(second.params["credit_fight"], true);
        day("2026-12-26").complete(&second).unwrap();
        assert_eq!(day("2026-12-26").prepare(&t).params["credit_fight"], false);
        let next = day("2026-12-27").prepare(&t);
        assert_eq!(next.params["visit_friends"], true);
        assert_eq!(next.params["credit_fight"], true);
    }
}
