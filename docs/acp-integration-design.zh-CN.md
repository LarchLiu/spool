# 通用 ACP Agent 接入设计

状态：通用 ACP 公共契约与首个内置 `acp:antigravity` profile 已接线，包含生产分发、ACP 自有持久历史、动态配置及 Desktop／Web/PWA／Android 入口。agy 已接入第三方 HTTP 资源库 MCP。实施仍按 **通用 ACP → Antigravity／agy → DeepSeek Harness／dsh → OpenCode** 分步推进，dsh／OpenCode 尚未注册。真实 agy 已完成隔离握手与未登录认证门控，真实登录后的模型流程未验收。Codex／Claude 原生后端保持兼容；下文未开放的高级能力仍是后续设计。

三种 Agent 的独立接入细则：

- [Antigravity ACP 接入方案](acp-antigravity.zh-CN.md)
- [DeepSeek Harness／dsh ACP 接入方案](acp-dsh.zh-CN.md)
- [OpenCode ACP 接入方案](acp-opencode.zh-CN.md)

三者是同级 profiles，共用一个适配器；各文档分别管理启动、认证、配置、MCP、历史恢复、错误与验收。官方声明、前期实测、Codeg 参考和待验证项分开标注，不因实测进度不同改变架构层级。

## 1. 目标与非目标

目标架构：

```text
Spool 服务端
├── Codex 原生适配 → codex app-server
├── Claude 原生适配 → claude stream-json
└── 通用 ACP 适配
    ├── Antigravity     → agy acp
    ├── OpenCode        → opencode acp
    ├── DeepSeek Harness → dsh --profile acp
    └── 其他兼容 Agent  → 管理员配置的 executable + args

Desktop／Web/PWA／Android → Spool API → 上述服务端适配器
```

- Codex／Claude 的启动协议、模型与权限语义、历史、fork、steering、命令和 MCP／Skills 路径保持不变。
- 新增 ACP 传输及 Spool 事件适配，复用聊天、项目授权、审批、队列和历史展示。
- Agent 身份、通信协议和模型身份分别管理；不能把所有 ACP Agent 合并成同一个“acp”后端。
- 不支持的能力明确显示不可用，不冒充成功，也不静默切换 Agent 或创建新会话。

本次不包含：替换原生后端、自动安装／升级第三方 CLI、云端托管 Agent、浏览器直接连接 ACP、通用原生历史解析器、跨 Agent 无损转换、统一账户额度查询。

“保留不变”指原生行为与数据兼容性不变。共享注册表、分发和客户端选择器需要增量扩展，但不以接入 ACP 为理由重写原生协议实现。

## 2. 现有接入点与新增模块

现有关键入口：

| 入口 | 当前职责 | 新增设计 |
| --- | --- | --- |
| `internal/model/session.go` | Backend、会话和回合数据 | 接受独立 ACP Agent 身份，保留 `codex`／`claude` |
| `internal/agent/runner.go`、`process.go` | AgentRunner、CLIRunner、进程生命周期 | 保留兼容入口，向独立 ACP runner 分发 |
| `internal/workspace/registry.go` | CLI 设置、发现和模型 catalog | 注册 ACP profiles，返回能力和就绪状态 |
| `internal/workspace/composer_api.go`、`message_queue.go` | 权限、命令、队列与 steering | 按有效能力校验，不套用原生二选一分支 |
| `internal/workspace/history_*.go` | 历史投影、分页、详情与授权 | 增加 ACP 自有历史来源，不改变原生读取 |

当前内部内核的实现分层：

```text
sdk/acp/           # 独立 Go module：spool/sdk/acp，仅标准库
├── protocol.go／capabilities.go # ACP v1 类型、能力、审批、结构化错误
├── config.go／updates.go        # 计划、子会话、消息、配置、usage 和 partial
├── session_state.go             # 有界协议状态树、深复制快照、受限操作
├── transport.go                 # 有界双向 JSON-RPC、有序通知、异步反向请求
├── client*.go                   # 通用生命周期、配置、标题和 auth 查询
└── unstable.go                  # 显式 quota／options／cursor／fork／rewind
internal/agent/
├── acp_runner.go   # 可信 Go profile、每 chat 所有权、多轮与空闲回收
├── acp_process*.go # owned 进程及平台清理、回合绑定
├── acp_events.go   # 文本、thinking、工具及配置当前值投影
├── acp_state.go    # 内部计划／usage／标题／配置快照与可信 Go 入口
├── acp_observer.go # 稳定 chat hooks、跨 Run 事件与独立审批生命周期
├── acp_sessions.go # 每 session 投影、子任务／消息与前台兼容视图
└── acp_approval.go # 精确 permission option 和失效审批处理
```

`ACPRunner` 保持独立，显式组合 `Runner` 持有 native 与 ACP 实例并统一准入；原生可选接口显式转发，不通过匿名嵌入让 ACP 误调用 native 方法。支持 session/new、存活多轮、显式 prepare，以及 profile／Agent 允许的 resume／load；媒体、elicitation、fs／terminal、Skills、fork、rewind、steering 和外部 list 尚未开放。模型与 thought level 使用真实配置而非 native 白名单，系统提示、附加写目录及强制隔离工作流明确拒绝。`BeforeTranscript` 在配置应用后、真正提交 prompt 前重新检查。

`workspace/acp_store.go` 以独立 SQLite 表和私有正文／工具 DTO 持久化 canonical observer 流、原始实体归属、终态和审批审计；`acp_config.go` 保存用户显式确认的选择，重建时重新验证。Run.emit 只是前台兼容视图，不双写；ACP 读取／完成／停止不走 native locator，不清正文，重启后仍可查看。

