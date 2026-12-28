use crate::{
    catalog::{self, SPECS},
    model::{Device, Profile, Settings, Task, Timer},
};
use chrono::{Datelike, Duration, Local, TimeZone};
use serde_json::json;
use std::{collections::HashSet, fs};

#[test]
fn no_automatic_runs_or_paid_refills_by_default() {
    let s = Settings::default();
    s.validate().unwrap();
    s.current().check_run().unwrap();
    assert!(s.next(Local::now()).is_none());
    assert!(s.auto_resource && !s.auto_core);
    let fight = Task::new("Fight");
    for k in ["stone", "medicine", "medicine_expire_days"] {
        assert_eq!(fight.params[k], 0);
    }
    assert_eq!(fight.params["series"], 0);
    assert!(fight.params.get("times").is_none());
}
#[test]
fn schema_and_editor_round_trip() {
    assert_eq!(SPECS.len(), 22);
    let mut ids = HashSet::new();
    for s in SPECS.iter() {
        assert!(ids.insert(s.kind));
        let params = catalog::defaults(s.kind);
        let mut keys = HashSet::new();
        for f in &s.fields {
            assert!(keys.insert(f.key), "{} {}", s.kind, f.key);
            if let Some(value) = params.get(f.key) {
                f.check(value).unwrap();
                assert_eq!(
                    f.parse(&f.display(&params)).unwrap().as_ref(),
                    Some(value),
                    "{}.{}",
                    s.kind,
                    f.key
                );
            }
        }
        assert!(
            params
                .as_object()
                .unwrap()
                .keys()
                .all(|k| keys.contains(k.as_str()))
        );
    }
}
#[test]
fn disabled_incomplete_tasks_do_not_block_the_queue() {
    let mut p = Profile::new("日常");
    let mut script = Task::new("Copilot");
    script.enabled = false;
    p.tasks.push(script);
    p.check_run().unwrap();
    p.tasks.last_mut().unwrap().enabled = true;
    assert!(p.check_run().is_err());
    for t in &mut p.tasks {
        t.enabled = false;
    }
    assert!(p.check_run().is_err());
}
#[test]
fn typed_editor_accepts_chinese_commas_and_limits_numbers() {
    let field = |kind, key| {
        catalog::spec(kind)
            .unwrap()
            .fields
            .iter()
            .find(|f| f.key == key)
            .unwrap()
    };
    assert_eq!(
        field("Recruit", "select")
            .parse("3, 4，5")
            .unwrap()
            .unwrap(),
        json!([3, 4, 5])
    );
    assert_eq!(
        field("Mall", "buy_first")
            .parse("龙门币，招聘许可")
            .unwrap()
            .unwrap(),
        json!(["龙门币", "招聘许可"])
    );
    for (kind, key, bad) in [
        ("Fight", "medicine", "-1"),
        ("Fight", "stone", "2.5"),
        ("Fight", "series", "11"),
        ("Fight", "medicine_expire_days", "8"),
        ("Recruit", "select", "8"),
        ("Recruit", "recruit_limit", "-1"),
        ("Recruit", "recruit_limit", "5"),
        ("Recruit", "recruit_limit", "1.5"),
        ("Infrast", "threshold", "NaN"),
        ("Infrast", "threshold", "1.2"),
        ("Fight", "drops", "[]"),
    ] {
        assert!(field(kind, key).parse(bad).is_err(), "{key}");
    }
}
#[test]
fn profile_isolation_and_channel_bindings() {
    let mut original = Profile::new("白天");
    original.timers[0].enabled = true;
    let mut copy = original.duplicate("夜间".into());
    copy.device.client = "YoStarJP".into();
    copy.tasks[1].params["stage"] = json!("CE-6");
    assert_ne!(copy.id, original.id);
    assert!(!copy.timers[0].enabled);
    assert_eq!(original.tasks[1].params["stage"], "1-7");
    assert_eq!(copy.params(&copy.tasks[0])["client_type"], "YoStarJP");
    assert_eq!(copy.params(&copy.tasks[1])["server"], "JP");
    assert_eq!(original.params(&original.tasks[1])["server"], "CN");
    let mut close = Task::new("CloseDown");
    close.params = json!({"client_type":"Official","enable":false});
    assert_eq!(copy.params(&close), json!({"client_type":"YoStarJP"}));
}
#[test]
fn valid_devices_and_invalid_input() {
    let mut d = Device::default();
    d.validate().unwrap();
    assert_eq!(d.config(), "CompatMac");
    d.gzip = true;
    assert_eq!(d.config(), "Compatible");
    d.touch = "MacPlayTools".into();
    assert_eq!(d.config(), "MacSCK");
    d.validate().unwrap();
    for address in ["", "-a", "127.0.0.1:5555 other", "foo;bar"] {
        d.address = address.into();
        assert!(d.validate().is_err());
    }
}
#[test]
fn schedule_claim_is_persisted_and_coalesced() {
    let dir = tempfile::tempdir().unwrap();
    let mut s = Settings::default();
    let mut t = Timer::new("08:00");
    t.enabled = true;
    s.current_mut().timers = vec![t.clone(), t.clone()];
    let mut other = Profile::new("另一个");
    t.once = true;
    other.timers = vec![t];
    s.profiles.push(other);
    let now = Local
        .with_ymd_and_hms(2026, 12, 28, 8, 0, 35)
        .single()
        .unwrap();
    let jobs = s.claim(now, dir.path()).unwrap();
    assert_eq!(jobs.len(), 2);
    assert_eq!(jobs[0].name, "日常托管");
    assert_eq!(jobs[1].name, "另一个");
    assert!(!s.profiles[1].timers[0].enabled);
    let mut reloaded = Settings::load(dir.path()).unwrap();
    assert!(
        reloaded
            .claim(now + Duration::seconds(5), dir.path())
            .unwrap()
            .is_empty()
    );
    assert_eq!(
        reloaded
            .claim(now + Duration::days(1), dir.path())
            .unwrap()
            .len(),
        1
    );
}
#[test]
fn scheduled_weekdays_and_next_week_wrap() {
    let now = Local
        .with_ymd_and_hms(2026, 12, 28, 8, 0, 35)
        .single()
        .unwrap();
    let mut t = Timer::new("08:00");
    t.enabled = true;
    t.days = [true, false, false, false, false, false, false];
    assert_eq!(now.weekday().num_days_from_monday(), 0);
    assert!(t.due(now));
    assert!(!t.due(now + Duration::days(1)));
    assert!(!t.due(now + Duration::minutes(1)));
    t.last = Some(now.date_naive());
    assert_eq!(
        t.next(now).unwrap().date(),
        now.date_naive() + Duration::days(7)
    );
    t.days = [false; 7];
    assert!(t.valid().is_err());
    t.days[1] = true;
    for bad in ["25:00", "00:60", "8:00", "1", "08:00:00"] {
        t.time = bad.into();
        assert!(t.valid().is_err());
    }
}
#[test]
fn failed_claim_is_not_dispatched() {
    let f = tempfile::NamedTempFile::new().unwrap();
    let now = Local::now();
    let mut s = Settings::default();
    let t = &mut s.current_mut().timers[0];
    t.enabled = true;
    t.time = now.format("%H:%M").to_string();
    assert!(s.claim(now, f.path()).is_err());
    assert!(s.current().timers[0].last.is_none());
}
#[test]
fn corrupt_and_invalid_config_is_never_silently_replaced() {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("settings.json");
    fs::write(&path, b"bad").unwrap();
    assert!(Settings::load(dir.path()).is_err());
    assert_eq!(fs::read(&path).unwrap(), b"bad");
    let mut s = Settings::default();
    s.save(dir.path()).unwrap();
    let original = fs::read(&path).unwrap();
    s.profiles.push(s.current().clone());
    assert!(s.save(dir.path()).is_err());
    assert_eq!(fs::read(path).unwrap(), original);
}
#[test]
fn stock_uses_deficit_and_progress_order_without_spending_stone() {
    let p = json!({"plans":[{"item":"a","target":20,"stage":"1-7"},{"item":"b","target":5,"stage":"CE-6"},{"item":"c","target":10,"stage":"LS-6"}],"sort":true,"first_only":true,"stone":88});
    let tasks = catalog::stock_tasks(&p, &json!({"a":16,"b":1,"c":10})).unwrap();
    assert_eq!(tasks.len(), 1);
    assert_eq!(tasks[0].params["drops"], json!({"b":4}));
    assert_eq!(tasks[0].params["stone"], 0);
    assert!(
        catalog::stock_tasks(&p, &json!({"a":21,"b":5,"c":30}))
            .unwrap()
            .is_empty()
    );
    assert!(catalog::stock_tasks(&p, &json!({"a":-1})).is_err());
    assert!(catalog::stock_tasks(&p, &json!(null)).is_err());
}
#[test]
fn malformed_online_codes_do_not_reach_the_network() {
    let mut t = Task::new("Copilot");
    for code in [
        "maa://0",
        "maa://s",
        "maa://s/-1",
        "maa://not-a-number",
        "maa://3/4",
    ] {
        t.params["filename"] = json!(code);
        assert!(
            crate::copilot::resolve(
                &mut t,
                &Default::default(),
                &Default::default(),
                &Default::default(),
            )
            .is_err()
        );
    }
}

