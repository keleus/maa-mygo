use super::*;
use crate::model::{Settings, home, write_json};
use std::{fs, path::Path, sync::atomic::Ordering};

fn maps() -> Maps {
    let mut m = Maps::from_overview(&json!({
        "stage":{"levelId":"obt/main/level_main_01-07", "stageId":"main_01-07","code":"1-7","name":"暴君"},
        "memory":{"stageId":"mem_12fce_1","code":"悖论·12F","name":"记忆"},
        "sss":{"stageId":"lt_01-01","code":"LT-1","name":"第一层"}
    }));
    m.register_operator("芬", 3);
    m.register_operator("阿米娅", 5);
    m.register_operator("棘刺", 6);
    m.register_character("char_009_12fce", "12F", 2);
    m
}

fn ordinary(difficulty: u8) -> Value {
    json!({"stage_name":"main_01-07","difficulty":difficulty,
        "doc":{"title":"主线 · 1-7","details":"部署后等结算 BV1ab234cd56"},
        "opers":[{"name":"棘刺","skill":3,"requirements":{"elite":2,"level":60,"module":1,"skill_level":10}}],
        "groups":[{"name":"先锋","opers":[{"name":"芬","skill":1},{"name":"香草"}]}],
        "actions":[{"type":"SpeedUp"}]})
}

fn sss() -> Value {
    json!({"type":"SSS","stage_name":"在建地块","equipment":["A","A","B","B","A","A","A","A"],
        "buff":"应急补给","strategy":"强化","tool_men":{"Warrior":2,"Caster":0,"辅助":3},
        "drops":["芬","先锋"],"blacklist":["布丁"],"doc":{"title":"保全 派驻示例"},
        "stages":[{"stage_name":"lt_01-01","strategies":[],"draw_as_possible":true,"actions":[{"type":"Deploy"}]}]})
}

fn cached(name: &str, value: &Value) {
    write_json(&home().join("copilot").join(format!("{name}.json")), value).unwrap();
}

fn file(name: &str) -> Entry {
    maps().describe(&ordinary(1), name.into())
}

fn batch(sources: &[Value], multi: bool) -> Result<Batch> {
    Loader {
        runtime: &Runtime::default(),
        stop: &AtomicBool::new(false),
        refresh: false,
    }
    .batch(&maps(), sources, multi, true)
}

fn compile(t: &mut Task) -> Result<()> {
    resolve(t, &Runtime::default(), &maps(), &AtomicBool::new(false))
}

#[test]
fn parses_codes_links_lists_and_pasted_documents_without_joining_lines() {
    for input in [
        "prts://123",
        "maA://00123",
        "123",
        "https://prts.plus/operation/123?from=share",
        "https://zoot.plus/#/operation/123",
        "https://www.prts.plus/?copilotId=123",
    ] {
        assert_eq!(canonical(input).unwrap(), "maa://123");
    }
    for input in [
        "S123",
        "s/123",
        "PrTs://s123",
        "maa://s123",
        "maa://s/123",
        "https://zoot.plus/set/123",
    ] {
        assert_eq!(canonical(input).unwrap(), "maa://s123");
    }
    assert_eq!(
        inputs("120\r\n121， prts://s123; 124、maa://125").unwrap(),
        [
            "maa://120",
            "maa://121",
            "maa://s123",
            "maa://124",
            "maa://125"
        ]
    );
    assert_eq!(
        inputs("/tmp/带 空格，语句.json\nold file.json").unwrap(),
        ["/tmp/带 空格，语句.json", "old file.json"]
    );
    let doc = serde_json::to_string_pretty(&ordinary(1)).unwrap();
    assert_eq!(inputs(&format!("\u{feff}{doc}")).unwrap(), [doc]);
    for invalid in [
        "0",
        "s0",
        "prts://",
        "maa://s-1",
        "prts://4294967296",
        "prts://s/",
        "https://example.org/operation/3",
        "https://prts.plus.evil.invalid/operation/13",
        "prts://12x",
        "1 2 3 bad",
    ] {
        assert!(inputs(invalid).is_err(), "{invalid}");
    }
    assert!(inputs(&"1\n".repeat(LIMIT + 1)).is_err());
    assert!(inputs(&"/a.json\n".repeat(LIMIT + 1)).is_err());
}

