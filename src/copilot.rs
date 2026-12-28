//! Independent, per-profile Copilot workspace. A queue card and a one-off run
//! ultimately compile to the same MaaCore parameters. Only the worker resolves
//! a saved source to an absolute path in its selected resource installation.
mod normalize;
mod preview;
pub mod search;
mod source;
mod windows;

use crate::{
    catalog,
    editor::{self, script_item, script_key, values},
    model::{Profile, Task},
    update::Runtime,
};
use anyhow::{Context, Result, ensure};
pub use preview::{Builtin, Maps, Preview, library};
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};
pub use source::{Code, Loader, canonical, code, inputs};
use std::sync::atomic::AtomicBool;

pub const LIMIT: usize = 200;
pub const SITE: &str = "https://zoot.plus/";

fn option_fields() -> impl Iterator<Item = &'static catalog::Field> {
    catalog::spec("Copilot")
        .unwrap()
        .fields
        .iter()
        .filter(|field| !matches!(field.key, "filename" | "copilot_list"))
}

/// Queue cards may carry raw MaaCore options. Only retain editable choices
/// when importing into the workspace, never runtime paths or task sources.
pub fn options_from_queue(task: &Task) -> Value {
    let mut options = json!({});
    for field in option_fields() {
        if let Some(value) = task.params.get(field.key) {
            options[field.key] = value.clone();
        }
    }
    options
}

fn validate_nav(name: &str) -> Result<()> {
    ensure!(
        name.chars().count() <= 96
            && !name.chars().any(char::is_control)
            && !name.contains([
                ':', '\'', ',', '.', '(', ')', '|', '[', ']', '?', '，', '。', '【', '】', '｛',
                '｝', '；', '：'
            ]),
        "导航关卡名请填地图上的关卡编号，如 EX-1，或留空自动识别"
    );
    Ok(())
}

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Deserialize, Serialize)]
pub enum Kind {
    #[default]
    Normal,
    Paradox,
    Sss,
}
impl Kind {
    pub fn task(self) -> &'static str {
        match self {
            Self::Normal => "Copilot",
            Self::Paradox => "ParadoxCopilot",
            Self::Sss => "SSSCopilot",
        }
    }
    pub fn label(self) -> &'static str {
        match self {
            Self::Normal => "普通作业",
            Self::Paradox => "悖论模拟",
            Self::Sss => "保全派驻",
        }
    }
    pub fn hint(self, multi: bool) -> &'static str {
        match (self, multi) {
            (Self::Normal, false) => "从能看到「开始行动」的编队界面开始。自动编队会清空所选编队。",
            (Self::Normal, true) => {
                "从同一区域的关卡地图开始。理智不足、战斗失败或未获三星时会停止。"
            }
            (Self::Sss, _) => {
                "请手动选择导能元件、装备和编队，进入有「开始部署」的关卡详情后再开始。"
            }
            (Self::Paradox, false) => {
                "手动选择技能，停在有「开始模拟」的界面。悖论模拟无需自动编队。"
            }
            (Self::Paradox, true) => "从干员列表开始，核心按顺序查找干员并进入悖论模拟。",
        }
    }
}

#[derive(Clone, Debug, PartialEq, Eq, Deserialize, Serialize)]
pub struct Entry {
    pub filename: String,
    pub stage: String,
    pub title: String,
    pub kind: Kind,
    pub checked: bool,
    pub is_raid: bool,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub nav_name_override: String,
    // Keep the original site ID while using a private Windows file or waiting
    // for the first download. Never populate the site's shared cache from it.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    windows_id: Option<u32>,
    #[serde(skip)]
    id: Option<i32>,
}

impl Entry {
    pub fn new(filename: String, stage: String, title: String, kind: Kind) -> Self {
        Self {
            filename,
            stage,
            title,
            kind,
            checked: true,
            is_raid: false,
            nav_name_override: String::new(),
            windows_id: None,
            id: None,
        }
    }

