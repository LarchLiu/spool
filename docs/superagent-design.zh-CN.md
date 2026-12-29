# Superagent 编排架构设计

状态：以 2026-12-29 的现有实现为基线。当前回合内的多 Agent 编排、结果续接和委派自动化已经实现（其中 DSH 主 Agent 存在下述能力缺口）；本文新增的工作报告、结构化提问、验收证据和跨回合持久推进属于增量设计，不代表已上线。

## 1. 定位与范围

Superagent 是 Spool 组织工作的方式，不是一种新的 Agent backend，也不是对 DeepSeek Superagent 原型的整包接入。用户在项目主聊天提出目标，主 Agent 负责拆解、选择执行者、汇总、返修和交付，Spool 负责授权、运行、交接和生命周期。

- 当前 Codex、Claude Code、DeepSeek Harness（DSH）、Antigravity 都可参与委派与被委派，使用同一套 Spool 委派接口，不要求各家原生 subagent/team 功能相同。但作为主 Agent 时，DSH 当前存在额外门禁且尚未接入父级留言与代审能力（见 §2.5），需在阶段 A 明确或补齐。
- 主 Agent 与 Worker 可以不同；主 Agent 自己能完成的工作无需委派。主 Agent 可以并行启动独立工作，也可以在前一步结果确定后串行交接。
- 新增 Agent 应先验证运行、配置、结果、审批、停止、历史与续接契约，再进入可委派目录。格式合法的 `acp:<id>` 不等于该 Agent 已注册或可执行。
- 首版沿用项目聊天和「Agent 调用」，不创建单独的 Superagent 页面，不引入必填角色模板、通用 DAG 引擎或递归委派。
- GitHub、飞书和其他 Channel 不属于本设计的必要范围；它们是独立的输入输出接入。参见 [Channel 设计](channels-design.zh-CN.md)。

本设计分清两种能力：

1. **回合内编排**：同一用户回合内持续等待、交接、返修，直到向用户交付或被停止。现有实现已经具备。
2. **持久工作编排**：用户回合结束或宿主重启后，仍能根据新事件自主推进同一目标。这需要新的工作状态、渐进放权与明确授权，不由现有自动确认设置隐含开启。

## 2. 最新系统已经实现什么

### 2.1 主 Agent、Worker 与宿主的分工

| 层 | 现有职责 | 主要实现 |
| --- | --- | --- |
| 主 Agent | 根据用户目标判断分工、发起委派、查询结果、交接与返修 | `federation.servers/projects/agents/dsh-delegation/acp-delegation/agents-dynamic/agents-acp/config/permissions/workspaces/delegate/task/cancel/conversations/history/calls`；父级 `send/inbox` 与 `approvals/review` 当前仅挂载在非 DSH 主 Agent |
| Spool 宿主 | 校验来源和目标权限、准入防重、维持父回合、结果交付、审批和取消 | `local_delegation.go`、`federation_agents.go`、`agent_delegation_wait.go` |
| Worker | 在目标项目/已有 worktree 中运行独立子会话，返回结果或请求原生审批；同组留言使用任务作用域 `federation.peers/send/inbox` | 与普通聊天共享的 Agent runner 和连接器 |
| 客户端 | 展示原回合、按子会话归组的执行轮次、结果与审批；允许用户停止或接管 | Desktop/Web 共享 UI 与 Android 原生实现 |

底层依据：[本机委派](../internal/workspace/local_delegation.go)、[远端委派](../internal/workspace/federation_agents.go)、[动态配置协商](../internal/workspace/federation_dsh.go)、[Antigravity 委派](../internal/workspace/federation_acp.go)。用户流程参见 [聊天中的 Agent 委派](agent-delegation.zh-CN.md)。

### 2.2 同一用户回合内的自动续接

当前路径不是“子任务完成后另开一个用户回合”，而是：

1. 主 Agent 发起委派，宿主记录本回合实际准入的任务引用及目标执行轮次。
2. 主 Agent 可以主动等待和处理结果；宿主同时跟踪尚未交付的任务。
3. 若主 Agent 的一次原生响应提前结束，宿主保持应用层父回合运行，等待子任务终态或新的可代审请求。
4. 任一任务可交付时，先交回当前结果，不让其他慢任务阻塞它。主 Agent 在同一会话继续原任务，剩余任务继续跟踪。
5. 主 Agent 可续接原 Worker、启动不同 Worker 或形成最终交付；只有待跟踪任务处理完毕，父回合才正常收尾。

`runAgentWithDelegations` 由普通与 ACP 执行路径调用（`executeTurn` 在分发前注入 `agentDelegationWaitKey{}`）。原生连接器可能产生多次原生 turn，但客户端保留同一应用回合身份。DSH 合并原生结果，ACP 续接已绑定 session 并重新协调动态配置，不能套用 Codex/Claude 的原生历史路径或权限参数。

系统续接输入带内部随机标识和摘要，只投影为系统来源，不伪装成用户的“继续”，也不增加权限。原生历史正文仍由相应连接器的历史机制负责。

依据：[结果等待与续接](../internal/workspace/agent_delegation_wait.go)、[系统续接来源收据](../internal/workspace/delegation_continuation.go)、[DSH 结果合并](../internal/workspace/agent_delegation_dsh_result.go)。

### 2.3 交付、所有权和取消

