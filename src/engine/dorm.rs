//! Inspect dorms between task batches. Only MaaCore's Dorm facility may
//! commit assignments. The observation path never confirms an operator.
mod scan;

use super::{Core, Profile, Runtime, Task, control::Format, log, stopped};
use crate::rest;
use anyhow::{Context, Result, ensure};
use chrono::{DateTime, Local, Utc};
use serde_json::{Value, json};

pub(super) fn resources() -> Value {
    json!({
        "MaaMacRestVisible":{"baseTask":"InfrastEnterOperList","action":"DoNothing","next":[],"postDelay":0},
        "MaaMacRestDetails":{"baseTask":"InfrastStationedInfo","next":["MaaMacRestVisible"]},
        "MaaMacRestBack":{"baseTask":"ReturnButton","next":[],"onErrorNext":[],"postDelay":1200},
        "MaaMacRestMore":{"algorithm":"JustReturn","action":"Swipe","specificRect":[1010,350,2,2],
            "rectMove":[710,350,2,2],"specialParams":[600],"postDelay":900},
        "MaaMacRestBottom":{"algorithm":"JustReturn","action":"Swipe","specificRect":[1050,558,2,2],
            "rectMove":[1050,220,2,2],"specialParams":[500],"postDelay":1000}
    })
}

struct Overview {
    times: Vec<DateTime<Utc>>,
    waiting: usize,
}

impl Overview {
    fn schedule(self, task: &Task, after_revisit: bool) -> Result<()> {
        let Some(plan) = rest::plan(task.id, self.waiting, self.times) else {
            log("智能休息 · 未发现需要休息的空闲干员");
            return Ok(());
        };
        // A completed round with enough ready slots but no progress should
        // never immediately enqueue an identical round.
        if after_revisit && plan.at <= Utc::now() {
            log("智能休息 · 仍有已恢复床位，停止重复安排");
            return Ok(());
        }
        let waiting = format!("{} 人", plan.waiting);
        log(format!(
            "智能休息 · 待休息 {waiting}，预计 {} 恢复 {} 个床位",
            plan.at.with_timezone(&Local).format("%m-%d %H:%M:%S"),
            plan.beds
        ));
        println!("{}{}", rest::PREFIX, serde_json::to_string(&plan)?);
        Ok(())
    }
}

impl Core {
    fn dorm_step(&self, p: &Profile, entries: &[&str]) -> Result<()> {
        ensure!(!stopped(), "已停止");
        let mut t = Task::new("Custom");
        t.params = json!({"task_names":entries});
        t.name = "智能休息 · 读取宿舍".into();
        self.reading_dorm.set(true);
        let result = self.append(p, &t).and_then(|_| self.execute(p));
        self.reading_dorm.set(false);
        result.map(|_| ())
    }

    fn dorm_frame(&self) -> Result<image::RgbImage> {
        let mut bgr = self.screenshot(Format::Bgr)?;
        for pixel in bgr.as_chunks_mut::<3>().0 {
            pixel.swap(0, 2);
        }
        image::RgbImage::from_raw(1280, 720, bgr).context("宿舍画面尺寸不符")
    }

    fn scan_dorm(&self, rt: &Runtime, p: &Profile, expected: usize) -> Result<Overview> {
        let templates = scan::Templates::load(rt, &p.device.client)?;
        self.dorm_step(p, &["InfrastBegin"])?;
        let count = templates.rooms(&self.dorm_frame()?)?.len();
        ensure!(expected == count, "宿舍数量与本次换班不符");
        let mut times = Vec::with_capacity(count * 5);
        for i in 0..count {
            let rooms = templates.rooms(&self.dorm_frame()?)?;
            ensure!(rooms.len() == count, "宿舍布局发生变化");
            log(format!("智能休息 · 读取第 {} 间宿舍的预计恢复时间", i + 1));
            let (x, y) = rooms[i];
            self.click(x as i32, y as i32)?;
            std::thread::sleep(std::time::Duration::from_millis(1800));
            self.dorm_step(p, &["MaaMacRestVisible", "MaaMacRestDetails"])?;
            times.extend(scan::beds(&self.dorm_frame()?, false)?);
            self.dorm_step(p, &["MaaMacRestBottom"])?;
            times.extend(scan::beds(&self.dorm_frame()?, true)?);
            if i + 1 < count {
                self.dorm_step(p, &["MaaMacRestBack"])?;
            }
        }
        log("智能休息 · 检查未进驻干员心情");
        self.dorm_step(p, &["InfrastEnterOperList"])?;
        self.dorm_step(
            p,
            &[
                "InfrastOperListTabSkillUnClicked",
                "InfrastOperListTabWorkStatusUnClicked",
            ],
        )?;
        self.dorm_step(p, &["InfrastOperListTabMoodDoubleClickWhenUnclicked"])?;
        self.dorm_step(
            p,
            &[
                "InfrastFilterMenuNotStationedSelected",
                "InfrastFilterMenuNotStationed",
            ],
        )?;
        let mut cards = Vec::new();
        for _ in 0..8 {
            self.dorm_step(p, &["InfrastFilterMenuNotStationedSelected"])?;
            scan::extend(&mut cards, templates.page(&self.dorm_frame()?)?)?;
            let waiting = cards.iter().filter(|c| c.tired).count();
            if waiting >= times.len() || waiting < cards.len() {
                return Ok(Overview { times, waiting });
            }
            self.dorm_step(p, &["MaaMacRestMore"])?;
        }
        anyhow::bail!("未进驻列表过长，无法确认待休息人数")
    }

    fn overview(&self, rt: &Runtime, p: &Profile, expected: usize) -> Result<Option<Overview>> {
        let scan = self.scan_dorm(rt, p, expected);
        ensure!(!stopped(), "已停止");
        // Restore a known navigation page even if the last card was empty.
        self.dorm_step(p, &["InfrastBegin"])
            .context("智能休息检查后无法返回基建")?;
        match scan {
            Ok(view) => Ok(Some(view)),
            Err(e) => {
                log(format!("智能休息 · 跳过本次安排 · {e:#}"));
                Ok(None)
            }
        }
    }

    pub(super) fn plan_rest(
        &self,
        rt: &Runtime,
        p: &Profile,
        task: &Task,
        dorms: usize,
        after_revisit: bool,
    ) -> Result<()> {
        if dorms == 0 {
            log("智能休息 · 核心未确认进入宿舍，已跳过");
            return Ok(());
        }
        if let Some(view) = self.overview(rt, p, dorms)? {
            view.schedule(task, after_revisit)?;
        }
        Ok(())
    }

    pub(super) fn revisit(
        &self,
        rt: &Runtime,
        p: &Profile,
        task: &Task,
        rooms: usize,
    ) -> Result<()> {
        let Some(view) = self.overview(rt, p, rooms)? else {
            return Ok(());
        };
        if view.waiting == 0 || view.times.iter().all(|&t| t > Utc::now()) {
            return view.schedule(task, false);
        }
        let mut dorm = task.clone();
        dorm.name = "智能休息 · 仅轮换宿舍".into();
        dorm.params = json!({"mode":0,"facility":["Dorm"],"drones":"_NotUse",
            "dorm_notstationed_enabled":true,"dorm_trust_enabled":false,
            "fiammetta_recovery_enabled":false, "replenish":false});
        self.append(p, &dorm)?;
        let result = self.execute(p)?;
        self.plan_rest(rt, p, task, result.dorms, true)
    }
}
