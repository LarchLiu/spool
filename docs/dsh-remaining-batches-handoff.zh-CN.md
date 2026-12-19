# DSH 剩余批次交接

更新日期：2026-12-19。历史基础提交：`22144cb2`（完整 `/goal` 提交于 `2f1beb6b`）；完整 `/goal`、完整 `/plan <message>` 与附件、以及 steering 的源码状态已更新，是否已提交或发布须核对当前 checkout 与安装版本。

本文将剩余工作拆成可单独交付、验证和回退的批次，供下一次实施直接接手。协议、授权与数据设计以 [DSH 原生 API 集成设计](dsh-integration-design.zh-CN.md) 为准；测试、缓存和临时目录规则以 [AGENTS.md](../AGENTS.md) 为准。下文的“拟议”接口和方案尚未实现，不能当成已有协议使用。

## 1. 接手时的完成基线

| 能力 | 当前状态 | 边界 |
| --- | --- | --- |
| 原生文本、thinking、工具流、审批／结构化问答、停止 | 已接线 | Go 直连 HTTP RPC／WebSocket；共享 Host，按 chat／session 隔离操作 |
| 模型、思考等级、权限、rename | 已接线 | 模型／思考先改本地草稿，发送或准备时应用；权限独立保存 |
| 图片／文件、Spool 语音消息 | 已接线 | 语音为录音 → ASR → 普通文本；不等于模型原生音频 |
| 普通整会话 fork、指定回复 fork | 已接线 | 不包含 side fork；原生历史是正文权威 |
| 归档／取消归档、外部会话发现／只读浏览／显式导入 | 已接线 | 不包含永久删除；Local 导入后才能继续 |
| DSH 原生 Skills 发现与调用 | 已接线 | 原生 slash 随普通消息发送，提交前重验；不等于 Spool Library Skills |
| DSH 原生命令 | 框架＋完整 `/plan`（短控制＋长工作／附件）、`/permission`、`/feedback`、`/compact`、完整 `/goal`（短控制＋长工作）已接线 | 仅 `/plan` 长工作接受图片／文件附件；`/export`、`/timeline` 尚未开放 |
| 运行中 steering | 已接线 | 精确输入／原生 turn 归属，accepted 不等于 consumed，未知不重放；Stop 仅清理所属 Run |
| DSH 原生队列编辑、side fork | 未接线 | 普通 Spool 队列和普通 fork 不等于这些能力 |
| DSH session-scoped MCP 桥接基础（批次 3） | 已接线（默认关闭，管理员显式启用） | 固定版本嵌入式 `--patch` 桥接（`0.3.0-rc.3`）、单路由双向鉴权、`agent.ctx.isolate('credentials')` 隔离挂载与真实 rc.3 凭据审计通过；不自动开放普通聊天产品能力 |
| Spool 内置 MCP／Code Mode、Library MCP／Skills | 未接线 | `validateDSHRequest`／`validateDSHInput`／`allowsAgentCodeMode` 仍拒绝普通聊天显式资源与内置能力 |
| DSH 工作流、子 Agent 产品接线、federation 委派 | 未开放完整支持 | 分项实现后再开放，不能合并解除门控 |
| 活跃回合断线续接、pending 交互重建 | 未接线 | 当前故障后尝试取消并确认，不自动重发 |

后续实施仍先检查 `git status` 和实际 HEAD，不覆盖并行修改。上表是源码能力状态，不代表已安装运行中的服务；不能据实现或提交状态声称用户当前安装包已更新。

### 必须保留的已修复行为

- DSH 仅精确放行 `0.3.0-rc.3`；上游固定 tag 为 `dsh-v0.3.0-rc.3`，commit 为 `181d6850adc0aee018af2e4d66def7f42f23e3be`。版本扩展须单独验证，不改成未来版本通配。
- 模型／思考选择不立即 POST `/agent/config`，不显示 Saving 或留下顶部占位；摘要显示模型名与实际思考等级，按内容自然测宽。目标模型 schema 未就绪时不能用旧模型 schema 放行执行。
- 新聊天或命令缓存缺失时，首次 `/` 按需自动准备；普通文本输入不提前创建会话。失败才提供 Retry，不能恢复成要求用户先点击“准备 Agent”。
- `commands_ready=false` 表示目录尚未发现；成功发现的空目录为 true。旧服务端缺字段不触发额外自动准备。GET 仅读取同作用域缓存，不调用可能恢复冷会话的 `commands/list`，独立 active 预检不能消除外部停用竞态。缓存缺失仅返回 Skills 与 false，由显式准备或原生命令执行重新发现；一次发现后仍 false 不循环。目录 GET 对网络、5xx、`409 + dsh_session_busy` 以 1 秒／3 秒有界重读两次，权限／其他冲突／无效目录不自动重试，`invalid_permission_catalog` 与 `dsh_source_rejected` 均优先按错误码排除重读及 Android 连接健康检查；准备成功后身份 GET 或可选目录复核失败不重放 Prepare。Host 关闭时清除目录缓存，不保留逐聊天的 Host 准备引用。普通 prompt 不同步等待可选命令目录发现，保留 `TestDSHCommandsOrdinaryPromptDoesNotWaitForDiscovery` 回归。
- 已绑定会话的校验与操作不依赖全局 `session/list`：目标 `session/projections` 先拒绝迁移、缺失及未知结果，再被动 follow 验证 v4／root／cwd／投影；执行前仍重验权限、generation、归档与空闲状态。全局列表只由外部会话的集中发现使用，复用现有缓存。已识别的 `migration-required` 仅保留头部与归档元信息，不进入可打开、导入或恢复的 Local 列表，不阻断当前格式会话，也不自动迁移。未知格式及不完整归档集合仍失败。归档写操作独立回读完整集合后合并同来源的单条内存观察，响应直接读导航投影；归档列表只读原生归档 ID 集合与受授权的已绑定元信息，并在同来源的串行缓存边界合并完整归档真值，不因全局发现失败沿用旧的未归档状态。两条 HTTP 路径均不触发全局发现。仅已确认当前格式的条目进入可恢复列表，未知格式不以零值当作可恢复；成功归档观察同步清除已被目标格式预检否定的迁移标记。缺少绝对 cwd 的旧格式条目仍保留身份与归档状态，但不用于 Local 展示。Local 分享模式若在发现期间变化，不发布不完整的可见性重建。完整发现替代观察，失败缓存保留有界上限，home 变化撤销旧观察。
- 原生命令的真实 wire 字段是 `agentId`：`commands/list` 使用 `{agentId}`，`commands/execute` 使用 `{agentId,line,submittedAttachments:[]}`。源码形参 `agent` 不能当成 wire 字段，`signal` 由 transport 注入。
- plan 留下的合法 `placement=context` 通知不会唤醒模型。准备、命令空闲检查和完成检查不能把它一律判为用户待执行消息；queued／steering／未知或损坏条目仍必须拦截。普通 Run 的 Stop 仅清理所属用户输入并保留 context；compact maintenance 的取消沿用自身完整队列清理契约。
- 命令缓存仅用于展示。执行前重读真实目录并检查 producer、来源、权限与空闲状态；结果未知不能自动重试或降为普通 prompt。
- 不增加 Spool 的 DSH 正文副本，不把原生 ID、home、凭据或 Host Cookie 暴露给客户端。生产沿用既有 DSH 环境，不自动安装、升级、登录、重置 profile 或启用实验插件；测试使用独立 home，不读取开发者的真实 provider 数据。

