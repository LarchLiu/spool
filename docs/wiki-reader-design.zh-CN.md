# Wiki 独立阅读器与项目插件

状态：Wiki 已作为静态注册的内置 `project_plugins` 模块实现。Desktop 使用原生独立窗口，Web/PWA 使用独立页面，Android 使用全屏原生阅读页。通用插件安装、启停和独立分发仍属于后续设计。

## 项目入口与窗口

项目侧栏在项目名右侧、`+` 新建聊天按钮之前提供 Wiki 图标。阅读权限独立于新建聊天权限；只读项目成员也能打开 Wiki。断开连接或仅显示缓存工作区时入口不可用。

- Desktop 通过 `/__desktop/project-plugin?plugin=wiki&project=…&account=…` 请求宿主创建原生顶层窗口。同一服务器、账号、项目复用已有窗口，不同项目可分别打开。macOS 隐藏独立系统标题栏，保留原生红黄绿按钮，由阅读器的顶部工具栏提供窗口拖动；按钮占位使用宿主提供的实际间距，随全屏状态变化。Windows/Linux 保留系统标题栏。服务器移除、地址改变、退出登录或账号变更时关闭对应窗口。
- Web/PWA 在用户点击时以新标签页打开 `/wiki.html?project=…&account=…&server=…`，不设置弹窗或独立窗口尺寸。同一服务器、账号、项目使用固定目标名称复用已有 Wiki 标签页；浏览器阻止打开时显示可点击的打开链接。支持直接打开已授权链接及刷新页面，不依赖 `window.opener`。
- Android 使用独立全屏原生页面和系统返回行为。切换服务器、清除账号或销毁主 Activity 时释放阅读页，不使用 WebView 承载阅读器。

独立页面绑定打开时的服务器、账号和项目，主工作区切换项目不会重定向它。Relay 路径保留 `/web/<server-id>/` 前缀，窗口名称、阅读位置和 API 请求均区分上下文。页面使用 Spool 的主题令牌、系统字体和 Lucide 图标；Web 外观随偏好变化，Desktop 沿用原生外观。

阅读页启动、刷新、回到前台及每 30 秒重新读取；每次请求由服务端重新核验登录、账号绑定和项目权限。无权限、登录失效或读取失败时清除文档与源码内容。离线不缓存项目文档，也不声称撤权能在网络请求之前即时传达。

## `project_plugins` 边界

首版只注册 Wiki，用真实功能验证边界，不引入通用安装器、任意客户端脚本加载或第三方市场。

| 范围 | 宿主负责 | Wiki 插件负责 |
| --- | --- | --- |
| 注册与容器 | 项目操作注册、原生窗口或浏览器页面、账号与项目绑定、生命周期 | 静态描述、独立阅读入口 |
| 数据读取 | 身份核验、项目授权、受限源码读取 | Wiki 目录与版本格式、文件摘要校验、完整快照读取 |
| 展示 | 主题、语言、通用 Markdown/Mermaid 和差异基础组件 | 文档分组、搜索、目录、关联内容、依据、版本历史和比较 |
| 生成任务 | 聊天、Agent 执行、审批、队列与取消 | 内置 business-wiki skill 的分析及发布约定 |

对应实现：

```text
internal/workspace/project_plugins.go     服务端静态注册、项目权限与源码能力
internal/wiki/                           只读快照加载器，不依赖工作区或 Agent
web/src/project-plugin.ts                客户端注册描述类型
web/src/project-plugins.tsx               宿主入口及 Web/原生打开方式
web/src/wiki/manifest.ts                  Wiki 静态描述，主工作区只加载它
web/src/wiki/{host,model,reader}.ts[x]      受限宿主桥接、派生索引与阅读 UI
web/src/wiki-main.tsx + web/wiki.html     独立页面及构建入口
cmd/desktop/project_plugins.go            原生窗口注册与复用
android/.../NativeProjectPlugins.java     Android 静态注册
android/.../NativeWiki{Model,Reader}.java  原生索引与全屏阅读页
skills/business-wiki/                     保持标准 skill 目录格式
```

