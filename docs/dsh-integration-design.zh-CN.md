# DeepSeek Harness／DSH 原生 API 集成设计

状态：设计方案，尚未实现公共 DSH backend。2026-12-16 确定采用 **Go 服务端直连 DSH 原生 HTTP RPC／WebSocket**；本文是 DSH 集成的唯一实施设计，旧 ACP 设计已删除。本文中的 DSH 专指 DeepSeek Harness。

## 1. 路线与目标

```text
Desktop／Web/PWA／Android
  → Spool API、项目权限、chat 执行准入
    → DSHRunner：会话、回合、事件投影、审批、资源授权
      → Go 原生客户端：HTTP RPC + /api/remote.mux
        → 受管 DSH Web Host：dsh --profile web --no-open
          → DSH 原生 Agent、工具、模型与会话存储
```

- 规划独立 backend `deepseek-harness`，展示名 DeepSeek Harness，transport `dsh-native`；这些标识尚未注册。身份不随 DSH 版本变化，不使用 `acp:deepseek-harness`，不冒充 Codex／Claude。
- 使用官方 launcher 和已安装运行时。Go 负责协议与业务适配，不引入常驻 Node／Bun 中间代理，不提取 app.asar 内部模块作为启动入口。
- 首个发布目标是原生文本多轮、工具／thinking、审批与结构化问答、停止、原生历史、动态模型／推理强度／权限，以及完成授权隔离的 Spool MCP。高级能力逐项开放。
- 不自动退回 ACP／SDK／headless，不自动安装、升级、登录、重置 DSH 或启用实验插件。协议选择变化必须有独立设计与数据兼容验证。
- 首期仅管理本机 Host；连接管理员提供的远端 DSH 是后续范围，需要额外的版本身份、TLS、信任与生命周期契约。Web／Android 连接的是 Spool 服务主机，无需安装 DSH。

## 2. 证据与版本基线

| 基线 | 已确认事实 | 验证范围 |
| --- | --- | --- |
| 本机 `0.2.2-rc.5` | 应用内 launcher 可执行；隔离 Web Host 的 token 交换、mux 建连、`session/list`、`permissionPresets/catalog` 成功 | 无真实凭据、无 prompt；不是推理／审批／恢复验收 |
| `dsh-v0.3.0-rc.3`，commit `181d6850adc0aee018af2e4d66def7f42f23e3be` | 已通过 `gh` 核对固定 tag 的原生连接、会话、问答、模型、MCP、CUA 文档与源码 | 未安装或运行该版本；所有运行行为仍待联调 |
| 旧 tag `dsh-v0.2.2-rc.5`，commit `9c2670d3bce5275e0d1610272958121af87787bb` | 用作接口与语义差异对照 | 不能据两个端点版本推断所有中间版本 |

rc.3 相对 rc.2 主要改善 Computer Use，并新增问答 deadline 控制；整个 0.3 系列相对旧基线还涉及认证拆分、模型接口迁移、MCP 与连接器、侧边会话和子 Agent 选模。普通会话、历史、实时流、取消、队列和普通 fork 旧版已经存在。

实施优先验证 rc.3；rc.5 保留为独立兼容候选，只有其核心契约和验收通过后才进入支持列表。当前没有已经通过 Spool 验收的 DSH 原生版本，不将源码存在写成产品支持。

## 3. 宿主、安装与配置

### 3.1 launcher 与启动

发现依次考虑管理员显式 executable、有效环境 PATH 和已知官方安装位置；不在项目 cwd 中重新搜索 executable。macOS 已确认的应用内路径为：

```text
/Applications/DeepSeek Harness.app/Contents/Resources/runtime/cli/bin/dsh
```

固定绝对路径后以参数数组调用。已在本机旧版验证的启动形式：

```sh
dsh --profile web --patch /absolute/managed-overlay.yml --no-open --host 127.0.0.1 --port 0
```

`--patch` 属于启动层，必须放在 Web 参数之前；rc.3 的参数、随机端口与就绪输出格式仍需按版本验证。stdout 是启动／运行日志，不是 JSON-RPC；独立有界读取 stdout／stderr，仅在内存提取实际 loopback URL 和启动 token，输出诊断前脱敏。就绪超时不发送 prompt。

Host 只监听 loopback，API 不直接暴露给 Spool 客户端。普通聊天不能指定 executable、环境、overlay、Host URL 或原生存储目录。Host 配置仅由主机管理员维护。

### 3.2 所有权与共享范围

首期采用 **同一有效 DSH home／profile 配置一个受管 Host**，由 Host 内的原生 session 区分 chat。连接管理器以规范化 home 标识加互斥锁，同一 home 的配置修订或 profile 变化也不能重复拉起另一个写入 Host；原实例排空并确认退出后才能切换。不同 home 才能独立并行运行。同一原生 session 的多个 Spool 入口只能持有一个执行租约。不同 chat 共享 Host 不共享审批、正文缓存、输入队列或业务 grant。

