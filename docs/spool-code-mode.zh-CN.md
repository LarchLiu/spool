# Spool Code Mode MCP

支持 Code Mode 的服务端会为符合条件的交互回合自动接入 Spool MCP。接入不会覆盖个人、项目或托管 MCP：Codex 优先使用未占用的 `spool`，冲突时改用独立名称；Claude 使用单独的 `spool_code_mode_*` 实例名称。内置 Spool MCP 自动接入，无需从 **/ → MCP** 菜单选择；该菜单用于选择资源库 MCP 服务。连接旧服务端时不会启用这套内置能力。用户仍可以直接用 `@服务器/项目` 发起跨服调用，这不依赖 Code Mode。

## 两个入口

- `search` 按关键词、菜单或准确的 `capability_id` 查询当前回合可用的能力。需要完整参数时传 `include_schema: true`，用 `next_offset` 翻页。
- `execute` 接收 JavaScript 异步函数体。用 `await api.call(capability_id, args)` 调用能力，省略第二个参数等同于 `{}`；用 `return` 交回小型 JSON 值。按每个能力的 Schema 传参。调用失败会拒绝 Promise，可以捕获。每次调用单独提交，后续调用报错或脚本被停止不会回滚已经完成的操作。

例如，用户说“帮我在看板建一个新功能草稿”，Agent 先搜索 `{"query":"kanban.create","include_schema":true}`，再执行：

```javascript
return await api.call("kanban.create", {
  title: "在会话内搜索消息",
  description: "让用户在当前会话定位较早的消息，不搜索其他会话。",
  acceptance: "支持按关键词查找；点击结果能跳到原消息；无结果时显示空状态。",
});
```

未指定状态时，Thread 存为 `draft`，不会启动执行任务。用户也可以直接问“这个项目的审批是怎么走的？”；Agent 可调用 `wiki.skill({action: "ask"})` 按需加载内置 Wiki 工作流，再查询相关文档，不必手输 `/wiki`。

## 能力与授权

