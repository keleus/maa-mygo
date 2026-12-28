use super::*;

fn card(p: Palette) -> Div {
    panel(p).p_5().gap_3().flex_none()
}
fn title_line(title: &'static str, subtitle: &str, p: Palette) -> Div {
    row()
        .gap_3()
        .child(section(title, subtitle, p).flex_1().min_w_0())
}
fn pair(label: &str, value: &str, p: Palette) -> Div {
    row()
        .gap_3()
        .child(txt(label.to_owned(), 13., p.muted).w(px(125.)))
        .child(strong(value.to_owned(), 13., p.ink).flex_1().truncate())
}

impl Desktop {
    pub(super) fn pages(&mut self, window: &mut Window, cx: &mut Context<Self>) -> Stateful<Div> {
        let p = self.palette;
        let profile = self.profile().clone();
        let body = col()
            .id(SharedString::from(format!(
                "page-{:?}-{}",
                self.page, self.settings.selected
            )))
            .flex_1()
            .min_h_0()
            .overflow_y_scroll()
            .gap_3()
            .pb_2();
        match self.page {
            Queue => unreachable!(),
            Results => body.child(self.result_page(window, cx)),
            Timers => {
                let mut body = body.track_scroll(&self.timers_scroll).child(
                    card(p).child(
                        title_line(
                            "当前配置的定时",
                            "每个时间可单独选择任务。按 Mac 本地时间触发，休眠或退出期间不补跑。",
                            p,
                        )
                        .child(primary(
                            "add-timer",
                            "＋ 新增时间",
                            Act::Timer,
                            p,
                            cx,
                        )),
                    ),
                );
                for (i, t) in profile.timers.iter().enumerate() {
                    let mut days = row().gap_1p5();
                    for (d, label) in ["一", "二", "三", "四", "五", "六", "日"]
                        .iter()
                        .enumerate()
                    {
                        days = days.child(
                            button(format!("d{i}-{d}"), *label, Act::Day(i, d), p, cx)
                                .px_0()
                                .w(px(34.))
                                .when(t.days[d], |s| s.bg(rgb(p.soft)).text_color(rgb(p.accent))),
                        );
                    }
                    let time =
                        self.input(&format!("timer-{i}"), &t.time, "08:30", false, window, cx);
                    body = body.child(
                        card(p)
                            .child(
                                row()
                                    .gap_3()
                                    .child(toggle(format!("on-{i}"), t.enabled, Act::Enable(i), cx))
                                    .child(div().w(px(88.)).child(time))
                                    .child(days)
                                    .child(div().flex_1())
                                    .child(button(
                                        format!("once-{i}"),
                                        if t.once { "仅下次" } else { "每周重复" },
                                        Act::Once(i),
                                        p,
                                        cx,
                                    ))
                                    .child(glyph(
                                        format!("remove-{i}"),
                                        I::Delete,
                                        Act::RemoveTimer(i),
                                        p,
                                        cx,
                                    )),
                            )
                            .child(
                                row()
                                    .gap_2()
                                    .child(
                                        icon(I::GalleryVerticalEnd, 15.).text_color(rgb(p.muted)),
                                    )
                                    .child(
                                        strong(
                                            timer_tasks::summary(&profile, t),
                                            13.,
                                            if profile.has_tasks_for(t) {
                                                p.ink
                                            } else {
                                                p.danger
                                            },
                                        )
                                        .flex_1()
                                        .min_w_0()
                                        .truncate(),
                                    )
                                    .child(txt(
                                        if t.enabled && !profile.has_tasks_for(t) {
                                            "无可执行任务".into()
                                        } else {
                                            t.next(chrono::Local::now())
                                                .map_or("未启用".into(), |n| {
                                                    format!("下次 {}", n.format("%m/%d  %H:%M"))
                                                })
                                        },
                                        12.,
                                        p.muted,
                                    ))
                                    .child(
                                        button(
                                            format!("task-scope-{i}"),
                                            "选择任务",
                                            Act::TimerTasks(i),
                                            p,
                                            cx,
                                        )
                                        .h(px(28.))
                                        .px_2()
                                        .text_size(px(12.5))
                                        .text_color(rgb(p.accent))
                                        .bg(rgb(p.soft)),
                                    ),
                            ),
                    );
                }
                let mut overview = card(p).child(section(
                    "所有配置",
                    "点击配置名可切换。同一配置在同一分钟触发的任务会合并，按队列顺序各执行一次。",
                    p,
                ));
                for (i, other) in self.settings.profiles.iter().enumerate() {
                    let mut r = row().gap_2().flex_wrap().child(button(
                        format!("jump-{i}"),
                        other.name.clone(),
                        Act::Profile(i),
                        p,
                        cx,
                    ));
                    let mut any = false;
                    for t in other.timers.iter().filter(|t| t.enabled) {
                        any = true;
                        let days = if t.days.iter().all(|d| *d) {
                            "每天".to_owned()
                        } else {
                            format!(
                                "周{}",
                                ["一", "二", "三", "四", "五", "六", "日"]
                                    .iter()
                                    .enumerate()
                                    .filter_map(|(i, s)| t.days[i].then_some(*s))
                                    .collect::<Vec<_>>()
                                    .join("")
                            )
                        };
                        r = r.child(pill(
                            format!(
                                "{days}  {}{} · {} 项",
                                t.time,
                                if t.once { " · 一次" } else { "" },
                                other.tasks.iter().filter(|task| t.includes(task)).count()
                            ),
                            p,
                        ));
                    }
                    overview =
                        overview.child(r.when(!any, |r| r.child(txt("无启用计划", 12., p.muted))));
                }
                let strategy = card(p)
                    .child(section(
                        "到点时已有任务",
                        "仅影响当前配置。手动更新和参数验证会先完成，后台自动下载会让出队列。",
                        p,
                    ))
                    .child(choices(
                        "policy",
                        profile.scheduled_start.key(),
                        &[
                            ("queue", "排队等待"),
                            ("skip", "跳过本次"),
                            ("interrupt", "停止当前任务并优先执行"),
                        ],
                        p,
                        cx,
                    ))
                    .child(self.field(
                        "remind",
                        "提前通知（0 至 120 分钟，0 表示关闭）",
                        &profile.reminder_minutes.to_string(),
                        "0",
                        window,
                        cx,
                    ));
                body.child(overview).child(strategy)
            }
            Device => {
                let d = &profile.device;
                let pane = card(p)
                    .child(
                        title_line(
                            "游戏与连接",
                            "设备、区服和启动设置仅保存在当前配置中。测试连接不会执行任务。",
                            p,
                        )
                        .child(button(
                            "guide",
                            "初始化向导",
                            Act::Guide(Step::Welcome),
                            p,
                            cx,
                        ))
                        .child(primary(
                            "test",
                            "测试连接",
                            Act::Run(Mode::Connect),
                            p,
                            cx,
                        )),
                    )
                    .child(divider(p))
                    .child(self.connection_fields(false, window, cx));
                let mut opts = card(p).child(section(
                    "启动与性能",
                    if d.bluestacks() {
                        "自动等待 Android 就绪，最长 90 秒。队首的「开始唤醒」开启「自动启动游戏」后，会同时打开对应区服。"
                    } else if d.play() {
                        "PlayCover 可通过「开始唤醒」自动启动游戏。"
                    } else {
                        "启动路径留空时不额外打开应用。"
                    },
                    p,
                ));
                if device::desktop_controls(d, self.emulator) {
                    opts = opts.child(flag(
                        "launch-bluestacks",
                        "运行前自动启动 BlueStacks Desktop",
                        d.bluestacks(),
                        p,
                        cx,
                    ));
                }
                if d.bluestacks() {
                    opts = opts
                        .child(flag(
                            "bluestacks-fullscreen",
                            "启动游戏时在安卓桌面内全屏",
                            d.bluestacks_fullscreen,
                            p,
                            cx,
                        ))
                        .child(txt(device::resolution_hint(&d.client), 12., p.muted))
                        .child(
                            row()
                                .gap_3()
                                .child(button(
                                    "launch-game",
                                    "只启动明日方舟",
                                    Act::Run(Mode::LaunchGame),
                                    p,
                                    cx,
                                ))
                                .child(
                                    txt("连接当前实例并打开游戏，不执行任务队列。", 12., p.muted)
                                        .flex_1(),
                                ),
                        );
                } else {
                    opts = opts
                        .child(self.field(
                            "launch",
                            "运行前打开应用",
                            &d.launch,
                            "例如 /Applications/MuMuPlayer.app",
                            window,
                            cx,
                        ))
                        .child(self.field(
                            "wait",
                            "启动等待时间（秒）",
                            &d.wait_seconds.to_string(),
                            "10",
                            window,
                            cx,
                        ));
                }
                if !d.play() {
                    opts = opts
                        .child(flag(
                            "launch-hidden",
                            "后台启动并最小化模拟器",
                            d.launch_hidden,
                            p,
                            cx,
                        ))
                        .child(txt(
                            "仅处理新启动的本机实例。没有辅助功能权限时请求隐藏窗口，不会弹出授权提示。",
                            12.,
                            p.muted,
                        ));
                }
                let opts = opts
                    .child(flag("gpu", "WebGPU 识别加速（实验）", d.gpu, p, cx))
                    .child(flag("pause", "暂停部署干员", d.pause, p, cx))
                    .child(row().child(button(
                        "mac-doc",
                        "官方设备指南 ↗",
                        Act::Open("https://docs.maa.plus/zh-cn/manual/device/macos.html"),
                        p,
                        cx,
                    )));
                body.child(pane).child(opts)
            }
            Profiles => {
                let mut list = card(p).child(
                    title_line(
                        "配置列表",
                        "可导入 MaaMac 配置或 Windows gui.new.json。导入后定时关闭。",
                        p,
                    )
                    .child(button("import", "导入", Act::Import, p, cx))
                    .child(primary(
                        "add-profile",
                        "＋ 新建配置",
                        Act::NewProfile,
                        p,
                        cx,
                    )),
                );
                for (i, pr) in self.settings.profiles.iter().enumerate() {
                    list = list.child(
                        row()
                            .gap_3()
                            .child(
                                button(format!("p-{i}"), pr.name.clone(), Act::Profile(i), p, cx)
                                    .when(self.settings.selected == i, |s| {
                                        s.bg(rgb(p.soft)).text_color(rgb(p.accent))
                                    }),
                            )
                            .child(
                                txt(
                                    format!(
                                        "{}   ·   {}   ·   {} 项任务   ·   {} 个定时",
                                        dashboard::client_name(&pr.device.client),
                                        pr.device.address,
                                        pr.tasks.len(),
                                        pr.timers.len()
                                    ),
                                    12.5,
                                    p.muted,
                                )
                                .flex_1()
                                .truncate(),
                            ),
                    );
                }
                let local = card(p)
                    .child(
                        title_line(
                            "当前配置",
                            "设备、区服、任务、定时和运行设置随配置切换。",
                            p,
                        )
                        .child(button("export", "导出 JSON", Act::Export, p, cx))
                        .when(self.settings.profiles.len() > 1, |r| {
                            r.child(
                                button("delete-profile", "删除配置", Act::Delete, p, cx)
                                    .text_color(rgb(p.danger)),
                            )
                        }),
                    )
                    .child(self.field("name", "配置名称", &profile.name, "如 晚间基建", window, cx))
                    .child(self.field(
                        "run-limit",
                        "执行时限（分钟，0 表示不限）",
                        &profile.run_limit_minutes.to_string(),
                        "0",
                        window,
                        cx,
                    ))
                    .child(flag(
                        "back",
                        "任务结束后返回游戏主页",
                        profile.back_home,
                        p,
                        cx,
                    ));
                let global = card(p)
                    .child(title_line("全局偏好", "所有配置共用以下偏好、核心、游戏资源和更新设置。", p)
                        .child(button("to-updates", "更新中心", Act::Page(Updates), p, cx)))
                    .child(flag("dark", "深色外观", self.settings.dark, p, cx))
                    .child(col()
                        .child(flag("bar", "关闭窗口后仅在菜单栏运行", self.settings.menu_bar, p, cx))
                        .child(txt("释放窗口和界面缓存，任务与定时照常运行。点菜单栏图标可重新打开窗口或退出。", 12., p.muted)))
                    .child(flag("sleep", "任务执行期间防止系统空闲休眠", self.settings.prevent_sleep, p, cx))
                    .child(row().gap_2()
                        .child(button("guide", "初始化向导", Act::Guide(Step::Welcome), p, cx))
                        .child(button("home", "打开数据目录", Act::Reveal(""), p, cx))
                        .child(button("repo", "上游项目 ↗", Act::Open("https://github.com/MaaAssistantArknights/MaaAssistantArknights"), p, cx)));
                body.child(list)
                    .child(local)
                    .child(card(p).child(self.notifications(&profile, window, cx)))
                    .child(global)
            }
            Updates => {
                let inst = self.service.installed.clone();
                let rt = inst.active;
                let installed_label = rt.core_label();
                let channel = self.settings.core_channel;
                let action_label = if !rt.ready() {
                    "安装核心与资源".to_owned()
                } else if rt.channel() == channel {
                    "更新核心".into()
                } else if channel == Channel::Beta && rt.channel() == Channel::Stable {
                    "检查并安装公测版".into()
                } else {
                    format!("切换至{}", channel.label())
                };
                let mut a = card(p)
                    .child(
                        title_line(
                            "核心与资源",
                            "来自 MaaAssistantArknights 的官方 macOS 运行库，安装前校验 SHA-256。",
                            p,
                        )
                        .child(button(
                            "check",
                            "检查更新",
                            Act::Update(Update::Check),
                            p,
                            cx,
                        )),
                    )
                    .child(divider(p))
                    .child(pair(
                        "MaaCore",
                        if rt.ready() {
                            &installed_label
                        } else {
                            "未安装"
                        },
                        p,
                    ))
                    .child(pair(
                        "游戏资源",
                        if rt.ready() {
                            rt.version()
                        } else {
                            "随核心安装"
                        },
                        p,
                    ))
                    .child(pair(
                        "活动关卡",
                        if rt.ota.is_empty() {
                            "未同步"
                        } else {
                            "已同步"
                        },
                        p,
                    ))
                    .child(divider(p))
                    .child(self.channel_picker(cx))
                    .child(
                        row()
                            .gap_2()
                            .flex_wrap()
                            .child(primary(
                                "install",
                                &action_label,
                                Act::Update(if rt.ready() {
                                    Update::Install
                                } else {
                                    Update::Setup
                                }),
                                p,
                                cx,
                            ))
                            .child(button(
                                "fetch",
                                "同步游戏资源",
                                Act::Update(Update::Resource),
                                p,
                                cx,
                            ))
                            .when(inst.previous.is_some(), |r| {
                                r.child(button(
                                    "rollback",
                                    "回退上一版",
                                    Act::Update(Update::Rollback),
                                    p,
                                    cx,
                                ))
                            }),
                    );
                if let Some(Job::Update(..)) = self.service.active {
                    a = a.child(
                        row()
                            .gap_2()
                            .child(self.update_progress().flex_1())
                            .child(button("stop-update", "取消更新", Act::Stop, p, cx)),
                    );
                } else if let Some((checked, bad, result)) = &self.service.core_result
                    && *checked == channel
                {
                    a = a.child(
                        txt(result.clone(), 12.5, if *bad { p.danger } else { p.accent })
                            .p_3()
                            .bg(rgb(if *bad { p.tint } else { p.soft }))
                            .rounded_lg(),
                    );
                }
                let b = card(p)
                    .child(section(
                        "自动更新",
                        "启动和间隔到期时在空闲状态检查，运行中的任务保持原版本。",
                        p,
                    ))
                    .child(flag(
                        "res",
                        "自动更新 MaaResource 和活动关卡",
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
                    .child(self.field(
                        "interval",
                        "检查间隔（小时）",
                        &self.settings.update_hours.to_string(),
                        "6",
                        window,
                        cx,
                    ));
                let c = card(p)
                    .child(
                        title_line(
                            "MaaMac 客户端",
                            &format!(
                                "当前 v{} · 从指定仓库下载并校验新版，在 Finder 中完成替换。",
                                env!("CARGO_PKG_VERSION")
                            ),
                            p,
                        )
                        .child(button(
                            "client",
                            "检查并下载",
                            Act::Client,
                            p,
                            cx,
                        )),
                    )
                    .child(self.field(
                        "repo",
                        "受信任的客户端发布仓库",
                        &self.settings.app_repo.clone(),
                        "owner/repository",
                        window,
                        cx,
                    ))
                    .child(txt(
                        "仅填写本项目的发布仓库。留空时不检查客户端更新。",
                        12.,
                        p.muted,
                    ));
                body.child(a).child(b).child(c)
            }
            History => {
                let busy = self.service.active.is_some();
                let mut header = card(p).child(
                    title_line(
                        "当前运行",
                        &self
                            .service
                            .active
                            .as_ref()
                            .map_or("暂无运行任务".into(), Job::title),
                        p,
                    )
                    .when(busy, |r| {
                        r.child(primary("cancel", "停止任务", Act::Stop, p, cx))
                    })
                    .when(!self.service.waiting.is_empty(), |r| {
                        r.child(
                            button("clear-waiting", "清除等待", Act::ClearWaiting, p, cx)
                                .text_color(rgb(p.danger)),
                        )
                    }),
                );
                for j in &self.service.waiting {
                    header = header.child(txt(format!("等待 · {}", j.title()), 13., p.muted));
                }
                for visit in &self.service.revisits {
                    if let Some(pr) = self
                        .settings
                        .profiles
                        .iter()
                        .find(|p| p.id == visit.profile)
                    {
                        header = header.child(
                            row()
                                .gap_3()
                                .child(
                                    txt(
                                        format!(
                                            "{} · 智能休息 · {} 预计恢复 {} 个床位",
                                            pr.name,
                                            visit
                                                .plan
                                                .at
                                                .with_timezone(&chrono::Local)
                                                .format("%m/%d %H:%M:%S"),
                                            visit.plan.beds
                                        ),
                                        13.,
                                        p.ink,
                                    )
                                    .flex_1(),
                                )
                                .child(button(
                                    format!("rest-{}", pr.id),
                                    "取消本次",
                                    Act::CancelRest(pr.id),
                                    p,
                                    cx,
                                )),
                        );
                    }
                }
                let mut logs = card(p)
                    .child(
                        title_line("运行记录", "按时间倒序显示，结果文件按配置隔离。", p)
                            .child(button("results", "识别结果", Act::Reveal("results"), p, cx))
                            .child(button(
                                "core-files",
                                "核心日志",
                                Act::Reveal("core-data/debug"),
                                p,
                                cx,
                            ))
                            .child(
                                button("clear", "清空", Act::Clear, p, cx)
                                    .text_color(rgb(p.danger)),
                            ),
                    )
                    .child(divider(p));
                if self.service.logs.is_empty() {
                    logs = logs.child(
                        txt("还没有执行记录。可在任务队列中先验证参数。", 13., p.muted).py_5(),
                    );
                }
                for (time, text) in &self.service.logs {
                    logs = logs.child(
                        row()
                            .items_start()
                            .gap_3()
                            .child(
                                txt(time.clone(), 12., p.muted)
                                    .font_family("Menlo")
                                    .w(px(123.))
                                    .flex_none(),
                            )
                            .child(
                                txt(
                                    text.clone(),
                                    13.,
                                    if text.contains("失败") {
                                        p.danger
                                    } else {
                                        p.ink
                                    },
                                )
                                .flex_1(),
                            ),
                    );
                }
                body.child(header).child(logs)
            }
        }
    }
}
