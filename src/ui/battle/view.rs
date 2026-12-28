use super::{Action as A, *};
use gpui_component::{
    input::{Enter, Escape, Paste},
    scroll::ScrollableElement,
};

pub(super) fn tab(
    id: &str,
    label: &str,
    on: bool,
    action: A,
    p: Palette,
    cx: &Context<Desktop>,
) -> Stateful<Div> {
    button(id, label.to_owned(), act(action), p, cx)
        .rounded_md()
        .h(px(28.))
        .px_2p5()
        .text_size(px(12.5))
        .text_color(rgb(p.muted))
        .when(on, |s| {
            s.bg(rgb(p.card))
                .text_color(rgb(p.accent))
                .font_weight(FontWeight::SEMIBOLD)
                .shadow_sm()
        })
}

pub(super) fn label(text: impl Into<SharedString>, p: Palette) -> Div {
    txt(text, 12.5, p.muted).line_height(px(19.)).flex_none()
}

pub(super) fn small(
    id: impl Into<String>,
    text: impl Into<SharedString>,
    action: A,
    p: Palette,
    cx: &Context<Desktop>,
) -> Stateful<Div> {
    button(id, text, act(action), p, cx)
        .h(px(27.))
        .px_2()
        .text_size(px(12.))
}

fn with_instructions<T: ParentElement>(mut body: T, preview: &Preview, p: Palette) -> T {
    if !preview.details.is_empty() {
        body = body
            .child(divider(p))
            .child(strong("作业说明", 13.5, p.ink).flex_none())
            .child(
                txt(preview.details.clone(), 12.5, p.ink)
                    .line_height(px(20.))
                    .flex_none(),
            );
    }
    for (label, value) in &preview.preferences {
        body = body
            .child(divider(p))
            .child(strong(*label, 13.5, p.ink).flex_none())
            .child(
                txt(value.clone(), 12.5, p.muted)
                    .line_height(px(20.))
                    .flex_none(),
            );
    }
    body
}

impl Desktop {
    pub(in crate::ui) fn battle_actions(&self, cx: &Context<Self>) -> Div {
        let p = self.palette;
        let mut actions = row().gap_2().child(
            button("battle-save", "加入队列", act(A::Snapshot), p, cx)
                .bg(rgb(p.card))
                .border_1()
                .border_color(rgb(p.line))
                .child(icon(I::Plus, 14.)),
        );
        if matches!(self.service.active, Some(Job::Run(..))) {
            actions = actions
                .child(primary("battle-stop", "停止当前任务", Act::Stop, p, cx).bg(rgb(p.danger)));
        } else if !self.service.installed.active.ready() {
            actions = actions.child(primary(
                "battle-setup",
                "安装核心",
                Act::Page(Updates),
                p,
                cx,
            ));
        } else {
            actions = actions
                .child(
                    button("battle-verify", "验证作业", act(A::Run(true)), p, cx)
                        .bg(rgb(p.card))
                        .border_1()
                        .border_color(rgb(p.line)),
                )
                .child(
                    primary("battle-run", "▶  开始战斗", act(A::Run(false)), p, cx)
                        .h(px(36.))
                        .px_4(),
                );
        }
        actions
    }