#[test]
fn cached_sets_preserve_order_duplicates_difficulty_and_old_array_format() {
    cached("1", &ordinary(3));
    cached("2", &ordinary(2));
    cached("3", &ordinary(0));
    cached("s8", &json!([2, "1", 2]));
    cached(
        "s9",
        &json!({"name":"活动 EX","description":"按顺序打","copilot_ids":[3,1]}),
    );
    let data = batch(&[json!("prts://s8"), json!("s9"), json!("3")], false).unwrap();
    assert!(data.multi && data.note.contains("活动 EX"));
    assert_eq!(
        data.rows
            .iter()
            .map(|e| (&e.filename[6..], e.is_raid))
            .collect::<Vec<_>>(),
        [
            ("2", true),
            ("1", false),
            ("1", true),
            ("2", true),
            ("3", false),
            ("1", false),
            ("1", true),
            ("3", false)
        ]
    );
    let mut t = Task::new("Copilot");
    t.params["filename"] = json!("prts://s9");
    compile(&mut t).unwrap();
    assert_eq!(values(&t.params["copilot_list"]).len(), 3);
    assert!(t.params.get("filename").is_none() && t.params.get("loop_times").is_none());
    assert_eq!(t.params["copilot_list"][2]["id"], 2);
    assert!(!t.params["copilot_list"][0]["is_raid"].as_bool().unwrap());
}

#[test]
fn task_compilation_preserves_row_indices_and_only_opens_checked_files() {
    cached("1", &ordinary(3));
    let mut b = Book::default();
    let rows = batch(
        &[
            json!({"filename":"1","is_raid":false}),
            json!({"filename":"1","nav_name_override":"EX-1","is_raid":true}),
        ],
        true,
    )
    .unwrap();
    b.accept(rows, false).unwrap();
    b.items[0].checked = false;
    b.items[0].filename = "/missing.json".into();
    b.options =
        json!({"loop_times":5,"use_sanity_potion":true,"formation":true,"formation_index":3});
    let mut t = b.task().unwrap();
    assert_eq!(t.params["copilot_list"][0]["id"], 1);
    assert_eq!(t.params["copilot_list"][0]["filename"], "maa://1");
    compile(&mut t).unwrap();
    let row = &t.params["copilot_list"][0];
    assert_eq!(row["id"], 1);
    assert_eq!(row["nav_name_override"], "EX-1");
    assert_eq!(row["is_raid"], true);
    assert_eq!(row["filename"], json!(home().join("copilot/1.json")));
    assert!(row.get("checked").is_none());
    assert!(t.params.get("loop_times").is_none());
    assert_eq!(t.params["use_sanity_potion"], true);
    assert_eq!(b.items[1].filename, "maa://1");
    b.items[1].checked = false;
    assert!(b.task().is_err());
    let mut old = Task::new("Copilot");
    old.params = json!({"copilot_list":[{"checked":false,"filename":"/bad.json"},"1"]});
    compile(&mut old).unwrap();
    assert_eq!(values(&old.params["copilot_list"]).len(), 2);
}