- `api.call` 内部查到结果不等于模型收到结果。只有完整、可确定服务器归属的终态回执进入成功的 Code Mode 返回，才消除相应的宿主续接兜底。
- 脚本报错、丢弃结果、只返回部分字段或把回执编码成字符串，均不能假装完成交付；同一脚本观察过的多个完整回执版本都保留。
- “已交付”只表示结果通过工具返回进入主 Agent 的上下文，不证明主 Agent 已验收工作。
- `pending` 负责尚需交付的结果；`owned` 保留本回合实际准入的任务及执行轮次。收到终态后不能丢掉所有权记录，也不能按整个聊天或协作组扩大清理范围。
- 停止或失败时通过生产取消入口清理 `owned` 中尚未确认终态的执行；必须等待确认。失联、权限变化或目标轮次变化时明确报告清理未确认，不停止其他回合或替代执行。
- 当前委派没有固定 30 分钟总执行期限，也没有固定返修次数上限。工具请求（查询 40 秒、单次长等 25 秒）、Code Mode 脚本（4 分钟）和清理（20 秒）仍有独立的有界等待，不能混为任务总预算。

依据：[交付确认](../internal/workspace/agent_delegation_delivery.go)、[Code Mode 返回边界](../internal/workspace/agent_code_mode.go)、[owned 清理](../internal/workspace/agent_delegation_cleanup.go)。

### 2.4 用户级委派自动化

| 设置 | 含义 | 不代表什么 |
| --- | --- | --- |
| `auto_delegate` | 在所选范围内免除主聊天的委派确认 | 不增加项目创建权，不扩大任务范围或原生权限 |
| `auto_send` | 在所选范围内免除主 Agent 给 Worker 留言的确认 | 不使留言自动唤醒 Worker，也不授予新操作权限 |
| `parent_review` | 把宿主可核实的子 Agent 原生请求交给主 Agent 一次性审核 | 不代答用户问题，不改工具输入，不批准主 Agent 自己的请求 |
| `include_remote` | 将上述自动化范围从本机扩大到支持协议的互信远端 | 不新建互信关系，不自动取得远端项目权限 |

三个自动化开关默认关闭，范围默认本机。设置属于当前服务器的当前账号，在该账号的设备间共享；每次更新仅提交变更字段，由服务器原子合并，并在实际操作提交前重验。自动化决策以 `policy`/`agent` 来源审计，不记成用户点击。

代审仍由宿主先检查操作类型、完整内容、所选目录内的实际路径和当前资格。不确定、敏感路径、shell、登录/凭据、权限提升和用户输入均保留人工。当前路径拦截清单覆盖 `.git`、`.ssh`、`.aws`、`.claude`、`.codex`、`.env*` 和 `credentials.json`，**尚未**包含 `.gemini`、`.dsh` 或 `.agents`，阶段 A 应核对是否补齐。

用户接管后拒绝迟到的主 Agent 决策。关闭代审不等于停止任务；远端未处理审批可在原有约 3 分钟心跳兜底期限后转人工，不保证设置关闭时立即完成切换。

依据：[用户设置与原子合并](../internal/workspace/delegation_preferences.go)、[代审边界](../internal/workspace/agent_delegation_review.go)。代审是操作审批，不是交付物质量审核。

### 2.5 仍然存在的边界与缺口

- **DSH 主 Agent 能力缺口**：[dsh_code_mode.go](../internal/workspace/dsh_code_mode.go) 的 `dshCodeModeCapabilities` 目前未挂载 `parentAgentMessageCapabilities`（`federation.send`/`inbox`）和 `parentReviewCapabilities`（`federation.approvals`/`review`），且仅开放给 `dshMCPBridgeEnabled()` 开启、`OriginKind == "user"` 且非 `LocalSession` 的会话（其他三类还允许 `OriginKind == "local"`）。当 DSH 主 Agent 的子任务产生 `review_approval_id` 时，续接提示仍会引导它调用 `federation.approvals`/`review`，但会因能力未挂载失败并在下一轮由 `handoffUnhandledReview` 转人工。
- **单子任务查询故障会连带中止全批**：在 [agent_delegation_wait.go](../internal/workspace/agent_delegation_wait.go) 中，等待期间任一子任务查询出现非取消错误（例如某个远端临时失联或单目标失权）会中止整个父回合，并在 `defer` 中停止本回合所有尚未终态的 `owned` 任务，包括其他健康的并行任务。
- **留言不唤醒且无消费回执**：主 Agent 与 Worker 之间的 `federation.send`/`inbox` 不唤醒对端，也不区分“已投递 / 已读取 / 已确认处理 / 超出范围交回”。
- **没有持久编排调度器**：父回合的 `pending`/`owned`/代审通知跟踪保存在运行上下文中；任务回执、调用账本、原生历史和续接来源收据可持久化，但宿主重启后不能借旧 grant 自主续跑。历史可读、Agent 原生 session 可恢复，也不代表旧父回合的调度和审批已恢复。
- **并发、上下文与列表保留上限**：已有 Code Mode 脚本 guest 限制（每 App 4 个、每聊天 1 个）和本机按用户的子回合准入保护（[local_delegation.go](../internal/workspace/local_delegation.go) 准入时 `active >= 8` 拒绝，提交回合时以 `active > 8` 复核；远端 `federation_agents.go` 无对应限制），但尚无统一任务级并发槽位、公平队列或跨服调度机制。`federation.delegate` 的 `message + context` 上限为 4 KiB，续接回执单批最多 32 条且文本按 `(48<<10)/len(refs)` 截断，总输入上限 128 KiB。「Agent 调用」列表只保留运行中任务和最近 20 个非运行任务，不能替代长期工作证据存储。
- **Worker 边界与目录隔离**：Worker 通过任务作用域工具留言，不获得完整业务工具集，也不能继续发起 Spool 委派（各家原生内部子工作与此是不同机制）。新 Worker 默认使用目标项目目录，也可选择已登记的 worktree；Spool 不自动创建、合并或删除 worktree。共享目录可能相互影响，不是沙箱。
- **终态不等于验收**：`completed` 是一次执行的终态，不是用户目标已经达到的证明。看板 Thread 仍是规划和会话聚合入口，不因一轮回复结束自动完成。

