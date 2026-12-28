//! Read only an allowlist of user-facing settings from MaaWpfGui v6 "gui.new.json".
//! Never copy launch scripts, push credentials, update sources, or enabled timers.
use crate::{
    catalog,
    model::{Device, Profile, Settings, Task, Timer},
};
use anyhow::{Context, Result, ensure};
use serde_json::{Value, json};
use std::path::Path;

pub fn unique(settings: &Settings, name: &str) -> String {
    let name = name.trim();
    let mut s = name.to_owned();
    let mut i = 2;
    while settings.profiles.iter().any(|p| p.name.trim() == s) {
        s = format!("{name} {i}");
        i += 1;
    }
    s
}

pub fn load(current: &Settings, path: &Path) -> Result<(Settings, String)> {
    ensure!(
        path.is_file() && path.metadata()?.len() < 16 << 20,
        "请选择小于 16 MB 的 JSON 配置文件"
    );
    let bytes = std::fs::read(path)?;
    let value = serde_json::from_slice(bytes.strip_prefix(&[0xef, 0xbb, 0xbf]).unwrap_or(&bytes))?;
    merge_from(current, value, path.parent())
}

#[cfg(test)]
fn merge(current: &Settings, value: Value) -> Result<(Settings, String)> {
    merge_from(current, value, None)
}

fn merge_from(
    current: &Settings,
    value: Value,
    directory: Option<&Path>,
) -> Result<(Settings, String)> {
    let mut next = current.clone();
    let mut skipped = 0;
    let mut skipped_scripts = 0;
    let mut scripts = 0;
    let mut pending_scripts = 0;
    let mut needs_review = 0;
    let windows = value.get("Configurations").is_some();
    let (profiles, selected) = if windows {
        let configs = value["Configurations"]
            .as_object()
            .context("Windows 配置缺少 Configurations")?;
        let mut list = vec![];
        let active = value["Current"].as_str();
        let mut selected = 0;
        for (name, config) in configs {
            if active == Some(name) {
                selected = list.len();
            }
            let mut p = from_windows(name, config, &mut skipped, &mut needs_review)
                .with_context(|| format!("导入配置 {name}"))?;
            p.copilot = crate::copilot::Book::from_windows(
                &config["Copilot"],
                directory,
                &mut skipped_scripts,
            )
            .with_context(|| format!("导入「{name}」的自动战斗设置"))?;
            scripts += p.copilot.items.len() + usize::from(p.copilot.single.is_some());
            pending_scripts += p
                .copilot
                .items
                .iter()
                .filter(|r| r.needs_download())
                .count();
            if let Some(timers) = value["Timers"]["List"].as_array() {
                for t in timers {
                    let target = if value["Timers"]["CustomConfig"] == true {
                        t["Config"].as_str().filter(|s| !s.is_empty()).or(active)
                    } else {
                        active
                    };
                    if target != Some(&**name) {
                        continue;
                    }
                    let hour = t["Hour"]
                        .as_u64()
                        .filter(|i| *i < 24)
                        .context("定时小时无效")?;
                    let minute = t["Minute"]
                        .as_u64()
                        .filter(|i| *i < 60)
                        .context("定时分钟无效")?;
                    p.timers.push(Timer::new(&format!("{hour:02}:{minute:02}")));
                }
            }
            list.push(p);
        }
        (list, selected)
    } else if value.get("profiles").is_some() {
        let all: Settings = serde_json::from_value(value)?;
        all.validate()?;
        (all.profiles, all.selected)
    } else {
        let profile: Profile =
            serde_json::from_value(value).context("请选择 MaaMac 配置或 Windows gui.new.json")?;
        // Ambiguous task IDs cannot be safely remapped to a new profile.
        profile.validate_task_ids()?;
        (vec![profile], 0)
    };
    ensure!(!profiles.is_empty(), "未找到可以导入的配置");
    let count = profiles.len();
    next.selected = next.profiles.len() + selected;
    for p in profiles {
        let mut copy = p.duplicate(unique(&next, &p.name));
        copy.device.adb = Device::default().adb;
        copy.device.launch.clear();
        copy.after_queue = Default::default();
        for task in &mut copy.tasks {
            let obj = task.params.as_object_mut().context("任务参数格式错误")?;
            for k in [
                "report_to_penguin",
                "report_to_yituliu",
                "penguin_id",
                "yituliu_id",
            ] {
                obj.remove(k);
            }
            if !windows {
                for f in &catalog::spec(&task.kind).context("未知任务")?.fields {
                    if let Some(v) = obj.get(f.key) {
                        f.check(v)?;
                    }
                }
            }
        }
        next.profiles.push(copy);
    }
    next.validate()?;
    let mut note = format!(
        "已导入 {count} 套配置，定时、汇报、外部推送和队列完成后动作已关闭，请核对设备与任务"
    );
    if windows {
        note.push_str(&format!(
            "。Windows 迁移已清除源石预算，跳过 {skipped} 项，停用待复核 {needs_review} 项"
        ));
        if scripts > 0 || skipped_scripts > 0 {
            note.push_str(&format!(
                "。已迁移 {scripts} 份作业，自动编队和理智药默认关闭"
            ));
            if pending_scripts > 0 {
                note.push_str(&format!(
                    "。{pending_scripts} 项只有编号，请在「自动战斗」中点「补齐作业」"
                ));
            }
            if skipped_scripts != 0 {
                note.push_str(&format!(
                    "，另有 {skipped_scripts} 份需在「自动战斗」中单独选择本地文件"
                ));
            }
        }
    }
    Ok((next, note))
}