#[test]
fn interprets_stage_ids_and_rejects_mixed_active_kinds() {
    let maps = maps();
    for name in ["main_01-07", "obt/main/level_main_01-07", "1-7", "暴君"] {
        let row = maps.describe(&json!({"stage_name":name}), String::new());
        assert_eq!(row.stage, "1-7");
        assert_eq!(row.kind, Kind::Normal);
    }
    cached("10", &json!({"stage_name":"mem_12fce_1","actions":[]}));
    cached("11", &ordinary(0));
    let mut b = Book::default();
    b.accept(batch(&[json!("10"), json!("11")], false).unwrap(), false)
        .unwrap();
    assert_eq!(b.items[0].kind, Kind::Paradox);
    assert_eq!(b.items[0].stage, "12F");
    assert!(b.task().is_err());
    b.items[1].checked = false;
    let mut task = b.task().unwrap();
    assert_eq!(task.kind, "ParadoxCopilot");
    compile(&mut task).unwrap();
    assert_eq!(task.params["list"][0]["id"], 0);
    assert!(task.params["list"][0].get("is_raid").is_none());
    assert!(task.params.get("formation").is_none());
    let mut wrong = Task::new("Copilot");
    wrong.params["filename"] = json!("10");
    assert!(
        compile(&mut wrong)
            .unwrap_err()
            .to_string()
            .contains("悖论")
    );
}

#[test]
fn protects_builtin_paths_and_rebinds_them_to_an_installed_overlay() {
    let mut rt = Runtime {
        core: "v6.23.5".into(),
        ..Default::default()
    };
    let library_dir = rt.root().join("resource/copilot");
    write_json(&library_dir.join("常驻/首选.json"), &sss()).unwrap();
    write_json(&library_dir.join("old/第1期/往期.json"), &sss()).unwrap();
    write_json(&library_dir.join("bad.json"), &json!({})).unwrap();
    let key = "builtin://常驻/首选.json";
    assert_eq!(
        source::path(&rt, key).unwrap(),
        library_dir.join("常驻/首选.json")
    );
    let items = library(&rt, &maps());
    assert_eq!(items.len(), 2);
    assert!(!items[0].old && items[1].old && items[0].search.contains("应急补给"));
    let out = rt.root().join("resource/outside.json");
    write_json(&out, &ordinary(1)).unwrap();
    std::os::unix::fs::symlink(&out, library_dir.join("alias.json")).unwrap();
    for bad in [
        "builtin://../outside.json",
        "builtin:///abs.json",
        "builtin://alias.json",
        "builtin://常驻/../常驻/首选.json",
        "local://../outside",
        "file:///bad.json",
    ] {
        assert!(source::path(&rt, bad).is_err(), "{bad}");
    }
    rt.resource = "2026-12-27 17:00:00".into();
    let top = rt
        .layers()
        .pop()
        .unwrap()
        .join("resource/copilot/常驻/首选.json");
    let mut fresh = sss();
    fresh["doc"]["title"] = json!("更新后的作业");
    write_json(&top, &fresh).unwrap();
    assert_eq!(source::path(&rt, key).unwrap(), top);
    let rows = library(&rt, &maps());
    assert_eq!(rows.len(), 2);
    assert_eq!(rows[0].entry.title, "更新后的作业");
    let view = Preview::read(&rt, &maps(), key).unwrap();
    assert_eq!(view.entry.kind, Kind::Sss);
    assert_eq!(view.map, "lt_01-01");
    let info = format!("{:?}", view.info);
    assert!(!info.contains("布丁"));
    assert_eq!(
        view.preferences,
        [
            ("招募与装备优先级", "芬、先锋".into()),
            ("排除名单", "布丁".into())
        ]
    );
    for detail in [
        "应急补给",
        "强化",
        "近卫 × 2",
        "辅助 × 3",
        "A   A   B   B",
        "lt_01-01",
    ] {
        assert!(info.contains(detail), "{info}");
    }
    assert!(!info.contains("术师 × 0"));
}

#[test]
fn handles_sss_as_a_single_file_without_formation_or_potions() {
    cached("4", &sss());
    cached("5", &ordinary(0));
    let mut b = Book::default();
    b.accept(batch(&[json!("prts://4")], false).unwrap(), false)
        .unwrap();
    b.options =
        json!({"formation":true,"assist_operbox":true,"loop_times":3,"use_sanity_potion":true});
    let task = b.task().unwrap();
    assert_eq!(task.kind, "SSSCopilot");
    assert_eq!(task.params, json!({"filename":"maa://4","loop_times":3}));
    assert!(batch(&[json!("4")], true).unwrap().multi);
    b.accept(batch(&[json!("4"), json!("5")], false).unwrap(), false)
        .unwrap();
    assert!(b.task().is_err());
    let mut invalid = Task::new("SSSCopilot");
    invalid.params["filename"] = json!("s2");
    assert!(catalog::validate(&invalid).is_err());
}

