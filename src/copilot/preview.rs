use super::{
    Entry, Kind,
    source::{self, clip},
};
use crate::{data::read, editor::values, update::Runtime};
use anyhow::Result;
use serde_json::Value;
use std::{
    collections::{BTreeMap, HashMap},
    fs,
    path::{Path, PathBuf},
};

#[derive(Default)]
pub struct Maps {
    names: HashMap<String, usize>,
    maps: Vec<(String, String)>,
    characters: HashMap<String, String>,
    pub(super) skills: HashMap<String, u64>,
}

fn text(v: &Value) -> &str {
    v.as_str().unwrap_or_default().trim()
}

impl Maps {
    pub fn load(runtime: &Runtime) -> Self {
        let mut maps = runtime
            .layers()
            .iter()
            .rev()
            .find_map(|r| read(r.join("resource/Arknights-Tile-Pos/overview.json")))
            .map(|v| Self::from_overview(&v))
            .unwrap_or_default();
        if let Some(data) = runtime
            .layers()
            .iter()
            .rev()
            .find_map(|r| read(r.join("resource/battle_data.json")))
        {
            for (id, op) in data["chars"].as_object().into_iter().flatten() {
                if id.starts_with("char_")
                    && let (Some(name), Some(rarity)) = (op["name"].as_str(), op["rarity"].as_u64())
                {
                    maps.register_character(id, name, rarity);
                }
            }
        }
        maps
    }

    pub fn register_character(&mut self, id: &str, name: &str, rarity: u64) {
        self.register_operator(name, rarity);
        if let Some(code) = id.splitn(3, '_').nth(2) {
            self.characters.insert(code.to_owned(), name.to_owned());
        }
    }

    // MaaCore locates each Paradox operator by its codename, e.g. the
    // "12fce" in mem_12fce_1 and char_009_12fce. Show the actual name.
    fn paradox_name(&self, stage: &str) -> Option<&str> {
        let (code, _) = stage.strip_prefix("mem_")?.rsplit_once('_')?;
        self.characters.get(code).map(String::as_str)
    }
    pub fn from_overview(data: &Value) -> Self {
        let mut result = Self::default();
        for map in data.as_object().into_iter().flat_map(|v| v.values()) {
            let i = result.maps.len();
            let (id, code) = (text(&map["stageId"]), text(&map["code"]));
            if id.is_empty() || code.is_empty() {
                continue;
            }
            result.maps.push((id.into(), code.into()));
            for key in [id, code, text(&map["levelId"]), text(&map["name"])] {
                if !key.is_empty() {
                    result.names.entry(key.into()).or_insert(i);
                }
            }
        }
        result
    }

    fn lookup(&self, name: &str) -> Option<&(String, String)> {
        self.names.get(name).map(|&i| &self.maps[i])
    }
    pub(super) fn stage_id(&self, name: &str) -> Option<&str> {
        self.lookup(name).map(|m| m.0.trim_end_matches("#f#"))
    }

    pub fn describe(&self, data: &Value, filename: String) -> Entry {
        let stage = text(&data["stage_name"]);
        let map = self.lookup(stage);
        let id = map.map_or(stage, |m| &m.0);
        let kind = if data["type"] == "SSS" || data["stages"].is_array() {
            Kind::Sss
        } else if id.starts_with("mem_") || stage.starts_with("obt/memory/") {
            Kind::Paradox
        } else {
            Kind::Normal
        };
        let code = match kind {
            Kind::Sss => stage,
            Kind::Paradox => self
                .paradox_name(id)
                .unwrap_or_else(|| map.map_or(stage, |m| &m.1)),
            Kind::Normal => map.map_or(stage, |m| &m.1),
        };
        let title = text(&data["doc"]["title"]);
        Entry::new(
            filename,
            clip(code, 96),
            clip(if title.is_empty() { stage } else { title }, 160),
            kind,
        )
    }
}

