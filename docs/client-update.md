# 客户端与核心更新

![更新中心将核心、资源和客户端分开管理](images/mygo-updates.png)

| 操作 | 影响范围 |
| --- | --- |
| 替换 MaaMyGO.app | 只替换应用包，保留数据目录 |
| 安装所选渠道 | 按 Stable、Beta 或 Alpha 获取 MaaCore |
| 同步资源 | 更新游戏资源与活动关卡 |
| 下载加速包 | 下载并核验与已安装 Alpha 对应的五模型 Core ML 组件 |
| 在本机编译 | 为已安装的 Alpha 和当前权重构建、验证并切换 Core ML 核心 |
| 切回官方核心 | 使用同一 Alpha 的通用版，保留当前游戏资源 |
| 回退核心 | 重新验证并切回清单记录的上一组核心和资源 |
| 下载更新、安装并重启 | 下载并核验 MaaMyGO 稳定发行版，替换应用后重新启动 |

## 从 MaaMac 迁移

MaaMyGO 沿用 `local.maamac.desktop` 和 `~/Library/Application Support/MaaMac/`，也支持显式设置绝对路径 `MAA_MAC_HOME`。不需要手工搬运配置。旧程序仍在运行时，新程序会因同一实例锁拒绝启动。更换应用名、安装路径或签名身份后，macOS 可能要求重新授权。

`settings.json` 保存用户设置，`installation.json` 指向活动安装与上一组版本。`runtime/`、`resources/`、`ota/`、`copilot/`、`results/` 分别保存核心、游戏资源、活动增量、作业和识别结果。不要把这些目录复制进应用包。

## 自动更新

完成初次配置后，后台按已保存的开关、检查间隔与定时前检查窗口运行。新配置默认自动检查客户端和同步资源，默认关闭自动安装客户端及自动更新核心。

若正在使用 Alpha，且已开启「按所选渠道自动更新 MaaCore」，本地选择 Stable 会让下一次核心更新按 Stable 执行。想继续跟踪 Alpha 就选择 Alpha。关闭核心自动更新后，客户端升级和资源同步均不会主动切换核心渠道。

运行库更新先下载到暂存区，验证内容和核心加载能力后再切换安装清单。检查核心版本和自动更新期间仍可编辑、保存和运行任务。手动操作会先取消检查或暂停后台维护，等待清理完毕再继续。定时任务优先于后台维护。点击「停止」会取消本轮自动更新，后续仍按更新间隔和定时计划检查。某项检查失败可在「运行记录」中查看。

### GitHub 查询与限流