协议层与 Agent 特例分离。Go 服务端承载传输，不引入常驻 Bun／Node 中间代理；某个第三方 CLI 自己需要的运行时属于该 Agent 的安装前提。

优先保持 `CLIRunner` 的既有公开入口和可选接口，内部向独立 ACP runner 分发。当前 workspace 不只调用 `Run`，还通过接口断言调用 `Stop`、`Close`、权限发现、fork、steering、归档、删除、重命名等；不能换成只实现 `AgentRunner` 的包装器后使原生功能消失。

ACP 不进入 Codex／Claude 的协议 switch 默认分支。生命周期入口同时覆盖两类 runner，并维持一个 chat 只能有一个有效执行实例的约束。

### 2.1 独立 ACP SDK 与连接器边界

自研协议内核作为 [`sdk/acp/`](../sdk/acp/README.md) 独立 Go module `spool/sdk/acp` 管理，仅依赖标准库。Spool 通过根模块的本地 `require`／`replace` 接入，内部不保留第二份协议实现。SDK 提供当前已实现的 ACP v1 子集，不是完整 schema SDK，也不依赖 Spool 的业务包。

版本基线对齐 ACP schema `1.38.0`：`SchemaVersion` 与 `SDKVersion` 同为 `1.38.0`，根模块依赖声明为 `v1.38.0`。握手的 `ProtocolVersion` 仍为整数 `1`，不随 schema 的次版本／修订版本变化。后续 schema 对齐须同时核对已支持能力和类型，更新版本基线、依赖声明及文档，不能仅改版本号或把子集标为全量实现。

| 功能层 | SDK | Spool 内部宿主 | 公共 Desktop／Web/PWA／Android |
| --- | --- | --- | --- |
| 文本、工具、审批、取消、多轮 | typed API 与传输 | 已接线、canonical 持久历史 | 首批 Antigravity 已接线 |
| 多计划 items／Markdown、替换／删除、usage | typed 更新与有界快照 | `ACPState` 内部事件／结果 | 专用计划／usage UI 未开放 |
| 标题、boolean／select／speed | typed 方法与配置状态 | 可信 Go 入口／profile 默认值 | 动态 select／boolean／speed；rename 未开放 |
| 认证状态 | 连接级 typed 快照、显式 status／logout | 仅按需 status，不保存账号到聊天 | 安全的认证需要状态；不自动登录／退出 |
| 子 Agent、会话间消息、session 工具内容 | 受限状态树与 partial 合并 | 稳定 chat hooks、跨 Run 归属 | 共享任务卡与独立后台审批 |
| quota、options、cursor、fork、rewind | 显式 unstable；rewind 需本地历史协调器 | 不启用 | 未开放 |

计划与 usage 不伪装成正文／工具；内部 `AgentEvent`／`AgentResult.ACPState` 不序列化，不新增 public SSE 或 Chat 字段。SDK 的 root／child 各自保留 usage，不重复汇总已包含 child 的父费用。标题使用 Agent 返回的规范化值；speed 使用实际 configId，不能通过配置提升宿主权限。

子 Agent 的完整契约包括父 prompt 返回后持续的 parent／child 文本、工具与审批，以及跨回合复用。内部宿主通过稳定 chat hooks 接收完整 session 流；只用 `Run` callback 的旧调用仍不声明 subagents。rewind 必须删除本地未上报 prompt、entities 和失效 cursors；虽然已有 ACP 自有持久正文，该协调流程尚未接线，Spool 仍不声明或自动调用，SDK 协调 hook 不替代业务历史存储。

- **SDK**：协议类型、结构化错误、通用 Client、有界 session registry、有序通知／响应、异步反向请求及连接清理。Client 身份和能力显式配置，不硬编码 Spool 或某个 Agent；默认 capability 仍为空。
- **Spool 宿主**：可信 profile、启动命令与环境、owned 进程、chat／回合所有权、审批和 grants、MCP token、秘密脱敏、事件投影、持久历史及公共分发。SDK 支持某项方法不代表宿主已授权或开放对应能力。
- **Agent 连接器**：agy、dsh、OpenCode 和其他兼容 Agent 复用同一 SDK，各自维护启动／认证／配置／能力差异；Codex／Claude 保留原生连接器。独立模块不等于这些 Agent 已完成真实接入。

通知屏障保证此前通知先于响应交付，但 prompt 完成不代表异步审批已结算。`PreparedRequest` 允许宿主在有序分发时捕获原回合；`Run` 异步执行，`Done` 在执行结束且回复写出或连接失效后结算宿主资源。

连接保留 EOF 前已接收输出／结果、控制消息优先和可终止写入。`Done` 是断开信号，不是完整回收屏障；调用方还须调用 `Close` 等待连接 workers，遵守回调取消契约，并独立停止／等待 owned 进程。用户停止的 grace 和下一回合的审批隔离仍由 Spool 保障。

SDK 的独立测试与 Spool 连接器集成测试分别维护；根 `./...` 不自动覆盖嵌套模块，默认 Make 与 Build／Release 的 test／race／vet 显式包含 `spool/sdk/acp/...`。

### 2.2 内部 subagents 装配与状态

可信 Go 宿主在 chat 首次启动前调用 `ACPRunner.SetChatHooks(chatID, ACPChatHooks{OnEvent, Approve})`：

