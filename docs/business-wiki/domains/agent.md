# AI 会话与执行

## 业务目标

让获授权成员在项目上下文中发起、继续和干预 AI 编程工作，并看清当前执行、历史与人工决策。[ref: internal/workspace/server.go:460] [ref: internal/workspace/server.go:813]

## 功能能力清单

| 功能名称 | 触发方式 | 适用角色 | 业务目的 | 涉及核心数据 | 关联流程文档 |
| --- | --- | --- | --- | --- | --- |
| 新建会话、选择工具、模型与思考级别 | 用户操作 | 可创建会话的成员 | 选择任务执行能力 [ref: internal/workspace/server.go:460] [ref: internal/workspace/server.go:938] | 会话、工具与模型目录 | [会话执行](../flows/chat-turn.md) |
| 发送文字、附件与截图材料，查看实时结果及工具详情 | 用户发送或查看 | 会话操作者；查看者须具备会话访问权 | 提供工作材料并跟踪执行 [ref: internal/workspace/server.go:707] [ref: internal/workspace/server.go:837] | 会话、回合、附件、工具活动 | [会话执行](../flows/chat-turn.md) |
| 排队、调整待发顺序、编辑、删除或插入当前执行 | 用户操作 | 会话操作者 | 在忙碌会话中安排下一步或补充指令 [ref: internal/workspace/message_queue.go:444] [ref: internal/workspace/message_queue.go:486] | 回合、待发消息 | [会话执行](../flows/chat-turn.md) |
| 停止与继续 | 用户操作 | 会话操作者 | 结束当前回合，保留部分结果后继续工作 [ref: internal/workspace/turn_control.go:44] | 会话、回合、操作记录 | [会话执行](../flows/chat-turn.md) |
| 权限模式、执行审批与交互问题 | 用户设置或 AI 请求 | 会话操作者 | 决定允许的动作并补齐人工输入 [ref: internal/workspace/composer_api.go:246] | 项目权限偏好、审批、操作记录 | [审批与提问](../flows/approval-and-questions.md) |
| 历史分页、本机原生会话发现 | 用户查看、后台发现 | 获授权成员 | 接续已有工作并按需读取历史 [ref: internal/workspace/server.go:715] [ref: internal/workspace/preferences.go:118] | 原生会话、项目、历史窗口 | [会话执行](../flows/chat-turn.md) |
| 改名、分叉、切换 AI 工具、归档与删除 | 用户操作 | 会话操作者；分叉还须能创建会话 | 维护会话生命周期与独立工作分支 [ref: internal/workspace/server.go:760] | 会话、原生历史、导航 | [会话执行](../flows/chat-turn.md) |
| 工具原生命令与目标管理 | 用户命令 | 会话操作者 | 使用当前工具支持的会话命令和目标 [ref: internal/workspace/server.go:825] [ref: internal/workspace/goal_command.go:31] | 原生会话、目标 | [会话执行](../flows/chat-turn.md) |
| 创建、更新、重新生成、询问 Wiki 与评估变更 | 用户选择 Wiki 二级菜单并发送 | 会话操作者 | 将当前项目知识沉淀为可查询、可比较的文档与图谱 [ref: internal/builtinskills/wiki.go:24] | 项目、会话、Wiki 产物、Wiki 版本 | [Wiki 维护与版本查询](../flows/wiki-lifecycle.md) |

## 核心业务规则与限制

