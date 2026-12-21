# DeepSeek Harness／DSH 原生 API 集成设计

状态：基础原生接线已实现，验证持续收敛。2026-12-16 采用 **Go 服务端直连 DSH 原生 HTTP RPC／WebSocket**；独立 backend 已接入文本、动态配置、原生历史、审批与停止，仅精确放行 `0.3.0-rc.3`。隔离 rc.3 的 Catalog／Prepare／History、原生 Adapter 对本地模型 SSE fixture 的完整 Run／stream／历史回读和协议／生命周期测试已通过，外部真实模型与完整三端流程按实际验收结果记录；2026-12-17 补齐整会话／指定回复 fork、归档／取消归档、外部 DSH 会话发现与显式导入，以及 Spool 语音消息的原生身份绑定；第 1 批高级接线新增原生 Skills 发现／调用及已验证的 plan 控制，验证范围见第 13 节。2026-12-20 已接线默认开启、管理员可关闭的 session-scoped MCP、普通用户 chat 的受控 Code Mode／Library HTTP／stdio／Skills，以及原生子 Agent 任务卡、隔离控制和生命周期；保留 rc.3 直接子提问的 `DELEGATED_CALLER` 限制。5B 已分项接入看板、Wiki 问答、会议／内存摘要及本地／federation 委派，强文件策略和部分 provider／配置仍明确门控；side fork、永久删除、模型原生音频和 CUA 仍未开放。本文是 DSH 集成的唯一实施设计。本文中的 DSH 专指 DeepSeek Harness。

后续批次的实施顺序、改动入口和出口条件见 [剩余批次交接](dsh-remaining-batches-handoff.zh-CN.md)；该文档记录任务拆分，最终协议与授权契约仍以本文为准。

## 1. 路线与目标

```text
Desktop／Web/PWA／Android
  → Spool API、项目权限、chat 执行准入
    → DSHRunner：会话、回合、事件投影、审批、资源授权
      → Go 原生客户端：HTTP RPC + /api/remote.mux
        → 受管 DSH Web Host：dsh --profile web --no-open
          → DSH 原生 Agent、工具、模型与会话存储
```

- 独立 backend `deepseek-harness`，展示名 DeepSeek Harness，transport `dsh-native`。`Backend.Native()` 保留 Codex／Claude CLI 语义，DSH 通过 `HasAgentConfig()` 使用中性的 `AgentConfig` 动态配置契约。配置目录、草稿与展示由公共层管理，协议与会话状态由 DSH 原生适配器管理。配置覆盖存于 `agent_chat_config`，进程生命周期与原生来源租约使用中性公共组件。身份不随 DSH 版本变化。
- 使用官方 launcher 和已安装运行时。Go 负责协议与业务适配，不引入常驻 Node／Bun 中间代理，不提取 app.asar 内部模块作为启动入口。
- 当前基础范围是原生文本多轮、工具／thinking、审批与结构化问答、停止、原生历史和动态模型／推理强度／权限。Spool MCP／Library 需要独立的后续接入与授权验收，不作为基础文本链路的隐式依赖。高级能力逐项开放。
- 不自动切换协议或运行入口，不自动安装、升级、登录、重置 DSH 或启用实验插件。协议选择变化必须有独立设计与数据兼容验证。
- 首期仅管理本机 Host；连接管理员提供的远端 DSH 是后续范围，需要额外的版本身份、TLS、信任与生命周期契约。Web／Android 连接的是 Spool 服务主机，无需安装 DSH。

## 2. 证据与版本基线

| 基线 | 已确认事实 | 验证范围 |
| --- | --- | --- |
| 本机 `0.2.2-rc.5` | 应用内 launcher 可执行；隔离 Web Host 的 token 交换、mux 建连、`session/list`、`permissionPresets/catalog` 成功 | 无真实凭据、无 prompt；不是推理／审批／恢复验收 |
| `dsh-v0.3.0-rc.3`，commit `181d6850adc0aee018af2e4d66def7f42f23e3be` | 固定 tag 契约已核对；安装版本在隔离 home 通过启动、认证、Catalog／Prepare／History；原生 Adapter 对本地模型 SSE fixture 完成 Run／stream／历史回读；离线 fixture 覆盖双 chat Stop race | 基础适配仅放行此版本；protocol／local-model fixture 不等于外部真实模型或完整三端验收 |
| 旧 tag `dsh-v0.2.2-rc.5`，commit `9c2670d3bce5275e0d1610272958121af87787bb` | 用作接口与语义差异对照 | 不能据两个端点版本推断所有中间版本 |

rc.3 相对 rc.2 主要改善 Computer Use，并新增问答 deadline 控制；整个 0.3 系列相对旧基线还涉及认证拆分、模型接口迁移、MCP 与连接器、侧边会话和子 Agent 选模。普通会话、历史、实时流、取消、队列和普通 fork 旧版已经存在。

当前精确允许 `0.3.0-rc.3`，不使用 semver 下限或未来版本通配。`0.2.2-rc.5` 只保留为契约对照，未进入执行 allowlist；未知、未来或格式不明的版本默认不开放。已接线能力与真实模型、平台和三端验收分别记录，不将源码存在写成全部产品能力支持。

## 3. 宿主、安装与配置

### 3.1 launcher 与启动

发现依次考虑管理员显式 executable、有效环境 PATH 和已知官方安装位置；不在项目 cwd 中重新搜索 executable。macOS 已确认的应用内路径为：

```text
/Applications/DeepSeek Harness.app/Contents/Resources/runtime/cli/bin/dsh
```

固定绝对路径后以参数数组调用。普通 Host 启动沿用用户默认环境和配置，不额外注入 home、preset 或受管 overlay；默认仅传入本机 Web Host 连接参数。第 10 节的显式 MCP 桥接／内部工作流策略可另叠加固定 owned `--patch`，严格内存工作流使用独立 composition，均不修改用户配置：

```sh
dsh --profile web --no-open --host 127.0.0.1 --port 0
```

rc.3 的随机端口、就绪输出、Cookie 交换和 mux ready 已完成隔离无推理联调。stdout 是启动／运行日志，不是 JSON-RPC；独立有界读取 stdout／stderr，仅在内存提取实际 loopback URL 和启动 token，输出诊断前脱敏。就绪超时不发送 prompt。

Host 只监听 loopback，API 不直接暴露给 Spool 客户端。普通聊天不能指定 executable、环境、overlay、Host URL 或原生存储目录。Host 配置仅由主机管理员维护。

### 3.2 所有权与共享范围

首期由一个 `DSHRunner` 共享一个受管 Host，以原生 session 区分 chat；启动与连接操作串行，executable 或显式测试 home 改变时，须等旧实例排空并确认退出后切换。同一原生 session 的多个 Spool 入口只能持有一个执行租约。不同 chat 共享 Host，不共享审批、正文缓存、输入队列或业务 grant。当前不提供多 home 管理，也不能约束其他 Spool 进程或外部 DSH 实例。

生产默认使用 DSH 正常环境：不覆写 `DSH_HOME`、`HOME` 或 XDG，不在 Spool data 目录创建专用 home；尊重已有显式 `DSH_HOME`，否则由 DSH 使用默认 `~/.dsh`。不新增 home／profile 设置 UI，不自动复制凭据、导入全部会话或改写原配置。Spool 记录自身创建／显式导入会话的原生 ID，以及只读 Local 来源元信息和有效 home 的不透明绑定；home 变化时拒绝恢复，避免跨来源串读。与外部 DSH Desktop／CLI 对同一 home 或 session 的并发兼容性仍须验证；Spool 的执行租约不能约束外部程序。测试必须显式传入独立 home，并在退出时清理。

- Host 管理器持有进程、mux、认证、重连及引用计数；chat runner 持有 session／turn 所有权。
- 普通 Stop 只取消目标 chat 及已确认属于它的工作，不终止共享 Host。Host 级故障或强制回收会影响所有关联 chat，必须逐一结算为 interrupted／failed。
- 当前以 Spool 操作引用计数控制空闲回收，Run 引用一直持有到当前 session 的 running／queue／pendingInput 清空；历史与目录查询也持有引用。用户插件自行启动且未被这些状态覆盖的后台任务尚不能完整追踪，不能据此保证它们不会被 Host 空闲回收影响。
- macOS 使用可信本地 CLI 的存活进程组 leader 和控制管道管理 DSH，先 interrupt 实际子进程，再清理所属进程组；与 agy 共享底层 helper，不套用 agy profile 策略，也不视为 OS 沙箱。Linux／Windows 复用既有 owned-process 控制，各平台实机清理仍分别验收。
- 若某平台无法确认清理，报告 `cleanup_unverified` 并阻止自动重建；不按 dsh／Electron 名称杀其他实例，不对已经退出的旧 PID／PGID 重试。

共享 Host 属于同一管理员信任域，不是多租户 OS 沙箱。DSH 原生工具有宿主访问能力；Spool 项目授权与 MCP grant 不等于文件系统隔离。需要强制 `StageReadOnly` 或独立隔离的工作流，在具备可验证策略前拒绝使用 DSH。

### 3.3 配置与隐私

当前宿主身份包括 launcher、精确版本、有效 DSH home 和宿主实例。DSH shipped profile 首次启动可能初始化文件，用户插件配置也可能触发热重载；测试使用隔离 home，生产安装发现只运行版本探测，启用后才按正常环境启动 Host，不运行重置 profile 或自动安装命令。

管理员修改 executable 在旧实例排空后生效；Spool 不创建或冻结受管 overlay，也不声称已跟踪用户 profile 的所有外部 HMR 修订。每次操作重新验证目录、会话与返回值，未知协议或不确定状态停止继续执行。默认遥测与插件行为沿用用户配置，不能把某个旧插件 ID 的禁用推断为所有版本遥测均关闭。完整 config dump、环境、Cookie、token、provider 凭据和 home 路径不下发普通客户端，不留在诊断报告。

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

- `$events` 提供 `ready / emit / waterfall / cancel`；通过 HTTP `$events/result` 返回对应结果。绑定 clientId、eventId、agentId、Host 实例及 generation。当前只将精确匹配活跃 root session 的事件路由到该 chat；未绑定或未验证 child 归属的事件返回 `next`，不发给当前前台 chat，也不代答审批。
- 普通 emit 为 best-effort，不会回放。当前活跃回合断线后停止执行观察，尝试确认取消；取消未确认则标记 `cleanup_unverified` 并禁止该 session 重试，不自动重发 prompt 或批准。
- 旧 generation 的 UI 回应全部失效。无活跃操作时，下一次请求可以重新交换 Cookie、建立 `$events`，再读取目录和 session 基线；当前没有活跃回合的自动续接或 pending waterfall 卡片重建。
- 自动有界退避、持久缺口补齐和确认 pending 后重新发布交互属于后续恢复工作；不能仅靠重订阅 emit 或重放旧答案实现。未知协议／不兼容信封停止执行，不自动换协议。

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
| 图片与通用文件附件 | 原生支持；图片上传可返回 receipt | 原生支持；Spool 已接通上传、发送和历史读取 |

附件还已按固定标签核对 `0.2.0-rc.2`、`0.2.2-rc.5`、`0.2.3-alpha.4`：三者都支持 PNG／JPEG／WebP／GIF 和通用文件；0.2.0 的图片直接内联到 prompt，通用文件使用上传 receipt，图片读取使用 `attachmentId`，而后期 0.2 的图片上传也可返回 receipt，读取改为完整引用。这些是源码契约证据，不代表 Spool 已完成对应版本的运行适配或实机验收。

该矩阵是已核对的上游差异，不是当前 Spool 功能开关表。完整／截点 fork 与 side 分别门控；即便某方法名两版都存在，也必须确认新增参数的语义，防止旧版忽略后执行另一种操作。

未知版本可显示安装信息和明确的未验证原因；当前只有精确 `0.3.0-rc.3` 可以启动原生适配。没有匹配档案时阻止执行，原生 API 历史也明确报告 unavailable，不用其他版本 codec 或 Spool 正文副本兜底。管理员启用 Agent 不构成跳过契约验证的版本豁免；所有尚未接线能力保持 false。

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

首个新会话用 `session/create`，固定授权 cwd 或已验证 workspaceId；生产沿用用户默认 preset，不额外提交 `agentPreset`。`agentPreset` 与权限模式分开，普通 Chat preset 的工具限制不代表 coding 权限或 OS 沙箱。需要强制工具或沙箱策略的工作流在能够验证前保持关闭。

当前保存 `(Spool backend, 有效 home 的不透明身份, native sessionId, 授权 cwd)` 绑定，配置选择单独保留；宿主实例、launcher 和版本由运行器管理。sessionId 是不透明值，不当作路径。已有会话发送前重新验证绑定、权限与来源，不能用 `session/create` 冒充恢复失败后的新会话。