### 已有验证及实际限制

真实安装的 rc.3 已在隔离 home／cwd／session 中通过 DSHRunner 的命令发现、`/plan`／`/plan off`、`/permission`／`/permission read-only` 与 `/feedback` 执行及原生日志确认；真实 Spool HTTP 服务通过未准备目录 → Prepare → 原生来源身份 → `/permissions` 返回 `/plan [off]`、`/permission [preset]`、`/feedback <text>` → `/commands` 执行的短流程，无模型调用或模型回合。对应入口为：

- [Agent 安装包检查](../internal/agent/dsh_commands_test.go)：`TestDSHInstalledCommands`。
- [Workspace HTTP 检查](../internal/workspace/dsh_commands_test.go)：`TestDSHInstalledCommandsHTTP`。

2026-12-18 批次 1A 第一子批（通用原生命令路由框架 + `/permission` + `/feedback`）完成后，已运行并通过：
- `internal/model`、`internal/agent`、`internal/workspace` 三包无过滤普通测试与 `go vet`；`internal/agent` 与 `internal/workspace` 的 `TestDSH` 定向 `-race`；以及基于本机 `/Users/alex/.local/bin/dsh`（`0.3.0-rc.3`）的 `TestDSHInstalledCommands` 与 `TestDSHInstalledCommandsHTTP`（`-count=1`）。
- Web 非浏览器命令测试 33 例、真实 Chrome 浏览器发现／准备回归、`bun run --bun --cwd web check` 与 `make web` 生成资源构建。
- Android `sync-web-ui.mjs --text-only`／`--check`（170 项）及 API 26／35 上 `MainActivityDSHCommandsTest` 与 `NativeComposerCommandsTest`。

详细历史验证范围见设计文档第 13 节。上述结果不代表外部真实模型、当前运行中的用户服务、Desktop 原生包装或 Android 真机已经验收。

## 2. 批次顺序与依赖

| 批次 | 交付目标 | 前置条件 | 何时可独立交付 |
| --- | --- | --- | --- |
| 1A | 补全原生命令框架与逐项核实的命令 | 当前基线 | 每个 producer 完成真实协议和三端验证即可开放 |
| 2A | steering 与队列状态／编辑 | 当前基线；与 1A 共用生命周期变更需协调 | 投递、消费、编辑、停止语义均可确认 |
| 2B | side fork | 普通 fork 基线 | side 身份、历史关系和隔离验证完成；不强依赖 MCP |
| 3 | session-scoped MCP 桥接基础 | 明确装配方案及 Host 启用流程 | 能证明两个 session 工具隔离、授权失效与清理 |
| 4A | Spool 内置 MCP／Code Mode | 批次 3 | 生产 dispatcher、授权与审批贯通，能力逐域开放 |
| 4B | Library MCP／Library Skills | 批次 3；Skills loader 依赖可用的 Code Mode 路径 | 按 transport／资源类型逐项开放 |
| 5A | DSH 原生子 Agent 产品接线 | 可靠的子树归属与生命周期 | 任务卡、审批、选模和停止不串 root／child |
| 5B | Spool 工作流与 federation | 所需的 4A 能力；可验证的工作流隔离 | 各工作流和协议协商分别通过，不一次全开 |
| 6 | 活跃回合恢复与 pending 交互重建 | 稳定的会话、队列、交互状态机 | 不重放副作用，能够确认缺口与所有权 |
| 独立候选 | 永久删除、原生音频、CUA、OAuth／连接器、远端 Host 等 | 各自独立契约 | 不计入当前可承诺的交付范围 |

1A 的通用路由、permission／feedback 与 compact 已完成；下一次可接 **1A 剩余独立命令** 或推进 2A／2B。MCP 先做批次 3 的最小隔离原型，验证通过后再接 4A／4B。1A 中会启动长任务的 goal 操作与 2A／后续生命周期工作协调，不能因共用 `commands/execute` 就全部按无模型控制处理。

## 3. 批次 1A：补全原生命令

### 交付与拆分

批次 1A 已落地按已核实 producer（`definitionId`）驱动的通用路由表、`SlashCommand.argumentPolicy` 增量响应契约、三端命令展示及参数预检，以及 `/plan`、`/permission`、`/feedback` 三项短控制命令。随后完成 `/compact` 独立子批：`executionMode="operation"`、202 接管、公开操作身份与 Stop、原生 maintenance 收敛、全终态历史刷新和三语菜单；不创建普通模型 Turn，不重放模型／权限配置。其余候选仍保持白名单门控，不能将所有注册命令原样执行。

