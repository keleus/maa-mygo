//! Choose a task without leaving the queue or starting a recognition job.
use super::*;
use gpui_component::{
    input::{Enter, Escape},
    scroll::ScrollableElement,
};

const GROUPS: &[(&str, &[&str])] = &[
    (
        "日常与基建",
        &[
            "StartUp",
            "Fight",
            "Recruit",
            "Infrast",
            "Mall",
            "Award",
            "SwitchTheme",
            "CloseDown",
            "Stock",
            "UserDataUpdate",
            "OperProgress",
        ],
    ),
    (
        "作战与活动",
        &[
            "Roguelike",
            "Copilot",
            "SSSCopilot",
            "ParadoxCopilot",
            "Reclamation",
            "StrongholdProtocol",
        ],
    ),
    (
        "识别与工具",
        &[
            "Depot",
            "OperBox",
            "VideoRecognition",
            "Custom",
            "SingleStep",
        ],
    ),
];
const TEMPLATES: &[(&str, &str)] = &[
    ("公招标签识别", "标签识别"),
    ("活动商店", "SS@Store@Begin"),
    ("绿票商店", "GreenTicket@Store@Begin"),
    ("黄票商店", "YellowTicket@Store@Begin"),
    ("生息商店", "RA@Store@Begin"),
    ("自动提升潜能", "MiniGame@AutoRaisePotential@Begin"),
    ("材料合成", "MiniGame@MaterialSynthesis@Begin"),
];

struct Entry {
    title: &'static str,
    hint: &'static str,
    action: Act,
}

fn matches(query: &str, values: &[&str]) -> bool {
    values.iter().any(|v| v.to_lowercase().contains(query))
}

fn groups(query: &str) -> Vec<(&'static str, Vec<Entry>)> {
    let mut groups = Vec::new();
    for &(group, keys) in GROUPS {
        let mut entries = Vec::new();
        for &key in keys {
            let spec = catalog::spec(key).expect("known task");
            if matches(query, &[key, spec.title, spec.hint]) {
                entries.push(Entry {
                    title: spec.title,
                    hint: spec.hint,
                    action: Act::Add(key),
                });
            }
        }
        if !entries.is_empty() {
            groups.push((group, entries));
        }
    }
    let templates = TEMPLATES
        .iter()
        .filter(|(label, key)| matches(query, &[label, key, "快捷模板"]))
        .map(|&(title, key)| Entry {
            title,
            hint: "",
            action: Act::Quick(key),
        })
        .collect::<Vec<_>>();
    if !templates.is_empty() {
        groups.push(("快捷模板", templates));
    }
    groups
}

