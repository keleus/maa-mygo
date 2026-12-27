//! BlueStacks Desktop's maximized window still has a caption. Use the
//! per-task SystemUI fullscreen action, never the macOS mouse or global wm settings.
use super::{Player, focused, has_component, log, wait};
use anyhow::{Context, Result, ensure};
use std::time::{Duration, Instant};

const CHROME: &str = r"dumpsys window | grep -oE 'mCurrentFocus=.*|mFocusedApp=.*|Embedded\{Caption of Task=[0-9]+\}, frame=\[Rect\([^)]*\)\]|Additional view container of Task=[0-9]+, frame=\[Rect\([^)]*\)\]' | sort -u";
// Only the target system row leaves Android. Text, labels and the order of the menu
// are locale-dependent. The caption itself is an embedded, windowless view.
// In a non-interactive adb shell /dev/tty bypasses the pipe entirely.
const FULLSCREEN_ROW: &str = r#"uiautomator dump --windows /dev/stdout | tr '>' '\n' | grep -F 'resource-id="com.android.systemui:id/window_state_fullscreen_row"'"#;

#[derive(Clone, Copy, Debug, PartialEq)]
struct Rect {
    x: u32,
    y: u32,
    right: u32,
    bottom: u32,
}

impl Rect {
    fn parse(value: &str, separator: &str) -> Option<Self> {
        fn pair(value: &str) -> Option<(u32, u32)> {
            let (a, b) = value.split_once(',')?;
            Some((
                a.trim().parse::<u16>().ok()?.into(),
                b.trim().parse::<u16>().ok()?.into(),
            ))
        }
        let (start, end) = value.split_once(separator)?;
        let (x, y) = pair(start)?;
        let (right, bottom) = pair(end)?;
        (x < right && y < bottom).then_some(Self {
            x,
            y,
            right,
            bottom,
        })
    }

    fn contains(&self, inner: Self) -> bool {
        self.x <= inner.x
            && self.y <= inner.y
            && self.right >= inner.right
            && self.bottom >= inner.bottom
    }

    fn menu_button(self) -> Option<(u32, u32)> {
        let height = self.bottom - self.y;
        // Desktop 16 uses three square buttons (minimize, window state, close)
        // on the right edge of the Android caption, scaled with display density.
        ((20..=160).contains(&height) && self.right - self.x >= 8 * height)
            .then(|| (self.right - 3 * height / 2, self.y + height / 2))
    }
}

#[derive(Clone, Debug, PartialEq)]
struct Window {
    task: u32,
    focus: String,
    fullscreen: bool,
    caption: Option<Rect>,
    menu: Option<Rect>,
}

impl Window {
    fn parse(text: &str, package: &str) -> Option<Self> {
        let focus = text
            .lines()
            .find(|s| s.starts_with("mCurrentFocus=Window{"))?;
        let mut apps = text.lines().filter(|s| s.starts_with("mFocusedApp="));
        let app = apps.next()?;
        if !focused(text, package)
            || apps.next().is_some()
            || !app.starts_with("mFocusedApp=ActivityRecord{")
            || !has_component(app, package)
        {
            return None;
        }
        let task: u32 = app.rsplit_once(" t")?.1.strip_suffix('}')?.parse().ok()?;
        let record = text
            .lines()
            .map(str::trim)
            .find(|s| s.starts_with("* Task{"))?;
        let has = |token: &str| record.split_whitespace().any(|w| w == token);
        if !has(&format!("#{task}"))
            || !has("visible=true")
            || !has("type=standard")
            || !record.split_whitespace().any(|w| {
                w.strip_prefix("A=")
                    .and_then(|name| name.split_once(':'))
                    .is_some_and(|(_, p)| p == package)
            })
            || has("mode=fullscreen") == has("mode=freeform")
        {
            return None;
        }
        let bounds = |kind: String| {
            let prefix = format!("{kind}, frame=[Rect(");
            let mut hits = text.lines().filter_map(|s| s.strip_prefix(&prefix));
            let Some(first) = hits.next() else {
                return Some(None);
            };
            if hits.next().is_some() {
                return None;
            }
            Rect::parse(first.strip_suffix(")]")?, " - ").map(Some)
        };
        Some(Self {
            task,
            focus: focus.to_owned(),
            fullscreen: has("mode=fullscreen"),
            caption: bounds(format!("Embedded{{Caption of Task={task}}}"))?,
            menu: bounds(format!("Additional view container of Task={task}"))?,
        })
    }

    fn fullscreen_button(&self, xml: &str) -> Option<(u32, u32)> {
        let mut rows = xml.lines().filter(|l| {
            l.contains(r#"resource-id="com.android.systemui:id/window_state_fullscreen_row""#)
        });
        let row = rows.next()?;
        if rows.next().is_some()
            || !row.trim_start().starts_with("<node ")
            || ![
                r#"package="com.android.systemui""#,
                r#"clickable="true""#,
                r#"enabled="true""#,
            ]
            .iter()
            .all(|attr| row.split_whitespace().any(|w| w == *attr))
        {
            return None;
        }
        let value = row.split_once(" bounds=\"[")?.1.split_once("]\"")?.0;
        let rect = Rect::parse(value, "][")?;
        self.menu?
            .contains(rect)
            .then_some(((rect.x + rect.right) / 2, (rect.y + rect.bottom) / 2))
    }

    fn ready(&self) -> bool {
        self.fullscreen && self.caption.is_none() && self.menu.is_none()
    }
}

impl Player<'_> {
    fn window(&self, package: &str) -> Result<Window> {
        let query = format!(
            r"dumpsys activity activities {package} | grep -E '^ *\* Task\{{' | head -1; {CHROME}"
        );
        let result = self.shell(&[&query])?;
        Window::parse(&result.text, package)
            .filter(|_| result.success)
            .context("无法确认前台方舟窗口，已停止窗口操作")
    }

