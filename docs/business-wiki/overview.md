# Spool 业务全景

Spool 为个人与团队提供统一的 AI 编程工作区，用户可以从 Desktop、Web/PWA 和 Android 继续处理同一批项目与会话。任务在承载工作区的主机上执行，项目文件与 AI 工具的原生会话也保留在该主机上。系统把 AI 编程、项目成员协作、人工审批与 GitHub Issue 自动处理放到同一工作空间中。远程访问、跨服务器身份互认、远程桌面与手机共享扩展了工作地点和设备范围，但不替代项目授权。[ref: README.md:8] [ref: internal/workspace/management.go:547] [ref: internal/workspace/federation_agents.go:229]

## 阅读入口与适用边界

- [业务架构](business-architecture.md)：各业务域怎样协作。
- [功能与流程导航](index.md)：按业务问题查找功能和端到端流程。
- [业务资产与状态](diagrams/entities-and-states.md)：区分执行完成、交付完成、可见性与授权。
- [变更与风险手册](impact-and-risks.md)：评估新需求的影响范围。
- [影响关系图谱](impact-graph.json)：供问答与影响检索使用。
- [更新记录与版本差异](history.md)：查看旧产物留存、成功快照与本次变化。

本版为代码现状分析，按 business-wiki **1.3.0** 全量核对已有范围：源码根目录为当前 Spool 仓库，范围为整个仓库工作区（`.`），基线提交为 `09ed65003337f610b85748bb96c3556ddcb87ddf`，**范围内源码没有未提交变更**。实际分析时间见[校验记录](validation.json)的 `checked_at`（UTC），完整根目录、来源摘要和版本号见本目录状态文件。每条 ref 指向本次核实的相对路径和行号。排除第三方依赖、构建产物、锁文件及 Wiki 输出和历史，保留与业务有关的配置、文档与客户端资源。

覆盖七域、46 项能力、十五条主流程和六类状态机；其中 Wiki 维护运行状态遵循内置执行约定，另五类来自现有业务实现。重点复核了身份/项目授权、消息执行与人工决策、文件边界、Issue 交付核验、信任撤销、设备许可及 Wiki 阅读与修订；未穷尽第三方 AI 工具每条原生命令的内部行为、桌面助手内部文件处理，也没有生产环境容量或通知必达测量。Wiki 写入仍由 AI 执行约定落实，阅读器已经独立检查选中快照的文件摘要与状态一致性，但不验证业务结论是否正确；维护和修订功能因此仍标为部分分析。文中的风险是分析判断，不表示已发生生产事故。[ref: internal/wiki/reader.go:248] [ref: internal/wiki/reader.go:309]

Wiki 已提供六项会话操作：创建、更新、修订、重新生成、询问和评估变更；选择只填入草稿，发送后才执行。修订可调整已有内容、记录可共享的要求摘要与处理结果，并保留后续更新应沿用的表达约定；不把聊天原话或澄清对话写入项目文件。内置任务说明按请求提供给 AI，不安装到用户的工具目录，也不更改配置，详见 [Wiki 维护](flows/wiki-lifecycle.md)。[ref: web/src/slash-commands.ts:29] [ref: internal/builtinskills/wiki.go:29] [ref: skills/business-wiki/references/content-revision.md:7] [ref: skills/business-wiki/references/content-revision.md:55]

成员可从项目侧栏的书本入口打开独立 Wiki 阅读器，搜索文档、查看目录与关联内容、打开源码依据、切换历史版本及比较差异。阅读器只读，不自动发起 AI 任务；更新期间显示上次成功快照。当前项目插件只有随应用发布的 Wiki，尚无任意第三方插件安装或运行能力，详见 [Wiki 阅读流程](flows/wiki-reading.md)。[ref: web/src/project-plugins.tsx:12] [ref: internal/workspace/project_plugins.go:26] [ref: internal/wiki/reader.go:208] [ref: web/src/wiki/reader.tsx:928]

## 用户角色与权限矩阵

本地账号支持可配置的管理员标记，首个本地成员默认启用；升级时一次性按创建时间选择最早的未删除本地成员。管理员角色与项目、设备授权分别保存。以下操作角色仍按入口与实际授权归纳；主机管理者通过 Desktop 管理页面或服务器管理命令配置账号、项目和连接。参见[成员与管理员配置](../members.zh-CN.md)。[ref: internal/workspace/management.go:25] [ref: internal/workspace/user_administrators.go:20] [ref: cmd/server/cli_users.go:34]

