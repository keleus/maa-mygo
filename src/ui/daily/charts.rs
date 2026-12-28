use super::*;
use crate::daily::Ranking;
use chrono::Days;

pub(super) struct RankView {
    item: String,
    result: Option<Result<Ranking>>,
    _job: gpui::Task<()>,
}

// Compute the four nonzero levels from active days only. Keep a single
// unusually productive day from washing out the rest of the calendar.
fn thresholds(values: impl Iterator<Item = u64>) -> ([u64; 3], u64) {
    let mut sorted: Vec<_> = values.filter(|&v| v > 0).collect();
    sorted.sort_unstable();
    let Some(&peak) = sorted.last() else {
        return ([0; 3], 0);
    };
    ([1, 2, 3].map(|q| sorted[(sorted.len() - 1) * q / 4]), peak)
}

fn heat_color(p: Palette, level: usize) -> Rgba {
    if level == 0 {
        rgb(p.tint)
    } else {
        rgba((p.accent << 8) | [0, 64, 120, 188, 255][level])
    }
}

impl Desktop {
    pub(super) fn year_heatmap(
        &self,
        report: &Report,
        label: &str,
        cx: &Context<Self>,
    ) -> (Div, u64) {
        let p = self.palette;
        let today = self.report_today();
        let (start, end) = Period::Year.range(self.daily.anchor.unwrap_or(today));
        let offset = start.weekday().num_days_from_monday() as usize;
        let weeks = (offset + end.ordinal() as usize).div_ceil(7);
        let metric = &self.daily.metric;
        let (cuts, peak) = thresholds(
            report
                .calendar
                .range(..=today)
                .map(|(_, t)| metric.value(t)),
        );
        let mut months = row().gap(px(2.)).child(div().w(px(20.)).flex_none());
        for col in 0..weeks {
            let first = start + Days::new((col * 7).saturating_sub(offset) as u64);
            let last = (start + Days::new((col * 7 + 6 - offset) as u64)).min(end);
            let mut cell = div().relative().flex_1().min_w_0().h(px(16.));
            if col == 0 || first.month() != last.month() || first.day() == 1 {
                cell = cell.child(
                    txt(format!("{}月", last.month()), 10.5, p.muted)
                        .absolute()
                        .left_0()
                        .top_0()
                        .whitespace_nowrap(),
                );
            }
            months = months.child(cell);
        }
        let mut grid = col().gap(px(2.)).flex_none().child(months);
        for (day, weekday) in WEEKDAYS.iter().enumerate() {
            let mut line = row().gap(px(2.)).h(px(13.)).flex_none().child(
                txt(if day % 2 == 0 { *weekday } else { "" }, 10.5, p.muted)
                    .w(px(20.))
                    .flex_none(),
            );
            for col in 0..weeks {
                let i = col * 7 + day;
                let cell = div().flex_1().min_w_0().h_full().rounded(px(2.));
                let Some(date) = i
                    .checked_sub(offset)
                    .map(|n| start + Days::new(n as u64))
                    .filter(|d| *d <= end && *d <= today)
                else {
                    line = line.child(cell);
                    continue;
                };
                let n = report
                    .calendar
                    .get(&date)
                    .map(|t| metric.value(t))
                    .unwrap_or_default();
                let level = if n == 0 {
                    0
                } else {
                    1 + cuts.partition_point(|&cut| cut < n)
                };
                let tip = format!("{date} 周{weekday} · {label} {n}");
                line = line.child(
                    cell.id(("daily-heat", i))
                        .bg(heat_color(p, level))
                        .cursor_pointer()
                        .hover(|s| s.border_1().border_color(rgb(p.ink)))
                        .tooltip(move |w, cx| Tooltip::new(tip.clone()).build(w, cx))
                        .on_click(cx.listener(move |ui, _, w, cx| {
                            ui.dispatch(act(Action::Go(Period::Day, date)), w, cx)
                        })),
                );
            }
            #[cfg(feature = "ui-smoke")]
            if day == today.weekday().num_days_from_monday() as usize {
                line = smoke::observe_row("daily-heat", line);
            }
            grid = grid.child(line);
        }
        let mut legend = row()
            .gap_1()
            .mt_1()
            .child(txt("点击日期查看明细", 11.5, p.muted).flex_1())
            .child(txt("少", 11., p.muted));
        for level in 0..=4 {
            legend = legend.child(div().size(px(11.)).rounded(px(2.)).bg(heat_color(p, level)));
        }
        (grid.child(legend.child(txt("多", 11., p.muted))), peak)
    }

