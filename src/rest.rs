//! A one-shot dorm revisit belongs to the original device and task. The
//! resident queue never sleeps or changes the user's recurring timers.
use crate::model::{Device, Profile, Settings, Task};
use chrono::{DateTime, Duration, Utc};
use serde::{Deserialize, Serialize};
use uuid::Uuid;

pub const PREFIX: &str = "@maamac:rest:";

pub fn enabled(task: &Task) -> bool {
    task.kind == "Infrast"
        && task.enabled
        && task.params["smart_rest"] == true
        && task.params["mode"].as_i64().unwrap_or(0) == 0
        && task.params["facility"]
            .as_array()
            .is_some_and(|a| a.iter().any(|v| v == "Dorm"))
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct Plan {
    pub task: Uuid,
    pub at: DateTime<Utc>,
    pub waiting: usize,
    pub beds: usize,
    pub rooms: usize,
}

// Use a fixed window from the first completion, never a sliding window
// which could delay a busy dorm forever. Stop as soon as demand is met.
pub fn plan(task: Uuid, waiting: usize, mut times: Vec<DateTime<Utc>>) -> Option<Plan> {
    if waiting == 0 || times.is_empty() {
        return None;
    }
    times.sort_unstable();
    let end = times[0] + Duration::hours(1);
    let count = times.partition_point(|&t| t <= end).min(waiting);
    let at = times[count - 1];
    Some(Plan {
        task,
        at,
        waiting,
        rooms: times.len() / 5,
        beds: times.partition_point(|&t| t <= at),
    })
}

pub struct Revisit {
    pub profile: Uuid,
    pub device: Device,
    pub plan: Plan,
    params: serde_json::Value,
}

impl Revisit {
    pub fn new(source: &Profile, plan: Plan) -> Option<Self> {
        if !(1..=4).contains(&plan.rooms)
            || plan.beds == 0
            || plan.beds > plan.rooms * 5
            || plan.waiting == 0
        {
            return None;
        }
        let task = source
            .tasks
            .iter()
            .find(|t| t.id == plan.task && enabled(t))?;
        Some(Self {
            profile: source.id,
            device: source.device.clone(),
            plan,
            params: task.params.clone(),
        })
    }

    pub fn source<'a>(
        &self,
        settings: &'a Settings,
        now: DateTime<Utc>,
    ) -> Option<(&'a Profile, &'a Task)> {
        if now > self.plan.at + Duration::hours(1) {
            return None;
        }
        let p = settings
            .profiles
            .iter()
            .find(|p| p.id == self.profile && p.device == self.device)?;
        let task = p
            .tasks
            .iter()
            .find(|t| t.id == self.plan.task && enabled(t) && t.params == self.params)?;
        Some((p, task))
    }

    pub fn job(&self, settings: &Settings, now: DateTime<Utc>) -> Option<Profile> {
        let (p, task) = self.source(settings, now)?;
        // Never inherit StartUp, a queue completion action, or a push destination.
        let mut job = Profile::blank(&p.name);
        job.id = p.id;
        job.device = p.device.clone();
        job.back_home = p.back_home;
        job.run_limit_minutes = p.run_limit_minutes;
        job.tasks.push(task.clone());
        job.tasks[0].days = [true; 7];
        Some(job)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn batches_from_first_completion_until_enough_beds_are_ready() {
        let now = Utc::now();
        let check = |waiting, mins: &[i64]| {
            plan(
                Uuid::nil(),
                waiting,
                mins.iter().map(|m| now + Duration::minutes(*m)).collect(),
            )
            .map(|p| ((p.at - now).num_minutes(), p.beds))
        };
        assert_eq!(check(1, &[30, 20]), Some((20, 1)));
        assert_eq!(check(2, &[20, 30, 55]), Some((30, 2)));
        assert_eq!(check(5, &[20, 30, 80, 81, 92]), Some((80, 3)));
        assert_eq!(check(2, &[0, 0, 10]), Some((0, 2)));
        assert_eq!(check(1, &[]), None);
        assert_eq!(check(0, &[10]), None);
    }

    #[test]
    fn revisit_is_bound_to_one_unchanged_task_and_device() {
        let mut settings = Settings::default();
        let now = Utc::now();
        let p = settings.current_mut();
        let t = p.tasks.iter_mut().find(|t| t.kind == "Infrast").unwrap();
        t.params["smart_rest"] = json!(true);
        let id = t.id;
        let visit = Revisit::new(p, plan(id, 1, vec![now; 5]).unwrap()).unwrap();
        let job = visit.job(&settings, now).unwrap();
        assert_eq!(job.tasks.len(), 1);
        assert!(job.params(&job.tasks[0]).get("smart_rest").is_none());
        assert!(job.timers.is_empty() && job.push.is_empty() && !job.notify);
        assert!(visit.job(&settings, now + Duration::minutes(61)).is_none());
        settings.current_mut().device.address = "other".into();
        assert!(visit.job(&settings, now).is_none());
        settings.current_mut().device = visit.device.clone();
        let t = settings
            .current_mut()
            .tasks
            .iter_mut()
            .find(|t| t.id == id)
            .unwrap();
        t.params["mode"] = json!(10000);
        assert!(!enabled(t));
        t.params["mode"] = json!(0);
        t.params["facility"] = json!(["Trade"]);
        assert!(!enabled(t));
        assert!(visit.job(&settings, now).is_none());
    }
}