pub struct Preview {
    pub entry: Entry,
    pub map: String,
    pub details: String,
    pub actions: usize,
    pub operators: Vec<(String, String)>,
    pub info: Vec<(&'static str, String)>,
    pub preferences: Vec<(&'static str, String)>,
    pub video: Option<String>,
    pub warnings: Vec<String>,
    pub corrections: Vec<String>,
}

fn operator(v: &Value) -> String {
    let mut parts = Vec::new();
    let req = &v["requirements"];
    if let Some(n) = v["skill"].as_u64().filter(|n| *n > 0) {
        parts.push(format!("{n} 技能"));
    }
    if let Some(n) = req["elite"].as_u64().filter(|n| *n > 0) {
        parts.push(format!("精 {n}"));
    }
    if let Some(n) = req["level"].as_u64().filter(|n| *n > 0) {
        parts.push(format!("{n} 级"));
    }
    if let Some(n) = req["skill_level"].as_u64().filter(|n| *n > 0) {
        parts.push(if n > 7 {
            format!("专 {}", n - 7)
        } else {
            format!("技能等级 {n}")
        });
    }
    if let Some(label) = req["module"]
        .as_u64()
        .and_then(|n| ["无模组", "模组 χ", "模组 γ", "模组 α", "模组 Δ", "模组 β"].get(n as usize))
    {
        parts.push((*label).to_owned());
    }
    if let Some(n) = req["potentiality"].as_u64().filter(|n| *n > 1) {
        parts.push(format!("潜能 {n}"));
    }
    parts.join(" · ")
}

fn profession(name: &str) -> &str {
    match name.to_ascii_lowercase().as_str() {
        "warrior" | "guard" => "近卫",
        "pioneer" | "vanguard" => "先锋",
        "medic" => "医疗",
        "tank" | "defender" | "坦克" => "重装",
        "sniper" => "狙击",
        "caster" | "术士" | "法师" => "术师",
        "support" | "supporter" | "支援" => "辅助",
        "special" | "specialist" => "特种",
        "drone" | "summon" | "无人机" => "召唤物",
        _ => name,
    }
}

// Construct known Bilibili URLs from IDs. Never open an arbitrary link
// embedded by a script author.
fn video_id(details: &str) -> Option<String> {
    fn with_page(id: String, tail: &str) -> String {
        let Some(page) = tail.trim_start_matches('/').strip_prefix("?p=") else {
            return id;
        };
        let page: String = page
            .chars()
            .take_while(char::is_ascii_digit)
            .take(6)
            .collect();
        if page.is_empty() {
            id
        } else {
            format!("{id}/?p={page}")
        }
    }
    for (i, c) in details.char_indices() {
        if !matches!(c, 'B' | 'b' | 'A' | 'a') {
            continue;
        }
        let tail = &details[i..];
        let Some(prefix) = tail.get(..2) else {
            continue;
        };
        let rest = &tail[2..];
        if prefix.eq_ignore_ascii_case("bv")
            && let Some(id) = rest.get(..10)
            && id.bytes().all(|b| b.is_ascii_alphanumeric())
        {
            return Some(with_page(format!("BV{id}"), &rest[10..]));
        }
        if prefix.eq_ignore_ascii_case("av") {
            let id: String = rest
                .chars()
                .take_while(char::is_ascii_digit)
                .take(18)
                .collect();
            if !id.is_empty() {
                return Some(with_page(format!("av{id}"), &rest[id.len()..]));
            }
        }
    }
    None
}

impl Preview {
    pub fn read(rt: &Runtime, maps: &Maps, name: &str) -> Result<Self> {
        let path = source::path(rt, name)?;
        let mut data = source::read_file(&path)?;
        let notes = maps.normalize(&mut data);
        let mut view = Self::from_data(rt, maps, name, &data);
        view.corrections = notes;
        Ok(view)
    }

    pub(super) fn from_data(rt: &Runtime, maps: &Maps, name: &str, data: &Value) -> Self {
        let entry = maps.describe(data, name.into());
        let details = clip(text(&data["doc"]["details"]), 12_000);
        let mut operators = Vec::new();
        for oper in values(&data["opers"]).iter().take(100) {
            operators.push((clip(text(&oper["name"]), 48), operator(oper)));
        }
        for group in values(&data["groups"]).iter().take(100) {
            let choices = values(&group["opers"])
                .iter()
                .take(100)
                .map(|oper| {
                    let name = clip(text(&oper["name"]), 48);
                    let req = operator(oper);
                    if req.is_empty() {
                        name
                    } else {
                        format!("{name}（{req}）")
                    }
                })
                .collect::<Vec<_>>()
                .join(" / ");
            operators.push((
                format!("{} · 任选一", clip(text(&group["name"]), 48)),
                choices,
            ));
        }
        let mut info = Vec::new();
        let mut preferences = Vec::new();
        let mut warnings = Vec::new();
        let mut actions = values(&data["actions"]).len();
        let stages = values(&data["stages"]);
        let mut map = text(&data["stage_name"]);
        if entry.kind == Kind::Sss {
            if let Some(first) = stages.first() {
                map = text(&first["stage_name"]);
            }
            for (k, label) in [("buff", "导能元件"), ("strategy", "优选策略")] {
                if !text(&data[k]).is_empty() {
                    info.push((label, clip(text(&data[k]), 120)));
                }
            }
            let equipment = values(&data["equipment"])
                .chunks(4)
                .map(|row| row.iter().map(text).collect::<Vec<_>>().join("   "))
                .collect::<Vec<_>>()
                .join("   /   ");
            if !equipment.is_empty() {
                info.push(("战术装备 · 横向", clip(&equipment, 120)));
            }
            let tools = data["tool_men"]
                .as_object()
                .into_iter()
                .flatten()
                .filter(|(_, v)| v.as_u64().unwrap_or(0) > 0)
                .map(|(k, v)| format!("{} × {v}", profession(k)))
                .collect::<Vec<_>>()
                .join(" · ");
            if !tools.is_empty() {
                info.push(("补充干员", clip(&tools, 240)));
            }
            let names = stages
                .iter()
                .map(|s| text(&s["stage_name"]))
                .collect::<Vec<_>>();
            actions += stages
                .iter()
                .map(|s| values(&s["actions"]).len() + values(&s["strategies"]).len())
                .sum::<usize>();
            info.push(("派驻关卡", clip(&names.join(" → "), 320)));
            if !maps.maps.is_empty() {
                for stage in names.iter().filter(|s| maps.lookup(s).is_none()).take(8) {
                    warnings.push(format!("地图资源未收录「{}」", clip(stage, 64)));
                }
            }
            for (k, label) in [("drops", "招募与装备优先级"), ("blacklist", "排除名单")]
            {
                let names = values(&data[k])
                    .iter()
                    .map(text)
                    .collect::<Vec<_>>()
                    .join("、");
                if !names.is_empty() {
                    preferences.push((label, clip(&names, 2000)));
                }
            }
        } else {
            if actions == 0 {
                warnings.push("这份作业没有战斗步骤，可能只用于编队。请先阅读作业说明。".into());
            }
            if entry.kind == Kind::Normal {
                let mode = match data["difficulty"].as_u64() {
                    Some(2) => "突袭",
                    Some(3) => "普通与突袭",
                    _ => "普通",
                };
                info.push(("作业难度", mode.into()));
            }
            if !maps.maps.is_empty() && maps.lookup(map).is_none() {
                warnings.push("地图资源未收录此关卡，建议同步资源后验证。".into());
            }
        }
        let minimum = text(&data["minimum_required"]);
        if !minimum.is_empty() {
            info.push(("最低核心版本", clip(minimum, 40)));
            if let (Ok(a), Ok(b)) = (
                semver::Version::parse(rt.compatibility_tag().trim_start_matches('v')),
                semver::Version::parse(minimum.trim_start_matches('v')),
            ) && a < b
            {
                warnings.push(format!("此作业要求 MaaCore {b} 或更高版本"));
            }
        }
        let map = maps.stage_id(map).unwrap_or(map);
        Self {
            entry,
            map: clip(map, 240),
            video: video_id(&details),
            details,
            operators,
            actions,
            info,
            preferences,
            warnings,
            corrections: Vec::new(),
        }
    }

    pub fn map_url(&self) -> String {
        let mut url = reqwest::Url::parse("https://map.ark-nights.com/map/").unwrap();
        url.path_segments_mut()
            .unwrap()
            .pop_if_empty()
            .push(&self.map);
        url.set_query(Some("coord_override=maa"));
        url.into()
    }
}

pub struct Builtin {
    pub entry: Entry,
    pub old: bool,
    pub search: String,
}

// The same relative path may be present in both core and resource overlays.
// Never follow directory links or cache an installation-specific absolute path.
fn scan(root: &Path, dir: &Path, files: &mut BTreeMap<String, PathBuf>) {
    let Ok(children) = fs::read_dir(dir) else {
        return;
    };
    for child in children.flatten() {
        let path = child.path();
        let Ok(ty) = child.file_type() else {
            continue;
        };
        if ty.is_dir() {
            scan(root, &path, files);
        } else if ty.is_file()
            && path
                .extension()
                .is_some_and(|e| e.eq_ignore_ascii_case("json"))
            && let Ok(name) = path.strip_prefix(root)
            && let Some(name) = name.to_str()
        {
            files.insert(source::builtin_key(name), path);
        }
    }
}

pub fn library(rt: &Runtime, maps: &Maps) -> Vec<Builtin> {
    let mut files = BTreeMap::new();
    for layer in rt.layers() {
        let root = layer.join("resource/copilot");
        scan(&root, &root, &mut files);
    }
    let mut rows = Vec::new();
    for (name, path) in files {
        let Ok(data) = source::read_file(&path) else {
            continue;
        };
        let entry = maps.describe(&data, format!("builtin://{name}"));
        let search = format!(
            "{} {} {} {} {name}",
            entry.stage,
            entry.title,
            text(&data["buff"]),
            values(&data["opers"])
                .iter()
                .map(|op| text(&op["name"]))
                .collect::<Vec<_>>()
                .join(" ")
        )
        .to_lowercase();
        rows.push(Builtin {
            entry,
            old: name.to_lowercase().starts_with("old/"),
            search,
        });
    }
    rows.sort_by(|a, b| {
        (
            a.old,
            a.entry.stage.is_ascii(),
            &a.entry.stage,
            &a.entry.title,
        )
            .cmp(&(
                b.old,
                b.entry.stage.is_ascii(),
                &b.entry.stage,
                &b.entry.title,
            ))
    });
    rows
}