#[test]
fn a_collection_of_sss_operations_runs_only_one_explicit_selection() {
    cached("4", &sss());
    cached("5", &sss());
    cached("s6", &json!([4, 5]));
    let mut book = Book::default();
    book.accept(batch(&[json!("prts://s6")], false).unwrap(), false)
        .unwrap();
    assert_eq!(book.items.len(), 2);
    assert!(book.multi && book.selection_warning().unwrap().contains("保全"));
    assert!(book.task().is_err());
    book.items[0].checked = false;
    book.options = json!({"loop_times":2, "use_sanity_potion":true, "formation":true});
    let mut t = book.task().unwrap();
    assert_eq!(t.kind, "SSSCopilot");
    assert_eq!(t.params, json!({"filename":"maa://5", "loop_times":2}));
    compile(&mut t).unwrap();
    assert_eq!(t.params["filename"], json!(home().join("copilot/5.json")));
    let mut direct_queue = Task::new("Copilot");
    direct_queue.params["filename"] = json!("s6");
    assert!(compile(&mut direct_queue).is_err());
}

#[test]
#[ignore = "downloads a public collection with SSS and a formation-only operation"]
fn public_sss_set_live() {
    let mut book = Book::default();
    let collection = batch(&[json!("prts://s48629")], false).unwrap();
    book.accept(collection, false).unwrap();
    assert!(book.task().is_err());
    let rt = Runtime::default();
    let mut count = 0;
    for i in 0..book.items.len() {
        let row = &book.items[i];
        let preview = Preview::read(&rt, &maps(), &row.filename).unwrap();
        if row.kind != Kind::Sss {
            if preview.actions == 0 {
                assert!(preview.warnings.iter().any(|s| s.contains("没有战斗步骤")));
            }
            continue;
        }
        assert!(!preview.operators.is_empty() && preview.actions > 0);
        println!("{} · {} · {} 步", row.filename, row.stage, preview.actions);
        for (j, r) in book.items.iter_mut().enumerate() {
            r.checked = i == j;
        }
        let mut task = book.task().unwrap();
        assert_eq!(task.kind, "SSSCopilot");
        compile(&mut task).unwrap();
        count += 1;
    }
    assert!(count > 0);
}

#[test]
fn validation_cancellation_and_size_limits_leave_the_original_book_intact() {
    cached("1", &ordinary(3));
    cached("s2", &json!(vec![1; 101]));
    let mut b = Book {
        multi: true,
        items: vec![file("1"); LIMIT],
        ..Default::default()
    };
    let before = b.clone();
    assert!(
        b.accept(batch(&[json!("1")], true).unwrap(), false)
            .is_err()
    );
    assert_eq!(before, b);
    assert!(batch(&[json!("s2")], false).is_err());
    let token = AtomicBool::new(true);
    let rt = Runtime::default();
    let loader = Loader {
        runtime: &rt,
        stop: &token,
        refresh: false,
    };
    assert!(
        loader
            .batch(&maps(), &[json!("prts://999")], false, true)
            .err()
            .unwrap()
            .to_string()
            .contains("取消")
    );
    token.store(false, Ordering::Relaxed);
    for data in [
        json!({"actions":[]}),
        json!({"stage_name":"stage"}),
        json!({"stage_name":"sss","stages":[]}),
    ] {
        assert!(source::check(&data).is_err());
    }
    assert!(batch(&[json!("1"), json!("{oops")], true).is_err());
    assert_eq!(before, b);
    for options in [
        json!({"loop_times":0}),
        json!({"formation_index":5}),
        json!({"user_additional":[{"name":"芬","skill":5}]}),
    ] {
        b.options = options;
        assert!(b.validate().is_err());
    }
}

