//! Combat history is read on demand, independently of the live log. Switching
//! profiles or periods drops pending reads and cannot display stale results.
mod charts;
use super::*;
use crate::daily::{self as store, Period, Report, Totals};
use chrono::{Datelike, Local, NaiveDate, Utc};
use gpui_component::tooltip::Tooltip;
use std::time::SystemTime;

#[derive(Clone, Debug, PartialEq, Default)]
pub(super) enum Metric {
    #[default]
    Sanity,
    Times,
    Item(String),
}

impl Metric {
    fn value(&self, totals: &Totals) -> u64 {
        match self {
            Metric::Sanity => totals.sanity,
            Metric::Times => totals.times,
            Metric::Item(id) => totals.drops.get(id).copied().unwrap_or_default(),
        }
    }
}

#[derive(Clone, Debug, PartialEq)]
pub(super) enum Action {
    Open,
    Period(Period),
    Go(Period, NaiveDate),
    Today,
    Move(bool),
    Metric(Metric),
    YearBars(bool),
    Rank,
    Import,
    Refresh,
}

#[derive(PartialEq, Clone)]
struct Key {
    id: uuid::Uuid,
    client: String,
    period: Period,
    date: NaiveDate,
    modified: Option<SystemTime>,
}

#[derive(Default)]
pub(super) struct State {
    pub(super) open: bool,
    pub(super) period: Period,
    anchor: Option<NaiveDate>,
    key: Option<Key>,
    request: Option<gpui::Task<()>>,
    pub(super) report: Option<Result<Report>>,
    pub(super) metric: Metric,
    year_bars: bool,
    rank: Option<charts::RankView>,
    importing: bool,
    note: String,
}

fn act(action: Action) -> Act {
    Act::Daily(action)
}

fn tab(
    id: impl Into<String>,
    label: &str,
    on: bool,
    action: Act,
    p: Palette,
    cx: &Context<Desktop>,
) -> Stateful<Div> {
    button(id, label.to_owned(), action, p, cx)
        .px_2p5()
        .h(px(29.))
        .rounded_md()
        .text_size(px(12.5))
        .text_color(rgb(p.muted))
        .when(on, |s| {
            s.bg(rgb(p.soft))
                .text_color(rgb(p.accent))
                .font_weight(FontWeight::SEMIBOLD)
        })
}

fn elapsed(sec: u64) -> String {
    if sec >= 3600 {
        format!("{} 小时 {} 分", sec / 3600, sec % 3600 / 60)
    } else if sec >= 60 {
        format!("{} 分 {} 秒", sec / 60, sec % 60)
    } else {
        format!("{sec} 秒")
    }
}

impl Desktop {
    fn report_today(&self) -> NaiveDate {
        crate::data::game_day(Utc::now(), &self.profile().device.client)
    }

    pub(super) fn history_tabs(&self, cx: &Context<Self>) -> Div {
        let p = self.palette;
        row()
            .gap_1p5()
            .when(
                self.daily.open && matches!(self.service.active, Some(Job::Run(..))),
                |r| {
                    r.child(
                        button("report-stop", "停止任务", Act::Stop, p, cx)
                            .text_color(rgb(p.danger)),
                    )
                },
            )
            .child(tab(
                "history-logs",
                "运行日志",
                !self.daily.open,
                Act::Page(History),
                p,
                cx,
            ))
            .child(tab(
                "history-stats",
                "作战日报",
                self.daily.open,
                act(Action::Open),
                p,
                cx,
            ))
    }

    pub(super) fn daily_action(&mut self, action: Action, cx: &mut Context<Self>) -> Result<()> {
        let today = self.report_today();
        let anchor = self.daily.anchor.unwrap_or(today);
        let state = &mut self.daily;
        match action {
            Action::Open => {
                state.open = true;
                self.page = History;
                self.raw = false;
                self.reset_fields();
            }
            Action::Period(period) => {
                state.period = period;
                if period == Period::All {
                    state.anchor = None;
                }
            }
            Action::Go(period, date) => {
                state.period = period;
                state.anchor = (date < today).then_some(date);
            }
            Action::Today => {
                state.period = Period::Day;
                state.anchor = None;
            }
            Action::Move(forward) => {
                let date = state.period.next(anchor, forward);
                if (1..=9999).contains(&date.year()) && date <= today {
                    state.anchor = (date < today).then_some(date);
                }
            }
            Action::Metric(value) => {
                state.rank = None;
                state.metric = if state.metric == value {
                    Metric::default()
                } else {
                    value
                };
                return Ok(());
            }
            Action::YearBars(bars) => {
                state.year_bars = bars;
                return Ok(());
            }
            Action::Rank => return self.toggle_ranking(cx),
            Action::Refresh => {
                state.key = None;
                state.note.clear();
            }
            Action::Import => return self.choose_daily(cx),
        }
        self.daily.metric = Metric::default();
        self.daily.rank = None;
        Ok(())
    }