    pub fn site_id(&self) -> Option<u32> {
        self.windows_id.or_else(|| match code(&self.filename) {
            Ok(Some(Code::One(id))) => Some(id),
            _ => None,
        })
    }

    pub fn needs_download(&self) -> bool {
        self.windows_id.is_some() && !self.filename.starts_with("local://")
    }

    fn item(&self, filename: impl AsRef<str>, id: i32) -> Value {
        let mut v = json!({"filename":filename.as_ref(),"id":id});
        if self.kind == Kind::Normal {
            v["is_raid"] = json!(self.is_raid);
            if !self.nav_name_override.is_empty() {
                v["nav_name_override"] = json!(self.nav_name_override);
            }
        }
        v
    }
}

#[derive(Clone, Debug, PartialEq, Deserialize, Serialize)]
#[serde(default)]
pub struct Book {
    pub multi: bool,
    pub single: Option<Entry>,
    pub items: Vec<Entry>,
    pub options: Value,
    pub skip_additional: bool,
}
impl Default for Book {
    fn default() -> Self {
        Self {
            multi: false,
            single: None,
            items: Vec::new(),
            options: json!({}),
            skip_additional: false,
        }
    }
}
impl Book {
    pub fn empty(&self) -> bool {
        self == &Self::default()
    }
    pub fn validate(&self) -> Result<()> {
        ensure!(self.items.len() <= LIMIT, "作业列表不能超过 {LIMIT} 项");
        for row in self.items.iter().chain(&self.single) {
            ensure!(
                !row.filename.trim().is_empty()
                    && !row.filename.contains('\0')
                    && !matches!(code(&row.filename)?, Some(Code::Set(_))),
                "请重新导入无效作业"
            );
            validate_nav(&row.nav_name_override)?;
            if let Some(id) = row.windows_id {
                ensure!(
                    id > 0
                        && (row.filename.starts_with("local://")
                            || code(&row.filename)? == Some(Code::One(id))),
                    "Windows 作业编号与来源不符"
                );
            }
        }
        ensure!(self.options.is_object(), "自动战斗设置格式错误");
        for (key, value) in self.options.as_object().unwrap() {
            let field = option_fields()
                .find(|f| f.key == key)
                .context("自动战斗设置含未知选项")?;
            field.check(value)?;
        }
        validate_extra(&self.options)
    }

    pub fn selected(&self, index: usize) -> Option<&Entry> {
        if self.multi {
            self.items.get(index)
        } else {
            self.single.as_ref()
        }
    }

    pub fn kind(&self) -> Kind {
        let item = if self.multi {
            self.items.iter().find(|e| e.checked).or(self.items.first())
        } else {
            self.single.as_ref()
        };
        item.map(|r| r.kind).unwrap_or_default()
    }