优先使用管理员明确创建的 Spool 专用 DSH home，稳定保存原生会话；这是生产数据，不能放进 disposable run。若选择已有 home，需明确允许发现哪些历史，不自动复制凭据、导入全部会话或改写原配置。与外部 DSH Desktop／CLI 对同一 home 或 session 的并发兼容性必须验证；Spool 的锁不能约束外部程序。无法验证时要求独立 home，不并发写同一存储。

- Host 管理器持有进程、mux、认证、重连及引用计数；chat runner 持有 session／turn 所有权。
- 普通 Stop 只取消目标 chat 及已确认属于它的工作，不终止共享 Host。Host 级故障或强制回收会影响所有关联 chat，必须逐一结算为 interrupted／failed。
- 只有无活跃会话工作、后台任务、审批、已接受队列输入及操作 reservation 时，才允许空闲回收。读历史引用与执行引用独立。
- Linux／Windows／macOS 分别验证进程清理。现有 ACP 对 agy 的 macOS 有限进程组策略不是 DSH 已获准或已验证的清理策略；不能直接复制其兼容例外。
- 若某平台无法确认清理，报告 `cleanup_unverified` 并阻止自动重建；不按 dsh／Electron 名称杀其他实例，不对已经退出的旧 PID／PGID 重试。

共享 Host 属于同一管理员信任域，不是多租户 OS 沙箱。DSH 原生工具有宿主访问能力；Spool 项目授权与 MCP grant 不等于文件系统隔离。需要强制 `StageReadOnly` 或独立隔离的工作流，在具备可验证策略前拒绝使用 DSH。

### 3.3 配置与隐私

有效配置身份包括 launcher、版本、DSH home、profile／overlay 修订和宿主实例。DSH shipped profile 首次启动可能初始化文件，插件配置也可能触发热重载；发现与测试使用隔离 home，生产不运行重置 profile 或自动安装命令。

管理员修改配置在空闲处应用；运行中的实例继续绑定原修订，新修订在旧实例排空后生效。受管 profile／overlay 在运行期间保持固定，外部 HMR 变化视为配置失效，暂停新输入并重新验证；不假设文件改动对旧实例无影响。启动时单独核对所选版本的遥测设置，不能把某个旧插件 ID 的禁用推断为所有版本遥测均关闭。完整 config dump、环境、Cookie、token、provider 凭据和 home 路径不下发普通客户端，不留在诊断报告。

## 4. Go 客户端与连接协议

### 4.1 认证与握手

1. 启动受管 Host，确认实际监听地址属于预期 loopback 实例。
2. 通过 `/connect?token=…&interactions=answer` 交换 API Cookie；token 和 Cookie 仅保存在服务端内存，重定向只接受该实例的预期目标。
3. 建立唯一 `/api/remote.mux` socket，打开 `$events`，收到 `ready` 后发布新的连接 generation。
4. 读取必要的只读目录与状态，建立有效能力，再允许执行。

需要审批／问答时必须使用 `interactions=answer`，且当前原生转发 waterfall 仅 owner Peer 能回答。DSH owner Cookie 不代表 Spool 用户权限，所有请求仍先检查 Spool 用户、项目、chat 和来源。

rc.3 默认 token provider 在 mux 关闭时撤销 API Cookie；重连需要重新交换，不能无限复用旧 Cookie。Host 重启使用新实例、新 token 与新 generation。首期实现默认 token provider；自定义 AuthenticationProvider 只作为后续扩展，不依赖其存在才能完成基本接入。

### 4.2 HTTP RPC

原生协议使用 Connection 信封，不是标准 JSON-RPC，也不是直接提交 `args`。下面的 `session/list` 示例使用已核对的 `_request` 参数名：

```json
{
  "type": "client-request",
  "rpcId": "opaque-request-id",
  "method": "session/list",
  "payload": {"args": {"_request": {}}}
}
```

响应为 `server-response`，结果在 `result.ok/value/error` 中。HTTP 200 仍可能是业务失败，必须验证信封、rpcId 和结构化结果。方法参数名、可选字段、unary／stream 模式由版本适配器提供，不反射猜字段或向上游发送 Spool 私有属性。

### 4.3 mux、边界与重连

客户端帧为 `open / item / end / cancel`，服务端帧为 `item / error / end`；每条逻辑流用独立 streamId。Go 复用仓库现有 WebSocket 依赖，实现单 reader、串行 writer、流取消、heartbeat、背压、有界消息与待请求数；用户交互不能阻塞 reader。流错误与整个 socket 断开分别处理。

