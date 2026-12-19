# Native approvals and interactive input

Web and Android render the same pending request. The refusal action has its own
button. Other decisions share one confirm button; a separate dropdown appears
only when more than one other decision is available. Selecting a menu item changes
the confirm button and its policy preview without submitting. Pressing the main
button submits that selection.

## Supported protocols

| Provider | Request | Supported replies |
| --- | --- | --- |
| Codex | Command execution and file changes | Accept once, accept for session, decline, cancel turn; command and network policy amendments when advertised |
| Codex | Additional permissions | Select individual network/filesystem grants, turn or session scope, strict automatic review |
| Codex | `item/tool/requestUserInput` | Advertised options, free text when allowed, secret inputs, answers keyed by question ID |
| Codex | MCP elicitation | Accept, decline, cancel; advertised session/permanent persistence, form values and URL authorization |
| Codex | Legacy command/patch approval | Native approved, approved for session, denial feedback, abort |
| Claude | `can_use_tool` | Exact or edited input, supplied permission suggestions, denial feedback, deny and interrupt |
| Claude | `AskUserQuestion` | Single/multiple choices, custom text, text/number questions; answers keyed by question text |
| Claude | MCP `elicitation` | Accept, decline, cancel; form inputs, property order and URL authorization |
| Claude | `request_user_dialog` | Declared model fallback, automatic mode, permission review, network, device MCP consent, planning, resume, cost and plugin choices |

The Claude dialog registry in `internal/agent/claude_dialog.go` is also the source
for the exact `supportedDialogKinds` declaration. Unknown or undeclared kinds are
left for the native CLI or another attached client; they are never reported as a
user cancellation. Native JSX/installation flows and dialogs requiring native
telemetry or device proofs are not declared as portable dialogs. A tool that
requires an unsupported native interaction retains a visible refusal action and
explains where the interaction must be completed.

MCP primitive schemas use normal form controls. Other self-contained JSON schemas
use a JSON input with the requested schema available for inspection. The server
validates the entire original schema, including nested objects and constraints.
External schema references are not loaded. Codex `openai/userVerification` requires
a proof produced by the native device and is shown as requiring verification in
the Codex app; a normal approval cannot generate that proof.

## Validation and history

The server retains the pending choices. A submission identifies one of those
choices; it cannot supply new policy objects, persistence scopes or permissions.
Permission subsets reuse the exact requested entries and preserve filesystem deny
entries. Claude persistent permission suggestions are omitted when the CLI sets
`suppress_always_allow_rule`. Invalid submissions leave the request open for retry.

Requests withdrawn by the CLI, a stopped turn or a changed chat stop accepting
responses. Buttons disable during submission. Audit history records the actor,
request summary, selected decision and time, including separate answer/cancel
actions. Submitted answers, secret values, edited input and denial feedback are
not copied into the audit summary. Timestamps follow the description inline.

Protocol coverage uses installed Codex 0.166.0 and Claude Code 2.1.310 schemas.
Tests use synthetic provider processes and isolated app data; no real inference
or provider history is needed.

## Delegation review

委派自动化是当前服务器的用户级设置，三个开关默认关闭，分别控制委派确认、子 Agent 留言确认和主 Agent 代审，默认范围仅本机。它独立于下述项目原生权限模式，不启用 bypass，也不扩大权限。

代审只接收受信 connector 明确分类、路径仍在所选目录内的原生文件操作。子任务保持等待，主 Agent 通过 `federation.approvals` 读取服务器保留的请求，再用 `federation.review` 提交一次性允许、拒绝或转人工。不能编辑原输入、选择 session 或长期规则、代答用户问题。未知/shell 操作、敏感路径、登录凭据及权限提升保留人工。

