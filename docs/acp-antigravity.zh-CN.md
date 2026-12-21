# Antigravity ACP 接入

状态：公共 backend `acp:antigravity`、生产 agy profile、原生权威历史、federation 委派及 Desktop／Web/PWA／Android 入口已接线。Codex／Claude 保留原生连接器；[OpenCode](acp-opencode.zh-CN.md) 是后续 ACP profile，[DSH](dsh-integration-design.zh-CN.md) 单独采用原生 HTTP／WebSocket 接入。Antigravity 与 OpenCode 共用 [通用 ACP 设计](acp-integration-design.zh-CN.md) 和独立 [Go SDK](../sdk/acp/README.md)：schema／SDK `1.38.0`，wire 协议整数 `1`。

## 1. 启用与认证

1. 在服务主机安装官方 agy。Spool 不自动安装、升级、登录或退出第三方 CLI。
2. 管理员在 Agent 设置中确认 executable 并显式启用 Antigravity。默认关闭；可发现 PATH、`~/.local/bin/agy` 与 `~/.antigravity/bin/agy`，私有路径不下发普通客户端。
3. 需要认证时，由主机管理员自行完成 agy 原生登录。不要把密码、API key、验证码或登录缓存放入聊天。
4. 在普通项目聊天中选择 Antigravity，直接发送首条文本；有控制权限的原始会话可直接续聊。选择 Agent、打开聊天、刷新历史或展开配置菜单不会创建／恢复 session。“准备 Agent”仅保留在已有聊天的标题菜单中，说明会创建／恢复原生会话；草稿不显示常驻准备区域，也不把准备作为获取目录的前置步骤。

固定参数数组为：

```sh
agy acp --disable-telemetry --process-per-session
```

不拼 shell，不允许聊天请求传任意 executable、args 或 env，不用 Claude stream-json 或第三方桥接器兜底。项目 cwd 来自当前授权的项目／worktree。正常运行使用管理员已有的主机环境，不覆盖真实 HOME 或迁移原生存档。

`Installed` 仅表示找到可执行文件；initialize 成功、认证完成、session 可用和模型调用成功是不同状态。注册表只做有界 initialize，不在定时扫描中创建／恢复项目 session。聊天返回安全的 `agent_state`，区分 not_prepared、ready、auth_required、unavailable 和 disconnected，不发布原始错误、认证账号或 SDK `_meta`。

## 2. 平台清理边界

- **Linux**：使用既有 tag／pidfd／proc 所有权策略。
- **Windows**：使用既有 Job 策略；交叉编译不是 Windows 运行验收。
- **macOS**：只为管理员明确启用的内置 Antigravity 提供 `process-group-limited`。小型 Go launcher 作为存活的独立进程组 leader，转接 stdio，并通过私有控制管道终止自己的组；不对 Wait 后失去身份保护的旧 PGID 重复发信号。
- macOS 的限策略**不是完整 owned tree，也不是沙箱**，不能保证回收 setsid／double-fork／已脱离组的后代，不能限制其文件或网络副作用。启用界面必须说明。锚点异常消失时返回 `cleanup_unverified` 并阻止自动重建；本地删除不能假报清理成功。
- 通用自定义 ACP 在 macOS 仍默认 fail-closed。其他不具备可靠所有权的平台也拒绝启动；不按进程名杀 agy，不增加 `sandbox-exec`。

Stop／Close／删除与配置修订共用聊天准入。重建前停止并等待旧连接；正在运行时不替换 executable／cwd／认证上下文。停用保留可读历史。

## 3. 公共 API 与客户端协商

新客户端声明：

```text
HTTP: X-Spool-Client-Capabilities: agent-profiles-v1
SSE / WebSocket: agent_profiles=1
```

响应使用 `Vary: X-Spool-Client-Capabilities`。标识仅用于格式兼容，不授予权限。未声明的旧客户端只得到 native 可操作目录／导航／聊天；直接访问 ACP 返回 `409 agent_profiles_required`，不能伪装为 Codex／Claude。

