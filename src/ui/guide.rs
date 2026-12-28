//! Resumable first-run setup. Changing steps never starts a game task.
use super::*;
use super::{dashboard::client_name, device::MAC_GUIDE};
use crate::permission::Status;
use gpui_component::scroll::ScrollableElement;

const STEPS: [(Step, &str, &str); 5] = [
    (Step::Welcome, "欢迎", "认识 MaaMac"),
    (Step::Runtime, "核心与资源", "安装并同步活动关卡"),
    (Step::Device, "游戏与设备", "选择区服与连接方式"),
    (Step::Permissions, "系统权限", "只开启需要的权限"),
    (Step::Test, "连接与验证", "检查当前配置"),
];
const SCREEN_SETTINGS: &str =
    "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture";
const NETWORK_SETTINGS: &str =
    "x-apple.systempreferences:com.apple.preference.security?Privacy_LocalNetwork";
const NOTIFICATION_SETTINGS: &str =
    "x-apple.systempreferences:com.apple.Notifications-Settings.extension?id=local.maamac.desktop";

fn card(p: Palette) -> Div {
    panel(p).p_5().gap_3().flex_none()
}
fn line(symbol: I, name: &str, detail: &str, p: Palette) -> Div {
    row()
        .gap_3()
        .min_w_0()
        .flex_none()
        .child(
            row()
                .justify_center()
                .size(px(36.))
                .flex_none()
                .rounded_lg()
                .bg(rgb(p.soft))
                .child(icon(symbol, 18.).text_color(rgb(p.accent))),
        )
        .child(
            col()
                .gap_1()
                .flex_1()
                .min_w_0()
                .child(strong(name.to_owned(), 14., p.ink))
                .child(txt(detail.to_owned(), 12.5, p.muted)),
        )
}
fn subdued(s: &str, p: Palette) -> Div {
    txt(s.to_owned(), 12., p.muted)
        .bg(rgb(p.tint))
        .rounded_md()
        .px_2()
        .py_1()
        .flex_none()
}

impl Desktop {
    pub(super) fn refresh_permissions(&mut self) {
        self.permissions
            .refresh(self.profile().device.needs_screen_capture());
    }
    pub(super) fn go_to(&mut self, step: Step, cx: &mut Context<Self>) -> Result<()> {
        self.flush(cx)?;
        let mut next = self.settings.clone();
        next.onboarding = step;
        next.save(&home())?;
        self.settings = next;
        self.reset_fields();
        self.guide_scroll = Default::default();
        self.confirm = None;
        if step == Step::Permissions {
            self.refresh_permissions();
        }
        if step == Step::Complete {
            self.page = Queue;
            self.raw = false;
            if let Some(index) = self.profile().tasks.iter().position(|t| t.kind == "Fight") {
                self.selected = index;
            }
        }
        Ok(())
    }
    fn guide_rail(&self, pos: usize, cx: &Context<Self>) -> Div {
        let p = self.palette;
        let mut rail = col()
            .w(px(267.))
            .flex_none()
            .h_full()
            .px_5()
            .pb_6()
            .pt(px(62.))
            .bg(rgb(if self.settings.dark {
                0x182925
            } else {
                0xe7f3f0
            }))
            .border_r_1()
            .border_color(rgb(p.line))
            .child(
                row()
                    .gap_3()
                    .px_2()
                    .mb_3()
                    .child(
                        row()
                            .bg(rgb(p.solid))
                            .size(px(39.))
                            .rounded(px(12.))
                            .justify_center()
                            .child(icon(I::Bot, 25.).text_color(rgb(0xffffff))),
                    )
                    .child(strong("MaaMac", 21., p.ink)),
            )
            .child(txt("初始化向导", 12., p.muted).px_2().mt_6().mb_3());
        for (i, &(step, title, detail)) in STEPS.iter().enumerate() {
            let current = pos == i;
            let prior = pos > i
                && match step {
                    Step::Runtime => {
                        self.service.installed.active.ready()
                            && self
                                .index
                                .calendar(&self.profile().device.client)
                                .has_feed()
                    }
                    Step::Permissions => {
                        !self.profile().device.needs_screen_capture()
                            || self.permissions.screen == Some(true)
                    }
                    _ => true,
                };
            let label = if current { p.accent } else { p.ink };
            let badge = row()
                .size(px(27.))
                .justify_center()
                .rounded_full()
                .bg(rgb(if current { p.solid } else { p.card }))
                .when(prior, |s| {
                    s.child(icon(I::Check, 15.).text_color(rgb(p.accent)))
                })
                .when(!prior, |s| {
                    s.child(strong(
                        (i + 1).to_string(),
                        13.,
                        if current { 0xffffff } else { p.muted },
                    ))
                });
            rail = rail.child(
                row()
                    .id(("setup-step", i))
                    .h(px(67.))
                    .mb_1()
                    .flex_none()
                    .gap_3()
                    .px_3()
                    .rounded(px(12.))
                    .when(current, |s| s.bg(rgb(p.card)).shadow_sm())
                    .when(!current, |s| {
                        s.cursor_pointer()
                            .hover(move |s| s.bg(rgb(p.card)))
                            .on_click(cx.listener(move |this, _, w, cx| {
                                this.dispatch(Act::Guide(step), w, cx)
                            }))
                    })
                    .child(badge)
                    .child(
                        col()
                            .gap_1()
                            .child(strong(title, 14., label))
                            .child(txt(detail, 12., p.muted)),
                    ),
            );
        }
        rail.child(div().flex_1())
            .child(txt("进度保存在此 Mac 上", 12., p.muted).px_2().mb_1())
            .child(
                txt(
                    format!("MaaMac  {}", env!("CARGO_PKG_VERSION")),
                    12.,
                    p.muted,
                )
                .px_2(),
            )
    }

