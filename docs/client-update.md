# MaaMac 客户端更新与发布

[安装说明](guide.md#安装与初始化) · [游戏更新](game-update.md)

## 检查与安装

从 v0.3.3 开始，MaaMac 在完成首次设置后自动检查 [GitHub 最新稳定版](https://github.com/keleus/maa-mac/releases/latest)，默认间隔 6 小时。在「更新中心」可关闭自动检查或手动点「检查新版」。发布仓库留空时使用 `keleus/maa-mac`，自定义仓库请填写可信的 `owner/repository`。命令行可用 `--check-client` 单独查询。

1. 发现新版后，查看版本说明，点「下载更新」。[更新器](../src/update/client.rs)重新核对版本、架构、附件地址、大小和 GitHub 提供的 SHA-256。下载的是与首次安装相同的 DMG。
2. 更新器只读挂载镜像，复制应用到临时目录，核对应用标识、版本、架构、代码签名及当前版本的签名要求，再推出镜像。
3. 确认「安装并重启」后，更新器再次校验并原子交换应用包。旧进程退出后，新版从原位置打开。配置、任务记录、核心与资源保留在应用包外。

队列运行中、有排队或等待智能休息的任务、即将触发定时任务时，请稍后再安装。应用和暂存目录必须在同一卷，且安装位置可写。若使用临时签名、从本机签名切换至发布签名，或安装位置不支持替换，请退出旧版后手动从 DMG 覆盖安装。

替换后复核失败或无法创建重启进程时，更新器会尝试换回旧版。若新版启动后异常退出，请从[历史发布页](https://github.com/keleus/maa-mac/releases)手动重新安装。降级前先备份数据目录。

## 维护者发布流程

默认在本机 Apple Silicon Mac 上打包、签名和验证，再上传到对应的 GitHub Release。推送标签不会启动 macOS CI。[GitHub Actions](../.github/workflows/release.yml) 仅保留手动试构建入口，按需启用，手动试构建不会发布版本。

1. 同步更新 `Cargo.toml` 和 `Cargo.lock`，按[构建与验证](guide.md#构建与验证)完成本地测试。提交并推送到 main。若有其他本地改动，使用干净的独立工作树。
2. 准备 Xcode、Rust、Python 3、dmgbuild 2.0.0、OpenSSL 3 和已登录的 GitHub CLI。沿用正式发布证书的加密备份及配套钥匙串项目。可通过 `DMGBUILD` 和 `OPENSSL3` 指定可执行文件。
3. 运行 `scripts/release-local.sh` 可仅打包验证。正式发布时运行 `scripts/release-local.sh --publish /绝对路径/版本说明.md`，脚本会构建并验证，再创建版本标签、推送、上传 DMG 草稿，核对 GitHub 返回的 SHA-256 后公开为最新版。发布后复核公开下载的版本、摘要与签名。如发布中断，先检查已有标签和草稿，避免覆盖。

[签名脚本](../scripts/sign-release.sh)核对[证书 SHA-256 指纹](../scripts/release-cert.sha256)，使用临时钥匙串签名，指定要求绑定 `local.maamac.desktop` 和叶证书。发布版使用固定自签名证书，未经 Apple 公证。私钥和备份密码不得提交到仓库。更换证书需要安排手动迁移，系统可能再次要求授权。
