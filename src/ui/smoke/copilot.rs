//! Only drive our hidden test view. Intercept both jobs synchronously, before
//! Service can start a worker. Local fixtures never access the OS clipboard.
use super::{battle::Action as B, planning::WindowTest, *};
use crate::copilot::Kind;

fn act(action: B) -> Act {
    Act::Battle(action)
}

impl WindowTest<'_> {
    fn battle_type(&mut self, key: &str, text: &str) -> Result<()> {
        self.frame(|ui, w, cx| {
            let input = ui
                .inputs
                .get(key)
                .with_context(|| format!("找不到 {key}"))?
                .0
                .clone();
            input.update(cx, |s, cx| {
                s.focus(w, cx);
                s.set_value(text.to_owned(), w, cx);
            });
            Ok(())
        })
    }

    async fn battle_wait(&mut self) -> Result<()> {
        for _ in 0..120 {
            Timer::after(Duration::from_millis(25)).await;
            let done = self.frame(|ui, _, _| {
                ensure!(
                    ui.battle.error.is_none() && ui.notice.is_none(),
                    "载入作业 · {:?} / {:?}",
                    ui.battle.error,
                    ui.notice
                );
                let entry = ui.profile().copilot.selected(ui.battle.selected);
                Ok(ui.battle.loading.is_none()
                    && (entry.is_none()
                        || ui.battle.preview().is_some_and(|p| {
                            Some(&p.entry.filename) == entry.map(|r| &r.filename)
                        })))
            })?;
            if done {
                return Ok(());
            }
        }
        anyhow::bail!("作业载入超时")
    }

    // A real Run click must construct a single isolated task. Never let that
    // job reach a Service tick, including on an assertion failure.
    fn battle_job(&mut self, verify: bool) -> Result<Task> {
        self.frame(|ui, w, cx| {
            let action = ui.menu_action(Act::Run(if verify { Mode::Verify } else { Mode::Queue }));
            ensure!(action == act(B::Run(verify)));
            ui.dispatch(action, w, cx);
            let job = ui.service.waiting.pop_front();
            let Some(Job::Run(p, mode)) = job else {
                anyhow::bail!("未生成战斗任务 · {:?}", ui.notice)
            };
            ensure!(
                mode == if verify {
                    Mode::BattleVerify
                } else {
                    Mode::Battle
                }
            );
            ensure!(p.tasks.len() == 1 && p.tasks[0].enabled && p.id == ui.profile().id);
            ensure!(
                p.timers.is_empty()
                    && !p.notify
                    && !p.back_home
                    && p.device.launch.is_empty()
                    && p.after_queue == AfterQueue::NONE
                    && p.push.is_empty()
            );
            Ok(p.tasks.into_iter().next().unwrap())
        })
    }
}

