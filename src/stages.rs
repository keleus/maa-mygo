//! The chooser and the scheduler share the same event feed and server day rules.
use crate::{calendar::Calendar, data::Index};
use chrono::{DateTime, Utc};
use semver::Version;
use serde_json::Value;
use std::collections::{BTreeMap, HashSet};

#[derive(Clone, Debug)]
pub struct Stage {
    pub group: String,
    pub code: String,
    pub detail: String,
    pub open: bool,
    pub required: Option<String>,
    keywords: String,
}
impl Stage {
    fn new(group: &str, code: &str, detail: &str, open: bool) -> Self {
        Self {
            group: group.into(),
            code: code.into(),
            detail: detail.into(),
            open,
            required: None,
            keywords: String::new(),
        }
    }
    pub fn matches(&self, key: &str) -> bool {
        key.is_empty()
            || [&self.code, &self.group, &self.detail, &self.keywords]
                .iter()
                .any(|t| t.to_ascii_lowercase().contains(key))
    }
    pub fn display(&self) -> &str {
        if self.code.is_empty() {
            "上次作战"
        } else if let Some(label) = annihilation_name(&self.code) {
            label
        } else {
            &self.code
        }
    }
}

pub fn main_stages(
    stages: &Value,
    overview: &Value,
    items: &BTreeMap<String, String>,
) -> Vec<Stage> {
    let mut names = BTreeMap::new();
    for item in overview.as_object().into_iter().flat_map(|m| m.values()) {
        if let (Some(id), Some(name)) = (item["stageId"].as_str(), item["name"].as_str()) {
            names.insert(id, name);
        }
    }
    let mut entries = vec![];
    let mut seen = HashSet::new();
    for info in stages.as_array().into_iter().flatten() {
        let Some(id) = info["stageId"].as_str() else {
            continue;
        };
        if !id.starts_with("main_") && !id.starts_with("sub_") && !id.starts_with("tough_") {
            continue;
        }
        let Some(code) = info["code"].as_str().filter(|s| !s.is_empty()) else {
            continue;
        };
        let number = code
            .trim_start_matches(|c: char| c.is_ascii_alphabetic())
            .split_once('-')
            .and_then(|(chapter, stage)| {
                Some((chapter.parse::<u8>().ok()?, stage.parse::<u8>().ok()?))
            });
        let Some((chapter, no)) = number else {
            continue;
        };
        let hard = id.starts_with("tough_");
        let code = if hard {
            format!("{code}-HARD")
        } else {
            code.to_owned()
        };
        if !seen.insert(code.clone()) {
            continue;
        }
        let mut labels = vec![];
        if let Some(name) = names.get(id).filter(|n| !n.is_empty()) {
            labels.push((*name).to_owned());
        }
        let drop = info["dropInfos"]
            .as_array()
            .into_iter()
            .flatten()
            .filter(|d| d["dropType"] == "NORMAL_DROP")
            .find_map(|d| items.get(d["itemId"].as_str()?));
        if let Some(drop) = drop {
            labels.push(drop.clone());
        }
        if let Some(ap) = info["apCost"].as_i64().filter(|n| *n > 0) {
            labels.push(format!("{ap} 理智"));
        }
        let group = format!("主线  ·  第 {chapter} 章");
        let row = Stage::new(&group, &code, &labels.join(" · "), true);
        entries.push(((chapter, no, hard), row));
    }
    entries.sort_by_key(|e| e.0);
    entries.into_iter().map(|e| e.1).collect()
}

pub struct Menu {
    pub events: Vec<Stage>,
    pub summary: String,
    pub empty: String,
    pub permanent: Vec<Stage>,
}
pub(crate) const ANNIHILATION: [(&str, &str); 4] = [
    ("Annihilation", "剿灭作战"),
    ("Chernobog@Annihilation", "切尔诺伯格"),
    ("LungmenOutskirts@Annihilation", "龙门外环"),
    ("LungmenDowntown@Annihilation", "龙门市区"),
];
pub fn annihilation_name(value: &str) -> Option<&'static str> {
    ANNIHILATION
        .iter()
        .find(|(code, _)| value == *code)
        .map(|(_, name)| *name)
}
pub fn normalize(value: &str) -> String {
    let s = value
        .trim()
        .replace(['－', '—', '–', '‐', '‑'], "-")
        .replace([' ', '　'], "");
    if s.eq_ignore_ascii_case("annihilation") || matches!(s.as_str(), "剿灭" | "剿灭作战") {
        return "Annihilation".into();
    }
    if let Some((code, _)) = ANNIHILATION
        .iter()
        .find(|(code, name)| s.eq_ignore_ascii_case(code) || s == *name)
    {
        return (*code).to_owned();
    }
    if s == "上次" || s == "上次作战" {
        return String::new();
    }
    if let Some(tail) = s.to_ascii_uppercase().strip_prefix("SSREOPEN-") {
        return format!("SSReopen-{tail}");
    }
    if s.contains('-') && s.chars().all(|c| c.is_ascii_alphanumeric() || c == '-') {
        return s.to_ascii_uppercase();
    }
    s
}
pub fn manual_code(input: &str) -> bool {
    let s = normalize(input);
    !s.is_empty()
        && s.len() <= 64
        && s.chars()
            .all(|c| c.is_ascii_alphanumeric() || "_-@.".contains(c))
        && s.bytes().next().is_some_and(|b| b.is_ascii_alphanumeric())
        && s.bytes().last().is_some_and(|b| b.is_ascii_alphanumeric())
}
fn version(s: &str) -> Option<Version> {
    Version::parse(s.trim_start_matches('v')).ok()
}

