//! Visual reordering never changes a profile. Capture the original row geometry
//! once, project the insertion slot while dragging, and apply one edit on drop.
use super::*;
use std::{cell::RefCell, rc::Rc};

#[derive(Clone, Copy, PartialEq, Eq)]
struct Scope {
    profile: uuid::Uuid,
    list: Option<(usize, &'static str)>,
    len: usize,
}

#[derive(Clone)]
pub(super) struct Drag {
    scope: Scope,
    from: usize,
    title: String,
    palette: Palette,
}

struct Floating {
    drag: Drag,
    offset: Point<Pixels>,
}
impl Render for Floating {
    fn render(&mut self, _: &mut Window, _: &mut Context<Self>) -> impl IntoElement {
        let data = &self.drag;
        // GPUI positions a drag view relative to the original grab point.
        // Keep the label next to the pointer even when grabbed at the far right.
        div()
            .pl((self.offset.x + px(9.)).max(px(0.)))
            .pt((self.offset.y + px(9.)).max(px(0.)))
            .child(
                row()
                    .rounded_lg()
                    .px_3()
                    .py_2()
                    .gap_2()
                    .shadow_md()
                    .bg(rgb(data.palette.solid))
                    .child(icon(I::Menu, 14.).text_color(rgb(0xffffff)))
                    .child(
                        strong(data.title.clone(), 13., 0xffffff)
                            .max_w(px(220.))
                            .truncate(),
                    ),
            )
    }
}

pub(super) struct Preview {
    drag: Drag,
    original: Vec<Bounds<Pixels>>,
    scroll: ScrollHandle,
    start_offset: Pixels,
    target: Option<usize>,
}

fn destination(rows: &[Bounds<Pixels>], at: Point<Pixels>, queue: bool) -> Option<usize> {
    let first = rows.first()?;
    let last = rows.last()?;
    if at.x < first.left() - px(5.)
        || at.x > first.right() + px(5.)
        || at.y < first.top() - px(7.)
        || (!queue && at.y > last.bottom() + px(7.))
    {
        return None;
    }
    // Use the original boundary between neighbors, not the row under the
    // pointer after reflow. This also makes the gaps valid drop targets.
    Some(
        rows.windows(2)
            .take_while(|pair| at.y >= (pair[0].bottom() + pair[1].top()) / 2.)
            .count(),
    )
}

impl Preview {
    fn locate(&self, point: Point<Pixels>) -> Option<usize> {
        if !self.scroll.bounds().contains(&point) {
            return None;
        }
        let mut pos = point;
        pos.y += self.start_offset - self.scroll.offset().y;
        destination(&self.original, pos, self.drag.scope.list.is_none())
    }
    fn scroll_edge(&self, at: Point<Pixels>) -> bool {
        let viewport = self.scroll.bounds();
        if !viewport.contains(&at) || self.locate(at).is_none() {
            return false;
        }
        let up = (px(36.) - (at.y - viewport.top())).max(px(0.));
        let down = (px(36.) - (viewport.bottom() - at.y)).max(px(0.));
        let offset = self.scroll.offset();
        let next = (offset.y + (up - down) * 0.24).clamp(-self.scroll.max_offset().height, px(0.));
        if (next - offset.y).abs() < px(0.1) {
            return false;
        }
        self.scroll.set_offset(point(offset.x, next));
        true
    }
}

fn ordered_indices(len: usize, moving: Option<(usize, usize)>) -> Vec<usize> {
    let mut indices = (0..len).collect::<Vec<_>>();
    if let Some((from, to)) = moving
        && from < len
        && to < len
    {
        indices.remove(from);
        indices.insert(to, from);
    }
    indices
}

pub(super) struct SortList {
    scope: Scope,
    palette: Palette,
    scroll: ScrollHandle,
    bounds: Rc<RefCell<Vec<Bounds<Pixels>>>>,
    moving: Option<(usize, usize, Pixels)>,
}

impl SortList {
    pub(super) fn positions(&self) -> impl Iterator<Item = (usize, usize)> + use<> {
        ordered_indices(self.scope.len, self.moving.map(|(i, j, _)| (i, j)))
            .into_iter()
            .enumerate()
    }

    pub(super) fn handle(
        &self,
        element: Stateful<Div>,
        index: usize,
        title: &str,
        cx: &Context<Desktop>,
    ) -> Stateful<Div> {
        if self.scope.len < 2 {
            return element;
        }
        let drag = Drag {
            scope: self.scope,
            from: index,
            title: title.into(),
            palette: self.palette,
        };
        let weak = cx.weak_entity();
        let scroll = self.scroll.clone();
        let rows = self.bounds.clone();
        element
            .cursor(CursorStyle::OpenHand)
            .on_drag(drag, move |data, offset, w, cx| {
                let _ = weak.update(cx, |ui, cx| {
                    let mut preview = Preview {
                        drag: data.clone(),
                        original: rows.borrow().clone(),
                        start_offset: scroll.offset().y,
                        scroll: scroll.clone(),
                        target: None,
                    };
                    preview.target = preview.locate(w.mouse_position());
                    ui.close_dropdown();
                    ui.close_picker();
                    ui.dragging = Some(preview);
                    cx.notify();
                });
                cx.new(|_| Floating {
                    drag: data.clone(),
                    offset,
                })
            })
    }

