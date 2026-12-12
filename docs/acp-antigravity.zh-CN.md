# Antigravity ACP 接入方案

状态：Agent 接入设计，agy profile 尚未实现。通用内部内核已实现，下一步在补齐公共契约后接入 agy。本文细化 `acp:antigravity`，遵循
[通用 ACP 设计](acp-integration-design.zh-CN.md)，不改变 Codex／Claude 原生适配。
同级方案：[DeepSeek Harness／dsh](acp-dsh.zh-CN.md)、[OpenCode](acp-opencode.zh-CN.md)。

共用 SDK 基线为 schema／SDK `1.38.0`（wire 协议仍为 `1`），提供计划、受限子会话／消息、标题、配置／speed、usage、auth 和显式 unstable 扩展。内部 runner 已接线计划／usage／标题／配置、按需 auth status，以及显式 chat hooks 装配后的 subagents；rewind、ACP 持久正文和三端公共 ACP 入口仍未开放。这不代表 agy 已广告或通过这些能力；接入时按实际 initialize／config 和目标版本逐项验收。详见 [能力分层](acp-integration-design.zh-CN.md#21-独立-acp-sdk-与连接器边界)及 [内部 subagents 装配](acp-integration-design.zh-CN.md#22-内部-subagents-装配与状态)。

## 1. 范围与证据基线

```text
Spool API → 通用 ACP runner → agy acp → Antigravity 原生运行时
backend/profile: acp:antigravity
```

首版目标是普通项目聊天、文本／工具、审批、停止、多轮、Spool 自有历史、MCP 和能力允许时的显式恢复。高级媒体、steering、精确 fork、原生历史 reader 各自验收，不替代通用传输，也不提前开放强制只读工作流。

| 来源 | 已知事实 | 能证明什么 |
| --- | --- | --- |
| 官方 CLI／ACP 文档 | `agy acp` 使用 stdio JSON-RPC；可先登录再接入 | 原生 ACP 入口存在，不是 Claude stream-json |
| 官方编辑器集成文档 | 协议 v1；支持配置、恢复、fork、运行中引导与表单交互 | 候选能力，不代表 Spool 已实现 |
| 2026-12-12 前期隔离本机探测 | initialize 成功，Agent `Antigravity ACP Server`，version `1.5.27` | 该安装的握手基线 |
| 同次未登录探测 | `session/new` 返回 Authentication required | 认证门控有效；未取得会话模型目录 |
| Codeg 固定参考版本 | 原生历史 parser、精确 fork 兼容策略 | 实施参考，不是官方稳定协议或 Spool 验收 |

本机 initialize 声明了 `loadSession`、image／audio／embeddedContext、HTTP MCP，以及 resume／close／list／additionalDirectories／fork 等会话能力；还出现 auth logout 与 `_meta` 中的 Antigravity 扩展。这些必须按实际 capability 路径解析，不能仅搜索同名字符串就认定可调用。

前期没有使用真实登录或发送模型 prompt；streaming、审批、MCP、取消、恢复均未完成实测。升级后重新读取 CLI 与 Agent 版本、能力和配置，不将 `1.5.27` 写成永远支持的版本。

## 2. 安装发现与宿主 profile

首版启动模板：

```sh
agy acp --disable-telemetry --process-per-session
```

概念配置如下，字段仅用于说明设计，**不是当前 Spool 可直接加载的配置格式**：

```json
{
  "backend": "acp:antigravity",
  "display_name": "Antigravity",
  "transport": "acp-stdio",
  "executable": "agy",
  "args": ["acp", "--disable-telemetry", "--process-per-session"],
  "enabled": false
}
```

- PATH 发现和管理员显式 executable 分开；PATH 缺失不能推断未安装。记录解析后的路径，但不下发给普通客户端。
- 用参数数组启动，不拼 shell，不自动安装 CLI，不通过 `npx` 或另一个协议的桥接器兜底。
- 启动 cwd 是 Spool 授权后的项目／worktree 绝对路径，不是 executable 所在目录。
- 一个 Spool chat 独占一个 ACP 进程／连接；`--process-per-session` 进一步使用 agy 的会话 worker 隔离。前期资料将该选项与 HTTP MCP 注入关联，实施时核验目标版本的要求和实际工具就绪。
- 普通运行使用管理员明确选择的配置／登录环境，不自动覆盖真实 HOME、登出账号或迁移原生存档。
- executable、args、环境和凭据引用属于服务主机管理员配置，不能由聊天请求任意提供。
- profile 修订在下次空闲重建／启动时应用；正在运行的回合不切换 executable、cwd 或认证上下文。

### 2.1 数据目录与隔离检查

前期绝对 `--app-data-dir` 被 CLI 拒绝。默认模板不设置该参数；确需覆盖时，根据该版本 help 验证相对名称、解析基准与实际落点，不自行猜测 `--gemini-dir` 等参数的语义。

无推理检查通过仓库 `tools/run.sh` 建立独立 run，设置 HOME、provider home、cwd 和必要的相对数据目录，使所有实际写入仍在 `SPOOL_RUN_ROOT` 内。禁止拿真实 `~/.gemini`、登录缓存或 Spool 数据库做临时测试。`--disable-telemetry` 的版本支持和生效也需核验，不能仅因命令启动就声称已禁用全部遥测。

不使用 `agy -p --input-format stream-json` 替换 ACP。官方 headless 文档明确该输入流不支持 `control_request`／`control_response`，不能复用 Claude 的控制协议。

## 3. 认证与就绪状态

前期 initialize 广告 Google personal、Google business、Gemini API key、Agent Platform ADC 四类认证方式。认证方法 ID、参数和可用流程以当前响应及对应版本文档为准，不根据展示名称编造 method ID。

| 状态 | Spool 展示与操作 |
| --- | --- |
| executable 未解析／不可执行 | 未安装或路径不可用；提供管理员配置入口 |
| initialize 成功、认证未完成 | 已安装、需要认证；不显示可直接推理 |
| 登录完成、会话创建成功 | 会话可用，继续发现配置；不等于模型调用已成功 |
| provider 拒绝／额度／网络失败 | 分别呈现失败原因，不退化成“未安装” |

首版由主机管理员通过原生 CLI 完成认证，可使用官方 `agy acp --login` 或交互式 `agy` 流程。登录命令由管理员显式执行，不把点击聊天按钮变成无提示的外部登录操作。

Spool 不在聊天正文收集密码、API key 或验证码，不将凭据写入普通客户端、共享历史或诊断。不同 profile 的认证上下文分别管理；不自动调用 logout、复制另一 profile 的登录缓存或承诺一次登录适用于所有账号。

模型从认证后的真实会话配置发现。前期官方资料区分 Gemini 与受支持编辑器中的第三方模型范围；当前可用性以真实 Spool `clientInfo` 下的发现和调用为准，不能承诺第三方模型全可用，更不能冒充编辑器绕过限制。

## 4. 连接、回合与重连流程

```text
校验用户、项目、profile、cwd、输入及工作流能力
→ 启动 owned 进程，持续读取 stdout 与有界 stderr
→ initialize(protocolVersion=1, 真实 Spool clientInfo, 已实现 clientCapabilities)
→ 处理认证需要；未经认证不反复创建 session
→ session/new，或用户明确选择后走已验证 load／resume
→ 保存 native session ID、实际配置、能力来源和连接代次
→ 应用用户选项，确认选中 MCP 资源已接入
→ session/prompt
   ↔ session/update、request_permission、已实现的 elicitation
→ parent prompt 响应及 stop reason 结算主 RPC
→ 已装配 subagents 时等待确认活动的子工作／已接受审批，再结束 Run 并撤销回合 grant
→ chat 观察器继续接收后台事件／独立审批；复用或资源回收并等待全部 owned 子进程
```

基础新建请求只使用协议字段；实际 MCP 配置由服务端受限注入：

```json
{
  "jsonrpc": "2.0",
  "id": 2,
  "method": "session/new",
  "params": {"cwd": "/absolute/project", "mcpServers": []}
}
```

- native session ID 是不透明值；不能假设 UUID、作为文件路径或与另一 profile 共用。
- reader 不能等待用户审批；审批在独立任务中响应，stdin 串行写入，请求关联包含连接代次。
- 首版一次只发送一个普通 prompt，后续输入留在 Spool 队列，不根据 agy steering 声明改变默认行为。
- 新输入、停止、EOF、prompt response 和审批响应可能交错；只允许当前实例结算一次，已知旧实体与审批不迁给下一 Run，Run 之外的事件由稳定 chat 观察器接收。
- 页面断线不等于停止 Agent；重新连接页面读取服务端当前状态。服务进程重启则未完成回合标 interrupted，失效审批不复活，不自动重发 prompt。

### 4.1 停止与空闲回收

优先 `session/cancel`，取消期间继续消费必要更新和 prompt 终态。官方描述取消会终止未完成工具、放弃待决权限；实际状态映射须契约测试。

超过取消／退出 grace，或 stdout 已损坏时，仅终止当前 chat 的 owned 进程树，等待 agy worker、reader 和持有临时文件的任务结束后再清理。不能按进程名杀其它 agy，也不能把最后一条文本或 silence 当作完成。

原生 session close 是能力门控操作，不等价于删除存档。连接回收后，后续回合需要已验证恢复路径；无法恢复时保留历史并明确提示，不能偷偷创建替代 session。

## 5. 模型、thought level 与 mode

官方文档描述 model、thought level、mode 会话选项；前期未登录实测没有取得这些选项的具体 ID／枚举。实施不得预先写死模型列表、effort 或 mode。

| 数据 | 映射原则 |
| --- | --- |
| model | 保存实际 option ID／value／label；可投影既有模型选择器 |
| thought level | 按当前模型候选项显示，不复用 Claude／Codex effort 白名单 |
| mode | 按真实语义展示为 Agent 模式；不能默认解释成权限策略 |
| `_meta` tier／systemPrompt.append／autoReview 等 | profile 专属候选扩展；未知结构不执行、不作为通用能力 |

新建／恢复后先接收权威配置，再校验保存值。选项删除、模型切换或认证上下文变化造成旧值无效时，要求重新选择或明确重置，不静默切换高权限模式。

修改通过该版本已验证的配置方法发送，等待响应／配置更新后确认 UI；失败保留原值。model／effort 可兼容现有 API 字段，其余 `config_options` 只在用户使用非默认值时发送；空／默认省略，新服务器才能接收显式重置。

项目配置目录按 profile、cwd、认证上下文和修订隔离。全局发现不能偷偷在任意项目创建 session；无认证／尚未发现／空目录／失败必须区分。

plan、auto-review 或可见的权限描述都不是可验证的 OS 只读保证。要求 `StageReadOnly`、强制隔离审查或隔离会议处理的任务，首版启动前拒绝。

## 6. 输出与工具投影

使用通用文本、thinking、工具、配置和原生命令目录投影，保存稳定 Spool turn／part ID 与原生 ID 映射。

### 6.1 标准 subagents 的宿主装配

可信 Go 宿主须在 chat 首次启动前调用 `ACPRunner.SetChatHooks(chatID, ACPChatHooks{OnEvent, Approve})`；`OnEvent` 必需，只有完成装配才声明 `subagents:{}`，未装配仍为 root-only。`Approve` 可选，缺失时 cancelled；后台审批独立于旧 Run callbacks／grant，不自动批准。观察器接收完整 parent／child 流，`Run.emit` 只是前台视图，不能重复持久化。

parent response 后等待已确认 `running`／`requires_action` 子工作与已接受审批；Run 返回后观察器仍可接收后台内容。每 session 独立合并，child 进入已有 `TaskProgress` 而不追加 root Text；会话间消息不转发为 prompt。三端共享 `work_state`，区分等待操作、无明确结果的空闲与未知／unset／未来值的状态不可用，不伪造 completed；保留 ParentID，但不新增树形 UI。

这只是通用内部接线，agy 的标准通知、消息与取消能力须独立验收。Stop 在 grace 内不能确认安全停工时回收 owned 进程；确认活动或 pending 审批不按 idle 清理。公共 backend／catalog／HTTP／选择器、ACP 持久正文与 rewind 仍未开放，Codex／Claude 不变；macOS／其他平台的 ACP 启动仍 fail-closed。

- 文本 chunk 增量保存，thinking 独立，不把工具结果混入最终回答。
- 工具按 toolCallId 更新同一记录，保留参数、位置、diff、状态和结果；并行工具不按到达顺序重新编号。
- plan、compaction、usage 等只有对应字段、作用域与三端展示已适配时开放；缺失不能补零或推导账户额度。
- 已广告且可路由的命令进入会话目录；不复制 Codex／Claude 固定菜单，不把过期控制命令静默当普通 prompt。
- 未知通知只按有界策略忽略／诊断；未知反向请求明确返回协议错误，不能自动批准或执行。

## 7. 权限审批与表单

`session/request_permission` 复用 Spool 审批机制，绑定用户、项目、chat、turn、native session、连接代次和 request ID。

保留 Agent 原始选项 ID、单次／持续授权种类、工具参数、位置和 diff。不得把不同 allow／reject scope 压成一个布尔值；持续授权的实际保存范围、撤销和跨会话影响须实测后才能提供准确文案。

- 首个有效决定结算；旧页面、重复提交、取消后的请求均返回明确失效状态。
- 工具参数编辑只有协议明确支持时开放，不照搬 Claude updatedInput。
- 当前服务进程仍存活时，页面重连可以读取待审批；服务重启不恢复原生 future。
- 首版不宣告客户端 fs／terminal 回调；收到未宣告请求明确拒绝，不转成宿主 shell。

官方描述支持原生表单，不支持的客户端可在聊天中看到问题。Spool 仅在已适配具体 elicitation 扩展、schema、响应和三端 UI 后声明能力；降级文本是 Agent 发出的交互，不是 Spool 伪造用户答案。无法安全呈现时明确拒绝／取消，不能暗中采集宿主秘密。

禁用回调不等于沙箱；agy 自有工具仍受其原生权限及宿主执行信任边界约束，UI 必须如实区分。

## 8. MCP、Code Mode 与 Skills

前期 initialize 声明 HTTP MCP；默认模板保留 `--process-per-session`，实际传输、header、作用域与重连行为以目标版本验收为准。

1. 服务端根据项目／chat／当前回合建立既有 MCP grant，准备 Spool HTTP 服务和受限 token。
2. 在已支持的会话方法中注入 MCP 配置，不把 MCP endpoint、token 或 executable 交给普通客户端任意指定。
3. 接受参数只是接入步骤；验证工具目录和一次真实受限 capability 调用后才能标记该路径就绪。
4. 选中资源注入失败时停止该次发送并明确报错，不能丢掉资源后仍显示已接入。
5. 当前 Run 结束／停止即撤销其业务 grant，不能把 parent RPC response 与整个 Run 结束混为一谈；Run 外事件／独立审批不自动恢复旧 grant，空闲进程保留 token 身份不代表有业务执行权。
6. MCP 选择、cwd 或授权上下文变化，在空闲时通过已验证接口更新或重建；运行中不能扩大范围。

使用生产 Code Mode dispatcher、真实 grants、schema 校验与审批，不另建 ACP 业务授权。对第三方 Agent 原生存储可能保存 session 参数的风险单独评估；只承诺 Spool 不主动把秘密写入历史／日志，不承诺 agy 永不落盘。

原生 Skills／命令发现与 Spool Library Skill 临时物化不同。后者后续验证，不能把完整 Skill 指令伪装成普通用户输入，也不通过无约束 shell MCP绕过宿主策略。

## 9. 媒体、文件与附加目录

image／audio／embeddedContext 是前期声明；官方编辑器文档还描述视频、PDF 和工作区附件，但这不等于通用 ACP 存在独立 video／PDF capability。

- 基础文本先开放；媒体按实际协议编码、模型能力、大小／MIME、权限与三端测试逐项开启。
- 视频／PDF 在目标版本中究竟作为 resource、文件还是其它扩展提供，须验证，不能直接创造新 content block。
- 本地文件、URI、临时附件和附加目录先通过 Spool 项目／worktree／外部文件授权；模型看见路径不等于获得授权。
- `additionalDirectories` 的声明不能证明其替换、清除、持久化范围或只读属性；首版默认不发送，后续单独验收。
- 不支持的原生输入在提交前阻止；已完成 ASR 的普通文本不算原生 audio 能力。

## 10. 历史、发现与显式恢复

| 需求 | 路径 | 边界 |
| --- | --- | --- |
| 看／搜 Spool 已记录历史 | SQLite 规范化 turn／part | 不启动 agy，不 load／resume |
| 发现外部原生会话 | 能力允许时 `session/list` | 元数据、分页和项目归属；不注入活跃 MCP grant |
| 读取外部完整正文 | 后续 agy 专属 reader | 只读磁盘适配，不假装 ACP 通用能力 |
| 继续既有会话 | 显式 load／resume | 有副作用的执行恢复，不是查看历史 |

官方描述 load 会重放、resume 不重放；目标版本的实际 wire、能力和 replay 边界仍需验收。load 阶段与新 prompt 分开：已有 Spool 历史保持权威，只填补可证明缺失的内容，不按文本猜去重，不重复保存用户消息。

Codeg reader 的参考布局为 `$GEMINI_HOME`，默认 `~/.gemini`，其中 `antigravity-cli/conversations/*.db`；另兼容 `antigravity-acp/conversations/*.db`／`.meta`。steps 含 protobuf，标题／cwd 涉及 `conversation_summaries.db`。

这些是特定版本的实现参考。reader 要核验 schema、protobuf、只读打开、并发写入、不完整记录、归属和分页，不迁移、修复或改写用户数据库。全文索引是独立后续功能，不为搜索发送 prompt。

## 11. Steering、fork 与私有扩展

### 11.1 运行中引导

官方描述运行中 prompt 可引导当前回合。Spool 首版仍排队；后续至少验证输入何时被接受／消费、是否属于当前回合、取消竞态、失败恢复以及历史中不重复记账。写 stdin 成功不等于已 steered。

### 11.2 分叉

fork 广告不保证任意历史锚点。Codeg 参考使用 `_meta.jetbrains.air.fork`，锚点涉及 messageId／fingerprint／occurrence，并对非尾部分叉设置 `1.5.28` 版本门槛。

本机基线是 `1.5.27`；不能仅凭 fork 广告开放精确轮次分叉。`1.5.28` 是 Codeg 的参考门槛，不是 Spool 已验证支持区间。未知版本、缺锚点和失败均明确不可用，不退化成最新尾部分叉并冒充成功。

systemPrompt.append、autoReview、tier、logout 等也分别验证作用域与副作用，不自动拼入通用请求，不静默替用户改变账号或审查行为。

## 12. 错误、超时与诊断

| 场景 | 处理 |
| --- | --- |
| initialize 版本不兼容／stdout 非协议 | 结算所有等待请求，退出当前实例；保留有界脱敏诊断 |
| Authentication required | 保持 Agent 身份，提示主机认证，不自动发送 prompt |
| 未知模型／选项或配置失败 | 保留已确认配置，阻止无效发送，不自动改为默认高权限 |
| 目录不匹配／原生会话不存在 | 保留 Spool 历史，提示显式新建；不静默 new |
| 审批等待时停止 | 使请求失效，发送取消，继续读取终态；不阻塞 reader |
| 已产生输出后断连 | 保存部分输出，标 failed／interrupted；不重发任务造成重复执行 |
| 取消超时／进程不退出 | owned 进程树回收并等待，不能杀其它 chat |
| 媒体／附加目录／工作流不支持 | 发送前拒绝，不在调用后静默降级 |

普通 RPC 使用有界超时；长 prompt 不套短 RPC deadline。日志只记录阶段、profile、连接代次、版本与脱敏错误；不保留完整请求、MCP token、认证 URL、provider home 或原生历史。

## 13. Desktop／Web/PWA／Android

三端统一展示 Antigravity 身份、服务主机就绪状态、实际模型／模式、能力门控、审批选项、停止结果和可读历史。

- Desktop 使用共享 Web UI，但还要覆盖宿主 profile 设置、launcher 发现及打包图标。
- Web/PWA 不直接启动 agy；客户端断线不丢服务端审批，未知 backend 使用通用图标而非 Codex。
- Android 检查独立原生模型／权限菜单、附件入口、表单、工具详情和图标资源；不能沿用“非 Codex 即 Claude”的分支。
- 旧服务器收到的请求不携带空／默认 ACP 新字段；旧客户端不被投影成可操作的未知 Agent。

agy 公共接入仍处于设计阶段；共享任务卡的 `work_state` 已同步，但上述 agy 身份、设置、媒体／表单与公共选择器仍待实现，不能将内部内核或文档链接视为三端已支持 agy。

## 14. 验收矩阵与开放条件

以下均为待执行计划；只有前述握手／认证错误已有隔离实测。

| 层级 | 输入／状态 | 必须观察到的结果 |
| --- | --- | --- |
| 无推理 CLI | 实际 launcher、隔离 HOME、版本／help、initialize、关闭 stdin | 协议 stdout、数据落点、遥测参数与 owned worker 清理正确 |
| 无认证 | initialize 后 new | 明确 authentication-required，不产生模型调用、不自动登录 |
| mock 传输 | 交错文本／工具／审批、EOF、重复响应、超限消息 | reader 不阻塞、稳定 ID、单次结算、部分输出可读 |
| 获准实机聊天 | 文本、工具一次允许／拒绝、第二回合 | 真实 streaming、准确工具状态、复用 session、stop reason 正确 |
| 获准实机停止 | 工具／审批中取消、取消超时 | pending 失效、无后续业务调用、仅 owned 进程退出 |
| 配置 | 认证后模型目录、切换 thought level／mode、无效保存值 | 权威配置更新、按项目隔离、无高权限 fallback |
| MCP 契约与实机 | 真实 dispatcher／grant、跨项目拒绝、重连、资源注入失败 | 工具真实可用、拒绝正确、回合结束失效、错误不静默丢资源 |
| 显式恢复 | load／resume、重建、缺失会话、目录错误、服务重启 | replay 不重复、历史可读、interrupted、不自动 new／重发 |
| 三端短流程 | 选择 → 发送 → 审批 → 停止 → 重开历史 | 身份、能力、终态与历史一致；Codex／Claude 不退化 |

媒体、附加目录、elicitation、steering、精确 fork、原生 reader 和 Skills 单独开放，不用官方声明代替验收。真实模型／付费调用须另外确认；所有检查遵循 [仓库临时目录与测试规则](../AGENTS.md)。

## 15. 参考资料

- [Antigravity CLI ACP](https://antigravity.google/docs/cli/acp/)
- [Antigravity ACP 编辑器集成](https://antigravity.google/docs/ide/extensions/acp/)
- [Antigravity headless](https://antigravity.google/docs/cli/headless/)
- [Antigravity 权限](https://antigravity.google/docs/permissions/)
- [ACP session setup](https://agentclientprotocol.com/protocol/session-setup)
- Codeg 固定版本：
  [agy reader](https://github.com/spacering-net/codeg/blob/83bce0456aba76c5dc097c80986e69d9786a0ca8/src-tauri/crates/codeg-history/src/parsers/antigravity.rs)、
  [fork 策略](https://github.com/spacering-net/codeg/blob/83bce0456aba76c5dc097c80986e69d9786a0ca8/src-tauri/crates/codeg-history/src/acp/fork.rs)。
- Spool：[通用设计](acp-integration-design.zh-CN.md)、[会话发现](agent-session-lists.md)、[历史](agent-session-history.md)、[命令](agent-commands.md)、[Code Mode](spool-code-mode.zh-CN.md)。