- `OnEvent` 必需，接收包括活跃 Run 期间在内的完整 session 流，事件携带 chat、root session、实际 session 与脱敏深复制快照；回调应快速返回，不等待同连接 RPC 或 `Close`。
- `Approve` 可选，携带实际 session 和规范化审批请求；缺失时回复 cancelled。活跃 Run 的审批捕获当次 owner，Run 之外使用独立 chat hook，不保存或复用旧 `emit`／`Approve`／`BeforeTranscript` 和业务 grant。
- 只有完成装配的 chat 在 initialize 声明 `subagents:{}`；未装配时保持 root-only。该 client 声明没有对应的 Agent subagents capability，不编造双向握手字段；真实 Agent 的标准通知仍须验收。存活连接不能更换 hooks 或临时追加能力，需停止旧进程后重新装配；owned 进程退出不自动重启。
- 观察器是权威 session 流，`Run.emit` 是兼容前台视图；不能把两个入口当成两份历史重复持久化。ACP 当前没有必需 turn ID，匿名 root chunk 只能提供有序前台视图，不承诺严格因果归属；已知实体不迁给下一 Run。

SDK 是父子拓扑与 child mutation 门控的唯一来源：先宣告 child，再接收其流量，宿主不自行 load／resume 子会话。每 session 独立文本流、工具、模型配置、消息与 native ID；同名 ID 不跨 session 合并。子输出进入已有 `TaskProgress`，不追加 root `AgentResult.Text`。会话间消息由 Agent 递送，chunk 追加、metadata 迟到更新、null／空数组清空；不转发为 prompt，不当作人类输入。session 工具引用、child cwd／附加目录只作元信息，不创建所有权、读文件或扩大 grant。

| ACP 状态 | 前台等待与任务卡语义 |
| --- | --- |
| `running` | 已确认前台工作，Run 等待；展示已有运行进度 |
| `requires_action` | 已确认等待用户操作，Run 等待；显示“等待操作”，不推断必然是审批，不显示实时执行动画／时钟 |
| `idle` | 前台工作停止，但 session 保留且仍可有后台事件；无明确 stop reason 显示“空闲”，不能伪造 completed |
| `unknown`／unset／未来值 | 不宣称确认运行，不猜终态；可结束前台等待，观察器继续接收，任务卡显示“状态不可用” |

已有工具状态仅在明确工作结果时显示完成／失败／停止／拒绝；stop reason 保留内部快照。`TaskProgress.work_state` 仅由 ACP 填写，零值维持 Codex／Claude 原生行为。Desktop 使用共享 Web UI，Android 原生任务卡使用同样语义；保留 `ParentID`，但不新增嵌套树形 UI。

公共 App 在首次启动前装配上述 hooks，首批只注册 Antigravity；parent／child 的脱敏实体与任务卡进入自有存储。子会话持久恢复和 rewind 尚未开放，真实 agy 的标准 subagents 流仍需登录后的独立验收，dsh／OpenCode 尚未接入。

## 3. Agent 身份与注册

### 3.0 首批公共实现

- 注册表只注册默认关闭的内置 `acp:antigravity`；格式合法不等于 registered／enabled／installed。发现只做有界 initialize，不创建／恢复项目 session。
- 新客户端使用 `X-Spool-Client-Capabilities: agent-profiles-v1`，SSE／WS 使用 `agent_profiles=1`；响应设置 Vary。旧客户端只收到 native 可操作目录／导航／聊天，直接访问 ACP 返回 `409 agent_profiles_required`。标识不是权限凭证。
- `GET /api/chats/:id/agent` 只读状态；`POST /agent` 与 `/agent/config` 经严格 JSON、CSRF、CanControl 后显式准备／恢复／配置。空／默认新字段省略；boolean false 保留。
- Spool 自身 HTTP MCP 每轮新令牌，准备时仅握手，prompt 提交前复核再激活，结束永久撤销。agy 同时接入第三方 HTTP ChatLibrary MCP，保留项目默认／聊天覆盖和资源修订；第三方凭据不使用 Spool bearer，不受 Code Mode 审批约束。Skills、stdio／SSE 发送前明确拒绝，不静默丢弃。
- 本地 delete 先 `StopAndWait` 确认清理，只删除 Spool 记录，不承诺删除 Agent 原生存档。rename／archive／native 转换／fork、媒体、steering 和强制只读工作流未开放。
- federation 当前仅广告 native 可委派目录，明确拒绝 ACP 委派；完整 ACP federation 目录／历史协商仍是后续项。

### 3.1 稳定身份

推荐沿用会话现有的 `backend` 字段表达独立 Agent profile 身份：

| backend | transport | 展示名 |
| --- | --- | --- |
| `codex` | Codex 原生 RPC | Codex |
| `claude` | Claude stream-json | Claude Code |
| `acp:antigravity` | ACP | Antigravity |
| `acp:opencode` | ACP | OpenCode |
| `acp:deepseek-harness` | ACP | DeepSeek Harness |
| `acp:<custom-profile-id>` | ACP | 管理员配置的名称 |

`acp:` 是身份命名空间，不是把协议与品牌绑定：内部定义仍分别持有 profile ID、transport 和 display name。profile ID 创建后不可改名；展示名可改。相同品牌的不同配置可以有不同 profile ID。

`Backend.Valid()` 只能解决格式／已知原生值校验；运行前还必须查询注册表，验证 profile 存在、启用、当前用户和项目可使用。不能因为字符串以 `acp:` 开头就允许启动。

模型与 effort 按 `(backend, model)` 缓存，不能仅按模型名字复用。ACP session ID 是不透明协议值，不要求 UUID，也不能未经转换作为本地文件路径。

### 3.2 宿主配置

每个 profile 至少保存：身份、展示名、启用状态、executable、args、允许的环境覆盖／移除、transport、配置修订号和 Agent 兼容策略。

