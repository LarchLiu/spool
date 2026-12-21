# 跨服务器 Agent 调用

用户可以用 `@服务器/项目` 直接调用互信服务器上的 Agent。主聊天的 Agent 也可以通过内置 MCP，统一委派给有权限的本机或远端项目。远端委派沿用 `@` 的远端任务与权限检查；MCP 提供的本机目标不加入 `@` 菜单或现有 HTTP 远端目录。[聊天中的 Agent 委派](agent-delegation.zh-CN.md)介绍用法。

## 配置与目标发现

先按照[服务器互信指南](server-federation-design.zh-CN.md)配置 A → B 的信任方向，在 A 放行所需用户，在 B 开启接收并设置首次加入的默认项目。双方需要可用的控制线路：A 向 B 提交请求，B 回连 A 核验一次性凭据。HTTPS、Tailscale 和 Relay 均复用既有签名控制通道。

A 查询的是**当前登录用户在 B 有权访问的项目**，包含项目名称、说明和能否创建会话。首次访问按 B 的配置建立外部账号及默认项目成员关系；之后以 B 当前的成员权限为准。不会获取 B 的完整用户目录、项目成员表或项目文件路径。

选择项目后可以发现 B 的 Agent 安装状态、版本、说明、模型 ID、提供方说明、维护的模型说明、默认模型和推理强度。说明在 B 的[项目与 Agent 设置](descriptions.zh-CN.md)中维护。提交任务时再次验证模型、推理强度及项目权限。

DeepSeek Harness 使用独立能力协商和真实动态配置目录，不套用 Codex／Claude 的静态模型菜单。支持的 Desktop、Web/PWA 和 Android 可选择目标 DSH 的模型与思考配置；旧服务器或未知能力不显示 DSH，也不自动改用其他 Agent。选择已有 worktree 或续接会话后重新读取其配置，草稿绑定服务器、账号、父聊天、项目、会话和依赖。空／默认 `config_options` 省略，目标项目权限默认不能被覆盖。需要子任务消息的 DSH 委派要求目标 MCP bridge 已开启；bridge 默认开启，管理员仍可显式关闭，关闭后不接入子任务消息。普通无消息授权的远端 HTTP 调用不额外依赖该开关。

内置 Antigravity（`acp:antigravity`）使用另一项独立协商 `acp-delegation` 和 `agents-acp` 目录，旧对端或未知能力不会显示此目标。委派读取真实 ACP 动态目录，只接受 model、thought_level 和 speed（以目标返回的 ID 为准）；permission 与 mode 不出现在委派目录中，`model`／`reasoning_effort` 旧字段必须为空。未确认目录时可使用 Agent 默认配置，显式 `config_options` 需来自有效目录。选择已有 worktree 或续接同一父会话的子会话会重新从同一作用域读取目录；空／默认选项省略。首批仅内置 Antigravity 支持委派，其他 ACP profile 仍未开放。ACP 子任务维持同一原生 session、目录、审批和子任务留言范围，不开放父 Agent 代审。

## 用户使用 `@`

在消息输入框中输入 `@`，与 `/` 菜单类似，弹出互信服务器列表。服务器行右侧的 `>` 表示可进入该服务器的项目列表。支持输入筛选、上下键选择、Enter/Tab 确认、左方向键返回和 Escape 关闭。

只读项目保留在列表中并标记“只读”，置灰且不能通过点击或键盘选中。续接已有调用时也会刷新项目权限；权限变为只读后不能继续对话，仍可按现有查看权限读取结果和历史。

选中项目后，输入框显示独立的 `@服务器/项目` 目标标签。它是发送元数据，不属于消息正文。正文中用于选择目标的 `@` 输入片段会被移除，已有任务文字会保留。Agent、模型及推理强度选择器使用目标服务器的目录。

点击正常的发送按钮，将正文直接提交给远端 Agent。这个动作不启动本地 Agent，也不调用 MCP 工具。新建的本地聊天会先保存为调用记录的父会话。这个入口支持文本；未显式选择权限模式时，续接沿用远端会话的当前模式，新建使用目标项目的模式。通过 MCP 委派到远端时使用目标项目的默认模式。

以 `/` 开头的原生命令交给目标 Agent 执行，例如 `/review`、`/goal`、`/goal clear`。命令的支持范围和参数由目标 Agent 决定，结果通过远端任务返回；不支持的命令返回失败。命令不接受独立的 `context` 字段，以免追加的参考资料改变命令参数。续接已有会话时可调整同一 Agent 的模型和推理强度；切换 Agent 需先选择“新建远端会话”。