#[test]
fn daily_and_weekly_sync_match_server_resets() {
    use crate::data::due;
    use chrono::Utc;
    let now = Utc
        .with_ymd_and_hms(2026, 12, 27, 20, 0, 0)
        .single()
        .unwrap();
    let prev = Some(now - Duration::minutes(1));
    assert!(due(now, prev, "Official", "daily"));
    assert!(due(now, prev, "Bilibili", "weekly"));
    assert!(!due(now, prev, "YoStarJP", "daily"));
    assert!(!due(now, prev, "YoStarEN", "weekly"));
    assert!(due(now, None, "YoStarJP", "daily"));
    assert!(due(now, prev, "Official", "always"));
    let mut p = Profile::new("sync");
    p.tasks = vec![Task::new("UserDataUpdate")];
    let tasks = crate::data::expand(&p, true);
    assert_eq!(
        tasks.iter().map(|t| &*t.kind).collect::<Vec<_>>(),
        ["OperBox", "Depot"]
    );
}

#[test]
fn chip_inventory_credits_matching_duals_only_with_explicit_opt_in() {
    let mut params = json!({"plans":[{"item":"3212","stage":"PR-C-2","target":8}]});
    let items = json!({"3212":3,"3213":2,"3223":3});
    assert_eq!(
        catalog::stock_tasks(&params, &items).unwrap()[0].params["drops"]["3212"],
        5
    );
    params["count_dual"] = json!(true);
    assert_eq!(
        catalog::stock_tasks(&params, &items).unwrap()[0].params["drops"]["3212"],
        1
    );
    assert!(
        catalog::stock_tasks(&params, &json!({"3213":4}))
            .unwrap()
            .is_empty()
    );
    assert!(catalog::stock_tasks(&params, &json!({"3213":"bad"})).is_err());
}