#[test]
fn pasted_json_and_imported_files_survive_removal_and_worker_corrections_are_private() {
    let path = home().join("原始 作业,2.json");
    let mut doc = ordinary(0);
    doc["opers"][0]["requirements"]["elite"] = json!(1);
    doc["groups"][0]["opers"][0]["skill"] = json!(3);
    doc["groups"][0]["opers"][1] = json!({"name":"阿米娅","skill":3});
    doc["actions"] = json!([{"type":"Skill","name":"芬","role":"Pioneer","location":[3,2]},
        {"type":"Click","location":[1,1],"rect":[1,2,3,4]}, {"type":"Deploy","name":"芬","location":[2,3]}]);
    let original = format!("\u{feff}{}", serde_json::to_string_pretty(&doc).unwrap());
    fs::write(&path, &original).unwrap();
    let input = batch(&[json!(path)], false).unwrap();
    let source = &input.rows[0].filename;
    assert!(source.starts_with("local://"));
    assert_eq!(
        source,
        &batch(&[json!(doc.to_string())], false).unwrap().rows[0].filename
    );
    let rt = Runtime::default();
    let view = Preview::read(&rt, &maps(), source).unwrap();
    assert_eq!(view.video.as_deref(), Some("BV1ab234cd56"));
    assert!(view.map_url().ends_with("main_01-07?coord_override=maa"));
    assert!(view.operators[0].1.contains("专 3") && view.operators[0].1.contains("模组 χ"));
    assert!(view.operators[1].0.contains("任选一") && view.operators[1].1.contains("阿米娅"));
    assert!(view.corrections.len() >= 4);
    assert!(view.warnings.is_empty());
    assert_eq!(fs::read_to_string(&path).unwrap(), original);
    fs::remove_file(&path).unwrap();
    let mut b = Book::default();
    b.accept(input, false).unwrap();
    let mut t = b.task().unwrap();
    compile(&mut t).unwrap();
    let written = source::read_file(Path::new(t.params["filename"].as_str().unwrap())).unwrap();
    assert_eq!(written["opers"][0]["requirements"]["elite"], 2);
    assert_eq!(written["groups"][0]["opers"][0]["skill"], 0);
    assert_eq!(written["groups"][0]["opers"][1]["skill"], 3);
    assert!(
        written["actions"][0].get("name").is_none() && written["actions"][0].get("role").is_none()
    );
    assert!(written["actions"][1].get("location").is_none());
    assert_eq!(written["actions"][2]["name"], "芬");
    let saved = source::path(&rt, &b.single.unwrap().filename).unwrap();
    assert_eq!(source::read_file(&saved).unwrap(), doc);
}

#[test]
fn per_profile_book_is_persistent_and_one_off_runs_are_isolated() {
    let mut settings = Settings::default();
    let p = settings.current_mut();
    p.copilot.single = Some(file("maa://123"));
    p.copilot.options = json!({"formation":false,"use_sanity_potion":true,"loop_times":2,
        "user_additional":[{"name":"芬"}],"add_trust":true,"support_unit_name":"山","ignore_requirements":true});
    p.device.launch = "/Applications/example.app".into();
    p.after_queue = crate::completion::AfterAction::Shutdown.into();
    p.notify = true;
    p.back_home = true;
    p.set_push_target(
        crate::push::Channel::Webhook,
        "https://example.invalid/webhook",
    )
    .unwrap();
    let before = json!(p);
    let one = p.copilot.run(p).unwrap();
    assert_eq!(one.id, p.id);
    assert_eq!(one.tasks.len(), 1);
    assert!(
        one.timers.is_empty()
            && one.push.is_empty()
            && !one.notify
            && !one.back_home
            && one.device.launch.is_empty()
    );
    assert_eq!(one.after_queue, crate::completion::AfterQueue::NONE);
    let payload = one.params(&one.tasks[0]);
    assert_eq!(payload["use_sanity_potion"], false);
    assert_eq!(payload["loop_times"], 2);
    for key in [
        "ignore_requirements",
        "add_trust",
        "user_additional",
        "support_unit_name",
    ] {
        assert!(payload.get(key).is_none());
    }
    assert_eq!(json!(p), before);
    let mut copy = p.duplicate("另一份配置".into());
    copy.copilot.single = None;
    settings.profiles.push(copy);
    settings.save(&home()).unwrap();
    let loaded = Settings::load(&home()).unwrap();
    assert_eq!(loaded.current().copilot, settings.current().copilot);
    assert!(loaded.profiles[1].copilot.single.is_none());
}