- executable、args、环境及登录配置只由服务主机管理员管理，不接受普通聊天请求提供的任意命令。
- 使用参数数组启动，不通过拼接 shell 命令解释参数。
- 解析实际安装位置，不能只用 PATH 判断是否安装；桌面应用内置 launcher 可由管理员显式选择。
- CLI 路径、秘密和完整环境不下发给普通客户端。
- profile 修改不干扰正在运行的回合；后续启动使用新修订，身份与历史绑定保持稳定。
- 删除／禁用 profile 不删除已有聊天历史；已有聊天保留原名和“Agent 不可用”状态。

首版预置 agy、OpenCode、dsh 的命令模板，默认不自动安装、不自动登录、不自动启用。第三方命令配置是宿主执行信任边界，不是普通模型可调用的安装能力。

## 4. API 与分阶段升级兼容

保留现有聊天 API 和 Codex／Claude 请求格式。Agent catalog 增加可选展示元数据、transport、有效能力、能力来源／状态及 ACP config options；新数据结构的字段名在实现前与三端共同冻结。

- model／reasoning effort 能映射时复用现有字段；其他 ACP 选项通过新增的可选 `config_options` 请求字段表达。
- `config_options` 只发送用户实际使用的非默认选项；为空或默认时必须省略整个 key。其它新可选请求字段遵循同样规则。
- 默认值变更通过明确的重置语义表达；不得把“省略”同时解释为“清空”。需要显式空值清除时，只对确认支持该语义的新服务器发送。
- 服务端继续拒绝未知 JSON／multipart 字段，不放松 `decodeJSON` 或 multipart allowlist。
- 新客户端连接旧服务器：仍完整支持 `codex`／`claude`，不发送 ACP 专用字段，不显示可创建的 ACP Agent。
- 缺少能力字段：已知原生后端使用现有行为；未知／ACP 后端不推断高权限、fork、steering 等能力。
- 旧客户端连接新服务器：不能承诺旧二选一 UI 正确渲染 ACP。新增显式客户端支持标识后，向未声明支持的客户端提供原生可操作目录；新客户端同时覆盖所有 Agent。
- 推荐用可选请求头 `X-Spool-Client-Capabilities: agent-profiles-v1` 协商目录／会话响应。旧服务器可忽略该头，不需要向严格 JSON body 加字段；该标识只控制可展示格式，不作为权限凭证。相关缓存必须按能力版本区分，HTTP 缓存响应设置对应 `Vary`。
- 若某项目存在旧客户端无法展示的 ACP 会话，导航不向旧客户端投影未知 backend，另外提供安全的升级提示；直接访问这些会话返回明确的不兼容错误。不能将 ACP 伪装成 Codex／Claude，新响应不得影响旧接口的原生记录。
- 升级协商覆盖普通 HTTP、Web EventSource／SSE、Android SSE／WebSocket 和 federation；无法设置该请求头的传输必须采用等效的显式支持标识，不仅检查普通 HTTP。标识不作为权限凭证。
- Android、Web/PWA、Desktop 和服务间 federation 的能力标识、请求省略和错误语义保持一致；未支持 ACP 的远端节点不能被选择为执行目标。

配置与模型 ID 使用各协议自己的校验规则。不能直接拿 `ValidateCodexOptions` 的 ASCII 模型／固定 effort 约束校验全部 ACP config options。

## 5. ACP 传输与进程生命周期

### 5.1 传输

首版只支持 stdio、逐行 JSON-RPC。`initialize` 使用 ACP 协议版本协商；SDK 包版本、CLI 版本和 ACP 协议版本分别记录，不能混用。

- stdin 串行写入；stdout 专用于协议，stderr 独立读取并限量保留。
- 请求 ID 支持协议允许的表示，响应以连接代次和 ID 关联，不能强制转成数值后产生冲突。
- 一个持续 reader 处理响应、`session/update` 和 Agent 发来的反向请求；审批不能阻塞 reader。
- 限制单行／单消息体、队列、未结请求和诊断体积；队列溢出显式报错，不静默丢失消息或审批。
- 普通 RPC 有超时；prompt 不使用短 RPC 超时截断长任务。审批有自己的等待和取消管理。
- 无效 JSON、协议 stdout 混入日志、EOF、进程退出都产生可见错误，并结算所有等待请求。
- 兼容允许的可选字段／`_meta`；未知请求返回协议错误，未知通知不猜测执行，按有界策略忽略或诊断。

### 5.2 会话与进程

首版一个 chat 独占一个 ACP 进程／连接，回合结束后可复用，空闲时按现有宿主设置回收。不在多个 chat 间共享一个进程，避免一处取消、批准或崩溃影响其他聊天。

内部状态至少区分：starting、initializing、auth-required、ready、prompting、approval-waiting、cancelling、exited。外部聊天仍使用现有 ready／running／completed／failed／stopped／interrupted 状态。

```text
校验用户／项目／profile
→ 启动进程，设置项目 cwd
→ initialize，建立有效能力
→ session/new 或显式恢复已有 session
→ 校验并应用选项／MCP
→ session/prompt
→ 持续处理 update 与审批
→ parent prompt 返回 stop reason，仅结算主 RPC
→ 已装配 subagents 时等待确认活动的子工作与已接受审批
→ Run 返回，chat 观察器继续接收 parent／child 后台事件与独立审批
→ 复用或按资源策略 close／退出／回收
```