    fn battle_input(&mut self, w: &mut Window, cx: &mut Context<Self>) -> Div {
        let p = self.palette;
        let multi = self.profile().copilot.multi;
        let focus = !self.inputs.contains_key(INPUT)
            && self.battle.browser == Browser::Closed
            && self.profile_draft.is_none()
            && self.confirm.is_none()
            && self.battle.loading.is_none();
        let input = self.input(INPUT, "", "作业码、作业集码或分享链接", false, w, cx);
        if focus {
            self.inputs[INPUT].0.read(cx).focus_handle(cx).focus(w);
        }
        let entering = !self.text_value(INPUT, cx).is_empty();
        let mut body = panel(p)
            .flex_none()
            .p_3()
            .gap_2p5()
            .child(
                row()
                    .gap_2()
                    .child(
                        row()
                            .bg(rgb(p.tint))
                            .rounded_lg()
                            .p_1()
                            .gap_1()
                            .child(tab(
                                "battle-single",
                                "单个作业",
                                !multi,
                                A::Mode(false),
                                p,
                                cx,
                            ))
                            .child(tab("battle-multi", "多个作业", multi, A::Mode(true), p, cx)),
                    )
                    .child(div().flex_1())
                    .child(
                        button("battle-site", "搜作业", act(A::Browse), p, cx)
                            .bg(rgb(p.card))
                            .text_color(rgb(p.accent))
                            .child(icon(I::Search, 14.)),
                    )
                    .child(
                        button("battle-library", "内置作业", act(A::Library), p, cx)
                            .when(self.battle.browser == Browser::Builtin, |s| {
                                s.bg(rgb(p.soft)).text_color(rgb(p.accent))
                            })
                            .child(icon(I::BookOpen, 15.)),
                    )
                    .child(
                        button("battle-files", "选择文件…", act(A::Files), p, cx)
                            .child(icon(I::FolderOpen, 15.)),
                    ),
            )
            .child(
                row()
                    .gap_2()
                    .child(
                        div()
                            .flex_1()
                            .min_w_0()
                            .child(input)
                            // GPUI's single-line paste normally strips newlines. Preserve
                            // the original clipboard so a batch never becomes one number.
                            .capture_action(cx.listener(|ui, _: &Paste, w, cx| {
                                cx.stop_propagation();
                                ui.dispatch(act(A::Paste), w, cx);
                            }))
                            .capture_action(cx.listener(|ui, _: &Enter, w, cx| {
                                cx.stop_propagation();
                                ui.dispatch(act(A::Submit), w, cx);
                            }))
                            .capture_action(cx.listener(|ui, _: &Escape, w, cx| {
                                cx.stop_propagation();
                                ui.dispatch(act(A::Cancel), w, cx);
                            })),
                    )
                    .child(
                        button("battle-paste", "粘贴", act(A::Paste), p, cx)
                            .child(icon(I::Copy, 14.)),
                    )
                    .child(if self.battle.loading.is_some() {
                        button("battle-cancel", "取消载入", act(A::Cancel), p, cx)
                            .text_color(rgb(p.danger))
                    } else {
                        primary(
                            "battle-submit",
                            if multi {
                                "添加到列表"
                            } else {
                                "载入作业"
                            },
                            act(A::Submit),
                            p,
                            cx,
                        )
                    })
                    .when(entering && self.battle.loading.is_none(), |s| {
                        s.child(glyph("battle-clear-input", I::Close, act(A::Cancel), p, cx))
                    }),
            );
        if let Some(err) = &self.battle.error {
            body = body.child(
                row()
                    .gap_2()
                    .child(icon(I::TriangleAlert, 15.).text_color(rgb(p.danger)))
                    .child(
                        txt(err.clone(), 12.5, p.danger)
                            .flex_1()
                            .min_w_0()
                            .truncate(),
                    )
                    .child(small("battle-dismiss", "保留原作业", A::Cancel, p, cx)),
            );
        } else if let Some(progress) = &self.battle.loading {
            body = body.child(label(progress.label(), p));
        } else if !self.battle.note.is_empty() {
            body = body.child(
                label(self.battle.note.clone(), p)
                    .w_full()
                    .truncate()
                    .text_color(rgb(p.accent)),
            );
        }
        body
    }

