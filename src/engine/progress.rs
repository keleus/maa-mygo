//! A queue entry can submit several MaaCore chains, including generated helper
//! tasks. Associate callbacks with the source entry before starting each batch.
use serde::{Deserialize, Serialize};
use std::{cell::RefCell, collections::HashMap};
use uuid::Uuid;

pub const PREFIX: &str = "@maamac:node:";

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub enum Status {
    Waiting,
    Running,
    Completed,
    Skipped,
    Failed,
    Stopped,
    Unstarted,
}

pub fn emit(id: Uuid, status: Status) {
    println!("{PREFIX}{}", serde_json::to_string(&(id, status)).unwrap());
}

#[derive(Default)]
pub(super) struct Tracker {
    // While a composite entry is being built, another chain may still follow
    // its current batch (e.g. inventory scan followed by several fights).
    pub current: Option<Uuid>,
    chains: RefCell<HashMap<i32, Uuid>>,
    submitted: std::cell::Cell<bool>,
}

impl Tracker {
    pub fn append(&self, chain: i32) {
        if let Some(id) = self.current {
            self.chains.borrow_mut().insert(chain, id);
            self.submitted.set(true);
        }
    }

    pub fn callback(&self, code: i32, chain: i32) -> Option<(Uuid, Status)> {
        let mut chains = self.chains.borrow_mut();
        let id = *chains.get(&chain)?;
        let status = match code {
            10001 => Status::Running,
            10000 | 10002 | 10004 => {
                chains.remove(&chain);
                match code {
                    10000 => Status::Failed,
                    10004 => Status::Stopped,
                    _ if self.current == Some(id) || chains.values().any(|v| *v == id) => {
                        return None;
                    }
                    _ => Status::Completed,
                }
            }
            _ => return None,
        };
        Some((id, status))
    }

    pub fn finish_entry(&mut self) -> Option<(Uuid, Status)> {
        let id = self.current.take()?;
        let submitted = self.submitted.replace(false);
        if self.chains.get_mut().values().any(|v| *v == id) {
            return None;
        }
        Some((
            id,
            if submitted {
                Status::Completed
            } else {
                Status::Skipped
            },
        ))
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn callbacks_follow_submitted_ids_across_batches_and_composite_tasks() {
        let (a, b) = (Uuid::new_v4(), Uuid::new_v4());
        let mut progress = Tracker {
            current: Some(a),
            ..Default::default()
        };
        progress.append(11);
        assert_eq!(progress.finish_entry(), None);
        progress.current = Some(b);
        progress.append(12);
        assert_eq!(progress.callback(10001, 11), Some((a, Status::Running)));
        assert_eq!(progress.callback(10002, 11), Some((a, Status::Completed)));
        assert_eq!(progress.callback(10002, 12), None);
        progress.append(13);
        assert_eq!(progress.callback(10002, 13), None);
        assert_eq!(progress.finish_entry(), Some((b, Status::Completed)));
        assert_eq!(progress.callback(10002, 999), None);
        progress.current = Some(a);
        assert_eq!(progress.finish_entry(), Some((a, Status::Skipped)));
    }
}