命令菜单名称、说明与参数占位提示已支持中文／英文／日文；服务端通过既有 `displayName` 发布稳定展示名，三端本地化，实际命令 token 不变。未知原生说明及 Skill 自定义名称／说明保留原文；Android 生成器显式纳入动态命令词条。补充验证通过 Agent 无过滤测试与 vet、Workspace 命令回归、Web 30 例与真实 Chrome 三语菜单，以及 Android API 26／35 两类共 108 例和 170 项生成资源一致检查。

以下候选在 rc.3 发布包源码中存在注册；permission／feedback 已随第一子批完成，compact 随后完成独立接线及隔离真实安装包验收，其余候选**仍未通过 Spool 验收**：

| 候选 | 上游 producer／依据 | 当前状态与实施要点 |
| --- | --- | --- |
| `/permission [preset]` | `@deepseek-ai/dsh-permission-presets` | **已完成**（`optional_token`，`refreshState=true`）：无参数读当前预设且不重放配置；完整单行目录 key 可含内部空白；写入前 CAS 清除旧权限覆盖，失败不恢复；成功确认后回读真实权限并同步可持久化选择，三端通过完整 chat GET 与 `updated_at` 协调刷新权限按钮 |
| `/feedback <text>` | `@deepseek-ai/dsh-command-feedback` | **已完成**（`required_text`，`recordInput=false`）：仅写本地 `feedback/record` 日志，无模型回合；确认阶段强制校验 `command/run` 无 `args`；公共回执脱敏原生 `session.id` 与 `Anonymous user` ID |
| `/compact` | `@deepseek-ai/dsh-command-compact` | **已完成**：无参数／附件，独立 202 operation 与公开 Stop 身份；原生调用仍 blocking，maintenance 可调用摘要模型；10 分钟执行与独立 10 秒取消确认；成功／失败／取消／未知均刷新权威历史，清理未确认保持写入门控；`dsh-compact-v1` 仅门控该目录项，旧端保留既有命令 |
| `/goal` 及各子操作 | `@deepseek-ai/dsh-command-goal` | **已完成**：查看／`clear`／`pause` 走 `POST /commands` (`execution_mode="operation"`)；`<objective>`／`edit <objective>`／`resume` 走 `POST /messages` 完整原生 Goal Run，支持多轮自动续跑归属、实时流式／审批、mid-turn steering、Stop 暂停与队列清理收敛、无原生 Turn 编辑回执；独立协商 `dsh-goal-work-v1`（仅带 `dsh-goal-v1` 的旧端自动降级为 `goal_control`）；DSH 不回退 Spool 本地 goal |
| `/plan <message>` 及附件 | `@deepseek-ai/dsh-plan-mode` | **已完成**：无附件空参数／精确 `off`（区分大小写）继续走 `POST /commands` 短控制，`/plan off` 拒绝附件；带正文（非 `off`）或带附件走 `POST /messages` 原生 Plan Work Run，核验实时 `input.attachments===true`，按原顺序提交内联 base64 图片与 `uploadFileBinary` 文件 receipt，确认 `plan/mode {active:true}` 与唯一 `agent/inbox/spliced` 用户输入 ID，支持流式输出／审批／mid-turn steering 与 Stop 清理；独立协商 `dsh-plan-work-v1`（旧端自动降级回 `optional_off`／`[off]`） |
| `/export` | `@deepseek-ai/dsh-session-log-export` | **待实施**：命令回执与实际文件下载是两步；需受控下载代理、所属 chat 校验、大小限制及三端保存／分享，不把文本成功回执当成下载完成 |
| `/timeline …` | `@deepseek-ai/dsh-timeline` 的命令注册 | **待实施（依赖门控）**：涉及文件读取和任务树导入／继续；先记录契约与依赖，放到子树／恢复能力具备后再开放，不能按无副作用控制执行 |

后续子批继续按“export”独立审阅和验收；timeline 保留依赖门控。compact 与 goal／plan 长工作已完成，但只有客户端声明对应专属能力、有效目录实际存在且授权／来源／空闲复核通过时才执行。202 不是完成；丢失回执只读恢复，不自动重放，操作状态不承诺跨 Spool 重启持久化。

compact 子批验证通过：受影响三包 Go 普通测试、最终 Agent 全包与 Workspace DSH 定向检查／race／vet；真实 rc.3 在隔离 home 和 loopback 模型中验证空历史、超过 30 秒的摘要、原生 surface 替换、取消收敛和历史重新打开；Web 相关行为测试、typecheck、build 与 Chrome 的提交／Stop／零 Turn 历史刷新；Android transport、重新生成 AAR、相关 API 26／35 UI 与生成资产一致性。两端语音模式下 Stop 均保留可用且不丢录音／草稿。未验收外部真实模型、Desktop 原生包装或 Android 真机／APK，未替换运行中的服务；完整范围见设计文档第 13 节。

### 改动入口