    fn builtin_picker(&mut self, w: &mut Window, cx: &mut Context<Self>) -> Div {
        self.load_library(cx);
        let p = self.palette;
        let focus = !self.inputs.contains_key(SEARCH)
            && self.confirm.is_none()
            && self.profile_draft.is_none();
        let search = self
            .input(SEARCH, "", "关卡、干员或导能元件", false, w, cx)
            .prefix(icon(I::Search, 14.).text_color(rgb(p.muted)))
            .cleanable(true);
        if focus {
            self.inputs[SEARCH].0.read(cx).focus_handle(cx).focus(w);
        }
        let query = self.text_value(SEARCH, cx).to_lowercase();
        let mut outer = panel(p)
            .min_w_0()
            .flex_1()
            .h_full()
            .p_3()
            .gap_2p5()
            .child(
                row()
                    .gap_2()
                    .child(strong("内置作业", 15., p.ink).flex_1())
                    .child(label("往期", p))
                    .child(toggle("battle-old", self.battle.old, act(A::Old), cx))
                    .child(glyph("library-close", I::Close, act(A::Library), p, cx)),
            )
            .child(div().flex_none().child(search).capture_action(cx.listener(
                |ui, _: &Escape, w, cx| {
                    cx.stop_propagation();
                    ui.dispatch(act(A::Library), w, cx);
                },
            )));
        let Some((_, files)) = &self.battle.builtins else {
            return outer.child(label("正在读取当前核心和资源…", p));
        };
        let list_id = SharedString::from(format!("battle-library-{}-{query}", self.battle.old));
        let scroll = w
            .use_keyed_state(list_id.clone(), cx, |_, _| ScrollHandle::new())
            .read(cx)
            .clone();
        let mut list = col()
            .id(list_id)
            .track_scroll(&scroll)
            .overflow_y_scroll()
            .flex_1()
            .min_h_0()
            .gap_1p5()
            .pr_1();
        let mut last = None;
        let mut count = 0;
        let mut sss = 0;
        for (i, file) in files
            .iter()
            .enumerate()
            .filter(|(_, f)| (!f.old || self.battle.old) && f.search.contains(&query))
        {
            let row = &file.entry;
            let group = (file.old, row.stage.as_str());
            if last != Some(group) {
                list = list.child(
                    strong(
                        format!("{}{}", if file.old { "往期 · " } else { "" }, row.stage),
                        12.5,
                        p.accent,
                    )
                    .flex_none()
                    .pt_1(),
                );
                last = Some(group);
            }
            count += 1;
            sss += usize::from(row.kind == Kind::Sss);
            list = list.child(
                button(
                    format!("builtin-{i}"),
                    "",
                    act(A::Pick(row.filename.clone())),
                    p,
                    cx,
                )
                .gap_1()
                .justify_start()
                .h_auto()
                .min_h(px(35.))
                .py_2()
                .px_2p5()
                .child(
                    txt(row.title.clone(), 12.5, p.ink)
                        .line_height(px(18.))
                        .flex_1()
                        .min_w_0(),
                )
                .child(icon(I::ChevronRight, 14.).text_color(rgb(p.muted))),
            );
        }
        if count == 0 {
            list = list.child(label(
                if files.is_empty() {
                    "当前运行库没有内置作业，请先安装或同步资源。"
                } else {
                    "没有匹配项，可尝试其他关键词或显示往期作业。"
                },
                p,
            ));
        }
        outer = outer.child(label(
            format!("共 {count} 份，含 {sss} 份保全 · 选择后载入单份"),
            p,
        ));
        outer.child(
            col()
                .relative()
                .flex_1()
                .min_h_0()
                .child(list)
                .vertical_scrollbar(&scroll),
        )
    }

