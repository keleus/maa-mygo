//! Only explicit, profile-scoped reporting choices can enable a data submission.
//! Do not forward arbitrary callback URLs or print request headers to the log.
use crate::model::Profile;
use anyhow::{Context, Result, bail, ensure};
use serde_json::Value;
use std::{
    io::Write,
    process::{Command, Stdio},
};

fn check<'a>(p: &Profile, r: &'a Value) -> Result<(&'a str, &'a str)> {
    let url = r["url"].as_str().context("缺少汇报地址")?;
    let key = match url {
        "https://penguin-stats.io/PenguinStats/api/v2/report" => "report_to_penguin",
        "https://backend.yituliu.cn/maa/upload/recruit"
        | "https://backend.yituliu.cn/maa/upload/stageDrop" => "report_to_yituliu",
        _ => bail!("忽略未经允许的汇报地址"),
    };
    ensure!(
        p.tasks.iter().any(|t| t.enabled
            && matches!(t.kind.as_str(), "Fight" | "Recruit")
            && t.params[key] == true),
        "未启用该平台的数据汇报"
    );
    let body = r["body"].as_str().context("缺少汇报内容")?;
    ensure!(
        body.len() <= 1024 * 1024 && serde_json::from_str::<Value>(body)?.is_object(),
        "汇报格式异常"
    );
    Ok((url, body))
}
pub fn submit(p: &Profile, r: &Value) -> Result<()> {
    let (url, body) = check(p, r)?;
    let mut headers = tempfile::NamedTempFile::new()?;
    writeln!(headers, "Content-Type: application/json")?;
    if let Some(fields) = r["headers"].as_object() {
        for (k, v) in fields {
            if !matches!(
                k.to_ascii_lowercase().as_str(),
                "x-penguin-idempotency-key" | "authorization" | "user-agent"
            ) {
                continue;
            }
            let value = v.as_str().context("汇报字段无效")?;
            ensure!(!value.contains(['\r', '\n', '\0']), "汇报字段无效");
            writeln!(headers, "{k}: {value}")?;
        }
    }
    let mut cmd = Command::new("/usr/bin/curl")
        .args([
            "-q",
            "--proto",
            "=https",
            "--fail",
            "--silent",
            "--max-time",
            "10",
            "--header",
        ])
        .arg(format!("@{}", headers.path().display()))
        .args(["--data-binary", "@-", url])
        .stdin(Stdio::piped())
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .spawn()?;
    let sent = cmd.stdin.take().unwrap().write_all(body.as_bytes());
    let status = cmd.wait()?;
    sent?;
    ensure!(status.success(), "汇报服务未接受请求");
    Ok(())
}
#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;
    #[test]
    fn report_requires_opt_in_and_an_exact_endpoint() {
        let mut p = Profile::new("test");
        let mut r =
            json!({"url":"https://penguin-stats.io/PenguinStats/api/v2/report","body":"{}"});
        assert!(check(&p, &r).is_err());
        p.tasks[1].params["report_to_penguin"] = json!(true);
        assert!(check(&p, &r).is_ok());
        r["url"] = json!("https://backend.yituliu.cn/maa/upload/recruit");
        assert!(check(&p, &r).is_err());
        r["url"] = json!("https://example.org");
        assert!(check(&p, &r).is_err());
    }
}