#[test]
fn windows_import_keeps_positions_and_uses_only_the_adjacent_copilot_cache() {
    let dir = home().join("source");
    let windows = dir.join("gui.new.json");
    let local = dir.join("copilot/a.json");
    write_json(&local, &ordinary(2)).unwrap();
    write_json(&dir.join("outside.json"), &ordinary(1)).unwrap();
    std::os::unix::fs::symlink(&local, dir.join("copilot/linked.json")).unwrap();
    write_json(&windows,&json!({"Current":"旧配置","Configurations":{"旧配置":{"TaskQueue":[],
        "Copilot":{"TaskList":[
            {"Name":"EX-1","CopilotId":42,"FilePath":"C:\\ignored.json","IsRaid":true,"IsChecked":false,"IsNavNameOverride":true},
            {"name":"1-7","file_path":"config\\copilot\\a.json","is_checked":true,"is_raid":false},
            {"FilePath":"copilot/../outside.json"},{"FilePath":"copilot/linked.json"},
            {"Name":"12F","FilePath":"config/copilot/mem_12fce_1.json","CopilotId":65}],
            "UseFormation":true,"SelectFormation":3,"LoopTimes":5,"SupportMode":"Random","EnableUserAdditional":false,
            "UserAdditional":[{"Name":"芬","Skill":1,"Module":4}],"UseSanityPotion":true}}}})).unwrap();
    let (next, note) = crate::import::load(&Settings::default(), &windows).unwrap();
    assert!(note.contains("已迁移 3 份作业") && note.contains("2 份需"));
    let mut b = next.current().copilot.clone();
    assert!(b.multi && b.skip_additional && next.current().tasks.is_empty());
    assert_eq!(b.items[0].filename, "maa://42");
    assert_eq!(b.items[0].nav_name_override, "EX-1");
    assert!(!b.items[0].checked && b.items[0].is_raid);
    assert!(b.items[1].filename.starts_with("local://"));
    assert_eq!(b.items[2].kind, Kind::Paradox);
    assert_eq!(b.options["formation_index"], 3);
    assert_eq!(b.options["support_unit_usage"], 3);
    assert_eq!(b.options["user_additional"][0]["module"], 4);
    assert_eq!(b.options["loop_times"], 5);
    assert_ne!(b.options["use_sanity_potion"], true);
    assert_eq!(b.options["formation"], false);
    assert!(!home().join("copilot/42.json").exists());
    fs::remove_file(&local).unwrap();
    b.items[2].checked = false;
    b.edit(editor::Edit::Set("formation", json!(true))).unwrap();
    let mut t = b.task().unwrap();
    assert!(t.params.get("user_additional").is_none());
    compile(&mut t).unwrap();
    b.skip_additional = false;
    assert_eq!(b.task().unwrap().params["user_additional"][0]["name"], "芬");
}

