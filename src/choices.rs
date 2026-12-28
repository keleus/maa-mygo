//! Names and choices are read from the same versioned resources used by MaaCore.
mod shift;
use crate::{data::read, editor::values};
use anyhow::{Result, ensure};
use serde_json::Value;
#[cfg(test)]
pub use shift::shift_path;
pub use shift::{
    Shift, ShiftDraft, ShiftTime, is_shift_copy, resolve_shift, save_shift_selection, shift_key,
};
use std::{collections::BTreeMap, path::PathBuf};

#[derive(Default)]
pub struct Choices {
    pub operators: Vec<Operator>,
    pub tags: Vec<String>,
    pub folds: Vec<String>,
    pub paradigms: Vec<String>,
    pub shifts: Vec<Shift>,
    pub recruitment: BTreeMap<String, Value>,
}
pub struct Operator {
    pub id: String,
    pub name: String,
    pub role: &'static str,
    pub class: &'static str,
    pub rarity: u64,
    pub search: String,
}
pub fn profession(s: &str) -> Option<(&'static str, &'static str)> {
    Some(match s {
        "PIONEER" => ("Pioneer", "先锋"),
        "WARRIOR" => ("Warrior", "近卫"),
        "TANK" => ("Tank", "重装"),
        "SNIPER" => ("Sniper", "狙击"),
        "CASTER" => ("Caster", "术师"),
        "MEDIC" => ("Medic", "医疗"),
        "SUPPORT" => ("Support", "辅助"),
        "SPECIAL" => ("Special", "特种"),
        _ => return None,
    })
}
impl Choices {
    pub fn load(roots: &[PathBuf]) -> Self {
        let resource = |name: &str| {
            roots
                .iter()
                .rev()
                .find_map(|r| read(r.join("resource").join(name)))
                .unwrap_or_default()
        };
        let recruitment = resource("recruitment.json");
        let tags = recruitment["tags"]
            .as_object()
            .map(|a| a.keys().cloned().collect())
            .unwrap_or_default();
        let mut recruitment = BTreeMap::from([("Official".to_string(), recruitment)]);
        for client in ["YoStarEN", "YoStarJP", "YoStarKR", "txwy"] {
            let pool = resource(&format!("global/{client}/resource/recruitment.json"));
            if pool["operators"].is_array() {
                recruitment.insert(client.into(), pool);
            }
        }
        let mut operators = vec![];
        if let Some(chars) = resource("battle_data.json")["chars"].as_object() {
            for (id, c) in chars {
                if !id.starts_with("char_") {
                    continue;
                }
                let Some((role, class)) = c["profession"].as_str().and_then(profession) else {
                    continue;
                };
                let Some(name) = c["name"].as_str() else {
                    continue;
                };
                let mut search = format!("{class} {id}");
                for field in ["name", "name_en", "name_jp", "name_kr", "name_tw"] {
                    search.push(' ');
                    search.push_str(c[field].as_str().unwrap_or(""));
                }
                operators.push(Operator {
                    id: id.clone(),
                    name: name.into(),
                    role,
                    class,
                    rarity: c["rarity"].as_u64().unwrap_or(0),
                    search: search.to_lowercase(),
                });
            }
        }
        operators.sort_by_key(|o| (std::cmp::Reverse(o.rarity), o.name.clone(), o.role));
        operators.dedup_by(|a, b| a.name == b.name && a.role == b.role);
        let fold = resource("roguelike/Sami/foldartal.json");
        let folds = values(&fold["foldartal"])
            .iter()
            .flat_map(|g| values(&g["foldartal"]))
            .filter_map(|x| x["name"].as_str().map(str::to_owned))
            .collect();
        let collapse = resource("roguelike/Sami/collapsal_paradigms.json");
        let paradigms = values(&collapse["collapsal_paradigms"])
            .iter()
            .flat_map(|v| [&v["level_1"], &v["level_2"]])
            .filter_map(|v| v.as_str().map(str::to_owned))
            .collect();
        let mut shifts = BTreeMap::new();
        for root in roots {
            if let Ok(dir) = root.join("resource/custom_infrast").read_dir() {
                for f in dir.flatten() {
                    let key = format!("builtin://{}", f.file_name().to_string_lossy());
                    if let Some(shift) = Shift::read(&f.path(), key.clone()) {
                        shifts.insert(key, shift);
                    }
                }
            }
        }
        Self {
            operators,
            tags,
            folds,
            paradigms,
            shifts: shifts.into_values().collect(),
            recruitment,
        }
    }
    pub fn check_role(&self, p: &Value, key: &str, name: &str) -> Result<()> {
        if !matches!(key, "core_char_list" | "collectible_mode_core_char_list") {
            return Ok(());
        }
        let role = |name: &str| {
            self.operators
                .iter()
                .find(|o| o.name == name)
                .map(|o| o.role)
        };
        if let Some(r) = role(name) {
            let names = values(&p[key])
                .iter()
                .filter_map(|v| v["name"].as_str())
                .chain(
                    (key == "core_char_list")
                        .then(|| p["core_char"].as_str())
                        .flatten(),
                );
            ensure!(
                !names.into_iter().any(|n| role(n) == Some(r)),
                "开局干员需要选择不同职业"
            );
        }
        Ok(())
    }
}

pub struct Combination {
    pub stars: u64,
    pub tags: String,
    pub names: String,
}
/// Preview combinations of up to three tags at nine hours. Robot/Starter tags use a short duration.
pub fn calculate(pool: &Value, selected: &[String]) -> Vec<Combination> {
    let mut rows = vec![];
    for bits in 1u32..(1u32 << selected.len().min(5)) {
        if bits.count_ones() > 3 {
            continue;
        }
        let group: Vec<_> = selected
            .iter()
            .take(5)
            .enumerate()
            .filter(|(i, _)| bits & (1 << i) != 0)
            .map(|(_, s)| s.as_str())
            .collect();
        let mut names = vec![];
        let mut stars = 6;
        for op in values(&pool["operators"]) {
            let Some(name) = op["name"].as_str() else {
                continue;
            };
            let rarity = op["rarity"].as_u64().unwrap_or(0);
            if rarity == 6 && !group.contains(&"高级资深干员") {
                continue;
            }
            if rarity < 3 && !group.contains(&"支援机械") && !group.contains(&"新手") {
                continue;
            }
            if group
                .iter()
                .all(|&tag| values(&op["tags"]).iter().any(|x| x == tag))
            {
                stars = stars.min(rarity);
                names.push(name);
            }
        }
        if !names.is_empty() {
            let length = names.len();
            let mut describe = names.into_iter().take(7).collect::<Vec<_>>().join("、");
            if length > 7 {
                describe.push_str(&format!(" 等 {length} 名"));
            }
            rows.push(Combination {
                stars,
                tags: group.join(" + "),
                names: describe,
            });
        }
    }
    rows.sort_by_key(|x| std::cmp::Reverse(x.stars));
    rows
}
