# P3：正式组件分批迁移

本阶段联合实施[排版方案](typography-design.zh-CN.md)和[外观方案](appearance-design.zh-CN.md)。
**第一至六批的聊天/阅读链、侧栏/Wiki 导航与文件外壳，以及第七批 IUI/看板/会议/设置与正式原生 Markdown 几何已接入并通过相关自动检查；不代表 P3 全部完成，也不开放 P5 正式设置。**
保留 P2 的独立字号/外观存储、宿主权限与事件、失败保护及分类版本，不修改账户或远端 API。

## 第一批范围

| 范围       | Web/PWA 与 Desktop WebView                                                            | Android 原生                                                                  |
| ---------- | ------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------- |
| 聊天输入   | 正式 `ChatComposer` / `ChatComposerInput` 绑定 `text.input`，语音提示沿用同一输入度量 | 正式 Composer 绑定 `text.input`，保留同一个 Editable、焦点和选区              |
| 用户正文   | 正式 `UserMessage` 气泡使用 `text.body`；八行折叠仍按实际行框测量，展开状态不重置     | 正式 `NativeMessage` 的纯文本用户段落使用 `text.body`；完整富文本链未迁移     |
| 助手正文   | `.assistant-text` 的普通正文继承 `text.body`，保留链接、引用和粗体语义                | Markwon、prototype 与完整助手富文本留到下一批，不以放大宿主冒充实际 span 迁移 |
| 作者与时间 | 正式 `MessageFooter` 使用 `text.meta`，时间保留等宽数字语义                           | 正式消息作者、时间与聊天 Header 元信息使用 `text.meta`                        |
| 输入区控件 | 模型/权限按钮文字使用 `text.ui`；辅助说明使用 `text.meta`                             | 模型/权限控件使用 `text.ui`，局部发送/基础图标保留原状态语义                  |
| 会话导航   | 会话列表名称使用 `text.ui`，时间使用 `text.meta`，列表允许随文字自然增高              | 本批接聊天 Header 导航；原生会话列表仍待下一批                                |

Desktop 共享上述 Web 正式组件和生成 CSS；仍先等待宿主字号初值再挂载。
首次 `normal` 与默认值相同也必须应用，迟到序号不能覆盖当前模式。
没有增加普通受管页面的写权限，也没有改动旧 Windows 外观事件协议。

### 与 P0 的有意差异

本批直接使用共享角色，不在生产组件新建旧字号常量或临时倍率；消息展开/收起也按按钮用途统一使用 `text.ui`：

| 项目          | P0                             | 第一批正常模式                                        |
| ------------- | ------------------------------ | ----------------------------------------------------- |
| 用户正文      | Web 14px / 1.75                | 15px / 共享 `reading` 1.75                            |
| 助手普通正文  | Web 14px / 1.85                | 15px / 共享 `reading` 1.75；字体度量与换行有意改变    |
| 输入          | Web 宽屏 14px / 1.6，窄屏 16px | 宽屏 15px / 1.65；720px 内至少 16px，大字保留 18px    |
| 会话名称      | Web 13px，行容器固定 31px      | `text.ui` 14px / 1.5；最小高度保留，允许增高          |
| 时间与作者    | Web 时间约 11px                | `text.meta` 12px / 1.5                                |
| 模型/权限按钮 | Web 原有 10/11px               | 两端统一按按钮用途使用 `text.ui`，正常 14px / regular |

Android 使用对应浮点 sp 和平台 SP 转换，不手乘 `scaledDensity`；系统字体缩放和 CJK 回退继续有效。
本批数值仍待 P4 视觉校准，不能把浏览器 px 与原生实际物理像素视为相同。
正文继承会影响尚未单独迁移的相对单位标题/行内代码；完整标题和代码角色、语法主题不是本批验收范围。

## 外观与状态保护

- `ui/design-tokens.json` 新增共享 `presentation.densitySpacing` 和 `cornerScale`，由原生成器输出 CSS、TypeScript 和 Android 方法。标准因子固定为 1；紧凑/舒适间距为 0.75/1.25，小/圆润圆角为 0.5/1.5。各端乘自身已有组件几何，不乘字号，不缩小原有按钮目标，不改变头像、状态点和胶囊语义。
- Web 在 P2 的同一布局批次提交密度与圆角属性；输入内边距、气泡和会话列表间距局部响应。Android 对已登记的可见控件局部更新，回收/重绑定时读取当前快照，仍使用双版本票据和阅读保护。
- 正文、次要文字、链接、错误和主按钮前景继续引用现有颜色角色。输入 placeholder 不再使用装饰性的 `--subtle`。增强对比度的首批文字/边界引用已有正文色；完整对比度校准仍在 P4。
- `web/src/style.css` 仍是唯一生产亮暗色值源，Android 继续使用对应 `WebPalette`。不在本批生产应用未校验的自定义配色、五套风格或主题派生算法；开发配色草稿仍在隔离预览中验证。
- Web 同时处理首批 CSS 动画和 JS 主动贴底的平滑滚动；Android 处理局部状态图标、普通历史和 Recycler 历史的主动贴底。系统减少动效优先，中途改变策略只终止自有动画并落到既有滚动终态，保留跟随；进度、录音和运行状态保留原静态图标/文字。减少透明效果仅迁移本批顶栏，强制颜色继续允许系统替换。
- 应用内字号、密度和局部外观更新不重建输入或消息业务对象。Android 正式 theme/语言的既有 `render()` 路径本批仍保留；这不是全应用无重建主题迁移。

## 第二批：聊天富文本与阅读链

本批范围是正式聊天的段落、列表、引用和六级标题，不将 Wiki、文件预览、代码主题或 IUI 的完整角色迁移提前合并。