    fn choose_daily(&mut self, cx: &mut Context<Self>) -> Result<()> {
        ensure!(!self.daily.importing, "正在导入日报");
        let id = self.profile().id;
        let dialog = cx.prompt_for_paths(PathPromptOptions {
            files: true,
            directories: false,
            multiple: true,
            prompt: Some("导入 Windows 日报".into()),
        });
        self.daily.importing = true;
        cx.spawn(async move |weak, cx| {
            let paths = dialog.await;
            let result = match paths {
                Ok(Ok(Some(files))) if !files.is_empty() => Some(
                    cx.background_executor()
                        .spawn(async move { store::import(id, &files) })
                        .await,
                ),
                Ok(Err(e)) => Some(Err(e)),
                _ => None,
            };
            let _ = weak.update(cx, |ui, cx| {
                if ui.profile().id != id {
                    return;
                }
                ui.daily.importing = false;
                if let Some(result) = result {
                    ui.daily.key = None;
                    match result {
                        Ok(note) => {
                            ui.service.log(&note);
                            ui.daily.note = note;
                            ui.daily.period = Period::All;
                            ui.daily.anchor = None;
                            ui.daily.metric = Metric::default();
                        }
                        Err(e) => ui.notice = Some(format!("{e:#}")),
                    }
                }
                cx.notify();
            });
        })
        .detach();
        Ok(())
    }

    fn request_report(&mut self, date: NaiveDate, cx: &mut Context<Self>) {
        let id = self.profile().id;
        let period = self.daily.period;
        let file = store::directory(id);
        let observed = if period == Period::Day {
            file.join(format!("{date}.json"))
        } else {
            file
        };
        let key = Key {
            id,
            period,
            date,
            client: self.profile().device.client.clone(),
            modified: std::fs::metadata(observed).and_then(|m| m.modified()).ok(),
        };
        if self.daily.key.as_ref() == Some(&key) {
            return;
        }
        self.daily.key = Some(key.clone());
        self.daily.report = None;
        self.daily.rank = None;
        self.daily.request = Some(cx.spawn(async move |weak, cx| {
            let client = key.client.clone();
            let result = cx
                .background_executor()
                .spawn(async move { Report::load(id, &client, period, date) })
                .await;
            let _ = weak.update(cx, |ui, cx| {
                if ui.daily.key.as_ref() == Some(&key) {
                    ui.daily.report = Some(result);
                    cx.notify();
                }
            });
        }));
    }

    fn report_navigation(&self, date: NaiveDate, today: NaiveDate, cx: &Context<Self>) -> Div {
        use Period::*;
        let p = self.palette;
        let period = self.daily.period;
        let (from, to) = period.range(date);
        let label = match period {
            Day => format!(
                "{date}  周{}",
                WEEKDAYS[date.weekday().num_days_from_monday() as usize]
            ),
            Week => format!("{} 至 {}", from.format("%Y-%m-%d"), to.format("%m-%d")),
            Month => date.format("%Y 年 %m 月").to_string(),
            Year => date.format("%Y 年").to_string(),
            All => "全部记录".to_owned(),
        };
        let mut row = row().gap_1().flex_wrap().flex_none();
        for (v, label) in [
            (Day, "日"),
            (Week, "周"),
            (Month, "月"),
            (Year, "年"),
            (All, "全部"),
        ] {
            row = row.child(tab(
                format!("report-{v:?}"),
                label,
                period == v,
                act(Action::Period(v)),
                p,
                cx,
            ));
        }
        row.child(div().flex_1())
            .when(period != All, |r| {
                r.child(glyph(
                    "report-prev",
                    I::ChevronLeft,
                    act(Action::Move(false)),
                    p,
                    cx,
                ))
            })
            .child(strong(label, 13., p.ink).flex_none())
            .when(period != All, |r| {
                if to < today {
                    r.child(glyph(
                        "report-next",
                        I::ChevronRight,
                        act(Action::Move(true)),
                        p,
                        cx,
                    ))
                } else {
                    r.child(row_placeholder(p))
                }
            })
            .child(
                button("report-now", "今天", act(Action::Today), p, cx)
                    .ml_1()
                    .h(px(29.))
                    .px_2()
                    .text_size(px(12.5)),
            )
            .child(
                button("report-reload", "刷新", act(Action::Refresh), p, cx)
                    .h(px(29.))
                    .px_2()
                    .text_size(px(12.5)),
            )
    }

