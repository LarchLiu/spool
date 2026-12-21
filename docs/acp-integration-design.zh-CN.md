# 通用 ACP Agent 接入设计

状态：通用 ACP 公共契约与首个内置 `acp:antigravity` profile 已接线，包含生产分发、动态配置、唯一原生权威历史、本机与互信远端委派及 Desktop／Web/PWA／Android 入口。agy 支持显式元信息绑定、第三方 stdio／HTTP／SSE 资源库 MCP、MCP-backed Library Skills 和按能力开放的 rename／完整及指定回复 native fork；暂不支持正文搜索或 agy rewind。ACP 按 **通用 ACP → Antigravity／agy → OpenCode** 推进，OpenCode 尚未注册。DSH 的原生连接器已独立接线，能力与验收范围见其设计文档。Codex／Claude 原生后端保持兼容；真实模型流程需独立验收，不用 SDK 类型或 fixture 代替。

ACP Agent 的独立接入细则：

- [Antigravity ACP 接入方案](acp-antigravity.zh-CN.md)
- [OpenCode ACP 接入方案](acp-opencode.zh-CN.md)

两者是同级 ACP profiles，共用一个适配器；各文档分别管理启动、认证、配置、MCP、历史恢复、错误与验收。官方声明、前期实测、Codeg 参考和待验证项分开标注，不因实测进度不同改变架构层级。[DeepSeek Harness／DSH 原生 API 集成设计](dsh-integration-design.zh-CN.md) 单独管理 HTTP／WebSocket 协议、版本能力与原生历史，不复用 ACP SDK，也不再注册内置 DSH ACP profile。

## 1. 目标与非目标

目标架构：

