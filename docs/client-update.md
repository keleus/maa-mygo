# 客户端与核心更新

![更新中心将核心、资源和客户端分开管理](images/mygo-updates.png)

| 操作 | 影响范围 |
| --- | --- |
| 替换 MaaMyGO.app | 只替换应用包，保留数据目录 |
| 安装所选渠道 | 按 Stable、Beta 或 Alpha 获取 MaaCore |
| 同步资源 | 更新游戏资源与活动关卡 |
| 回退核心 | 重新验证并切回清单记录的上一组核心和资源 |
| 下载更新、安装并重启 | 下载并核验 MaaMyGO 稳定发行版，替换应用后重新启动 |

## 从 MaaMac 迁移

MaaMyGO 沿用 `local.maamac.desktop` 和 `~/Library/Application Support/MaaMac/`，也支持显式设置绝对路径 `MAA_MAC_HOME`。不需要手工搬运配置。旧程序仍在运行时，新程序会因同一实例锁拒绝启动。更换应用名、安装路径或签名身份后，macOS 可能要求重新授权。

`settings.json` 保存用户设置，`installation.json` 指向活动安装与上一组版本。`runtime/`、`resources/`、`ota/`、`copilot/`、`results/` 分别保存核心、游戏资源、活动增量、作业和识别结果。不要把这些目录复制进应用包。

## 自动更新

完成初次配置后，后台按已保存的开关、检查间隔与定时前检查窗口运行。新配置默认自动检查客户端和同步资源，默认关闭自动安装客户端及自动更新核心。

若正在使用 Alpha，且已开启「按所选渠道自动更新 MaaCore」，本地选择 Stable 会让下一次核心更新按 Stable 执行。想继续跟踪 Alpha 就选择 Alpha。关闭核心自动更新后，客户端升级和资源同步均不会主动切换核心渠道。

运行库更新先下载到暂存区，验证内容和核心加载能力后再切换安装清单。手动队列可以抢占后台维护，定时任务优先于维护。某项检查失败可在「运行记录」中查看。

## MaaCore 下载来源

- **Alpha（内测版）** 从 [MaaAssistantArknights 官方 CI](https://github.com/MaaAssistantArknights/MaaAssistantArknights/actions/workflows/ci.yml) 查询 `dev-v2` 上成功的推送构建。已有较早 Alpha 时，客户端优先从 [keleus/maa-core-delta](https://github.com/keleus/maa-core-delta) 获取匹配本机版本的直达补丁，利用本地核心文件还原完整的官方 Actions 附件。补丁仓库每 20 分钟检查一次，尝试为前两个可用构建生成补丁。首次安装、跨渠道、没有匹配补丁或还原失败时，通过 `nightly.link` 下载官方完整附件。两条路径都要核对官方附件大小、SHA-256 和提交。自动更新无法实时查询时会跳过本次更新。
- **Stable 和 Beta** 以官方发布信息为准。从完整的非 Alpha 安装升级到更高版本时，优先尝试 [keleus/maa-core-delta](https://github.com/keleus/maa-core-delta) 的增量补丁。无法使用增量时先尝试该仓库的完整包镜像，再回退到官方完整包。最终运行库压缩包须与官方大小和 SHA-256 一致。

在「运行记录」中看到「增量还原成功」表示本次只下载了补丁。补丁发布晚于官方构建时，客户端会直接下载完整包，不会等待补丁。还原操作只读本地旧版本，验证通过后才切换核心。

## 发行版本

客户端仅查询 [keleus/maa-mygo 的稳定发行版](https://github.com/keleus/maa-mygo/releases)，检查版本、附件名称、大小、SHA-256、应用标识、架构与签名身份。自动安装需要单独开启，且会等待无待执行任务、无休息回访、无未保存编辑的空闲时机。替换或重新启动准备失败时会尝试恢复旧应用。

Actions 中的临时签名构建供手工验收，有效期 14 天。推送主分支只生成构建产物，不创建版本标签或公开发行版。正式发行需另行签名。用户自签的客户端若与发行签名不一致，需手动升级。
