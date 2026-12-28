use super::*;
use std::path::Path;

pub(super) const MAC_GUIDE: &str = "https://docs.maa.plus/zh-cn/manual/device/macos.html";
pub(super) const BLUESTACK: &str = "BlueStacks Desktop";
const AIR: &str = "BlueStacks Air";
const ADB_TOOLS: &str = "https://developer.android.com/tools/releases/platform-tools";

// An enabled Desktop configuration survives reopening the page. A generic
// ADB address or the Air shortcut alone does not opt into window management.
pub(super) fn desktop_controls(d: &model::Device, preset: Option<&str>) -> bool {
    d.bluestacks() || (!d.play() && d.launch.is_empty() && preset == Some(BLUESTACK))
}

pub(super) fn resolution_hint(client: &str) -> &'static str {
    if client == "YoStarEN" {
        "美服需要横屏 1920×1080。请让游戏铺满安卓桌面，Mac 窗口可以自由缩放。"
    } else {
        "推荐横屏 1280×720 或 1920×1080。请让游戏铺满安卓桌面，Mac 窗口可以自由缩放。"
    }
}

#[derive(Default)]
pub(super) struct Scan {
    pub(super) text: String,
    pub(super) running: bool,
    pub(super) bad: bool,
    pub(super) online: Vec<String>,
    id: Option<uuid::Uuid>,
}
impl Desktop {
    pub(super) fn detect_devices(&mut self, cx: &mut Context<Self>) {
        let device = self.profile().device.clone();
        if device.play() {
            return;
        }
        let (path, address) = (device.adb, device.address);
        if self.scan.running {
            return;
        }
        let id = uuid::Uuid::new_v4();
        self.scan = Scan {
            running: true,
            text: format!("正在检测 {address}…"),
            id: Some(id),
            ..Default::default()
        };
        cx.spawn(async move |weak, cx| {
            let result = cx
                .background_executor()
                .spawn(async move { crate::adb::detect(&path, &address) })
                .await;
            let _ = weak.update(cx, |ui, cx| {
                if ui.scan.id != Some(id) {
                    return;
                }
                ui.scan = Scan {
                    text: result.text,
                    online: result.online,
                    bad: result.bad,
                    ..Default::default()
                };
                if ui.scan.bad {
                    ui.service.fail(ui.scan.text.clone());
                } else {
                    ui.service.log(ui.scan.text.clone());
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub(super) fn adb_scan_row(&self, cx: &Context<Self>) -> Div {
        let p = self.palette;
        let mut line = row().gap_2().flex_wrap().child(button(
            "detect",
            if self.scan.running {
                "检测中…"
            } else {
                "连接并检测 ADB"
            },
            Act::Detect,
            p,
            cx,
        ));
        for (i, address) in self.scan.online.iter().enumerate() {
            line = line.child(
                button(
                    format!("addr-{i}"),
                    address.clone(),
                    Act::Address(address.clone()),
                    p,
                    cx,
                )
                .when(*address == self.profile().device.address, |s| {
                    s.bg(rgb(p.soft)).text_color(rgb(p.accent))
                }),
            );
        }
        col()
            .gap_2()
            .flex_none()
            .child(line)
            .when(!self.scan.text.is_empty(), |s| {
                s.child(txt(
                    self.scan.text.clone(),
                    12.,
                    if self.scan.bad { p.danger } else { p.muted },
                ))
            })
    }

    pub(super) fn connection_fields(
        &mut self,
        guide: bool,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) -> Div {
        let d = self.profile().device.clone();
        let p = self.palette;
        let mut pane = col()
            .gap_3()
            .flex_none()
            .child(strong("游戏区服", 13., p.ink))
            .child(choices(
                "client",
                &d.client,
                &[
                    ("Official", "官服"),
                    ("Bilibili", "B 服"),
                    ("YoStarEN", "美服"),
                    ("YoStarJP", "日服"),
                    ("YoStarKR", "韩服"),
                    ("txwy", "繁中服"),
                ],
                p,
                cx,
            ));
        if guide {
            let mut modes = row().gap_3();
            for (play, title, hint, symbol) in [
                (
                    false,
                    "Android / ADB",
                    "模拟器或安卓真机",
                    I::SquareTerminal,
                ),
                (true, "PlayCover", "在 Mac 上运行游戏", I::Frame),
            ] {
                let selected = play == d.play();
                let touch = if play { "MacPlayTools" } else { "maatouch" };
                modes = modes.child(
                    row()
                        .id(if play { "play" } else { "android" })
                        .gap_3()
                        .p_3()
                        .flex_1()
                        .min_w_0()
                        .rounded_lg()
                        .cursor_pointer()
                        .border_1()
                        .border_color(rgb(if selected { p.accent } else { p.line }))
                        .bg(rgb(if selected { p.soft } else { p.card }))
                        .hover(move |s| s.border_color(rgb(p.accent)))
                        .child(icon(symbol, 21.).text_color(rgb(if selected {
                            p.accent
                        } else {
                            p.muted
                        })))
                        .child(
                            col()
                                .gap_1()
                                .flex_1()
                                .min_w_0()
                                .child(strong(title, 14., p.ink))
                                .child(txt(hint, 12., p.muted).truncate()),
                        )
                        .when(selected, |s| {
                            s.child(icon(I::CircleCheck, 17.).text_color(rgb(p.accent)))
                        })
                        .on_click(cx.listener(move |this, _, w, cx| {
                            if !selected {
                                this.dispatch(Act::Choice("touch", touch), w, cx)
                            }
                        })),
                );
            }
            pane = pane.child(strong("连接方式", 13., p.ink)).child(modes);
        } else {
            pane = pane.child(strong("触控方式", 13., p.ink)).child(choices(
                "touch",
                &d.touch,
                &[
                    ("maatouch", "MaaTouch"),
                    ("MacPlayTools", "PlayCover"),
                    ("adb", "ADB"),
                    ("minitouch", "Minitouch"),
                    ("MaaFwAdb", "MaaFwAdb"),
                ],
                p,
                cx,
            ));
        }
        if !d.play() {
            let selected = if d.bluestacks() {
                Some(BLUESTACK)
            } else {
                self.emulator
            };
            let mut presets = row().flex_wrap().gap_2();
            for name in [BLUESTACK, AIR, "MuMu Pro", "Android Studio"] {
                presets = presets.child(
                    button(format!("emulator-{name}"), name, Act::Preset(name), p, cx)
                        .text_size(px(12.))
                        .h(px(28.))
                        .when(selected == Some(name), |s| {
                            s.bg(rgb(p.soft)).text_color(rgb(p.accent))
                        }),
                );
            }
            pane=pane.child(col().gap_2().child(strong("模拟器快捷设置",13.,p.ink)).child(presets)
                .child(txt(match selected{
                    Some(BLUESTACK)=>"在「设置 → 高级」开启 Android 调试。只有 Desktop 支持在蓝叠内自动切换游戏窗口。",
                    Some(AIR)=>"在「设置 → 高级」开启 Android 调试，按 Air 显示的地址连接。Air 使用普通 ADB 连接。",
                    Some("MuMu Pro")=>"在 MuMu 内开启 ADB 调试，填入当前实例显示的地址或从检测结果选择。多开时各实例端口不同。",
                    Some("Android Studio")=>"先启动虚拟设备，点「连接并检测 ADB」，再选择 emulator- 开头的序列号。",
                    _=>"快捷设置使用 MaaTouch。也可以直接填入设备地址。"
                },12.,p.muted)));
            if selected == Some(BLUESTACK) && !self.bluestacks_ports.is_empty() {
                let mut line = row()
                    .gap_2()
                    .flex_wrap()
                    .child(txt("蓝叠实例", 12., p.muted));
                for (i, addr) in self.bluestacks_ports.iter().enumerate() {
                    line = line.child(
                        button(
                            format!("bst-port-{i}"),
                            addr.clone(),
                            Act::Address(addr.clone()),
                            p,
                            cx,
                        )
                        .when(*addr == d.address, |s| {
                            s.bg(rgb(p.soft)).text_color(rgb(p.accent))
                        }),
                    );
                }
                pane = pane.child(line);
            }
        }
        pane = pane.child(self.field(
            "address",
            if d.play() {
                "连接地址 · 复制游戏标题栏方括号内的地址"
            } else {
                "连接地址或设备序列号"
            },
            &d.address,
            if d.play() {
                "localhost:端口号"
            } else {
                "127.0.0.1:5555"
            },
            window,
            cx,
        ));
        if d.play() {
            pane = pane
                .child(strong("截图方式", 13., p.ink))
                .child(choices(
                    "capture",
                    &d.capture,
                    &[
                        ("MacSCK", "系统屏幕捕捉"),
                        ("MacBGR", "优化加速"),
                        ("CompatMac", "默认兼容"),
                    ],
                    p,
                    cx,
                ))
                .child(txt(
                    if d.needs_screen_capture() {
                        "请保持游戏窗口可见。系统屏幕捕捉需要 macOS 屏幕录制权限。"
                    } else {
                        "请保持游戏窗口可见。如识别异常，可更换截图模式后再测试。"
                    },
                    12.5,
                    p.muted,
                ));
        } else {
            pane = pane.child(self.field(
                "adb",
                "ADB 可执行文件",
                &d.adb,
                "/opt/homebrew/bin/adb",
                window,
                cx,
            ));
            if !Path::new(&d.adb).is_file() {
                pane = pane.child(
                    row()
                        .gap_2()
                        .child(
                            txt(
                                "未找到 ADB。请选择模拟器自带的 adb，或安装 Android 平台工具。",
                                12.,
                                p.danger,
                            )
                            .flex_1(),
                        )
                        .child(button(
                            "get-adb",
                            "下载平台工具 ↗",
                            Act::Open(ADB_TOOLS),
                            p,
                            cx,
                        )),
                );
            }
            pane = pane.child(self.adb_scan_row(cx));
            if !guide {
                pane = pane
                    .child(flag("lite", "使用 AdbLite", d.lite, p, cx))
                    .child(flag("gzip", "兼容模式截图（Gzip）", d.gzip, p, cx));
            }
        }
        pane
    }
}

#[cfg(test)]
mod tests {
    use super::{AIR, BLUESTACK, desktop_controls, resolution_hint};
    use crate::model;

    #[test]
    fn hidden_launch_requires_an_android_launch_path() {
        let mut d: model::Device =
            serde_json::from_value(serde_json::json!({"launch":model::BLUESTACKS_APP})).unwrap();
        assert!(!d.hidden_launch());
        d.launch_hidden = true;
        assert!(d.hidden_launch());
        d.launch = "/Applications/MuMuPlayer.app".into();
        assert!(d.hidden_launch());
        d.touch = "MacPlayTools".into();
        assert!(!d.hidden_launch());
        d.touch = "adb".into();
        d.launch.clear();
        assert!(!d.hidden_launch());
    }

    #[test]
    fn bluestacks_window_controls_are_exclusive_to_desktop() {
        let mut d = model::Device {
            address: "127.0.0.1:6610".into(),
            ..Default::default()
        };
        assert!(desktop_controls(&d, Some(BLUESTACK)));
        for preset in [None, Some(AIR), Some("MuMu Pro"), Some("Android Studio")] {
            assert!(!desktop_controls(&d, preset));
        }
        for app in [
            "/Applications/BlueStacks.app",
            "/Applications/BlueStacks Air.app",
            "/Applications/MuMuPlayer.app",
        ] {
            d.launch = app.into();
            assert!(!desktop_controls(&d, Some(BLUESTACK)));
            d.clear_bluestacks();
            assert_eq!(d.launch, app);
        }
        d.launch = model::BLUESTACKS_APP.into();
        d.bluestacks_fullscreen = true;
        assert!(desktop_controls(&d, None));
        d.clear_bluestacks();
        assert!(!desktop_controls(&d, Some(AIR)));
        assert!(d.launch.is_empty() && !d.bluestacks_fullscreen);
        d.touch = "MacPlayTools".into();
        assert!(!desktop_controls(&d, Some(BLUESTACK)));
    }

    #[test]
    fn bluestacks_resolution_guidance_accounts_for_the_english_client() {
        for client in ["Official", "Bilibili", "YoStarJP", "YoStarKR", "txwy"] {
            assert!(resolution_hint(client).contains("1280×720"));
            assert!(resolution_hint(client).contains("1920×1080"));
        }
        assert!(!resolution_hint("YoStarEN").contains("1280×720"));
        assert!(resolution_hint("YoStarEN").contains("1920×1080"));
    }
}