    pub(super) fn daily_view(&mut self, cx: &mut Context<Self>) -> Div {
        let p = self.palette;
        let today = self.report_today();
        let date = self.daily.anchor.unwrap_or(today).min(today);
        self.request_report(date, cx);
        let mut body = col()
            .gap_3()
            .flex_none()
            .child(self.report_navigation(date, today, cx));
        if !self.daily.note.is_empty() {
            body = body.child(txt(self.daily.note.clone(), 12.5, p.accent));
        }
        let report = match self.daily.report.as_ref() {
            Some(Ok(report)) => report,
            Some(Err(e)) => return body.child(txt(format!("日报读取失败 · {e:#}"), 13., p.danger)),
            None => return body.child(txt("正在读取作战记录…", 13., p.muted).p_4()),
        };
        if let Some(warning) = report.warnings.first() {
            body = body.child(txt(
                format!(
                    "{} 份日报暂时无法读取，已保留原文件。{warning}",
                    report.warnings.len()
                ),
                12.5,
                p.danger,
            ));
        }
        if report.days == 0 {
            body = body.child(
                panel(p)
                    .items_center()
                    .justify_center()
                    .py_12()
                    .gap_2()
                    .child(icon(I::Calendar, 29.).text_color(rgb(p.muted)))
                    .child(strong("这段时间没有理智作战记录", 15., p.ink))
                    .child(txt(
                        "理智作战或库存保持完成结算后，场次和掉落会自动记入日报。",
                        12.5,
                        p.muted,
                    )),
            );
        } else {
            body = body.child(self.report_overview(report, cx));
            if !report.total.drops.is_empty() {
                body = body.child(self.material_summary(report, cx));
            }
            body = body.child(self.run_summary(report));
        }
        body.child(row().gap_3().flex_wrap().flex_none()
            .child(txt("按区服时间 04:00 换日。可从 Windows 的 data/DailyReport 目录多选日期文件。",12.,p.muted).flex_1().min_w_0())
            .child(button("report-import",if self.daily.importing {"导入中…"} else {"导入日报…"},act(Action::Import),p,cx)
            .text_size(px(12.5)).bg(rgb(p.card))))
    }
}

fn row_placeholder(p: Palette) -> Div {
    row()
        .size(px(28.))
        .justify_center()
        .opacity(0.35)
        .child(icon(I::ChevronRight, 15.).text_color(rgb(p.muted)))
}

impl Desktop {
    fn material_name<'a>(&'a self, id: &'a str) -> &'a str {
        self.index.items.get(id).map_or(id, String::as_str)
    }

    fn report_overview(&self, report: &Report, cx: &Context<Self>) -> Div {
        let p = self.palette;
        let total = &report.total;
        let mut stats = row().gap_3().flex_none();
        for (label, value, sub) in [
            ("实际场次", total.times, format!("{} 次结算", total.rounds)),
            (
                "消耗理智",
                total.sanity,
                format!("{} 个关卡", report.stages.len()),
            ),
            (
                "理智药",
                total.medicine + total.expiring,
                format!("含临期 {} 瓶", total.expiring),
            ),
            (
                "使用源石",
                total.stones,
                format!("{} 天有记录", report.days),
            ),
        ] {
            stats = stats.child(
                col()
                    .flex_1()
                    .min_w_0()
                    .gap_1()
                    .child(txt(label, 12.5, p.muted))
                    .child(strong(value.to_string(), 23., p.ink).truncate())
                    .child(txt(sub, 11.5, p.muted).truncate()),
            );
        }
        let metric = &self.daily.metric;
        let label = match metric {
            Metric::Sanity => "消耗理智",
            Metric::Times => "实际场次",
            Metric::Item(id) => self.material_name(id),
        };
        let year = self.daily.period == Period::Year;
        let heat = year && !self.daily.year_bars;
        let unit = match self.daily.period {
            Period::Day => "按区服时间",
            Period::Week | Period::Month => "按游戏日",
            Period::Year if heat => "按游戏日",
            Period::Year => "按月",
            Period::All => "按时段",
        };
        let (chart, high) = if heat {
            self.year_heatmap(report, label, cx)
        } else {
            self.daily_bars(report, label, cx)
        };
        let mut tools = row()
            .gap_2()
            .child(strong(label.to_owned(), 13., p.ink).min_w_0().truncate())
            .child(txt(format!("{unit} · 峰值 {high}"), 12., p.muted))
            .child(div().flex_1());
        if year {
            tools = tools
                .child(tab(
                    "report-heat",
                    "热力图",
                    heat,
                    act(Action::YearBars(false)),
                    p,
                    cx,
                ))
                .child(tab(
                    "report-bars",
                    "按月",
                    !heat,
                    act(Action::YearBars(true)),
                    p,
                    cx,
                ))
                .child(div().w(px(1.)).h(px(15.)).bg(rgb(p.line)));
        }
        tools = tools
            .child(tab(
                "report-sanity",
                "理智",
                *metric == Metric::Sanity,
                act(Action::Metric(Metric::Sanity)),
                p,
                cx,
            ))
            .child(tab(
                "report-times",
                "场次",
                *metric == Metric::Times,
                act(Action::Metric(Metric::Times)),
                p,
                cx,
            ));
        panel(p)
            .p_4()
            .gap_3()
            .flex_none()
            .child(stats)
            .child(divider(p))
            .child(tools)
            .child(chart)
    }