    // A list may hold different kinds of operations for later use, including
    // SSS sets from the site. Only a compatible selection can become a task.
    pub fn selection_warning(&self) -> Option<&'static str> {
        if self.multi && self.items.iter().any(|r| r.checked && r.needs_download()) {
            return Some("勾选的作业中有未下载的编号，请先点「补齐作业」确认关卡与类型");
        }
        if !self.multi && self.single.as_ref().is_some_and(Entry::needs_download) {
            return Some("请先下载这份作业确认关卡与类型");
        }
        if !self.multi || self.items.is_empty() {
            return None;
        }
        let mut rows = self.items.iter().filter(|r| r.checked);
        let Some(first) = rows.next() else {
            return Some("请至少勾选一份作业");
        };
        for row in rows {
            if row.kind == Kind::Sss || first.kind == Kind::Sss {
                return Some("保全派驻一次只能运行一份，请在预览中点「仅勾选这份」");
            }
            if row.kind != first.kind {
                return Some("普通作业和悖论模拟不能混跑，请只勾选同一类型");
            }
        }
        None
    }

    pub fn configure(&self) -> Task {
        let mut task = Task::new("Copilot");
        // As in MaaWpfGui, a new multi-stage list starts with auto-formation.
        // An explicit user choice always takes precedence.
        task.params["formation"] = json!(self.multi);
        for field in option_fields() {
            if let Some(v) = self.options.get(field.key) {
                task.params[field.key] = v.clone();
            }
        }
        task
    }
    pub fn edit(&mut self, edit: editor::Edit) -> Result<()> {
        let mut task = self.configure();
        let implicit = self.options.get("formation").is_none()
            && !matches!(edit, editor::Edit::Set("formation", _));
        editor::edit(&mut task, edit)?;
        if implicit {
            task.params.as_object_mut().unwrap().remove("formation");
        }
        self.options = task.params;
        self.validate()
    }
    pub fn accept(&mut self, loaded: Batch, replace: bool) -> Result<usize> {
        let Batch {
            mut rows, multi, ..
        } = loaded;
        ensure!(!rows.is_empty(), "没有可导入的作业");
        if multi {
            let start = if replace { 0 } else { self.items.len() };
            ensure!(
                start + rows.len() <= LIMIT,
                "展开后作业列表不能超过 {LIMIT} 项"
            );
            if replace {
                self.items.clear();
            }
            self.items.append(&mut rows);
            self.multi = true;
            Ok(start)
        } else {
            ensure!(rows.len() == 1, "请选择单份作业");
            self.single = rows.pop();
            self.multi = false;
            Ok(0)
        }
    }

    /// Build an explicit snapshot. UI-only fields, unselected files and
    /// settings from an inactive mode must never reach the core.
    pub fn task(&self) -> Result<Task> {
        self.validate()?;
        if let Some(issue) = self.selection_warning() {
            anyhow::bail!(issue);
        }
        let kind = self.kind();
        let mut task = Task::new(kind.task());
        let options = self.configure().params;
        if kind == Kind::Normal {
            task.params = options;
            if self.skip_additional {
                task.params
                    .as_object_mut()
                    .unwrap()
                    .remove("user_additional");
            }
            if self.multi {
                task.params.as_object_mut().unwrap().remove("loop_times");
            } else {
                task.params["use_sanity_potion"] = json!(false);
            }
        } else if kind == Kind::Sss {
            task.params["loop_times"] = options["loop_times"].clone();
        }
        if self.multi && kind != Kind::Sss {
            let mut list = Vec::new();
            for (i, row) in self.items.iter().enumerate().filter(|(_, row)| row.checked) {
                list.push(row.item(&row.filename, i as i32));
            }
            ensure!(!list.is_empty(), "请至少勾选一份作业");
            task.params[script_key(&task.kind)] = Value::Array(list);
        } else {
            let row = if self.multi {
                self.items.iter().find(|r| r.checked)
            } else {
                self.single.as_ref()
            }
            .context("请先导入作业")?;
            task.params["filename"] = json!(row.filename);
        }
        catalog::validate(&task)?;
        Ok(task)
    }

    pub fn run(&self, profile: &Profile) -> Result<Profile> {
        let mut run = profile.clone().without_push();
        let task = self.task()?;
        run.name = format!("{} · {}", profile.name, task.label());
        run.tasks = vec![task];
        run.device.launch.clear();
        run.timers.clear();
        run.notify = false;
        run.after_queue = Default::default();
        run.back_home = false;
        run.reminder_minutes = 0;
        Ok(run)
    }
}

pub struct Batch {
    pub rows: Vec<Entry>,
    pub multi: bool,
    pub note: String,
}

pub fn sources(task: &Task) -> (Vec<Value>, bool) {
    let list = &task.params[script_key(&task.kind)];
    if let Some(rows) = list.as_array() {
        (rows.clone(), true)
    } else {
        (vec![task.params["filename"].clone()], false)
    }
}

pub fn raid_modes(difficulty: &Value) -> &'static [bool] {
    match difficulty.as_u64() {
        Some(3) => &[false, true],
        Some(2) => &[true],
        _ => &[false],
    }
}