- `$events` 提供 `ready / emit / waterfall / cancel`；通过 HTTP `$events/result` 返回对应结果。绑定 clientId、eventId、agentId、Host 实例及 generation。owner 事件流可能覆盖整个 Host，必须先按已验证的 root／child 归属路由；未绑定 Agent 的内容不发给客户端、不按当前前台 chat 猜归属，也不代答其审批。仅对归属明确且由 Spool 接管的请求应用后述交互策略。
- 普通 emit 为 best-effort，不会回放。重连先恢复事件入口，再读取 baseline／目录、重新打开 follow；不能靠重订阅 emit 恢复可靠状态。
- 原生仍 pending 的 waterfall 可在重连后重放。旧 generation 的 UI 回应全部失效；仅在同一 Host 证明该请求仍 pending 后重新发布新的可操作卡片，不能重发旧批准。
- 断线后的写请求先进入“结果待确认”。查询原生记录确认是否已接受，不能自动重发 prompt、命令、fork、选模或审批。
- 有界退避重连，超过预算报告不可用；未知协议／不兼容信封停止恢复，不无限重连，不自动换协议。

## 5. 按版本与运行条件计算能力

### 5.1 能力来源

rc.3 的 `$events.ready` 仅提供 clientId 和 `host.home`，没有完整版本、协议版本或能力清单。官方 Client 的 Remote contribution 是构建时挂载，不能当作服务端动态发现接口。

本地版本从**实际启动的 launcher**读取并与该进程实例绑定；安装文件变化后新进程重新探测，不能用磁盘上的新版本覆盖仍在运行的旧实例。语义版本解析保留原始字符串、prerelease、build 信息；禁止字符串排序或用 `>= 0.3.0` 统一放行所有未来版本。

证据分为：固定 tag／commit 的契约、对应版本的离线 fixture、隔离协议联调、获准真实模型验收。源码确认不等于运行验证；版本、功能适配完成度与验证状态分开记录。

### 5.2 适配档案与初始矩阵

每个已验证档案拥有明确版本集合或经验证的范围、启动方式、认证、请求 codec、事件 codec、错误分类、历史格式及功能语义。版本规则集中在 Go 适配层，客户端不比较 DSH 版本。

| 契约／能力 | `0.2.2-rc.5` | `0.3.0-rc.3` |
| --- | --- | --- |
| 会话、取消、历史、实时流、队列、普通 fork | 原生已存在 | 原生已存在 |
| 模型目录 | `session/modelCatalog` | `models/catalog` |
| 默认模型初始化 | `session/initializeDefaultModel` | `models/initializeDefaultModel` |
| side fork | 不支持 | `session/fork` 的 `origin: 'side'` |
| 子 Agent 独立选模 | 不支持 | `subagent.selectModelByUser` |
| Host 问答 deadline | 不支持新分支 | `watchTimeout / holdTimeout`；旧 `attachWait` 仍存在 |
| MCP 按需加载 | 不具备新版契约 | 插件可选；加载状态属于当前 Agent |
| 会话自动续跑 | 无该组件 | experimental，可选且默认关闭 |
| rewind | 不开放 | 实验组件已移除，不开放 |

该矩阵是已核对的上游差异，不是当前 Spool 功能开关表。完整／截点 fork 与 side 分别门控；即便某方法名两版都存在，也必须确认新增参数的语义，防止旧版忽略后执行另一种操作。

未知版本可显示安装信息和明确的未验证原因；仅当匹配已通过核心契约检查的兼容档案时才允许基础执行，可选能力保持 unknown。没有匹配档案时阻止执行，保留已能可靠读取的历史。管理员启用 Agent 不构成跳过契约验证的版本豁免。

### 5.3 运行时确认与状态

在已有受管 Host 上按需读取模型／权限目录、被动会话状态和可选 `pluginInventory/list`。插件清单能报告启用、pending／loading／active／failed 等阶段及 preset 组合，但只是即时诊断快照，没有通用方法目录，也不证明完整链路就绪。纯安装发现不创建 session；只读历史不激活 Agent。

禁止调用 prompt、fork、选模、审批、`holdTimeout` 或 `initializeDefaultModel` 来探测能力。不存在安全只读探测的写能力，依赖版本契约、组件证据及离线／隔离验收，首次真实调用仍完整校验。

建议内部能力记录：

| 维度 | 取值／用途 |
| --- | --- |
| support | `supported / unsupported / unknown`，表示接口与语义是否已确认 |
| verification | `source / fixture / protocol / live`，记录当前证据，不自动提升 |
| availability | `available / disabled / unavailable / unknown`，表示当前组件、平台、模型与会话条件 |
| reason | 稳定原因码，如 `version_unverified / plugin_disabled / plugin_failed / model_unsupported / source_is_side` |