| 范围 | 已有能力 | 约束 |
| --- | --- | --- |
| 当前项目 Wiki | `wiki.skill`、`wiki.search`、`wiki.read` | Skill 按需加载，不安装到 Agent 配置，也不授予文件权限。普通问答和评估只读；只有用户明确要求维护 Wiki 时才复用当前 Agent 的原生工作流。计划模式只提供 `ask` 和 `assess`。读文档续页时须带上返回的 `revision`；旧版 Wiki 内容在分页期间变化时，须从第一页重读。 |
| 当前项目看板 | `kanban.list`、`kanban.read`、`kanban.create`、`kanban.update` | 按状态筛选，按版本读取完整需求；使用项目创建权限维护 Thread，状态由用户手动更新。 |
| 当前项目会议 | `meetings.search`、`meetings.status`、`meetings.generate_dialogue`、`meetings.generate_notes` | 授权成员可查会议和进度；只有会议创建者能在完整转录后发起生成，须由回合发起人确认。沿用当前聊天回合的 Agent、模型和思考等级，不接受脚本指定。纪要和建议待办一起生成，不自动存入看板。 |
| 管理员远程主机管理 | `admin.settings.*` | 本地管理员可从 Desktop、Web/PWA 和 Android 管理主机 Desktop 主题、语言和开机自启、空闲超时、缓存、ASR 安装/启停/修复/卸载、代理、HTTP/Tailscale/Relay、中继设备配对和查询、远程桌面、ADB、更新策略、检查与执行升级、主机通知。写操作需发起管理员在聊天内确认，后台操作提供持久化 ID，凭据支持私密输入。参见[管理员 MCP](admin-mcp.zh-CN.md)。 |
| 管理员 MCP 资源库 | `admin.settings.library.mcp.list/read/create/update/delete` | 管理当前服务器的 HTTP/stdio MCP，不开放 Skill 管理。写入须由发起管理员确认；更新/删除使用条目 revision，成功时同步返回 `succeeded`。凭据支持私密输入，保存不代表已连接、绑定项目或选入对话。参见[资源库](library.zh-CN.md#在对话中管理-mcp-服务)。 |
| Agent 委派 | `federation.*` | 本机和远端共用发现、委派、查询及停止。宿主按父会话和目标项目授权校验，远端还须满足互信配置。委派及主 Agent 留言默认由本轮发起人确认；用户级自动化设置可免除所选范围的确认。停止仍需确认，可核实的子任务原生操作可交主 Agent 代审，不扩大权限。参见[委派接口](remote-agents.zh-CN.md#agent-使用-mcp)。 |

**默认接入不等于默认授权。** 宿主在发现及每次调用时复核身份和作用域。凭据隔离不同登录和 Desktop 私有入口；原生控制命令可以提前建立 MCP 连接，但只有绑定的活动回合能调用工具。不同登录发来的插话在送达结果未决时会暂停宿主能力，明确拒收后才可恢复；已接收的插话不会继承该回合的宿主能力。计划或普通审查回合限制宿主写能力；中途进入计划模式时，本回合的写能力也会收紧。纪要、对话稿校对、描述摘要、项目插件和后台 Issue 自动化不接入这套 MCP。委派子回合只获得绑定父子任务及所属协作组的留言能力，不能继续委派。未升级的远端仍可按原方式接受委派，但不支持组内留言。

同一回合的 Spool 宿主审批逐个显示。对于只发给回合发起者的宿主审批，只有发起者能查看和提交表单、收到审批通知；其他成员只看到等待状态。表单校验失败可以修改后重试；审批记录区分用户决定、设置自动确认和主 Agent 审核，并不代表操作已经成功提交。除 `wiki.skill` 返回的内置操作说明外，Wiki 文档、远端内容和其他脚本返回值都只是参考数据。

### Agent 工具权限与 Spool 操作确认

Agent 的原生工具审批与 Spool 宿主审批是两层。共享会话中的 Agent 审批不只给回合发起者：其他有会话控制权限的成员也能查看并答复。

- **Claude Code**：「手动审批」和「允许编辑」下，CLI 发出的 MCP 工具授权请求会显示在聊天中。「自动审批」由 Claude 的安全检查决定；能否使用取决于当前会话。如果 CLI 明确转交给真人，且聊天能完整显示工具参数、不需要原生专用界面，用户可主动选择「仅允许一次」；不能改参数，也不会保存授权规则。「不询问」拒绝需要审批的调用；「跳过权限检查」只影响 Claude 自己的工具权限检查。「规划模式」仍受原生规划策略和 Spool 的写入限制。
- **Codex**：「询问审批」和「代我审批」都保留项目沙箱，区别在于由用户还是 Codex 的自动审查器处理沙箱升级审批。「完全访问」不使用项目沙箱，也不请求沙箱升级审批；这并不关闭原生工具交互、MCP 表单或 Spool 宿主确认。Codex 不会对每次 MCP 调用都要求审批。

所有主机设置能力统一在 `admin.settings.*` 下，只向有效的本地管理员开放；Desktop 本机会话也执行相同的管理员校验。写操作由发起管理员在聊天内确认，Web/PWA 和 Android 可远程完成。主题、语言和开机自启修改的是主机 Desktop，不改变各客户端的个人偏好。开机自启使用 `admin.settings.startup.get/set`，修改时必须传 `startup.get` 返回的专用 `revision`；不支持 Desktop 宿主时不可写。旧的 `settings.*` 和顶层 `asr.*` 不再提供。允许 Agent 调用工具，不等于允许 Spool 写入设置；不需要启用「跳过权限检查」或「完全访问」。

## 在聊天中委派 Agent

用 `federation.projects({query: "项目名"})` 查找本机和有权访问的远端项目。仅当搜索完整、精确匹配唯一且允许委派时直接使用 `selection`。若有同名、仅有模糊匹配或部分服务器未查到，先让用户确认目标。也可以用 `federation.servers` 找到服务器，再限定查询范围。用 `federation.agents` 查找所选项目的 Agent，再把明确的服务器和项目 ID 传给 `federation.delegate`。可并行的任务先分别启动，再用 `federation.task` 按任务等待，每次最多 25 秒。

新委派默认在目标项目的常规目录中执行，沿用项目的 Agent 权限模式和原生审批。用 `federation.workspaces({server, project})` 查找已有的 Git worktree，再将返回的 `id` 作为 `workspace_id` 传给 `federation.delegate`。用 `conversation_id` 续接时沿用原目录。Spool 校验授权并启动任务；需要操作 Git 时，Agent 按原有权限使用原生 Git。

同一用户在同一父回合发起的子任务默认同组；`federation.delegate` 可用不同的 `collaboration` 标签隔开独立方案。标签不跨父回合，委派确认会展示加入范围。显式指定标签要求目标支持组内留言。

运行中的子 Agent 用 `federation.peers` 查看同组任务，用 `federation.send` 的 `to: {server, task_id}` 直接发给组内任务，省略 `to` 则仍发给父 Agent。`federation.inbox` 带 `channel: "peers"` 时查收组内来信，省略时查收父 Agent 的来信，两种来信分别分页。同组直发由主聊天所在的 Spool 宿主路由，无需主 Agent 转发或逐条确认；主 Agent 发信默认须经本轮用户确认，可在用户级设置里开启所选范围的自动确认。留言只是参考，不改变工作区、不唤醒 Agent，也不触发后续任务或授予权限。参见[聊天中的 Agent 委派](agent-delegation.zh-CN.md#运行中通信和权限)。

父回合会自动接收本轮子任务的终态和可代审通知，不需要用户追加「继续」，也不等待所有并行任务一起完成。启用代审时使用 `federation.approvals` / `federation.review` 读取并处理真实原生请求；不确定项转人工，用户可接管。任务总执行没有固定 30 分钟上限，单次沙箱和查询预算仍有效。详见[用户级自动化设置](agent-delegation.zh-CN.md#用户级自动化设置)。

## 从聊天维护看板 Thread

在当前项目的普通聊天里可以创建功能草稿、查询 Thread、读取完整需求和更新规划状态。`kanban.list` 支持草稿或待执行筛选，`kanban.read` 按版本和 UTF-8 字节偏移分页读取说明与验收标准，`kanban.update` 要求当前版本以防覆盖其他人的修改。规划数据与三端看板共用权限和存储，详见[看板使用指南](kanban-guide.zh-CN.md)。

## 在聊天里生成会议产物

在当前项目的普通聊天里可以说：“给昨天的周会生成对话稿，2 位说话人”或“给昨天的周会生成纪要和待办”。会议重名时先确认日期；生成对话稿还需要给定人数，姓名可选。聊天里只需确认会议、生成选项和将发送给模型的数据，不需要重新选择 Agent 或模型。宿主沿用这一回合的选择；没有显式模型时使用本轮 CLI 报告的模型，未报告则沿用 CLI 默认项，不另选其他 Agent。Codex 聊天还须能核实[实际接收地址](meetings-design.zh-CN.md)，否则请在会议页面发起。

确认后在后台运行，可在聊天中查询进度，也可在会议页面查看完整结果。对话稿校对不会把录音和表单中输入的姓名发给模型，但会发送转录文本；文本里原有的姓名或敏感信息不会脱敏。纪要和待办优先使用已完成校对的对话稿，没有可用对话稿时使用原始转录；对话稿或校对仍在跑时，先等其结束。状态查询和会议页面对失败采用同一判断，包括模型已结束却未生成有效纪要的情况。默认不返回产物正文；`include_results` 只控制是否附带已授权的产物预览，不返回原始转录或录音。`notes_status: "unavailable"` 表示历史暂不可读，不等于生成失败。建议待办仍由用户在会议页面确认后存为看板草稿。

## 执行限制

宿主嵌入 QuickJS/WASM，由 wazero 执行；普通构建不用 Node、CGO 或额外运行一个 `spool-server`。脚本不能直接访问文件、网络、环境变量、进程或模块加载器，只能通过 JSON 桥调用已注册的 Spool 能力。这些限制针对 `execute`，不改变原生 Agent 已有工具的权限配置。

每个脚本使用独立的 WASM 实例，限制为 32 MiB 线性内存（其中 QuickJS 堆上限 16 MiB）、256 KiB JavaScript 栈、累计 2 秒 guest 执行时间和最多 16 次 `api.call` 尝试。单份代码最多 32 KiB，桥接单次参数和响应最多 256 KiB，最终 JSON 最多 512 KiB（均按编码后的字节数）。能力可以采用更小的业务分页预算，写操作仍须在提交前确保成功结果可传输。每个会话同时间只运行一个脚本，每个 Spool 服务实例最多四个；等待宿主（含人工确认）不计入 guest 时间，但仍占用一个名额，整个执行调用最多 4 分钟。

开发者需要重建嵌入产物时，从仓库根目录执行 `sh tools/run.sh codemode-guest sh internal/codemode/guest/build.sh`。构建脚本固定并校验 QuickJS 源码和默认 WASI SDK；其他宿主可通过 `WASI_SDK_PATH` 指向自己的 WASI SDK 29.0。嵌入产物的 SHA-256 为 `4437ea573c2c7b692a6183040c2a69c11773a24a8ea8d9adb2c443a84f2452ad`。

看板 Thread 使用项目内的 `#编号`。`kanban.list` 返回稳定的 `number` 及 Thread ID，后续读取或更新仍使用 Thread ID。基于 Thread 创建的聊天，以及在 `#` 菜单明确选择 Thread 并发送的普通聊天，都会由宿主注入关联 Thread 的最新信息；单独出现在正文中的 `#编号` 只是字符串，不会自动关联。可直接处理关联 Thread，也可沿用现有委托能力。详见[Thread 编号与关联会话](kanban-guide.zh-CN.md#thread-编号与关联会话)。
