//! Game data is versioned separately from the user's per-profile results.
use crate::{
    model::{Task, home, write_json},
    update::Runtime,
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
    pub maps: std::sync::Arc<crate::copilot::Maps>,
    pub(crate) version: Runtime,
    pub items: BTreeMap<String, String>,
    pub materials: std::collections::BTreeSet<String>,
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
        self.materials.clear();
        self.choices = crate::choices::Choices::load(&roots);
        for r in &roots {
            if let Some(Value::Object(items)) = read(r.join("resource/item_index.json")) {
                for (id, info) in items {
                    if info["classifyType"] == "MATERIAL" {
                        self.materials.insert(id.clone());
                    } else {
                        self.materials.remove(&id);
                    }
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
        let mut maps = crate::copilot::Maps::from_overview(&overview);
        for oper in &self.choices.operators {
            maps.register_character(&oper.id, &oper.name, oper.rarity);
        }
        self.maps = std::sync::Arc::new(maps);
    }
    pub fn calendar(&self, client: &str) -> crate::calendar::Calendar<'_> {
        crate::calendar::Calendar::new(&self.events, client, Utc::now())
    }
}

/// Game days start at 04:00 server time. The EN client uses a fixed UTC−7 offset.
pub fn game_day(now: chrono::DateTime<Utc>, client: &str) -> chrono::NaiveDate {
    (server_time(now, client) - chrono::Duration::hours(4)).date()
}
pub fn server_time(now: chrono::DateTime<Utc>, client: &str) -> chrono::NaiveDateTime {
    let offset = match client {
        "YoStarEN" => -7,
        "YoStarJP" | "YoStarKR" => 9,
        _ => 8,
    };
    (now + chrono::Duration::hours(offset)).naive_utc()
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
                // Both generated chains belong to the same queue node.
                tasks.push(Task {
                    id: task.id,
                    ..Task::new(kind)
                });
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
