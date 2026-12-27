//! System permissions are requested only in response to an explicit user action.
//! Use the same bundle identity for authorization and local notification delivery.
use block2::RcBlock;
use objc2_foundation::NSString;
use objc2_user_notifications::{
    UNAuthorizationOptions, UNAuthorizationStatus as Auth, UNMutableNotificationContent,
    UNNotificationRequest, UNNotificationSettings, UNUserNotificationCenter as Center,
};
use std::{
    ptr::NonNull,
    sync::mpsc::{self, Receiver},
    time::{Duration, Instant},
};

#[link(name = "CoreGraphics", kind = "framework")]
unsafe extern "C" {
    fn CGPreflightScreenCaptureAccess() -> bool;
    fn CGRequestScreenCaptureAccess() -> bool;
}

pub fn screen_granted() -> bool {
    if crate::model::background_test() {
        return false;
    }
    // SAFETY: CoreGraphics exposes these no-argument functions on all supported versions.
    unsafe { CGPreflightScreenCaptureAccess() }
}
pub fn request_screen() -> bool {
    if crate::model::background_test() {
        return false;
    }
    // SAFETY: invoked on the application's main thread from an explicit button click.
    unsafe { CGRequestScreenCaptureAccess() }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Default)]
pub enum Status {
    #[default]
    Unknown,
    Checking,
    Ask,
    Denied,
    Allowed,
    Unbundled,
    Failed,
}

fn bundled() -> bool {
    !crate::model::background_test()
        && std::env::current_exe().is_ok_and(|p| {
            p.parent().and_then(|p| p.parent()).is_some_and(|contents| {
                contents.ends_with("Contents")
                    && contents.join("Info.plist").is_file()
                    && contents
                        .parent()
                        .and_then(|p| p.extension())
                        .is_some_and(|ext| ext == "app")
            })
        })
}

fn with_status(callback: impl Fn(Status) + Send + Sync + 'static) {
    if !bundled() {
        callback(Status::Unbundled);
        return;
    }
    let block = RcBlock::new(move |s: NonNull<UNNotificationSettings>| {
        // SAFETY: the framework supplies a non-null object valid for this callback.
        let auth = unsafe { s.as_ref() }.authorizationStatus();
        callback(match auth {
            Auth::Authorized | Auth::Provisional => Status::Allowed,
            Auth::NotDetermined => Status::Ask,
            Auth::Denied => Status::Denied,
            _ => Status::Failed,
        });
    });
    Center::currentNotificationCenter().getNotificationSettingsWithCompletionHandler(&block);
}

#[derive(Default)]
pub struct Permissions {
    pub screen: Option<bool>,
    pub notifications: Status,
    probe: Option<(Receiver<Status>, Instant)>,
}
impl Permissions {
    pub fn refresh(&mut self, needs_screen: bool) {
        self.screen = needs_screen.then(screen_granted);
        if self.probe.is_none() {
            self.check_notifications(false);
        }
    }
    pub fn check_notifications(&mut self, request: bool) {
        if !bundled() {
            self.notifications = Status::Unbundled;
            return;
        }
        let (tx, rx) = mpsc::channel();
        self.notifications = Status::Checking;
        self.probe = Some((rx, Instant::now()));
        if request {
            let block = RcBlock::new(
                move |granted: objc2::runtime::Bool, error: *mut objc2_foundation::NSError| {
                    let _ = tx.send(if !error.is_null() {
                        Status::Failed
                    } else if granted.as_bool() {
                        Status::Allowed
                    } else {
                        Status::Denied
                    });
                },
            );
            Center::currentNotificationCenter().requestAuthorizationWithOptions_completionHandler(
                UNAuthorizationOptions::Alert,
                &block,
            );
        } else {
            with_status(move |s| {
                let _ = tx.send(s);
            });
        }
    }
    pub fn poll(&mut self) -> bool {
        let Some((rx, started)) = &self.probe else {
            return false;
        };
        match rx.try_recv() {
            Ok(s) => self.notifications = s,
            Err(mpsc::TryRecvError::Empty) if started.elapsed() < Duration::from_secs(90) => {
                return false;
            }
            Err(_) => self.notifications = Status::Failed,
        }
        self.probe = None;
        true
    }
}
pub fn notify(text: &str) {
    let body = text.to_owned();
    with_status(move |status| {
        if status != Status::Allowed {
            return;
        }
        let content = UNMutableNotificationContent::new();
        content.setTitle(&NSString::from_str("MaaMac"));
        content.setBody(&NSString::from_str(&body));
        let id = NSString::from_str(&uuid::Uuid::new_v4().to_string());
        let req = UNNotificationRequest::requestWithIdentifier_content_trigger(&id, &content, None);
        Center::currentNotificationCenter()
            .addNotificationRequest_withCompletionHandler(&req, None);
    });
}