impl Loader<'_> {
    /// Process each file in order and retain only small summaries. Publishing
    /// the batch to the settings is a single transaction after every file loads.
    pub fn batch(
        &self,
        maps: &Maps,
        inputs: &[Value],
        list: bool,
        importing: bool,
    ) -> Result<Batch> {
        self.batch_with_progress(maps, inputs, list, importing, |_, _| {})
    }

    pub fn batch_with_progress(
        &self,
        maps: &Maps,
        inputs: &[Value],
        list: bool,
        importing: bool,
        mut progress: impl FnMut(usize, usize),
    ) -> Result<Batch> {
        ensure!(
            !inputs.is_empty() && inputs.len() <= LIMIT,
            "请选择 1 至 {LIMIT} 份作业"
        );
        let mut multi = list || inputs.len() > 1;
        let mut rows = Vec::new();
        let mut notes = Vec::new();
        let mut total = inputs
            .iter()
            .filter(|v| importing || v["checked"] != false)
            .count();
        let mut done = 0;
        for input in inputs {
            let checked = input["checked"] != false;
            if !importing && !checked {
                continue;
            }
            let name = script_item(input).context("作业缺少路径")?;
            multi |= matches!(code(name)?, Some(Code::Set(_)));
            let (expanded, note) = self.expand(name)?;
            if !note.is_empty() {
                notes.push(note);
            }
            ensure!(
                rows.len() + expanded.len() <= LIMIT,
                "展开作业集后超过 {LIMIT} 项"
            );
            total += expanded.len() - 1;
            progress(done, total);
            for file in expanded {
                let mut file = self.load(&file, importing)?;
                if !importing && !maps.normalize(&mut file.data).is_empty() {
                    file.source = source::local_copy(&file.data)?;
                }
                let mut entry = maps.describe(&file.data, file.source);
                ensure!(
                    importing || !multi || entry.kind != Kind::Sss,
                    "「{}」为保全派驻，请作为单个作业导入",
                    entry.stage
                );
                entry.checked = checked;
                entry.nav_name_override = input["nav_name_override"]
                    .as_str()
                    .unwrap_or_default()
                    .trim()
                    .to_owned();
                if !importing {
                    entry.id = input["id"].as_i64().and_then(|v| i32::try_from(v).ok());
                }
                let modes = if !multi || entry.kind != Kind::Normal {
                    &[false][..]
                } else if let Some(raid) = input["is_raid"].as_bool() {
                    if raid { &[true][..] } else { &[false][..] }
                } else {
                    raid_modes(&file.data["difficulty"])
                };
                ensure!(
                    rows.len() + modes.len() <= LIMIT,
                    "展开普通和突袭后超过 {LIMIT} 项"
                );
                for &raid in modes {
                    entry.is_raid = raid;
                    rows.push(entry.clone());
                }
                done += 1;
                progress(done, total);
            }
        }
        ensure!(!rows.is_empty(), "请至少勾选一份作业");
        Ok(Batch {
            rows,
            multi,
            note: notes.join(" · "),
        })
    }
}

pub fn is_task(kind: &str) -> bool {
    matches!(kind, "Copilot" | "ParadoxCopilot" | "SSSCopilot")
}

pub fn is_batch(t: &Task) -> bool {
    !values(&t.params[script_key(&t.kind)]).is_empty()
        || t.params["filename"]
            .as_str()
            .is_some_and(|s| matches!(code(s), Ok(Some(Code::Set(_)))))
}

