# 用官方 MaaCore 验证五模型加速

2026-12-31 在 Apple M4、macOS 27.4 arm64、[上游提交 778dc3e3c6](https://github.com/MaaAssistantArknights/MaaAssistantArknights/tree/778dc3e3c63c56cdcff6477085557cea742df22d) 上完成。[Ubuntu 工作流](https://github.com/keleus/maa-core-delta/actions/runs/52800976695)构建 r3 组件并独立复建。客户端通过[下载加速包](../../../docs/client-update.md#core-ml-加速包)安装。此处的本地原型和 C++ 探针只供隔离测试。

## 复测

需要与上述提交一致的官方 Alpha 快照（含 installation.json），以及 Go、uv、Git、Xcode 命令行工具。指定 `MAA_MAC_FIXTURES` 可从专用快照克隆，未指定时由 [test_support](../../../scripts/test_support.py) 克隆活动安装清单、核心与资源。工作进程只在临时目录运行。实际截图和点击由模拟设备提供、拦截。

```sh
# 从仓库根目录运行
gh run download 52800976695 -R keleus/maa-core-delta -n coreml-r3-alpha-19857-18250956024-1 -D "$ARTIFACT"
sha=081b27e80dce90a161a8bb58c02547c64d421ad44b2a1c19925263241dada4b8
uv run --python 3.13 scripts/verify-ort-adapter.py --artifact "$ARTIFACT" --sha256 "$sha" --samples
uv run --python 3.13 scripts/verify-coreml.py --local "$ARTIFACT" --sha256 "$sha" --seed "$MAA_MAC_FIXTURES" --samples
```

设置 `ARTIFACT` 为新下载目录，`MAA_MAC_FIXTURES` 为官方 Alpha #19857 快照。Actions 测试附件保留七天，过期后需改用独立验证的同版本附件和摘要。默认下载 10 张公开图，`--samples` 使用 [35 张带摘要的公开图](../samples.json)。`--source` 可指定备有对应提交的 upstream 检出目录、utils.tar.gz 与 deps.tar.xz 的父目录。无此参数时脚本自行下载。缺失模型回放故意移除 rec.onnx，预期会有一次加载失败日志。

## 如何接入

- [prepare.py](prepare.py) 校验五个模型和 ONNX Runtime 1.29.0 头文件，准备固定尺寸 ONNX，使用 Zig 0.14.1 生成 arm64 macOS 14 动态库。该步骤不使用 Apple SDK 或预编译的 Core ML 模型。省略 --artifact 时才会编译本地原型。指定附件时验证[生产适配层](https://github.com/keleus/maa-core-delta/tree/d1ab89cfdf06b65103c0ab750882c4450a6c04e0/coreml/r3)和实际下载的两个动态库。
- [验证脚本](../../../scripts/verify-ort-adapter.py) 比对每个副本中的 MaaCore、MaaUtils 和 FastDeploy 与原件的 SHA-256。仅为在测试中调用官方库导出的 C++ 分析器，用匹配的头文件单独编译 [BattleProbe.cpp](../BattleProbe.cpp)。探针不参与 Go 任务测试，未重新编译或修改三个官方库。
- [适配层](adapter.c) 在私有副本的原 ONNX Runtime 路径提供同版 C API，将原库另存为 stock-ort.dylib。原运行库持有上游会话、输入、输出和绑定。按原始权重 SHA-256 和输入类型、形状选择加速路径。战斗使用 Run，FastDeploy 使用 RunWithBinding。私有运行库来自同版本 macOS arm64 wheel，单独加载，只共享 CPU 张量数据。私有会话关闭 ORT 的 CPU EP 后备，首次运行由 Core ML 在本机生成缓存。计数只能确认 Core ML 路径，不能证明 ANE 占用率。
- [Go 模拟任务](../../../internal/maacore/recognition_darwin_arm64_test.go) 覆盖 10 项只读规则、2 项带计数的文字识别和 3 次 SingleStep 选格判断。[独立回放](offline.py) 在隔离进程中比较原版、适配版和缺失文字模型的适配版。使用 r3 附件时还会改变原始识别图的说明字段以模拟权重摘要变化，并另测全局关闭加速。

## 离线结果

计时采用[最终分支附件](https://github.com/keleus/maa-core-delta/actions/runs/52800976695)，与[首轮附件](https://github.com/keleus/maa-core-delta/actions/runs/52799566463)的对照结论一致。两次成功构建的两个动态库和五份 ONNX 文件摘要相同，包内仅来源说明的提交链接有变化。

战斗每个样本运行 4 轮，计时取后 3 轮所有观测的中位数。OCR 计时用内置中文七行页和其中的“开始行动”一行，每项均用官方 AsstEvalOcr 文件接口调用 4 次，取后 3 次中位数。另对公开图中的 20 张 OCR 图各测一次准确性。下表计入原算法复核，不含下载、首次模型加载、设备传输和游戏等待。

| 操作 | 官方 CPU（毫秒） | 适配版（毫秒） |
| --- | ---: | ---: |
| 技能就绪 | 0.820 | 0.295 |
| 部署朝向 | 37.117 | 1.465 |
| 一帧血条 | 35.943 | 4.187 |
| 整页 OCR | 208.060 | 179.504 |
| 单行 OCR | 51.767 | 62.818 |

原版与适配版的 89 个技能位置和 40 个朝向分类一致。87 个血条框全部配对，最低 IoU 0.924。公开图的 467 行文字及矩形完全一致，置信度最大变化 0.000066。按人工标注，技能命中 83/88，朝向 36/40，血条 87/91，基建和战斗文字关键词 44/44、19/19。既有漏判仍在。

回放期间五个模型分别采纳 Core ML 结果 348、160、100、24、72 次。技能 8 次、血条 16 次触发原算法复核。识别器有 27 次走原路径，包含变宽输入。移除文字识别模型后，99 次识别均走原路径，其他四个模型采纳数不变。五模型组和缺失模型组分别检查了五份和四份编译缓存。

## 适用边界

单行文件 OCR 本轮变慢。AsstEvalOcr 每次重建原版识别器，适配层还需重新核对模型摘要。需要单独评估常驻任务、双运行库的内存成本和不同 macOS 版本。实验只面向当前 ORT API 29、固定模型和单个隔离工作进程。会话表和绑定表各限 32 项，私有模型一直保留至进程退出，暂未验证 WebGPU 并用、并发、热更新或长时间运行。

客户端安装测试通过本地 HTTP 服务提供 CI 的清单和 ZIP。验证时将 PATH 指向空目录，先故意移除识别图，确认探针拒绝切换。通过 `--client` 指定[Ubuntu 预览 DMG](https://github.com/keleus/maa-mygo/actions/runs/52801253445) 内已验签的可执行文件作为子进程探针。完整安装后切回官方再回退到 r3，核对五个独立缓存及四个官方库的摘要。六个区服 OCR、模拟公招、战斗和宿舍时钟通过。未对真实游戏、在线 Release 或全新系统做验证。请勿手工覆盖正式安装。
