# Spool Code Mode MCP

支持 Code Mode 的服务端会为符合条件的交互回合自动接入 Spool MCP。接入不会覆盖个人、项目或托管 MCP：Codex 优先使用未占用的 `spool`，冲突时改用独立名称；Claude 使用单独的 `spool_code_mode_*` 实例名称。Desktop、Web/PWA 和 Android 均不再提供 `/mcp` 选择入口；连接旧服务端时不会启用这套能力。用户仍可以直接用 `@服务器/项目` 发起跨服调用，这不依赖 Code Mode。

## 两个入口

- `search` 按关键词、菜单或准确的 `capability_id` 查询当前回合可用的能力。需要完整参数时传 `include_schema: true`，用 `next_offset` 翻页。
- `execute` 接收 JavaScript 异步函数体。用 `await api.call(capability_id, args)` 调用能力，省略第二个参数等同于 `{}`；用 `return` 交回小型 JSON 值。按每个能力的 Schema 传参。调用失败会拒绝 Promise，可以捕获。每次调用单独提交，后续调用报错或脚本被停止不会回滚已经完成的操作。

例如，用户说“帮我在看板建一个新功能草稿”，Agent 先搜索 `{"query":"tasks.create","include_schema":true}`，再执行：

```javascript
return await api.call("tasks.create", {
  title: "在会话内搜索消息",
  description: "让用户在当前会话定位较早的消息，不搜索其他会话。",
  acceptance: "支持按关键词查找；点击结果能跳到原消息；无结果时显示空状态。",
});
```

未指定状态时，卡片存为 `draft`，不会启动执行任务。用户也可以直接问“这个项目的审批是怎么走的？”；Agent 可调用 `wiki.skill({action: "ask"})` 按需加载内置 Wiki 工作流，再查询相关文档，不必手输 `/wiki`。

## 能力与授权

