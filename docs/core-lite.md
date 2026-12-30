# MaaCore 精简运行库与基建、战斗识别实验

MaaMyGO 0.4.7 的客户端已是 arm64。本机的 MaaCore 仍含双架构库、四个外服目录与原版模型。设备页的 AdbLite 只涉及设备连接。[当前更新流程](client-update.md)校验官方压缩包，未提供下列精简版本。此次只在临时副本中处理官方产物，未重编译 C++，未更改更新渠道或替换安装。

**建议保留两个候选。** `compact` 适合优先保留原模型和 OCR 性能的场景。`balanced` 在本轮测试中通过了与原版的逐项对照，ZIP 小 49.1%，但单帧 OCR 略慢。原先提议的 `mixed` 会漏判已就绪技能，`int8` 还会漏读基建设施和倒计时。

## 体积与配方

2026-12-30 在 Apple M4 上测试。MaaCore 为 `v6.24.0-beta.1-5-g1b82605302`，CI #19806，基础资源时间为 `2026-12-28 12:00:25`，无独立资源层，OTA 为 `12636318707443041166`。Python 对照使用 ONNX Runtime 1.29.0 CPU。

| 组别 | 模型处理 | 文件合计 MiB | 磁盘 MiB | ZIP MiB |
| --- | --- | ---: | ---: | ---: |
| `original` | 原版全区服、双架构 | 368.56 | 387.45 | 191.65 |
| `compact` | 保留国服原模型 | 214.91 | 230.61 | 134.50 |
| `fp16` | 文字检测保持 FP32，其余 6 个模型转 FP16 | 177.98 | 193.68 | 101.24 |
| `mixed` | 两个文字识别模型用 FP16，四个玩法模型用 INT8，文字检测保持 FP32 | 167.78 | 183.47 | 89.08 |
| **`balanced`** | 两个文字识别模型、技能和血条用 FP16，部署朝向用 INT8，文字检测和 BlackFlow 走廊模型保留原版 | **175.11** | **190.81** | **97.49** |
| `int8` | 国服 7 个模型全部转 INT8 | 153.21 | 168.91 | 73.87 |

全部精简组都做相同的三步处理。

1. 对 6 个动态库提取 arm64 切片。Python 解析结果与 `lipo -thin arm64` 逐字节核对，逐个通过 `codesign --verify --strict`。
2. 将各层 `resource/global` 移出运行路径。主包按国服测量，另对四个外服包分别做离线还原测试。
3. 去掉 JSON 字符串之外的空白，保留数字原文、键顺序和重复键。含 OTA 共检查 4,860 个文件，改写前后核对解析结果。

FP16 保留原始输入输出类型。INT8 使用 ONNX Runtime 动态量化，权重为 QUInt8，针对 Conv、MatMul、Gemm。转换后执行 ONNX 校验和 CPU 加载检查。走廊模型未做玩法测试，因此 `balanced` 保留原文件。

表中只统计 `runtime/<版本>`，排除客户端、拆出的外服目录、独立 OTA 和测试文件。磁盘按普通文件的分配块数合计，APFS 克隆之间可共享块。ZIP 是以相同参数 `zip -9 -X` 重打包的对照值。以此口径计，`balanced` 比原版少占 196.64 MiB 磁盘，压缩包小 94.16 MiB。

### 按区服拆包和还原

`--regions` 从原始快照提取每个区服在核心、独立资源层和 OTA 中的文件，按安装目录结构打成 ZIP。每次从精简主包新建副本，只解入一个本地生成的区服包，逐个文件与原始快照比对。随后在独立进程中按对应区服加载真实核心，运行 8 项通用和 1 项该语言专属的内置 OCR 用例。韩服独立文字识别模型随区服包保留原样。

| 区服 | 含对应 OTA 的 ZIP | 原版全区服 | `compact` 加单个区服包 | `balanced` 加单个区服包 |
| --- | ---: | ---: | ---: | ---: |
| YoStarEN | 6.74 MiB | 9/9 | 9/9 | 9/9 |
| YoStarJP | 7.23 MiB | 9/9 | 9/9 | 9/9 |
| YoStarKR | 14.82 MiB | 9/9 | 9/9 | 9/9 |
| txwy | 6.68 MiB | 9/9 | 9/9 | 9/9 |

目前[客户端加载逻辑](../internal/maacore/core.go)允许跳过缺失的区服目录。将来若提供精简渠道，应在启动外服任务前核对主包和区服资源版本及完整性，缺失时提示补装。上表只验证本地拆包、还原与 OCR，未实现线上分发、自动切换或外服实战。

## MaaCore 原生识别

### 基建和战斗文字

调用同步 `AsstEvalOcr`，要求 CPU 回调、顺序与样本一致，未启用 Apple Vision 补查。内置用例按[上游 OCR 兼容测试](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/1b82605302a9c041ea080f3e3093623d59b06de6/src/MaaWpfGui/Services/OcrCompatTestService.cs)核对行数、顺序、去空白文本和每行置信度。两张合成图分别包含两行、三行宿舍倒计时。公开截图按事先列出的关键词逐项计数，重复的心情、数值和时钟也要匹配，最低分为 0.75。

