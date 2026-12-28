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
            .id(SharedString::from(
                if self.page == History && self.daily.open {
                    format!("daily-{:?}-{}", self.daily.period, self.settings.selected)
                } else {
                    format!("page-{:?}-{}", self.page, self.settings.selected)
                },
            ))
            .flex_1()
            .min_h_0()
            .overflow_y_scroll()
            .gap_3()
            .pb_2();
        match self.page {
            Queue | Execution | Battle => unreachable!(),
            Results => body.child(self.result_page(window, cx)),
            Timers => {
                let body = self.timer_list(body, &profile, window, cx);
                let after = profile.scheduled_after();
                let strategy = panel(p)
                    .flex_none()
                    .px_4()
                    .py_3()
                    .gap_2()
                    .child(
                        row()
                            .gap_3()
                            .child(strong("定时完成后", 14., p.ink))
                            .child(
                                strong(
                                    after.label(),
                                    13.,
                                    if after.power() { p.danger } else { p.accent },
                                )
                                .flex_1()
                                .min_w_0()
                                .truncate(),
                            )
                            .child(button(
                                "edit-after",
                                "前往任务队列设置",
                                Act::Page(Queue),
                                p,
                                cx,
                            )),
                    )
                    .when_some(profile.after_queue.power_action(), |r, action| {
                        r.child(flag(
                            "scheduled-power",
                            format!("允许定时任务完成后执行「{}」", action.label()),
                            profile.scheduled_power,
                            p,
                            cx,
                        ))
                    })
                    .child(divider(p))
                    .child(
                        row()
                            .gap_3()
                            .child(strong("到点时已有任务", 14., p.ink))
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
                            )),
                    )
                    .child(txt(
                        "仅影响当前配置。手动更新和参数验证会先完成，后台自动下载会让出队列。",
                        12.,
                        p.muted,
                    ))
                    .child(divider(p))
                    .child(
                        row()
                            .gap_2()
                            .child(strong("提前通知", 13., p.ink))
                            .child(div().w(px(64.)).child(self.input(
                                "remind",
                                &profile.reminder_minutes.to_string(),
                                "0",
                                false,
                                window,
                                cx,
                            )))
                            .child(txt("分钟，最多 120 分钟，填 0 关闭通知", 12., p.muted)),
                    );
                let body = body.child(strategy);
                if self.settings.profiles.len() == 1 {
                    return body;
                }
                let mut overview = panel(p).flex_none().px_4().py_3().gap_2().child(section(
                    "所有配置",
                    "点击配置名查看或编辑对应的定时。",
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
                        let days = weekdays(&t.days);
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
                body.child(overview)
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
                if matches!(self.service.active,Some(Job::Update(ref action,_)) if !matches!(action,Update::App(..)))
                {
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
                let client = &self.service.client;
                let repo = crate::update::client::repository(&self.settings);
                let fetching = matches!(self.service.active, Some(Job::Update(Update::App(..), _)));
                let mut line = title_line(
                    "MaaMac 客户端",
                    &format!("当前 v{}  ·  {repo}", env!("CARGO_PKG_VERSION")),
                    p,
                )
                .child(button("release-page", "发布页 ↗", Act::Releases, p, cx));
                if !fetching && !client.checking() {
                    line = line.child(button("client", "检查新版", Act::Client, p, cx));
                }
                let mut c = card(p).child(line);
                if fetching {
                    c = c.child(
                        row()
                            .gap_2()
                            .child(self.update_progress().flex_1())
                            .child(button("cancel-client", "取消下载", Act::Stop, p, cx)),
                    );
                } else if client.checking() {
                    c = c.child(txt("正在检查 GitHub Releases…", 13., p.muted));
                } else if let Some(r) = client.available(&self.settings) {
                    let mut actions = row()
                        .gap_2()
                        .child(strong(format!("发现新版本 {}", r.tag), 14., p.accent).flex_1());
                    if client
                        .prepared
                        .as_ref()
                        .is_some_and(|app| app.tag == r.tag && app.repo == repo)
                    {
                        actions = actions.child(primary(
                            "install-client",
                            "安装并重启",
                            Act::InstallClient(r.tag.clone()),
                            p,
                            cx,
                        ));
                    } else if r.downloadable {
                        actions = actions.child(primary(
                            "download-client",
                            "下载更新",
                            Act::Update(Update::App(repo.into(), r.tag.clone())),
                            p,
                            cx,
                        ));
                    } else {
                        actions = actions.child(txt("暂无适用的 DMG 或缺少校验信息", 12., p.muted));
                    }
                    c = c.child(actions);
                    if !r.notes.is_empty() {
                        c = c.child(txt(r.notes.clone(), 12.5, p.muted));
                    }
                } else {
                    c = c.child(match &client.result {
                        Some(Err(e)) => txt(format!("检查失败 · {e}"), 12.5, p.danger),
                        Some(Ok(None)) => txt("尚未发布稳定版", 12.5, p.muted),
                        Some(Ok(Some(r))) => {
                            txt(format!("无需更新 · 最新稳定版 {}", r.tag), 12.5, p.accent)
                        }
                        None => txt("检查稳定版，仅在确认后下载和安装。", 12.5, p.muted),
                    });
                }
                if let Some(error) = &client.download_error {
                    c = c.child(txt(error.clone(), 12.5, p.danger));
                }
                c = c.child(flag(
                    "auto-client",
                    "自动检查 MaaMac 新版本（不自动下载）",
                    self.settings.auto_client,
                    p,
                    cx,
                ));
                let b = b.child(self.field(
                    "repo",
                    "客户端发布仓库（留空使用 keleus/maa-mac）",
                    &self.settings.app_repo.clone(),
                    crate::update::client::REPO,
                    window,
                    cx,
                ));
                body.child(c).child(a).child(b)
            }
            History if self.daily.open => body.child(self.daily_view(cx)),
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
