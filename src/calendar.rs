//! Task days follow the game server's 04:00 reset. Wall-clock timers are local.
use crate::{
    data::{game_day, read},
    model::{Profile, Task},
    update::Runtime,
};
use chrono::{DateTime, Datelike, NaiveDateTime, Utc};
use serde_json::{Value, json};

pub fn events(runtime: &Runtime) -> Value {
    runtime
        .layers()
        .iter()
        .rev()
        .find_map(|r| read(r.join("gui/StageActivityV2.json")))
        .unwrap_or_default()
}

#[derive(Clone, Copy)]
pub struct EventStage<'a> {
    pub stage: &'a Value,
    pub activity: &'a Value,
    pub minimum: Option<&'a str>,
    pub start: NaiveDateTime,
    pub end: NaiveDateTime,
}
impl<'a> EventStage<'a> {
    pub fn code(&self) -> Option<&'a str> {
        field(self.stage, "Value", "value")
            .as_str()
            .filter(|s| !s.is_empty())
    }
    pub fn property(&self, key: &str, alt: &str) -> Option<&'a str> {
        field(self.stage, key, alt).as_str()
    }
    pub fn activity_property(&self, key: &str, alt: &str) -> Option<&'a str> {
        field(self.activity, key, alt).as_str()
    }

    pub fn open_at(&self, now: NaiveDateTime) -> bool {
        (self.start..=self.end).contains(&now)
    }
}
fn field<'a>(object: &'a Value, key: &str, alternate: &str) -> &'a Value {
    object.get(key).unwrap_or(&object[alternate])
}
fn period(activity: &Value) -> Option<(NaiveDateTime, NaiveDateTime)> {
    let date = |s: &Value| {
        let v = s.as_str()?;
        NaiveDateTime::parse_from_str(v, "%Y/%m/%d %H:%M:%S")
            .or_else(|_| NaiveDateTime::parse_from_str(v, "%Y-%m-%d %H:%M:%S"))
            .or_else(|_| DateTime::parse_from_rfc3339(v).map(|d| d.naive_utc()))
            .ok()
    };
    let start = date(field(activity, "UtcStartTime", "utcStartTime"))?;
    let end = date(field(activity, "UtcExpireTime", "utcExpireTime"))?;
    (start <= end).then_some((start, end))
}

pub struct Calendar<'a> {
    data: &'a Value,
    now: NaiveDateTime,
    weekday: usize,
}

