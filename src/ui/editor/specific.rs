use super::*;
impl Form<'_, '_> {
    pub(super) fn tag_names(&self) -> Vec<String> {
        let tags = &self.desk.index.choices.tags;
        if tags.is_empty() {
            return "近战位 远程位 先锋干员 近卫干员 狙击干员 重装干员 医疗干员 辅助干员 术师干员 特种干员 治疗 费用回复 输出 生存 群攻 防护 减速 支援机械 资深干员 高级资深干员 新手 快速复活 爆发 召唤 位移 削弱 支援 控场 元素".split_whitespace().map(str::to_owned).collect();
        }
        tags.iter()
            .filter(|s| !matches!(s.as_str(), "男性干员" | "女性干员"))
            .cloned()
            .collect()
    }
    pub(super) fn calculator(&self) -> Div {
        let p = self.p;
        let tags = &self.desk.recruit_tags;
        let mut area = col().flex_none().gap_3().child(
            row()
                .gap_2()
                .child(title("公招标签计算器", p))
                .child(pill(format!("{} / 5", tags.len()), p)),
        );
        let pool = if let Some(pool) = self.desk.index.choices.recruitment.get(
            match self.desk.profile().device.client.as_str() {
                "Bilibili" => "Official",
                s => s,
            },
        ) {
            pool
        } else {
            return area.child(hint("请先同步当前区服的公招资源。", p));
        };
        let mut buttons = row().gap_1p5().flex_wrap();
        for (i, tag) in self.tag_names().into_iter().enumerate() {
            buttons = buttons.child(chip(
                format!("calc-{i}"),
                tag.clone(),
                tags.contains(&tag),
                Act::RecruitTag(tag),
                p,
                self.cx,
            ));
        }
        area = area.child(buttons).child(hint(
            "按本区服 9 小时招募估算，不考虑掉标签。支援机械与新手按短时招募列出。仅在本地计算。",
            p,
        ));
        for combo in crate::choices::calculate(pool, tags) {
            area = area.child(
                card(p)
                    .child(
                        row()
                            .gap_2()
                            .child(pill(format!("{} ★", combo.stars), p))
                            .child(title(combo.tags, p)),
                    )
                    .child(hint(combo.names, p)),
            );
        }
        area
    }
    pub(super) fn stars(&self, f: &Field) -> Div {
        let p = self.p;
        let mut line = row().gap_1p5().flex_wrap().flex_none();
        let selected = values(&self.t.params[f.key]);
        for n in 1..=6 {
            let on = selected.iter().any(|v| v == n);
            if n < 3 && !on {
                continue;
            }
            line = line.child(
                chip(
                    format!("{}-{n}", f.key),
                    format!("{n} ★"),
                    on,
                    Act::Edit(Edit::Toggle(f.key, json!(n))),
                    p,
                    self.cx,
                )
                .flex_1()
                .min_w(px(44.))
                .h(px(32.)),
            );
        }
        col()
            .flex_none()
            .gap_2()
            .child(title(f.title, p))
            .child(line)
    }
    pub(super) fn recruit_time(&self) -> Div {
        let p = self.p;
        let mut area = col().flex_none().gap_2();
        for star in ["3", "4", "5", "6"] {
            let time = self.t.params["recruitment_time"][star]
                .as_i64()
                .unwrap_or(540);
            let change = |n| Act::Edit(Edit::Nested("recruitment_time", star, json!(n)));
            let mut line = row()
                .gap_1p5()
                .child(pill(format!("{star} ★"), p))
                .child(div().flex_1());
            for (mins, label) in [(460, "7h40"), (540, "9h")] {
                line = line.child(chip(
                    format!("{star}-{mins}"),
                    label,
                    time == mins,
                    change(mins),
                    p,
                    self.cx,
                ));
            }
            area = area.child(
                line.child(chip(
                    format!("shorter-{star}"),
                    "−",
                    false,
                    change((time - 10).max(60)),
                    p,
                    self.cx,
                ))
                .child(
                    strong(format!("{:02} : {:02}", time / 60, time % 60), 13., p.ink)
                        .w(px(55.))
                        .text_center(),
                )
                .child(chip(
                    format!("longer-{star}"),
                    "＋",
                    false,
                    change((time + 10).min(540)),
                    p,
                    self.cx,
                )),
            );
        }
        area.child(hint(
            "7 小时 40 分通常用于三星招募。需要高星标签时建议设置 9 小时。",
            p,
        ))
    }
    pub(super) fn mood(&mut self) -> Div {
        let p = self.p;
        let ratio = self.t.params["threshold"].as_f64().unwrap_or(0.3);
        let mut line = row()
            .flex_wrap()
            .gap_1p5()
            .child(title("心情阈值", p))
            .child(div().flex_1());
        for n in [20, 30, 40, 50] {
            let val = n as f64 / 100.;
            line = line.child(chip(
                format!("mood-{n}"),
                format!("{n}%"),
                (val - ratio).abs() < 0.001,
                set("threshold", val),
                p,
                self.cx,
            ));
        }
        col()
            .gap_2()
            .flex_none()
            .child(
                line.child(div().w(px(54.)).child(self.desk.input(
                    "mood",
                    &format!("{:.0}", ratio * 100.),
                    "30",
                    false,
                    self.w,
                    self.cx,
                )))
                .child(hint("%", p)),
            )
            .child(
                div()
                    .w_full()
                    .h(px(5.))
                    .rounded_full()
                    .bg(rgb(p.tint))
                    .child(
                        div()
                            .h_full()
                            .w(relative(ratio.clamp(0., 1.) as f32))
                            .bg(rgb(p.accent))
                            .rounded_full(),
                    ),
            )
    }
    fn shift_file(&mut self, path: &str, table: Option<&crate::choices::Shift>) -> Div {
        let p = self.p;
        let imported = table.is_some() && crate::choices::is_shift_copy(std::path::Path::new(path));
        let header = row()
            .child(title("本地排班表", p))
            .child(div().flex_1())
            .when(home().join("custom_infrast").is_dir(), |r| {
                r.child(
                    button(
                        "shift-copies",
                        "副本目录",
                        Act::Reveal("custom_infrast"),
                        p,
                        self.cx,
                    )
                    .text_color(rgb(p.muted))
                    .h(px(28.))
                    .text_size(px(12.5)),
                )
            });
        let mut pane = col().flex_none().gap_1p5().child(header);
        if let Some(table) = table {
            let mut info = row().gap_2().child(
                txt(table.title.clone(), 12.5, p.ink)
                    .flex_1()
                    .min_w_0()
                    .truncate(),
            );
            if imported {
                info = info.child(pill("已导入 MaaMac", p)).child(glyph(
                    "clear-shift",
                    I::Close,
                    set("filename", Value::Null),
                    p,
                    self.cx,
                ));
            } else {
                info = info.child(
                    button(
                        "import-shift",
                        "导入当前表",
                        set("filename", path),
                        p,
                        self.cx,
                    )
                    .text_color(rgb(p.accent))
                    .h(px(28.))
                    .text_size(px(12.5)),
                );
            }
            pane = pane.child(info);
        }
        let input = self.desk.input(
            "task-filename",
            if imported { "" } else { path },
            if imported {
                "更换文件，或粘贴新路径后保存"
            } else {
                "选择 JSON 文件，或粘贴路径后保存"
            },
            false,
            self.w,
            self.cx,
        );
        pane = pane.child(
            row()
                .gap_1()
                .child(div().flex_1().min_w_0().child(input))
                .child(glyph(
                    "pick-task-filename",
                    I::FolderOpen,
                    Act::Pick("task-filename".into()),
                    p,
                    self.cx,
                )),
        );
        if path.is_empty() {
            pane = pane.child(hint(
                "选择本地文件后会自动导入 MaaMac，原文件可移走或删除。",
                p,
            ));
        } else if table.is_some() && !imported {
            pane = pane.child(hint(
                "此任务仍使用外部文件。导入后，移动或删除原文件都不影响排班。",
                p,
            ));
        }
        pane
    }
    pub(super) fn shift(&mut self) -> Div {
        let p = self.p;
        let v = &self.t.params;
        let path = v["filename"].as_str().unwrap_or("");
        let builtins = &self.desk.index.choices.shifts;
        let mut pane = col().gap_2().flex_none().child(title("资源自带排班表", p));
        if builtins.is_empty() {
            pane = pane.child(hint("同步核心资源后可使用内置排班表，或选择本地文件。", p));
        }
        for (i, f) in builtins.iter().enumerate() {
            let active = f.key == path;
            pane = pane.child(
                button(
                    format!("preset-{i}"),
                    "",
                    set("filename", f.key.clone()),
                    p,
                    self.cx,
                )
                .justify_start()
                .gap_0()
                .bg(rgb(if active { p.soft } else { p.tint }))
                .child(
                    txt(f.title.clone(), 12.5, if active { p.accent } else { p.ink })
                        .flex_1()
                        .min_w_0()
                        .truncate(),
                )
                .child(txt(format!("{} 班", f.plans.len()), 11.5, p.muted)),
            );
        }
        let local_path = if path.starts_with("builtin://") {
            ""
        } else {
            path
        };
        let local = if local_path.is_empty() {
            None
        } else {
            crate::choices::Shift::read(std::path::Path::new(local_path), local_path.into())
        };
        pane = pane.child(self.shift_file(local_path, local.as_ref()));
        let Some(shift) = self
            .desk
            .index
            .choices
            .shifts
            .iter()
            .find(|f| f.key == path)
            .or(local.as_ref())
        else {
            if !path.is_empty() {
                pane = pane.child(txt("无法读取该排班表，请重新选择。", 12., p.danger));
            }
            return pane;
        };
        let has_period = shift.plans.iter().any(|f| !f.periods.is_empty());
        let auto = v["plan_by_time"] == true;
        if has_period || auto {
            pane = pane.child(flag("plan_by_time", "按本机时间自动选班", auto, p, self.cx));
        }
        if !auto && shift.plans.len() > 1 {
            pane = pane.child(flag(
                "cycle_plan",
                "完成后自动切换下一班",
                self.on("cycle_plan"),
                p,
                self.cx,
            ));
            if self.on("cycle_plan") {
                let path = home()
                    .join("results")
                    .join(self.desk.profile().id.to_string())
                    .join("Shifts.json");
                let data = crate::data::read(path).unwrap_or_default();
                let i = data[crate::choices::shift_key(v)]
                    .as_u64()
                    .or_else(|| v["plan_index"].as_u64())
                    .unwrap_or(0) as usize
                    % shift.plans.len();
                pane = pane.child(hint(
                    format!(
                        "下一班  {}。从下方指定起始班次，成功后依次轮换。",
                        shift.plans[i].name
                    ),
                    p,
                ));
            }
        }
        pane = pane.child(
            row()
                .gap_2()
                .child(title("排班方案", p))
                .child(div().flex_1())
                .child(
                    button(
                        "edit-shift",
                        "编辑时段",
                        Act::Shift(shift::Action::Open),
                        p,
                        self.cx,
                    )
                    .text_color(rgb(p.accent))
                    .h(px(28.))
                    .text_size(px(12.5)),
                ),
        );
        let now = chrono::Local::now().time();
        let current = if auto {
            shift.plans.iter().position(|s| s.covers(now))
        } else {
            Some(v["plan_index"].as_u64().unwrap_or(0) as usize)
        };
        for (i, plan) in shift.plans.iter().enumerate() {
            if auto && current != Some(i) {
                continue;
            }
            let name = plan.label();
            pane = if auto {
                pane.child(pill(name, p))
            } else {
                pane.child(
                    chip(
                        format!("plan-{i}"),
                        name,
                        current == Some(i),
                        set("plan_index", i),
                        p,
                        self.cx,
                    )
                    .justify_start()
                    .h_auto()
                    .min_h(px(27.))
                    .py_1(),
                )
            };
        }
        if current.is_none() {
            pane = pane.child(hint("当前时段没有匹配的班次，运行前请确认排班时段。", p));
        }
        pane
    }
    pub(super) fn rewards(&self) -> Div {
        let p = self.p;
        let key = "collectible_mode_start_list";
        let mut line = row().flex_wrap().gap_1p5();
        for (k, label) in [
            ("hot_water", "热水壶"),
            ("shield", "护盾"),
            ("ingot", "源石锭"),
            ("hope", "希望"),
            ("random", "随机收藏品"),
            ("key", "钥匙"),
            ("dice", "骰子"),
            ("ideas", "构想"),
            ("ticket", "票券"),
        ] {
            if !options::reward_applies(k, self.theme()) {
                continue;
            }
            let active = self.t.params[key][k] == true;
            line = line.child(chip(
                format!("reward-{k}"),
                label,
                active,
                Act::Edit(Edit::Nested(key, k, json!(!active))),
                p,
                self.cx,
            ));
        }
        col()
            .gap_2()
            .flex_none()
            .child(title("期望的开局奖励", p))
            .child(line)
    }
    pub(super) fn black_rewards(&self) -> Div {
        let p = self.p;
        let mask = self.t.params["blackflow_start_rewards"]
            .as_u64()
            .unwrap_or(0);
        let mut line = row().flex_wrap().gap_1p5();
        for (i, (key, label)) in options::REWARDS.iter().enumerate() {
            if i >= 6 && !options::has_serpent(&self.t.params) {
                break;
            }
            line = line.child(chip(
                format!("reward-{key}"),
                *label,
                mask & (1 << i) != 0,
                Act::Edit(Edit::Reward(1 << i)),
                p,
                self.cx,
            ));
        }
        col()
            .gap_2()
            .flex_none()
            .child(title("目标局奖励 · 命中任意一项", p))
            .child(line)
            .child(hint("不选表示不限。要求羽蛇后可以选择额外的蓝色奖励。", p))
    }
    pub(super) fn actions(&self) -> Div {
        let p = self.p;
        let mut area = col().gap_2().flex_none().child(title("依次执行动作", p));
        let values = values(&self.t.params["details"]["actions"]);
        let mut picks = row().flex_wrap().gap_2();
        for (name, label) in [
            ("SpeedUp", "切换倍速"),
            ("BulletTime", "子弹时间"),
            ("SkillDaemon", "技能接管"),
            ("Output", "输出信息"),
        ] {
            let mut updated = values.to_vec();
            updated.push(json!({"type":name}));
            picks = picks.child(chip(
                format!("cmd-{name}"),
                label,
                false,
                Act::Edit(Edit::Nested("details", "actions", json!(updated))),
                p,
                self.cx,
            ));
        }
        for (i, v) in values.iter().enumerate() {
            let mut next = values.to_vec();
            next.remove(i);
            area = area.child(
                row()
                    .gap_2()
                    .child(
                        txt(
                            v["type"].as_str().unwrap_or("自定义动作").to_owned(),
                            13.,
                            p.ink,
                        )
                        .flex_1(),
                    )
                    .child(glyph(
                        format!("cmd-remove-{i}"),
                        I::Close,
                        Act::Edit(Edit::Nested("details", "actions", json!(next))),
                        p,
                        self.cx,
                    )),
            );
        }
        area.child(picks)
            .child(hint("部署、坐标与技能等详细动作可以在高级参数中编辑。", p))
    }
    pub(super) fn custom_params(&mut self) -> Div {
        let p = self.p;
        if values(&self.t.params["task_names"])
            .iter()
            .any(|x| x == "SS@Store@Begin")
        {
            let initial = values(&self.t.params["params"]["event_shop"]["blacklist"])
                .iter()
                .filter_map(Value::as_str)
                .collect::<Vec<_>>()
                .join("，");
            self.desk.field(
                "shop-exclude",
                "活动商店黑名单",
                &initial,
                "输入商品名，用逗号分隔",
                self.w,
                self.cx,
            )
        } else {
            hint("其他流程的扩展参数可在高级编辑中填写。", p)
        }
    }
}
