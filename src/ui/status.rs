//! AppKit owns the native menu. Its target only posts events and never re-enters GPUI.
use super::{Act, Desktop, History, Job, Mode, Step, Timers, lifecycle};
use block2::RcBlock;
use gpui::{App, AsyncApp};
use objc2::{
    DefinedClass, MainThreadOnly, define_class, msg_send, rc::Retained, runtime::Bool, sel,
};
use objc2_app_kit::{
    NSBezierPath, NSColor, NSImage, NSLineCapStyle, NSLineJoinStyle, NSMenu, NSMenuItem,
    NSSquareStatusItemLength, NSStatusBar, NSStatusItem,
};
use objc2_foundation::{MainThreadMarker, NSObject, NSPoint, NSRect, NSSize, NSString};

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) enum Event {
    Show,
    Plans,
    History,
    Run,
    Stop,
    Quit,
}
const ACTIONS: [(Event, &str); 6] = [
    (Event::Show, "显示 MaaMac"),
    (Event::Plans, "定时计划…"),
    (Event::History, "运行记录…"),
    (Event::Run, "运行当前配置"),
    (Event::Stop, "停止当前任务"),
    (Event::Quit, "退出 MaaMac"),
];

// A menu-sized version of the mark in scripts/icon.swift. AppKit renders the
// template at the display's scale and tints it for the current menu bar.
fn status_icon(busy: bool) -> Retained<NSImage> {
    let draw = RcBlock::new(move |_: NSRect| {
        NSColor::blackColor().set();
        let path = NSBezierPath::bezierPath();
        path.setLineWidth(2.25);
        path.setLineCapStyle(NSLineCapStyle::Round);
        path.setLineJoinStyle(NSLineJoinStyle::Round);
        path.moveToPoint(NSPoint::new(2.25, 4.5));
        path.lineToPoint(NSPoint::new(2.25, 15.0));
        path.lineToPoint(NSPoint::new(8.75, 8.5));
        path.lineToPoint(NSPoint::new(15.25, 15.0));
        path.stroke();

        path.removeAllPoints();
        if busy {
            path.moveToPoint(NSPoint::new(11.5, 2.5));
            path.lineToPoint(NSPoint::new(11.5, 7.0));
            path.lineToPoint(NSPoint::new(16.0, 4.75));
            path.closePath();
            path.setLineWidth(1.5);
            path.fill();
        } else {
            path.moveToPoint(NSPoint::new(9.25, 5.0));
            path.lineToPoint(NSPoint::new(11.5, 2.75));
            path.lineToPoint(NSPoint::new(16.0, 7.25));
        }
        path.stroke();
        Bool::YES
    });
    let image =
        NSImage::imageWithSize_flipped_drawingHandler(NSSize::new(18.0, 18.0), false, &draw);
    image.setTemplate(true);
    let label = if busy { "MaaMac，运行中" } else { "MaaMac" };
    image.setAccessibilityDescription(Some(&NSString::from_str(label)));
    image
}

define_class!(
    // SAFETY: NSObject has no further subclassing requirements. All menu callbacks
    // run on the main thread and the ivars live until after the status item is removed.
    #[unsafe(super = NSObject)]
    #[thread_kind = MainThreadOnly]
    #[ivars = AsyncApp]
    struct MaaMacStatusTarget;

    impl MaaMacStatusTarget {
        #[unsafe(method(maaMacAction:))]
        fn action(&self, item: &NSMenuItem) {
            if let Some(&(event, _)) = ACTIONS.get(item.tag() as usize) {
                // Leave AppKit's menu callback before touching GPUI. This
                // also wakes an idle application without polling the menu.
                self.ivars().spawn(async move |cx| {
                    let _ = cx.update(|cx| handle(event, cx));
                }).detach();
            }
        }
    }
);