impl<'a> Calendar<'a> {
    pub fn new(data: &'a Value, client: &str, now: DateTime<Utc>) -> Self {
        Self {
            data: &data[if client == "Bilibili" {
                "Official"
            } else {
                client
            }],
            now: now.naive_utc(),
            weekday: game_day(now, client).weekday().num_days_from_monday() as usize,
        }
    }
    pub fn all_open(&self) -> bool {
        period(&self.data["resourceCollection"]).is_some_and(|(a, b)| (a..=b).contains(&self.now))
    }
    pub fn has_feed(&self) -> bool {
        self.data
            .get("sideStoryStage")
            .is_some_and(|g| g.is_object() || g.is_array())
    }
    pub fn entries(&self) -> impl Iterator<Item = EventStage<'_>> {
        let groups = &self.data["sideStoryStage"];
        groups
            .as_object()
            .into_iter()
            .flat_map(|v| v.values())
            .chain(groups.as_array().into_iter().flatten())
            .flat_map(|group| {
                let stages = field(group, "Stages", "stages");
                let group_activity = field(group, "Activity", "activity");
                stages
                    .as_array()
                    .into_iter()
                    .flatten()
                    .filter_map(move |stage| {
                        let activity = field(stage, "Activity", "activity");
                        let activity = if activity.is_object() {
                            activity
                        } else {
                            group_activity
                        };
                        let (start, end) = period(activity)?;
                        let minimum = field(stage, "MinimumRequired", "minimumRequired")
                            .as_str()
                            .or_else(|| {
                                field(group, "MinimumRequired", "minimumRequired").as_str()
                            });
                        Some(EventStage {
                            stage,
                            activity,
                            start,
                            end,
                            minimum,
                        })
                    })
            })
    }
    pub fn stages(&self) -> impl Iterator<Item = &Value> {
        self.entries()
            .filter(|e| e.open_at(self.now))
            .map(|e| e.stage)
    }
    pub fn open(&self, stage: &str) -> bool {
        let mut found = false;
        for entry in self.entries() {
            if entry.code().is_some_and(|s| s.eq_ignore_ascii_case(stage)) {
                found = true;
                if entry.open_at(self.now) {
                    return true;
                }
            }
        }
        if found {
            return false;
        }
        self.regular_open(stage)
    }
    pub fn regular_open(&self, stage: &str) -> bool {
        // Explicitly typed, unlisted stages remain available for new resources.
        let Some((family, level)) = stage.rsplit_once('-') else {
            return true;
        };
        if level.parse::<u8>().is_err() {
            return true;
        }
        let open = match family {
            "CE" => "2467",
            "AP" => "1467",
            "CA" => "2357",
            "SK" => "1356",
            "PR-A" => "1457",
            "PR-B" => "1256",
            "PR-C" => "3467",
            "PR-D" => "2367",
            _ => return true,
        };
        self.all_open() || open.as_bytes().contains(&(b'1' + self.weekday as u8))
    }
    pub fn fight_stage(&self, task: &Task) -> Option<String> {
        let stage = task.params["stage"].as_str().unwrap_or_default();
        let backup = task.params["backup_stages"].as_array();
        if backup.is_none_or(Vec::is_empty) {
            return Some(stage.to_owned());
        }
        std::iter::once(stage)
            .chain(backup.into_iter().flatten().filter_map(Value::as_str))
            .find(|v| self.open(v))
            .map(str::to_owned)
    }
    pub fn apply(&self, profile: &mut Profile, log: impl Fn(String)) {
        profile.tasks.retain_mut(|task| {
            if !task.enabled {
                return false;
            }
            if !task.days[self.weekday] {
                log(format!("跳过 · {} · 今天不在任务周计划内", task.title()));
                return false;
            }
            if matches!(task.kind.as_str(), "Fight" | "Stock")
                && task.params["extend_medicine"] == true
                && self
                    .entries()
                    .any(|x| x.open_at(self.now) && x.end - self.now < chrono::Duration::days(2))
            {
                let days = 7 - self.weekday as u64;
                let normal = task.params["medicine_expire_days"].as_u64().unwrap_or(0);
                task.params["medicine_expire_days"] = json!(normal.max(days));
            }
            if task.kind == "Fight" {
                let Some(stage) = self.fight_stage(task) else {
                    log(format!("跳过 · {} · 今天没有开放的候选关卡", task.title()));
                    return false;
                };
                if !stage.is_empty() && task.params["stage"] != stage {
                    log(format!("{} · 使用备用关卡 {stage}", task.title()));
                    task.params["stage"] = json!(stage);
                }
            }
            if task.kind == "Stock" {
                if (task.params["skip_events"] == true && self.stages().next().is_some())
                    || (task.params["skip_resource"] == true && self.all_open())
                {
                    log("按活动条件跳过库存保持".into());
                    return false;
                }
                if let Some(plans) = task.params["plans"].as_array_mut() {
                    plans.retain(|v| v["stage"].as_str().is_some_and(|s| self.open(s)));
                    if plans.is_empty() {
                        log("库存计划中的关卡今天均未开放".into());
                        return false;
                    }
                }
            }
            true
        });
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use chrono::{Duration, TimeZone};
    fn monday() -> DateTime<Utc> {
        Utc.with_ymd_and_hms(2026, 12, 27, 20, 0, 0)
            .single()
            .unwrap()
    }
    #[test]
    fn stage_rotation_respects_reset_and_event_overrides() {
        let data = json!({"Official":{
            "resourceCollection":{"UtcStartTime":"2026/12/28 00:00:00","UtcExpireTime":"2026/12/28 12:00:00"},
            "sideStoryStage":{"x":{"Activity":{"UtcStartTime":"2026/12/26 12:00:00","UtcExpireTime":"2026/12/27 20:00:00"},"Stages":[{"Value":"ZZ-8"}]}}
        }});
        let mo = Calendar::new(&data, "Official", monday());
        assert!(mo.open("AP-5") && mo.open("PR-A-1") && mo.open("PR-B-2"));
        assert!(!mo.open("CE-6") && !mo.open("PR-D-2"));
        assert!(mo.open("ZZ-8") && mo.open("MA-NEW") && mo.open("1-7"));
        let su = Calendar::new(&data, "Official", monday() - Duration::seconds(1));
        assert!(su.open("CE-6") && !su.open("PR-B-1"));
        let during = Calendar::new(&data, "Bilibili", monday() + Duration::hours(4));
        assert!(during.open("CE-6") && !during.open("ZZ-8"));
        let en = Calendar::new(&data, "YoStarEN", monday());
        assert!(en.open("CE-6"));
    }
    #[test]
    fn fight_priority_preview_and_runtime_use_the_same_first_open_stage() {
        use crate::editor::{Edit, FIGHT_STAGES, edit};
        let cal = Calendar::new(&Value::Null, "Official", monday());
        let mut fight = Task::new("Fight");
        fight.params["stage"] = json!("CE-6");
        fight.params["backup_stages"] = json!(["AP-5", "1-7"]);
        assert_eq!(cal.fight_stage(&fight).as_deref(), Some("AP-5"));
        edit(&mut fight, Edit::Move(FIGHT_STAGES, 2, 1)).unwrap();
        assert_eq!(cal.fight_stage(&fight).as_deref(), Some("1-7"));
        let mut run = Profile::new("优先级");
        run.tasks = vec![fight.clone()];
        cal.apply(&mut run, |_| {});
        assert_eq!(run.tasks.len(), 1);
        let params = run.params(&run.tasks[0]);
        assert_eq!(params["stage"], "1-7");
        assert_eq!(params["series"], 0);
        for key in ["times", "backup_stages", FIGHT_STAGES] {
            assert!(params.get(key).is_none());
        }
        assert_eq!(fight.params["stage"], "CE-6");
        assert_eq!(fight.params["backup_stages"], json!(["1-7", "AP-5"]));
        fight.params["backup_stages"] = json!(["CA-5"]);
        run.tasks = vec![fight];
        cal.apply(&mut run, |_| {});
        assert!(run.tasks.is_empty());
    }
    #[test]
    fn first_open_backup_and_whole_task_weekdays() {
        let mut p = Profile::new("A");
        p.tasks = vec![Task::new("Fight"), Task::new("Infrast"), Task::new("Stock")];
        p.tasks[0].params = json!({"stage":"CE-6","backup_stages":["CA-5","1-7"]});
        p.tasks[1].days[0] = false;
        p.tasks[2].params = json!({"plans":[{"stage":"CA-5"},{"stage":"PR-A-1"}]});
        let cal = Calendar::new(&Value::Null, "Official", monday());
        cal.apply(&mut p, |_| {});
        assert_eq!(p.tasks.len(), 2);
        assert_eq!(p.tasks[0].params["stage"], "1-7");
        assert!(p.params(&p.tasks[0]).get("backup_stages").is_none());
        assert_eq!(p.tasks[1].params["plans"], json!([{"stage":"PR-A-1"}]));
        p.tasks[0].params = json!({"stage":"CE-6","backup_stages":["CA-5"]});
        assert_eq!(cal.fight_stage(&p.tasks[0]), None);
    }
}
