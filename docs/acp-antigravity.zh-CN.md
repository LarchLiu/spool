# Antigravity ACP 接入

状态：公共 backend `acp:antigravity`、生产 agy profile、ACP 自有历史及 Desktop／Web/PWA／Android 入口已接线。Codex／Claude 保留原生连接器；[dsh](acp-dsh.zh-CN.md) 与 [OpenCode](acp-opencode.zh-CN.md) 是同级后续 profiles。共用 [通用 ACP 设计](acp-integration-design.zh-CN.md) 和独立 [Go SDK](../sdk/acp/README.md)：schema／SDK `1.38.0`，wire 协议整数 `1`。

## 1. 启用与认证

1. 在服务主机安装官方 agy。Spool 不自动安装、升级、登录或退出第三方 CLI。
2. 管理员在 Agent 设置中确认 executable 并显式启用 Antigravity。默认关闭；可发现 PATH、`~/.local/bin/agy` 与 `~/.antigravity/bin/agy`，私有路径不下发普通客户端。
3. 需要认证时，由主机管理员自行完成 agy 原生登录。不要把密码、API key、验证码或登录缓存放入聊天。
4. 在普通项目聊天中选择 Antigravity，再显式准备会话／修改配置，或发送首条文本。仅打开聊天、刷新历史或展开菜单不会启动／恢复 Agent。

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
| `POST /api/chats/:id/agent` | 严格 JSON、CSRF 与 CanControl 后显式准备／恢复 |
| `POST /api/chats/:id/agent/config` | 同样准入，使用 `config_options` 设置实际选项 |
| 普通 messages／queue | 文本、动态配置与合法空 permission mode；不进入 native 构造器 |
| history／工具详情 | 读取 ACP 自有数据，不 load／resume／prompt |
| delete | 删除 Spool 本地聊天，先同步确认连接清理；不等同于删除 Agent 原生存档 |

三端统一 Antigravity／未知 ACP 图标和标签，复用现有审批与任务卡。后台审批使用空 `turn_id`，只向实际审批人显示；拒绝陈旧按钮、重复决定和已撤权请求。新字段为空／默认时省略；不在旧严格 hello JSON 中追加默认字段。

## 4. 配置、回合与恢复

真实 session 的 `configOptions` 是权威：select／group／boolean／speed 使用实际 configId 与值，boolean `false` 不能被当成缺省。model／thought level 可映射已有字段，但不使用 native 模型字符或 effort 白名单。失败保留确认值；用户显式确认的选择单独持久保存，重建后重新验证和应用，失效要求重选，不默默改为高权限模式。

ACP 没有 native permission mode 时使用合法空值，不注入 ask／acceptEdits／bypassPermissions。Agent mode 与宿主权限不同；plan／review 只可降低 Spool MCP 写权限，名称本身不授予权限。

一个 chat 只有一个有效执行实例。parent prompt 响应后仍等待确认活动的 child、已接纳审批和前台 delivery；真正结束 Run 后，稳定 observer 继续接收 parent／child 后台事件和独立审批。child 流进入 `TaskProgress`，不污染 root 回答；每 session 隔离实体、工具和配置。`running`、`requires_action`、`idle` 和未知状态使用一致任务卡语义，不把 idle／未知伪造为 completed。

恢复只由用户显式准备或发送后续消息触发：优先 profile 与 Agent 允许的 typed resume，其次明确支持的 load；旧 session 不存在、认证不足或恢复不支持均报错，**不能偷偷 session/new 替代旧会话**。session ID 是 opaque 值，不作为 UUID 或文件路径。load replay 只更新有稳定身份的已知完整实体，无可靠 ID 不按文本猜去重、不重复写用户输入或正文、不复活旧审批。

## 5. MCP 与授权

支持 **Spool 自身 HTTP MCP／Code Mode** 和 **第三方 HTTP 资源库 MCP**。Spool 自身服务使用生产 dispatcher、schema、真实 grants、审批和提交时权限复核。

- ACP 每轮使用新 token，准备／initialize／恢复／配置期间只允许受限握手。
- 配置确认及 prompt 提交前复核来源登录与聊天权限，才激活当前 turn grant。
- 回合结束／Stop 永久撤销并删除旧 token；下一轮先停止并等待旧连接，再恢复并注入新凭据。旧后台请求不能借到新回合授权。
- 后台输出／审批不重新激活业务 grant，也不复用上一 Run callbacks 或下一轮用户身份。
- 不支持已验证的恢复／HTTP MCP 组合时明确 unavailable；接收参数不等于真实模型已经调用过工具。
- token 不进入 UI、Spool 正文、诊断或主动生成的持久 CLI 配置。第三方 Agent 可能自行保存 session 参数，不能承诺其原生存储绝不落盘。

第三方 HTTP MCP 复用[资源库](library.zh-CN.md)的项目默认、聊天覆盖、显式空选择和恢复默认。新客户端须同时确认 `library_mcp` 能力及资源 `transport: "http"`；旧 `mcp=true` 不代表支持第三方服务。目录只公开摘要和 transport，不公开 URL／headers／凭据，也不启动 Agent 或连接 MCP。

