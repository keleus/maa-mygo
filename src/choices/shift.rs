//! The inspector and the worker use the same clock arithmetic and plan order.
mod file;
use crate::{
    data::read,
    editor::values,
    model::{Settings, home},
    update::Runtime,
};
use anyhow::{Context, Result, ensure};
use chrono::{Local, NaiveTime, TimeDelta, Timelike};
use serde_json::{Value, json};
use std::{
    fmt,
    path::{Path, PathBuf},
};

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum ShiftTime {
    Minute(NaiveTime),
    Second(NaiveTime),
    DayEnd,
}
impl ShiftTime {
    // A partial minute typed into the editor must not move the other fields.
    pub fn parse(text: &str, end: bool) -> Option<Self> {
        let text = text.trim();
        let (_, rest) = text.split_once(':')?;
        if rest.split(':').any(|part| part.len() != 2)
            || !text.bytes().all(|c| c.is_ascii_digit() || c == b':')
        {
            return None;
        }
        Self::from_file(text, end)
    }

    // Keep accepting the same unpadded hours, minutes and seconds as older files.
    fn from_file(text: &str, end: bool) -> Option<Self> {
        if text == "24:00" {
            return Some(if end {
                Self::DayEnd
            } else {
                Self::Minute(NaiveTime::MIN)
            });
        }
        if let Ok(time) = NaiveTime::parse_from_str(text, "%H:%M") {
            return Some(Self::Minute(time));
        }
        let time = NaiveTime::parse_from_str(text, "%H:%M:%S").ok()?;
        (time.nanosecond() == 0).then_some(Self::Second(time))
    }
    // The existing schedule format includes both endpoint minutes. 24:00 denotes
    // the end of the last minute, so even a full-day period survives a rotation.
    pub fn clock(self) -> NaiveTime {
        match self {
            Self::Minute(t) | Self::Second(t) => t,
            Self::DayEnd => NaiveTime::from_hms_opt(23, 59, 0).unwrap(),
        }
    }
    fn shifted(self, delta: TimeDelta) -> Self {
        let t = self.clock() + delta;
        if t == self.clock() {
            self
        } else if !matches!(self, Self::Second(_)) && delta.num_seconds() % 60 == 0 {
            Self::Minute(t)
        } else {
            Self::Second(t)
        }
    }
}
impl fmt::Display for ShiftTime {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Self::Minute(t) => t.format("%H:%M").fmt(f),
            Self::Second(t) => t.format("%H:%M:%S").fmt(f),
            Self::DayEnd => f.write_str("24:00"),
        }
    }
}
pub struct Shift {
    pub key: String,
    pub title: String,
    pub plans: Vec<Plan>,
}
pub struct Plan {
    pub name: String,
    pub periods: Vec<[ShiftTime; 2]>,
}
impl Plan {
    pub fn covers(&self, at: NaiveTime) -> bool {
        // Selection has always run at minute precision, even for files with seconds.
        let at = at.with_second(0).unwrap().with_nanosecond(0).unwrap();
        self.periods.iter().any(|[start, end]| {
            let a = start.clock();
            let b = end.clock();
            if a <= b {
                a <= at && at <= b
            } else {
                at >= a || at <= b
            }
        })
    }
    pub fn label(&self) -> String {
        let mut v = self.name.clone();
        for [start, end] in &self.periods {
            let day = if start.clock() > end.clock() {
                "次日 "
            } else {
                ""
            };
            v.push_str(&format!("  {start}–{day}{end}"));
        }
        v
    }
}
impl Shift {
    pub fn read(path: &Path, key: String) -> Option<Self> {
        Self::from_doc(&read(path)?, path, key)
    }
    fn from_doc(doc: &Value, path: &Path, key: String) -> Option<Self> {
        let title = doc["title"]
            .as_str()
            .filter(|s| !s.trim().is_empty())
            .or_else(|| Self::file_title(path))?
            .to_owned();
        let mut plans = vec![];
        for (i, plan) in doc["plans"].as_array()?.iter().enumerate() {
            let periods = values(&plan["period"])
                .iter()
                .filter_map(|v| {
                    Some([
                        ShiftTime::from_file(v[0].as_str()?, false)?,
                        ShiftTime::from_file(v[1].as_str()?, true)?,
                    ])
                })
                .collect();
            let name = plan["name"]
                .as_str()
                .map(str::to_owned)
                .unwrap_or_else(|| format!("第 {} 班", i + 1));
            plans.push(Plan { name, periods });
        }
        (!plans.is_empty()).then_some(Self { key, title, plans })
    }
    fn file_title(path: &Path) -> Option<&str> {
        let stem = path.file_stem()?.to_str()?;
        // Don't show or accumulate the unique suffix when copying an untitled table.
        if let Some(split) = stem.len().checked_sub(uuid::fmt::Hyphenated::LENGTH)
            && let Some((prefix, id)) = stem.split_at_checked(split)
            && let Some(name) = prefix.strip_suffix('-')
            && uuid::Uuid::try_parse(id).is_ok()
            && is_shift_copy(path)
        {
            return Some(name);
        }
        Some(stem)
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

pub fn is_shift_copy(path: &Path) -> bool {
    let dir = home().join("custom_infrast");
    path.parent() == Some(&dir) && !path.is_symlink() && !dir.is_symlink()
}

/// Commit a newly selected table and the rest of the edited form together.
/// Only an existing MaaMac copy or a built-in key can be kept as-is.
pub fn save_shift_selection(settings: &mut Settings, index: usize) -> Result<()> {
    let task = settings
        .current()
        .tasks
        .get(index)
        .context("找不到基建任务")?;
    let key = task.params["filename"].as_str().unwrap_or_default();
    if task.kind != "Infrast" || key.is_empty() || key.starts_with("builtin://") {
        return settings.save(&home());
    }
    let draft = ShiftDraft::read(Path::new(key), key)?;
    if draft.copy_only {
        draft.save_copy(settings, index, &draft.original)
    } else {
        settings.save(&home())
    }
}

/// A private working copy. The source is kept intact until an explicit save.
pub struct ShiftDraft {
    source: PathBuf,
    original: String,
    pub shift: Shift,
    pub copy_only: bool,
}

impl ShiftDraft {
    pub fn open(rt: &Runtime, key: &str) -> Result<Self> {
        Self::read(&shift_path(rt, key)?, key)
    }
    fn read(path: &Path, key: &str) -> Result<Self> {
        let source = path.canonicalize().context("找不到排班表")?;
        let metadata = source.metadata()?;
        ensure!(
            metadata.is_file() && metadata.len() <= 32 << 20,
            "请选择不超过 32 MB 的排班表文件"
        );
        let original = std::fs::read_to_string(&source).context("无法读取排班表")?;
        let document = serde_json::from_str(&original).context("排班表 JSON 格式有误")?;
        let shift = Shift::from_doc(&document, path, key.into()).context("排班表缺少方案")?;
        // The read-only preview tolerates broken periods. Never write that
        // filtered list back over an unrecognized entry or extra fields.
        for (i, plan) in shift.plans.iter().enumerate() {
            let raw = &document["plans"][i];
            let periods = &raw["period"];
            ensure!(
                raw.is_object()
                    && (periods.is_null()
                        || periods.as_array().is_some_and(|items| items.len()
                            == plan.periods.len()
                            && items
                                .iter()
                                .all(|item| item.as_array().is_some_and(|pair| pair.len() == 2)))),
                "「{}」的 period 格式有误，请检查每个时段的开始和结束时间",
                plan.name
            );
        }
        // Legacy settings may still point to the original outside MaaMac.
        let copy_only = key.starts_with("builtin://") || !is_shift_copy(path);
        Ok(Self {
            source,
            original,
            shift,
            copy_only,
        })
    }
    pub fn has_periods(&self) -> bool {
        self.shift.plans.iter().any(|p| !p.periods.is_empty())
    }
    // Duplicated and imported profiles may initially refer to the same
    // managed file. Fork it on edit so neither profile can change the other.
    pub fn shared_by_profiles(&self, settings: &Settings) -> bool {
        !self.copy_only
            && settings
                .profiles
                .iter()
                .enumerate()
                .filter(|(i, _)| *i != settings.selected)
                .flat_map(|(_, p)| &p.tasks)
                .filter(|task| task.kind == "Infrast")
                .filter_map(|task| task.params["filename"].as_str())
                .any(|path| {
                    path == self.shift.key
                        || (!path.starts_with("builtin://")
                            && Path::new(path).canonicalize().ok().as_ref() == Some(&self.source))
                })
    }
    pub fn offset(&mut self, delta: TimeDelta) {
        for plan in &mut self.shift.plans {
            for time in plan.periods.iter_mut().flatten() {
                *time = time.shifted(delta);
            }
        }
    }
    pub fn set(&mut self, (plan, row, side): (usize, usize, usize), time: ShiftTime, linked: bool) {
        let old = self.shift.plans[plan].periods[row][side];
        if linked {
            self.offset(time.clock() - old.clock());
        }
        self.shift.plans[plan].periods[row][side] = time;
    }
    pub fn add(&mut self, index: usize) {
        let count = self.shift.plans.len();
        let plan = &mut self.shift.plans[index];
        // Offer a non-overlapping division of the day for templates without times.
        let (start, end) = if let Some([_, end]) = plan.periods.last() {
            let next = end.clock().num_seconds_from_midnight() as usize / 60 + 1;
            (next, next + 59)
        } else {
            (
                index * 1440 / count,
                ((index + 1) * 1440 / count).saturating_sub(1),
            )
        };
        let at = |m: usize| {
            ShiftTime::Minute(
                NaiveTime::from_num_seconds_from_midnight_opt((m % 1440) as u32 * 60, 0).unwrap(),
            )
        };
        plan.periods.push([at(start), at(end)]);
    }
    pub fn save(&self, settings: &mut Settings, index: usize, copy: bool) -> Result<()> {
        let task = settings
            .current()
            .tasks
            .get(index)
            .context("找不到基建任务")?;
        ensure!(
            task.kind == "Infrast"
                && task.params["mode"] == 10000
                && task.params["filename"] == self.shift.key,
            "排班表已切换，请重新打开编辑器"
        );
        ensure!(
            task.params["plan_by_time"] != true || self.has_periods(),
            "已开启自动选班，请至少保留一个时段"
        );
        let text = file::render(&self.original, &self.shift.plans)?;
        if !copy && !self.shared_by_profiles(settings) {
            ensure!(!self.copy_only, "请先将排班表另存到 MaaMac 配置目录");
            ensure!(
                Path::new(&self.shift.key).canonicalize().ok().as_ref() == Some(&self.source),
                "排班表已在外部更改，请另存副本或重新打开"
            );
            if text != self.original {
                file::write(&self.source, &text, Some(&self.original))
                    .context("无法更新排班表副本，可另存为新副本")?;
            }
            return Ok(());
        }
        self.save_copy(settings, index, &text)
    }
    fn save_copy(&self, settings: &mut Settings, index: usize, text: &str) -> Result<()> {
        let mut next = settings.clone();
        let name: String = self
            .shift
            .title
            .chars()
            .take(40)
            .filter(|c| !c.is_control() && !matches!(c, '/' | ':' | '\\'))
            .collect();
        let name = name.trim().trim_start_matches('.').trim();
        let name = if name.is_empty() { "排班表" } else { name };
        let dir = home().join("custom_infrast");
        ensure!(!dir.is_symlink(), "排班表副本目录不能是符号链接");
        let path = dir.join(format!("{name}-{}.json", uuid::Uuid::new_v4()));
        // This is still the same plan. Do not reset automatic selection or the
        // chosen starting plan as selecting an unrelated file would.
        next.current_mut().tasks[index].params["filename"] = json!(path);
        file::write(&path, text, None).context("无法保存排班表副本")?;
        if let Err(e) = next.save(&home()) {
            let _ = std::fs::remove_file(&path);
            return Err(e).context("无法切换到排班表副本");
        }
        *settings = next;
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::model::{Task, write_json};

    impl ShiftDraft {
        fn document(&self) -> Value {
            serde_json::from_str(&file::render(&self.original, &self.shift.plans).unwrap()).unwrap()
        }
    }

    fn schedule(key: &str) -> Settings {
        let mut settings = Settings::default();
        let mut task = Task::new("Infrast");
        task.params = json!({"mode":10000,"filename":key,"plan_index":1,"cycle_plan":true,"plan_by_time":true});
        settings.current_mut().tasks = vec![task];
        settings
    }

    fn local(doc: Value) -> (ShiftDraft, Settings) {
        let path = home().join("custom_infrast/排班.json");
        write_json(&path, &doc).unwrap();
        let key = path.to_str().unwrap();
        (
            ShiftDraft::open(&Runtime::default(), key).unwrap(),
            schedule(key),
        )
    }

    #[test]
    fn duplicate_profile_edits_get_an_independent_shift_table() {
        let (mut draft, mut settings) = local(json!({"plans":[
            {"period":[["00:00","11:59"]]}, {"period":[["12:00","23:59"]]}
        ]}));
        let original = draft.source.clone();
        let before = std::fs::read(&original).unwrap();
        let copy = settings.current().duplicate("副本".into());
        settings.profiles.push(copy);
        assert!(draft.shared_by_profiles(&settings));
        settings.selected = 1;
        draft.offset(TimeDelta::hours(1));
        draft.save(&mut settings, 0, false).unwrap();
        let saved = Settings::load(&home()).unwrap();
        assert_eq!(std::fs::read(&original).unwrap(), before);
        assert_eq!(
            saved.profiles[0].tasks[0].params["filename"],
            draft.shift.key
        );
        let new_key = saved.current().tasks[0].params["filename"]
            .as_str()
            .unwrap();
        assert_ne!(new_key, draft.shift.key);
        let edited = ShiftDraft::open(&Runtime::default(), new_key).unwrap();
        assert_eq!(edited.shift.plans[0].periods[0][0].to_string(), "01:00");
        assert!(!edited.shared_by_profiles(&saved));
    }

    #[test]
    fn imported_table_survives_source_changes_removal_and_restart() {
        let rt = Runtime::default();
        let source = home().join("夜班.json");
        let text = r#"{
  "title" : "夜班 / A",
  "plans" : [
    {"period":[["23:30","06:59"]],"rooms":{"power":[{"operators":["甲","乙"]}]}},
    {"period":[["07:00","23:29"]]}
  ],
  "other" : 0.20000000000000001
}"#;
        std::fs::write(&source, text).unwrap();
        let key = source.to_str().unwrap();
        let mut settings = schedule(key);
        let old = ShiftDraft::open(&rt, key).unwrap();
        assert!(old.copy_only);
        assert!(old.save(&mut settings, 0, false).is_err());
        save_shift_selection(&mut settings, 0).unwrap();
        let params = &settings.current().tasks[0].params;
        let copy = PathBuf::from(params["filename"].as_str().unwrap());
        assert!(is_shift_copy(&copy));
        assert_eq!(std::fs::read_to_string(&copy).unwrap(), text);
        assert_eq!(std::fs::read_to_string(&source).unwrap(), text);
        assert_eq!(params["plan_index"], 1);
        assert_eq!(params["plan_by_time"], true);
        assert_eq!(params["cycle_plan"], true);

        std::fs::write(&source, "changed after import").unwrap();
        let mut draft = ShiftDraft::open(&rt, copy.to_str().unwrap()).unwrap();
        draft.offset(TimeDelta::hours(1));
        draft.save(&mut settings, 0, false).unwrap();
        assert_eq!(
            std::fs::read_to_string(&source).unwrap(),
            "changed after import"
        );
        std::fs::remove_file(&source).unwrap();
        let mut restored = Settings::load(&home()).unwrap();
        let mut params = restored.current().tasks[0].params.clone();
        assert_eq!(params["filename"], json!(copy));
        assert_eq!(resolve_shift(&rt, &mut params, true).unwrap(), 2);
        assert_eq!(resolve_shift(&rt, &mut params, false).unwrap(), 2);
        let mut reopened = ShiftDraft::open(&rt, copy.to_str().unwrap()).unwrap();
        assert_eq!(reopened.shift.plans[0].periods[0][0].to_string(), "00:30");
        reopened.offset(TimeDelta::hours(-1));
        reopened.save(&mut restored, 0, false).unwrap();
        assert_eq!(std::fs::read_to_string(copy).unwrap(), text);
        assert!(!source.exists());
    }

    #[test]
    fn copies_of_untitled_tables_keep_a_readable_name() {
        let path = home().join("夜班-轮换.json");
        let doc = json!({"title":"", "plans":[{"period":[["22:00","06:00"]]}]});
        write_json(&path, &doc).unwrap();
        let mut settings = schedule(path.to_str().unwrap());
        save_shift_selection(&mut settings, 0).unwrap();
        for _ in 0..2 {
            let key = settings.current().tasks[0].params["filename"]
                .as_str()
                .unwrap();
            let draft = ShiftDraft::open(&Runtime::default(), key).unwrap();
            assert_eq!(draft.shift.title, "夜班-轮换");
            assert_eq!(read(key), Some(doc.clone()));
            draft.save(&mut settings, 0, true).unwrap();
        }
    }

    #[test]
    fn imports_with_the_same_name_stay_independent_and_copies_are_reusable() {
        let dir = home().join("custom_infrast");
        let mut copies = vec![];
        for name in ["早", "晚"] {
            let path = home().join(name).join("排班.json");
            let doc = json!({"title":"同名", "plans":[{"name":name}]});
            write_json(&path, &doc).unwrap();
            let mut settings = schedule(path.to_str().unwrap());
            save_shift_selection(&mut settings, 0).unwrap();
            let params = settings.current().tasks[0].params.clone();
            copies.push(PathBuf::from(params["filename"].as_str().unwrap()));
            save_shift_selection(&mut settings, 0).unwrap();
            assert_eq!(settings.current().tasks[0].params, params);
        }
        assert_ne!(copies[0], copies[1]);
        assert_eq!(read(&copies[0]).unwrap()["plans"][0]["name"], "早");
        assert_eq!(read(&copies[1]).unwrap()["plans"][0]["name"], "晚");
        assert_eq!(dir.read_dir().unwrap().count(), 2);
    }

    #[test]
    fn invalid_imports_do_not_replace_the_saved_selection_or_leave_copies() {
        let path = home().join("排班.json");
        let dir = home().join("custom_infrast");
        let mut settings = schedule("builtin://base.json");
        save_shift_selection(&mut settings, 0).unwrap();
        let saved = std::fs::read(home().join("settings.json")).unwrap();
        let mut next = schedule(path.to_str().unwrap());
        assert!(save_shift_selection(&mut next, 0).is_err());
        for invalid in [
            "not JSON",
            r#"{"plans":[]}"#,
            r#"{"plans":[null]}"#,
            r#"{"plans":[{"period":[["23:00","25:00"]]}]}"#,
        ] {
            std::fs::write(&path, invalid).unwrap();
            assert!(save_shift_selection(&mut next, 0).is_err());
        }
        std::fs::File::create(&path)
            .unwrap()
            .set_len((32 << 20) + 1)
            .unwrap();
        assert!(save_shift_selection(&mut next, 0).is_err());
        assert_eq!(std::fs::read(home().join("settings.json")).unwrap(), saved);
        assert!(!dir.exists());
    }

    #[test]
    fn links_to_external_tables_are_imported_as_regular_files() {
        let dir = home().join("custom_infrast");
        std::fs::create_dir(&dir).unwrap();
        let source = home().join("outside.json");
        let link = dir.join("linked.json");
        let doc = json!({"plans":[{"name":"夜班"}]});
        write_json(&source, &doc).unwrap();
        std::os::unix::fs::symlink(&source, &link).unwrap();
        let mut settings = schedule(link.to_str().unwrap());
        save_shift_selection(&mut settings, 0).unwrap();
        let copy = Path::new(
            settings.current().tasks[0].params["filename"]
                .as_str()
                .unwrap(),
        );
        assert!(is_shift_copy(copy));
        assert_ne!(copy, link);
        std::fs::remove_file(source).unwrap();
        assert_eq!(read(copy), Some(doc));
    }

    #[test]
    fn linked_edit_moves_every_endpoint_across_midnight_and_back() {
        let doc = json!({"title":"夜班","plans":[
            {"period":[["23:30","04:44"],["12:00","15:59"]],"rooms":{"power":[{"operators":["甲","乙"]}]}},
            {"name":"日班","period":[["04:45","11:59"],["16:00:10","23:29:30"]]},
            {"name":"备用","drones":{"enable":false}}
        ],"custom":{"keep":42}});
        let (mut draft, mut settings) = local(doc.clone());
        draft.set((0, 0, 0), ShiftTime::parse("00:30", false).unwrap(), true);
        let mut expected = doc.clone();
        expected["plans"][0]["period"] = json!([["00:30", "05:44"], ["13:00", "16:59"]]);
        expected["plans"][1]["period"] = json!([["05:45", "12:59"], ["17:00:10", "00:29:30"]]);
        assert_eq!(draft.document(), expected);
        assert_eq!(read(&draft.source), Some(doc.clone()));
        draft.save(&mut settings, 0, false).unwrap();
        assert_eq!(read(&draft.source), Some(expected));
        let mut reopened = ShiftDraft::open(&Runtime::default(), &draft.shift.key).unwrap();
        reopened.set((1, 1, 1), ShiftTime::parse("23:29:30", true).unwrap(), true);
        assert_eq!(reopened.document(), doc);
        reopened.set((0, 1, 1), ShiftTime::parse("17:18", true).unwrap(), false);
        let mut changed = doc;
        changed["plans"][0]["period"][1][1] = json!("17:18");
        assert_eq!(reopened.document(), changed);
        assert_eq!(settings.current().tasks[0].params["plan_by_time"], true);
    }

    #[test]
    fn legacy_files_accept_unpadded_times_and_whole_end_minutes() {
        let doc = json!({"plans":[{"period":[["7:0","15:59:00"],["21:5:3","22:0:0"]]}]});
        let (mut draft, _) = local(doc.clone());
        let plan = &draft.shift.plans[0];
        assert!(plan.covers(NaiveTime::from_hms_opt(15, 59, 59).unwrap()));
        assert!(!plan.covers(NaiveTime::from_hms_opt(16, 0, 0).unwrap()));
        assert_eq!(draft.document(), doc);
        draft.offset(TimeDelta::hours(1));
        assert_eq!(
            draft.document()["plans"][0]["period"],
            json!([["08:00", "16:59:00"], ["22:05:03", "23:00:00"]])
        );
    }

    #[test]
    fn every_minute_keeps_its_plan_after_positive_and_negative_offsets() {
        let doc = json!({"plans":[
            {"period":[["00:00","06:59"],["21:00","24:00"]]},
            {"period":[["7:00","20:59"]]},
            {"period":[["00:00","24:00"]]},
            {"period":[["22:05","04:14"]]}
        ]});
        let (mut draft, _) = local(doc.clone());
        let before = Shift::read(&draft.source, String::new()).unwrap();
        for minutes in [-1441, -60, -15, 1, 15, 60, 117, 1440, 1501] {
            let delta = TimeDelta::minutes(minutes);
            draft.offset(delta);
            let output = draft.document();
            let after = Shift::from_doc(&output, &draft.source, String::new()).unwrap();
            for (a, b) in before.plans.iter().zip(&after.plans) {
                for minute in 0..1440 {
                    let at =
                        NaiveTime::from_num_seconds_from_midnight_opt(minute * 60 + 59, 0).unwrap();
                    assert_eq!(
                        a.covers(at),
                        b.covers(at + delta),
                        "{minutes} min at {at} · {}",
                        b.label()
                    );
                }
            }
            draft.offset(-delta);
            assert_eq!(draft.document(), doc);
        }
    }

    #[test]
    fn builtin_templates_save_only_to_a_reusable_copy() {
        let rt = Runtime {
            core: "v1.0.0".into(),
            ..Default::default()
        };
        let key = "builtin://base.json";
        let file = rt.root().join("resource/custom_infrast/base.json");
        let original =
            json!({"title":"排班/测试","plans":[{"name":"早","rooms":{}},{"name":"晚"}]});
        write_json(&file, &original).unwrap();
        let mut draft = ShiftDraft::open(&rt, key).unwrap();
        let mut settings = schedule(key);
        assert!(draft.copy_only);
        assert!(
            ShiftDraft::open(&rt, file.to_str().unwrap())
                .unwrap()
                .copy_only
        );
        assert!(draft.save(&mut settings, 0, true).is_err());
        draft.add(0);
        draft.add(1);
        draft.offset(TimeDelta::minutes(-30));
        assert!(draft.save(&mut settings, 0, false).is_err());
        draft.save(&mut settings, 0, true).unwrap();
        let stored = Settings::load(&home()).unwrap();
        let mut params = stored.current().tasks[0].params.clone();
        let path = PathBuf::from(params["filename"].as_str().unwrap());
        assert_eq!(path.parent(), Some(home().join("custom_infrast").as_path()));
        assert_eq!(params["plan_by_time"], true);
        assert_eq!(params["cycle_plan"], true);
        assert_eq!(params["plan_index"], 1);
        let copy = read(&path).unwrap();
        assert_eq!(copy["plans"][0]["period"], json!([["23:30", "11:29"]]));
        assert_eq!(copy["plans"][1]["period"], json!([["11:30", "23:29"]]));
        assert_eq!(read(&file), Some(original));
        assert_eq!(resolve_shift(&rt, &mut params, false).unwrap(), 2);
        assert_eq!(params["filename"], json!(path));
        let mut reopened = ShiftDraft::open(&rt, path.to_str().unwrap()).unwrap();
        assert!(!reopened.copy_only);
        reopened.offset(TimeDelta::hours(1));
        reopened.save(&mut settings, 0, false).unwrap();
        assert_eq!(
            read(&path).unwrap()["plans"][0]["period"],
            json!([["00:30", "12:29"]])
        );
    }

    #[test]
    fn malformed_or_externally_changed_periods_cannot_be_overwritten() {
        for text in [
            "",
            "25:00",
            "24:01",
            "12:60",
            "12:34:60",
            "18:2",
            "-1:00",
            "00:00:00:00",
        ] {
            assert!(ShiftTime::parse(text, true).is_none(), "{text}");
        }
        let (mut draft, mut settings) = local(json!({"plans":[{"period":[["05:00","06:59"]]}]}));
        draft.offset(TimeDelta::minutes(15));
        let other = json!({"plans":[{"period":[["09:00","10:59"]]}]});
        write_json(&draft.source, &other).unwrap();
        assert!(draft.save(&mut settings, 0, false).is_err());
        assert_eq!(read(&draft.source), Some(other));
        draft.save(&mut settings, 0, true).unwrap();
        for invalid in [
            json!([["12:00"]]),
            json!([["12:00", "13:00", "other"]]),
            json!([["oops", "12:00"]]),
            json!("12:00"),
        ] {
            write_json(&draft.source, &json!({"plans":[{"period":invalid}]})).unwrap();
            assert!(ShiftDraft::open(&Runtime::default(), &draft.shift.key).is_err());
        }
    }

    #[test]
    fn saves_only_the_edited_time_even_when_other_fields_look_identical() {
        use std::os::unix::fs::PermissionsExt;
        std::fs::create_dir(home().join("custom_infrast")).unwrap();
        let path = home().join("custom_infrast/本地.json");
        let original = r#"{
    "title" : "夜间 22:15", "fraction": 0.20000000000000001,
    "plans" : [
        { "rooms" : { "period" : [ [ "22:15", "06:00" ] ] },
          "period" : [ [ "22:15", "06:00" ], ["8:00","10:00"] ] },
        {"period": null}, { }, {"name": "还未排班"}
    ]
}"#
        .replace('\n', "\r\n");
        std::fs::write(&path, &original).unwrap();
        std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o640)).unwrap();
        let key = path.to_str().unwrap();
        let mut settings = schedule(key);
        let mut draft = ShiftDraft::open(&Runtime::default(), key).unwrap();
        draft.set((0, 0, 0), ShiftTime::parse("23:15", false).unwrap(), false);
        draft.save(&mut settings, 0, false).unwrap();
        let expected = original.replace(r#""22:15", "06:00" ],"#, r#""23:15", "06:00" ],"#);
        assert_eq!(std::fs::read_to_string(&path).unwrap(), expected);
        assert_eq!(path.metadata().unwrap().permissions().mode() & 0o777, 0o640);

        let mut draft = ShiftDraft::open(&Runtime::default(), key).unwrap();
        draft.shift.plans[0].periods.remove(0);
        for i in 1..=3 {
            draft.add(i);
        }
        draft.save(&mut settings, 0, false).unwrap();
        let result = read(&path).unwrap();
        assert_eq!(
            result["plans"][0]["rooms"]["period"],
            json!([["22:15", "06:00"]])
        );
        assert_eq!(result["plans"][0]["period"], json!([["08:00", "10:00"]]));
        assert_eq!(result["plans"][1]["period"], json!([["06:00", "11:59"]]));
        assert_eq!(result["plans"][2]["period"], json!([["12:00", "17:59"]]));
        assert_eq!(result["plans"][3]["period"], json!([["18:00", "23:59"]]));
        assert_eq!(result["plans"][3]["name"], "还未排班");
    }

    #[test]
    fn copy_failure_leaves_the_original_and_task_unchanged() {
        let original = json!({"plans":[{"period":[["08:00","16:00"]]}]});
        let path = home().join("排班.json");
        write_json(&path, &original).unwrap();
        let key = path.to_str().unwrap();
        let mut draft = ShiftDraft::open(&Runtime::default(), key).unwrap();
        let mut settings = schedule(key);
        let before = settings.current().tasks[0].params.clone();
        std::fs::create_dir(home().join("settings.json")).unwrap();
        assert!(save_shift_selection(&mut settings, 0).is_err());
        assert_eq!(settings.current().tasks[0].params, before);
        draft.offset(TimeDelta::minutes(-15));
        assert!(draft.save(&mut settings, 0, true).is_err());
        assert_eq!(settings.current().tasks[0].params, before);
        assert_eq!(read(&draft.source), Some(original));
        assert_eq!(home().join("custom_infrast").read_dir().unwrap().count(), 0);
    }
}