pub(super) struct Bar {
    item: Retained<NSStatusItem>,
    idle_icon: Retained<NSImage>,
    busy_icon: Retained<NSImage>,
    _target: Retained<MaaMacStatusTarget>,
    current: Retained<NSMenuItem>,
    next: Retained<NSMenuItem>,
    buttons: Vec<Retained<NSMenuItem>>,
}

impl Bar {
    fn new(cx: &App) -> Self {
        let mtm = MainThreadMarker::new().expect("AppKit must use the main thread");
        let target = MaaMacStatusTarget::alloc(mtm).set_ivars(cx.to_async());
        // SAFETY: NSObject's init returns an initialized instance of the subclass.
        let target: Retained<MaaMacStatusTarget> = unsafe { msg_send![super(target), init] };
        let item = NSStatusBar::systemStatusBar().statusItemWithLength(NSSquareStatusItemLength);
        if crate::model::background_test() {
            item.setVisible(false);
        }
        let menu = NSMenu::new(mtm);
        menu.setAutoenablesItems(false);
        let current = NSMenuItem::new(mtm);
        let next = NSMenuItem::new(mtm);
        for label in [&current, &next] {
            label.setEnabled(false);
            menu.addItem(label);
        }
        let mut buttons = Vec::new();
        for (i, (event, label)) in ACTIONS.iter().enumerate() {
            if matches!(event, Event::Show | Event::Run | Event::Quit) {
                menu.addItem(&NSMenuItem::separatorItem(mtm));
            }
            let command = NSMenuItem::new(mtm);
            command.setTitle(&NSString::from_str(label));
            command.setTag(i as isize);
            // SAFETY: The target implements this exact NSMenuItem action and is
            // strongly held by Bar for the lifetime of the installed menu.
            unsafe {
                command.setTarget(Some(&target));
                command.setAction(Some(sel!(maaMacAction:)));
            }
            menu.addItem(&command);
            buttons.push(command);
        }
        item.setMenu(Some(&menu));
        Self {
            item,
            idle_icon: status_icon(false),
            busy_icon: status_icon(true),
            _target: target,
            current,
            next,
            buttons,
        }
    }
    #[cfg(feature = "ui-smoke")]
    pub(super) fn run_title(&self) -> String {
        self.buttons[Event::Run as usize].title().to_string()
    }
    #[cfg(feature = "ui-smoke")]
    pub(super) fn test_action(&self) {
        let mtm = MainThreadMarker::new().unwrap();
        let button = self.item.button(mtm).expect("缺少菜单栏按钮");
        assert!(!self.item.isVisible());
        assert!(button.title().is_empty());
        assert_eq!(button.image().as_deref(), Some(&*self.idle_icon));
        assert!(self.idle_icon.isTemplate() && self.busy_icon.isTemplate());
        assert_ne!(
            self.idle_icon.TIFFRepresentation().unwrap(),
            self.busy_icon.TIFFRepresentation().unwrap()
        );
        // The first two rows are summaries, followed by a separator, Show and Plans.
        self.item.menu(mtm).unwrap().performActionForItemAtIndex(4);
    }
}
impl Drop for Bar {
    fn drop(&mut self) {
        self.item.setMenu(None);
        NSStatusBar::systemStatusBar().removeStatusItem(&self.item);
    }
}