    fn daily_bars(&self, report: &Report, label: &str, cx: &Context<Self>) -> (Div, u64) {
        let p = self.palette;
        let value = |totals: &Totals| self.daily.metric.value(totals);
        let high = report
            .buckets
            .iter()
            .map(|b| value(&b.totals))
            .max()
            .unwrap_or(0);
        let mut chart = row().gap_1().items_end().flex_none().w_full();
        let today = self.report_today();
        let stride = match self.daily.period {
            Period::Day => 3,
            Period::Month => 5,
            Period::All => report.buckets.len().div_ceil(10),
            _ => 1,
        };
        for (i, bucket) in report.buckets.iter().enumerate() {
            let n = value(&bucket.totals);
            let height = if n > 0 {
                (61.0 * n as f32 / high.max(1) as f32).max(4.)
            } else {
                2.
            };
            let display = if i % stride == 0 {
                bucket.label.clone()
            } else {
                String::new()
            };
            let when = match (self.daily.period, bucket.jump) {
                (Period::Day, _) => format!("{}:00", bucket.label),
                (_, Some((Period::Day, d))) => d.to_string(),
                (_, Some((Period::Month, d))) => d.format("%Y-%m").to_string(),
                _ => bucket.label.clone(),
            };
            let tip = format!("{when} · {label} {n}");
            let jump = bucket.jump.filter(|(_, d)| *d <= today);
            let bar = col()
                .id(("report-column", i))
                .flex_1()
                .min_w_0()
                .items_center()
                .gap_1()
                .rounded_md()
                .tooltip(move |w, cx| Tooltip::new(tip.clone()).build(w, cx))
                .when_some(jump, |s, (period, date)| {
                    s.cursor_pointer()
                        .hover(|s| s.bg(rgb(p.tint)))
                        .on_click(cx.listener(move |ui, _, w, cx| {
                            ui.dispatch(act(Action::Go(period, date)), w, cx)
                        }))
                })
                .child(
                    col()
                        .h(px(64.))
                        .w_full()
                        .max_w(px(45.))
                        .justify_end()
                        .child(
                            div()
                                .h(px(height))
                                .w_full()
                                .rounded(px(3.))
                                .bg(rgb(if n == 0 { p.line } else { p.accent })),
                        ),
                )
                .child(txt(display, 10.5, p.muted).h(px(16.)).whitespace_nowrap());
            chart = chart.child(bar);
        }
        #[cfg(feature = "ui-smoke")]
        let chart = smoke::observe_row("daily-chart", chart);
        (chart, high)
    }