    fn battle_list(&self, cx: &Context<Self>) -> Div {
        let p = self.palette;
        let rows = &self.profile().copilot.items;
        let running = self.service.current_battle_row(self.profile());
        let total = rows.len();
        let checked = rows.iter().filter(|r| r.checked).count();
        let all = checked == total && total != 0;
        let mut panel = panel(p).flex_1().min_w_0().h_full().p_3().gap_2().child(
            row()
                .gap_2()
                .child(strong("作业列表", 15., p.ink))
                .child(pill(format!("{checked} / {total}"), p))
                .when_some(running, |s, i| {
                    s.child(strong(format!("执行第 {} 项", i + 1), 12., p.accent))
                })
                .child(div().flex_1())
                .when(total != 0, |s| {
                    s.child(small(
                        "battle-all",
                        if all { "全不选" } else { "全选" },
                        A::All(!all),
                        p,
                        cx,
                    ))
                }),
        );
        if rows.is_empty() {
            return panel.child(self.battle_empty(true, cx));
        }
        let mut list = col()
            .id("battle-rows")
            .flex_1()
            .min_h_0()
            .overflow_y_scroll()
            .track_scroll(&self.battle.list_scroll)
            .gap_1p5()
            .pr_1();
        let sort = self.sort_list(Some(LIST), total);
        for (pos, i) in sort.positions() {
            let r = &rows[i];
            let selected = i == self.battle.selected;
            let name = if r.nav_name_override.is_empty() {
                &r.stage
            } else {
                &r.nav_name_override
            };
            let check = button(format!("b-check-{i}"), "", act(A::Check(i)), p, cx)
                .size(px(19.))
                .px_0()
                .gap_0()
                .border_1()
                .rounded(px(5.))
                .bg(rgb(p.card))
                .border_color(rgb(if r.checked { p.solid } else { p.muted }))
                .when(r.checked, |s| {
                    s.bg(rgb(p.solid))
                        .child(icon(I::Check, 14.).text_color(rgb(0xffffff)))
                });
            let main = row()
                .gap_1p5()
                .when(Some(i) == running, |s| s.child(strong("▶", 13., p.accent)))
                .when(Some(i) != running, |s| {
                    s.child(icon(I::Menu, 13.).text_color(rgb(p.muted)))
                })
                .child(check)
                .child(txt(format!("{:02}", pos + 1), 11., p.muted))
                .child(
                    strong(name.clone(), 13.5, if r.checked { p.ink } else { p.muted })
                        .flex_1()
                        .min_w_0()
                        .truncate(),
                )
                .when(r.needs_download(), |s| s.child(pill("待下载", p)))
                .when(!r.needs_download() && r.kind == Kind::Normal, |s| {
                    s.child(
                        small(
                            format!("b-raid-{i}"),
                            if r.is_raid { "突袭" } else { "普通" },
                            A::Raid(i),
                            p,
                            cx,
                        )
                        .text_color(rgb(if r.is_raid { p.danger } else { p.accent }))
                        .bg(rgb(p.card)),
                    )
                })
                .when(!r.needs_download() && r.kind == Kind::Paradox, |s| {
                    s.child(pill("悖论", p))
                })
                .when(r.kind == Kind::Sss, |s| s.child(pill("保全", p)))
                .when(i > 0, |s| {
                    s.child(
                        glyph(
                            format!("b-up-{i}"),
                            I::ArrowUp,
                            act(A::Move(i, i - 1)),
                            p,
                            cx,
                        )
                        .size(px(21.)),
                    )
                })
                .when(i + 1 < total, |s| {
                    s.child(
                        glyph(
                            format!("b-down-{i}"),
                            I::ArrowDown,
                            act(A::Move(i, i + 1)),
                            p,
                            cx,
                        )
                        .size(px(21.)),
                    )
                })
                .child(remove_button(
                    format!("b-remove-{i}"),
                    act(A::Remove(i)),
                    p,
                    cx,
                ));
            let item = col()
                .gap_1()
                .px_2()
                .py_1p5()
                .rounded_lg()
                .border_1()
                .cursor_pointer()
                .bg(rgb(if selected { p.soft } else { p.tint }))
                .border_color(rgb(if selected { p.accent } else { p.tint }))
                .child(main)
                .child(txt(r.title.clone(), 12., p.muted).pl_5().truncate());
            let card = sort
                .grip(item, i, name, cx)
                .on_click(cx.listener(move |ui, _, w, cx| ui.dispatch(act(A::Select(i)), w, cx)));
            list = list.child(sort.slot(i, card));
        }
        panel = panel.child(
            col()
                .relative()
                .flex_1()
                .min_h_0()
                .child(list)
                .vertical_scrollbar(&self.battle.list_scroll),
        );
        panel.child(
            row()
                .gap_2()
                .flex_wrap()
                .when(rows.iter().any(|r| r.needs_download()), |s| {
                    s.child(
                        small("b-restore", "补齐作业", A::Restore, p, cx)
                            .bg(rgb(p.soft))
                            .text_color(rgb(p.accent)),
                    )
                })
                .child(small("b-clear-done", "移除未勾选", A::Clear(true), p, cx))
                .child(
                    small("b-clear-all", "清空列表", A::Clear(false), p, cx)
                        .text_color(rgb(p.danger)),
                ),
        )
    }

