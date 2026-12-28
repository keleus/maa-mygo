use super::*;
use chrono::{Duration, TimeZone};
use serde_json::json;

fn sample(time: DateTime<Utc>, value: u32) -> Session {
    Session {
        stage: "1-7".into(),
        start_time: time,
        end_time: Some(time + Duration::minutes(2)),
        times: 6,
        rounds: 1,
        sanity: 36,
        medicines_used: 1,
        expiring_medicines_used: 0,
        stones_used: 0,
        drops: BTreeMap::from([("30012".into(), value)]),
    }
}

#[test]
fn reports_are_profile_local_and_preserve_bad_files() -> Result<()> {
    let profile = Uuid::new_v4();
    let date = NaiveDate::from_ymd_opt(2026, 8, 12).unwrap();
    let time = Utc.with_ymd_and_hms(2026, 8, 12, 1, 0, 0).unwrap();
    let file = directory(profile).join("2026-08-12.json");
    let row = sample(time, 5);
    save(profile, date, &mut None, &row)?;
    assert_eq!(
        Report::load(profile, "Official", Period::Day, date)?
            .total
            .times,
        6
    );
    assert_eq!(
        Report::load(Uuid::new_v4(), "Official", Period::Day, date)?
            .total
            .times,
        0
    );
    for raw in ["{", "{}", r#"{"version":2,"sessions":[]}"#] {
        fs::write(&file, raw)?;
        assert!(save(profile, date, &mut None, &row).is_err());
        assert_eq!(fs::read_to_string(&file)?, raw);
        let report = Report::load(profile, "Official", Period::Month, date)?;
        assert_eq!(report.warnings.len(), 1);
        assert!(report.sessions.is_empty());
    }
    Ok(())
}

#[test]
fn imports_windows_v1_without_losing_active_session_or_duplicating_history() -> Result<()> {
    let profile = Uuid::new_v4();
    let file = home().join("2026-08-12.json");
    let date = day_key(&file).unwrap();
    let start = Utc.with_ymd_and_hms(2026, 8, 12, 1, 0, 0).unwrap();
    let mut row = sample(start, 5);
    row.end_time = None;
    let mut slot = None;
    save(profile, date, &mut slot, &row)?;
    let data = json!({"version":1,"sessions":[{"stage":"1-7","startTime":"2026-08-12T15:00:00.0000000+08:00",
        "endTime":"2026-08-12T15:03:00+08:00","times":6,"rounds":1,"sanity":36,
        "medicinesUsed":1,"expiringMedicinesUsed":2,"stonesUsed":3,"drops":{"30012":7}}]});
    fs::write(&file, format!("\u{feff}{data}"))?;
    assert!(import(profile, std::slice::from_ref(&file))?.contains("导入 1 条"));
    assert!(import(profile, std::slice::from_ref(&file))?.contains("跳过 1 条"));
    let open = Report::load(profile, "Official", Period::Day, date)?;
    assert_eq!(open.total.open, 1);
    assert_eq!(open.total.average(), Some(180));
    assert_eq!(open.total.drops["30012"], 12);
    row.drops.insert("30012".into(), 8);
    row.end_time = Some(start + Duration::minutes(2));
    save(profile, date, &mut slot, &row)?;
    let report = Report::load(profile, "Official", Period::Day, date)?;
    assert_eq!(report.sessions.len(), 2);
    assert_eq!(report.total.times, 12);
    assert_eq!(report.total.rounds, 2);
    assert_eq!(report.total.average(), Some(150));
    assert_eq!(report.total.drops["30012"], 15);
    assert_eq!(report.total.medicine, 2);
    assert_eq!(report.total.expiring, 2);
    assert_eq!(report.total.stones, 3);
    assert_eq!(report.buckets[5].totals.times, 6);
    assert_eq!(report.buckets[11].totals.times, 6);
    assert!(import(profile, &[home().join("settings.json")]).is_err());
    Ok(())
}

#[test]
fn average_counts_only_closed_sessions_with_settlements() {
    let start = Utc.with_ymd_and_hms(2026, 8, 12, 1, 0, 0).unwrap();
    let mut totals = Totals::default();
    totals.add(&Session {
        start_time: start,
        end_time: Some(start + Duration::minutes(1)),
        stones_used: 1,
        ..Default::default()
    });
    assert_eq!(totals.average(), None);
    totals.add(&sample(start, 4));
    assert_eq!(totals.seconds, 180);
    assert_eq!(totals.stones, 1);
    assert_eq!(totals.average(), Some(120));
}

