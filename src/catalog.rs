//! The same descriptions drive task creation, input formatting and validation.
use crate::model::Task;
use anyhow::{Context, Result, bail, ensure};
use serde_json::{Value, json};
use std::sync::LazyLock;

pub struct Spec {
    pub kind: &'static str,
    pub title: &'static str,
    pub hint: &'static str,
    defaults: Value,
    pub fields: Vec<Field>,
}
pub struct Field {
    pub key: &'static str,
    pub title: &'static str,
    pub ty: &'static str,
    pub hint: &'static str,
}
pub static SPECS: LazyLock<Vec<Spec>> = LazyLock::new(|| {
    let mut tasks: Vec<Spec> = vec![];
    for line in include_str!("../assets/tasks.txt")
        .lines()
        .filter(|l| !l.is_empty() && !l.starts_with('#'))
    {
        let mut parts = line.splitn(4, '|');
        let key = parts.next().unwrap();
        let title = parts.next().unwrap();
        let ty = parts.next().unwrap();
        let hint = parts.next().unwrap_or("");
        if let Some(kind) = key.strip_prefix('@') {
            tasks.push(Spec {
                kind,
                title,
                hint: ty,
                defaults: serde_json::from_str(hint).unwrap(),
                fields: vec![],
            });
        } else {
            tasks.last_mut().unwrap().fields.push(Field {
                key,
                title,
                ty,
                hint,
            });
        }
    }
    tasks
});

pub fn spec(kind: &str) -> Option<&'static Spec> {
    SPECS.iter().find(|s| s.kind == kind)
}
pub fn known(kind: &str) -> bool {
    spec(kind).is_some()
}
pub fn label(kind: &str) -> &'static str {
    spec(kind).map_or("未知任务", |s| s.title)
}
pub fn description(kind: &str) -> &'static str {
    spec(kind).map_or("", |s| s.hint)
}
pub fn defaults(kind: &str) -> Value {
    spec(kind).map_or(json!({}), |s| s.defaults.clone())
}
pub fn default_series(kind: &str) -> i64 {
    spec(kind)
        .and_then(|s| s.defaults["series"].as_i64())
        .unwrap_or(1)
}

// The starter queue and the control protocol have their own established
// presets. A new queue card must not silently pick the user's targets.
pub fn draft_params(kind: &str) -> Value {
    match kind {
        "Fight" => {
            json!({"series":default_series(kind), "medicine":0, "stone":0, "medicine_expire_days":0})
        }
        "Recruit" => json!({
            "times":0, "select":[], "confirm":[], "refresh":false,
            "force_refresh":false, "set_time":false, "expedite":false
        }),
        "Infrast" => json!({"facility":[], "drones":"_NotUse", "mode":0}),
        "Mall" => json!({
            "visit_friends":true, "shopping":false, "buy_first":[], "blacklist":[],
            "credit_fight":false
        }),
        "SwitchTheme" => json!({"themes":[]}),
        "SingleStep" => json!({"type":"copilot", "subtype":"stage", "details":{}}),
        _ => defaults(kind),
    }
}

