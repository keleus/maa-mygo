# 模拟器内《明日方舟》安卓客户端更新评估

建议在下一次游戏强制换包时，先用 BlueStacks Desktop 和国服官服验证完整流程。当前版本没有自动安装 APK。MaaCore 更新、MaaResource 同步、游戏内资源下载和 [MaaMac 自身更新](client-update.md)分别处理。

## 已验证的下载路径

[鹰角的换包公告](https://ak.hypergryph.com/news/6239)说明了需要重新下载安装客户端的更新情形。2026 年 12 月 28 日检查[游戏官网](https://ak.hypergryph.com/)时，页面的 Android 下载入口为 [android_lastest](https://ak.hypergryph.com/downloads/android_lastest)，拼写沿用官网。实际请求经 launcher.hypergryph.com 跳转到 ak.hycdn.cn 上的 APK。中间服务对 HEAD 返回 405，使用仅取首字节的 Range GET 获得 206 和完整包大小 2,000,226,133 字节。没有下载整包或连接模拟器。这个结果只证明目前能定位安装包。链接、包名、签名和版本都要在下一次换包重新验证。

同一 APK 可能供多个配置使用，按下载来源和已校验的文件摘要去重。可缓存 ETag、大小及上次验证的版本来减少下载。探测时限制传输量和重定向次数，逐跳校验 HTTPS 与允许的域名。服务器忽略 Range 时终止探测，避免意外下载大文件。文件名和 ETag 只用于发现变化。

## 建议的执行流程

1. 在「设备连接」按配置提供「关闭」「仅提醒」「自动覆盖安装」选项。初次启用时列出目标实例、区服和流量提示。只接受明确选定的本机模拟器及已安装的游戏，复用 [蓝叠实例检测和区服映射](../src/engine/bluestacks.rs)。B 服单独使用 [哔哩哔哩游戏中心](https://app.biligame.com/detail/?id=101772)，渠道校验未完成时只提醒。应用商店版本、拆分包和 PlayCover 暂走原渠道。
2. 检查选中实例的 Android 启动状态、ADB 授权、包名、版本、签名和可用空间。自动安装与日常任务共用[串行队列](../src/service.rs)。蓝叠冷启动在检查更新时先启动 Android，暂缓直接打开游戏。仅在用户已启用并且没有运行中的游戏任务时安装。验证队列、测试连接和智能休息不触发安装。
3. 下载到独立暂存区，用 [APK Analyzer](https://developer.android.com/tools/apkanalyzer) 读取包名和版本号，用 [apksigner](https://developer.android.com/tools/apksigner) 验证签名。要求包名与预期渠道和已装版本一致、versionCode 严格增加、签名与可信基线及已装版本相符。按 [Android 更新规则](https://developer.android.com/google/play/app-updates)处理证书轮换。无法确认就停止并提示。发布前落实校验工具的分发方式，不能假定用户装有 Android SDK。
4. 安装前再次核对实例和包信息，按 [ADB 文档](https://developer.android.com/tools/adb)指定唯一设备执行 `adb -s <serial> install -r <apk>`，保留原应用数据。禁止自动卸载、清数据、降级或授予权限。安装阶段断连或超时后先查询实际版本，避免反复覆盖。遇到系统确认、签名冲突或空间不足时停下并说明原因。
5. 安装后重新读取包信息，确认目标版本并验证游戏可启动。维护期间推迟登录，遇到资源下载、协议或重新登录时单独提示，不能把安装成功标成日常任务成功。只恢复尚未执行的任务，避免重复消耗。

## 下次换包验收

先在隔离目录用模拟 ADB、离线响应和测试签名包覆盖同版、错服、降级、签名不符、断点续传、磁盘不足、切错实例和安装中断。再用获准的专用模拟器验证官服跨版本覆盖、数据保留和恢复队列。默认不对日常账号执行安装测试。
