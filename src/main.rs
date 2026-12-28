mod adb;
mod calendar;
mod catalog;
mod choices;
mod completion;
mod copilot;
mod daily;
mod data;
mod editor;
mod engine;
mod import;
mod model;
mod permission;
mod push;
mod report;
mod rest;
mod roster;
mod service;
mod stages;
mod ui;
mod update;

use anyhow::{Context, Result, bail};
use engine::{Mode, Request};
use model::{Settings, home};
use update::Action;

fn main() -> Result<()> {
    model::validate_test_home()?;
    let mut args = std::env::args().skip(1);
    let command = args.next();
    match command.as_deref() {
        Some("--worker") => return engine::worker(),
        Some("--probe-runtime") => {
            return engine::process(Request {
                runtime: serde_json::from_str(&args.next().context("runtime")?)?,
                profile: model::Profile::new("验证"),
                mode: Mode::Probe,
            });
        }
        _ => (),
    }
    std::fs::create_dir_all(home())?;
    let lock = std::fs::File::create(home().join("instance.lock"))?;
    fs2::FileExt::try_lock_exclusive(&lock).context("已有实例运行，请先退出其他窗口")?;
    let mut settings = Settings::load(&home())?;
    if !home().join("settings.json").exists() {
        settings.save(&home())?;
    }
    match command.as_deref() {
        Some("--check-client") => {
            anyhow::ensure!(args.next().is_none(), "客户端检查不接受参数");
            let repo = update::client::repository(&settings);
            match update::client::check(repo)? {
                Some(r) => println!(
                    "MaaMac v{} · {} · {} · https://github.com/{repo}/releases/tag/{}",
                    env!("CARGO_PKG_VERSION"),
                    r.tag,
                    if !r.newer {
                        "无需更新"
                    } else if r.downloadable {
                        "有新版本"
                    } else {
                        "暂无匹配的 DMG"
                    },
                    r.tag
                ),
                None => println!("{repo} 尚未发布稳定版"),
            }
        }
        Some("--setup") | Some("--install") | Some("--resources") | Some("--check")
        | Some("--rollback") => {
            let action = match command.as_deref() {
                Some("--setup") => Action::Setup,
                Some("--install") => Action::Install,
                Some("--resources") => Action::Resource,
                Some("--rollback") => Action::Rollback,
                _ => Action::Check,
            };
            let channel = match (args.next(), &action) {
                (None, _) => settings.core_channel,
                (Some(s), Action::Setup | Action::Install | Action::Check) => {
                    update::Channel::parse(&s)?
                }
                _ => bail!("此操作不接受更新渠道"),
            };
            if args.next().is_some() {
                bail!("仅可指定一个更新渠道")
            }
            println!("{}", update::run(action, channel, |s| println!("{s}"))?);
        }
        Some("--verify" | "--connect" | "--run" | "--control" | "--launch-game") => {
            if let Some(name) = args.next() {
                settings.selected = settings
                    .profiles
                    .iter()
                    .position(|p| p.name == name)
                    .context("没有同名配置")?;
            }
            let mode = match command.as_deref() {
                Some("--control") => {
                    anyhow::ensure!(args.next().is_none(), "只可指定一个配置名");
                    return engine::session(&update::installed()?.active, settings.current());
                }
                Some("--run") => Mode::Run,
                Some("--launch-game") => {
                    anyhow::ensure!(args.next().is_none(), "只可指定一个配置名");
                    Mode::LaunchGame
                }
                Some("--connect") => Mode::Connect,
                _ => Mode::Verify,
            };
            let result = engine::process(Request {
                runtime: update::installed()?.active,
                profile: settings.current().clone().without_push(),
                mode,
            });
            if mode.runs_tasks() {
                let event = if result.is_ok() {
                    push::Event::Success
                } else {
                    push::Event::Failed
                };
                for delivery in push::dispatch(settings.current(), &settings, event, |msg| {
                    eprintln!("{msg}");
                }) {
                    let _ = delivery.join();
                }
            }
            result?;
        }
        Some("--config") => {
            let name = args.next().context("请填写配置名")?;
            settings.selected = settings
                .profiles
                .iter()
                .position(|p| p.name == name)
                .context("没有同名配置")?;
            settings.save(&home())?;
            ui::start(settings, service::Service::new()?);
        }
        Some("--import") => {
            let path = args.next().context("请指定 JSON 配置文件")?;
            let (next, note) = import::load(&settings, std::path::Path::new(&path))?;
            next.save(&home())?;
            println!("{note}");
        }
        Some("--init") => settings.save(&home())?,
        None => ui::start(settings, service::Service::new()?),
        _ => bail!(
            "可用命令 --config 配置名 --import 文件 --init --check-client --check [渠道] --setup [渠道] --install [渠道] --resources --rollback --verify [配置名] --connect [配置名] --launch-game [配置名] --control [配置名] --run [配置名]"
        ),
    }
    Ok(())
}

#[cfg(test)]
mod tests;