参见 [工作区选择](../internal/workspace/delegation_workspace_selection.go)、[任务消息权限](../internal/workspace/agent_task_messages_mcp.go)、[Code Mode 核心](../internal/workspace/agent_code_mode_core.go)、[消息上限](../internal/workspace/message_queue.go)、[调用列表保留](../internal/workspace/federation_agent_history.go)、[看板指南](kanban-guide.zh-CN.md)。

## 3. 关键架构取舍

现阶段 Spool 应定位为“**已有回合内 Superagent 编排基础**”，不再沿用“只能 Codex/Claude 委派、子任务完成后不自动接续”的旧假设。核心取舍如下：

| 主题 | 基线状态 | 架构决策 |
| --- | --- | --- |
| 多 Agent 范围 | 四类已接入委派/被委派，含 DSH 与 Antigravity 动态配置；DSH 主 Agent 仍缺 `send`/`inbox`/`approvals`/`review` | 以现有四类为能力基线与回归矩阵，在阶段 A 补齐或显式标注 DSH 主 Agent 缺口 |
| 结果续接 | 同一用户回合内已有 `runAgentWithDelegations` 兜底续接 | 保留现有 loop，不叠加“完成通知另开用户回合”的第二套机制 |
| 确认与自动化 | 用户级 `auto_delegate`、`auto_send`、`parent_review`、`include_remote` 已实现 | 保留独立开关、范围、撤销和审计，不引入 blanket auto mode |
| 工作与执行分离 | 已有 `task_id`、`conversation_id`、执行轮次和调用账本 | 增量增加轻量工作归属、结构化报告/提问与验收语义，不重建全套 Ticket/Assignment 引擎 |
| 持久队列与恢复 | 当前回合无需另建队列；跨回合/重启尚未闭环 | 仅在阶段 C 明确需要持久推进时引入，不作为首版阻塞项 |
| 交互与呈现 | 已有运行/审批/终态与按子会话分组，尚无统一质量结论与工作级聚合阶段 | 复用「Agent 调用」，由服务器计算聚合阶段与证据投影 |
| 执行预算 | 已取消固定 30 分钟总期限和固定返修轮数上限 | 不恢复任意固定上限；如需时间/费用预算须独立设计与授权 |

## 4. 从原型借鉴什么

原型最有价值的是工作生命周期与注意力原则，而不是外部渠道或固定角色流水线：

- **工作身份独立于执行者**：同一目标可以经历多次执行与交接，不能因 Worker 换了就失去已完成内容和剩余要求。
- **互斥、可判定的阶段优先级**：参照原型 `src/core/stage.ts`，用一张有明确顺序的状态表直接回答“此刻在等谁、需要做什么动作”，而不是让用户从散落的字段里拼凑状态。
- **结构化等待与提问**：等待条件、受阻、失败和需要人回答的问题必须结构化表达；特别是把“待人回答的具体问题”独立出来，避免淹没在长报告里或从自由文本猜测。
- **主 Agent 的路由摘要不是证据**：参照原型 `prompts/work.md`，Worker 应独立核查原始目标与约束；未完成内容不得作为 `ready` 候选交付，并须说明剩余工作（运行中使用 `progress`，确有外部/人工阻塞时才使用 `blocked`）。
- **输入有归属和消费记录**：知道新输入交给哪个执行、是否被消费或交回；不要仅凭写入成功判断已处理。
- **先记录操作再执行**：若做持久推进，状态变更和待投递操作应同一事务保存，失败后可核查与恢复。
- **渐进放权与策略变更不强杀半成品**：原型在**工具执行层**于 OS 用户下免审批运行命令，但在**接单授权层**有严格的 `Policy` + `Admission` 准入表 + `Mandate` + `off/observe/auto` 渐进放权（见原型 `docs/002-authorization.md`）。若 Spool 做主动式/持久工作，应借鉴其授权层分层与 `observe` 试运行模式，并在一般规则微调时投递通知而非强杀运行中任务。
- **预留高优人工槽位与注意力优先**：若未来引入任务并发上限，应为人工消息和状态查询预留槽位；运行日志留在详情，只在有可用交付、需要决定或不能继续时通知用户。

不照搬原型的 DSH 依赖、GitHub/飞书规则、工具执行层免审批全权限、每 Ticket 的默认工作目录、固定后台等待时间或整套 Domain 类型。原型也不是通用自动验收引擎，不能把 Worker 的 `ready` 当成质量保证。

