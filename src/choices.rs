//! Names and choices are read from the same versioned resources used by MaaCore.
use crate::{data::read, editor::values, update::Runtime};
use anyhow::{Context, Result, ensure};
use chrono::{Local, NaiveTime};
use serde_json::Value;
use std::{
    collections::BTreeMap,
    path::{Path, PathBuf},
};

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
pub struct Shift {
    pub key: String,
    pub title: String,
    pub plans: Vec<Plan>,
}
pub struct Plan {
    pub name: String,
    pub periods: Vec<(NaiveTime, NaiveTime)>,
}
impl Plan {
    pub fn covers(&self, at: NaiveTime) -> bool {
        use chrono::Timelike;
        let at = at.with_second(0).unwrap().with_nanosecond(0).unwrap();
        self.periods.iter().any(|(a, b)| {
            if a <= b {
                *a <= at && at <= *b
            } else {
                at >= *a || at <= *b
            }
        })
    }
    pub fn label(&self) -> String {
        let mut v = self.name.clone();
        for (start, end) in &self.periods {
            v.push_str(&format!(
                "  {}–{}",
                start.format("%H:%M"),
                end.format("%H:%M")
            ));
        }
        v
    }
}
fn time(v: &Value) -> Option<NaiveTime> {
    let s = v.as_str()?;
    if s == "24:00" {
        return NaiveTime::from_hms_opt(23, 59, 59);
    }
    NaiveTime::parse_from_str(s, "%H:%M")
        .or_else(|_| NaiveTime::parse_from_str(s, "%H:%M:%S"))
        .ok()
}
impl Shift {
    pub fn read(path: &Path, key: String) -> Option<Self> {
        let doc = read(path)?;
        let title = doc["title"]
            .as_str()
            .unwrap_or(path.file_stem()?.to_str()?)
            .to_owned();
        let mut plans = vec![];
        for (i, plan) in doc["plans"].as_array()?.iter().enumerate() {
            let periods = values(&plan["period"])
                .iter()
                .filter_map(|v| Some((time(&v[0])?, time(&v[1])?)))
                .collect();
            let name = plan["name"]
                .as_str()
                .map(str::to_owned)
                .unwrap_or_else(|| format!("第 {} 班", i + 1));
            plans.push(Plan { name, periods });
        }
        (!plans.is_empty()).then_some(Self { key, title, plans })
    }
}
pub fn shift_path(rt: &Runtime, s: &str) -> Result<PathBuf> {
    if let Some(name) = s.strip_prefix("builtin://") {
        ensure!(
            Path::new(name).file_name().and_then(|x| x.to_str()) == Some(name)
                && name.ends_with(".json"),
            "排班表名称无效"
        );
        return rt
            .layers()
            .into_iter()
            .rev()
            .map(|p| p.join("resource/custom_infrast").join(name))
            .find(|p| p.is_file())
            .context("当前资源版本未提供此排班表，请重新选择");
    }
    Ok(PathBuf::from(s))
}
pub fn shift_key(p: &Value) -> String {
    format!(
        "{}#{}",
        p["filename"].as_str().unwrap_or_default(),
        p["plan_index"].as_u64().unwrap_or(0)
    )
}
pub fn resolve_shift(rt: &Runtime, p: &mut Value, verify: bool) -> Result<u64> {
    let path = shift_path(rt, p["filename"].as_str().context("未选择排班表")?)?;
    let shift = Shift::read(&path, String::new()).context("无法读取排班表或缺少方案")?;
    if p["plan_by_time"] == true && !verify {
        let now = Local::now().time();
        let n = shift
            .plans
            .iter()
            .position(|s| s.covers(now))
            .context("当前时间不在排班表的任一时段内")?;
        p["plan_index"] = serde_json::json!(n);
    }
    ensure!(
        p["plan_index"].as_u64().unwrap_or(0) < shift.plans.len() as u64,
        "排班方案不存在，请重新选择"
    );
    p["filename"] = serde_json::json!(path);
    Ok(shift.plans.len() as u64)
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
