# MaaMac

MaaMac 是 [MaaAssistantArknights](https://github.com/MaaAssistantArknights/MaaAssistantArknights) 的非官方 macOS 客户端，使用 Rust 和 GPUI 编写，调用 MaaCore 执行《明日方舟》任务。

这是我按个人喜好开发、供自己日常使用的项目，与 MAA Team 没有隶属或合作关系。官方客户端请前往 [MAA 官网](https://maa.plus/)。

## 和官方 Mac 版有什么不同？

- 每套配置独立保存设备和任务。每个定时可以单独选任务，比如早上跑日常，中午只收基建。
- 队列支持拖动排序，右键可以只运行一项，或从选中的任务开始运行。
- 关闭窗口后可在菜单栏继续运行，完成时可通过 Bark 或 Webhook 推送结果。
- 自动战斗可以用干员名册预检编队，作战日报可以对比各关卡的材料掉落效率。

## 安装与更新

适用于 Apple Silicon Mac，需 macOS 14 或更高版本。[下载最新 DMG](https://github.com/keleus/maa-mac/releases/latest)，打开后将 MaaMac 拖入「应用程序」，再从那里启动，按向导安装 MaaCore 和游戏资源。

发布版沿用固定的自签名证书，未经 Apple 公证。首次打开如被拦截，请先确认下载来源可信，再按 [Apple 的说明](https://support.apple.com/zh-cn/102445)前往「系统设置 → 隐私与安全性 → 仍要打开」。从本机构建版切换时，请先退出旧版并手动覆盖，可能需要重新授权。

后续发现新版时，在「更新中心」点「下载更新」，再点「安装并重启」。应用会原位替换，保留配置。沿用同一签名可减少重复授权提示。

详见[使用指南](docs/guide.md)、[源码构建](docs/guide.md#构建与验证)和[功能对照](docs/parity.md)。

## 许可

本项目采用 [AGPL-3.0-only](LICENSE)。使用 MaaCore 前请阅读 [MAA 用户协议](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/dev-v2/terms-of-service.md)。