/// Work on the child process's copy. Never overwrite a code or a built-in
/// resource reference in the saved task with a version-dependent path.
pub fn resolve(task: &mut Task, runtime: &Runtime, maps: &Maps, stop: &AtomicBool) -> Result<()> {
    let (sources, list) = sources(task);
    let batch = Loader {
        runtime,
        stop,
        refresh: false,
    }
    .batch(maps, &sources, list, false)?;
    let mut entries = Vec::new();
    for row in batch.rows {
        ensure!(
            row.kind.task() == task.kind,
            "「{}」是{}，请使用「{}」任务",
            row.stage,
            row.kind.label(),
            catalog::label(row.kind.task())
        );
        let file = source::path(runtime, &row.filename)?;
        if !batch.multi {
            task.params["filename"] = json!(file);
            return Ok(());
        }
        let id = row.id.unwrap_or(if row.kind == Kind::Paradox {
            -1
        } else {
            entries.len() as i32
        });
        entries.push(row.item(file.to_str().context("作业路径无法识别")?, id));
    }
    let params = task.params.as_object_mut().context("作业参数格式错误")?;
    params.remove("filename");
    params.remove("loop_times");
    params.insert(script_key(&task.kind).to_owned(), Value::Array(entries));
    Ok(())
}

pub fn validate(task: &Task) -> Result<()> {
    let p = &task.params;
    let key = script_key(&task.kind);
    let has_file = p["filename"].as_str().is_some_and(|s| !s.trim().is_empty());
    let rows = values(&p[key]);
    ensure!(has_file || !rows.is_empty(), "请选择作业文件或填写列表");
    ensure!(
        !has_file || p.get(key).is_none(),
        "单个作业与作业列表只能设置一项"
    );
    ensure!(rows.len() <= LIMIT, "作业列表不能超过 {LIMIT} 项");
    if task.kind == "SSSCopilot" {
        ensure!(has_file && !is_batch(task), "保全派驻仅支持单个作业");
    }
    if has_file {
        canonical(p["filename"].as_str().unwrap())?;
    } else {
        ensure!(
            rows.iter().any(|v| v["checked"] != false),
            "请至少勾选一份作业"
        );
        for v in rows {
            ensure!(
                ["checked", "is_raid"]
                    .iter()
                    .all(|k| v.get(k).is_none_or(Value::is_boolean)),
                "作业勾选或突袭设置无效"
            );
            if v["checked"] == false {
                continue;
            }
            canonical(script_item(v).context("列表中存在空作业")?)?;
            ensure!(
                v.get("nav_name_override").is_none_or(Value::is_string),
                "导航关卡应为文本"
            );
            validate_nav(v["nav_name_override"].as_str().unwrap_or_default())?;
        }
    }
    if task.kind == "Copilot" && p["formation"] == true {
        if p["support_unit_usage"] == 2 {
            ensure!(
                p["support_unit_name"]
                    .as_str()
                    .is_some_and(|s| !s.trim().is_empty()),
                "请指定要借用的助战干员"
            );
        }
        validate_extra(p)?;
    }
    Ok(())
}

fn validate_extra(p: &Value) -> Result<()> {
    for oper in values(&p["user_additional"]) {
        ensure!(
            oper["name"].as_str().is_some_and(|s| !s.trim().is_empty())
                && oper
                    .get("skill")
                    .is_none_or(|s| s.as_u64().is_some_and(|n| n <= 3)),
            "额外干员需要姓名，技能应为 0 至 3"
        );
        ensure!(
            oper.get("module")
                .is_none_or(|v| v.as_i64().is_some_and(|n| (-1..=5).contains(&n))),
            "额外干员的模组编号应为 -1 至 5"
        );
    }
    Ok(())
}

/// This is only called by the two explicit, confirmed feedback actions.
pub fn rate(id: u32, like: bool) -> Result<()> {
    ensure!(
        !crate::model::background_test() && id > 0,
        "测试中不提交评价"
    );
    let response: Value = search::client()?
        .post("https://prts.maa.plus/copilot/rating")
        .json(&json!({"id":id,"rating":if like {"Like"} else {"Dislike"}}))
        .send()?
        .error_for_status()?
        .json()?;
    ensure!(response["status_code"] == 200, "作业站未接受评价");
    Ok(())
}

#[cfg(test)]
mod tests;
