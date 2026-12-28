//! Populate only the temporary result directory. All gestures are delivered
//! directly to the invisible test view and must not start a game job.
use super::{
    daily::{Action as D, Metric},
    planning::WindowTest,
    *,
};
use crate::daily::{Period as Range, Session, save};
use chrono::{Datelike, Days, Duration as Span, Utc};

pub(super) fn populate(ui: &Desktop) -> Result<()> {
    let today = crate::data::game_day(Utc::now(), &ui.profile().device.client);
    for (offset, hour, stage, rounds, times, cost, item, qty) in [
        (0, 0, "1-7", 2, 12, 72, "30012", 15),
        (0, 4, "CE-6", 1, 3, 108, "4001", 30000),
        (0, 10, "4-6", 2, 4, 72, "30013", 4),
        (1, 2, "1-7", 2, 9, 54, "30012", 11),
        (2, 4, "CE-6", 2, 5, 180, "4001", 50000),
        (3, 2, "1-7", 4, 24, 144, "30012", 28),
        (4, 3, "4-6", 1, 4, 72, "30013", 3),
        (5, 5, "1-7", 3, 18, 108, "30012", 21),
        (6, 7, "CE-6", 2, 4, 144, "4001", 40000),
    ] {
        let d = today - Days::new(offset);
        let start = d.and_hms_opt(hour, 8, 0).unwrap().and_utc();
        let mut run = Session {
            stage: stage.into(),
            start_time: start,
            end_time: Some(start + Span::seconds(i64::from(rounds) * 103 + 30)),
            times,
            rounds,
            sanity: cost,
            medicines_used: u32::from(stage == "CE-6"),
            expiring_medicines_used: u32::from(stage == "4-6"),
            ..Default::default()
        };
        run.drops.insert(item.into(), qty);
        if stage == "1-7" {
            run.drops.insert("2001".into(), times);
            run.drops.insert("30011".into(), 5);
        }
        save(ui.profile().id, d, &mut None, &run)?;
    }
    Ok(())
}

impl WindowTest<'_> {
    pub(super) async fn wait_ranking(&mut self) -> Result<()> {
        for _ in 0..120 {
            Timer::after(Duration::from_millis(25)).await;
            if self.frame(|ui, _, _| match ui.visible_ranking() {
                Some(Ok(_)) => Ok(true),
                Some(Err(e)) => anyhow::bail!("{e:#}"),
                None => Ok(false),
            })? {
                return Ok(());
            }
        }
        anyhow::bail!("关卡效率载入超时")
    }

    pub(super) async fn wait_report(&mut self) -> Result<()> {
        for _ in 0..120 {
            Timer::after(Duration::from_millis(25)).await;
            let ready = self.frame(|ui, _, _| {
                ensure!(ui.page == History && ui.daily.open);
                if let Some(Err(e)) = &ui.daily.report {
                    anyhow::bail!("{e:#}");
                }
                Ok(ui.daily.report.is_some())
            })?;
            if ready {
                return Ok(());
            }
        }
        anyhow::bail!("日报载入超时")
    }
}