| 参与角色 | 核心职责 | 能力边界 | 依据 |
| --- | --- | --- | --- |
| 主机管理者 | 维护账号、项目成员、AI 工具、远程连接与设备权限 | 成员管理页面限定在本机受信页面；服务器账号管理命令要求服务停止。本地管理员可从三端项目聊天经 MCP 和发起者审批管理主机网络、设备与升级 | [ref: cmd/desktop/settings_web.go:118] [ref: internal/workspace/admin_code_mode.go:43] [ref: cmd/server/cli_users.go:35] |
| 项目成员 | 阅读获授权项目、文件和会话 | 账号须启用、项目未归档、属于项目；会话还须属于自己、允许共享或被指定为协作者 | [ref: internal/workspace/management.go:547] [ref: internal/workspace/management.go:555] |
| Wiki 阅读者 | 阅读项目知识、历史版本与可访问的源码依据 | 当前项目成员即可读取，不另要求会话控制权；Wiki 内容面向项目成员共享，发起会话的私密性不会延伸到 Wiki 文件 | [ref: internal/workspace/project_plugins.go:26] [ref: skills/business-wiki/references/content-revision.md:7] |
| 会话操作者 | 向 AI 发消息、停止执行、处理审批、维护会话 | 自己的会话取决于个人创建权限；他人共享会话取决于共享控制权限；自动化任务负责人另有控制通道 | [ref: internal/workspace/preferences.go:122] [ref: internal/workspace/server.go:756] |
| 文件上传者 | 把文件放入获授权项目目录 | 单独授权，不能从“可发消息”推断；新成员上传默认关闭 | [ref: internal/workspace/management.go:467] [ref: internal/workspace/management.go:590] |
| 自动化任务负责人 | 审阅自动化会话、干预任务与继续处理 | 负责人必须是项目成员，任务归属人必须包含在负责人名单内 | [ref: internal/workspace/issues_settings.go:51] |
| 联邦访问者 | 使用来源服务器身份进入目标服务器 | 目标服务器映射账号并决定项目权限；不能再向第三台服务器转委派 AI 任务 | [ref: internal/workspace/federation.go:346] [ref: internal/workspace/federation_agents.go:639] |
| 调度系统与 AI 执行者 | 定期选取 Issue、执行编程工作、提交产出供核验 | 调度受配置与占用限制；AI 遇到审批可能等待人工；AI 自报产出不能替代 GitHub 核验 | [ref: internal/workspace/issues_scheduler.go:70] [ref: internal/workspace/composer_api.go:246] [ref: internal/issues/task.go:95] |

## 外部系统依赖与故障影响