主聊天页面不导入 Wiki Reader 或其可变状态。Reader 通过 `WikiHost.read(revision, signal)`、`WikiHost.source(reference, signal)` 获取数据，不能自行选择绝对磁盘目录、修改 provider 配置或启动任务。独立窗口是容器边界，服务端授权始终是访问边界。

## 产物位置与读取协议

[business-wiki skill](../skills/business-wiki/SKILL.md) 允许指定输出目录，默认是被分析项目的 `docs/business-wiki/`。**当前阅读器只接入项目根目录下的默认目录**；自定义输出目录和会话工作副本绑定尚未接入，不能把主聊天的会话目录隐式用作阅读器目录。

客户端请求：

```text
GET /api/project-plugins/<project-id>/wiki?account=<account-id>
GET /api/project-plugins/<project-id>/wiki?account=<account-id>&revision=<revision-id>
GET /api/project-plugins/<project-id>/wiki/source?account=<account-id>&path=<relative-source-path>
```

宿主先验证项目权限与账号，再将项目目录交给模块。接口只读、响应 `Cache-Control: no-store`；源码读取复用项目文件的路径及敏感文件保护。

模块遵循[版本与更新记录约定](../skills/business-wiki/references/version-history.md)：

1. 读取 `<project>/docs/business-wiki/.business-wiki-state.json`。
2. 根状态的 `revision_id` 是唯一发布指针；读取 `.wiki-history/revisions/<revision_id>/revision.json`、`state.json`、`changes.md` 和 `files/`。
3. 核对正常版本的完成状态、源码基线、完整 `generated_files` 集合及每个文件的 SHA-256。导入留存显示“更新前留存，未校验”。
4. 更新中保留旧发布版本；首次生成尚无成功指针时显示生成中空态。历史只接受从发布指针沿父链可达的版本，不读取 staging 或孤立未发布目录。
5. 无版本的旧 Wiki 以明确的“尚未版本化”状态展示；没有清单时只识别根目录与 `domains/`、`flows/`、`diagrams/` 的已知文档。读取不会创建状态、迁移产物或运行 Agent。

加载拒绝绝对路径、越界路径、符号链接及其他非普通文件，限制为最多 256 个文件、单文件 2 MiB、产物累计 16 MiB，历史列表最多显示最近 100 个父链版本。所有客户端共用 16 MiB 的最终 JSON 响应上限，超限返回 `413`。选中的快照或其必需文件（包括 `changes.md`）损坏时报告不可用，不回退到可能未完成的工作文件。如果只有较早的父链记录损坏，仍返回可读的选中快照，并提示历史不完整。

返回的 bundle 包含项目/账号标识、发布状态、更新标记、选中版本及能确认的父链、Markdown 文档、图谱与更新说明；历史损坏时还包括 `history_incomplete`。项目绝对目录不发给页面。

## 阅读布局与动态内容

宽屏分为固定的左导航、中间独立滚动的 Markdown 正文、右侧独立滚动的检查栏。左右边栏共用默认 250px、220–480px 的宽度范围，拖动分隔条或聚焦后按左右方向键调整，双击恢复默认；按窗口可用空间收紧范围，正文保留至少 440px。宽度偏好按服务器路径独立保存在本地，窗口变窄时只调整显示宽度，不覆盖已保存尺寸。窄屏将导航和检查栏收为按需打开的抽屉，不展示拖动条；Android 使用文档、阅读、原文、目录、历史几个视图。