- **共享定义**：`markdownHeadings` 保留 H1–H6 语义级别，分别引用 `text.heading.lg/md/sm`，H4–H6 复用小标题角色。新增平台 `serif` 映射和 `presentation.readingSpacing/readingWidth`；紧凑/宽松行距为 1.5/1.9，较窄/较宽为 40/56em。标准行距从 `text.body` 的行高引用派生，标准宽度从已有 `readingMaxWidth` 派生，人工源不保存第二份标准数字。
- **Web/PWA 与 Desktop**：正式聊天 Markdown 的自然段、列表和引用消费阅读字体/行距/宽度；标题独立使用共享字号、字重、行框及系统字体。阅读属性与 P2 的同一布局批次提交，不通过重新挂载消息实现更新。用户消息的八行折叠使用实际阅读行框，原展开状态保留。
- **Android 默认聊天链**：正式用户富文本和助手 Markwon 接入正文、六级标题及阅读选项；含宽内容的助手块复用 NativeMarkdown fallback，正文叶子限宽，保留原生列表/引用缩进。标题使用不可变的绝对角色 span，不沿用 Markwon 标题倍率或继承衬线字体。列表数字和几何标记消费当前正文度量，任务勾选框按阅读容器内的真实首行基线对齐；引用保留次要文字语义，增强对比度和延迟进入视口的文字使用当前快照配色。
- **Android 预计算与复用**：保留 worker 解析和语义块缓存；正式聊天不再使用构造时的旧 prototype 度量。每个绑定行在真实布局完成后复制最终 paint/参数，捕获实际 spans、文字/布局版本、内容、宽度和 generation，提交前核对行身份与附着状态并拒绝迟到结果。最终度量缓存只属于当前行，回收时解绑并释放文本，预计算输入不复制 View 的 watcher/选区 `NoCopySpan`；复用只重新度量，不重新解析或重执行业务。
- **宽内容边界**：阅读上限按共享正文字号计算，不逐层累乘嵌套 `em`。代码、表格和 IUI 宿主不被阅读上限收窄；包含它们的列表/引用祖先保留可用宽度。宽内容边界恢复系统正文度量，避免嵌套表格或 IUI 继承衬线字体及阅读行距；代码内部继续沿用自身规则，完整代码角色与主题仍是下一批。
- **P0 对照**：六级标题正常模式改为 22/18/15/15/15/15，字重 600，H1 行高 1.25、其余 1.4；不再随正文 `em` 倍率漂移。自然段默认 15/1.75，标准阅读上限 48em，受实际可用宽度限制。原始基线只在开发 CSS 保留旧值，未改旧预期掩盖差异；数值仍待 P4 校准。

### 第二批 Web 检查

- 原 54 组正式组件矩阵新增用户/助手六级标题的真实标签、字号、字重、字距和行框检查。
- 三档字号 × 两种阅读字体 × 三种行距 × 三种宽度，共 54 组真实阅读组合；包含嵌套列表/引用、代码、宽表格和引用内宽内容。验证标题、输入、界面和表格不使用阅读字体，宽内容不继承阅读行距，320px 不产生页面横向溢出。
- 阅读切换保留原消息、代码块 DOM、输入节点、草稿、选区、展开状态和段落锚点；贴底恢复保留跟随。阅读宽度只推进布局版本，阅读字体/行距只推进文字度量版本。
- Desktop 实际 preload 在首个字号初值前收到完整阅读快照，首次正式渲染直接使用衬线/宽松/较窄值；迟到阅读快照被拒绝，重载后 `normal` 同值初值仍可挂载。没有增加普通受管页面的写权限。

类型检查、生成器 9 项测试、3 个生成产物和 174 个 Web/native 同步资产检查通过。
8 个相关 Web 文件共 34 项通过；收尾补齐引用内宽内容继承边界和 Desktop 阅读初值后，重跑聊天、P0 基线、外观动态及用户消息 4 个文件共 16 项通过。
没有将两轮重叠的检查相加，也不将真实 preload 测试当作原生 Desktop 窗口验收。
随后在组合工作区重跑正式聊天、Latest/状态色浏览器回归及 Latest 控制器 3 个文件，共 22 项通过；前端类型检查再次通过。
合成正式阅读截图 `build/artifacts/typography-p3/reading.png` 已查看，包含正文衬线、六级标题和嵌套列表，不是实机验收。

### 第二批 Android 检查

最终主范围共 **49 项通过，失败、错误、跳过均为 0**，已逐项核对实际 XML：

| 检查范围                                      | 项数 |
| --------------------------------------------- | ---: |
| `NativeChatRichTextTest`                      |   16 |
| `NativeChatPresentationTest`                  |   12 |
| `NativeTypographyMechanismTest`               |   15 |
| `MainActivityChatPresentationTest`            |    4 |
| `NativeMarkdownTest` 列表、规则及任务状态方法 |    2 |

包含 API 26/35 的真实标题 spans、阅读字体/行框/宽度、嵌套代码和表格、最终预计算与回收缓存、文字/宽度/内容/绑定身份迟到拒绝、原 Editable/选区/composition、阅读锚点及贴底、列表标记与任务勾选框基线。纯色更新不新增 worker 工作，原生 fallback 的引用色和延迟进入视口的配色已补测。
另对组合工作区的 `NativeChatBindingRegressionTest` 运行 10 项 API 26/35 检查并通过，确认状态色及双向纯文本/富文本绑定修复兼容；不与第一批 72 项重复相加。

配置现有 SDK/JBR 后的主范围命令：

```sh
export PATH="$HOME/.bun/bin:$PATH"
sh tools/run.sh android-p3-reading-final sh android/tools/gradle.sh --offline \
  :app:testNativeVerifyUnitTest \
  --tests com.cloudgeek.spool.android.NativeChatRichTextTest \
  --tests com.cloudgeek.spool.android.NativeChatPresentationTest \
  --tests com.cloudgeek.spool.android.NativeTypographyMechanismTest \
  --tests com.cloudgeek.spool.android.MainActivityChatPresentationTest \
  --tests '*NativeMarkdownTest.rulesListsAndTaskStatesKeepTheirNativeSemanticsAtBothDensities*'
```

第二批结束时，旧 non-Markwon 助手 renderer、复杂富文本的旧折叠预算及原生 fallback 段距/缩进几何仍待后续 P3；不能将正文角色绑定视为这些细节已完成。第二批没有修改 MainActivity 的完整 theme/语言生命周期，没有执行真机、安装或打包验证。

## 第三批：聊天旧链、文档折叠与原生会话列表

本批补齐以下正式聊天入口并通过相关检查，不将 Wiki、代码主题或 IUI 内部角色迁移合并进来。

- **完整文档折叠**：正式 `NativeMessage.ClipContent` 对纯文本和富文本统一使用共享正文 strut 的八行预算，消费当前字号与阅读行距，使用平台 SP 转换和与实际文字一致的 CSS 亚像素行框量化。首块是标题、代码或表格时也不改变预算；只有代码的消息仍响应阅读行距。展开状态、原 Markdown root、正文实例和选区保留，展开时显示整个文档，而非第一段的八行。没有接入聊天 presentation 的旧独立组件保留原规则。
- **旧助手链**：`NativeMessage` 的 non-Markwon 助手改用独立 `chatAssistantMessage` 正式入口，与 Markwon native fallback 共用角色和阅读绑定；普通 `view`、`interactive`、Wiki/detail/file 入口保持独立。偏好更新不重新解析或重建正文，`bindIntelligentUI` 仍同时提交源码与准入上下文，保留原 scope、CodeBlock 和真实表单；本批不提前改变 IUI 内部字号。
- **原生会话列表**：最近、项目、置顶和看板关联会话共用 `NativeChatLink` 的 `text.ui` 名称与 `text.meta` 时间，保留等宽数字和相对时间/时区更新。行高改为自然增高，保留原 31dp 最小高度和独立打开/操作 hit target；字号更新不重建 row、title 或 age。阅读字体/行距不传播到界面文字。
- **局部外观**：会话行消费已有密度和圆角因子，保留看板关联会话的独立缩进；名称、时间、Agent 与通知图标使用当前经典 WebPalette 角色，通知继续区分成功、失败和待审批。减少动效停止自有工作圆环动画但保留静态状态，不隐藏工作或通知语义，不推进文字度量版本。
- **侧栏阅读保护**：复用 `NativeTypographyProtection.Reading` 保护侧栏自己的逻辑行锚点和底部位置，不接管历史的阅读状态。合并快速更新，布局完成后核对双版本及用户移动；从滚动容器的事件分发入口取消旧触摸校正，避免子会话行接收事件时遗漏。导航内容改变或侧栏关闭时取消校正、释放行映射和 observer，仍沿用原业务导航与时间生命周期。

