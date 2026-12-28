//! Copilot reports the original list index on file load, then the battle
//! result as a ProcessTask start. A task-chain completion alone is ambiguous.
use crate::editor::values;
use serde_json::Value;

pub(super) fn relevant_start(s: &str) -> bool {
    s.contains("StageDrops-Stars-3")
        || s.contains("StageDrops-Stars-Adverse")
        || s.contains("BattleStartAll")
}

fn field<'a>(value: &'a Value, name: &str) -> &'a str {
    value[name].as_str().unwrap_or_default().trim()
}

pub(super) fn error(data: &Value) -> Option<String> {
    let d = &data["details"];
    if data["why"] == "OperatorMissing" {
        let missing = d["opers"]
            .as_object()
            .into_iter()
            .flatten()
            .map(|(name, choices)| {
                let options = values(choices)
                    .iter()
                    .map(|op| field(op, "name"))
                    .filter(|s| !s.is_empty())
                    .collect::<Vec<_>>();
                if options.is_empty() || options == [name] {
                    name.clone()
                } else {
                    format!("{name}（{}）", options.join(" / "))
                }
            })
            .collect::<Vec<_>>()
            .join("、");
        return Some(format!("自动编队缺少干员 · {missing}"));
    }
    Some(match field(data, "what") {
        "UserAdditionalOperInvalid" => format!("额外干员名称无效 · {}", field(d, "name")),
        "CopilotFileReadError" => "核心无法解析作业，请检查文件格式".into(),
        "CopilotStageNotSupported" => format!(
            "当前地图资源不支持关卡「{}」，请先同步资源",
            field(d, "stage_name")
        ),
        "OperboxDataParseFailed" => "干员名册与当前资源不匹配，请更新资源或重新获取名册".into(),
        _ => return None,
    })
}

fn action(name: &str) -> &str {
    match name {
        "Deploy" => "部署",
        "Skill" | "UseSkill" => "使用技能",
        "Retreat" => "撤退",
        "SpeedUp" | "SwitchSpeed" => "切换倍速",
        "SkillUsage" => "调整技能用法",
        "Output" => "提示",
        "SkillDaemon" => "等待战斗结束",
        "MoveCamera" => "移动镜头",
        "BulletTime" => "子弹时间",
        "DrawCard" => "抽取干员",
        "Restart" => "重新开始",
        "CheckIfStartOver" => "检查是否重开",
        "ResetStopwatch" => "重置计时",
        "Click" => "点击",
        "Swipe" => "滑动",
        "SetUnitLocation" => "设置干员位置",
        _ => name,
    }
}

pub(super) fn progress(data: &Value) -> Option<String> {
    let d = &data["details"];
    let get = |key| field(d, key);
    let text = match field(data, "what") {
        "CopilotListLoadTaskFileSuccess" => format!("已载入作业 · {}", get("stage_name")),
        "CopilotPrecheckFile" => format!("预检编队 · {}", get("nav_name")),
        "BattleFormation" => format!(
            "自动编队 · {}",
            values(&d["formation"])
                .iter()
                .filter_map(Value::as_str)
                .collect::<Vec<_>>()
                .join("、")
        ),
        "BattleFormationParseFailed" => "编队识别失败，请检查干员列表和排序".into(),
        "BattleFormationSelected" => {
            let group = get("group_name");
            let oper = get("selected");
            if group.is_empty() || group == oper {
                format!("已选干员 · {oper}")
            } else {
                format!("已选干员 · {group} → {oper}")
            }
        }
        "BattleFormationOperUnavailable" => {
            let reason = match get("requirement_type") {
                "elite" => "精英化",
                "level" => "等级",
                "skill_level" => "技能等级",
                "module" => "模组",
                other => other,
            };
            format!("{} 的{reason}未达作业要求", get("oper_name"))
        }
        "BattleFormationOperboxMatched" => format!(
            "干员名册匹配 · {}",
            values(&d["matched_groups"])
                .iter()
                .map(|g| format!("{} → {}", field(g, "group_name"), field(g, "oper_name")))
                .collect::<Vec<_>>()
                .join("、")
        ),
        "BattleFormationOperbox1Unmatched" => format!(
            "缺少「{}」，可尝试借用助战「{}」",
            get("group_name"),
            get("may_borrow_oper")
        ),
        "CopilotAction" => {
            let mut step = [action(get("action")), get("target"), get("doc")]
                .into_iter()
                .filter(|s| !s.is_empty())
                .collect::<Vec<_>>()
                .join(" · ");
            if let Some(t) = d["elapsed_time"].as_u64() {
                step.push_str(&format!(" · {t} 毫秒"));
            }
            step
        }
        "SSSStage" => format!("保全派驻 · {}", get("stage")),
        "SSSSettlement" => format!(
            "保全结算 · {}",
            match field(data, "why") {
                "Recognition error or JSON does not support this." =>
                    "关卡识别失败，或作业未收录当前关卡",
                "Can't win, run!" => "已达到此关的重试上限",
                reason => reason,
            }
        ),
        "SSSGamePass" => "保全派驻已通关".into(),
        "UnsupportedLevel" => format!("当前资源不支持关卡 · {}", get("level")),
        _ => return None,
    };
    Some(text.chars().take(500).collect())
}