#[test]
fn windows_files_remain_private_and_missing_codes_restore_in_place() -> Result<()> {
    let dir = home().join("legacy-list");
    let file = dir.join("copilot/saved.json");
    write_json(&file, &ordinary(1))?;
    let src = json!({"TaskList":[
        {"CopilotId":9573,"Name":"1-7","FilePath":"config\\copilot\\saved.json"},
        {"CopilotId":9573,"Name":"EX-1","IsRaid":true,"IsNavNameOverride":true},
        {"CopilotId":9573,"Name":"1-7","IsChecked":false},
        {"CopilotId":9574,"Name":"保全","IsRaid":true,"IsNavNameOverride":true},
        {"CopilotId":9575,"Name":"12F","IsChecked":false}
    ]});
    let mut book = Book::from_windows(&src, Some(&dir), &mut 0)?;
    fs::remove_file(&file)?;
    let private = book.items[0].filename.clone();
    assert!(private.starts_with("local://") && !book.items[0].needs_download());
    assert_eq!(book.items[0].site_id(), Some(9573));
    assert_eq!(
        source::read_file(&source::path(&Runtime::default(), &private)?)?,
        ordinary(1)
    );
    assert!(!home().join("copilot/9573.json").exists());
    assert!(book.task().unwrap_err().to_string().contains("补齐作业"));
    let inputs = book.missing_sources();
    assert_eq!(inputs.len(), 3);
    assert!(inputs.iter().all(|v| v["is_raid"] == false));
    cached("9573", &ordinary(3));
    cached("9574", &sss());
    cached("9575", &json!({"stage_name":"mem_12fce_1","actions":[]}));
    let rows = batch(&inputs, true)?.rows;
    assert_eq!(rows.len(), 3);
    book.update_previews(&rows, None)?;
    assert!(book.missing_sources().is_empty());
    assert_eq!(book.items.len(), 5);
    assert_eq!(book.items[0].filename, private);
    assert!(book.items[1].is_raid && book.items[1].checked);
    assert_eq!(book.items[1].nav_name_override, "EX-1");
    assert!(!book.items[2].checked && !book.items[2].is_raid);
    assert_eq!(book.items[3].kind, Kind::Sss);
    assert!(book.items[3].nav_name_override.is_empty() && !book.items[3].is_raid);
    assert_eq!(book.items[4].kind, Kind::Paradox);
    assert!(book.task().unwrap_err().to_string().contains("保全"));
    book.items[3].checked = false;
    let mut task = book.task()?;
    compile(&mut task)?;
    assert_eq!(task.params["copilot_list"].as_array().unwrap().len(), 2);
    book.update_previews(&rows[..1], Some(&private))?;
    assert_eq!(book.items[0].filename, "maa://9573");
    assert!(book.items[0].windows_id.is_none());
    Ok(())
}

#[test]
fn formation_defaults_are_scoped_to_the_mode_until_explicitly_set() {
    let mut b = Book::default();
    assert_eq!(b.configure().params["formation"], false);
    b.edit(editor::Edit::Set("loop_times", json!(4))).unwrap();
    b.multi = true;
    assert_eq!(b.configure().params["formation"], true);
    b.edit(editor::Edit::Set("use_sanity_potion", json!(true)))
        .unwrap();
    b.multi = false;
    assert_eq!(b.configure().params["formation"], false);
    b.edit(editor::Edit::Set("formation", json!(false)))
        .unwrap();
    b.multi = true;
    assert_eq!(b.configure().params["formation"], false);
    let variants = Maps::from_overview(
        &json!({"a":{"stageId":"main_01-07#f#","code":"1-7"},"b":{"stageId":"main_01-07","code":"1-7"}}),
    );
    assert_eq!(variants.stage_id("1-7"), Some("main_01-07"));
}