- root-only 回合以 prompt 响应和协议 stop reason 结算；subagents 模式还等待确认 `running`／`requires_action` 子工作与已接受审批。不能把最后一个文本 chunk、silence 或 parent response 当作全部子工作完成。
- 停止先封闭当前 owner 的新审批，取消已接受请求；成功提交 prompt 后才发送 root `session/cancel`，child cancel 复用 SDK 当前能力门控。grace 内无法确认安全停工，或仍有不可取消工作时终止该 chat 的 owned 进程，不假称安全复用；无活跃 Run 的 Stop 仍停止 owned 进程。
- IdleTimeout 只作资源回收策略，不是成功判据；确认 `running`／`requires_action` 或存在 pending 审批时不按 idle 清理。后台活动、reservation 与旧 timer 在同一所有权锁内排序。
- 取消不是 completed；拒绝、输出限制、故障等 stop reason 保留区别，不能全部标为成功。
- 先停止并等待子进程、reader 和所有持有句柄的工作，再删除其临时文件；不按进程名杀其他用户的 CLI。
- `Close`、服务重启、升级、profile 重配置和用户停止都参与同一所有权／等待机制；平台清理失败在进程完成屏障前记录，并传递到 `Run`／替换回收／`Close`，不能把清理超时或权限错误当作成功。
- 主机重启后的未完成工作标为 interrupted，不重发 prompt，不自动续跑审批，也不声称恢复了执行现场。

当前内部实现的进程所有权边界：

- **Linux**：每次启动覆盖并注入独立随机 ownership 环境标记，以同 UID、完整标记和 `/proc` 启动身份识别后代；停止时反复扫描并等待其不再运行。保留标记的后代即使 `setsid`／独立进程组、double-fork、重定向全部 stdio，或初始父进程已经退出／被等待，仍可清理。先取得 pidfd 再核对身份并发信号，避免旧 PID 重用误杀；不具备 pidfd 或相应系统调用权限时在启动前拒绝，不回退到有重用竞态的 `kill(pid)`。
- **Windows**：进程挂起启动，进入独占且禁止 breakaway 的 Job 后才恢复；退出／停止关闭 Job，包含已失去父进程或使用 detached flags 的后代。取消早于启动发布时也清理后来出现的挂起进程，不按进程名清理。
- **macOS**：通用自定义 profile 仍 fail-closed；只为管理员明确启用的内置 agy 使用 `process-group-limited`。受管 Go launcher 保持独立进程组 leader 身份，经控制管道终止自己的组，不对 Wait 后旧 PGID 重试。不能保证回收 setsid／double-fork／脱离组的后代，不是完整 owned tree 或沙箱；锚点异常消失返回 `cleanup_unverified` 并禁止自动重建。启用界面明确说明，不按进程名杀 agy，也不增加 `sandbox-exec`。
- **其他不支持的平台**：在启动前拒绝。Linux／Windows 强所有权策略不降级，Codex／Claude 原生后端不变。
- Linux 环境标记不是 OS 安全隔离：主动清空／替换标记、切换 UID／凭据导致环境不可读，或交给外部服务启动的 worker 不在保证范围；需要这些行为的 profile 不能被当作可强制完全回收的配置。清理从不仅依靠 UID、进程名、旧 PID 或已退出父的旧 PGID。

启动只使用有效 profile 环境中的 PATH，并以宿主 cwd 解析相对 executable，随后固定为绝对路径；项目 cwd 只交给已选定的子进程，不参与重新搜索或替换 executable。prompt 提交有明确屏障：只有请求进入发送顺序后才允许 `session/cancel`，取消不能超车到尚未提交的回合。

## 6. 事件投影与回合边界

| ACP 信息 | Spool 处理 |
| --- | --- |
| 新／恢复的 session ID | 保存 chat 与 profile 的原生绑定，发布 session 事件 |
| assistant text chunk | 文本段 delta／message |
| thought chunk | 独立 thinking part；缺失时不推断模型没有思考 |
| tool call／update | 按 toolCallId 更新同一工具及状态、详情、diff、结果 |
| permission request | 捕获实际 session／owner 的审批；Run 外用独立 chat hook，缺失时 cancelled |
| subagent state update | SDK 验证单父树，投影 `TaskProgress.work_state`，保留 ParentID |
| child text／thinking／tool | session-local 合并，更新子任务进度，不污染 root Text |
| session message／chunk | 完整消息替换／chunk 追加，迟到 metadata 更新及显式清空；不生成 prompt |
| config／mode／model update | 更新已确认的权威选择，保留原始选项 ID |
| available commands update | 当前会话的原生命令目录 |
| plan update | 内部 `ACPState` 已支持 items／Markdown 替换与删除；公共展示在三端完成相应 UI 后开放 |
| usage／cost 信息 | 按实际字段和作用域保存；不能把账户额度、context usage、单轮用量混为一谈 |

稳定的 Spool turn／part ID 由服务端生成并持久化。若 Agent 提供 message ID，保留映射；没有 ID 时用连接代次、回合和已持久化的分段序号生成，不能依赖消息文本或刷新次数。

response 与 update 分开处理；parent response 不结算子任务。前台结束在 admission 锁内 detach 原 owner，再取消其 context、等待已接受审批并生成最终快照；此后新事件归 chat 观察器，已知旧工具／消息不会迁给下一 Run，已返回的 `AgentResult` 不再回写。恢复 replay 与新 prompt 有明确阶段，不能把 replay 当作新回答或重复写入用户输入。

流式文本跨 chunk 缓冲已知秘密的可能前缀，段／回合结束时保守遮蔽仍未能判定的残留；凭据集合来自最终有效 child 环境，而不只来自 profile 覆盖项。工具 raw input／output、审批 detail 等 JSON 先解码，再递归清理字符串（含转义的引号、反斜线等），不只在序列化后的文本上匹配。文本、thinking、工具输入／输出及审批明细使用有界回合／连接预算；完整可展示 detail 在发布前执行 24 KiB 上限检查，不通过截断参数伪装可批准。前台结束物化其工具与最终 parts 快照，即使流式接收方拒绝某次事件；不得以此强行结算仍工作的 child 工具。