Web/PWA 与 Desktop 的同类行为已在前两批接入：`UserMessage` 按整个文档的 `8lh` 裁剪，会话名称/时间使用 UI/meta 角色，列表允许自然增高。本批不新增 API 字段或偏好通道，也不改账户、宿主权限、完整 theme/语言生命周期或 Windows 旧事件协议。

### 第三批检查

本轮原生范围共 **63 个独立用例通过，失败、错误、跳过均为 0**：

| 检查范围                                                 | 项数 |
| -------------------------------------------------------- | ---: |
| `NativeChatContinuityTest`                               |   16 |
| `NativeChatBindingRegressionTest`                        |   10 |
| `MainActivityChatPresentationTest`                       |    6 |
| `NativeIUIBlockTest` 新增聊天表单连续性方法              |    2 |
| `NativeMessageTest`                                      |   23 |
| `NativeSidebarTest` 准备、分页、权限及独立操作的四个方法 |    4 |
| `MainActivitySwipeTest` 已准备侧栏入口方法               |    2 |

最终收尾执行其中 51 项并核对实际 XML；`NativeChatBindingRegressionTest` 的 10 项和 IUI 新增方法的 2 项已在前一组合检查通过，未受最后的会话行横向缩进校准影响，因此没有无关重跑。两轮存在重叠，不直接相加，也不与前两批的历史检查累计。

新增检查覆盖 API 26/35、三档字号、阅读行距、窄宽布局和系统字体缩放，验证完整文档预算、仅代码消息、展开/选区、旧助手与普通 Wiki 入口隔离、会话行自然增高、侧栏锚点/贴底与手势取消，以及静态工作状态和通知语义。会话行密度只改变纵向间距，横向目标与结构缩进保持不变，与 Web 行为一致。

IUI 检查使用真实 Markdown/CodeBlock、Host/Renderer 和原生表单，仅替换隔离引擎 transport；验证原 scope、Editable、焦点、选区和模拟 composition 保留，偏好更新不增加 transport 消息。MainActivity 检查覆盖 Markwon 与旧历史两条链，保留侧栏、消息、输入和业务对象，不重放请求。它们不替代真实 QuickJS、设备输入法或平台窗口验收。

Web/PWA 与 Desktop 共用组件的 `chat-presentation.browser.test.mjs` 与 `user-message.test.mjs` 两个文件最终 **14 项通过**，每次先重新编译测试夹具。首次出现的一项阅读锚点断言失败，在单项与完整组合复核中均通过；仅补充失败诊断，没有放宽偏移阈值，也未将未证实的问题记为生产修复。

本轮未修改 Go 或前端 TypeScript 生产代码，没有重跑无关的全仓库、Go/race 或平台打包检查，也没有执行 ADB、安装、真实 Desktop 或安装态 PWA 验收。三份设计/阶段文档的格式、本地链接目标和工作区/index 的空白检查通过。

## 第四批：Wiki 阅读、文件源码与 Diff

本批迁移正式 Wiki/Markdown 文件正文和代码渲染器，Web/PWA、Desktop 共用组件与 Android 原生已通过相关自动检查。不将 Wiki 全部工具栏、文件树、IUI 内部角色或代码主题的 P4 视觉校准提前合并。

- **正式阅读入口**：Web 的 Wiki 与 Markdown 文件预览复用聊天正文、六级标题、阅读字体/行距/宽度和宽内容边界；页面宽度引用共享 `documentMaxWidth`。Android 使用明确启用的文档 Markdown 入口，独立文档 presentation 复用角色与局部绑定，保留普通 `NativeMarkdown.view/interactive` 的旧独立契约；Wiki 的窗口宽度与锚点不覆盖主聊天 runtime。
- **代码字号**：从共享 `text.code` 的 `sm` 档位向前/后移动一档，再按全局模式查表，边界钳制；不在组件保存第二份字号表或累乘倍率。正常模式小一档/跟随/大一档分别为 12/13/14，代码行高使用共享 1.65。行内代码使用相同绝对字号，但保留所在段落行框与原有粗体/斜体语义，不逐层继承 `em` 缩小。
- **真实 renderer**：Web 对正式 `File`、工具 `FileDiff` 和 Wiki `MultiFileDiff` 使用已安装 Pierre 的公开 CSS 变量与 `themeType`，核对 Shadow DOM 内真实字体/行框；保留原高亮器、源码字节、选区、目标行和双轴滚动。Android 更新 CodeBlock、Source、UnifiedDiff 和 Patch 的真实 TextPaint、行框、tabs、gutter 与 Canvas 内容几何，不缩放位图、不重新做语义 diff。
- **独立代码配色**：`auto/light/dark` 使用现有完整 Pierre 主题及原生对应 Source/Diff 色板，包含背景、语法、行号、选区与差异色；不把主题色套进语法，不引入新的人工色值源。Web 原生 DOM 代码块从同一已安装主题读取背景/前景/选区，纯代码配色只推进绘制版本，不重建高亮语义。P4 仍负责色板统一与代码主题可读性校准。
- **状态保护**：Wiki 文档、文件 Source/Preview 与代码块保留原节点、普通可选择文本 buffer、选区、横滚和已有 IUI scope，不通过重挂载、重新读取或业务重放实现更新。文件源码与 Wiki 比较的 Shadow DOM 行锚点复用所属窗口的布局批次和用户取消机制；主动源码行导航取消旧恢复。原生正文/代码的行框、fallback 与 tabs 在普通原 Spannable 内更新；Compat/native 预计算文字不原地修改度量 span，需要选择时转换为普通 buffer 并保留选区，度量改变则使用新不可变 span 重新排队。原生文档在子段落消费触摸前取消恢复，主动文档/模式/目标行导航及叶子身份或原文变化拒绝旧锚点。
- **原文边界**：HTML、PDF、Office、图片和外部页面的内容保持自身规则，仅宿主已迁移部分消费角色。Wiki 打印保持独立的 pt 字号、浅色文档及完整原始源码，不携带应用阅读或代码偏好；没有新增原生源文件编辑/保存功能。

### 第四批 Web 检查