证据与状态分开。实际开放条件为：匹配兼容契约、Spool 已实现、该功能达到规定验收门槛、组件与会话可用、三端契约可用。用户授权单独检查，不能把“支持 MCP／CUA”当作获得某资源授权。

`AgentCapabilities` 继续只投影宿主已接线能力；可选的 `capability_status` 响应元数据补充原因和不透明 `capability_revision`，不透传原生插件清单、路径或账号。新字段属于拟议 API，尚未实现。catalog 是非会话候选，会话快照更具体；旧客户端忽略未知响应字段，新客户端把缺失的可选 DSH 能力视为不可用。

### 5.4 降级与失效

- 已知端点缺失可以在版本档案明确允许时选择另一个**等价只读**接口；不因认证失败、provider 凭据缺失、超时或网络错误改用旧接口。
- `gateway/invocation-unavailable`、`service-unavailable`、`method-unavailable` 等需结合端点、档案与插件状态解释，不能统一永久标为“不支持”；`arguments-invalid / signature-invalid` 表示契约问题，禁止逐字段试错重放写请求。
- `subagent/model-selection-unconfirmed` 等结果不确定错误先回读状态。创建成功但 Spool 元信息保存失败，保留远端 ID，明确报告部分成功，不能盲重试或偷偷删除远端对象。
- 缓存按 Host 实例、实际版本、配置修订、模型／preset 和 session 条件隔离；配置变更、重启、重连、目录失效和明确接口变化后重算。旧 generation 的事件不能覆盖新能力。
- 组件失效在空闲处刷新；首次调用遇到组件变化立即失效对应能力并发布状态。插件清单没有订阅，不宣称所有变化即时可知。每次执行都重新准入。

## 6. 会话与回合

首个新会话用 `session/create`，固定授权 cwd 或已验证 workspaceId，并选择已核对的 coding preset；不自动使用 Chat preset。`agentPreset` 与权限模式分开，普通 Chat preset 的工具限制不代表 coding 权限或 OS 沙箱。

保存 `(Spool backend, host identity, config revision, native sessionId, cwd, preset)` 绑定；sessionId 是不透明值，不当作路径。已有会话发送前重新验证绑定、权限与来源，不能用 `session/create` 冒充恢复失败后的新会话。

```text
授权与执行租约 → 获取 Host／generation → 版本与会话能力校验
→ 创建或定位原生 session → 建立 passive follow／state 基线
→ 应用并确认模型、权限与资源 → 提交前再次授权
→ session/prompt → 持续处理持久事件、实时帧和交互
→ 确认该输入及其关联工作终态 → 撤销 grant → 发布最终状态
```

- `session/prompt` 的 `requestId` 与一个逻辑输入稳定绑定；`accepted: true` 仅表示入队。持久化必要 ID 映射，不能以 HTTP 响应或最后一块文本结算回合。
- 首期消息队列由 Spool 管理，一次仅提交一个前台输入，避免两套队列同时自动投递。`mode: 'steer'` 与 `updateQueue` 在对应投递、edit/remove、取消语义验证后再开放；没有接收证据不发布 steered。
- 主回合结束后仍有相关 child／后台工作或 pending 交互时，持续观察并保留工作归属。后台审批不复用上一 Run 的 callbacks 或过期 grant；任务卡不把未知／沉默当 completed。
- `session/cancel` 是取消请求，等待 state／持久终态确认。该方法保留 inbox，Stop 必须处理 Spool 队列及已被 DSH 接受的待处理输入；不能取消后下一条又自动执行。
- 取消不能确认时标记 interrupted／取消未确认并禁止该 session 新执行。强制重启共享 Host 是影响全部 chat 的宿主级操作，不能由单个 chat 的普通 Stop 隐式触发。
- 服务／Host 重启不自动续跑，不重发 prompt。实验 `sessionAutoResume` 默认不启用；以后启用时，恢复候选、用户决定与新 grant 必须进入 Spool 的恢复策略。

## 7. 历史、实时流与持久化

**DSH 原生持久日志是正文权威来源。** Spool 保存必要 session／request／turn／事件身份绑定、配置、操作者元信息、状态和审批审计；不建立 prompt、reply、thinking、工具正文的 SQLite 表、JSONL 镜像或全文索引。实时显示保留有界内存 overlay。

首期通过原生 API 读历史：`session/list` 发现元信息，`events/page` 分页，`follow` 初始 snapshot 后接连续持久事件；不优先实现私有日志文件 reader。DSH Host 可以为查询启动，但需要禁用会自动执行工作的可选组合，且读取路径不能激活／恢复 Agent：`follow` 省略 `activate`，不发送 prompt。这个边界与 agy 的“读取不启动 CLI”不同，必须在诊断和测试中明确。