    fn battle_empty(&self, multi: bool, cx: &Context<Self>) -> Div {
        let p = self.palette;
        let mut body = col()
            .gap_3()
            .flex_1()
            .justify_center()
            .items_center()
            .px_3()
            .child(
                row()
                    .size(px(45.))
                    .justify_center()
                    .rounded(px(13.))
                    .bg(rgb(p.soft))
                    .child(icon(I::BookOpen, 24.).text_color(rgb(p.accent))),
            )
            .child(strong(
                if multi {
                    "添加作业或作业集"
                } else {
                    "从作业站复制代码"
                },
                16.,
                p.ink,
            ))
            .child(
                label(
                    if multi {
                        "支持 prts://s123，也可以一次粘贴多个作业码，按行或逗号分隔。"
                    } else {
                        "粘贴 prts://123、maa://123 或数字编号。也可将本地 JSON 拖到这里。"
                    },
                    p,
                )
                .max_w(px(320.))
                .text_center(),
            );
        if multi && self.profile().copilot.single.is_some() {
            body = body.child(button(
                "add-current-single",
                "添加上次的单份作业",
                act(A::Append(false)),
                p,
                cx,
            ));
        } else {
            body = body.child(
                button("empty-sss", "查看内置保全作业", act(A::Library), p, cx)
                    .text_color(rgb(p.accent)),
            );
        }
        body
    }

