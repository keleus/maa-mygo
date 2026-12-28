//! Import the Windows workspace without starting a worker or contacting the
//! site. FilePath is relative to MaaWpfGui's base directory. Only a sibling
//! config/copilot cache copied alongside gui.new.json may supply local files.
use super::{Book, Entry, Kind, LIMIT, Maps, source};
use crate::editor::values;
use anyhow::{Context, Result, ensure};
use serde_json::{Value, json};
use std::{collections::HashSet, path::Path};

fn get<'a>(value: &'a Value, current: &str, legacy: &str) -> &'a Value {
    value.get(current).unwrap_or(&value[legacy])
}

fn cached(dir: &Path, path: &str) -> Option<Value> {
    let normalized = path.replace('\\', "/");
    let path = normalized.strip_prefix("config/").unwrap_or(&normalized);
    let name = path.strip_prefix("copilot/")?;
    if name.is_empty() || name.contains('/') || !name.to_ascii_lowercase().ends_with(".json") {
        return None;
    }
    let folder = dir.join("copilot");
    let file = folder.join(name);
    if folder.is_symlink() || file.is_symlink() {
        return None;
    }
    source::read_file(&file).ok()
}

impl Book {
    pub fn from_windows(
        data: &Value,
        directory: Option<&Path>,
        missing: &mut usize,
    ) -> Result<Self> {
        if data.is_null() {
            return Ok(Self::default());
        }
        ensure!(data.is_object(), "Windows 自动战斗配置格式错误");
        let mut book = Self::default();
        let settings = &mut book.options;
        let index = get(data, "SelectFormation", "select_formation")
            .as_u64()
            .filter(|v| (1..=4).contains(v))
            .unwrap_or(1);
        let use_index = get(data, "UseFormation", "use_formation") == true;
        let mode = get(data, "SupportMode", "support_mode");
        settings["support_unit_usage"] = json!(if mode == 3 || mode == "Random" {
            3
        } else if mode == 1 || mode == "WhenNeeded" {
            1
        } else {
            0
        });
        settings["formation_index"] = json!(if use_index { index } else { 0 });
        settings["loop_times"] = json!(
            get(data, "LoopTimes", "loop_times")
                .as_u64()
                .filter(|n| (1..=9999).contains(n))
                .unwrap_or(1)
        );
        let extra = values(get(data, "UserAdditional", "user_additional"))
            .iter()
            .filter_map(|op| {
                let name = get(op, "Name", "name").as_str()?.trim();
                if name.is_empty() {
                    return None;
                }
                let skill = get(op, "Skill", "skill").as_i64().unwrap_or(0).clamp(0, 3);
                let mut extra = json!({"name":name,"skill":skill});
                if let Some(module) = get(op, "Module", "module")
                    .as_i64()
                    .filter(|v| (-1..=5).contains(v))
                {
                    extra["module"] = json!(module);
                }
                Some(extra)
            })
            .collect::<Vec<_>>();
        if !extra.is_empty() {
            settings["user_additional"] = Value::Array(extra);
            book.skip_additional =
                get(data, "EnableUserAdditional", "enable_user_additional") != true;
        }
        // UseFormation selects a party number. Windows' auto-formation checkbox
        // itself is transient. Keep the user's party intact until they enable it.
        settings["formation"] = json!(false);
        let items = get(data, "TaskList", "task_list");
        ensure!(
            items.is_null() || items.is_array(),
            "Windows 作业列表格式错误"
        );
        ensure!(
            values(items).len() <= LIMIT,
            "Windows 作业列表超过 {LIMIT} 项"
        );
        let maps = Maps::default();
        for item in values(items) {
            let path = get(item, "FilePath", "file_path")
                .as_str()
                .unwrap_or_default();
            let id = get(item, "CopilotId", "copilot_id")
                .as_u64()
                .and_then(|n| u32::try_from(n).ok())
                .filter(|n| *n > 0);
            let name = get(item, "Name", "name")
                .as_str()
                .unwrap_or_default()
                .trim();
            let local = directory.and_then(|dir| cached(dir, path));
            let filename = if let Some(data) = &local {
                source::local_copy(data).context("无法保存 Windows 本地作业")?
            } else if let Some(id) = id {
                format!("maa://{id}")
            } else {
                *missing += 1;
                continue;
            };
            let mut row = if let Some(data) = &local {
                maps.describe(data, filename)
            } else {
                let kind = if path
                    .rsplit(['/', '\\'])
                    .next()
                    .is_some_and(|s| s.starts_with("mem_"))
                    || name.starts_with("mem_")
                {
                    Kind::Paradox
                } else {
                    Kind::Normal
                };
                let title = format!("作业 #{} · 等待下载", id.unwrap_or_default());
                Entry::new(filename, name.into(), title, kind)
            };
            row.windows_id = id;
            row.checked = get(item, "IsChecked", "is_checked") != false;
            if row.kind == Kind::Normal {
                row.is_raid = get(item, "IsRaid", "is_raid") == true;
                if get(item, "IsNavNameOverride", "is_nav_name_override") == true {
                    row.nav_name_override = name.into();
                }
            }
            if !name.is_empty() {
                row.stage = name.into();
            }
            book.items.push(row);
        }
        book.multi = !book.items.is_empty();
        book.validate()?;
        Ok(book)
    }

    pub fn missing_sources(&self) -> Vec<Value> {
        let mut seen = HashSet::new();
        self.items
            .iter()
            .filter(|e| e.needs_download() && seen.insert(&e.filename))
            // The Windows list already includes all difficulty variants.
            .map(|e| json!({"filename":e.filename, "is_raid":false}))
            .collect()
    }

    /// Restore missing files in place, preserving duplicates, order and each
    /// row's own difficulty. Only an explicit refresh may replace a local copy.
    pub fn update_previews(&mut self, rows: &[Entry], replace: Option<&str>) -> Result<()> {
        for row in rows {
            let id = row.site_id().context("无法识别在线作业编号")?;
            for current in self.items.iter_mut().chain(&mut self.single) {
                if current.site_id() != Some(id)
                    || !(current.needs_download()
                        || replace == Some(&current.filename)
                        || current.filename == row.filename)
                {
                    continue;
                }
                current.stage.clone_from(&row.stage);
                current.title.clone_from(&row.title);
                current.filename.clone_from(&row.filename);
                current.windows_id = None;
                current.kind = row.kind;
                if row.kind != Kind::Normal {
                    current.is_raid = false;
                    current.nav_name_override.clear();
                }
            }
        }
        self.validate()
    }
}