impl Desktop {
    pub(super) fn sync_status(&mut self, cx: &App) {
        if !self.settings.menu_bar {
            self.status_bar = None;
            return;
        }
        let bar = self.status_bar.get_or_insert_with(|| Bar::new(cx));
        let now = chrono::Local::now();
        let busy = self.service.active.is_some();
        let profile = self.settings.current();
        let name = &profile.name;
        let countdown = self.service.countdown();
        let text = if let Some((action, seconds)) = countdown {
            format!("队列完成 · {seconds} 秒后 {}", action.label())
        } else if let Some(job) = &self.service.active {
            job.title()
        } else if let Some(job) = self.service.waiting.front() {
            format!("已排队 · {}", job.title())
        } else if self.service.error {
            format!(
                "出错 · {}",
                self.service.status.chars().take(48).collect::<String>()
            )
        } else {
            format!("当前配置 · {name}")
        };
        let upcoming = self.settings.next(now).map_or_else(
            || "未启用定时".into(),
            |(at, p)| format!("下次 {} · {p}", at.format("%m-%d %H:%M")),
        );
        bar.current.setTitle(&NSString::from_str(&text));
        bar.next.setTitle(&NSString::from_str(&upcoming));
        if let Some(button) = bar.item.button(bar._target.mtm()) {
            button.setImage(Some(if busy { &bar.busy_icon } else { &bar.idle_icon }));
            button.setToolTip(Some(&NSString::from_str(&format!(
                "MaaMac\n{text}\n{upcoming}"
            ))));
        }
        for ((event, _), button) in ACTIONS.iter().zip(&bar.buttons) {
            match event {
                Event::Run => {
                    button.setEnabled(
                        !busy
                            && self.service.waiting.is_empty()
                            && self.settings.onboarding == Step::Complete
                            && self.service.installed.active.ready()
                            && profile.enabled_count() > 0,
                    );
                    let mut title = format!("运行「{name}」");
                    let after = profile.after_queue;
                    if after != crate::completion::AfterQueue::NONE {
                        title.push_str(" · 完成后");
                        title.push_str(&after.label());
                        if after.power() {
                            title.push('…');
                        }
                    }
                    button.setTitle(&NSString::from_str(&title));
                }
                Event::Stop => {
                    button.setEnabled(busy);
                    let title =
                        countdown.map_or("停止当前任务", |(action, _)| action.cancel_label());
                    button.setTitle(&NSString::from_str(title));
                }
                _ => (),
            }
        }
    }
}

// Navigation needs a window. Running, stopping and quitting must also work
// when the entire window (including its GPUI root) has been released.
pub(super) fn handle(event: Event, cx: &mut App) {
    let view = lifecycle::desktop(cx);
    let page = match event {
        Event::Show => None,
        Event::Plans => Some(Timers),
        Event::History => Some(History),
        Event::Quit => {
            if view.update(cx, |ui, cx| ui.can_quit(cx)) {
                cx.quit();
                return;
            }
            // Make a validation error or the running-job warning visible.
            None
        }
        Event::Run | Event::Stop => {
            // A power action must be confirmed for this run, even when the
            // task list was launched with no window open.
            if event == Event::Run
                && view.read(cx).profile().after_queue.power()
                && let Err(e) = lifecycle::show_window(None, cx)
            {
                view.update(cx, |ui, cx| {
                    ui.service.fail(format!("无法打开确认窗口 · {e:#}"));
                    ui.sync_status(cx);
                });
                return;
            }
            if let Some(handle) = lifecycle::window(cx) {
                let action = if event == Event::Run {
                    Act::Run(Mode::Queue)
                } else {
                    Act::Stop
                };
                let _ = handle.update(cx, |_, w, cx| {
                    view.update(cx, |ui, cx| ui.dispatch(action, w, cx));
                });
                if view.read(cx).notice.is_none() {
                    return;
                }
            } else {
                view.update(cx, |ui, cx| {
                    if event == Event::Stop {
                        ui.service.cancel();
                    } else if ui.settings.onboarding == Step::Complete
                        && ui.service.active.is_none()
                        && ui.service.waiting.is_empty()
                    {
                        let job = Job::Run(Box::new(ui.profile().clone()), Mode::Queue);
                        if let Err(e) = ui.service.enqueue(job) {
                            ui.service.fail(format!("启动失败 · {e:#}"));
                        }
                    }
                    ui.sync_status(cx);
                    ui.schedule_tick(cx);
                });
                return;
            }
            None
        }
    };
    if let Err(e) = lifecycle::show_window(page, cx) {
        view.update(cx, |ui, cx| {
            ui.service.fail(format!("无法打开窗口 · {e:#}"));
            ui.sync_status(cx);
        });
    }
}