- 持久事件以 Host／来源身份、native sessionId、seq 定位；派生 turn／message／tool 保留原生身份。seq 是当前 session 内事件位置，不是文件 offset 或全局时钟。
- `assistantStream: true` 提供 cursorless 的 start/chunk/end，按 attemptId、revision、index 合并。committed 关联持久 seq 后原子替换实时内容，abandoned 撤回；不能把两者追加成两条回答。
- follow 重连以 snapshot／cursor 重建，缺口使用持久分页补齐。projection 更新可能一批 append 只发布最终值，其 seq 是覆盖水位；不能要求每条日志都有 projection，也不能比较 cached 提示和当前 sequenced 水位。
- 原生 flush 是否确认需专门验收，持久事件通知不自动等于已落盘。未确认内容报告 pending；源缺失为 unavailable，坏记录／不完整支持为 partial，不能显示为空或回退 Spool 正文副本。
- 复用现有 opaque source_id／version 和分页协议。来源切换原子替换视图，三端拒绝旧页；不按正文、时间或“唯一新消息”猜归属。
- 查询全程应用项目／worktree、归属与共享检查。不能把 owner API 返回的所有会话发给客户端，也不能仅凭相同 native ID 合并不同 home／实例的历史。
- 外部 Local 发现、绑定和直接继续在来源与并发语义验证后单独开放。首个核心验收必须包含 Spool 创建会话在重启后的历史重开；高级发现失败不能破坏这些聊天。

文件 reader 如将来需要，另行验证版本、Zstandard、继承前缀、并发尾记录和只读打开，不拿旧 Codeg reader 直接替代原生 API 契约。

## 8. 工具、审批与用户问答

工具按 `(session, callId)` 合并，保留状态、参数、结果、位置和 diff。thinking、计划、usage 与正文分开；优先复用共享投影和工具展示，不依据文本猜原生状态。未知只读事件有界诊断；未知交互明确 unavailable／拒绝，不自动允许。

审批与问答绑定用户、项目、chat、实际 Agent／session、turn 或后台 owner、Host 实例、generation 和原生 eventId。首个有效回答结算，重复／过期／取消／旧连接返回失效；reader 始终继续工作。当前 approval waterfall 的结果保留 `allowed-once / rejected / cancelled / unavailable`，不虚构永久允许范围。

问答必须区分三种生命周期：

| 类型 | 处理 |
| --- | --- |
| 当前阻塞 waterfall | 通过原 `$events/result` 回答，不改走延迟 answer |
| 旧 `wait: {callId, timed?}` | `attachWait` 接管前台等待；只有进入 continued／pending 的问题才通过 `userQuestions.answer` 晚答 |
| 新 `timeout: {id}` | `watchTimeout` 仅观察剩余时间；`holdTimeout` 永久停用本次 deadline，仍须用户回答；与旧 wait 分支互斥 |

新 Host timeout 到期会失败，不自动转成可晚答问题。`callId` 与 deadline `id` 不能混用。三端根据 Host 状态显示剩余时间；本地倒计时只用于展示，超时／cancel 后撤掉可操作卡片，迟到点击不批准。只有用户开始处理该问题的实际操作才触发 hold，页面恢复／后台订阅不能自动停用 deadline。

CUA 的默认 30 秒审批超时属于挂载 `ui-cua` 的 Web／Desktop 组合，并非所有 profile 都有。切换会话／卡片交互的 hold 语义需由 Spool 显式接线；不能假定上游 UI 在场。应用授权、系统输入授权、一次性介绍与普通工具审批分别映射。

审批明细与流内容在发布前脱敏和限制体积；不能截断后把残缺参数当作可批准请求。原生凭据、Cookie 和 MCP token 不进入公共正文、工具详情或审计。

## 9. 模型、权限、命令与媒体

