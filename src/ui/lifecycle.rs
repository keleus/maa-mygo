//! The application owns the queue and status item. A window only owns its
//! renderer and controls, and may be closed and recreated any number of times.
use super::*;
use objc2_app_kit::{NSApplication, NSApplicationActivationPolicy as Policy};
use objc2_foundation::MainThreadMarker;

struct Resident {
    desktop: Entity<Desktop>,
    bounds: Option<WindowBounds>,
    fields: Vec<WeakEntity<InputState>>,
    empty_input: Option<Entity<InputState>>,
}
impl Global for Resident {}

pub(super) fn desktop(cx: &App) -> Entity<Desktop> {
    cx.global::<Resident>().desktop.clone()
}

pub(super) fn window(cx: &App) -> Option<AnyWindowHandle> {
    cx.windows().into_iter().next()
}

fn set_policy(policy: Policy) {
    let app =
        NSApplication::sharedApplication(MainThreadMarker::new().expect("AppKit main thread"));
    if app.activationPolicy() != policy && !app.setActivationPolicy(policy) {
        assert!(!model::background_test(), "无法切换到隐藏测试模式");
        eprintln!("无法切换 MaaMac 的程序坞显示状态");
    }
}

pub fn start(settings: Settings, service: Service) {
    let app = Application::new().with_assets(Assets);
    app.on_reopen(|cx| {
        if cx.has_global::<Resident>() {
            status::handle(status::Event::Show, cx);
        }
    });
    app.run(move |cx| {
        if model::background_test() {
            set_policy(Policy::Accessory);
        }
        gpui_component::init(cx);
        Theme::change(theme(settings.dark), None, cx);
        Theme::global_mut(cx).colors.primary = rgb(0x088777).into();
        let view = cx.new(|cx| Desktop::new(settings, service, cx));
        cx.set_global(Resident {
            desktop: view,
            bounds: None,
            fields: Vec::new(),
            empty_input: None,
        });
        cx.observe_new::<InputState>(|_, _, cx| {
            let field = cx.weak_entity();
            cx.global_mut::<Resident>().fields.push(field);
        })
        .detach();
        menu::install(cx);
        cx.on_window_closed(|cx| {
            if window(cx).is_some() {
                return;
            }
            let view = desktop(cx);
            if view.read(cx).status_bar.is_none() {
                cx.quit();
                return;
            }
            view.update(cx, |ui, _| ui.release_window());
            set_policy(Policy::Accessory);
        })
        .detach();
        let _handle = show_window(None, cx).expect("无法创建窗口");
        #[cfg(feature = "ui-smoke")]
        smoke::start(&desktop(cx), _handle, cx);
    });
}

pub(super) fn show_window(page: Option<Page>, cx: &mut App) -> Result<AnyWindowHandle> {
    let hidden = model::background_test();
    let view = desktop(cx);
    if let Some(handle) = window(cx) {
        if let Some(page) = page {
            handle.update(cx, |_, w, cx| {
                view.update(cx, |ui, cx| ui.dispatch(Act::Page(page), w, cx));
            })?;
        }
        if !hidden {
            cx.activate(true);
            handle.update(cx, |_, w, _| w.activate_window())?;
        }
        return Ok(handle);
    }
    set_policy(if hidden {
        Policy::Accessory
    } else {
        Policy::Regular
    });
    let bounds = cx
        .global::<Resident>()
        .bounds
        .filter(|b| {
            cx.displays()
                .iter()
                .any(|d| d.bounds().contains(&b.get_bounds().center()))
        })
        .unwrap_or_else(|| WindowBounds::centered(size(px(1160.), px(774.)), cx));
    let options = WindowOptions {
        show: !hidden,
        focus: !hidden,
        window_bounds: Some(bounds),
        window_min_size: Some(size(px(960.), px(620.))),
        titlebar: Some(TitlebarOptions {
            title: Some("MaaMac".into()),
            appears_transparent: true,
            traffic_light_position: Some(point(px(20.), px(20.))),
        }),
        ..Default::default()
    };
    let handle = cx.open_window(options, |window, cx| {
        view.update(cx, |ui, cx| {
            // GPUI draws the first frame inside open_window. Navigate before
            // that draw to avoid loading queue resources for the history page.
            if let Some(page) = page {
                ui.dispatch(Act::Page(page), window, cx);
            }
            if ui.settings.onboarding == Step::Permissions {
                ui.refresh_permissions();
            }
            cx.observe_window_activation(window, |ui, window, cx| {
                if window.is_window_active() && ui.settings.onboarding == Step::Permissions {
                    ui.refresh_permissions();
                    cx.notify();
                }
            })
            .detach();
        });
        window.on_window_should_close(cx, request_close);
        cx.new(|cx| Root::new(view.clone(), window, cx))
    })?;
    view.update(cx, |ui, cx| ui.schedule_tick(cx));
    if !hidden {
        cx.activate(true);
    }
    Ok(handle.into())
}

