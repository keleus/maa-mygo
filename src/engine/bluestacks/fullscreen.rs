//! BlueStacks Desktop's maximized window still has a caption. Use the
//! per-task SystemUI fullscreen action, never the macOS mouse or global wm settings.
use super::{Player, focused, log, wait};
use anyhow::{Context, Result, ensure};
use std::time::{Duration, Instant};

const CHROME: &str = r"dumpsys window | grep -oE 'mCurrentFocus=.*|mFocusedApp=.*|Embedded\{Caption of Task=[0-9]+\}, frame=\[Rect\([^)]*\)\]|Additional view container of Task=[0-9]+, frame=\[Rect\([^)]*\)\]' | sort -u";
// Only the target system row leaves Android. Text, labels and the order of the menu
// are locale-dependent. The caption itself is an embedded, windowless view.
const FULLSCREEN_ROW: &str = r#"uiautomator dump --windows /dev/tty | tr '>' '\n' | grep -F 'resource-id="com.android.systemui:id/window_state_fullscreen_row"'"#;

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
    fullscreen: bool,
    caption: Option<Rect>,
    menu: Option<Rect>,
}

impl Window {
    fn parse(text: &str, package: &str) -> Option<Self> {
        let focus = text
            .lines()
            .find(|s| s.starts_with("mCurrentFocus=Window{"))?;
        let app = text
            .lines()
            .find(|s| s.starts_with("mFocusedApp=ActivityRecord{"))?;
        if !focused(focus, package) || !focused(app, package) {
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
            || !(has("mode=fullscreen") || has("mode=freeform"))
        {
            return None;
        }
        let bounds = |kind: String| {
            let prefix = format!("{kind}, frame=[Rect(");
            let mut hits = text.lines().filter_map(|s| s.strip_prefix(&prefix));
            let first = hits.next()?.strip_suffix(")]")?;
            if hits.next().is_some() {
                return None;
            }
            Rect::parse(first, " - ")
        };
        Some(Self {
            task,
            fullscreen: has("mode=fullscreen"),
            caption: bounds(format!("Embedded{{Caption of Task={task}}}")),
            menu: bounds(format!("Additional view container of Task={task}")),
        })
    }

    fn fullscreen_button(&self, xml: &str) -> Option<(u32, u32)> {
        let mut rows = xml.lines().filter(|l| {
            [
                r#"resource-id="com.android.systemui:id/window_state_fullscreen_row""#,
                r#"package="com.android.systemui""#,
                r#"clickable="true""#,
                r#"enabled="true""#,
            ]
            .iter()
            .all(|attr| l.split_whitespace().any(|w| w == *attr))
        });
        let row = rows.next()?;
        if rows.next().is_some() {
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
        let launcher = self.shell(&["pm", "path", "com.bluestacks.polaris"])?;
        ensure!(
            launcher.success && launcher.text.contains("package:"),
            "无法确认蓝叠 Desktop 桌面"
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
                menu.task == win.task && menu.caption == win.caption && menu.menu.is_some(),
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