fn from_windows(
    name: &str,
    source: &Value,
    skipped: &mut usize,
    review: &mut usize,
) -> Result<Profile> {
    let mut p = Profile::blank(name);
    let gui = &source["Gui"];
    let game = &gui["RuntimeSettings"];
    let connection = &gui["ConnectSettings"];
    p.device.client = match game["ClientType"].as_str().unwrap_or("Official") {
        "EN" | "YoStarEN" => "YoStarEN",
        "JP" | "YoStarJP" => "YoStarJP",
        "KR" | "YoStarKR" => "YoStarKR",
        "Txwy" | "txwy" => "txwy",
        "Bilibili" => "Bilibili",
        "Official" => "Official",
        other => anyhow::bail!("未识别的区服 {other}"),
    }
    .into();
    p.device.pause = game["DeployWithPause"] == true;
    p.device.lite = connection["EnableAdbLite"] == true;
    if game["EnableRunDurationLimit"] == true {
        p.run_limit_minutes = game["RunDurationLimitMinutes"]
            .as_u64()
            .filter(|n| (1..=10080).contains(n))
            .context("执行时限无效")? as u32;
    }
    if let Some(address) = connection["Address"].as_str().filter(|s| !s.is_empty()) {
        p.device.address = address.to_owned();
    }
    p.device.touch = match connection["TouchMode"]
        .as_str()
        .unwrap_or_default()
        .to_lowercase()
        .as_str()
    {
        "minitouch" => "minitouch",
        "adb" => "adb",
        "maafwadb" => "MaaFwAdb",
        _ => "maatouch",
    }
    .into();
    for v in source["TaskQueue"].as_array().context("缺少 TaskQueue")? {
        let Some(mut task) = convert(v, game) else {
            *skipped += 1;
            continue;
        };
        task.name = v["Name"].as_str().unwrap_or_default().trim().to_owned();
        task.enabled &= v["IsEnable"] != false;
        if v["UseWeeklySchedule"] == true {
            for (i, day) in [
                "Monday",
                "Tuesday",
                "Wednesday",
                "Thursday",
                "Friday",
                "Saturday",
                "Sunday",
            ]
            .iter()
            .enumerate()
            {
                task.days[i] = v["WeeklySchedule"][*day]
                    .as_bool()
                    .context("周计划中的星期无效")?;
            }
            if !task.days.contains(&true) {
                task.enabled = false;
                task.days = [true; 7];
            }
        }
        if catalog::validate(&task).is_err() || task.kind == "SingleStep" {
            task.enabled = false;
        }
        if v["IsEnable"] != false && !task.enabled {
            *review += 1;
        }
        p.tasks.push(task);
    }
    Ok(p)
}