```text
授权与执行租约 → 获取 Host／generation → 版本与会话能力校验
→ 创建或定位原生 session → 建立 passive follow／state 基线
→ 应用并确认模型、权限与资源 → 提交前再次授权
→ session/prompt → 持续处理持久事件、实时帧和交互
→ 确认该输入及其关联工作终态 → 撤销 grant → 发布最终状态
```

- `session/prompt` 的 `requestId` 与一个逻辑输入稳定绑定；`accepted: true` 仅表示入队。持久化必要 ID 映射，不能以 HTTP 响应或最后一块文本结算回合。
- 普通待发队列仍由 Spool 管理；正常活跃 DSH chat 已支持 `session/prompt(mode:"steer")`。每个 Spool UUID 绑定固定 requestId，再映射原生 item/message ID 与所属 turn；accepted、claim、consumed、removed/rejected、unknown 分开，只有持久 `user/message` 才确认消费。相同正文不合并，HTTP 成功或父 turn 结束不能代替消费证据。完整原生 inbox 编辑仍未开放。
- Run 按输入确证拥有的原生 turn 集合结算，不按历史最后一轮推断。Stop 关闭新投递、等待已入场 RPC、取消所属 session，只移除已证属于本 Run 的用户队列项，保留 context 通知，再确认 running／用户队列／pending 收敛；不能确认时保留 `cleanup_unverified` 写入门控。未知输入不自动回队，仅确证拒绝或安全移除的输入可回到 Spool 队列。
- Workspace 复用来源操作者、voice receipt 与 grant 暂停／结算；取消后最终回执仍按输入 ID 幂等应用，晚到回执不能进入下一应用 turn。复用 receipt 元数据保存 steering ID → 原客户端 correlation，以 chat／native session／consumed actor／native item 联查恢复最终和重载的 `client_message_id`，不按正文关联，也不新增正文副本。历史重读按精确 request/input 身份修复已消费操作者和语音绑定，不重放正文。未知输入在缺少可见 native root 时仍用进程内 evidence-only anchor 展示，不进入可编辑队列；多个安全回队项按原提交顺序恢复。Desktop/Web/PWA 和 Android 复用既有 steering capability、pending 和 Stop UI；没有新增默认请求字段。控制命令／Skill 不进入 mid-turn 文本通道，已有 active+armed goal 不纳入普通 Run 的自动工作所有权。
- 当前以 root session 的持久 `turn/end` 和 running／queue／pendingInput 清空，以及本 Run 的 owned child 全部静止、持久游标已观察共同确认结束。原生子 Agent 的归属与独立控制按第 11 节接线；任意插件后台工作不因此获得完整追踪保证。归属未验证的交互不路由到父 chat，后台审批不复用上一 Run 的 callbacks 或过期 grant。
- `session/cancel` 是取消请求，等待 state／持久终态确认。该方法保留 inbox，Stop 必须处理 Spool 队列及已被 DSH 接受的待处理输入；不能取消后下一条又自动执行。
- 取消不能确认时标记 interrupted／取消未确认并禁止该 session 新执行。强制重启共享 Host 是影响全部 chat 的宿主级操作，不能由单个 chat 的普通 Stop 隐式触发。
- 服务／Host 重启不自动续跑，不重发 prompt。实验 `sessionAutoResume` 默认不启用；以后启用时，恢复候选、用户决定与新 grant 必须进入 Spool 的恢复策略。

## 7. 历史、实时流与持久化

**DSH 原生持久日志是正文权威来源。** Spool 保存必要 session／request／turn／事件身份绑定、配置、操作者元信息、状态和审批审计；不建立 prompt、reply、thinking、工具正文的 SQLite 表、JSONL 镜像或全文索引。实时显示保留有界内存 overlay。

当前通过原生 API 对已绑定 session 读历史：非激活的 `session/follow` 取得 header／cursor／snapshot，以 `session/events` 在固定 `throughSeq` 内向前分页，再投影完整事件；执行路径另建激活的 `session/follow` 接收持久更新和实时帧。不实现私有日志文件 reader。外部 root 会话已通过 `session/list` 发现，可只读浏览并在被动身份／状态复核后显式绑定 canonical chat；未导入 Local 不能直接继续或执行命令。DSH Host 可以为查询启动，启动沿用默认配置；历史读取不激活／恢复 Agent，不发送 prompt，也不修改用户插件开关。这个边界与 agy 的“读取不启动 CLI”不同，必须在诊断和测试中明确。

- 持久事件以 Host／来源身份、native sessionId、seq 定位；派生 turn／message／tool 保留原生身份。seq 是当前 session 内事件位置，不是文件 offset 或全局时钟。
- `user/message` 不等于人类输入：只有 `source.kind = "user"` 投影为用户正文。会话／权限／时间提醒、技能与引用注入、通知、重试及压缩 checkpoint 等上下文不生成用户气泡，也不参与 Prompt 或操作者归属；仍保留其 surface 位置以正确处理后续替换。按来源分类，不匹配 `<system-reminder>` 等正文标签，用户主动发送相同文本仍正常显示。
- `native_history.version` 包含 header 版本、cursor 和 Spool 投影修订。显示分类改变时推进投影修订，使 Desktop／Web/PWA／Android 丢弃旧正文及旧补页，`source_id` 保持稳定。
- 普通 cursor 前进不等于可见正文被替换。完整投影校验成功后，内部 `DSHHistoryState` 仅记录 session、最终 cursor 与每个 owned turn 最近的有效 surface 替换序号，不保存正文、不进入 JSON；partial 不提供这项证据。30 秒内的 completion bridge 仅在精确 owned terminal 与正文覆盖已确认、来源／session 真正切换，或最终 cursor 之后的可信 owned surface 替换时退休。Owner 缺失不能单独推断压缩，也不能向无 anchor 快照插入旧正文；取消后的完整重读成功时使用 Runner 最终证据，不以较早的实时 cursor 冒充最终边界；重读／投影失败时不能声称已获得可信 final proof。
- `assistantStream: true` 提供 cursorless 的 start/chunk/end，按 attemptId、revision、index 合并。committed 关联持久 seq 后原子替换实时内容，abandoned 撤回；不能把两者追加成两条回答。
- 新建 follow 以 snapshot／cursor 建立基线，历史不足部分使用固定水位的持久分页补齐；活跃回合断线后自动续接尚未实现。projection 更新可能一批 append 只发布最终值，其 seq 是覆盖水位；不能要求每条日志都有 projection，也不能比较 cached 提示和当前 sequenced 水位。
- 原生 flush 是否确认需专门验收，持久事件通知不自动等于已落盘。未确认内容报告 pending；源缺失为 unavailable，坏记录／不完整支持为 partial，不能显示为空或回退 Spool 正文副本。
- 复用现有 opaque source_id／version 和分页协议。来源切换原子替换视图，三端拒绝旧页；不按正文、时间或“唯一新消息”猜归属。
- 查询全程应用项目／worktree、归属与共享检查。不能把 owner API 返回的所有会话发给客户端，也不能仅凭相同 native ID 合并不同 home／实例的历史。
- 首期每次读原生 API 的有界完整历史，再复用 Spool 的按回合传输窗口；不把完整读取宣称为原生游标分页。达到边界或原生格式不完整时明确 unavailable／partial，不能用截断结果冒充完整历史。外部 Local 发现与显式绑定已开放，继续必须在导入后的 canonical chat 中进行；来源 home、cwd、权限与并发状态在绑定提交前重新验证。首个核心验收必须包含 Spool 创建会话在重启后的历史重开；高级发现失败不能破坏这些聊天。

文件 reader 如将来需要，另行验证版本、Zstandard、继承前缀、并发尾记录和只读打开，不拿旧 Codeg reader 直接替代原生 API 契约。

## 8. 工具、审批与用户问答

工具按 `(session, callId)` 合并，保留状态、参数、结果、位置和 diff。thinking、计划、usage 与正文分开；优先复用共享投影和工具展示，不依据文本猜原生状态。未知只读事件有界诊断；未知交互明确 unavailable／拒绝，不自动允许。

审批与问答绑定用户、项目、chat、实际 Agent／session、turn 或后台 owner、Host 实例、generation 和原生 eventId。首个有效回答结算，重复／过期／取消／旧连接返回失效；reader 始终继续工作。当前 approval waterfall 的结果保留 `allowed-once / rejected / cancelled / unavailable`，不虚构永久允许范围。

当前已接线阻塞 waterfall 的表单回答、显示时的 `attachWait`，以及 `watchTimeout` 初始剩余时间对应的本地失效；不调用 `holdTimeout`，不提供 continued／pending 晚答入口，也没有三端倒计时展示。以下是原生生命周期及后续扩展必须保持的区别：

| 类型 | 处理 |
| --- | --- |
| 当前阻塞 waterfall | 通过原 `$events/result` 回答，不改走延迟 answer |
| 旧 `wait: {callId, timed?}` | `attachWait` 接管前台等待；只有进入 continued／pending 的问题才通过 `userQuestions.answer` 晚答 |
| 新 `timeout: {id}` | `watchTimeout` 仅观察剩余时间；`holdTimeout` 永久停用本次 deadline，仍须用户回答；与旧 wait 分支互斥 |

新 Host timeout 到期会失败，不自动转成可晚答问题。`callId` 与 deadline `id` 不能混用。当前以请求上下文失效和 Host cancel 撤销过期回答；后续若增加三端倒计时，只能根据 Host 状态展示，不能把本地计时当作原生完成证据。是否提供用户主动 hold 需要单独接线，页面恢复／后台订阅不能自动停用 deadline。

CUA 的默认 30 秒审批超时属于挂载 `ui-cua` 的 Web／Desktop 组合，并非所有 profile 都有。切换会话／卡片交互的 hold 语义需由 Spool 显式接线；不能假定上游 UI 在场。应用授权、系统输入授权、一次性介绍与普通工具审批分别映射。

审批明细与流内容在发布前脱敏和限制体积；不能截断后把残缺参数当作可批准请求。原生凭据、Cookie 和 MCP token 不进入公共正文、工具详情或审计。

## 9. 模型、权限、命令与媒体

命令目录 GET 使用独立的被动读取路径，不申请 Spool 原生会话租约，也不占用 Runner 执行槽。读取 Skills 前后核验当前授权、来源 home／Host generation、原生 session、工作目录、root 身份、格式与归档状态；普通历史游标前进、运行、队列和待审批不阻断读取。控制命令与配置写入继续执行原有独占和空闲检查。服务端以 command_catalog_while_busy=true 发布此能力；Desktop／Web/PWA 和 Android 对旧服务端继续延后读取，空闲后自动刷新。