    fn press_chrome(&self, package: &str, window: &Window, (x, y): (u32, u32)) -> Result<()> {
        ensure!(
            &self.window(package)? == window,
            "前台窗口已变化，已取消全屏操作"
        );
        let result = self.shell(&["input", "tap", &x.to_string(), &y.to_string()])?;
        ensure!(result.success, "蓝叠窗口操作失败");
        Ok(())
    }

    pub(super) fn fullscreen(&self, package: &str) -> Result<()> {
        let deadline = self.deadline.min(Instant::now() + Duration::from_secs(15));
        let mut win = self.window(package)?;
        if win.ready() {
            log("明日方舟已全屏");
            return Ok(());
        }
        ensure!(
            !win.fullscreen && win.caption.is_some(),
            "蓝叠窗口正在变化，请稍后重试"
        );
        if win.menu.is_none() {
            let point = win
                .caption
                .and_then(Rect::menu_button)
                .context("找不到蓝叠标题栏")?;
            log("打开蓝叠窗口菜单");
            self.press_chrome(package, &win, point)?;
            wait(deadline, "蓝叠窗口菜单")?;
            let menu = self.window(package)?;
            ensure!(
                menu.task == win.task
                    && menu.focus == win.focus
                    && !menu.fullscreen
                    && menu.caption == win.caption
                    && menu.menu.is_some(),
                "未找到方舟对应的蓝叠窗口菜单"
            );
            win = menu;
        }
        let row = self.shell(&[FULLSCREEN_ROW])?;
        let button = win
            .fullscreen_button(&row.text)
            .filter(|_| row.success)
            .context("无法确认系统菜单的全屏按钮")?;
        self.press_chrome(package, &win, button)?;
        loop {
            wait(deadline, "方舟全屏")?;
            let current = self.window(package)?;
            ensure!(current.task == win.task, "游戏窗口已切换");
            if current.ready() {
                log("明日方舟已切换至蓝叠全屏");
                return Ok(());
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    const GAME: &str = "com.hypergryph.arknights";
    const STATUS: &str = "* Task{ac092f #7 type=standard A=10118:com.hypergryph.arknights U=0 visible=true visibleRequested=true mode=freeform translucent=false sz=1}
mCurrentFocus=Window{130b37b u0 com.hypergryph.arknights/com.u8.sdk.U8UnityContext}
mFocusedApp=ActivityRecord{2953939 u0 com.hypergryph.arknights/com.u8.sdk.U8UnityContext t7}";
    const CAPTION: &str = "Embedded{Caption of Task=7}, frame=[Rect(269, 113 - 1651, 161)]";
    const MENU: &str = "Additional view container of Task=7, frame=[Rect(1479, 161 - 1680, 473)]";
    const ROW: &str = r#"<node index="0" resource-id="com.android.systemui:id/window_state_fullscreen_row" package="com.android.systemui" clickable="true" enabled="true" bounds="[1491,173][1668,245]"/"#;

    #[test]
    fn matches_the_window_menu_by_task_and_system_resource() {
        let state = format!("{STATUS}\n{CAPTION}\n{MENU}");
        let window = Window::parse(&state, GAME).unwrap();
        assert!(!window.ready());
        assert_eq!(window.caption.unwrap().menu_button(), Some((1579, 137)));
        assert_eq!(window.fullscreen_button(ROW), Some((1579, 209)));
        for bad in [
            ROW.replace("systemui:id", "launcher:id"),
            ROW.replace("fullscreen_row", "maximized_row"),
            ROW.replace("true", "false"),
            ROW.replace("1491", "1478"),
            ROW.replace("245", "173"),
            format!("{ROW}\n{ROW}"),
        ] {
            assert!(window.fullscreen_button(&bad).is_none());
        }
        let wrong_task = Window::parse(
            &state.replace("container of Task=7,", "container of Task=70,"),
            GAME,
        )
        .unwrap();
        assert!(wrong_task.fullscreen_button(ROW).is_none());
    }

    #[test]
    fn maximized_and_changing_windows_are_not_fullscreen() {
        let maximized =
            format!("{STATUS}\nEmbedded{{Caption of Task=7}}, frame=[Rect(0, 0 - 1920, 48)]");
        assert!(!Window::parse(&maximized, GAME).unwrap().ready());
        let fullscreen = STATUS.replace("freeform", "fullscreen");
        assert!(Window::parse(&fullscreen, GAME).unwrap().ready());
        for extra in [CAPTION, MENU] {
            assert!(
                !Window::parse(&format!("{fullscreen}\n{extra}"), GAME)
                    .unwrap()
                    .ready()
            );
        }
        assert!(Window::parse(&format!("{fullscreen}\n{CAPTION}\n{CAPTION}"), GAME).is_none());
        assert!(
            Window::parse(
                &format!("{fullscreen}\n{}", CAPTION.replace("269", "-1")),
                GAME
            )
            .is_none()
        );
    }

    #[test]
    fn wrong_or_ambiguous_focus_prevents_any_taps() {
        for bad in [
            STATUS.replace("#7 ", "#70 "),
            STATUS.replace("visible=true", "visible=false"),
            STATUS.replace("mode=freeform", "mode=multi-window"),
            STATUS.replace("10118:com.", "10118:other."),
            STATUS.replacen("arknights/", "arknights.bilibili/", 1),
            STATUS.replace(" t7}", " t8}"),
            format!("{STATUS}\nmCurrentFocus=null"),
            format!("{STATUS}\nmFocusedApp=null"),
        ] {
            assert!(Window::parse(&bad, GAME).is_none(), "{bad}");
        }
    }
}
