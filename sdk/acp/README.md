# ACP Go SDK

仓库内的独立 Go module：`spool/sdk/acp`，包名 `acp`，要求 Go 1.27.3，仅依赖标准库，尚未独立发布。

提供 ACP v1 的通用协议子集与双向 JSON-RPC 连接，供 Spool 和其他 Go 宿主复用；不依赖 Spool 业务包，也不绑定 agy、dsh 或 OpenCode。

## 版本与协议基线

| 标识 | 当前值 | 含义 |
| --- | --- | --- |
| `ProtocolVersion` | `1` | `initialize.protocolVersion` 使用的 ACP wire 协议版本 |
| `SchemaVersion` | `1.38.0` | 已实现子集所对齐的 ACP schema 发布版本 |
| `SDKVersion` | `1.38.0` | SDK 版本，直接跟随 `SchemaVersion` |
| Go 模块依赖版本 | `v1.38.0` | 本地 `require` 声明；仍通过 `replace` 使用仓库内模块 |

基线对应官方 [Schema v1.38.0 发布](https://github.com/agentclientprotocol/agent-client-protocol/releases/tag/schema-v1.38.0)。schema 的语义版本与握手的整数版本是不同概念，不能把 `1.38.0` 写入 `initialize.protocolVersion`，也不能仅凭 SDK 版本推断已实现全部能力。

后续对齐新 schema 时，先核对已支持的方法、类型与能力变化，再同步更新 `SchemaVersion`、根模块的 `require` 和本文的版本说明；`SDKVersion` 自动跟随。`ProtocolVersion` 只在 ACP wire 协议版本实际变化时更新。实现修复不应伪造新的上游 schema 版本。

## 支持范围

- `initialize`、`session/new`、多类型 `ContentBlock` `session/prompt`（`Prompt` / `PromptBlocks` / `PromptBlocksWithSubmission`）、`session/cancel` notification。
- `ContentBlock` 支持 `text`、`image`、`audio`、`resource_link` 与 `resource`（`EmbeddedResource`），并按 `initialize` 返回的 `agentCapabilities.promptCapabilities`（`image`、`audio`、`embeddedContext`）做发送前能力门控；错误路径不回显 base64 payload。
- Agent 能力、stdio／HTTP／SSE MCP union 参数、opaque session ID、stop reason 与结构化 RPC 错误。
- `session/update`、工具部分更新、permission option 等协议类型，以及通用反向请求回调。
- 计划替换／删除、受限子会话、会话间消息、标题、select／boolean／speed 配置、精确 usage 和认证状态的 typed API 与有界 session registry。
- 显式 `UnstableClient`：quota、session/options、cursor、fork、rewind；不自动启用。
- 有界逐行 JSON-RPC、串行写入、控制消息优先、有序通知／响应、异步反向请求、超时及连接清理；`Limits.OutgoingMessageBytes` 允许独立于入站 `MessageBytes`（默认 2 MiB）配置出站单帧上限（未设置时沿用 `MessageBytes`）。

这是手工维护的 **ACP v1 子集**，不是完整 schema SDK。媒体／资源内容提供 typed 发送与校验，不自动读取或执行任意路径；fs／terminal、elicitation、Skills、steering 和交互式认证仍由宿主另行实现。低层 `Call`／`Notify` 能发送方法，不代表宿主已支持或授权该能力。

| 能力 | SDK | Spool 内部宿主 | 公共三端 UI |
| --- | --- | --- | --- |
| 文本、工具、审批、取消、多轮 | typed API／传输 | 已接线、自有持久历史 | 首批 Antigravity 入口已接线 |
| 附件与媒体块（`image`/`resource_link`） | typed `ContentBlock`、能力门控与独立出站帧上限 | 通用 ACP 附件物化与分块发送（按 `promptCapabilities.image` 门控） | 按 `capabilities.media` 门控（未准备时回退 catalog） |
| items／Markdown 计划、删除、usage | typed 更新／状态 | 内部结构化快照 | 专用 UI 未开放 |
| 标题、select／boolean／speed | typed setter／状态 | 可信 Go 配置／调用 | 动态配置；rename 未开放 |
| auth status／logout | 显式 typed 方法 | 仅按需 status，不自动登录／退出 | 安全的认证需要状态 |
| 子 Agent、会话间消息、session 工具引用 | 状态树、partial 合并、受限 mutation | 稳定 chat hooks 与跨 Run 归属 | 共享任务卡与独立后台审批 |
| quota／options／cursor／fork／rewind | 显式 unstable facade；fork 保留 `_meta`，rewind 需历史协调器 | 完整 fork 与 agy 专属 AIR 回复分叉；其余不启用 | 回复底部分叉入口；通用 cursor／rewind 未开放 |

能力声明默认仍为空，不因版本号或存在类型就声明 plan／subagents／boolean／rewind。

SDK 不启动 CLI、不管理进程树，不决定业务审批、授权、事件投影、历史存储或凭据脱敏。这些由宿主及各 Agent 连接器负责。

## 接入

Spool 根模块通过本地依赖接入：

```go
require spool/sdk/acp v1.38.0

replace spool/sdk/acp => ./sdk/acp
```

其他本地 Go 工程可将 `replace` 指向本模块目录，不需要引入 Spool 主模块。

宿主先准备独占的双向 I/O，再调用 SDK；例如一次性的文本 prompt：

```go
package example

import (
    "context"
    "io"

    "spool/sdk/acp"
)

func prompt(ctx context.Context, reader io.ReadCloser, writer io.WriteCloser,
    cwd, text string) (acp.PromptResult, error) {
    connection := acp.NewConnection(reader, writer, acp.Handler{
        Notification: func(ctx context.Context, request acp.Request) error {
            // 在这里消费 session/update；展示或记录内容前由宿主处理敏感信息。
            return nil
        },
    }, acp.Limits{})
    defer connection.Close()

    client := acp.Client{
        Connection: connection,
        ClientInfo: acp.Implementation{Name: "example-client", Version: "1"},
    }
    if err := client.Initialize(ctx); err != nil {
        return acp.PromptResult{}, err
    }
    session, err := client.NewSession(ctx, cwd, nil)
    if err != nil {
        return acp.PromptResult{}, err
    }
    return client.Prompt(ctx, session.SessionID, text)
}
```

`cwd` 由调用方提供绝对路径。session ID 是 opaque 值，不能自行当作 UUID 或文件路径。

### MCP transport 与 wire 契约

按照 [ACP session-setup](https://agentclientprotocol.com/protocol/session-setup#mcp-servers)，`MCPServer` 使用以下 union；`HTTPMCPServer` 是其 type alias，已有 HTTP 字面量和 `[]HTTPMCPServer` 调用仍兼容。

- stdio：`Type` 留空，wire 只有 `name`、`command`、`args`、`env`，不发送 `type`。所有 Agent 必须默认支持，不需要 HTTP／SSE capability。宿主提供可执行文件的绝对路径；`Args` 保持逐项参数，`Env` 为 `[]EnvVariable{Name, Value}`，允许空 value，不拼接 shell 命令。
- HTTP／SSE：分别设置 `Type:"http"`／`Type:"sse"`，wire 为 `type`、`name`、`url`、`headers`；发送前分别要求 Agent 显式广告 `mcpCapabilities.http:true`／`mcpCapabilities.sse:true`，缺失或 false 均拒绝，不能相互替代。
- `NewSession`、`LoadSession`、`ResumeSession`、`UnstableClient.Fork` 使用同一 transport／字段验证与能力门控。未知 `Type`（包括字面值 `"stdio"`）、缺少非空 name／command／url 或混用 transport 字段均拒绝；stdio 的 `Headers`、HTTP／SSE 的 `Args`／`Env` 即便为空 slice 也不可混用。
- 编码时 stdio 的 nil `Args`／`Env` 和 HTTP／SSE 的 nil `Headers` 规范化为 `[]`。解码要求相应必填字段存在、数组非 null，name/value 必须是字符串，不接受 env 对象映射或混合字段（包括空值／null）。
- nil `MCPServers` 在 new／load 仍显式发送 `mcpServers:[]`；resume／fork 保持 `omitempty`，nil 或空列表不发送该 key。SDK 只传递配置，不启动 MCP 进程或连接服务器。

```go
servers := []acp.MCPServer{
    {Name: "local", Command: "/absolute/path/to/mcp", Args: []string{"--workspace", "/path with spaces"},
        Env: []acp.EnvVariable{{Name: "MODE", Value: "readonly"}}},
    {Type: "http", Name: "remote", URL: "https://example.invalid/mcp"},
    {Type: "sse", Name: "events", URL: "https://example.invalid/sse"},
}
// 同时包含 HTTP／SSE 时，两项 Agent capability 都必须显式为 true。
session, err := client.NewSession(ctx, cwd, servers)
```

`ClientInfo` 在初始化前设置；空 Name／Version 分别使用 `acp-go-client`／`SDKVersion`（当前为 `1.38.0`），不修改调用方配置。自定义 Version 保持调用方提供的值；Spool 显式传入自己的身份。

## 新功能的显式装配

- 初始化前设置 `Client.Capabilities`。非 nil `&Capability{}` 表示支持，nil 省略；原零值 Client 仍发送空 capability 对象。
- 用 `NewSessionRegistry(RegistryLimits{})` 创建连接私有状态，设置 `Client.Registry`，并将 `Client.NotificationHandler(existingHandler)` 传给 `NewConnection`。包装器先应用状态，再调用已有通知回调，保留 `PrepareRequest`／`Request`，不启动额外 RPC。`NewSession` 处理响应前的有界初始更新并注册 root；自行 load／resume 已知会话时须先显式注册 root。
- `Registry.Snapshot` 返回深复制的计划、usage、元信息、子会话与消息状态；`Registry.Subtree(rootID)` 只读枚举同连接的已登记子树，不启动、load 或 resume 会话。计划按 ID 整体替换，可切换 items／Markdown，删除未知 ID 忽略。`Field[T]` 区分 omitted／null／value，消息 content 的 null／空数组清空，而 chunk 追加。Markdown path 只是来源，不能据此读取文件。
- `SetSessionConfigOption` 按实际 configId 操作。select 发送字符串且省略 type；boolean 必须显式声明支持并发送 `type:"boolean"`，包括 false。返回的是全量 config options，不是单选项 patch。speed 使用 Agent 公布的选项，不假定固定 ID。
- `SetSessionTitle` 使用 Agent 返回的规范化标题；`AuthStatus` 和 `ListSessions` 是显式查询，不创建会话。`auth/status_update` 是连接级完整快照；账号仅供展示，不据此推断稳定身份、登录需求或自动登录。`Logout`、load／resume／close／delete 均需显式调用并通过相应能力门控。
- 开启 subagents 必须装配 registry／通知入口，并由宿主支持父 prompt 返回后的后台输出和独立审批生命周期。typed 方法拒绝 child prompt／load／resume／close／delete／set config／set title／fork／rewind；仅当前 child 明确声明 cancel 才可取消，通知写出不代表停工确认。父回合结束不结算 child，消息参与方或 session 工具引用不建立所有权或授权。SDK 不提供业务事件存储或审批策略；Spool 的 chat hooks 属于内部宿主层。
- `NewUnstableClient(client, historyCoordinator)` 显式装配扩展。quota／options 按 Agent 能力门控；不会打开 URL、购买额度或连接 MCP。`UnstableForkParams.Meta` 仅透传扩展元数据，不把 Agent 专属 AIR 锚点当作通用 cursor；宿主负责版本、原生身份及业务门控。cursor 与 list 分页 token 不同，只能使用同 session 当前有效且具备对应能力的 cursor；无 cursor 的 fork 返回独立新 session，不自动 load／resume。
- rewind 还须声明 cursors、提供 `HistoryCoordinator` 并使用有序通知入口。只有对应用户 `Rewind` 请求仍 pending、session 当前 live 且非 replay、目标 cursor 当前明确具有 rewind capability 和 anchor 时，`session_rewound` 才能调用协调器。unsolicited、已取消／已结束请求、重复或 replay 通知均拒绝，不修改本地历史／registry／cursors。协调器同步删除回退点后的 entities 和本地未上报 prompts，返回被删除 anchors；SDK 失效目标 cursor 及这些 anchors 上的 cursors，随后才交付 RPC 响应。不恢复文件，不自动重发 prompt。没有协调器不可声明 rewind。
- 断连后调用 `Client.Disconnect()` 清除当前控制状态和认证快照；仍须 `Connection.Close()` 完整回收 I/O。不要跨连接复用 registry 或 unstable 状态，历史 replay 不能提升旧 child 控制权。

### Spool 内部 subagents 装配

可信 Go 宿主在 chat 首次启动前调用 `ACPRunner.SetChatHooks(chatID, ACPChatHooks{OnEvent, Approve})`。`OnEvent` 必需，接收该连接的完整 parent／child session 流；`Approve` 可选，缺失时权限请求回复 cancelled，不自动批准。只有完成装配的 chat 在 initialize 声明 `subagents:{}`；未装配调用保持 root-only，存活连接不能更换 hooks 或追补能力。

观察器是权威 session 流，`Run.emit` 只是兼容前台视图，不能把两者重复持久化。parent prompt response 只结算主 RPC；`Run` 等待已确认 `running`／`requires_action` 子工作和已接受审批，真正返回后观察器仍可接收文本、工具、消息及独立审批。后台审批不复用上一 Run 的 callbacks、`BeforeTranscript` 或业务 grant。

每 session 独立合并文本、工具和消息；child 内容投影到已有 `TaskProgress`，不追加 root `AgentResult.Text`。`work_state` 在 Desktop／Web/PWA／Android 共用任务卡中区分 `running`、`requires_action`（等待操作）、`idle`（无明确结果时为空闲）和 `unknown`／`unset`／未来值（状态不可用），不把未知状态或 idle 伪造为 completed。保留 `ParentID`，但没有新增嵌套树形 UI。

公共 App 现已装配这些 hooks，首批内置 Antigravity 具有公共入口与原生权威历史；rewind、子会话持久恢复及 OpenCode 接入仍未开放。[DSH 原生 API 集成设计](../../docs/dsh-integration-design.zh-CN.md) 由独立连接器管理，不使用本 SDK。真实 agy 已完成隔离握手／认证门控，真实模型路径仍须另外授权验收。Codex／Claude 原生连接器不变。macOS 通用自定义 ACP 仍 fail-closed，只有管理员显式启用的内置 agy 使用有明确限制的 process-group-limited；这不是完整 owned tree 或沙箱，SDK 本身不管理该策略。

## 生命周期与回调契约

- `Connection` 接管 reader／writer，断开或 `Close` 时关闭它们。传入的 I/O 必须支持并发关闭，且关闭能解除阻塞的 Read／Write；不要复用其他连接的句柄。
- `Done()` 仅表示连接已断开；`Err()` 返回首个连接错误。完整回收还须调用 `Close()`，等待连接 reader、writer、dispatcher 和已接受的反向请求 workers。CLI 及子进程仍由宿主独立停止和等待。
- 通知按接收顺序处理，响应在此前通知结束后交付；EOF 排在已接收消息之后。typed 新建／标题／配置／auth／load／resume 的状态提交在有序响应阶段完成，不让较旧响应覆盖紧随其后的新通知。prompt 响应不是异步反向请求或审批的完成屏障。
- `Handler.Notification` 和 `PrepareRequest` 在有序 dispatcher 中调用，应快速完成；等待外部审批的逻辑放到异步 `Request` 或 `PreparedRequest.Run`。回调必须响应 context 取消，不能同步调用 `Connection.Close()`，也不能等待被自身通知屏障阻塞的 RPC。
- `PrepareRequest` 优先于 `Request`。`Run` 异步执行；`Done` 在 Run 结束且回复写出或连接失效后调用，可用于结算宿主提前捕获的状态。未处理的反向请求返回 MethodNotFound，不自动批准。
- `Connection.Call`／`Notify` 可并发使用；`Client` 的配置与初始化字段须串行访问。同一会话的回合排他与复用策略由宿主管理。
- prompt 不套用普通 RPC 的短超时。取消调用 context 只结束本地等待，不自动发送 ACP cancel；需要协议停止时显式调用 `Client.Cancel`，它发送 notification，原 prompt 仍应返回终态。生产宿主应独立管理回合取消、协议 grace 与进程清理。
- `PromptWithSubmission(ctx, submitCtx, session, text, submitted)` 分离提交与响应等待：`submitCtx` 取消可阻止未写出的 prompt，已确认写出后仍由 `ctx` 控制响应等待。`submitted` 恰好调用一次，`nil` 表示完整请求已经写出；该回调不等待输出 dispatcher。宿主须等成功提交后才发送协议 cancel，避免控制队列先取消空闲会话、随后又提交任务。在途写入取消若无法确认提交状态，连接会失效；宿主仍须执行进程清理。
- `Prompt` 返回协议 stop reason；非 `end_turn` 不自动转换为成功或统一错误，由宿主决定终态映射。RPC 错误的 message／data 也可能包含 Agent 返回的敏感信息，展示或记录前需宿主脱敏。
- 反向请求的结果或错误无法编码、超过单消息上限时，连接尝试一次固定内容的 `InternalError`；若连该回复也无法写出，则明确断连，不让对端无限等待。数值请求 ID 按精确数值匹配（`1`、`1.0`、`1e0` 等价），但不与字符串 ID `"1"` 混淆，回复保留对端原始 ID。

`Limits` 的非正值使用默认值：单消息 2 MiB、接收队列 256、pending call 64、反向请求 32、写超时 5 秒、普通 RPC 超时 10 秒。溢出、非法协议和 I/O 故障明确失败，不静默丢弃。

## 检查

从仓库根目录使用现有隔离运行器：

```sh
export PATH="$HOME/.bun/bin:$PATH"
sh tools/run.sh acp-sdk-check sh -eu -c '
  cd sdk/acp
  go test ./...
  go test -race ./...
  go vet ./...
'
```

这里的 `./...` 只覆盖 SDK 模块。根模块的普通 `go test ./...` 不会自动执行嵌套模块测试；仓库默认 Make 和 Build／Release 检查已显式包含 `spool/sdk/acp/...`。

SDK 测试只使用标准库协议 peer。Spool 的回合、审批、取消和 owned 进程集成测试仍在 `internal/agent/`，不使用真实 provider。

详细宿主设计见 [通用 ACP Agent 接入设计](../../docs/acp-integration-design.zh-CN.md)。
