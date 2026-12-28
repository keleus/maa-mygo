use super::*;

pub(super) const WEEKDAYS: [&str; 7] = ["一", "二", "三", "四", "五", "六", "日"];

pub(super) fn weekdays(days: &[bool; 7]) -> String {
    if days.iter().all(|&on| on) {
        return "每天".into();
    }
    let active = WEEKDAYS
        .iter()
        .zip(days)
        .filter_map(|(label, &on)| on.then_some(*label))
        .collect::<Vec<_>>();
    format!("周{}", active.join("、"))
}

#[derive(Clone, Copy)]
pub(super) struct Palette {
    pub bg: u32,
    pub rail: u32,
    pub card: u32,
    pub line: u32,
    pub ink: u32,
    pub muted: u32,
    pub accent: u32,
    pub soft: u32,
    pub tint: u32,
    pub danger: u32,
    pub solid: u32,
}
impl Palette {
    pub fn new(dark: bool) -> Self {
        if dark {
            Self {
                bg: 0x15181c,
                rail: 0x1c2025,
                card: 0x20252b,
                line: 0x343b42,
                ink: 0xebf0f3,
                muted: 0xa1acb7,
                accent: 0x58d7bc,
                soft: 0x173b37,
                tint: 0x2b3239,
                danger: 0xff9286,
                solid: 0x087e70,
            }
        } else {
            Self {
                bg: 0xf5f7f9,
                rail: 0xeceff3,
                card: 0xffffff,
                line: 0xe1e6ea,
                ink: 0x192734,
                muted: 0x697887,
                accent: 0x00786c,
                soft: 0xe0f3ee,
                tint: 0xf1f4f6,
                danger: 0xb14438,
                solid: 0x087c70,
            }
        }
    }
}
pub(super) fn row() -> Div {
    div().flex().flex_row().items_center()
}
pub(super) fn col() -> Div {
    div().flex().flex_col()
}
pub(super) fn txt(label: impl Into<SharedString>, size: f32, color: u32) -> Div {
    div()
        .text_size(px(size))
        .text_color(rgb(color))
        .child(label.into())
}
pub(super) fn strong(label: impl Into<SharedString>, size: f32, color: u32) -> Div {
    txt(label, size, color).font_weight(FontWeight::SEMIBOLD)
}
pub(super) fn icon(i: I, size: f32) -> Icon {
    Icon::new(i).size(px(size))
}
pub(super) fn panel(p: Palette) -> Div {
    col()
        .rounded(px(14.))
        .border_1()
        .border_color(rgb(p.line))
        .bg(rgb(p.card))
        .overflow_hidden()
}
pub(super) fn divider(p: Palette) -> Div {
    div().h(px(1.)).w_full().flex_none().bg(rgb(p.line))
}
pub(super) fn pill(text: impl Into<SharedString>, p: Palette) -> Div {
    txt(text, 11.5, p.accent)
        .font_weight(FontWeight::MEDIUM)
        .px_2()
        .py_1()
        .bg(rgb(p.soft))
        .rounded_md()
        .flex_none()
}
pub(super) fn button(
    id: impl Into<String>,
    caption: impl Into<SharedString>,
    act: Act,
    p: Palette,
    cx: &Context<Desktop>,
) -> Stateful<Div> {
    let key: SharedString = id.into().into();
    row()
        .id(key)
        .flex_none()
        .justify_center()
        .gap_1()
        .px_3()
        .h(px(32.))
        .rounded(px(8.))
        .bg(rgb(p.tint))
        .text_size(px(13.))
        .font_weight(FontWeight::MEDIUM)
        .cursor_pointer()
        .hover(|s| s.opacity(0.76))
        .active(|s| s.opacity(0.7))
        .child(caption.into())
        .on_click(cx.listener(move |this, _, window, cx| {
            cx.stop_propagation();
            this.dispatch(act.clone(), window, cx);
        }))
}
pub(super) fn primary(
    id: impl Into<String>,
    caption: impl Into<SharedString>,
    act: Act,
    p: Palette,
    cx: &Context<Desktop>,
) -> Stateful<Div> {
    button(id, caption, act, p, cx)
        .bg(rgb(p.solid))
        .text_color(rgb(0xffffff))
}
pub(super) fn glyph(
    id: impl Into<String>,
    symbol: I,
    act: Act,
    p: Palette,
    cx: &Context<Desktop>,
) -> Stateful<Div> {
    button(id, "", act, p, cx)
        .size(px(28.))
        .px_0()
        .gap_0()
        .bg(gpui::transparent_black())
        .text_color(rgb(p.muted))
        .child(icon(symbol, 15.))
}
pub(super) fn remove_button(
    id: impl Into<String>,
    act: Act,
    p: Palette,
    cx: &Context<Desktop>,
) -> Stateful<Div> {
    let hint = match act {
        Act::Remove => "删除任务",
        Act::RemoveTimer(_) => "删除定时",
        Act::Shift(_) => "删除时段",
        Act::Edit(Edit::Set(..)) => "取消选择",
        _ => "移除此项",
    };
    button(id, "", act, p, cx)
        .size(px(28.))
        .px_0()
        .gap_0()
        .bg(gpui::transparent_black())
        .tooltip(move |w, cx| gpui_component::tooltip::Tooltip::new(hint).build(w, cx))
        .child(remove_icon())
}
pub(super) fn remove_icon() -> Div {
    row()
        .size(px(19.))
        .rounded_full()
        .justify_center()
        .bg(rgb(0xd74138))
        .text_color(rgb(0xffffff))
        .child(icon(I::Close, 13.))
}
pub(super) fn toggle(id: impl Into<String>, on: bool, act: Act, cx: &Context<Desktop>) -> Switch {
    Switch::new(SharedString::from(id.into()))
        .small()
        .checked(on)
        .on_click(cx.listener(move |this, _, window, cx| {
            cx.stop_propagation();
            this.dispatch(act.clone(), window, cx);
        }))
}
pub(super) fn flag(
    key: &'static str,
    title: impl Into<SharedString>,
    on: bool,
    p: Palette,
    cx: &Context<Desktop>,
) -> Div {
    row()
        .min_h(px(39.))
        .justify_between()
        .gap_2()
        .child(txt(title, 13., p.ink))
        .child(toggle(key, on, Act::Flag(key, !on), cx))
}
pub(super) fn choices(
    key: &'static str,
    current: &str,
    values: &[(&'static str, &'static str)],
    p: Palette,
    cx: &Context<Desktop>,
) -> Div {
    let mut r = row().flex_wrap().gap_1p5();
    for &(v, name) in values {
        let sel = v == current;
        r = r.child(
            button(format!("{key}-{v}"), name, Act::Choice(key, v), p, cx)
                .px_2()
                .h(px(27.))
                .text_size(px(12.))
                .when(sel, |s| {
                    s.bg(rgb(p.soft))
                        .text_color(rgb(p.accent))
                        .border_1()
                        .border_color(rgb(p.accent))
                }),
        );
    }
    r
}
pub(super) fn section(title: &'static str, subtitle: &str, p: Palette) -> Div {
    col()
        .gap_1()
        .child(strong(title, 16., p.ink))
        .when(!subtitle.is_empty(), |d| {
            d.child(txt(subtitle.to_owned(), 12.5, p.muted))
        })
}
impl Desktop {
    pub(super) fn channel_picker(&self, cx: &Context<Self>) -> Div {
        let p = self.palette;
        let channel = self.settings.core_channel;
        let hint = match channel {
            Channel::Stable => "正式发布的 macOS 运行库，适合日常使用。",
            Channel::Beta => "跟随官网公测渠道。没有新公测包时，版本可能与稳定版相同。",
            Channel::Alpha => {
                "官方 macOS 开发构建，独立于 Windows 每夜版。经 nightly.link 下载并核对 GitHub 摘要，可能不稳定。"
            }
        };
        col()
            .gap_2()
            .flex_none()
            .child(
                row()
                    .gap_3()
                    .flex_wrap()
                    .child(strong("核心更新渠道", 13., p.ink))
                    .child(choices(
                        "core-channel",
                        channel.key(),
                        &[
                            ("stable", "稳定版"),
                            ("beta", "公测版 Beta"),
                            ("alpha", "内测版 Alpha"),
                        ],
                        p,
                        cx,
                    )),
            )
            .child(txt(hint, 12.5, p.muted))
            .when(self.settings.auto_core && channel != Channel::Stable, |s| {
                s.child(txt(
                    "已启用核心自动更新，下一次检查将按此渠道安装。",
                    12.,
                    p.accent,
                ))
            })
    }
    pub(super) fn update_progress(&self) -> Div {
        let p = self.palette;
        let mut block =
            col()
                .gap_2()
                .min_w_0()
                .child(txt(self.service.status.clone(), 13., p.accent));
        if let Some(transfer) = self.service.transfer {
            let mut details = row().gap_3();
            if let Some(ratio) = transfer.fraction() {
                details = details.child(
                    div()
                        .flex_1()
                        .h(px(6.))
                        .rounded_full()
                        .bg(rgb(p.line))
                        .child(
                            div()
                                .bg(rgb(p.accent))
                                .rounded_full()
                                .h_full()
                                .w(relative(ratio)),
                        ),
                );
            }
            block = block.child(details.child(txt(transfer.label(), 12., p.muted)));
        }
        block
    }