fn copy_fields(dest: &mut Value, src: &Value, keys: &[(&str, &str)]) {
    for &(from, to) in keys {
        if let Some(v) = src.get(from).filter(|v| !v.is_null()) {
            dest[to] = v.clone();
        }
    }
}
fn flags(value: &Value, labels: &[&str]) -> u64 {
    value.as_u64().unwrap_or_else(|| {
        value
            .as_str()
            .unwrap_or_default()
            .split([',', '|'])
            .map(str::trim)
            .filter_map(|s| labels.iter().position(|k| *k == s))
            .fold(0, |mask, i| mask | (1 << i))
    })
}
fn import_rogue(v: &Value, p: &mut Value) {
    let opers = crate::editor::values(&v["StartingOpers"])
        .iter()
        .filter(|a| a["Name"].as_str().is_some_and(|s| !s.trim().is_empty()))
        .take(if v["UseAdditionalStartingOpers"] == true {
            3
        } else {
            1
        })
        .map(|a| json!({"name":a["Name"],"use_support":a["UseSupport"]==true}))
        .collect::<Vec<_>>();
    if !opers.is_empty() {
        p["core_char_list"] = json!(opers);
    }
    for (name, key, enabled) in [
        (
            "ExpectedCollapsalParadigms",
            "expected_collapsal_paradigms",
            true,
        ),
        (
            "SamiNewSquad2StartingFoldartals",
            "start_foldartal_list",
            v["SamiNewSquad2StartingFoldartal"] == true,
        ),
    ] {
        if enabled && let Some(s) = v[name].as_str().filter(|s| !s.is_empty()) {
            p[key] = json!(
                s.split([',', '，', ';', '；', '|'])
                    .map(str::trim)
                    .filter(|s| !s.is_empty())
                    .collect::<Vec<_>>()
            );
        }
    }
    if v["SamiFirstFloorFoldartal"] == true {
        copy_fields(
            p,
            v,
            &[("SamiFirstFloorFoldartals", "first_floor_foldartal")],
        );
    }
    if !v["CollectibleStartAwards"].is_null() {
        let mask = flags(
            &v["CollectibleStartAwards"],
            &[
                "HotWater", "Shield", "Ingot", "Hope", "Random", "Key", "Dice", "Idea", "Ticket",
            ],
        );
        for (i, key) in [
            "hot_water",
            "shield",
            "ingot",
            "hope",
            "random",
            "key",
            "dice",
            "ideas",
            "ticket",
        ]
        .iter()
        .enumerate()
        {
            if mask & (1 << i) != 0
                && crate::editor::reward_applies(key, p["theme"].as_str().unwrap_or_default())
            {
                p["collectible_mode_start_list"][*key] = json!(true);
            }
        }
    }
    if p["mode"] == 20001 {
        p["find_playTime_target"] = json!(match v["FindPlaytimeTarget"].as_str() {
            Some("Shu") => 2,
            Some("Nian") => 3,
            _ => 1,
        });
    }
    copy_fields(
        p,
        v,
        &[
            ("BlackFlowFastFlight", "blackflow_flight"),
            ("BlackFlowStartRunFastFlight", "blackflow_prep_flight"),
        ],
    );
    if p["theme"] != "BlackFlow" {
        return;
    }
    let animal = |a: &Value| match a.as_str() {
        Some("Cat") => Some("swaddled_cat"),
        Some("Dog") => Some("swaddled_dog"),
        Some("Cerberus") => Some("swaddled_cerberus"),
        Some("FeatheredSerpent") => Some("swaddled_feathered_serpent"),
        _ => None,
    };
    if p["mode"] == 30003 {
        let items = [
            "UnnumberedItem",
            "SurveyAdvance",
            "SpaceLease",
            "RegressionCompensation",
            "ForestRide",
            "NestParasitism",
            "Pegasus",
            "Hippogriff",
            "Dragon",
            "Hydra",
            "BaiZe",
            "GoldenCrow",
        ];
        p["blackflow_start_animals"] = json!(
            [
                animal(&v["BlackFlowStartAnimal1"]),
                animal(&v["BlackFlowStartAnimal2"])
            ]
            .into_iter()
            .flatten()
            .collect::<Vec<_>>()
        );
        p["blackflow_start_rewards"] = json!(flags(&v["BlackFlowStartRewards"], &items) & 4095);
        p["blackflow_start_utopia"] = json!(v["BlackFlowStartUtopia"] == true);
        let mut priority = vec![];
        for a in crate::editor::values(&v["BlackFlowStartRewardPriority"]) {
            if let Some(i) = items.iter().position(|k| a == *k)
                && !priority.contains(&crate::editor::REWARDS[i].0)
            {
                priority.push(crate::editor::REWARDS[i].0);
            }
        }
        if priority.is_empty() {
            priority.extend(crate::editor::REWARDS.iter().map(|a| a.0));
        }
        p["blackflow_start_reward_priority"] = json!(priority);
    } else if p["mode"] == 30001 {
        p["blackflow_strategy"] = json!("baby_animal");
        p["blackflow_cultivation_target"] =
            json!(animal(&v["BlackFlowCultivationTarget"]).unwrap_or("swaddled_cat"));
    } else if p["mode"] == 1 {
        p["blackflow_strategy"] = json!("investment");
    } else {
        p["blackflow_strategy"] = json!(match v["BlackFlowEnding"].as_str() {
            Some("Ending2") => "ending2",
            Some("Ending3") => "ending3",
            _ => "ending1",
        });
    }
}
fn convert(v: &Value, game: &Value) -> Option<Task> {
    let raw = v["$type"].as_str().or_else(|| v["TaskType"].as_str())?;
    let kind = match raw.trim_end_matches("Task") {
        "DepotMaintain" => "Stock",
        s if catalog::known(s) => s,
        _ => return None,
    };
    let mut task = Task::new(kind);
    let p = &mut task.params;
    let stages = v["StagePlan"]
        .as_array()
        .into_iter()
        .flatten()
        .filter_map(Value::as_str)
        .collect::<Vec<_>>();
    let stage = stages.first().copied().unwrap_or("");
    match kind {
        "StartUp" => {
            p["start_game_enabled"] = json!(game["StartGame"] == true);
            if v["AccountSwitchEnabled"] == true {
                copy_fields(p, v, &[("AccountName", "account_name")]);
            }
        }
        "Fight" => {
            p["stage"] = if v["UseCustomAnnihilation"] == true && stage == "Annihilation" {
                json!(
                    v["AnnihilationStage"]
                        .as_str()
                        .filter(|s| !s.is_empty())
                        .unwrap_or(stage)
                )
            } else {
                json!(stage)
            };
            p["inventory_target"] =
                json!(v["IsInventoryTarget"] == true && v["EnableTargetDrop"] == true);
            p["extend_medicine"] = json!(v["UseExpireMedicineForActivity"] == true);
            if v["UseOptionalStage"] == true {
                p["backup_stages"] = json!(
                    stages
                        .iter()
                        .skip(1)
                        .filter(|s| !s.is_empty())
                        .collect::<Vec<_>>()
                );
            }
            if v["EnableTimesLimit"] == true {
                p["times"] = v["TimesLimit"].clone();
            } else {
                p.as_object_mut()?.remove("times");
            }
            if v["UseMedicine"] == true {
                p["medicine"] = v["MedicineCount"].clone();
            }
            if v["UseExpiringMedicine"] == true {
                p["medicine_expire_days"] = json!(v["MedicineExpireDays"].as_i64().unwrap_or(2));
            }
            if v["EnableTargetDrop"] == true {
                p["drops"] = json!({(v["DropId"].as_str()? /* material */):v["DropCount"]});
            }
            copy_fields(p, v, &[("Series", "series"), ("IsDrGrandet", "DrGrandet")]);
            if v["UseStone"] == true {
                task.enabled = false;
            }
        }
        "Stock" => {
            p["plans"] =
                json!(v["PlanList"].as_array()?.iter().map(|a|{
                let mut row=json!({"item":a["DropId"],"target":a["DropCount"],"stage":a["Stage"]});
                if a["UseMedicine"]==true && v["UseMedicine"]!=false{
                    row["medicine"]=json!(a["MedicineCount"].as_u64().unwrap_or(0));
                }
                row
            }).collect::<Vec<_>>());
            p["series"] = json!(if v["UseAutoSeries"] == true { 0 } else { 1 });
            if v["UseExpiringMedicine"] == true {
                p["medicine_expire_days"] = json!(2);
            }
            copy_fields(
                p,
                v,
                &[
                    ("SortByProgress", "sort"),
                    ("OnlyFirstInsufficientPlan", "first_only"),
                    ("CountDualChipAsChipPack", "count_dual"),
                    ("SkipDuringActivity", "skip_events"),
                    ("SkipDuringResourceCollection", "skip_resource"),
                    ("UpdateDepot", "update_depot"),
                    ("UseExpireMedicineForActivity", "extend_medicine"),
                ],
            );
            if v["PlanList"]
                .as_array()?
                .iter()
                .any(|a| a["UseStone"] == true || a["UseMedicine"] == true)
            {
                task.enabled = false;
            }
        }
        "Award" => copy_fields(
            p,
            v,
            &[
                ("Award", "award"),
                ("Mail", "mail"),
                ("FreeGacha", "recruit"),
                ("Orundum", "orundum"),
                ("Mining", "mining"),
                ("SpecialAccess", "specialaccess"),
                ("SignInEvent", "signinevent"),
            ],
        ),
        "Recruit" => {
            copy_fields(
                p,
                v,
                &[
                    ("MaxTimes", "times"),
                    ("RefreshLevel3", "refresh"),
                    ("ForceRefresh", "force_refresh"),
                    ("UseExpedited", "expedite"),
                    ("MaxTimes", "expedite_times"),
                    ("ExtraTagMode", "extra_tags_mode"),
                ],
            );
            let confirm = (3..=6)
                .filter(|level| {
                    v[format!("Level{level}Choose")]
                        .as_bool()
                        .unwrap_or(*level <= 4)
                })
                .collect::<Vec<_>>();
            p["select"] = json!(confirm.iter().filter(|n| **n > 3).collect::<Vec<_>>());
            p["confirm"] = json!(confirm);
            p["recruitment_time"] = json!({"3":v["Level3Time"].as_i64().unwrap_or(540),"4":v["Level4Time"].as_i64().unwrap_or(540)});
            if v["Level3RecruitmentPermitReserveEnabled"] == true {
                copy_fields(
                    p,
                    v,
                    &[(
                        "Level3RecruitmentPermitReserve",
                        "level3_recruitment_permit_reserve",
                    )],
                );
            }
            copy_fields(
                p,
                v,
                &[
                    ("PreferTagEnabled", "prefer_enabled"),
                    ("PreserveTagEnabled", "preserve_enabled"),
                ],
            );
            if v["PreferTagEnabled"] == true {
                copy_fields(p, v, &[("Level3PreferTags", "first_tags")]);
            }
            if v["PreserveTagEnabled"] == true {
                copy_fields(p, v, &[("PreserveTagList", "preserve_tags")]);
            } else {
                p["preserve_tags"] = json!([]);
            }
        }
        "Infrast" => {
            copy_fields(
                p,
                v,
                &[
                    ("UsesOfDrones", "drones"),
                    ("DormTrustEnabled", "dorm_trust_enabled"),
                    ("OriginiumShardAutoReplenishment", "replenish"),
                    ("DormFilterNotStationed", "dorm_notstationed_enabled"),
                    ("ReceptionMessageBoard", "reception_message_board"),
                    ("ReceptionClueExchange", "reception_clue_exchange"),
                    ("SendClue", "reception_send_clue"),
                    ("ContinueTraining", "continue_training"),
                    ("FiammettaRecoveryEnabled", "fiammetta_recovery_enabled"),
                    ("UsePinusSylvestris", "use_pinus_sylvestris"),
                    ("UsePerceptionInformation", "use_perception_information"),
                    ("UseWorldlyPlight", "use_worldly_plight"),
                    ("UseAbyssalHunter", "use_abyssal_hunter"),
                ],
            );
            p["threshold"] = json!(v["DormThreshold"].as_f64().unwrap_or(30.) / 100.);
            if let Some(rooms) = v["RoomList"].as_array() {
                p["facility"] = json!(
                    rooms
                        .iter()
                        .filter(|r| r["IsEnabled"] != false)
                        .filter_map(|r| r["Room"].as_str())
                        .collect::<Vec<_>>()
                );
            }
            p["fiammetta_targets"] = json!(
                (1..=3)
                    .filter_map(|i| v[format!("FiammettaTarget{i}")].as_str())
                    .filter(|s| !s.is_empty())
                    .collect::<Vec<_>>()
            );
            match v["Mode"].as_str() {
                Some("Rotation") => p["mode"] = json!(20000),
                Some("Custom") => {
                    p["mode"] = json!(10000);
                    p["plan_index"] = json!(v["PlanSelect"].as_u64().unwrap_or(0));
                    if let Some(file) = v["CustomFileType"]
                        .as_str()
                        .filter(|s| s.ends_with(".json") && !s.contains(['/', char::from(92)]))
                    {
                        p["filename"] = json!(format!("builtin://{file}"));
                    }
                    task.enabled = false;
                }
                _ => (),
            }
        }
        "Mall" => {
            copy_fields(
                p,
                v,
                &[
                    ("Shopping", "shopping"),
                    ("VisitFriends", "visit_friends"),
                    ("VisitFriendsOnceADay", "visit_friends_once"),
                    ("CreditFightOnceADay", "credit_fight_once"),
                    ("CreditFight", "credit_fight"),
                    ("CreditFightFormation", "formation_index"),
                    (
                        "ShoppingIgnoreBlackListWhenFull",
                        "force_shopping_if_credit_full",
                    ),
                    ("OnlyBuyDiscount", "only_buy_discount"),
                    ("ReserveMaxCredit", "reserve_max_credit"),
                ],
            );
            for (source, dest) in [("FirstList", "buy_first"), ("BlackList", "blacklist")] {
                if let Some(list) = v[source].as_str() {
                    p[dest] = json!(
                        list.split([';', '；'])
                            .map(str::trim)
                            .filter(|s| !s.is_empty())
                            .collect::<Vec<_>>()
                    );
                }
            }
        }
        "UserDataUpdate" => {
            copy_fields(
                p,
                v,
                &[("UpdateOperBox", "operators"), ("UpdateDepot", "depot")],
            );
            p["interval"] = json!(match v["TriggerInterval"].as_str() {
                Some("Daily") => "daily",
                Some("Weekly") => "weekly",
                _ => "always",
            });
        }
        "Roguelike" => {
            copy_fields(
                p,
                v,
                &[
                    ("Theme", "theme"),
                    ("Squad", "squad"),
                    ("Roles", "roles"),
                    ("StartCount", "starts_count"),
                    ("Investment", "investment_enabled"),
                    ("InvestCount", "investments_count"),
                    ("InvestWithMoreScore", "investment_with_more_score"),
                    ("CollectibleShopping", "collectible_mode_shopping"),
                    ("SquadCollectible", "collectible_mode_squad"),
                    ("StartWithEliteTwo", "start_with_elite_two"),
                    ("StartWithEliteTwoOnly", "only_start_with_elite_two"),
                    ("MonthlySquadAutoIterate", "monthly_squad_auto_iterate"),
                    ("MonthlySquadCheckComms", "monthly_squad_check_comms"),
                    (
                        "DeepExplorationAutoIterate",
                        "deep_exploration_auto_iterate",
                    ),
                    ("UseSupportNonFriend", "use_nonfriend_support"),
                    ("RefreshTraderWithDice", "refresh_trader_with_dice"),
                    ("StopWhenDepositFull", "stop_when_investment_full"),
                    ("StopAtFinalBoss", "stop_at_final_boss"),
                    ("StopWhenLevelMax", "stop_at_max_level"),
                ],
            );
            if v["Difficulty"]
                .as_i64()
                .is_some_and(|n| (-1..=i32::MAX as i64).contains(&n))
            {
                p["difficulty"] = v["Difficulty"].clone();
            }
            p["mode"] = json!(match v["Mode"].as_str() {
                Some("Exp") | None => 0,
                Some("Investment") => 1,
                Some("Collectible") => 4,
                Some("CLP_PDS") => 5,
                Some("Squad") => 6,
                Some("Exploration") => 7,
                Some("FindPlaytime") => 20001,
                Some("BlackFlowBabyAnimal") => 30001,
                Some("BlackFlowStartRun") => 30003,
                _ => {
                    task.enabled = false;
                    0
                }
            });
            import_rogue(v, p);
            if v["StartWithSeed"] == true {
                copy_fields(p, v, &[("Seed", "start_with_seed")]);
            }
        }
        "SwitchTheme" => copy_fields(p, v, &[("Themes", "themes")]),
        "Custom" => {
            p["task_names"] = json!(
                v["CustomTaskName"]
                    .as_str()?
                    .split([',', '，'])
                    .map(str::trim)
                    .filter(|s| !s.is_empty())
                    .collect::<Vec<_>>()
            );
            task.enabled = false;
        }
        "OperProgress" => {
            p["plans"] = json!(
                v["Plans"]
                    .as_array()?
                    .iter()
                    .map(|a| {
                        let mut plan = json!({"name":a["Name"]});
                        copy_fields(
                            &mut plan,
                            a,
                            &[
                                ("Role", "role"),
                                ("Elite", "elite"),
                                ("SkillLevel", "skill_level"),
                                ("SkillMastery", "skill_mastery"),
                            ],
                        );
                        if let Some(obj) = plan.as_object_mut() {
                            obj.retain(|k, val| match k.as_str() {
                                "elite" | "skill_level" => val.as_i64().is_some_and(|n| n > 0),
                                "role" => !val.is_null() && val != "Unknown" && val != "",
                                _ => true,
                            });
                        }
                        plan
                    })
                    .collect::<Vec<_>>()
            );
            task.enabled = false;
        }
        _ => (),
    }
    Some(task)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn example() -> Value {
        json!({
            "Current":"日常托管","ConfigVersion":1,
            "Configurations":{
                "日常托管":{
                    "Gui":{
                        "ConnectSettings":{"AdbPath":"C:/windows/adb.exe","Address":"127.0.0.1:7555","TouchMode":"MiniTouch"},
                        "RuntimeSettings":{"ClientType":"JP","DeployWithPause":true,"PreRunScript":"dangerous","EnableRunDurationLimit":true,"RunDurationLimitMinutes":30}
                    },
                    "TaskQueue":[
                        {"$type":"StartUpTask","AccountSwitchEnabled":true,"AccountName":"一号"},
                        {"$type":"FightTask","Name":"周一作战","IsEnable":true,"UseOptionalStage":true,"StagePlan":["CE-6","1-7"],
                            "EnableTimesLimit":true,"TimesLimit":8,"UseWeeklySchedule":true,
                            "WeeklySchedule":{"Monday":true,"Tuesday":false,"Wednesday":false,"Thursday":false,"Friday":false,"Saturday":false,"Sunday":false}},
                        {"$type":"RecruitTask","Level3Choose":true,"Level4Choose":true,"Level5Choose":false,"Level6Choose":false,"MaxTimes":2},
                        {"$type":"AwardTask","IsEnable":false,"Award":true,"FreeGacha":true},
                        {"$type":"FightTask","StagePlan":["1-7"],"UseStone":true,"StoneCount":30},
                        {"$type":"UnknownTask"}
                    ]
                },
                "基建":{"TaskQueue":[
                    {"$type":"InfrastTask","RoomList":[{"Room":"Trade"},{"Room":"Dorm","IsEnabled":false},{"Room":"Mfg"}],"DormThreshold":25},
                    {"$type":"UserDataUpdateTask","TriggerInterval":"Weekly","UpdateDepot":true,"UpdateOperBox":false},
                    {"$type":"MallTask","FirstList":"招聘许可; 龙门币","BlackList":"家具零件","Shopping":true},
                    {"$type":"DepotMaintainTask","PlanList":[{"Stage":"1-7","DropId":"30012","DropCount":30}]}
                ]}
            },
            "Timers":{"CustomConfig":true,"List":[
                {"Config":"日常托管","Hour":8,"Minute":5,"IsEnabled":true},
                {"Config":"基建","Hour":20,"Minute":0,"IsEnabled":true}
            ]}
        })
    }
    #[test]
    fn wpf_names_order_weekdays_timer_mapping_and_disabled_budgets() {
        let original = Settings::default();
        let (result, note) = merge(&original, example()).unwrap();
        assert_eq!(result.profiles.len(), 3);
        assert_eq!(result.profiles[0].id, original.current().id);
        let p = result.current();
        assert_eq!(p.name, "日常托管 2");
        assert_eq!(p.timers[0].time, "08:05");
        assert_eq!(p.device.client, "YoStarJP");
        assert!(p.device.pause);
        assert_eq!(p.device.touch, "minitouch");
        assert_eq!(p.device.address, "127.0.0.1:7555");
        assert_eq!(p.run_limit_minutes, 30);
        assert_eq!(p.tasks[0].params["account_name"], "一号");
        assert_eq!(p.tasks[1].name, "周一作战");
        assert_eq!(p.tasks[1].params["times"], 8);
        assert_eq!(p.tasks[1].params["backup_stages"], json!(["1-7"]));
        assert_eq!(
            p.tasks[1].days,
            [true, false, false, false, false, false, false]
        );
        assert_eq!(p.tasks[2].params["confirm"], json!([3, 4]));
        assert!(!p.tasks[3].enabled && !p.tasks[4].enabled);
        assert_eq!(p.tasks[4].params["stone"], 0);
        assert_eq!(p.tasks.len(), 5);
        assert!(note.contains("跳过 1 项"));
        let json = serde_json::to_string(&result).unwrap();
        assert!(!json.contains("dangerous") && !json.contains("windows/adb"));
        let base = result.profiles.iter().find(|p| p.name == "基建").unwrap();
        assert_eq!(base.timers[0].time, "20:00");
        assert_eq!(base.tasks[0].params["facility"], json!(["Trade", "Mfg"]));
        assert_eq!(base.tasks[0].params["threshold"], 0.25);
        assert_eq!(base.tasks[1].params["interval"], "weekly");
        assert_eq!(
            base.tasks[2].params["buy_first"],
            json!(["招聘许可", "龙门币"])
        );
        assert_eq!(base.tasks[3].params["plans"][0]["item"], "30012");
        for profile in result.profiles {
            profile.check_run().unwrap();
            assert!(profile.timers.iter().all(|t| !t.enabled));
        }
    }
    #[test]
    fn bad_windows_schedule_and_unknown_format_are_rejected_as_a_unit() {
        let original = Settings::default();
        let mut invalid = example();
        invalid["Timers"]["List"][1]["Minute"] = json!(80);
        assert!(merge(&original, invalid).is_err());
        assert!(merge(&original, json!({"Configurations":{}})).is_err());
        assert!(merge(&original, json!({"Current":"only"})).is_err());
        assert_eq!(original.profiles.len(), 1);
    }
    #[test]
    fn imported_local_settings_get_new_ids_and_never_change_global_preferences() {
        let original = Settings::default();
        let mut foreign = Settings {
            auto_core: true,
            app_repo: "someone/foreign".into(),
            ..Settings::default()
        };
        let p = foreign.current_mut();
        p.timers[0].enabled = true;
        p.after_queue =
            crate::completion::AfterQueue::from(crate::completion::AfterAction::Shutdown)
                .toggled(crate::completion::AfterAction::CloseEmulator);
        p.device.launch = "/example.app".into();
        p.device.adb = "/from/elsewhere/adb".into();
        p.tasks[1].params["report_to_penguin"] = json!(true);
        p.tasks[2].params["yituliu_id"] = json!("private");
        p.set_push_target(crate::push::Channel::Bark, "privateBarkKey")
            .unwrap();
        p.set_push_target(
            crate::push::Channel::Webhook,
            "https://example.org/privateHook",
        )
        .unwrap();
        for d in p.push.values_mut() {
            d.enabled = true;
        }
        for source in [json!(foreign.current()), json!(foreign)] {
            let (result, _) = merge(&original, source).unwrap();
            assert!(!result.auto_core && result.app_repo.is_empty());
            let p = result.current();
            assert_ne!(p.id, foreign.current().id);
            assert_eq!(p.device.adb, Device::default().adb);
            assert!(p.device.launch.is_empty());
            assert_eq!(p.after_queue, crate::completion::AfterQueue::NONE);
            assert!(!p.timers[0].enabled);
            assert!(p.push.is_empty());
            assert!(p.tasks[1].params.get("report_to_penguin").is_none());
            assert!(p.tasks[2].params.get("yituliu_id").is_none());
        }
    }
}
#[cfg(test)]
mod advanced_task_tests {
    use super::*;
    #[test]
    fn converts_wpf_rogue_flags_and_keeps_target_mode() {
        let sample = json!({"$type":"RoguelikeTask","Theme":"BlackFlow","Mode":"BlackFlowStartRun",
            "BlackFlowStartAnimal1":"FeatheredSerpent","BlackFlowStartAnimal2":"Cat","BlackFlowStartRewards":"Pegasus, SurveyAdvance",
            "BlackFlowStartRewardPriority":["SurveyAdvance","Pegasus"],"BlackFlowStartUtopia":true,
            "StartingOpers":[{"Name":"芬","UseSupport":true},{"Name":"维什戴尔","UseSupport":false}],"UseAdditionalStartingOpers":true});
        let t = convert(&sample, &json!({})).unwrap();
        catalog::validate(&t).unwrap();
        assert_eq!(t.params["mode"], 30003);
        assert_eq!(t.params["blackflow_start_rewards"], 66);
        assert_eq!(
            t.params["blackflow_start_reward_priority"],
            json!(["survey_advance", "pegasus"])
        );
        assert_eq!(
            t.params["blackflow_start_animals"],
            json!(["swaddled_feathered_serpent", "swaddled_cat"])
        );
        assert_eq!(t.params["core_char_list"][1]["name"], "维什戴尔");
        let fight=convert(&json!({"$type":"FightTask","StagePlan":["Annihilation"],"UseCustomAnnihilation":true,
            "AnnihilationStage":"LungmenDowntown@Annihilation","IsInventoryTarget":true,"EnableTargetDrop":true,"DropId":"30012","DropCount":20}),&json!({})).unwrap();
        assert_eq!(fight.kind, "Fight");
        assert_eq!(fight.params["inventory_target"], true);
        assert_eq!(fight.params["stage"], "LungmenDowntown@Annihilation");
    }
    #[test]
    fn imports_disabled_stock_budgets_without_paid_refill_and_daily_mall() {
        let t=convert(&json!({"$type":"DepotMaintainTask","UpdateDepot":false,"PlanList":[{"Stage":"1-7","DropId":"30012","DropCount":30,"UseMedicine":true,"MedicineCount":2,"UseStone":true,"StoneCount":30}]}),&json!({})).unwrap();
        assert!(!t.enabled);
        let jobs = catalog::stock_tasks(&t.params, &json!({})).unwrap();
        assert_eq!(jobs[0].params["stone"], 0);
        assert_eq!(jobs[0].params["medicine"], 2);
        assert_eq!(t.params["update_depot"], false);
        let mall = convert(
            &json!({"$type":"MallTask","VisitFriendsOnceADay":true,"CreditFightOnceADay":true}),
            &json!({}),
        )
        .unwrap();
        for key in ["credit_fight_once", "visit_friends_once"] {
            assert_eq!(mall.params[key], true);
        }
    }
}
