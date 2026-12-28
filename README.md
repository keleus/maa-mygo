# MaaMac

MaaMac 是 [MaaAssistantArknights](https://github.com/MaaAssistantArknights/MaaAssistantArknights) 的非官方 macOS 客户端，使用 Rust 和 GPUI 编写，调用 MaaCore 执行《明日方舟》任务。

这是我按个人喜好开发、供自己日常使用的项目，与 MAA Team 没有隶属或合作关系。官方客户端请前往 [MAA 官网](https://maa.plus/)。

## 和官方 Mac 版有什么不同？

- 每套配置独立保存设备和任务。每个定时可以单独选任务，比如早上跑日常，中午只收基建。
- 队列支持拖动排序，右键可以只运行一项，或从选中的任务开始运行。
- 关闭窗口后可在菜单栏继续运行，完成时可通过 Bark 或 Webhook 推送结果。
- 自动战斗可以用干员名册预检编队，作战日报可以对比各关卡的材料掉落效率。

## 运行

目前面向 Apple Silicon 和 macOS 14 及以上版本。安装 Xcode 工具链和稳定版 Rust 后，在仓库根目录运行 `cargo run --locked`，按首次设置向导安装 MaaCore 和游戏资源。

详见[使用指南](docs/guide.md)和[功能对照](docs/parity.md)。

## 许可

本项目采用 [AGPL-3.0-only](LICENSE)。使用 MaaCore 前请阅读 [MAA 用户协议](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/dev-v2/terms-of-service.md)。
