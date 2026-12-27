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
            Library => {
                let mut body = body.child(
                    title_line(
                        "添加到任务队列",
                        "新任务默认关闭。请先配置参数，再启用或单独运行。",
                        p,
                    )
                    .flex_none()
                    .child(
                        button("open-recognition", "识别工具", Act::Page(Results), p, cx)
                            .text_color(rgb(p.accent)),
                    )
                    .child(button(
                        "docs",
                        "集成文档 ↗",
                        Act::Open("https://docs.maa.plus/zh-cn/protocol/integration.html"),
                        p,
                        cx,
                    )),
                );
                let groups: [(&str, &[&str]); 3] = [
                    (
                        "日常与基建",
                        &[
                            "StartUp",
                            "Fight",
                            "Recruit",
                            "Infrast",
                            "Mall",
                            "Award",
                            "SwitchTheme",
                            "CloseDown",
                            "Stock",
                            "UserDataUpdate",
                            "OperProgress",
                        ],
                    ),
                    (
                        "作战与活动",
                        &[
                            "Roguelike",
                            "Copilot",
                            "SSSCopilot",
                            "ParadoxCopilot",
                            "Reclamation",
                            "StrongholdProtocol",
                        ],
                    ),
                    (
                        "识别与工具",
                        &[
                            "Depot",
                            "OperBox",
                            "VideoRecognition",
                            "Custom",
                            "SingleStep",
                        ],
                    ),
                ];
                for (title, keys) in groups {
                    let mut block = card(p).child(strong(title, 15., p.ink));
                    for chunk in keys.chunks(2) {
                        let mut r = row().gap_3();
                        for &key in chunk {
                            let spec = catalog::spec(key).unwrap();
                            r = r.child(
                                row()
                                    .flex_1()
                                    .min_w_0()
                                    .gap_1()
                                    .bg(rgb(p.tint))
                                    .rounded_lg()
                                    .p_3()
                                    .child(
                                        col()
                                            .gap_1()
                                            .flex_1()
                                            .min_w_0()
                                            .child(strong(spec.title, 14., p.ink).truncate())
                                            .child(txt(spec.hint, 12., p.muted).truncate()),
                                    )
                                    .when_some(Tool::for_task(key), |row, tool| {
                                        row.child(
                                            button(
                                                format!("tool-{key}"),
                                                if tool == Tool::Video {
                                                    "选录像…"
                                                } else {
                                                    "直接识别"
                                                },
                                                Act::Recognize(tool, None),
                                                p,
                                                cx,
                                            )
                                            .px_2()
                                            .text_size(px(12.))
                                            .bg(rgb(p.soft))
                                            .text_color(rgb(p.accent)),
                                        )
                                    })
                                    .child(
                                        button(
                                            format!("task-{key}"),
                                            "＋ 添加",
                                            Act::Add(key),
                                            p,
                                            cx,
                                        )
                                        .bg(rgb(p.card))
                                        .text_color(rgb(p.accent)),
                                    ),
                            );
                        }
                        if chunk.len() == 1 {
                            r = r.child(div().flex_1());
                        }
                        block = block.child(r);
                    }
                    body = body.child(block);
                }
                let mut quick = row().flex_wrap().gap_2().child(
                    button(
                        "recognize-tags",
                        "直接识别公招标签",
                        Act::Recognize(Tool::Recruit, None),
                        p,
                        cx,
                    )
                    .text_color(rgb(p.accent))
                    .bg(rgb(p.soft)),
                );
                for (label, key) in [
                    ("＋ 公招标签识别", "标签识别"),
                    ("活动商店", "SS@Store@Begin"),
                    ("绿票商店", "GreenTicket@Store@Begin"),
                    ("黄票商店", "YellowTicket@Store@Begin"),
                    ("生息商店", "RA@Store@Begin"),
                    ("自动提升潜能", "MiniGame@AutoRaisePotential@Begin"),
                    ("材料合成", "MiniGame@MaterialSynthesis@Begin"),
                ] {
                    quick = quick.child(button(label, label, Act::Quick(key), p, cx));
                }
                body.child(
                    card(p)
                        .child(section(
                            "快捷模板",
                            "购买或养成会消耗游戏内资源，运行前请核对。",
                            p,
                        ))
                        .child(quick),
                )
            }
            Timers => {
                let mut body = body.child(
                    card(p)
                        .child(
                            title_line(
                                "当前配置的定时",
                                "使用 Mac 本地时间。程序需保持运行，休眠或退出时错过的计划不补跑。",
                                p,
                            )
                            .child(primary(
                                "add-timer",
                                "＋ 新增时间",
                                Act::Timer,
                                p,
                                cx,
                            )),
                        )
                        .child(divider(p))
                        .child(pair("当前配置", &profile.name, p))
                        .child(pair(
                            "下次运行",
                            &self
                                .settings
                                .next(chrono::Local::now())
                                .map_or("全部配置均无计划".into(), |(d, n)| {
                                    format!("{}  ·  {n}", d.format("%Y-%m-%d  %H:%M"))
                                }),
                            p,
                        )),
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
                            .child(txt(
                                t.next(chrono::Local::now()).map_or(
                                    "未启用 · 点击开关开始定时".into(),
                                    |n| {
                                        format!(
                                            "下次  {}  ·  {} 项任务",
                                            n.format("%m 月 %d 日  %H:%M"),
                                            profile.enabled_count()
                                        )
                                    },
                                ),
                                12.,
                                p.muted,
                            )),
                    );
                }
                let mut overview = card(p).child(section(
                    "所有配置",
                    "默认按配置顺序执行，同一配置同一分钟只运行一次。点击配置名切换。",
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
                            format!("{days}  {}{}", t.time, if t.once { " · 一次" } else { "" }),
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
                            "区服和触控方式随配置切换。测试连接不会执行任务。",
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
                let opts = card(p)
                    .child(section(
                        "启动与性能",
                        "启动路径留空时不额外打开应用。PlayCover 可通过开始唤醒自动启动游戏。",
                        p,
                    ))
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
                    ))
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
                    .child(button("dup", "复制当前", Act::New(true), p, cx))
                    .child(primary(
                        "add-profile",
                        "＋ 新建配置",
                        Act::New(false),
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
                                        pr.device.client,
                                        pr.device.address,
                                        pr.enabled_count(),
                                        pr.timers.iter().filter(|t| t.enabled).count()
                                    ),
                                    12.5,
                                    p.muted,
                                )
                                .flex_1()
                                .truncate(),
                            ),
                    );
                }
                body.child(list).child(card(p).child(title_line("当前配置","任务参数、设备和运行后操作分别保存。",p)
                    .child(button("export","导出 JSON",Act::Export,p,cx))
                    .when(self.settings.profiles.len()>1,|r|r.child(button("delete-profile","删除配置",Act::Delete,p,cx).text_color(rgb(p.danger)))))
                    .child(self.field("name","配置名称",&profile.name,"如 晚间基建",window,cx))
                    .child(self.field("run-limit","执行时限（分钟，0 表示不限）",&profile.run_limit_minutes.to_string(),"0",window,cx))
                    .child(row().gap_2().child(flag("notify","完成后发送 macOS 通知",profile.notify,p,cx).flex_1()).child(button("privacy","管理权限",Act::Guide(Step::Permissions),p,cx)))
                    .child(flag("back","任务结束后返回游戏主页",profile.back_home,p,cx)))
                    .child(card(p).child(section("全局偏好","适用于所有配置",p)).child(flag("dark","深色外观",self.settings.dark,p,cx))
                        .child(flag("bar","在菜单栏显示 MaaMac，关闭窗口后继续运行",self.settings.menu_bar,p,cx))
                        .child(flag("sleep","任务执行期间防止系统空闲休眠",self.settings.prevent_sleep,p,cx))
                        .child(row().gap_2().child(button("guide","初始化向导",Act::Guide(Step::Welcome),p,cx)).child(button("home","打开数据目录",Act::Reveal(""),p,cx)).child(button("repo","上游项目 ↗",Act::Open("https://github.com/MaaAssistantArknights/MaaAssistantArknights"),p,cx))))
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
                        r.child(button(
                            "clear-waiting",
                            "清除等待",
                            Act::ClearWaiting,
                            p,
                            cx,
                        ))
                    }),
                );
                for j in &self.service.waiting {
                    header = header.child(txt(format!("等待 · {}", j.title()), 13., p.muted));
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
                            .child(button("clear", "清空", Act::Clear, p, cx)),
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
