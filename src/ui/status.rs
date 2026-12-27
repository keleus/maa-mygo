//! AppKit owns the native menu. Its target only posts events and never re-enters GPUI.
use super::{Act, Desktop, History, Job, Mode, Timers};
use block2::RcBlock;
use gpui::{Context, Window};
use objc2::{
    DefinedClass, MainThreadOnly, define_class, msg_send, rc::Retained, runtime::Bool, sel,
};
use objc2_app_kit::{
    NSBezierPath, NSColor, NSImage, NSLineCapStyle, NSLineJoinStyle, NSMenu, NSMenuItem,
    NSSquareStatusItemLength, NSStatusBar, NSStatusItem,
};
use objc2_foundation::{MainThreadMarker, NSObject, NSPoint, NSRect, NSSize, NSString};
use std::sync::mpsc::{self, Receiver, Sender};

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
    #[ivars = Sender<Event>]
    struct MaaMacStatusTarget;

    impl MaaMacStatusTarget {
        #[unsafe(method(maaMacAction:))]
        fn action(&self, item: &NSMenuItem) {
            if let Some((event,_)) = ACTIONS.get(item.tag() as usize) {
                let _ = self.ivars().send(*event);
            }
        }
    }
);

pub(super) struct Bar {
    item: Retained<NSStatusItem>,
    idle_icon: Retained<NSImage>,
    busy_icon: Retained<NSImage>,
    _target: Retained<MaaMacStatusTarget>,
    rx: Receiver<Event>,
    current: Retained<NSMenuItem>,
    next: Retained<NSMenuItem>,
    buttons: Vec<Retained<NSMenuItem>>,
}

impl Bar {
    fn new() -> Self {
        let mtm = MainThreadMarker::new().expect("AppKit must use the main thread");
        let (tx, rx) = mpsc::channel();
        let target = MaaMacStatusTarget::alloc(mtm).set_ivars(tx);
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
            rx,
            current,
            next,
            buttons,
        }
    }
    pub(super) fn event(&self) -> Option<Event> {
        self.rx.try_recv().ok()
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
    pub(super) fn sync_status(&mut self) {
        if !self.settings.menu_bar {
            self.status_bar = None;
            return;
        }
        let bar = self.status_bar.get_or_insert_with(Bar::new);
        let now = chrono::Local::now();
        let busy = self.service.active.is_some();
        let profile = self.settings.current();
        let name = &profile.name;
        let text = self
            .service
            .active
            .as_ref()
            .map_or_else(|| format!("当前配置 · {name}"), Job::title);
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
                            && self.settings.onboarding == super::Step::Complete
                            && self.service.installed.active.ready()
                            && profile.enabled_count() > 0,
                    );
                    button.setTitle(&NSString::from_str(&format!("运行「{name}」")));
                }
                Event::Stop => button.setEnabled(busy),
                _ => (),
            }
        }
    }
    pub(super) fn handle_status_menu(
        &mut self,
        event: Event,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        match event {
            Event::Show => (),
            Event::Plans => self.dispatch(Act::Page(Timers), window, cx),
            Event::History => self.dispatch(Act::Page(History), window, cx),
            Event::Run => self.dispatch(Act::Run(Mode::Run), window, cx),
            Event::Stop => self.dispatch(Act::Stop, window, cx),
            Event::Quit => {
                if self.can_close(cx) {
                    cx.quit();
                    return;
                }
            }
        }
        if !crate::model::background_test()
            && (!matches!(event, Event::Run | Event::Stop) || self.notice.is_some())
        {
            cx.activate(true);
            window.activate_window();
        }
    }
    pub(super) fn close_window(&mut self, cx: &mut Context<Self>) -> bool {
        if self.status_bar.is_none() {
            return self.can_close(cx);
        }
        if let Err(e) = self.flush(cx) {
            self.notice = Some(format!("{e:#}"));
            cx.notify();
        } else {
            self.sync_status();
            if !crate::model::background_test() {
                cx.defer(|cx| cx.hide());
            }
        }
        false
    }
}