#[test]
fn older_queues_default_to_every_game_day() {
    let task: Task =
        serde_json::from_value(json!({"kind":"Fight","enabled":true,"params":{"stage":"1-7"}}))
            .unwrap();
    assert_eq!(task.days, [true; 7]);
    let mut p = Profile::new("example");
    p.tasks = vec![task];
    p.check_run().unwrap();
    p.tasks[0].days = [false; 7];
    assert!(p.check_run().is_err());
    p.tasks[0].days = [true; 7];
    p.run_limit_minutes = 10081;
    assert!(p.check_run().is_err());
}

#[test]
fn pre_run_reminder_respects_midnight_once_and_selected_weekdays() {
    let now = Local
        .with_ymd_and_hms(2026, 12, 27, 23, 57, 0)
        .single()
        .unwrap();
    let mut p = Profile::new("早班");
    let mut t = Timer::new("00:02");
    t.enabled = true;
    t.days = [true, false, false, false, false, false, false];
    p.timers = vec![t.clone(), t];
    assert!(p.reminder(now).is_none());
    p.reminder_minutes = 5;
    assert_eq!(p.reminder(now).unwrap(), "早班 将在 00:02 运行");
    assert!(p.reminder(now + Duration::days(1)).is_none());
    for t in &mut p.timers {
        t.last = Some((now + Duration::days(1)).date_naive());
    }
    assert!(p.reminder(now).is_none());
    p.reminder_minutes = 121;
    assert!(p.validate().is_err());
}

#[test]
fn first_run_and_upgrade_preserve_profiles_and_resume_setup() {
    use crate::model::Onboarding;
    let dir = tempfile::tempdir().unwrap();
    let mut existing = Settings::load(dir.path()).unwrap();
    assert_eq!(existing.onboarding, Onboarding::Welcome);
    existing.profiles.push(Profile::new("晚间"));
    existing.selected = 1;
    existing.current_mut().device.client = "txwy".into();
    existing.current_mut().timers[0].enabled = true;
    let mut old = serde_json::to_value(&existing).unwrap();
    old.as_object_mut().unwrap().remove("onboarding");
    crate::model::write_json(&dir.path().join("settings.json"), &old).unwrap();
    let mut upgraded = Settings::load(dir.path()).unwrap();
    assert_eq!(upgraded.onboarding, Onboarding::Welcome);
    for s in [
        Onboarding::Runtime,
        Onboarding::Device,
        Onboarding::Permissions,
        Onboarding::Test,
        Onboarding::Complete,
    ] {
        upgraded.onboarding = s;
        upgraded.save(dir.path()).unwrap();
        let restored = Settings::load(dir.path()).unwrap();
        assert_eq!(restored.onboarding, s);
        assert_eq!(restored.selected, 1);
        assert_eq!(
            serde_json::to_value(&restored.profiles).unwrap(),
            old["profiles"]
        );
    }
}
#[test]
fn permissions_follow_the_actual_device_and_screenshot_mode() {
    let mut d = Device::default();
    assert!(!d.needs_screen_capture());
    d.touch = "MacPlayTools".into();
    assert!(d.needs_screen_capture());
    for mode in ["MacBGR", "CompatMac"] {
        d.capture = mode.into();
        assert!(!d.needs_screen_capture());
    }
    assert!(!Profile::new("日常").notify);
}

