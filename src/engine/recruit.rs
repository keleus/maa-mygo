//! MaaCore's Recruit.times counts new confirmations only. Inspect the board
//! immediately before this task, after any preceding queue entries have run.
mod vision;

use super::{Core, Mode, Profile, Task, control::Format, log, stopped};
use anyhow::{Result, ensure};
use serde_json::{Value, json};

const STATES: [&str; 5] = ["Running", "Empty", "Done", "Locked", "Unknown"];
pub(super) const PREFIX: &str = "MaaMacRecruitSlot";

pub(super) fn limited(task: &Task) -> bool {
    task.kind == "Recruit"
        && task.params["times"].as_u64().unwrap_or(0) > 0
        && task.params["recruit_limit"].as_u64().unwrap_or(0) > 0
}

// Extend the already localized tasks in a private resource layer. The probes
// must never inherit ClickSelf or the follow-up steps of the original buttons.
pub(super) fn resources() -> Value {
    let mut tasks = json!({});
    // Same 1280x720 slot boundaries as AutoRecruitTask::slot_index_from_rect.
    for i in 0..4 {
        let x = (i % 2) * 640;
        let (y, h) = if i < 2 { (300, 144) } else { (444, 276) };
        let roi = [x, y, 640, h];
        for (state, mut probe) in [
            ("Running", json!({"baseTask":"RecruitNow","roi":roi})),
            ("Empty", json!({"baseTask":"StartRecruit","roi":roi})),
            (
                "Done",
                json!({"baseTask":"RecruitFinish","template":"RecruitFinish.png","roi":roi}),
            ),
            (
                "Locked",
                json!({"algorithm":"OcrDetect","roi":roi,
                "text":["办公室","辦公室","Office","事務室","사무실"]}),
            ),
            ("Unknown", json!({"algorithm":"JustReturn"})),
        ] {
            let name = format!("{PREFIX}{i}{state}");
            probe["action"] = json!("DoNothing");
            probe["postDelay"] = json!(0);
            probe["next"] = json!([]);
            tasks[&name] = probe;
        }
    }
    tasks
}

#[derive(Default)]
pub(super) struct Slots {
    seen: [Option<Slot>; 4],
}
#[derive(Clone, Copy, Debug, PartialEq)]
enum Slot {
    Running,
    Empty,
    Done,
    Locked,
    Unknown,
}

impl Slots {
    pub(super) fn record(&mut self, task: &str) {
        let Some(suffix) = task.strip_prefix(PREFIX) else {
            return;
        };
        let Some((index, state)) = suffix.split_at_checked(1) else {
            return;
        };
        let Some(slot) = index
            .parse::<usize>()
            .ok()
            .and_then(|i| self.seen.get_mut(i))
        else {
            return;
        };
        *slot = Some(match state {
            "Running" => Slot::Running,
            "Empty" => Slot::Empty,
            "Done" => Slot::Done,
            "Locked" => Slot::Locked,
            _ => Slot::Unknown,
        });
    }

    // Each fallback task tests one slot and stops at the first match.
    fn probes(&self) -> impl Iterator<Item = Task> + '_ {
        self.seen.iter().enumerate().filter_map(|(i, slot)| {
            if slot.is_some() {
                return None;
            }
            let mut task = Task::new("Custom");
            task.name = format!("复核第 {} 个招募位", i + 1);
            task.params = json!({"task_names": STATES.map(|state| format!("{PREFIX}{i}{state}"))});
            Some(task)
        })
    }

    fn merge(&mut self, fallback: Self) {
        for (slot, result) in self.seen.iter_mut().zip(fallback.seen) {
            if slot.is_none() {
                *slot = result;
            }
        }
    }

    fn plan(&self, task: &Task) -> Result<Option<Task>> {
        ensure!(
            self.seen.iter().all(Option::is_some),
            "未收到完整的招募位识别结果，已停止招募"
        );
        let count = |state| self.seen.iter().filter(|s| **s == Some(state)).count() as u64;
        let running = count(Slot::Running);
        let unknown = count(Slot::Unknown);
        let limit = task.params["recruit_limit"].as_u64().unwrap_or(0);
        // A missed button must never create extra capacity.
        let times = task.params["times"]
            .as_u64()
            .unwrap_or(0)
            .min(limit.saturating_sub(running + unknown));
        log(format!(
            "公开招募 · 进行中 {running}，已完成 {}，上限 {limit}，本次最多新开 {times} 个",
            count(Slot::Done)
        ));
        if unknown > 0 {
            log(format!("有 {unknown} 个招募位未识别，按占用名额处理"));
        }
        if times > 0 {
            // Recruit collects completed hires before spending any permits.
            let mut plan = task.clone();
            plan.params["times"] = json!(times);
            Ok(Some(plan))
        } else if count(Slot::Done) > 0 {
            // A zero-times Recruit means tag recognition, not collection.
            Ok(Some(custom(
                "领取已完成的招募",
                &["RecruitFinish", "RecruitFlag"],
            )))
        } else {
            Ok(None)
        }
    }
}