impl Field {
    pub fn display(&self, p: &Value) -> String {
        let v = &p[self.key];
        match self.ty {
            _ if v.is_null() => String::new(),
            "strings" | "numbers" => v
                .as_array()
                .into_iter()
                .flatten()
                .map(|s| {
                    s.as_str()
                        .map(str::to_owned)
                        .unwrap_or_else(|| s.to_string())
                })
                .collect::<Vec<_>>()
                .join(", "),
            "text" | "path" => v.as_str().unwrap_or_default().to_owned(),
            _ => v.to_string(),
        }
    }
    pub fn parse(&self, value: &str) -> Result<Option<Value>> {
        let v = value.trim();
        if v.is_empty() {
            return Ok(None);
        }
        let pieces = v
            .split([',', '，', '\n'])
            .map(str::trim)
            .filter(|s| !s.is_empty());
        let x = match self.ty {
            "text" | "path" => json!(v),
            "strings" => json!(pieces.collect::<Vec<_>>()),
            "numbers" => json!(
                pieces
                    .map(str::parse::<i32>)
                    .collect::<Result<Vec<_>, _>>()?
            ),
            "int" => json!(v.parse::<i32>().context("请输入整数")?),
            "ratio" => json!(v.parse::<f64>()?),
            "array" | "object" | "bool" => serde_json::from_str(v).context("JSON 格式有误")?,
            _ => bail!("不支持的字段类型"),
        };
        self.check(&x)?;
        Ok(Some(x))
    }
    pub fn check(&self, v: &Value) -> Result<()> {
        let valid = match self.ty {
            "int" => v.as_i64().is_some_and(|x| {
                (if matches!(self.key, "difficulty" | "series") {
                    -1
                } else {
                    0
                }..=i32::MAX as i64)
                    .contains(&x)
            }),
            "ratio" => v.as_f64().is_some_and(|x| (0.0..=1.0).contains(&x)),
            "text" | "path" => v.is_string(),
            "strings" => v.as_array().is_some_and(|a| a.iter().all(Value::is_string)),
            "numbers" => v.as_array().is_some_and(|a| {
                a.iter()
                    .all(|x| x.as_i64().is_some_and(|x| (1..=6).contains(&x)))
            }),
            "array" => v.is_array(),
            "object" => v.is_object(),
            "bool" => v.is_boolean(),
            _ => false,
        };
        ensure!(valid, "{}格式不正确", self.title);
        if let Some(n) = v.as_i64() {
            let range = match self.key {
                "series" => -1..=10,
                "medicine_expire_days" => 0..=7,
                "formation_index" | "recruit_limit" => 0..=4,
                "extra_tags_mode" => 0..=2,
                "blackflow_start_rewards" => 0..=4095,
                "support_unit_usage" => 0..=3,
                "loop_times" | "runs" | "starts_count" => 1..=i64::MAX,
                _ => i64::MIN..=i64::MAX,
            };
            ensure!(range.contains(&n), "{}超出范围", self.title);
        }
        Ok(())
    }
}
pub fn validate(t: &Task) -> Result<()> {
    let p = &t.params;
    ensure!(p.is_object(), "参数必须是 JSON 对象");
    for f in &spec(&t.kind).context("未知任务")?.fields {
        if let Some(v) = p.get(f.key) {
            f.check(v)?;
        }
    }
    let list = |k: &str| p[k].as_array().is_some_and(|a| !a.is_empty());
    let file = || p["filename"].as_str().is_some_and(|s| !s.trim().is_empty());
    match t.kind.as_str() {
        "Fight" => {
            ensure!(p["times"] != 0, "作战次数应大于 0，留空则不限次数");
            if let Some(stages) = p["backup_stages"].as_array().filter(|a| !a.is_empty()) {
                ensure!(
                    p["stage"].as_str().is_some_and(|s| !s.trim().is_empty()),
                    "使用备用关卡时请填写首选关卡"
                );
                ensure!(
                    stages
                        .iter()
                        .all(|v| v.as_str().is_some_and(|s| !s.trim().is_empty())),
                    "备用关卡不能为空"
                );
            }
            if p["inventory_target"] == true {
                ensure!(
                    p["drops"].as_object().is_some_and(|m| !m.is_empty()),
                    "目标库存模式需至少一项材料"
                );
            }
            if let Some(obj) = p["drops"].as_object() {
                ensure!(
                    obj.values()
                        .all(|v| v.as_i64().is_some_and(|n| n > 0 && n <= i32::MAX as i64)),
                    "掉落数量必须为正整数"
                );
            }
        }
        "Infrast" => {
            ensure!(list("facility"), "请选择设施");
            ensure!(p["mode"] != 10000 || file(), "请指定排班表");
        }
        "Recruit" => {
            ensure!(
                p["select"].is_array() && p["confirm"].is_array(),
                "需要选择与确认星级列表"
            );
            if let Some(times) = p["recruitment_time"].as_object() {
                ensure!(
                    times
                        .iter()
                        .all(|(k, v)| matches!(k.as_str(), "3" | "4" | "5" | "6")
                            && v.as_u64()
                                .is_some_and(|n| (60..=540).contains(&n) && n % 10 == 0)),
                    "公招时间需为 1 至 9 小时，以 10 分钟为单位"
                );
            }
        }
        "Copilot" | "ParadoxCopilot" => {
            let k = crate::editor::script_key(&t.kind);
            ensure!(file() || list(k), "请选择作业文件或填写列表");
            ensure!(
                !file() || p.get(k).is_none(),
                "单个作业与作业列表只能设置一项"
            );
            ensure!(
                crate::editor::values(&p[k])
                    .iter()
                    .all(|v| crate::editor::script_item(v).is_some_and(|s| !s.trim().is_empty())),
                "列表中存在空作业"
            );
        }
        "VideoRecognition" | "SSSCopilot" => ensure!(file(), "请选择文件"),
        "OperProgress" => {
            ensure!(list("plans"), "请先添加养成计划");
            for plan in crate::editor::values(&p["plans"]) {
                ensure!(
                    plan["name"].as_str().is_some_and(|s| !s.trim().is_empty()),
                    "请选择养成干员"
                );
                for (k, min, max) in [("elite", 1, 2), ("skill_level", 2, 7)] {
                    ensure!(
                        plan.get(k)
                            .is_none_or(|v| v.as_i64().is_some_and(|n| (min..=max).contains(&n))),
                        "精英化或技能目标超出范围"
                    );
                }
                ensure!(
                    plan.get("skill_mastery")
                        .is_none_or(|v| v.as_array().is_some_and(|a| a.len() == 3
                            && a.iter().all(|n| n.as_u64().is_some_and(|n| n <= 3)))),
                    "专精目标应为三个 0 至 3 的等级"
                );
            }
        }
        "UserDataUpdate" => {
            ensure!(
                p["operators"] == true || p["depot"] == true,
                "请至少选择一项数据"
            );
            ensure!(
                matches!(p["interval"].as_str(), Some("always" | "daily" | "weekly")),
                "请选择有效的同步频率"
            );
        }
        "Stock" => {
            ensure!(list("plans"), "请指定至少一种材料");
            stock_tasks(p, &json!({}))?;
        }
        "SwitchTheme" => ensure!(list("themes"), "请输入主题"),
        "SingleStep" if p["subtype"] == "stage" => ensure!(
            p["details"]["stage_name"]
                .as_str()
                .is_some_and(|s| !s.trim().is_empty()),
            "请填写地图关卡"
        ),
        "SingleStep" if p["subtype"] == "action" => ensure!(
            p["details"]["actions"]
                .as_array()
                .is_some_and(|a| !a.is_empty()),
            "请至少添加一个作业动作"
        ),
        "Custom" => ensure!(list("task_names"), "请输入任务入口"),
        "Roguelike" => {
            let mode = p["mode"].as_i64().unwrap_or(0);
            let theme = p["theme"].as_str().unwrap_or("Phantom");
            ensure!(
                crate::editor::rogue_modes(theme)
                    .iter()
                    .any(|(m, _)| *m == mode),
                "该主题不支持当前模式"
            );
            for k in ["core_char_list", "collectible_mode_core_char_list"] {
                if crate::editor::rogue_active(p, k)
                    && let Some(a) = p[k].as_array()
                {
                    ensure!(
                        a.len() <= 3
                            && a.iter()
                                .all(|v| v["name"].as_str().is_some_and(|n| !n.trim().is_empty())),
                        "开局最多指定三名干员"
                    );
                }
            }
            if mode == 20001 {
                ensure!(
                    matches!(p["find_playTime_target"].as_u64(), Some(1..=3)),
                    "请选择常乐节点"
                );
            }
            if mode == 30003 {
                let animals = p["blackflow_start_animals"]
                    .as_array()
                    .context("请设置开局动物")?;
                ensure!(
                    animals.len() <= 2
                        && animals
                            .iter()
                            .filter(|v| *v == "swaddled_feathered_serpent")
                            .count()
                            <= 1,
                    "开局最多两只动物，羽蛇最多一只"
                );
                ensure!(
                    p["blackflow_start_rewards"].is_u64(),
                    "请设置开局奖励，0 表示不限"
                );
                if p["blackflow_start_utopia"] == true {
                    ensure!(
                        list("blackflow_start_reward_priority"),
                        "凹实托邦需至少选择一项奖励优先级"
                    );
                    ensure!(
                        p["difficulty"].as_i64().is_none_or(|d| d == -1 || d >= 6),
                        "凹实托邦请使用不切换或难度 6 及以上"
                    );
                }
            }
        }
        _ => (),
    }
    Ok(())
}