#[test]
fn roguelike_modes_and_seasonal_settings_follow_theme() {
    use crate::editor::{Edit::Set, edit};
    let mut t = Task::new("Roguelike");
    let p = Profile::new("校验");
    for (theme, mode) in [
        ("Sami", 5),
        ("Sarkaz", 10001),
        ("JieGarden", 20001),
        ("BlackFlow", 30003),
    ] {
        edit(&mut t, Set("theme", json!(theme))).unwrap();
        assert_eq!(t.params["mode"], 0);
        edit(&mut t, Set("mode", json!(mode))).unwrap();
        assert_eq!(t.params["mode"], mode);
        if theme == "Sami" {
            t.params["expected_collapsal_paradigms"] = json!(["去量化"]);
        }
        if theme == "JieGarden" {
            assert_eq!(t.params["find_playTime_target"], 1);
        }
    }
    assert_eq!(t.params["blackflow_start_animals"], json!([]));
    let v = p.params(&t);
    assert_eq!(v["blackflow_start_rewards"], 0);
    assert!(v.get("expected_collapsal_paradigms").is_none());
    assert!(v.get("find_playTime_target").is_none());
    assert!(v.get("blackflow_start_reward_priority").is_none());
    t.params["difficulty"] = json!(16);
    t.params["roles"] = json!("灵活部署");
    edit(&mut t, Set("theme", json!("Phantom"))).unwrap();
    assert_eq!(t.params["difficulty"], -1);
    assert!(t.params.get("roles").is_none());
    assert!(p.params(&t).get("blackflow_start_rewards").is_none());
}
#[test]
fn blackflow_animals_control_extra_rewards() {
    use crate::editor::{Edit::*, edit};
    let mut t = Task::new("Roguelike");
    edit(&mut t, Set("theme", json!("BlackFlow"))).unwrap();
    edit(&mut t, Set("mode", json!(30003))).unwrap();
    let k = "blackflow_start_animals";
    let serpent = Add(k, json!("swaddled_feathered_serpent"));
    edit(&mut t, serpent.clone()).unwrap();
    assert!(edit(&mut t, serpent).is_err());
    edit(&mut t, Reward(64)).unwrap();
    edit(&mut t, Reward(2)).unwrap();
    assert_eq!(t.params["blackflow_start_rewards"], 66);
    edit(&mut t, Remove(k, 0)).unwrap();
    assert_eq!(t.params["blackflow_start_rewards"], 2);
    for _ in 0..2 {
        edit(&mut t, Add(k, json!("swaddled_cat"))).unwrap();
    }
    assert!(edit(&mut t, Add(k, json!("swaddled_dog"))).is_err());
}
#[test]
fn ordered_items_and_mall_blacklist_are_exclusive() {
    use crate::editor::{Edit::*, edit};
    let mut t = Task::new("Mall");
    let k = "buy_first";
    edit(&mut t, Add(k, json!("家具零件"))).unwrap();
    assert_eq!(t.params["blacklist"], json!([]));
    edit(&mut t, Move(k, 2, 0)).unwrap();
    assert_eq!(t.params[k][0], "家具零件");
    assert!(edit(&mut t, Add(k, json!("家具零件"))).is_err());
    edit(&mut t, Toggle("blacklist", json!("龙门币"))).unwrap();
    assert_eq!(t.params[k], json!(["家具零件", "招聘许可"]));
    assert!(edit(&mut t, Move(k, 3, 0)).is_err());
    assert!(edit(&mut t, Add(k, json!(""))).is_err());
}
#[test]
fn fight_priority_moves_and_removes_the_primary_without_changing_limits() {
    use crate::editor::{Edit::*, FIGHT_STAGES, choose_fight_stage, edit, ordered_values};
    let mut task = Task::draft("Fight");
    assert!(ordered_values(&task.params, FIGHT_STAGES).is_empty());
    assert!(choose_fight_stage(&mut task, "CE-6".into(), true).is_err());
    choose_fight_stage(&mut task, "CE-6".into(), false).unwrap();
    for code in ["CA-5", "1-7"] {
        choose_fight_stage(&mut task, code.into(), true).unwrap();
    }
    task.params["times"] = json!(3);
    task.params["series"] = json!(2);
    let original = task.params.clone();
    for code in ["", "CE-6", "CA-5"] {
        assert!(choose_fight_stage(&mut task, code.into(), true).is_err());
    }
    assert!(choose_fight_stage(&mut task, "".into(), false).is_err());
    assert!(edit(&mut task, Move(FIGHT_STAGES, 0, 3)).is_err());
    assert!(edit(&mut task, Remove(FIGHT_STAGES, 3)).is_err());
    assert_eq!(task.params, original);

    edit(&mut task, Move(FIGHT_STAGES, 0, 2)).unwrap();
    assert_eq!(task.params["stage"], "CA-5");
    assert_eq!(task.params["backup_stages"], json!(["1-7", "CE-6"]));
    edit(&mut task, Move(FIGHT_STAGES, 2, 0)).unwrap();
    assert_eq!(task.params, original);
    choose_fight_stage(&mut task, "1-7".into(), false).unwrap();
    assert_eq!(task.params["stage"], "1-7");
    assert_eq!(task.params["backup_stages"], json!(["CE-6", "CA-5"]));
    assert!(task.params.get(FIGHT_STAGES).is_none());
    catalog::validate(&task).unwrap();

    edit(&mut task, Remove(FIGHT_STAGES, 0)).unwrap();
    assert_eq!(task.params["stage"], "CE-6");
    assert_eq!(task.params["backup_stages"], json!(["CA-5"]));
    edit(&mut task, Remove(FIGHT_STAGES, 1)).unwrap();
    assert!(task.params.get("backup_stages").is_none());
    assert_eq!(task.params["stage"], "CE-6");
    assert_eq!(task.params["series"], 2);
    assert_eq!(task.params["times"], 3);
    choose_fight_stage(&mut task, String::new(), false).unwrap();
    assert!(ordered_values(&task.params, FIGHT_STAGES).is_empty());
    catalog::validate(&task).unwrap();
}

