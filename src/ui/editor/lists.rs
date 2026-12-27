use super::*;
const ROOMS: [(&str, &str); 11] = [
    ("Mfg", "制造站"),
    ("Trade", "贸易站"),
    ("Power", "发电站"),
    ("Control", "控制中枢"),
    ("Reception", "会客室"),
    ("Office", "办公室"),
    ("Dorm", "宿舍"),
    ("Training", "训练室"),
    ("Processing", "加工站"),
    ("Recycle", "回收站"),
    ("AssistantChange", "更换助理"),
];
const GOODS: &str = "招聘许可 龙门币 技巧概要 碳 家具零件 加急许可 基础作战记录 初级作战记录 中级作战记录 赤金 固源岩 糖 装置 聚酸酯 异铁 酮凝集 芯片助剂";
fn text(v: &Value) -> String {
    v.as_str()
        .map(str::to_owned)
        .unwrap_or_else(|| v.to_string())
}
impl Form<'_, '_> {
    pub(super) fn options(&self, k: &str) -> Option<(Options, Value)> {
        let mut def = json!(0);
        let theme = self.theme();
        let opts = match (self.t.kind.as_str(), k) {
            (_, "series") => {
                def = json!(catalog::default_series(&self.t.kind));
                let mut opts = numbered(&[(-1, "不切换"), (0, "自动")]);
                opts.extend((1..=10).map(|n| (json!(n), format!("{n} 连战"))));
                opts
            }
            (_, "medicine_expire_days") => (0..=7)
                .map(|d| {
                    (
                        json!(d),
                        if d == 0 {
                            "不使用".into()
                        } else {
                            format!("{d} 天内到期")
                        },
                    )
                })
                .collect(),
            (_, "formation_index") => numbered(&[
                (0, "当前编队"),
                (1, "编队 1"),
                (2, "编队 2"),
                (3, "编队 3"),
                (4, "编队 4"),
            ]),
            ("Recruit", "recruit_limit") => numbered(&[
                (0, "不限制"),
                (1, "1 个"),
                (2, "2 个"),
                (3, "3 个"),
                (4, "4 个"),
            ]),
            (_, "extra_tags_mode") => numbered(&[(0, "不加选"), (1, "选满三个"), (2, "尽量多选")]),
            ("Infrast", "mode") => numbered(&[(0, "智能排班"), (10000, "排班表"), (20000, "轮换")]),
            (_, "drones") => {
                def = json!("_NotUse");
                codes(&[
                    ("_NotUse", "不使用"),
                    ("Money", "龙门币"),
                    ("SyntheticJade", "合成玉"),
                    ("CombatRecord", "作战记录"),
                    ("PureGold", "赤金"),
                    ("OriginStone", "源石碎片"),
                    ("Chip", "芯片"),
                ])
            }
            ("Roguelike", "theme") => {
                def = json!("Phantom");
                codes(&[
                    ("Phantom", "傀影与猩红血钻"),
                    ("Mizuki", "水月与深蓝之树"),
                    ("Sami", "探索者的银凇止境"),
                    ("Sarkaz", "萨卡兹的无终奇语"),
                    ("JieGarden", "岁的界园志异"),
                    ("BlackFlow", "黑流树海"),
                ])
            }
            ("Roguelike", "mode") => numbered(&options::rogue_modes(theme)),
            (_, "difficulty") => {
                def = json!(-1);
                let max = options::max_difficulty(theme);
                let mut opts = vec![
                    (json!(-1), "不切换".into()),
                    (json!(i32::MAX), format!("已解锁最高难度 · 上限 {max}")),
                ];
                opts.extend((0..=max).map(|d| (json!(d), format!("难度 {d}"))));
                opts
            }
            (
                _,
                "squad"
                | "collectible_mode_squad"
                | "roles"
                | "collectible_mode_roles"
                | "first_floor_foldartal",
            ) => {
                def = Value::Null;
                let mut opts = vec![(
                    Value::Null,
                    if k.starts_with("collectible") {
                        "沿用开局设置"
                    } else {
                        "由核心选择"
                    }
                    .into(),
                )];
                opts.extend(match k {
                    "squad" | "collectible_mode_squad" => {
                        names(options::squads(theme, self.mode()))
                    }
                    "roles" | "collectible_mode_roles" => names(options::rogue_roles(theme)),
                    _ => names(self.desk.index.choices.folds.iter().map(String::as_str)),
                });
                opts
            }
            (_, "blackflow_strategy") => {
                def = json!("ending1");
                match self.mode() {
                    30001 => codes(&[("baby_animal", "培育襁褓动物")]),
                    1 => codes(&[("investment", "首层投资")]),
                    _ => codes(&[
                        ("ending1", "第一结局"),
                        ("ending2", "第二结局"),
                        ("ending3", "第三结局"),
                        ("burn", "直达第三层"),
                        ("burn_with_investment", "投资并抵达第三层"),
                    ]),
                }
            }
            (_, "blackflow_cultivation_target") => {
                def = json!("swaddled_cat");
                codes(&options::ANIMALS)
            }
            (_, "find_playTime_target") => {
                def = json!(1);
                numbered(&[
                    (1, "令 · 掷地有声"),
                    (2, "黍 · 种因得果"),
                    (3, "年 · 三缺一"),
                ])
            }
            (_, "support_unit_usage") => numbered(&[
                (0, "不使用"),
                (1, "缺人时借用"),
                (2, "指定助战"),
                (3, "随机助战"),
            ]),
            ("Reclamation", "theme") => {
                codes(&[("Tales", "沙洲遗闻"), ("RelaunchAnchor", "重启锚点")])
            }
            ("Reclamation", "mode") if self.t.params["theme"] == "RelaunchAnchor" => {
                numbered(&[(16, "RA-1"), (32, "RA-15"), (48, "RA-4")])
            }
            ("Reclamation", "mode") => {
                numbered(&[(0, "无存档 · 进出关卡"), (1, "有存档 · 制造道具")])
            }
            (_, "increment_mode") => numbered(&[(0, "连续点击"), (1, "长按")]),
            ("StrongholdProtocol", "mode") => codes(&[("score", "刷分"), ("badge", "策略角标")]),
            (_, "target") => numbered(&[(3, "金色 · 3 胜"), (6, "彩色 · 6 胜")]),
            (_, "interval") => codes(&[("always", "每次"), ("daily", "每天"), ("weekly", "每周")]),
            (_, "subtype") => codes(&[
                ("stage", "指定关卡"),
                ("start", "开始作战"),
                ("action", "执行动作"),
            ]),
            _ => return None,
        };
        Some((opts, def))
    }
    pub(super) fn select(
        &mut self,
        k: &'static str,
        label: &str,
        current: &Value,
        default: Value,
        opts: Options,
    ) -> Div {
        let current = if current.is_null() { &default } else { current };
        let p = self.p;
        let field = col().gap_2().flex_none().child(title(label.to_owned(), p));
        if opts.len() <= 3 {
            let mut line = row().gap_1p5().flex_wrap();
            for (i, (v, s)) in opts.into_iter().enumerate() {
                line = line.child(chip(
                    format!("{k}-choice-{i}"),
                    s,
                    *current == v,
                    set(k, v),
                    p,
                    self.cx,
                ));
            }
            return field.child(line);
        }
        let caption = opts
            .iter()
            .find(|(v, _)| v == current)
            .map(|(_, s)| s.clone())
            .unwrap_or_else(|| text(current));
        field.child(
            self.desk
                .dropdown_field(k, caption, current, opts, self.w, self.cx),
        )
    }
    pub(super) fn number(&mut self, f: &Field) -> Div {
        let p = self.p;
        let v = &self.t.params;
        let key = f.key;
        let min = if matches!(key, "loop_times" | "runs" | "starts_count")
            || key == "times" && self.t.kind == "Fight"
        {
            1
        } else {
            0
        };
        let input_key = format!("task-{key}");
        let raw = if self.desk.inputs.contains_key(&input_key) {
            self.desk.text_value(&input_key, self.cx)
        } else {
            f.display(v)
        };
        let n = raw.parse::<i64>().unwrap_or(0);
        let current = f.display(v);
        let empty = match key {
            "times" if self.t.kind == "Fight" => "不限",
            "starts_count" | "investments_count" => "不限",
            "loop_times" => "1",
            _ => "0",
        };
        let mut pane = col().gap_1().flex_none().child(
            row()
                .gap_1p5()
                .child(title(f.title, p).flex_1().min_w_0())
                .child(
                    chip(
                        format!("{key}-minus"),
                        "−",
                        false,
                        set(key, (n - 1).max(min)),
                        p,
                        self.cx,
                    )
                    .w(px(27.))
                    .px_0(),
                )
                .child(
                    div().w(px(68.)).child(
                        self.desk
                            .input(&input_key, &current, empty, false, self.w, self.cx),
                    ),
                )
                .child(
                    chip(
                        format!("{key}-plus"),
                        "＋",
                        false,
                        set(key, (n + 1).min(i32::MAX as i64)),
                        p,
                        self.cx,
                    )
                    .w(px(27.))
                    .px_0(),
                ),
        );
        if !f.hint.is_empty() {
            pane = pane.child(hint(f.hint, p));
        }
        if key == "times" && self.t.kind == "Recruit" {
            let mut line = row().gap_1p5().flex_wrap();
            for (n, s) in [(0, "仅识别"), (1, "1 次"), (3, "3 次"), (4, "4 次")] {
                line = line.child(chip(
                    format!("recruit-count-{n}"),
                    s,
                    v[key] == n,
                    set(key, n),
                    p,
                    self.cx,
                ))
            }
            pane = pane.child(line);
        }
        pane
    }
    pub(super) fn order(&self, key: &'static str, i: usize, len: usize) -> Div {
        let p = self.p;
        row()
            .flex_none()
            .when(i > 0, |r| {
                r.child(glyph(
                    format!("{key}-{i}-up"),
                    I::ArrowUp,
                    Act::Edit(Edit::Move(key, i, i - 1)),
                    p,
                    self.cx,
                ))
            })
            .when(i + 1 < len, |r| {
                r.child(glyph(
                    format!("{key}-{i}-down"),
                    I::ArrowDown,
                    Act::Edit(Edit::Move(key, i, i + 1)),
                    p,
                    self.cx,
                ))
            })
            .child(glyph(
                format!("{key}-{i}-remove"),
                I::Close,
                Act::Edit(Edit::Remove(key, i)),
                p,
                self.cx,
            ))
    }
    fn ordered(&self, key: &'static str, choices: &[(Value, String)]) -> Div {
        let p = self.p;
        let mut panel = col().gap_1().flex_none();
        let rows = options::ordered_values(&self.t.params, key);
        let sort = self.desk.sort_list(Some(key), rows.len());
        for (pos, i) in sort.positions() {
            let v = &rows[i];
            let label = choices
                .iter()
                .find(|(x, _)| x == v)
                .map(|(_, s)| s.clone())
                .unwrap_or_else(|| text(v));
            let line = row()
                .gap_2()
                .px_2()
                .h(px(33.))
                .rounded_md()
                .bg(rgb(p.tint))
                .child(txt(format!("{:02}", pos + 1), 11.5, p.muted))
                .child(txt(label.clone(), 13., p.ink).min_w_0().flex_1().truncate())
                .child(self.order(key, i, rows.len()));
            panel = panel.child(sort.slot(i, sort.grip(line, i, &label, self.cx)));
        }
        panel
    }
    pub(super) fn backups(&mut self) -> Div {
        let p = self.p;
        let mut area = col().flex_none().gap_2();
        let has_backups = !values(&self.t.params["backup_stages"]).is_empty();
        if !has_backups
            && self.t.params["stage"]
                .as_str()
                .is_none_or(|s| s.trim().is_empty())
        {
            return area.child(hint("选定关卡后，可继续添加其他关卡并调整优先级。", p));
        }
        if has_backups {
            let preview = self
                .desk
                .index
                .calendar(&self.desk.profile().device.client)
                .fight_stage(self.t)
                .map(|code| {
                    format!(
                        "当前选用 · {}",
                        crate::stages::annihilation_name(&code).unwrap_or(&code)
                    )
                })
                .unwrap_or_else(|| "当前均未开放，跳过此项".into());
            let choices = codes(&crate::stages::ANNIHILATION);
            area = area
                .child(
                    row()
                        .gap_2()
                        .child(title("关卡优先级", p))
                        .child(txt(preview, 12., p.accent).min_w_0().flex_1().truncate()),
                )
                .child(self.ordered(options::FIGHT_STAGES, &choices))
                .child(hint("拖动或用箭头排序，每次只打第一个开放的关卡。", p));
        }
        area.child(
            self.desk
                .stage_field(stages::Target::Backup, "", self.w, self.cx),
        )
    }
    pub(super) fn strings(&mut self, f: &Field) -> Div {
        let p = self.p;
        let k = f.key;
        let mut choices = match k {
            "facility" => codes(&ROOMS),
            "first_tags"=>names("近战位 远程位 先锋干员 近卫干员 狙击干员 重装干员 医疗干员 辅助干员 术师干员 治疗 费用回复 输出 生存 群攻 防护 减速".split_whitespace()),
            "preserve_tags" => names(self.tag_names().iter().map(String::as_str)),
            "blackflow_start_animals" => codes(&options::ANIMALS),
            "blackflow_start_reward_priority" => codes(&options::REWARDS),
            "start_foldartal_list" => {
                names(self.desk.index.choices.folds.iter().map(String::as_str))
            }
            "expected_collapsal_paradigms" => {
                names(self.desk.index.choices.paradigms.iter().map(String::as_str))
            }
            "buy_first" | "blacklist" => names(GOODS.split_whitespace()),
            "tools_to_craft" => names(["荧光棒", "发电机"]),
            "themes" => names(["夜间", "银凇"]),
            "task_names" => names(["SS@Store@Begin"]),
            _ => vec![],
        };
        let items = values(&self.t.params[k]);
        let mut area = col().flex_none().gap_2().child(
            row()
                .gap_2()
                .child(title(f.title, p))
                .child(pill(format!("{}", items.len()), p)),
        );
        if !items.is_empty() {
            area = area.child(self.ordered(k, &choices));
        } else if k == "facility" {
            area = area.child(
                button(
                    "common-facilities",
                    "选择常用设施",
                    set("facility", catalog::defaults("Infrast")["facility"].clone()),
                    p,
                    self.cx,
                )
                .text_color(rgb(p.accent)),
            );
        }
        if k == "blackflow_start_animals" {
            area = area.child(hint("可选 0 至 2 只，同种可重复，羽蛇最多一只。", p));
        }
        let allow_text = matches!(
            k,
            "buy_first" | "blacklist" | "tools_to_craft" | "themes" | "task_names"
        ) || choices.is_empty();
        if allow_text {
            let id = format!("aux-add-{k}");
            let query = self.desk.text_value(&id, self.cx);
            let action = Act::Edit(Edit::Add(k, json!(query)));
            area = area.child(
                row()
                    .gap_2()
                    .child(div().flex_1().min_w_0().child(self.desk.input(
                        &id,
                        "",
                        match k {
                            "task_names" => "输入任务入口",
                            "themes" => "输入主题名",
                            "tools_to_craft" => "输入要制造的道具",
                            "buy_first" | "blacklist" => "输入商品名或关键字",
                            _ => "输入名称",
                        },
                        false,
                        self.w,
                        self.cx,
                    )))
                    .child(
                        button(format!("add-{k}"), "添加", action, p, self.cx)
                            .when(query.is_empty(), |s| s.opacity(0.5)),
                    ),
            );
            if !query.is_empty() {
                choices.retain(|(_, s)| s.contains(&query));
            }
        }
        let mut chips = row().gap_1p5().flex_wrap().flex_none();
        for (i, (v, label)) in choices.into_iter().enumerate() {
            let on = items.contains(&v);
            let change = if k == "blackflow_start_animals" {
                Edit::Add(k, v)
            } else {
                Edit::Toggle(k, v)
            };
            chips = chips.child(chip(
                format!("{k}-pick-{i}"),
                label,
                on,
                Act::Edit(change),
                p,
                self.cx,
            ));
        }
        area.child(chips)
    }
}
