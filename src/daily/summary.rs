use super::{Session, day_key, directory, read};
use crate::data::server_time;
use anyhow::{Context, Result};
use chrono::{Datelike, Days, Months, NaiveDate, Timelike};
use std::{collections::BTreeMap, fs, io::ErrorKind};
use uuid::Uuid;

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub enum Period {
    #[default]
    Day,
    Week,
    Month,
    Year,
    All,
}
impl Period {
    pub fn range(self, anchor: NaiveDate) -> (NaiveDate, NaiveDate) {
        match self {
            Self::Day => (anchor, anchor),
            Self::Week => {
                let first = anchor - Days::new(anchor.weekday().num_days_from_monday().into());
                (first, first + Days::new(6))
            }
            Self::Month => {
                let first = anchor.with_day(1).unwrap();
                (first, first + Months::new(1) - Days::new(1))
            }
            Self::Year => (
                anchor.with_ordinal(1).unwrap(),
                NaiveDate::from_ymd_opt(anchor.year(), 12, 31).unwrap(),
            ),
            Self::All => (NaiveDate::MIN, anchor),
        }
    }

    pub fn next(self, anchor: NaiveDate, forward: bool) -> NaiveDate {
        let (from, to) = self.range(anchor);
        if self == Self::All {
            anchor
        } else if forward {
            to.succ_opt().unwrap_or(anchor)
        } else {
            from.pred_opt().unwrap_or(anchor)
        }
    }

    fn buckets(self, from: NaiveDate, to: NaiveDate) -> Vec<Bucket> {
        let months = (to.year() - from.year()) * 12 + to.month() as i32 - from.month() as i32 + 1;
        let width = (months + 23) / 24;
        let n = match self {
            Self::Day => 24,
            Self::Week | Self::Month => (to - from).num_days() as usize + 1,
            Self::Year => 12,
            Self::All => ((months + width - 1) / width) as usize,
        };
        (0..n)
            .map(|i| {
                let (label, jump) = match self {
                    Self::Day => (format!("{:02}", (i + 4) % 24), None),
                    Self::Week => (
                        ["一", "二", "三", "四", "五", "六", "日"][i].to_owned(),
                        Some((Self::Day, from + Days::new(i as u64))),
                    ),
                    Self::Month => (
                        (i + 1).to_string(),
                        Some((Self::Day, from + Days::new(i as u64))),
                    ),
                    Self::Year => (
                        format!("{}月", i + 1),
                        Some((Self::Month, from + Months::new(i as u32))),
                    ),
                    Self::All => {
                        let date = from.with_day(1).unwrap() + Months::new(i as u32 * width as u32);
                        (
                            date.format("%y/%m").to_string(),
                            (width == 1).then_some((Self::Month, date)),
                        )
                    }
                };
                Bucket {
                    label,
                    jump,
                    totals: Totals::default(),
                }
            })
            .collect()
    }
}

#[derive(Default, Debug)]
pub struct Totals {
    pub times: u64,
    pub rounds: u64,
    pub sanity: u64,
    pub medicine: u64,
    pub expiring: u64,
    pub stones: u64,
    pub seconds: u64,
    pub drops: BTreeMap<String, u64>,
    pub open: usize,
    timed_rounds: u64,
    timed_seconds: u64,
}

impl Totals {
    pub fn add(&mut self, session: &Session) {
        self.times += u64::from(session.times);
        self.rounds += u64::from(session.rounds);
        self.sanity += u64::from(session.sanity);
        self.medicine += u64::from(session.medicines_used);
        self.expiring += u64::from(session.expiring_medicines_used);
        self.stones += u64::from(session.stones_used);
        if let Some(end) = session.end_time {
            if end > session.start_time {
                let seconds = (end - session.start_time).num_seconds() as u64;
                self.seconds += seconds;
                // Consumption alone (e.g. a stopped refill) isn't a settlement.
                if session.rounds > 0 {
                    self.timed_seconds += seconds;
                    self.timed_rounds += u64::from(session.rounds);
                }
            }
        } else {
            self.open += 1;
        }
        for (id, qty) in &session.drops {
            if *qty > 0 {
                *self.drops.entry(id.clone()).or_default() += u64::from(*qty);
            }
        }
    }
    pub fn average(&self) -> Option<u64> {
        (self.timed_seconds + self.timed_rounds / 2).checked_div(self.timed_rounds)
    }
}

pub struct Bucket {
    pub label: String,
    pub jump: Option<(Period, NaiveDate)>,
    pub totals: Totals,
}

#[derive(Default)]
pub struct Report {
    pub total: Totals,
    pub stages: BTreeMap<String, Totals>,
    pub sessions: Vec<Session>,
    pub buckets: Vec<Bucket>,
    pub calendar: BTreeMap<NaiveDate, Totals>,
    pub warnings: Vec<String>,
    pub days: usize,
}

pub(super) fn dates(id: Uuid, from: NaiveDate, to: NaiveDate) -> Result<Vec<NaiveDate>> {
    let mut dates = Vec::new();
    match fs::read_dir(directory(id)) {
        Ok(files) => {
            for file in files {
                if let Some(date) = day_key(&file?.path()).filter(|d| (from..=to).contains(d)) {
                    dates.push(date);
                }
            }
        }
        Err(err) if err.kind() == ErrorKind::NotFound => (),
        Err(err) => return Err(err).context("无法打开作战日报目录"),
    }
    dates.sort_unstable();
    Ok(dates)
}

impl Report {
    pub fn load(id: Uuid, client: &str, period: Period, anchor: NaiveDate) -> Result<Self> {
        let (mut from, to) = period.range(anchor);
        let dir = directory(id);
        let dates = if period == Period::Day {
            if dir.join(format!("{from}.json")).try_exists()? {
                vec![from]
            } else {
                Vec::new()
            }
        } else {
            dates(id, from, to)?
        };
        if period == Period::All {
            from = dates.first().copied().unwrap_or(to);
        }
        let mut report = Report {
            buckets: period.buckets(from, to),
            ..Default::default()
        };
        let month_index = |date: NaiveDate| {
            ((date.year() - from.year()) * 12 + date.month() as i32 - from.month() as i32) as usize
        };
        let width = (month_index(to) + 1).div_ceil(24);
        for date in dates {
            let file = dir.join(format!("{date}.json"));
            let data = match read(&file) {
                Ok(day) => day,
                Err(e) => {
                    report.warnings.push(format!("{date} · {e}"));
                    continue;
                }
            };
            report.days += usize::from(data.sessions.iter().any(|s| !s.empty()));
            for session in data.sessions.into_iter().filter(|s| !s.empty()) {
                let i = match period {
                    Period::Day => {
                        ((server_time(session.start_time, client).hour() + 20) % 24) as usize
                    }
                    Period::Week | Period::Month => (date - from).num_days() as usize,
                    Period::Year => {
                        report.calendar.entry(date).or_default().add(&session);
                        date.month0() as usize
                    }
                    Period::All => month_index(date) / width,
                };
                report.buckets[i].totals.add(&session);
                report.total.add(&session);
                report
                    .stages
                    .entry(session.stage.clone())
                    .or_default()
                    .add(&session);
                if period == Period::Day {
                    report.sessions.push(session);
                }
            }
        }
        report.sessions.sort_by_key(|s| s.start_time);
        Ok(report)
    }
}
