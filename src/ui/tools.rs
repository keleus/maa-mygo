use super::*;

impl Desktop {
    pub(super) fn text_value(&self, key: &str, cx: &App) -> String {
        self.inputs
            .get(key)
            .map(|(v, _)| v.read(cx).value().trim().to_owned())
            .unwrap_or_default()
    }
    pub(super) fn materials(&mut self, t: &Task, w: &mut Window, cx: &mut Context<Self>) -> Div {
        let p = self.palette;
        let stock = t.kind == "Stock";
        let mut pane = col()
            .flex_none()
            .rounded_lg()
            .p_3()
            .bg(rgb(p.tint))
            .gap_2()
            .child(strong(
                if stock || t.params["inventory_target"] == true {
                    "添加库存目标"
                } else {
                    "添加掉落目标"
                },
                13.,
                p.ink,
            ));
        if self.index.items.is_empty() {
            pane = pane.child(txt("同步游戏资源后可按名称搜索材料。", 12., p.muted));
        }
        let root = home().join("results").join(self.profile().id.to_string());
        let depot = crate::data::inventory(&root).ok();
        if (stock && t.params["update_depot"] == false || t.params["inventory_target"] == true)
            && depot.is_none()
        {
            pane = pane
                .child(txt(
                    "未找到库存快照。请先运行仓库识别，未识别时不会刷取。",
                    12.,
                    p.danger,
                ))
                .child(
                    button(
                        "open-depot-tool",
                        "前往仓库识别",
                        Act::Report(Some(Tool::Depot)),
                        p,
                        cx,
                    )
                    .bg(rgb(p.card))
                    .text_color(rgb(p.accent)),
                );
        }
        pane = pane.child(
            row()
                .gap_2()
                .child(div().flex_1().min_w_0().child(self.input(
                    "aux-query",
                    "",
                    "搜索材料名或 ID",
                    false,
                    w,
                    cx,
                )))
                .child(txt("数量", 12., p.muted))
                .child(
                    div()
                        .w(px(62.))
                        .child(self.input("aux-count", "1", "数量", false, w, cx)),
                ),
        );
        if stock {
            let code = self.stock_stage.clone();
            pane = pane.child(self.stage_field(stages::Target::Stock, &code, w, cx));
        }
        let q = self.text_value("aux-query", cx);
        let mut matches = row().flex_wrap().gap_1p5();
        let mut count = 0;
        for (id, name) in self
            .index
            .items
            .iter()
            .filter(|(id, name)| {
                if q.is_empty() {
                    matches!(
                        id.as_str(),
                        "30012" | "30013" | "30023" | "30033" | "30043" | "30053"
                    )
                } else {
                    id.contains(&q) || name.contains(&q)
                }
            })
            .take(10)
        {
            count += 1;
            matches = matches.child(
                button(
                    format!("mat-{id}"),
                    name.clone(),
                    Act::Material(id.clone()),
                    p,
                    cx,
                )
                .h(px(26.))
                .px_2()
                .text_size(px(12.))
                .bg(rgb(p.card))
                .text_color(rgb(p.accent)),
            );
        }
        if count == 0 {
            matches = matches.child(txt("未找到匹配材料", 12., p.muted));
        }
        pane = pane.child(matches);
        if stock {
            let cal = self.index.calendar(&self.profile().device.client);
            let events = cal
                .entries()
                .filter(|e| e.open_at(chrono::Utc::now().naive_utc()))
                .filter_map(|e| {
                    let id = e.property("Drop", "drop")?;
                    let stage = e.code()?;
                    let name = self.index.items.get(id)?;
                    Some((id, stage, name))
                })
                .collect::<Vec<_>>();
            if !events.is_empty() {
                let mut picks = row().gap_1().flex_wrap();
                for (id, stage, name) in events {
                    picks = picks.child(
                        button(
                            format!("activity-plan-{stage}"),
                            format!("{stage} · {name}"),
                            Act::EventPlan(id.into(), stage.into()),
                            p,
                            cx,
                        )
                        .h(px(28.))
                        .px_2()
                        .bg(rgb(p.card))
                        .text_size(px(12.)),
                    );
                }
                pane = pane
                    .child(txt("当前活动 · 使用上方目标数量", 12., p.muted))
                    .child(picks);
            }
        }
        let mut targets = col().flex_none().gap_2().child(pane);
        if stock {
            let plans = crate::editor::values(&t.params["plans"]);
            let sort = self.sort_list(Some("plans"), plans.len());
            for (pos, i) in sort.positions() {
                let plan = &plans[i];
                let id = plan["item"].as_str().unwrap_or_default();
                let name = self
                    .index
                    .items
                    .get(id)
                    .map_or_else(|| id.to_owned(), Clone::clone);
                let target = plan["target"].as_u64().unwrap_or(1);
                let current = depot.as_ref().map(|d| d[id].as_u64().unwrap_or(0));
                let mut head = row().gap_1p5().child(
                    sort.grip(
                        strong(format!("{}  {name}", pos + 1), 13., p.ink)
                            .flex_1()
                            .min_w_0()
                            .truncate(),
                        i,
                        &name,
                        cx,
                    ),
                );
                if let Some(n) = current {
                    head = head.child(txt(format!("持有 {n}"), 12., p.muted));
                }
                head = head
                    .child(txt("目标", 12., p.muted))
                    .child(div().w(px(65.)).child(self.input(
                        &format!("target-{i}"),
                        &target.to_string(),
                        "1",
                        false,
                        w,
                        cx,
                    )));
                if i > 0 {
                    head = head.child(glyph(
                        format!("plan-up-{i}"),
                        I::ArrowUp,
                        Act::Edit(Edit::Move("plans", i, i - 1)),
                        p,
                        cx,
                    ));
                }
                if i + 1 < plans.len() {
                    head = head.child(glyph(
                        format!("plan-down-{i}"),
                        I::ArrowDown,
                        Act::Edit(Edit::Move("plans", i, i + 1)),
                        p,
                        cx,
                    ));
                }
                head = head.child(glyph(
                    format!("plan-remove-{i}"),
                    I::Close,
                    Act::Edit(Edit::Remove("plans", i)),
                    p,
                    cx,
                ));
                let mut block = col()
                    .p_3()
                    .flex_none()
                    .gap_2()
                    .rounded_lg()
                    .border_1()
                    .border_color(rgb(p.line))
                    .child(head);
                if let Some(n) = current {
                    block = block.child(
                        div()
                            .h(px(4.))
                            .w_full()
                            .rounded_full()
                            .bg(rgb(p.tint))
                            .child(
                                div()
                                    .rounded_full()
                                    .h_full()
                                    .w(relative((n as f32 / target.max(1) as f32).min(1.)))
                                    .bg(rgb(p.accent)),
                            ),
                    );
                }
                block = block.child(self.stage_field(
                    stages::Target::StockRow(i),
                    plan["stage"].as_str().unwrap_or_default(),
                    w,
                    cx,
                ));
                let mut budgets = row().flex_wrap().gap_2();
                for (key, title) in [("medicine", "理智药上限"), ("stone", "源石上限")] {
                    let value = plan[key]
                        .as_u64()
                        .map(|n| n.to_string())
                        .unwrap_or_default();
                    let fallback = if key == "medicine" {
                        t.params["medicine"].as_u64().unwrap_or(0)
                    } else {
                        0
                    };
                    budgets = budgets.child(
                        row()
                            .gap_1p5()
                            .child(txt(
                                title,
                                12.,
                                if key == "stone" { p.danger } else { p.muted },
                            ))
                            .child(div().w(px(60.)).child(self.input(
                                &format!("budget-{key}-{i}"),
                                &value,
                                &fallback.to_string(),
                                false,
                                w,
                                cx,
                            ))),
                    );
                }
                targets = targets.child(sort.slot(i, block.child(budgets)));
            }
            if !plans.is_empty() {
                targets = targets.child(txt(
                    "理智药留空时沿用本任务的上限。源石留空或填 0 时不使用。",
                    12.,
                    p.muted,
                ));
            }
        } else if let Some(drops) = t.params["drops"].as_object() {
            for (id, value) in drops {
                let name = self
                    .index
                    .items
                    .get(id)
                    .cloned()
                    .unwrap_or_else(|| id.clone());
                let mut line = row()
                    .gap_2()
                    .child(strong(name, 13., p.ink).flex_1().min_w_0().truncate());
                if let Some(data) = &depot {
                    let n = data[id].as_u64().unwrap_or(0);
                    let msg = if t.params["inventory_target"] == true {
                        format!(
                            "持有 {n} · 缺 {}",
                            value.as_u64().unwrap_or(0).saturating_sub(n)
                        )
                    } else {
                        format!("持有 {n}")
                    };
                    line = line.child(txt(msg, 12., p.muted));
                }
                targets = targets.child(
                    line.child(div().w(px(68.)).child(self.input(
                        &format!("target-{id}"),
                        &value.to_string(),
                        "1",
                        false,
                        w,
                        cx,
                    )))
                    .child(glyph(
                        format!("remove-{id}"),
                        I::Close,
                        Act::Forget(id.into()),
                        p,
                        cx,
                    )),
                );
            }
        }
        targets
    }
}