subagents 使用明确的状态契约和独立观察器，而不是依据一段文字无限延长 running。未知、unset 或沉默都不证明成功；后台事件接线也不等于服务重启后恢复子任务执行现场。

## 7. 能力与设置

对外开放的有效能力为：Agent 声明 ∩ Spool 已实现 ∩ 三端可正确使用 ∩ profile／版本兼容策略 ∩ 当前授权。内部 Go 宿主可以先消费已完成契约的能力，但不能据此宣称公共三端支持。声明与实测验证状态分开，不能只用一组 boolean 表示所有情况。

| 能力 | 首版处理 |
| --- | --- |
| 文本、多轮、停止、工具展示 | 基础必需能力 |
| 权限审批 | 基础必需；无法正确展示／响应时拒绝请求，不自动批准 |
| 模型／effort／mode | 来自实际会话的 config options 或兼容接口 |
| 图片／音频／embedded context | 按声明和适配验证开放，不支持则提交前阻止 |
| MCP | 按 transport 能力和注入就绪验证开放 |
| load／resume／list／close | 可选、独立门控，不推断为同一个能力 |
| fork／精确历史锚点 | 后续扩展，标准能力与私有精确锚点分别验证 |
| steering | 首版保持排队；后续必须确认真正消费，而非仅写入成功 |
| Skills | 保留原生发现与通用 MCP 能力，临时 Skill 物化单独适配 |
| 强制只读审查／隔离会议处理 | 默认不可用，`StageReadOnly` 等请求必须在启动前拒绝 |
| 原生归档／删除／重命名／固定 | 不伪造；分别验证原生操作的副作用与一致性 |

config options 保存 option ID、value、类别、候选项、当前值及作用域。model／thought level 可投影到既有选择器，其他选项在通用配置区展示；不把所有“mode”都命名为权限模式。

按当前 session 返回的值校验并等待 Agent 确认后更新 UI。模型／选项目录缓存按 profile、项目 cwd、认证上下文和配置修订隔离；全局 catalog 只提供候选或历史快照，不能覆盖项目／会话的实际目录。全局发现不在任意目录偷偷创建会话以获取配置。

恢复时重新验证旧值；选项移除或改名明确提示，不能静默选择更高权限。空目录、尚未发现、认证缺失和发现失败必须区分。

原生命令只展示 Agent 真正广告且 Spool 能路由的条目。没有命令目录时不复制 Claude／Codex 菜单，也不把未知控制命令静默转成普通 prompt。

## 8. 审批、宿主权限与 MCP

### 8.1 审批

`session/request_permission` 映射到现有 ApprovalRequest／Response，保留工具名称、完整可展示参数、位置、diff 和 Agent 提供的 options；客户端只回传服务端保存的选项 ID。

- allow-once／allow-always／reject-once／reject-always 不折叠为一组普通允许／拒绝。若无法表达其作用域则不可用。
- 审批绑定用户、项目、chat、session、连接代次和请求 ID；失效连接上的按钮不能批准新请求。`PrepareRequest` 在有序分发位置同步捕获原回合快照，异步部分只执行审批等待；不在延迟回调里重新选取当前回合。
- 首个有效响应结算；重复、过期、取消、进程退出和参数无效返回明确状态。后台审批 context 同时绑定连接 request context 与捕获 owner 的取消，`Done` 在回复写出／断连后结算；不得只等 process context，以免 `Close` 等 worker、worker 等进程取消互相阻塞。
- 页面重连可恢复当前服务进程内的待审批状态；服务重启不恢复已经消失的 native future。
- 用户问题／elicitation 用现有结构化表单表达；只有协议明确支持时才编辑调用参数，不能套用 Claude 的 updatedInput 能力。

### 8.2 宿主文件与 terminal 回调

首版不宣告 ACP 客户端 `fs/*`、`terminal/*` 能力；依靠 Agent 自己的工具执行。收到未宣告请求时显式拒绝，不能暗中替它在 Spool 宿主执行。

Agent 内部工具的文件／网络访问由宿主安装信任和 Agent 原生权限／沙箱负责。禁用客户端回调不是 OS 沙箱，ACP 审批也不构成强制隔离；因此首版不开放要求可验证只读的工作流。

后续若实现客户端回调，必须复用 Spool 的项目、worktree、外部文件和临时目录授权，校验规范化路径、symlink、读写区别、创建目标与 TOCTOU；不能复制 Codeg 的宽泛宿主路径策略，也不能视全部系统 temp 为可访问。

### 8.3 Spool MCP／Code Mode

- 使用已有 Agent MCP grant 和 Code Mode dispatcher，不增加第二套独立业务授权。
- Agent 必须支持选定 MCP transport；注入失败不能静默丢掉已选择的项目资源。
- session 参数注入与可选就绪检查分开：`session/new` 接受配置不等于真实工具调用已验证。
- token 留在宿主与 Agent 通道，不进入客户端响应、Spool 自有历史、诊断或持久化 CLI 配置；沿用当前回合授权边界，回合结束／停止后不再允许业务调用。
- 第三方 Agent 可能自行保存 session 参数，不能承诺其原生存储永不记录秘密；采用受限凭据、失效／撤销和单独兼容评估。
- session 级 MCP 配置发生变更时在空闲处重建连接或使用已验证动态接口，不在运行中扩大权限。
- 工具可用不代表 Skill 临时注入可用；不能将 Skills 的完整指令偷偷作为普通用户消息添加到历史。