新增隔离 `/dev/document-presentation`，只提供合成 Wiki、源文件、Markdown 文件与工具 patch，复用正式生产组件和整页内存存储。它仅在 loopback 开发服务器可用，不访问真实业务 API、不写设备偏好，也不进入生产资源。

`document-presentation.browser.test.mjs` 的 6 项检查通过，覆盖两种阅读入口 × 窄宽布局 × 三档字号 × 两种字体 × 三种行距的 72 组真实阅读组合，以及文件 Preview/代码选区、源码 Shadow DOM 行锚点与双轴位置、三个 Pierre 入口、Desktop 实际 preload 的首次代码/阅读初值和迟到快照拒绝。代码档位与既有主题解析的 2 项独立检查通过。

本轮首次 Wiki 锚点断言选择了顶部仍可见的上一段之外的段落；夹具改为先将被检段落放在实际视口顶部，原节点、选区、请求次数与严格偏移断言保持不变。随后发现代码块旧 `background: transparent` 覆盖主题背景，以及前批明确保留的 12px 代码预期：前者移除旧覆盖，后者按已迁移角色改为独立的 12/13/15 预期并新增 1.65 行框检查，不放宽阈值。

相关 scoped 回归包含聊天、用户消息、代码高亮、源码 fallback/主动导航、布局保护、工具详情、外观动态、真实 Wiki/文件 IUI 和 P0 原始基线。在捕获阶段补齐子控件停止冒泡时的手势取消后，文档、聊天、布局保护、源码、文件 IUI 和 Wiki IUI 6 个文件共 **30 项通过**；此前代码档位/主题的 2 项及 IUI/P0 的 3 个文件 8 项通过，不直接累计重叠项。最后补齐行内代码的强调继承后，重新执行正式 Wiki/文件 Markdown 的 72 组阅读组合方法通过，实际验证普通、粗体和斜体代码字号与强调语义。固定深色代码模式下的独立 Wiki 打印方法也通过，保留原黑字/白底断言。前端类型检查、最终正式生产构建、3 个共享生成产物及 174 个 Web/native 同步资产检查通过，生产资源不包含开发文档预览。

### 第四批 Android 检查

最终两组 scoped 检查共 **69 项通过，失败、错误、跳过均为 0**，已分别核对最新 XML。新增 `NativeDocumentPresentationTest` 的 9 个方法在 API 26/35 共 18 项，覆盖正式 Wiki/文件预览、普通与预计算文本、短/长行内代码、CodeBlock、两个 Diff Canvas、手势/主动导航取消与旧锚点拒绝，以及普通 Markdown/IUI 入口隔离。旧入口使用同一精确范围复核 51 项，两组互不重叠，不累计最小迭代轮次。

| 检查范围                                                                 | 项数 |
| ------------------------------------------------------------------------ | ---: |
| `NativeDocumentPresentationTest` 完整类，API 26/35                       |   18 |
| `NativeChatPresentationTest` 完整类                                      |   12 |
| `NativeChatBindingRegressionTest` 完整类                                 |   10 |
| `MainActivityChatPresentationTest` 完整类                                |    6 |
| `NativeChatRichTextTest` 预计算、回收、迟到票据、行内代码与 CJK 代表方法 |    6 |
| `NativeWikiReaderTest` 目录、polling/evidence 与 comparison/refresh 方法 |    3 |
| `NativeFilesTest` 共享预览、目标行与 sticky gutter 方法                  |    3 |
| `NativeSyntaxTest` 高亮几何、detach/迟到结果与 plain fallback 方法       |    3 |
| `NativeCodeBlockTest` syntax/选区/回收与复制反馈方法                     |    2 |
| `NativeDiffLayoutTest` 双侧行号、异步/迟到工作方法                       |    2 |
| `NativeGitPanelTest` 双轴位置与 commit draft 方法                        |    2 |
| `NativeMarkwonInteractionTest` 段落选区与回收后链接交互方法              |    2 |

旧入口首轮实际 51 项中有 3 项失败，修复并最小复核后，同一 51 项全部通过；Source 继承调整后重新执行新增 18 项也全部通过。代表方法不等于完整 SDK 矩阵，额外的 Source 高亮 API 26/35 最小复核不重复计入总数。检查使用现有 SDK/JBR、默认共享缓存和仓库包装入口，不将独立窗口模拟或 Robolectric 结果作为实机、真实 IME、安装或打包验收。最新诊断位于 `build/artifacts/android-p3-document/`，不包含真实业务数据。

检查发现并修复普通正式文本更新行框/fallback 时仍替换 buffer，以及 API 26 的 Compat 预计算文字未进入选择转换路径：普通可选择文本原地更新格式，预计算文字使用不可变 span 并保留必要转换边界。Source 原先继承普通 TextView，`setLineSpacing` 未能保持高亮 StyleSpan 前后的固定行框，改为复用已有 NativeTextView/NativeLineHeight；保持高亮前后总高度与每行实际 Top 的严格检查。

Wiki 标题导航夹具统一真实 Dialog 与手动测量的窗口宽度，避免互相重排；行框使用实际 Layout 的相邻行 Top 差检查，不能用未包含 LineHeightSpan 效果的 `TextView.getLineHeight()` 代替。源码检查转为真实 Source 的行数、目标行几何与复制原文，比较弹窗覆盖独立文档 ui 的实际打开、两侧选择、关闭与 dismiss 清理，并验证不污染父 ui。未独立证实的旧选区揭示归因与临时滚动/focus 抑制已撤去，不作为生产修复。

未挂载的 lazy 正文保持 lazy，attach/bind 时使用最新快照，在可见前更新，不通过业务 render 重放样式。本批没有修改生成物、账户或远端 API，没有执行全量 Android、Go/race、ADB、安装、真实 Desktop 或安装态 PWA 检查。

## 第五批：侧栏、文件树与 Wiki 导航外壳

本批导航外壳已接入并通过相关自动检查，Web/PWA、Desktop 共用组件与 Android 原生消费共享角色；不包含 IUI 内部、看板、会议、设置或 P4/P5。保留第四批及并行审查修复，不通过全局改写旧 `NativeUi.text` 或业务重建实现角色更新。