- 新版从 `models/catalog` 读取 provider 分组、模型、默认值及 reasoning efforts，旧版使用档案指定的旧接口。保留实际 provider／model／effort ID，不硬编码 `off/low/high/max`，不复用其他 Agent 的默认值。
- `models/initializeDefaultModel` 会修改默认值，不用于发现。消息发送或会话准备时将所选模型应用到当前 session，等待确认并回读权威值；模型变化后重新验证 effort 和图片能力。
- 模型与思考等级采用与 Codex／Claude 一致的本地选择流程：新草稿和已连接 chat 都先更新本地配置，普通消息／语音发送或会话准备时通过非空 `config_options` 一次应用，不因每次选择立即 POST `/agent/config`。权限设置保留独立保存语义，摘要与菜单始终展示当前 session 的已确认权限，不因目标模型目录刷新或失败回退到默认值。底部按钮按“模型名 · 实际思考等级”自然测宽，沿用共享窄屏规则；浮层在展开时定位，不随摘要长短移动。
- 客户端将模型／思考展示快照与当前执行 schema 分离：同授权上下文刷新时保留行身份、焦点、滚动容器及菜单几何；思考滑块保留禁用展示，完整显示标题、滑块和两端标签。模型列表不显示保存提示，也不预留空状态行。短视口保留非零模型滚动区，并通过外层滚动访问完整思考控件。旧快照不参与配置校验；目标目录未返回或读取失败时阻止配置执行和提交，不用已连接会话旧模型的 effort／permission 归一化目标草稿。账号、服务器、backend、项目、执行目录、chat、Agent 修订与原生来源变化必须隔离。服务端确认 choices 真正变化时正常替换，不保留失效选项。
- `permissionPresets/catalog` 本机旧版返回 read-only、workspace-write、danger-full-access，默认 workspace-write；这些只是该配置的目录证据。rc.3 已核对的原生写入接口是 `permissionPresets/set`，参数为 `args.request = {sessionId, preset}`，返回 `{currentValue}`；仅接受当前 Host 持有的 live session，离线历史不能直接修改。读取 `permissions` projection 确认当前值；`custom` 只表示现有组合，不作为可选项，`auto` 仅在对应 integration 存活时可选且不能当未来会话默认值。旧版的写入方法另行核对，不能据新版推断。原生 `/permission <preset>` 是命令路径，只有档案确认等价且命令可用时才作为明确选定的适配方式，不在写入结果未知时自动切换重试。
- DSH permission preset 不映射为 Claude bypassPermissions／Codex fullAccess，也不被视为满足 Spool 强制隔离工作流。未知旧选择明确失效，不自动提高权限。
- 原生命令采用按已核实 producer（`definitionId`）驱动的通用路由表，当前开放三项短控制命令、完整的 `/plan`（短控制＋长工作及附件）、完整的 `/goal`（短控制＋长工作）及独立的 compact 维护操作（除 `/plan` 长工作外均不接受附件）：
  - `@deepseek-ai/dsh-plan-mode`：`/plan [off|<message>]`（向声明 `dsh-plan-work-v1`／`dsh_plan_work=1` 的客户端发布 `argumentPolicy="plan"`、`argumentHint="[off|<message>]"`、`recordInput=true`；未声明的旧端由服务端自动降级返回 `argumentPolicy="optional_off"` 与 `[off]`）。无附件空参数与无附件精确 `off`（区分大小写）继续走 `POST /commands` 短控制；`/plan off` 附带附件明确拒绝。带正文（非 `off`）或带附件走 `POST /messages` → `DSHRunner.Run` 原生 Plan Work 分支，享有流式输出、审批／问答、配置应用、mid-turn `Steer` 与 Stop 清理。提交前复核实时 `commands/list` 描述符 `input.attachments===true`；与 `session/prompt` 不同，rc.3 `commands/execute` 的 `submittedAttachments` 按原提交顺序将图片编码为内联 base64 `{type:"image",mediaType,data,name?}`（原生命令 file-receipt resolver 拒绝图片 receipt），非图片文件经 `POST /api/session/uploadFileBinary`（省略 `mediaType`）获取 receipt 后提交 `{type:"file",receiptId}`。执行后按 `command/run` 与 `command/done` 之间持久化的 `plan/mode {active:true}` 与 `agent/inbox/spliced (target:"next-step")` 核实唯一插入的 `user` 消息 ID（`planRootID`，`source:{kind:"user"}` 无 `rpcId`），绑定本 Run 归属与 Stop 精确队列清理（RPC 返回前取消时从持久日志恢复唯一归属项）；存在未知写入或清理未确认时该 chat 保持 `cleanup_unverified` 门控，不自动重试。
  - `@deepseek-ai/dsh-permission-presets`：`/permission [preset]`（`argumentPolicy="optional_token"`，`recordInput=true`，`refreshState=true`）；无参数读取当前预设与可选列表，不重放保存的模型或权限配置；预设参数是完整 trimmed 单行目录 key，允许内部空白，不设 128 字节专属上限。写入前核验实时原生目录、授权与空闲状态，并以 CAS 清除旧 permission 覆盖；清除失败不执行，原生失败、取消或结果未知不恢复旧覆盖、不重试。成功且日志确认后回读 `models/catalog`、`permissionPresets/catalog` 与包含非空权限值的 `session/projections`，刷新并返回 `agent_state`；仅真实可持久化预设重新保存到 `agent_chat_config`，`auto`/`custom` 等不可持久化值保持无覆盖。
  - `@deepseek-ai/dsh-command-feedback`：`/feedback <text>`（`argumentPolicy="required_text"`，`recordInput=false`）；仅记录本地 `feedback/record` 日志，不创建模型回合；确认阶段强制校验 `command/run` 不携带 `args`（尊重原生 `recordInput:false` 语义）；公共回执脱敏原生 `session.id` 与 `Anonymous user` 标识，不向客户端暴露宿主内部会话或匿名 ID。
  - `@deepseek-ai/dsh-command-compact`：仅 `/compact`（`argumentPolicy="none"`、`executionMode="operation"`、`recordInput=true`）；沿用原生有效名称，拒绝正文和附件。通过 maintenance 调用摘要模型、替换原生历史，不创建普通 Turn，也不重放保存的模型／权限配置。
  其他未核实 producer、同名插件或尚未独立验收的命令（如 `/export`、`/timeline`）明确拒绝。rc.3 发布包的 `commands/list` 参数为 `args={agentId:sessionId}`，`commands/execute` 参数为 `args={agentId:sessionId,line,submittedAttachments:[...]}`；生成描述符将源码中的 Agent lookup 参数 `agent` 映射为线上字段 `agentId`，不能直接照用源码参数名。结果按真实 `commandId` 和 `command/run`／`command/done` 日志关联，结果未知不自动重试。已核实 producer 的实际命令名可因 scope 配置改变；服务端在 `SlashCommand` 响应中增量发布可选 `argumentPolicy` 字段，三端按 `argumentPolicy` 执行本地预检、按命令自身名称／参数提示／描述／图标展示菜单（`optional_off` 与 `plan` 使用 Plan mode 专项展示），对未知 `argumentPolicy` fail-closed，对旧服务端省略该字段时回退 `optional_off`，并始终使用服务端发布的原生名称与有效别名，不用别名绕过同名 scoped 插件。
- `/goal` 使用固定 producer `@deepseek-ai/dsh-command-goal`，按子操作分流：查看／`clear`／`pause` 走 `POST /commands` (`execution_mode="operation"`)，零模型 Turn；`<objective>`／`edit <objective>`／`resume` 走 `POST /messages` → `DSHRunner.Run` 的原生 Goal Run 分支，支持多轮自动续跑归属、流式输出、审批／问答与运行中 mid-turn `Steer`。原生控制词忽略大小写，Spool 本地 goal 的 `stop`／`off`／`reset` 别名与 4000 字符上限不适用于 DSH，旧 `/goal` 专用 endpoint 拒绝 DSH；同名替代 producer／Skill 不可执行。原生默认 256 个 round 是轮次上限，不承诺 token 预算；slash 不增加预算参数。
- 短控制复用 compact 的公共 operation UUID／执行槽／授权和来源 watcher／Stop／终态发布，通过 `command/run`、`command/done` 和 `goals/get {agentId}` 核实确切结果（无 goal 时 rc.3 省略 `value`）；操作上限 30 秒。长工作通过 `command/run` 与 `command/done` 之间持久化的 `goal/change` 确认实际状态变化，在 `disarmed` 目标上的 `edit` 确认空闲后仅发布 `CommandResult{Kind:"goal"}` 且不创建虚假 Turn bridge；已武装目标持续归属该 `goalId` 在 `goalStartSeq` 之后的所有原生 `source.kind=="goal"` 轮次与队列项，直至 `session/state` 空闲且 `goals/get` 不再为 `active+armed`（二次复核）。Goal Run 的 Stop 先调用 `goals/pause {agentId, ref:{id,revision}}` 解除武装，再取消 session 并清理归属队列项；未确认则该 chat 保持 `cleanup_unverified` 写入门控，禁止自动重放。
- 能力协商分两层：`dsh-goal-v1`／`dsh_goal=1` 控制 goal 目录项与 `kind:"goal"` operation／result 可见性；`dsh-goal-work-v1`／`dsh_goal_work=1` 协商完整 `argumentPolicy:"goal"` 与全量提示，仅带 `dsh-goal-v1` 的旧端由服务端自动降级返回 `argumentPolicy:"goal_control"` 与 `[clear|pause]`。Desktop/Web/PWA 共享前端与 Android `NativeSlashCommand`／`MainActivity`／`spoolnet`／`NativeText` 已对齐；独立包装、PWA 安装与真机验收另行执行。
- compact 单独采用 Spool 轻量操作接管：客户端声明 `dsh-compact-v1`（流请求可用 `dsh_compact=1`），只有使用该功能时发送 `{command,execution_mode:"operation"}`。未声明能力的目录仅过滤 compact，不使旧客户端丢失其他命令；短命令保持同步 200。compact 返回 202 与公开操作 ID，仅表示已接管，worker 仍等待原生 blocking `commands/execute`。Chat／metadata 的 `command_operation` 发布 preparing／running／cancelling，终态清为 null，并通过有界 `command_results` 发布 completed／failed／stopped／unknown 及独立 `history_status`；不持久化操作、不提供自动恢复或重放。HTTP 回执丢失只读 Chat／SSE，无法可靠关联时显示未知。
- compact 执行上限 10 分钟，仅为该 RPC 延长期限；持续消费 active follow，避免长期无人读取导致共享 Host 背压。完成确认关联 `sourceCommandId`、`command/run`／`command/done`、start／summary／replacement／end，`sourceEventSeq` 指向 summary seq；replacement 的 `sourceEventSeqs` 为 `[start.seq,summary.seq,...shadowedSeqs]`，后者是原生 surface 集合，不能按连续整数区间推断。无可压缩范围为零模型调用的独立成功，不制造摘要或模型回合。`command/done` 不代表其自身已落盘。
- compact Stop 仅发送 `{operation_id}`，与普通 `{turn_id}` 二选一；内部保留 `command:<publicID>`，不记录回合动作。身份匹配与取消共用执行槽锁，陈旧 Stop 不影响后续任务。取消用独立 10 秒 context，逐项清空原生 inbox，再通过同 generation 的 `session/wait` idle 和完整 state 核验收敛；cancel accepted、running=false 或 RPC 脱离都不足以证明停止。清理未确认则保持 `cleanup_unverified` 后续写入门控，不重启共享 Host；Spool 本地待发队列保留且不自动启动。
- compact 的成功、失败、取消与未知路径均刷新原生历史；只有完整日志／投影确认后才标 history confirmed。已确认的命令成功与历史投影失败分开呈现，只允许重读历史，不重新 compact。复用 `native_history.version` 的完整快照替换及零 Turn 空 snapshot，不调用要求 live Turn 的历史 rebase，不保存被替换正文副本。Desktop／Web/PWA 与 Android 支持独立操作 Stop、重连只读恢复、迟到回执不复活终态和三语“压缩上下文”／Minimize2 图标。
- 原生命令展示名与执行 token 分离：服务端按已核实 producer 使用既有 `displayName` 字段发布 `Permission preset`／`Feedback`，即使命令 token 被 scope 改名也保留稳定展示名。Desktop／Web/PWA 与 Android 将已知名称、说明、参数占位提示及悬浮／无障碍提示按界面语言本地化为中文、英文或日文；中文菜单显示“权限预设”“反馈”，实际 `/permission`／`/feedback` 与 `off` 等参数值不翻译。旧服务端缺展示名时按已知命令名回退，未知原生说明与 Skill 自定义名称／说明保留原文。Android 生成器显式纳入动态目录词条，不依赖 UI 字面量扫描。
- `commands/list` 的 Agent lookup 可能恢复冷会话，仅在命令菜单按需准备、显式会话准备或原生命令／Skill 执行的授权上下文刷新。普通 prompt 不同步发现命令目录，不等待可选发现接口。页面 GET 仅读取作用域匹配的有界内存快照，不调用 `commands/list`；独立的 active 预检无法阻止另一原生客户端随后停用会话，因此不能保证该 RPC 无恢复副作用。缓存缺失返回 Skills 与 `commands_ready=false`，由显式准备或原生命令执行重新发现控制目录。Prepare 完成后的可选目录发现失败（包括工作目录复核失败）单独记录脱敏诊断，不改报准备失败；Host 关闭时清除该 generation 的目录缓存，不保留逐聊天的 Host 准备引用。配置保存使用独立 Configure 路径，不等待无关命令发现。GET 响应的 `commands_ready` 区分当前来源的命令缓存未发现与已发现的真实空目录；已连接 chat 缓存丢失时，首次打开 `/` 同样按需准备。旧服务器缺字段不触发这项补发现，发现后仍明确未就绪则停止自动重试并显示 Retry。目录 GET 对网络、5xx 和 `409 + code=dsh_session_busy` 以 1 秒／3 秒有界重读两次，覆盖终态通知先于租约释放的窗口；权限、其他冲突及无效目录不自动重试。原生目录结构或 JSON 无效发布 `invalid_permission_catalog`，确定性来源／格式拒绝发布 `dsh_source_rejected`；两端先按错误码排除重读，Android 不因此触发连接健康检查。仍失败时提供 Retry，仅重读目录，不重复准备会话。缓存不能作为执行授权；未导入 Local、归档和隔离工作流不可执行。
- 新草稿／未准备 chat 首次输入 `/` 展开命令菜单时自动准备，无需额外点击“准备 Agent”。客户端依次 create／reuse → 接管草稿 → POST `/chats/{id}/agent` → GET 完整 chat → 确认 `native_history.source_id` → 只读加载真实目录；普通发送沿用自身的自动准备。菜单加载只展示状态，失败后提供重试，不发送 prompt 或自动执行命令。仅提交已验证的非空 `config_options`，成功后清除本次应用的配置草稿，保留文本、附件与光标；Prepare 已成功而身份 GET 失败时只重试身份 GET，不重放创建／准备，同时恢复正常聊天观察。完整身份确认结束本轮恢复凭据；之后同来源真实断线仍须重新 Prepare，慢目录读取不能触发自动准备循环。独立 pending 与作用域 token 防止重复操作和迟到响应；同一受管 chat 首次路径／原生身份允许补全，已确认来源或路径的后续变化仍失效。旧服务器、只读、Local、归档、工作流、运行／队列／待审批 chat 不自动准备。
- plan 开关通过原生 `inject` 留下供下次输入消费的 `placement=context` 通知，该通知不会唤醒模型。命令检查、会话准备与回合完成检查只忽略具有有效 ID、非空值 content 数组且不带 rpcId 的 context 项；用户 queued／steering、未知或不完整条目仍视为待执行工作。控制操作不清除这些通知；普通 Run 的 Stop 只清理所属用户输入并保留 context，compact maintenance 取消沿用完整队列清理契约。
- `skills/list` 使用 `args.request={sessionId}`，可被动读冷会话的用户可调用元信息；不公开原生绝对路径，不猜分页或完整性保证，scope 获取失败的 global 回退不意味着目标项目完整目录。Skill 通过原生 `/kebab-case-name` 用户手势随正常消息回合发送，由 DSH 加载并产生 `skill-invocation` 来源，Spool 不注入正文，也不虚构 `skills/invoke`。请求准入与真正 prompt 提交前重新校验目录；未知、失效或命令／Skill 同名冲突不转普通 prompt。
- 三端复用斜杠菜单但将原生目录与 Library 能力分离；DSH 短控制请求仅 `{command}`，compact／goal 控制仅在实际使用时增加上述 `execution_mode`，不发送旧 model／reasoning_effort／permission_mode，也不以旧字段覆盖动态配置；命令成功后，三端只读 GET 完整 chat，并通过现有 `updated_at` 协调刷新权限 UI，不直接应用无版本的命令响应 `agent_state`，避免覆盖较新的实时状态；刷新失败不重发命令，也不把已成功命令改标为执行失败。`wiki`／`mcp`／`mcps`／`goal`／`plan` 保留给 Spool 本地入口或控制命令，不开放同名原生 Skill；斜杠输入仅在已核实支持附件的 `/plan` 长工作（非 `/plan off`）中接受附件，其他原生命令与 Skill 继续拒绝附件，普通媒体消息保持原有支持。原生 Skills 开放不代表 Spool Library Skills 或 MCP 已接线。
- 当前 rc.3 接线发布公共 `media=true`，接受图片与通用文件，保持 Spool 的最多 6 个、单个 4 MiB、合计 16 MiB 限制；PNG／JPEG／WebP／GIF 图片另有 2500 万像素限制。图片能力由原生 `session/prompt` 准入按实际生效模型的 `inputModalities` 核验，已知 text-only 模型会在持久化消息前明确拒绝，Spool 原样报告错误且不重发；普通文件不依赖图片能力。rc.3 的 `models/catalog` 不公开此字段，内置 DeepSeek adapter 也没有注册 `llm/discoverModels`，因此不猜测模型白名单、不把目录缺字段等同于不支持，也不读取私有配置补造能力。未知能力沿用 DSH 的原生准入规则。
- 图片与通用文件统一经认证的 `POST /api/session/uploadFileBinary` 上传原始字节，再把该 session 的 receipt 按原顺序提交给 `session/prompt`；普通文件省略 `mediaType`。图片由 DSH 归一化，GIF 仅保留首帧；通用文件保留原始字节，名字沿用原生跨平台规范化结果。所有成员先完成本地预检，失败不发送 prompt，结果不确定不自动重发。普通文件由 DSH 提供只读文件句柄供模型工具读取，不代表原生解析 PDF／Office 等任意格式。
- `session/attachment` 的原生权限范围不能证明图片属于目标 chat。Spool 的附件资源路由只接受该 chat 的 transcript part ID；在同一 Host generation 的完整原生历史中确认引用和目录归属后，才代理图片读取。普通文件没有按引用的原生 Remote 下载接口，因此仅在钉住的 rc.3 adapter 内使用经核对的本地 storage codec，从同一 Host 的固定启动环境（`DSH_HOME`）与 `ready.host.home` 的 OS home 解析存储根，通过 `os.OpenRoot` 读取精确对象，响应前校验大小、摘要与文件身份。不接受客户端提交的原生 ID 或 host path，也不保存另一份附件正文。
- 公开历史使用 `Part.attachment` 的名称、MIME、大小及 chat-scoped 预览／下载 URL，下载 URL 携带 `download=1`；原生引用和 DSH 存储路径不下发。原生历史资源读取允许最多 16 MiB（图片 HTTP 响应另预留 base64 与 JSON 开销），不套用新上传的单个 4 MiB 限制；超出读取大小、像素或元数据范围的既有附件保留文本占位，不阻断历史或续聊。Desktop、Web/PWA 和 Android 复用既有附件卡与 `media` 门控，并按当前 chat 校验预览／下载地址。
- ASR 后文本继续走普通文本路径；原生音频、额外目录、任意系统提示等在独立验证前不开放。