## 9. 历史、发现与搜索

分开三件事：Spool 已记录的会话、Agent 外部原生历史、恢复执行。

### 9.1 Spool 自有 ACP 历史

以 SQLite 中规范化 turn／message／part 记录作为唯一展示来源，增量持久化输入、文本段、工具状态、审批审计、终态及必要的原生 ID 映射。历史分页沿用既有聊天授权与不透明 cursor。

保存 profile 身份、原生 session ID、连接／历史代次、配置来源和版本信息，不保存秘密或完整环境。实时状态与持久化历史采用同一投影；部分输出在异常退出后仍应可读。

新连接若 replay：明确标记恢复阶段，只填补可证明缺失的记录。没有可靠锚点时不能仅按文本猜测去重；保持已有历史权威，阻止重复回放成为新回合。

浏览、分页和搜索 Spool 已记录的 ACP 历史，不启动推理、不 resume／load Agent。不能为了展示聊天而拿执行会话所有权。

### 9.2 外部原生会话

`session/list` 仅在声明和兼容验证通过时用于元数据发现，仍应用项目目录／worktree、共享和归属检查；不能仅凭相同 session ID 读取另一项目的会话。发现路径不创建／恢复执行会话，不注入正在使用的业务 MCP grant；若 Agent 在发现阶段要求未授权交互，明确返回不可用，不自动批准。

通用 ACP 不提供通用磁盘 parser。外部会话的只读详情需要 Agent 专属 reader；没有 reader 时只能展示可发现的元数据，并对显式“继续会话”另行说明恢复操作。不能把后台 load/replay 伪装成无副作用的只读查看。

Codeg 的参考点是“原生 parser＋自有 transcript＋数据库”，而非认为接入 ACP 就自动获得全部 CLI 历史。Antigravity、dsh、OpenCode 的原生 reader 都属于独立后续阶段，分别见各 Agent 文档；不因某个 Agent 已有参考 reader 就承诺其当前存储格式已经兼容。

### 9.3 搜索

首版让 ACP 已记录会话进入现有元信息查询／列表，不把接入 ACP 与新建全站全文搜索绑定。

若以后增加正文搜索，独立设计规范化文本索引、权限过滤、增量更新、删除与未完成索引提示；不为每次搜索调用 Agent 或模型。Codeg 的 FTS5 trigram 方案可参考，但不是 ACP 接入前提。

### 9.4 恢复、fork 与转换

显式继续已有 ACP 会话时，按有效能力选择已验证的 load／resume 路径；认证失败、会话不存在、版本不兼容分别处理。不可恢复时保留原聊天，提示用户选择新会话，不能自动 `session/new` 后声称无损恢复。

精确 fork 必须验证锚点语义与版本；基础 fork 能力不保证任意历史轮次分叉。跨 Agent 转换、原生后台任务恢复及高保真迁移不属于首版。

## 10. 三端一致性

| 客户端 | 必须覆盖 |
| --- | --- |
| Desktop | 共享 Web 聊天 UI、宿主 profile 设置、实际 CLI 路径发现、打包资源 |
| Web/PWA | Agent／模型选择、动态选项、权限与表单、附件门控、队列、停止、重连和历史 |
| Android | NativeAgentModelMenu、NativeModelSelection、NativePermissionMenu、工具／审批／历史渲染、图标资源 |
| 共享契约 | Backend、Agent catalog、config options、能力状态、错误与文案、请求省略 |

新的 ACP Agent 不得被二选一逻辑显示为 Codex／Claude。未知身份用安全通用图标和实际展示名；不能因未匹配 Claude 就默认使用 Codex 图标，也不能把所有非 Codex 的 unrestricted 模式设为 bypassPermissions。

权限、模型和能力文案来自一致的服务端契约及 locale catalog。服务端禁止的操作，三端都不得仍显示为可用。没有 permission mode 的 ACP 必须支持合法的“Agent 默认／无选择器”请求，不能强制填入 Claude／Codex 的权限值。Android 必须检查独立原生实现和生成／打包图标，不能只改 Web。

首批三端已接线 Antigravity 身份、显式准备、动态配置、空 native permission mode、后台审批和本地删除；不支持的能力隐藏或说明。共享任务卡的可选 `work_state` 使用同样标签与动态表现，Android 图标／文案由生成器同步并检查 notices；Codex／Claude 原生行为保留。真实模型流程仍需另外授权，不能用 fixture 或握手结果代替。

不要求 Web／Android 在本机安装 CLI；执行和登录状态属于连接的服务主机。远程客户端只展示状态及安全的管理员操作入口。

## 11. 分阶段实施

| 阶段 | 内容 | 出口条件 |
| --- | --- | --- |
| A：通用内部内核 | 独立 SDK、有界传输、owned 进程、文本／工具、审批、停止、HTTP MCP 参数；内部计划／usage／标题／配置；可信 chat hooks 与跨 Run subagents／消息／任务卡；SDK unstable 显式装配 | mock 契约、lifecycle race、跨端任务卡和原生回归；不注册公共 backend／API，不宣称持久正文、真实 Agent 或 rewind 可用 |
| B：公共契约与 agy | 公共注册／显式分发、opaque session 绑定、ACP 正文持久化／只读历史、跨 runner 所有权、三端升级协商；再接入 agy 启动、认证、选项、MCP 与显式恢复 | 原生请求不变；三端不误标 Agent；真实 dispatcher／grants 验收；agy 在隔离环境完成独立短流程 |
| C：dsh | 复用公共层，接入 `--profile acp`、app launcher、Harness 配置、模型／effort、媒体拒绝和恢复差异 | dsh 独立完成认证、多轮、审批、MCP、停止与已开放恢复能力验收 |
| D：OpenCode | 复用公共层，接入 `opencode acp`、认证分支、primary Agent、同 cwd MCP、配置与恢复 | OpenCode 独立验收；child／表单等扩展另行门控 |
| E：通用扩展 | 管理员自定义 profile、更多媒体／命令与表单 | 不改公共传输即可增加 profile；各扩展按能力与三端支持门控 |
| F：高级能力 | 原生历史 reader、steering、精确 fork、Skills、子会话持久恢复等 | 每项独立完成版本／权限／历史一致性测试 |