- **角色**：项目/文件/菜单/账号名称与搜索使用 `text.ui`，分组与短标题使用 `text.label`，辅助说明使用 `text.secondary`，路径/版本/footer 信息使用 `text.meta`；Wiki 项目上下文标题使用 `text.heading.md`。阅读字体/行距不传播给这些界面文字。品牌展示保留已说明的平台例外。
- **几何与状态**：纵向密度引用共享选项，不乘结构缩进、不缩小既有点击目标；侧栏项目行与 footer 允许自然增高。Web 侧栏、Wiki 目录/TOC 复用所属窗口的布局批次与逻辑锚点，保留搜索输入、展开、当前选择与导航语义；用户操作/导航/卸载取消旧恢复。
- **真实文件树**：Pierre 使用公开字体覆盖变量更新 Shadow DOM 内真实文字，保留同一 model、展开、选择与搜索。当前公开 API 不提供动态 `itemHeight`/`density` setter，固定 30px 虚拟行继续由既有 model 管理；本批密度只调整周边界面间距，不重挂 model 或修改私有接口。Android 文件行保留原有最小目标与结构缩进，系统大字需要时可自然增高。
- **局部外观**：Web 导航外壳消费现有增强对比度边界，减少透明效果时移除 Wiki 工具栏模糊；减少动效同时处理用户选项、系统偏好及侧栏状态伪元素，保留静态运行语义。原生显式登记导航文本与纵向几何，选中态继续使用已有 WebPalette 语义，未展开内容保持 lazy，detach 时解绑。没有进行 P4 色板或完整无障碍可读性校准。
- **检查边界**：Web 复用隔离文档预览的真实 Sidebar/Wiki 与文件侧栏夹具；原生使用对应正式组件的聚焦行为检查。以下结果仅代表实际自动检查范围，不替代真实平台验收。

### 第五批与旧值的有意差异

| 项目                        | 旧正常模式                 | 共享角色正常模式                                    |
| --------------------------- | -------------------------- | --------------------------------------------------- |
| 侧栏项目/账号名称           | 13px / 12px                | `text.ui` 14px                                      |
| 侧栏分组                    | 13px / 500，固定 22px 行框 | `text.label` 13px / 500 / 1.5                       |
| 侧栏空状态 / 账号辅助信息   | 11px / 9px                 | `text.secondary` 13px / `text.meta` 12px            |
| Pierre 文件树 / 文件标题    | 13px / 12px                | `text.ui` 14px / `text.label` 13px，虚拟行保留 30px |
| Wiki 搜索、目录、TOC        | 12px / 12px / 11px         | `text.ui` 14px / 1.5                                |
| Wiki 项目标题 / 导航 footer | 20px / 10px                | `text.heading.md` 18px / `text.meta` 12px           |

### 第五批 Web 检查

Web 新增的正式侧栏、Wiki 外壳和真实文件树 **3 个行为方法最终通过**。检查覆盖三档字号、窄宽视口、界面与阅读字体隔离、原节点/焦点/搜索选区、分组展开/当前选择和严格逻辑锚点偏移；偏好更新不增加文件或 Wiki 读取。前端类型检查、最终正式生产构建、3 个共享生成产物和 174 个 Web/native 同步资产检查通过，生产资源没有开发预览泄漏。

首次侧栏锚点夹具落入已有贴底跟随范围，改为真正的中段视口后保留原严格偏移断言；文件树改用正式组件的稳定 class，修正原先未命中当前 Pierre 宿主的选择器与真实字体桥，验证 Shadow DOM 字号、30px 行几何、原宿主、展开、选择与搜索输入保留。最后补齐文件面板 tab 与退出搜索后的标题角色断言，单独复核同一文件树方法通过，不重复计数。

相关文档/文件 IUI/布局保护 4 个文件组合首轮实际 23 项通过、1 项失败，唯一失败是并行第四批审查新增的 Pierre 反向选区回归。对应修复完成后，在当前包含第五批的工作区复核文档/代码/回归 **8 项全部通过**，未跳过或放宽；未受该修复影响的第五批行为与文件/Wiki IUI、布局保护检查不无关重跑，也不累计重叠轮次。

### 第五批 Android 检查

最终按每个用例的最后一次执行结果，**14 个独立用例全部通过，失败、错误、跳过均为 0**，已独立核对保留的 6 份原始 XML：

| 检查范围                                                              | 项数 |
| --------------------------------------------------------------------- | ---: |
| `NativeNavigationPresentationTest` 完整类，API 26/35                  |    8 |
| `NativeSidebarTest` 准备复用、分页/权限与独立操作的两个方法           |    2 |
| `NativeFilesTest` 关闭/重载/迟到请求、目录错误/重试与无项目的两个方法 |    2 |
| `NativeWikiReaderTest` 分组/搜索、紧凑目录与退出可达的两个方法        |    2 |

检查覆盖真实 Sidebar、文件行与 Wiki 导航对象，保留原展开/选中、搜索 Editable/焦点/选区、scope 与请求状态；验证角色字号、密度只改纵向间距、文件结构缩进与最小目标、原生侧栏逻辑锚点，以及 Wiki 未展开内容保持 lazy。新增方法分别运行 API 26/35，不将其视为完整 SDK 或实机矩阵。

共享 Gradle 结果曾被并行执行覆盖，因此最终串行执行并立即保存自有证据。主范围原始 XML 记录 13 项通过、1 项 Sidebar API 26 失败；修正同步滚动夹具后，严格核对真实窗口宽度、滚动终点与 More 行完整可见，分别最小复核 API 35 和 API 26，各 1 项通过。以用例身份取最后结果得到上述 14 项，不将重复执行累计成 16 项，也不合成全通过 XML。主范围的原始失败及两份最小复核证据保留在 `build/artifacts/android-p3-navigation/xml/`。

本批没有新增 API 字段、偏好通道或账户/权限修改；没有运行全仓库、Go/race、全量 Android、ADB/安装、真实 Desktop 或安装态 PWA 检查。跨端剩余范围见下文；自动浏览器与 Robolectric 结果不替代真实窗口、字体渲染或 IME 验收。

## 第六批：文件面板 tabs、工作区弹窗与提示文字

本批补齐第五批保留的文件外壳子范围，Web/PWA 与 Desktop 使用同一正式组件，Android 使用显式局部绑定；不合并其他文件动作菜单/下载状态、Git 内容、WebPanel 地址栏/外部页面、IUI 内部或 P4/P5。两端已接入并通过以下相关自动检查，不代表文件外壳的所有独立控件或全部 P3 已完成。

- **共享角色与几何**：文件面板 tabs 使用 `text.ui`，选中项保留共享 semibold 强调和原下划线/前景语义；正常模式从旧 12px/12sp 调整为 14px/14sp。纵向密度只改变内边距，原 40px/40dp 最小目标保留，文字需要时自然增高。原生文件标题对齐 Web 的 `text.label`，不是继续使用 `text.ui`。
- **工作区选择**：菜单 label 使用 `text.ui`，完整路径 description 使用 `text.meta`。通过公开 `menuClassName` 为 Web portal 建立明确作用域，不改变其他通用菜单的角色；原生同样只绑定此工作区菜单，不改通用 `NativePopover` 默认值。选中、禁用、键盘导航、焦点恢复和既有选择回调保持。
- **目录信息**：kind/path/branch 使用 `text.meta`，保留原路径与选区；错误/不可用提示使用 `text.secondary`。字号和密度改变时重新测量原弹窗，沿用现有窗口可达约束，不通过关闭/重新打开或替换正文实现更新。Web 五项菜单同时观察实际选项高度，避免受限外框不变时漏掉重测，保留五个完整选项的可见预算。
- **文件提示**：目录错误/Retry、截断提示和上传状态使用 `text.secondary`，保留原语义色、静态反馈、live region 和交互；不触发新的上传、读取或工作区选择。没有新增账户偏好、权限或 API 字段。

