# MaaMac

用 Rust、GPUI 和 GPUI Component 编写的独立 macOS 客户端。它动态加载 [MaaAssistantArknights](https://github.com/MaaAssistantArknights/MaaAssistantArknights) 发布的 MaaCore，负责配置、定时、任务编排、结果展示和更新。本项目与 [MAA 官网](https://maa.plus/) 提供的 Mac 客户端分别安装、分别保存数据。

**v0.3.2 为 Apple Silicon 预览版。** 侧栏的“识别工具”可以直接执行单次识别。当前源码支持直接在队列添加任务、拖动整张卡片排序，以及为同一配置的每个定时选择任务。可在首次设置和更新中心选择 MaaCore 稳定版、公测版或内测版。BlueStacks Desktop 支持自动启动、连接 ADB 和直接全屏打开明日方舟。任务设置覆盖标签计算、排班方案、信用购物清单、肉鸽主题联动、养成和作业队列。详见[已实现的交互和仍缺少的功能](docs/parity.md)。

![理智作战下拉选关，美服活动示例](docs/images/activity.png)

## 安装与初始化

打开 `dist/MaaMac-v0.3.2-macos-aarch64.dmg`，将 MaaMac 拖到“应用程序”后打开。也可以解压同名 ZIP，或在开发目录打开 `dist/MaaMac.app`。若正在使用上一版，先按 ⌘Q 退出。运行库、游戏和模拟器需单独安装。应用声明的最低系统为 macOS 14，实测平台为 Apple Silicon、macOS 27.4。本机安装包使用专属自签名证书，未经 Apple 公证。由旧临时签名版本升级时，系统可能要求再次授权。

![首次设置](docs/images/welcome.png)

1. **欢迎**。首次打开或从 v0.1.0 升级会进入向导，沿用已有配置。每一步会保存进度，退出后可继续。点击“稍后设置”可先进入工作台。随时可从 MaaMac 菜单、设备连接页、配置管理页或 ⇧⌘I 重新打开。已有定时仍按原计划运行。
2. **[核心与资源](docs/images/setup.png)**。点击“安装核心并同步资源”，依次获取官方 MaaCore、游戏资源、活动清单和各区服导航。已有运行库可直接复用。[下载进度](docs/images/download.png)按实际文件大小显示，来源未提供完整大小时仅显示已下载量。可中途停止并重试。自动同步资源默认开启，自动更新核心默认关闭。断网时可跳过，稍后在“更新中心”补装。
3. **[游戏与设备](docs/images/setup-device.png)**。选择官服、B 服、美服、日服、韩服或繁中服。ADB 模式自动寻找常用安装路径，可用文件按钮选择本机 `adb`，填好地址后点击“连接并检测 ADB”。也可从结果中选择已在线的设备。PlayCover 模式填写游戏窗口标题栏方括号内的地址，选择截图方式，保持游戏窗口可见。详见[官方 Mac 设备说明](https://docs.maa.plus/zh-cn/manual/device/macos.html)。
4. **系统权限**。按下表操作。向导只读取相关状态，点击申请按钮才会发起系统请求。切回窗口或点“重新检查权限”可刷新状态。
5. **连接与验证**。打开游戏或模拟器后点“测试连接”。“验证队列”可独立加载核心、资源并提交任务参数，无需连接设备。含在线作业码的验证可能请求作业站。两项检查都不会开始游戏任务。测试结果随设备、核心、资源和任务参数变化失效。

| 使用场景 | 需要做什么 |
| --- | --- |
| Android 模拟器或真机 | 在模拟器启用 ADB。若设备显示未授权，解锁设备并确认 USB 调试。无需 Mac 屏幕录制或辅助功能权限 |
| PlayCover 系统屏幕捕捉（MacSCK） | 按需申请“屏幕与系统音频录制”。更改后可能需退出再打开应用。MacBGR 和 CompatMac 无需该权限 |
| 局域网设备 | 连接时由 macOS 按需询问。可从向导打开系统的本地网络设置，实际连接结果以测试为准 |
| 通知与提前提醒 | 可选。使用 MaaMac.app 请求通知权限，再按配置开启完成通知或设置提前提醒。拒绝不会阻止队列运行 |

![ADB 设备的授权引导](docs/images/permissions.png)

## Mac 上的安卓模拟器

[官方 macOS 设备指南](https://docs.maa.plus/zh-cn/manual/device/macos.html)列出了以下 Apple Silicon 方案。在“设备连接”或首次引导中选择 Android / ADB，使用模拟器快捷设置。这里不会下载模拟器，也不会自动授予 ADB 调试权限。

| 选择 | 接入建议 |
| --- | --- |
| BlueStacks Desktop | 在“设置 → 高级”打开 Android 调试，按提示保存或重启。选择 BlueStacks Desktop 快捷设置，用 MaaTouch 连接实例显示的地址，例如 `127.0.0.1:6610`。可自动打开游戏并在安卓桌面内全屏 |
| [BlueStacks Air](https://www.bluestacks.com/mac) | 选择 BlueStacks Air 快捷设置，开启 Android 调试后用 MaaTouch 连接 Air 显示的地址，例如 `127.0.0.1:5555`。Air 使用普通 ADB 连接，不执行 Desktop 窗口操作 |
| [MuMu 模拟器 Pro](https://www.mumus.com.cn/download/index.html) | 使用 MaaTouch 和当前实例的 ADB 地址。多开时逐一选择设备，官方文档注明该组合测试较少 |
| [Android Studio AVD](https://developer.android.com/studio/run/managing-avds) | 适合已有 Android SDK 的用户。先启动虚拟设备，再从“连接并检测 ADB”中选择 `emulator-` 开头的序列号。优先使用 MaaTouch |

选择 BlueStacks Desktop 时，MaaMac 会读取本机 BlueStacks 实例配置中的 ADB 端口。单个实例可替换默认地址，多开时可点选对应端口。已有的自定义地址会保留。点击“连接并检测 ADB”会先查询设备列表，如果指定的网络地址尚未在线，再执行一次针对该地址的 `adb connect` 并核对设备状态。USB 序列号和 `emulator-5554` 等设备名只查询列表。未授权时请在设备上允许调试。正常 ADB 模式下，测试连接和执行任务也会尝试连接指定的网络地址。

### 用 BlueStacks Desktop 直接打开明日方舟

在“设备连接”选择“BlueStacks Desktop”快捷设置和本机实例的 ADB 地址，然后在“启动与性能”打开“运行前自动启动 BlueStacks Desktop”。启用时会同时开启“启动游戏时在安卓桌面内全屏”，可以单独关闭。

- **只打开游戏**。点“只启动明日方舟”。MaaMac 只连接当前实例并打开所选区服，停在游戏自己的启动页面。不会代点登录、切换账号或执行队列。没有任务也能使用。
- **运行队列时打开游戏**。把“开始唤醒”放在当天实际执行的队首，启用其中的“自动启动游戏”。如果队首没有要求启动游戏，MaaMac 只启动模拟器并连接设备，后续任务按原顺序运行。
- **窗口模式**。游戏在安卓桌面内选“全屏”，Mac 上的蓝叠窗口仍可自由缩放。“最大化”会保留安卓标题栏。若无法确认当前游戏窗口或系统按钮，MaaMac 会停止此次启动。可以手动选择“全屏”再重试。

[MAA 官方手册](https://docs.maa.plus/zh-cn/manual/newbie.html)推荐安卓横屏 1280×720 或 1920×1080，美服要求 1920×1080。在 1920×1080 的安卓桌面内全屏时，ADB 可以直接截取完整的 1080p 游戏画面。若把游戏缩成安卓小窗，截图还会包含桌面和标题栏。MaaCore 会[把整张截图缩放到识别尺寸](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/v6.23.5/src/MaaCore/Controller/Controller.cpp#L145-L156)，并按[统一的比例换算点击坐标](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/v6.23.5/src/MaaCore/Controller/ControlScaleProxy.cpp#L40-L66)。MaaMac 无需为全屏识别再截一次图。

冷启动会请求蓝叠直接打开游戏，并等待 Android 和 ADB 就绪，整个准备过程最长 90 秒。模拟器已在线时会复用它。游戏没有进入前台时，会通过 ADB 查找本机安装的游戏入口并启动。只有 BlueStacks Desktop 使用这套启动和窗口控制流程。测试连接和验证队列都不会自动打开蓝叠或游戏。

## 理智作战与活动关卡

打开“任务队列 → 理智作战”，点击“作战关卡”展开下拉框。可以搜索关卡编号、活动名、主线关卡名或掉落材料。↑ / ↓ 选择，回车确认，Esc 或点空白处取消。可输入未收录的关卡编号，常见小写编号和全角连字符会被规范化。是否能导航到新关卡仍取决于核心、资源和账号解锁进度。

- **活动关卡**。点“选活动关卡”只看本区服正在开放的活动，按活动分组，展示结束时间（本机时间）与主要掉落。官服和 B 服共用官服活动清单。没有开放活动时也保留“查看活动”和“刷新”，会区分尚未同步、即将开放和已结束。清单来自 [StageActivityV2.json](https://api.maa.plus/MaaAssistantArknights/api/gui/StageActivityV2.json)，与 [Windows StageManager](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/v6.23.5/src/MaaWpfGui/Services/StageManager.cs) 使用同一数据源。
- **常驻关卡**。下拉列表提供常用、剿灭、资源收集、芯片、主线和磨难关卡。“只看今日开放”使用区服换日与资源关全开时间。列表会标明当前核心版本不足的活动关卡。
- **剿灭周上限**。定时刷剿灭时，请明确选择“剿灭作战”或具体剿灭地图。MaaCore v6.23.5 在游戏待办中[找不到剿灭入口时会跳过本次作战](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/v6.23.5/src/MaaCore/Task/Fight/StageNavigationTask.cpp#L152-L162)，连刷中[识别到结算画面的合成玉周进度已满时会停止](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/v6.23.5/src/MaaCore/Task/Fight/StageDropsTaskPlugin.cpp#L210-L245)。两处判断都依赖画面识别。“上次作战”会绕过入口检查。
- **剿灭运行记录**。看到“未找到剿灭入口”时，可能是本周已满，也可能是入口识别有误。只有结算回调中的周进度达到上限，记录才会写明“本周合成玉已达上限”并显示进度。可在“运行记录 → 核心日志”中核对原始信息。
- **关卡优先级**。选定关卡后，点「添加备用关卡」逐个添加。首选和备用关卡可以一起拖动或用箭头排序，第一行是首选。一次只打第一个开放的关卡，全部未开放时跳过。要依次刷多关，请添加多个理智作战任务，并给前面的任务设定次数或掉落目标。
- **库存保持**。从下拉框选择补货关卡，再添加材料目标。

![输入关卡编号并确认，美服示例](docs/images/search.png)

## 添加和编排任务

在「任务队列」点「＋ 添加任务」，从右侧选择卡片。队列为空时会自动展开选择面板。可以按名称、说明或英文类型搜索，只剩一项时按回车即可添加。点「取消」或按 Esc 返回原任务。

![在队列右侧选择要添加的任务](docs/images/library.png)

新增任务默认关闭。新建或重置理智作战时，默认使用上次作战关卡，连战倍率为「自动」，作战次数留空表示不限次数。旧任务未指定倍率时也使用「自动」，已设置的倍率和次数会保留。公招从仅识别标签开始，购物清单和基建设施留空。需要常用的换班组合时，点「设施 → 选择常用设施」。重置会清除已设参数并关闭当前卡片。想沿用参数时，点复制按钮。

同一队列中可以添加多个同类任务，分别设置别名、参数和星期。用 ⌘S 保存表单，切换页面或运行前也会尝试保存。复杂字段可切换 JSON 编辑。

![任务队列与作战参数](docs/images/queue.png)

初始配置“日常托管”启用唤醒、1-7 作战（自动倍率、不限次数）、公招 3 次、基建换班和领取日常奖励。**默认不使用理智药和源石，定时全部关闭。** 新增、复制的任务默认关闭。“仅运行此项”会直接运行选中的任务，即使它的队列开关关闭。公招、基建、自动战斗、养成和商店操作可能消耗游戏内资源，首次使用请先核对参数。

## 单次识别

在侧栏打开「识别工具」，点「开始识别」即可单独运行。需要周期性识别时，从「任务队列 → ＋ 添加任务」选择对应卡片，设置好参数后启用。添加卡片不会立即执行识别。

![独立识别与当前配置的结果](docs/images/tools.png)

| 工具 | 使用前准备 | 结果 |
| --- | --- | --- |
| 仓库识别 | 将游戏停在首页，等待核心进入仓库并翻页 | 材料名称、编号和数量，可供库存保持使用 |
| 干员识别 | 将游戏停在首页，等待核心进入干员列表并翻页 | 名册、精英阶段、等级和潜能，可按名称或编号筛选 |
| 公招标签识别 | 打开需要计算的招募标签选择页 | 标签组合与可能出现的干员。不会选择标签、刷新、调整时长或确认招募 |
| 录像识别 | 点击“选择录像…”并选取本地作战录像，无需连接模拟器 | 识别成功时保存作业 JSON，显示关卡、编队和操作数量，可复制路径。使用前请核对作业 |

单次识别使用当前配置的区服和设备，结果保存在该配置的 `results/<配置 ID>/` 下。它不会添加队列项、改动原定时、启动应用、执行收尾回主页或发送完成通知。其他操作正在执行时，等游戏画面稳定后再开始。执行中可以停止，失败时请核对上次结果的更新时间和运行记录。

## 任务设置

切换任务后，右侧会显示对应的设置页。输入框可用 ⌘S 提交。选项浮在设置面板上方，底部空间不足时向上展开。长列表支持搜索，↑ / ↓ 移动，回车确认，Esc 或点击外部取消。高级参数依然可以用 JSON 编辑。

![招募上限的下拉菜单](docs/images/dropdown.png)

[按住任务卡片上下拖动](docs/images/queue-drag.gif)，整张卡片跟随指针，相邻卡片会滑开让位。拖到滚动区边缘可以继续滚动。在列表内松手保存顺序，拖出列表松手或按 Esc 取消。基建设施、备用关卡、购物清单、干员、作业或库存计划也支持拖动。还可使用上下箭头调整顺序。

| 任务 | 在哪里设置 |
| --- | --- |
| [公招](docs/images/recruit.png) | “招募上限”默认不限制，可设为同时进行 1 至 4 个。先领取已完成的干员，再按剩余名额和本次招募次数中的较小值补招。未识别的招募位按占用处理。招募次数设为 0 时仅识别，不确认、不刷新、不加急。可分别选择标签星级和自动确认星级，按星级调整[时长](docs/images/time.png)，快选 7 小时 40 分或 9 小时。[计算器](docs/images/calc.png)从当前区服资源推算组合，不操作游戏 |
| [基建换班](docs/images/schedule.png) | 智能、排班表、轮换三种模式。[设施](docs/images/rooms.png)可单独启用。智能模式由核心调度顺序。内置排班表和本地 JSON 均可[编辑时段](#调整排班时段)，支持按本机时间选班或成功后轮换 |
| 信用收支 | 访问好友和借助战可分别设为每日一次。按配置和区服记录，在完整信用任务成功后记账。商店优先清单与黑名单互斥，另有折扣、保留信用及信用溢出策略 |
| [集成战略](docs/images/theme.png) | 按主题选择模式、难度、分队、职业与[开局干员](docs/images/team.png)。萨米可选密文板与坍缩范式，界园可选常乐节点，黑流支持动物、开局奖励、实托邦优先级、刷分局和准备局的快速飞三层 |
| [干员养成](docs/images/plan.png) | 按名字或职业搜索，逐名设置精英化、技能等级和三个技能的专精。识别过干员名册时优先显示已有干员 |
| [自动战斗](docs/images/battle.png) | 支持单份作业、作业集和多个本地文件。可逐条调整顺序、导航关卡及突袭模式，指定编队、助战与额外干员技能。可使用当前配置的干员快照预检。保全派驻只接受单份作业 |
| [库存保持](docs/images/stock.png) | 搜索材料或用活动关卡添加目标。逐项指定关卡、目标、药剂与源石上限。可选任务开始时重新识别，关闭时需要已有库存。按最新掉落估算存量，再计算下一项的缺口 |
| 生息演算、卫戍协议 | 按主题显示制造道具、点击方式或重启锚点关卡。卫戍协议选择刷分或策略角标，角标模式可设目标、胜场与尝试次数 |

“理智作战 → 掉落”可选择按本配置的库存快照计算目标缺口。库存更新来自仓库识别和后续作战掉落。手动消耗或合成后，请重新识别。缺少库存时不会按零库存开始补货。临期药和活动结束前用药均可单独关闭，源石默认用量为零。

### 调整排班时段

在「基建换班 → 排班」将排班方式设为「排班表」。可以选用内置表，也可以点文件夹图标导入本地 JSON。手动粘贴文件路径时，点击「保存更改」完成导入。

看到「已导入 MaaMac」后，任务会使用数据目录 `custom_infrast/` 中的独立副本。原文件可以移动或删除，后续修改也不会自动同步。想采用原文件的新版本，重新选择该文件即可。旧配置仍引用外部文件时，点「导入当前表」可保留当前选班设置。点「副本目录」可在访达中查看和复用已导入的表。点表名旁的 × 只会取消当前任务的选择，副本会保留。

点击「排班方案」旁的「编辑时段」。每个班次可以添加多个时段。输入 `HH:MM`，结束时间早于开始时间时，界面会标出「次日」。

- **整体偏移**可让全表提前或推迟 15 分钟、1 小时。例如点「＋1 小时」，`22:30–次日 06:59` 会变成 `23:30–次日 07:59`，`23:45` 会变成 `00:45`。
- **锁定间隔**时，改动任一开始或结束时间，全表会移动相同的时长。点锁图标切换到「独立编辑」即可只改一个时间。已有时段的表默认锁定间隔。
- **保存到副本**会更新当前配置中共用该副本的任务。只想改当前任务时，点「另存并使用」。如果另一套配置也引用这份表，保存时会自动给当前任务另存一份，保留其他配置的排班。编辑内置表或旧配置中的外部表时也会自动另存。按 Esc 或点「取消」放弃本次编辑。

开启「按本机时间自动选班」后，运行时选择第一个匹配的班次。结束时间包含整分钟，`24:00` 表示当天结束。没有匹配时段时会提示检查安排。编辑时段不会修改「定时计划」的启动时间。

## 多配置与定时

点侧栏「我的配置」旁的 ＋ 或按 ⌘N，选择「全新配置」或「基于当前配置」。全新配置使用默认设备和区服，任务和定时留空。基于当前配置会复制设备、区服、任务、运行设置和定时安排，副本里的定时均关闭。确认名称后点「创建并切换」。

![选择新配置的来源](docs/images/new-profile.png)

[配置管理](docs/images/profiles.png)将设置分为两组。外观、菜单栏、防休眠、核心、游戏资源和更新设置全局共用。设备、区服、任务、定时、执行时限、完成通知和识别结果按配置分开保存。

### 同一配置每天运行三次

1. 在「任务队列」启用要执行的任务，包括「基建换班」。同类卡片可用别名区分。
2. 打开「定时计划」，用「＋ 新增时间」补齐三个时间点，例如 08:00、12:00、18:00。
3. 早晚保留「全部已启用」。在中午那一行点「选择任务」，勾选「基建换班」，点「保存选择」。
4. 核对各行的星期和执行范围，分别打开定时开关。下图中的开关为演示保留关闭状态。

![同一配置早晚执行全部已启用任务，中午只执行基建换班](docs/images/timers.png)

「全部已启用」会包含以后启用的任务。[指定任务](docs/images/timer-tasks.png)只关联所选卡片，改名或排序后仍然有效。同名卡片会在定时摘要中标注当前队列序号。关闭的任务和不符合周计划的任务会跳过。删除最后一张指定卡片会关闭对应的定时，重新选择任务后可再次启用。旧版定时沿用「全部已启用」。

- **两套时间规则**。定时按 Mac 本地时间触发，可按星期重复或只执行下一次。任务周计划、关卡开放日与数据更新按游戏区服凌晨 4 点换日。仅运行单项会忽略该任务的星期限制。
- **冲突处理**。默认串行排队，也能按配置选择忙时跳过，或停止当前游戏任务并优先执行。优先模式需确认，保留其他排队任务，不打断手动更新和队列验证。可选提前 1 至 120 分钟发出 macOS 提醒。
- **防重复**。同一配置在同一分钟触发的多个定时会合并，按队列顺序各执行一次。先把触发日期写入磁盘再排队。定时记录表示已触发，即使后续连接失败或选择忙时跳过也不会重复补跑。
- **运行条件**。应用需保持运行且 Mac 清醒。退出、关机或睡眠期间错过的计划不补跑。执行时可阻止系统空闲休眠，未安装开机启动项或系统唤醒服务。
- **任务设置**。例如将 `CE-6`、`CA-5`、`1-7` 按优先级排列。当天 `CE-6` 开放就只打它，否则优先选 `CA-5`，前两关都未开放才打 `1-7`。活动开放时间来自同步的活动数据，手动填写的未知关卡交给核心处理。

### 关闭窗口后在菜单栏运行

打开「配置管理」（⌘,）→「全局偏好」，启用 **关闭窗口后仅在菜单栏运行**。之前已经启用「在菜单栏显示 MaaMac」的用户会沿用原设置。默认关闭此选项，关闭主窗口会退出应用。

点红色关闭按钮或按 ⌘W 后，MaaMac 会保存有效输入，释放主窗口、渲染资源和界面缓存，并从程序坞隐藏。任务队列、定时和自动更新继续运行。如果输入有误或仍有未完成的编辑，窗口会保留并提示处理。⌘H 隐藏和 ⌘M 最小化仍保留窗口。

点击菜单栏图标可以查看下次运行、直接运行当前配置或停止任务。运行中，图标右下角的对勾会变成播放三角形。选择「显示 MaaMac」「定时计划」或「运行记录」可重建窗口。要完全退出，请选择「退出 MaaMac」或在窗口中按 ⌘Q。有任务运行或排队时需再次确认。

## 迁移和备份

在“配置管理”中选择“导入”。可先试用[两套配置示例](docs/examples/gui.new.json)，内含早间日常和晚间基建，两条定时均已关闭。支持 MaaMac 的单配置导出文件、完整 `settings.json` 和 Windows 版 `config/gui.new.json`。导入会追加配置，为副本创建新 ID，同名时加数字后缀。所有导入的定时与数据汇报默认关闭，ADB 程序和启动路径重置为本机设置。

Windows 迁移会读取多个配置、队列顺序、常用任务参数、周计划、区服、地址、运行时限和定时关联。Windows 脚本、外部推送凭据、源石预算和程序路径不会跟随导入。未识别的任务会跳过，依赖本地排班表、需复核资源支出等任务会停用，详情见 [迁移说明](docs/parity.md#配置迁移)。旧版 `gui.json` 不在当前支持范围内。

“导出 JSON”保存当前配置到 `exports/`，会保留原始账户片段、路径和任务字段。导出文件只记录排班表副本的路径，换机时请一并复制 `custom_infrast/` 下的排班表并重新选择。对外分享前请自行脱敏。要完整备份，请先退出应用再复制整个数据目录。

## 三类更新

| 更新对象 | 来源与行为 | 校验与切换 |
| --- | --- | --- |
| MaaCore | 手动首次安装，支持按[所选渠道](docs/images/updates.png)自动更新。新安装默认使用稳定版，自动更新核心默认关闭 | 校验文件名、下载地址、大小、SHA-256 和核心自报版本，子进程加载成功后切换 |
| 游戏资源及活动关卡 | [MaaResource](https://github.com/MaaAssistantArknights/MaaResource) 和 MAA 官方活动 API。默认开启，已有核心时启动检查，之后默认每 6 小时空闲检查，可改为 1 至 168 小时 | HTTPS 下载，检查资源版本、目录结构、活动 JSON 和实际加载结果。资源归档及活动数据没有独立发布签名 |
| MaaMac 界面 | 在“更新中心”填写本客户端受信任的 GitHub 发布仓库 `owner/repository`，点击“检查并下载” | 检查稳定版标签、架构、附件摘要、应用标识、版本及代码签名有效性，在 Finder 中显示新版，退出后手动替换 |

用户任务到来时，后台自动下载会让出队列。手动下载可以取消。更新先写入暂存目录，启动探测通过后原子切换活动版本，保留上一组核心和资源供回退。不同来源的更新可以分别成功，失败项目会记录在运行日志。若需要长期保留回退版本，请同时关闭相关自动更新开关。

### 选择 MaaCore 更新渠道

在[更新中心](docs/images/updates.png)的“核心更新渠道”中选择版本。点击“检查更新”可以预览目标版本，点击下方的绿色按钮才会立即安装。开启自动更新后，下一次空闲检查会按所选渠道安装。此项对所有配置生效，升级会保留原有自动更新开关。游戏资源及 MaaMac 客户端的更新来源独立。

| 渠道 | 来源 | 注意事项 |
| --- | --- | --- |
| 稳定版 | [官方 GitHub 正式发布](https://github.com/MaaAssistantArknights/MaaAssistantArknights/releases/latest) | 日常使用的默认选项。可以从较新的内测版主动切回 |
| 公测版 Beta | [官网公测清单](https://api.maa.plus/MaaAssistantArknights/api/version/beta.json)和对应的 GitHub 发布标签 | 没有新的公测包时，官网可能指向当前稳定版 |
| 内测版 Alpha | [官方开发分支的构建流程](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/dev-v2/.github/workflows/ci.yml)生成的 macOS 通用运行库 | 与 [Windows 每夜版](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/dev-v2/.github/workflows/release-nightly-ota.yml)分别构建，提交和版本号可能不同，建议先验证队列 |

内测渠道仅接受官方仓库 `dev-v2` 分支的成功推送构建。客户端通过 GitHub 核对仓库、提交、工作流、构建号和附件，再经 [nightly.link](https://nightly.link/) 下载公开归档，并以 GitHub 提供的文件大小和 SHA-256 校验。解压后会检查核心自报版本和实际加载结果。检查成功后，五分钟内在同一进程安装可以复用刚获取的元数据。GitHub 查询受限时，手动安装可使用随本版校验过的[备用构建 #19764](https://github.com/MaaAssistantArknights/MaaAssistantArknights/actions/runs/52103854714)。客户端会明确标注备用状态，仅在官方附件有效期内使用，仍然校验文件大小、SHA-256 和实际核心版本。自动更新会跳过备用构建，留待下次正常检查。下载失败或摘要不符时保留原核心。切换渠道时会沿用已同步的活动清单。

GitHub API 受限时，稳定版查询可回退到 [官网稳定版清单](https://api.maa.plus/MaaAssistantArknights/api/version/stable.json)。清单缺少摘要时，仅为已核对的 `v6.23.5` 官方运行库预置了固定 SHA-256。其他版本缺少摘要会停止安装。

客户端尚无公开发布仓库，默认留空。发布时请使用与 `Cargo.toml` 一致的稳定标签，例如 `v0.3.2`，并提供 `MaaMac-v0.3.2-macos-aarch64.zip`。已固定本机证书的客户端会拒绝签名身份不同的替换包。请只填可信的本客户端仓库。官方 MaaCore 和游戏资源有各自的下载源。

## 构建与验证

需要 macOS、Xcode 工具链、稳定版 Rust（含 Cargo）、Python 3。构建开启 GPUI 运行时着色器编译。本机使用 Rust 1.101.0，依赖固定在 `Cargo.lock`。若使用 rustup 且当前终端没有 Cargo，先运行 `source "$HOME/.cargo/env"`。

```sh
cargo build --locked
cargo run --locked
```

`scripts/package.sh` 按本机架构生成应用、ZIP 和 SHA-256 文件。`scripts/source.sh` 生成源码包。下面的首次操作只用于希望在同一台 Mac 上长期重建的用户。

```sh
scripts/sign-local.sh
scripts/package.sh
scripts/install.sh
```

`sign-local.sh` 在登录钥匙串中生成独立的、不可导出的 `MaaMac Local Signing` 签名私钥，证书指纹保存在 `~/Library/Application Support/MaaMacSigning/identity.sha1`。重复执行会检查并复用已保存的身份，不会覆盖现有证书。首次签名可能出现 macOS 钥匙串授权窗口。请保留钥匙串中的身份和指纹文件。脚本不会添加系统信任根，也不会修改隐私授权。

打包脚本默认使用已固定的身份。签名规则同时绑定应用标识 `local.maamac.desktop` 和该证书。日后重建可直接运行后两条命令。若从未配置本机签名，默认生成临时签名的开发包。发布者可用 `MAAMAC_SIGN_IDENTITY` 指定已有的签名身份，公证另行完成。`install.sh` 只接受本机固定身份签名的 MaaMac，默认要求先退出运行中的安装副本。若需要保留已打开的窗口，可在没有后台工作进程时使用 `scripts/install.sh --keep-open`。该选项要求项目和应用位于同一卷，用 macOS 原子交换安装，保留旧包在 `target/.MaaMac-retained.*/`。旧窗口完全退出后再打开应用，新版才会生效。固定身份可减少更新引起的授权提示，macOS 仍可能因策略改变或权限状态重置要求重新授权。

### 本地验证

按照[本地规则](AGENTS.md)，日常改动只运行相关单元测试，例如 `cargo test --locked bluestacks`。以下全量验证用于发版或较大改动。

```sh
cargo fmt --check
cargo clippy --all-targets --all-features --locked -- -D warnings
scripts/package.sh
scripts/source.sh
cargo test --locked -- --include-ignored
(cd dist && shasum -a 256 -c *.zip.sha256)
```

可选的 DMG 构建脚本使用 [dmgbuild](https://github.com/dmgbuild/dmgbuild) 布置 Finder 拖放界面，无需授予 Finder 自动化权限。

```sh
python3 -m venv target/dmg-tools
target/dmg-tools/bin/python -m pip install dmgbuild==2.0.0
DMGBUILD="$PWD/target/dmg-tools/bin/dmgbuild" scripts/dmg.sh
(cd dist && shasum -a 256 -c *.dmg.sha256)
```

测试遵循[本地规则](AGENTS.md)。原生界面测试需要图形会话，但窗口保持隐藏，不激活应用或显示菜单栏图标。Rust 单元测试按线程隔离临时目录。集成脚本通过 [test_support.py](scripts/test_support.py) 新建临时用户目录和 `MAA_MAC_HOME`，只复制已安装的核心与资源，优先使用 APFS 写时复制。测试结束后临时目录会清理。可以用 `MAA_MAC_FIXTURES` 指定其他已准备好的运行库来源。

使用 `scripts/test-ui.sh planning` 可验证新建与复制配置、队列内搜索添加、卡片让位和三次定时的任务选择。单独验证公招和下拉框可用 `scripts/test-ui.sh recruit`。这两组测试无需安装运行库。使用 `scripts/test-ui.sh background` 可验证关窗释放、后台离线队列验证和窗口恢复，并查看同一主进程关窗前后的物理内存占用。完整界面测试使用模拟 ADB，拦截单次识别任务检查参数，不会执行游戏操作。离线参数检查用 `ffmpeg` 生成本地录像样本。

```sh
scripts/test-ui.sh
export MAA_MAC_BIN="$PWD/dist/MaaMac.app/Contents/MacOS/maa-mac"
python3 -B scripts/test-isolation.py
python3 -B scripts/test-control.py
python3 -B scripts/test-bluestacks.py
python3 -B scripts/verify-core.py
```

## 命令行与快捷键

GUI 与命令行使用相同的数据目录和排他锁。运行以下命令前先退出该目录对应的 GUI。`MAA_MAC_HOME` 可指定独立的测试数据目录。`--connect` 会连接设备，`--run` 会真正执行游戏任务。

```sh
bin="$PWD/dist/MaaMac.app/Contents/MacOS/maa-mac"
"$bin" --init
"$bin" --check
"$bin" --setup
"$bin" --verify "日常托管"
```

| 命令或快捷键 | 作用 |
| --- | --- |
| `--check [渠道]` | 检查指定渠道和游戏资源。渠道可用 `stable`、`beta` 或 `alpha`，省略时沿用界面设置。命令中的渠道只对本次操作有效 |
| `--setup [渠道]` | 安装缺失的核心或切换渠道，并同步资源和活动关卡 |
| `--install [渠道]` / `--resources` | 单独安装或更新核心 / 单独同步游戏资源与活动关卡 |
| ⇧⌘I | 重新打开初始化向导 |
| `--import 文件路径` | 追加本地配置或 Windows 配置 |
| `--config 配置名` | 选中配置并启动 GUI |
| `--verify [配置名]` · ⇧⌘K | 只验证已启用任务 |
| `--connect [配置名]` | 测试设备连接 |
| `--launch-game [配置名]` | 使用已开启蓝叠自动启动的配置打开游戏并连接 MaaCore，跳过任务队列 |
| `--control [配置名]` | 建立底层控制会话，从标准输入逐行读取 JSON 指令 |
| `--run [配置名]` · ⇧⌘R | 执行已启用任务 |
| `--rollback` | 切换到上一组核心和资源 |
| ⌘W / ⌘Q | 关闭窗口（启用菜单栏模式后转入后台） / 退出 MaaMac |
| ⌘. / ⌘S / ⌘N | 停止当前任务、保存、新建配置 |
| ⌘1 / ⌘2 / ⌘3 / ⌘4 / ⌘, | 队列、定时、记录、更新、配置 |

### 底层控制会话

`--control` 复用所选配置的设备、区服、核心和执行时限。连接后队列为空，不自动启动游戏或执行配置中已有的任务。以下示例在同一连接中保存两张截图，不点击游戏。输出路径的上级目录必须存在，已有文件不会被覆盖。

```sh
target/debug/maa-mac --control "日常托管" <<'EOF'
{"op":"screenshot","path":"preview.png"}
{"op":"screenshot","path":"pixels.bgr"}
{"op":"quit"}
EOF
```

标准输出中，`@control ` 后面是 JSON 回复，`@maa ` 后面是运行日志。脚本应等待 `ready`，每次收到回复后再发送下一条指令。指令出错时，进程会停止当前任务，以非零状态退出，后续指令不执行。

| 指令 | 用法 |
| --- | --- |
| `screenshot` | 主动截图。PNG 可直接查看，BGR 为 1280 × 720、按行排列的三通道原始字节。 |
| `click` | `{"op":"click","x":640,"y":360}` 会真实点击画面中心。左上角为原点，横坐标 0 至 1279，纵坐标 0 至 719。截图和点击都在任务批次之间进行。 |
| `append` | `{"op":"append","kind":"Fight","params":{"stage":"1-7","times":3}}` 按任务默认值添加一项，返回本次连接的 `id`。理智作战默认自动倍率，省略 `times` 时不限次数。只接受直接交给核心的任务。招募上限、备用关卡、按库存补货等客户端逻辑仍使用普通队列。 |
| `set_params` | `{"op":"set_params","id":1,"params":{"times":1}}` 修改指定任务。把 1 换成实际返回的编号。按顶层字段合并，不写回配置。自定义流程不能重复调参。 |
| `start` | 启动本批任务，会实际操作游戏。启动后仅允许调整 `Fight` 的 `times`、`series`、`medicine`、`medicine_expire_days`、`stone` 和 `drops`。核心接受修改后，已完成的操作不会撤销。 |
| `wait` | 阻塞等待本批任务完成，然后清空本批编号。需要运行中调参或停止时，请在发送 `wait` 前操作。 |
| `stop` / `quit` | 停止仍在执行的任务并退出会话。批量脚本请在 `start` 后明确发送 `wait`，以免输入结束时中止任务。 |

运行 `cargo build --locked` 后，可用 `python3 scripts/test-control.py` 在隔离目录中验证控制接口。测试使用已安装的 MaaCore 和模拟 ADB，不连接真实设备。

## 数据与许可

数据保存在 `~/Library/Application Support/MaaMac/`。配置、日志、作业缓存与识别结果均为本地明文，应用没有保存游戏密码的字段。`results/<配置 ID>/` 保存仓库、干员、公招和掉落快照。`core-data/` 保存核心日志。删除配置不会清理已有识别文件。在线作业码会请求作业站，企鹅物流和一图流汇报默认关闭。

MaaMac 源码采用 [GNU Affero General Public License v3.0 only（AGPL-3.0-only）](LICENSE)，与 [MAA 的许可声明](https://github.com/MaaAssistantArknights/MaaAssistantArknights#声明)一致。使用 MaaCore 前请阅读 [MAA 用户协议](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/dev-v2/terms-of-service.md)。MAA 的标志不在其 AGPL 授权范围内。MaaMac 使用[自己的应用图标](scripts/icon.swift)。

界面依赖 [GPUI](https://github.com/zed-industries/zed/tree/main/crates/gpui) 和 [GPUI Component](https://github.com/longbridge/gpui-component)，图标随组件资源引入，见 [Apache 许可](licenses/APACHE-2.0) 与 [Lucide 许可](licenses/LUCIDE)。打包脚本会将依赖清单及本地可用的授权文本写入应用的 `Contents/Resources/THIRD-PARTY.txt`。MaaCore 和游戏资源由相应上游项目单独发布。