impl Index {
    pub fn menu(&self, client: &str, now: DateTime<Utc>) -> Menu {
        let cal = Calendar::new(&self.events, client, now);
        let current = version(self.version.compatibility_tag());
        let mut events = vec![];
        let mut seen = HashSet::new();
        let mut names = vec![];
        let mut recent = None;
        let mut upcoming = None;
        for e in cal.entries() {
            let Some(code) = e.code() else {
                continue;
            };
            let title = e
                .activity_property("StageName", "stageName")
                .filter(|s| !s.is_empty())
                .or_else(|| e.activity_property("Tip", "tip"))
                .unwrap_or("限时活动");
            let tip = e.activity_property("Tip", "tip").unwrap_or_default();
            let title = if title.chars().all(|c| c.is_ascii_alphanumeric()) && !tip.is_empty() {
                tip
            } else {
                title
            };
            if !e.open_at(now.naive_utc()) {
                if e.start > now.naive_utc() && upcoming.is_none_or(|(when, _)| e.start < when) {
                    upcoming = Some((e.start, title));
                }
                if e.end < now.naive_utc() && recent.is_none_or(|(when, _)| e.end > when) {
                    recent = Some((e.end, title));
                }
                continue;
            }
            if !seen.insert(code.to_ascii_lowercase()) {
                continue;
            }
            if !names.contains(&title) {
                names.push(title);
            }
            let drop = e.property("Drop", "drop").unwrap_or_default();
            let info = self.items.get(drop).map_or(drop, String::as_str);
            let display = e.property("Display", "display").unwrap_or(code);
            let detail = if !display.is_empty() && display != code && display != info {
                [display, info]
                    .into_iter()
                    .filter(|s| !s.is_empty())
                    .collect::<Vec<_>>()
                    .join(" · ")
            } else {
                info.to_owned()
            };
            let end = e.end.and_utc().with_timezone(&chrono::Local);
            let mut entry = Stage::new(
                &format!("{title}  ·  至 {}（本机）", end.format("%m/%d %H:%M")),
                code,
                &detail,
                true,
            );
            entry.keywords = format!("活动 {tip} {drop} {display}");
            if let Some(required) = e.minimum
                && version(required).is_none_or(|min| current.as_ref().is_none_or(|v| v < &min))
            {
                entry.required = Some(required.into());
            }
            events.push(entry);
        }
        let (summary, empty) = if !events.is_empty() {
            (
                format!("{}  ·  {} 关", names.join("、"), events.len()),
                String::new(),
            )
        } else if !cal.has_feed() {
            (
                "活动数据未同步".into(),
                "安装核心后同步资源，即可查看本区服的限时关卡。".into(),
            )
        } else if let Some((start, name)) = upcoming {
            (
                format!("{name} 即将开放"),
                format!(
                    "{} 开放（本机时间）",
                    start
                        .and_utc()
                        .with_timezone(&chrono::Local)
                        .format("%m/%d %H:%M")
                ),
            )
        } else {
            let last = recent
                .map(|(end, name)| {
                    format!(
                        "最近的活动「{name}」已于 {} 结束",
                        end.and_utc().with_timezone(&chrono::Local).format("%m/%d")
                    )
                })
                .unwrap_or_else(|| "活动清单中没有当前开放的关卡".into());
            ("暂无开放的活动关卡".into(), last)
        };
        let mut permanent = vec![];
        let mut add = |group: &str, code: &str, detail: &str| {
            permanent.push(Stage::new(group, code, detail, cal.regular_open(code)));
        };
        for (code, label) in [
            ("", "从当前或上次作战开始"),
            ("1-7", "固源岩"),
            ("R8-11", "主线 · 第 8 章"),
            ("12-17-HARD", "磨难险地环境"),
            ("Annihilation", "剿灭作战 · 当期委托"),
            ("OF-1", "火蓝之心"),
            ("OF-F3", "火蓝之心"),
        ] {
            add("常用关卡", code, label);
        }
        for (code, name) in ANNIHILATION.iter().skip(1) {
            add("剿灭作战", code, name);
        }
        for (code, label) in [
            ("CE-6", "货物运送 · 龙门币"),
            ("LS-6", "战术演习 · 作战记录"),
            ("CA-5", "空中威胁 · 技巧概要"),
            ("AP-5", "粉碎防御 · 采购凭证"),
            ("SK-5", "资源保障 · 碳素"),
            ("CE-5", "货物运送 · 龙门币"),
            ("LS-5", "战术演习 · 作战记录"),
        ] {
            add("资源收集", code, label);
        }
        for (prefix, name) in [
            ("PR-A", "重装 / 医疗"),
            ("PR-B", "狙击 / 术师"),
            ("PR-C", "先锋 / 辅助"),
            ("PR-D", "近卫 / 特种"),
        ] {
            for (i, suffix) in [(1, "芯片"), (2, "芯片组")] {
                add(
                    "芯片搜索",
                    &format!("{prefix}-{i}"),
                    &format!("{name} · {suffix}"),
                );
            }
        }
        Menu {
            events,
            permanent,
            summary,
            empty,
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn official_calendar_includes_bilibili_and_honors_overrides() {
        let mut index = Index::default();
        index.version.core = "v6.10.0".into();
        index.items.insert("30012".into(), "固源岩".into());
        index.events = json!({"Official":{"sideStoryStage":{"SS":{
            "Activity":{"StageName":"春日","UtcStartTime":"2026/02/01 00:00:00","UtcExpireTime":"2026/02/10 00:00:00"},
            "MinimumRequired":"v6.9.0",
            "Stages":[
                {"Value":"XY-8","Drop":"30012"},
                {"Value":"XY-7","MinimumRequired":"v6.11.0"},
                {"Value":"XY-8"},
                {"Value":"XY-9","Activity":{"StageName":"春日二期","UtcStartTime":"2026/02/07 00:00:00","UtcExpireTime":"2026/02/14 00:00:00"}}
            ]
        }}},"YoStarEN":{"sideStoryStage":[]}});
        let now = "2026-02-03T00:00:00Z".parse().unwrap();
        for client in ["Official", "Bilibili"] {
            let m = index.menu(client, now);
            assert_eq!(m.events.len(), 2);
            assert!(m.events[0].matches("固源岩") && m.events[0].matches("春日"));
            assert!(m.events[0].matches("xy-8") && m.events[0].matches("30012"));
            assert_eq!(m.events[0].required, None);
            assert_eq!(m.events[1].required.as_deref(), Some("v6.11.0"));
        }
        let gap = index.menu("YoStarEN", now);
        assert!(gap.events.is_empty() && gap.summary.contains("暂无"));
        assert!(index.menu("YoStarJP", now).summary.contains("未同步"));
        let late = index.menu("Official", "2026-02-12T00:00:00Z".parse().unwrap());
        assert_eq!(late.events.len(), 1);
        assert_eq!(late.events[0].code, "XY-9");
        assert!(
            index
                .menu("Official", "2026-02-15T00:00:00Z".parse().unwrap())
                .empty
                .contains("春日二期")
        );
        assert!(
            index
                .menu("Official", "2026-01-31T00:00:00Z".parse().unwrap())
                .summary
                .contains("即将")
        );
    }
    #[test]
    fn lower_camel_case_calendar_and_exact_time_boundaries() {
        let index = Index {
            events: json!({"YoStarJP":{"sideStoryStage":[{
                "activity":{"stageName":"夏日","utcStartTime":"2026-05-01T05:00:00+09:00","utcExpireTime":"2026-05-06T05:00:00+09:00"},
                "stages":[{"value":"SR-1","drop":"材料"}]
            }]}}),
            ..Default::default()
        };
        for time in ["2026-04-30T20:00:00Z", "2026-05-05T20:00:00Z"] {
            let menu = index.menu("YoStarJP", time.parse().unwrap());
            assert_eq!(menu.events[0].detail, "材料");
            assert!(menu.summary.contains("夏日"));
        }
        let end = "2026-05-05T20:00:01Z".parse().unwrap();
        assert!(!Calendar::new(&index.events, "YoStarJP", end).open("SR-1"));
    }
    #[test]
    fn stage_catalog_searches_chapter_names_items_and_hard_modes() {
        let maps = json!([
            {"stageId":"main_01-07","code":"1-7","apCost":6,"dropInfos":[{"dropType":"NORMAL_DROP","itemId":"30012"}]},
            {"stageId":"tough_12-12","code":"12-12"},
            {"stageId":"other","code":"XY-6"}
        ]);
        let overview = json!({"1":{"stageId":"main_01-07","name":"暴君"}});
        let catalog = main_stages(
            &maps,
            &overview,
            &BTreeMap::from([("30012".into(), "固源岩".into())]),
        );
        assert_eq!(catalog.len(), 2);
        assert!(
            catalog[0].matches("暴君")
                && catalog[0].matches("固源岩")
                && catalog[0].matches("6 理智")
        );
        assert_eq!(catalog[1].code, "12-12-HARD");
    }
    #[test]
    fn free_form_codes_keep_core_special_names() {
        assert_eq!(normalize("  ce －6 "), "CE-6");
        assert_eq!(normalize("  ssreopen-ad "), "SSReopen-AD");
        assert_eq!(normalize("剿灭"), "Annihilation");
        assert_eq!(normalize("上次作战"), "");
        assert!(manual_code("EX-9") && manual_code("Custom@MyStage"));
        assert!(!manual_code("未许之地") && !manual_code("../../a"));
    }
}