pub(super) async fn run(
    weak: &WeakEntity<Desktop>,
    handle: AnyWindowHandle,
    cx: &mut AsyncApp,
) -> Result<()> {
    ensure!(model::background_test());
    let mut t = WindowTest {
        ui: weak,
        handle,
        cx,
    };
    t.click(Act::SkipGuide)?;
    t.handle
        .update(t.cx, |_, w, _| w.resize(size(px(960.), px(620.))))?;
    t.click(Act::Report(None))?;
    t.click(Act::Daily(D::Open))?;
    t.wait_report().await?;
    t.frame(|ui, _, _| {
        ensure!(ui.daily.report.as_ref().unwrap().as_ref().unwrap().days == 0);
        populate(ui)
    })?;
    t.wait_report().await?;
    t.frame(|ui, _, _| {
        let report = ui.daily.report.as_ref().unwrap().as_ref().unwrap();
        ensure!(report.days == 1 && report.total.times == 19 && report.sessions.len() == 3);
        ensure!(report.total.drops["30012"] == 15);
        let bars = row_cells("daily-chart")?;
        ensure!(
            bars.len() == 24
                && bars[0].left() > px(140.)
                && bars.last().unwrap().right() < px(960.)
        );
        Ok(())
    })?;
    t.click_at(|| Ok(row_cells("daily-items")?[0].center()))?;
    t.frame(|ui, _, _| {
        ensure!(
            ui.daily.metric == Metric::Item("4001".into()),
            "未选中掉落材料"
        );
        Ok(())
    })?;
    t.click(Act::Daily(D::Metric(Metric::Times)))?;
    t.click(Act::Daily(D::Move(false)))?;
    t.wait_report().await?;
    t.frame(|ui, _, _| {
        ensure!(
            ui.daily
                .report
                .as_ref()
                .unwrap()
                .as_ref()
                .unwrap()
                .total
                .times
                == 9
        );
        Ok(())
    })?;
    t.click(Act::Daily(D::Move(true)))?;
    t.click(Act::Daily(D::Period(Range::Month)))?;
    t.click(Act::Daily(D::Period(Range::Year)))?;
    t.wait_report().await?;
    let today = t.frame(|ui, _, _| {
        let today = crate::data::game_day(Utc::now(), &ui.profile().device.client);
        let report = ui.daily.report.as_ref().unwrap().as_ref().unwrap();
        ensure!(report.calendar[&today].times == 19);
        ensure!(ui.index.materials.contains("30012") && !ui.index.materials.contains("4001"));
        Ok(today)
    })?;
    t.click(Act::Daily(D::YearBars(true)))?;
    t.frame(|_, _, _| {
        ensure!(row_cells("daily-chart")?.len() == 12);
        Ok(())
    })?;
    t.click(Act::Daily(D::YearBars(false)))?;
    t.click_at(|| {
        let cells = row_cells("daily-heat")?;
        ensure!((54..=55).contains(&cells.len()) && cells.last().unwrap().right() < px(960.));
        let lead = today
            .with_ordinal(1)
            .unwrap()
            .weekday()
            .num_days_from_monday();
        let week = (lead + today.ordinal0()) as usize / 7;
        Ok(cells[week + 1].center())
    })?;
    t.wait_report().await?;
    t.frame(|ui, _, _| {
        ensure!(ui.daily.period == Range::Day);
        ensure!(
            ui.daily
                .report
                .as_ref()
                .unwrap()
                .as_ref()
                .unwrap()
                .total
                .times
                == 19
        );
        Ok(())
    })?;
    t.click(Act::Daily(D::Metric(Metric::Item("30012".into()))))?;
    t.click(Act::Daily(D::Rank))?;
    t.wait_ranking().await?;
    t.frame(|ui, _, _| {
        let rows = &ui.visible_ranking().unwrap().as_ref().unwrap().rows;
        ensure!(rows.len() == 1 && rows[0].count == 75 && rows[0].times == 63);
        Ok(())
    })?;
    t.click(Act::Daily(D::Period(Range::All)))?;
    t.wait_report().await?;
    t.frame(|ui, _, _| {
        let report = ui.daily.report.as_ref().unwrap().as_ref().unwrap();
        ensure!(ui.visible_ranking().is_none());
        ensure!(
            ui.daily.period == Range::All
                && report.days == 7
                && report.total.times == 83
                && report.stages.len() == 3
        );
        Ok(())
    })?;
    t.click(Act::Daily(D::Period(Range::Week)))?;
    t.wait_report().await?;
    t.click_at(|| Ok(row_cells("daily-chart")?[0].center()))?;
    t.wait_report().await?;
    t.frame(|ui, _, _| {
        ensure!(
            ui.daily.period == Range::Day
                && ui.daily.report.as_ref().unwrap().as_ref().unwrap().days == 1
        );
        Ok(())
    })?;
    t.click(Act::Daily(D::Today))?;
    t.click(Act::Page(History))?;
    t.frame(|ui, _, _| {
        ensure!(!ui.daily.open);
        Ok(())
    })?;
    t.click(Act::NewProfile)?;
    t.click(Act::Save)?;
    t.click(Act::Daily(D::Open))?;
    t.wait_report().await?;
    t.frame(|ui, _, _| {
        ensure!(ui.daily.report.as_ref().unwrap().as_ref().unwrap().days == 0);
        Ok(())
    })?;
    Ok(())
}
