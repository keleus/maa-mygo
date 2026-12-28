//! The last queue outlives its worker. Keep only the submitted task settings,
//! never a second copy of the profile's device and notification credentials.
use super::{Finished, Job};
use crate::{engine::progress::Status, model::Task};
use std::collections::VecDeque;
use uuid::Uuid;

pub struct Node {
    pub task: Task,
    pub status: Status,
}

pub struct Execution {
    pub id: Uuid,
    pub title: String,
    pub nodes: Vec<Node>,
    pub status: Status,
    pub logs: VecDeque<(String, String)>,
}

impl Execution {
    pub fn new(job: &Job) -> Option<Self> {
        let Job::Run(profile, mode) = job else {
            return None;
        };
        if !mode.is_user_queue() {
            return None;
        }
        let nodes = profile
            .tasks
            .iter()
            .filter(|t| t.enabled)
            .map(|task| Node {
                task: task.clone(),
                status: Status::Waiting,
            })
            .collect();
        Some(Self {
            id: Uuid::new_v4(),
            title: job.title(),
            nodes,
            status: Status::Running,
            logs: VecDeque::new(),
        })
    }

    pub(super) fn update(&mut self, id: Uuid, status: Status) {
        if let Some(node) = self.nodes.iter_mut().find(|node| node.task.id == id)
            && matches!(node.status, Status::Waiting | Status::Running)
        {
            node.status = status;
        }
    }

    pub(super) fn finish(&mut self, result: &anyhow::Result<Finished>) {
        self.status = match result {
            Ok(Finished::Done(_)) => Status::Completed,
            Ok(Finished::Stopped) => Status::Stopped,
            _ => Status::Failed,
        };
        for node in &mut self.nodes {
            node.status = match node.status {
                Status::Waiting => Status::Unstarted,
                Status::Running => self.status,
                other => other,
            };
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::{
        engine::Mode,
        model::{Profile, Settings},
        service::{Message, Service},
    };

    #[test]
    fn snapshot_uses_only_submitted_entries_and_keeps_identical_names_separate() {
        let mut profile = Profile::blank("本次");
        profile.tasks = vec![Task::new("Fight"), Task::draft("Mall"), Task::new("Fight")];
        let mut run =
            Execution::new(&Job::Run(Box::new(profile.clone()), Mode::Scheduled)).unwrap();
        profile.tasks[0].params["stage"] = serde_json::json!("CE-6");
        assert_eq!(run.nodes.len(), 2);
        assert_eq!(run.nodes[0].task.params["stage"], "1-7");
        run.update(profile.tasks[2].id, Status::Running);
        run.update(profile.tasks[0].id, Status::Failed);
        run.update(profile.tasks[0].id, Status::Completed);
        run.finish(&Ok(Finished::Stopped));
        assert_eq!(run.nodes[0].status, Status::Failed);
        assert_eq!(run.nodes[1].status, Status::Stopped);
        for mode in [
            Mode::Verify,
            Mode::Connect,
            Mode::Recognition,
            Mode::Battle,
            Mode::Rest(1),
        ] {
            assert!(Execution::new(&Job::Run(Box::new(profile.clone()), mode)).is_none());
        }
    }

    #[test]
    fn long_runs_keep_all_worker_lines_separate_from_history_and_later_jobs() {
        let mut service = Service::new().unwrap();
        let mut settings = Settings::default();
        let mut profile = Profile::new("手动");
        profile.notify = false;
        let job = Job::Run(Box::new(profile), Mode::Queue);
        service.run = Execution::new(&job);
        service.active = Some(job);
        let nodes = &service.run.as_ref().unwrap().nodes;
        let (first, second) = (nodes[0].task.id, nodes[1].task.id);
        service
            .tx
            .send(Message::Node(first, Status::Skipped))
            .unwrap();
        service
            .tx
            .send(Message::Node(second, Status::Running))
            .unwrap();
        for i in 0..520 {
            service.tx.send(Message::Info(format!("line {i}"))).unwrap();
        }
        service.tick(&mut settings, false);
        assert_eq!(service.logs.len(), 500);
        service.clear();
        service.log("另一项操作");
        service
            .tx
            .send(Message::End(Err(anyhow::anyhow!("失败"))))
            .unwrap();
        service.tick(&mut settings, false);
        service.job_log("独立验证");
        let run = service.run.as_ref().unwrap();
        assert_eq!(run.logs.len(), 521);
        assert_eq!(run.logs.back().unwrap().1, "line 0");
        assert_eq!(run.logs.front().unwrap().1, "失败");
        assert_eq!(run.status, Status::Failed);
        assert_eq!(run.nodes[0].status, Status::Skipped);
        assert_eq!(run.nodes[1].status, Status::Failed);
        assert_eq!(run.nodes[2].status, Status::Unstarted);
        service.clear();
        assert!(service.run.is_none());
    }
}