## 10. MCP、Code Mode 与 Library

MCP 是基础文本链路之外的接入，不因 DSH 原生支持就自动授予 Spool 能力。Spool 的 `DSHMCPBridgeEnabled` 默认开启，普通用户 root chat 按真实 grant 使用受控内置 MCP／Code Mode；Library HTTP／stdio／Skills 仍需既有资源选择与授权，不自动连接所有服务。管理员可显式关闭，关闭时请求明确拒绝。仅通过临时 `--patch` 加载嵌入桥接，不修改用户 profile。用户自己配置的 DSH 工具沿用原生配置，不代表获得 Spool 的资源或业务 grant。

缺失 `dsh_mcp_bridge_enabled` 的设置使用默认值 `true`；明确的 `false` 保持关闭，保存时也明确记录 `false`，普通客户端的无关设置保存不能覆盖管理员选择。

rc.3 的 `mcpManager.watch/restart/probe` 是 Remote；`mcpManager.register` 是宿主插件 API，**没有据此可直接调用的 HTTP register 端点**。默认 manager 属于 Host，不能把某个 chat 选中的资源写入全局配置，导致其他 session 获得其工具或凭据。

**批次 3 已落地的 session-scoped MCP 桥接基础契约**（Spool 默认开启，由管理员持久化设置 `Settings.DSHMCPBridgeEnabled` / `dsh_mcp_bridge_enabled` 控制，基础文本与普通命令完全不依赖该桥接）：

- **固定版本嵌入式装配与零全局修改**：嵌入式资产位于 `internal/agent/dshbridge/`（`package.json` 固定 `@spool/dsh-mcp-bridge` `0.3.0-rc.3-bridge.1` 且 `engines.dsh: "0.3.0-rc.3"`，`bridge.patch.yml` 插入 `./index.mjs`）。启用后，`startDSHHost` 在每 Host 专属 `0700` 临时目录释放资产，并通过 launcher 选项 `dsh --profile web --patch <temp>/bridge.patch.yml --no-open ...` 只读叠加载入，**绝不写入或修改用户 `$DSH_HOME/cordis.patch.yml` 或 `$DSH_HOME/profiles/web/cordis.patch.yml`**；Host 退出时自动删除该临时目录。未启用时零 `--patch`、零密钥注入。
- **单一受限 loopback 控制端点与双向鉴权**：桥接插件通过 `ctx.webServer.register({ kind: 'exact', path: '/api/spool/mcp-bridge', auth: 'required' })` 暴露显式 `POST` 控制面（不冒充 DSH 原生 Typert Remote 接口），同时强制 `peer.principal.kind === 'owner'`（复用 Host Cookie 鉴权）与恒定时间比对 `X-Spool-Bridge-Secret`（每 Host 启动时由 `crypto/rand` 生成 32 字节密钥通过 `SPOOL_DSH_MCP_BRIDGE_SECRET` 注入，桥接模块加载时捕获到闭包并立即从 `process.env` 擦除，防止任何 bash／stdio 子进程继承）。Host 连接后执行强握手校验（固定名称、版本、协议 `1`、`dshRuntimeVersion == "0.3.0-rc.3"` 及受支持 transport `streamable-http`／`stdio`），不匹配即 fail-closed 回收 Host。
- **同图解析、Agent-Scoped 挂载与内存短期凭据脱敏**：插件通过 `createRequire(ctx.get('profileContext').installAnchor)` 解析宿主同一模块图中的 `@deepseek-ai/dsh-mcp-client`（`McpClientHost`），对每个挂载项在 `agent.ctx.isolate('credentials').isolate('mcpClientHost')` 下建立专属容器 fiber，注入仅存活于内存的 `CredentialProvider`，将全部非空 `headers`／`env` 值替换为 `${credential:SPOOL_SECRET_<随机hex>}` 并开启 `expandTemplates: true` 与 `failOnStartupError: true`。借助上游 `dsh-scope` 的 `ScopedLayers` 与 `McpTemplateBinding`，实现同 Host 多会话强隔离（含相同 `serverName` 不冲突、`eager` 与 `on-demand` `load_tools` 按 session 隔离）以及诊断与错误自动 `[redacted]` 脱敏；拒绝 `origin === 'subagent'` 及一切非空 `origin`／`parentSession` 的非 root 会话直接路由。
- **生命周期、空闲替换、失败回滚与清理确认**：Go 侧按 `ReuseKey()`（覆盖 `serverName`、`transport`、端点、`toolLoading`、`ResourceRevision`、`CredentialRevision` 及配置指纹的 SHA-256 摘要，不含明文）驱动 `sync`／`status`／`unmount`。`sync` 严格要求目标 session 空闲（运行中返回 `session_busy`），先卸载变更或移除项并校验 `closeConfirmed === true && cleanupError === undefined`（未确认则返回 `cleanup_unverified` 阻断后续挂载）；任一新增项挂载失败即回滚本轮全部新增挂载、零残留且不静默省略。`agent/disposed` 与插件卸载自动清理内存凭据表与连接；原生 `session/fork` 与 Host 重启 `resume` 均不隐式继承旧挂载，须显式重装。
- **产品门控边界**：批次 3 仅交付基础设施；4A／4B 对开启桥接的普通用户 root chat 开放当前项目 Wiki／看板与 Library loader。5B 在独立策略验证后增加会议与 federation／父子消息／review，仍复用生产 dispatcher；无工具 Wiki 问答不使用 MCP。管理员、自动化、其他项目插件及未验证的写目录继续门控，不能统一解除全部拒绝。以下要求适用于当前接入与后续扩展：

- 复用 Spool 生产 capability dispatcher、schema、grants 与审批；DSH 不另建业务授权。
- grant 绑定真实用户／项目／chat／turn，提交前复核，接受执行才激活，终态／停止／来源失效后撤销。child 仅获得可证明属于当前授权工作的范围，不能共享可变 grant。
- token 和第三方凭据仅沿服务端／受管插件通道传递，不写用户全局 patch、命令行参数、共享正文或诊断；核验 DSH 原生日志的凭据持久化行为，不能承诺第三方存储绝不记录。
- 资源更新只在空闲处替换 session scope，并确认旧调用结束；复用键包含资源 revision、凭据 revision、选择和配置身份。注入失败不静默省略资源。
- `toolLoading: on-demand` 用于减少 upfront schema；看到 loader 的 Agent 可加载目录内工具，所以目录本身先按 grant 裁剪。fork／resume／child 从未加载状态开始，重新确认资源与授权。
- MCP OAuth 与官方连接器账号属于 DSH 的独立身份，不自动等于 Spool Library 账号；启动／probe 不应自动打开浏览器授权。启用与授权使用明确的管理员或账号流程。
- Library MCP 已验证 HTTP（Streamable HTTP）与 stdio，SSE 明确拒绝；资源失效／禁用／重名不静默忽略。Skills 通过 `library.skills`／`library.skill` 按需读取元信息和文件，物化到本回合私有目录；显式 Skill 调用保留用户参数，不把完整正文偷偷作为普通用户消息，不额外授予权限。原生 Skills 单独映射。
- 初始与实时 `plan/mode`／权限状态同步 grant；计划／只读过滤写能力，写 epoch 改变后旧调用无法提交，业务写事务沿用生产授权复核。真实用户／项目／chat／turn、schema、revision、request_id、审批与撤销规则不因 DSH 改变。

### 5B：工作流执行策略与 Spool 委派

[dsh_policy.go](../internal/agent/dsh_policy.go)／[policy.mjs](../internal/agent/dshbridge/policy.mjs) 是独立于 MCP 管理员开关的固定 rc.3 策略 companion。loopback owner 认证与内存秘密同时校验，路由 disposer 由 Cordis effect 持有；不得保留重组后的失效 owner。可信 SystemPrompt 使用 literal complete section，不拼为用户消息；无工具采用 inherited mask、单调 deny-all guard 和固定空 native root，阻断 root／preset 自带工具。原生 factory setup 在发布前安装，租约绑定精确 native session、内部输入身份与 owned handle。清理只 dispose 本 handle；未知回执 fail closed，不影响其他 chat 的共享 Host，也不以全局 profile 修改替代。