    fn material_summary(&self, report: &Report, cx: &Context<Self>) -> Div {
        let p = self.palette;
        let mut pills = row().gap_1p5().flex_wrap();
        let mut drops = report.total.drops.iter().collect::<Vec<_>>();
        drops.sort_by_key(|(id, n)| (std::cmp::Reverse(**n), *id));
        let title = format!("{} 种 · 点击材料查看来源和数量变化", drops.len());
        for (i, (id, qty)) in drops.into_iter().enumerate() {
            let metric = Metric::Item(id.clone());
            let selected = self.daily.metric == metric;
            let name = self.material_name(id);
            pills = pills.child(
                tab(
                    format!("report-material-{i}"),
                    &format!("{name}  ×  {qty}"),
                    selected,
                    act(Action::Metric(metric)),
                    p,
                    cx,
                )
                .max_w(px(300.))
                .truncate(),
            );
        }
        #[cfg(feature = "ui-smoke")]
        let pills = smoke::observe_row("daily-items", pills);
        let mut panel = panel(p)
            .flex_none()
            .p_4()
            .gap_2p5()
            .child(
                row()
                    .gap_3()
                    .child(strong("掉落汇总", 14., p.ink))
                    .child(txt(title, 12., p.muted)),
            )
            .child(pills);
        if let Metric::Item(id) = &self.daily.metric {
            let mut sources = report
                .stages
                .iter()
                .filter_map(|(name, row)| Some((name, *row.drops.get(id)?)))
                .collect::<Vec<_>>();
            sources.sort_by_key(|(_, q)| std::cmp::Reverse(*q));
            let names = sources
                .into_iter()
                .map(|(name, q)| format!("{} × {q}", stage_label(name)))
                .collect::<Vec<_>>();
            let mut source = row().gap_2().child(
                txt(
                    format!("{}  ·  {}", self.material_name(id), names.join("，")),
                    12.5,
                    p.accent,
                )
                .flex_1()
                .min_w_0()
                .line_height(px(18.)),
            );
            if self.index.materials.contains(id) {
                source = source.child(tab(
                    "report-rank",
                    if self.daily.rank.is_some() {
                        "收起比较"
                    } else {
                        "比较关卡效率"
                    },
                    self.daily.rank.is_some(),
                    act(Action::Rank),
                    p,
                    cx,
                ));
            }
            panel = panel.child(source);
            if let Some(view) = &self.daily.rank {
                panel = panel.child(divider(p)).child(self.rank_view(view, report));
            }
        }
        panel
    }

    fn report_row(&self, stage: &str, label: String, totals: &Totals) -> Div {
        let p = self.palette;
        let mut meta = vec![
            format!("{} 场", totals.times),
            format!("{} 理智", totals.sanity),
        ];
        if let Some(avg) = totals.average() {
            meta.push(format!("每局 {}", elapsed(avg)));
        }
        if totals.medicine + totals.expiring > 0 {
            meta.push(format!("理智药 {} 瓶", totals.medicine + totals.expiring));
        }
        if totals.stones > 0 {
            meta.push(format!("源石 {} 颗", totals.stones));
        }
        let mut row = col().flex_none().gap_1p5().child(
            row()
                .gap_3()
                .flex_wrap()
                .child(
                    strong(stage_label(stage).to_owned(), 14., p.ink)
                        .max_w(px(170.))
                        .truncate(),
                )
                .child(txt(label, 12., p.muted))
                .child(div().flex_1())
                .child(txt(meta.join("  ·  "), 12.5, p.muted)),
        );
        if !totals.drops.is_empty() {
            let names = totals
                .drops
                .iter()
                .map(|(id, n)| format!("{} × {n}", self.material_name(id)))
                .collect::<Vec<_>>();
            row = row.child(txt(names.join("，"), 12.5, p.ink).line_height(px(19.)));
        }
        row
    }

    fn run_summary(&self, report: &Report) -> Div {
        let p = self.palette;
        let day = self.daily.period == Period::Day;
        let mut title = row().gap_3().flex_wrap().child(strong(
            if day { "作战明细" } else { "关卡汇总" },
            14.,
            p.ink,
        ));
        if day {
            title = title.child(txt("时间按本机显示", 12., p.muted));
        }
        if report.total.open > 0 {
            title = title.child(txt(
                format!("{} 条未记录结束时间", report.total.open),
                12.,
                p.muted,
            ));
        }
        title = title.child(div().flex_1()).child(txt(
            format!("已结束任务耗时 {}", elapsed(report.total.seconds)),
            12.,
            p.muted,
        ));
        let mut list = panel(p).flex_none().p_4().gap_3().child(title);
        if day {
            for run in &report.sessions {
                let local =
                    |d: chrono::DateTime<Utc>| d.with_timezone(&Local).format("%H:%M").to_string();
                let label = format!(
                    "{} – {}",
                    local(run.start_time),
                    run.end_time
                        .map(local)
                        .unwrap_or_else(|| "未结束".to_owned())
                );
                let mut totals = Totals::default();
                totals.add(run);
                list = list
                    .child(divider(p))
                    .child(self.report_row(&run.stage, label, &totals));
            }
        } else {
            let mut stages = report.stages.iter().collect::<Vec<_>>();
            stages.sort_by_key(|(name, total)| (std::cmp::Reverse(total.sanity), *name));
            for (name, totals) in stages {
                let label = format!("{} 次结算", totals.rounds);
                list = list
                    .child(divider(p))
                    .child(self.report_row(name, label, totals));
            }
        }
        list
    }
}

fn stage_label(s: &str) -> &str {
    match s {
        "" | "_INVALID_" => "未识别关卡",
        other => other,
    }
}