发送时重新读取最新资源及凭据；资源 revision／实际配置／profile／cwd 参与复用绑定。变化后先停止并等待旧进程，再恢复同一 session 并注入完整配置。已有会话显式 Prepare 使用支持的 load 和空 MCP 列表，避免 resume 的省略字段保留旧资源；不支持明确清空时拒绝，下一条消息重新注入完整列表。第三方使用独立稳定名称及自身凭据，不接收 Spool bearer，**不受 Spool Code Mode 审批或每回合令牌撤销约束**。强制只读／隔离工作流仍拒绝；plan／review 名称不能保证第三方只读。

HTTP header 值、URL／query 凭据在正文、诊断及后台流发布前脱敏。runner 仅在内存有界保留同 chat 已知的新旧秘密，超限拒绝重建而不淘汰旧值；不复活 grant，Close 释放。跨服务重启无法恢复未知旧凭据，因此启动时已有的 canonical 聊天不接受 load replay 覆盖；实时事件仍可正常追加。Skills、stdio／SSE 仍明确拒绝，不静默丢弃。MCP token 轮换不能约束 macOS detached worker 的文件／网络行为。

## 6. 历史与当前未开放能力

ACP-only SQLite 保存用户输入、脱敏 canonical parts、实体原始 turn／generation、终态、确认配置和审批审计。`OnEvent` 是全 session 权威流，`Run.emit` 仅兼容前台消费，不双写两套 ID。旧实体迟到更新仍归原 turn；真正自主后台输出使用没有伪造用户输入的后台 turn。正文和内部工具字段使用私有 DTO，不受公开 `json:"-"` 省略影响。

刷新、分页、工具详情与既有元信息查询均不启动 CLI。重开数据库仍可读；服务重启将 running 恢复为 interrupted，连接和审批不复活。

未开放：媒体／附件／原生 audio、fs／terminal 宿主回调、elicitation、Skills、steering、fork／rewind、native 转换、rename／archive、外部 ACP session/list 执行入口、强制只读会议／机器人及 federation 委派工作流。服务端明确拒绝、客户端隐藏或说明；Agent 广告这些能力不等于 Spool 已授权。

## 7. 隔离探测与验收状态

仓库提供可重复、默认无推理的探测：

```sh
export PATH="$HOME/.bun/bin:$PATH"
sh tools/run.sh acp-probe bun tools/acp-probe.mjs /path/to/agy
```

工具为 HOME、XDG、provider 数据、Spool home 与 cwd 建立独立 run；只继承必要系统环境，既不复制登录缓存，也不发送 prompt。退出后由 wrapper 清理，标准 Go 缓存保持原位置。不要以真实 `~/.gemini`、Spool 数据库或已有原生会话作临时测试。

2026-12-13 当前安装实测：CLI **1.5.29**，initialize 返回 Antigravity ACP Server **1.5.29**、wire **1**，声明 load／resume／HTTP MCP；未登录 session/new 返回结构化 `-32000` 认证门控，进程清理完成。该版本 help stdout 为空，报告 `flags_advertised=false`：固定参数可启动生产握手，但不据此声称遥测／worker 参数的内部效果已独立验证。前期 1.5.27 仅为历史证据，不作为固定支持门槛。

生产 fixture 覆盖公共准备、配置、文本／工具、审批、取消、多轮恢复及持久历史；协议／授权矩阵与三端 UI 分别验证。**真实登录后模型、工具、审批、MCP 和恢复短流程尚未验收，也未发送付费模型 prompt**，需用户另外授权；握手成功不等于模型可用。

所有检查遵循 [仓库测试与临时目录规则](../AGENTS.md)。

## 8. 参考资料

- [Antigravity CLI ACP](https://antigravity.google/docs/cli/acp/)
- [Antigravity ACP 编辑器集成](https://antigravity.google/docs/ide/extensions/acp/)
- [Antigravity headless](https://antigravity.google/docs/cli/headless/) 与 [权限](https://antigravity.google/docs/permissions/)
- [ACP session setup](https://agentclientprotocol.com/protocol/session-setup)
- Codeg 固定参考：[agy reader](https://github.com/spacering-net/codeg/blob/83bce0456aba76c5dc097c80986e69d9786a0ca8/src-tauri/crates/codeg-history/src/parsers/antigravity.rs)、[fork 策略](https://github.com/spacering-net/codeg/blob/83bce0456aba76c5dc097c80986e69d9786a0ca8/src-tauri/crates/codeg-history/src/acp/fork.rs)。这些不是 Spool 的原生版本兼容或进程锚点承诺。
- Spool：[通用设计](acp-integration-design.zh-CN.md)、[历史](agent-session-history.md)、[会话发现](agent-session-lists.md)、[Code Mode](spool-code-mode.zh-CN.md)。
