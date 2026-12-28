//! Tools run against an ephemeral copy of the current device/profile. There
//! is deliberately no step that inserts a task into the saved queue.
use super::*;
use serde_json::Value;
use std::path::Path;

#[derive(Clone, Copy, PartialEq, Eq, Debug)]
pub(super) enum Tool {
    Depot,
    Operators,
    Recruit,
    Video,
}
use Tool::*;

impl Tool {
    const ALL: [Self; 4] = [Depot, Operators, Recruit, Video];
    pub(super) fn for_task(kind: &str) -> Option<Self> {
        Self::ALL.into_iter().find(|t| t.kind() == kind)
    }
    fn kind(self) -> &'static str {
        match self {
            Depot => "Depot",
            Operators => "OperBox",
            Recruit => "Recruit",
            Video => "VideoRecognition",
        }
    }
    fn title(self) -> &'static str {
        match self {
            Depot => "仓库识别",
            Operators => "干员识别",
            Recruit => "公招标签识别",
            Video => "录像识别",
        }
    }
    fn icon(self) -> I {
        match self {
            Depot => I::Inbox,
            Operators => I::CircleUser,
            Recruit => I::Star,
            Video => I::File,
        }
    }
    fn intro(self) -> &'static str {
        match self {
            Depot => "从游戏首页读取材料库存",
            Operators => "从游戏首页读取干员名册",
            Recruit => "先打开公招标签选择界面",
            Video => "离线解析本地作战录像",
        }
    }
    fn filename(self) -> &'static str {
        match self {
            Depot => "Depot.json",
            Operators => "OperBox.json",
            Recruit => "RecruitResult.json",
            Video => "VideoRecognition.json",
        }
    }
    pub(super) fn task(self, file: Option<&Path>) -> Result<Task> {
        let mut task = Task::new(self.kind());
        if self == Recruit {
            // A zero count asks MaaCore to calculate. An empty selection also
            // prevents the calculator from *tapping* the preferred tags.
            task.params = json!({
                "times":0, "select":[], "confirm":[], "refresh":false,
                "force_refresh":false, "expedite":false, "set_time":false,
                "report_to_penguin":false, "report_to_yituliu":false
            });
            task.name = self.title().into();
        } else if self == Video {
            let path = file.context("请选择作战录像")?;
            ensure!(path.is_file(), "找不到所选录像");
            task.params = json!({"filename":path.to_str().context("无法读取录像路径")?});
        }
        Ok(task)
    }
    fn job(self, source: &Profile, file: Option<&Path>) -> Result<Job> {
        let mut run = source.clone().without_push();
        run.tasks = vec![self.task(file)?];
        run.timers.clear();
        run.device.launch.clear();
        run.notify = false;
        run.back_home = false;
        run.after_queue = AfterQueue::NONE;
        run.reminder_minutes = 0;
        run.name = format!("{} · {}", source.name, self.title());
        Ok(Job::Run(Box::new(run), Mode::Recognition))
    }
}

impl Desktop {
    pub(super) fn recognize(
        &mut self,
        tool: Tool,
        file: Option<&Path>,
        w: &mut Window,
        cx: &mut Context<Self>,
    ) -> Result<()> {
        if !self.service.installed.active.ready() {
            self.page = Updates;
            self.reset_fields();
            anyhow::bail!("请先安装官方运行库");
        }
        ensure!(
            self.service.waiting.is_empty()
                && matches!(
                    self.service.active,
                    None | Some(Job::Update(Update::Auto(..), _))
                ),
            "请等当前操作结束后再识别，以免游戏界面发生变化"
        );
        if tool == Video && file.is_none() {
            let profile = self.profile().id;
            let weak = cx.weak_entity();
            let choice = cx.prompt_for_paths(PathPromptOptions {
                files: true,
                directories: false,
                multiple: false,
                prompt: Some("识别录像".into()),
            });
            w.spawn(cx, async move |cx| {
                if let Ok(Ok(Some(paths))) = choice.await
                    && let Some(path) = paths.first()
                {
                    let _ = cx.update(|w, cx| {
                        let _ = weak.update(cx, |ui, cx| {
                            if ui.profile().id == profile && ui.page == Results {
                                ui.dispatch(Act::Recognize(Video, Some(path.clone())), w, cx);
                            }
                        });
                    });
                }
            })
            .detach();
            return Ok(());
        }
        if tool != Video
            && self.profile().device.needs_screen_capture()
            && !crate::permission::screen_granted()
        {
            anyhow::bail!("系统截图需要屏幕录制权限，请在初始化向导中授权，或改用兼容截图");
        }
        let job = tool.job(self.profile(), file)?;
        self.service.enqueue(job)?;
        self.page = Results;
        self.report = Some(tool);
        if tool == Operators {
            self.roster.show_imported = false;
        }
        self.inputs.remove("aux-filter");
        Ok(())
    }