    pub(super) fn guide(&mut self, window: &mut Window, cx: &mut Context<Self>) -> Div {
        let step = self.settings.onboarding;
        let pos = STEPS.iter().position(|&(s, _, _)| s == step).unwrap_or(0);
        let p = self.palette;
        let (title, desc) = match step {
            Step::Welcome => (
                "欢迎使用 MaaMac",
                "先准备运行环境，再连接你的设备。所有设置都可以稍后修改。",
            ),
            Step::Runtime => (
                "准备核心与游戏资源",
                "MaaCore 负责识别和执行任务。活动关卡与掉落材料会随资源更新。",
            ),
            Step::Device => (
                "连接你的游戏",
                "选择当前配置使用的区服和设备。其他配置可以使用不同的连接方式。",
            ),
            Step::Permissions => (
                "管理系统权限",
                "根据你的连接方式按需授权。你可以随时返回这里重新检查。",
            ),
            Step::Test => (
                "检查连接与任务队列",
                "两项检查都不会开始作战。请在运行任务前确认设备与任务参数。",
            ),
            Step::Complete => unreachable!(),
        };
        let top = row()
            .gap_2()
            .h(px(56.))
            .flex_none()
            .child(txt(
                format!("第 {} 步，共 {} 步", pos + 1, STEPS.len()),
                12.,
                p.muted,
            ))
            .child(div().flex_1())
            .when(step != Step::Test, |s| {
                s.child(
                    button("skip-guide", "稍后设置", Act::SkipGuide, p, cx)
                        .text_color(rgb(p.muted))
                        .bg(gpui::transparent_black()),
                )
            });
        let mut contents = col()
            .id(("guide-body", pos))
            .track_scroll(&self.guide_scroll)
            .flex_1()
            .min_h_0()
            .overflow_y_scroll()
            .gap_4()
            .py_4()
            .child(
                col()
                    .gap_2()
                    .mb_1()
                    .flex_none()
                    .child(strong(title, 25., p.ink))
                    .child(txt(desc, 14., p.muted)),
            );
        contents = match step {
            Step::Welcome => contents.child(self.welcome(cx)),
            Step::Runtime => contents.child(self.runtime_setup(cx)),
            Step::Device => contents
                .child(card(p).child(self.connection_fields(true, window, cx)))
                .child(
                    row()
                        .flex_none()
                        .child(txt("不同模拟器的地址与端口可能不同。", 12., p.muted).flex_1())
                        .child(button(
                            "device-help",
                            "官方设备指南 ↗",
                            Act::Open(MAC_GUIDE),
                            p,
                            cx,
                        )),
                ),
            Step::Permissions => contents.child(self.privacy(cx)),
            Step::Test => contents.child(self.diagnostics(cx)),
            Step::Complete => unreachable!(),
        };
        let mut footer = col()
            .gap_2()
            .py_4()
            .flex_none()
            .border_t_1()
            .border_color(rgb(p.line));
        if let Some(error) = &self.notice {
            footer = footer.child(
                row()
                    .gap_2()
                    .child(txt(error.clone(), 12.5, p.danger).flex_1())
                    .when(self.dirty, |s| {
                        s.child(button("revert-form", "撤销编辑", Act::Discard, p, cx))
                    })
                    .child(glyph("hide-notice", I::Close, Act::Dismiss, p, cx)),
            );
        }
        let busy = self.service.active.is_some() || !self.service.waiting.is_empty();
        let mut controls = row()
            .gap_3()
            .when(pos > 0, |s| {
                s.child(
                    button("back-guide", "上一步", Act::Guide(STEPS[pos - 1].0), p, cx).h(px(35.)),
                )
            })
            .child(div().flex_1());
        if busy {
            controls = controls
                .when(step != Step::Runtime, |r| {
                    r.child(
                        txt(self.service.status.clone(), 12., p.accent)
                            .min_w_0()
                            .truncate()
                            .max_w(relative(0.42)),
                    )
                })
                .when(self.service.active.is_some(), |s| {
                    s.child(button("stop-guide", "停止", Act::Stop, p, cx))
                });
        }
        let next = STEPS.get(pos + 1).map_or(Step::Complete, |t| t.0);
        let label = match step {
            Step::Welcome => "开始设置",
            Step::Runtime if !self.service.installed.active.ready() => "先配置设备",
            Step::Test => "进入任务队列",
            _ => "下一步",
        };
        controls = controls.child(
            primary("next-guide", label, Act::Guide(next), p, cx)
                .px_5()
                .h(px(36.))
                .gap_2()
                .child(icon(I::ArrowRight, 15.)),
        );
        row()
            .size_full()
            .items_start()
            .bg(rgb(p.bg))
            .text_color(rgb(p.ink))
            .text_size(px(14.))
            .font_family(".AppleSystemUIFont")
            .child(self.guide_rail(pos, cx))
            .child(
                col()
                    .flex_1()
                    .h_full()
                    .min_w_0()
                    .px_8()
                    .items_center()
                    .child(
                        col()
                            .size_full()
                            .max_w(px(720.))
                            .child(top)
                            .child(
                                col()
                                    .relative()
                                    .flex_1()
                                    .min_h_0()
                                    .child(contents)
                                    .vertical_scrollbar(&self.guide_scroll),
                            )
                            .child(footer.child(controls)),
                    ),
            )
    }
    fn welcome(&self, cx: &Context<Self>) -> Div {
        let p = self.palette;
        let installed = self.service.installed.active.ready();
        let profile = self.profile();
        let existing = self.settings.profiles.len() > 1 || installed;
        let mut content = col().gap_4().flex_none().child(
            card(p)
                .gap_5()
                .p_6()
                .child(line(
                    I::GitHub,
                    "准备运行环境",
                    if installed {
                        "已检测到本机的 MaaCore，将沿用现有安装。"
                    } else {
                        "从 GitHub 获取官方 MaaCore，校验后同步游戏资源与活动清单。"
                    },
                    p,
                ))
                .child(divider(p))
                .child(line(
                    I::Frame,
                    "选择模拟器或 PlayCover",
                    "按区服显示正在开放的活动。支持下拉选关，也可以直接输入关卡编号。",
                    p,
                ))
                .child(divider(p))
                .child(line(
                    I::Calendar,
                    "按配置管理任务与定时",
                    "设备、选关、任务顺序和定时分别保存。新配置默认不开启定时。",
                    p,
                )),
        );
        if existing {
            content = content.child(
                row().gap_3().child(pill("沿用现有配置", p)).child(
                    txt(
                        format!(
                            "当前配置「{}」 · {}",
                            profile.name,
                            client_name(&profile.device.client)
                        ),
                        13.,
                        p.muted,
                    )
                    .flex_1()
                    .truncate(),
                ),
            );
        }
        let timers = self
            .settings
            .profiles
            .iter()
            .any(|pr| pr.timers.iter().any(|t| t.enabled));
        content.child(card(p).gap_2().child(row().gap_2().child(strong("你的本地数据",14.,p.ink).flex_1())
                .child(button("data-dir","查看目录",Act::Reveal(""),p,cx).h(px(27.))))
            .child(txt("配置和运行记录保存在此 Mac 上。连接设备前无需输入游戏密码。初始化向导不会主动执行游戏任务。",12.5,p.muted))
            .when(timers,|s|s.child(txt("已有定时仍按原计划运行，向导不会更改它们。",12.5,p.danger))))
    }
    fn runtime_setup(&self, cx: &Context<Self>) -> Div {
        let p = self.palette;
        let rt = &self.service.installed.active;
        let ready = rt.ready();
        let menu = self
            .index
            .menu(&self.profile().device.client, chrono::Utc::now());
        let feed = self
            .index
            .calendar(&self.profile().device.client)
            .has_feed();
        let busy = self
            .service
            .active
            .iter()
            .chain(&self.service.waiting)
            .any(|j| matches!(j, Job::Update(..)));
        let resource = if ready {
            format!("资源版本  ·  {}", rt.version())
        } else {
            "随核心安装，后续可单独同步".into()
        };
        let mut list = card(p)
            .gap_4()
            .child(
                line(
                    I::GitHub,
                    "官方 MaaCore",
                    "下载后核对 GitHub 的 SHA-256。",
                    p,
                )
                .child(if ready {
                    pill(rt.core.clone(), p)
                } else {
                    subdued("未安装", p)
                }),
            )
            .child(self.channel_picker(cx))
            .child(divider(p))
            .child(line(I::Inbox, "游戏资源", &resource, p).child(if ready {
                pill("已安装", p)
            } else {
                subdued("待安装", p)
            }))
            .child(divider(p))
            .child(line(I::Map, "活动关卡", &menu.summary, p).child(if feed {
                pill("已同步", p)
            } else {
                subdued("待同步", p)
            }));
        if busy {
            list = list.child(self.update_progress().bg(rgb(p.soft)).p_3().rounded_lg());
        } else {
            if let Some(error) = &self.service.runtime_error {
                list = list.child(txt(error.clone(), 12., p.danger));
            }
            let label = if self.service.runtime_error.is_some() {
                "重新准备"
            } else if !ready {
                "安装核心并同步资源"
            } else if rt.channel() != self.settings.core_channel {
                "检查核心并同步资源"
            } else if !feed {
                "同步活动与资源"
            } else {
                "重新同步资源"
            };
            list = list.child(
                row()
                    .gap_2()
                    .child(
                        txt(
                            if ready && feed {
                                "当前环境可以使用。"
                            } else {
                                "需要联网。可先设置设备，稍后再安装。"
                            },
                            12.5,
                            p.muted,
                        )
                        .flex_1(),
                    )
                    .child(primary("prepare", label, Act::Update(Update::Setup), p, cx)),
            );
        }
        col().gap_4().flex_none().child(list).child(
            card(p)
                .gap_1()
                .child(strong("自动更新", 14., p.ink))
                .child(flag(
                    "res",
                    "自动同步游戏资源与活动关卡",
                    self.settings.auto_resource,
                    p,
                    cx,
                ))
                .child(flag(
                    "core",
                    "按所选渠道自动更新 MaaCore",
                    self.settings.auto_core,
                    p,
                    cx,
                ))
                .child(txt(
                    format!(
                        "应用运行期间每 {} 小时检查一次，空闲时更新。",
                        self.settings.update_hours
                    ),
                    12.,
                    p.muted,
                )),
        )
    }
    fn privacy(&self, cx: &Context<Self>) -> Div {
        let p = self.palette;
        let d = &self.profile().device;
        let mut content = col().gap_3().flex_none();
        if d.needs_screen_capture() {
            let enabled = self.permissions.screen == Some(true);
            let mut controls = row().justify_end().gap_2().child(button(
                "screen-settings",
                "打开系统设置",
                Act::Open(SCREEN_SETTINGS),
                p,
                cx,
            ));
            if !enabled {
                controls = controls.child(primary(
                    "screen-ask",
                    "请求屏幕录制权限",
                    Act::RequestScreen,
                    p,
                    cx,
                ));
            }
            content=content.child(card(p)
                .child(line(I::Frame,"屏幕与系统音频录制","PlayCover 的系统截图模式用它识别游戏窗口。更改权限后可能需要重新打开 MaaMac。",p)
                    .child(if enabled{pill("已允许",p)}else{subdued("未授权",p)}))
                .child(controls));
        } else if d.play() {
            content = content.child(
                card(p).child(
                    line(
                        I::Frame,
                        "游戏画面",
                        "当前截图模式不需要向 macOS 申请屏幕录制权限。",
                        p,
                    )
                    .child(pill("无需授权", p)),
                ),
            );
        } else {
            content = content.child(
                card(p)
                    .child(line(
                        I::SquareTerminal,
                        "ADB 调试",
                        "在模拟器中打开 ADB 调试。若连接真机，请解锁设备并在设备上确认调试授权。",
                        p,
                    ))
                    .child(self.adb_scan_row(cx))
                    .child(txt(
                        "ADB 直接读取游戏画面，无需开启 Mac 屏幕录制或辅助功能。",
                        12.,
                        p.muted,
                    )),
            );
        }
        content = content.child(
            card(p).child(
                line(
                    I::Globe,
                    "本地网络",
                    "连接局域网设备时，macOS 可能询问是否允许访问。请在测试连接时确认。",
                    p,
                )
                .child(button(
                    "network-settings",
                    "系统设置",
                    Act::Open(NETWORK_SETTINGS),
                    p,
                    cx,
                )),
            ),
        );
        let (state, action) = match self.permissions.notifications {
            Status::Checking => ("正在检查", None),
            Status::Allowed => (
                "已允许",
                Some(("通知设置", Act::Open(NOTIFICATION_SETTINGS))),
            ),
            Status::Denied => (
                "已拒绝",
                Some(("打开系统设置", Act::Open(NOTIFICATION_SETTINGS))),
            ),
            Status::Unbundled => ("请从 MaaMac.app 打开", None),
            Status::Failed => ("未能读取", Some(("重新检查", Act::RefreshPermissions))),
            _ => ("未申请", Some(("请求通知权限", Act::RequestNotifications))),
        };
        let mut notifications = card(p).gap_2().child(
            line(
                I::Bell,
                "macOS 通知  ·  可选",
                "用于本机完成通知和定时提醒。Bark 和 Webhook 可在「配置管理」单独开启。",
                p,
            )
            .child(if self.permissions.notifications == Status::Allowed {
                pill(state, p)
            } else {
                subdued(state, p)
            }),
        );
        let mut options = row().gap_4().child(
            flag(
                "notify",
                "本配置任务完成后发送 macOS 通知",
                self.profile().notify,
                p,
                cx,
            )
            .flex_1(),
        );
        if let Some((label, act)) = action {
            options = options.child(button("ask-notify", label, act, p, cx));
        }
        notifications = notifications.child(options);
        if self.profile().notify
            && !matches!(
                self.permissions.notifications,
                Status::Allowed | Status::Checking
            )
        {
            notifications = notifications.child(txt(
                "系统尚未允许通知，本机通知暂时无法送达。",
                12.,
                p.danger,
            ));
        }
        content.child(notifications).child(
            row()
                .flex_none()
                .gap_3()
                .child(txt("修改系统设置后可以在这里重新检查。", 12., p.muted).flex_1())
                .child(button(
                    "refresh-access",
                    "重新检查权限",
                    Act::RefreshPermissions,
                    p,
                    cx,
                )),
        )
    }