## 5. 推荐的增量架构

### 5.1 主 Agent 决策，宿主约束

主 Agent 决定任务分解、Agent 选择、依赖、返修和是否需要审核。宿主只验证并执行被允许的操作，负责事实状态、去重、停止和审计，不用固定“规划者—开发者—审查者”替代模型判断。

Worker 的角色写在任务说明里，不创建新的 backend 或永久角色账号。同一主 Agent 可以完成简单工作；审查、独立方案和多 Agent 并行只在有收益时使用。

“支持所有 Agent”的契约是相同的 Spool 编排语义，而不是抹平原生能力差异：

- Codex/Claude 保留目标项目的原生权限模式。
- DSH/Antigravity 发现当前目标的动态目录，只发送允许的配置；续接不得重新注入过期默认值。
- 未支持的恢复、强制只读、父级能力或原生交互应明确不可用，不静默换 Agent、不降低授权要求。
- 未来 Agent 进入目录时需同步更新 capability/schema 和契约测试；当前枚举四类不是无限开放插件的承诺。

### 5.2 轻量工作说明、提问与执行归属（建议，未实现）

第一步不增加独立 Ticket 引擎。以父聊天为工作容器，以用户输入为目标来源，按需保存版本化工作说明、结构化提问和执行归属：

| 概念 | 建议内容 | 与现有对象的关系 |
| --- | --- | --- |
| `WorkSpec` | 目标、范围、验收要求、约束、来源输入和修订号 | 关联父聊天，可引用已有 Thread；内容不是新的权限 grant |
| `WorkItem` | 可交付的分工、前置结果引用和当前计划修订 | 是计划项，不要求所有原生 TODO 变成它 |
| `ExecutionRef` | server、`task_id`、目标 `turn_id`、`conversation_id`、Agent、工作区和所属计划项 | 引用现有委派执行，关联宿主记录的停止事实，不替代其身份与状态 |
| `WorkReport` | 报告状态、来源（`worker_report` / `parent_summary`）、完成内容、剩余工作、阻塞/失败原因、产物标识、检查与证据 | 追加到指定执行，不改写原始结果和历史 |
| `Attention` | 结构化待答问题（一次聚焦一个具体问题）、影响范围、选项（如有）、目标执行引用、状态与答复引用 | 独立于 `WorkReport`，须配套通知与答复闭环（见 §5.3）；与原生用户输入审批通道去重，不混作权限放行 |
| `Acceptance` | 主 Agent/人工对确切候选的结论、证据状态、决策者与依据 | 独立于执行终态，允许待验收、返修和部分完成；人工例外接受不改写证据状态 |
| 输入消费收据（按需） | 留言/补充输入的目标执行、投递状态、读取/确认状态、超出范围交回（handback）原因 | 关联现有 `federation.send`/`inbox`；可在阶段 B 先补轻量读取/确认状态，跨回合队列留给阶段 C |

上述名称是设计概念，不是已经发布的表、API 或可用工具。

**停止事实的最小记录**：阶段 B 按本父工作实际准入的 `server/task_id/turn_id`，在发出取消请求前于宿主持久记录停止意图与尝试标识，再保存最近确认状态/时间和未确认原因，不能只保留父回合内存或聚合错误文本。只有同一目标执行的终态已被核实，才解除 `cleanup_unconfirmed`；换执行、计划修订或新报告不清除旧执行的未确认记录。重启后只恢复事实展示，查证或取消仍须走当前授权入口，不复用旧 grant，也不自动重发 prompt/取消请求；这不引入持久调度器。

**上下文预算与保留策略**：

- 完整 `WorkSpec`、`WorkReport`、`Acceptance` 与证据存放在宿主，不在每次委派或续接里全量塞入 prompt；继续尊重 `federation.delegate` 的 4 KiB 预算和续接回执的 48 KiB 批量预算，仅传简短摘要、关键状态与引用 ID，需要细节时按需读取。
- 工作元数据、报告和验收证据的保留期独立于「Agent 调用」“运行中 + 最近 20 个非运行任务”的列表窗口；旧执行轮次滚出列表时，工作归属与历史验收证据仍可追溯，不能断链或重新编号。

一次新的执行使用新 `request_id`；同一次请求的重试保留原 `request_id` 和相同输入。续接同一 Worker 保留 `conversation_id`；换 Agent 接手时创建新子会话，显式提供上下文与所选工作区，不假装继承旧 Agent 的会话历史。

### 5.3 结果、证据与工作级聚合阶段（建议，未实现）

#### 报告状态与写入契约

建议 `WorkReport` 分别表达 `progress`、`waiting`、`blocked`、`failed`、`ready`、`no_work`，不要把这些值塞进现有任务终态字段（`completed`/`failed`/`stopped`/`interrupted`）；需要人工回答的具体问题改由独立的 `Attention` 承载，不混入报告枚举。