| 位置 | 后续子批需处理的边界 |
| --- | --- |
| [internal/agent/dsh_commands.go](../internal/agent/dsh_commands.go)、[dsh_compact.go](../internal/agent/dsh_compact.go) | 已具备 producer 路由、短控制确认与独立 compact 执行／日志关联／maintenance 取消；后续 producer 不得绕过实时目录、来源租约和结果未知不重试 |
| [internal/workspace/dsh_commands.go](../internal/workspace/dsh_commands.go)、[dsh_compact.go](../internal/workspace/dsh_compact.go) | 短控制保留同步权限持久化；compact 独立接管租约／执行槽／shutdown 等待，通过 Chat／SSE 发布操作和有界终态；保留严格解析、授权复核、旧端过滤与结果未知不重试 |
| [web/src/use-dsh-commands.ts](../web/src/use-dsh-commands.ts)、[web/src/slash-command-menu.tsx](../web/src/slash-command-menu.tsx)、[web/src/main.tsx](../web/src/main.tsx) | 已消费服务端 `argumentPolicy`、安全展示原生文本，并在命令成功后 GET 完整 chat 按 `updated_at` 协调状态；后续引入新策略或下载／异步结果时按增量契约扩展 |
| [Android NativeSlashCommand](../android/app/src/main/java/com/cloudgeek/spool/android/NativeSlashCommand.java)、[MainActivity](../android/app/src/main/java/com/cloudgeek/spool/android/MainActivity.java) | 已同步完整预设参数校验、按命令展示图标／名称／描述，并在命令成功后 GET 完整 chat 按 `updated_at` 协调状态；后续新命令类别同步保持三端一致 |
| [internal/model/slash_command.go](../internal/model/slash_command.go)、[web/src/types.ts](../web/src/types.ts) | 已增量发布 `argumentPolicy`、compact 的 `executionMode` 和独立 operation／终态字段；旧服务端短命令缺 policy 回退 `optional_off`，未知 policy／mode fail-closed；新请求字段仅在实际使用功能时发送 |

### 原生命令出口条件

1. 命令不存在、producer 被替换、同名 Skill／插件、别名遮蔽、失效缓存均不能绕过真实目录。保留 exact scoped name 优先及实际 NativeName 路由。
2. 空参数、非法参数、正文、多行、附件按每项已核实契约处理；新增可选请求字段在不用时省略，不能破坏旧服务端。
3. 参数正确性同时对照生成的 wire 描述符与真实安装包；mock 不再独立充当原生支持证据。保留原生 `recordInput:false` 语义，不能为便于日志匹配而补存 feedback 等命令参数。
4. 控制、模型任务、状态变更、下载等返回分别可确认；`command/done` 仅代表 handler 已结算，不能据此断言其发起的所有后台工作都已结束或日志已 flush。长任务支持停止并记录结果未知，不自动重试。权限和历史有变更时刷新对应权威状态。
5. 真实 Spool HTTP 至少验证目录发现与一项命令执行；Web 生产 Main 和 Android 分别验证名称／描述／参数／结果，不能把所有命令都显示为“计划模式”。

### 完整 `/goal` 子批的最终边界

固定 rc.3 的 producer 为 `@deepseek-ai/dsh-command-goal`；wire 沿用 `commands/execute {agentId,line,submittedAttachments:[]}`，实际子操作是 `show`／`clear`／`pause`／`create`／`edit <objective>`／`resume`，控制词忽略大小写；Spool 本地 goal 的 `stop`／`off`／`reset` 等别名与 4000 字符限制不适用于 DSH（如 `/goal stop` 在 DSH 中为创建目标 `"stop"`）。DSH 客户端优先使用原生命令目录，旧 `/goal` 专用 endpoint 明确拒绝 DSH；其他 backend 保持原路由。

执行按操作类型分流：

- **短控制（`show`／`clear`／`pause`）**：继续走 `POST /chats/{id}/commands` (`execution_mode="operation"`)，复用 202 operation／UUID／Stop／终态发布机制，通过 `command/run`、`command/done` 与 `goals/get` 核对状态，零模型 Turn。
- **长工作（`create`／`edit <objective>`／`resume`）**：走 `POST /chats/{id}/messages` → `DSHRunner.Run` 的原生 Goal Run 分支，享有实时流式输出、`ApprovalHandler` 审批／问答、配置选项应用与运行中 mid-turn `Steer`。提交后严格关联 `command/run` 与 `command/done` 之间持久化的 `goal/change` 事件确认真实目标变更，避免快速首轮推进的 `goals/get` 竞态。
  - 若 `edit` 发生在 `paused`／`blocked`／`active(disarmed)` 目标上，保留 `disarmed` 且不启动模型轮次，确认空闲后返回 `CommandResult{Kind:"goal"}` 回执且不创建虚假 `completedTurn` bridge。
  - 若操作将目标武装（`create`、`resume`、`active(armed)` 上 `edit`、`complete` 上隐式 `create` 的 `edit`），Runner 追踪该 `goalId` 在 `goalStartSeq` 之后产生的所有 `source.kind=="goal"` 原生轮次与 `agent/inbox/spliced` goal 队列项，持续流式跟随直至 `session/state` 空闲且 `goals/get` 不再为 `active+armed`（二次空闲复核），结算全部归属的 `NativeTurnIDs` 并附带脱敏后的终态提示（如 `Goal completed.`／`Goal paused.`／`Goal blocked (...)`）。
  - **Stop 收敛**：`cancelRunSession` 对 Goal Run 先调用 `goals/pause {agentId, ref:{id,revision}}` 解除自动武装，再取消当前 session 并清理本 Run 归属的 user/goal 队列项（必要时补读持久日志确认无 `rpcId` 队列项归属），最终确认 `session/state` 空闲且目标非 `active+armed`；未确认则保持该 chat 的 `cleanup_unverified` 写入门控且不自动重放。

能力协商保持完全向后兼容：服务端对同时声明 `dsh-goal-v1` 与 `dsh-goal-work-v1`（流参数 `dsh_goal_work=1`）的新端返回 `argumentPolicy="goal"` 与完整提示；对仅声明 `dsh-goal-v1` 的旧端降级返回 `argumentPolicy="goal_control"` 与 `[clear|pause]`，防止旧端目录校验失败；对无 `dsh-goal-v1` 的旧端继续隐藏 goal 目录项与状态。三端（Desktop/Web/PWA 共享前端源与 Android `NativeSlashCommand`／`MainActivity`／`spoolnet`／`NativeText`）已全部对齐。

### 完整 `/plan <message>` 与附件子批的最终边界

固定 rc.3 的 producer 为 `@deepseek-ai/dsh-plan-mode`；上游 `parseCommand` 与 `dsh-plan-mode` 对 `off` 区分大小写：