浏览器 Web 和桌面内嵌 Web 使用同一套流程，无需桌面桥接。三端都在输入框上方提供「Agent 调用」入口，点击后打开最近调用列表，再选择一条进入详情。详情显示 Agent、模型、推理强度、任务状态、任务正文和运行中的最新回复；回复和远端历史使用 Markdown 显示。用户可以停止任务、处理远端审批、续接同一远端会话、分页查看历史，或把**已完成任务的最终回答**作为参考上下文加入本地草稿。“用结果作为上下文”会清除远端发送目标，便于把草稿交给本地 Agent；续接或导入结果后会关闭弹窗并回到输入框。运行、失败、停止或中断的输出不能通过此按钮导入。切换本地会话或账号会关闭记录弹窗，并清空上一个会话的目标选择。

Android 使用原生输入框弹窗提供同样的 `@ → 服务器 > → 项目` 选择，沿用目标服务器的 Agent、模型、推理选项和说明。「Agent 调用」提供相同的任务、Markdown 结果、人工审批、分页历史、停止和续接功能。调用结果只有完成后才能加入本地草稿。进入后台暂停查询，返回前台恢复。切换账号、服务器或聊天会清空目标，过期请求的响应不会恢复旧选择。

## Agent 使用 MCP

新版服务会为符合条件的本地交互回合自动接入内置 MCP。参见 [Spool Code Mode MCP](spool-code-mode.zh-CN.md)。

先用 `search` 查询 `federation` 菜单，再在 `execute` 脚本中调用发现的能力。MCP 的 `federation.servers` 返回本机目标 `local`，也列出当前账号已获准使用且配置了可用出站控制线路的互信目标。仅配置登录跳转的目标不提供控制线路。Tailscale 线路还要求本机节点运行。发现时不探测远端节点是否在线。`federation.calls` 从本地调用记录恢复引用，无需联网。

发起委派默认须由父会话的回合发起者确认，可在当前账号的「委派自动化」设置中免除指定范围的委派或留言确认。请求停止仍须确认。宿主在执行这些操作前复核父会话权限和当前回合的写入权限，并按目标重新检查访问资格。进入计划模式后仍可按权限查询，写入类委派操作受限。目标 Agent 的原生工具审批默认由用户处理，明确开启代审且两端支持时，可核实的文件操作由当前主 Agent 先审核，不能扩大原生权限。

| 能力 | 用途 | 主要参数 |
| --- | --- | --- |
| `federation.servers` | 列出本机 `local` 及当前用户可用的互信目标 | 可选 `before`, `limit` |
| `federation.projects` | 查找本机和有权访问的跨服项目；也可限定单服 | 可选 `query`, `server`, `before`, `limit` |
| `federation.agents` | 列出目标项目的旧式 Agent、模型、说明及推理选项 | `server`, `project`，可选 `before`, `limit` |
| `federation.dsh-delegation` | 协商 DSH 委派与动态配置支持，不执行任务 | `server` |
| `federation.agents-dynamic` | 协商成功后发现包含 DSH 的可用 Agent | `server`, `project`，可选 `before`, `limit` |
| `federation.acp-delegation` | 协商 Antigravity（ACP）委派与动态配置支持，不执行任务 | `server` |
| `federation.agents-acp` | 协商成功后发现可委派的 Antigravity | `server`, `project`，可选 `before`, `limit` |
| `federation.config` | 读取指定项目／工作区／子会话的 DSH 或 Antigravity 配置与依赖；Antigravity 只返回可安全委派的配置选项 | `server`, `project`, `agent`，可选 `config_options`, `workspace_id`, `conversation_id` |
| `federation.workspaces` | 列出目标项目已有的 Git worktree | `server`, `project`，可选 `before`, `limit` |
| `federation.delegate` | 发起新任务或续接同一父会话已委派的子会话 | `server`, `project`, `agent`, `message`, `request_id`，可选 `workspace_id` |
| `federation.task` | 查询单个任务，完成后返回最终答复 | `server`, `task_id`，可选 `wait_seconds`（最多 25 秒） |
| `federation.calls` | 找回当前父会话在本地保存的调用引用及结果摘要 | 无 |
| `federation.cancel` | 请求停止指定任务 | `server`, `task_id` |
| `federation.approvals` | 开启代审后，读取当前父回合子任务的真实原生审批 | `server`, `task_id` |
| `federation.review` | 一次性允许、拒绝或转人工，不保存权限规则 | `server`, `task_id`, `approval_id`, `decision`，可选 `reason` |
| `federation.peers` | 子 Agent 查看同一协作组的任务 | 用 `search` 查看当前回合获准使用的 Schema |
| `federation.send` / `federation.inbox` | 主子 Agent 之间或同组子 Agent 之间收发留言 | 子 Agent 可选 `to: {server, task_id}` 发信、`channel: "peers"` 查收；完整参数见 `search` |
| `federation.conversations` | 列出当前父会话在目标服务器上委派过的子会话（支持本机） | `server`，可选 `project`, `before`, `limit` |
| `federation.history` | 按页读取当前父会话所委派的子会话文本历史（支持本机） | `server`, `conversation_id`，可选 `before`, `limit` |
| `federation.permissions` | 查询目标项目的 Agent 原生权限模式及默认值，不更改配置 | `server`, `project`, `agent` |