fn custom(name: &str, entries: &[&str]) -> Task {
    let mut task = Task::new("Custom");
    task.name = name.into();
    task.params = json!({"task_names":entries});
    task
}

impl Core {
    pub(super) fn recruit(&self, p: &Profile, task: &Task, mode: Mode) -> Result<()> {
        let started = std::time::Instant::now();
        self.append(p, &custom("进入公开招募", &["RecruitBegin"]))?;
        if mode == Mode::Verify {
            for probe in Slots::default().probes() {
                self.append(p, &probe)?;
            }
            return self.append(p, task).map(|_| ());
        }
        self.execute(p)?;
        ensure!(!stopped(), "已停止");
        let mut slots = self
            .cached_frame(Format::Png)
            .ok()
            .and_then(|png| vision::read(png, &p.device.client))
            .unwrap_or_default();
        ensure!(!stopped(), "已停止");
        if slots.seen.contains(&None) {
            for probe in slots.probes() {
                self.append(p, &probe)?;
            }
            slots.merge(self.execute(p)?.slots);
        }
        log(format!("公招检查耗时 {} ms", started.elapsed().as_millis()));
        if let Some(plan) = slots.plan(task)? {
            self.append(p, &plan)?;
            self.execute(p)?;
        }
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use Slot::*;

    fn capped(times: u64, limit: u64) -> Task {
        let mut task = Task::new("Recruit");
        task.params["times"] = json!(times);
        task.params["recruit_limit"] = json!(limit);
        task
    }

    fn board(slots: [Slot; 4]) -> Slots {
        Slots {
            seen: slots.map(Some),
        }
    }

    #[test]
    fn unlimited_legacy_and_read_only_skip_the_scan() {
        let mut t = Task::new("Recruit");
        assert_eq!(t.params["recruit_limit"], 0);
        assert!(!limited(&t));
        t.params.as_object_mut().unwrap().remove("recruit_limit");
        assert!(!limited(&t));
        assert!(!limited(&capped(0, 2)));
        assert!(limited(&capped(3, 2)));
    }

    #[test]
    fn new_confirmations_obey_both_limits() {
        let p = Profile::new("招募");
        for (slots, times, limit, expected) in [
            ([Running, Done, Empty, Empty], 3, 2, 1),
            ([Done, Done, Empty, Empty], 3, 2, 2),
            ([Empty, Empty, Done, Empty], 1, 3, 1),
            ([Empty, Empty, Locked, Locked], 3, 2, 2),
            ([Unknown, Empty, Empty, Empty], 4, 2, 1),
            ([Empty; 4], 9, 4, 4),
        ] {
            let task = capped(times, limit);
            let plan = board(slots).plan(&task).unwrap().unwrap();
            assert_eq!(plan.kind, "Recruit");
            let mut expected_params = p.params(&task);
            expected_params["times"] = json!(expected);
            assert_eq!(p.params(&plan), expected_params);
            assert!(expected_params.get("recruit_limit").is_none());
            assert_eq!(task.params["times"], times);
        }
    }

    #[test]
    fn at_capacity_only_collect_finished_hires() {
        let mut task = capped(3, 2);
        task.params["expedite"] = json!(true);
        for slots in [
            [Running, Running, Empty, Empty],
            [Running, Running, Running, Empty],
            [Running, Unknown, Empty, Empty],
        ] {
            assert!(board(slots).plan(&task).unwrap().is_none());
        }
        let collect = board([Running, Running, Done, Empty])
            .plan(&task)
            .unwrap()
            .unwrap();
        assert_eq!(collect.kind, "Custom");
        assert_eq!(
            collect.params["task_names"],
            json!(["RecruitFinish", "RecruitFlag"])
        );
    }

    #[test]
    fn scan_is_read_only_and_requires_all_four_callbacks() {
        let graph = resources();
        let mut slots = Slots::default();
        let task = capped(3, 2);
        let probes: Vec<_> = slots.probes().collect();
        assert_eq!(probes.len(), 4);
        for (i, state) in ["Done", "Empty", "Running", "Locked"].iter().enumerate() {
            assert!(slots.plan(&task).is_err());
            let name = format!("{PREFIX}{i}{state}");
            let candidates = probes[i].params["task_names"].as_array().unwrap();
            assert!(candidates.contains(&json!(name)));
            for candidate in candidates {
                let probe = &graph[candidate.as_str().unwrap()];
                assert_eq!(probe["action"], "DoNothing");
                assert_eq!(probe["next"], json!([]));
            }
            slots.record(&name);
            slots.record(&name);
        }
        assert_eq!(slots.plan(&task).unwrap().unwrap().params["times"], 1);
    }
}
