# OpenCode ACP 接入方案

状态：Agent 接入设计，OpenCode profile 尚未实现，是 Antigravity 之后的 ACP 接入阶段。遵循 [通用 ACP 设计](acp-integration-design.zh-CN.md)，保留 Codex／Claude 原生适配。
同级 ACP 方案：[Antigravity](acp-antigravity.zh-CN.md)。[DeepSeek Harness／DSH](dsh-integration-design.zh-CN.md) 使用独立原生 HTTP／WebSocket 连接器，不属于 ACP profiles。

共用 SDK 基线为 schema／SDK `1.38.0`（wire 协议仍为 `1`），提供计划、受限子会话／消息、标题、配置／speed、usage、auth 和显式 unstable 扩展。内部 runner 已接线计划／usage／标题／配置、按需 auth status，以及显式 chat hooks 装配后的 subagents；通用公共层、ACP 持久正文和三端入口已为首批 Antigravity 接线，但 OpenCode 自身尚未接入，rewind 仍未开放。这不代表 OpenCode 已广告或通过这些能力；接入时按实际 initialize／config 和目标版本逐项验收。详见 [能力分层](acp-integration-design.zh-CN.md#21-独立-acp-sdk-与连接器边界)及 [内部 subagents 装配](acp-integration-design.zh-CN.md#22-内部-subagents-装配与状态)。

## 1. 范围与证据基线

```text
Spool API → 通用 ACP runner → opencode acp → OpenCode 私有运行时
backend/profile: acp:opencode
```

首版目标为普通项目聊天、文本／工具、审批、停止、多轮、Spool 自有历史、MCP 与已验证的显式恢复。OpenCode 与 Antigravity 使用同一个 ACP 适配器，在最终架构中同级；实施按通用设计分批推进，未完成本机探测只影响验证状态，不使其成为另一套架构。

| 来源 | 已知事实 | 限制 |
| --- | --- | --- |
| OpenCode 官方 ACP 文档 | 原生 `opencode acp`、stdio JSON-RPC、ACP v1；会话、配置、权限和扩展契约 | 官方声明不等于 Spool 已实现 |
| 当前前期调研 | 未完成本机 OpenCode 安装发现／initialize／模型调用 | 不固定未经验证的 CLI 兼容版本 |
| Codeg 固定版本 | OpenCode profile 与 SQLite reader | 参考 pin／schema 不等于官方协议保证 |
| ACP 官方文档 | 初始化、基础 new／load、prompt／permission 等公共协议 | 私有 `_meta` 和 RFD 扩展须另外验证 |

本文具体字段依据官方页面；没有说明的范围明确保留为待验证。真实 CLI、Agent、协议版本与 profile 修订分别记录，不把 SDK 包版本当 wire version。

## 2. 安装、启动与宿主配置

```sh
opencode acp
```

概念 profile，**不是当前 Spool 可直接加载的配置格式**：

```json
{
  "backend": "acp:opencode",
  "display_name": "OpenCode",
  "transport": "acp-stdio",
  "executable": "opencode",
  "args": ["acp"],
  "enabled": false
}
```

- PATH 与管理员显式 absolute executable 分别处理；PATH 缺失不证明机器没有其它安装位置。
- 使用参数数组，不拼 shell，不自动安装／升级，不执行 npx 或第三方 bridge 兜底。
- cwd 必须是 Spool 授权的项目／worktree 绝对路径。OpenCode 使用目录模型、Agent、命令、Skills、指令、插件和 MCP 配置，不能从二进制目录启动。
- stdin／stdout 是逐行协议；可选 `opencode --print-logs acp` 将调试日志放 stderr，Spool 有界脱敏读取。
- 关闭 stdin 后进程退出；直接运行并等待输入不表示失败。
- ACP 启动私有 OpenCode server，不连接共享 daemon，也不开放 ACP 网络端口。不能替换成 `opencode serve` 或让 Web／Android 连接内部 server。
- 官方允许一个进程多 session，Spool 首版仍一个 chat 一个进程／连接，限制取消、MCP 共享和崩溃的影响范围。
- executable、args、环境、凭据引用只由主机管理员配置；profile 修改不切换活动回合上下文。

生产使用管理员选择的配置／provider 环境，不自动覆盖真实 HOME。检查通过 `tools/run.sh` 设置独立 HOME、XDG、provider 配置、cwd 与数据库到 `SPOOL_RUN_ROOT`，不继承真实 key，不修改原生配置，不以真实会话做 disposable 测试。

## 3. 认证：区分三种路径

官方唯一 auth method ID 是 `opencode-login`。首版优先管理员在终端运行 `opencode auth login`，随后 ACP 复用明确的 provider 环境。`authenticate` 接受该 method，但本身不采集凭据；不能把它当 API key 表单或保证执行交互登录。

| 机制 | 官方行为 | Spool 策略 |
| --- | --- | --- |
| 默认 Agent auth | method 为 `opencode-login`；模型认证失败可返回 `auth_required` | 首版原生预登录；按实际返回值展示状态 |
| `clientCapabilities.auth.terminal: true` | method 带 `type: terminal`、`args: ["--login"]` | 只有终端认证已实现才声明；不得对该 method 调 authenticate |
| `clientCapabilities._meta["terminal-auth"]: true` | method `_meta["terminal-auth"]` 带 command／args／label | 私有兼容路径，单独实现和验收，不自动与上一机制混用 |

第二种机制要求在终端启动 `opencode acp --login`；退出码 0 表示成功，然后重连并重新 initialize。第三种元数据给出的命令为 `opencode`、参数 `["auth", "login"]`、label `OpenCode Login`。官方未说明两种 terminal capability 同时开启的优先级，也未给非零退出码的完整分类，不能猜测。

首版未实现安全终端认证就不声明上述 capability，不根据任意 Agent 返回命令自动执行宿主 shell。未来开放时由服务主机管理员确认，使用经验证的 executable／参数和独立生命周期；登录后只更新该 profile 的状态。

安装、initialize、认证、会话创建和真实模型可用分别展示。`auth_required`、未知模型、额度和 provider 网络失败不混成“未安装”。凭据不进入聊天正文、普通客户端、共享历史或日志，不自动复制其它 profile 登录缓存。

## 4. 会话能力与恢复契约

下表是官方声明，均须经能力交集和目标版本验收后开放：

| wire 方法 | OpenCode 语义 | Spool 处理 |
| --- | --- | --- |
| `session/new` | 绝对 cwd；采用目录默认模型／primary agent | 保存实际 session 与配置 |
| `session/load` | 恢复并 replay 历史 | 显式继续路径，独立 replay 阶段 |
| `session/resume` | 恢复、不 replay | 保留 Spool 历史，不能据此认为原生历史为空 |
| `session/list` | cwd／cursor；每页最多 100，包含保存的 additionalDirectories | 元数据发现、权限过滤、分页 |
| `session/close` | 中断工作并 detach，保留存档 | 空闲解除关联，不等价于删除 |
| `session/fork` | 分叉、不 replay | 后续独立验收，不能保证任意轮次锚点 |
| `session/delete` | 先停 prompt 再删除；不存在也成功 | 破坏性原生操作，单独确认和一致性处理 |

load／resume／fork 要求原目录或同项目其它目录；不匹配返回 invalid params，error data 的 `directory` 指出原生目录。该路径可能包含宿主私有信息，客户端只显示获授权的安全错误；OpenCode 判定同一项目不代替 Spool worktree／项目授权。

会话 rename 可产生 `session_info_update`；接收标题更新不等于已实现原生重命名命令。close、delete、归档、固定和 fork 分别门控，不从同一个 capability 推断。

## 5. 连接、prompt、取消与重连

```text
校验 profile、用户／项目、cwd、输入与工作流能力
→ 启动私有 owned 进程，持续读取 stdout／有界 stderr
→ initialize(protocolVersion=1, 真实 Spool clientInfo, 已实现 clientCapabilities)
→ 处理认证；session/new 或用户明确选择的 load／resume
→ 保存 native session ID、连接代次、目录配置与实际选择
→ 应用非默认 config、注入并验证选中 MCP 资源
→ session/prompt
   ↔ session/update、request_permission、已实现的 elicitation
→ parent prompt 响应及 stop reason 结算主 RPC
→ 标准 subagents 装配后等待确认活动的子工作／已接受审批，再结束 Run 并撤销回合 grant
→ chat 观察器继续接收后台事件／独立审批；复用或资源回收并等待私有 server
```

基础 new 请求只含协议字段；MCP 配置由服务端准备，不让客户端提交任意 executable 或 token：

```json
{
  "jsonrpc": "2.0",
  "id": 2,
  "method": "session/new",
  "params": {"cwd": "/absolute/project", "mcpServers": []}
}
```

官方明确一个 session 只能有一个活动 `session/prompt`，第二个并发请求报错。Spool 首版排队新输入，不把运行中 prompt 当 steering，也不把并发错误变成自动重发。

- reader 同时处理 response、update 和反向请求，审批不阻塞读取；stdin 串行写，ID 与连接代次关联。
- 公开接入后的文本／thinking／工具按统一历史设计增量持久化，工具按 session-local toolCallId 合并；parent response 不证明全部 child 完成，也不由最后 chunk 或 silence 猜测。当前内部事件投影不等于 ACP 正文已持久化。
- `session/cancel` 或 `$/cancel_request` 可使 stopReason 为 `cancelled`；首版采用 session cancel，单请求取消另行契约验证。
- 取消时待决权限被拒绝、未完成工具标 failed；Spool 显示 stopped／cancelled，不写 completed。
- 取消超时／协议损坏只回收当前 chat owned 进程树，包括私有 server 和子进程，等待后再清理临时目录。
- 页面断线可重连当前服务端回合；服务重启标 interrupted，审批 future 不恢复、不自动重发 prompt。
- native session ID 不透明，不当文件路径；恢复失败保留历史，不静默 session/new 冒充无损恢复。

普通 RPC 有界超时，长 prompt 不用短 deadline；审批、取消和退出有自己的等待管理。已知旧实体、旧审批和重复响应不迁给下一 Run；Run 之外的事件由独立 chat 观察器接收。

## 6. Model、effort 与 Agent mode

官方 config options：

| `configId` | `category` | 字符串 value |
| --- | --- | --- |
| `model` | `model` | enabled provider／model；可加 `/variant` 同时设置 effort |
| `effort` | `thought_level` | 当前模型的 variants 或 `default`；只有 variants 模型提供 |
| `mode` | `mode` | 可见 primary agents |

配置调用为 `session/set_config_option`，参数 `sessionId`、`configId`、字符串 `value`；`session/set_mode` 也能切换 Agent。示例只展示结构，ID／value 必须来自当前会话目录：

```json
{
  "jsonrpc": "2.0",
  "id": 3,
  "method": "session/set_config_option",
  "params": {"sessionId": "native-session-id", "configId": "effort", "value": "default"}
}
```

new／load／resume／fork 返回配置；目录、其它客户端或当前选择变化产生 `config_option_update`。Spool 先保存权威选项，再验证用户值，设置失败保留旧值；UI 不在请求写入时提前确认。

- model 与 effort 可投影既有字段，其余通过可选 `config_options`；不拿 Codex ASCII 模型规则或 Claude effort 白名单校验全部选项。
- `/variant` 语法来自官方，但客户端只选择广告值，不自行拼接不存在的 variant。
- 模型切换可改变 effort 候选项或移除选项；保存值无效时明确选择／重置，不继续发送。
- mode 是 primary Agent，不是 Spool permission mode；不能借用 fullAccess／bypassPermissions 菜单。
- plan Agent 不构成强制 OS 只读保证；要求 `StageReadOnly` 等隔离工作流首版启动前拒绝。
- 配置缓存按 profile、cwd、认证上下文、修订隔离；全局候选不覆盖会话目录，不偷偷新建 session 获取全局 catalog。
- 新 API 字段空／默认必须省略，JSON／multipart 一致；显式清除只向支持的新服务器发送，省略不表示清空。

## 7. 权限选项、diff 与表单

官方 `session/request_permission` 选项为：

| `optionId` | `kind` | 展示 |
| --- | --- | --- |
| `once` | `allow_once` | 本次允许 |
| `always` | `allow_always` | 持续允许，范围须验证 |
| `reject` | `reject_once` | 本次拒绝 |

有可生成的文件预览时带 diff。Spool 保存原始 ID、完整工具详情、位置及 diff，并绑定用户、项目、chat、turn、session、连接代次和 request ID；客户端只回传服务端已保存的选项 ID。

`always` 保存期限、跨会话范围和撤销在官方页面未说明，不能直接命名为“仅本回合”。无法准确表达 scope 时不开放该选项；不能把三个选项压成 bool。旧页面、重复／取消后的响应失效，不能批准下一实例。工具参数编辑不套用 Claude updatedInput。

### 7.1 Elicitation

客户端声明 `elicitation.form` 后，官方通过 `elicitation/create` 发送 `mode: form`、`sessionId`、`message`、`requestedSchema`；关联工具已发送时可含 `toolCallId`。

- schema 可含 `<key>_custom` 可选字符串：单选的非空自定义答案替换选中项，多选追加。
- 三端必须支持 schema 校验、选择、自定义答案、decline／cancel 与超时，否则不声明 capability。
- 官方未在此页给完整响应 wire schema，实施须对照实际扩展契约冻结；不能凭已有 Spool 表单 shape 猜。
- 无法呈现时取消问题，Agent 可让模型无答案继续；Spool 明确记录状态，不伪造用户回答。
- 官方不发送可能收集秘密的表单，但工具文案仍是不可信数据；不能自动读取 provider key 或宿主文件填表。

首版不宣告 fs／terminal 回调，未宣告请求明确拒绝；这不阻止 OpenCode 自有工具在宿主执行，也不等于 OS 沙箱。

## 8. MCP 与同目录作用域

官方 new／load／resume／fork 接收 stdio 和 HTTP MCP；HTTP headers 透传，不使用 OAuth，不支持 SSE 或 MCP-over-ACP。Spool 首选已有 HTTP Agent MCP 与生产 Code Mode dispatcher。

关键作用域不是严格 session 私有：

| 行为 | 风险／处理 |
| --- | --- |
| 客户端服务加入会话 cwd，同 cwd session 共享 | 首版一 chat 一进程，不把多个 Spool chat 放进同一运行时 |
| 生命周期是 ACP 进程，空闲目录卸载后在下次 prompt 前重新注册 | 验证复用／恢复后工具目录与 grant，不能只检查首次 new |
| 同名服务替换该目录原配置，受 `integration.use` 约束 | 使用避免碰撞的 Spool 名称；不自动覆盖用户原生服务 |
| 多客户端同名提交的顺序未说明 | 不猜最后写入获胜或 session 私有规则 |

1. 根据当前用户／项目／chat／turn 建立真实 MCP grant，注入受限 endpoint／token。
2. session 接受配置后，验证工具可用和一次真实受限 capability 调用；不能只凭参数成功标 ready。
3. 选中项目资源注入失败明确报错，不丢资源继续执行。
4. 当前 Run 结束／停止后其业务 grant 失效，parent RPC response 不自动结束已确认子工作等待；Run 外事件／审批不恢复旧 grant，同 cwd 其它 native session 或残留子进程不能继续业务调用。
5. 空闲恢复／目录重载／MCP 选择变化重新核验，不运行中扩权；必要时重建当前 chat 连接。
6. token 不进入普通客户端、Spool 历史、诊断或长期 CLI 配置。第三方原生存储是否保存 session 参数须单独评估，不能承诺永不落盘。

stdio MCP 仅限管理员明确管理的资源，启动权限不绕过 Spool 宿主策略；普通请求不能提供任意 executable／args，不新增无约束 shell MCP 或第二套业务授权。

## 9. 内容块、附件与附加目录

### 9.1 媒体和资源

官方支持 text、image、embedded resource、resource link；audio 会被忽略。Spool 三端在提交前拒绝原生 audio，不能忽略后显示成功；已完成 ASR 的文本可走普通输入。

| 输入 | 官方处理 | Spool 边界 |
| --- | --- | --- |
| 图片 data | 内联附件 | 校验大小／MIME、编码及模型能力 |
| 图片只有 URI | 按 resource link | 不自动把 URI 变成已读图片；data／URI 均缺则拒绝 |
| resource text／blob | text 内联、blob 附件；缺 MIME 时可由 URI 文件名推断 | 保留内容类型，不能因官方没列上限就无限发送 |
| `file:` link | 尝试附件，失败回退 Markdown | 先检查项目／外部文件授权，区分可读附件与文本链接 |
| 带 path query 的 `zed://` | 可作为附件 | Spool 不因编辑器 URI 给宿主路径额外授权 |
| 其它 URI | Markdown | 不宣称已读取资源或主动抓取私有 URL |

assistant-only text 作为独立上下文，user-only 内容不送模型；投影保留 audience 区别。不可读文件降级成链接不等于附件成功，不能扩大权限或伪造资源内容。

### 9.2 Additional directories

new／load／resume／fork 可传 `additionalDirectories`：绝对路径、不得含 `*` 或 `?`；每次列表替换旧列表，不是追加。目录授权保存到 native session，对其它 OpenCode 客户端有效，并复制给 child session；仍受 read／edit／shell 权限。

首版默认不发送。后续必须获得明确目录授权，校验规范化路径／symlink，验证持久化、child 复制、撤销和清除。官方未说明省略与显式空列表是否等价，不能用默认空数组意外清掉授权，也不能把一次 Spool `WritableDirectories` 当永久授权。

## 10. 命令、Skills 与 child sessions

### 10.1 原生命令

OpenCode 广告目录命令、压缩命令和 Skills，并在变化时更新。Spool 只展示真实广告且可路由的条目，保存类型、名称、调用 token 与会话作用域，不复制 Claude／Codex 菜单。

官方未匹配 slash 输入可按普通 prompt 处理，但 Spool 自己的控制命令仍严格校验；未知／过期控制命令不能静默变成模型任务。原生 Skill 发现不等于 Spool Library Skill 临时物化，后者单独验证，不能把完整指令伪装成用户消息。

### 10.2 子会话来源与授权

OpenCode 官方页面描述的私有路径是：父 prompt 活跃时，child updates 发到父 `session/update`，带 `_meta["opencode/child-session"]`：`id`、`parentID`、`depth`、可选 `title`；工具 ID 前缀为 `<childSessionId>:`，子会话审批在 `toolCall._meta` 带同一来源键。页面描述 parent prompt 结束后停止转发这些 child updates，但 child 权限／问题仍可能到达。这是特定实现的私有契约，**不自动等价于标准 `subagent_update`**，也不能凭 metadata 创建 SDK ownership 或授予 child mutation 权限。`session/list` 元信息与实时 update 字段不同，不假设列表含 depth。

标准 subagents 路径则由可信 Go 宿主在 chat 首次启动前调用 `ACPRunner.SetChatHooks(chatID, ACPChatHooks{OnEvent, Approve})` 装配：`OnEvent` 必需，只有完成装配才声明 `subagents:{}`；未装配保持 root-only。`Approve` 可选，缺失时 cancelled，后台请求不复用旧 Run callbacks／grant。观察器是完整 parent／child 流，`Run.emit` 是兼容前台视图，不能重复持久化。

- 标准 child 须先由 SDK 登记，再接收其 session-local 流量；目标 OpenCode 版本是否发送标准更新、如何与私有路径共存，仍须独立验证，不能自动翻译猜测。
- parent response 后等待已确认 `running`／`requires_action` 子工作与已接受审批；真正 Run 返回后观察器继续接收标准后台事件与独立审批。没有安全审批策略或有效业务 grant 时 cancelled／拒绝，不自动批准或延长全部回合授权。
- 每 session 独立合并文本、工具和消息；child 进入已有 `TaskProgress`，不追加 root Text，会话间消息不生成 prompt。session 工具引用／cwd／附加目录不创建所有权或扩大宿主权限。
- 三端共享 `work_state`，区分等待操作、无明确结果的空闲与未知／unset／未来值的状态不可用，不伪造 completed；保留 ParentID，但不新增树形 UI。
- Stop 在 grace 内不能确认安全停工时回收 owned 进程；确认活动或 pending 审批不按 idle 清理。通用公共入口与持久正文已为 Antigravity 接线，但 OpenCode profile 与 rewind 未开放，Codex／Claude 不变；macOS 仅内置 agy 使用明确的限策略，OpenCode 不借用该例外。

`opencode/retry` 等其它私有 `_meta` 独立适配，未知通知只有界诊断，不触发 Spool 自动重发任务。

## 11. Usage 与 compaction

| 信息 | 官方范围／成熟度 | Spool 策略 |
| --- | --- | --- |
| prompt response `usage` | 本 session 此次模型调用，input／output／total tokens，不含 child；end-turn usage 为 Draft | 保留本次范围，不当账户剩余额度 |
| `usage_update` 的 used／size／cost | 使用 token 且已知 context size 时在 response 前发送；cost 可含 session＋child 累计美元 | 不与单轮 usage 相加；无值不补零；该 RFD 成熟度页面未标 |
| `compaction_update`／`compaction_summary_chunk` | 声明 `session.compaction` 才发送；Preview | 字段、三端投影和 replay 适配后才声明 |
| `_meta["opencode/compaction"]` marker | 未声明专用能力及 child 压缩使用；无摘要 | 保存来源／状态，不当新助手回答 |

compaction marker 在 `session_info_update` 中含 status（started／completed／failed）、messageId、reason（auto／manual），失败可含 error。取消归 failed；auto compaction 可直接失败而无 started。

load 对每次 completed／failed compaction replay 单条更新或 marker，不应重复生成新回合。专用 summary chunk 的完整结构要按扩展契约冻结，不能从 marker 猜摘要内容。缺专用事件不证明没有压缩。

当前 Spool 没统一主回合 usage UI，基础接入不以新增该 UI 为前提；这些扩展不能提前广告为稳定公共 ACP 能力。

## 12. 历史、外部发现与原生 reader

首版以 Spool 规范化 turn／part 为权威历史，实时与重开共用投影；看／搜／分页不启动 OpenCode，不 load／resume。

`session/list` 只做能力门控的元数据发现，应用 cwd、归属、共享和分页，不注入活跃业务 MCP grant。没有外部 reader 不能后台 load 补正文并冒充无副作用查看；“继续会话”才进入显式 load／resume。

load replay 独立于新 prompt，仅填补可证明缺失的记录；没有可靠锚点不按文本猜去重，不重复保存用户输入。resume 不 replay 不表示历史为空。恢复失败保留 Spool 历史，提示显式新建，不替换 native session 冒充成功。

后续专属 reader 可参考 Codeg SQLite：默认 `~/.local/share/opencode/opencode.db`，处理 `XDG_DATA_HOME`／`OPENCODE_DB`。这是 Codeg 的实现路径，不是官方 ACP 页面保证。核验实际版本、schema、只读打开、并发写入、cwd 归属、不完整数据和分页，不迁移／修复用户数据库。

全文索引独立设计，不为每次搜索调用 Agent／模型。原生 delete 与 Spool 历史删除要明确两份数据的操作范围、确认及失败一致性，首版不伪造已同步删除。

## 13. 错误、超时与三端一致性

| 场景 | 处理 |
| --- | --- |
| executable／initialize／协议失败 | 明确阶段，结算待请求、退出当前实例；不切换 serve／bridge |
| auth_required／终端登录失败 | 提示主机认证；只有成功后重连，不伪造可用状态 |
| 同 session 第二 prompt | Spool 发送前排队，不自动重试已执行任务 |
| config 无效／候选移除 | 保留权威值，要求明确选择／重置，不升权限 |
| 目录不匹配／session 不存在 | 安全错误与可读历史，不暴露私有路径或静默 new |
| MCP 同名碰撞／integration.use 拒绝／注入失败 | 明确资源未接入，不覆盖原生配置或扩 grant |
| parent 结束后的 child 审批／问题 | 标准路径用独立 chat hook；私有路径另验收，无安全审批策略／有效 grant 时 cancelled／拒绝 |
| 输出后崩溃／取消超时／服务重启 | 保存部分输出，准确 failed／stopped／interrupted；只回收 owned 进程 |

普通 RPC、审批、取消和退出分别管理超时；长 prompt 不被短 deadline 截断。诊断有界脱敏，不保存完整请求、token、认证 URL、provider home 或原生历史。

Desktop／Web/PWA／Android 统一 OpenCode 身份、primary Agent mode、动态 effort、审批 ID／scope、表单自定义答案、音频拒绝、停止和历史。Desktop 另检查宿主设置／launcher／打包图标；Android 另改原生菜单和图标，不只更新 Web。

旧服务器请求省略空／默认 ACP 新字段；未支持 ACP 的旧客户端／federation 不投影可操作未知 Agent。未知 backend 使用通用图标，不落入 Codex／Claude 二选一默认值。共享任务卡的 `work_state` 已同步，但 OpenCode profile、身份、菜单、媒体／表单与公共选择器仍未实现。

## 14. 验收矩阵与开放条件

以下全为待执行计划，不是已完成本机结果。

| 层级 | 输入／状态 | 必须观察到的结果 |
| --- | --- | --- |
| 无推理 CLI | 实际 executable、隔离 home、initialize、关闭 stdin | 协议／stderr 分离、数据在 run、私有 server 与子进程退出 |
| 认证契约 | 默认 method、两种 terminal capability、失败退出 | 不误用 authenticate、不自动执行未授权命令，成功后重连 |
| mock 传输 | update／审批交错、第二 prompt、EOF、超限、重复响应 | reader 不阻塞、队列正确、稳定 ID 与单次结算 |
| 获准实机聊天／停止 | 文本、并行工具、once／reject、diff、第二回合、取消 | 真实状态、session 复用、cancelled、审批失效、部分历史可读 |
| 配置 | provider/model/variant、effort default／消失、primary Agent | 动态目录权威、mode 不当权限、JSON／multipart 新字段默认省略 |
| MCP 契约与实机 | 真实 dispatcher／grants、同名冲突、目录卸载重载、跨项目／停止后 | 工具真实可用、不覆盖原生服务、grant 不扩大、失败不静默 |
| 输入 | image data／URI、资源、不可读 file、audio、audience | 内容真实可用与文本链接区分、权限先校验、音频提交前拒绝 |
| 显式恢复 | load／resume、目录错误、缺失 session、replay、服务重启 | 无重复输入／回答、interrupted、不自动 new／重发 |
| child／扩展契约 | ID 前缀、父结束后权限、compaction replay、usage scope | 主子输出分离、失效请求拒绝、扩展不重复记账 |
| 三端短流程 | 选择 → 发送 → 审批 → 停止 → 重开历史 | 身份、配置、终态和历史一致，Codex／Claude 不退化 |

form elicitation、additionalDirectories、fork／delete、OpenCode 标准／私有 child 兼容与持久恢复、原生 reader、usage／compaction 和 Library Skills 单独验收后开放；不以全部扩展完成为普通聊天前提。真实模型／付费请求另行确认；所有检查遵循 [仓库临时目录与测试规则](../AGENTS.md)。

## 15. 参考资料

- [OpenCode 官方 ACP 文档](https://opencode.ai/docs/acp/)
- [ACP 官方文档](https://agentclientprotocol.com/)、[session setup](https://agentclientprotocol.com/protocol/session-setup)
- [Codeg 固定版本 OpenCode reader](https://github.com/spacering-net/codeg/blob/83bce0456aba76c5dc097c80986e69d9786a0ca8/src-tauri/crates/codeg-history/src/parsers/opencode.rs)
- Spool：[通用设计](acp-integration-design.zh-CN.md)、[会话发现](agent-session-lists.md)、[历史](agent-session-history.md)、[命令](agent-commands.md)、[资源库](library.zh-CN.md)、[Code Mode](spool-code-mode.zh-CN.md)。