impl Desktop {
    pub(super) fn task_chooser(&mut self, w: &mut Window, cx: &mut Context<Self>) -> Div {
        let p = self.palette;
        let key = "aux-task-search";
        let opening = self.profile_draft.is_none() && !self.inputs.contains_key(key);
        let search = self
            .input(key, "", "搜索任务名称或类型", false, w, cx)
            .prefix(icon(I::Search, 15.).text_color(rgb(p.muted)))
            .cleanable(true);
        if opening {
            let ui = cx.weak_entity();
            w.on_next_frame(move |w, cx| {
                let _ = ui.update(cx, |ui, cx| {
                    if ui.page == Queue
                        && ui.profile_draft.is_none()
                        && let Some((input, _)) = ui.inputs.get(key)
                    {
                        input.update(cx, |s, cx| s.focus(w, cx));
                    }
                });
            });
        }
        let query = self.text_value(key, cx).to_lowercase();
        let groups = groups(&query);
        let tile_height = dashboard::card_height(w);
        let total = groups
            .iter()
            .map(|(_, entries)| entries.len())
            .sum::<usize>();
        let scroll = w
            .use_keyed_state(
                SharedString::from(format!("task-choices-{query}")),
                cx,
                |_, _| ScrollHandle::new(),
            )
            .read(cx)
            .clone();
        let mut results = col()
            .id("task-choices")
            .track_scroll(&scroll)
            .overflow_y_scroll()
            .flex_1()
            .min_h_0()
            .gap_4()
            .px_4()
            .pb_4();
        let mut hits = groups.iter().flat_map(|(_, entries)| entries);
        let single = hits
            .next()
            .filter(|_| hits.next().is_none())
            .map(|e| e.action.clone());
        if groups.is_empty() {
            results = results.child(txt("没有匹配的任务，试试其他关键词。", 13., p.muted).py_4());
        }
        for (group, entries) in groups {
            let mut block = col()
                .flex_none()
                .gap_2()
                .child(strong(group, 13., p.ink).line_height(px(20.)));
            if group == "快捷模板" {
                block = block.child(txt(
                    "购买或养成会消耗游戏内资源，运行前请核对。",
                    12.,
                    p.muted,
                ));
            }
            for pair in entries.chunks(2) {
                let mut line = row().w_full().flex_none().gap_2();
                for entry in pair {
                    let action = entry.action.clone();
                    let tile = row()
                        .id(SharedString::from(format!("choose-{}", entry.title)))
                        .w_full()
                        .h(if entry.hint.is_empty() {
                            px(38.)
                        } else {
                            tile_height
                        })
                        .rounded(px(9.))
                        .border_1()
                        .border_color(rgb(p.line))
                        .cursor_pointer()
                        .px_2p5()
                        .gap_1()
                        .hover(move |s| s.bg(rgb(p.soft)).border_color(rgb(p.accent)))
                        .active(move |s| s.bg(rgb(p.tint)))
                        .child(
                            col()
                                .flex_1()
                                .min_w_0()
                                .gap_0p5()
                                .child(strong(entry.title, 13.5, p.ink).truncate())
                                .when(!entry.hint.is_empty(), |s| {
                                    s.child(txt(entry.hint, 11.5, p.muted).truncate())
                                }),
                        )
                        .child(icon(I::Plus, 16.).text_color(rgb(p.accent)))
                        .on_click(cx.listener(move |this, _, w, cx| {
                            this.dispatch(action.clone(), w, cx);
                        }));
                    // Padding and borders stay inside equal, zero-basis columns.
                    let column = div().flex_1().min_w_0().child(tile);
                    #[cfg(feature = "ui-smoke")]
                    let column = if let Act::Add(key) = entry.action {
                        column.on_children_prepainted(move |boxes, _, _| {
                            TILES.with_borrow_mut(|tiles| tiles.insert(key, boxes[0]));
                        })
                    } else {
                        column
                    };
                    line = line.child(column);
                }
                if pair.len() == 1 {
                    line = line.child(div().flex_1().min_w_0());
                }
                block = block.child(line);
            }
            results = results.child(block);
        }
        panel(p)
            .flex_1()
            .min_w_0()
            .h_full()
            .capture_action(cx.listener(|this, _: &Escape, w, cx| {
                cx.stop_propagation();
                if this.profile().tasks.is_empty() {
                    this.inputs.remove("aux-task-search");
                    cx.notify();
                } else {
                    this.dispatch(Act::ChooseTask, w, cx);
                }
            }))
            .capture_action(cx.listener(move |this, _: &Enter, w, cx| {
                cx.stop_propagation();
                if let Some(action) = &single {
                    this.dispatch(action.clone(), w, cx);
                }
            }))
            .child(
                row()
                    .h(px(56.))
                    .px_4()
                    .gap_2()
                    .flex_none()
                    .child(strong("添加任务", 16., p.ink))
                    .child(txt(format!("{total} 项"), 12.5, p.muted))
                    .child(div().flex_1())
                    .when(!self.profile().tasks.is_empty(), |r| {
                        r.child(button("cancel-add", "取消", Act::ChooseTask, p, cx))
                    }),
            )
            .child(divider(p))
            // First row holds the search and group heading. The following
            // rows line up with the queue, including at minimum window size.
            .child(
                div()
                    .flex_none()
                    .px_4()
                    .pt_3()
                    .pb(tile_height - px(44.))
                    .child(search),
            )
            .child(
                col()
                    .relative()
                    .flex_1()
                    .min_h_0()
                    .child(results)
                    .vertical_scrollbar(&scroll),
            )
            .child(divider(p))
            .child(
                row()
                    .h(px(52.))
                    .flex_none()
                    .px_4()
                    .gap_2()
                    .child(txt("添加后默认关闭，设置好参数再启用。", 12., p.muted).flex_1())
                    .child(
                        button(
                            "docs",
                            "集成文档 ↗",
                            Act::Open("https://docs.maa.plus/zh-cn/protocol/integration.html"),
                            p,
                            cx,
                        )
                        .text_size(px(12.))
                        .h(px(27.))
                        .px_2(),
                    ),
            )
    }
}

#[cfg(feature = "ui-smoke")]
thread_local! {
    static TILES: std::cell::RefCell<HashMap<&'static str, Bounds<Pixels>>> = Default::default();
}

#[cfg(feature = "ui-smoke")]
pub(super) fn tile(kind: &str) -> Result<Bounds<Pixels>> {
    TILES
        .with_borrow(|tiles| tiles.get(kind).copied())
        .with_context(|| format!("没有绘制 {kind} 卡片"))
}

#[cfg(test)]
mod tests {
    use super::{Act, TEMPLATES, catalog, groups};

    #[test]
    fn every_task_is_available_once_and_search_only_adds() {
        let actions = |q| {
            groups(q)
                .into_iter()
                .flat_map(|(_, entries)| entries)
                .map(|e| e.action)
                .collect::<Vec<_>>()
        };
        let all = actions("");
        assert_eq!(all.len(), catalog::SPECS.len() + TEMPLATES.len());
        for spec in catalog::SPECS.iter() {
            assert_eq!(all.iter().filter(|a| **a == Act::Add(spec.kind)).count(), 1);
        }
        assert_eq!(actions("infrast"), [Act::Add("Infrast")]);
        assert_eq!(actions("换班"), [Act::Add("Infrast")]);
        assert!(all.iter().all(|a| matches!(a, Act::Add(_) | Act::Quick(_))));
    }
}