#[test]
fn recruitment_preview_observes_exclusive_and_short_duration_tags() {
    let pool = json!({"operators":[
        {"rarity":1,"name":"Lancet-2","tags":["支援机械","治疗"]},
        {"rarity":3,"name":"安赛尔","tags":["医疗干员","治疗"]},
        {"rarity":6,"name":"闪灵","tags":["高级资深干员","治疗","医疗干员"]}
    ]});
    let tags = [
        "支援机械".into(),
        "治疗".into(),
        "高级资深干员".into(),
        "医疗干员".into(),
    ];
    let rows = crate::choices::calculate(&pool, &tags);
    assert_eq!(rows[0].stars, 6);
    assert!(rows.iter().all(|r| r.tags.split(" + ").count() <= 3));
    assert_eq!(
        rows.iter().find(|r| r.tags == "治疗").unwrap().names,
        "安赛尔"
    );
    assert!(rows.iter().any(|r| r.stars == 1 && r.names == "Lancet-2"));
}
#[test]
fn read_only_recruit_never_confirms_or_spends() {
    let mut t = Task::new("Recruit");
    t.params["times"] = json!(0);
    t.params["recruit_limit"] = json!(2);
    t.params["expedite"] = json!(true);
    let v = Profile::new("识别").params(&t);
    assert_eq!(v["confirm"], json!([]));
    for k in ["refresh", "expedite", "set_time"] {
        assert_eq!(v[k], false);
    }
    t.params["recruitment_time"] = json!({"3":460,"6":540});
    assert!(catalog::validate(&t).is_ok());
    for x in [0, 59, 462, 541] {
        t.params["recruitment_time"]["4"] = json!(x);
        assert!(catalog::validate(&t).is_err());
    }
}
#[test]
fn operator_progress_rejects_invalid_targets_and_allows_skips() {
    let mut t = Task::new("OperProgress");
    t.params["plans"] = json!([{"name":"芬","skill_level":2},{"name":"维什戴尔","elite":2,"skill_mastery":[0,0,3]}]);
    catalog::validate(&t).unwrap();
    for plan in [
        json!({"name":"","elite":2}),
        json!({"name":"芬","skill_level":1}),
        json!({"name":"芬","elite":0}),
        json!({"name":"芬","skill_mastery":[0,4,0]}),
        json!({"name":"芬","skill_mastery":[1,2]}),
    ] {
        t.params["plans"][0] = plan;
        assert!(catalog::validate(&t).is_err());
    }
}
#[test]
fn scripts_preserve_order_and_legacy_paradox_ids() {
    use crate::editor::{Edit::*, edit};
    let mut t = Task::new("Copilot");
    t.params["filename"] = json!("42");
    edit(&mut t, Script(vec!["s8".to_owned()])).unwrap();
    assert!(t.params.get("filename").is_none());
    assert_eq!(t.params["copilot_list"][0]["filename"], "maa://42");
    assert_eq!(t.params["copilot_list"][1]["filename"], "maa://s8");
    edit(&mut t, Item("copilot_list", 0, "is_raid", json!(true))).unwrap();
    edit(&mut t, Move("copilot_list", 0, 1)).unwrap();
    assert_eq!(t.params["copilot_list"][1]["is_raid"], true);
    catalog::validate(&t).unwrap();
    t.params["filename"] = json!("also.json");
    assert!(catalog::validate(&t).is_err());
    let mut paradox = Task::new("ParadoxCopilot");
    let folder = tempfile::tempdir().unwrap();
    let old = folder.path().join("old.json");
    let new = folder.path().join("new.json");
    for path in [&old, &new] {
        crate::model::write_json(path, &json!({"stage_name":"mem_12fce_1","actions":[]})).unwrap();
    }
    paradox.params["list"] = json!([old,{"filename":new,"id":23}]);
    crate::copilot::resolve(
        &mut paradox,
        &Default::default(),
        &Default::default(),
        &Default::default(),
    )
    .unwrap();
    assert_eq!(paradox.params["list"][0]["id"], -1);
    assert_eq!(paradox.params["list"][1]["id"], 23);
}
#[test]
fn per_plan_refill_overrides_global_default_and_inventory_updates_use_incremental_drops() {
    let mut stock = json!({"a":20,"b":5});
    let input = json!({"medicine":3,"plans":[{"item":"a","target":21,"stage":"1-7","medicine":0,"stone":1},{"item":"b","target":10,"stage":"1-7"}]});
    let tasks = catalog::stock_tasks(&input, &stock).unwrap();
    assert_eq!(tasks[0].params["medicine"], 0);
    assert_eq!(tasks[0].params["series"], 1);
    assert_eq!(tasks[0].params["stone"], 1);
    assert_eq!(tasks[1].params["medicine"], 3);
    assert_eq!(tasks[1].params["stone"], 0);
    assert!(
        crate::data::inventory_delta(
            &mut stock,
            &json!([{"itemId":"a","quantity":2},{"itemId":"b","quantity":1}])
        )
        .unwrap()
    );
    assert_eq!(stock, json!({"a":22,"b":6}));
    let remaining = catalog::stock_tasks(&input, &stock).unwrap();
    assert_eq!(remaining.len(), 1);
    assert_eq!(remaining[0].params["drops"]["b"], 4);
    let mut t = Task::new("Fight");
    t.params["inventory_target"] = json!(true);
    t.params["drops"] = json!({"a":21,"b":10});
    let now = crate::data::to_deficit(&t, &stock).unwrap().unwrap();
    assert_eq!(now.params["drops"], json!({"b":4}));
    assert!(
        crate::data::to_deficit(&t, &json!({"a":30,"b":10}))
            .unwrap()
            .is_none()
    );
    assert!(crate::data::inventory(tempfile::tempdir().unwrap().path()).is_err());
}
#[test]
fn frontend_policy_keys_do_not_reach_maacore() {
    let p = Profile::new("本地设置");
    for (kind, keys) in [
        ("Infrast", vec!["plan_by_time", "cycle_plan"]),
        ("Mall", vec!["visit_friends_once", "credit_fight_once"]),
        ("Fight", vec!["inventory_target", "extend_medicine"]),
        ("Copilot", vec!["assist_operbox", "use_imported_roster"]),
    ] {
        let mut t = Task::new(kind);
        for k in keys {
            t.params[k] = json!(true);
            assert!(p.params(&t).get(k).is_none());
        }
    }
}
#[test]
fn shift_periods_support_midnight_and_whole_end_minutes() {
    use chrono::NaiveTime;
    let dir = tempfile::tempdir().unwrap();
    let file = dir.path().join("schedule.json");
    fs::write(&file,json!({"title":"表","plans":[{"name":"夜班","period":[["22:00","06:59"]]},{"name":"日班","period":[["07:00","21:59"]]}]}).to_string()).unwrap();
    let shift = crate::choices::Shift::read(&file, String::new()).unwrap();
    for (h, m, expected) in [(0, 0, 0), (6, 59, 0), (7, 0, 1), (21, 59, 1), (22, 0, 0)] {
        let at = NaiveTime::from_hms_opt(h, m, 59).unwrap();
        assert_eq!(
            shift.plans.iter().position(|p| p.covers(at)),
            Some(expected)
        );
    }
    let rt = crate::update::Runtime::default();
    assert!(crate::choices::shift_path(&rt, "builtin://../outside.json").is_err());
    let mut params = json!({"filename":file,"plan_index":2});
    assert!(crate::choices::resolve_shift(&rt, &mut params, false).is_err());
}

