# 公招识别路径与离线测量

Apple Silicon 上的同版本对照见 [Mac 识别性能与准确率](recognition-mac.md)。基建、战斗截图和不同精度 ONNX 模型的对照见[运行库精简实验](core-lite.md)。

默认公招直接提交 MaaCore 的 `Recruit` 任务。[Windows 客户端](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/1b82605302a9c041ea080f3e3093623d59b06de6/src/MaaWpfGui/Models/AsstTasks/AsstRecruitTask.cs#L25-L32) 和 [Mac 客户端](https://github.com/MaaAssistantArknights/MaaMacGui/blob/14b6f4db6da4d95ef1deea1b143eac30fc44188a/MeoAsstMac/Task%20Configurations/RecruitConfiguration.swift#L10-L23) 也采用这条路径。[MaaCore 的 times](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/1b82605302a9c041ea080f3e3093623d59b06de6/src/MaaCore/Task/Interface/RecruitTask.cpp#L47-L99) 控制本轮新开次数。

MaaMyGO 在同时招募上限和新开次数都大于 0 时才额外识别四格。进入公招后读取缓存帧。支持 `MaaMyGOFrameOcrV1` 的加速核心直接读取内存中的 BGR 帧。官方核心通过 [AsstEvalOcr](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/1b82605302a9c041ea080f3e3093623d59b06de6/src/MaaCore/Vision/Miscellaneous/OcrEvaluator.cpp) 一次分析整张图。文件接口按请求加载独立模型并接收文件路径，工作进程将 PNG 写入私有临时文件，调用结束即删除。根据页标题、语言、位置和置信度判断状态。未识别或矛盾的格子由 MaaCore 的无操作 Custom 任务补查。缺少单帧接口时直接走四格补查。

宿舍倒计时按原比例放入 1280 × 720 画布。安排下次检查时会优先识别固定位置的单行文字，实际轮换前一律走完整识别。支持内存接口的加速核心直接读 RGB，官方核心只在时钟明亮、对比度高时通过一次 `AsstEvalOcr` 传入多个区域。任意一行缺失、位置错误、置信度低于 0.99、格式异常或为零，整页回到原来的完整识别。检测到满心情条或接近纯色的图块也直接用完整识别。旧核心缺少接口或调用出错时，宿舍保留 Apple Vision 兼容路径。

## 可重复测试

在 Apple Silicon Mac 上运行 `python3 -B scripts/bench-recruit.py`。脚本复制本地活动运行库，在模拟 ADB 上使用两张中文合成画面，不执行真实公招。每种方法先测一次，再交替执行五轮取中位数。统计从读取已缓存的画面开始，到获得四格状态结束，包含必要的补查和队列回调等待。设备连接、进入页面和后续游戏操作不计入。

使用 `v6.24.0-beta.1-4-g1b4a608889` 的一次本地结果如下。

| 识别方式 | 进程首次，普通四格 | 热态中位数，普通四格 | 热态中位数，含锁定位 |
| --- | ---: | ---: | ---: |
| MaaCore 单帧 OCR | 181 ms | 172 ms | 171 ms |
| Apple Vision，超时后补查 | 3,524 ms | 73 ms | 130 ms |
| MaaCore 逐格 Custom | 2,407 ms | 2,476 ms | 2,488 ms |

三条路径最终都得到预期的四格状态。Vision 首次触发 1 秒超时，随后补拍四次。单帧 MaaCore 在这些样本中无需补拍。Vision 热态更快，但每轮任务队列使用独立工作进程，首次识别成本影响更大。以上数据仅覆盖合成文字、模拟截图和所测核心，不代表真实游戏画面的准确率或整轮公招耗时。