该顺序是实施分批，不改变三种 Agent 在最终架构中的同级地位。每个 profile 独立记录验收状态，可以分别开放已通过的基础能力；某个未完成认证／实机验收的 profile 保持不可用或待验证，不用另一种 Agent 的成功代替它的验收，也不自动降为另一种 Agent。

阶段 A 已实现，阶段 B 的公共层与 agy profile 已接线，真实登录后的验收仍待授权。2026-12-13 隔离 agy 1.5.29 完成 initialize、声明 load／resume／HTTP MCP，未登录 session/new 返回结构化认证错误；help stdout 为空，不能据固定参数启动成功断言遥测／worker 内部效果已验证。dsh 前期完成 initialize／空 session，OpenCode 尚未完成本机握手。三者都未完成真实 prompt、审批、MCP 与恢复验收；官方声明、fixture 和握手成功不能代替这些检查。

## 12. 验证与验收

以下为实施后的检查计划，不是本设计文档已经执行的测试结果。

- 传输：交错 response／update、反向请求、拆分输入、超限、无效 JSON、stderr、EOF 和退出。
- 生命周期：新建／复用／空闲回收、取消与终态竞态、审批时停止、重配置、崩溃、重启与子进程清理。
- 投影：文本／thinking／并行工具、重复更新、恢复 replay、迟到通知、实时与历史一致。
- subagents：父 response 后 child 工作与 parent 自动后续、Run 返回后的观察器输出／审批、下一 Run 与旧实体／审批并发、嵌套与同名 IDs、消息 metadata／替换／清空、unknown／unset／idle／恢复 running、split-secret 脱敏和有界快照；不自动 prompt／load／resume。
- subagents 生命周期：提交前 Stop、cancel 未确认／grace 超时、EOF／Stop／Close 的后台审批、sink 失败、idle timer 与活动竞态、跨 chat 隔离；Web／Android 任务卡状态、时钟与增量 rebind 一致。
- 授权：真实 dispatcher／grants 的 MCP 边界、越项目请求、失效审批、未宣告 fs／terminal、严格只读拒绝。
- 能力：缺失／不支持／发现失败，配置作用域，媒体提交前门控，旧服务器省略新字段。
- 原生回归：Codex／Claude 的 catalog、权限、命令、history、fork、steering、MCP／Skills 和可选接口不退化。
- 三端：选择 Agent → 发送 → 工具审批 → 停止 → 重新打开历史的短流程，包含未知身份安全展示。

先运行改动相关的 Go 包／Web 测试文件；Go 源码运行相关 vet，进程和共享状态变化运行相关 race；TypeScript 变化增加 type check。按实际改动扩展到 Android、浏览器与 Desktop 打包，不默认每轮运行全仓套件。

所有检查遵循 [仓库运行与临时目录规则](../AGENTS.md)：使用 `tools/run.sh`，测试 HOME／provider home／数据库和 browser profile 位于独立 run root，保留标准工具缓存，不对真实用户会话发送测试 prompt。真实模型调用需单独确认；握手和空会话成功不是推理／审批／恢复已验收。

## 13. 主要风险与决策

1. **高能力声明、低实际兼容性**：分离 advertised 与 verified，不提前开放高风险能力。
2. **身份与旧客户端二选一假设**：显式支持协商，三端同步，不伪装 Agent。
3. **原生可选接口在包装后丢失**：保留兼容入口并加原生行为回归。
4. **历史读取与执行恢复混淆**：自有记录只读；外部 reader 与 load／resume 独立。
5. **宿主回调扩大权限**：首版不宣告 fs／terminal；强制只读工作流默认拒绝 ACP。
6. **运行中输入与 fork 私有扩展**：首版排队，高级能力逐项验证。
7. **CLI 升级影响能力／认证／存储**：记录实际版本与 profile 修订，重发现且保留可读历史，不自动升级。

## 14. 参考资料

- [ACP 官方文档](https://agentclientprotocol.com/)、[subagents 契约](https://agentclientprotocol.com/protocol/v1/subagents)
- [Antigravity CLI ACP](https://antigravity.google/docs/cli/acp/)
- [OpenCode ACP](https://opencode.ai/docs/acp/)
- [DeepSeek Harness CLI](https://github.com/deepseek-ai/deepseek-harness/blob/master/apps/cli/README.md)
- [Codeg 参考版本 0.54.0](https://github.com/spacering-net/codeg/tree/83bce0456aba76c5dc097c80986e69d9786a0ca8)：借鉴分层、进程所有权、审批结算、能力门控和历史分离；不整体移植 Rust／Tauri，不复制宽泛宿主授权。复制代码需另行核查并保留适用许可证与版权声明。
- Spool 既有契约：[会话发现](agent-session-lists.md)、[历史与工具项](agent-session-history.md)、[命令](agent-commands.md)、[资源库](library.zh-CN.md)、[Code Mode](spool-code-mode.zh-CN.md)。