- 新版从 `models/catalog` 读取 provider 分组、模型、默认值及 reasoning efforts，旧版使用档案指定的旧接口。保留实际 provider／model／effort ID，不硬编码 `off/low/high/max`，不复用其他 Agent 的默认值。
- `models/initializeDefaultModel` 会修改默认值，不用于发现。普通选模只修改当前 session，等待确认并回读权威值；模型变化后重新验证 effort 和图片能力。
- `permissionPresets/catalog` 本机旧版返回 read-only、workspace-write、danger-full-access，默认 workspace-write；这些只是该配置的目录证据。rc.3 已核对的原生写入接口是 `permissionPresets/set`，参数为 `args.request = {sessionId, preset}`，返回 `{currentValue}`；仅接受当前 Host 持有的 live session，离线历史不能直接修改。读取 `permissions` projection 确认当前值；`custom` 只表示现有组合，不作为可选项，`auto` 仅在对应 integration 存活时可选且不能当未来会话默认值。旧版的写入方法另行核对，不能据新版推断。原生 `/permission <preset>` 是命令路径，只有档案确认等价且命令可用时才作为明确选定的适配方式，不在写入结果未知时自动切换重试。
- DSH permission preset 不映射为 Claude bypassPermissions／Codex fullAccess，也不被视为满足 Spool 强制隔离工作流。未知旧选择明确失效，不自动提高权限。
- `commands/list` 与 `commands/execute` 处理真实原生命令，`skills/list` 单独发现。命令目录与执行在实际 session 作用域；未知命令不转普通 prompt，不把所有 slash command 当 Skill。
- 原生内容协议支持的图片／附件按当前模型、MIME、大小、上传／持久引用和权限契约分别验证；ACP 旧版 image=false 不约束原生路径，也不能仅凭模型支持图片就将公共 media=true。
- `session/attachment` 的原生权限范围不能证明图片属于目标 chat。Spool 必须验证附件引用来自该可读 session 的真实事件，只代理允许的引用；不提供任意附件 ID 查询入口。
- ASR 后文本继续走普通文本路径；原生音频、额外目录、任意系统提示等在独立验证前不开放。

## 10. MCP、Code Mode 与 Library

这是公共发布前的独立接入工作，不因 DSH 支持 MCP 就直接打开 Spool 的 library 能力。

rc.3 的 `mcpManager.watch/restart/probe` 是 Remote；`mcpManager.register` 是宿主插件 API，**没有据此可直接调用的 HTTP register 端点**。默认 manager 属于 Host，不能把某个 chat 选中的资源写入全局配置，导致其他 session 获得其工具或凭据。

首期选择受控的 session／preset 装配：实现由 Spool 维护、固定版本、管理员启用的 Cordis 组合／桥接插件，在 Agent 自有 scope 安装 MCP；Go 传入已验证的资源描述和短期身份。若需要额外 Remote，它是我们新实现的受限桥接契约，不冒充 DSH 原生接口。其安装方式、session scope 生命周期及受限通信在 P0 先验证；做不到隔离则 Library／Code Mode 保持关闭，选中资源发送前明确拒绝。

- 复用 Spool 生产 capability dispatcher、schema、grants 与审批；DSH 不另建业务授权。
- grant 绑定真实用户／项目／chat／turn，提交前复核，接受执行才激活，终态／停止／来源失效后撤销。child 仅获得可证明属于当前授权工作的范围，不能共享可变 grant。
- token 和第三方凭据仅沿服务端／受管插件通道传递，不写用户全局 patch、命令行参数、共享正文或诊断；核验 DSH 原生日志的凭据持久化行为，不能承诺第三方存储绝不记录。
- 资源更新只在空闲处替换 session scope，并确认旧调用结束；复用键包含资源 revision、凭据 revision、选择和配置身份。注入失败不静默省略资源。
- `toolLoading: on-demand` 用于减少 upfront schema；看到 loader 的 Agent 可加载目录内工具，所以目录本身先按 grant 裁剪。fork／resume／child 从未加载状态开始，重新确认资源与授权。
- MCP OAuth 与官方连接器账号属于 DSH 的独立身份，不自动等于 Spool Library 账号；启动／probe 不应自动打开浏览器授权。启用与授权使用明确的管理员或账号流程。
- Library Skills 优先复用已有 MCP-backed loader，原生 Skills 单独映射；不把完整 Skill 指令偷偷作为普通用户消息，也不允许普通聊天安装插件或指定任意 executable。

## 11. 分支、子 Agent 与 Computer Use

普通／截点 fork 使用 `session/fork`：`atSeq` 为包含端点的真实事件位置，省略选最近已完成轮次；无需客户端提交 parentSource 或完整历史。只有经过验证的回复 → 原生 seq 映射才能开放“从此回复分支”。side 使用 `origin: 'side'`，禁止从 subagent／side 再创建 side；不能静默降为普通 fork。新会话独立绑定资源和授权，不复制 grants／审批／执行租约。

子 Agent 的 prompt／interrupt 旧版已存在；独立选模为新版能力。投影到共享任务卡，child 输出不追加 root reply。`interruptByUser` 回执仅表示已发信号；独立选模返回不确定持久化时先读取状态。`parentSession` 也用于 side，不能仅凭它把会话分类为 subagent。

`session_send_message` 是模型工具，没有独立 Remote 发送入口；只按真实 source 展示会话消息与发送者，不伪造人类输入或自行跨会话转发。rewind 组件已移除，header 中保留旧 origin 不构成可用回退 API。