```text
Spool 服务端
├── Codex 原生适配 → codex app-server
├── Claude 原生适配 → claude stream-json
├── DSH 原生适配→ dsh Web Host HTTP／WebSocket
└── 通用 ACP 适配
    ├── Antigravity     → agy acp
    ├── OpenCode        → opencode acp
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
| `internal/workspace/history_*.go` | 历史投影、分页、详情与授权 | 增加原生 → ACP → 公共投影入口，保留 Codex／Claude 原生读取 |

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

`ACPRunner` 保持独立，显式组合 `Runner` 持有 native 与 ACP 实例并统一准入；原生可选接口显式转发，不通过匿名嵌入让 ACP 误调用 native 方法。支持 session/new、存活多轮、显式 prepare，以及 profile／Agent 允许的 resume／load；MCP-backed Skills、rename 和完整同 Agent native fork、agy AIR 指定回复 fork 已接线；agy rewind 因原生 step／cursor 映射不可靠而关闭。图片与文件附件已接入通用 ACP 管线；原生 audio、elicitation、fs／terminal、agy 原生 Skill 临时 discovery、通用 cursor fork、steering 和外部 list 尚未开放。模型与 thought level 使用真实配置而非 native 白名单，系统提示、附加写目录及强制隔离工作流明确拒绝。`BeforeTranscript` 在配置应用后、真正提交 prompt 前重新检查。

workspace 只持久保存必要的 session／profile／cwd 绑定、状态、操作者归属、审批审计和显式确认配置；重建时重新验证选择。ACP prompt、reply、thinking、工具正文和完整 transcript 不另存 Spool SQLite／JSONL。`OnEvent` 是完整实时事件权威，`Run.emit` 仅为前台兼容视图；正文投影和运行 overlay 保存在有界内存。所有 agy 聊天历史从原生 reader 恢复，重启后的正文只依赖原生记录。

协议层与 Agent 特例分离。Go 服务端承载传输，不引入常驻 Bun／Node 中间代理；某个第三方 CLI 自己需要的运行时属于该 Agent 的安装前提。

优先保持 `CLIRunner` 的既有公开入口和可选接口，内部向独立 ACP runner 分发。当前 workspace 不只调用 `Run`，还通过接口断言调用 `Stop`、`Close`、权限发现、fork、steering、归档、删除、重命名等；不能换成只实现 `AgentRunner` 的包装器后使原生功能消失。

ACP 不进入 Codex／Claude 的协议 switch 默认分支。生命周期入口同时覆盖两类 runner，并维持一个 chat 只能有一个有效执行实例的约束。

### 2.1 独立 ACP SDK 与连接器边界

自研协议内核作为 [`sdk/acp/`](../sdk/acp/README.md) 独立 Go module `spool/sdk/acp` 管理，仅依赖标准库。Spool 通过根模块的本地 `require`／`replace` 接入，内部不保留第二份协议实现。SDK 提供当前已实现的 ACP v1 子集，不是完整 schema SDK，也不依赖 Spool 的业务包。

版本基线对齐 ACP schema `1.38.0`：`SchemaVersion` 与 `SDKVersion` 同为 `1.38.0`，根模块依赖声明为 `v1.38.0`。握手的 `ProtocolVersion` 仍为整数 `1`，不随 schema 的次版本／修订版本变化。后续 schema 对齐须同时核对已支持能力和类型，更新版本基线、依赖声明及文档，不能仅改版本号或把子集标为全量实现。

| 功能层 | SDK | Spool 内部宿主 | 公共 Desktop／Web/PWA／Android |
| --- | --- | --- | --- |
| 文本、工具、审批、取消、多轮 | typed API 与传输 | 已接线、原生权威历史与瞬态投影 | 首批 Antigravity 已接线 |
| 多计划 items／Markdown、替换／删除、usage | typed 更新与有界快照 | `ACPState` 内部事件／结果 | 专用计划／usage UI 未开放 |
| 标题、boolean／select／speed | typed 方法与配置状态 | 确认标题／动态配置 | 动态 select／boolean／speed；rename 按能力开放 |
| 认证状态 | 连接级 typed 快照、显式 status／logout | 仅按需 status，不保存账号到聊天 | 安全的认证需要状态；不自动登录／退出 |
| 子 Agent、会话间消息、session 工具内容 | 受限状态树与 partial 合并 | 稳定 chat hooks、跨 Run 归属 | 共享任务卡与独立后台审批 |
| cursor、fork、rewind | 显式 unstable；有序 rewind 协调 | 原生完整 fork／可靠映射门控 | 完整 fork／agy AIR 回复 fork 按能力开放；agy rewind=false |
| quota、options | 显式 unstable 类型 | 不启用独立控制 | 未开放 |
| Library MCP／Skills | stdio／HTTP／SSE union | transport 门控／按需 loader | 分能力选择 MCP／MCP-backed Skills |

计划与 usage 不伪装成正文／工具；内部 `AgentEvent`／`AgentResult.ACPState` 不序列化，不新增 public SSE 或 Chat 字段。SDK 的 root／child 各自保留 usage，不重复汇总已包含 child 的父费用。标题使用 Agent 返回的规范化值；speed 使用实际 configId，不能通过配置提升宿主权限。

子 Agent 的完整契约包括父 prompt 返回后持续的 parent／child 文本、工具与审批及跨回合复用。稳定 chat hooks 接收完整 session 流，只用 Run callback 的旧调用不声明 subagents。SDK 保留有序 rewind 协调，但公共 agy rewind=false；只有可靠的原生身份／cursor 映射才能开放，SDK hook 不替代业务授权或自动触发操作。

- **SDK**：协议类型、结构化错误、通用 Client、有界 session registry、有序通知／响应、异步反向请求及连接清理。Client 身份和能力显式配置，不硬编码 Spool 或某个 Agent；默认 capability 仍为空。
- **Spool 宿主**：可信 profile、启动命令与环境、owned 进程、chat／回合所有权、审批和 grants、MCP token、秘密脱敏、原生历史适配与瞬态事件投影、必要元信息及公共分发。SDK 支持某项方法不代表宿主已授权或开放对应能力。
- **Agent 连接器**：agy、OpenCode 和其他 ACP 兼容 Agent 复用同一 SDK，各自维护启动／认证／配置／能力差异；Codex／Claude 保留原生连接器，DSH 使用独立原生连接器。独立模块不等于这些 Agent 已完成真实接入。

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

公共 App 首次启动前装配上述 hooks，首批只注册 Antigravity；parent／child 的脱敏实体与任务卡保存在有界实时状态中，不持久化为第二份历史。agy rewind 和独立子会话持久恢复未开放；真实 agy subagents 流仍需独立验收，OpenCode 尚未接入。DSH 的子 Agent 由独立原生连接器设计管理。

## 3. Agent 身份与注册

### 3.0 首批公共实现

- 注册表只注册默认关闭的内置 `acp:antigravity`；格式合法不等于 registered／enabled／installed。发现只做有界 initialize，不创建／恢复项目 session。
- 新客户端使用 `X-Spool-Client-Capabilities: agent-profiles-v1`，SSE／WS 使用 `agent_profiles=1`；响应设置 Vary。旧客户端只收到 native 可操作目录／导航／聊天，直接访问 ACP 返回 `409 agent_profiles_required`。标识不是权限凭证。
- `GET /api/chats/:id/agent` 只读状态；`config_catalog` 门控 `GET /api/agents/config`，当前用户须有目标项目的创建权或目标聊天的控制权。优先当前聊天有效确认目录、同 project／cwd 作用域候选，再回退同一有效 profile／环境根与版本的跨用户／跨项目／cwd 候选；候选只共享完整 schema，所有当前值为 null，不要求访问来源聊天。冷目录显示 Agent 默认，可直接发送；不以隐式 prepare 获取目录。`POST /agent` 与 `/agent/config` 经严格 JSON、CSRF、CanControl 后显式准备／恢复／配置，准备与清除保存配置置于已有聊天标题菜单，不在正文／草稿常驻连接管理区域；模型／thought／speed 在模型菜单，权限配置／执行 mode 使用独立权限入口，复用 native 的位置、盾牌和弹层；两个入口共享目录与完整草稿，分区操作不清除另一分区选择。空／默认新字段省略；boolean false 保留。
- agy 原始 Local 会话按项目／来源实际控制权限直接继续原 chat/native ID，不强制绑定个人行。读历史保持无 CLI；发送／准备复核来源身份与登录，不能回退新会话。同来源两入口互斥执行；导航在当前查看者可见的完整来源匹配下抑制副入口，不删除原始记录。零回合 prepared session 保持合法空数组合同，首次客户端快照须统一验证。
- Spool 自身 HTTP MCP 每轮新令牌，准备时仅握手，prompt 提交前复核再激活，结束永久撤销。agy 接入 stdio／HTTP／SSE ChatLibrary MCP，分别由 `library_stdio`／`library_mcp`／`library_sse` 门控；第三方凭据不使用 Spool bearer，不受 Code Mode 审批约束。`library_skills` 只开放 Spool MCP-backed 按需 loader，不冒充 agy 原生 discovery；未知／失效选择发送前拒绝，不静默丢弃。
- 本地 delete 先 `StopAndWait` 确认清理，只删除 Spool 记录，不承诺删除 Agent 原生存档。rename 等待 SDK 确认；fork 创建新 native ID 并独立验证，只复制必要元信息。三端入口统一在回复下方；Local 会话也按来源控制与项目创建权限开放。agy AIR 回复 fork 要求运行版本至少 1.5.28 和真实 step 锚点；调用过子智能体时只开放末尾完整 fork。agy rewind=false，三端按能力隐藏；native archive／转换、通用 cursor fork、原生 audio、steering 和强制只读工作流未开放。
- federation 的旧 `agents`／`delegate` 协议仍只面向 Codex／Claude；动态委派分别协商 `dsh-delegation` 与 `acp-delegation`，ACP 使用 `agents-acp`（及分页）目录和 `delegate-acp`／`delegate-acp-recover` 操作，首批仅 `acp:antigravity`。ACP 委派目录只包含真实确认的 model／thought_level／speed schema，不提供 permission／mode 覆盖，`model`／`reasoning_effort` 字段必须为空；旧对端不识别协商能力时隐藏目标，未知操作失败关闭。远端委派沿用同一原生会话、工作区和只读历史边界，不开放父 Agent 代审或其他 ACP profile。

### 3.1 稳定身份

推荐沿用会话现有的 `backend` 字段表达独立 Agent profile 身份：

| backend | transport | 展示名 |
| --- | --- | --- |
| `codex` | Codex 原生 RPC | Codex |
| `claude` | Claude stream-json | Claude Code |
| `acp:antigravity` | ACP | Antigravity |
| `acp:opencode` | ACP | OpenCode |
| `deepseek-harness` | DSH 原生 HTTP／WebSocket | DeepSeek Harness |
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

ACP 设计预置 agy、OpenCode 的命令模板，当前仅 agy 已注册；默认不自动安装、不自动登录、不自动启用。DSH 启动由独立原生设计管理。第三方命令配置是宿主执行信任边界，不是普通模型可调用的安装能力。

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

原生历史 turn／part ID 以 provider／instance／native session／step／kind／role 的确定性命名空间生成，工具优先保留真实 callID。实时 ID 保持连接代次和实体归属；合成 step-N 不冒充 ACP message／cursor，不套用 JSONL offset，也不按正文／时间猜配。转换和投影不持久保存正文。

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
| fork／精确历史锚点 | 完整同 Agent native fork 已接线；agy rewind 因缺少可靠原生映射而关闭，agy AIR 指定回复 fork 已接线，通用 cursor fork 未开放 |
| steering | 保持排队；没有已确认接口时不以第二次 prompt 冒充 |
| Skills | Spool MCP-backed 临时树／按需 loader；agy 原生 discovery 不冒充 |
| 强制只读审查／隔离会议处理 | 默认不可用，`StageReadOnly` 等请求必须在启动前拒绝 |
| 原生归档／删除／重命名／固定 | rename 确认 SDK 标题；delete／pin 是 Spool 本地操作，不冒充 native archive |

config options 保存 option ID、value、类别、候选项、当前值及作用域。model／thought level／speed 投影到模型选择器，权限配置与执行 mode 展示在独立权限入口，未知配置保留为 Other settings。模型与权限复用各自原生选项行；thought level 的 select 使用列表外的等级区域，以真实 choice name／value／顺序驱动，不移植 native effort 枚举，不将缺失或未知值自动选为首档；boolean 与分组仍按真实 schema 展示。正常模型／thinking／权限菜单不显示顶部“设置草稿 → Agent 默认”，聚焦选项，不堆叠说明或清理风险提示，不新增折叠说明区。权限只展示真实 choices；未选摘要为 Default，不假选默认项；真实 Default 使用原 config ID／value，stale 的“清除选择”仅清本地权限草稿；必要状态简洁展示，权限选择成功关闭、失败保持。category 优先，缺失／other 时只能由有官方契约证据的精确 profile＋ID 适配，不从任意名称、描述或值猜权限。两个入口只过滤展示，共享完整目录、待提交选择与确认值；分区保存或恢复默认不能丢弃其他分区。执行 mode 仍是 Agent 行为，不命名成宿主权限，也不转换为 native permission_mode。

按当前 session 返回的值校验并等待 Agent 确认后更新 UI。只读配置目录首先验证当前用户在**目标**项目的创建权限或目标聊天的控制权限；来源的安全 schema 是 Agent 级候选，可跨用户、项目及 cwd 复用，不以来源聊天可见性作为隔离条件。检索顺序为当前聊天的有效 `confirmed` → 同 project／cwd 作用域最新有效 `candidate` → 同一有效 Antigravity profile／环境根及版本的跨项目／worktree／cwd 最新有效 `candidate`。候选整份选取一个 `config_options` 快照，model／thought level／speed／permission／mode 同步更新，不能从其它旧快照补齐字段；所有 `current_value=null`，不共享来源当前选择、正文、账号、路径或来源身份。返回的 `scope` 始终绑定目标执行作用域，不能使用来源 fingerprint；没有有效快照则返回 `unavailable` 和空数组。该行为不改变既有 API 请求 schema。

每份来源缓存仍以 `acp_config_scope` 与状态正文的 generation 一致为前提，按当前 profile／环境根／版本及来源项目、实际 local／worktree／项目目录重算完整 fingerprint。来源目录移动、消失或失效，管理员修改 profile／环境根／版本，或 generation 不匹配时均拒绝旧快照；旧连接后续事件不能重贴新作用域，需新的真实连接重新确认。目标 cwd 变化使目标 `scope` 改变，只能重新取候选，不能沿用旧确认值。候选不覆盖真实会话目录，发送前仍按会话真实返回值重新验证；目录读取不 prepare、new／load／resume session，也不借用只含模型的宿主管理 `cached_models`。

Desktop 私有本机设置快照另外为每个 Agent 提供一份最新有效的缓存模型列表，按真实模型 ID 去重，不按项目分组，也不合并旧目录。真实会话返回新目录后更新缓存展示；快照仅包含模型 value／name／group，不返回项目、操作者、cwd、会话 ID、确认值、正文或凭据，不设置全局默认模型；普通 HTTP Agent 目录不附加这些宿主数据。Web/PWA 与 Android 不新增本机管理页。全局发现不在任意目录偷偷创建会话以获取配置。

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
- MCP 配置为严格 stdio／HTTP／SSE union：stdio 不带 wire `type`，使用 command／args／env 数组；HTTP／SSE 需要 Agent 显式 transport 能力。各 session entry point 统一验证，不混合字段，不拼 shell。
- 工具可用不代表原生 Skill discovery 可用。Spool MCP-backed Skills 完整物化文件树及执行位，prompt 只带有界 metadata catalog 和 loader 指令；`library.skills`／`library.skill` 每次复核当前 turn、选择、revision 和真实 grant。正文／脚本／二进制按需分块读取，不执行脚本、不增加宿主权限；不能将完整 Skills 指令偷偷作为普通用户输入保存。
- 资源／凭据／Skills revision 和实际配置参与恢复复用键；旧进程停止并确认清理后才删除物化树。Prepare 使用 load 的显式 MCP 空数组，避免 resume 的省略字段残留资源。

## 9. 原生历史、发现与绑定

### 9.1 唯一原生权威与公共投影

持久历史来自 Agent 自身记录，不来自 Spool 的 ACP 正文表。读取链路是 **原始 history → SDK ACP 表示 → 公共展示投影 → model／前端**，实时 ACP 事件复用同一消息／工具展示核心。转换只在有界内存内执行，不启动 CLI、不 load／resume／prompt，不触发业务 hooks 或历史正文写入。SDK 仅依赖标准库，不引入 provider DB、Spool 业务或 model 依赖。

Spool 只保存 session／profile／cwd 关联、配置、状态、step 身份、操作者和审批审计等必要元信息；运行 overlay 保持 session／generation／owner 归属，不将晚更新迁入下一回合。正文展示不依赖精确归属：未接管的实时批次只显示发送前原生前缀与实时回合，不追加原生尾部副本；baseline 只作展示分界。agy 的 canonical `messageId=step-<idx>` 经非 replay、root session、固定 owner、成功原生投影及唯一一致归属检查后提供身份依据，不按正文、时间或唯一新步骤猜操作者。

自动接管还须确认完整快照、原生终态、实时结束、最新消息／思考／工具正文覆盖及读取期间 generation／内存修订不变；wire 身份不是完整落盘证明。已知 step／输出未确认显示 pending，缺少 messageId 本身不阻塞基本聊天，也不强制 pending。空闲显式完整 GET/history 返回独立原生视图，不追加实时正文；有界未确认内存保留，但已替换视图不被后续普通快照／新发送复活。实时批次 source_id 稳定，切换来源原子替换，三端拒绝旧页；分页不触发整体切换。重启后只读原生记录。Spool 不创建历史正文表或全文索引，也不通过 JSONL 镜像或 metadata JSON 保存正文。

全部 agy 聊天——外部 Local、新建、已绑定——均走原生 SQLite／protobuf reader，再转 ACP 和公共展示。原生 step 与 ACP cursor 身份明确区分；locator 验证有效 profile 环境、instance／identity、native ID 与 cwd，同 ID 多候选／来源冲突拒绝。源 DB／WAL 使用 owned 私有一致性快照，源文件只读。missing／unavailable／partial／pending 分别报告；缺源不静默显示空聊天，不建立 Spool 正文副本。查看、分页、工具详情不取得执行会话所有权。

### 9.2 外部发现与元信息绑定

发现遵守项目／worktree、共享及归属检查；只读权限不等于恢复／执行权限，不能仅凭相同 session ID 替换来源。agy reader 本轮实现；OpenCode 后续接自己的 reader，复用原生 → ACP → 公共投影入口。无 reader 的 ACP profile 只有实时交互，不默认建立持久正文存储。DSH 通过原生历史 API 读取与发现，不经过 ACP；Codex／Claude 原生连接器不变。

外部 agy local_session 按实际项目／本地共享控制权限直接续聊，沿用原行／native ID／cwd；读取权限不自动授予执行权限，发送前后复核登录和来源，运行投影不能被 Local 只读历史遮蔽。同来源连接互斥但不锁外部 CLI。`POST /api/chats/native-bind` 仅作可选服务端元信息绑定保留，普通聊天 UI 不暴露“接入 Spool”按钮，只有 history_bind=true 才开放该接口，body 仍为 `{project_id,source_id,source_version}`；opaque source 不暴露宿主路径，不新增空／默认字段。提交前复核当前登录、可读来源、项目创建权、版本和 profile／cwd／identity，绑定幂等且不启动 Agent。Prepare／继续仍为显式执行动作，恢复失败不能偷偷新建。

native_history 保持 source_id／version／status／skipped_steps?，新增 pending 表示原生写入未确认。源删除后即不可用，重启只读取原生记录。详见[agy 原生历史与限制](acp-antigravity.zh-CN.md#6-历史与当前未开放能力)。

### 9.3 搜索

暂不支持 agy 历史正文搜索，不广告 history_search；三端移除全文按钮、弹窗、请求及专用定位状态，保留普通 sidebar 标题筛选。不创建正文索引或注册正文搜索 API。

### 9.4 完整 fork 与 rewind 门控

完整 native fork 先停止源连接，在独立短命连接 initialize → load 原 session（MCP 空数组）→ unstable fork，不 prompt。新 native ID 独立定位和验证，只复制必要配置、项目／cwd 和资源选择元信息，不复制 DTO／实体正文、源 path、collaborators／审批／grants 或无证据的 actor 映射。remote_created_local_unsaved 明确表示远端已创建但本地保存失败，不盲重试或偷偷删除远端；逐回合／逐游标 fork 和跨 Agent 转换未开放。

agy rewind 本轮明确关闭：原生 step／ACP cursor 尚无可靠映射，后端 rewind=false，GET／POST 在调用 runner 前拒绝，客户端未暴露 rewind UI。SDK／runner 的协议支持保留，但不能据此广告公共功能；其他无可靠 reader／映射的 ACP profile 同样不承诺持久历史回退。工作文件不回滚，Codex／Claude 不受影响。原生后台任务恢复、steering／native archive 仍未接线。

## 10. 三端一致性

| 客户端 | 必须覆盖 |
| --- | --- |
| Desktop | 共享 Web 聊天 UI、宿主 profile 设置、实际 CLI 路径发现、打包资源 |
| Web/PWA | Agent／模型选择、动态选项、权限与表单、附件门控与媒体块发送、队列、停止、重连和历史 |
| Android | NativeAgentModelMenu、NativeModelSelection、NativePermissionMenu、附件门控、工具／审批／历史渲染、图标资源 |
| 共享契约 | Backend、Agent catalog、config options、能力状态、错误与文案、请求省略 |

**通用 ACP 会话附件**：ACP 附件发送与准入位于通用 ACP 层，由 `initialize` 的 `promptCapabilities.image` 派生公共 `capabilities.media`（注册表 catalog 与会话 `agent_state` 均发布，新建／未准备／`native_history` 及断线状态使用当前 catalog 的媒体发现值，已连接时以会话实测为准；实际发送再验证本次连接，旧快照不修改其它已协商能力）。出站 JSON-RPC 连接使用独立的 `OutgoingMessageBytes`（32 MiB）以容纳 Spool 上限内的多张图片，入站仍维持 2 MiB 限制；图片附件以 `ContentBlock(type="image")`（含 `file://` URI 与 base64）发送，非图片附件以 `ContentBlock(type="resource_link")` 发送并在文本块末尾附带统一附件标记。未来接入的新 ACP Agent（如 OpenCode 或自定义 profile）只需广告标准 `promptCapabilities`，即可自动复用完整的发送管线与三端附件 UI，无需逐个重做；仅当为其编写独立原生历史 reader 时，才按各自原生格式解码历史附件。DSH 原生附件遵循独立设计与模型能力，不由 ACP 声明推导。