- **短控制（无附件空参数／无附件精确 `off`）**：继续走 `POST /chats/{id}/commands`，零模型 Turn。`/plan off` 携带任何附件时前后端与原生 handler 一致拒绝。
- **长工作（带正文且非 `off`，或无正文但带附件）**：走 `POST /chats/{id}/messages` → `DSHRunner.Run` 原生 Plan Work 分支，享有实时流式输出、`ApprovalHandler` 审批／问答、配置选项应用与运行中 mid-turn `Steer`。
  - **附件契约（与 `session/prompt` 区分）**：提交前先复核实时 `commands/list` 返回的 `input.attachments===true`。`submittedAttachments` 保持原提交顺序：图片编码为内联 base64 `{type:"image",mediaType,data,name?}`（rc.3 命令 file-receipt resolver 拒绝 image receipt），普通文件走 `POST /api/session/uploadFileBinary`（省略 `mediaType`）获取 receipt 后提交 `{type:"file",receiptId}`。其他原生命令与 Skill 继续拒绝附件。
  - **日志确认与归属**：校验 `command/run` 与 `command/done` 之间持久化的 `plan/mode {active:true}` 与 `agent/inbox/spliced (target:"next-step")`，提取唯一插入的 `user` 消息 ID（`planRootID`，`source:{kind:"user"}` 无 `rpcId`），统一接入 `dshActiveRun.inputForMessage` 与多轮归属。
  - **Stop 收敛与门控**：`cancelRunSession` 在 `commands/execute` 返回前发生取消时通过持久日志恢复唯一归属 `planRootID` 并精准清理，保留合法 `placement=context` 通知；若存在未知写入或清理未确认，chat 保持 `cleanup_unverified` 门控且不自动重试。
- **能力协商与旧端兼容**：新端声明 `dsh-plan-work-v1`（流参数 `dsh_plan_work=1`）时，服务端发布 `argumentPolicy="plan"` 与 `argumentHint="[off|<message>]"`；未声明的旧端自动降级返回 `argumentPolicy="optional_off"` 与 `[off]`。三端（Desktop/Web/PWA 共享前端与 Android `NativeSlashCommand`／`MainActivity`／`spoolnet`／`NativeText`）及三语本地化已对齐。

## 4. 批次 2A：steering 与队列

目标是让运行中的普通 DSH chat 可确认地追加 steering，并在产品中区分 Spool 待发队列与 DSH 已接受的原生队列。**现有 Spool 普通消息排队、编辑、排序、取回和删除已支持 DSH**，见 [message_queue.go](../internal/workspace/message_queue.go) 的 `queueWhileRunningContext`／`editQueued`／`moveQueued`／`queueResponse`。这是随进程存活的 Spool 内存队列，不是持久化的 DSH inbox；当前回合成功后才启动下一条，停止／失败保留待发队列，不能把它重写为待新增能力。

运行中 steering 已接线：[Runner.Steer](../internal/agent/dispatch.go) 分发至 [DSHRunner.Steer](../internal/agent/dsh_steer.go)，普通活跃 chat 通过 `session/prompt(mode:"steer")` 追加输入。Spool UUID → 固定 requestId → 原生 item/message ID → 消费所属 turn 的映射不依赖正文；accepted／claim 不等于消费，只有持久 `user/message` 确认 consumed。Run 使用确证拥有的多 turn 集合，不按最后历史 turn 结算。

Stop 先关闭新投递并等待已入场 RPC，再取消该 session、移除属于当前 Run 的用户队列项，保留 context，确认 running／用户队列／pending 收敛。不确认则 `cleanup_unverified` 门控，未知不重放、不自动回队；仅确证拒绝或安全移除的输入可回 Spool 队列。共享 Host 和其他 chat 不受普通 Stop 影响。

Workspace 复用来源用户、input actor、voice receipt、grant 暂停／结算，取消后最终 `SteeringEvents` 按 ID 幂等应用。receipt 元数据保留 steering ID → 原客户端 correlation，并以 chat／session／actor／native item 联查恢复最终与重载的 `client_message_id`。缺少可见 root 的未知输入使用进程内仅展示 anchor，不回队、不新增崩溃后正文恢复；安全恢复的多条输入保持原提交顺序。内部 `NativeTurnIDs`／`SteeringEvents` 不进入 JSON 请求；投影修订为 4，精确历史回执可修复已消费 actor／voice 和旧 pending 展示。两端复用 steering capability 和既有发送／pending／Stop UI，控制命令和 Skill 不穿过 mid-turn 文本通道。

历史重读将普通 journal cursor 前进与 surface 替换分开：完整投影才提供内部 session／cursor／owned replacement 序号，partial 不提供证据；这些字段不进入 JSON，也不保存正文。完成结果的有界 bridge 在 exact terminal 与正文覆盖后退休；可信来源／session 切换或 final cursor 之后的 owned surface 替换可提前使其失效，避免旧正文复活。Owner 缺失本身不证明压缩，不能向无 anchor 快照补造旧正文；取消后的完整重读成功时保留 Runner 最终 cursor，不以较早 live callback 的状态冒充最终边界；重读／投影失败的分支不能声称已有可信 final proof。

剩余的**原生 inbox 编辑**是独立子批：`session/updateQueue` 目前只用于取消清理，不是用户编辑入口。后续需验证编辑／删除与消费并发的结果、两套队列身份、context 不误删、来源授权和双 chat 隔离；不能把已接受的原生输入放进可编辑 Spool 队列。MCP、side 和完整后台目标工作仍门控。

## 5. 批次 2B：side fork

基于已有普通／指定回复 fork 增加独立的 side 操作，使用已核对的 `session/fork` 与 `origin:'side'`，不能静默回退成普通 fork。

