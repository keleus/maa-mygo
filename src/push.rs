//! External completion notices. Only a short, locally constructed summary
//! leaves the Mac. Worker output can contain device addresses, paths and IDs.
use crate::model::{Profile, Settings};
use anyhow::{Result, bail, ensure};
use reqwest::{Url, blocking::Client, redirect};
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};
use std::{fmt, io::Read, thread, time::Duration};

#[derive(Clone, Copy, Debug, PartialEq, Eq, PartialOrd, Ord, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Channel {
    Bark,
    Webhook,
}

#[derive(Clone, Serialize, Deserialize, Default, PartialEq, Eq)]
#[serde(default)]
pub struct Destination {
    pub enabled: bool,
    pub target: String,
}

// Both a Bark key and a webhook URL can grant permission to send messages.
impl fmt::Debug for Destination {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.debug_struct("Destination")
            .field("enabled", &self.enabled)
            .finish_non_exhaustive()
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Event {
    Success,
    Failed,
    Stopped,
    Test,
}

impl Event {
    fn summary(self) -> (&'static str, &'static str) {
        match self {
            Self::Success => ("success", "任务完成"),
            Self::Failed => ("failed", "任务失败，请查看运行记录"),
            Self::Stopped => ("stopped", "任务已停止"),
            Self::Test => ("test", "这是一条测试通知"),
        }
    }
}

/// The job owns its original opt-ins. A changed or removed destination
/// revokes that consent even if a run is still waiting or in progress.
/// The CLI joins the deliveries before exiting. The resident GUI never waits.
pub fn dispatch(
    run: &Profile,
    settings: &Settings,
    event: Event,
    log: impl Fn(String) + Clone + Send + 'static,
) -> Vec<thread::JoinHandle<()>> {
    let Some(saved) = settings.profiles.iter().find(|p| p.id == run.id) else {
        return Vec::new();
    };
    let mut pending = Vec::new();
    for (&channel, destination) in &run.push {
        if !destination.enabled || saved.push.get(&channel) != Some(destination) {
            continue;
        }
        let request = channel.prepare(&destination.target, &run.name, event);
        let label = format!("{} 推送 · {}", channel.label(), run.name);
        let report = log.clone();
        match thread::Builder::new().spawn(move || {
            if let Err(e) = request.and_then(Delivery::send) {
                report(format!("{label} · 发送失败 · {e}"));
            }
        }) {
            Ok(handle) => pending.push(handle),
            Err(_) => log(format!("{} 推送 · 无法启动发送线程", channel.label())),
        }
    }
    pending
}

impl Channel {
    pub fn label(self) -> &'static str {
        match self {
            Self::Bark => "Bark",
            Self::Webhook => "Webhook",
        }
    }

    /// Bark's sample link is /device_key/title/body. Retain only the origin
    /// and key, dropping any sample text, query parameters and fragments.
    pub fn normalize(self, input: &str) -> Result<Url> {
        let input = input.trim();
        ensure!(!input.is_empty(), "请先填写 {} 推送地址", self.label());
        ensure!(
            input.len() <= 4096 && !input.contains(['\\', '\n', '\r', '\t']),
            "{} 推送地址无效",
            self.label()
        );
        let bare_key = self == Self::Bark && !input.contains("://");
        let mut url = if bare_key {
            Url::parse("https://api.day.app/")?
        } else {
            ensure!(
                input.starts_with("https://") || input.starts_with("http://"),
                "请填写 {} 的 HTTPS 地址",
                self.label()
            );
            Url::parse(input).map_err(|_| anyhow::anyhow!("{} 推送地址无效", self.label()))?
        };
        ensure!(
            url.username().is_empty() && url.password().is_none() && url.host().is_some(),
            "{} 推送地址不能包含账号或密码",
            self.label()
        );
        ensure!(
            url.scheme() == "https" || is_loopback(&url),
            "{} 仅支持 HTTPS 或本机回环地址",
            self.label()
        );
        match self {
            Self::Bark => {
                let key = if bare_key {
                    input
                } else {
                    url.path()
                        .trim_start_matches('/')
                        .split('/')
                        .next()
                        .unwrap_or("")
                };
                ensure!(
                    !key.is_empty()
                        && key != "push"
                        && key
                            .bytes()
                            .all(|b| b.is_ascii_alphanumeric() || matches!(b, b'-' | b'_')),
                    "请粘贴 Bark 设备密钥或包含密钥的推送链接"
                );
                let path = format!("/{key}");
                url.set_path(&path);
                url.set_query(None);
                url.set_fragment(None);
            }
            Self::Webhook => {
                ensure!(
                    url.fragment().is_none(),
                    "Webhook 地址不能包含片段标识（#）"
                );
            }
        }
        Ok(url)
    }

    pub fn prepare(self, target: &str, profile: &str, event: Event) -> Result<Delivery> {
        let mut url = self.normalize(target)?;
        let (status, summary) = event.summary();
        let body = format!("{profile} · {summary}");
        let payload = match self {
            Self::Bark => {
                let key = url.path().trim_start_matches('/').to_owned();
                url.set_path("/push");
                json!({"device_key": key, "title": "MaaMac", "body": body, "group": "MaaMac"})
            }
            Self::Webhook => {
                json!({"title": "MaaMac", "body": body, "profile": profile, "status": status})
            }
        };
        Ok(Delivery {
            channel: self,
            url,
            payload,
        })
    }
}

fn is_loopback(url: &Url) -> bool {
    matches!(url.host_str(), Some("127.0.0.1" | "[::1]" | "localhost"))
}

pub struct Delivery {
    channel: Channel,
    url: Url,
    payload: Value,
}

impl Delivery {
    /// Run on a background thread. Never forward the URL, response text or a
    /// reqwest error to the UI, including when a server echoes a credential.
    pub fn send(self) -> Result<()> {
        let local = is_loopback(&self.url);
        ensure!(
            !crate::model::background_test() || local,
            "测试环境已拦截外部推送"
        );
        let mut client = Client::builder()
            .redirect(redirect::Policy::none())
            .connect_timeout(Duration::from_secs(4))
            .timeout(Duration::from_secs(8));
        if local {
            client = client.no_proxy();
        }
        let client = client
            .build()
            .map_err(|_| anyhow::anyhow!("无法初始化推送连接"))?;
        let response = client
            .post(self.url)
            .json(&self.payload)
            .send()
            .map_err(|e| {
                if e.is_timeout() {
                    anyhow::anyhow!("连接超时，请检查网络和推送地址")
                } else {
                    anyhow::anyhow!("无法发送，请检查网络和推送地址")
                }
            })?;
        let status = response.status();
        ensure!(status.is_success(), "服务返回 HTTP {}", status.as_u16());
        if self.channel == Channel::Bark {
            #[derive(Deserialize)]
            struct Reply {
                code: i32,
            }
            let reply: Reply = serde_json::from_reader(response.take(16 * 1024))
                .map_err(|_| anyhow::anyhow!("无法识别 Bark 响应，请检查服务地址"))?;
            if reply.code != 200 {
                bail!("Bark 返回错误码 {}，请检查设备密钥", reply.code);
            }
        }
        Ok(())
    }
}

#[cfg(any(test, feature = "ui-smoke"))]
pub(crate) mod mock;
#[cfg(test)]
mod tests;