#[test]
fn blackflow_flight_scopes_and_restores_the_original_team() {
    let p = Profile::new("黑流");
    let mut t = Task::new("Roguelike");
    t.params = json!({"theme":"BlackFlow","mode":0,"blackflow_flight":true,"squad":"指挥分队","roles":"随心所欲","core_char_list":[{"name":"芬"}],"blackflow_strategy":"ending2"});
    let payload = p.params(&t);
    assert_eq!(payload["squad"], "特勤分队");
    assert_eq!(payload["core_char_list"][0]["name"], "机械师");
    assert!(payload.get("blackflow_strategy").is_none());
    assert!(payload.get("blackflow_flight").is_none());
    t.params["blackflow_flight"] = json!(false);
    assert_eq!(p.params(&t)["squad"], "指挥分队");
    assert_eq!(p.params(&t)["blackflow_strategy"], "ending2");
    t.params["mode"] = json!(30003);
    t.params["blackflow_prep_flight"] = json!(true);
    let payload = p.params(&t);
    assert_eq!(payload["core_char_list"][0]["name"], "芬");
    assert_eq!(
        payload["collectible_mode_core_char_list"][0]["name"],
        "机械师"
    );
}
#[test]
fn tag_switches_suspend_without_destroying_user_lists() {
    let p = Profile::new("标签");
    let mut t = Task::new("Recruit");
    t.params["prefer_enabled"] = json!(false);
    t.params["preserve_enabled"] = json!(false);
    t.params["first_tags"] = json!(["先锋干员"]);
    let v = p.params(&t);
    assert_eq!(v["preserve_tags"], json!([]));
    assert_eq!(v["first_tags"], json!([]));
    t.params["prefer_enabled"] = json!(true);
    t.params["preserve_enabled"] = json!(true);
    assert_eq!(p.params(&t)["preserve_tags"], json!(["支援机械"]));
    assert_eq!(p.params(&t)["first_tags"], json!(["先锋干员"]));
}
#[test]
fn annihilation_names_round_trip_as_case_sensitive_core_codes() {
    for (name, code) in [
        ("切尔诺伯格", "Chernobog@Annihilation"),
        ("龙门外环", "LungmenOutskirts@Annihilation"),
        ("龙门市区", "LungmenDowntown@Annihilation"),
    ] {
        assert_eq!(crate::stages::normalize(name), code);
        assert_eq!(crate::stages::normalize(&code.to_lowercase()), code);
        assert_eq!(crate::stages::annihilation_name(code), Some(name));
    }
}

#[test]
fn new_cards_are_off_and_do_not_copy_the_starter_examples() {
    for spec in SPECS.iter() {
        let draft = Task::draft(spec.kind);
        assert!(!draft.enabled && draft.name.is_empty());
        assert_eq!(draft.days, [true; 7]);
        assert_ne!(draft.id, Task::draft(spec.kind).id);
        for field in &spec.fields {
            if let Some(value) = draft.params.get(field.key) {
                field.check(value).unwrap();
            }
        }
    }
    let fight = Task::draft("Fight");
    for key in ["stage", "times", "backup_stages", "drops"] {
        assert!(fight.params.get(key).is_none());
    }
    assert_eq!(fight.params["series"], 0);
    assert_eq!(fight.params["medicine"], 0);
    assert_eq!(fight.params["stone"], 0);
    let recruit = Task::draft("Recruit");
    assert_eq!(recruit.params["times"], 0);
    assert_eq!(recruit.params["confirm"], json!([]));
    assert_eq!(recruit.params["select"], json!([]));
    assert_eq!(recruit.params["refresh"], false);
    assert!(recruit.params.get("preserve_tags").is_none());
    assert_eq!(Task::draft("Mall").params["buy_first"], json!([]));
    assert_eq!(Task::draft("Mall").params["blacklist"], json!([]));
    assert_eq!(Task::draft("Infrast").params["facility"], json!([]));
    assert_eq!(Task::draft("SwitchTheme").params["themes"], json!([]));
    let mut step = Task::draft("SingleStep");
    assert!(step.params["details"].get("stage_name").is_none());
    assert!(crate::catalog::validate(&step).is_err());
    crate::editor::edit(
        &mut step,
        crate::editor::Edit::Set("subtype", json!("action")),
    )
    .unwrap();
    assert_eq!(step.params["details"]["actions"], json!([]));
    assert!(crate::catalog::validate(&step).is_err());
    step.params["details"]["actions"] = json!([{"type":"SpeedUp"}]);
    crate::catalog::validate(&step).unwrap();
    let starter = Settings::default();
    assert_eq!(starter.current().tasks[1].params["stage"], "1-7");
    assert_eq!(starter.current().tasks[1].params["series"], 0);
    assert!(starter.current().tasks[1].params.get("times").is_none());
}

