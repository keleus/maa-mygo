//! The Windows report compares stages played in the current period using the
//! entire history. Include records with zero drops in both cost and variance.
use super::{Session, directory, read, summary::dates};
use anyhow::Result;
use chrono::NaiveDate;
use std::collections::BTreeMap;
use uuid::Uuid;

#[derive(Default)]
struct Samples {
    count: u64,
    times: u64,
    sanity: u64,
    missing_cost: bool,
    records: u64,
    sum_tt: f64,
    sum_cc: f64,
    sum_tc: f64,
}

impl Samples {
    fn add(&mut self, row: &Session, item: &str) {
        let n = row.drops.get(item).copied().unwrap_or(0);
        self.records += 1;
        self.times += u64::from(row.times);
        self.count += u64::from(n);
        self.sanity += u64::from(row.sanity);
        self.missing_cost |= row.sanity == 0;
        let (t, c) = (f64::from(row.times), f64::from(n));
        self.sum_tt += t * t;
        self.sum_cc += c * c;
        self.sum_tc += t * c;
    }

    fn cost(self, stage: String) -> Option<StageCost> {
        if self.count == 0 || self.sanity == 0 || self.times == 0 {
            return None;
        }
        // MaaWpfGui DailyReportRankRowViewModel uses a two-sided 95% interval.
        // Treat a whole run as one observation, including multi-battle runs.
        let relative_error = if self.records < 5 {
            1.96 / (self.times.min(self.count) as f64).sqrt()
        } else {
            // Student's t, 4 through 30 degrees of freedom.
            const T: [f64; 27] = [
                2.776, 2.571, 2.447, 2.365, 2.306, 2.262, 2.228, 2.201, 2.179, 2.160, 2.145, 2.131,
                2.120, 2.110, 2.101, 2.093, 2.086, 2.080, 2.074, 2.069, 2.064, 2.060, 2.056, 2.052,
                2.048, 2.045, 2.042,
            ];
            let factor = T.get(self.records as usize - 5).copied().unwrap_or(1.96);
            let rate = self.count as f64 / self.times as f64;
            let residual = self.sum_cc - 2. * rate * self.sum_tc + rate * rate * self.sum_tt;
            let k = self.records as f64;
            factor * (residual.max(0.) * k / (k - 1.)).sqrt() / self.count as f64
        };
        Some(StageCost {
            stage,
            count: self.count,
            times: self.times,
            per_item: self.sanity as f64 / self.count as f64,
            relative_error,
            missing_cost: self.missing_cost,
        })
    }
}

pub struct StageCost {
    pub stage: String,
    pub count: u64,
    pub times: u64,
    pub per_item: f64,
    pub relative_error: f64,
    pub missing_cost: bool,
}

impl StageCost {
    pub fn reliable(&self) -> bool {
        !self.missing_cost && self.count >= 10 && self.relative_error <= 0.3
    }
}

#[derive(Default)]
pub struct Ranking {
    pub start: Option<NaiveDate>,
    pub rows: Vec<StageCost>,
    pub skipped: usize,
}

impl Ranking {
    pub fn load(id: Uuid, item: &str, today: NaiveDate) -> Result<Self> {
        let dir = directory(id);
        let mut stages = BTreeMap::<String, Samples>::new();
        let mut rank = Self::default();
        for date in dates(id, NaiveDate::MIN, today)? {
            let Ok(day) = read(&dir.join(format!("{date}.json"))) else {
                rank.skipped += 1;
                continue;
            };
            for session in day
                .sessions
                .iter()
                .filter(|row| row.times > 0 && !matches!(row.stage.trim(), "" | "_INVALID_"))
            {
                rank.start.get_or_insert(date);
                stages
                    .entry(session.stage.clone())
                    .or_default()
                    .add(session, item);
            }
        }
        rank.rows = stages
            .into_iter()
            .filter_map(|(stage, s)| s.cost(stage))
            .collect();
        rank.rows.sort_by(|a, b| {
            b.reliable()
                .cmp(&a.reliable())
                .then_with(|| a.missing_cost.cmp(&b.missing_cost))
                .then_with(|| a.per_item.total_cmp(&b.per_item))
        });
        Ok(rank)
    }
}