- `ready` 表示已自检且具备证据的候选已准备好，不直接完成 `WorkSpec` 或 Thread；未完成内容不得作为 `ready` 候选交付，并须说明剩余工作（运行中使用 `progress`，确有外部/人工阻塞时才使用 `blocked`）。
- `waiting` 要引用被等待的任务或可观察条件；没有可观察条件时不能自动空转。
- `blocked` 记录需要外部/人工解除的阻塞原因、已尝试措施和恢复条件，不自动循环重试业务失败。
- `failed` 表达执行或验证本身失败（包括任务终态虽为 `completed` 但 Worker 自报关键环境/检查失败），需排查或显式重试，不混入 `blocked`。
- `no_work` 说明无需处理的证据（如无法复现、已由他处覆盖），不能掩盖执行失败。
- “完成”由 `Acceptance` 结合交付要求、检查结果和剩余工作判断，不由报告自由文本触发。

**失败/阻塞的有效处置**：只有同一 `WorkItem` 的新执行实际准入并明确替代旧执行，或针对当前失败/阻塞报告的处置输入已由目标执行确认处理、且新报告/检查证明问题已解除，才能替代对应的 `failed`/`blocked` 结论。单纯新增、投递或读取输入，以及无关评论、系统事件均不满足；处置不改写旧执行终态，也不隐含新回合或新授权。

**写入主体、候选采证与验收原则**：

- 阶段 B 的目标契约是**Worker 通过最小任务作用域能力直接提交结构化 `WorkReport` / `Attention`**（只能写入自身执行，不开放看板写入、任意业务操作或继续委派），减少主 Agent 二次转述造成的证据丢失和误标 `ready`。
- 对尚未支持直报的 Worker 或旧远端，才允许主 Agent 整理写入，并显式标注来源为 `parent_summary` 以区别于 `worker_report`。
- 验收证据应绑定确切候选身份：干净 Git 工作区可用 `HEAD` 标识；有未提交改动时必须使用 **`HEAD` + 工作区变更 digest**（覆盖已跟踪修改与相关未跟踪产物）；非 Git、文档/分析任务使用可核对的实际产物标识或内容 digest，不强制 Git 提交。候选身份**优先由宿主在可访问的工作区采集核验**，无法采集或核对的场景明确标为 `unverified`；候选身份已核验不等于所有验收要求已通过。
- 检查结果与 `Acceptance` 必须绑定同一候选。优先检查固定的 commit/tree 或产物快照；使用活动工作区时，检查前后及验收/收尾边界均须核对候选，最终核对与收尾不能被未协调的并行写入穿插。发现变化或无法确认一致性时不得正常验收收尾，不能把新 digest 配到旧检查结果上；旧结论保留为历史，新候选重新检查与验收。这不要求每个任务都创建归档或独立 worktree。
- `Acceptance` 按 `WorkSpec` 的验收要求判断，不以是否 Git 目录为门槛。`unverified` 不等于执行失败，但不能通过普通自动验收收尾；人工可明确接受该候选的未核验风险并记录依据，不得掩盖已知失败或跳过必需检查。例外接受后仍保留 `unverified` 标记，不因验收通过或聚合为 `done` 改成已核验。
- 主 Agent 的委派摘要和接单判断不是证据；Worker 仍须复核原始目标、显式约束与真实仓库/产物状态。

**`Attention` 通知与答复闭环**：

现有 `runAgentWithDelegations` / `awaitAgentDelegationBatch` 只因任务进入终态或出现 `ReviewState == "parent"` 的代审请求而唤醒主 Agent；若运行中的 Worker 提交了 `Attention` 但未结束回合，仅增加写入接口和 UI 展示不能保证及时处理。阶段 B 应扩展**现有 wait loop 的事件来源**（不另建后台调度器），闭环走通：

> 问题写入 → 通知当前父回合/用户 → 答复路由到确切执行轮次 → Worker 读取并确认处理 → 关闭问题。

主 Agent/用户在父侧提交答复，宿主按 `server/task_id/turn_id/attention_id` 路由；Worker 通过最小任务作用域能力读取并确认自身当前执行的答复。须区分已投递、已读取、已确认处理，确认关联具体答复；仅父侧收到答复或 Worker 已读取不足以正常关闭问题，须由 Worker 确认处理。已答复待确认时展示等待 Worker 处理，不重复催用户回答，也不因投递唤醒未授权执行；不支持读取/确认契约的目标回退人工，不伪造收据。

同时明确边界：任务或父回合停止、换执行（新 `task_id` / `turn_id`）后，旧问题自动失效或标记为已替代，迟到答复必须被拒绝或记为过期，不能静默投递给替代执行；失效/替代结案不伪装成答复已处理。与原生用户输入审批严格去重，避免同一问题产生两套提示。

#### 工作级聚合阶段优先级

仅聚合**当前 `WorkSpec` 计划修订下的必需 `WorkItem`、未被替代的有效 `ExecutionRef` 及其当前候选**，排除已因重试、换执行或计划修订而被替代的旧报告和旧执行。**停止事实是例外**：`cleanup_unconfirmed` 单独覆盖本父工作实际准入且尚未解除的停止未确认记录，包括已被替代的旧执行；计划变化不能免除停止责任。由服务器按以下**互斥、穷尽、单值、自上而下首条命中**的优先级计算工作项或父工作的聚合阶段，直接回答“此刻在等谁、需要做什么动作”：