#[test]
fn fight_defaults_and_saved_limits_reach_the_core_unchanged() {
    let profile = Profile::new("作战");
    for task in [Task::new("Fight"), Task::draft("Fight")] {
        catalog::validate(&task).unwrap();
        let params = profile.params(&task);
        assert_eq!(params["series"], 0);
        assert!(params.get("times").is_none());
        assert!(task.summary().contains("不限次数"));
    }

    let mut legacy = Task::draft("Fight");
    legacy.params = json!({"stage":"1-7","times":4});
    let params = profile.params(&legacy);
    assert_eq!(params["series"], 0);
    assert_eq!(params["times"], 4);
    assert!(legacy.params.get("series").is_none());

    let saved: Task = serde_json::from_value(json!({
        "kind":"Fight", "enabled":true, "params":{"stage":"CE-6","series":1,"times":6}
    }))
    .unwrap();
    for task in [saved.duplicate(), saved] {
        let params = profile.params(&task);
        assert_eq!(params["series"], 1);
        assert_eq!(params["times"], 6);
    }
}

#[test]
fn blank_profiles_keep_global_preferences_but_no_local_jobs_or_devices() {
    let mut s = Settings {
        dark: true,
        menu_bar: true,
        prevent_sleep: false,
        auto_resource: false,
        auto_core: true,
        core_channel: crate::update::Channel::Beta,
        update_hours: 14,
        ..Default::default()
    };
    s.current_mut().device.client = "YoStarKR".into();
    s.current_mut().device.address = "other:5432".into();
    s.current_mut().notify = true;
    s.current_mut().timers[0].enabled = true;
    let before = json!(s.current());
    s.profiles.push(Profile::blank("空白"));
    s.selected = 1;
    let fresh = s.current();
    assert!(fresh.tasks.is_empty() && fresh.timers.is_empty());
    assert_eq!(fresh.device, Device::default());
    assert!(!fresh.notify && !fresh.back_home);
    assert_ne!(fresh.id, s.profiles[0].id);
    s.current_mut().device.address = "mine:1234".into();
    s.save(&crate::model::home()).unwrap();
    let saved = Settings::load(&crate::model::home()).unwrap();
    assert_eq!(before, json!(saved.profiles[0]));
    assert_eq!(saved.current().device.address, "mine:1234");
    assert!(saved.dark && saved.menu_bar && !saved.prevent_sleep);
    assert!(saved.auto_core && !saved.auto_resource && saved.update_hours == 14);
    assert_eq!(saved.core_channel, crate::update::Channel::Beta);
}

fn at_hour(hour: u32) -> chrono::DateTime<Local> {
    Local
        .with_ymd_and_hms(2026, 12, 28, hour, 0, 4)
        .single()
        .unwrap()
}
fn scheduled(time: &str, tasks: Option<&[&Task]>) -> Timer {
    let mut timer = Timer::new(time);
    timer.enabled = true;
    timer.task_ids = tasks.map(|tasks| tasks.iter().map(|t| t.id).collect());
    timer
}

#[test]
fn three_daily_runs_can_target_all_then_infrast_then_all() {
    let dir = crate::model::home();
    let mut s = Settings::default();
    let profile = s.current_mut();
    let base = &profile.tasks[3];
    profile.timers = vec![
        scheduled("08:00", None),
        scheduled("12:00", Some(&[base])),
        scheduled("18:00", None),
    ];
    let original = json!(profile.tasks);
    let all = ["StartUp", "Fight", "Recruit", "Infrast", "Award"];
    for (hour, expected) in [(8, &all[..]), (12, &["Infrast"][..]), (18, &all[..])] {
        let now = at_hour(hour);
        let jobs = s.claim(now, &dir).unwrap();
        assert_eq!(jobs.len(), 1);
        let job = &jobs[0];
        job.check_run().unwrap();
        assert_eq!(job.id, s.current().id);
        assert!(job.timers.is_empty());
        assert_eq!(
            job.tasks
                .iter()
                .map(|t| t.kind.as_str())
                .collect::<Vec<_>>(),
            expected
        );
        s = Settings::load(&dir).unwrap();
        assert_eq!(json!(s.current().tasks), original);
        assert!(s.claim(now, &dir).unwrap().is_empty());
    }
    assert!(
        s.current()
            .timers
            .iter()
            .all(|t| t.last == Some(at_hour(8).date_naive()))
    );
    assert_eq!(
        s.claim(at_hour(12) + Duration::days(1), &dir).unwrap()[0]
            .tasks
            .len(),
        1
    );
}