pub(super) async fn run(
    weak: &WeakEntity<Desktop>,
    handle: AnyWindowHandle,
    cx: &mut AsyncApp,
) -> Result<()> {
    ensure!(model::background_test());
    let mut t = WindowTest {
        ui: weak,
        handle,
        cx,
    };
    let original = t.frame(|ui, w, cx| {
        if ui.settings.onboarding != Step::Complete {
            ui.dispatch(Act::SkipGuide, w, cx);
        }
        let profile = ui.settings.current_mut();
        profile.after_queue = AfterAction::Shutdown.into();
        profile.notify = true;
        profile.back_home = true;
        profile.device.launch = "/Applications/ShouldNotLaunch.app".into();
        Ok(json!(&profile.tasks))
    })?;
    t.click(Act::Page(Battle))?;
    t.handle
        .update(t.cx, |_, w, _| w.resize(size(px(960.), px(620.))))?;
    Timer::after(Duration::from_millis(150)).await;
    t.frame(|ui, w, cx| {
        ensure!(
            ui.inputs["aux-battle"]
                .0
                .read(cx)
                .focus_handle(cx)
                .is_focused(w),
            "进入战斗页后应能直接粘贴"
        );
        Ok(())
    })?;
    t.click(act(B::Browse))?;
    t.frame(|ui, w, cx| {
        ensure!(
            ui.inputs["aux-battle-query"]
                .0
                .read(cx)
                .focus_handle(cx)
                .is_focused(w)
        );
        Ok(())
    })?;
    t.click(act(B::Filter(crate::copilot::search::Filter::Set)))?;
    t.battle_type("aux-battle-query", "巴别塔")?;
    t.click(act(B::Filter(crate::copilot::search::Filter::Stage)))?;
    t.battle_type("aux-battle-query", "missing-non-existent-stage")?;
    t.key(Enter { secondary: false }).await?;
    for _ in 0..80 {
        if t.frame(|ui, _, _| {
            Ok(ui.inputs.contains_key("aux-battle-query") && ui.battle.site_result_ready())
        })? {
            break;
        }
        Timer::after(Duration::from_millis(25)).await;
    }
    t.frame(|ui,_,_| {
        ensure!(ui.battle.site_result_ready());
        ui.battle.show_search_fixture(&json!({"status_code":200,"data":{"total":100,"has_next":true,"data":[{
            "id":17,"available":true,"uploader":"测试上传人","type":"PRTS",
            "content":json!({"stage_name":"main_01-07","doc":{"title":"很长的标题".repeat(20)}}).to_string()
        }]}}))
    })?;
    t.click_at(|| {
        let row = row_cells("battle-search")?[0];
        ensure!(
            row.size.width > px(240.) && row.size.height >= px(50.) && row.bottom() < px(620.),
            "作业搜索结果越界 · {row:?}"
        );
        Ok(row.center())
    })?;
    t.battle_wait().await?;
    t.frame(|ui, _, _| {
        ensure!(
            ui.battle
                .preview()
                .is_some_and(|v| v.entry.filename == "maa://17")
        );
        Ok(())
    })?;
    std::fs::write(home().join("test-clipboard"), "17\n18")?;
    t.battle_type("aux-battle", "")?;
    t.key(gpui_component::input::Paste).await?;
    t.battle_wait().await?;
    t.frame(|ui, _, _| {
        let b = &ui.profile().copilot;
        ensure!(
            b.multi
                && b.items.len() == 3
                && b.items[0].filename == "maa://17"
                && b.items[1].filename == "maa://18"
        );
        ensure!(b.task()?.params["formation"] == true);
        Ok(())
    })?;
    t.click(act(B::Clear(false)))?;
    t.click(Act::Confirm)?;
    t.click(act(B::Mode(false)))?;
    t.battle_type("aux-battle", "prts://17")?;
    t.key(Enter { secondary: false }).await?;
    t.battle_wait().await?;
    t.frame(|ui, w, _| {
        ensure!(w.viewport_size() == size(px(960.), px(620.)));
        let view = ui.battle.preview().context("回车后未打开作业预览")?;
        ensure!(
            view.entry.stage == "1-7" && view.entry.title == "一份作业" && view.actions == 1,
            "普通作业预览不符 · {:?}",
            view.entry
        );
        ensure!(view.operators[0].0 == "芬" && !ui.profile().copilot.multi);
        Ok(())
    })?;
    t.battle_type("task-loop_times", "3")?;
    t.click(Act::Flag("formation", true))?;
    t.click(Act::Edit(Edit::Set("formation_index", json!(2))))?;
    t.click(Act::Flag("assist_operbox", true))?;
    t.frame(|ui, _, _| {
        let file = home().join("Windows 名册.json");
        let source = json!({"source":"yituliu","syncTime":"2026-06-01T01:02:03.0000000+08:00",
            "own_opers":[{"id":"char_103_angel","name":"能天使","elite":2,"level":90,"potential":3,"own":true,
                "rarity":6,"mainSkillLevel":7,"skills":[{"id":"s1","level":0},{"id":"s2","level":1},{"id":"s3","level":3}],
                "equips":[{"id":"x","type":"X","level":2}]}]});
        model::write_json(&file, &source)?;
        let roster = crate::roster::Imported::read(&file,&ui.service.installed.active)?;
        ui.save_roster(roster)?;
        std::fs::remove_file(file)?;
        ensure!(ui.profile().copilot.options["use_imported_roster"]==true);
        Ok(())
    })?;
    t.frame(|ui, _, _| {
        ensure!(
            ui.roster.owned.contains("char_103_angel") && ui.roster.note.contains("同步于"),
            "名册来源未切换 · {}",
            ui.roster.note
        );
        Ok(())
    })?;
    ensure!(t.battle_job(true)?.params["use_imported_roster"] == true);
    t.click(Act::Edit(Edit::Set("use_imported_roster", json!(false))))?;
    t.frame(|ui, w, cx| {
        ensure!(ui.roster.owned.is_empty());
        for verify in [true, false] {
            ui.dispatch(act(B::Run(verify)), w, cx);
            let queued = ui.service.waiting.pop_front();
            ensure!(queued.is_none());
            ensure!(
                ui.notice
                    .take()
                    .is_some_and(|m| m.contains("先运行干员识别"))
            );
        }
        Ok(())
    })?;
    t.click(Act::Flag("assist_operbox", false))?;
    t.click(Act::Edit(Edit::Add(
        "user_additional",
        json!({"name":"香草","skill":1}),
    )))?;
    t.click(Act::Edit(Edit::Item(
        "user_additional",
        0,
        "skill",
        json!(0),
    )))?;
    let single = t.battle_job(true)?;
    ensure!(single.kind == "Copilot" && single.params["filename"] == "maa://17");
    ensure!(
        single.params["loop_times"] == 3
            && single.params["formation_index"] == 2
            && single.params["formation"] == true
    );
    ensure!(single.params["user_additional"][0]["skill"] == 0);
    t.click(act(B::Additional))?;
    ensure!(t.battle_job(false)?.params.get("user_additional").is_none());
    t.click(act(B::Rate(17, true)))?;
    t.frame(|ui, _, _| {
        ensure!(ui.confirm.is_some());
        Ok(())
    })?;
    t.click(Act::Dismiss)?;
    t.battle_type("aux-battle", "prts://bad")?;
    t.click(act(B::Submit))?;
    t.frame(|ui, w, cx| {
        ensure!(
            ui.battle.error.is_some()
                && ui.profile().copilot.single.as_ref().unwrap().filename == "maa://17"
        );
        ui.dispatch(act(B::Run(false)), w, cx);
        let job = ui.service.waiting.pop_front();
        ensure!(job.is_none() && ui.notice.is_some());
        Ok(())
    })?;
    t.click(act(B::Cancel))?;
    t.frame(|ui, w, cx| {
        ui.dispatch(act(B::Import(vec!["s19".into()])), w, cx);
        ensure!(ui.battle.loading.is_some());
        ui.dispatch(act(B::Cancel), w, cx);
        Ok(())
    })?;
    t.battle_wait().await?;
    t.frame(|ui, _, _| {
        ensure!(ui.profile().copilot.items.is_empty());
        Ok(())
    })?;
    t.battle_type("aux-battle", "prts://s19")?;
    t.click(act(B::Submit))?;
    t.battle_wait().await?;
    t.frame(|ui, _, _| {
        let b = &ui.profile().copilot;
        ensure!(b.multi && b.items.len() == 3 && b.items[2].is_raid && !b.items[1].is_raid);
        let viewport = ui.battle.list_scroll.bounds();
        let first = reorder::observed(battle::LIST, 0).context("未绘制作业列表")?;
        ensure!(
            viewport.contains(&first.center()) && first.size.width > px(240.),
            "列表超出窗口 · {viewport:?} · {first:?}"
        );
        Ok(())
    })?;
    drag(weak, handle, t.cx, battle::LIST, 0, 1, DropAt::Outside).await?;
    drag(weak, handle, t.cx, battle::LIST, 0, 1, DropAt::Target).await?;
    t.click(act(B::Select(1)))?;
    t.battle_type("battle-nav", "ex–1")?;
    t.click(act(B::Raid(1)))?;
    t.click(act(B::Check(0)))?;
    t.click(act(B::Inspect(true)))?;
    t.click(Act::Flag("use_sanity_potion", true))?;
    let list = t.battle_job(false)?;
    let rows = &list.params["copilot_list"];
    ensure!(
        rows.as_array().unwrap().len() == 2
            && rows[0]["id"] == 1
            && rows[0]["nav_name_override"] == "EX-1"
            && rows[0]["is_raid"] == true
            && rows[0]["filename"] == "maa://17",
        "列表未按行编辑 · {rows}"
    );
    ensure!(list.params.get("loop_times").is_none() && list.params["use_sanity_potion"] == true);
    t.click(act(B::Snapshot))?;
    t.frame(|ui, _, _| {
        let saved = &ui.profile().tasks;
        ensure!(json!(&saved[..saved.len() - 1]) == original);
        let appended = saved.last().unwrap();
        ensure!(!appended.enabled && appended.params == list.params);
        Ok(())
    })?;
    let at = t.frame(|ui, _, _| Ok(ui.profile().tasks.len() - 1))?;
    t.click(Act::Page(Queue))?;
    t.click(Act::Select(at))?;
    t.click(act(B::FromQueue))?;
    t.frame(|ui, _, _| {
        ensure!(ui.confirm.is_some());
        Ok(())
    })?;
    t.click(Act::Dismiss)?;
    t.frame(|ui, _, _| {
        ensure!(ui.page == Queue && ui.profile().copilot.items.len() == 3);
        Ok(())
    })?;
    t.click(act(B::FromQueue))?;
    t.click(Act::Confirm)?;
    t.battle_wait().await?;
    t.frame(|ui, _, _| {
        let book = &ui.profile().copilot;
        ensure!(
            ui.page == Battle
                && book.multi
                && book.items.len() == 2
                && book.items[0].nav_name_override == "EX-1"
        );
        ensure!(book.items[0].is_raid && book.options["use_sanity_potion"] == true);
        Ok(())
    })?;
    t.click(act(B::Mode(false)))?;
    t.battle_type("task-loop_times", "3")?;
    t.click(act(B::Mode(true)))?;
    t.click(act(B::Check(1)))?;
    t.click(act(B::Clear(true)))?;
    t.click(Act::Confirm)?;
    t.click(act(B::Select(0)))?;
    t.click(act(B::AsSingle))?;
    ensure!(t.battle_job(false)?.params["loop_times"] == 3);
    t.click(act(B::Append(true)))?;
    t.click(act(B::All(false)))?;
    t.frame(|ui, _, _| {
        ensure!(ui.profile().copilot.task().is_err());
        Ok(())
    })?;
    t.click(act(B::All(true)))?;
    t.click(act(B::Clear(false)))?;
    t.click(Act::Confirm)?;
    let paths = ["带 空格的作业.json", "第二份.json"]
        .into_iter()
        .map(|s| home().join(s).display().to_string())
        .collect();
    t.click(act(B::Import(paths)))?;
    t.battle_wait().await?;
    t.frame(|ui, _, _| {
        ensure!(
            ui.profile().copilot.items.len() == 2
                && ui
                    .profile()
                    .copilot
                    .items
                    .iter()
                    .all(|r| r.filename.starts_with("local://"))
        );
        std::fs::remove_file(home().join("带 空格的作业.json"))?;
        Ok(())
    })?;
    t.click(act(B::Mode(false)))?;
    t.click(act(B::Import(vec!["20".into()])))?;
    t.battle_wait().await?;
    t.frame(|ui, _, _| {
        let view = ui.battle.preview().context("悖论作业未载入")?;
        ensure!(
            view.entry.stage == "12F",
            "未解析悖论干员 · {}",
            view.entry.stage
        );
        Ok(())
    })?;
    ensure!(t.battle_job(false)?.kind == "ParadoxCopilot");
    t.click(act(B::Library))?;
    t.frame(|ui, w, cx| {
        ensure!(
            ui.inputs["aux-builtin"]
                .0
                .read(cx)
                .focus_handle(cx)
                .is_focused(w)
        );
        Ok(())
    })?;
    let mut pick = None;
    for _ in 0..120 {
        Timer::after(Duration::from_millis(25)).await;
        pick = t.frame(|ui, _, _| {
            let Some((_, files)) = &ui.battle.builtins else {
                return Ok(None);
            };
            ensure!(files.iter().any(|f| f.old && f.entry.kind == Kind::Sss));
            Ok(files
                .iter()
                .find(|f| !f.old && f.entry.kind == Kind::Sss)
                .map(|f| f.entry.filename.clone()))
        })?;
        if pick.is_some() {
            break;
        }
    }
    t.click(act(B::Old))?;
    t.battle_type("aux-builtin", "保全")?;
    t.click(act(B::Pick(pick.context("无法读取内置作业")?)))?;
    t.battle_wait().await?;
    t.frame(|ui, _, _| {
        let view = ui.battle.preview().context("未显示保全预览")?;
        ensure!(view.entry.kind == Kind::Sss && view.info.iter().any(|(k, _)| *k == "派驻关卡"));
        Ok(())
    })?;
    let sss = t.battle_job(true)?;
    ensure!(
        sss.kind == "SSSCopilot"
            && sss.params.get("formation").is_none()
            && sss.params["loop_times"] == 3
    );
    t.click(act(B::Append(false)))?;
    t.battle_wait().await?;
    t.frame(|ui, _, _| {
        let book = &ui.profile().copilot;
        ensure!(book.multi && book.selection_warning().is_some() && book.task().is_err());
        Ok(())
    })?;
    t.click(act(B::Only))?;
    t.click(act(B::Inspect(true)))?;
    t.battle_type("task-loop_times", "2")?;
    let selected_sss = t.battle_job(true)?;
    ensure!(
        selected_sss.kind == "SSSCopilot"
            && selected_sss.params["filename"] == sss.params["filename"]
            && selected_sss.params["loop_times"] == 2
            && selected_sss.params.get("copilot_list").is_none()
    );
    t.click(Act::Page(Results))?;
    t.click(Act::Report(Some(Tool::Operators)))?;
    t.click(Act::ViewRoster(true))?;
    t.frame(|ui, _, _| {
        ensure!(ui.roster.owned.contains("char_103_angel"));
        let info = roster::training(&ui.roster.data["own_opers"][0]);
        ensure!(info.contains("技能 7") && info.contains("0 / 1 / 3") && info.contains("X2"));
        Ok(())
    })?;
    t.click(Act::ViewRoster(false))?;
    t.frame(|ui, _, _| {
        ensure!(ui.roster.owned.is_empty());
        model::write_json(
            &home()
                .join("results")
                .join(ui.profile().id.to_string())
                .join("VideoRecognition.json"),
            &json!({"stage_name":"main_01-07","actions":[],"doc":{"title":"录像结果"}}),
        )?;
        Ok(())
    })?;
    t.click(act(B::FromVideo))?;
    t.battle_wait().await?;
    let saved = t.frame(|ui, _, _| {
        ensure!(ui.battle.preview().unwrap().entry.title == "录像结果");
        Ok(ui.profile().copilot.clone())
    })?;
    t.click(Act::NewProfile)?;
    t.click(Act::Save)?;
    t.click(Act::Page(Battle))?;
    t.frame(|ui, _, _| {
        ensure!(ui.profile().copilot.empty() && ui.battle.preview().is_none());
        let windows = json!({"TaskList":[
            {"CopilotId":18,"Name":"EX-1","IsRaid":true,"IsNavNameOverride":true},
            {"CopilotId":18,"Name":"1-8","IsChecked":false},
            {"CopilotId":20,"Name":"12F","IsChecked":false}
        ]});
        ui.settings.current_mut().copilot =
            crate::copilot::Book::from_windows(&windows, None, &mut 0)?;
        ensure!(ui.profile().copilot.selection_warning().is_some());
        Ok(())
    })?;
    t.click(act(B::Restore))?;
    t.battle_wait().await?;
    t.frame(|ui, _, _| {
        let book = &ui.profile().copilot;
        ensure!(book.items.len() == 3 && book.missing_sources().is_empty());
        ensure!(book.items[0].is_raid && book.items[0].nav_name_override == "EX-1");
        ensure!(!book.items[1].is_raid && !book.items[1].checked);
        ensure!(book.items[2].kind == Kind::Paradox && !book.items[2].checked);
        ensure!(
            book.task()?.params["copilot_list"]
                .as_array()
                .unwrap()
                .len()
                == 1
        );
        Ok(())
    })?;
    t.click(Act::Profile(0))?;
    t.frame(|ui, _, _| {
        ensure!(ui.profile().copilot == saved);
        ensure!(Settings::load(&home())?.current().copilot == saved);
        Ok(())
    })?;
    Ok(())
}