| 组别 | 内置国服用例 | 合成时钟 | 基建关键词 | 战斗关键词 | 进驻信息单帧 | OR-1 单帧 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| `original` | 9/9 | 2/2 | 44/44 | 19/19 | 438 ms | 228 ms |
| `compact` | 9/9 | 2/2 | 44/44 | 19/19 | 440 ms | 229 ms |
| `fp16` | 9/9 | 2/2 | 44/44 | 19/19 | 509 ms | 260 ms |
| `mixed` | 9/9 | 2/2 | 44/44 | 19/19 | 501 ms | 254 ms |
| `balanced` | 9/9 | 2/2 | 44/44 | 19/19 | 502 ms | 255 ms |
| `int8` | 6/9 | 1/2 | 38/44 | 19/19 | 377 ms | 224 ms |

单帧耗时使用客户端的 [EvalOCR](../internal/maacore/ocr.go)，每张图预先备好 PNG，连续运行 5 次取中位数。包括临时文件与单帧请求开销，排除截图传输。机器负载会影响耗时。全 INT8 将 `00:45:10` 读成 `00:45:1`，空白噪声图上读出 `1`，并漏掉了会客室、贸易站等关键词。

### 页面和设施识别

[Go 集成测试](../internal/maacore/lite_darwin_arm64_test.go)通过模拟 ADB 喂入截图。对 `Custom` 仅保留原识别条件和模板，覆盖动作成 `DoNothing`，清空跳转，检查实际命中的任务回调。各组均通过 8 个合成正反例和 13/15 个公开截图探针，共 **21/23**。进驻信息、制造站、贸易站、发电站、开始行动和战斗状态等均有命中。

两张旧基建总览图 `base-a`、`base-b` 在原版和精简版上都没有命中宿舍大、小模板。即使 OCR 能读到「宿舍」，也不能据此认定设施定位成功。这里检查的是两个模板能否命中，未完整运行[基建设施分析器](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/1b82605302a9c041ea080f3e3093623d59b06de6/src/MaaCore/Vision/Infrast/InfrastFacilityImageAnalyzer.cpp)的多目标定位、排序或换班流程。

**宿舍模板大小的独立诊断。** 在两份原版副本中保持识别区域和 0.90 门槛相同，第一份保留原图，第二份仅用双线性插值放大 `DormMini.png`，宽高系数均为 1.08。用真实核心的 `Custom` 对 30 张完整画面逐一探测。

| 小模板 | 两张总览图命中数 | 其余画面误命中数 |
| --- | ---: | ---: |
| 原始 49 × 28 | 0/2 | 0/28 |
| 放大后 53 × 30 | 2/2 | 0/28 |

放大系数是观察同一攻略的这两张旧图后选取的。结果说明匹配对缩放敏感，仍需其他分辨率与新版游戏画面验证。此项不计入六组成绩，未修改正式资源。

### 原生战斗回放

对 `SingleStep` 依次发送地图和 `SkillUsage`，让核心用地图坐标取图，运行[技能分类器](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/1b82605302a9c041ea080f3e3093623d59b06de6/src/MaaCore/Vision/Battle/BattlefieldClassifier.cpp)。下表列出核心保存的就绪分数，以及模拟 ADB 是否收到选中该格的请求。

| 场景 | 原版 | 原方案 `mixed` | 修订版 `balanced` |
| --- | --- | --- | --- |
| OR-1 [3, 5]，已就绪 | 0.999042，点 | **0.232725，不点** | 0.999041，点 |
| OR-1 [5, 5]，空格 | 0.000013，不点 | 0.016447，不点 | 0.000013，不点 |
| EP-1 [4, 5]，已就绪 | 0.999937，点 | 0.490939，点 | 0.999936，点 |

核心在 `c/n/y` 中取分数最大的类别，只有 `y` 表示已就绪。因此 EP-1 的 0.490939 仍会触发选中。模拟端点只在这一阶段接受并记录发往 `fixture` 的数字坐标点击，不转发。画面保持静止，测试只验证了是否尝试选中该格，未验证技能面板、技能释放或通关。

## 扩展到更多战斗画面

[对照脚本](../scripts/lite_battle.py)按同版核心的图像预处理和判定规则运行 ONNX。这里由人工指定图标、干员和血条位置。上面的三次原生回放另用核心实际裁出的图片交叉验证。两套样本的取点可以不同，指标分别统计。

| 组别 | 技能判断正确 | 就绪漏判 | 未就绪误报 | 朝向正确 | 血条命中 |
| --- | ---: | ---: | ---: | ---: | ---: |
| 原版、`compact`、`fp16`、`balanced` | 83/88 | 5/30 | 0/58 | 36/40 | 87/91 |
| `mixed`、`int8` | 71/88 | 17/30 | 0/58 | 36/40 | 88/91 |

