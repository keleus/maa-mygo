//! Observe only Fight chains. A FightTimes callback can be followed by a
//! stop instead of a battle, and StageDrops.stats contains cumulative counts.
use crate::{
    daily::{self, Session},
    data::game_day,
    model::Profile,
};
use anyhow::Result;
use chrono::{DateTime, Utc};
use serde_json::Value;
use std::collections::{BTreeMap, HashMap};
use uuid::Uuid;

#[derive(Default)]
pub(super) struct Collector(HashMap<u64, Active>);

struct Active {
    id: Uuid,
    client: String,
    session: Session,
    index: Option<usize>,
    round: Option<Round>,
    medicine: u32,
    expiring: u32,
    stones: u32,
    // Across a 04:00 boundary, the core still reports the same stage total.
    previous_day: BTreeMap<String, u32>,
}

struct Round {
    start: DateTime<Utc>,
    series: u32,
    cost: Option<u32>,
}

fn number(value: &Value) -> Option<u32> {
    value.as_u64().and_then(|n| n.try_into().ok())
}

fn drops(data: &Value) -> BTreeMap<String, u32> {
    let mut items = BTreeMap::<String, u32>::new();
    for item in crate::editor::values(data) {
        let id = if item["itemName"] == "furni" {
            "3401"
        } else {
            item["itemId"].as_str().unwrap_or_default().trim()
        };
        if !id.is_empty()
            && id.len() <= 128
            && !id.chars().any(char::is_control)
            && let Some(n) = number(&item["quantity"]).filter(|n| *n > 0)
        {
            let current = items.entry(id.to_owned()).or_default();
            *current = current.saturating_add(n);
        }
    }
    items
}

impl Active {
    fn collect_supplies(&mut self) {
        let s = &mut self.session;
        s.medicines_used = s
            .medicines_used
            .saturating_add(std::mem::take(&mut self.medicine));
        s.expiring_medicines_used = s
            .expiring_medicines_used
            .saturating_add(std::mem::take(&mut self.expiring));
        s.stones_used = s
            .stones_used
            .saturating_add(std::mem::take(&mut self.stones));
    }

    fn save(&mut self) -> Result<()> {
        daily::save(
            self.id,
            game_day(self.session.start_time, &self.client),
            &mut self.index,
            &self.session,
        )
    }

    fn finish(&mut self, now: DateTime<Utc>) -> Result<()> {
        self.collect_supplies();
        self.session.end_time = Some(now);
        self.save()
    }

    fn settle(&mut self, data: &Value, now: DateTime<Utc>) -> Result<()> {
        let stage = data["stage"]["stageCode"].as_str().unwrap_or("").trim();
        let round = self.round.take().unwrap_or(Round {
            start: now,
            series: 1,
            cost: None,
        });
        let current = &self.session;
        let changed = !stage.is_empty() && !current.stage.is_empty() && stage != current.stage;
        let rollover =
            game_day(round.start, &self.client) != game_day(current.start_time, &self.client);
        if changed || rollover {
            if changed {
                self.previous_day.clear();
            } else {
                for (id, n) in &current.drops {
                    let total = self.previous_day.entry(id.clone()).or_default();
                    *total = total.saturating_add(*n);
                }
            }
            let next = Session {
                start_time: round.start,
                stage: if changed {
                    String::new()
                } else {
                    current.stage.clone()
                },
                ..Default::default()
            };
            self.session.end_time = Some(round.start);
            // Medicine and stones before this settlement belong to the new stage.
            if let Err(e) = self.save() {
                super::log(format!("作战日报保存失败 · {e:#}"));
            }
            self.index = None;
            self.session = next;
        }
        if !stage.is_empty() && stage.len() <= 256 && !stage.chars().any(char::is_control) {
            self.session.stage = stage.to_owned();
        }
        self.collect_supplies();
        let s = &mut self.session;
        let times = number(&data["cur_times"])
            .filter(|v| (1..=10).contains(v))
            .unwrap_or(round.series);
        s.times = s.times.saturating_add(times);
        s.rounds = s.rounds.saturating_add(1);
        if let Some(cost) = round.cost {
            s.sanity = s.sanity.saturating_add(if times == round.series {
                cost
            } else {
                (cost / round.series).saturating_mul(times)
            });
        }
        let mut totals = drops(&data["stats"]);
        if !totals.is_empty() {
            for (id, n) in &self.previous_day {
                if let Some(total) = totals.get_mut(id) {
                    *total = total.saturating_sub(*n);
                }
            }
            totals.retain(|_, n| *n > 0);
            s.drops = totals;
        } else {
            for (id, n) in drops(&data["drops"]) {
                let value = s.drops.entry(id).or_default();
                *value = value.saturating_add(n);
            }
        }
        self.save()
    }
}

