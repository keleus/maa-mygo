//! Task options live in a deferred layer. Only the fixed-size trigger participates
//! in inspector layout, even if the menu contains a filter or opens upwards.
use super::*;
use gpui_component::input::{Enter, Escape, MoveDown, MoveUp};
use gpui_component::scroll::ScrollableElement;
use serde_json::Value;
use std::{cell::Cell, rc::Rc};

#[derive(Default)]
pub(super) struct Dropdown {
    pub(super) open: Option<&'static str>,
    anchors: HashMap<&'static str, Rc<Cell<Bounds<Pixels>>>>,
    focus: Option<FocusHandle>,
    scroll: ScrollHandle,
    choices: Vec<Value>,
    cursor: Option<usize>,
    query: String,
    opening: bool,
}
pub(super) const PROFILES: &str = "active-profile";

fn choice(key: &'static str, value: Value) -> Act {
    if key == PROFILES {
        return Act::Profile(value.as_u64().unwrap_or(u64::MAX) as usize);
    }
    Act::Edit(Edit::Set(key, value))
}

impl Desktop {
    pub(super) fn close_dropdown(&mut self) {
        if let Some(k) = self.dropdown.open.take() {
            self.inputs.remove(&format!("aux-select-{k}"));
        }
        self.dropdown.focus = None;
    }
    pub(super) fn toggle_dropdown(&mut self, k: &'static str, w: &mut Window, cx: &App) {
        let was_open = self.dropdown.open == Some(k);
        self.close_dropdown();
        self.close_picker();
        if !was_open {
            self.dropdown.open = Some(k);
            let focus = cx.focus_handle();
            focus.focus(w);
            self.dropdown.focus = Some(focus);
            self.dropdown.scroll = ScrollHandle::new();
            self.dropdown.opening = true;
        }
    }
    fn menu_key(&mut self, key: &str, w: &mut Window, cx: &mut Context<Self>) {
        let menu = &mut self.dropdown;
        let Some(k) = menu.open else { return };
        let n = menu.choices.len();
        match key {
            "escape" => self.close_dropdown(),
            "enter" => {
                if let Some(value) = menu.cursor.and_then(|i| menu.choices.get(i)).cloned() {
                    self.dispatch(choice(k, value), w, cx);
                }
            }
            "down" | "up" if n > 0 => {
                let next = match key {
                    "up" => (menu.cursor.unwrap_or(0) + n - 1) % n,
                    _ => (menu.cursor.unwrap_or(n - 1) + 1) % n,
                };
                menu.cursor = Some(next);
                menu.scroll.scroll_to_item(next);
            }
            _ => return,
        }
        cx.notify();
    }
    pub(super) fn dropdown_field(
        &mut self,
        k: &'static str,
        caption: String,
        current: &Value,
        opts: Vec<(Value, String)>,
        w: &mut Window,
        cx: &mut Context<Self>,
    ) -> Div {
        let p = self.palette;
        let open = self.dropdown.open == Some(k);
        let anchor = self.dropdown.anchors.entry(k).or_default().clone();
        let bounds = anchor.get();
        let weak = cx.weak_entity();
        let measure = anchor.clone();
        let mut field = div()
            .w_full()
            .relative()
            .flex_none()
            .h(px(36.))
            .child(
                button(format!("{k}-expand"), "", Act::Expand(k), p, cx)
                    .w_full()
                    .justify_between()
                    .gap_0()
                    .border_1()
                    .border_color(rgb(if open { p.accent } else { p.line }))
                    .bg(rgb(p.card))
                    .h_full()
                    .child(txt(caption, 13., p.ink).truncate().min_w_0().flex_1())
                    .child(
                        icon(if open { I::ChevronUp } else { I::ChevronDown }, 16.)
                            .text_color(rgb(p.muted)),
                    ),
            )
            .child(
                canvas(
                    move |b, window, _| {
                        if measure.replace(b) != b && open {
                            window.on_next_frame(move |_, cx| {
                                let _ = weak.update(cx, |_, cx| cx.notify());
                            });
                        }
                    },
                    |_, _, _, _| {},
                )
                .absolute()
                .top_0()
                .left_0()
                .size_full(),
            );
        if !open {
            return field;
        }

        let searchable = opts.len() > 9 && !matches!(k, "series" | "difficulty");
        let id = format!("aux-select-{k}");
        let search = searchable.then(|| {
            self.input(&id, "", "输入关键词筛选", false, w, cx)
                .cleanable(true)
        });
        let query = self.text_value(&id, cx).trim().to_lowercase();
        let mut filtered = opts;
        filtered.retain(|(v, label)| {
            label.to_lowercase().contains(&query)
                || v.as_str()
                    .is_some_and(|s| s.to_lowercase().contains(&query))
        });
        let menu = &mut self.dropdown;
        let focus = menu.focus.as_ref().unwrap().clone();
        if menu.opening
            && let Some((input, _)) = self.inputs.get(&id)
        {
            let initial = input.read(cx).focus_handle(cx);
            w.on_next_frame(move |w, _| initial.focus(w));
        }
        if menu.opening || menu.query != query {
            menu.cursor = filtered
                .iter()
                .position(|(v, _)| v == current)
                .or_else(|| (!filtered.is_empty()).then_some(0));
            menu.scroll.set_offset(Point::default());
            if let Some(i) = menu.cursor {
                menu.scroll.scroll_to_item(i);
            }
        }
        menu.query = query;
        menu.opening = false;
        menu.choices = filtered.iter().map(|(v, _)| v.clone()).collect();
        let above = bounds.top();
        let below = w.viewport_size().height - bounds.bottom();
        let wanted = px((filtered.len().clamp(1, 7) * 32) as f32);
        let extra = px(if searchable { 66. } else { 26. });
        let flip = below < wanted + extra && above > below;
        let height = wanted.min(((if flip { above } else { below }) - extra).max(px(32.)));
        let width = bounds
            .size
            .width
            .max(px(180.))
            .min(w.viewport_size().width - px(16.));
        let mut list = col()
            .id(SharedString::from(format!("options-{k}")))
            .track_scroll(&menu.scroll)
            .overflow_y_scroll()
            .h(height)
            .flex_none();
        if filtered.is_empty() {
            list = list.child(txt("未找到匹配项", 12., p.muted).p_2());
        }
        for (i, (v, label)) in filtered.into_iter().enumerate() {
            let active = v == *current;
            let highlight = menu.cursor == Some(i);
            list = list.child(
                row()
                    .id(("option", i))
                    .cursor_pointer()
                    .flex_none()
                    .h(px(32.))
                    .rounded_md()
                    .gap_2()
                    .px_2()
                    .when(highlight, |s| s.bg(rgb(p.soft)))
                    .hover(move |s| s.bg(rgb(p.tint)))
                    .child(
                        txt(
                            label,
                            13.,
                            if active || highlight { p.accent } else { p.ink },
                        )
                        .truncate()
                        .flex_1()
                        .min_w_0(),
                    )
                    .when(active, |s| {
                        s.child(icon(I::Check, 15.).text_color(rgb(p.accent)))
                    })
                    .on_click(cx.listener(move |this, _, w, cx| {
                        cx.stop_propagation();
                        this.dispatch(choice(k, v.clone()), w, cx);
                    })),
            );
        }
        let popup = col()
            .id("task-options-popover")
            .occlude()
            .track_focus(&focus)
            .w(width)
            .p_1()
            .rounded_lg()
            .bg(rgb(p.card))
            .shadow_lg()
            .border_1()
            .border_color(rgb(p.line))
            .when_some(search, |s, input| s.child(div().pb_1p5().child(input)))
            .child(
                col()
                    .relative()
                    .child(list)
                    .vertical_scrollbar(&menu.scroll),
            )
            .capture_key_down(cx.listener(move |this, e: &KeyDownEvent, w, cx| {
                if !searchable
                    && matches!(e.keystroke.key.as_str(), "up" | "down" | "enter" | "escape")
                {
                    cx.stop_propagation();
                    this.menu_key(&e.keystroke.key, w, cx);
                }
            }))
            .capture_action(cx.listener(|this, _: &Escape, w, cx| {
                cx.stop_propagation();
                this.menu_key("escape", w, cx);
            }))
            .capture_action(cx.listener(|this, _: &Enter, w, cx| {
                cx.stop_propagation();
                this.menu_key("enter", w, cx);
            }))
            .capture_action(cx.listener(|this, _: &MoveUp, w, cx| {
                cx.stop_propagation();
                this.menu_key("up", w, cx);
            }))
            .capture_action(cx.listener(|this, _: &MoveDown, w, cx| {
                cx.stop_propagation();
                this.menu_key("down", w, cx);
            }))
            .on_mouse_down_out(cx.listener(move |this, ev: &MouseDownEvent, _, cx| {
                if this.dropdown.open == Some(k) && !anchor.get().contains(&ev.position) {
                    this.close_dropdown();
                    cx.notify();
                }
            }));
        field = field.child(
            deferred(
                anchored()
                    .anchor(if flip {
                        Corner::BottomLeft
                    } else {
                        Corner::TopLeft
                    })
                    .position(point(
                        bounds.left(),
                        if flip {
                            bounds.top() - px(5.)
                        } else {
                            bounds.bottom() + px(5.)
                        },
                    ))
                    .snap_to_window_with_margin(px(8.))
                    .child(popup),
            )
            .with_priority(3),
        );
        field
    }
}