    pub(super) fn input(
        &mut self,
        key: &str,
        initial: &str,
        hint: &str,
        multiline: bool,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) -> Input {
        let (state, _) = self.inputs.entry(key.to_owned()).or_insert_with(|| {
            let push = notifications::channel(key);
            let state = cx.new(|cx| {
                let s = InputState::new(window, cx)
                    .masked(push.is_some())
                    .placeholder(hint.to_owned())
                    .default_value(initial.to_owned());
                if multiline {
                    s.multi_line(true).rows(8)
                } else {
                    s
                }
            });
            let transient = key.starts_with("aux-");
            let catalog = key == "aux-stage-search";
            let battle = key == "aux-battle";
            let connection = matches!(key, "address" | "adb");
            let address = key == "address";
            cx.subscribe(&state, move |this, input, ev: &InputEvent, cx| {
                if matches!(ev, InputEvent::Change) {
                    if let Some(channel) = push {
                        this.push_tests.remove(&channel);
                    }
                    if connection {
                        // A pending Change can be delivered after Detect committed the field.
                        let selected = &this.profile().device;
                        let saved = if address {
                            &selected.address
                        } else {
                            &selected.adb
                        };
                        if input.read(cx).value().trim() != saved {
                            this.scan = Default::default();
                        }
                    }
                    if battle
                        && this
                            .inputs
                            .get("aux-battle")
                            .is_some_and(|(s, _)| s == &input)
                    {
                        this.battle_input_changed();
                    }
                    if catalog {
                        this.picker.changed();
                    }
                    this.dirty |= !transient;
                    this.notice = None;
                    cx.notify();
                }
            })
            .detach();
            (state, initial.to_owned())
        });
        let input = Input::new(state).small();
        if multiline {
            input.h(px(212.))
        } else {
            input.h(px(32.))
        }
    }
    pub(super) fn field(
        &mut self,
        key: &str,
        title: &str,
        initial: &str,
        hint: &str,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) -> Div {
        let p = self.palette;
        let is_path = matches!(key, "adb" | "launch" | "task-filename");
        col()
            .gap_1p5()
            .flex_none()
            .child(txt(title.to_owned(), 13., p.ink).font_weight(FontWeight::MEDIUM))
            .child(
                row()
                    .gap_1()
                    .child(
                        div()
                            .flex_1()
                            .min_w_0()
                            .child(self.input(key, initial, hint, false, window, cx)),
                    )
                    .when(is_path, |r| {
                        r.child(glyph(
                            format!("pick-{key}"),
                            I::FolderOpen,
                            Act::Pick(key.into()),
                            p,
                            cx,
                        ))
                    }),
            )
    }
    pub(super) fn save_row(&self, cx: &Context<Self>) -> Div {
        let p = self.palette;
        row()
            .justify_end()
            .gap_2()
            .child(button("discard", "撤销编辑", Act::Discard, p, cx))
            .child(primary("save", "保存更改", Act::Save, p, cx))
    }
}