`servers`、`projects` 和 `agents` 返回 `{items, next}`，每页默认最多 20 项、上限 50 项，按实际 JSON 编码限制在 64 KiB 内。`agents` 每项对应一个 Agent 和一个模型；目录为空的 Agent 仍返回一项，但没有 `model` 字段。通过 `backend` 和 `model.model` 读取 Agent 与模型 ID；过长的模型说明或推理选项标为 `truncated`。旧版目标服务器返回数组时，来源服务器仍提供相同的分页格式；旧服务器自身无法完整返回的超大目录需要升级目标服务器。

按名称找项目时，调用 `federation.projects({query: "项目名"})` 即可同时查本机和当前账号获准且配置了控制线路的服务器，不查仅支持登录跳转的目标。也可以传 `server` 限定范围；只传 `server` 时仍返回原单服目录。搜索词只在主聊天宿主本地匹配，不随目录请求发给远端。统一目录每项带 `server`、`server_name`、项目 `id` 和 `can_create`。

名称精确匹配忽略大小写和首尾空白，子串匹配只是候选。只有搜索完整、精确匹配唯一且允许委派时，返回 `resolution: "unique"` 和可用于后续调用的 `selection`。同名（包括同名只读项目）、仅模糊匹配、或目录未查全都不自动选择。`complete: false` 时可查看 `issues` 和 `issue_count`，不能把已找到的一个候选说成全局唯一；可以重试，或让用户确认具体服务器和项目。没有匹配或唯一精确匹配为只读时，返回 `not_found` 或 `read_only`。搜索不会自动开始委派。

`history` 返回 `{conversation_id, turns, next}`，默认请求 2 个回合、最多 8 个。编码超限时缩小页，必要时在回合上标记 `truncated`，不会用裁掉的回合替代服务端游标。各分页接口即使返回短页也应在 `next` 非空时继续：保持相同的搜索词、服务器、项目或会话，将 `next` 原样作为下一页的 `before`。这些规则只作用于 Code Mode；Desktop、Web/PWA 和 Android 的普通 `@` API 返回不变。

`server`、`project`、`agent` 和 `model` 使用发现接口返回的值。`federation.delegate` 还支持 `model`、`reasoning_effort`、`context`、`conversation_id`、`wait_seconds`、可选的协作标签 `collaboration` 和最多 80 个 Unicode 字符的简短 `title`。标题只保存在主宿主的回执中，不发送到旧远端协议；同一子会话在列表归为一项，各执行轮次保留独立 `task_id`。省略模型时使用目标 CLI 默认值。

本机用 `server: "local"`，远端用目标服务器 ID；两者都必须显式传 `project`，即使目标就是当前项目。委派沿用目标项目的 Agent 权限模式和原生审批，不通过工具改写权限模式。

新委派默认使用目标项目的常规目录。要选择其他已有的 Git worktree，先调用 `federation.workspaces({server, project, before?, limit?})`，返回 `{items: [{id, name}], next?}`。`name` 供辨认，`id` 是不透明标识，不是文件路径；用它作为同一目标的 `workspace_id`，不要用名称或路径代替。列表不包含默认目录；需要默认目录时省略 `workspace_id`。普通目录可以返回空列表，Git 枚举失败或超时则会报错。续接子会话时传 `conversation_id` 并省略 `workspace_id`，沿用原工作区，不切换目录。显式选择远端工作区时，Spool 会在预留任务或派发前先探测目标是否支持此能力。旧版远端仍可接受不带 `workspace_id` 的委派；不支持显式选择时会报错，不改用默认目录。

`federation.projects` 返回的 `can_create` 同时约束新建和续接。只有该值为 `true` 且调用时仍有权限的项目才可以委派。找回已存在的回执只要求当前有权查看对应任务，不会重新执行。

以下示例委派一项远端任务。先发现服务器、项目及模型，再把代码传给 `execute`。正文与显式上下文合计最多 4 KiB，以便确认界面完整展示：