    fn preview_body(&mut self, w: &mut Window, cx: &mut Context<Self>) -> Div {
        let p = self.palette;
        let book = &self.profile().copilot;
        let multi = book.multi;
        let Some(row_data) = book.selected(self.battle.selected) else {
            return self.battle_empty(multi, cx);
        };
        let pending = row_data.needs_download();
        let saved = row_data.filename.starts_with("local://") && row_data.site_id().is_some();
        let nav = (multi && row_data.kind == Kind::Normal && !pending)
            .then(|| (row_data.nav_name_override.clone(), row_data.stage.clone()));
        let category = match (row_data.kind, multi, row_data.is_raid) {
            (Kind::Normal, true, true) => "突袭",
            (Kind::Normal, true, false) => "普通",
            (kind, _, _) => kind.label(),
        };
        let mut body = col().flex_none().gap_3().min_w_0();
        let online = row_data.site_id();
        if let Some((name, placeholder)) = nav {
            let input = self.input(
                "battle-nav",
                &name,
                &format!("自动 · {placeholder}"),
                false,
                w,
                cx,
            );
            body = body.child(
                row()
                    .gap_2()
                    .child(label("导航关卡", p))
                    .child(div().flex_1().min_w_0().child(input)),
            );
        }
        let Some(request) = self.battle.preview.as_ref() else {
            return body;
        };
        let Some(result) = &request.result else {
            return body.child(label("正在读取作业预览…", p));
        };
        let mut links = row().gap_1p5().flex_wrap().flex_none();
        if let Some(id) = online {
            links = links
                .child(small("battle-web", format!("#{id} ↗"), A::Web, p, cx))
                .child(small("battle-copy", "复制作业码", A::Copy, p, cx))
                .child(small(
                    "battle-refresh",
                    if pending {
                        "载入这份"
                    } else {
                        "重新下载"
                    },
                    A::Refresh,
                    p,
                    cx,
                ));
        }
        if pending {
            return body
                .child(strong("等待载入作业", 14., p.ink))
                .child(label(
                    "Windows 配置中只有编号。可单独载入这份，或在列表下方点「补齐作业」一起载入。",
                    p,
                ))
                .child(links);
        }
        if saved {
            body = body.child(label(
                "正在使用 Windows 文件副本。重新下载后会改用作业站版本。",
                p,
            ));
        }
        let preview = match result {
            Ok(v) => v,
            Err(e) => {
                return body
                    .child(txt(format!("无法预览 · {e:#}"), 12.5, p.danger))
                    .child(links);
            }
        };
        let entry = &preview.entry;
        body = body
            .child(
                row()
                    .gap_2()
                    .flex_wrap()
                    .child(pill(category, p))
                    .child(strong(entry.stage.clone(), 16., p.ink).min_w_0().truncate())
                    .child(label(format!("{} 步", preview.actions), p)),
            )
            .child(strong(entry.title.clone(), 15., p.ink).line_height(px(21.)));
        if request.source.starts_with("builtin://") {
            links = links.child(pill("内置作业", p));
        }
        links = links.child(small("battle-map", "地图 ↗", A::Map, p, cx));
        if preview.video.is_some() {
            links = links.child(small("battle-video", "参考视频 ↗", A::Video, p, cx));
        }
        body = body.child(links);
        for s in &preview.warnings {
            body = body.child(txt(s.clone(), 12.5, p.danger).line_height(px(18.)));
        }
        if multi {
            body = body.child(
                row()
                    .gap_2()
                    .flex_wrap()
                    .child(small(
                        "battle-as-single",
                        "作为单个作业打开",
                        A::AsSingle,
                        p,
                        cx,
                    ))
                    .child(small("battle-only", "仅勾选这份", A::Only, p, cx)),
            );
        } else {
            body = body.child(
                row()
                    .gap_2()
                    .flex_wrap()
                    .child(small(
                        "battle-append",
                        if entry.kind == Kind::Normal {
                            "添加普通到列表"
                        } else {
                            "添加到列表"
                        },
                        A::Append(false),
                        p,
                        cx,
                    ))
                    .when(entry.kind == Kind::Normal, |r| {
                        r.child(small(
                            "battle-append-raid",
                            "添加突袭到列表",
                            A::Append(true),
                            p,
                            cx,
                        ))
                    }),
            );
        }
        if !preview.info.is_empty() {
            let mut info = col().flex_none().rounded_lg().p_3().gap_2().bg(rgb(p.tint));
            for (key, value) in &preview.info {
                info = info.child(
                    div()
                        .flex()
                        .flex_row()
                        .gap_2()
                        .flex_none()
                        .child(label(*key, p).w(px(101.)))
                        .child(
                            txt(value.clone(), 12.5, p.ink)
                                .line_height(px(19.))
                                .flex_1()
                                .min_w_0(),
                        ),
                );
            }
            body = body.child(info);
        }
        if !preview.operators.is_empty() {
            body = body.child(strong(
                format!("编队要求  ·  {} 个位置", preview.operators.len()),
                13.5,
                p.ink,
            ));
            let mut group = col().gap_2().flex_none();
            for (name, skill) in &preview.operators {
                group = group.child(
                    div()
                        .flex()
                        .flex_row()
                        .gap_2()
                        .flex_none()
                        .child(
                            strong(name.clone(), 12.5, p.ink)
                                .w(px(110.))
                                .line_height(px(19.)),
                        )
                        .child(
                            txt(skill.clone(), 12.5, p.muted)
                                .line_height(px(19.))
                                .flex_1()
                                .min_w_0(),
                        ),
                );
            }
            body = body.child(group);
        }
        if !preview.corrections.is_empty() {
            let mut notes = col()
                .flex_none()
                .gap_1()
                .rounded_lg()
                .p_2p5()
                .bg(rgb(p.tint))
                .child(strong(
                    format!("已兼容调整 {} 处", preview.corrections.len()),
                    12.5,
                    p.ink,
                ));
            for note in preview.corrections.iter().take(16) {
                notes = notes.child(label(note.clone(), p));
            }
            if preview.corrections.len() > 16 {
                notes = notes.child(label("仅显示前 16 处调整", p));
            }
            body = body.child(notes);
        }
        if multi || self.battle.browser != Browser::Closed {
            body = with_instructions(body, preview, p);
        }
        if let Some(id) = online.filter(|_| !saved) {
            body = body.child(divider(p));
            if self.battle.rated.contains(&id) {
                body = body.child(label("已提交评价", p));
            } else if self.battle.rating == Some(id) {
                body = body.child(label("正在提交评价…", p));
            } else {
                body = body.child(
                    row()
                        .gap_2()
                        .child(label("评价这份作业", p).flex_1())
                        .child(
                            small("battle-like", "赞", A::Rate(id, true), p, cx)
                                .child(icon(I::ThumbsUp, 14.)),
                        )
                        .child(
                            small("battle-dislike", "踩", A::Rate(id, false), p, cx)
                                .child(icon(I::ThumbsDown, 14.)),
                        ),
                );
            }
        }
        body
    }