    fn diagnostics(&self, cx: &Context<Self>) -> Div {
        let p = self.palette;
        let profile = self.profile();
        let d = &profile.device;
        let rt = &self.service.installed.active;
        let ready = rt.ready();
        let checked = self
            .service
            .check(profile, Mode::Connect)
            .is_some_and(|c| c.0)
            && self
                .service
                .check(profile, Mode::Verify)
                .is_some_and(|c| c.0);
        let busy = self.service.active.is_some() || !self.service.waiting.is_empty();
        let mut content = col().gap_3().flex_none().child(
            card(p).child(
                line(
                    I::User,
                    &profile.name,
                    &format!(
                        "{}   ·   {}   ·   {}",
                        client_name(&d.client),
                        if d.play() { "PlayCover" } else { "ADB" },
                        d.address
                    ),
                    p,
                )
                .child(button(
                    "change-device",
                    "修改设备",
                    Act::Guide(Step::Device),
                    p,
                    cx,
                )),
            ),
        );
        if !ready {
            content = content.child(
                card(p).child(
                    line(
                        I::Inbox,
                        "尚未安装运行库",
                        "安装后才能测试连接和验证任务。仍然可以先进入队列编辑配置。",
                        p,
                    )
                    .child(primary(
                        "install-now",
                        "去安装",
                        Act::Guide(Step::Runtime),
                        p,
                        cx,
                    )),
                ),
            );
        }
        for (mode, key, symbol, name, detail) in [
            (
                Mode::Connect,
                "connect-now",
                I::Frame,
                "测试连接",
                "请先打开游戏或模拟器，只检查连接与截图能力。",
            ),
            (
                Mode::Verify,
                "verify-now",
                I::CircleCheck,
                "验证队列",
                "使用 MaaCore 验证当前启用的任务参数，无需连接设备。",
            ),
        ] {
            let result = self.service.check(profile, mode);
            let checking = self
                .service
                .active
                .iter()
                .chain(&self.service.waiting)
                .any(|j| matches!(j,Job::Run(entry,m) if *m==mode && entry.id==profile.id));
            let mut header = line(symbol, name, detail, p);
            let mut panel = card(p);
            if checking {
                header = header.child(pill("检查中…", p));
            } else if ready && !busy {
                header = header.child(
                    button(
                        key,
                        if result.is_some() {
                            "重新检查"
                        } else {
                            name
                        },
                        Act::Run(mode),
                        p,
                        cx,
                    )
                    .bg(rgb(p.soft))
                    .text_color(rgb(p.accent)),
                );
            } else {
                header = header.child(subdued("待检查", p));
            }
            panel = panel.child(header);
            if let Some((ok, text)) = result {
                panel = panel.child(txt(
                    text.to_string(),
                    12.5,
                    if ok { p.accent } else { p.danger },
                ));
            }
            content = content.child(panel);
        }
        let hint = if checked {
            "当前设备与队列均已通过检查。进入队列后，可在「理智作战」里选择活动关卡。"
        } else {
            "可以稍后在「设备连接」和「任务队列」中继续检查。进入队列不会启动游戏。"
        };
        content.child(txt(hint, 13., if checked { p.accent } else { p.muted }).px_1())
    }
}