    fn tool_cards(&self, cx: &Context<Self>) -> Div {
        let p = self.palette;
        let busy = !self.service.waiting.is_empty()
            || !matches!(
                self.service.active,
                None | Some(Job::Update(Update::Auto(..), _))
            );
        let mut cards = div().flex().flex_row().gap_3().flex_none();
        for tool in Tool::ALL {
            let action = if tool == Video {
                "选择录像…"
            } else {
                "开始识别"
            };
            let selected = self.report == Some(tool);
            let tile = panel(p)
                .id(SharedString::from(format!("view-{}", tool.kind())))
                .flex_1()
                .min_w_0()
                .p_3p5()
                .gap_2p5()
                .cursor_pointer()
                .hover(move |s| s.border_color(rgb(p.accent)))
                .when(selected, |s| s.border_color(rgb(p.accent)))
                .child(
                    row()
                        .gap_2()
                        .child(icon(tool.icon(), 18.).text_color(rgb(p.accent)))
                        .child(strong(tool.title(), 14., p.ink)),
                )
                .child(
                    txt(tool.intro(), 12., p.muted)
                        .line_height(px(18.))
                        .flex_1(),
                )
                .child(if busy {
                    row()
                        .h(px(31.))
                        .justify_center()
                        .rounded_md()
                        .bg(rgb(p.tint))
                        .child(txt("任务进行中", 12., p.muted))
                        .into_any_element()
                } else {
                    button(
                        format!("recognize-{}", tool.kind()),
                        action,
                        Act::Recognize(tool, None),
                        p,
                        cx,
                    )
                    .h(px(31.))
                    .w_full()
                    .bg(rgb(p.soft))
                    .text_color(rgb(p.accent))
                    .child(icon(
                        if tool == Video {
                            I::FolderOpen
                        } else {
                            I::ChevronRight
                        },
                        14.,
                    ))
                    .into_any_element()
                })
                .on_click(
                    cx.listener(move |ui, _, w, cx| ui.dispatch(Act::Report(Some(tool)), w, cx)),
                );
            cards = cards.child(tile);
        }
        cards
    }