- Desktop/Web 左导航顶部将服务器名称放在项目名后方，以浅色小字同排显示；长名称省略，悬停可查看完整名称。移动导航抽屉沿用同样布局。
- 文档来自选中快照的产物清单，按概览、业务域、业务流程、图表与模型分组。各组默认展开，点击标题或使用键盘可独立折叠，标题保留文档数量；切换文档、视图及刷新数据时保留当前折叠状态。移动导航抽屉及 Android 文档视图保持相同行为。概览首先显示 `index.md`，其次是 `overview.md`；其余按路径排列。
- 搜索覆盖文档标题、路径和正文。输入或修改搜索词时自动展开匹配分组，搜索结果仍可手动折叠；清空搜索后恢复搜索前的分组状态。Web 的 `⌘K` / `Ctrl+K` 聚焦搜索；阅读位置保存在当前页面会话中，按服务器路径、账号和项目区分。
- 目录从实际渲染出的标题生成，包含重复标题的唯一章节 ID。正文滚动更新当前章节。
- 关联内容来自本文相对链接、引用本文的反向链接及图谱中的同一业务域关系，并展示关联原因。不存在于快照中的文档不会作为可导航条目。
- 关联内容和源码依据各自可折叠，新打开阅读器时默认折叠，标题行保留数量。正文目录继续展开；Web/Desktop、移动抽屉和 Android 目录视图保持同样的默认行为。
- `[ref: relative/path:line]` 和右侧依据列表打开当前项目源码。来源面板明确提示它可能不同于 Wiki 的源码基线；历史快照不能还原未提交源码。
- Markdown 使用公共 GFM、代码高亮及 Mermaid 渲染器；忽略原始 HTML，图片不自动发起远程请求。

## 版本与差异

历史列出已保存快照的时间、操作、版本、源码基线、摘要和校验状态，可以阅读历史文档及返回最新版本。

修订版本标为“已修订”，可展开“修订要求与处理结果”，查看可共享的要求摘要、采纳状态、处理说明和涉及文档。记录用纯文本展示，不执行其中的链接或指令。旧版本继续正常展示，但本规则不会改写任何已发布历史。完整协议见[修订约定](../skills/business-wiki/references/content-revision.md)。

用户选择比较起点与终点后，阅读器加载两套完整快照，展示目标版本更新说明、文档增删修改清单、Markdown 文本差异及图谱稳定 ID 的变化。Web/Desktop 使用共享差异组件；Android 使用原生统一差异视图，在较大的替换区间采用连续替换块。比较只读，不恢复工作文件，也不启动 Agent。

当前历史界面只列快照父链；`.wiki-history/runs/` 中的失败、中断和 `no_changes` 运行记录尚未接入。图谱比较展示条目增删修改，没有把“仅引用行号变化”“范围变化”等进一步分类成业务解释。

## Skill 与显式操作

聊天 `/` 菜单的 Wiki 分组位于 Skills 上方，包含二级菜单：

| 操作 | 命令 |
| --- | --- |
| 创建 Wiki | `/wiki create` |
| 更新 Wiki | `/wiki update` |
| 修订 Wiki | `/wiki revise <修订要求>` |
| 重新生成 | `/wiki regenerate` |
| 询问 Wiki | `/wiki ask <问题>` |
| 评估变更 | `/wiki assess <需求>` |

选择只填入草稿，发送后才执行。只有显式 Wiki 命令才按任务提供内置 skill 和版本约定，不安装到用户 skill 目录，不修改 agent 配置。普通阅读、搜索、源码预览和版本比较不启动 Agent。

修订支持同一任务中的多轮补充，默认只发布项目成员可见的修订摘要和处理结果，无需确认弹窗。聊天原话及澄清对话留在原会话，不写入 Wiki 文件或运行记录。已经发布后补充可用 `/wiki revise 继续修订 <修订任务 ID>：<补充要求>`。后续版本沿用修订任务 ID 并关联上次修订版本，同时仍以项目最新版本作为正常父版本，不改写旧快照。文档无需修改时也可发布仅记录摘要及处理结果的版本。已采纳的持续写作约定保存在状态的 `revision_guidance`，供更新和重新生成沿用。待澄清、失败或中断的运行仅在 `runs/` 留下可共享的阶段性摘要，当前阅读器不展示，可在聊天中查询运行记录。

阅读器尚未新增生成/问答任务入口；缺少 Wiki 时提示在项目聊天中使用 `/ → Wiki → 创建 Wiki`。关闭阅读页不会取消聊天中已受理的任务。

## 后续插件化

下一步先增加项目的 Wiki 插件绑定，让生成与读取共享输出目录和工作副本；再将注册、启停和能力发现接入[通用插件宿主设计](plugins-design.zh-CN.md)。当前页面随 Spool 客户端构建，服务端插件不能替换或向主工作区注入 UI。独立包分发、签名资源装载、兼容版本检查和插件设置需要各自明确协议后再实现。
