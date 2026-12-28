//! Launch Services requests a hidden launch first. Some emulator launchers
//! create a separate player. Only minimize its verified main window, and
//! never request Accessibility access or activate an app to find a window.
use super::{Device, log, stopped};
use objc2_foundation::NSString;
use std::{ffi::c_void, time::SystemTime};

type Ref = *const c_void;
#[link(name = "ApplicationServices", kind = "framework")]
unsafe extern "C" {
    fn AXIsProcessTrusted() -> bool;
    fn AXUIElementCreateApplication(pid: i32) -> Ref;
    fn AXUIElementCopyAttributeValue(element: Ref, key: &NSString, value: *mut Ref) -> i32;
    fn AXUIElementSetAttributeValue(element: Ref, key: &NSString, value: Ref) -> i32;
}
#[link(name = "CoreFoundation", kind = "framework")]
unsafe extern "C" {
    static kCFBooleanTrue: Ref;
    fn CFRelease(value: Ref);
}

fn minimize(pid: i32) -> bool {
    // SAFETY: AXMainWindow is an AXUIElement. NSString is toll-free
    // bridged with CFString. Release each owned Create/Copy result once.
    unsafe {
        if !AXIsProcessTrusted() {
            return false;
        }
        let app = AXUIElementCreateApplication(pid);
        if app.is_null() {
            return false;
        }
        let mut window = std::ptr::null();
        let status =
            AXUIElementCopyAttributeValue(app, &NSString::from_str("AXMainWindow"), &mut window);
        CFRelease(app);
        if status != 0 || window.is_null() {
            return false;
        }
        let ok = AXUIElementSetAttributeValue(
            window,
            &NSString::from_str("AXMinimized"),
            kCFBooleanTrue,
        ) == 0;
        CFRelease(window);
        ok
    }
}

pub(super) fn new_player(device: &Device, since: SystemTime) {
    if !device.hidden_launch() || crate::model::background_test() || stopped() {
        return;
    }
    objc2::rc::autoreleasepool(|_| {
        let Ok(app) = crate::completion::new_player(device, since, stopped) else {
            log("已请求后台启动，无法确认新实例，保留窗口状态");
            return;
        };
        if stopped() || app.isTerminated() {
            return;
        }
        if minimize(app.processIdentifier()) {
            log("新启动的模拟器窗口已最小化");
        } else if app.isHidden() || app.hide() {
            log("模拟器在后台隐藏运行");
        } else {
            log("模拟器未接受隐藏窗口请求");
        }
    });
}