主要入口为 [dsh_sessions.go](../internal/agent/dsh_sessions.go) 的 `ForkNativeSession`／`dshSourceSnapshot`、[session_dsh_fork.go](../internal/workspace/session_dsh_fork.go) 的 `forkDSHChat` 和 [server.go](../internal/workspace/server.go) 的 fork 请求解析。当前请求没有 side 字段，源检查、目录过滤和创建后目标验证均只接受 root；仅增加 `origin:'side'` 会被后验检查拒绝。

需要明确 side 的产品身份、父会话关系、创建截点、导航归属和关闭／归档行为；当前普通 root 过滤、外部导入和原生事件路由也要评估。只有经过服务端验证的父子关系才可显示，不能把所有带 `parentSession` 的记录当成 subagent。

复用普通 fork 的来源 home／cwd／历史 revision 检查、回复到原生 seq 映射和部分成功恢复。side 获得独立执行租约与后续授权，不复制审批或 grant。创建失败但原生可能已创建时保留可恢复身份，禁止重放创建或自动删除。

出口条件：普通 fork 既有行为不变；side 的 origin、父子关系和继承前缀可回读验证；源 chat／side 并发、停止、归档不串状态；Web／Desktop 和 Android 动作语义一致，新请求字段只在执行 side 时发送。

## 6. 批次 3：session-scoped MCP 桥接（已完成）

### 已落地的装配契约与实现

rc.3 的 `mcpManager.watch/restart/probe` 是 Remote，`mcpManager.register` 是宿主插件 API，不能虚构 HTTP register，也不能向全局 profile 写入单会话资源和凭据。批次 3 已基于 DSH `0.3.0-rc.3` 原生隔离原语完成固定版本、管理员显式启用的 session-scoped MCP 桥接基础（详见主设计第 10 节）：

- **嵌入式桥接组件**（`internal/agent/dshbridge/`：`package.json`、`bridge.patch.yml`、`index.mjs`）：通过 Go `//go:embed` 随二进制打包，`engines.dsh: "0.3.0-rc.3"` 锁定版本；管理员启用后通过 launcher 参数 `--patch <temp>/bridge.patch.yml` 只读叠加，不触碰 `$DSH_HOME/cordis.patch.yml` 或 profile 全局 patch，Host 退出即清理临时目录。
- **单路由双向鉴权与凭据隔离**：仅暴露 `/api/spool/mcp-bridge`（`auth: 'required'`＋`owner` principal＋恒定时间比对每 Host 随机 `X-Spool-Bridge-Secret`；环境变量在模块加载时立即擦除防止子进程继承）。通过 `createRequire(profileContext.installAnchor)` 同图解析 `@deepseek-ai/dsh-mcp-client`（`McpClientHost`），在 `agent.ctx.isolate('credentials').isolate('mcpClientHost')` 下使用纯内存 `CredentialProvider`＋`${credential:SPOOL_SECRET_<随机hex>}`＋`expandTemplates: true` 挂载，实现每 session 独立作用域与自动 `[redacted]` 脱敏。
- **Go 运行时控制器与管理员开关**：[dsh_mcp_bridge.go](../internal/agent/dsh_mcp_bridge.go) 提供握手校验、`ReuseKey()` 计算、`DSHSyncSessionMCPs`／`DSHSessionMCPStatus`／`DSHUnmountSessionMCPs` 与 `cleanup_unverified` 门控；[management.go](../internal/workspace/management.go) 与 [runtime.go](../internal/workspace/runtime.go) 新增默认关闭的持久化管理员开关 `Settings.DSHMCPBridgeEnabled`（`dsh_mcp_bridge_enabled,omitempty`）与 `Service.SetDSHMCPBridgeEnabled`。基础文本与普通命令不依赖桥接启用或可用。
- **保留防线**：[validateDSHRequest](../internal/agent/dsh_runner.go)、[validateDSHInput](../internal/workspace/dsh.go) 与 [allowsAgentCodeMode](../internal/workspace/agent_code_mode.go) 保持拒绝普通聊天内置 MCP／Code Mode 与 Library MCP／Skills，未提前开放批次 4A／4B 产品能力。

### 批次 3 验收状态

已在 Fake Host、生产 `agentMCPRuntime` 与本机真实 `0.3.0-rc.3` 隔离环境中全部通过（`TestDSHMCPBridge*`，含 `-race`，详见主设计第 13 节）：双 Session A／B 强隔离（含同 `serverName`、`eager`／`on-demand` `load_tools`、`stdio` 隔离）、幂等复用、运行中拒绝、`CredentialRevision` 空闲替换、与生产 `agentMCPRuntime` 对接及撤销收敛、失败回滚零残留、`fork`/`resume` 不隐式继承、零全局 patch 污染及隔离 `$DSH_HOME` 全量原生持久化文件凭据零泄漏审计。

本批完成仅表示桥接基础可用，尚不表示 Wiki、会议、管理员能力或 Library 资源已对普通聊天开放。

## 7. 批次 4A／4B：内置能力与 Library

### 4A：Spool 内置 MCP／Code Mode

从普通用户 chat 开始，将真实 DSH 工作关联到现有 grant 和 capability dispatcher，再按能力域开放。主要入口为 [agent_code_mode.go](../internal/workspace/agent_code_mode.go) 的 `allowsAgentCodeMode`／`codeModeSession`／`callCodeModeCapability`、[agent_mcp.go](../internal/workspace/agent_mcp.go) 与各领域能力实现。

当前 `allowsAgentCodeMode` 明确排除 DSH，移除该判断会同时涉及项目、会议、管理员、federation、父子消息等能力发现，不能仅靠这一行启用全部能力。保持原有用户确认、schema、revision、request_id 和审批规则；plan 与只读约束必须依据 DSH 真实状态，不能借用其他 backend 的权限标签。

验收以真实 production dispatcher、真实 grants／存储／审批为主，覆盖跨 chat／turn／用户、撤销与 commit 竞争、只读计划模式和过期调用；保留少量 MCP／JavaScript transport 集成测试，不为每项业务断言新建 guest。

### 4B：Library MCP 与 Library Skills