#[test]
fn legacy_builtin_names_and_utf8_overlays_refer_to_one_operation() {
    let mut rt = Runtime {
        core: "v6.23.5".into(),
        ..Default::default()
    };
    let legacy = "Θ¢╖τÑ₧σ╖ÑΣ╕Ü/SSS_Θ¢╖τÑ₧σ╖ÑΣ╕Ü.json";
    let key = "雷神工业/SSS_雷神工业.json";
    assert_eq!(source::builtin_key(legacy), key);
    assert_eq!(source::builtin_key(key), key);
    let old = rt.root().join("resource/copilot").join(legacy);
    write_json(&old, &sss()).unwrap();
    let items = library(&rt, &maps());
    assert_eq!(items.len(), 1);
    assert_eq!(items[0].entry.filename, format!("builtin://{key}"));
    assert_eq!(source::path(&rt, &items[0].entry.filename).unwrap(), old);
    rt.resource = "2026-12-28 00:00:00".into();
    let fresh = rt
        .layers()
        .pop()
        .unwrap()
        .join("resource/copilot")
        .join(key);
    let mut replacement = sss();
    replacement["stages"][0]["stage_name"] = json!("第一层");
    replacement["doc"]["title"] = json!("新作业");
    replacement["doc"]["details"] = json!("参考 BV1ab234cd56/?p=7&from=example");
    write_json(&fresh, &replacement).unwrap();
    assert_eq!(library(&rt, &maps()).len(), 1);
    let view = Preview::read(&rt, &maps(), &format!("builtin://{legacy}")).unwrap();
    assert_eq!(view.entry.title, "新作业");
    assert!(view.map_url().ends_with("/lt_01-01?coord_override=maa"));
    assert_eq!(view.video.as_deref(), Some("BV1ab234cd56/?p=7"));
}

#[test]
fn reports_progress_by_source_not_by_difficulty_and_stops_between_operations() {
    cached("901", &ordinary(3));
    cached("902", &ordinary(1));
    cached("s903", &json!([901, 902]));
    let stop = AtomicBool::new(false);
    let rt = Runtime::default();
    let loader = Loader {
        runtime: &rt,
        stop: &stop,
        refresh: false,
    };
    let mut progress = vec![];
    let out = loader
        .batch_with_progress(
            &maps(),
            &[json!("s903"), json!("901")],
            false,
            true,
            |n, total| progress.push((n, total)),
        )
        .unwrap();
    assert_eq!(out.rows.len(), 5);
    assert_eq!(progress.last(), Some(&(3, 3)));
    assert!(progress.contains(&(1, 3)));
    let result = loader.batch_with_progress(&maps(), &[json!("s903")], false, true, |n, _| {
        if n == 1 {
            stop.store(true, Ordering::Relaxed);
        }
    });
    assert!(result.err().unwrap().to_string().contains("取消"));
}

#[test]
fn queue_import_filters_raw_parameters_and_rejects_bad_navigation_and_rosters() {
    let mut task = Task::new("Copilot");
    task.params = json!({"copilot_list":[{"filename":"17","nav_name_override":"EX-1"}],
        "formation":true,"operbox_data_path":"/a/foreign/file","loop_times":2,
        "custom_unknown":{"filename":"unrelated"}});
    let options = options_from_queue(&task);
    assert_eq!(options, json!({"formation":true,"loop_times":2}));
    assert!(validate(&task).is_ok());
    task.params["copilot_list"][0]["nav_name_override"] = json!("EX-1？, EX-2");
    assert!(validate(&task).is_err());
    for options in [
        json!({"filename":"1"}),
        json!({"unknown":1}),
        json!({"user_additional":[{"name":"芬","module":6}]}),
    ] {
        assert!(
            Book {
                options,
                ..Default::default()
            }
            .validate()
            .is_err()
        );
    }
    let mut doc = sss();
    doc["stages"][0]["strategies"] = json!([{"location":[3],"tool_men":{}}]);
    assert!(source::check(&doc).is_err());
    doc["stages"][0]["strategies"][0]["location"] = json!([3, 4]);
    assert!(source::check(&doc).is_ok());
    doc["equipment"][0] = json!("X");
    assert!(source::check(&doc).is_err());
    let mut normal = ordinary(1);
    normal["groups"][0]["opers"][0] = json!({});
    assert!(source::check(&normal).is_err());
}
