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

## 三端口径

Desktop/Web 使用共享会话规则，Android 独立实现发送、审批、队列与停止入口，仍由同一服务端判断资格。此处对齐的是业务语义，不能由共用服务端推断三端每种原生命令的展示完全一致。[ref: web/src/api.ts:32] [ref: android/app/src/main/java/com/cloudgeek/spool/android/MainActivity.java:4089] [ref: android/app/src/main/java/com/cloudgeek/spool/android/MainActivity.java:4520] [ref: android/app/src/main/java/com/cloudgeek/spool/android/MainActivity.java:4811]
