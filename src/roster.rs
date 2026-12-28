//! Windows' OperBoxData.json may include data unrelated to formation.
//! Keep only the fields used by MaaCore and a displayable sync time, in a
//! separate per-profile file. Recognition can continue updating OperBox.json.
use crate::{
    model::{Task, home, write_json},
    update::Runtime,
};
use anyhow::{Context, Result, ensure};
use chrono::{DateTime, FixedOffset};
use serde::{Deserialize, Serialize};
use serde_json::Value;
use std::{
    collections::HashSet,
    fs,
    path::{Path, PathBuf},
};
use uuid::Uuid;

pub fn path(profile: Uuid, imported: bool) -> PathBuf {
    home()
        .join("results")
        .join(profile.to_string())
        .join(if imported {
            "OperBoxData.json"
        } else {
            "OperBox.json"
        })
}

pub fn selected(profile: Uuid, params: &Value) -> PathBuf {
    path(profile, params["use_imported_roster"] == true)
}

pub fn needed(task: &Task) -> bool {
    task.kind == "Copilot"
        && task.params["formation"] == true
        && task.params["assist_operbox"] == true
}

pub fn require(profile: Uuid, params: &Value) -> Result<()> {
    ensure!(
        selected(profile, params).is_file(),
        "{}",
        if params["use_imported_roster"] == true {
            "请先为当前配置导入 Windows 干员名册，或切换至本机识别"
        } else {
            "请先运行干员识别，再使用干员名册预检"
        }
    );
    Ok(())
}

// Check before connecting. Only an earlier OperBox task in a live run can
// provide a missing recognition snapshot. It never creates the imported one.
pub fn preflight(profile: Uuid, tasks: &[Task], running: bool) -> Result<()> {
    let mut will_recognize = false;
    for task in tasks.iter().filter(|t| t.enabled) {
        if running && task.kind == "OperBox" {
            will_recognize = true;
        }
        if needed(task) && (!will_recognize || task.params["use_imported_roster"] == true) {
            require(profile, &task.params)?;
        }
    }
    Ok(())
}

#[derive(Deserialize, Serialize)]
pub struct Imported {
    source: String,
    #[serde(rename = "syncTime", skip_serializing_if = "Option::is_none")]
    sync_time: Option<DateTime<FixedOffset>>,
    own_opers: Vec<Operator>,
}

#[derive(Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
struct Operator {
    id: String,
    name: String,
    elite: u8,
    level: u8,
    own: bool,
    #[serde(default)]
    potential: u8,
    #[serde(default)]
    rarity: u8,
    #[serde(skip_serializing_if = "Option::is_none")]
    main_skill_level: Option<u8>,
    #[serde(skip_serializing_if = "Option::is_none")]
    skills: Option<Vec<Skill>>,
    #[serde(skip_serializing_if = "Option::is_none")]
    equips: Option<Vec<Equip>>,
}

#[derive(Deserialize, Serialize)]
struct Skill {
    id: String,
    level: u8,
}

#[derive(Deserialize, Serialize)]
struct Equip {
    id: String,
    #[serde(rename = "type", default)]
    branch: String,
    level: u8,
}

impl Imported {
    pub fn read(file: &Path, runtime: &Runtime) -> Result<Self> {
        let info = file.metadata().context("无法读取所选名册")?;
        ensure!(
            info.is_file() && info.len() <= 8 << 20,
            "请选择不超过 8 MB 的 OperBoxData.json"
        );
        let buf = fs::read(file)?;
        let roster: Self =
            serde_json::from_slice(buf.strip_prefix(b"\xef\xbb\xbf").unwrap_or(&buf))
                .context("请选择 Windows 版同步练度后的 OperBoxData.json")?;
        ensure!(
            roster.source == "yituliu" && (1..=4096).contains(&roster.own_opers.len()),
            "需要一图流同步后的 Windows 干员名册"
        );
        let data = runtime
            .layers()
            .into_iter()
            .rev()
            .find_map(|root| crate::data::read(root.join("resource/battle_data.json")));
        let known = data.as_ref().and_then(|d| d["chars"].as_object());
        let mut ids = HashSet::new();
        let mut detailed = false;
        let text =
            |s: &str| !s.trim().is_empty() && s.len() <= 160 && !s.chars().any(char::is_control);
        for op in &roster.own_opers {
            ensure!(
                op.own
                    && text(&op.id)
                    && op.id.starts_with("char_")
                    && text(&op.name)
                    && ids.insert(&op.id),
                "名册中有重复或无效的干员"
            );
            if let Some(known) = known {
                ensure!(
                    known.contains_key(&op.id),
                    "当前游戏资源未收录「{}」，请更新资源后再导入",
                    op.name
                );
            }
            ensure!(
                op.elite <= 2
                    && (1..=90).contains(&op.level)
                    && op.potential <= 6
                    && op.rarity <= 6
                    && op.main_skill_level.unwrap_or_default() <= 7,
                "「{}」的干员练度超出范围",
                op.name
            );
            if let Some(skills) = &op.skills
                && !skills.is_empty()
            {
                ensure!(
                    skills.len() <= 3
                        && skills.iter().all(|s| text(&s.id) && s.level <= 3)
                        && op.main_skill_level.is_some_and(|v| v > 0),
                    "「{}」的技能信息无效",
                    op.name
                );
                detailed = true;
            }
            if let Some(equips) = &op.equips {
                ensure!(
                    equips.len() <= 16
                        && equips.iter().all(|e| text(&e.id)
                            && e.level <= 3
                            && e.branch.len() <= 16
                            && !e.branch.chars().any(char::is_control)),
                    "「{}」的模组信息无效",
                    op.name
                );
            }
        }
        ensure!(detailed, "名册没有技能信息，请先在 Windows 版同步干员练度");
        Ok(roster)
    }