impl Collector {
    pub(super) fn observe(
        &mut self,
        profile: &Profile,
        code: i32,
        data: &Value,
        now: DateTime<Utc>,
    ) -> Result<()> {
        let Some(task) = data["taskid"].as_u64() else {
            return Ok(());
        };
        if data["taskchain"] != "Fight" {
            return Ok(());
        }
        if code == 10001 {
            self.0.entry(task).or_insert_with(|| Active {
                id: profile.id,
                client: profile.device.client.clone(),
                session: Session {
                    start_time: now,
                    ..Default::default()
                },
                index: None,
                round: None,
                medicine: 0,
                expiring: 0,
                stones: 0,
                previous_day: BTreeMap::new(),
            });
            return Ok(());
        }
        if matches!(code, 10000 | 10002 | 10004) {
            if let Some(mut active) = self.0.remove(&task) {
                active.finish(now)?;
            }
            return Ok(());
        }
        let Some(active) = self.0.get_mut(&task) else {
            return Ok(());
        };
        let d = &data["details"];
        match (code, data["what"].as_str().unwrap_or("")) {
            (20001, _) if data["subtask"] == "ProcessTask" && d["task"] == "StoneConfirm" => {
                active.stones = active.stones.saturating_add(1);
            }
            (20003, "UseMedicine") => {
                let count = if d["is_expiring"] == true {
                    &mut active.expiring
                } else {
                    &mut active.medicine
                };
                *count = count.saturating_add(number(&d["count"]).unwrap_or_default());
            }
            (20003, "FightTimes") => {
                active.round = (d["finished"] != true).then(|| Round {
                    start: now,
                    series: number(&d["series"])
                        .filter(|n| (1..=10).contains(n))
                        .unwrap_or(1),
                    cost: number(&d["sanity_cost"]),
                });
            }
            (20003, "StageDrops") if d.is_object() => active.settle(d, now)?,
            _ => (),
        }
        Ok(())
    }
}