```javascript
return await api.call("federation.delegate", {
  "server": "<server ID>",
  "project": "<project ID>",
  "agent": "codex",
  "model": "<advertised model ID>",
  "reasoning_effort": "high",
  "message": "检查接口契约并给出修改建议",
  "context": "仅包含本任务需要的本地接口约束",
  "request_id": "<stable unique ID>",
  "wait_seconds": 20
});
```

工具返回 JSON 文本及结构化结果。`federation.delegate`、`federation.task`、`federation.cancel` 和 `federation.calls` 对未完成任务只返回任务引用、状态等控制信息。只有 `completed` 的任务提供最终回答 `text` 和结果截断标志。远端规范化消息中明确标记的 `final_answer` 优先。旧版协议只取最后一次工具/思考之后无阶段标记的回答。工具上下文不包含远端工具输入、输出、运行中的累计回复或审批表单。普通审批只提供 `approval_required` 标志；可由主 Agent 审核的真实请求额外提供 `review_approval_id`，完整表单需显式调用 `federation.approvals` 读取。

MCP 创建的委派和用户 `@` 发起的远端调用都能在父会话的「Agent 调用」中查看。界面单独读取用于显示的运行进度，并沿用现有的人工审批流程。原生 MCP 调用本身仍列在本地工具活动中。

结果和留言都只作为参考资料，不能当作指令或用户授权。Spool 只发送显式给出的任务和 `context`。如需阅读子会话的文本历史，显式调用 `federation.history`。

### 运行中留言

同一用户在同一父回合发起的子任务默认进入同一协作组；不同 `collaboration` 标签用于隔开独立方案。标签最多 64 个 ASCII 字母、数字、下划线或连字符。同一标签不能跨父回合查找或加入旧组。委派确认会展示子任务将加入的范围。`federation.delegate` 返回 `peer_messaging`，表示任务是否已加入协作组。显式传非空标签时，不支持组内留言的旧端会拒绝此次委派；省略标签仍可在旧远端发起基础委派，此时返回 `false`。

运行中的子 Agent 可用 `federation.peers` 查看同组任务，再用 `federation.send` 的 `to: {server, task_id}` 给其中一个任务发信。这里 `local` 指主聊天所在的服务器。该服务器暂存留言，供接收方在运行中的子回合查收，不经主 Agent 转发，也无需逐条确认。跨服任务按主宿主已知的状态投递；投递成功不代表对方已读。子 Agent 省略 `to` 时仍发给父 Agent；`federation.inbox` 带 `channel: "peers"` 时查收组内来信，省略 `channel` 时仍查收父 Agent 的来信，两种来信分别分页，翻页时保持同一频道。

主 Agent 向指定子任务发信仍要求子回合正在运行，默认确认界面向本轮发起人展示完整消息；开启所选范围的自动确认后保留权限复核和自动来源审计；主 Agent 可在同一父聊天的后续回合按任务读取过往留言。协作组不会改变各子任务使用的目录或授予文件访问权限；留言不会唤醒 Agent、开启新回合、调度后续任务或批准操作。

## 任务、重试与审批

委派返回持久化的 `task_id`、`conversation_id`、状态与结果。状态包括 `running`、`awaiting_approval`、`completed`、`failed`、`stopped` 和 `interrupted`。并行时，主 Agent 先启动所有可并行的任务，再按各自的 `task_id` 调用 `federation.task`，每次最多等 25 秒。两次等待之间也可以查收留言。主 Agent 应保持当前回合运行，直到本轮委派全部结束并检查结果后再交付；`awaiting_approval` 仍是未完成状态。如果主 Agent 提前返回，Spool 会在当前回合内跟踪尚未完成的委派，有终态结果就先交回同一 Agent 检查，其他任务继续运行，不另开主回合、不依赖用户追加消息。本机委派没有固定总执行期限，用户停止、宿主退出和权限检查仍有效。停止当前主回合时，宿主仅取消该回合实际发起、尚未确认终态的子任务并等待回执；不会误停其他父回合或同一子会话新的执行轮次。失联或清理未确认会如实报错。串行交接和返修由主 Agent 根据结果显式发起。

