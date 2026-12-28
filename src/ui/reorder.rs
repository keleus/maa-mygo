//! Visual reordering never changes a profile. Capture the original row geometry
//! once, project the insertion slot while dragging, and apply one edit on drop.
use super::*;
use std::{cell::RefCell, rc::Rc, time::Instant};

#[derive(Clone, Copy, PartialEq, Eq)]
struct Scope {
    page: Page,
    profile: uuid::Uuid,
    list: Option<(usize, &'static str)>,
    len: usize,
}

impl Scope {
    fn timers(self) -> bool {
        self.page == Timers && matches!(self.list, Some((_, timers::LIST)))
    }

    fn full_card(self) -> bool {
        self.list.is_none() || self.timers()
    }
}

#[derive(Clone)]
pub(super) struct Drag {
    scope: Scope,
    from: usize,
    title: String,
    palette: Palette,
}

enum Card {
    Task(Task),
    Timer(timers::Card),
}

struct Floating {
    drag: Drag,
    offset: Point<Pixels>,
    card: Option<(Card, Size<Pixels>, Point<Pixels>)>,
}
impl Render for Floating {
    fn render(&mut self, _: &mut Window, _: &mut Context<Self>) -> impl IntoElement {
        let data = &self.drag;
        if let Some((content, size, delta)) = &self.card {
            // The GPUI drag origin is where the pointer crossed its drag
            // threshold. Keep the card pinned to the actual mouse-down point.
            let card = match content {
                Card::Task(task) => dashboard::task_card(task, true, size.height, data.palette)
                    .child(Switch::new(task.id).small().checked(task.enabled)),
                Card::Timer(timer) => timer.preview(data.palette, size.height),
            }
            .relative()
            .left(delta.x)
            .top(delta.y)
            .w(size.width)
            .font_family(".AppleSystemUIFont")
            .shadow_lg();
            // GPUI fixes a drag view's root at the cursor offset, so the
            // threshold correction must be applied to a child of that root.
            let wrapper = div().w(size.width).h(size.height).child(card);
            #[cfg(feature = "ui-smoke")]
            let wrapper = {
                let index = data.from;
                wrapper.on_children_prepainted(move |children, _, _| {
                    OBSERVED.with_borrow_mut(|r| {
                        r.insert(("visible-card", index), children[0]);
                    });
                })
            };
            return wrapper;
        }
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
    pub(super) focus: FocusHandle,
    drag: Drag,
    original: Vec<Bounds<Pixels>>,
    scroll: ScrollHandle,
    start_offset: Pixels,
    target: Option<usize>,
    slides: Vec<Slide>,
    center_offset: Pixels,
}

// Layout can change instantly, while the card inside each slot slides from
// its last visible position. Reversing mid-gesture starts from that position.
struct Slide {
    start: Pixels,
    end: Pixels,
    since: Instant,
}
impl Slide {
    fn new(y: Pixels, now: Instant) -> Self {
        Self {
            start: y,
            end: y,
            since: now,
        }
    }
    fn offset(&self, now: Instant) -> Pixels {
        let elapsed = now.duration_since(self.since).as_secs_f32();
        (self.start - self.end) * (1. - elapsed / 0.15).max(0.).powi(3)
    }
    fn move_to(&mut self, y: Pixels, now: Instant) {
        if y != self.end {
            self.start = self.end + self.offset(now);
            self.end = y;
            self.since = now;
        }
    }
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
    fn project(&mut self, at: Point<Pixels>, w: &mut Window) {
        let target = self.locate(at);
        let now = Instant::now();
        if self.target != target && !self.slides.is_empty() {
            let order = ordered_indices(self.slides.len(), target.map(|to| (self.drag.from, to)));
            for (slot, index) in order.into_iter().enumerate() {
                self.slides[index].move_to(self.original[slot].top(), now);
            }
        }
        self.target = target;
        if self.slides.iter().any(|s| s.offset(now).abs() > px(0.1)) {
            w.request_animation_frame();
        }
    }
    fn locate(&self, point: Point<Pixels>) -> Option<usize> {
        if !self.scroll.bounds().contains(&point) {
            return None;
        }
        let mut pos = point;
        pos.y += self.start_offset - self.scroll.offset().y;
        if self.drag.scope.timers() {
            // The pointer decides whether the drop is inside the list. A
            // grab near the top of the handle can put the card's center
            // below the final row while the pointer is still over that row.
            let top = self.original.first()?.top();
            let bottom = self.original.last()?.bottom();
            if pos.y < top - px(7.) || pos.y > bottom + px(7.) {
                return None;
            }
            pos.y = (pos.y + self.center_offset).clamp(top, bottom);
        } else {
            pos.y += self.center_offset;
        }
        let queue = self.drag.scope.list.is_none();
        if queue {
            pos.y = pos.y.max(self.original.first()?.top());
        }
        destination(&self.original, pos, queue)
    }
    fn scroll_edge(&self, at: Point<Pixels>) -> bool {
        let viewport = self.scroll.bounds();
        if !viewport.contains(&at) || self.locate(at).is_none() {
            return false;
        }
        let up = (px(36.) - (at.y - viewport.top())).max(px(0.));
        let down = (px(36.) - (viewport.bottom() - at.y)).max(px(0.));
        let offset = self.scroll.offset();
        let mut next =
            (offset.y + (up - down) * 0.24).clamp(-self.scroll.max_offset().height, px(0.));
        if self.drag.scope.timers() {
            // The page also contains a toolbar, overview and preferences.
            // Stop at the end of the timer rows, not the end of the page.
            let top = self.start_offset + viewport.top() - self.original[0].top();
            let bottom = self.start_offset + viewport.bottom()
                - self.original[self.original.len() - 1].bottom();
            next = next.clamp(bottom.min(offset.y), top.max(offset.y));
        }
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
    offsets: Vec<Pixels>,
}

impl SortList {
    pub(super) fn can_drag(&self) -> bool {
        self.scope.len > 1
    }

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
        if !self.can_drag() {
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
            .when(self.scope.full_card(), |el| {
                el.on_mouse_down(
                    MouseButton::Left,
                    cx.listener(|ui, e: &MouseDownEvent, _, _| ui.card_press = Some(e.position)),
                )
            })
            .on_drag(drag, move |data, offset, w, cx| {
                let card = weak
                    .update(cx, |ui, cx| {
                        let original = rows.borrow().clone();
                        let now = Instant::now();
                        let source = original[index];
                        let grab = ui
                            .card_press
                            .take()
                            .filter(|at| source.contains(at))
                            .unwrap_or_else(|| w.mouse_position());
                        let full_card = data.scope.full_card();
                        let slides = if full_card {
                            original.iter().map(|b| Slide::new(b.top(), now)).collect()
                        } else {
                            vec![]
                        };
                        // Project on the first render in update_drag. A fast
                        // first event may already be several rows away, and
                        // GPUI cannot request animation frames in on_drag.
                        let preview = Preview {
                            focus: cx.focus_handle(),
                            drag: data.clone(),
                            original,
                            start_offset: scroll.offset().y,
                            scroll: scroll.clone(),
                            target: None,
                            slides,
                            center_offset: if full_card {
                                source.center().y - grab.y
                            } else {
                                px(0.)
                            },
                        };
                        let card = full_card.then(|| {
                            let content = if data.scope.timers() {
                                Card::Timer(timers::Card::dragged(ui, index, cx))
                            } else {
                                Card::Task(ui.profile().tasks[index].clone())
                            };
                            // A timer is grabbed by a handle nested inside its
                            // row. GPUI's offset is relative to that handle.
                            (content, source.size, offset - (grab - source.origin))
                        });
                        ui.close_dropdown();
                        ui.close_picker();
                        // Esc must reach the queue even if the previous text
                        // editor disappeared when the task chooser closed.
                        preview.focus.focus(w);
                        ui.dragging = Some(preview);
                        cx.notify();
                        card
                    })
                    .ok()
                    .flatten();
                cx.new(|_| Floating {
                    drag: data.clone(),
                    offset,
                    card,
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
        if let Some((from, _, height)) = self.moving
            && index == from
        {
            return container.h(height).when(self.scope.list.is_some(), |r| {
                r.rounded_lg().bg(rgb(p.tint))
            });
        }
        if let Some(&offset) = self.offsets.get(index) {
            #[cfg(feature = "ui-smoke")]
            let container = container.on_children_prepainted(move |children, _, _| {
                OBSERVED.with_borrow_mut(|r| {
                    r.insert(("visible-card", index), children[1]);
                });
            });
            return container.child(div().relative().top(offset).w_full().child(content));
        }
        container.child(content)
    }
}

impl Desktop {
    pub(super) fn sort_list(&self, key: Option<&'static str>, len: usize) -> SortList {
        let scope = Scope {
            page: self.page,
            profile: self.profile().id,
            list: key.map(|k| (self.selected, k)),
            len,
        };
        let preview = self.dragging.as_ref().filter(|m| m.drag.scope == scope);
        let now = Instant::now();
        let offsets = preview.map_or_else(Vec::new, |m| {
            m.slides.iter().map(|s| s.offset(now)).collect()
        });
        let moving = preview.and_then(|m| {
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
            offsets,
            scroll: if scope.timers() {
                self.timers_scroll.clone()
            } else if key == Some(battle::LIST) {
                self.battle.list_scroll.clone()
            } else if key.is_none() {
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
            preview.project(point, w);
        }
    }
    pub(super) fn drop_item(&mut self, data: &Drag, w: &mut Window, cx: &mut Context<Self>) {
        let Some(preview) = self.dragging.take() else {
            return;
        };
        cx.notify();
        if self.page != data.scope.page
            || !matches!(self.page, Queue | Timers | Battle)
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
        if self.page == Timers {
            if data.scope.timers() && self.profile().timers.len() == data.scope.len {
                self.dispatch(Act::MoveTimer(data.from, to), w, cx);
            }
            return;
        }
        if self.page == Battle {
            let book = &self.profile().copilot;
            let action = match data.scope.list {
                Some((_, battle::LIST)) if book.multi && book.items.len() == data.scope.len => {
                    Act::Battle(battle::Action::Move(data.from, to))
                }
                Some((_, key @ "user_additional"))
                    if crate::editor::values(&book.options[key]).len() == data.scope.len =>
                {
                    Act::Edit(Edit::Move(key, data.from, to))
                }
                _ => return,
            };
            self.dispatch(action, w, cx);
            return;
        }
        let action = match data.scope.list {
            Some((index, k))
                if self.selected == index
                    && self.task().is_some_and(|t| {
                        crate::editor::ordered_values(&t.params, k).len() == data.scope.len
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
    use super::{Bounds, Slide, destination, ordered_indices, point, px, size};
    use std::time::{Duration, Instant};

    #[test]
    fn reversing_a_slide_continues_from_the_visible_position() {
        let now = Instant::now();
        let mut slide = Slide::new(px(20.), now);
        slide.move_to(px(80.), now);
        assert_eq!(slide.end + slide.offset(now), px(20.));
        let midway = now + Duration::from_millis(75);
        let visible = slide.end + slide.offset(midway);
        assert!(px(20.) < visible && visible < px(80.));
        slide.move_to(px(20.), midway);
        assert_eq!(slide.end + slide.offset(midway), visible);
        assert_eq!(slide.offset(midway + Duration::from_millis(160)), px(0.));
    }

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