    pub fn save(&self, id: Uuid) -> Result<usize> {
        write_json(&path(id, true), self)?;
        Ok(self.own_opers.len())
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::model::{Profile, Task};
    use serde_json::json;

    fn fixture() -> Value {
        json!({"source":"yituliu", "syncTime":"2026-03-10T23:15:01.122+08:00", "token":"secret",
            "own_opers":[{"id":"char_002_amiya", "name":"阿米娅","elite":2,"level":80,"own":true,
              "potential":6,"rarity":5,"mainSkillLevel":7,"private":"secret",
              "skills":[{"id":"skchr_amiya_1","level":3,"ignored":"secret"}],
              "equips":[{"id":"uniequip_002_amiya","type":"X","level":2}]}]})
    }

    #[test]
    fn imports_only_formation_fields_and_preserves_both_sources() -> Result<()> {
        let profile = Profile::new("一");
        let other = Profile::new("二");
        let src = home().join("windows.json");
        let local = path(profile.id, false);
        write_json(&local, &json!({"recognition":true}))?;
        fs::write(&src, format!("\u{feff}{}", fixture()))?;
        let roster = Imported::read(&src, &Runtime::default())?;
        assert_eq!(roster.save(profile.id)?, 1);
        let copy = crate::data::read(path(profile.id, true)).unwrap();
        assert!(!copy.to_string().contains("secret"));
        assert_eq!(copy["own_opers"][0]["skills"][0]["level"], 3);
        assert_eq!(copy["own_opers"][0]["equips"][0]["type"], "X");
        assert_eq!(crate::data::read(&local).unwrap()["recognition"], true);
        assert!(!path(other.id, true).exists());
        let mut t = Task::new("Copilot");
        t.params = json!({"formation":true,"assist_operbox":true});
        assert_eq!(profile.params(&t)["operbox_data_path"], json!(local));
        t.params["use_imported_roster"] = json!(true);
        assert_eq!(
            profile.params(&t)["operbox_data_path"],
            json!(path(profile.id, true))
        );
        t.params["assist_operbox"] = json!(false);
        assert!(profile.params(&t).get("operbox_data_path").is_none());
        Ok(())
    }

    #[test]
    fn only_an_earlier_live_recognition_can_provide_a_missing_local_roster() {
        let profile = Uuid::new_v4();
        let mut battle = Task::new("Copilot");
        battle.params = json!({"formation":true,"assist_operbox":true});
        let mut scan = Task::new("OperBox");
        let can_start = |scan: &Task, battle: &Task, live| {
            preflight(profile, &[scan.clone(), battle.clone()], live).is_ok()
        };
        assert!(can_start(&scan, &battle, true));
        assert!(!can_start(&scan, &battle, false));
        assert!(!can_start(&battle, &scan, true));
        scan.enabled = false;
        assert!(!can_start(&scan, &battle, true));
        scan.enabled = true;
        battle.params["use_imported_roster"] = json!(true);
        assert!(!can_start(&scan, &battle, true));
        battle.params["formation"] = json!(false);
        assert!(can_start(&scan, &battle, true));
    }

    #[test]
    fn rejects_partial_unowned_duplicate_and_out_of_range_entries() -> Result<()> {
        let src = home().join("data.json");
        for (pointer, value) in [
            ("/source", json!("local")),
            ("/own_opers", json!([])),
            ("/own_opers/0/skills", json!(null)),
            ("/own_opers/0/skills/0/level", json!(4)),
            ("/own_opers/0/mainSkillLevel", json!(8)),
            ("/own_opers/0/own", json!(false)),
            ("/own_opers/0/level", json!(91)),
            ("/own_opers/0/elite", json!(3)),
            ("/own_opers/0/equips/0/level", json!(-1)),
            ("/own_opers/0/id", json!("")),
            (
                "/own_opers",
                json!([fixture()["own_opers"][0], fixture()["own_opers"][0]]),
            ),
        ] {
            let mut data = fixture();
            *data.pointer_mut(pointer).unwrap() = value;
            write_json(&src, &data)?;
            assert!(
                Imported::read(&src, &Runtime::default()).is_err(),
                "{pointer}"
            );
        }
        Ok(())
    }
}
