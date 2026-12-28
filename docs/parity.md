# MaaMac 功能对照与验收

核对日期为 2026 年 12 月 27 日。基线为 [MAA 官网](https://maa.plus/)、[稳定版清单](https://api.maa.plus/MaaAssistantArknights/api/version/stable.json) 和 [GitHub v6.23.5](https://github.com/MaaAssistantArknights/MaaAssistantArknights/releases/tag/v6.23.5)。本次还下载了官方 `MAA-v6.23.5-macos-universal.dmg`，校验摘要后只读挂载，核对到应用版本 `v6.23.5`、构建号 `1057`、最低系统 `14.0`。Windows 部分按同版本源代码和手册核对，未在 Windows 机器上逐页运行。

## 官网 Mac 版与 Windows 版

官网 Mac 版已经具备常用日常任务、每日定时、PlayCover、ADB、仓库与干员识别、作业、小工具和资源更新。[对应版本的 Mac 界面源码](https://github.com/MaaAssistantArknights/MaaMacGui/tree/14b6f4db6da4d95ef1deea1b143eac30fc44188a/MeoAsstMac) 还包含抽卡和像素画等专用界面。用户能感受到的差异主要在多套设置如何共存、任务如何组合以及运行冲突如何处理。

- 官方 Mac 的 [TaskTimerManager.swift](https://github.com/MaaAssistantArknights/MaaMacGui/blob/14b6f4db6da4d95ef1deea1b143eac30fc44188a/MeoAsstMac/Utils/TaskTimerManager.swift) 按时分触发当前日常队列，忙时跳过。其 [ResourceUpdater.swift](https://github.com/MaaAssistantArknights/MaaMacGui/blob/14b6f4db6da4d95ef1deea1b143eac30fc44188a/MeoAsstMac/Utils/ResourceUpdater.swift) 已有 GitHub 和 Mirror 酱选项。
- Windows 的 [定时手册](https://docs.maa.plus/zh-cn/manual/introduction/others.html) 和 [TimerSettings.cs](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/v6.23.5/src/MaaWpfGui/Configuration/Global/TimerSettings.cs) 展示了最多八组定时、选择配置、强制启动、提前通知和唤醒等能力。强制启动还涉及重启游戏。Windows 端的设置和任务面板可以从 [MaaWpfGui 视图目录](https://github.com/MaaAssistantArknights/MaaAssistantArknights/tree/v6.23.5/src/MaaWpfGui/Views/UserControl) 逐项复核。
- 本客户端将设备、任务和多个时间点保存在每套配置里。改动另一套配置时，已经排队的任务保留入队时的副本。不同队列由独立子进程串行执行，运行中保持所用资源版本一致。

![配置和执行时限](images/profiles.png)

## 活动选关的对照

核对 Windows 版的 `StageManager.cs` 和[官方活动源](https://api.maa.plus/MaaAssistantArknights/api/gui/StageActivityV2.json)后，客户端按区服读取 `sideStoryStage`、组内活动时间和单关覆盖时间，检查最低核心版本，用 `item_index.json` 将掉落 ID 转成名字。用本地 `stages.json`、地图索引补入可搜索的主线关卡。手输的未收录编号可以交给核心，但离线参数通过不代表能在游戏中导航。

2026-12-27 验证时，官服和 B 服清单中“未许之地”复刻已于 12 月 26 日结束。此时应能[查看空窗说明](images/empty.png)。[美服活动列表](images/activity.png)使用同日开放的 Act or Die 复刻数据。测试窗口内用鼠标从普通列表选择 AD-8、从活动入口选择 AD-7，另外验证了输入 `ad-8` 回车写入 `AD-8`。没有修改真实用户的区服或游戏状态。

## Windows 任务面板对照

对照 [MaaWpfGui 任务面板](https://github.com/MaaAssistantArknights/MaaAssistantArknights/tree/v6.23.5/src/MaaWpfGui/Views/UserControl/TaskQueue)、[任务参数协议](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/v6.23.5/docs/zh-cn/protocol/integration.md)与[核心任务入口](https://github.com/MaaAssistantArknights/MaaAssistantArknights/tree/v6.23.5/src/MaaCore/Task/Interface)。临时选项与执行参数分开处理，切换模式后不会把无关的设置发给核心。基建智能模式、轮换模式的区别见[基建换班协议](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/v6.23.5/docs/zh-cn/protocol/base-scheduling-schema.md)。

![按星级设置公招](images/recruit.png)

- 设置招募上限后，客户端复用 MaaCore 进入公开招募页时的画面，用 macOS Vision 在本机识别四个招募位。只对不确定的位置调用核心复核。读图失败、未认出页面标题或识别超过 1 秒时，改由核心检查全部位置。复核后仍不确定的位置按占用计算。不限上限或仅识别标签时跳过这一步。
- [公招计算器](images/calc.png)使用当前区服资源，本地枚举最多三个标签的组合。核心 v6.23.5 仍未执行独立的加急次数上限，常规界面只提供是否启用加急。
- [基建设施](images/rooms.png)与[排班方案](images/schedule.png)使用独立设置页。内置排班表使用相对资源标识，换核心版本时重新解析。[编辑时段](guide.md#调整排班时段)支持逐项修改、锁定间隔和全表跨日偏移。选择本地 JSON 后会立即导入数据目录的 `custom_infrast/`，选班和编辑都使用副本。旧配置可点「导入当前表」。编辑内置表时，保存会切换到独立副本。开启顺序轮换后，以配置、排班文件和起始班次记录进度。
- [集成战略](images/theme.png)按主题过滤模式、难度和分队。黑流快速飞三层只覆盖执行副本中的阵容，关闭后仍可使用原来的开局设置。
- [队列中的作业卡](images/battle.png)和[干员养成](images/plan.png)支持列表编辑。独立作业页的用法见[自动战斗](guide.md#自动战斗)。

## Windows 自动战斗与保全派驻

2026 年 12 月 28 日核对了 [v6.23.5 的作业页](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/v6.23.5/src/MaaWpfGui/ViewModels/UI/CopilotViewModel.cs)、[开发分支对应提交](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/73665109f4f1ea4f8e5d15e185c937e191aa04bf/src/MaaWpfGui/ViewModels/UI/CopilotViewModel.cs)和[使用手册](https://docs.maa.plus/zh-cn/manual/introduction/copilot.html)。两版 Windows 都从 [resource/copilot](https://github.com/MaaAssistantArknights/MaaAssistantArknights/tree/v6.23.5/resource/copilot) 递归读取作业，归档放在 `old/`。具体关卡和打法随资源发布。代码里保留了[职业名称别名和装备显示规则](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/v6.23.5/src/MaaWpfGui/Models/Copilot/SSSCopilotModel.cs)以及核心的战斗逻辑。

| 功能 | MaaMac 的处理 |
| --- | --- |
| [单个作业](images/copilot-single.png) | 输入数字、`prts://`、旧版 `maa://`、分享链接或本地 JSON。预览编队与替代组、技能、练度、模组、地图和参考视频。只在预览和执行副本上修正旧格式 |
| [多个作业](images/copilot-list.png) | 作业集按作者顺序展开，`difficulty` 为 0 或 1 时加普通，为 2 时加突袭，为 3 时两种各加一次。重复关卡和自定导航名保留。全部载入成功后再修改列表 |
| [战斗设置](images/copilot-settings.png) | 支持选择编队、补信赖、助战、忽略属性、额外干员及技能。可以用本机识别结果或[导入的完整名册](images/copilot-roster.png)做预检。Windows 的[额外干员模组字段](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/v6.23.5/src/MaaWpfGui/Models/AsstTasks/AsstCopilotTask.cs)仍属预留，保留导入值，核心实际只读取姓名和技能 |
| [保全派驻](images/copilot-sss.png) | 合并已安装的核心、资源包和热更新目录，按相对路径去重并兼容旧版中文文件名。可同时收藏多份，执行时仅勾选一份，可循环。[核心入口](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/v6.23.5/src/MaaCore/Task/Interface/SSSCopilotTask.cpp)禁用自动编队和助战，需手动准备 |
| 悖论模拟 | 根据地图和干员资源解析 `mem_` 关卡。单份和列表分别交给 [ParadoxCopilot](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/v6.23.5/src/MaaCore/Task/Interface/ParadoxCopilotTask.cpp) 的 `filename` 和 `list` |
| 进度 | 按[核心载入回调](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/v6.23.5/src/MaaCore/Task/Miscellaneous/MultiCopilotTaskPlugin.cpp)标出原列表行。收到同一任务和任务链的三星或突袭成功回调后，才取消对应行的勾选。配置切换、列表改动和主动停止都会校验原任务 |

独立页与日常任务共用设备和核心，分别构造任务。可以主动把勾选项加入队列，新卡默认关闭。站内搜索和下载使用[作业站的公开接口](https://github.com/ZOOT-Plus/zoot-plus-frontend/tree/20f4a77d8fceeb38f639b92273de55f9e688ca57/src/apis)。评价必须手动确认，没有通关后自动点赞、外部账号同步或自动执行 Windows 脚本。

## 干员名册与作战日报

[Windows 的名册判定](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/v6.23.5/src/MaaWpfGui/Helper/OperBoxAssistHelper.cs)要求一图流来源且包含技能信息。[MaaCore](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/v6.23.5/src/MaaCore/Config/Miscellaneous/OperBoxDataConfig.cpp)按 ID 匹配干员，检查精英化、等级、技能等级与专精之和，以及所需模组是否解锁。MaaMac 支持导入这类 Windows 文件，单个和多个作业共用预检。原有的本机识别名册仍可选，缺少技能详情时可能误报缺员。

[Windows 日报采集](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/v6.23.5/src/MaaWpfGui/Helper/DailyReportCollector.cs)只跟踪 `Fight`。MaaMac 区分本轮倍率 `cur_times`、开局预估的 `series` 和已含倍率的 `sanity_cost`。结算后保存当前关的累计掉落 `stats`，没有累计值时用本轮 `drops` 增量。切关或跨游戏日开始下一轮时分开记，跨日连刷会扣掉上一天的累计基数。药和源石计入后续结算，停止时保留未结算的已知消耗。没有结束时间的记录不推算时长。

[作战日报](guide.md#作战日报)采用与 [Windows 日文件](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/v6.23.5/src/MaaWpfGui/Helper/DailyReportStore.cs)兼容的 v1 字段，每套配置各存一份。可查看[单日明细](images/combat-daily.png)、[跨日图表和材料汇总](images/combat-month.png)与[全年热力图](images/combat-year.png)。热力图按当年非零值的四分位数分档，点日期可进入当天。截图使用模拟数据。所有历史默认保留，未迁移 Windows 的自动裁剪。

[关卡效率](images/combat-ranking.png)参照 [Windows 日报视图](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/v6.23.5/src/MaaWpfGui/ViewModels/UI/DailyReportDialogViewModel.cs)与[掉落误差算法](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/v6.23.5/src/MaaWpfGui/ViewModels/Items/DailyReportRankRowViewModel.cs)。仅对资源标记为 `MATERIAL` 的养成材料提供比较。对本期刷过的关卡，按全部历史记录汇总，包括零掉落场次。记录达到 5 条时用记录间的波动估计相对误差，否则采用泊松近似。少于 10 件或相对误差大于 30% 时标记样本不足。理智记录不全的关卡不列为最优。

## 当前覆盖范围

“已接入”表示有界面、参数转换和调用路径。离线检查只证明指定输入被受测版本的核心接受。表内涉及真实游戏行为的项目均待设备验收。

| 能力 | 当前源码已接入 | 仍需补齐或验证 |
| --- | --- | --- |
| 首次设置 | 记住进度，升级沿用旧配置，一键安装并同步，可分别验证设备和队列。按连接方式显示屏幕捕捉、ADB 调试、本地网络和可选通知 | 授权由用户决定。未主动发起系统弹窗或验证通知送达 |
| 配置 | [全新或基于当前配置创建](images/new-profile.png)、切换、改名、删除、导入导出。设备、区服、队列、定时和结果独立，外观、菜单栏、防休眠、核心与更新共用，支持 `--config` | Windows 迁移只覆盖常用字段。没有同步官方 Mac 偏好或云配置 |
| 定时 | [拖动定时行或按时间排序](images/timers.png)，[每个时间点选择全部已启用或指定任务](images/timer-tasks.png)，同分钟合并去重。支持星期、一次性、提前提醒、重启去重、排队、跳过、优先执行 | 排序只影响显示。需要应用运行、系统清醒。没有唤醒系统、退出后调度、错过补跑或强制重启游戏 |
| 队列 | 队列内搜索添加、整卡拖动、同类型多任务、周计划、参数校验和执行时限。参考 [Windows 任务菜单](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/v6.23.5/src/MaaWpfGui/Views/UI/TaskQueueView.xaml)，右键可单独运行、从此处开始、启停、改名、复制、移动、重置和删除 | 多设备同时并行和运行中实时修改核心队列尚未支持 |
| 唤醒与收尾 | 启动指定应用、等待、切换已登录账号、回主页、通知、防空闲休眠。手动运行[完整队列](guide.md#队列完成后)、[临时启动](guide.md#临时启动)或[定时运行](guide.md#定时运行后自动关闭模拟器)成功后，可多选并依次关闭游戏、关闭本机模拟器、让 Mac 睡眠或关机 | 关闭模拟器需能确认本机实例。睡眠与关机互斥，手动运行前确认，定时需另行开启，倒计时 30 秒内可取消。未提供强制重启、Win32 窗口绑定和前后脚本 |
| [理智作战](https://docs.maa.plus/zh-cn/manual/introduction/combat.html) | 搜索、手动输入、活动掉落、开放日、首选与备用关卡统一排序和四种剿灭选项。默认自动倍率、不限次数。可设目标库存、单次掉落量、药石上限、临期药及活动结束前用药 | 每个任务只选择第一个开放的关卡，不按剩余理智动态重排。部分海外资源仅支持到 6 连战，超出时请以验证结果为准 |
| [库存保持](https://docs.maa.plus/zh-cn/manual/introduction/depot-maintain.html) | 仓库重识别开关、活动快捷添加、单项药石预算、拖动排序、达成率排序、只补首项、双芯片换算、活动跳过和逐项重算缺口 | 缺少更多预设与全套理智耗尽推断。手动合成或消耗需要重新识别 |
| 公招和信用 | 分星级确认及时长、保留与优先标签、许可、加急、按区服计算标签组合、两种独立的每日限制、优先购买与黑名单排序 | 计算器按资源池枚举组合，不预测掉标签。每日状态按信用任务整体成功更新，未验证中断或跨日时的游戏行为 |
| 基建 | 设施选择和排序、无人机、心情、宿舍、线索、训练、干员组合和菲亚梅塔目标。可导入本地排班表、编辑内置表和副本的时段、按本机时间选班、完成后轮换 | 尚无逐房间编写排班文件的图形编辑器。智能模式的设施顺序由核心决定 |
| 奖励、界面主题 | 日周常、邮件、签到、活动奖励、游戏主题列表 | 活动入口和支持条件需随核心资源核对 |
| 集成战略、生息、卫戍 | 六主题与模式联动，分队、职业、开局和准备局干员、投资、密文板、坍缩、常乐、黑流动物与奖励、快速飞三层。生息、卫戍按模式切换参数 | 尚无完整成就统计和部分 Windows 实时状态展示。部分主题或模式仅在特定区服开放 |
| [自动战斗](#windows-自动战斗与保全派驻) | 站内搜索、单份和多份粘贴、作业集、手动评价、编队与名册预检、保全、悖论、录像识别转作业、单步动作 | 真实通关、实际提交评价和完整调试器未覆盖。本机识别缺少专精和模组，未接入第三方账号同步 |
| [更新数据](https://docs.maa.plus/zh-cn/manual/introduction/user-data-update.html) | 每次、每天、每周识别仓库与干员，按配置查材料、干员、掉落与公招。养成可按干员编辑精英化、技能和三项专精 | 未验证实机识别正确性，未接入外部账号同步 |
| [作战日报](#干员名册与作战日报) | 按游戏日统计场次、结算、理智、用药、源石、耗时和材料来源，支持周月年汇总、全年热力图和关卡效率比较 | 只统计核心上报的理智作战，未识别的消耗不补算 |
| [独立识别](images/tools.png) | 从侧栏「识别工具」识别仓库、干员、公招标签或本地作战录像。结果按配置存储，录像作业可复制路径。无需添加任务，保留原有排队或定时入口 | 已验证任务构造、结果样本、临时运行和配置不变，未进行真实游戏内识别 |
| 小工具 | 公招识别、活动商店、凭证商店、材料合成、提升潜能及自定义流程入口 | 抽卡工具、像素画编辑器和其他小游戏专用面板未完成 |
| 设备 | BlueStacks Desktop、BlueStacks Air、MuMu Pro 和 AVD 各有快捷设置。只有 Desktop 支持读取实例端口、自动启动、按区服打开游戏和切换安卓全屏。支持连接手填地址、检测在线状态和未授权提示，MaaTouch、Minitouch、ADB、MaaFwAdb、PlayCover、三种截图选项和可选 WebGPU | 已验证蓝叠 Desktop 的 ADB 和 MaaCore 连接。其他模拟器、游戏内触控和 GPU 兼容性待实测 |
| 更新 | 可选稳定版、公测版和 macOS 开发构建，支持 MaaResource、活动数据和 MaaMac 手动检查下载。固定本机签名后额外校验更新身份。可回退上一组资源 | [模拟器内游戏换包](game-update.md)和 [MaaMac 自动升级](client-update.md)均在评估。开发构建与 Windows 每夜版独立编号。尚无独立 GitHub Release 和 Mirror 酱 |
| 桌面与服务 | 中英文参数标识、中文界面、亮暗主题、可选的 macOS 菜单栏后台运行、关闭窗口后释放界面资源、应用内快捷键、本地日志、按配置选择 [macOS、Bark 和 Webhook 完成通知](guide.md#完成通知) | 全局热键、多语言界面、远控、成就和自定义背景待补 |

## 核心接口与参数

以 [AsstCaller.h](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/v6.23.5/include/AsstCaller.h)、[Assistant.cpp 的任务分派](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/v6.23.5/src/MaaCore/Assistant.cpp#L330-L365) 和 [上游集成协议](https://docs.maa.plus/zh-cn/protocol/integration.html) 为准。下表覆盖该版本正式构建的 20 个任务入口。调试版专用 `Debug` 不计入。

| 任务组 | 核心任务标识 |
| --- | --- |
| 日常 | `StartUp`、`Fight`、`Recruit`、`Infrast`、`Mall`、`Award`、`CloseDown`、`SwitchTheme` |
| 自动战斗 | `Copilot`、`SSSCopilot`、`ParadoxCopilot`、`VideoRecognition`、`SingleStep` |
| 干员与仓库 | `Depot`、`OperBox`、`OperProgress` |
| 其他玩法 | `Roguelike`、`Reclamation`、`StrongholdProtocol`、`Custom` |

前端另有两个模板。`Stock` 会先提交 `Depot`，读取新的有效库存后生成若干 `Fight`。`UserDataUpdate` 根据上次成功快照的时间生成 `OperBox` 和 `Depot`。验证模式不会采集新库存，会用空库存演练作战参数。队列添加面板中的「快捷模板」复用现有任务入口。添加或复制的卡片默认关闭。

![在队列中添加任务](images/library.png)

在“库存保持”中可以搜索材料，也可以将下列内容作为整个任务的 JSON。目标为固源岩 30 个，实际刷取数量由新识别的库存决定。

```json
{
  "plans": [{ "item": "30012", "target": 30, "stage": "1-7" }],
  "sort": true,
  "first_only": true,
  "count_dual": false,
  "medicine": 0,
  "series": 1
}
```

保存的作业来源可为在线编号、内置相对路径 `builtin://` 或本机副本标识 `local://`。提交核心前解析为当前安装下的文件路径。在线缓存缺失时可重新下载，换机需另带 `copilot/local/`。其他高级字段见[任务表](../assets/tasks.txt)。

## 配置迁移

Windows 的 [ConfigFactory.cs](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/v6.23.5/src/MaaWpfGui/Configuration/Factory/ConfigFactory.cs) 读写 `gui.new.json`。[Root.cs](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/v6.23.5/src/MaaWpfGui/Configuration/Root.cs) 定义了多配置字典、当前配置和全局定时。[BaseTask.cs](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/v6.23.5/src/MaaWpfGui/Configuration/Single/MaaTask/BaseTask.cs) 定义了队列的多态任务类型。

| 来源 | 导入行为 |
| --- | --- |
| `Configurations` 与 `Current` | 逐套追加，重复名称自动加编号，保持被选中的源配置。输入错误时不覆盖旧设置 |
| `Timers.List` | 自定义配置开启时按 `Config` 关联，否则关联原来的当前配置。保留时间，全部关闭，需手动启用 |
| `Gui.RuntimeSettings`、`Gui.ConnectSettings` | 转换区服、连接地址、常用触控、部署暂停和执行时限。手动核对 macOS 上的地址和可执行文件 |
| `TaskQueue` | 识别 `$type` 或字符串 `TaskType`，保留顺序、名称、启用状态和可转换的参数。复杂联动和未识别字段可能丢失 |
| [`Configurations.*.Copilot`](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/v6.23.5/src/MaaWpfGui/Configuration/Single/Settings/Copilot.cs) | 保留顺序、勾选、突袭、导航名、循环次数、助战偏好和额外干员。Windows 的 `UseFormation` 控制是否选用指定编队编号，导入后自动编队和理智药关闭。只读取相邻 `copilot/` 子目录的非链接文件，存为本机私有副本。只有编号时手动补齐，下载按编号去重，保留重复行和各自勾选。两者皆无时跳过并报告数量 |
| `data/OperBoxData.json`、`data/DailyReport/*.json` | 单独选择文件，分别导入当前配置的干员名册和历史日报。不导入账号凭据。名册和本机识别结果分开保存，日报按开始时间和关卡去重，保留现有记录 |
| 资源支出和外部集成 | Windows 源石预算、执行脚本、通知密钥不导入。源石作战、自定义排班文件、养成和部分需复核的任务会停用。所有导入格式均重置定时、启动路径、ADB 路径和上报开关 |
| 本客户端 `settings.json` 或单配置 | 仅导入配置条目，保留当前应用的更新源和全局偏好。Bark 密钥、Webhook 地址及其开关不会导入。任务参数可能含理智药、源石或本地文件路径，请再核对 |

该导入器使用按 v6.23.5 数据模型构造的[两配置样例](examples/gui.new.json)测试。已将样例导入解压后的客户端，并分别使用真实 MaaCore 验证两个队列。未验证各历史版本或真实用户导出的完整文件。保留原始 Windows 文件，迁移后先核对任务，再进行队列验证。

## 运行与验收

见[本地测试规则](../AGENTS.md)。后台验证使用临时配置，复制核心和资源，不链接回日常数据。测试进程在打开配置与创建实例锁前检查目录，误指普通目录时拒绝启动。界面测试不显示窗口，不激活应用，模拟输入只发给测试视图。发布包在独立目录验证首次启动与迁移。


| 检查 | 当前证据 |
| --- | --- |
| 本次作业迁移 | 2026 年 12 月 28 日，普通构建检查、Release 编译、格式和严格 Clippy 通过。170 项常规单元测试通过，另单独运行 2 项公开联网测试和 1 项现有发布包解压检查。隐藏窗口、测试目录隔离、77 组离线参数和模拟 ADB 控制通过。Release 二进制单独验证了作业和日报，没有替换分发包或安装应用 |
| 作业站和内置保全 | [核心检查](../scripts/test-copilot.py)在 v6.23.5 上验证了 20 份非归档和 57 份往期保全 JSON，资源数量会随版本变化。联网验证了单份 112977、保全 93504、作业集 s62298 和断网缓存重放。另检查四种站内查询、s62298 的 8 份作业展开为 16 项，以及包含编队文件的保全集合 s48629 |
| Windows 作业列表 | 导入按 Windows 格式构造的普通、保全和悖论作业列表，移除原始文件并禁用网络，三份本机副本均通过真实核心验证。隐藏窗口另行验证只有编号时批量载入、保留同编号的普通及突袭行、原有勾选和导航名 |
| 独立战斗交互 | [隐藏窗口检查](../src/ui/smoke/copilot.rs)覆盖 960 × 620 窗口、键盘粘贴、搜索选择、批量添加、拖动、仅勾选一份、配置切换、失败回退、评价取消和队列隔离。真实核心连接模拟 ADB，在临时资源中模拟三星回调，确认只标记原列表的第 8 项。未实际操作游戏或提交评价 |
| 干员与日报 | 真实核心离线预检覆盖设置、缺专精、缺模组和名册缺失。[日报单元测试](../src/daily/tests.rs)及[回调测试](../src/engine/combat.rs)检查换日、切关、重复累计、用药、倍率、中断、闰年和零掉落。[模拟 ADB](../scripts/test-daily.py)验证源石确认事件只记录消耗。[隐藏窗口](../src/ui/smoke/history.rs)验证热力图跳转、月度切换、材料历史比较与配置隔离 |
| 应用构建 | 本机 Apple Silicon，macOS 27.4，Rust 1.101.0。格式、严格 Clippy、应用包结构、签名完整性和 ZIP 检查通过。依赖 `block 0.1.6`、`proc-macro-error2 2.0.1` 有后续 Rust 兼容性提示 |
| 本地自动测试 | 本次队列改动通过 104 项检查（含现有发布包校验），覆盖 ADB 设备状态、核心渠道、备用构建有效期、日程、任务交互、Windows 迁移、跨日排班与时间联动、排班表独立副本、同名导入、原文保留与写入冲突、库存增量、养成与作业参数、主题专属设置、归档校验及拒绝身份不一致的客户端包 |
| 固定签名 | 对同一身份签过的旧版测试副本和新版核对，程序哈希不同，证书和指定要求相同。安装到 /Applications 后校验文件、签名、窗口、默认队列和导入的两套 Windows 样例。自签名未公证，实际系统权限继承未实测 |
| 分发与首次启动 | 只读挂载 DMG，核对应用签名、拖放位置和 Applications 链接。解压 ZIP 后在隔离目录启动真实窗口，核对欢迎、权限和完成状态，导入两套 Windows 示例并模拟升级 |
| 菜单栏后台运行 | `scripts/test-ui.sh background` 在隐藏窗口验证无效输入与草稿保护、关窗保存、AppKit 窗口和 GPUI 根视图及输入框释放，并记录主进程物理内存。拦截运行与停止命令，在无窗口时完成 MaaCore 离线验证。另检查页面恢复、索引按需加载、⌘1 和 ⌘W、任务退出确认和关闭菜单栏模式后关窗退出 |
| 任务菜单与确认 | `scripts/test-ui.sh planning` 在隐藏窗口中检查公开招募各标签页的底栏位置、从底栏和右键菜单编辑[别名与周计划](images/task-details.png)、空星期校验、取消、保存和删除确认。后台测试还覆盖菜单栏运行时的关机确认、快捷键启动和 Esc 取消倒计时 |
| 完成后动作 | [隔离测试](../scripts/test-completion.py)用真实 MaaCore 和模拟 ADB 检查按区服关闭游戏、队尾去重及系统动作的触发条件。测试中拦截模拟器退出和 Mac 电源操作，实际退出、系统授权、睡眠与关机仍待实机验收 |
| 队列与定时 | `scripts/test-ui.sh planning` 用隐藏窗口检查全新与复制、重名拦截、回车搜索添加、点击卡片、Esc 取消、整卡位移、改序及同名任务的定时关联。分别在 960 × 620 和 1160 × 774 核对卡片对齐。隔离模拟验证早晚全队、中午仅基建，同分钟按队列合并、删除最后一项后停用、旧配置与导入兼容。离线核心验证覆盖不预填关卡和次数的作战、单设施基建、空购物清单和无预选标签公招 |
| 原生窗口 | 在临时目录中以隐藏窗口驱动 GPUI，验证打开下拉框前后布局与滚动位置不变、搜索与键盘选择、用原生视图事件向上及向下拖动、越界取消、识别任务不改变队列。另覆盖向导、阶段恢复、选择与键入关卡、备用与库存编辑、标签与时长、设施与班次、信用购物、肉鸽、作业列表、养成、设备和菜单栏。排班表覆盖内置表另存、文件选择回调、手动路径和高级 JSON 导入、旧配置导入、取消选择后复用、锁定与独立输入、无效时间拦截，以及 960 × 620 窗口下滚动和 Esc 取消。删除外部文件后，另起进程验证保存的队列 |
| 官方在线更新 | 从空数据目录下载官方运行库，SHA-256 为 `30a5bd436f4312a1d26d9e5a58d916a8d35996658871c8213d81f0a3fac72760`。从 `2026-12-18 13:01:48` 更新到 `2026-12-26 15:16:35`，同步活动和各区服导航，回退再切回，两组均实际加载通过 |
| 蓝叠实测 | BlueStacks Desktop 16.0.4.7019、官服、`127.0.0.1:6610`、MaaCore v6.23.5、MaaTouch 和 CompatMac。独立配置用 `--launch-game` 从模拟器关闭到游戏前台且核心已连接约 26 秒。另在同一游戏进程实测从小窗自动切到全屏和重复运行时跳过点击。没有执行登录和游戏任务。其他区服未实测 |
| 蓝叠画面 | ADB 原始截图始终为 1920×1080。通过 `dumpsys activity top` 的 Unity SurfaceView 和 `dumpsys SurfaceFlinger` 的 sourceCrop 交叉确认，实测小窗外框 1382×777、游戏 1382×729，最大化时游戏 1920×1032，全屏时游戏 1920×1080。窗口尺寸可调整。MaaCore 在这台设备上返回 1280×720 预览 |
| 蓝叠隔离测试 | [脚本](../scripts/test-bluestacks.py)用无界面的临时应用、模拟 ADB 和真实核心验证启动参数、按组件备用启动、焦点变化、取消等待、未授权和独立检查。不会启动真实模拟器 |
| macOS 内测 | 在独立目录使用 [官方构建 #19764](https://github.com/MaaAssistantArknights/MaaAssistantArknights/actions/runs/52103854714) 验证了下载、摘要、解压、加载、资源同步、回到稳定版和双向回退。内测核心自报 `v6.23.5-78-gcceee890c2`。自动检查识别已安装构建，未重复下载 |
| 核心参数 | v0.3.2 发布包分别在稳定版和内测版上通过 72 组离线检查，覆盖 20 个核心入口、2 个组合模板、六区服、当日活动、指定剿灭、内置排班表、主题模式、干员名册预检、悖论列表、作业集和独立库存预算。后续检查数量随活动变化 |
| 引导实测 | 在独立目录从欢迎页点击安装，确认真实核心与活动清单加载。另一次在下载中停止，核对已下载量、进度、可重试提示，未切换到不完整的运行库。用缺失的 ADB 路径模拟连接失败，同一配置的队列验证仍可通过 |
| 失败路径 | 用纯黑样本运行离线录像识别，核心返回识别失败，应用如实报告失败。未使用真实作战录像验证成功识别 |
| 尚未验证 | 尚未验证 PlayCover 游戏窗口。本次仅检查连接和参数，未执行游戏任务，未发送外部汇报，未验证 Developer ID 签名和 Apple 公证 |

### 接入设备后的建议验收顺序

1. 建立独立测试配置。关闭全部定时、上报和游戏内消耗选项，选择对应区服与设备。点击“测试连接”，检查截图权限与连接日志。
2. 手动进入公招标签页，使用“识别工具 → 公招标签识别”。确认结果与屏幕一致，再检查仓库或干员识别结果是否写入当前配置目录。
3. 在已解锁代理的关卡上，只运行一次作战，药、石均为 0。核对收益、停止按钮与失败日志。更换另一个配置后检查结果隔离。
4. 建立两条只包含无消耗识别任务的一次性计划，在 Mac 清醒、游戏可见的情况下测试串行、忙时跳过和提醒。优先中断需在可安全停止的场景下测试。
5. 用两个连续的[发布版本](client-update.md)实测覆盖重启、配置和系统授权保留情况。当前使用固定自签名证书，未做 Apple 公证。

## 源码导览

| 路径 | 职责 |
| --- | --- |
| [model.rs](../src/model.rs)、[import.rs](../src/import.rs) | 配置验证、原子保存、定时认领、迁移 |
| [ui/guide.rs](../src/ui/guide.rs)、[permission.rs](../src/permission.rs) | 首次设置和 macOS 系统权限 |
| [stages.rs](../src/stages.rs)、[ui/stages.rs](../src/ui/stages.rs) | 活动、常驻与主线关卡索引，输入和键盘选择 |
| [choices/shift.rs](../src/choices/shift.rs)、[ui/shift.rs](../src/ui/shift.rs) | 排班表导入、时段编辑、跨日偏移和选班 |
| [calendar.rs](../src/calendar.rs)、[data.rs](../src/data.rs)、[catalog.rs](../src/catalog.rs) | 区服日历、资源索引、表单和任务转换 |
| [copilot.rs](../src/copilot.rs)、[copilot/](../src/copilot)、[ui/battle/](../src/ui/battle)、[engine/copilot.rs](../src/engine/copilot.rs) | 独立作业页、在线搜索与缓存、保全资源、Windows 作业迁移、核心回调与进度 |
| [roster.rs](../src/roster.rs)、[ui/roster.rs](../src/ui/roster.rs) | Windows 名册字段筛选和导入、识别快照与预检来源切换 |
| [engine/combat.rs](../src/engine/combat.rs)、[daily.rs](../src/daily.rs)、[ui/daily.rs](../src/ui/daily.rs) | 理智作战结算回调、日报存取、历史统计和图表 |
| [engine.rs](../src/engine.rs)、[service.rs](../src/service.rs) | C 接口、核心回调、子进程生命周期、冲突处理和通知 |
| [completion.rs](../src/completion.rs)、[queue_menu.rs](../src/ui/queue_menu.rs)、[dialog.rs](../src/ui/dialog.rs) | 完成后动作、本机模拟器识别、任务右键菜单和确认弹窗 |
| [push.rs](../src/push.rs)、[notifications.rs](../src/ui/notifications.rs) | 外部完成通知、推送地址校验和测试发送 |
| [update.rs](../src/update.rs)、[report.rs](../src/report.rs) | 版本管理、资源同步、上报端点许可与用户开关 |
| [ui](../src/ui) | GPUI 窗口、队列、参数、定时、配置、数据、日志和菜单 |

更多界面见 [深色队列](images/night.png)、[设备连接](images/device.png) 与 [更新中心](images/updates.png)。返回 [使用说明](guide.md)。
