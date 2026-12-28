use super::*;
impl Form<'_, '_> {
    pub(super) fn operators(&mut self, f: &Field) -> Div {
        let p = self.p;
        let key = f.key;
        let v = &self.t.params;
        let rows = values(&v[key]);
        let legacy = key == "core_char_list" && rows.is_empty() && v["core_char"].is_string();
        let mut area = col().flex_none().gap_2().child(
            row()
                .gap_2()
                .child(title(f.title, p))
                .when(!rows.is_empty(), |s| {
                    s.child(pill(rows.len().to_string(), p))
                }),
        );
        if key == "support_unit_name"
            && let Some(name) = v[key].as_str()
        {
            area = area.child(
                row()
                    .gap_2()
                    .child(pill(name.to_owned(), p))
                    .child(remove_button(
                        "clear-support",
                        set(key, Value::Null),
                        p,
                        self.cx,
                    )),
            );
        }
        if legacy {
            area = area.child(
                row()
                    .gap_2()
                    .child(
                        title(v["core_char"].as_str().unwrap_or_default().to_owned(), p).flex_1(),
                    )
                    .child(flag(
                        "use_support",
                        "借助战",
                        self.on("use_support"),
                        p,
                        self.cx,
                    ))
                    .child(remove_button(
                        "clear-old",
                        set("core_char", Value::Null),
                        p,
                        self.cx,
                    )),
            );
        }
        let sort = self.desk.sort_list(Some(key), rows.len());
        for (pos, i) in sort.positions() {
            let item = &rows[i];
            let name = item["name"]
                .as_str()
                .or_else(|| item.as_str())
                .unwrap_or("未指定");
            let class = self
                .desk
                .index
                .choices
                .operators
                .iter()
                .find(|o| o.name == name && item["role"].as_str().is_none_or(|s| s == o.role))
                .map(|o| o.class);
            let mut head = row()
                .gap_2()
                .child(txt(format!("{:02}", pos + 1), 12., p.muted))
                .child(strong(name.to_owned(), 13.5, p.ink).min_w_0().truncate())
                .when_some(class, |s, class| s.child(txt(class, 12., p.muted)))
                .child(div().flex_1());
            if matches!(key, "core_char_list" | "collectible_mode_core_char_list") {
                let on = item["use_support"] == true;
                head = head.child(chip(
                    format!("support-{key}-{i}"),
                    if on { "借助战" } else { "自有" },
                    on,
                    Act::Edit(Edit::Item(key, i, "use_support", json!(!on))),
                    p,
                    self.cx,
                ));
            }
            let mut item_view = card(p).py_2().child(sort.grip(
                head.child(self.order(key, i, rows.len())),
                i,
                name,
                self.cx,
            ));
            if key == "plans" {
                item_view = item_view.child(self.plan(i, item));
            }
            if key == "user_additional" {
                let mut row = row().gap_1p5().flex_wrap().child(hint("携带技能", p));
                for (n, label) in [(0, "默认"), (1, "一"), (2, "二"), (3, "三")] {
                    row = row.child(chip(
                        format!("skill-{i}-{n}"),
                        label,
                        item["skill"].as_u64().unwrap_or(0) == n,
                        Act::Edit(Edit::Item(key, i, "skill", json!(n))),
                        p,
                        self.cx,
                    ));
                }
                item_view = item_view.child(row);
            }
            area = area.child(sort.slot(i, item_view));
        }
        if matches!(
            key,
            "core_char_list" | "collectible_mode_core_char_list" | "fiammetta_targets"
        ) && rows.len() >= 3
        {
            return area;
        }
        let id = format!("aux-operator-{key}");
        let name = self.desk.text_value(&id, self.cx);
        let q = name.to_lowercase();
        let mut results = col().gap_1().flex_none();
        let mut n = 0;
        self.desk.roster_source(self.t);
        let operators = &self.desk.index.choices.operators;
        let mut matches = operators
            .iter()
            .filter(|o| o.search.contains(&q))
            .collect::<Vec<_>>();
        let is_owned = |op: &crate::choices::Operator| {
            self.desk.roster.owned.contains(&op.id) || self.desk.roster.owned.contains(&op.name)
        };
        let common = match key {
            "fiammetta_targets" => ["但书", "龙舌兰", "巫恋", "红云"],
            "plans" => ["芬", "阿米娅", "能天使", "银灰"],
            _ => ["维什戴尔", "棘刺", "山", "能天使"],
        };
        matches.sort_by_key(|o| {
            let relevance = if o.name == name {
                0
            } else if o.name.starts_with(&name) {
                1
            } else {
                2
            };
            (
                relevance,
                !is_owned(o),
                common
                    .iter()
                    .position(|s| o.name == *s)
                    .unwrap_or(usize::MAX),
            )
        });
        let action = |s: &str, role: Option<&str>| match key {
            "support_unit_name" => set(key, s.to_owned()),
            "fiammetta_targets" => Act::Edit(Edit::Add(key, json!(s))),
            "user_additional" => Act::Edit(Edit::Add(key, json!({"name":s,"skill":0}))),
            "plans" => {
                let mut item = json!({"name":s,"skill_level":2});
                if let Some(role) = role {
                    item["role"] = json!(role);
                }
                Act::Edit(Edit::Add(key, item))
            }
            _ => Act::Edit(Edit::Add(key, json!({"name":s,"use_support":false}))),
        };
        let total = matches.len();
        for (i, o) in matches
            .into_iter()
            .take(if q.is_empty() { 3 } else { 10 })
            .enumerate()
        {
            n += 1;
            results = results.child(
                button(
                    format!("{key}-operator-{i}"),
                    "",
                    action(&o.name, Some(o.role)),
                    p,
                    self.cx,
                )
                .justify_start()
                .gap_2()
                .h(px(30.))
                .bg(rgb(p.card))
                .child(txt(format!("{} ★", o.rarity), 12., p.accent))
                .child(
                    txt(o.name.clone(), 13., p.ink)
                        .min_w_0()
                        .flex_1()
                        .truncate(),
                )
                .when(is_owned(o), |s| s.child(txt("已拥有", 11., p.accent)))
                .child(txt(o.class, 12., p.muted))
                .child(icon(I::Plus, 14.).text_color(rgb(p.accent))),
            );
        }
        if n == 0 {
            results = results.child(hint("未找到匹配项，可手动输入干员中文名。", p));
            if !name.is_empty() {
                results = results.child(button(
                    format!("{key}-manual"),
                    format!("添加 {name}"),
                    action(&name, None),
                    p,
                    self.cx,
                ));
            }
        }
        let search = self
            .desk
            .input(&id, "", "搜索干员名、职业或英文名", false, self.w, self.cx);
        area.child(search).child(results).when(total > n, |s| {
            s.child(hint(format!("显示前 {n} 项，共 {total} 名匹配干员"), p))
        })
    }
    fn plan(&self, index: usize, v: &Value) -> Div {
        let p = self.p;
        let mut plan = col().flex_none().gap_2();
        for (field, label, numbers) in [
            ("elite", "精英化", vec![0, 1, 2]),
            ("skill_level", "技能等级", vec![0, 2, 3, 4, 5, 6, 7]),
        ] {
            let mut line = row()
                .gap_1()
                .flex_wrap()
                .child(txt(label, 12., p.muted).w(px(58.)));
            for n in numbers {
                let current = v[field].as_i64().unwrap_or(0);
                let val = if n == 0 { Value::Null } else { json!(n) };
                line = line.child(
                    chip(
                        format!("{field}-{index}-{n}"),
                        if n == 0 {
                            "跳过".into()
                        } else {
                            n.to_string()
                        },
                        current == n,
                        Act::Edit(Edit::Item("plans", index, field, val)),
                        p,
                        self.cx,
                    )
                    .px_1p5()
                    .min_w(px(24.))
                    .when(current != n, |s| s.bg(rgb(p.card))),
                );
            }
            plan = plan.child(line);
        }
        let mut line = row()
            .gap_1p5()
            .flex_wrap()
            .child(txt("专精目标", 12., p.muted).w(px(58.)));
        for (i, label) in ["一技能", "二技能", "三技能"].iter().enumerate() {
            let mut goals = [0; 3];
            for (num, goal) in goals.iter_mut().enumerate() {
                *goal = v["skill_mastery"][num].as_u64().unwrap_or(0);
            }
            let current = goals[i];
            goals[i] = (current + 1) % 4;
            let next = if goals == [0, 0, 0] {
                Value::Null
            } else {
                json!(goals)
            };
            let flag = if current == 0 {
                "—".into()
            } else {
                format!("专{current}")
            };
            line = line.child(
                chip(
                    format!("mastery-{index}-{i}"),
                    format!("{label} {flag}"),
                    current != 0,
                    Act::Edit(Edit::Item("plans", index, "skill_mastery", next)),
                    p,
                    self.cx,
                )
                .px_1p5()
                .when(current == 0, |s| s.bg(rgb(p.card))),
            );
        }
        plan.child(line)
            .child(hint("点按各技能切换专精等级，横线表示跳过。", p))
    }
    pub(super) fn scripts(&mut self) -> Div {
        let p = self.p;
        let t = self.t;
        let v = &t.params;
        let key = options::script_key(&t.kind);
        let list = values(&v[key]);
        let single = t.kind == "SSSCopilot";
        let mut area = col().gap_2().flex_none().child(
            row()
                .gap_2()
                .child(
                    title(
                        if list.is_empty() {
                            "作业来源"
                        } else {
                            "作业队列"
                        },
                        p,
                    )
                    .flex_1(),
                )
                .child(button(
                    "prts",
                    "作业站 ↗",
                    Act::Open(crate::copilot::SITE),
                    p,
                    self.cx,
                ))
                .child(button(
                    "cache",
                    "作业缓存",
                    Act::Reveal("copilot"),
                    p,
                    self.cx,
                )),
        );
        area = area.child(
            button(
                "open-battle",
                "在自动战斗中预览",
                Act::Battle(battle::Action::FromQueue),
                p,
                self.cx,
            )
            .child(icon(I::BookOpen, 15.))
            .bg(rgb(p.soft))
            .text_color(rgb(p.accent)),
        );
        if list.is_empty() {
            area = area.child(self.desk.field(
                "task-filename",
                if single {
                    "单份保全作业"
                } else {
                    "单份作业或作业集"
                },
                v["filename"].as_str().unwrap_or(""),
                if single {
                    "本地文件或作业码"
                } else {
                    "本地 JSON、prts://123 或 prts://s123"
                },
                self.w,
                self.cx,
            ));
        }
        if !single {
            let sort = self.desk.sort_list(Some(key), list.len());
            for (pos, i) in sort.positions() {
                let entry = &list[i];
                let name = options::script_item(entry).unwrap_or_default();
                let label = if name.starts_with("maa://") {
                    name
                } else {
                    std::path::Path::new(name)
                        .file_name()
                        .and_then(|s| s.to_str())
                        .unwrap_or(name)
                };
                let line = row()
                    .gap_2()
                    .child(toggle(
                        format!("script-checked-{i}"),
                        entry["checked"] != false,
                        Act::Edit(Edit::Item(
                            key,
                            i,
                            "checked",
                            json!(entry["checked"] == false),
                        )),
                        self.cx,
                    ))
                    .child(txt(format!("{:02}", pos + 1), 12., p.muted))
                    .child(title(label.to_owned(), p).min_w_0().flex_1().truncate())
                    .child(self.order(key, i, list.len()));
                let mut panel = card(p).py_2().child(sort.grip(line, i, label, self.cx));
                if t.kind == "Copilot" {
                    let raid = entry["is_raid"] == true;
                    let nav = entry["nav_name_override"].as_str().unwrap_or("");
                    panel = panel.child(
                        row()
                            .gap_2()
                            .child(div().min_w_0().flex_1().child(self.desk.input(
                                &format!("nav-{i}"),
                                nav,
                                "导航关卡 · 自动识别",
                                false,
                                self.w,
                                self.cx,
                            )))
                            .child(txt("突袭", 12., p.ink))
                            .child(toggle(
                                format!("raid-{i}"),
                                raid,
                                Act::Edit(Edit::Item(key, i, "is_raid", json!(!raid))),
                                self.cx,
                            )),
                    );
                }
                area = area.child(sort.slot(i, panel));
            }
            if !list.is_empty() {
                let input = self.desk.input(
                    "aux-copilot",
                    "",
                    "输入作业码或作业集",
                    false,
                    self.w,
                    self.cx,
                );
                let path = self.desk.text_value("aux-copilot", self.cx);
                area = area.child(
                    row()
                        .gap_2()
                        .child(div().flex_1().min_w_0().child(input))
                        .child(button(
                            "add-script",
                            "添加",
                            Act::Edit(Edit::Script(vec![path])),
                            p,
                            self.cx,
                        )),
                );
            }
            let mut controls = row().flex_wrap().gap_2().child(button(
                "select-scripts",
                "批量选择文件",
                Act::MultiFile,
                p,
                self.cx,
            ));
            if list.is_empty() {
                controls = controls.child(button(
                    "make-list",
                    "加入作业队列",
                    Act::Edit(Edit::Script(vec![])),
                    p,
                    self.cx,
                ));
            }
            area = area.child(controls).child(hint(
                if t.kind == "Copilot" {
                    "作业队列依次导航，可逐条指定关卡与突袭。单份作业支持设置循环次数。"
                } else {
                    "支持本地作业、作业码和作业集，按列表顺序执行。"
                },
                p,
            ));
        }
        area
    }
}