impl Drop for Collector {
    fn drop(&mut self) {
        // A user stop, an error or a control-session quit can end the polling
        // loop without a TaskChainStopped callback.
        let now = Utc::now();
        for active in self.0.values_mut() {
            if let Err(e) = active.finish(now) {
                super::log(format!("作战日报保存失败 · {e:#}"));
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::daily::{Period, Report};
    use chrono::{Duration, TimeZone};
    use serde_json::json;

    fn event(task: u64, what: &str, details: Value) -> Value {
        json!({"taskid":task,"taskchain":"Fight","subtask":"ProcessTask","what":what,"details":details})
    }
    fn stage(code: &str, qty: u32) -> Value {
        json!({"stage":{"stageCode":code},"stats":[{"itemId":"30012","quantity":qty}]})
    }
    fn day(p: &Profile, at: DateTime<Utc>) -> Result<Report> {
        Report::load(
            p.id,
            &p.device.client,
            Period::Day,
            game_day(at, &p.device.client),
        )
    }
    #[test]
    fn settlements_count_real_series_and_replace_cumulative_drops() -> Result<()> {
        let mut c = Collector::default();
        let p = Profile::new("作战");
        let now = Utc.with_ymd_and_hms(2026, 12, 1, 1, 0, 0).unwrap();
        let mut step = |n, code, what: &str, details| {
            c.observe(
                &p,
                code,
                &event(1, what, details),
                now + Duration::seconds(n),
            )
        };
        step(0, 10001, "", Value::Null)?;
        step(1, 20003, "UseMedicine", json!({"count":2}))?;
        step(2, 20003, "FightTimes", json!({"series":6,"sanity_cost":36}))?;
        assert!(!daily::directory(p.id).exists());
        let mut first = stage("1-7", 5);
        first["cur_times"] = json!(4);
        step(60, 20003, "StageDrops", first)?;
        let a = day(&p, now)?;
        assert_eq!(
            (
                a.total.times,
                a.total.sanity,
                a.total.medicine,
                a.total.open
            ),
            (4, 24, 2, 1)
        );
        step(
            61,
            20003,
            "FightTimes",
            json!({"series":3,"sanity_cost":18}),
        )?;
        step(120, 20003, "StageDrops", stage("", 8))?;
        step(
            121,
            20003,
            "FightTimes",
            json!({"series":6,"sanity_cost":36,"finished":true}),
        )?;
        step(123, 10002, "", Value::Null)?;
        let b = day(&p, now)?;
        assert_eq!(b.sessions.len(), 1);
        assert_eq!(b.sessions[0].stage, "1-7");
        assert_eq!(b.total.drops["30012"], 8);
        assert_eq!(
            (b.total.times, b.total.rounds, b.total.sanity, b.total.open),
            (7, 2, 42, 0)
        );
        assert_eq!(b.total.average(), Some(62));
        Ok(())
    }

    #[test]
    fn switched_stages_and_pending_supplies_have_separate_totals() -> Result<()> {
        let mut c = Collector::default();
        let p = Profile::new("作战");
        let now = Utc.with_ymd_and_hms(2026, 12, 1, 2, 0, 0).unwrap();
        let mut step = |n, code, what: &str, details| {
            c.observe(
                &p,
                code,
                &event(1, what, details),
                now + Duration::seconds(n),
            )
        };
        step(0, 10001, "", Value::Null)?;
        step(2, 20003, "StageDrops", stage("1-7", 6))?;
        step(
            3,
            20003,
            "UseMedicine",
            json!({"count":1,"is_expiring":true}),
        )?;
        step(4, 20001, "", json!({"task":"StoneConfirm"}))?;
        step(5, 20003, "FightTimes", json!({"series":2,"sanity_cost":36}))?;
        step(10, 20003, "StageDrops", stage("2-1", 3))?;
        step(
            11,
            20003,
            "StageDrops",
            json!({"drops":[{"itemId":"furni","itemName":"furni","quantity":1}]}),
        )?;
        step(13, 20003, "UseMedicine", json!({"count":2}))?;
        step(15, 10004, "", Value::Null)?;
        let b = day(&p, now)?;
        assert_eq!(b.sessions.len(), 2);
        assert_eq!(b.sessions[0].end_time, Some(now + Duration::seconds(5)));
        assert_eq!(
            (
                b.sessions[0].stones_used,
                b.sessions[0].expiring_medicines_used
            ),
            (0, 0)
        );
        assert_eq!(
            (
                b.sessions[1].times,
                b.sessions[1].sanity,
                b.sessions[1].stones_used
            ),
            (3, 36, 1)
        );
        assert_eq!(
            (b.total.expiring, b.total.medicine, b.total.stones),
            (1, 2, 1)
        );
        assert_eq!(b.total.drops["30012"], 9);
        assert_eq!(b.total.drops["3401"], 1);
        Ok(())
    }

    #[test]
    fn skips_empty_chains_and_other_task_types_and_handles_early_stops() -> Result<()> {
        let p = Profile::new("作战");
        let now = Utc::now();
        let mut c = Collector::default();
        c.observe(&p, 10001, &event(1, "", Value::Null), now)?;
        let mut other = event(1, "StageDrops", stage("1-7", 9));
        other["taskchain"] = json!("Copilot");
        c.observe(&p, 20003, &other, now)?;
        c.observe(&p, 20003, &event(2, "StageDrops", stage("1-7", 5)), now)?;
        c.observe(
            &p,
            20003,
            &event(1, "FightTimes", json!({"sanity_cost":36,"series":6})),
            now,
        )?;
        c.observe(&p, 10000, &event(1, "", Value::Null), now)?;
        assert!(!daily::directory(p.id).exists());
        c.observe(&p, 10001, &event(3, "", Value::Null), now)?;
        c.observe(&p, 20003, &event(3, "UseMedicine", json!({"count":2})), now)?;
        drop(c);
        let b = day(&p, now)?;
        assert_eq!(
            (
                b.total.medicine,
                b.total.times,
                b.total.sanity,
                b.total.open
            ),
            (2, 0, 0, 0)
        );
        Ok(())
    }

    #[test]
    fn continuing_stage_across_server_reset_subtracts_the_old_baseline() -> Result<()> {
        for (client, hour) in [("Official", 20), ("YoStarJP", 19), ("YoStarEN", 11)] {
            let mut p = Profile::new("跨日");
            p.device.client = client.into();
            let mut c = Collector::default();
            let reset = Utc.with_ymd_and_hms(2026, 12, 1, hour, 0, 0).unwrap();
            let mut step = |n, code, what: &str, details| {
                c.observe(
                    &p,
                    code,
                    &event(1, what, details),
                    reset + Duration::seconds(n),
                )
            };
            step(-120, 10001, "", Value::Null)?;
            step(
                -50,
                20003,
                "FightTimes",
                json!({"series":2,"sanity_cost":12}),
            )?;
            step(10, 20003, "StageDrops", stage("1-7", 3))?;
            step(
                15,
                20003,
                "FightTimes",
                json!({"series":2,"sanity_cost":12}),
            )?;
            step(60, 20003, "StageDrops", stage("1-7", 6))?;
            step(90, 20003, "StageDrops", stage("1-7", 8))?;
            step(91, 10002, "", Value::Null)?;
            let yesterday = day(&p, reset - Duration::minutes(1))?;
            let today = day(&p, reset)?;
            assert_eq!(yesterday.total.drops["30012"], 3);
            assert_eq!(today.total.drops["30012"], 5);
            assert_eq!((yesterday.total.times, today.total.times), (2, 3));
            assert_eq!(today.buckets[0].totals.times, 3);
        }
        Ok(())
    }
}