    pub(super) fn toggle_ranking(&mut self, cx: &mut Context<Self>) -> Result<()> {
        if self.daily.rank.take().is_some() {
            return Ok(());
        }
        let Metric::Item(item) = &self.daily.metric else {
            anyhow::bail!("请先选择养成材料");
        };
        ensure!(
            self.index.materials.contains(item),
            "只比较养成材料的关卡效率"
        );
        let id = self.profile().id;
        let today = self.report_today();
        let item = item.clone();
        let query = item.clone();
        let job = cx.spawn(async move |weak, cx| {
            let result = cx
                .background_executor()
                .spawn(async move { Ranking::load(id, &query, today) })
                .await;
            let _ = weak.update(cx, |ui, cx| {
                if ui.profile().id == id
                    && let Some(view) = &mut ui.daily.rank
                {
                    view.result = Some(result);
                    cx.notify();
                }
            });
        });
        self.daily.rank = Some(RankView {
            item,
            result: None,
            _job: job,
        });
        Ok(())
    }

    pub(super) fn rank_view(&self, view: &RankView, report: &Report) -> Div {
        let p = self.palette;
        let rank = match &view.result {
            None => return txt("正在汇总历史掉落…", 12.5, p.muted),
            Some(Err(e)) => return txt(format!("历史记录读取失败 · {e:#}"), 12.5, p.danger),
            Some(Ok(rank)) => rank,
        };
        let name = self.material_name(&view.item);
        let mut body = col().flex_none().gap_2();
        if let Some(start) = rank.start {
            body = body.child(
                row()
                    .gap_2()
                    .flex_wrap()
                    .child(strong(format!("每件{name}消耗的理智"), 13., p.ink))
                    .child(txt(
                        format!("本期刷过的关卡 · 统计自 {start} 起的全部记录"),
                        12.,
                        p.muted,
                    )),
            );
        }
        if rank.skipped > 0 {
            body = body.child(txt(
                format!("{} 份历史日报无法读取，未计入比较。", rank.skipped),
                12.,
                p.danger,
            ));
        }
        let mut count = 0;
        for cost in rank
            .rows
            .iter()
            .filter(|c| report.stages.contains_key(&c.stage))
        {
            count += 1;
            let color = if cost.reliable() { p.accent } else { p.muted };
            let value = if cost.missing_cost {
                "理智记录不全".into()
            } else {
                format!("{:.2} 理智/件", cost.per_item)
            };
            let error = if cost.missing_cost {
                String::new()
            } else if cost.relative_error < 0.0001 {
                "误差 < 0.01%".into()
            } else {
                format!("±{:.1}%", cost.relative_error * 100.)
            };
            body = body.child(
                row()
                    .gap_3()
                    .flex_wrap()
                    .child(
                        strong(cost.stage.clone(), 12.5, p.ink)
                            .w(px(86.))
                            .truncate(),
                    )
                    .child(txt(
                        format!("{} 场 · {} 件", cost.times, cost.count),
                        12.,
                        p.muted,
                    ))
                    .child(txt(
                        format!("{:.2} 件/场", cost.count as f64 / cost.times as f64),
                        12.,
                        p.muted,
                    ))
                    .child(div().flex_1())
                    .when(!cost.reliable() && !cost.missing_cost, |r| {
                        r.child(txt("样本不足", 11.5, p.muted))
                    })
                    .child(strong(value, 13., color))
                    .child(txt(error, 12., p.muted).w(px(88.)).text_right()),
            );
        }
        if count == 0 {
            body = body.child(txt("没有同时记录了关卡、理智和掉落的样本。", 12., p.muted));
        } else {
            body = body.child(txt(
                "含零掉落场次。标注的是估计相对误差，少于 10 件或误差超过 30% 时排在后面。",
                11.5,
                p.muted,
            ));
        }
        if let Some(best) = rank
            .rows
            .first()
            .filter(|r| r.reliable() && !report.stages.contains_key(&r.stage))
        {
            body = body.child(txt(
                format!(
                    "历史最低为 {} · {:.2} 理智/件，本期未刷该关。",
                    best.stage, best.per_item
                ),
                12.,
                p.accent,
            ));
        }
        body
    }

    #[cfg(feature = "ui-smoke")]
    pub(in crate::ui) fn visible_ranking(&self) -> Option<&Result<Ranking>> {
        self.daily.rank.as_ref()?.result.as_ref()
    }
}

#[cfg(test)]
mod tests {
    use super::thresholds;

    #[test]
    fn heat_levels_exclude_empty_days_and_limit_outliers() {
        assert_eq!(thresholds([0, 0].into_iter()), ([0; 3], 0));
        assert_eq!(thresholds([0, 42, 0].into_iter()), ([42; 3], 42));
        assert_eq!(
            thresholds([0, 9999, 12, 1, 0, 5, 7].into_iter()),
            ([5, 7, 12], 9999)
        );
    }
}