### 第六批 Web 检查

`file-sidebar-intelligent-ui.browser.test.mjs`、`custom-select.test.mjs` 与 `file-navigation.test.mjs` 三个文件共 **31 项通过，失败为 0**，每次先重新编译夹具。包括新增的三个正式外壳行为方法，以及原文件 Source/Preview、IUI 隔离、关闭/切换、共享选择器和工作区 scope 回归；不累计最小迭代轮次。

新增方法覆盖 320/1280px、三档字号、三种菜单密度、原路径节点/选区和打开状态、五个完整菜单选项、禁用项跳过/当前选择/焦点、tabs 选中强调与键盘切换、真实目录错误重试/截断与合成上传失败。偏好更新前后严格核对原节点与请求次数；主动选择工作区后仍使用原 scope。

首轮三项实际 2 项通过、1 项失败：目录弹窗夹具在视口调整后立即聚焦，沿用的 resize/scroll 关闭规则使弹窗消失。等待真实布局帧并以 `preventScroll` 聚焦后，严格原节点/选区/视口边界断言通过，随后完整三文件组合通过；没有放宽阈值或将未证实的时序问题当作生产修复。

前端类型检查、正式生产构建与 174 个 Web/native 同步资产检查通过。构建尾部的 shell 隔离检查因 `rg` 不在子 shell PATH 中未实际执行，已改用独立 Bun 文件扫描补查 473 个正式 JS/CSS/HTML 资源，无开发夹具泄漏；没有为此重跑已通过的生产构建。

### 第六批 Android 检查

最终新增范围 8 项与相关回归 22 项，共 **30 个独立用例通过，失败、错误、跳过均为 0**。已独立核对 `build/artifacts/android-p3-file-shell/` 的 6 份原始 XML，按用例身份取最后结果，不累计重复执行。

| 检查范围                                                             | 项数 |
| -------------------------------------------------------------------- | ---: |
| `NativeFileShellPresentationTest` 完整类，API 26/35                  |    8 |
| `NativeFilesTest` 完整类                                             |    8 |
| `NativeNavigationPresentationTest` 文件行/搜索与选择方法，API 26/35  |    2 |
| `NativeSessionFilesTest` 目录菜单、选择/权限、未可用及信息弹窗四方法 |    8 |
| `NativeProjectUploadTest` long-press 与 picker 两方法                |    4 |

新增四方法在真实 Activity/Window 中检查三档字号与三种密度、实际 bounds/TextPaint/SP、原 tabs/工作区菜单/路径 buffer/选区、禁用与当前选择、scope、lazy attach、通知与 Retry；偏好更新不新增 reads。旧入口继续验证目录/文件迟到请求、权限与上传交互，不将 API 26/35 模拟结果当作完整 SDK 或实机矩阵。

首轮新类实际 8 项中有 4 项失败。tabs 的 `NativeTextView` 固定行框测量忽略 minimumHeight，在 tabs 私有 action 中局部保证原 40dp 目标，不修改全局 TextView；通知焦点探测使用与现有测试一致的显式键盘夹具，避免 touch mode 下无法 requestFocus。修正后同一新类 8 项全部通过，相关旧入口 22 项也全部通过；原失败 XML 保留，不合成全通过 XML 或累计成 38 项。首轮编译发现工作区信息方法的局部变量与 lambda 参数重名，已修正后再执行上述范围。

本批保留并行第五批审查修复及原 index，只增加第六批局部 hunks，不执行暂存、提交或分支操作；Gradle 串行执行并在退出后立即保留自有证据，最终窗口已释放。没有执行全仓库、Go/race、全量 Android、ADB/安装、真实 Desktop、安装态 PWA 或真实 IME 检查。其他平台边界见下文。

## 第七批：IUI、看板、会议、设置与原生 Markdown 几何整域迁移

本批按完整功能域集中迁移，不再以几个控件拆成独立批次。Web/PWA 与 Desktop 继续共享生产组件；Android 对每个 renderer 或窗口显式绑定同一外观来源、独立的度量 session，不注册主窗口的原始 `NativeUi`，不借用聊天阅读宽度。

- **IUI 全部已发布原语**：Stack/Row/Card、Text 的现有 variant、Stat/Badge/Button、Slider、Input/Textarea/NumberInput、Select、Checkbox/Switch/CheckboxGroup/RadioGroup/Segmented、Table，以及三类图表的真实文字与几何接入共享角色。默认 Text 使用 `text.body` 的 system/1.75 基础度量，不消费长文的 serif、reading_spacing 或 reading_width；代码 Text 使用共享 code_size，但不套独立块代码主题。没有新增 size/variant 协议。
- **角色差异**：正常模式 IUI 正文为 15px/15sp、UI 为 14px/14sp、label/secondary 为 13px/13sp、meta/badge 为 12px/12sp；heading 为 18px/18sp、Card/subheading 为 15px/15sp、Stat value 为 26px/26sp。输入使用 `text.input`，窄屏下限沿用共享 16px/16sp，大字保留 18px/18sp。这是与原 13.5px 根、19px Stat、私有控件字号的有意变化，不维护第二套字号表。
- **真实状态保护**：不因外观更新重挂 Host、重发 handler、重新解析 guest、改变 scope/epoch/eventSeq/pending/ack、quota 或准入。保留原表单节点、Editable/选区与合成状态、菜单打开状态、表格 cell、图表数据和选择。图表更新 TextPaint/Canvas 的实际度量，不缩放位图；保持既有数据、水平 mark 结构、系列槽与色板，本批不做 P4 配色校准。
- **看板整域**：看板卡片/列/表格、集合、过滤器、侧栏与线程引用、菜单和编辑模态的 UI/heading/meta/正文接入共享角色；保留原过滤与选择、滚动锚点和编辑草稿。纵向密度不乘列宽、结构缩进或水平 mark。
- **会议整域**：列表/标签、时间与元信息、转录/对话正文、笔记/任务、播放器、录音状态与编辑窗口接入角色和局部几何；不通过重建 audio、录音 take、上传状态或业务轮询实现更新。
- **设置整域**：现有组、列表、详情、表单、主题/语言选择、服务器/连接/委派、更新与通知窗口接入角色。通用原生 controls 只在明确登记的域 ui 中 opt-in，旧默认调用不整体迁移；每个子窗口独立持有 session。服务器版本后缀使用不可变绝对 `text.meta` span，不再按标题字号乘 0.75。没有提前开放 P5 的新设置或新增远端偏好 API。
- **Markdown 原生旧几何**：正式聊天/文档及明确 opt-in 的域正文，按当前角色真实 SP 转换结果更新原 Flow item 段距、标题间距、列表外缩进/marker 宽度、引用内缩进和边界。复用同一 Flow、子 View 与正文 buffer；更新业务 source 时撤销旧几何监听，不在样式更新中调用 blocks/parse/guest。普通独立 legacy renderer 保留旧契约。
- **共享动作菜单**：观察真实菜单与锚点尺寸，参与现有两帧测量/恢复；动态重测不再次聚焦第一个选项。排版批次中的程序性滚动校正保留菜单，用户交互后真实 scroll、resize、Escape/outside 仍沿用原关闭契约；没有产生 scroll 的 wheel 不额外关闭菜单。

