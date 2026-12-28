//! Shared picker and cached snapshot for the two formation editors and Results.
use super::*;
use crate::roster::{Imported, path};
use chrono::{DateTime, Local};
use serde_json::Value;
use std::{collections::HashSet, path::PathBuf, sync::Arc, time::SystemTime};

#[derive(Default)]
pub(super) struct State {
    pub(super) show_imported: bool,
    key: Option<(PathBuf, SystemTime)>,
    pub(super) owned: HashSet<String>,
    pub(super) note: String,
    pub(super) data: Arc<Value>,
}

impl State {
    pub(super) fn load(&mut self, file: PathBuf, imported: bool) {
        let modified = std::fs::metadata(&file).and_then(|m| m.modified()).ok();
        let key = modified.map(|m| (file, m));
        if key.is_some() && key == self.key {
            return;
        }
        self.key = key;
        self.owned.clear();
        self.data = Arc::new(
            self.key
                .as_ref()
                .and_then(|(f, _)| crate::data::read(f))
                .unwrap_or_default(),
        );
        let Some(ops) = self.data["own_opers"]
            .as_array()
            .filter(|ops| !ops.is_empty())
        else {
            self.note = if self.key.is_some() {
                "无法读取名册，请重新获取。"
            } else if imported {
                "请导入 Windows 版同步过练度的 OperBoxData.json。"
            } else {
                "请先在识别工具中识别干员，或导入 Windows 名册。"
            }
            .to_owned();
            return;
        };
        self.owned.extend(ops.iter().filter_map(|op| {
            op["id"]
                .as_str()
                .filter(|id| !id.is_empty())
                .or_else(|| op["name"].as_str())
                .map(str::to_owned)
        }));
        let sync = self.data["syncTime"]
            .as_str()
            .and_then(|s| DateTime::parse_from_rfc3339(s).ok());
        let when = sync
            .map(|d| d.with_timezone(&Local))
            .or_else(|| modified.map(DateTime::from));
        let date = when
            .map(|d| d.format("%Y-%m-%d %H:%M").to_string())
            .unwrap_or_default();
        let label = if sync.is_some() {
            "同步于"
        } else if imported {
            "导入于"
        } else {
            "识别于"
        };
        self.note = format!("{} 名干员 · {label} {date}", ops.len());
    }
}

impl Desktop {
    fn can_import_roster(&self) -> Result<()> {
        let id = self.profile().id;
        ensure!(
            !self.service.active.iter().chain(&self.service.waiting).any(|j|
                matches!(j,Job::Run(run,_) if run.id == id && run.tasks.iter().any(|t|t.enabled && t.kind=="Copilot"))),
            "当前配置还有作业在执行或等待，请在作业结束后更换名册"
        );
        Ok(())
    }

    pub(super) fn save_roster(&mut self, data: Imported) -> Result<()> {
        self.can_import_roster()?;
        let mut next = self.settings.clone();
        let change = Edit::Set("use_imported_roster", json!(true));
        match self.page {
            Results if self.report == Some(Tool::Operators) => (),
            Battle => next.current_mut().copilot.edit(change)?,
            Queue if self.task().is_some_and(|t| t.kind == "Copilot") => {
                crate::editor::edit(&mut next.current_mut().tasks[self.selected], change)?
            }
            _ => anyhow::bail!("请在干员名册或编队设置中导入"),
        }
        let count = data.save(self.profile().id)?;
        self.roster = State::default();
        if self.page == Results {
            self.roster.show_imported = true;
            self.inputs.remove("aux-filter");
        } else {
            next.save(&home())?;
            self.settings = next;
        }
        self.service
            .log(format!("已为当前配置导入 {count} 名干员的练度"));
        Ok(())
    }

    pub(super) fn choose_roster(&self, cx: &mut Context<Self>) -> Result<()> {
        self.can_import_roster()?;
        let profile = self.profile().id;
        let page = self.page;
        let task = self.task().map(|t| t.id);
        let runtime = self.service.installed.active.clone();
        let dialog = cx.prompt_for_paths(PathPromptOptions {
            files: true,
            directories: false,
            multiple: false,
            prompt: Some("导入 OperBoxData.json".into()),
        });
        cx.spawn(async move |weak, cx| {
            let Ok(Ok(Some(mut files))) = dialog.await else {
                return;
            };
            let Some(file) = files.pop() else { return };
            let result = cx
                .background_executor()
                .spawn(async move { Imported::read(&file, &runtime) })
                .await;
            let _ = weak.update(cx, |ui, cx| {
                if ui.page != page
                    || ui.profile().id != profile
                    || (page == Queue && ui.task().map(|t| t.id) != task)
                    || ui.confirm.is_some()
                    || ui.profile_draft.is_some()
                {
                    return;
                }
                if let Err(e) = result.and_then(|data| ui.save_roster(data)) {
                    ui.notice = Some(format!("导入失败 · {e:#}"));
                }
                cx.notify();
            });
        })
        .detach();
        Ok(())
    }

    pub(super) fn roster_choices(&self, imported: bool, cx: &Context<Desktop>) -> Div {
        let p = self.palette;
        let mut choices = row().gap_1p5().flex_wrap();
        for (on, label) in [(false, "本机识别"), (true, "导入的名册")] {
            let act = if self.page == Results {
                Act::ViewRoster(on)
            } else {
                Act::Edit(Edit::Set("use_imported_roster", json!(on)))
            };
            choices = choices.child(
                button(format!("roster-{on}"), label, act, p, cx)
                    .h(px(28.))
                    .px_2()
                    .text_size(px(12.))
                    .when(on == imported, |d| {
                        d.bg(rgb(p.soft))
                            .text_color(rgb(p.accent))
                            .font_weight(FontWeight::SEMIBOLD)
                    }),
            );
        }
        choices.child(
            button("import-roster", "导入…", Act::ImportRoster, p, cx)
                .h(px(28.))
                .px_2()
                .text_size(px(12.)),
        )
    }

    pub(super) fn roster_source(&mut self, task: &Task) -> bool {
        let imported = task.kind == "Copilot"
            && task.params["assist_operbox"] == true
            && task.params["use_imported_roster"] == true;
        self.roster
            .load(path(self.profile().id, imported), imported);
        imported
    }
}

pub(super) fn training(op: &Value) -> String {
    let mut fields = Vec::new();
    if let Some(level) = op["mainSkillLevel"].as_u64().filter(|v| *v > 0) {
        fields.push(format!("技能 {level}"));
    }
    let levels = crate::editor::values(&op["skills"])
        .iter()
        .filter_map(|s| s["level"].as_u64())
        .map(|v| v.to_string())
        .collect::<Vec<_>>();
    if !levels.is_empty() {
        fields.push(format!("专精 {}", levels.join(" / ")));
    }
    let equips = crate::editor::values(&op["equips"])
        .iter()
        .filter(|e| e["level"].as_u64().is_some_and(|v| v > 0))
        .filter_map(|e| Some(format!("{}{}", e["type"].as_str()?.trim(), e["level"])))
        .filter(|s| s.len() > 1)
        .collect::<Vec<_>>();
    if !equips.is_empty() {
        fields.push(format!("模组 {}", equips.join(" / ")));
    }
    fields.join("    ")
}