| 优先级 | 聚合阶段 | 命中条件 | 需要动作 |
| --- | --- | --- | --- |
| 1 | `cleanup_unconfirmed` | 存在尚未解除的执行停止未确认事实（含被替代的旧执行） | 人工核查 |
| 2 | `delivery_failed` | 存在结果交付失败或必要输入/答复投递失败 | 人工核查或重试投递 |
| 3 | `awaiting_approval` | 存在待人工处理的原生审批（含代审转人工） | 人工审批 |
| 4 | `awaiting_answer` | 存在未关闭的结构化 `Attention` | 未答复时人工回答；已答复时等待 Worker 确认 |
| 5 | `parent_reviewing` | 存在主 Agent 代审中的原生请求 | 展示审核中 |
| 6 | `awaiting_review` | 存在当前有效候选的 `ready` 报告且 `Acceptance` 未结论 | 主 Agent 或人工验收 |
| 7 | `rework_required` | 存在当前有效候选的 `Acceptance` 已拒绝/退回返修，且之后无新执行或新候选 | 主 Agent 发起返修或人工决定 |
| 8 | `failed` | 存在尚未被上述有效处置替代的执行失败或 `failed` 报告 | 排查或显式重试 |
| 9 | `blocked` | 存在尚未被上述有效处置替代的 `blocked` 报告 | 人工或外部解除阻塞 |
| 10 | `unreachable` | 目标临时失联、查询失败或状态未知（保留 `owned` 所有权，不视作已失败或已停止） | 等待恢复或人工核查 |
| 11 | `stopped` | 必需项的最新有效执行已停止/取消/中断且未重新派工 | 如需继续由主 Agent/用户重开 |
| 12 | `working` | 存在运行中的有效执行 | 无需打扰 |
| 13 | `queued` | 存在排队中的有效执行（引入任务队列后） | 无需打扰 |
| 14 | `waiting` | 存在引用明确可观察条件的 `waiting` 报告 | 等待条件满足 |
| 15 | `unassigned` | 存在当前修订下尚未派工的必需 `WorkItem`（或尚未拆解的 `WorkSpec`） | 待主 Agent 拆解派工 |
| 16 | `done` | 所有必需 `WorkItem` 已收尾：至少一项当前候选按上述证据/例外接受规则获 `Acceptance` 通过，其余已通过或确认为 `no_work` | 已收尾，保留证据状态 |
| 17 | `no_work` | 所有必需 `WorkItem` 均确认为 `no_work`（无须实施且具证据） | 已收尾 |
| 18 | `unknown` | 兜底：无法匹配上述已知事实（如旧数据或协议缺字段），绝不静默伪造为 `done` 或 `working` | 人工核查 |

当并行子任务状态不同（例如 1 个待人工审批、2 个运行中、1 个待验收）时，顶部汇总展示最高优先级单值阶段并附计数拆解（避免健康子任务掩盖阻塞项或被拒绝项）。人工例外接受的未核验候选须保留标记和计数，不因 `done` 隐藏。

计划依赖只决定何时委派，不要求先做通用 DAG。独立调查可并行；后续实施要携带前序的明确结果；并行写同一目录须说明协调方式，不能靠“独立子会话”推断文件隔离。

### 5.4 回合内调度、故障范围与资源

继续使用 `runAgentWithDelegations`，不叠加第二个完成通知监听器。沿用逐项交回、剩余任务跟踪和精确 `owned` 清理。

- 没有待处理结果、问题或依赖事件时，不额外调用主模型。
- 已交付回执与已验收工作分开记录，不能为了强制验收重新交付同一回执。
- 主 Agent 没有新证据却反复提出相同返修时，应说明原因并考虑请求用户决定；这不等于按固定轮数强制停止。
- **故障范围决策点**：当前单子任务查询出现非取消错误会中止父回合并全量清理所有 `owned` 任务；在无固定 30 分钟期限、多项目并行场景下，一次远端抖动代价较高。后续应明确区分：显式停止、父级授权撤销或父回合自身致命错误仍须优先处理并按边界清理 `owned`；单子任务临时失联则应改为表达为 **`unreachable` / 状态未知** 交回主 Agent 决策，保留精确执行所有权与停止未确认信息，**不得**将临时失联直接视为执行已失败或已停止，也不能为了保留健康任务而悄悄丢掉失联任务。
- **并发与高优槽位**：已有 Code Mode guest 限制和本机按用户的子回合准入保护（最多 8 个），但尚无统一任务级并发槽位、公平队列或跨服调度机制。若后续加入任务级并发队列，须区分运行、等待审批、清理未确认和已结束（不能只按“有无输出”释放槽位），并借鉴原型为**人工消息和状态查询预留高优槽位**，避免新派工饿死用户交互。
- 若以后加入时间/费用预算，应明确由谁授权、何时耗尽、如何停止与保留进度；当前没有统一费用预算保证，不从工具超时推导出来。

### 5.5 跨回合和重启后的持久推进（后续可选）

仅在用户明确需要“离开后继续”“等待新事件继续”或“重启后继续”时实施，不作为当前 Superagent 首版的必需项。现有三个自动化设置只改变当前合法操作的确认方式，不授权新的后台用户回合。

若实施，至少需要：