### 第七批检查

**Web 最新独立范围共 138 项通过，无剩余失败或跳过**：父侧 IUI/共享布局/聊天/文件外壳 8 文件共 28 项；三个主要域的真实入口 6 项；相关 13 文件业务回归 104 项。按同一用例最后结果核对，不累计最小迭代次数。部分整组曾失败，修复后只重跑受影响文件或方法，未重复其余已过范围。

- IUI 使用真实 Markdown/module Worker/QuickJS，在 320/1280px、真实亮暗主题、三档字号、三种密度和既有 `smaller/inherit/larger` 代码字号中检查原节点、草稿/选区、开放菜单、图表选择、system/1.75 阅读隔离及无额外 guest 消息。代码正常模式三选项为 12/13/14px，不把 `text.ui` 的下一档误写成正文档。已查看真实亮暗图表截图，标签/数值和 legend 没有溢出；既有键盘、4.5:1 对比度、表单和选择控件回归继续通过。
- 看板/会议/设置使用真实三个 entrypoint，不另写一套假 UI。覆盖卡片/段落/列表锚点、详情/模态、原输入焦点和选区、过滤/编辑草稿、菜单动态边界及真实 scroll/resize 关闭、WAV 播放与静态录音状态，以及 Desktop 实际 preload 的首次/live/迟到消息。读取与写入均为合成内存数据，不触碰真实账号、数据库或录音。
- 扩大回归发现 IUI subtitle 使用共享 muted 后在 tone 渐变上仅约 3.15:1；已恢复现有审定 IUI 次要墨色，增强对比度使用正文色，不新增 P4 色板，未放宽 4.5:1 断言。视觉截图还发现夹具只更新 appearance 的 theme 而未同步 DOM theme，已修正夹具并严格核对真实主题，重新完成亮暗矩阵；错误的代码字号枚举/下一档期望也仅修正夹具，不修改生产解析器。
- 三域旧测试两处写死无属性 `<li>`，加入稳定 anchor 后修正为真实带属性 list-item；旧模型列表夹具补齐正式 TypographyReady/appearance 初值并按共享 secondary 13px 验证，业务、图标与几何断言保留。共享菜单保持稳定关闭订阅与原节点，修复后真实 resize 检查通过。

最终前端类型检查/正式多入口构建通过，174 个 Web/native 同步资产通过；扫描 474 个正式 JS/CSS/HTML 资源，开发预览与合成夹具泄漏为 0。构建保留既有大 chunk 提示，不将其记作失败。

**Android 最新范围共 175 个唯一用例通过，失败、错误、跳过均为 0**。已独立核对三个诊断根目录中的 18 份原始 XML，按 `classname:name` 取最后结果，不合成全通过 XML，不累计迭代轮次：

| 检查范围                                                                     | 唯一项数 |
| ---------------------------------------------------------------------------- | -------: |
| 看板/会议/设置：新域 14 项与版本后缀、旧入口回归                             |       31 |
| IUI：新 Presentation 14、Renderer 54、Charts 8、Block 22                     |       98 |
| Markdown：DocumentPresentation 26、Update 8、Initialization 2、InlineCode 10 |       46 |

- 看板/会议/设置第一组取得的 33 项包含两个 fallback 用例；完整 Markdown 类已覆盖这两项，最终总数只计一次。原始证据位于 `build/artifacts/android-p3-domains/xml/aggregate`、`regression` 和 `pager-fixed`，IUI 最终四类位于 `build/artifacts/android-p3-iui/xml/final`，Markdown 最终四类位于 `build/artifacts/android-p3-markdown/xml/full`。Gradle 全程串行，退出后在同一命令内立即保留新 XML；最终已释放所有自有检查进程。
- 新域与正式 fallback 在 API 26/35 验证原窗口、控件、文本 buffer/选区、草稿、逻辑锚点和业务状态；fallback 还覆盖系统 fontScale 1.0/1.3 下三档字号的真实段距、标题、列表与引用几何。完整 Markdown 调用回归保留原文/增量节点、选区、链接、复制反馈、行内代码绘制、Source/Diff 和文档 detach/reattach 契约，未修改其旧独立入口预期。
- IUI 新类覆盖 API 26/35、三档字号/密度、真实 TextPaint/Canvas、可见输入/表格/图表、纯 IUI 消息父高度的旧锚点捕获，以及 park/恢复/解绑。严格保留原 Editable、InputConnection 合成状态、pending/ack、scope/epoch/eventSeq 与无额外 transport 消息；不将隔离 transport 当作真实 QuickJS/设备输入法验收。
- 实际修复包括 tab 每次布局重复设置 Typeface 引起的重布局循环，以及横向看板 pager 被离屏长列撑到 2300px 后无法在卡片区域滚动；分别限制无变化字体设置、禁用横向 pager 的子内容 autoMeasure，保留原视口/240dp 最小高度、adapter、选择与业务状态。原挂起日志、线程栈及失败 XML 保留，修正后最小检查与上述最新范围通过。
- IUI 首轮 17 项中 10 项失败；完整四类回归随后暴露一个真实 Textarea 约束问题：`setMaxLines(12)` 覆盖像素 maxHeight，迁移后的字号/行框加 padding 超过原 320dp 上限。原编辑器通过自身 onMeasure 保留像素 cap，补齐三种密度下 12 行 Textarea 的严格断言，保留 Editable、纵向滚动及 rows/maxLength 协议；深色主按钮恢复原有前景墨色。其他失败只修正夹具的真实持久化回读、可见控件查找、已关闭菜单目标和 InputConnection 合成边界，没有放宽节点、选区或消息序号断言。首轮与 Textarea 原始失败 XML 分别保留在 IUI 的 `xml/first`、`xml/regression-failure`。
- 重复提交相同阅读偏好得到 UNCHANGED，以及辅助查找未处理空 contentDescription，只修正对应夹具。编译阶段返回类型/私有 icon API 问题已修复，不计作测试失败。

本批没有执行全仓库、Go/race、全量 Android、APK/安装或 ADB，也没有执行真实 Desktop 窗口、安装态 PWA、200% 浏览器缩放和 Android/OEM/真实 IME 验收。三个主要域与 IUI 已通过上述相关自动检查，但不宣称全部 P3 或真实平台验收完成；P4/P5 未实施，未执行暂存、提交或分支操作。