#[test]
fn explicit_timer_ids_survive_copies_reordering_and_renaming_but_not_deletion() {
    let mut s = Settings::default();
    let p = s.current_mut();
    let mut duplicate = p.tasks[3].duplicate();
    assert!(!duplicate.enabled);
    assert_ne!(duplicate.id, p.tasks[3].id);
    duplicate.enabled = true;
    p.timers = vec![scheduled("12:00", Some(&[&duplicate]))];
    p.tasks.push(duplicate);
    let last = p.tasks.len() - 1;
    p.tasks.swap(0, last);
    p.tasks[0].name = "中午基建".into();
    p.tasks[0].days[0] = false;
    let copy = p.duplicate("副本".into());
    assert_ne!(copy.tasks[0].id, p.tasks[0].id);
    assert!(!copy.timers[0].enabled && copy.timers[0].last.is_none());
    assert!(copy.timers[0].includes(&copy.tasks[0]));
    assert!(!copy.timers[0].includes(&p.tasks[0]));
    let dir = crate::model::home();
    let job = s.claim(at_hour(12), &dir).unwrap().remove(0);
    assert_eq!(job.tasks.len(), 1);
    assert_eq!(job.tasks[0].title(), "中午基建");
    assert!(!job.tasks[0].days[0]);
    s.current_mut().remove_task(0);
    let timer = &s.current().timers[0];
    assert!(!timer.enabled && timer.task_ids.as_ref().unwrap().is_empty());
    assert!(s.current().check_timer(timer).is_err());
    s.save(&dir).unwrap();
    let mut s = Settings::load(&dir).unwrap();
    s.current_mut().timers[0].enabled = true;
    s.current_mut().tasks.push(Task::new("Infrast"));
    assert!(
        s.claim(at_hour(12) + Duration::days(1), &dir)
            .unwrap()
            .is_empty()
    );
}

#[test]
fn same_minute_subsets_merge_in_queue_order_without_activating_disabled_tasks() {
    let mut s = Settings::default();
    let p = s.current_mut();
    p.timers = vec![
        scheduled("08:00", Some(&[&p.tasks[5], &p.tasks[3], &p.tasks[4]])),
        scheduled("08:00", Some(&[&p.tasks[0], &p.tasks[3]])),
    ];
    p.timers[0].once = true;
    let dir = crate::model::home();
    let jobs = s.claim(at_hour(8), &dir).unwrap();
    assert_eq!(jobs.len(), 1);
    assert_eq!(
        jobs[0]
            .tasks
            .iter()
            .map(|t| t.kind.as_str())
            .collect::<Vec<_>>(),
        ["StartUp", "Infrast", "Award"]
    );
    assert!(!s.current().timers[0].enabled && s.current().timers[1].enabled);
    s.current_mut().timers.push(scheduled("08:00", None));
    let next = s.claim(at_hour(8) + Duration::days(1), &dir).unwrap();
    assert_eq!(next.len(), 1);
    assert_eq!(next[0].tasks.len(), s.current().enabled_count());
}

#[test]
fn custom_timer_validates_only_selected_cards_and_never_defaults_to_all() {
    let mut s = Settings::default();
    let p = s.current_mut();
    p.tasks.push(Task::new("Copilot"));
    let base = scheduled("08:00", Some(&[&p.tasks[3]]));
    assert!(p.check_run().is_err());
    assert!(p.check_timer(&base).is_ok());
    assert!(p.check_timer(&scheduled("08:00", None)).is_err());
    p.tasks[3].enabled = false;
    assert!(p.check_timer(&base).is_err());
    p.timers = vec![base];
    p.reminder_minutes = 5;
    assert!(p.reminder(at_hour(8) - Duration::minutes(5)).is_none());
    assert!(s.next(at_hour(8)).is_none());
    assert!(
        s.claim(at_hour(8), &crate::model::home())
            .unwrap()
            .is_empty()
    );
}

#[test]
fn legacy_timer_scope_and_ids_round_trip_and_import_without_expanding_selection() {
    let dir = crate::model::home();
    let mut old = json!(Settings::default());
    for task in old["profiles"][0]["tasks"].as_array_mut().unwrap() {
        task.as_object_mut().unwrap().remove("id");
    }
    assert!(old["profiles"][0]["timers"][0].get("task_ids").is_none());
    crate::model::write_json(&dir.join("settings.json"), &old).unwrap();
    let mut s = Settings::load(&dir).unwrap();
    let p = s.current_mut();
    assert!(p.timers[0].task_ids.is_none());
    p.timers.push(scheduled("12:00", Some(&[&p.tasks[3]])));
    s.save(&dir).unwrap();
    let restored = Settings::load(&dir).unwrap();
    assert_eq!(json!(s), json!(restored));
    for (name, value) in [
        ("profile.json", json!(restored.current())),
        ("all.json", json!(restored)),
    ] {
        let file = dir.join(name);
        crate::model::write_json(&file, &value).unwrap();
        let (import, _) = crate::import::load(&Settings::default(), &file).unwrap();
        let p = import.current();
        assert!(!p.timers[1].enabled);
        assert!(p.timers[1].includes(&p.tasks[3]));
        assert!(!p.timers[1].includes(&p.tasks[1]));
        assert_ne!(p.tasks[3].id, restored.current().tasks[3].id);
    }
    let duplicate = s.current().tasks[0].clone();
    s.current_mut().tasks.push(duplicate);
    assert!(s.validate().is_err());
    let file = dir.join("duplicate-task.json");
    crate::model::write_json(&file, s.current()).unwrap();
    assert!(crate::import::load(&Settings::default(), &file).is_err());
}