    pub(super) fn result_page(&mut self, w: &mut Window, cx: &mut Context<Self>) -> Div {
        let p = self.palette;
        let mut body = col()
            .gap_3()
            .flex_none()
            .child(
                row()
                    .gap_2()
                    .child(strong("单次识别", 15., p.ink))
                    .child(txt("仅运行所选工具，不改变任务队列。", 12.5, p.muted).flex_1())
                    .child(
                        button("result-dir", "打开结果目录", Act::Reveal("results"), p, cx)
                            .bg(rgb(p.card))
                            .border_1()
                            .border_color(rgb(p.line))
                            .child(icon(I::FolderOpen, 14.)),
                    ),
            )
            .child(self.tool_cards(cx));
        if let Some(job) = self
            .service
            .active
            .as_ref()
            .or_else(|| self.service.waiting.front())
        {
            let active = self.service.active.is_some();
            body = body.child(
                row()
                    .p_3()
                    .gap_2()
                    .bg(rgb(p.soft))
                    .rounded_lg()
                    .child(strong(
                        if active { "执行中" } else { "等待执行" },
                        13.,
                        p.accent,
                    ))
                    .child(txt(job.title(), 13., p.ink).truncate().flex_1().min_w_0())
                    .child(
                        button("running-details", "运行记录", Act::Page(History), p, cx)
                            .bg(rgb(p.card)),
                    )
                    .when(active && matches!(job, Job::Run(..)), |s| {
                        s.child(
                            button("tool-stop", "停止当前任务", Act::Stop, p, cx)
                                .text_color(rgb(p.danger))
                                .bg(rgb(p.card)),
                        )
                    }),
            );
        }
        let root = home().join("results").join(self.profile().id.to_string());
        let view = self.report;
        let mut path = root.join(view.map_or("StageDrops.json", Tool::filename));
        let imported = view == Some(Operators) && self.roster.show_imported;
        if imported {
            path = crate::roster::path(self.profile().id, true);
        } else if view == Some(Operators) && !path.exists() {
            path = root.join("OperBoxInfo.json");
        }
        let result = if view == Some(Operators) {
            self.roster.load(path.clone(), imported);
            self.roster.data.clone()
        } else {
            std::sync::Arc::new(crate::data::read(&path).unwrap_or_default())
        };
        let modified = std::fs::metadata(&path)
            .and_then(|m| m.modified())
            .ok()
            .map(|s| {
                chrono::DateTime::<chrono::Local>::from(s)
                    .format("%m-%d %H:%M")
                    .to_string()
            });
        let mut tabs = row().gap_1p5().flex_none();
        for (i, (report, label)) in [
            (Some(Depot), "材料库存"),
            (Some(Operators), "干员名册"),
            (Some(Recruit), "公招组合"),
            (Some(Video), "录像结果"),
            (None, "最近掉落"),
        ]
        .into_iter()
        .enumerate()
        {
            tabs = tabs.child(
                button(format!("report-{i}"), label, Act::Report(report), p, cx)
                    .px_2p5()
                    .h(px(29.))
                    .text_size(px(12.5))
                    .bg(rgb(p.card))
                    .text_color(rgb(p.muted))
                    .when(view == report, |s| {
                        s.bg(rgb(p.soft)).text_color(rgb(p.accent))
                    }),
            );
        }
        let modified = modified.filter(|_| view != Some(Operators));
        tabs = tabs.child(div().flex_1()).when_some(modified, |s, t| {
            s.child(txt(format!("更新于 {t}"), 11.5, p.muted))
        });
        let mut panel = panel(p)
            .gap_3()
            .p_4()
            .flex_none()
            .child(tabs)
            .child(divider(p));
        if view.is_none() {
            panel = panel.child(
                row()
                    .gap_2()
                    .child(
                        txt("这里只显示上次结算，历史汇总见作战日报。", 12.5, p.muted)
                            .flex_1()
                            .min_w_0(),
                    )
                    .child(button(
                        "view-daily",
                        "作战日报",
                        Act::Daily(daily::Action::Open),
                        p,
                        cx,
                    )),
            );
        }
        if view == Some(Operators) {
            panel = panel.child(
                row()
                    .gap_3()
                    .flex_wrap()
                    .child(self.roster_choices(imported, cx))
                    .when(!result.is_null(), |r| {
                        r.child(txt(self.roster.note.clone(), 12., p.muted))
                    }),
            );
        }
        if result.is_null() {
            let text = if path.exists() {
                "无法读取上次的结果文件"
            } else {
                match view {
                    Some(Depot) => "暂无材料库存",
                    Some(Operators) => "暂无干员名册",
                    Some(Recruit) => "暂无公招组合",
                    Some(Video) => "暂无录像识别结果",
                    None => "暂无作战掉落",
                }
            };
            let note = match view {
                Some(Depot) => "请停在游戏首页，点击上方「仓库识别」中的开始识别。",
                Some(Operators) if imported => {
                    "请选择 Windows 版同步过练度的 data/OperBoxData.json。"
                }
                Some(Operators) => "请停在游戏首页，点击上方「干员识别」中的开始识别。",
                Some(Recruit) => "打开公招标签页后开始识别。不会选择标签、刷新或确认招募。",
                Some(Video) => "选择本地作战录像即可分析，无需连接模拟器。",
                None => "理智作战记录到掉落后会显示在这里。",
            };
            return body.child(
                panel.child(
                    col()
                        .items_center()
                        .justify_center()
                        .py_8()
                        .gap_2()
                        .child(icon(view.map_or(I::Map, Tool::icon), 28.).text_color(rgb(p.muted)))
                        .child(strong(text, 14., p.ink))
                        .child(txt(note, 12.5, p.muted)),
                ),
            );
        }
        if matches!(view, Some(Depot | Operators)) {
            let hint = if view == Some(Depot) {
                "按材料名或编号搜索"
            } else {
                "按干员名或编号搜索"
            };
            panel = panel.child(
                self.input("aux-filter", "", hint, false, w, cx)
                    .cleanable(true),
            );
        }
        let filter = self.text_value("aux-filter", cx).to_lowercase();
        let matches = |s: &str| s.to_lowercase().contains(&filter);
        let mut count = 0;
        match view {
            Some(Depot) => {
                let mut grid = row().flex_wrap().gap_2();
                for (id, num) in result.as_object().into_iter().flatten() {
                    let name = self.index.items.get(id).unwrap_or(id);
                    if !matches(name) && !matches(id) {
                        continue;
                    }
                    grid = grid.child(pill(format!("{name}  ×  {num}"), p));
                    count += 1;
                }
                panel = panel.child(grid);
            }
            Some(Operators) => {
                for op in result["own_opers"].as_array().into_iter().flatten() {
                    let id = op["id"].as_str().unwrap_or("");
                    let name = op["name"].as_str().unwrap_or(id);
                    if !matches(name) && !matches(id) {
                        continue;
                    }
                    let field =
                        |k: &str| op[k].as_u64().map_or_else(|| "—".into(), |x| x.to_string());
                    panel = panel.child(
                        row()
                            .gap_3()
                            .flex_wrap()
                            .child(strong(name.to_owned(), 13., p.ink).w(px(130.)).truncate())
                            .child(txt(
                                format!(
                                    "精英 {}     等级 {}     潜能 {}",
                                    field("elite"),
                                    field("level"),
                                    field("potential")
                                ),
                                13.,
                                p.muted,
                            ))
                            .when(imported, |r| {
                                r.child(txt(roster::training(op), 12.5, p.accent))
                            }),
                    );
                    count += 1;
                }
            }
            Some(Recruit) => {
                for entry in result["result"].as_array().into_iter().flatten() {
                    let names = entry["opers"]
                        .as_array()
                        .into_iter()
                        .flatten()
                        .filter_map(|v| v["name"].as_str())
                        .collect::<Vec<_>>()
                        .join("、");
                    let tags = entry["tags"]
                        .as_array()
                        .into_iter()
                        .flatten()
                        .filter_map(Value::as_str)
                        .collect::<Vec<_>>()
                        .join(" + ");
                    panel = panel.child(
                        col()
                            .gap_1()
                            .child(
                                row()
                                    .gap_2()
                                    .child(pill(format!("{} ★", entry["level"]), p))
                                    .child(strong(tags, 13., p.ink)),
                            )
                            .child(txt(names, 12.5, p.muted)),
                    );
                    count += 1;
                }
            }
            Some(Video) => {
                let stage = result["stage_name"].as_str().unwrap_or("录像作业");
                let actions = result["actions"].as_array().map_or(0, Vec::len);
                let names = result["opers"]
                    .as_array()
                    .into_iter()
                    .flatten()
                    .filter_map(|op| op["name"].as_str())
                    .collect::<Vec<_>>();
                panel = panel
                    .child(
                        row()
                            .gap_2()
                            .flex_wrap()
                            .child(strong(stage.to_owned(), 16., p.ink).min_w_0().truncate())
                            .child(pill(format!("{} 名干员", names.len()), p))
                            .child(pill(format!("{actions} 步操作"), p))
                            .child(div().flex_1())
                            .child(button("copy-video", "复制作业路径", Act::CopyVideo, p, cx))
                            .child(button(
                                "open-video",
                                "在自动战斗中打开",
                                Act::Battle(battle::Action::FromVideo),
                                p,
                                cx,
                            )),
                    )
                    .when(!names.is_empty(), |s| {
                        s.child(txt(names.join("、"), 13., p.ink))
                    })
                    .child(txt(
                        "作业已保存为 VideoRecognition.json。导入作业任务前请先核对识别结果。",
                        12.5,
                        p.muted,
                    ));
                count += 1;
            }
            None => {
                for entry in result["stats"].as_array().into_iter().flatten() {
                    panel = panel.child(txt(
                        format!(
                            "{} × {}",
                            entry["itemName"].as_str().unwrap_or("?"),
                            entry["quantity"]
                        ),
                        13.,
                        p.ink,
                    ));
                    count += 1;
                }
            }
        }
        if count == 0 {
            panel = panel.child(txt(
                if filter.is_empty() {
                    "这次没有记录到可展示的数据"
                } else {
                    "没有匹配结果"
                },
                13.,
                p.muted,
            ));
        }
        body.child(panel)
    }
}