## 开发预览与验证（第一批）

新增独立 `/dev/chat-presentation`，复用 P0 的 loopback-only Vite 配置、整页内存存储隔离及生产组件，
场景外壳不覆盖字号、行高、颜色或密度。它不读真实账号/历史/设备偏好，不访问业务 API，不进入生产 chunk。

P0 `/dev/typography` 的原始基线在仅开发 CSS 中显式保留，不修改旧独立预期来掩盖生产差异。
候选场景仍用于检查下一批尚未迁移的组件，不能以候选成功代替正式绑定。

已检查的 Web 范围：

- 三模式 × 三语言 × 双主题 × 320/768/1280px，共 54 组真实 Chromium 正式组件测量；独立验证 body/input/ui/meta 数值、字重、行框、链接语义和溢出，不改变 16px 浏览器根字号。
- 原输入节点、草稿、焦点、选区、模拟 composition、Enter 不误提交、消息展开、历史段落锚点、贴底跟随。
- 一次字号提交在实际布局帧只通知一次正式测量；密度只改布局版本，配色/增强对比度/动效不推进文字度量；发送按钮保留原目标。
- Desktop 实际 preload 的首次大字、迟到序号与重载后的正常初值；这不替代真实原生窗口验证。
- P0 全部原始基线、P2 动态机制、偏好/运行时/设置桥和相关历史测试；生产模块图检查不包含开发预览或合成 fixture。

Web 类型检查、19 个相关文件的 125 项测试已通过；最后对齐 Android 的模型/权限及消息展开按钮后，重跑首批、P0 原始基线和用户消息 3 个文件的 12 项检查通过。
生成器 8 项测试、3 个生成产物与 174 个 Web/native 同步资产检查通过；没有运行无关的全仓库测试或 Go/race。

Android 最终 scoped 检查共 **72 项通过，失败、错误、跳过均为 0**，已核对实际 XML：

| 检查范围                                         | 项数 |
| ------------------------------------------------ | ---: |
| `NativeChatPresentationTest`                     |   12 |
| `MainActivityChatPresentationTest`               |    4 |
| `NativeMessageTest`                              |   23 |
| `NativeTypographyMechanismTest`                  |   15 |
| `NativeAppearanceProbeTest`                      |   16 |
| `MainActivityAppearanceTest` 正式 theme 相关方法 |    2 |

两类新增 P3 测试和正式 theme 相关方法覆盖 API 26/35。检查包含三档窄宽输入、720/721dp 边界、系统字体缩放、
原 Editable/选区、局部分类、回收项、阅读锚点和两条 latest 路径的动态减少动效。
每次主线程 motion 更新前后严格比较待执行 IO Runnable 列表和请求记录，不允许新增、复制或替换；
夹具已有的正常后台任务不被误判为本次更新新增，最终实际请求仍为空。
这些检查使用 Robolectric 和隔离数据，不替代真实设备、字体渲染或 IME 验收。

检查入口：

```sh
export PATH="$HOME/.bun/bin:$PATH"
make test-tools TOOLS_TESTS=tools/generate-design-tokens.test.mjs
sh tools/run.sh typography-p3-typecheck bun run --bun --cwd web tsc --noEmit
CHROME_BIN='/path/to/chrome' make test-web WEB_TESTS=./test/chat-presentation.browser.test.mjs
make check-design-tokens
sh tools/run.sh typography-p3-sync bun android/tools/sync-web-ui.mjs --check
sh tools/run.sh android-p3-final sh android/tools/gradle.sh --offline \
  :app:testNativeVerifyUnitTest \
  --tests 'com.cloudgeek.spool.android.NativeChatPresentationTest' \
  --tests 'com.cloudgeek.spool.android.MainActivityChatPresentationTest' \
  --tests 'com.cloudgeek.spool.android.NativeMessageTest' \
  --tests 'com.cloudgeek.spool.android.NativeTypographyMechanismTest' \
  --tests 'com.cloudgeek.spool.android.NativeAppearanceProbeTest' \
  --tests '*MainActivityAppearanceTest.rapidChoicesUpdateTheDialogAndWorkspaceImmediatelyWithoutReconnecting*'
```

Android 使用现有 SDK/JBR、默认共享 Gradle 用户缓存和本 checkout 的项目缓存；未执行 ADB/install 或全量 Android 套件。
合成测量和截图保存在 `build/artifacts/typography-p3/`；不保留真实数据、数据库或浏览器 profile。

## 剩余 P3 与平台边界

原生会话列表、旧助手链和复杂富文本文档折叠已在第三批接入；Wiki/Markdown 文件正文及代码、Source、Diff/Pierre 的迁移与检查范围见第四批；侧栏项目/分组/空状态/账户、文件树与 Wiki 导航外壳见第五批；文件面板 tabs、工作区弹窗与提示文字见第六批；IUI 全部已发布原语/图表、看板/会议/设置主域，以及正式 NativeMarkdown fallback 段距/标题/列表/引用几何见第七批。不再将这些已迁移入口整体列为待办，品牌展示保留平台例外。

后续 P3 集中处理剩余独立入口与 legacy 控件：

- 侧栏服务器 tabs、原主 ui 下的独立看板线程行，以及未迁移的菜单/弹窗界面文字。已登记看板域内的线程行不属于该遗留范围。
- 其他文件动作菜单、下载状态，以及 Git/WebPanel 的剩余内部控件。文件 tabs、工作区菜单/信息和目录/上传提示已在第六批对齐，不再将第五批的这一跨端差异整体列为待办，也不宣称全部文件/Git/Web 外壳完成。
- Wiki 问答、历史、空正文与剩余旧正文几何；第五批导航外壳不代表这些入口的完整迁移。
- 连接设置调用的独立 `NativeInfo` 信息弹窗，以及其他尚未显式绑定的独立窗口。第七批主要设置窗及相关子窗口的迁移，不改变这些旧默认控件的契约。

代码配色、密度与动效必须使用对应生产接口，不能只染宿主或缩放位图。Pierre 文件树保留固定 30px 虚拟行的公开 API 边界；不通过重建 model 改变密度。

Android 完整 theme/语言与系统 configuration 的旧 render 生命周期仍待后续迁移，本批只验证已接入的局部排版与绘制更新。
真实 Desktop 嵌入及独立窗口、安装态 PWA、浏览器 200% 缩放、Android 实机/OEM、系统大字和真实 IME 仍待验收。
本批模拟 composition 与 Robolectric 不替代真实输入法或平台窗口结果。
外部网页、远程画面、PDF、Office 原文、图片和打印内容保持自身规则。
P4 的共享色板/派生与可读性校验、P5 的统一设置/主题库/导入导出未实施。
