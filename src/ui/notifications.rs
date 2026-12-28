//! Completion channels belong to one profile. A test is explicit and can be
//! sent before opting in. Its result never changes the active job's status.
use super::*;
use crate::push::Event;

const CHANNELS: [(PushChannel, &str, &str); 2] = [
    (
        PushChannel::Bark,
        "push-bark",
        "设备密钥或 Bark App 中的推送链接",
    ),
    (
        PushChannel::Webhook,
        "push-webhook",
        "接收 JSON POST 的 HTTPS 地址",
    ),
];

pub(super) fn channel(field: &str) -> Option<PushChannel> {
    CHANNELS
        .iter()
        .find(|(_, key, _)| *key == field)
        .map(|c| c.0)
}

pub(super) struct Test {
    id: uuid::Uuid,
    pub(super) result: Option<Result<()>>,
}

impl Desktop {
    pub(super) fn test_push(&mut self, channel: PushChannel, cx: &mut Context<Self>) -> Result<()> {
        if self
            .push_tests
            .get(&channel)
            .is_some_and(|t| t.result.is_none())
        {
            return Ok(());
        }
        let profile = self.profile();
        let target = profile
            .push
            .get(&channel)
            .with_context(|| format!("请先填写 {} 推送地址", channel.label()))?;
        let delivery = channel.prepare(&target.target, &profile.name, Event::Test)?;
        let id = uuid::Uuid::new_v4();
        self.push_tests.insert(channel, Test { id, result: None });
        cx.spawn(async move |weak, cx| {
            let result = cx
                .background_executor()
                .spawn(async move { delivery.send() })
                .await;
            let _ = weak.update(cx, |ui, cx| {
                // Editing the address or switching profiles invalidates a pending result.
                if let Some(test) = ui.push_tests.get_mut(&channel)
                    && test.id == id
                {
                    test.result = Some(result);
                    cx.notify();
                }
            });
        })
        .detach();
        Ok(())
    }

    pub(super) fn notifications(
        &mut self,
        profile: &Profile,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) -> Div {
        let p = self.palette;
        let mut content = col()
            .gap_3()
            .child(section(
                "完成通知",
                "当前配置的任务完成、失败或停止时通知。可同时开启多个渠道。",
                p,
            ))
            .child(
                row()
                    .gap_2()
                    .min_h(px(34.))
                    .child(txt("macOS 通知", 13., p.ink))
                    .child(
                        button("privacy", "管理权限", Act::Guide(Step::Permissions), p, cx)
                            .text_size(px(12.))
                            .h(px(26.))
                            .px_2(),
                    )
                    .child(div().flex_1())
                    .child(toggle(
                        "notify",
                        profile.notify,
                        Act::Flag("notify", !profile.notify),
                        cx,
                    )),
            );
        for (channel, field, hint) in CHANNELS {
            let destination = profile.push.get(&channel);
            let enabled = destination.is_some_and(|d| d.enabled);
            let target = destination.map_or("", |d| d.target.as_str());
            let input = self
                .input(field, target, hint, false, window, cx)
                .cleanable(true)
                .mask_toggle();
            let test = self.push_tests.get(&channel);
            let sending = test.is_some_and(|t| t.result.is_none());
            let line = row()
                .gap_3()
                .min_h(px(36.))
                .child(txt(channel.label(), 13., p.ink).w(px(78.)).flex_none())
                .child(div().flex_1().min_w_0().child(input))
                .child(
                    button(
                        format!("test-{field}"),
                        if sending {
                            "发送中…"
                        } else {
                            "发送测试"
                        },
                        Act::TestPush(channel),
                        p,
                        cx,
                    )
                    .flex_none()
                    .min_w(px(82.)),
                )
                .child(toggle(
                    format!("enable-{field}"),
                    enabled,
                    Act::TogglePush(channel, !enabled),
                    cx,
                ));
            content = content.child(line);
            if let Some(result) = test.and_then(|t| t.result.as_ref()) {
                let (text, color) = match result {
                    Ok(()) => (
                        format!("{} 已接受测试请求，请在接收端确认。", channel.label()),
                        p.accent,
                    ),
                    Err(error) => (format!("{} 测试失败 · {error}", channel.label()), p.danger),
                };
                content = content.child(txt(text, 12., color));
            }
        }
        content.child(txt(
            "外部推送只发送配置名和执行结果。密钥与地址以明文保存在本机，复制和导出配置时会移除。",
            12., p.muted,
        ).line_height(px(18.)))
    }
}