| 操作 | 行为 |
| --- | --- |
| `GET /api/chats/:id/agent` | 只读已保存状态，不启动 CLI |
| `GET /api/agents/config?project_id=…&backend=acp:antigravity[&chat_id=…]` | 按 `config_catalog` 能力预取安全配置目录，不创建／恢复 session |
| `POST /api/chats/:id/agent` | 严格 JSON、CSRF 与 CanControl 后显式准备／恢复 |
| `POST /api/chats/:id/agent/config` | 同样准入，使用 `config_options` 设置实际选项 |
| 普通 messages／queue | 文本、动态配置与合法空 permission mode；不进入 native 构造器 |
| history／工具详情 | 原生历史 → ACP → 公共展示投影，不 load／resume／prompt |
| delete | 删除 Spool 本地聊天，先同步确认连接清理；不等同于删除 Agent 原生存档 |

三端统一 Antigravity／未知 ACP 图标和标签，复用现有审批与任务卡。后台审批使用空 `turn_id`，只向实际审批人显示；拒绝陈旧按钮、重复决定和已撤权请求。新字段为空／默认时省略；不在旧严格 hello JSON 中追加默认字段。

## 4. 配置、回合与恢复

真实 session 的 `configOptions` 是权威：select／group／boolean／speed 使用实际 configId 与值，boolean `false` 不能被当成缺省。model／thought level 可映射已有字段，但不使用 native 模型字符或 effort 白名单。Desktop／Web/PWA 与 Android 复用原生选择器的分组、描述和选中语义。失败保留确认值；用户显式确认的选择单独持久保存，重建后重新验证和应用，失效要求重选，不默默改为高权限模式。

`initialize` 不提供完整模型／配置目录。`GET /api/agents/config` 先检查当前用户在目标项目／聊天的使用权限：草稿需要创建权限，已有聊天需要控制权限。安全候选 schema 属于 Agent，不按来源用户或来源项目访问权限隔离；优先级为当前聊天的有效确认目录（`source=confirmed`）→ 同 project／cwd 作用域的最新有效候选 → 同一有效 Antigravity profile／环境根与版本的跨项目／worktree／cwd 最新有效候选。候选始终整份复用同一次 `config_options` 快照，模型、thought level、speed、权限和执行 mode 一起刷新，不拼接不同旧目录；`source=candidate` 的所有 `current_value` 均为 `null`，不共享来源选择、正文、账号、路径或来源身份，也不代表新会话的当前配置／全局默认。`scope` 始终是目标执行作用域的不透明指纹，不是来源指纹；没有有效快照时 `unavailable` 返回空数组。

每份来源快照仍须通过状态与作用域记录的 generation 匹配，并以当前 profile／环境根／版本、来源项目及实际 local／worktree／项目目录重算完整 fingerprint。管理员改 profile／环境根／版本、来源目录移动／消失／失效均不能继续复用旧缓存；旧连接的后续更新不能把旧目录重新标成新作用域，须由新的真实连接重新确认。目标 cwd 变化会改变目标 `scope`，此时可重新取得有效来源的候选，不继承旧确认值。该接口不借用宿主管理页的全局 `cached_models`，也不 prepare 或执行 `session/new`。

客户端只在服务端广告 `config_catalog` 时预取，旧服务端不接收新请求，既有请求 schema 不增加字段。主聊天模型选择器使用左侧 Agent 图标、右侧模型列表的独立滚动双列；未创建聊天的草稿可浏览 Antigravity 并只读预览缓存，不改变当前 Agent 或 thinking level，点击模型后才切换并合并本地草稿。已有聊天即使是零回合也不允许原生／ACP 或不同 ACP 后端互转；恢复旧的本地漂移选择只回到聊天自身后端，不要求项目创建权限。模型和权限入口共用完整目录，已有 ACP 聊天始终使用自身作用域，不误用项目目录。目录随真实会话事件和回到前台的只读刷新更新，失败可重试，无常驻轮询或刷新按钮。菜单仅展示目录读取与配置保存错误，不重复展示会话的准备／执行错误；目录重试只读，不重做 Agent 准备。草稿选择仅保存在本地，首次发送仅在实际有选择时携带 `config_options`；prompt 前按真实会话返回的目录重新验证，真实 session 始终权威。首次完全没有目录时显示“Agent 默认／配置尚未发现”，仍可直接发送。