- 89 个技能区域中有一个遮挡例，只参与相对原版的判断变化统计。其余 88 个以是否看见就绪图标为准。原方案改变 14 处判断，修订版改变 0 处。重复地图和相邻帧较多，不能外推成真实游戏总体准确率。
- 朝向取 96 × 96，四个方向分别判对右 19/21、下 2/4、左 9/9、上 6/6。向上样本来自 1-7 中安赛尔和 12F 的三帧。原版、FP16 与 INT8 的 40 个预测均一致。
- [血条检测](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/1b82605302a9c041ea080f3e3093623d59b06de6/src/MaaCore/Vision/Battle/BattlefieldDetector.cpp)将画面缩放到 640 × 640，阈值 0.3。[去重规则](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/1b82605302a9c041ea080f3e3093623d59b06de6/src/MaaCore/Vision/VisionHelper.h)按交叠面积占候选框面积大于 0.7 抑制。23 张正例按中心横向 24、纵向 16 像素容差匹配，另有 6 张无目标画面。各组均无多余框。比较版本时按同帧 IoU ≥ 0.5 一一配对，修订版 87 框全部配对，最小 IoU 为 0.924。原方案在 1-7 的一帧多找到了一个真实血条。
- [预处理子进程](../scripts/lite_resize.py)直接使用待测库自带的 OpenCV，避免和 Python 的 cv2 同进程加载。技能区域从 64 × 64 三次插值放大到 72 × 72，再取中心 64 × 64。EP-1 同一裁图使用两个 4.12 版本的库，有两个颜色通道值相差 1，动态 INT8 的就绪分数就会从 0.490939 变成约 0.596460。使用核心自带的库后与原生回放吻合。

## 本机复测

需要 Apple Silicon Mac、Go、uv、Xcode 命令行工具，以及已安装的双架构 MaaCore 和资源。脚本使用当前活动版本。要复核本页数字，请指定同一版本的安装清单和资源，可用 `MAA_MAC_FIXTURES` 指向其根目录。首次使用 uv 或 Go 可能需要联网获取依赖。

```sh
# 仅用本机内置 OCR、合成时钟与模拟截图检查原版和修订版
uv run --no-project scripts/bench-core-lite.py --variants balanced --require-equivalent

# 六组全部测量，额外下载公开样本并验证已安装客户端
uv run --no-project scripts/bench-core-lite.py --samples \
  --client /Applications/MaaMyGO.app/Contents/MacOS/MaaMyGO

# 对两个候选做严格对照，包括外服还原和本地构建的客户端
uv run --no-project scripts/bench-core-lite.py --samples --regions --variants compact balanced \
  --require-equivalent --client dist/MaaMyGO.app/Contents/MacOS/MaaMyGO

# 追加独立宿舍诊断，比较原版模板和放大 8% 的临时模板
uv run --no-project scripts/bench-core-lite.py --samples --variants balanced --dorm-check
```

- [脚本入口](../scripts/bench-core-lite.py)复用 `isolated_test()`。每组使用独立的运行库副本、用户目录和核心进程。只复制安装清单与活动资源层，不读取日常配置。样本、测试配置、图像、日志和生成包随临时目录清理。
- `--client` 运行 `--probe-runtime` 和 `--verify`，核对智能休息、内置排班表和 1-7 作战三项验证及空的设备命令记录。已安装的 0.4.7 通过六组验证，当前工作树临时构建的客户端通过原版、`compact` 与 `balanced` 验证。没有启动模拟器、运行实际基建或消耗理智。
- `--samples` 才下载[清单](../scripts/core-lite-samples.json)中 35 个固定 SHA-256 的公开样本，运行原生地图回放和扩展战斗测试。1-7 的 4:3 画面等比缩放至 960 × 720 并补左右黑边。其余整帧统一到 1280 × 720。样本来源包括 [MaaAI](https://github.com/MaaAssistantArknights/MaaAI/tree/7250cacc15c3b41c334937576d881845bee1ea71)、[MAA 关卡示例](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/1b82605302a9c041ea080f3e3093623d59b06de6/docs/.vuepress/public/images/zh-cn/combat-start-interface-example.png)、[1-7 攻略](https://arknights-kouryaku.com/2020/02/22/1-7/)、[基建](https://www.taptap.cn/moment/117252212798786998)、[OR](https://www.taptap.cn/moment/631223229645588636) 和 [EP](https://www.taptap.cn/moment/613866999885334363)。
- 默认打印差异，便于观察有损方案。`--require-equivalent` 会在所选组出现 OCR 检查结果改变、任务回调不同、原生分类不同、技能就绪或朝向翻转、血条框配对失败时返回非零。通过仅说明所选检查与本轮原版一致，分数仍可变化，原版也可能漏判。未加 `--samples` 时不会检查玩法模型的实际判定。