1. 版本化 `WorkSpec` 与明确的持续执行授权（`Mandate`）：操作者、允许目标、范围、请求强度（`explicit` / `inferred`）、终止条件、撤销代次；不存储可复用旧回合 token。
2. 渐进放权模式（`off` / `observe` / `auto`）：被动事件或主动推断类工作默认以 `observe` 启动，只记录“若启用会自动接单”而不实际执行，人工核查后再切 `auto`；明确的用户请求不受 `observe` 阻塞。
3. 持久事件与待执行操作：工作修订、server/task/turn、输入来源、投递标识、消费状态（投递/已读/已确认/交回）、重试和错误；状态及 outbox 操作在同一事务提交。
4. 领取/执行代次和幂等检查：旧宿主或迟到消息不能覆盖新执行。至少一次投递不等于外部副作用恰好一次。
5. 每次唤醒重新验证账号、项目、目标 Agent、互信、工作区与授权，生成新的合法执行上下文；系统事件仍是参考数据，不冒充用户新请求。
6. 恢复前核查已有任务回执、原生历史和产物；未知是否执行过的操作先查证，不自动重发 prompt、提交、发布等副作用。
7. 区分“显式停止/撤销”与“一般规则微调”：停止和撤销是优先终止事件，旧事件不能复活被停止的工作，原生审批 future 不因重启重建为已批准；一般策略规则修改默认向运行中工作投递变更通知而非强杀半成品，并在下次恢复/续接或发起新副作用前重新核验 `Mandate`。
8. Thread 状态只作为规划信息；拖列、修改负责人或引用 Thread 不隐含启动/停止后台执行。

这些能力进入生产前，应有独立的授权和恢复设计。现有回合内 loop、任务调用账本、历史来源收据和人工入口仍保留，不迁移成另一套 Agent harness。

## 6. 多端、权限与兼容性

- Desktop、Web/PWA、Android 共用服务器事实状态；工作级聚合阶段、计数拆解和证据状态均由服务器计算，客户端只渲染，不在各端各自维护不同的优先级逻辑。
- 客户端断开不等于取消正在服务端运行的回合；宿主进程中断又是另一种情况。
- 继续使用现有「Agent 调用」和按子会话归组的执行轮次，不为 Superagent 再建一个近似面板。
- 后续 `WorkReport`/`Attention`/`Acceptance` 在原聊天中提供简短汇总，在调用详情展示证据；严格区分待人工审批、主 Agent 代审中、待用户输入（`Attention`）、待验收、受阻、失败和停止未确认。
- 移动端与默认收起视图遵循低干扰原则：优先展示需要人处理的事项，健康运行中的任务和普通日志默认折叠，不制造无行动价值的新通知。
- 新能力/字段要协商后启用；旧服务器维持人工和原委派流程。现有请求的新可选字段默认/为空时省略，只有实际使用时发送；明确清除已保存状态时才对兼容服务器发送空值或 `false`。
- 新的工作状态、提问或报告投影需同步检查 Web/Desktop 共享 UI、Android 原生实现、locale 与生成资产。本文不修改客户端，也不声称建议字段已经跨端可用。

现有设置实现可参见 [Web 客户端](../web/src/delegation-preferences-client.ts)、[Web 控件](../web/src/delegation-preferences-section.tsx)、[Android 控件](../android/app/src/main/java/com/cloudgeek/spool/android/NativeDelegationPreferences.java)。

## 7. 实施顺序与验收

### 阶段 A：固化现有回合内 Superagent 基线并关闭已知缺口

无需另写编排引擎。先对齐四类 Agent 的实际契约，并明确处理 §2.4 / §2.5 中的两处基线问题：

- **DSH 主 Agent 对齐**：评估并为 `dshCodeModeCapabilities` 补齐 `parentAgentMessageCapabilities` 与 `parentReviewCapabilities`（或在其能力协商与续接提示中显式禁用/屏蔽代审引导），补齐对应集成测试；确认 `OriginKind == "local"` 与 `!LocalSession` 门禁是否是有意差异。
- **代审敏感路径复核**：核对 `agent_delegation_review.go` 的拦截清单是否需要纳入 `.gemini`、`.dsh`、`.agents` 等新增 Agent 目录。
- **回合内编排回归矩阵**：
  - 并行结果逐项到达；慢任务不阻塞先完成任务；串行交接和多次返修不受固定轮数截断。
  - 完整回执成功返回后不重复续接；脚本失败、丢弃、部分返回和跨服务器同 ID 仍有兜底。
  - 主 Agent、Worker 和目标权限变化按当前授权处理；子任务审批不被当成终态。
  - 主回合停止/失败只清理其实际准入且未确认终态的目标执行；未确认停工不得宣称成功。
  - Codex/Claude/DSH/Antigravity 的原生历史、配置与系统续接来源都能正确投影；不能把重启后历史可读当成自动续跑。
  - 三个设置关闭、分别开启、限定本机、扩大远端、撤销与人工接管，均保留生产授权和审计。

现有用例包括 `agent_delegation_wait_test.go`、`agent_delegation_wait_security_test.go`、`agent_delegation_delivery_test.go`、`agent_delegation_chain_test.go`、`delegation_preferences_test.go`、`agent_delegation_review_test.go`、`delegation_continuation_test.go`、`agent_delegation_dsh_test.go`（目前覆盖 DSH 续接与结果合并，未覆盖 DSH 主 Agent 的 `send`/`inbox`/`approvals`/`review`）；这些是代码基线，不表示本次文档工作重新运行了它们。

### 阶段 B：增加工作报告、结构化提问与验收闭环