Desktop 本机 Agent 设置页只读展示一份 Agent 级缓存模型列表，取最新有效的真实目录并按模型 ID 去重，不按项目、操作者或 cwd 分组，也不合并陈旧目录。后续真实会话返回新目录时更新展示；缓存不是当前会话的选择或全局默认模型。没有缓存时显示空状态，不启动 Agent 或创建探测会话。Web/PWA 与 Android 不新增同款本机管理页。

模型／thought level／speed 放入模型选择菜单；真实权限配置与执行 mode 放入独立权限选择菜单，位置、盾牌图标和弹层交互与 Codex／Claude 一致。模型使用原生单行选项；thought level 的 select 使用模型列表外的等级区域，按真实 choices 的顺序、名称与值选择，不套用 native effort 枚举。候选 select 的未指定状态也使用滑块，首档 Agent 默认仅表示不指定，后续档位保持真实 choices；返回默认档仅撤回该 thinking 草稿，不提交伪造的默认值或自动选中首档。未知确认值、单选项、boolean 与分组选项保留真实类型。目录缩窄或删除选项时，保留失效草稿的原值并明确提示，允许逐项清除或重新选择；即使滑块已显示默认档或确认值，也不能把旧草稿作为有效配置发送，文字、语音及重试入口均须校验。Android 本地滑块调整保留同一控件、焦点与连续拖动，不进入远端保存状态。模型菜单不显示顶部“设置已变化 → Agent 默认”重复恢复提示，过期模型草稿通过模型列表内唯一的 Agent 默认行撤回，失效校验仍保留；正常 thinking／权限菜单不显示顶部“设置草稿 → Agent 默认”操作。权限仅展示真实 choices，不生成额外 Agent default；未选摘要使用 Default，点击 Agent 的真实 Default 保留原 value，不清除模型／thinking 草稿。stale 权限草稿以“清除选择”明确恢复本地状态。权限成功后关闭，失败保留选择与错误；菜单不堆叠候选／执行模式说明，不显示清理风险提示或新增折叠说明区，必要加载、错误和待提交状态仍可识别。未知配置保留在模型菜单的 Other settings，不按名称或值猜权限。category 优先；仅对 Antigravity 的缺失／other 类别使用官方已公布的精确 model／thought_level／mode ID 适配，不覆盖明确类别、不泛化其他 profiles。两个入口共享缓存与草稿，记录选择时的原分区；即使配置 ID 从目录消失，逐项恢复默认或保存一个分区也不清除另一分区的待提交值。冷目录的模型摘要显示 Agent 默认，权限摘要显示 Default；菜单提示配置尚未发现。无可用目录或目录读取失败时，Agent 默认仍可用于切换到可用 Agent 并撤回旧选择，不要求先准备会话；未指定配置时仍可直接发送。

不另设常驻“连接管理”或“Agent settings”区域。完整／pending 原生历史不显示来源标签；partial／unavailable 只提示读取异常。显式准备与清除保存配置是已有聊天标题菜单中的次级动作，普通 UI 不暴露 native-bind 接入操作。分叉统一使用回复下方、复制按钮旁的 Split 图标，标题与菜单不再提供入口。服务端逐回复返回 `fork_mode=reply|session`：可按回复分叉时在对应回复显示；完整会话分叉仅在最后一条可见回复显示，标签为“分叉会话”，请求不携带 `turn_id`。模式在分页前计算，不将某一页的末条当作整个会话的末条。

