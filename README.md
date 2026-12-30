# maa-mygo

**MaaMyGO** 是面向 Apple Silicon Mac 的非官方《明日方舟》自动化客户端。界面和任务管理使用 [MyGo](https://github.com/egoist/mygo) 与 Go 编写，游戏识别和操作交给 [MaaCore](https://github.com/MaaAssistantArknights/MaaAssistantArknights)。支持 macOS 14 及以上版本。

[下载正式版](https://github.com/keleus/maa-mygo/releases/latest) · [使用指南](docs/guide.md) · [界面与交互规范](docs/ui-design.md) · [版本与更新](docs/client-update.md) · [识别性能测试](docs/recognition.md)

**常用入口**　[配置基建排班表](docs/guide.md#基建排班表) · [设置定时范围](docs/guide.md#定时与完成后动作) · [查看执行进度](docs/guide.md#任务执行)

## 安装与升级

1. 已安装的用户可在「更新中心」检查客户端新版。首次安装请在[最新正式版](https://github.com/keleus/maa-mygo/releases/latest)下载 `MaaMyGO-v版本号-macos-aarch64.dmg`，用 `shasum -a 256 文件路径` 对照发布说明中的校验值。
2. 打开 DMG，把 `MaaMyGO.app` 拖到「应用程序」。正式版使用项目发行证书签名，未经 Apple 公证，macOS 可能阻止首次打开。
3. **从 MaaMac 升级**时，先正常退出旧应用，再打开 MaaMyGO。两者沿用同一个数据目录和实例锁。原有配置、MaaCore、游戏资源和识别结果可继续使用。首次全新安装则在「更新中心」选择渠道，点击「安装核心并同步资源」。
4. 在「设备连接」选择区服和连接方式，测试连接。检查「任务队列」中启用的任务、理智药及源石上限，先点「验证队列」，确认后再运行。

**客户端包不含 MaaCore 或游戏资源。** 替换应用不会改写核心。启动后的自动更新读取本地设置。若启用了核心自动更新，选定的 Stable、Beta 或 Alpha 渠道决定更新目标。已安装的 Alpha 不会被额外锁定。资源和客户端各有独立开关。

Apple Silicon 上安装官方 Alpha 后，在「更新中心 → Core ML 加速」选择「下载加速包」。有匹配的非官方 r3 组件时，客户端保留官方核心，首次在 Mac 上编译并验证五个模型后切换，无需安装 Python、Git 或 Xcode，也不拉取源码。可选「自动下载加速包」，暂无匹配版本时继续使用官方核心。需要按当前资源重新构建时，可另选「在本机编译」。详见[使用和回退说明](docs/client-update.md#core-ml-加速包)。

[maa-core-delta](https://github.com/keleus/maa-core-delta) 自动跟进 Alpha，保留历史 Stable 和 Beta 附件。客户端有匹配的直达补丁时会优先使用，无法使用补丁时自动切换到完整包。还原结果必须与官方发布或 CI 附件的大小和 SHA-256 一致。

## 可以做什么

- 管理多套配置，搜索、复制、拖动排列任务，为任务设置周计划，验证单项或从指定位置开始运行。
- 从内置排班表或本地 JSON 开始，按班次编辑房间干员、平移全天时段，检查空档和重叠，另存副本后用于当前任务。
- 在「任务执行」跟踪当前步骤、下一项、耗时和本次日志。返回队列调整下次配置时，仍可随时回到执行进度。
- 连接 ADB 模拟器或 PlayCover，按区服筛选开放关卡，运行理智作战、公开招募、基建换班等任务。
- 载入本地文件、内置作业与作业站编号，验证自动编队，查看识别结果、作战日报和运行记录。
- 设置一次性或重复定时计划，选择忙时跳过、排队或中断。应用驻留期间可自动更新和安排智能休息回访。

## 从源码构建

使用 `go.mod` 指定的 Go 版本和 Python 3.11 或更高版本。客户端以 `CGO_ENABLED=0` 编译，运行时通过 [purego](https://github.com/ebitengine/purego) 加载系统框架与外部 MaaCore。打包只生成 macOS arm64 客户端。

```sh
go mod download
python3 -B scripts/test-mygo.py
scripts/package.sh
scripts/dmg.sh
```

生成的应用、DMG 和 SHA-256 文件位于 `dist/`。macOS 上可用 `python3 -B scripts/verify-dmg.py dist/MaaMyGO-v0.4.12-macos-aarch64.dmg` 只读挂载并验签。

[GitHub Actions 工作流](.github/workflows/mygo.yml) 在 Ubuntu 上交叉编译，使用 `rcodesign` 临时签名，并由 [go-dmg-writer](https://github.com/JetBrains/go-dmg-writer) 生成磁盘镜像。测试在本机运行。Linux 本地打包前可先运行 `export PATH="$(scripts/ci-signing-tool.sh):$PATH"`。推送与客户端版本一致的稳定版标签后，Ubuntu 会使用项目发行证书签名并自动发布。详见[发行流程](docs/client-update.md#发行版本)。

## 开发与许可

[测试和命令行说明](docs/guide.md#开发验证)涵盖隔离测试、兼容性检查和常用命令。若需反馈问题，请附系统版本、客户端版本、核心版本和相关日志片段，移除设备地址、账号和推送凭据。

本项目按 [AGPL-3.0](LICENSE) 分发。感谢 MAA、MyGo 与各依赖项目的贡献者。[第三方许可](assets/mygo/THIRD-PARTY.txt)随应用一起分发。请自行评估自动化的使用风险。