第一轮 [dsh_ephemeral.go](../internal/agent/dsh_ephemeral.go)／`dshmemory/` 的严格内存路径使用公开 `boot`、`ArraySessionData`、`agents.createFromData` 和独立固定 composition，不加载用户／home patch、journal、projection cache、telemetry、title 或 autoresume。只允许环境密钥 `deepseek-official` route，真实 catalog 验证模型，其他 provider／account credentials 不 fallback。文件型 storage fence 阻止 incidental home 写入，native addon 直接加载 shipped binary、不建立缓存。仅转发 committed assistant output，成功无持久 SessionID。Run、Stop、预检与 Close 跟踪 owned 生命周期；停止并等待进程后才删除 scratch，未确认则保留路径及门控，共享 Host 退出不是内存进程的清理证明。

业务契约逐项保持：看板 IDs 与参考预算／输入收据不增加写权；Wiki 问答由私有宿主 action、bundled guide、snapshot 指纹与 BeforeTranscript 重验授权，无工具持久续聊；最终会议纪要 fresh 无工具且可保留原生历史，section／ephemeral review 与描述摘要使用内存策略，保留 evidence、确认、checkpoint、schema／发布重验和精确取消。第一轮 Dialogue 旧存储不保存额外动态选择，不能忽略依赖后执行默认值；本次收尾正在接通规范化 `config_options`、逻辑执行 cwd 和实际配置 fingerprint，权限仍不继承。Issues scheduler／round／follow-up 的强文件执行与额外写根仍在认领前拒绝；原生 fs containment／partial sandbox 或 preset 不是 full OS confinement，带工具的 StageReadOnly 与 WritableDirectories 尚未开放。

[agent_delegation_wait.go](../internal/workspace/agent_delegation_wait.go) 保持应用 TurnID，原生续接使用已保存独立 InputID；有序去重 NativeTurnIDs，按 SteerID 幂等结算，保留最新 DSHHistoryState／AgentState，完整 Parts 按 native owner 替换而非重复拼接，5A 卡片不丢失。实际 owned refs 独立于 pending 交付集合。父失败／Stop 冻结准入，按 task 与实际目标 turn 经生产入口 cancel 并查询终态，不误停新目标 turn；独立 cleanup context 不延长失效 MCP grant，失联／拒绝／未确认结果如实返回。原生 child 与 Spool delegated child 不互借所有权，消息 capability 不授予传递委派。

[federation_dsh.go](../internal/workspace/federation_dsh.go) 使用仅 operation 的 `dsh-delegation` probe，与旧 strict v1 保持可解码；确认 backend／schema／依赖能力后调用 `agents-dynamic`、`config`、`delegate-dsh`／recover。规范化 config_options 纳入 fingerprint、durable admission 和回执，scope 绑定用户／source／parent／项目／实际 worktree／peer generation；目录和启动复用真实策略与 catalog 检查。发送前持久记录 may-have-sent，未知只 recover，不 fallback 或重复创建。permission 只能沿已验证目标默认，新 child 默认未知时省略，continuation 默认未知则拒绝。续接在认领前及执行前只读预检精确 NativeSessionID／cwd，warm 只能使用策略 companion 持有的 handle；cold 仍核验来源格式、root、归档与空闲状态。local／带 parent turn 的 autonomous remote 目标需要子任务消息时必须已开启 bridge，目录与准入一致；无消息 grant 的普通 remote HTTP 路径不额外要求 bridge，既有 recovery／query 优先于新准入门控。三端复用动态配置菜单并隔离依赖草稿，空／默认新增字段省略；旧对端不显示 DSH。第一轮会议沿用 `notes-agents` 目录与既有请求：只按 `workflows.configuration="default"` 和空 models 展示 native Default，纪要要求 notes＋sections，dialogue 独立 gate；缺失／非默认／伪静态目录隐藏，不借用 federation 目录冒充支持。

### 本次两项收尾实现与待验收范围

2026-12-20 本次收尾只覆盖内存 provider／凭据和会议动态配置，尚未完成验收，不能据此宣布整个 5B 完整交付：

- 内存执行采用两个独立 Context：原生 provider／credentials／account owner 与无工具 memory Agent。`DSHWorkflowConfigCatalog`、preflight 和 Run 共用纯读配置解析及真实默认选择；选中的环境引用走私有通道，不复制完整环境／用户存储，也不借持久 Host 执行内存工作流。缺失、旧格式迁移、授权不符及刷新失败须明确拒绝；正常 OAuth 刷新与正文持久化分开。`ephemeralCleanupErr` 独立于共享 Host，跨新请求阻断未知清理，脱敏保留纯错误哨兵。
- 会议 Notes 复用 `agent_chat_config`，完整选择参与匹配和回执；Dialogue 增量保存 `config_options`／实际配置 fingerprint，贯通排队、租约、checkpoint 和发布重验，Default 变化不能混合发布。原 `notes-agents` 加性提供 `dynamic_workflows`、`config_catalog`、依赖回显和所选配置 readiness；保留旧 Default 信号，非默认新字段仅在服务端支持时发送。Desktop／Web/PWA 与 Android 复用配置菜单，不提供 permission 选择。
- 此前磁盘空间不足使 Workspace 编译、Android AAR 重建／Robolectric 和完整浏览器复测中断，错误为 `no space left on device`／临时文件提取失败。不能把编译未完成当作测试通过；本轮只清理自有 run，没有清共享缓存或历史目录。两项收尾的新账号／OAuth、配置目录矩阵、受影响包普通测试／vet／race 和生成资产仍待补验。

### Wiki 扩展：普通维护与私有同 snapshot 补充

