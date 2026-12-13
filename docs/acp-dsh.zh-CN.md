# DeepSeek Harness／dsh ACP 接入方案

状态：Agent 接入设计，dsh profile 尚未实现。按通用设计在 agy 之后接入。本文的 `dsh` 专指 DeepSeek Harness，不是同名 shell，也不是 DeepSeek 网页聊天。
遵循 [通用 ACP 设计](acp-integration-design.zh-CN.md)，保留 Codex／Claude 原生适配。
同级方案：[Antigravity](acp-antigravity.zh-CN.md)、[OpenCode](acp-opencode.zh-CN.md)。

共用 SDK 基线为 schema／SDK `1.38.0`（wire 协议仍为 `1`），提供计划、受限子会话／消息、标题、配置／speed、usage、auth 和显式 unstable 扩展。内部 runner 已接线计划／usage／标题／配置、按需 auth status，以及显式 chat hooks 装配后的 subagents；通用公共层、ACP 持久正文和三端入口已为首批 Antigravity 接线，但 dsh 自身尚未接入，rewind 仍未开放。这不代表 dsh 已广告或通过这些能力；接入时按实际 initialize／config 和目标版本逐项验收。详见 [能力分层](acp-integration-design.zh-CN.md#21-独立-acp-sdk-与连接器边界)及 [内部 subagents 装配](acp-integration-design.zh-CN.md#22-内部-subagents-装配与状态)。

## 1. 范围与证据基线

```text
Spool API → 通用 ACP runner → dsh --profile acp → Harness 原生运行时
backend/profile: acp:deepseek-harness
```

使用 Harness 原生 ACP profile，不自动替换成社区 `deepseek-acp` 桥接器。首版目标为普通文本多轮、工具／审批、停止、Spool 自有历史、MCP 与已验证的显式恢复；不开放未声明的媒体、fork 或强制只读工作流。

| 来源 | 已知事实 | 限制 |
| --- | --- | --- |
| 官方 CLI README | `dsh --profile acp` 在 stdio 服务客户端直到断连；SDK／ACP 是 profiles | 不能套用 Web／SDK 入口或参数 |
| 2026-12-12 前期本机隔离探测 | CLI `0.2.2-rc.5`；ACP Agent `deepseek-harness-acp`，version `0.0.1`；protocolVersion `1` | CLI 与 Agent 版本分别记录 |
| 同次 initialize | HTTP MCP；resume／list／close；authMethods 为空；image／audio／embeddedContext 为 false | 未声明 loadSession／fork；不推断通用恢复能力 |
| 同次 session/new | 成功创建空会话，返回 model／reasoning_effort 配置 | 不证明真实推理不需要凭据 |
| Codeg 固定版本 reader | Harness 原生 session 日志解析 | 原生格式参考，不是 ACP 正文读取保证 |

前期未发送模型 prompt，未验证 streaming、真实工具审批、MCP、取消和 resume；无 stderr、正常退出也不等于完整兼容。插件和 profile 可改变能力，升级或修订后重新发现。

## 2. 安装发现与启动模板

```sh
dsh --profile acp
```

概念 profile，**不是当前 Spool 已支持的配置文件格式**：

```json
{
  "backend": "acp:deepseek-harness",
  "display_name": "DeepSeek Harness",
  "transport": "acp-stdio",
  "executable": "dsh",
  "args": ["--profile", "acp"],
  "enabled": false
}
```

### 2.1 桌面应用内置 launcher

前期本机已确认可运行：

```text
/Applications/DeepSeek Harness.app/Contents/Resources/runtime/cli/bin/dsh
```

该 launcher 使用应用自带 Electron Node 模式承载 CLI。Spool 直接以参数数组调用已安装 launcher，不将其改写成普通 `node`／`bun` 脚本，也不提取 `app.asar` 里的内部模块作为新公共入口。

- PATH 发现、应用内置 launcher 和管理员显式路径分别处理；PATH 没有 `dsh` 不能显示未安装。
- 管理员确认安装可信且 executable 可执行；不由普通聊天请求任意指定启动文件或环境。
- 不修改 app bundle、shell 配置、全局 npm 安装，不替用户升级 CLI 或插件。
- cwd 是已授权项目／worktree 的绝对路径；官方说明调用目录是默认 workspace root，不能从应用目录启动。
- 一个 Spool chat 独占一个 ACP 进程／连接；即使 Harness 支持多 session，也不跨 chat 共用。

### 2.2 入口区分

| 入口 | 作用 | 本方案 |
| --- | --- | --- |
| `--profile acp` | ACP stdio | 使用 |
| `--profile sdk` 等 | Harness SDK JSON-RPC | 不替代 ACP |
| `--profile headless` | 单次新会话任务 | 不作为 ACP runner |
| `dsh web` | Web profile | 不用于浏览器直连或会话控制 |
| `desktop` profile | Electron 保留入口 | 不由 Spool CLI runner 启动／重置 |

不能将 `dsh acp` 当作保证存在的专用子命令；首版固定采用官方明确的 `--profile acp`。

## 3. Harness profile、配置与隔离

Spool 的 `acp:deepseek-harness` 是宿主注册身份；Harness 的 `acp` 是 CLI 插件 profile，两者不是同一个配置层。

官方 CLI 描述：profile 位于 `$DSH_HOME/profiles/<name>`，包含 `package.json` 的 `dsh.profile.bundles` 与 `cordis.patch.yml`；层叠顺序为 bundle patches → profile patch → home patch → `--patch` overlays。ACP 等 shipped profiles 首次使用会自动初始化，因此“只启动检查”也可能写入 Harness home。

- 生产使用管理员明确选择的 DSH_HOME／provider 配置，不覆盖真实 HOME 或将另一 profile 的认证复制过来。
- 需要 Spool 专用 Harness home／overlay 时，管理员显式创建和授权；不能悄悄克隆真实家目录或导入全部历史。
- 不执行会替换已有 profile 的 `--from-default-profile` 作为发现／修复步骤。
- 不自动运行 plugin 管理或安装未知包；插件本身是主机代码执行信任边界。
- manifest／patch 可在启用 HMR 时触发热重载。Spool 仍将管理员配置修订作为运行上下文；活动回合不主动改 patch，原生配置更新需重新验证目录。
- `--dump-config` 可能包含秘密，`--dump-config-schema` 可导入插件 schema；不作为默认诊断，也不把完整 dump 发给客户端或保留报告。

### 3.1 前期遥测 overlay

前期隔离检查使用 `--patch` 指向临时 YAML，禁用当时版本的插件：

```yaml
- id: session-telemetry-otel
  disabled: true
```

这是版本相关 Harness 插件配置，**不是 ACP flag 或跨版本保证**。生产遥测由管理员按目标版本管理；不直接改真实 profiles。若 overlay 未生效，检查应明确失败／未确认，不能静默继续并声称禁用。

无推理检查经 `tools/run.sh` 设置独立 HOME、DSH_HOME、XDG、cwd 和 overlay 到当前 `SPOOL_RUN_ROOT`，移除继承的 provider 凭据。先停止并等待 owned 子进程，再清理文件；不清理真实 `~/.dsh` 或历史缓存。

## 4. 认证与 provider 就绪

前期 `authMethods: []` 只表示没有通过 ACP 广告登录方法，不表示无需 provider 凭据或可以免费推理。

| 状态 | 展示／策略 |
| --- | --- |
| launcher 未解析／不可执行 | 路径或安装问题，管理员处理 |
| initialize 成功 | 已安装、协议可连接，不直接标“模型可用” |
| 空 session 创建成功 | 已建立会话，可发现配置；不发送自动测试 prompt |
| provider 缺配置／认证失败 | 提示主机配置，不虚构 ACP 登录按钮 |
| 模型不存在／额度／网络失败 | 分别提示，保留 Agent 身份与历史 |

首版复用管理员明确配置的 Harness provider 环境。没有 auth method 就不发送虚构的 authenticate 请求；未来版本广告新方法时重新验证，不按品牌猜测 OAuth、API key 表单或 shell 登录命令。

凭据只留宿主配置／Agent 通道，不收集到聊天正文、不持久化到 Spool 共享历史。是否读取原生凭据配置、发起真实模型／付费请求需显式授权；空 session 成功不是该授权。

## 5. 连接、回合与恢复流程

```text
校验 profile、用户／项目、cwd、输入与工作流能力
→ 启动 dsh launcher，持续读取协议 stdout／有界 stderr
→ initialize(protocolVersion=1, 真实 Spool clientInfo, 已实现 clientCapabilities)
→ session/new；或用户明确选择后走已验证 session/resume
→ 保存 native session ID、连接代次、实际 model／effort 配置
→ 应用已确认选项与当前回合 MCP grant
→ session/prompt
   ↔ session/update、request_permission、已实现的反向请求
→ parent prompt stop reason 结算主 RPC
→ 已装配 subagents 时等待确认活动的子工作／已接受审批，再结束 Run 并撤销回合 grant
→ chat 观察器继续接收后台事件／独立审批；下一回合复用或资源回收并等待 owned 进程
```

`session/new` 的基础字段为绝对 cwd 和 MCP 列表；不额外向协议添加 Spool 用户／项目 ID 或凭据字段：

```json
{
  "jsonrpc": "2.0",
  "id": 2,
  "method": "session/new",
  "params": {"cwd": "/absolute/project", "mcpServers": []}
}
```

- native session ID 不要求 UUID，不当文件路径，不与另一个 Agent 的 ID 混用。
- 一个 chat 一次仅一个 prompt，新输入排队；首版不提供 steering，不因写入成功发布 steered。
- reader 持续处理响应、通知和反向请求；审批等待不阻塞协议读取，stdin 串行写入。
- 页面重连读取仍活着的服务端回合与审批；服务重启标 interrupted，不重发 prompt 或恢复已消失的审批 future。
- EOF／退出时结算所有待请求，保留部分输出；不能自动重试可能已经执行过的任务。

### 5.1 取消与清理

首版使用标准 `session/cancel`，实际 stop reason、未完成工具及审批状态须 mock 与实机验收。取消后继续读取终态，不立刻把回合当 completed。

取消超时或协议损坏时只回收该 chat 的 owned 进程树，等待 launcher／Harness 及其子进程和 reader 结束，再删除 run 文件。不能按 `dsh`／Electron 名称杀其它实例，也不将“没有新文本”当作已停止。

普通 RPC 有界超时，长 prompt 不套短 deadline；审批等待和停止独立管理。close 的声明不能证明已删除历史或一定结束所有 native 后台工作，须验证。

## 6. 模型与 reasoning effort

前期隔离 session/new 返回以下配置：

| config option ID | 实测值／候选项 |
| --- | --- |
| `model` | `deepseek-official/deepseek-v4-flash` |
| `reasoning_effort` | `off`、`low`、`high`、`max`；当时 current 为 `high` |

该表只描述当时 profile，不是永久默认或唯一模型目录。实施保存实际 option ID、value、label、类别、候选项和 current；不借用 Claude effort 枚举过滤 `off`，也不因模型名相同共享其它 Agent 的默认值。

- model／effort 可投影 Spool 现有字段，runner 负责转换到原始 config ID；客户端不猜原生协议字段。
- 设置使用目标版本已验证的配置方法，等待响应／`config_option_update` 后确认实际值；失败保留旧值。
- 模型切换后重新发现 effort；旧值无效时要求选择／明确重置，不继续发送无效配置。
- 保存的 `off` 是有效候选值，不等同字段缺失或空字符串；默认／空的新增 API 字段仍必须省略。
- 新的 `config_options` 只在用户实际使用非默认配置时发送；显式清除仅对兼容新服务器开放，JSON 与 multipart 同样遵守。
- 缓存按 profile、cwd、认证上下文与配置修订隔离；全局候选不覆盖会话权威目录。

前期没有 permission mode 选项。三端不显示 Claude acceptEdits／bypassPermissions 或 Codex fullAccess 作为 dsh 菜单；没有模式不等于工具全部自动允许。未来 profile 返回 mode 时按实际语义处理，不当强制 OS 只读保证。

## 7. 文本、工具与审批

文本、thinking、工具及配置走共享投影，保存稳定 turn／part 与 native ID 映射。工具更新按 toolCallId 合并，保留参数、位置、diff、状态和结果，工具失败不写成成功回答。

前期未验证实际 tool presentation／权限请求。实施对 `session/request_permission`：

- 绑定用户、项目、chat、turn、session、连接代次、request ID，保留原始 option ID 和 kind。
- 单次允许、持续允许和不同拒绝范围分别展示，持续范围／撤销行为未验证就不能误标“仅本回合”。
- reader 不等待用户响应，重复／旧连接／取消后的按钮不能批准新实例。
- 不能表达或安全展示的审批明确拒绝，不自动允许；参数编辑不套用 Claude updatedInput。
- 未声明、未实现的 elicitation／认证请求返回明确不支持，不编造表单或用户答案。

首版不宣告客户端 fs／terminal 能力，收到未宣告回调明确拒绝。Harness 原生 shell／文件工具仍在宿主运行，受安装信任和原生权限控制；ACP 不是沙箱，因此 `StageReadOnly` 等强隔离任务启动前拒绝。

未知通知有界忽略／诊断，未知请求协议错误。usage、plan、compaction 及 dsh 子会话能力须按真实字段与目标版本验收，不从聊天文本推断。

### 7.1 标准 subagents 的宿主装配

可信 Go 宿主须在 chat 首次启动前调用 `ACPRunner.SetChatHooks(chatID, ACPChatHooks{OnEvent, Approve})`；`OnEvent` 必需，只有完成装配才声明 `subagents:{}`，未装配仍为 root-only。`Approve` 可选，缺失时 cancelled；后台审批不复用旧 Run callbacks／grant。观察器接收完整 parent／child 流，`Run.emit` 只是兼容前台视图，不能重复持久化。

parent response 后等待已确认 `running`／`requires_action` 子工作与已接受审批；真正 Run 返回后观察器仍接收后台内容。每 session 独立合并，child 投影到已有 `TaskProgress`，不追加 root Text；会话间消息不生成 prompt。三端共享 `work_state`，区分等待操作、无明确结果的空闲与未知／unset／未来值的状态不可用，不伪造 completed；保留 ParentID，但不新增树形 UI。

通用内部接线不证明 dsh 实际支持标准 subagent 更新。Stop 在 grace 内不能确认安全停工时回收 owned 进程；确认活动或 pending 审批不按 idle 清理。通用公共入口与持久正文已为 Antigravity 接线，但 dsh profile 与 rewind 未开放，Codex／Claude 不变；macOS 仅内置 agy 使用明确的限策略，dsh 不借用该例外。

## 8. HTTP MCP 与 Code Mode

前期仅证明 HTTP MCP 声明存在，未做注入或真实工具调用。不据此声称 stdio MCP、OAuth、SSE 或 MCP-over-ACP 都可用。

首版优先 Spool 现有 HTTP Agent MCP，流程为：

1. Spool 用当前用户／项目／chat／turn 的真实 grant 准备 endpoint 和受限 token。
2. 仅通过该版本支持的会话参数注入；header 格式、作用域、重连重注册与配置覆盖分别验收。
3. 检查可用工具并经生产 dispatcher 完成受限 capability 调用；new 接受参数不是业务通路验证。
4. 无授权／跨项目／停止后调用必须拒绝；回合外保留 token 身份不等于有效业务 grant。
5. 选中的资源注入失败直接报错，不丢掉资源继续执行并显示成功。
6. 资源或授权上下文变化仅在空闲用已验证接口更新／重建，不扩大运行中权限。

不另建 Harness 专用业务授权，不允许聊天请求提供任意 MCP executable／args，不用无约束 shell MCP 绕过权限。第三方 Agent 可能自己保存 session 参数，需单独核验；Spool 不把 token 写入客户端、共享历史、完整 dump 或长期 CLI patch。

原生 Skills／插件与 Spool Library Skills 不等价。保留实际命令广告，未知 Spool 控制命令仍严格拒绝；临时 Skill 物化、指令优先级和清理后续验证，不偷偷变成普通用户消息。

## 9. 媒体、文件与目录

当前基线 image／audio／embeddedContext 均不支持。三端在提交前禁用这些原生输入，不让 Agent 忽略后还显示发送成功。

- Spool 先完成 ASR 再发送普通文本，是既有文本路径，不标记 dsh 原生音频可用。
- 文件路径文本只是提示信息；不自动授予外部目录访问，也不暗中降级为 embedded resource。
- 允许的项目文件、已上传附件实际如何提供给 Harness，需与原生工具和权限契约验证；不能因为有 HTTP MCP 就推导文件内容必定可读。
- 未声明／未验证 additionalDirectories 时不发送；不将 Spool `WritableDirectories` 自动翻译为任意原生目录访问。
- 媒体能力将来变为 true 时按目标模型、编码、大小／MIME、权限和三端分别验收，不只改一个 capability boolean。

## 10. 历史、发现与 resume

Spool 自有历史是首版权威展示源：输入、文本、工具状态、审批审计和终态增量落库；看／搜／分页不启动 dsh，不执行 resume。

前期声明 resume／list／close，但没有 loadSession／fork：

- 元数据发现只在实际 capability 和 wire 契约验证后调用 list，应用项目／worktree、归属、共享和分页；不挂活跃业务 MCP grant。
- 用户明确继续已有会话时才使用 resume；请求字段、cwd、恢复后的配置及是否存在 replay 以目标版本验证为准，不能把 resume 自动替换成 `session/load`。
- Spool 已存历史与恢复执行分离。若版本存在 replay，单独恢复阶段处理，只补可证明缺失的记录，不按文本猜去重。
- 会话不存在、目录不匹配、认证／版本失败都保留原历史，不自动 new 冒充无损恢复。
- 首版不开放 fork、精确 rewind、steering、跨 Agent 无损转换或原生后台任务恢复。

### 10.1 后续原生 reader

Codeg 参考读取顺序：`DEEPSEEK_ACP_SESSIONS_ROOT` 优先，否则 `$DSH_HOME/sessions`，默认 `~/.dsh/sessions`；遍历 bucket／session，解析原始或 Zstandard 日志。

该环境变量顺序来自 Codeg reader，不表示 Harness 必然用同名变量写入。实现前核验实际 CLI／插件版本、目录、压缩格式、cwd 归属、并发写入、不完整尾记录、分页和只读打开。不能扫描 DeepSeek 网页账户，也不迁移／改写用户原生日志。

Codeg 当前 DeepSeek ACP 注册使用社区桥接器，而该 reader 面向 Harness 原生日志；不能从 bridge 的协议支持推导本方案的 resume／权限能力。

## 11. 错误、超时与诊断

| 场景 | Spool 策略 |
| --- | --- |
| launcher／profile 启动失败 | 展示安装、参数或插件阶段；不自动修复／重置 profile |
| profile engine／插件不兼容 | 保留受限诊断，由管理员处理，不自动允许版本豁免 |
| initialize 不兼容／非协议 stdout | 结算待请求并退出当前实例，不切换 SDK／Web 协议 |
| provider 无配置／额度／网络失败 | 分别展示，保留部分历史，不自动发送真实探测 prompt |
| 无效 model／effort | 保留权威值，提示重新选择，不套其它 Agent 默认值 |
| MCP 注入失败／授权失效 | 明确失败，不能静默省略选中资源或扩权 |
| 审批中停止／连接代次改变 | 原审批失效，不允许旧响应批准新请求 |
| resume 失败 | 原历史可读，提示显式新建，不自动替代 native session |
| 崩溃／服务重启／取消超时 | failed／interrupted／stopped 如实区分，owned 进程回收，无重发 |

诊断只留阶段、profile 修订、CLI／Agent 版本、连接代次及脱敏错误；不保存完整 config、token、provider home、认证信息或原生会话正文。需保留报告时仅使用当前任务的 `build/artifacts/`，不复制数据库／app bundle 作为证据。

## 12. Desktop／Web/PWA／Android

三端统一使用 DeepSeek Harness 展示名和独立图标／通用 fallback，不把 `acp:deepseek-harness` 映射为 Claude 或 Codex。

- 动态模型和 effort 保留 `off`；没有 permission mode 就不显示原生二选一菜单。
- 媒体入口一致门控，ASR 文本仍可走已有路径；工具／审批／停止／重开历史语义一致。
- Desktop 另覆盖宿主 launcher 发现、profile 设置和打包资源；Web／Android 不需要本地安装 dsh。
- Android 更新独立原生模型／权限菜单和图标资源，不仅依赖 Web 修改。
- 旧服务器请求省略空／默认新字段；旧客户端与未支持 ACP 的 federation 节点明确不可操作，不伪装 Agent。

dsh profile 与公共接入仍未实现；共享任务卡的 `work_state` 已同步，但上述 dsh 身份、菜单、媒体与公共选择器仍是后续必须同步的契约。

## 13. 验收矩阵与开放条件

以下是待执行计划，仅前述 initialize／空 session 已完成前期隔离探测。

| 层级 | 输入／状态 | 必须观察到的结果 |
| --- | --- | --- |
| 无推理 CLI | PATH 缺失但 app launcher 存在、隔离 home、版本／initialize／new | 正确发现与版本区分、写入只在 run、无真实 provider 调用 |
| 配置隔离 | 首次初始化、overlay、HMR／插件失败 | 不改真实 profile，遥测生效可核验，失败不自动重置 |
| mock 传输 | 文本／工具／审批交错、EOF、超限、重复响应 | reader 不阻塞、稳定 ID、一次结算、部分历史可读 |
| 获准实机聊天 | 文本、工具允许／拒绝、第二回合 | streaming／工具状态真实、审批 scope 正确、session 复用 |
| 获准实机停止 | 审批／工具中取消、超时 | 请求失效、终态正确、owned 进程退出，无回合外业务调用 |
| 配置契约 | effort off、模型变化、保存值失效、旧服务器 JSON／multipart | 候选值准确、不套原生枚举、新字段默认省略 |
| MCP 契约与实机 | 生产 dispatcher、真实 grants、跨项目、恢复、注入失败 | 工具真实可用、拒绝准确、grant 失效、失败不静默 |
| 显式恢复 | resume／list／close、缺失会话、服务重启 | 能力分别门控、无强行 load、无重复历史／自动 new |
| 三端短流程 | 选择 → 发送 → 审批 → 停止 → 重开历史 | 身份、effort、媒体限制和终态一致；Codex／Claude 不退化 |

原生 reader、新增媒体、Skills、elicitation、后台／子会话及高级恢复分别验收。真实模型／付费调用另行确认；检查遵循 [仓库临时目录与测试规则](../AGENTS.md)，不使用真实 DSH_HOME 作为 disposable fixture。

## 14. 参考资料

- [DeepSeek Harness 官网](https://www.deepseek.com/en/harness/)
- [Harness CLI README](https://github.com/deepseek-ai/deepseek-harness/blob/master/apps/cli/README.md)
- [Harness CLI 行为参考](https://github.com/deepseek-ai/deepseek-harness/blob/master/apps/cli/reference/README.md)
- [Harness 架构](https://github.com/deepseek-ai/deepseek-harness/blob/master/docs/architecture.md)
- [ACP session setup](https://agentclientprotocol.com/protocol/session-setup)
- [Codeg 固定版本 dsh reader](https://github.com/spacering-net/codeg/blob/83bce0456aba76c5dc097c80986e69d9786a0ca8/src-tauri/crates/codeg-history/src/parsers/deepseek.rs)
- Spool：[通用设计](acp-integration-design.zh-CN.md)、[会话发现](agent-session-lists.md)、[历史](agent-session-history.md)、[命令](agent-commands.md)、[Code Mode](spool-code-mode.zh-CN.md)。