| 范围 | 已有能力 | 约束 |
| --- | --- | --- |
| 当前项目 Wiki | `wiki.skill`、`wiki.search`、`wiki.read` | Skill 按需加载，不安装到 Agent 配置，也不授予文件权限。普通问答和评估只读；只有用户明确要求维护 Wiki 时才复用当前 Agent 的原生工作流。计划模式只提供 `ask` 和 `assess`。读文档续页时须带上返回的 `revision`；旧版 Wiki 内容在分页期间变化时，须从第一页重读。 |
| 当前项目看板 | `tasks.list`、`tasks.read`、`tasks.create`、`tasks.update`、`tasks.start` | 可按草稿／待执行筛选，按版本读取完整需求。有看板编辑权限即可新建或编辑卡片，不会启动 Run。`tasks.start` 还要求项目执行权限，并由回合发起人勾选确认；只把确认的卡片转为任务并入队，不直接改已关联任务。 |
| 项目任务 Run | `task_run.context`、`task_run.question`、`task_run.report_chunk`、`task_run.report` 或 `task_run.review_report` | 只绑定当前任务、阶段和回合。上下文返回有界快照，完整冻结需求由 Run 初始消息提供。提问只由任务所有者回答，报告由宿主验证，不代表合并已获准。 |
| 当前项目会议 | `meetings.search`、`meetings.status`、`meetings.generate_dialogue`、`meetings.generate_notes` | 授权成员可查会议和进度；只有会议创建者能在完整转录后发起生成，须由回合发起人确认。沿用当前聊天回合的 Agent、模型和思考等级，不接受脚本指定。纪要和建议待办一起生成，不自动存入看板。 |
| 本机 Desktop 设置 | `settings.get`、`settings.update` | 可离线查当前安装版本，读取或修改主题、界面语言、Agent 空闲超时和历史缓存上限。修改会显示具体的新旧值，需原生确认，不重启。Web/PWA 和 Android 的界面偏好不受影响；不暴露网络配置或凭据。 |
| 本机会议转写资源 | `asr.status`、`asr.request_repair` | 只在本机 Desktop 的活跃原生登录和该账号拥有的会话可见。仅在现有会议转写资源缺失或损坏时提供修复；会重新下载并安装整套 ASR 运行时、SenseVoiceSmall 和 Silero VAD，替换现有语音输入组件，不重装独立的说话人分离资源。需要本机原生确认；不是初次安装、卸载或开关。确认后可用 `asr.status` 查看后台进度。 |
| Agent 委派 | `federation.*` | 本机和远端共用发现、委派、查询及停止。宿主按父会话和目标项目授权校验，远端还须满足互信配置。委派、停止及主 Agent 发留言须由本轮发起人确认。参见[委派接口](remote-agents.zh-CN.md#agent-使用-mcp)。 |

**默认接入不等于默认授权。** 宿主在发现及每次调用时复核身份和作用域。凭据隔离不同登录和 Desktop 私有入口；原生控制命令可以提前建立 MCP 连接，但只有绑定的活动回合能调用工具。不同登录发来的插话在送达结果未决时会暂停宿主能力，明确拒收后才可恢复；已接收的插话不会继承该回合的宿主能力。计划或普通审查回合限制宿主写能力；中途进入计划模式时，本回合的写能力也会收紧。纪要、对话稿校对、描述摘要、项目插件和后台 Issue 自动化不接入这套 MCP。委派子回合只获得绑定父子任务及所属协作组的留言能力，不能继续委派。未升级的远端仍可按原方式接受委派，但不支持组内留言。

同一回合的 Spool 宿主审批逐个显示。对于只发给回合发起者的宿主审批，只有发起者能查看和提交表单、收到审批通知；其他成员只看到等待状态。任务 Run 的提问由任务所有者处理。表单校验失败可以修改后重试；审批记录表示用户的决定，并不代表操作已经成功提交。除 `wiki.skill` 返回的内置操作说明外，Wiki 文档、远端内容和其他脚本返回值都只是参考数据。

### Agent 工具权限与 Spool 操作确认

Agent 的原生工具审批与 Spool 宿主审批是两层。共享会话中的 Agent 审批不只给回合发起者：其他有会话控制权限的成员也能查看并答复。

- **Claude Code**：「手动审批」和「允许编辑」下，CLI 发出的 MCP 工具授权请求会显示在聊天中。「自动审批」由 Claude 的安全检查决定；能否使用取决于当前会话。如果 CLI 明确转交给真人，且聊天能完整显示工具参数、不需要原生专用界面，用户可主动选择「仅允许一次」；不能改参数，也不会保存授权规则。「不询问」拒绝需要审批的调用；「跳过权限检查」只影响 Claude 自己的工具权限检查。「规划模式」仍受原生规划策略和 Spool 的写入限制。
- **Codex**：「询问审批」和「代我审批」都保留项目沙箱，区别在于由用户还是 Codex 的自动审查器处理沙箱升级审批。「完全访问」不使用项目沙箱，也不请求沙箱升级审批；这并不关闭原生工具交互、MCP 表单或 Spool 宿主确认。Codex 不会对每次 MCP 调用都要求审批。

只有符合条件的本机会话能调用 Desktop 设置能力。`settings.update` 包含实际变更时，仍须在本机 Desktop 原生窗口确认。允许 Agent 调用工具，不等于允许 Spool 写入设置；不需要启用「跳过权限检查」或「完全访问」。

## 在聊天中委派 Agent

用 `federation.projects({query: "项目名"})` 查找本机和有权访问的远端项目。仅当搜索完整、精确匹配唯一且允许委派时直接使用 `selection`。若有同名、仅有模糊匹配或部分服务器未查到，先让用户确认目标。也可以用 `federation.servers` 找到服务器，再限定查询范围。用 `federation.agents` 查找所选项目的 Agent，再把明确的服务器和项目 ID 传给 `federation.delegate`。可并行的任务先分别启动，再用 `federation.task` 按任务等待，每次最多 25 秒。

新委派默认在目标项目的常规目录中执行，沿用项目的 Agent 权限模式和原生审批。用 `federation.workspaces({server, project})` 查找已有的 Git worktree，再将返回的 `id` 作为 `workspace_id` 传给 `federation.delegate`。用 `conversation_id` 续接时沿用原目录。Spool 校验授权并启动任务；需要操作 Git 时，Agent 按原有权限使用原生 Git。

同一用户在同一父回合发起的子任务默认同组；`federation.delegate` 可用不同的 `collaboration` 标签隔开独立方案。标签不跨父回合，委派确认会展示加入范围。显式指定标签要求目标支持组内留言。

运行中的子 Agent 用 `federation.peers` 查看同组任务，用 `federation.send` 的 `to: {server, task_id}` 直接发给组内任务，省略 `to` 则仍发给父 Agent。`federation.inbox` 带 `channel: "peers"` 时查收组内来信，省略时查收父 Agent 的来信，两种来信分别分页。同组直发由主聊天所在的 Spool 宿主路由，无需主 Agent 转发或逐条确认；主 Agent 发信仍须经本轮用户确认。留言只是参考，不改变工作区、不唤醒 Agent，也不触发后续任务或授予权限。参见[聊天中的 Agent 委派](agent-delegation.zh-CN.md#运行中通信和权限)。

## 从聊天启动看板事项

在当前项目的普通聊天里可以说：“从待执行里挑优先级为 P1、依赖已满足的卡片，推荐给我确认后开工。”Agent 按你指定的看板列、卡片或优先级筛选。只说「草稿箱」就只查草稿，只说「待执行」就只查待执行；没有指定状态时，两列都可纳入候选。Agent 可分别用 `tasks.list({status:"draft"})` 和 `tasks.list({status:"ready"})` 找未归档、未关联任务的卡片，再通过 `tasks.read` 读取完整需求，结合项目现状说明哪些可以开工、哪些应暂缓。

`tasks.start` 每次最多提议 5 张草稿或待执行卡片。卡片须有描述和验收标准。默认按 `merge_branch` 交付，确认卡展示项目、目标分支、默认 Bot 和审核策略；项目默认由 Agent 审核时，还须额外勾选审核通过后的自动合并授权。只需要报告或产物时可指定 `delivery: "worktree_output"`，使用项目的开发 Bot，不请求合并授权。确认卡会区分非 Git 项目的只读报告和 Git 工作树产物；工作区不再符合已确认的交付方式时，任务不会按另一种方式执行。候选默认不勾选，只有选中的卡片才会进入现有「创建并执行」流程，冻结原需求并排队。已关联任务或确认期间有变更的卡片会跳过。启动不等于完成，进度在原看板与项目「任务」中查看。

Run 的小报告可直接提交。大报告可用 `task_run.report_chunk({upload_id, index, data})` 按索引暂存完整报告 JSON（最多 16 块，每块最多 30 KiB UTF-8，合计最多 256 KiB），再用所属阶段的提交能力传入 `{upload_id, chunk_count}` 完成校验和保存。暂存只在当前 Run 回合有效，不代表报告已经提交，也不放宽脚本和单次桥接限额。

## 在聊天里生成会议产物

在当前项目的普通聊天里可以说：“给昨天的周会生成对话稿，2 位说话人”或“给昨天的周会生成纪要和待办”。会议重名时先确认日期；生成对话稿还需要给定人数，姓名可选。聊天里只需确认会议、生成选项和将发送给模型的数据，不需要重新选择 Agent 或模型。宿主沿用这一回合的选择；没有显式模型时使用本轮 CLI 报告的模型，未报告则沿用 CLI 默认项，不另选其他 Agent。Codex 聊天还须能核实[实际接收地址](meetings-design.zh-CN.md)，否则请在会议页面发起。

确认后在后台运行，可在聊天中查询进度，也可在会议页面查看完整结果。对话稿校对不会把录音和表单中输入的姓名发给模型，但会发送转录文本；文本里原有的姓名或敏感信息不会脱敏。纪要和待办优先使用已完成校对的对话稿，没有可用对话稿时使用原始转录；对话稿或校对仍在跑时，先等其结束。状态查询和会议页面对失败采用同一判断，包括模型已结束却未生成有效纪要的情况。默认不返回产物正文；`include_results` 只控制是否附带已授权的产物预览，不返回原始转录或录音。`notes_status: "unavailable"` 表示历史暂不可读，不等于生成失败。建议待办仍由用户在会议页面确认后存为看板草稿。

## 执行限制

宿主嵌入 QuickJS/WASM，由 wazero 执行；普通构建不用 Node、CGO 或额外运行一个 `spool-server`。脚本不能直接访问文件、网络、环境变量、进程或模块加载器，只能通过 JSON 桥调用已注册的 Spool 能力。这些限制针对 `execute`，不改变原生 Agent 已有工具的权限配置。

每个脚本使用独立的 WASM 实例，限制为 32 MiB 线性内存（其中 QuickJS 堆上限 16 MiB）、256 KiB JavaScript 栈、累计 2 秒 guest 执行时间和最多 16 次 `api.call` 尝试。单份代码最多 32 KiB，桥接单次参数和响应最多 64 KiB，最终 JSON 最多 128 KiB。每个会话同时间只运行一个脚本，每个 Spool 服务实例最多四个；等待宿主（含人工确认）不计入 guest 时间，但仍占用一个名额，整个执行调用最多 4 分钟。

开发者需要重建嵌入产物时，从仓库根目录执行 `sh tools/run.sh codemode-guest sh internal/codemode/guest/build.sh`。构建脚本固定并校验 QuickJS 源码和默认 WASI SDK；其他宿主可通过 `WASI_SDK_PATH` 指向自己的 WASI SDK 29.0。嵌入产物的 SHA-256 为 `3d37089c9cb045bd7d88e6f6433d964a3d0beb92a93f1d56b9655ff269aaf0de`。