人工接管先在服务器把请求切为 human，再显示人工表单；任何已消费、已撤回、跨任务、跨父回合或迟到的 Agent 决策均被拒绝。代审失败、主回合停止或设置关闭时转人工；远端审核长时间不可达也只转人工，不停止任务。审计中的 `user_id` 保留授权账号，`source=policy` / `source=agent` 区分实际自动来源，不伪造用户点击。详见[聊天中的 Agent 委派](agent-delegation.zh-CN.md#用户级自动化设置)。

## Project permission preferences

Choosing a permission mode in Web or Android immediately saves it in Spool as
the project's default for that agent, shared across the project's chats and
users. Opening a new or existing chat uses this choice ahead of that chat's last
used mode. Codex and Claude choices are stored separately. Sending messages does
not overwrite the preference, and no provider configuration files are changed.
Without a saved choice, the existing provider defaults and chat modes apply.
Permission discovery still runs normally: a saved mode that becomes unavailable
remains selected and blocks sending until the user chooses an available mode.

Codex offers **Ask for approval**, **Approve for me**, and **Full access** when
the CLI and administrator policy permit them. The first two use the project
sandbox and `on-request` approval policy; they differ in whether the user or
Codex's automatic reviewer handles approval requests. Full access uses
`danger-full-access` with `never` approval policy and allows file and network
access outside the project under the Codex process's operating-system permissions.
Selecting Full access in the composer requires confirmation. Discovery never
selects it as a fallback default. The choice applies to the next turn, including
resumed chats and native reviews; switching back restores the project sandbox.
When starting or resuming a native thread, Spool checks the returned permissions
before sending a message and reports an error if Full access was not acknowledged.

## Claude Plan Mode automatic review

Claude's native `useAutoModeDuringPlan` setting controls automatic review during
planning, independently of Spool's project permission preference. It defaults to
`true` when the native classifier is available. An effective `false` in user,
local, managed or command-line settings disables it; a `true` from another source
does not override that opt-out. Spool does not rewrite these settings.

Spool runs Claude through `-p`, where real Plan Mode retains its permission
boundaries even if the turn started with `bypassPermissions`. This differs from
bypass-capable interactive terminal sessions. The setting does not authorize
Spool to approve every pending request: user questions, explicit ask rules,
native interaction and classifier handoffs still require their normal decisions.
Spool's own business approvals and planning write restrictions remain separate.

Native automatic review also depends on CLI support and classifier availability.
Enabling the setting does not guarantee that every tool call can proceed without
human review. Spool forwards requests that the native CLI leaves for confirmation;
it does not emulate the classifier or infer approval from the absence of a prompt.

See Claude's [setting reference](https://code.claude.com/docs/en/settings-reference#useautomodeduringplan)
and [Plan Mode permission behavior](https://code.claude.com/docs/en/agent-sdk/permissions#plan-mode-plan).

## 退出原生 Plan Mode 后的宿主能力

Spool 将动态原生规划状态与固定只读任务分开管理。Claude 当前根会话的合法权限状态，以及 Codex 当前 thread 的 `plan`/`default` 状态通知，会同步更新本回合的 MCP 授权。确认真正退出后，新的能力发现和业务调用可在同一回合恢复委派，无需停止再继续；委派本身仍需满足原有登录、项目权限与业务确认。

仅调用或批准 `ExitPlanMode`、助手声称已退出、子会话状态或未知状态，都不会解除限制。`review`/`code-review` 等固定只读任务、消息子任务的独立作用域、插话暂停与已取消回合也不因退出 Plan 而恢复权限。跨越规划状态变化的旧写入或待审批请求必须重新发起，之后退出不会使旧批准重新生效。

这一服务端行为由 Desktop、Web/PWA 和 Android 共用，不改变项目权限偏好或 Claude 的 `useAutoModeDuringPlan` 设置，也不代替原生工具审核。

## Permission discovery failures

Spool checks the selected CLI's permissions in the chat's working directory
before accepting a message. Being able to run Codex interactively does not prove
that its app-server initialization and configuration RPCs succeed in that directory.
`Permission discovery is unavailable` reports a failure of this check; by itself
it does not identify a damaged Spool database.

The Web client shows discovery failures beside the composer, retries transient
failures at most twice, and keeps an explicit Retry button. A failed message keeps
its draft and refreshes the permission catalog; the message itself is never retried
automatically. An unavailable mode still requires choosing an available mode.

On the service host, find `event=permission_discovery_failed` in the Spool log.
`stage=session_directory` identifies a failure reading the chat's working-directory
record; `stage=provider` identifies CLI discovery. The error distinguishes executable
and directory resolution, process startup, initialization, `config/read`, and
`configRequirements/read`. These details stay in the host log. Remote clients
receive the localized message and `permission_discovery_unavailable` error code.

On macOS and other Unix desktops, Spool appends the selected CLI's directory and
existing standard agent installation directories to each agent child's `PATH`.
This allows CLI launchers to find their runtime when the app was opened from
Finder with a minimal environment. Existing `PATH` entries retain precedence;
the parent environment and shell startup files are unchanged. Version-probe
failures retain their native output alongside the exit code, so an exit status
127 can identify the missing launcher dependency in the host log.

For `env: node: No such file or directory`, compare `command -v node` in the
working terminal with the desktop's environment. As a temporary recovery, fully
quit Spool and launch it from that terminal with
`open -a "Spool" --env "PATH=$PATH"`, then retry discovery in the client.
This passes the terminal's PATH to that app launch without changing system settings.