先补 `WorkSpec`/`ExecutionRef`/`WorkReport`/`Attention`/`Acceptance` 的必要关联、证据采集与聚合阶段投影，明确单子任务临时失联是否从“全批中止”改为 `unreachable`（保留 `owned` 所有权与停止未确认信息），再在现有聊天/调用详情展示。以实际行为验收：

- 执行终态 `completed` 但检查失败或报 `failed` 不能完成工作；未完成内容不得作为 `ready` 候选交付并须说明剩余工作（运行中使用 `progress`，真正满足阻塞条件时才使用 `blocked`）。
- `failed`、`blocked`、`no_work` 语义互斥；普通评论、系统事件或仅投递/读取输入不解除失败或阻塞，只有同一工作项的新执行明确替代旧执行，或关联当前问题的处置输入已被确认处理且有解除证据，才更新对应结论。
- `Attention` 经现有 wait loop 闭环（写入 → 通知当前父回合/用户 → 路由至确切执行轮次和问题 → Worker 读取并确认具体答复 → 关闭）；仅父侧收答或 Worker 读取不关闭，已答复待确认不重复催用户。停止/换执行后迟到答复不误投，且与原生用户输入审批不重复提示。
- 干净 Git 工作区以 `HEAD` 标识候选，有改动时以 `HEAD` + 工作区变更 digest（含相关未跟踪产物）标识；检查前后及验收/收尾边界核对同一候选，期间变化不得沿用旧检查或验收。非 Git/分析任务按实际产物和 `WorkSpec` 验收要求核验，不强制提交或归档。
- 无法采集或核对候选时标注 `unverified`，普通自动验收不能收尾；人工例外接受保留决策者、依据和未核验标记，不能绕过必需检查或掩盖已知失败，Desktop/Web/PWA/Android 展示相同证据状态。
- 停止意图、尝试与未确认事实按精确执行持久记录，父回合结束、换执行、列表滚动或重启均不丢失；只凭同一目标终态确认解除。重启不自动重发取消/prompt，不借旧 grant 恢复执行。
- 换 Agent/返修保持工作归属；旧执行轮次滚出「Agent 调用」20 条非运行窗口后，工作证据与验收引用不断链。
- 除尚未解除的停止事实外，聚合阶段表排除被替代执行的旧报告，按 §5.3 的 18 级单值优先级准确输出并保留计数拆解，覆盖未派工、验收被拒待返修、已停止/取消、`unreachable` 和 `unknown` 兜底。
- 若同时补留言消费回执，验证“已发送 / 已读取 / 已确认 / 交回”状态准确且不唤醒未授权执行。
- 未知报告和缺失证据不伪造成功；Thread 不被自动关闭。

新增代码时先测受影响包，再按调度、取消和共享状态变化增加 race；前端按受影响测试、类型检查和必要的浏览器/Android 场景验证。文档工作只做格式和链接检查。

### 阶段 C：按需设计持久推进

只有明确场景需要跨回合/重启继续时再进入。重点验收崩溃窗口、重复投递、迟到事件、`off`/`observe`/`auto` 试运行与 `explicit`/`inferred` 强度、一般策略变更通知 vs 显式撤销停止、已有副作用、停工未确认、人工高优槽位与模型/工作区变化，不把长期运行当成“给现有 loop 增加定时器”。

## 8. 结论与参考

Spool 是 Agent 无关的编排宿主，主 Agent 是决策者，Worker 是执行者。当前系统已完成回合内持续编排和自动化授权的主要基础（除 DSH 主 Agent 的父级留言/代审缺口与敏感路径复核项外）；下一步最值得补的是结构化工作报告（含 `failed`）、独立 `Attention`、宿主可核验的候选证据、工作级聚合阶段和验收闭环。持久工作推进是独立的后续层，不应为此推翻现有实现。

外部参考为研究原型，以下按所读版本固定，不能据其文章推断尚未实现的能力：

- [DeepSeek Superagent 原型](https://github.com/deepseek-ai/dsh-superagent-prototype/tree/8c32a9dc5d72c033816c6a8110b37f40cf94fba4)。
- [减少人类注意力消耗的原则](https://github.com/deepseek-ai/dsh-superagent-prototype/blob/8c32a9dc5d72c033816c6a8110b37f40cf94fba4/docs/000-philosophy.md)。
- [领域模型：工作与执行者分离](https://github.com/deepseek-ai/dsh-superagent-prototype/blob/8c32a9dc5d72c033816c6a8110b37f40cf94fba4/docs/001-domain.md)。
- [授权分层、准入与渐进放权](https://github.com/deepseek-ai/dsh-superagent-prototype/blob/8c32a9dc5d72c033816c6a8110b37f40cf94fba4/docs/002-authorization.md)。
- [执行、输入交接与恢复](https://github.com/deepseek-ai/dsh-superagent-prototype/blob/8c32a9dc5d72c033816c6a8110b37f40cf94fba4/docs/003-execution.md)。
- [阶段优先级分类（stage.ts）](https://github.com/deepseek-ai/dsh-superagent-prototype/blob/8c32a9dc5d72c033816c6a8110b37f40cf94fba4/src/core/stage.ts)。
- [Worker 独立核查与报告约束（prompts/work.md）](https://github.com/deepseek-ai/dsh-superagent-prototype/blob/8c32a9dc5d72c033816c6a8110b37f40cf94fba4/prompts/work.md)。