ACP 没有 native permission mode 时使用合法空值，不注入 ask／acceptEdits／bypassPermissions。有真实模式目录时按 Agent 返回值提供选择，不用“权限由 Agent 管理”替代可用选项。Agent mode 与宿主权限不同；plan／review 只可降低 Spool MCP 写权限，名称本身不授予权限。

官方 [CLI reference](https://antigravity.google/docs/cli/reference) 提供独立 `agy models` 命令，可作为启用时模型目录探测的入口；但未说明其输出结构、JSON 支持与内部 session 副作用。当前实现仍仅预取已确认会话的安全目录，尚未接入这一独立探测。接入前须验证 CLI 模型 ID 与 ACP config 值一致，并确认不创建会话；权限／模式也须使用真实目录，不能从工具授权规则或 CLI 参数名称猜测。独立探测结果只作为候选，真实 session 返回后校正目录与确认值。

一个 chat 只有一个有效执行实例。parent prompt 响应后仍等待确认活动的 child、已接纳审批和前台 delivery；真正结束 Run 后，稳定 observer 继续接收 parent／child 后台事件和独立审批。child 流进入 `TaskProgress`，不污染 root 回答；每 session 隔离实体、工具和配置。`running`、`requires_action`、`idle` 和未知状态使用一致任务卡语义，不把 idle／未知伪造为 completed。

恢复只由用户显式准备或发送后续消息触发：优先 profile 与 Agent 允许的 typed resume，其次明确支持的 load；旧 session 不存在、认证不足或恢复不支持均报错，**不能偷偷 session/new 替代旧会话**。session ID 是 opaque 值，不作为 UUID 或文件路径。load replay 只更新有稳定身份的已知完整实体，无可靠 ID 不按文本猜去重、不重复写用户输入或正文、不复活旧审批。

## 5. MCP 与授权

支持 **Spool 自身 HTTP MCP／Code Mode**、**第三方 stdio／HTTP／SSE 资源库 MCP** 和 **MCP-backed Library Skills**，按实际协商能力开放。Spool 自身服务使用生产 dispatcher、schema、真实 grants、审批和提交时权限复核。

- ACP 每轮使用新 token，准备／initialize／恢复／配置期间只允许受限握手。
- 配置确认及 prompt 提交前复核来源登录与聊天权限，才激活当前 turn grant。
- 回合结束／Stop 永久撤销并删除旧 token；下一轮先停止并等待旧连接，再恢复并注入新凭据。旧后台请求不能借到新回合授权。
- 后台输出／审批不重新激活业务 grant，也不复用上一 Run callbacks 或下一轮用户身份。
- 不支持已验证的恢复／HTTP MCP 组合时明确 unavailable；接收参数不等于真实模型已经调用过工具。
- token 不进入 UI、Spool 正文、诊断或主动生成的持久 CLI 配置。第三方 Agent 可能自行保存 session 参数，不能承诺其原生存储绝不落盘。

第三方 MCP 复用[资源库](library.zh-CN.md)的项目默认、聊天覆盖、显式空选择和恢复默认。三端分别检查 `library_stdio`／`library_mcp`／`library_sse` 与资源的 `stdio`／`http`／`sse` transport；旧 `mcp=true` 不代表支持第三方服务，缺字段默认不开放 ACP 新路径。stdio 是 ACP 基本 transport，不需要 Agent 额外声明；HTTP／SSE 要求 Agent 显式广告相应能力。SSE 是已弃用的 **MCP transport**，不是聊天的 SSE 事件流。stdio 用独立 command／args／env 数组，不拼 shell；HTTP／SSE 精确保留 header。目录只公开摘要和 transport，不公开 URL／headers／env／凭据，也不启动 Agent 或连接 MCP。

发送时重新读取最新资源及凭据；资源 revision／实际配置／profile／cwd 参与复用绑定。变化后先停止并等待旧进程，再恢复同一 session 并注入完整配置。已有会话显式 Prepare 使用支持的 load 和空 MCP 列表，避免 resume 的省略字段保留旧资源；不支持明确清空时拒绝，下一条消息重新注入完整列表。第三方使用独立稳定名称及自身凭据，不接收 Spool bearer，**不受 Spool Code Mode 审批或每回合令牌撤销约束**。强制只读／隔离工作流仍拒绝；plan／review 名称不能保证第三方只读。

HTTP／SSE header 值、URL／query 和 stdio env 凭据在正文、诊断及后台流发布前脱敏。runner 仅在内存有界保留同 chat 已知的新旧秘密，超限拒绝重建而不淘汰旧值；不复活 grant，Close 释放。跨服务重启无法恢复未知旧凭据；原生 reader 按当前资源修订脱敏，load replay 不能写回或覆盖持久历史，实时事件仍保持原 session／generation 归属。未知 transport、混合 stdio／remote 字段、未协商 SSE 或失效资源都在发送前拒绝，不静默丢弃。MCP token 轮换不能约束 macOS detached worker 的文件／网络行为。

### 按需加载 Library Skills

`library_skills` 只表示 Spool 的 **MCP-backed** 路径，不表示 agy 已从原生 discovery 目录加载 Skill。项目绑定和显式 `/library:<id>` 选择复用现有资源授权；prompt 只带有界 metadata catalog 和 loader 指令，不展开 `SKILL.md` 正文。Agent 通过 `library.skills`／`library.skill` 按需读取当前 revision 的 `SKILL.md`、references、脚本或二进制分块，以及私有物化目录。文件树和执行位完整保留；不写项目 `.agents` 或真实 provider HOME，停止并确认清理后删除本次进程的临时树。

每次 loader 调用重新检查当前 turn grant、登录／项目／聊天、真实用户选择和资源 revision；回传前再复核。loader 本身不执行脚本，也不授予额外文件、网络或管理员权限。Skills 需要 Spool HTTP MCP；缺少该能力、陈旧／未知或不可用户调用的显式选择必须拒绝，不能退化为普通 prompt。agy 原生 `/<skill-name>`／`/skills reload` 的临时注入路径本轮未验证，不冒充原生加载。

## 6. 历史与当前未开放能力

**agy 原生记录是唯一持久历史权威**。所有 agy 聊天——外部本机会话、Spool 新建和已接入聊天——均从原生 SQLite／protobuf 读取，按 **原生历史 → SDK ACP 表示 → 公共展示投影 → 前端** 转换。实时 ACP 输出复用同一投影，以有界内存维护运行状态；不把 prompt、reply、thinking、工具正文或完整 transcript 另存到 Spool SQLite／JSONL。

正文展示与身份归属分开处理：

- 有未接管的实时批次时，显示发送前的原生历史前缀与该批次实时回合，**不再追加同一尾部的原生副本**。发送前 step baseline 只决定展示分界，不是操作者归属证据。完成／Stop 不立即丢弃实时正文，也不为每个 delta 重读原生库。
- 对非 replay、root session、固定前台 owner 的 `messageId=step-<idx>`，记录少量身份元信息；真实 idx 必须在原生投影中可见，多个 step 必须指向同一回合且没有竞争认领。只有这些证据才附加操作者／审批元信息，不凭相同文字、时间或唯一新步骤猜配。
- wire 身份证明归属，**不证明正文已完整落盘**。自动接管还要求完整快照、原生终态、实时回合结束、已观察消息和思考／工具输出覆盖，以及读取期间 generation／内存修订未变化。已知 step 或输出尚未确认时显示 `pending`；损坏／裁剪仍显示 `partial`。
- 没有 `messageId` 也可正常保持单份实时视图，缺少身份映射本身不导致永久 `pending`。空闲时显式完整 `GET /api/chats/:id/history` 返回独立原生视图；未经确认的正文仍留在有界内存，不认领原生操作者。后续普通快照／新发送不会恢复已替换的旧实时视图。分页不触发整体切换。
- 实时批次使用稳定 `transcript.source_id`；切换到原生视图时改变来源，并提升进程内客户端快照版本，Desktop／Web/PWA／Android 原子替换并拒绝旧快照／分页，不把两份正文合并。快照版本不替代持久 `updated_at` 的提交检查，也不因查看历史修改数据库的会话活动时间。

Spool 仅保存必要的 session／profile／cwd 关联、配置、状态、step 身份、操作者归属和审批审计。内存视图不跨重启保留；重启后的正文只依赖原生记录。缺源、来源冲突或无法确认定位明确显示不可用，不建立 Spool 正文副本或镜像，不静默显示为空聊天。无 reader 的 ACP profile 只有实时交互，不承诺持久历史。

### 原生历史与显式接入

发现使用有效 profile 环境的 `GEMINI_HOME`（默认 `~/.gemini`），支持 `antigravity-cli/conversation_summaries.db`、`conversations/<id>.db` 和 legacy `antigravity-acp/conversations/<id>.db`／`.meta`。DB／WAL 只读复制到当前 owned run 的私有一致性快照，不写源 DB、WAL、SHM，不忽略活 WAL。不套用 JSONL reader，不把 protobuf step idx 当文件 offset 或 ACP cursor。来源须通过 profile／instance／session／cwd、project／worktree、共享及 symlink 边界复核；同 ID 的不同 provider／格式不合并。

外部 `local_session=true` 视图按项目／本地共享的实际控制权限可直接续聊或显式准备，沿用原 chat ID、native ID 和 cwd，不先创建个人聊天或 fork。读取历史不启动 CLI；发送前后复核当前登录、profile、path、instance／identity／format、cwd 和来源可见性，缺源／替换／认证不足／恢复不支持明确失败，不能偷偷 `session/new`。操作者记在回合元信息，不改变原始会话所有者。Spool 原行与原始来源指向同一 session 时阻止并发连接，不隐式停止另一入口；不承诺锁住外部 CLI。

native-bind API 仅作为可选元信息操作保留，不是续聊前置，普通聊天 UI 不提供“接入 Spool”按钮；不导入历史正文。只有 `history_bind=true` 才开放 `POST /api/chats/native-bind`，严格 body 仍只有 `{project_id,source_id,source_version}`，不添加默认字段或宿主路径。`source_id` 是服务端 opaque handle。导航仅在当前查看者能看到完整来源相符的 Spool 原行时隐藏原生副入口，保留 source handle 和原始记录；不同目录／实例及不可见私人原行不抑制共享来源，不通过删除数据消重。准备后零回合原生会话是合法空聊天，HTTP／SSE 的 `turns` 和 `transcript.parts` 均为空数组。

当前用户须可读来源且可在项目创建聊天；提交前复核版本、provider／profile／cwd／identity。陈旧版本返回 409，刷新来源后重试；绑定幂等且不启动 CLI。`native_history` 保持 `source_id/version/status/skipped_steps?`：损坏、未知或超限记录以 `partial` 和 `skipped_steps` 标明，`pending` 表示原生写入待确认；绑定响应为 `{chat,binding:{status,skipped_steps}}`。

Prepare／继续是独立的显式动作，仍须复核授权和原生身份；源删除后历史不可用，恢复不能偷偷新建。查看、分页、工具详情和绑定不调用 load／resume／prompt。Codex／Claude 不变，OpenCode reader 是后续入口；DSH 通过独立原生 API 设计历史读取。

### 正文搜索

本轮不支持 agy 历史正文搜索，不广告 `history_search`；三端移除专用按钮／弹窗和全文搜索请求，不注册正文搜索 API，也不创建正文索引。普通 sidebar 聊天标题筛选保留。

### 高级会话操作

rename 按能力调用 `POST /api/chats/:id/rename {title}`，待 Agent 确认标题后更新元信息。

同 Agent fork 使用 `POST /api/chats/:id/fork {backend,turn_id?}`，backend 必须相同且可省略。完整分叉省略 `turn_id`；指定回复时仅增加实际选择的 `turn_id`，不发送空 model／effort。停止父连接后，以独立短命连接 load 原 session、调用原生 fork，不发模型 prompt。新 native ID 独立定位并验证，只复制必要配置、项目／cwd 和资源选择等元信息，不复制历史 DTO／实体正文、源 path、审批、grants、collaborators 或无证据的 actor 映射。

需要源聊天控制和项目创建权限；Local／本地发现的 agy 会话也可分叉，结果是当前用户的独立 Spool 会话，来源记录不变。

agy 专属 AIR 适配仅在实际运行的 `initialize.agentInfo.version >= 1.5.28` 且回复具有经原生历史验证的 `step-<idx>` 时发送 `_meta.jetbrains.air.fork={version:1,messageId}`。未知／旧版本、缺失锚点或来源变化明确拒绝，不回退末尾。调用过子智能体的会话只开放末尾完整分叉；末尾始终省略 AIR 锚点。公共 `fork_from_reply` 表示已适配的版本能力，逐回复 `fork_mode` 进一步限定具体历史位置。通用 ACP cursor 分叉与跨 Agent 转换仍未开放。

远端创建后本地保存失败返回 `remote_created_local_unsaved`，不能盲重试或偷偷删除远端。

**agy rewind 本轮关闭**：原生 step 与 ACP cursor 尚无可靠映射，后端 `rewind=false`，GET／POST 在调用 runner 前拒绝，客户端未暴露 rewind UI。SDK／runner 协议支持保留，不代表公共能力可用；没有可靠 reader／映射的其他 ACP profile 同样不能宣称持久历史回退可用。工作文件不回滚，Codex／Claude 不受影响。

### 会话附件与原生媒体历史

Antigravity ACP 在 `initialize` 中广告 `promptCapabilities.image: true`，注册表与会话状态据此派生 `capabilities.media: true`。三端（Desktop、Web/PWA、Android）在新建草稿、未准备聊天、原生历史绑定聊天及断线状态下，按当前 catalog 的媒体能力决定附件准入，不让旧会话的 `media=false` 快照永久禁用附件与 Desktop 截图入口；已连接时以会话实测为准，实际发送仍重新验证本次连接的 `promptCapabilities.image`。发送时由通用 ACP 附件管线将图片封装为 `image` `ContentBlock`、非图片文件封装为 `resource_link` 并在文本块末尾附加标准附件路径标记。

Antigravity 原生历史 reader 解码 `UserInput.media`（protobuf tag 9：`mime_type` + `data`），仅接受合法且像素数与字节数受限的 PNG／JPEG／GIF／WebP 图片，并按原始媒体槽位配对附件文件名与本地路径（同时剥离 Spool 注入的 Library Skills 目录前缀及显式调用包装）；忽略未来扩展的未知 protobuf 子字段以保持前向兼容，畸形、非图片或超限媒体仍保持 `partial` 标记，不把原始字节写入正文。单步读取上限提升至 24 MiB 并为投影媒体设置独立预算，超限时仅跳过多余图片并标为 `partial`，不截断后续文本与工具回合。服务重启清理临时上传目录后，`/api/chats/:id/attachments` 与 `/api/chats/:id/file?image=1` 可直接从 Antigravity 原生 SQLite 历史按精确附件路径安全恢复图片预览，同时严格禁止读取 `GEMINI_HOME` 与 `~/.gemini` 下的文件。

**federation 委派**：本机与互信远端均可通过 `federation.delegate` 委派到内置 Antigravity。双方先分别协商 `acp-delegation`，再用专用 `agents-acp`（及分页）目录发现目标；旧的 `agents` 操作不返回 ACP。旧对端不认识能力探测时隐藏 Antigravity，不自动改用其他 Agent。委派使用真实 ACP 动态配置目录（`federation.config`），只开放 model、thought_level 和 speed；permission 与 mode 不作为委派选项提供或接受，`model`／`reasoning_effort` 也必须为空。目标沿用当前有效的 Antigravity profile／会话默认配置，不能借委派提权。新会话支持已登记 worktree，续接沿用同一原生 session 与目录；幂等请求、发送前持久准入、未知结果的仅恢复查询和子任务留言与 DSH 相同。ACP 子任务不开放父 Agent 代审，原生审批仍需人工；其他 ACP profiles（如 OpenCode）尚不是委派目标，ACP 子任务也不能继续委派。

其他未开放能力包括原生 ACP audio 块发送、fs／terminal 宿主回调、elicitation、agy 原生 Skill 临时 discovery、steering、native 转换／archive、外部 ACP session/list 执行入口及强制只读会议／机器人；不以第二次 prompt 或本地标记冒充。

## 7. 隔离探测与验收状态

仓库提供可重复、默认无推理的探测：

```sh
export PATH="$HOME/.bun/bin:$PATH"
sh tools/run.sh acp-probe bun tools/acp-probe.mjs /path/to/agy
```

工具为 HOME、XDG、provider 数据、Spool home 与 cwd 建立独立 run；只继承必要系统环境，既不复制登录缓存，也不发送 prompt。退出后由 wrapper 清理，标准 Go 缓存保持原位置。不要以真实 `~/.gemini`、Spool 数据库或已有原生会话作临时测试。

2026-12-13 当前安装实测：CLI **1.5.29**，initialize 返回 Antigravity ACP Server **1.5.29**、wire **1**，声明 load／resume／HTTP MCP；未登录 session/new 返回结构化 `-32000` 认证门控，进程清理完成。该版本 help stdout 为空，报告 `flags_advertised=false`：固定参数可启动生产握手，但不据此声称遥测／worker 参数的内部效果已独立验证。前期 1.5.27 仅为历史证据，不作为固定支持门槛。

生产 fixture 覆盖公共准备、配置、文本／工具、审批、取消、多轮恢复及持久历史；协议／授权矩阵与三端 UI 分别验证。**真实登录后模型、工具、审批、MCP 和恢复短流程尚未验收，也未发送付费模型 prompt**，需用户另外授权；握手成功不等于模型可用。

federation 委派由生产 dispatcher／真实 ACP hooks 的 fixture 覆盖本机与签名远端能力协商、动态目录、只允许 model／thought_level／speed、默认-only 与拒绝 permission／mode、幂等重试、续接同一 native session、子任务消息范围及销毁；Web/Android 使用模拟目录的浏览器／组件测试。尚未用已登录 agy 的真实模型和跨主机网络发送委派 prompt 验收。

所有检查遵循 [仓库测试与临时目录规则](../AGENTS.md)。

## 8. 参考资料

- [Antigravity CLI ACP](https://antigravity.google/docs/cli/acp/)
- [Antigravity ACP 编辑器集成](https://antigravity.google/docs/ide/extensions/acp/)
- [Antigravity headless](https://antigravity.google/docs/cli/headless/) 与 [权限](https://antigravity.google/docs/permissions/)
- [ACP session setup](https://agentclientprotocol.com/protocol/session-setup)
- Codeg 固定参考（`727d7d3908076c95315fc42a87af1368aaa623ad`）：[运行视图与历史替换](https://github.com/spacering-net/codeg/blob/727d7d3908076c95315fc42a87af1368aaa623ad/src/stores/conversation-runtime-store.ts)、[agy reader](https://github.com/spacering-net/codeg/blob/727d7d3908076c95315fc42a87af1368aaa623ad/src-tauri/crates/codeg-history/src/parsers/antigravity.rs)、[agy 版本验证记录](https://github.com/spacering-net/codeg/blob/727d7d3908076c95315fc42a87af1368aaa623ad/src-tauri/crates/codeg-core/src/acp/registry.rs)。该记录提供 1.5.28 的 `messageId=step-<idx>` 线索，不代表 Spool 对本机 1.5.29 的真实模型验收，也不是完整 ACP cursor／rewind 映射承诺；本项目原生格式与自动接管使用合成 fixture 验证。
- Spool：[通用设计](acp-integration-design.zh-CN.md)、[历史](agent-session-history.md)、[会话发现](agent-session-lists.md)、[Code Mode](spool-code-mode.zh-CN.md)。