| 外部系统 | 交互方向 | 业务用途 | 故障时的业务影响 | 依据 |
| --- | --- | --- | --- | --- |
| Codex / Claude Code 及其模型服务 | 主机启动已安装并登录的工具，接收执行结果与审批请求；工具访问其模型服务 | AI 编程、原生历史、模型与权限选择 | 未安装或未启用会阻止发送；执行失败会保留失败状态；原生历史不可用时部分历史和文件授权判断会返回暂不可用 | [ref: README.md:12] [ref: internal/workspace/server.go:860] [ref: internal/workspace/server.go:1203] [ref: internal/workspace/session_external_files.go:175] |
| Git / GitHub / GitHub 登录工具 | 查询 Issue、评论和 PR，执行版本操作；AI 按任务指令交付 | 定时 Issue 处理、代码审阅与交付 | 仓库或认证不可用会阻止任务；未能核验产出的任务保留处理中，不能视作交付完成 | [ref: internal/workspace/issues_scheduler.go:161] [ref: internal/workspace/issues_state.go:129] [ref: internal/workspace/workspace_git_operations.go:517] |
| Spool Relay 中继服务 | 主机和客户端向外建立连接；中继转送设备连接，可选发布 Web 入口 | 无需直接暴露主机的远程接入 | 中继断开影响该入口；已配对设备另有局域网接入路径；主机会自动重连，但注册被拒绝有单独停用处理 | [ref: internal/workspace/relay.go:153] [ref: relay/host.go:178] [ref: internal/workspace/relay.go:205] |
| Tailscale 网络与证书服务 | 加入专用网络并提供访问地址 | 私有网络内远程接入 | 对应网络或证书不可用时该入口不可用；仍须通过 Spool 账号认证 | [ref: internal/workspace/tailnet.go:25] [ref: web/src/settings-pages.tsx:710] |
| 其他 Spool 服务器 | 双向验证身份、交换短期凭据、查询或执行远端任务 | 跨服务器登录与 AI 委派 | 新登录或新委派可能失败；已登录身份存在最长离线复核窗口，撤销并非所有情况下即时到达 | [ref: internal/workspace/federation.go:326] [ref: internal/workspace/federation_agents.go:133] [ref: internal/workspace/federation_store.go:75] |
| voxl 远程桌面助手 | 主机按需启动并转送桌面、音视频和文件访问 | 远程操作主机桌面 | 未就绪或失效时远程桌面不可用；有独立授权，不代表 AI 会话不可用 | [ref: internal/workspace/remote_desktop.go:25] [ref: internal/workspace/remote_desktop.go:180] |
| Android 调试服务与用户手机 | 浏览器 USB 或 Android 无线调试连接，经主机调试服务共享 | 让主机及其 AI 工具操作获授权手机 | 主机缺少工具、手机配对失败、用户停止共享或授权撤销都会中断设备能力 | [ref: internal/workspace/adb_bridge.go:70] [ref: internal/workspace/adb_bridge.go:185] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeAdbSettings.java:123] |
| 浏览器推送服务 | 向用户订阅的推送地址发送通知 | 后台提示完成、失败、待审批和人员消息 | 通知尽力送达；过期订阅清理，队列满或超龄可丢弃；工作结果应以工作区查询为准 | [ref: internal/workspace/web_push.go:294] [ref: internal/workspace/web_push.go:328] [ref: internal/workspace/web_push.go:518] |

## 三端现状

Desktop 与 Web/PWA 使用共享的工作区界面；Desktop 另有本机管理、系统通知与多服务器连接。Android 使用独立原生界面，连接同一服务端处理会话、审批、队列、文件及远程调用；手机不执行本机 AI 编程任务。三端都依赖服务端重新检查授权，客户端按钮是否显示不能作为权限依据。[ref: cmd/desktop/settings_web.go:122] [ref: web/src/runtime.ts:1] [ref: android/README.md:3] [ref: android/app/src/main/java/com/cloudgeek/spool/android/MainActivity.java:4092] [ref: internal/workspace/server.go:756]

需保留的平台差异：Web/PWA 的后台推送依赖浏览器支持与用户许可；Android 已实现工作区会话提示和手机共享常驻通知，不能据此承诺与 Web Push 等价的离线到达能力。管理账号和项目的本机入口也不能等同于 Android 的服务器连接设置。[ref: web/src/web-push.ts:14] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeSessionNotifications.java:9] [ref: android/app/src/main/java/com/cloudgeek/spool/android/AdbShareService.java:28] [ref: android/README.md:98]

Wiki 六项操作在共享界面和 Android 原生界面中使用同一命令语义，修订、询问和评估均须填写内容，复用会话授权及主机执行环境。三端都有书本图标与只读阅读、源码依据、历史和比较入口；Desktop 使用独立桌面窗口，Web/PWA 使用浏览器窗口且提供弹窗受阻后的链接，Android 使用原生全屏阅读窗口。不能把随应用发布的插件入口解释为可安装第三方插件。[ref: web/src/slash-commands.ts:71] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeWikiCommands.java:11] [ref: cmd/desktop/project_plugins.go:65] [ref: web/src/project-plugins.tsx:73] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeProjectPlugins.java:9]

阅读器目前固定读取项目内 `docs/business-wiki/`，生成任务允许其他独立目录；自定义目录尚不能直接在阅读器选择。历史文档的源码按钮读取当前项目文件，不还原旧提交，界面会提示可能与文档基线不同。选中快照还受到文件数、单文件与总响应预算限制，详见 [风险手册](impact-and-risks.md)。[ref: internal/wiki/reader.go:21] [ref: skills/business-wiki/SKILL.md:51] [ref: internal/workspace/project_plugins.go:41] [ref: web/src/wiki/reader.tsx:903]
