use super::{Action as A, *};
use crate::copilot::search::{Filter, Page as SearchPage};
use gpui_component::{
    input::{Enter, Escape},
    scroll::ScrollableElement,
};

pub(super) const QUERY: &str = "aux-battle-query";

#[derive(Default)]
pub(super) struct Search {
    pub(super) filter: Filter,
    pub(super) query: String,
    pub(super) result: Option<Result<SearchPage>>,
    pub(super) loading: Option<Arc<()>>,
    scroll: ScrollHandle,
}

impl Desktop {
    pub(super) fn search_site(&mut self, page: u32, cx: &mut Context<Self>) -> Result<()> {
        ensure!(self.battle.browser == Browser::Site, "请打开作业站搜索");
        let query = self.text_value(QUERY, cx);
        ensure!(!query.trim().is_empty(), "请输入搜索内容");
        let site = &mut self.battle.site;
        let page = if query == site.query { page } else { 1 };
        let filter = site.filter;
        let token = Arc::new(());
        site.query = query.clone();
        site.result = None;
        site.loading = Some(token.clone());
        site.scroll = ScrollHandle::new();
        let maps = self.index.maps.clone();
        cx.spawn(async move |weak, cx| {
            let result = cx
                .background_executor()
                .spawn(async move { maps.search(filter, &query, page) })
                .await;
            let _ = weak.update(cx, |ui, cx| {
                let site = &mut ui.battle.site;
                if site
                    .loading
                    .as_ref()
                    .is_some_and(|request| Arc::ptr_eq(request, &token))
                {
                    site.loading = None;
                    site.result = Some(result);
                    cx.notify();
                }
            });
        })
        .detach();
        Ok(())
    }

    pub(super) fn site_picker(&mut self, w: &mut Window, cx: &mut Context<Self>) -> Div {
        use super::view::{label, small, tab};
        let p = self.palette;
        let filter = self.battle.site.filter;
        let initial = self.battle.site.query.clone();
        let focus = !self.inputs.contains_key(QUERY)
            && self.confirm.is_none()
            && self.profile_draft.is_none();
        let input = self
            .input(QUERY, &initial, filter.hint(), false, w, cx)
            .cleanable(true);
        if focus {
            self.inputs[QUERY].0.read(cx).focus_handle(cx).focus(w);
        }
        let mut filters = row().gap_1().flex_none().flex_wrap();
        for (i, item) in [
            Filter::Stage,
            Filter::Document,
            Filter::Operator,
            Filter::Set,
        ]
        .into_iter()
        .enumerate()
        {
            filters = filters.child(
                tab(
                    &format!("site-filter-{i}"),
                    item.title(),
                    item == filter,
                    A::Filter(item),
                    p,
                    cx,
                )
                .px_2(),
            );
        }
        let mut outer = panel(p)
            .h_full()
            .flex_1()
            .min_w_0()
            .p_3()
            .gap_2()
            .child(
                row()
                    .gap_2()
                    .child(strong("搜索作业站", 15., p.ink).flex_1())
                    .child(
                        button(
                            "site-link",
                            "在浏览器打开 ↗",
                            Act::Open(copilot::SITE),
                            p,
                            cx,
                        )
                        .text_size(px(12.))
                        .h(px(27.))
                        .px_2(),
                    )
                    .child(glyph("site-close", I::Close, act(A::Browse), p, cx)),
            )
            .child(filters.bg(rgb(p.tint)).rounded_lg().p_1())
            .child(
                row()
                    .gap_2()
                    .flex_none()
                    .child(
                        div()
                            .flex_1()
                            .min_w_0()
                            .child(input)
                            .capture_action(cx.listener(|ui, _: &Enter, w, cx| {
                                cx.stop_propagation();
                                ui.dispatch(act(A::Search(1)), w, cx);
                            }))
                            .capture_action(cx.listener(|ui, _: &Escape, w, cx| {
                                cx.stop_propagation();
                                ui.dispatch(act(A::Browse), w, cx);
                            })),
                    )
                    .child(primary("site-query", "搜索", act(A::Search(1)), p, cx)),
            );
        let site = &self.battle.site;
        if site.loading.is_some() {
            return outer.child(label("正在搜索公开作业…", p));
        }
        let page = match &site.result {
            None => {
                return outer.child(label(
                    "输入关键词并搜索。只向作业站提交查询条件，选择结果后载入作业。",
                    p,
                ));
            }
            Some(Err(e)) => return outer.child(txt(format!("{e:#}"), 12.5, p.danger)),
            Some(Ok(page)) => page,
        };
        if page.rows.is_empty() {
            return outer.child(label("没有找到可用作业，请换个关键词。", p));
        }
        let mut list = col()
            .id("site-results")
            .flex_1()
            .min_h_0()
            .track_scroll(&site.scroll)
            .overflow_y_scroll()
            .pr_1()
            .gap_1p5();
        for (i, item) in page.rows.iter().enumerate() {
            let action = A::Import(vec![item.code.clone()]);
            let item = button(format!("site-result-{i}"), "", act(action), p, cx)
                .justify_start()
                .h_auto()
                .min_h(px(54.))
                .gap_1()
                .py_2()
                .px_2p5()
                .child(
                    col()
                        .gap_1()
                        .flex_1()
                        .min_w_0()
                        .child(
                            txt(item.name.clone(), 12.5, p.ink)
                                .line_height(px(18.))
                                .line_clamp(2),
                        )
                        .child(txt(item.detail.clone(), 11.5, p.muted).truncate()),
                )
                .child(icon(I::ChevronRight, 14.).text_color(rgb(p.accent)));
            #[cfg(feature = "ui-smoke")]
            if i == 0 && model::background_test() {
                list = list.child(smoke::observe_row(
                    "battle-search",
                    col().flex_none().child(item),
                ));
                continue;
            }
            list = list.child(item);
        }
        outer = outer.child(
            col()
                .relative()
                .flex_1()
                .min_h_0()
                .child(list)
                .vertical_scrollbar(&site.scroll),
        );
        outer.child(
            row()
                .flex_none()
                .gap_1p5()
                .child(
                    label(format!("{} 条 · 第 {} 页", page.total, page.number), p)
                        .flex_1()
                        .truncate(),
                )
                .when(page.number > 1, |s| {
                    s.child(small(
                        "site-prev",
                        "上一页",
                        A::Search(page.number - 1),
                        p,
                        cx,
                    ))
                })
                .when(page.next, |s| {
                    s.child(small(
                        "site-next",
                        "下一页",
                        A::Search(page.number + 1),
                        p,
                        cx,
                    ))
                }),
        )
    }
}