复用 [library.go](../internal/workspace/library.go) 的资源选择／revision、[agent/library.go](../internal/agent/library.go) 的运行时资源身份，以及 [library_skill_code_mode.go](../internal/workspace/library_skill_code_mode.go) 和共享资源选择 UI。[agent/library_mcp.go](../internal/agent/library_mcp.go) 可参考启动就绪和失败处理，但其 Codex／Claude 协议路径不能直接用于 DSH。按 HTTP／stdio／SSE 的已验证支持分别发布能力，不能一个 `library_mcp=true` 代表所有 transport。

Library Skills 优先沿 MCP-backed loader 按需读元信息／文件；当前 `codeModeLibrarySkillTurn` 仅接受普通 ACP 活跃回合，须通过明确的通用适用条件扩展 DSH，同时保留活跃 prompt、用户选择、禁用／删除资源与 revision 的重验。原生 Skills 的 `/name` 路由继续独立，不能把整个 Skill 正文拼进普通用户 prompt。

验收包括显式／项目默认选择、缺失／禁用资源不静默消失、同名冲突、凭据更新、资源卸载、fork／resume 的重新授权、三端选择与旧服务端兼容。只有该类型端到端通过，才解除对应输入拒绝并发布对应能力。

## 8. 批次 5A／5B：子 Agent、工作流与 federation

### 5A：DSH 原生子 Agent

先证明 child 属于当前 root、当前 Host 和来源，再接任务卡、child 状态／输出、审批路由、用户中断和独立选模。DSH 自己能运行工具或子 Agent，不代表 Spool 已有可操作的子树产品支持。当前 [dsh_events.go](../internal/agent/dsh_events.go) 没有 child → root 授权路由，[dsh_projection.go](../internal/agent/dsh_projection.go) 对若干 subagent／team／tool-workflow 日志名的识别也未形成任务控制；接线后可复用 [live_tasks.go](../internal/agent/live_tasks.go) 的共享任务投影。

child 输出不能追加 root reply，未知 child 审批不能投给当前前台 chat；`interruptByUser` 回执只表示已发信号，停止必须继续确认。父回合完成时要跟踪属于本次工作的 child，不能提前释放资源或结束授权；同时保持其他 chat／无关 child 运行。原生 `session_send_message` 是模型工具，不能虚构独立 Remote 发送接口。

### 5B：Spool 工作流与 federation

分别处理自动化、项目插件／Wiki、会议／摘要、看板上下文、委派和 federation；每项列出实际依赖的系统提示、读写目录、MCP 资源、回调与身份。当前请求防线同时保护这些不同工作流，不能一次移除 DSH 的统一拒绝分支。

需要 `StageReadOnly` 或可写目录隔离的流程，必须有可验证的执行策略；DSH preset 不等于 Spool 的强制隔离。federation 还需独立协商 DSH backend、动态配置和能力，处理远端来源身份、配置默认省略、审批归属和协议不兼容；不伪装 Codex／Claude。

已知目标发现与准入差异：当前 [local_delegation.go](../internal/workspace/local_delegation.go) 的 Agent 列表可能按启用／安装状态列出 DSH，`delegateLocalAgent` 也未提前排除，但 child 的 `agent_delegation` 来源最终会被 DSH 输入检查拒绝。本批需对齐目录与前置准入，不能把“可列出”视为“可执行”。[federation_agents.go](../internal/workspace/federation_agents.go) 的远端目录与委派另有限制；用户从 DSH 父会话手动投递远端 Codex／Claude 的通用入口不等于 DSH 模型自主委派，也不等于 DSH 可作为目标。

出口条件分别覆盖工作流开始／完成／取消回调、父子等待、跨用户／项目消息、失联、重复请求、旧对端拒绝和授权终止。只开放已通过的工作流，普通 chat 的文本／命令不因此依赖远端服务。

## 9. 批次 6：高级恢复

目标是在可确认的原生状态上恢复观察和交互，而不是遇到断线就重新发送。沿 [dsh_transport.go](../internal/agent/dsh_transport.go)、[dsh_events.go](../internal/agent/dsh_events.go)、[dsh_runner.go](../internal/agent/dsh_runner.go) 与 [dsh_history.go](../internal/workspace/dsh_history.go) 实施。

当前已有能力是历史重开、使用已有 native session 准备下一次输入，以及空闲后的按需重连；已有 ID 恢复失败不静默创建替代 session。`Resume:true` 不代表活跃回合自动续跑。[store.go](../internal/workspace/store.go) 的 `SetInterrupted` 会在 Spool 启动时结算遗留 running 状态；`cleanup_unverified` 会阻止当前 runner 对该 chat 继续执行。生产 Host 沿用用户环境，Spool 不主动启用自动续跑，也未强制关闭用户自行安装启用的上游组件，不能宣称已控制其全部后台行为。

需要分别设计 mux 断线但 Host 存活、Cookie 撤销、Host 重启、Spool 重启和原生持久化缺口。重新交换认证并建立新 generation 后，先读取持久历史水位、运行状态、输入身份与 pending 交互，再决定恢复观察、重新发布可回答卡片或报告结果未知。旧 generation 的答案全部失效；emit 本身不能作为可回放日志。

出口条件：已接受 prompt、命令、审批和 CUA 输入均不自动重发；完成／失败／取消都有终态；历史缺口不靠正文副本补造；pending 卡片不重复回答；两个 chat 恢复互不串路由；拥有的进程退出后才清临时文件。实验性自动续跑是另一项能力，不随断线恢复启用。

## 10. 暂不承诺的独立候选