    pub(super) fn grip(
        &self,
        head: Div,
        index: usize,
        label: &str,
        cx: &Context<Desktop>,
    ) -> Stateful<Div> {
        let key = self.scope.list.unwrap().1;
        self.handle(
            head.id(SharedString::from(format!("edit-row-{key}-{index}"))),
            index,
            label,
            cx,
        )
    }

    pub(super) fn slot(&self, index: usize, content: impl IntoElement) -> Div {
        let p = self.palette;
        let bounds = self.bounds.clone();
        #[cfg(feature = "ui-smoke")]
        let key = self.scope.list.map(|(_, k)| k).unwrap_or("");
        let container = div().relative().flex_none().w_full().child(
            canvas(
                move |b, _, _| {
                    bounds.borrow_mut()[index] = b;
                    #[cfg(feature = "ui-smoke")]
                    OBSERVED.with_borrow_mut(|r| {
                        r.insert((key, index), b);
                    });
                },
                |_, _, _, _| {},
            )
            .absolute()
            .top_0()
            .left_0()
            .size_full(),
        );
        if let Some((from, to, height)) = self.moving
            && index == from
        {
            return container.h(height).child(
                row()
                    .size_full()
                    .rounded_lg()
                    .border_1()
                    .border_color(rgb(p.accent))
                    .bg(rgb(p.soft))
                    .gap_2()
                    .px_3()
                    .child(div().h(px(2.)).flex_1().bg(rgb(p.accent)))
                    .child(strong(format!("放到第 {} 项", to + 1), 12., p.accent).flex_none())
                    .child(div().h(px(2.)).flex_1().bg(rgb(p.accent))),
            );
        }
        container.child(content)
    }
}

impl Desktop {
    pub(super) fn sort_list(&self, key: Option<&'static str>, len: usize) -> SortList {
        let scope = Scope {
            profile: self.profile().id,
            list: key.map(|k| (self.selected, k)),
            len,
        };
        let moving = self
            .dragging
            .as_ref()
            .filter(|m| m.drag.scope == scope)
            .and_then(|m| {
                Some((
                    m.drag.from,
                    m.target?,
                    m.original.get(m.drag.from)?.size.height,
                ))
            });
        SortList {
            scope,
            palette: self.palette,
            moving,
            scroll: if key.is_none() {
                self.queue_scroll.clone()
            } else {
                self.inspector_scroll.clone()
            },
            bounds: Rc::new(RefCell::new(vec![Bounds::default(); len])),
        }
    }

    pub(super) fn update_drag(&mut self, w: &mut Window, cx: &App) {
        if !cx.has_active_drag() {
            self.dragging = None;
            return;
        }
        if let Some(preview) = self.dragging.as_mut() {
            let point = w.mouse_position();
            if preview.scroll_edge(point) {
                w.request_animation_frame();
            }
            preview.target = preview.locate(point);
        }
    }
    pub(super) fn drop_item(&mut self, data: &Drag, w: &mut Window, cx: &mut Context<Self>) {
        let Some(preview) = self.dragging.take() else {
            return;
        };
        cx.notify();
        if self.page != Queue
            || self.profile().id != data.scope.profile
            || preview.drag.scope != data.scope
            || preview.drag.from != data.from
        {
            return;
        }
        let Some(to) = preview.locate(w.mouse_position()) else {
            return;
        };
        if to == data.from {
            return;
        }
        let action = match data.scope.list {
            Some((index, k))
                if self.selected == index
                    && self.task().is_some_and(|t| {
                        crate::editor::values(&t.params[k]).len() == data.scope.len
                    }) =>
            {
                Act::Edit(Edit::Move(k, data.from, to))
            }
            None if self.profile().tasks.len() == data.scope.len => Act::Reorder(data.from, to),
            _ => return,
        };
        self.dispatch(action, w, cx);
    }
}

#[cfg(test)]
mod tests {
    use super::{Bounds, destination, ordered_indices, point, px, size};

    #[test]
    fn preview_indices_are_original_ids_in_drop_order() {
        assert_eq!(ordered_indices(5, Some((1, 4))), [0, 2, 3, 4, 1]);
        assert_eq!(ordered_indices(4, Some((3, 0))), [3, 0, 1, 2]);
        assert_eq!(ordered_indices(2, None), [0, 1]);
        assert_eq!(ordered_indices(2, Some((2, 0))), [0, 1]);
    }
    #[test]
    fn different_heights_gaps_and_leaving_the_list() {
        let row = |y, h| Bounds::new(point(px(30.), px(y)), size(px(60.), px(h)));
        let rows = [row(50., 30.), row(86., 140.), row(232., 32.)];
        let at = |x, y| destination(&rows, point(px(x), px(y)), false);
        assert_eq!(at(50., 82.), Some(0));
        assert_eq!(at(50., 83.), Some(1));
        assert_eq!(at(80., 225.), Some(1));
        assert_eq!(at(80., 230.), Some(2));
        assert_eq!(at(19., 160.), None);
        assert_eq!(at(68., 290.), None);
        assert_eq!(destination(&rows, point(px(68.), px(290.)), true), Some(2));
    }
}

// The native test driver uses actual rendered positions, including scroll offset.
#[cfg(feature = "ui-smoke")]
thread_local! {
    static OBSERVED: RefCell<HashMap<(&'static str,usize),Bounds<Pixels>>> = RefCell::default();
}
#[cfg(feature = "ui-smoke")]
pub(super) fn observed(key: &str, index: usize) -> Option<Bounds<Pixels>> {
    OBSERVED.with_borrow(|r| r.get(&(key, index)).copied())
}
