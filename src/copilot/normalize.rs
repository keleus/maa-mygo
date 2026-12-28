//! Windows also repairs obsolete scripts before submitting them. Changes are
//! deterministic and apply to a private execution copy and to its preview.
use super::{Maps, source::clip};
use serde_json::{Value, json};

fn array<'a>(value: &'a mut Value, key: &str) -> &'a mut [Value] {
    value
        .get_mut(key)
        .and_then(Value::as_array_mut)
        .map(Vec::as_mut_slice)
        .unwrap_or_default()
}

impl Maps {
    pub fn register_operator(&mut self, name: &str, rarity: u64) {
        let max_skill = match rarity {
            6.. => 3,
            5 if name == "阿米娅" => 3,
            4.. => 2,
            3 => 1,
            _ => 0,
        };
        self.skills
            .entry(name.into())
            .and_modify(|n| *n = max_skill.max(*n))
            .or_insert(max_skill);
    }

    fn fix_operator(&self, op: &mut Value, notes: &mut Vec<String>) {
        let Some(name) = op["name"].as_str() else {
            return;
        };
        let max = self.skills.get(name).copied().unwrap_or(3);
        let name = clip(name, 48);
        let mut skill = op["skill"].as_u64().unwrap_or(0);
        if skill > max {
            notes.push(format!("{name} 没有 {skill} 技能，改为默认技能"));
            op["skill"] = json!(0);
            skill = 0;
        }
        let req = &op["requirements"];
        if !req.is_object() && !req.is_null() {
            return;
        }
        let mut elite = skill.saturating_sub(1);
        let level = req["skill_level"].as_u64().unwrap_or(0);
        if level > 7 || req["module"].as_i64().is_some_and(|v| v > 0) {
            elite = 2;
        } else if level > 4 {
            elite = elite.max(1);
        }
        if req["elite"].as_u64().unwrap_or(0) < elite {
            op["requirements"]["elite"] = json!(elite);
            notes.push(format!("{name} 的技能或模组至少需要精 {elite}，已补齐要求"));
        }
    }

    pub(super) fn normalize(&self, data: &mut Value) -> Vec<String> {
        let mut notes = Vec::new();
        if data["type"] == "SSS" || data["stages"].is_array() {
            return notes;
        }
        for op in array(data, "opers") {
            self.fix_operator(op, &mut notes);
        }
        for group in array(data, "groups") {
            for op in array(group, "opers") {
                self.fix_operator(op, &mut notes);
            }
        }
        for (i, action) in array(data, "actions").iter_mut().enumerate() {
            if !action["location"].is_array() {
                continue;
            }
            match action["type"]
                .as_str()
                .unwrap_or_default()
                .to_ascii_lowercase()
                .as_str()
            {
                "skill" | "retreat" | "bullettime" | "skillusage" | "技能" | "撤退"
                | "子弹时间" | "技能用法"
                    if action["name"].is_string() =>
                {
                    let obj = action.as_object_mut().unwrap();
                    obj.remove("name");
                    obj.remove("role");
                    notes.push(format!("第 {} 步同时指定干员和坐标，按坐标执行", i + 1));
                }
                "click" | "点击" if action["rect"].is_array() => {
                    action.as_object_mut().unwrap().remove("location");
                    notes.push(format!("第 {} 步同时指定区域和坐标，优先点击区域", i + 1));
                }
                _ => (),
            }
        }
        notes
    }
}