- 如果本机已安装 [GitHub CLI](https://cli.github.com/) 并登录 github.com，客户端优先调用 `gh api` 只读查询公开的发布信息、官方构建记录和资源文件清单。支持 Homebrew 默认安装路径及 PATH。无需在 MaaMyGO 中填写令牌，下载包与第三方 CDN 不使用 `gh` 凭据。
- 没有可用的 `gh` 会话时，客户端和 Stable、Beta 核心先尝试 GitHub Release 页面，从对应附件行读取 SHA-256，再核对精确大小。页面无法解析时回退到匿名 API。Beta 的版本号由 MAA 官网指定。
- Alpha 只信任官方 Actions 记录。通过 `gh` 查询时缓存两分钟，已是最新则省去附件列表请求。遇到 HTTP 403 或 429 时，当前进程暂停请求对应主机，参考 `Retry-After` 和额度重置时间。API 和发布页分别计时。
- 游戏资源优先查询官方版本并从 GitHub 直接下载。版本查询失败时参考 jsDelivr 缓存，缓存可能滞后。直连包下载失败时，备用 CDN 包须通过官方 Git 文件清单校验。

## MaaCore 下载来源

- **Alpha（内测版）** 从 [MaaAssistantArknights 官方 CI](https://github.com/MaaAssistantArknights/MaaAssistantArknights/actions/workflows/ci.yml) 查询 `dev-v2` 上成功的推送构建。已有较早 Alpha 时，客户端优先从 [keleus/maa-core-delta](https://github.com/keleus/maa-core-delta) 获取匹配本机版本的直达补丁，利用本地核心文件还原完整的官方 Actions 附件。补丁仓库每 20 分钟检查一次，尝试为前两个可用构建生成补丁。首次安装、跨渠道、没有匹配补丁或还原失败时，通过 `nightly.link` 下载官方完整附件。两条路径都要核对官方附件大小、SHA-256 和提交。自动更新无法实时查询时会跳过本次更新。
- **Stable 和 Beta** 以官方发布信息为准。[keleus/maa-core-delta](https://github.com/keleus/maa-core-delta) 只保留这两个渠道的历史附件。客户端会尝试匹配的历史增量和镜像，找不到时使用官方完整包。最终运行库压缩包须与官方大小和 SHA-256 一致。

在「运行记录」中看到「增量还原成功」表示本次只下载了补丁。补丁发布晚于官方构建时，客户端会直接下载完整包，不会等待补丁。还原操作只读本地旧版本，验证通过后才切换核心。

## Core ML 加速包

在 Apple Silicon Mac 上安装官方 Alpha 后，打开「更新中心 → Core ML 加速」，选择「下载加速包」。客户端从 [keleus/maa-core-delta](https://github.com/keleus/maa-core-delta/releases) 下载非官方 r3 组件。首次安装由 macOS 编译并缓存模型。无需安装 Python、uv、Git、Xcode 或命令行工具。组件采用 ad-hoc 签名，未经 Developer ID 公证。

- **版本匹配**　只接受与当前官方 Alpha 构建号、提交和附件 ID 相符的 `coreml-r3-alpha-<构建号>-<附件 ID>`。旧清单缺少附件编号时，先查询相同提交的官方构建记录。客户端核对发布者、构建来源、附件大小及 SHA-256、四份官方库和五份原始权重，再检查组件的文件名及逐文件摘要。
- **安装验证**　客户端复制官方核心和底包，保留原安装。适配层和私有 ONNX Runtime 只放入加速副本。独立进程加载核心和已选资源，五个模型都试跑成功后才切换并显示「Core ML r3」。缺少对应包、下载取消或验证失败均保留原安装。无需重新编译 MaaCore。
- **构建来源**　两台 Ubuntu 运行器分别从官方 Alpha 提取权重、预检、转换五张图并交叉编译适配层。ZIP 和清单逐字节一致才通过审核。实际 Core ML 推理由 Mac 验证，详见[离线对照](../experiments/recognition/ort/README.md)。
- **自动加速**　新安装默认关闭。「自动下载加速包」和「自动在本机编译」互斥。旧版已开启的本机编译偏好保留。确认手动下载加速包会关闭自动本机编译。选择自动下载后，桌面端在官方 Alpha 安装就绪后检查，包尚未发布时按检查间隔重试。旧 r2 可自动升级。已经使用 r3 或本机编译版时不会重复下载。
- **资源更新**　技能、朝向、血条、文字检测和文字识别分别校验权重。游戏资源覆盖某个模型，或输入尺寸不适用时，仅对应模型走原有推理路径。可在启动前设置 `MAA_MYGO_DISABLE_COREML=1` 暂停加速。
- **还原**　在更新中心选择「切回官方核心」保留当前游戏资源。「回退核心」恢复上次保留的整组安装。这两个界面操作同时关闭自动下载加速包，以免立刻重新启用。命令行 `--install-coreml` 和 `--use-official-core` 只切换运行库，不修改自动加速设置。

## 发行版本

客户端仅查询 [keleus/maa-mygo 的稳定发行版](https://github.com/keleus/maa-mygo/releases)，检查版本、附件名称、大小、SHA-256、应用标识、架构与签名身份。自动安装需要单独开启，且会等待无待执行任务、无休息回访、无未保存编辑的空闲时机。替换或重新启动准备失败时会尝试恢复旧应用。

Actions 中的临时签名构建供手工验收，有效期 14 天。推送主分支只生成构建产物，不创建版本标签或公开发行版。用户自签的客户端若与发行签名不一致，需手动升级。

### 维护者发布步骤

1. 同步更新 `mygo.json` 和 `internal/client/release.go` 中的版本号，将改动提交并推送至 `main`。
2. 在该提交上创建并推送 `v主版本.次版本.修订号` 标签。可在 Mac 上执行 `scripts/release-local.sh --publish /path/to/notes.md`，也可用下方命令直接推送。附注标签的说明会写入发布页，轻量标签使用上次发布以来的提交摘要。
3. 在 [GitHub Actions](https://github.com/keleus/maa-mygo/actions/workflows/mygo.yml) 查看构建、签名和发布结果。发布任务会核对标签指向、版本号和 DMG 校验值，确认 GitHub 草稿中的附件与签名任务输出一致后，才将它设为最新正式版。上传中断时，检查草稿和运行日志，避免重复发版。

```sh
tag="v$(jq -r .version mygo.json)"
git tag -a "$tag" -F /path/to/notes.md
git push origin "refs/tags/$tag"
```

工作流在 Ubuntu 上交叉编译并使用 `rcodesign` 签名。发行凭据来自 GitHub 环境 `macos-release` 的 Secret `MAAMAC_SIGNING_IDENTITY_BASE64`，内容为包含证书与私钥的 PEM 文件的 Base64 编码。只有签名步骤读取该值。发布任务单独获得写入 Release 的权限。普通推送和拉取请求不使用发行凭据。

需要演练时，从 Actions 手动选择 `main` 并勾选 `signing_test`。工作流会生成保留一天的 `MaaMyGO-signed-arm64`，不会创建标签或 Release。可下载其中的 DMG 和同名校验文件，在 Mac 上用 `python3 -B scripts/verify-dmg.py 文件路径` 核对签名与隔离启动。直接运行不带参数的 `scripts/release-local.sh` 仍可在本机签名和打包。