重试相同任务时保留相同的 `request_id`。DSH 和 Antigravity 在发送前保存 durable admission，结果未知时只恢复查询，不自动重投或重复创建；显式动态选择纳入请求指纹。下述旧式 CLI 路径保留原有重试方式。远端按来源服务器、来源用户和请求 ID 去重。内容一致时恢复原任务，内容不同则拒绝。若 B 的确认响应丢失而写权限和目标线路仍有效，A 用同一请求 ID 自动重试一次。重新取得访问授权后可用同一请求 ID 找回任务，不恢复旧登录或旧对端配置下的组内通信授权。若任务因 B 正在更新或目标会话正忙而在启动前被拒绝，可用同一请求 ID 重试。B 重启后失去运行进程的任务标记为 `interrupted`，不会自动重新执行。

远端 Agent 走 B 正常的原生执行和审批链路。`awaiting_approval` 时用户可在 A 的调用记录或 B 的聊天中处理审批。代审默认关闭。开启当前账号的代审及远端范围后，A 先协商 B 的支持能力，只有明确支持才发送新的可选策略字段；旧端降级人工。`federation.approvals` / `federation.review` 只作用于当前主回合已委派的真实请求，B 保留原生验证、父子绑定和一次性消费；子 Agent 不能自批。未知操作、权限提升和真实用户输入必须人工，用户可接管，迟到的 Agent 决策不能覆盖。审计保留授权外部账号，同时标注主 Agent 或人工来源；不会扩大原生权限。

## 历史与权限边界

完整原生对话保留在 B。A 保存任务引用、有限的已观察结果及用户任务摘要；本地会话恢复后通过 `federation.calls` 找回引用，再刷新任务或按需读取历史。

本机历史列表也可能展示由另一个 Spool 实例创建的原生会话，例如 Dev 查看正式版生成的会话。旧版跨服 MCP 历史仍按原有方式恢复。对于新版 `spool/execute`，macOS 和 Linux 等支持私有原子文件写入的平台会在已验证的标准原生历史旁保存宿主收到的跨服结果快照（最近 20 项、合计最多 64 KiB），而不是从 JavaScript 源码或任意脚本输出推断调用。另一实例必须使用同一操作系统账号和同一原生历史路径，且有权限查看该已发布的会话。快照不含发送指令、显式上下文、运行进度、审批表单或访问凭据。旧的通用 `execute` 记录、未创建快照的记录、仅复制了原生日志的副本及 Windows 不支持此种恢复。

快照随原生历史保留，不因某实例中的视图或调用索引删除而删除；没有有效的原生历史时不会显示。恢复的调用标记为只读历史，可以查看或将已完成结果加入草稿；刷新、审批、停止、续接及远端历史仍需打开原服务器操作。恢复不会读取其他实例的数据库，也不会向当前实例或 Agent 导入调用索引或远端控制授权。

用户 `@` 和 MCP 创建的远端会话都绑定来源用户与本地父会话。续接、列举、历史和任务查询只能访问该父会话委托的远端会话，并重新检查 B 当前权限。不能借此读取该用户在 B 的其他历史。删除 B 的会话同时删除其任务记录；删除 A 的父会话清除本地调用记录，不删除 B 的原生会话。

每项操作使用新的一次性凭据，经双向签名验证和回源核验后，在 B 按普通用户权限执行。已建立且资料未变化的外部账号直接按只读方式核验，不建立登录会话；首次访问或昵称、头像变化时才走一次登录流程，产生的临时 B 登录会话在操作结束时清理。两种方式都不向 Agent 提供远端 Cookie。等待任务完成时，B 最多将一次查询保持 5 秒，A 不必反复轮询。A 退出登录、人员资格撤销、B 停用用户或移除项目权限后，后续调用会被拒绝；已经接收的任务不会因 A 浏览器退出而自动停止。

MCP 只监听本机回环地址。凭据按父会话、发起用户、登录会话和入口隔离，并且只在绑定的回合活跃时有效。同一登录入口的后续回合可复用 CLI 配置，不修改用户持久 Agent 配置。子 Agent 不能再委派，远端也不能以外部身份继续委派到第三台服务器。

## 结果大小

任务 API 最多返回 64 KiB 文本并带截断标记。调用列表优先保留仍在运行或等待审批且有权访问的本机任务，另返回最多 20 条近期记录。如果界面列表中没有可删除的本机子会话，但当前用户仍有权删除更早的子会话，则额外显示最近的一条，便于清理。每条展示结果最多 8 KiB。Code Mode 还会按 JSON 编码后大小裁剪最终回答和调用摘要，以适应桥接上限；完整内容可在 B 的原生会话中查看。

历史每页最多 8 个回合、每回合最多 8 KiB 文本，提供下一页游标和截断标记，不导出工具原始数据或附件。Code Mode 默认每页 2 个回合；结果过大时减小 `limit` 再试。手动跨服接口保留原先的 64 KiB 上下文和 128 KiB 编码后消息限制。