#[derive(Default)]
pub(super) struct Progress {
    // Bind the event to the chain and core task as well as the row. Never
    // guess the first checked item if a core does not supply a usable id.
    loaded: Option<(String, u64, usize)>,
}

impl Progress {
    pub(super) fn current(&self) -> Option<usize> {
        self.loaded.as_ref().map(|(_, _, row)| *row)
    }

    pub(super) fn completed(&mut self, code: i32, data: &Value) -> Option<usize> {
        let chain = field(data, "taskchain");
        if !matches!(chain, "Copilot" | "ParadoxCopilot") {
            return None;
        }
        let task = data["taskid"].as_u64();
        match code {
            10000..=10002 | 10004 => self.loaded = None,
            20003 if data["what"] == "CopilotListLoadTaskFileSuccess" => {
                self.loaded = data["details"]["id"]
                    .as_u64()
                    .filter(|n| *n < crate::copilot::LIMIT as u64)
                    .zip(task)
                    .map(|(id, task)| (chain.into(), task, id as usize));
            }
            20001
                if matches!(
                    field(&data["details"], "task"),
                    "StageDrops-Stars-3" | "StageDrops-Stars-Adverse"
                ) =>
            {
                if let Some((name, id, row)) = self.loaded.as_ref()
                    && name == chain
                    && Some(*id) == task
                {
                    let result = *row;
                    self.loaded = None;
                    return Some(result);
                }
            }
            _ => (),
        }
        None
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn consumes_only_the_matching_loaded_row_on_three_stars_or_raid_success() {
        for chain in ["Copilot", "ParadoxCopilot"] {
            let mut progress = Progress::default();
            let load = |i| json!({"taskchain":chain, "taskid":4,"what":"CopilotListLoadTaskFileSuccess","details":{"id":i}});
            let result =
                |task, id, name| json!({"taskchain":name,"taskid":id,"details":{"task":task}});
            for success in ["StageDrops-Stars-3", "StageDrops-Stars-Adverse"] {
                let win = result(success, 4, chain);
                let mut missing_load = load(2);
                missing_load.as_object_mut().unwrap().remove("taskid");
                let mut missing_win = win.clone();
                missing_win.as_object_mut().unwrap().remove("taskid");
                progress.completed(20003, &missing_load);
                assert_eq!(progress.current(), None);
                assert_eq!(progress.completed(20001, &missing_win), None);
                assert_eq!(progress.completed(20001, &win), None);
                progress.completed(20003, &load(7));
                assert_eq!(progress.current(), Some(7));
                assert_eq!(
                    progress.completed(20001, &result("StageDrops-Stars-2", 4, chain)),
                    None
                );
                assert_eq!(
                    progress.completed(20001, &result(success, 4, "Fight")),
                    None
                );
                assert_eq!(progress.completed(20001, &result(success, 5, chain)), None);
                assert_eq!(progress.completed(20002, &win), None);
                assert_eq!(progress.completed(20001, &win), Some(7));
                assert_eq!(progress.current(), None);
                assert_eq!(progress.completed(20001, &win), None);
                for code in [10000, 10002, 10004] {
                    progress.completed(20003, &load(3));
                    progress.completed(code, &win);
                    assert_eq!(progress.completed(20001, &win), None);
                }
                for id in [-1, 200] {
                    progress.completed(20003, &load(1));
                    progress.completed(20003, &load(id));
                    assert_eq!(progress.completed(20001, &win), None);
                }
            }
        }
    }

    #[test]
    fn reports_precheck_and_formation_details_in_chinese() {
        let e = error(&json!({"why":"OperatorMissing","details":{"opers":{"先锋":[{"name":"芬"},{"name":"桃金娘"}]}}})).unwrap();
        assert!(e.contains("先锋（芬 / 桃金娘）"));
        assert_eq!(progress(&json!({"what":"CopilotAction","details":{"action":"Deploy","target":"芬","doc":"向右","elapsed_time":17}})).unwrap(), "部署 · 芬 · 向右 · 17 毫秒");
        assert!(
            progress(&json!({"what":"SSSStage","details":{"stage":"LT-3"}}))
                .unwrap()
                .contains("LT-3")
        );
    }
}