pub(super) fn request_close(window: &mut Window, cx: &mut App) -> bool {
    let close = desktop(cx).update(cx, |ui, cx| {
        if let Some(dialog) = ui.confirm.take() {
            cx.notify();
            if dialog.action != Act::Quit || ui.status_bar.is_none() {
                return false;
            }
        }
        if ui.service.countdown().is_some() {
            // Closing the warning is a cancellation, never permission to
            // continue an invisible power countdown.
            ui.dispatch(Act::Stop, window, cx);
            return false;
        }
        if ui.status_bar.is_none() {
            return ui.can_quit(cx);
        }
        if !ui.save_before_close(cx) {
            return false;
        }
        ui.sync_status(cx);
        release_inputs(window, cx);
        true
    });
    if close {
        cx.global_mut::<Resident>().bounds = Some(window.window_bounds());
        if cx.has_active_drag() {
            cx.stop_active_drag(window);
        }
    }
    close
}

// gpui-component 0.5.1 gives each InputState a MouseContextMenu that
// strongly owns the same input. Clearing our map alone leaks the editor,
// its undo history and its cursor timer. Include fields from previous pages
// too. Replace their contents using one never-rendered, empty editor as the
// menu target so no replacement points back to the field being discarded.
fn release_inputs(window: &mut Window, cx: &mut App) {
    let fields = std::mem::take(&mut cx.global_mut::<Resident>().fields);
    if fields.is_empty() {
        return;
    }
    let empty = match cx.global::<Resident>().empty_input.clone() {
        Some(empty) => empty,
        None => {
            // Exclude the shared empty input from the new-field observer.
            let slot = cx.reserve_entity();
            let empty = cx.insert_entity(slot, |cx| InputState::new(window, cx));
            cx.global_mut::<Resident>().empty_input = Some(empty.clone());
            empty
        }
    };
    empty.update(cx, |_, cx| {
        for field in fields.into_iter().filter_map(|field| field.upgrade()) {
            let detached = InputState::new(window, cx);
            field.update(cx, |state, _| *state = detached);
        }
    });
}

impl Desktop {
    fn release_window(&mut self) {
        // Keep navigation and the live service, never input entities tied to
        // a dead window. The game index is rebuilt lazily by the next render.
        self.inputs = Default::default();
        self.index = Default::default();
        self.battle = Default::default();
        self.roster = Default::default();
        self.daily = Default::default();
        self.picker = Default::default();
        self.dropdown = Default::default();
        self.dragging = None;
        self.card_press = None;
        self.queue_scroll = Default::default();
        self.inspector_scroll = Default::default();
        self.guide_scroll = Default::default();
        self.timers_scroll = Default::default();
        self.adding_task = false;
        self.confirm = None;
        self.queue_menu = None;
        self.notice = None;
    }

    pub(super) fn schedule_tick(&mut self, cx: &mut Context<Self>) {
        // A single cancellable deadline. Reopening or starting work replaces
        // the idle timer immediately, even if the next minute is far away.
        let delay = if window(cx).is_none()
            && self.service.active.is_none()
            && self.service.waiting.is_empty()
        {
            let millis = chrono::Local::now().timestamp_millis().rem_euclid(60_000) as u64;
            Duration::from_millis((60_000 - millis).min(10_000))
        } else {
            Duration::from_millis(450)
        };
        self.next_tick = cx.spawn(async move |weak, cx| {
            Timer::after(delay).await;
            let _ = weak.update(cx, |ui, cx| {
                let editing = ui.dirty
                    || ui.confirm.is_some()
                    || ui.dragging.is_some()
                    || ui.shift_editor.is_some()
                    || ui.profile_draft.is_some()
                    || ui.temporary.is_some()
                    || ui.timer_tasks.is_some();
                let counting_down = ui.service.countdown().is_some();
                let mut changed = ui.service.tick(&mut ui.settings, editing);
                changed |= ui.follow_execution(editing);
                if !counting_down && ui.service.countdown().is_some() {
                    // The queue may have outlived its window. Always make
                    // cancellation visible, once, at the start of the grace period.
                    cx.defer(|cx| {
                        let view = desktop(cx);
                        if view.read(cx).service.countdown().is_some()
                            && let Err(error) = show_window(None, cx)
                        {
                            view.update(cx, |ui, cx| {
                                ui.service.cancel();
                                ui.service
                                    .fail(format!("无法显示倒计时，已取消电源操作 · {error:#}"));
                                ui.sync_status(cx);
                            });
                        }
                    });
                }
                if changed {
                    ui.sync_status(cx);
                }
                if window(cx).is_some()
                    && (ui.permissions.poll() || changed || ui.battle.loading.is_some())
                {
                    cx.notify();
                }
                ui.schedule_tick(cx);
            });
        });
    }
}
