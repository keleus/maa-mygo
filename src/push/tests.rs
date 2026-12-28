use super::{Channel::*, mock::endpoint, *};
use crate::model::home;

#[test]
fn bark_accepts_keys_and_example_links_without_forwarding_sample_data() {
    assert_eq!(
        Bark.normalize(" dev_ICE-123 ").unwrap().as_str(),
        "https://api.day.app/dev_ICE-123"
    );
    let link = "https://bark.example.org:8443/dev_ICE-123/标题/测试?device_key=other&url=https://example.org#demo";
    assert_eq!(
        Bark.normalize(link).unwrap().as_str(),
        "https://bark.example.org:8443/dev_ICE-123"
    );
    let request = Bark.prepare(link, "配置 / A", Event::Success).unwrap();
    assert_eq!(request.url.as_str(), "https://bark.example.org:8443/push");
    assert_eq!(
        request.payload,
        json!({
            "device_key":"dev_ICE-123", "title":"MaaMac", "group":"MaaMac", "body":"配置 / A · 任务完成"
        })
    );
    assert!(request.send().unwrap_err().to_string().contains("测试环境"));
}

#[test]
fn rejects_invalid_and_insecure_destinations_without_echoing_secrets() {
    for invalid in [
        "",
        "http://bark.example.org/privateKey",
        "file:///privateKey",
        "ftp://host/privateKey",
        "https://name:privateKey@host/abc",
        "https://host/\nprivateKey",
        "https://host\\privateKey",
        "https://[::not-an-ip]/privateKey",
    ] {
        for channel in [Bark, Webhook] {
            let message = channel.normalize(invalid).unwrap_err().to_string();
            assert!(!message.contains("privateKey"));
        }
    }
    for invalid in [
        "https://api.day.app/",
        "https://host/push",
        "bad key",
        "key?url=evil",
    ] {
        assert!(Bark.normalize(invalid).is_err());
    }
    assert!(Webhook.normalize("https://example.org/a#secret").is_err());
    assert!(Webhook.normalize("http://[::1]:8888/receive").is_ok());
}

#[test]
fn saved_targets_are_opt_in_private_and_cleared_with_the_input() {
    let mut settings = Settings::default();
    settings.current_mut().notify = true;
    let legacy = json!(settings);
    assert!(legacy["profiles"][0].get("push").is_none());
    let mut settings: Settings = serde_json::from_value(legacy).unwrap();
    let p = settings.current_mut();
    assert!(p.notify && p.push.is_empty());
    p.set_push_target(Bark, "deviceSecret").unwrap();
    p.set_push_target(Webhook, "https://example.org/webhook?token=hookSecret")
        .unwrap();
    assert!(p.push.values().all(|d| !d.enabled));
    p.push.get_mut(&Bark).unwrap().enabled = true;
    assert!(p.set_push_target(Bark, "bad key").is_err());
    assert!(!format!("{p:?}").contains("Secret"));
    assert!(p.duplicate("副本".into()).push.is_empty());
    assert!(json!(p.clone().without_push()).get("push").is_none());
    settings.save(&home()).unwrap();
    let mut restored = Settings::load(&home()).unwrap();
    assert_eq!(restored.current().push, settings.current().push);
    assert!(
        restored.current().push[&Bark]
            .target
            .ends_with("/deviceSecret")
    );
    restored.current_mut().set_push_target(Bark, "  ").unwrap();
    assert!(!restored.current().push.contains_key(&Bark));
    assert!(restored.current().notify && restored.current().push.contains_key(&Webhook));
}

#[test]
fn dispatch_respects_the_run_snapshot_and_revocation() {
    let mut s = Settings::default();
    let p = s.current_mut();
    p.set_push_target(Bark, "deviceSecret").unwrap();
    let disabled = p.clone();
    p.push.get_mut(&Bark).unwrap().enabled = true;
    let run = p.clone();
    let silent = |profile: &Profile, settings: &Settings| {
        assert!(dispatch(profile, settings, Event::Success, |_| panic!()).is_empty());
    };
    silent(&disabled, &s);
    s.current_mut().push.get_mut(&Bark).unwrap().enabled = false;
    silent(&run, &s);
    s.current_mut().push.get_mut(&Bark).unwrap().enabled = true;
    s.current_mut().set_push_target(Bark, "newDevice").unwrap();
    silent(&run, &s);
    silent(&run, &Settings::default());
}

#[test]
fn scheduled_run_posts_to_both_channels_of_the_original_profile_after_switching() {
    use chrono::{Local, TimeZone};
    let (base, bark) = endpoint(200, r#"{"code":200,"message":"success"}"#);
    let (other, hook) = endpoint(204, "");
    let mut s = Settings::default();
    let p = s.current_mut();
    p.name = "早班 & 晚班".into();
    p.set_push_target(Bark, &format!("{base}/testKey/旧内容?group=bad"))
        .unwrap();
    p.set_push_target(Webhook, &format!("{other}/events?token=local"))
        .unwrap();
    for target in p.push.values_mut() {
        target.enabled = true;
    }
    assert!(!p.notify);
    p.timers[0].enabled = true;
    p.timers[0].once = true;
    p.timers.push(p.timers[0].clone());
    let now = Local.with_ymd_and_hms(2026, 12, 28, 8, 0, 5).unwrap();
    let mut jobs = s.claim(now, &home()).unwrap();
    assert_eq!(jobs.len(), 1);
    let run = jobs.pop().unwrap();
    assert!(s.claim(now, &home()).unwrap().is_empty());
    s.profiles.push(Profile::blank("其他"));
    s.selected = 1;
    let handlers = dispatch(&run, &s, Event::Stopped, |e| panic!("{e}"));
    assert_eq!(handlers.len(), 2);
    for handle in handlers {
        handle.join().unwrap();
    }
    let (request, data) = bark.join().unwrap();
    assert_eq!(request, "POST /push HTTP/1.1");
    assert_eq!(data["device_key"], "testKey");
    assert_eq!(data["group"], "MaaMac");
    assert_eq!(data["body"], "早班 & 晚班 · 任务已停止");
    let (request, data) = hook.join().unwrap();
    assert_eq!(request, "POST /events?token=local HTTP/1.1");
    assert_eq!(
        data,
        json!({
            "title":"MaaMac", "profile":"早班 & 晚班", "status":"stopped", "body":"早班 & 晚班 · 任务已停止"
        })
    );
}

#[test]
fn bark_checks_application_status_and_http_and_never_follows_redirects() {
    for (status, body, expected) in [
        (200, r#"{"code":400,"message":"privateKey"}"#, "错误码 400"),
        (200, "privateKey", "无法识别"),
        (307, r#"{"code":200}"#, "HTTP 307"),
        (401, "privateKey", "HTTP 401"),
    ] {
        let (base, received) = endpoint(status, body);
        let err = Bark
            .prepare(&format!("{base}/privateKey"), "测试配置", Event::Test)
            .unwrap()
            .send()
            .unwrap_err()
            .to_string();
        assert!(
            err.contains(expected) && !err.contains("privateKey"),
            "{err}"
        );
        let (_, payload) = received.join().unwrap();
        assert_eq!(payload["body"], "测试配置 · 这是一条测试通知");
    }
}