新的 ACP Agent 不得被二选一逻辑显示为 Codex／Claude。未知身份用安全通用图标和实际展示名；不能因未匹配 Claude 就默认使用 Codex 图标，也不能把所有非 Codex 的 unrestricted 模式设为 bypassPermissions。

权限、模型和能力文案来自一致的服务端契约及 locale catalog。服务端禁止的操作，三端都不得仍显示为可用。没有 permission mode 的 ACP 必须支持合法的“Agent 默认／无选择器”请求，不能强制填入 Claude／Codex 的权限值。Android 必须检查独立原生实现和生成／打包图标，不能只改 Web。

首批三端已接线 Antigravity 身份、显式准备、动态配置、空 native permission mode、后台审批和本地删除；不支持的能力隐藏或说明。共享任务卡的可选 `work_state` 使用同样标签与动态表现，Android 图标／文案由生成器同步并检查 notices；Codex／Claude 原生行为保留。真实模型流程仍需另外授权，不能用 fixture 或握手结果代替。

不要求 Web／Android 在本机安装 CLI；执行和登录状态属于连接的服务主机。远程客户端只展示状态及安全的管理员操作入口。

## 11. 分阶段实施

| 阶段 | 内容 | 出口条件 |
| --- | --- | --- |
| A：通用内部内核 | 独立 SDK、有界传输、owned 进程、文本／工具、审批、停止、HTTP MCP 参数；内部计划／usage／标题／配置；可信 chat hooks 与跨 Run subagents／消息／任务卡；SDK unstable 显式装配 | mock 契约、lifecycle race、跨端任务卡和原生回归；不注册公共 backend／API，不宣称持久正文、真实 Agent 或 rewind 可用 |
| B：公共契约与 agy | 公共分发、opaque session 元信息绑定、原生 → ACP → 公共投影历史、瞬态运行 overlay、跨 runner 所有权和三端升级协商；agy 启动、认证、配置、MCP 与显式恢复 | 原生请求不变；三端不误标 Agent；真实 dispatcher／grants 与原生只读／不保存正文合同验收 |
| C：OpenCode | 复用公共层，接入 `opencode acp`、认证分支、primary Agent、同 cwd MCP、配置与恢复 | OpenCode 独立验收；child／表单等扩展另行门控 |
| D：通用扩展 | 管理员自定义 profile、更多媒体／命令与表单 | 不改公共传输即可增加 profile；各扩展按能力与三端支持门控 |
| E：高级能力 | 原生历史 reader、steering、精确 fork、Skills、子会话持久恢复等 | 每项独立完成版本／权限／历史一致性测试 |

该顺序仅管理 ACP 实施分批；DSH 采用 [独立原生路线](dsh-integration-design.zh-CN.md#13-分阶段实施与验收)。每个 profile 独立记录验收状态，可以分别开放已通过的基础能力；某个未完成认证／实机验收的 profile 保持不可用或待验证，不用另一种 Agent 的成功代替它的验收，也不自动降为另一种 Agent。

阶段 A 已实现，阶段 B 的公共层与 agy profile 已接线，真实登录后的验收仍待授权。2026-12-13 隔离 agy 1.5.29 完成 initialize、声明 load／resume／HTTP MCP，未登录 session/new 返回结构化认证错误；help stdout 为空，不能据固定参数启动成功断言遥测／worker 内部效果已验证。OpenCode 尚未完成本机握手；二者都未完成真实 prompt、审批、MCP 与恢复验收。DSH 的原生探测与验收状态见独立文档。官方声明、fixture 和握手成功不能代替这些检查。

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
4. **历史读取与执行恢复混淆**：原生 reader 只读，metadata 绑定与 load／resume 独立；缺源不可用，不建立正文副本。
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