pub fn stock_tasks(p: &Value, inventory: &Value) -> Result<Vec<Task>> {
    let mut plans = vec![];
    ensure!(inventory.is_object(), "库存数据不可用");
    for plan in p["plans"].as_array().context("请填写库存目标")? {
        let item = plan["item"]
            .as_str()
            .filter(|s| !s.is_empty())
            .context("缺少材料 ID")?;
        let stage = plan["stage"]
            .as_str()
            .filter(|s| !s.is_empty())
            .context("缺少关卡")?;
        let target = plan["target"]
            .as_i64()
            .filter(|t| (1..=i32::MAX as i64).contains(t))
            .context("目标库存须为正整数")?;
        for k in ["medicine", "stone"] {
            ensure!(
                plan.get(k)
                    .is_none_or(|v| v.as_u64().is_some_and(|n| n <= i32::MAX as u64)),
                "库存计划的药剂与源石上限必须为非负整数"
            );
        }
        let quantity = |id: &str| -> Result<i64> {
            match inventory.get(id) {
                None => Ok(0),
                Some(x) => x.as_i64().filter(|n| *n >= 0).context("库存识别异常"),
            }
        };
        let mut count = quantity(item)?;
        if p["count_dual"] == true && matches!(item.as_bytes(), [b'3', b'2', b'1'..=b'8', b'2']) {
            let dual = quantity(&format!("{}3", &item[..3]))?;
            count = count.saturating_add(dual.saturating_mul(2));
        }
        if count >= target {
            continue;
        }
        let mut t = Task::new("Fight");
        t.params = json!({
            "stage":stage,"drops":{(item):target-count},"stone":plan["stone"].as_u64().unwrap_or(0),
            "medicine":plan["medicine"].as_u64().or_else(||p["medicine"].as_u64()).unwrap_or(0),
            "medicine_expire_days":p["medicine_expire_days"].as_u64().unwrap_or(0),
            "series":p["series"].as_i64().unwrap_or_else(|| default_series("Stock"))
        });
        plans.push((count as f64 / target as f64, t));
    }
    if p["sort"] == true {
        plans.sort_by(|a, b| a.0.total_cmp(&b.0));
    }
    if p["first_only"] == true {
        plans.truncate(1);
    }
    Ok(plans.into_iter().map(|(_, t)| t).collect())
}

impl Spec {
    pub fn default_on(&self, key: &str) -> bool {
        self.defaults[key].as_bool().unwrap_or(matches!(
            key,
            "double_check_collapsal_paradigms" | "force_refresh" | "update_depot"
        ))
    }
}
