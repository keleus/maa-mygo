//! New profiles are drafts until the user confirms the name and source.
use super::*;
use gpui_component::input::{Enter, Escape};

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) enum Source {
    Blank,
    Current,
}
impl Source {
    fn suggestion(self, settings: &Settings) -> String {
        let base = match self {
            Self::Blank => "新配置".into(),
            Self::Current => format!("{} 副本", settings.current().name),
        };
        crate::import::unique(settings, &base)
    }
}

pub(super) struct Draft {
    source: Source,
    original: uuid::Uuid,
    pub(super) name: Entity<InputState>,
}

impl Desktop {
    pub(super) fn profile_action(
        &mut self,
        act: Act,
        w: &mut Window,
        cx: &mut Context<Self>,
    ) -> Result<()> {
        if act == Act::NewProfile && self.profile_draft.is_none() {
            self.flush(cx)?;
            self.reset_fields();
            self.confirm = None;
            let source = Source::Blank;
            let name =
                cx.new(|cx| InputState::new(w, cx).placeholder(source.suggestion(&self.settings)));
            cx.subscribe(&name, |this, _, ev: &InputEvent, cx| {
                if matches!(ev, InputEvent::Change) {
                    this.notice = None;
                    cx.notify();
                }
            })
            .detach();
            name.update(cx, |s, cx| s.focus(w, cx));
            self.profile_draft = Some(Draft {
                source,
                original: self.profile().id,
                name,
            });
            return Ok(());
        }
        let draft = self.profile_draft.as_mut().context("请先打开新建配置")?;
        match act {
            Act::Discard => self.profile_draft = None,
            Act::NewProfile => draft.name.update(cx, |s, cx| s.focus(w, cx)),
            Act::ProfileSource(source) => {
                draft.source = source;
                let placeholder = source.suggestion(&self.settings);
                draft.name.update(cx, |s, cx| {
                    s.set_placeholder(placeholder, w, cx);
                    s.focus(w, cx);
                });
            }
            Act::Save => {
                ensure!(
                    self.settings.current().id == draft.original,
                    "当前配置已切换，请取消后重新创建"
                );
                let input = draft.name.read(cx).value();
                let name = if input.trim().is_empty() {
                    draft.source.suggestion(&self.settings)
                } else {
                    input.trim().to_owned()
                };
                ensure!(
                    !self.settings.profiles.iter().any(|p| p.name.trim() == name),
                    "已有同名配置，请换一个名称"
                );
                let profile = match draft.source {
                    Source::Blank => Profile::blank(&name),
                    Source::Current => self.settings.current().duplicate(name),
                };
                let mut next = self.settings.clone();
                next.selected = next.profiles.len();
                next.profiles.push(profile);
                next.save(&home())?;
                self.profile_draft = None;
                self.page = Queue;
                self.use_profiles(next);
            }
            _ => anyhow::bail!("请先完成或取消新建配置"),
        }
        Ok(())
    }

    pub(super) fn use_profiles(&mut self, next: Settings) {
        self.confirm = None;
        self.temporary = None;
        self.queue_menu = None;
        self.settings = next;
        self.battle = Default::default();
        self.roster = Default::default();
        self.daily = Default::default();
        self.scan = Default::default();
        self.push_tests.clear();
        self.emulator = None;
        self.bluestacks_ports.clear();
        self.selected = 0;
        if self.page == Execution {
            self.page = Queue;
        }
        self.adding_task = false;
        self.raw = false;
        self.inspector_tab = 0;
        self.recruit_tags.clear();
        self.queue_scroll = ScrollHandle::new();
        self.timers_scroll = ScrollHandle::new();
        self.inspector_scroll = ScrollHandle::new();
        self.reset_fields();
    }
}

impl Draft {
    pub(super) fn render(&self, ui: &Desktop, cx: &Context<Desktop>) -> impl IntoElement {
        let p = ui.palette;
        let current = ui.profile();
        let mut dialog = panel(p)
            .w(px(480.))
            .p_5()
            .gap_3()
            .shadow_lg()
            .child(strong("新建配置", 18., p.ink))
            .child(
                col()
                    .gap_1p5()
                    .child(strong("配置名称", 13., p.ink))
                    .child(Input::new(&self.name).small().h(px(34.))),
            );
        for (source, icon_name, title, detail) in [
            (
                Source::Blank,
                I::File,
                "全新配置".to_owned(),
                "使用默认设备和区服，任务和定时留空。",
            ),
            (
                Source::Current,
                I::Copy,
                format!("基于当前配置 · {}", current.name),
                "复制设备、区服、任务和运行设置。定时默认关闭，外部推送地址不复制。",
            ),
        ] {
            let active = source == self.source;
            dialog = dialog.child(
                row()
                    .id(SharedString::from(format!("profile-{source:?}")))
                    .gap_3()
                    .rounded(px(10.))
                    .p_3()
                    .border_1()
                    .border_color(rgb(if active { p.accent } else { p.line }))
                    .when(active, |s| s.bg(rgb(p.soft)))
                    .cursor_pointer()
                    .hover(move |s| s.border_color(rgb(p.accent)))
                    .child(icon(icon_name, 19.).text_color(rgb(if active {
                        p.accent
                    } else {
                        p.muted
                    })))
                    .child(
                        col()
                            .flex_1()
                            .min_w_0()
                            .gap_1()
                            .child(strong(title, 14., p.ink).truncate())
                            .child(
                                txt(detail, 12.5, p.muted)
                                    .line_height(px(18.))
                                    .line_clamp(3),
                            ),
                    )
                    .child(
                        div()
                            .flex_none()
                            .size(px(16.))
                            .rounded_full()
                            .border_1()
                            .border_color(rgb(if active { p.accent } else { p.muted }))
                            .when(active, |d| {
                                d.p(px(3.))
                                    .child(div().size_full().rounded_full().bg(rgb(p.accent)))
                            }),
                    )
                    .on_click(cx.listener(move |ui, _, w, cx| {
                        ui.dispatch(Act::ProfileSource(source), w, cx)
                    })),
            );
        }
        dialog = dialog
            .child(txt(
                "所有配置共用外观、菜单栏、防休眠、核心与更新设置。",
                12.5,
                p.muted,
            ))
            .when_some(ui.notice.as_ref(), |d, s| {
                d.child(txt(s.clone(), 12.5, p.danger))
            })
            .child(
                row()
                    .justify_end()
                    .gap_2()
                    .child(button("cancel-profile", "取消", Act::Discard, p, cx))
                    .child(primary("create-profile", "创建并切换", Act::Save, p, cx)),
            );
        div()
            .id("new-profile")
            .absolute()
            .inset_0()
            .occlude()
            .tab_group()
            .flex()
            .items_center()
            .justify_center()
            .bg(rgba(0x07121e66))
            .capture_action(cx.listener(|ui, _: &Escape, w, cx| {
                cx.stop_propagation();
                ui.dispatch(Act::Discard, w, cx);
            }))
            .capture_action(cx.listener(|ui, _: &Enter, w, cx| {
                cx.stop_propagation();
                ui.dispatch(Act::Save, w, cx);
            }))
            .child(dialog)
    }
}
