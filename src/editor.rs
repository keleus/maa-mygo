//! Task edits are applied to a copy, then persisted by the same transaction as queue edits.
use crate::model::Task;
use anyhow::{Context, Result, ensure};
use serde_json::{Value, json};
use std::borrow::Cow;

#[derive(Clone, Debug, PartialEq)]
pub enum Edit {
    Set(&'static str, Value),
    Nested(&'static str, &'static str, Value),
    Move(&'static str, usize, usize),
    Remove(&'static str, usize),
    Add(&'static str, Value),
    Item(&'static str, usize, &'static str, Value),
    Toggle(&'static str, Value),
    Script(Vec<String>),
    Reward(u32),
}
pub fn values(v: &Value) -> &[Value] {
    v.as_array().map(Vec::as_slice).unwrap_or_default()
}

// A single sortable list in the editor, stored as the existing primary and backups.
pub const FIGHT_STAGES: &str = "@fight_stages";
pub fn ordered_values<'a>(p: &'a Value, key: &str) -> Cow<'a, [Value]> {
    if key != FIGHT_STAGES {
        return Cow::Borrowed(values(&p[key]));
    }
    let first = p
        .get("stage")
        .filter(|v| v.as_str().is_some_and(|s| !s.trim().is_empty()));
    Cow::Owned(
        first
            .into_iter()
            .chain(values(&p["backup_stages"]))
            .cloned()
            .collect(),
    )
}

fn reorder_fight_stages(t: &mut Task, from: usize, to: Option<usize>) -> Result<()> {
    ensure!(t.kind == "Fight", "请选择理智作战");
    let p = &mut t.params;
    let mut stages = ordered_values(p, FIGHT_STAGES).into_owned();
    ensure!(
        from < stages.len() && to.is_none_or(|i| i < stages.len()),
        "关卡列表已更新"
    );
    let stage = stages.remove(from);
    if let Some(to) = to {
        stages.insert(to, stage);
    }
    let mut stages = stages.into_iter();
    set(p, "stage", stages.next().unwrap_or(Value::Null))?;
    let backups = if stages.len() == 0 {
        Value::Null
    } else {
        Value::Array(stages.collect())
    };
    set(p, "backup_stages", backups)
}

pub fn choose_fight_stage(t: &mut Task, stage: String, backup: bool) -> Result<()> {
    ensure!(t.kind == "Fight", "请选择理智作战");
    let p = &mut t.params;
    let has_primary = p["stage"].as_str().is_some_and(|s| !s.trim().is_empty());
    let backups = values(&p["backup_stages"]);
    if backup {
        ensure!(has_primary, "请先设置首选关卡，再添加备用关卡");
        ensure!(!stage.trim().is_empty(), "请指定关卡");
        ensure!(
            p["stage"] != stage && !backups.iter().any(|s| *s == stage),
            "该关卡已在优先级列表中"
        );
        list(p, "backup_stages")?.push(json!(stage));
    } else {
        ensure!(
            !stage.trim().is_empty() || backups.is_empty(),
            "请先清空备用关卡，再选择上次作战"
        );
        if let Some(i) = backups.iter().position(|s| *s == stage) {
            // Promoting a backup keeps the old primary as the next choice.
            return reorder_fight_stages(t, i + usize::from(has_primary), Some(0));
        }
        p["stage"] = json!(stage);
    }
    Ok(())
}

fn list<'a>(p: &'a mut Value, k: &str) -> Result<&'a mut Vec<Value>> {
    if p[k].is_null() {
        p[k] = json!([])
    }
    p[k].as_array_mut().context("列表格式有误，请检查高级参数")
}
fn set(p: &mut Value, k: &str, v: Value) -> Result<()> {
    let obj = p.as_object_mut().context("参数格式有误")?;
    if v.is_null() {
        obj.remove(k);
    } else {
        obj.insert(k.into(), v);
    }
    Ok(())
}
pub fn script_key(kind: &str) -> &'static str {
    if kind == "ParadoxCopilot" {
        "list"
    } else {
        "copilot_list"
    }
}
pub fn script(s: &str) -> String {
    let s = s.trim();
    if !s.is_empty() && s.trim_start_matches('s').parse::<u32>().is_ok() {
        format!("maa://{s}")
    } else {
        s.into()
    }
}
pub fn script_item(v: &Value) -> Option<&str> {
    v.as_str().or_else(|| v["filename"].as_str())
}
pub fn edit(t: &mut Task, change: Edit) -> Result<()> {
    let p = &mut t.params;
    let toggle = matches!(&change, Edit::Toggle(..));
    match change {
        Edit::Set(k, v) => {
            if k == "filename" && t.kind == "Infrast" && p[k] != v {
                p["plan_index"] = json!(0);
                p["plan_by_time"] = json!(false);
            }
            if k == "mode" && t.kind == "Roguelike" && p[k] != v {
                for field in [
                    "check_collapsal_paradigms",
                    "double_check_collapsal_paradigms",
                    "use_foldartal",
                    "blackflow_strategy",
                ] {
                    set(p, field, Value::Null)?;
                }
            }
            set(p, k, v)?;
            match (t.kind.as_str(), k) {
                ("Roguelike", "theme" | "mode") => normalize_rogue(p)?,
                ("Reclamation", "theme") => {
                    p["mode"] = if p["theme"] == "RelaunchAnchor" {
                        json!(16)
                    } else {
                        json!(0)
                    }
                }
                ("SingleStep", "subtype") => {
                    p["details"] = match p["subtype"].as_str() {
                        Some("action") => json!({"actions":[]}),
                        _ => json!({}),
                    }
                }
                _ => (),
            }
        }
        Edit::Nested(k, sub, v) => {
            if p[k].is_null() {
                p[k] = json!({});
            }
            set(&mut p[k], sub, v)?;
        }
        Edit::Move(FIGHT_STAGES, i, j) => reorder_fight_stages(t, i, Some(j))?,
        Edit::Remove(FIGHT_STAGES, i) => reorder_fight_stages(t, i, None)?,
        Edit::Move(k, i, j) => {
            let arr = list(p, k)?;
            ensure!(i < arr.len() && j < arr.len(), "列表已更新");
            let value = arr.remove(i);
            arr.insert(j, value);
        }
        Edit::Remove(k, i) => {
            let arr = list(p, k)?;
            ensure!(i < arr.len(), "列表已更新");
            arr.remove(i);
            if arr.is_empty()
                && matches!(
                    k,
                    "core_char_list" | "collectible_mode_core_char_list" | "copilot_list" | "list"
                )
            {
                set(p, k, Value::Null)?;
            }
            if k == "blackflow_start_animals" && !has_serpent(p) {
                p["blackflow_start_rewards"] =
                    json!(p["blackflow_start_rewards"].as_u64().unwrap_or(0) & 63);
            }
        }
        Edit::Item(k, i, field, v) => {
            let arr = list(p, k)?;
            ensure!(i < arr.len(), "列表已更新");
            if matches!(k, "copilot_list" | "list") && arr[i].is_string() {
                arr[i] = json!({"filename":arr[i]});
            }
            set(&mut arr[i], field, v)?;
        }
        Edit::Add(k, v) | Edit::Toggle(k, v) => {
            ensure!(
                v.as_str().is_none_or(|s| !s.trim().is_empty()),
                "请输入要添加的内容"
            );
            if matches!(k, "buy_first" | "blacklist") {
                let other = if k == "blacklist" {
                    "buy_first"
                } else {
                    "blacklist"
                };
                if let Some(arr) = p[other].as_array_mut() {
                    arr.retain(|x| x != &v);
                }
            }
            if k == "core_char_list" && p["core_char"].is_string() {
                let old = json!({"name":p["core_char"],"use_support":p["use_support"]==true});
                if values(&p[k]).is_empty() {
                    p[k] = json!([old]);
                }
                set(p, "core_char", Value::Null)?;
                set(p, "use_support", Value::Null)?;
            }
            let arr = list(p, k)?;
            if toggle && arr.contains(&v) {
                arr.retain(|x| x != &v);
                return Ok(());
            }
            match k {
                "blackflow_start_animals" => {
                    ensure!(arr.len() < 2, "最多选择两只动物");
                    ensure!(
                        v != "swaddled_feathered_serpent" || !arr.contains(&v),
                        "最多选择一只羽蛇"
                    );
                }
                "core_char_list" | "collectible_mode_core_char_list" | "fiammetta_targets" => {
                    ensure!(arr.len() < 3, "最多选择三名干员")
                }
                _ => (),
            }
            if k != "blackflow_start_animals" {
                ensure!(
                    !arr.iter().any(|x| x == &v
                        || (v["name"].is_string()
                            && v["name"] == x["name"]
                            && v["role"] == x["role"])),
                    "列表中已有这一项"
                );
            }
            arr.push(v);
        }
        Edit::Script(paths) => {
            ensure!(
                matches!(t.kind.as_str(), "Copilot" | "ParadoxCopilot"),
                "该任务需要单份作业"
            );
            let key = script_key(&t.kind);
            let first = p["filename"].as_str().filter(|s| !s.is_empty()).map(script);
            set(p, "filename", Value::Null)?;
            let arr = list(p, key)?;
            for path in first
                .into_iter()
                .chain(paths.into_iter().map(|s| script(&s)))
            {
                ensure!(!path.is_empty(), "请选择作业文件或输入作业码");
                if path.starts_with("maa://") {
                    let id = path
                        .trim_start_matches("maa://")
                        .trim_start_matches('s')
                        .trim_start_matches('/');
                    ensure!(id.parse::<u32>().is_ok_and(|n| n > 0), "作业码格式有误");
                }
                arr.push(json!({"filename":path}));
            }
            ensure!(!arr.is_empty(), "请选择作业文件或输入作业码");
            ensure!(arr.len() <= 200, "作业列表不能超过 200 项");
        }
        Edit::Reward(bit) => {
            let mask = p["blackflow_start_rewards"].as_u64().unwrap_or(0);
            p["blackflow_start_rewards"] = json!(mask ^ u64::from(bit));
        }
    }
    Ok(())
}
pub fn has_serpent(p: &Value) -> bool {
    values(&p["blackflow_start_animals"])
        .iter()
        .any(|v| v == "swaddled_feathered_serpent")
}
pub fn rogue_modes(theme: &str) -> Vec<(i64, &'static str)> {
    let mut a = vec![(0, "刷分与奖励"), (1, "投资源石锭")];
    if theme == "BlackFlow" {
        a.extend([(30001, "培育襁褓动物"), (30003, "凹开局")]);
    } else {
        a.extend([(4, "凹开局"), (6, "月度小队"), (7, "深入调查")]);
        match theme {
            "Sami" => a.push((5, "刷坍缩范式")),
            "JieGarden" => a.push((20001, "寻找常乐节点")),
            "Sarkaz" => a.push((10001, "速通第一层")),
            _ => (),
        }
    }
    a
}
pub fn rogue_roles(theme: &str) -> Vec<&'static str> {
    let mut roles = vec!["先手必胜", "稳扎稳打", "取长补短", "随心所欲"];
    if matches!(theme, "JieGarden" | "BlackFlow") {
        roles.extend(["灵活部署", "坚不可摧"]);
    }
    roles
}
pub fn squads(theme: &str, mode: i64) -> Vec<&'static str> {
    let mut a = vec![
        "指挥分队",
        "后勤分队",
        "突击战术分队",
        "堡垒战术分队",
        "远程战术分队",
        "破坏战术分队",
    ];
    if theme != "BlackFlow" {
        a.push("高规格分队")
    }
    let extra = match theme {
        "Mizuki" => "集群分队 矛头分队 心胜于物分队 物尽其用分队 以人为本分队 研究分队",
        "Sami" => "集群分队 矛头分队 永恒狩猎分队 生活至上分队 科学主义分队 特训分队",
        "Sarkaz" if mode == 1 => {
            "集群分队 矛头分队 博闻广记分队 蓝图测绘分队 点刺成锭分队 拟态学者分队"
        }
        "Sarkaz" => {
            "集群分队 矛头分队 魂灵护送分队 博闻广记分队 蓝图测绘分队 因地制宜分队 异想天开分队 点刺成锭分队 拟态学者分队 专业人士分队"
        }
        "JieGarden" => {
            "特勤分队 高台突破分队 地面突破分队 游客分队 司岁台分队 天师府分队 花团锦簇分队 棋行险着分队 岁影回音分队 代理人分队 知学分队 商贾分队"
        }
        "BlackFlow" => {
            "特勤分队 矛头分队 高台突破分队 地面突破分队 本源研修分队 文明开化分队 开拓者分队 多边贸易分队 地质调查分队 团结阵线分队 踏足遍历分队"
        }
        _ => "集群分队 矛头分队 研究分队",
    };
    a.extend(extra.split_whitespace());
    a
}
pub fn max_difficulty(theme: &str) -> i64 {
    match theme {
        "Phantom" | "Sami" => 15,
        "BlackFlow" => 16,
        _ => 18,
    }
}
fn normalize_rogue(p: &mut Value) -> Result<()> {
    let theme = p["theme"].as_str().unwrap_or("Phantom").to_owned();
    let mut mode = p["mode"].as_i64().unwrap_or(0);
    if !rogue_modes(&theme).iter().any(|(n, _)| *n == mode) {
        mode = 0;
        p["mode"] = json!(0);
    }
    if p["difficulty"]
        .as_i64()
        .is_some_and(|d| d > max_difficulty(&theme) && d != i32::MAX as i64)
    {
        p["difficulty"] = json!(-1)
    }
    for key in ["squad", "collectible_mode_squad"] {
        if p[key]
            .as_str()
            .is_some_and(|s| !squads(&theme, mode).contains(&s))
        {
            set(p, key, Value::Null)?;
        }
    }
    for key in ["roles", "collectible_mode_roles"] {
        if p[key]
            .as_str()
            .is_some_and(|s| !rogue_roles(&theme).contains(&s))
        {
            set(p, key, Value::Null)?;
        }
    }
    if let Some(map) = p["collectible_mode_start_list"].as_object_mut() {
        map.retain(|k, _| reward_applies(k, &theme));
    }
    if mode == 4 && p["collectible_mode_start_list"].is_null() {
        p["collectible_mode_start_list"] = json!({"hot_water":true});
        if theme != "JieGarden" {
            p["collectible_mode_start_list"]["hope"] = json!(true);
        }
        if theme == "Sarkaz" {
            p["collectible_mode_start_list"]["ideas"] = json!(true);
        }
    }
    if mode == 20001 && p["find_playTime_target"].is_null() {
        p["find_playTime_target"] = json!(1);
    }
    if mode == 30003 {
        if p["blackflow_start_animals"].is_null() {
            p["blackflow_start_animals"] = json!([]);
        }
        if p["blackflow_start_rewards"].is_null() {
            p["blackflow_start_rewards"] = json!(0);
        }
        if p["blackflow_start_reward_priority"].is_null() {
            p["blackflow_start_reward_priority"] =
                json!(REWARDS.iter().map(|(k, _)| *k).collect::<Vec<_>>());
        }
    }
    if theme == "BlackFlow" && mode != 30003 {
        p["blackflow_strategy"] = json!(match mode {
            30001 => "baby_animal",
            1 => "investment",
            _ => "ending1",
        });
        if p["blackflow_cultivation_target"].is_null() {
            p["blackflow_cultivation_target"] = json!("swaddled_cat");
        }
    }
    Ok(())
}
pub fn reward_applies(k: &str, theme: &str) -> bool {
    match k {
        "hope" => theme != "JieGarden",
        "key" | "dice" => theme == "Mizuki",
        "ticket" => theme == "JieGarden",
        "ideas" => theme == "Sarkaz",
        _ => true,
    }
}
pub const REWARDS: [(&str, &str); 12] = [
    ("unnumbered_item", "未编号物"),
    ("survey_advance", "调查预付款"),
    ("space_lease", "空间租赁"),
    ("regression_compensation", "退行补偿"),
    ("forest_ride", "林间代步"),
    ("nest_parasitism", "巢寄生"),
    ("pegasus", "天马"),
    ("hippogriff", "骏鹰"),
    ("dragon", "巨龙"),
    ("hydra", "九头蛇"),
    ("bai_ze", "白泽"),
    ("golden_crow", "金乌"),
];
pub const ANIMALS: [(&str, &str); 4] = [
    ("swaddled_cat", "猫"),
    ("swaddled_dog", "狗"),
    ("swaddled_cerberus", "三头犬"),
    ("swaddled_feathered_serpent", "羽蛇"),
];
pub fn rogue_active(p: &Value, key: &str) -> bool {
    let theme = p["theme"].as_str().unwrap_or("Phantom");
    let mode = p["mode"].as_i64().unwrap_or(0);
    let flight = theme == "BlackFlow" && mode == 0 && p["blackflow_flight"] == true;
    let prepare = mode == 30003 && p["blackflow_prep_flight"] == true;
    match key {
        "blackflow_flight" => theme == "BlackFlow" && mode == 0,
        "blackflow_prep_flight" => mode == 30003,
        "squad" => mode != 6 && !flight,
        "stop_at_final_boss" | "stop_at_max_level" => mode == 0,
        "roles" | "core_char" | "core_char_list" | "use_support" | "use_nonfriend_support" => {
            mode != 6 && !flight
        }
        "monthly_squad_auto_iterate" | "monthly_squad_check_comms" => mode == 6,
        "deep_exploration_auto_iterate" => mode == 7,
        "find_playTime_target" => mode == 20001,
        "blackflow_strategy" => theme == "BlackFlow" && mode != 30003 && !flight,
        "blackflow_cultivation_target" => {
            theme == "BlackFlow" && (mode == 30001 || p["blackflow_strategy"] == "baby_animal")
        }
        "blackflow_start_animals" | "blackflow_start_rewards" | "blackflow_start_utopia" => {
            mode == 30003
        }
        "collectible_mode_roles" | "collectible_mode_core_char_list" => mode == 30003 && !prepare,
        "blackflow_start_reward_priority" => mode == 30003 && p["blackflow_start_utopia"] == true,
        "collectible_mode_start_list" | "start_with_elite_two" | "collectible_mode_shopping" => {
            mode == 4
        }
        "only_start_with_elite_two" => mode == 4 && p["start_with_elite_two"] == true,
        "collectible_mode_squad" => matches!(mode, 4 | 30003) && !prepare,
        "investment_with_more_score" => mode == 1,
        "investments_count" | "stop_when_investment_full" => p["investment_enabled"] != false,
        "refresh_trader_with_dice" => theme == "Mizuki",
        "start_foldartal_list" => theme == "Sami" && mode == 4,
        "check_collapsal_paradigms" | "use_foldartal" | "first_floor_foldartal" => theme == "Sami",
        "expected_collapsal_paradigms" | "double_check_collapsal_paradigms" => {
            theme == "Sami"
                && p["check_collapsal_paradigms"]
                    .as_bool()
                    .unwrap_or(mode == 5)
        }
        _ => true,
    }
}