#[test]
fn week_month_year_and_all_use_calendar_boundaries() -> Result<()> {
    let id = Uuid::new_v4();
    let date = |s: &str| NaiveDate::parse_from_str(s, "%Y-%m-%d").unwrap();
    let leap = date("2024-02-29");
    let d = date("2026-01-01");
    assert_eq!(Period::Month.range(leap), (date("2024-02-01"), leap));
    assert_eq!(Period::Month.next(leap, true), date("2024-03-01"));
    assert_eq!(Period::Year.next(d, false), date("2025-12-31"));
    assert_eq!(
        Period::Week.range(d),
        (date("2025-12-29"), date("2026-01-04"))
    );
    for day in [
        leap,
        date("2025-12-27"),
        date("2025-12-31"),
        d,
        date("2026-01-02"),
    ] {
        save(
            id,
            day,
            &mut None,
            &sample(day.and_hms_opt(2, 0, 0).unwrap().and_utc(), 2),
        )?;
    }
    for (period, expected) in [
        (Period::Week, 3),
        (Period::Month, 2),
        (Period::Year, 2),
        (Period::All, 4),
    ] {
        let report = Report::load(id, "Official", period, d)?;
        assert_eq!(report.total.times, expected * 6);
        assert_eq!(report.days as u64, expected);
        assert_eq!(
            report.buckets.iter().map(|b| b.totals.times).sum::<u64>(),
            expected * 6
        );
        assert!(report.buckets.iter().all(|b| !b.label.is_empty()));
        assert_eq!(report.stages["1-7"].drops["30012"], 2 * expected);
        if period == Period::Week {
            assert_eq!(report.buckets[3].jump, Some((Period::Day, d)));
        }
        if period == Period::Year {
            assert_eq!(report.calendar.len(), 2);
            assert_eq!(report.calendar[&d].times, 6);
            assert_eq!(report.buckets[0].totals.times, 12);
        }
    }
    Ok(())
}

#[test]
fn material_cost_uses_all_sessions_including_zero_drops_and_flags_bad_samples() -> Result<()> {
    let id = Uuid::new_v4();
    let start = Utc.with_ymd_and_hms(2024, 2, 27, 1, 0, 0).unwrap();
    let add = |stage: &str, offset: i64, qty: u32, sanity: u32| -> Result<()> {
        let mut s = sample(start + Duration::days(offset), qty);
        s.stage = stage.into();
        s.sanity = sanity;
        if qty == 0 {
            s.drops.clear();
        }
        save(id, s.start_time.date_naive(), &mut None, &s)
    };
    for i in 0..5 {
        add("1-7", i, 6, 36)?;
        add("S2-5", i, if i == 1 { 0 } else { 10 }, 36)?;
        add("缺失", i, 5, if i == 0 { 0 } else { 36 })?;
    }
    add("少量", 0, 3, 6)?;
    add("无掉落", 0, 0, 36)?;
    add("_INVALID_", 0, 10, 6)?;
    add("未来", 6, 90, 6)?;
    fs::write(directory(id).join("2024-01-01.json"), "invalid")?;
    let last = start.date_naive() + chrono::Days::new(4);
    let rank = Ranking::load(id, "30012", last)?;
    assert_eq!(rank.start, Some(start.date_naive()));
    assert_eq!(rank.skipped, 1);
    assert_eq!(rank.rows.len(), 4);
    let best = &rank.rows[0];
    assert_eq!(best.stage, "1-7");
    assert!(best.reliable() && best.relative_error == 0. && best.per_item == 6.);
    assert_eq!(rank.rows[1].stage, "少量");
    assert!(!rank.rows[1].reliable());
    let b = &rank.rows[2];
    assert_eq!((b.stage.as_str(), b.count, b.times), ("S2-5", 40, 30));
    assert_eq!(b.per_item, 4.5);
    assert!(!b.reliable() && (b.relative_error - 0.694).abs() < 1e-8);
    assert!(rank.rows[3].missing_cost && !rank.rows[3].reliable());
    assert!(
        Ranking::load(Uuid::new_v4(), "30012", last)?
            .rows
            .is_empty()
    );
    let year = Report::load(id, "Official", Period::Year, last)?;
    assert_eq!(
        year.calendar[&NaiveDate::from_ymd_opt(2024, 2, 29).unwrap()].times,
        18
    );
    Ok(())
}