CUA 放在后续阶段，默认在 Spool 专用 coding 配置中关闭，管理员明确启用后再开放：

- 支持平台是宿主 macOS／Windows；Android 仅作为远程控制客户端，不代表 Android 本机执行 CUA。
- 首先做工具、持久截图、应用／系统输入审批及 timeout，三端语义一致；应用许可的 conversation 范围、child 继承和 fork／side 重新授权按原生规则处理。
- Desktop app-cast 依赖 GPU shared texture／native helpers，不能当成通用 HTTP 视频流；实时投屏需要独立方案。
- 同一物理桌面的多会话操作需要 Spool 额外协调；上游 provider 不替调用方仲裁。取消、超时、重连后不得重放输入。

## 12. Spool 接线与三端升级

以下是实施位置，拟新增文件与字段均未创建：

| 层 | 设计变更 |
| --- | --- |
| `internal/model/session.go` | 注册 `deepseek-harness`；审查 Native／IsACP 的使用点，不能把所有 native 都送入 CLIRunner |
| `internal/agent/dispatch.go` | 增加独立 DSHRunner，显式转发 Run／Stop／Close、配置、历史、fork 等可选接口，保持跨 backend 的 chat 准入 |
| `internal/agent/dsh_*.go`（拟） | transport、版本档案、Host manager、session／事件、交互、能力与资源接线；先留在内部，不以 ACP SDK 承载原生协议 |
| `internal/workspace/registry.go` 等 | 安装／就绪状态、版本／配置身份、能力快照、普通消息与配置路由、历史 provider、队列和来源锁 |
| `internal/model/agent_state.go` | 复用 AgentCapabilities／AgentState，增量定义能力原因、问答 timeout 与新功能字段，不直接暴露 DSH 对象 |
| `web/src/types.ts`、共享 Agent UI | backend、图标／标签、模型／权限／工具／问答／历史、功能门控与失效状态 |
| Android 原生 UI／模型 | `NativeAgentPresentation`、`NativeAgentModelMenu`、`NativeModelSelection`、`NativePermissionMenu`、配置／任务卡／审批、附件及生成资源 |
| Desktop 宿主设置／打包 | launcher 与版本发现、启用／home／配置状态、拥有进程清理、生成和打包资源检查 |

现有 `agent-profiles-v1` 只证明客户端处理当前 Agent profiles，不能推定理解新 native backend。拟增加显式支持标识 `dsh-native-v1`：HTTP 通过现有能力头的 token 集合协商，SSE／WS 使用等价显式标识；字段与编码在 P0 冻结，设置对应 Vary／缓存隔离。federation 也需明确广告 backend 与支持版本；首期未接线时不委派 DSH。

- 未声明 DSH 支持的客户端不接收可操作 DSH 目录／导航；直接访问返回明确的不兼容错误，不伪装 Codex／Claude。
- 新客户端连接旧 Spool 服务端不发送 DSH 请求。现有 JSON／multipart 拒绝未知字段的规则保持；新增请求 key 在空／默认时省略，显式清除仅发给确认兼容的服务端。
- 三端只消费服务端能力，不比较 DSH 版本。稳定不支持隐藏；支持但未启用显示原因；当前 session 条件不符禁用；unknown 不自动放行。服务端执行时再校验。
- 后端新增原因码须有共享文案，界面以用户可处理的信息为主，不在聊天流程展示 Cookie、RPC 或插件内部结构。

## 13. 分阶段实施与验收

| 阶段 | 交付 | 出口条件 |
| --- | --- | --- |
| P0：冻结契约 | rc.3 优先档案、rc.5 差异 fixture、启动／认证／流、权限 set 联调与旧版差异、session-scope MCP 方案、三端协商格式 | 核心接口与关键语义可测试；版本、已知缺口与支持状态明确 |
| P1：内部核心 | Go 客户端、Host manager、DSHRunner、文本／工具／问答／取消、动态目录、原生历史 | 隔离协议和生命周期 race 通过，重启后历史可读；不注册公共可用 backend |
| P2：公共首版 | Spool MCP／grants、权限选择、共享 API 与 Desktop／Web／Android、短流程与打包 | 生产 dispatcher 边界、版本门控、三端行为及获准真实模型流程通过后开放相应版本 |
| P3：高级会话 | 普通／指定回复／side fork、子 Agent 控制与选模、steering／队列编辑、外部会话发现 | 各能力独立验证来源、投递、取消与授权；通过一项开放一项 |
| P4：可选扩展 | on-demand MCP、OAuth／官方连接器、CUA；自动续跑另行决策 | 组件、账号、平台和三端验收完成，不按版本一次性全开 |

最小验证矩阵：