#[cfg(test)]
mod tests {
    use super::{Job, Mode, Profile, Tool};
    use serde_json::json;

    #[test]
    fn standalone_jobs_ignore_queue_schedule_launch_and_notifications() {
        let mut profile = Profile::new("日常");
        profile.back_home = true;
        profile.after_queue = crate::completion::AfterAction::Shutdown.into();
        profile.notify = true;
        let bark = crate::push::Channel::Bark;
        profile.set_push_target(bark, "testKey").unwrap();
        profile.push.get_mut(&bark).unwrap().enabled = true;
        profile.device.launch = "/Applications/Example.app".into();
        profile.timers[0].enabled = true;
        profile.tasks.clear();
        let before = json!(&profile);
        for tool in [Tool::Depot, Tool::Operators, Tool::Recruit] {
            let Job::Run(job, Mode::Recognition) = tool.job(&profile, None).unwrap() else {
                panic!()
            };
            job.check_run().unwrap();
            assert_eq!(job.id, profile.id);
            assert_eq!(job.tasks.len(), 1);
            let task = &job.tasks[0];
            assert_eq!(task.kind, tool.kind());
            assert!(task.enabled && task.days == [true; 7]);
            assert!(
                job.device.launch.is_empty()
                    && !job.notify
                    && job.push.is_empty()
                    && !job.back_home
                    && job.after_queue == crate::completion::AfterQueue::NONE
                    && job.timers.is_empty()
            );
            if tool == Tool::Recruit {
                let params = job.params(task);
                assert_eq!(params["select"], json!([]));
                assert_eq!(params["confirm"], json!([]));
                assert_eq!(params["times"], 0);
                for key in [
                    "set_time",
                    "expedite",
                    "refresh",
                    "force_refresh",
                    "report_to_penguin",
                    "report_to_yituliu",
                ] {
                    assert_eq!(params[key], false);
                }
            }
        }
        assert_eq!(json!(&profile), before);
    }

    #[test]
    fn offline_video_requires_a_file_and_no_extra_task() {
        let dir = tempfile::tempdir().unwrap();
        let profile = Profile::new("作业");
        assert!(Tool::Video.job(&profile, None).is_err());
        assert!(Tool::Video.job(&profile, Some(dir.path())).is_err());
        let file = dir.path().join("编队 1.mp4");
        std::fs::write(&file, b"test").unwrap();
        let Job::Run(job, Mode::Recognition) = Tool::Video.job(&profile, Some(&file)).unwrap()
        else {
            panic!()
        };
        assert_eq!(job.tasks.len(), 1);
        assert_eq!(job.tasks[0].kind, "VideoRecognition");
        assert_eq!(job.tasks[0].params, json!({"filename":file}));
        job.check_run().unwrap();
    }
}