本次 Wiki 扩展范围见 [handoff](dsh-remaining-batches-handoff.zh-CN.md#此前-5b-收尾与本次-wiki-扩展)：

- 普通项目聊天的六项 `/wiki` 是 Spool builtin，先参数校验和 bundled guide 展开，再走原生 prompt，不解析同名 native Skill。维护使用当前 cwd、原生工具与既有权限／审批；不新增 Wiki writer／保存事务或 OS 写目录沙箱。历史只去掉精确的宿主 Wiki 包装，不去掉用户主动引用的原生标签。忙碌维护进入下一回合队列。
- 私有阅读器保持 snapshot JSON、bundled no-tools guide 和持久历史。活动 scope 绑定 application turn／native session／actor／document／revision／source／指纹；显示原问题，原生投递结构化 `{question,snapshot}`。`BeforeSend` 在实际 RPC 前重验 token、权限、scope、native binding 及活动配置；临时模型／配置以本回合真实准备值为准，不与持久偏好混比。
- 只有同 scope 才可补充；换文档／版本／资料来源明确排队，不静默重选运行中配置。已钉住历史版本不因最新发布失效。accepted／claim 不等于 consumed；unknown 不重放，只有明确未消费的 `unsteered` 能保持原 scope 安全回队，并转为下一回合的 queue 投递。
- Desktop／Web/PWA 与 Android 按明确 `wiki_steering` 能力显示“补充／排队”，旧服务器保持旧交互。默认请求省略 `delivery`，运行中不发送配置修改；错误保留草稿，恢复中禁发但保留独立 Stop。

Issues、目标项目权限默认约束和未知发送 recover-only 不改变；bridge 按后续用户要求改为默认开启，管理员仍可关闭。

## 11. 分支、子 Agent 与 Computer Use

普通／截点 fork 已接通，使用 `session/fork`：`atSeq` 为包含端点的真实事件位置，省略选最近已完成轮次；无需客户端提交 parentSource 或完整历史。只有经过验证的回复 → 原生 seq 映射才能开放“从此回复分支”。side 的上游契约使用 `origin: 'side'`，本批仍不开放，不能静默降为普通 fork。新会话独立绑定资源和授权，不复制 grants／审批／执行租约。

原生子 Agent 已接入 [dsh_subagents.go](../internal/agent/dsh_subagents.go)。从已验证 root 的父 `subagentCatalog` 递归发现，通过 Host `kind:"subagent"` 地址核验 `origin`、`parentSession` 与 descriptor mode；被动 follow 使用 `activate:false`。`parentSession` 也用于 side，不能单独作为子树证据。所有权绑定 chat、root、当前 Host generation 与 turn context，跨 chat、未知和旧 generation 不获得交互／控制路由。

工具步骤、状态和有界 child 输出投影到共享任务卡；最终卡片加入 `AgentResult.Parts`，不加入 root reply。child 使用按持久游标推进的短期被动 snapshot 观察，整个 Host 共享最多 16 个低优先观察流，并为普通 follow／事件／控制读取预留 32 个流位置；静止节点不长期占流。root 完成后等待本工作 owned child 的 running／waking queue／pendingInput 清空及观察 cursor 追上 state cursor。提交前已有活跃 child，或无法证明本地历史 child 静止时，拒绝接管；历史完成目录超过 256 个不阻断普通输入或已有节点控制，展示仅保留有界近期窗口与活跃／诊断项。复用 child 按提交前原生 cursor 排除旧工作，新的原生回合重置提示、摘要、步骤和计数，终态复用 `dshTurnEnd` 区分成功、失败和中断。

取消仅中断本工作拥有的 child：先并行发送信号，再分别确认，不等待异步 follow 完成才使用已核验的 Host 地址证据。确认静止后显式结算停止任务卡，晚到旧事件／采样不能复活 Running。root 静止后的最终扫描核验全部 owned 节点及晚发现后代，不保留已解决的首轮临时错误。仍未确认时保持 `cleanup_unverified` 和写入门控，Library 私有目录保留至 Host 确认退出；退出后仅撤销桥接／子生命周期的门控，根输入身份未知错误继续保留。rc.3 冷会话的 `queue:null` 合法，缺少必需字段的空／残缺 state 不作为停止证明；pendingInput 是 `approval|question|other` 字符串数组。

完成后的卡片从当前父 catalog 与 Host 核验的 child 原生日志在读取时重建，按真实 root catalog 事件的回合身份挂载；无回合归属的目录活动使用独立身份，不猜最后一条回复。摘要和工具只进入 TaskProgress，不建立 Spool 正文副本。任务投影摘要参与 `native_history.version`，因此 completion bridge 到期或服务重启后仍可重读；未知／缺失子历史只显示局部状态不可用，不清空正常 root 回复。

HTTP 提供 `GET /api/chats/{id}/subagents`、`POST …/{child}/interrupt` 与 `POST …/{child}/model`，来源绑定和访问／控制权在操作前与返回前重验。只读用户无控制旗标或模型目录。原生 `subagents/interruptByUser` args 为 `{childSessionId}`，accepted 仅表示准入；持续读取 state 确认 stopped，未确认返回 504／`subagent_stop_unconfirmed`、真实 accepted 与 `stopped:false`。独立选模仅用于 continuable child，体为 `{provider,model,reasoning_effort?}`，默认 effort 省略；模型回执不匹配或持久化未确认返回 502／`subagent_model_unconfirmed`，不自动重试，不修改 root 模型。

Host 实际转发的 child 审批／问答通过 [dsh_events.go](../internal/agent/dsh_events.go) 路由到已验证 root，使用子名称与该 child 的准确工具参数。上下文从发起 root 回合派生，保留原始登录身份，并同时接受 Host／事件取消；注销、过期或权限撤销后，重新登录不能救回旧审批。缓存不是授权，发布和回答后重验来源、访问权、父 catalog、地址和 generation。**rc.3 的直接 child `ask_user_question` 会在 `dsh-user-questions.assertLiveRoot`、Remote dispatch 前被 `DELEGATED_CALLER` 拒绝**，原生要求把未解决问题／决定交给父 Agent；Spool 不绕过该限制。真实安装包验证该拒绝和父问答，已转发 child 问答由协议夹具覆盖，不宣称真实直接子问答已通过。

Desktop／Web/PWA 与 Android 的子树面板支持刷新、停止、独立模型／思考选择，以 chat 的 `native_session_id` 校验目录 `root_session_id`，历史 `source_id` 仅用于来源隔离。按服务器／账号／chat／source／native session 隔离请求，错误 root 刷新清除旧控制项；旧服务端 404／405 隐藏功能，diagnostic、unknown／external 显示“状态不可用”。原生子树不自动继承新的 Spool grant，也不等于 Spool workflow／federation 委派。

`session_send_message` 是模型工具，没有独立 Remote 发送入口；只按真实 source 展示会话消息与发送者，不伪造人类输入或自行跨会话转发。rewind 组件已移除，header 中保留旧 origin 不构成可用回退 API。

CUA 放在后续阶段，Spool 不修改用户默认配置；在相应授权和能力接线完成前，Spool 端保持该能力关闭：

- 支持平台是宿主 macOS／Windows；Android 仅作为远程控制客户端，不代表 Android 本机执行 CUA。
- 首先做工具、持久截图、应用／系统输入审批及 timeout，三端语义一致；应用许可的 conversation 范围、child 继承和 fork／side 重新授权按原生规则处理。
- Desktop app-cast 依赖 GPU shared texture／native helpers，不能当成通用 HTTP 视频流；实时投屏需要独立方案。
- 同一物理桌面的多会话操作需要 Spool 额外协调；上游 provider 不替调用方仲裁。取消、超时、重连后不得重放输入。

## 12. Spool 接线与三端升级

以下是实施位置；已接入部分与待验收能力均以实际宿主能力门控，不能据此表推断全部可用：

| 层 | 设计变更 |
| --- | --- |
| `internal/model/session.go` | 注册 `deepseek-harness`；审查 Native／HasAgentConfig 的使用点，不能把所有 native 都送入 CLIRunner |
| `internal/agent/dispatch.go` | 独立 DSHRunner，显式转发 Run／Stop／Close、配置、历史、rename、fork 和归档／取消归档，保持跨 backend 的 chat 准入；不扩大 CLI Native 语义 |
| `internal/agent/dsh_*.go` | transport、精确版本门控、Host manager、session／事件、交互和基础能力接线 |
| `internal/workspace/registry.go` 等 | 安装／就绪状态、版本／配置身份、能力快照、普通消息与配置路由、历史 provider、队列和来源锁 |
| `internal/model/agent_state.go` | 复用 AgentCapabilities／AgentState，增量定义能力原因、问答 timeout 与新功能字段，不直接暴露 DSH 对象 |
| `web/src/types.ts`、共享 Agent UI | backend、图标／标签、模型／权限／工具／问答／历史、功能门控与失效状态 |
| Android 原生 UI／模型 | `NativeAgentPresentation`、`NativeAgentModelMenu`、`NativeModelSelection`、`NativePermissionMenu`、配置／任务卡／审批、附件及生成资源 |
| Desktop 宿主设置／打包 | 复用 executable／启用设置和版本发现，不新增 home／profile 设置；拥有进程清理、生成和打包资源检查 |

现有 `agent-profiles-v1` 只证明客户端处理当前 Agent profiles，不能推定理解新 native backend。HTTP 使用 `X-Spool-Client-Capabilities: agent-profiles-v1, dsh-native-v1` token 集合协商；SSE／WS 使用 `agent_profiles=1&dsh_native=1`。目录／导航按协商过滤，直接访问缺失 DSH 协商返回 `409 dsh_native_required`；响应设置对应 `Vary`。federation 的 DSH 目录／委派使用独立 `dsh-delegation` 能力协商，不由客户端 native token 推定对端支持。

- 未声明 DSH 支持的客户端不接收可操作 DSH 目录／导航；直接访问返回明确的不兼容错误，不伪装 Codex／Claude。
- 新客户端连接旧 Spool 服务端不发送 DSH 请求。现有 JSON／multipart 拒绝未知字段的规则保持；新增请求 key 在空／默认时省略，显式清除仅发给确认兼容的服务端。
- 三端只消费服务端能力，不比较 DSH 版本。稳定不支持隐藏；支持但未启用显示原因；当前 session 条件不符禁用；unknown 不自动放行。服务端执行时再校验。
- 后端新增原因码须有共享文案，界面以用户可处理的信息为主，不在聊天流程展示 Cookie、RPC 或插件内部结构。

### 12.1 会话管理、外部导入与语音

- fork 只开放普通 root chat；指定回复由服务端在完整原生日志中确认 turn 的真实 `turn/end` 包含式 seq，整会话省略 `atSeq`。固定 `allowMigration:false`，被动读取并验证空闲状态、cwd、来源 home 与继承前缀，不激活源 Agent、不修改源配置。原生创建后本地失败返回 `dsh_fork_partial` 与不透明 recovery ID；原生 ID 只留在受保护的 `dsh_fork_recovery`，不重放、不永久删除，可从外部目录恢复导入。
- 已绑定会话的命令目录、执行、Skill 准入、fork／导入校验及归档只验证目标来源，不调用全局 `session/list`。先用目标 `session/projections` 的 sequenced baseline 确认可读；`migration-required`、缺失或未知结果立即拒绝，不进入 follow。随后被动 `session/follow` 严格校验 rc.3 的 v4 header、root、cwd 与投影目录，并保持授权、Host generation、归档及空闲状态的操作前重验。
- 归档／取消归档使用 `workspace/archiveSession`／`workspace/unarchiveSession`，不传 `stopActivity:true`，拒绝运行、队列及待处理输入。状态取自完整 `archivedSessionIds`，没有 Spool 独立归档 flag。原生写操作先独立回读完整归档集合，再将目标观察合并到同来源内存目录；归档响应直接读取导航投影，不触发全局发现。`GET /api/projects/{id}/archived-chats` 只读完整归档 ID 集合与当前来源下已绑定、严格授权的聊天元信息，不枚举全体会话或逐项加载正文；成功读取后在同来源的串行缓存边界合并完整归档真值，集合读取失败明确返回不可用。仅已确认当前格式的条目提供恢复，未知格式不能凭 `RequiresMigration` 的零值放行；成功归档观察同步确认当前格式并清除陈旧迁移标记。外部 Local 仍由集中发现进入索引。目标观察随完整原生刷新替代，并沿用 5 分钟故障缓存上限，不写持久 tombstone。普通归档 chat 仍禁止读取、发送与 fork。
- 外部发现使用 `session/list` 的 `args._request:{}` 与 `workspace/follow` 的无参 baseline，不猜造分页游标。全量列表集中在 Local 发现路径，并复用现有 10 秒刷新窗口及故障退避；没有项目启用外部 Local 分享时，DSH 后台仅用完整归档集合与当前来源的已绑定聊天元信息更新投影，不因存在普通绑定聊天扫描全量目录。仅发布匹配项目／worktree、共享设置及来源 home 的普通 root 会话；Local chat 只读。用户通过 `/api/chats/native-bind` 显式提交 `project_id/source_id/source_version`，原生历史 revision、权限和来源复核后幂等创建 canonical chat，不发 prompt、不复制正文。不自动迁移旧格式；`migration-required` 仅保留已由原生列表解码的头部及归档元信息，记录固定诊断计数，不创建可打开、导入或恢复的 Local 条目，也不阻断其他当前格式会话；即使旧格式 cwd 为空或相对路径，也保留身份与已确认归档真值，仅排除 Local 展示。发现开始与发布使用同一 Local 分享模式，设置在扫描期间变化则放弃不完整的可见性重建。未知格式、无效身份或不完整归档集合仍明确失败，不能当作空列表。
- 来源 home 参与 Local ID、generation 和去重；home 变化立即撤下旧 Local 可见性和 DSH 目录缓存，旧 canonical 绑定不可继续，新 home 的同名 native ID 不与旧来源合并。
- 语音复用录音→Spool ASR→普通文本消息、语音气泡与受控音频读取。DSH 不保存语音转写正文旁路，音频按已确认 turn／原生输入身份绑定；fork 仅复制事件身份映射证明继承的录音，缺失旧 WAV 不阻断文字分支。升级前空 turn 的记录仅凭同一用户／会话的 receipt 和 native actor 修复，不按重复文字猜测。
- Desktop／Web/PWA 共用会话菜单、回复分支、Local 导入和项目归档列表；Android 同步原生菜单、状态、文案及生成资源。永久删除、side fork、跨 Agent 转换和模型原生 audio 不因这些能力开放而启用；MCP／Library Skills 按第 10 节可选接线，原生子 Agent 按第 11 节接线，原生 Skills 与 plan 控制另按第 9 节开放。

## 13. 分阶段实施与验收

| 阶段 | 交付 | 出口条件 |
| --- | --- | --- |
| P0：冻结契约 | 精确 rc.3 档案、旧版本差异记录、启动／认证／流、权限 set 和三端协商格式 | 核心接口与关键语义可测试；未知／未来版本关闭 |
| P1：基础核心 | Go 客户端、Host manager、DSHRunner、文本／工具／问答／取消、动态目录、原生历史 | 隔离协议、本地模型 fixture 和生命周期 race 通过，重启后历史可读 |
| P2：基础三端 | 权限选择、共享 API 与 Desktop／Web／Android、短流程与打包 | 版本门控、三端行为及获准模型流程按实际范围验收；DSH 默认禁用，管理员显式启用 |
| P3：独立高级接线 | Spool MCP／Library grants、普通／指定回复／side fork、子 Agent 控制与选模、steering／队列编辑、外部会话发现 | 各能力独立设计和验证来源、投递、取消与授权；通过一项开放一项，不阻塞基础文本链路 |
| P4：可选扩展 | on-demand MCP、OAuth／官方连接器、CUA；自动续跑另行决策 | 组件、账号、平台和三端验收完成，不按版本一次性全开 |

最小验证矩阵：

| 范围 | 必须覆盖 |
| --- | --- |
| 版本与能力 | 精确 rc.3 通过，旧版／未知／未来／损坏版本拒绝，缺目录／failed 不提升能力，同版本不同 preset／模型、升级与旧进程并存 |
| 传输与重连 | HTTP 200 业务错误、交错 stream、heartbeat、背压／超限、Cookie 撤销、全终态、重复／缺口、generation 与 pending waterfall 重放 |
| 回合与清理 | prompt accepted 非完成、结果未知不重发、Stop 保留 inbox、child／审批中取消、Host 崩溃、共享 chat 不串状态、各平台 owned 清理 |
| 历史 | 零回合合法数组、分页、实时 commit 替换／abandon、批量 projection、水位、flush 未确认、重启重开、来源缺失／坏记录，不留正文副本 |
| 交互 | 旧 attachWait 与新 deadline、watch 不 hold、超时与迟到批准、跨 chat／generation 回答、后台问题、敏感／超限详情 |
| MCP／授权 | 默认不开启桥接；启用后普通用户 root chat 的显式／项目资源可用，停用／缺失／重名／SSE 明确拒绝；真实 dispatcher、grant、跨用户／项目／chat／turn、计划写 epoch、scope 清理与撤销 |
| 三端与兼容 | 选择 → 两轮发送 → 审批／问答 → 停止 → 重开历史；未知 backend、原因码、JSON／multipart 默认省略、旧服务器、SSE／WS、图标与 Android 原生菜单 |

2026-12-17 会话管理、导入与语音的验证范围：Agent 核心全包普通测试与 race、Workspace DSH 行为矩阵与全包普通测试通过；Agent／Workspace vet 通过。此前因磁盘 `ENOSPC` 阻断的最后被动导入 validator、请求／事务复核已补跑两包 DSH 定向 test／race 和 vet，通过；Workspace 全包 race 也已补跑通过。Web 七个相关文件 94 例、语音相关检查、TypeScript check 与当前源码 build 通过，Desktop 使用同一份生成前端。Android 相关五类 87 例通过，最终 DSH 操作用例 API 26／35 共 10 例均已补跑通过。真实 Desktop 原生运行、Android 真机／APK、麦克风端到端和外部真实模型未在该批验收。

2026-12-18 第 1 批原生命令／Skills 的后端验证：`internal/agent` 与 `internal/workspace` 两包无过滤普通测试、vet 和 race 全部通过；保留 token 与斜杠附件边界又通过 `TestDSHCommands` 定向 test／race 及两包 vet。实际 producer 改名回归通过 Agent 无过滤普通测试、vet 和定向 race。覆盖原生 Remote 参数、冷目录不恢复、作用域缓存、有效 producer／别名遮蔽、原生日志结果关联、Skills 原文与提交前重验、权限／home／cwd／归档／工作流边界，以及 Stop 保留共享 Host。

随后补齐 Configure 不等待命令发现、`commands_ready` 与可选参数 `[off]` 提示，受影响 DSH 定向普通测试、缓存／就绪状态 race 和两包 vet 均通过。最终两包无过滤普通复核中 Agent 通过，Workspace 的 `TestMeetingCodeModeNotesInheritLiveTurnAndProtectResults/use_observed_model_without_explicit_selection` 因 `The source chat is changing; try again` 失败；该会议用例单独无缓存复查通过。保留这次完整包失败记录，不将单例复查作为整包通过。

随后针对真实 `/plan` 缺失，使用本机实际安装的 `0.3.0-rc.3` 在独立 home／cwd／session 中复现：发布包拒绝了错误的 `agent` 字段，要求 `agentId`；此前 mock 沿用了同一错误字段，因此不能证明真实命令发现可用。修正 list／execute 参数，并区分 plan 的非唤醒 context 通知后，真实 DSHRunner 目录发现、`/plan` 与 `/plan off` 的执行及原生日志确认通过。真实 Spool HTTP 服务也完成未准备目录 → Prepare → 完整原生身份 → `/permissions` 返回 `commands_ready=true`、`/plan [off]` 和 native control → 两次命令执行，确认无模型调用、无模型回合。新增回归覆盖 context 不阻止后续输入和完成确认，以及 queued／steering／未知或损坏队列仍阻止操作。修复后 Agent 无过滤普通测试、Agent／Workspace 的 `TestDSH` 定向 race 和两包 vet 通过；未因此重复前述 Workspace 全包普通测试，也未替换运行中的服务或客户端。

同日客户端最终采用模型／思考本地草稿与首次 `/` 自动准备流程。Web 13 个相关文件共 88 例通过，包含真实 Chrome 中 Main／composer／生产 CSS 的逐帧几何、长模型名摘要自然测宽、完整思考控件、慢目录／失败／默认／真实 choices 变化、已连接和新聊天选模零写请求、发送时一次提交配置，以及其他 Agent 的共享回归。自动准备覆盖首次 workspace 补全、完整身份先于目录、草稿／附件／光标保留、失败重试、缓存缺失自动发现、真实空目录和旧服务器兼容。最后增加目录 GET 失败的只读 Retry，四个相关文件共 20 例再次通过；准备成功后身份 GET 失败不重放 Prepare，发现仍未就绪不会自动循环。TypeScript 与最终源码 build 通过，Desktop／Web/PWA 使用同一份生成前端。

Android 的本地模型／思考选择与自动准备流程通过 API 26／35 四类共 278 例：`NativeAgentConfigTest` 172 例、`NativeDSHConfigTest` 16 例、`MainActivityDSHCommandsTest` 38 例、`NativeComposerCommandsTest` 52 例。覆盖模型行／slider／焦点／滚动身份、自然摘要与思考等级、目标模型 schema 与权限保存隔离、原生命令实际名称、首次 `/` 自动准备、失败 Retry、缓存缺失仅自动发现一次、旧服务器与真实空目录，以及草稿／附件／光标／IME、权限撤销释放 pending 和身份 GET-only 恢复。最后补齐目录 GET 失败的 Retry 后，受影响命令类完整 40 例再次通过；新增用例覆盖已有会话／刚准备会话与 HTTP 403／503，确认只重读目录、不重复 Prepare 或发送消息，并保留文本、选区与焦点。三种语言目录与 NativeText 同步检查、170 项共享生成资源检查通过。该批未做真实 Desktop 原生运行、Android 真机／APK 或外部真实模型端到端验收。

2026-12-18 批次 1A 第一子批（通用原生命令路由框架与 `/permission`、`/feedback`）验证范围：
- Go：`internal/model`、`internal/agent`、`internal/workspace` 三包无过滤普通测试及 `go vet` 全部通过；`internal/agent` 与 `internal/workspace` 的 `TestDSH` 定向 `-race` 通过。
- 真实安装包验证：使用本机 `/Users/alex/.local/bin/dsh`（`0.3.0-rc.3`）在隔离 home／cwd／session 中运行 `TestDSHInstalledCommands` 与 `TestDSHInstalledCommandsHTTP`（`-count=1`），无模型调用，确认目录同时返回 `/plan`、`/permission`、`/feedback` 并完成真实执行、`/permission read-only` 权限回读与 `agent_state`／`agent_chat_config` 同步、`/feedback` `recordInput=false` 日志校验及敏感 ID 脱敏。
- Web／Desktop：`dsh-commands.test.mjs`、`dsh-preparation.test.mjs`、`slash-commands.test.mjs` 共 33 例通过；真实 Chrome 下 `dsh-command-discovery-browser.test.mjs` 与 `dsh-preparation-browser.test.mjs` 通过；`bun run --bun --cwd web check` 与 `make web` 生成资源构建通过（Desktop／Web/PWA 共用同一份生成前端）。
- Android：`sync-web-ui.mjs --text-only` 生成 `NativeText.java` 及 `--check`（170 项共享资产）通过；API 26／35 上 `MainActivityDSHCommandsTest` 与 `NativeComposerCommandsTest` 全部通过，覆盖 `/permission` 与 `/feedback` 的菜单名称／参数提示／描述渲染、参数策略前端拦截、未知 `argumentPolicy` fail-closed 以及 `/permission` 返回 `agent_state` 立即刷新权限按钮。
- 未在此批验收：真实 Desktop 原生打包运行、Android 真机／APK、外部真实模型端到端，以及尚未开放的 `/compact`、`/goal`、带正文 `/plan`、`/export`、`/timeline`。

同日命令菜单本地化补充验证：Agent 无过滤普通测试与 vet、Workspace `TestDSHCommands` 通过；Web 命令／偏好／共享 slash 三个文件共 30 例、真实 Chrome 的 Main 菜单中文／英文／日文展示与原始 token 插入回归、TypeScript 检查通过。Android 两个受影响类在 API 26／35 共 108 例通过，170 项生成资源一致。初次回归发现动态目录词条未被 Android 生成器收录，补齐显式词条后重跑全部相关检查通过；Web 原有按全文出现次数计数的断言同步改为检查非 plan 命令不含 plan 提示。未更新运行中的用户服务或客户端。

2026-12-18 批次 1A `/compact` 独立子批验证范围：
- Go：受影响 `internal/model`／`internal/agent`／`internal/workspace` 三包普通测试通过；最终 Agent 全包普通测试、Workspace `TestDSH` 普通／race 与两包 `TestDSH` race、相关 vet 通过。新增覆盖公开 202 操作／Stop、旧端目录过滤、零 Turn 和失败历史刷新、maintenance 的 running=false 陷阱、512 帧 follow 消费、取消未确认仅阻止所属 chat，以及事务／summary／replacement 来源集合。
- 真实 rc.3：`TestDSHInstalledCompact` 使用测试独有 home／cwd／session 与 loopback 模型 SSE。空历史零模型调用；摘要等待超过 30 秒仍成功；历史 surface 替换、维护期间取消、共享 Host 存活与关闭后重新打开原生历史通过。真实包揭示 replacement 同时引用 start／summary 和 shadowed 节点，已修正确认逻辑和协议 fixture；未使用外部模型或真实 provider 数据。
- Web／Desktop：相关 api／命令／chat-state／共享 slash／回执测试、preferences、TypeScript 与 `make web` 通过；真实 Chrome 的 compact 短流程验证 202 后 busy／Stop、重复 Enter 不重发、operation_id-only Stop、metadata 不提前替换正文、终态 GET 零 Turn revision 替换，以及语音模式下 Stop 仍可用并保留草稿。Desktop／Web/PWA 共用该构建前端，不代表已运行原生包装。
- Android：transport 定向 test／vet、本 checkout AAR 重建与 Java 编译、相关 compact／chat-state／菜单／短命令／Stop 的 API 26／35 检查通过；语音状态下真实按钮点击只发送 operation_id，保留录音／草稿。动态三语词条和 Minimize2 图标由 generator 生成并通过一致性检查。
- 未验收真实 Desktop 包装运行、Android 真机或安装 APK、外部真实模型；未发布或替换当前用户服务。`/goal`、带正文／附件 `/plan`、`/export`、`/timeline` 仍未开放。

2026-12-19 批次 1A 完整 `/plan <message>` 与附件子批验证范围：
- Go：`internal/agent` 与 `internal/workspace` 无过滤普通测试及 `go vet` 全部通过；两包定向 `-race`（`internal/agent` `TestDSH` 全集与 `internal/workspace` `TestDSH.*Plan`）通过。Fake Host 矩阵覆盖参数解析／分流、附件原始顺序（内联 base64 图片＋文件 receipt 上传）、mid-turn `Steer`、Stop 精准队列清理与 RPC 返回前恢复、未知写入 `cleanup_unverified` 门控以及旧端无 `dsh-plan-work-v1` 自动降级回 `optional_off`／`[off]`。
- 真实 rc.3：使用本机 `/Users/alex/.local/bin/dsh`（`0.3.0-rc.3`）在隔离 home／cwd／session 与本地 loopback SSE 模型 fixture 中运行 `TestDSHInstalledPlanWorkLifecycle`（Agent）与 `TestDSHInstalledPlanWorkHTTP`（Workspace，含 `-race`），验证实时 `commands/list` 附件能力核验、`/plan <message>`＋图片＋文本文件混合附件执行、`plan/mode {active:true}` 与 `agent/inbox/spliced` 日志确认、完整回复与附件历史回读，以及 `/plan off` 带附件拒绝和无附件短控制关闭；未使用外部真实模型或真实 provider 数据。
- Web／Desktop：`api.test.mjs`、`dsh-commands.test.mjs`、`dsh-goal.test.mjs`、`slash-commands.test.mjs`、`i18n.test.mjs` 共 50 例通过；`bun run --bun --cwd web check` 与 `make web` 生成前端通过（Desktop／Web/PWA 共享同一构建产物）。
- Android：`android/transport` 全量 `go test` 与 `go vet` 通过；`sync-web-ui.mjs --check`（171 项共享资产，三语译文对齐）通过；API 26／35 上 `MainActivityDSHCommandsTest` 与 `MainActivityGoalTest` 共 86 例通过，覆盖 `/plan` 短控制／消息分流、`/plan off` 拒绝附件与带图片／文件附件走 multipart `/api/chats/{id}/messages` 上传。
- 未在此批验收：真实浏览器 Chrome smoke、真实 Desktop 原生包装运行、Android 真机／APK 构建与安装、外部真实模型端到端；未替换或重启运行中的用户服务。`/export` 与依赖门控的 `/timeline` 仍未开放。

2026-12-19 批次 3（DSH Session-Scoped MCP 桥接基础）验证范围：
- Go：`internal/agent` 与 `internal/workspace` 两包无过滤普通测试及 `go vet` 全部通过；两包 `TestDSHMCPBridge` 定向 `-race`（含真实安装包端到端）通过。第一轮 Fake Host 与单元测试覆盖当时默认关闭零 `--patch`、握手版本／协议不匹配 fail-closed、`ReuseKey` 稳定性与零明文摘要、并发 `sync`/`status` 竞态、`cleanup_unverified` 门控、Host 关闭临时目录零残留、管理员持久化设置 `Settings.DSHMCPBridgeEnabled`（关闭时默认 JSON 省略）向 `DSHRunner` 实时同步，以及 `validateDSHRequest`／`validateDSHInput`／`allowsAgentCodeMode` 既有普通聊天拒绝门控保持不变。
- 真实 rc.3：使用本机 `/Users/alex/.local/bin/dsh`（`0.3.0-rc.3`）在隔离 `$DSH_HOME`／`XDG_CONFIG_HOME`／cwd 与本地 loopback SSE 模型 fixture、受控 Streamable HTTP MCP 与 Bun stdio MCP 测试服务器中运行 `TestDSHMCPBridgeInstalledE2E`（Agent）与 `TestDSHMCPBridgeProductionAgentMCPRuntimeAndRevocation`（Workspace，含 `-race`），验证：
  - 双向鉴权（错 secret 403、无 owner Cookie 401/403）与固定版本握手；
  - 同 Host 下 A／B 双 Session 强隔离（含同 `serverName` 不冲突、`eager` 与 `on-demand` `mcp__<server>__load_tools` 动态加载、`stdio` 环境变量隔离且确认子进程未继承 `SPOOL_DSH_MCP_BRIDGE_SECRET`、各自独立 Bearer token）；
  - 幂等复用、运行中 `session_busy` 拒绝、`CredentialRevision` 变更空闲替换、卸载 `CloseConfirmed: true` 收敛且互不影响；
  - 与 Spool 生产 `agentMCPRuntime` (`/mcp`) 真实对接握手并拉取 `search`/`execute` 工具，撤销 grant 后旧 token 立即被生产端点拒绝且桥接卸载确认关闭；
  - 挂载包含不可达服务时整次失败回滚零残留且错误脱敏不含 secret；原生 `session/fork` 与 Host 重启 `resume` 不隐式继承旧挂载；
  - `$DSH_HOME/cordis.patch.yml` 未创建且 profile `cordis.patch.yml` 未被桥接修改；递归扫描隔离 `$DSH_HOME` 下全部原生持久化文件确认所有高熵 Bearer token、stdio secret 与桥接 secret 零出现。
- 未在此批验收：外部真实模型端到端、批次 4A 产品级内置 MCP／Code Mode 开放与批次 4B Library MCP／Skills 开放（均保留既有拒绝门控）；未替换运行中的用户服务。

2026-12-20 批次 4A／4B 与 5A 的最终验证范围：
- Go：Agent 包无过滤普通测试通过（最终 56.786 秒）；Workspace 包由 HTTP 实施任务完成无过滤普通测试（104.629 秒）。初轮 Workspace 的远程桌面 WebSocket 用例超时，未修改该代码，延长时限的整包重跑通过。Agent／Workspace `go vet` 通过。
- 定向 race：两包 `TestDSH(Subagent|CodeMode|Library|MCPSession)` 通过，包含真实 rc.3 的 Code Mode、Library 与子 Agent 安装包测试。随后补充未知 child 完成门控与独立选模不改 root 配置的验证，最终 `TestDSHSubagent`（含真实安装包）race、Agent 全包普通测试及两包 vet 再次通过。业务矩阵使用生产 dispatcher、真实 grants／schema／审批／存储，覆盖域门控、计划写 epoch 与撤销；MCP mount／unmount、Library HTTP／stdio／Skill 文件读取保持有代表性的真实传输验证。
- 真实子 Agent：`TestDSHSubagentsInstalledLifecycle` 在隔离 home／DSH_HOME／XDG／workspace 和 loopback 模型中验证 native spawn、A／B 双 chat、child 输出仅任务卡、独立选模、跨 chat 控制拒绝、accepted 后确认停止且不影响另一 child。初轮发现冷会话 `queue:null` 被错误拒绝，已修正且保持残缺回执 fail-closed；随后核实 rc.3 子 `ask_user_question` 在发事件前拒绝，测试改为确认原生拒绝与父 Agent 问答，不通过修改上游或绕过限制制造成功。
- 子树协议与 HTTP：归属／mode／generation、准确工具参数、已转发 child 审批／问答、来源在回答时撤销、父回合结束等待、最终任务卡保留、终态不被采样覆盖、取消仅停 owned child、unknown 不当完成、cleanup_unverified 写门控与资源保留、Host 退出释放资源、严格 JSON／CSRF／只读控制与错误脱敏均通过。真实 child 直接问答不在支持范围，真实 child 权限审批未单独做安装包端到端，协议路由由 mux/envelope 夹具覆盖。
- Web／Desktop：相关 API／资源选择／子树行为测试、生产 Main 的真实浏览器子树短流程、TypeScript check 通过；补充诊断状态渲染的子树测试 5 项通过。当前 checkout 的 `make web` 构建成功，Desktop／Web/PWA 共享生成前端。新旧服务器兼容、默认 effort 省略、504 未确认停止、只读按钮与 chat／source 切换隔离均覆盖。
- Android：相关 Library／命令／子树编译与 SDK 26／35 测试通过；最终 `NativeDSHSubagentsTest` 两 SDK 共 16 项通过，诊断／unknown／external 显示“状态不可用”，模型草稿不被目录刷新覆盖。三语 NativeText／生成资源一致检查通过，未手改生成译文补差异。
- 文档本地链接与变更空白检查通过。未运行全仓 `make test`、全仓 race、Desktop 原生包装／焦点测试、Android 真机／APK 安装或外部真实模型；未替换、重启或发布运行中的用户服务。本轮不提交、不暂存并行工作。

2026-12-20 staged review 的 14 项问题已逐项修复并加入回归：审批保留真实发起身份；三端校验原生 root 身份；并行子树停止、地址核验证据与最终扫描结算；共享观察流预算与历史目录展示边界；Host 退出后的可恢复门控；原生历史任务卡重建；终态、复用进度及 ownership 并发同步。
- 最终 Agent／Workspace 两包无过滤普通测试和 vet 全部通过，普通测试分别为 57.625／102.886 秒。第一次两包虽输出 PASS，包装命令被 120 秒限时停止，未执行 vet；延长时限后完整命令以 0 退出。此前检查与共享前端生成并发造成的 embed 编译失败，也由生成完成后的最终两包检查覆盖。
- 两包 `TestDSH` race 通过；随后带真实 rc.3 launcher 的 `TestDSHSubagent` race 无缓存复核通过，包含安装包生命周期、历史重建、真实 Store／HTTP 身份撤销及全部新增子树回归。
- Web 两个子树测试文件、生产 Main 的 Chrome 12 个场景与 TypeScript 检查通过；Android 子树测试在 SDK 26／35 共 20 个实例通过。当前 checkout 的共享前端重新构建成功，171 项 Web/native 生成资源一致，本地文档链接及 staged 空白检查通过。
- 按用户要求将本次修复加入 staged，保留原有暂存内容，未提交／发布或替换运行中的用户服务。未运行全仓 suite／race、Desktop 原生包装、Android 真机／APK 或外部真实模型。

2026-12-20 staged review 二次复核的 10 项修复：
- 父取消在停止确认后重扫完整目录，直到 owned 集合与静止状态共同收敛；新增后代继续停止，超时／轮数耗尽仍保留未确认清理门控。静止但未读到终态的任务显示 unknown，不虚构 Running 或 completed。
- 实时任务复用原生历史的当前 surface 投影，撤回被替换的提示／摘要／工具；snapshot 必需字段、分页终点及从首事件到 cursor 的连续覆盖均须验证。回调失败独立保留并传给 Run，不因采样或清理成功消失。
- 复用 child 缺少可靠根回合关联时，最新工作显示为稳定的独立 activity，不把 B 结果改挂出生回合 A。历史读取采用每节点独立期限与有界并发，慢节点只产生局部诊断；固定目录顺序保持重读 digest 稳定。
- child 交互只查找目录元信息，再重验目标祖先链、Host 地址、来源／访问权与 generation，不为无关历史逐节点读取正文或状态。HTTP 控制保持 opaque ID 的转义边界；仅目录 GET 的 404／405 表示旧服务器，Web／Desktop／Android 的单节点失败保留面板并刷新健康节点。
- 最终 Agent／Workspace 两包无过滤普通测试通过（61.867／112.547 秒），两包 vet 通过；两包子树与审批来源定向 race 通过，包含隔离真实 rc.3 生命周期。Web 两个子树文件与 TypeScript 通过，Chrome 包含 16 个场景，Android SDK 26／35 共 22 个实例通过；171 项生成资源和两文档本地链接通过。首轮检查碰到并行编辑中的编译错误，修复后的统一检查已覆盖；旧复用夹具缺少 source／工具参数，已补齐合法原生契约，未放宽生产校验。
- 本轮仅暂存修复，保留原有 staged 和并行未暂存工作；未提交、发布或更新运行中的服务。未运行全仓 suite／race、Desktop 原生包装、Android 真机／APK 或外部真实模型；共享前端构建通过，与 Go 编译分开执行。

2026-12-20 批次 5B 的分项验证范围：
- Go 原生策略：真实 rc.3 的 `TestDSHPolicy`／`TestDSHEphemeralInstalledMemoryLifecycle` 定向 race 通过。覆盖 literal SystemPrompt、工具 schema 为空且隐藏 bash 不执行、exact reap、同应用 Turn 的独立 native InputID、A／B 不串策略、cold／warm owned 续接及拒绝其他组件的 warm handle；内存 kernel 无 journal／cache／telemetry、无持久 SessionID、取消／授权拒绝后精确停止进程且不关闭共享 Host。最新 Agent 无过滤普通测试与 vet 通过。
- Workspace 生产矩阵：12 项新增工作流用例及相关旧测试／race 通过，覆盖 Wiki snapshot／持久历史、Kanban 数据与项目边界、会议 section／dialogue／notes 的策略与认领顺序、description 精确取消／清理失败不发布，以及 Issues 未验证策略先于认领拒绝。federation／local／DSH 多轮等待的普通与 race 检查通过，覆盖旧 strict peer、动态依赖与 permission 默认、worktree、未知发送 recover-only、唯一 InputID 与完整历史证据、消息 scope／禁止传递委派、bridge 关闭零 claim 与已有回执恢复、warm foreign 零 claim／cold 同身份恢复。最后 `TestAgentDelegationWait` race 通过，父取消确实等待 child 停止、错误目标 turn 不误停、已生产确认终态不因注销延长旧 grant；共享 `TestAgentTaskMessage` 授权／消息 race 补验通过。
- 三端：remote Web 五个相关文件 26 项、Android SDK 26／35 共 34 项通过；会议 Web 两文件 14 项包含真实 Chrome 的共享 picker／生产 CSS／现 HTTP payload，Android 9 项包含新 SDK 26／35 和 legacy 场景，Java 编译通过。TypeScript、共享 frontend 构建及 171 项 Web/native 资产一致性通过；不新增会议 API／请求字段、不猜测 DSH 静态模型。Desktop／Web/PWA 共用该前端，不代表原生包装已运行。
- 初轮真实策略失败定位为 WebServer 路由 disposer 未归属 Cordis effect，重组后仍使用 inactive owner；修正生命周期而非绕过 assert。无工具 schema 的 root 自带 CUA 工具通过固定空 native registry 隔离；持久 profile 的合法标题请求在 fixture 中单独计数。生产 child 消息矩阵发现最小合成 Session 的 Backend 为空，门控已改为授权后读取真实 Store 会话并通过回归。客户端初轮失败为浏览器夹具缺生产容器／CSS及 Android legacy rail 未切换，修正夹具后最终相关检查通过。Workspace 首次无过滤检查唯一失败为旧 parent review Stop 测试仍要求 child 继续；已区分关闭代审转人工与父 Stop 精确停止 owned child，并验证生产终态回执。定向首轮沿用了已经退休的 live 缓存断言，改为读取 runtimeTurn 后，相关 parent review／等待／DSH 续接 race 通过；首次整包失败未执行 vet，修正后的最终 Workspace 无过滤普通测试与 vet 全部通过。
- 未运行全仓 `make test`／全仓 race、Desktop 原生包装／焦点、Android 真机／APK 安装或外部真实模型。full OS confinement、额外可写根与带工具强只读、更多内存 provider／account、Dialogue 完整动态依赖仍未开放；未 stage、commit、发布、安装或重启用户服务，未读取真实 provider 历史或清理历史缓存。

遵循 [AGENTS.md](../AGENTS.md) 的 scoped 检查与临时目录规则：Go 先测受影响包并 vet，连接／进程／共享状态变更加相关 race；前端选相关测试文件并 type check；Android、浏览器和 Desktop 包装仅按影响运行。业务边界矩阵调用生产 dispatcher，不每项新建 guest；browser smoke 保持短流程。

无推理探测通过 `tools/run.sh` 隔离 HOME、DSH_HOME、XDG、cwd 和 provider 环境，停止并等待 owned 进程后清理。生产 home 不当 fixture；真实凭据读取和真实模型／付费请求需明确授权。握手、fixture 或源码通过不能替代真实模型验收。

## 14. 参考与待完成契约

已确认 rc.3 实机隔离启动、认证、Catalog／Prepare／History，以及原生 Adapter 对本地 `httptest` 模型 SSE 端点的完整 Run／stream／历史回读；这属于 protocol／local-model fixture，不是外部真实模型验收。仍需按平台与场景确认完整三端短流程、原生提交／flush 屏障、共享 home 与外部实例并发和 owned 进程清理。MCP 桥接、session scope 与资源生命周期已按第 10 节分项接线，未验证 transport／身份／工作流仍需独立验收；旧版本写入契约只有计划新增兼容档案时才需实施。

上游依据均固定到目标 tag：

- [rc.3 发布说明](https://github.com/deepseek-ai/deepseek-harness/releases/tag/dsh-v0.3.0-rc.3)、[rc.2 → rc.3](https://github.com/deepseek-ai/deepseek-harness/compare/dsh-v0.3.0-rc.2...dsh-v0.3.0-rc.3)。
- [Connection](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/client/connection/README.zh.md)、[默认 token 认证](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/host/authentication-token/README.zh.md)、[Gateway](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/api/gateway/README.zh.md)、[流协议](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/api/gateway/src/stream-protocol.ts)。
- [Remote 组合与发现限制](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/api/remotes/README.zh.md)、[插件清单](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/host/plugin-inventory/README.zh.md)、[原生访问控制](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/api/remote-access/README.zh.md)。
- [Session 请求／事件类型](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/api/session-controller/src/types.ts)、[旧版 Session 类型](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.2.2-rc.5/packages/api/session-controller/src/types.ts)、[side fork](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/api/session-controller/src/commands.ts#L237)。
- [模型接口迁移](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/docs/upgrade-guide/v0.2.3-alpha.3/models-remote/guide.zh.md)、[权限 set Remote](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/interaction/permission-presets/src/index.ts#L348)、[权限请求类型](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/interaction/permission-presets/src/types.ts#L48)、[问答 Remote](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/interaction/user-questions/src/index.ts#L261)、[子 Agent 选模](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/subagent/subagent/src/index.ts#L553)。
- [原生命令 Remote](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/interaction/commands/src/index.ts)、[原生 Skills 目录](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/api/session-controller/src/skill-catalog.ts)、[Agent lookup](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/api/session-controller/src/agent.ts)。
- [MCP manager](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/mcp/mcp-manager/README.zh.md)、[MCP client／按需加载](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/mcp/mcp-client/README.zh.md)、[官方连接器](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/connector/README.zh.md)。
- [CUA](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/computer-use/cua/README.zh.md)、[app-cast 限制](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/computer-use/app-cast/README.zh.md)、[自动续跑](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/packages/experimental/session-auto-resume/README.zh.md)、[rewind 移除](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.3.0-rc.3/docs/upgrade-guide/v0.3.0-alpha.1/client-ui-rewind-removed/guide.zh.md)。
- Spool：[会话发现](agent-session-lists.md)、[原生历史](agent-session-history.md)、[命令](agent-commands.md)、[Library](library.zh-CN.md)、[Code Mode](spool-code-mode.zh-CN.md)。