| 范围 | 必须覆盖 |
| --- | --- |
| 版本与能力 | 两个固定基线、未知／损坏版本、RC 排序、新版缺插件／failed、旧版忽略新参数、同版本不同 preset／模型、升级与旧进程并存 |
| 传输与重连 | HTTP 200 业务错误、交错 stream、heartbeat、背压／超限、Cookie 撤销、全终态、重复／缺口、generation 与 pending waterfall 重放 |
| 回合与清理 | prompt accepted 非完成、结果未知不重发、Stop 保留 inbox、child／审批中取消、Host 崩溃、共享 chat 不串状态、各平台 owned 清理 |
| 历史 | 零回合合法数组、分页、实时 commit 替换／abandon、批量 projection、水位、flush 未确认、重启重开、来源缺失／坏记录，不留正文副本 |
| 交互 | 旧 attachWait 与新 deadline、watch 不 hold、超时与迟到批准、跨 chat／generation 回答、后台问题、敏感／超限详情 |
| MCP／授权 | 真实 dispatcher、真实不可变 grant、未选中／跨项目／跨 chat 拒绝、scope 清理、fork／child、停止与回合结束撤销、失败不丢资源 |
| 三端与兼容 | 选择 → 两轮发送 → 审批／问答 → 停止 → 重开历史；未知 backend、原因码、JSON／multipart 默认省略、旧服务器、SSE／WS、图标与 Android 原生菜单 |

遵循 [AGENTS.md](../AGENTS.md) 的 scoped 检查与临时目录规则：Go 先测受影响包并 vet，连接／进程／共享状态变更加相关 race；前端选相关测试文件并 type check；Android、浏览器和 Desktop 包装仅按影响运行。业务边界矩阵调用生产 dispatcher，不每项新建 guest；browser smoke 保持短流程。

无推理探测通过 `tools/run.sh` 隔离 HOME、DSH_HOME、XDG、cwd 和 provider 环境，停止并等待 owned 进程后清理。生产 home 不当 fixture；真实凭据读取和真实模型／付费请求需明确授权。握手、fixture 或源码通过不能替代真实模型验收。

## 14. 参考与待完成契约

实施前仍须确认：rc.3 实机启动与就绪输出、已核对 `permissionPresets/set` 的联调与旧版写入差异、桥接插件的 session scope 与资源生命周期、原生提交／flush 屏障、共享 home 与外部实例并发、各平台 owned 进程清理。以上属于 P0／P1 出口条件，不由本文推断为已实现。

上游依据均固定到目标 tag：

- [rc.3 发布说明](https://github.com/deepseek-ai/deepseek-harness/releases/tag/dsh-v0.3.0-rc.3)、[rc.2 → rc.3](https://github.com/deepseek-ai/deepseek-harness/compare/dsh-v0.3.0-rc.2...dsh-v0.3.0-rc.3)。
- [Connection](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/client/connection/README.zh.md)、[默认 token 认证](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/host/authentication-token/README.zh.md)、[Gateway](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/api/gateway/README.zh.md)、[流协议](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/api/gateway/src/stream-protocol.ts)。
- [Remote 组合与发现限制](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/api/remotes/README.zh.md)、[插件清单](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/host/plugin-inventory/README.zh.md)、[原生访问控制](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/api/remote-access/README.zh.md)。
- [Session 请求／事件类型](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/api/session-controller/src/types.ts)、[旧版 Session 类型](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.2.2-rc.5/packages/api/session-controller/src/types.ts)、[side fork](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/api/session-controller/src/commands.ts#L237)。
- [模型接口迁移](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/docs/upgrade-guide/v0.2.3-alpha.3/models-remote/guide.zh.md)、[权限 set Remote](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/interaction/permission-presets/src/index.ts#L348)、[权限请求类型](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/interaction/permission-presets/src/types.ts#L48)、[问答 Remote](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/interaction/user-questions/src/index.ts#L261)、[子 Agent 选模](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/subagent/subagent/src/index.ts#L553)。
- [MCP manager](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/mcp/mcp-manager/README.zh.md)、[MCP client／按需加载](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/mcp/mcp-client/README.zh.md)、[官方连接器](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/connector/README.zh.md)。
- [CUA](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/computer-use/cua/README.zh.md)、[app-cast 限制](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/computer-use/app-cast/README.zh.md)、[自动续跑](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/experimental/session-auto-resume/README.zh.md)、[rewind 移除](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/docs/upgrade-guide/v0.3.0-alpha.1/client-ui-rewind-removed/guide.zh.md)。
- Spool：[通用 ACP 设计及协议边界](acp-integration-design.zh-CN.md)、[会话发现](agent-session-lists.md)、[原生历史](agent-session-history.md)、[命令](agent-commands.md)、[Library](library.zh-CN.md)、[Code Mode](spool-code-mode.zh-CN.md)。