| 能力 | 接手前必须补齐的契约 |
| --- | --- |
| 永久删除 | 原生删除／子树／引用与附件的语义、失败恢复和 Spool 元数据一致性；不直接删原生存储文件 |
| 模型原生音频 | 输入／输出格式、模型能力、上传／历史／播放、费用与停止；ASR 文本已支持不构成证据 |
| CUA | macOS／Windows 宿主权限、审批、截图、同一物理桌面仲裁和取消；Android 只作为远程客户端 |
| MCP OAuth／官方连接器 | 独立身份与明确授权流程；不能自动复用 Spool Library 账号或 probe 时发起登录 |
| 远端 DSH Host／多 home | TLS、版本与宿主身份、信任、所有权、来源绑定和跨实例隔离 |
| timeline 导入／实验性自动续跑 | 文件／子树／继续运行的完整副作用与恢复契约；不顺带打开实验插件 |
| rewind／任意版本兼容 | 当前无可直接开放的 rewind；旧 origin 或相近版本不能替代实际 API 证据 |

## 11. 验证入口与交付要求

以下命令是接手后的检查入口，按实际改动选择，不要求每批机械执行全部检查。命令从仓库根运行；Make 检查已通过 wrapper 隔离 scratch，其他命令显式使用 wrapper。

```sh
export PATH="$HOME/.bun/bin:$PATH"

# Go 迭代：先相关用例，再受影响包无过滤；不默认全仓。
make test-go GO_PACKAGES='./internal/agent ./internal/workspace' GO_TEST_FLAGS='-run TestDSH'
make test-go GO_PACKAGES='./internal/agent ./internal/workspace'
make vet-go GO_PACKAGES='./internal/agent ./internal/workspace'
# 队列、连接、停止、grant／子树生命周期变化时增加相关 race。
make test-race GO_PACKAGES='./internal/agent ./internal/workspace' GO_TEST_FLAGS='-run TestDSH'

# 使用实际已安装、受支持的 DSH 绝对路径；检查自身隔离 home，不调用外部模型。
SPOOL_DSH_TEST_BIN=/absolute/path/to/dsh make test-go \
  GO_PACKAGES='./internal/agent ./internal/workspace' \
  GO_TEST_FLAGS='-run TestDSHInstalledCommands -v -count=1'

# 命令／准备相关 Web 测试；test-web 会重新编译 fixtures。浏览器用例需要 CHROME_BIN 与可用 Playwright。
make test-web WEB_TESTS='./test/dsh-commands.test.mjs ./test/dsh-preparation.test.mjs'
CHROME_BIN=/absolute/path/to/chrome make test-web \
  WEB_TESTS='./test/dsh-preparation-browser.test.mjs ./test/dsh-command-discovery-browser.test.mjs'
sh tools/run.sh dsh-web-check bun run --bun --cwd web check
# 需要刷新 Desktop／Web 资源时运行；不借用其他 source tree 生成物。
sh tools/run.sh dsh-web-build make web

# Android 测试环境和既有 AAR 就绪时使用 scoped Gradle；资源变化另做生成／检查。
sh android/tools/run.sh sh android/tools/gradle.sh :app:testDebugUnitTest \
  --tests '*MainActivityDSHCommandsTest' --tests '*NativeComposerCommandsTest'
sh android/tools/run.sh bun android/tools/sync-web-ui.mjs --check

git diff --check
```

浏览器测试必须配置仓库测试所需的 Chrome／Playwright，使用自有 profile；未运行或跳过就写明，不能以 fixture、源码断言或 type check 代替真实应用验证。新增功能从真实安装包验证最小链路，必要时使用本地模型 fixture；外部真实模型和真实用户数据不作为默认测试依赖。Android 按受影响类检查 API 26／35，涉及平台能力时再增加相应环境验收。

保留标准 GOCACHE／GOMODCACHE／Gradle 缓存与 caller override，不创建任务专用缓存。临时 app data、provider home、浏览器 profile 和辅助进程全部归当前 run 所有，停止并等待进程后清理；诊断只留最新必要内容到 `build/artifacts/<task>/`。不清历史目录或其他任务的数据。

涉及客户端时，Desktop 与 Web/PWA 共用前端源码和本 checkout 的生成资源；Android 同步原生模型、菜单、图标和文案。修改 `locales/en.json`、`locales/ja.json`、`locales/zh-CN.json` 后通过既有同步工具生成 NativeText 并检查，不手改生成文件补差异。菜单浏览器验证保持短流程，协议／权限组合放后端测试。

每批交付说明应包含：用户可见变化、实际开放的能力与保留门控、API／数据契约及旧客户端行为、三端对应改动与剩余差异、实际测试范围／失败／跳过、运行中服务是否更新。更新本 handoff 的状态和主设计中的最终契约；不把实现日志追加到 README，也不把本文的计划当作已完成能力。

## 12. 下一次实施的起点

批次 1A 的通用命令、完整 `/plan`（含正文与附件）、`/permission`、`/feedback`、`/compact`、完整 `/goal`（短控制＋长工作），运行中 steering，以及 **批次 3（DSH session-scoped MCP 桥接基础）** 已完成接线与真实 `0.3.0-rc.3` 验收。下一次可选接手项：
- **继续 MCP 主线（推荐：批次 4A → 4B）**：基于批次 3 的 `DSHSyncSessionMCPs`／`DSHUnmountSessionMCPs` 与 `Settings.DSHMCPBridgeEnabled`，先在批次 4A 逐域接入普通用户 chat 的 Spool 内置 MCP／Code Mode（复用 `agentMCPRuntime`、真实 plan／只读约束与审批），随后在批次 4B 接入 Library MCP（按 transport 逐项验证）与 Library Skills。
- **继续 1A 剩余独立命令（`/export`）**：需受控下载代理、所属 chat 校验、大小限制与三端保存／分享，不把文本成功回执当成下载完成；`/timeline` 继续保留依赖门控，放到子树／恢复能力具备后再开放。
- **转向 2A 原生 inbox 编辑／2B side fork**：复用已验证的 steering 身份和取消状态机，单独核实 `session/updateQueue` 的原生编辑／删除及消费竞态；或补齐 `origin:'side'` 的身份与父子关系验收。

本文提供后续实施范围与顺序，不要求一次执行所有批次，也不授权发布、安装插件、修改真实 Host 配置或调用外部模型。