    fn battle_information(
        &mut self,
        preview: bool,
        tabs: bool,
        w: &mut Window,
        cx: &mut Context<Self>,
    ) -> Div {
        let p = self.palette;
        let mut pane = panel(p).flex_1().min_w_0().h_full().p_3p5().gap_3();
        if tabs {
            pane = pane.child(
                row()
                    .gap_1()
                    .rounded_lg()
                    .bg(rgb(p.tint))
                    .p_1()
                    .flex_none()
                    .child(tab("b-preview", "作业预览", preview, A::Inspect(false), p, cx).flex_1())
                    .child(
                        tab("b-options", "战斗设置", !preview, A::Inspect(true), p, cx).flex_1(),
                    ),
            );
        } else {
            pane = pane.child(strong(
                if preview {
                    "作业预览"
                } else {
                    "战斗设置"
                },
                15.,
                p.ink,
            ));
        }
        let (key, scroll) = if preview {
            ("b-details", self.battle.details_scroll.clone())
        } else {
            ("b-settings", self.inspector_scroll.clone())
        };
        let mut content = col()
            .id(key)
            .track_scroll(&scroll)
            .flex_1()
            .min_h_0()
            .pr_2()
            .overflow_y_scroll()
            .gap_3();
        if preview {
            content = content.child(self.preview_body(w, cx));
        } else {
            let book = &self.profile().copilot;
            let hint = book.kind().hint(book.multi);
            content = content.child(
                label(hint, p)
                    .p_2p5()
                    .rounded_lg()
                    .bg(rgb(p.soft))
                    .text_color(rgb(p.accent)),
            );
            if book.kind() == Kind::Sss {
                content = content.child(label(
                    "保全派驻不支持自动编队和借用助战。循环前请按作业说明完成准备。",
                    p,
                ));
            }
            content = content.child(self.battle_options(w, cx));
            if !tabs && let Some(view) = self.battle.preview() {
                content = with_instructions(content, view, p);
            }
        }
        pane.child(
            col()
                .relative()
                .flex_1()
                .min_h_0()
                .child(content)
                .vertical_scrollbar(&scroll),
        )
    }

    pub(in crate::ui) fn battle_page(&mut self, w: &mut Window, cx: &mut Context<Self>) -> Div {
        let p = self.palette;
        let book = &self.profile().copilot;
        let multi = book.multi;
        let kind = book.kind();
        let warning = book.selection_warning();
        let auto = multi && kind == Kind::Normal && book.options["formation"] != false;
        let current = book
            .selected(self.battle.selected)
            .map(|e| e.filename.clone());
        self.load_preview(current, cx);
        let mut main = col()
            .flex_1()
            .min_h_0()
            .gap_3()
            .on_drop(cx.listener(|ui, paths: &ExternalPaths, w, cx| {
                cx.stop_propagation();
                ui.battle_files(paths.paths(), w, cx);
            }))
            .child(self.battle_input(w, cx));
        let browse = self.battle.browser != Browser::Closed;
        let left = if self.battle.browser == Browser::Site {
            self.site_picker(w, cx)
        } else if browse {
            self.builtin_picker(w, cx)
        } else if multi {
            self.battle_list(cx)
        } else {
            self.battle_information(true, false, w, cx)
        };
        let right = if browse || multi {
            self.battle_information(!self.battle.options, true, w, cx)
        } else {
            self.battle_information(false, false, w, cx)
        };
        main = main.child(
            row()
                .items_start()
                .gap_3()
                .flex_1()
                .min_h_0()
                .child(left)
                .child(right),
        );
        if multi {
            let tip = if let Some(issue) = warning {
                issue
            } else if auto {
                "从同一区域的地图开始。自动编队将清空所选编队，战斗失败或未获三星时停止。"
            } else {
                kind.hint(true)
            };
            main = main.child(
                row()
                    .flex_none()
                    .w_full()
                    .gap_2()
                    .when(auto || warning.is_some(), |s| {
                        s.child(
                            icon(I::TriangleAlert, 15.).text_color(rgb(if warning.is_some() {
                                p.danger
                            } else {
                                p.accent
                            })),
                        )
                    })
                    .child(
                        label(tip, p)
                            .flex_1()
                            .min_w_0()
                            .when(warning.is_some(), |s| s.text_color(rgb(p.danger))),
                    ),
            );
        }
        main
    }
}