- 执行主机必须安装并登录所选工具；工具还须在 Spool 中启用。模型和思考级别会按当前可用目录校验，工具能力并不完全相同。[ref: README.md:12] [ref: internal/workspace/server.go:858] [ref: internal/workspace/server.go:938]
- 一个会话同时只运行一个回合；待发队列至多 20 条且仅在当前主机进程内保留。成功结束后自动取下一条；失败或停止后留下队列供用户处理。[ref: internal/workspace/store.go:349] [ref: internal/workspace/message_queue.go:17] [ref: internal/workspace/message_queue.go:32] [ref: internal/workspace/server.go:1041]
- 忙碌时插入指令依赖工具当前是否能接收；工具报告没有可插入回合时，会尝试放到待发队列前端；其他错误直接反馈。原生命令须等待当前回复结束。[ref: internal/workspace/message_queue.go:444]
- 消息文字上限为 128 KiB；聊天附件至多六个，单个非空且不超过 4 MiB，文件总量上限为 16 MiB。图片还须可解析且不超过 2500 万像素。[ref: internal/model/validation.go:10] [ref: internal/workspace/attachments.go:26] [ref: internal/workspace/composer_api.go:52] [ref: internal/workspace/attachments.go:42]
- 权限选择按项目与 AI 工具分别保存，不修改工具自己的配置；可选模式须由实际能力目录确认。Codex 与 Claude Code 的默认模式不同。[ref: internal/workspace/permission_preferences.go:10] [ref: internal/model/permissions.go:26] [ref: internal/model/permissions.go:49]
- 批准操作必须绑定当前回合和当前待处理请求；先成功保存操作者记录，再把决定交给 AI。重复、过期或旧回合的决定会被拒绝。[ref: internal/workspace/composer_api.go:306]
- 已开始的会话切换到另一种 AI 工具会创建独立会话；两边后续上下文互不影响。自动化任务会话不允许这种转换。[ref: internal/workspace/server.go:906] [ref: internal/workspace/session_conversion.go:16] [ref: internal/workspace/session_conversion.go:48]
- 归档、删除须等待运行结束并清空待发消息；归档需要已有原生会话。归档由 AI 工具的原生目录反映，不能把它当作一种执行结束状态。[ref: internal/workspace/session_archive.go:27] [ref: internal/workspace/session_archive.go:64] [ref: internal/workspace/session_delete.go:27]
- 主机服务重启后遗留的运行中会话会标记为中断，不自动宣告执行成功。[ref: internal/workspace/store.go:852]
- Wiki 菜单选择只填入草稿；询问须填写问题，评估须填写变更描述。发送时仍受普通会话控制权、工具可用性、材料限制和忙碌保护约束；命令入口本身不授予额外的文件或执行权限。[ref: web/src/slash-commands.ts:70] [ref: web/src/main.tsx:2003] [ref: android/app/src/main/java/com/cloudgeek/spool/android/MainActivity.java:4610] [ref: internal/workspace/server.go:754] [ref: internal/workspace/message_queue.go:444]
- 只有显式 Wiki 请求才追加内置说明和版本约定；普通后续消息不再次追加。说明可能仍保留在 AI 工具原生会话历史中，界面会隐藏应用上下文；不能承诺从工具历史物理删除。该入口不安装 skill 或修改 AI 工具配置。[ref: internal/agent/process.go:258] [ref: internal/builtinskills/wiki.go:16] [ref: internal/builtinskills/wiki.go:52] [ref: internal/agent/user_text.go:170]
- 创建/更新/重新生成按约定先保护旧产物、校验再发布版本；询问和评估默认只读，历史查询不产生新版本。这些文档操作由 AI 依照说明执行，当前入口没有独立实施快照验收，不能仅凭回合完成就确认 Wiki 成功发布。[ref: internal/builtinskills/wiki.go:26] [ref: internal/builtinskills/wiki.go:35] [ref: skills/business-wiki/references/version-history.md:60]

## 分析覆盖与未知项

会话授权、排队、停止、审批和五项 Wiki 命令入口已复核。工具原生命令的内部副作用依赖第三方工具，未逐条拆解；Wiki 已核实的是任务说明和资源注入，执行工具是否严格完成每次锁定、校验和发布还须检查实际产物及运行记录。图谱分别将这两项能力标为 `partial`。[ref: internal/workspace/server.go:825] [ref: internal/builtinskills/wiki.go:52]

## 三端口径

Desktop/Web 使用共享会话规则，Android 独立实现发送、审批、队列与停止入口，仍由同一服务端判断资格。此处对齐的是业务语义，不能由共用服务端推断三端每种原生命令的展示完全一致。[ref: web/src/api.ts:32] [ref: android/app/src/main/java/com/cloudgeek/spool/android/MainActivity.java:4089] [ref: android/app/src/main/java/com/cloudgeek/spool/android/MainActivity.java:4524] [ref: android/app/src/main/java/com/cloudgeek/spool/android/MainActivity.java:4820]

Wiki 入口已分别核对共享界面与 Android 原生实现：均有五个二级操作、返回上级及参数校验，Wiki 不进入 AI 工具的 Skills 列表。阅读产物目前使用项目文件或让 AI 读取，独立 Wiki 阅读器仍待实现。[ref: web/src/slash-commands.ts:29] [ref: web/src/main.tsx:3238] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeWikiCommands.java:11] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeComposerCommands.java:176]
