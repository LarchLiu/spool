# 通过 MCP 远程管理主机

本地成员的管理员角色现在可以从 Desktop、Web/PWA 或 Android 的项目聊天中管理**该聊天所在服务器**。普通成员、联邦映射账号和委派子 Agent 没有这组能力。客户端只显示和提交既有聊天审批，权限始终由服务端核对。

先通过 `search` 查找 `admin.settings` 能力并读取 Schema，再在 `execute` 中调用。所有写操作均要求当前回合的发起管理员在聊天内确认；其他共享会话操作者不能代为确认。计划模式只有读取能力。允许 Agent 使用 MCP 并不代替主机管理审批。

## 能力范围

| 范围 | 读取 | 操作 |
| --- | --- | --- |
| 主机 Desktop 外观和版本 | `admin.settings.get` | `admin.settings.update`：主题、界面语言；`version` 返回当前安装版本，无需联网检查 |
| 主机 Desktop 开机自启 | `admin.settings.startup.get` | `admin.settings.startup.set`：控制主机用户登录后启动 Desktop；使用 `startup.get` 返回的专用 `revision` |
| 主机语音设置 | `admin.settings.asr.status` | `asr.install` 首次安装或重装、`asr.set` 启停、`asr.uninstall` 卸载、`asr.install_dialogue` 安装/更新说话人分离资源、`asr.request_repair` 修复既有会议转写；以上均加 `admin.settings.` 前缀 |
| 代理、网络和运行参数 | `admin.settings.get` | `admin.settings.update`：代理开关、系统/自定义代理、绕过列表、主机名称、自启动、Agent 空闲释放时间、历史缓存上限 |
| HTTP/Web 入口 | `admin.settings.get`、`admin.settings.status` | 保存监听地址、端口、公网 URL、可信代理；`admin.settings.web.detect_proxy` 验证公网 HTTPS 转发 |
| Tailscale | `admin.settings.get`、`admin.settings.status` | 保存开关、节点名称和 HTTPS 端口；`admin.settings.tailscale.login` 返回登录链接；`admin.settings.tailscale.enroll` 使用私密输入的 Auth Key 注册 |
| Relay | `admin.settings.get`、`admin.settings.status` | 保存地址、开关、LAN 端口及 Web 入口；`admin.settings.relay.register`、`admin.settings.relay.unregister` 注册/注销；`admin.settings.relay.egress` 单独授予或撤销已选 Relay 源的出站访问 |
| Relay 设备配对 | `admin.settings.relay.devices.list`、`admin.settings.relay.pairing.get` | `admin.settings.relay.pairing.create/cancel` 创建/取消邀请；`admin.settings.relay.devices.decide/revoke` 按设备指纹批准、拒绝或撤销 |
| 应用/取消网络变更 | `admin.settings.status` | `admin.settings.service.apply`、`admin.settings.service.cancel`，目标为 `web`、`tsnet` 或 `relay` |
| 远程桌面 | `admin.settings.status` | `admin.settings.remote_desktop.install` 调用现有主机 helper 安装器，不接受客户端指定可执行文件；`admin.settings.remote_desktop.set` 启停；`admin.settings.remote_desktop.disconnect` 断开指定成员的连接 |
| ADB | `admin.settings.adb.status` | `admin.settings.adb.set` 启停主机桥接，关闭时分离全部共享设备 |
| 自动更新 | `admin.settings.updates.get` | `admin.settings.updates.preferences` 设置自动检查、检查周期、空闲时自动安装与重启 |
| 检查与执行升级 | `admin.settings.updates.get` | `admin.settings.updates.check`、`admin.settings.updates.install`、`admin.settings.updates.restart` |
| 主机 Desktop 通知 | `admin.settings.notifications.get` | `admin.settings.notifications.set` 开关和 `admin.settings.notifications.test` 测试 |
| MCP 资源库 | `admin.settings.library.mcp.list/read` | `admin.settings.library.mcp.create/update/delete`：管理当前服务器的 HTTP/stdio MCP，使用资源自身 revision，成功时同步返回 `succeeded` |
| 操作结果 | `admin.settings.operations.get`、`admin.settings.operations.list` | 按 ID 查询，或恢复该管理员最近 10 次操作 |

远程桌面和 ADB 的成员许可仍独立配置，开启主机功能不会自动授予任何成员访问权。通知能力修改的是服务器所在 Desktop 的系统通知偏好，不修改手机或浏览器的 OS 通知权限。主题和语言修改主机 Desktop 的外观，不修改 Web/PWA 或 Android 的个人偏好。所有原有和新增管理能力都在 `admin.settings.*` 下，旧的 `settings.*`、顶层 `asr.*` 和临时 `admin.settings_get` 等命名不再暴露；本机 Desktop 的 MCP 调用也要求管理员身份和聊天确认。

无界面的 Spool Server 可以执行代理、网络入口、设备、语音资源和策略管理。Desktop 外观、开机自启、检查/安装应用升级及原生通知依赖 Desktop 宿主；开发构建、只读安装或没有对应宿主时返回不可用，不会改用未签名下载或 shell 命令。

## 保存、确认与应用

1. 调用 `admin.settings.get`，取得脱敏配置、主机 `desktop` 外观和 `revision`（同时涵盖服务设置和主机外观）。
2. 为写操作指定稳定、唯一的 `request_id`。`admin.settings.update` 仅传实际需要修改的 `patch` 字段；需要版本校验的操作还须传刚读取的 `revision`。
3. 管理员在聊天中检查操作、主机和变更前后的值，再确认。
4. 工具返回持久化操作 ID。通过 `admin.settings.operations.get` 查询到 `succeeded` 或 `failed` 后再判断保存是否成功。
5. 代理、运行参数和设备开关即时生效；HTTP、Tailscale、Relay 的入口参数先保存为待应用。再次读取 revision，再对指定入口调用 `admin.settings.service.apply`。

应用入口可能断开正在使用它的客户端，但不会重建共享 App 或停止正在运行的任务。重新连接后，可按操作 ID 查询，或用 `admin.settings.operations.list` 恢复最近操作。应用失败沿用现有入口回退机制；取消只还原所选入口，不清除其他设置。

审批期间或实际应用前配置发生变化时，操作拒绝覆盖新值。主题、语言和服务配置在同一事务中保存，不会在审批过期后部分落盘。相同 `request_id` 和相同参数返回原操作；重试不重复执行。一个 ID 不能用于不同参数。主机同一时间只运行一项后台管理操作，忙时应先查看现有操作再重试；MCP 资源库操作采用单独的同步事务，不进入后台队列。进程重启后，未结束的操作标为 `interrupted`，不会自动重放。

语音设置区分首次安装、资源修复、可选说话人分离资源安装、卸载和启停。`admin.settings.asr.install` 沿用官方安装器并要求会议转写组件；安装完成后通过 `asr.set` 启用，关闭开关保留资源，卸载则同时关闭。`asr.request_repair` 仅在已有安装且会议转写资源缺失或损坏时使用；它不会重新安装独立的说话人分离资源。安装审批说明替换范围，后台下载受服务生命周期、登录到期和管理员撤权取消。通过 `admin.settings.asr.status` 看进度，通过操作 ID 看最终结果。

## MCP 资源库管理

`admin.settings.library.mcp.list/read/create/update/delete` 支持当前服务器的 MCP 条目，
不开放 Skill 导入。可从 Desktop、Web/PWA、Android 的管理员对话调用，不新增普通 HTTP
管理接口，也不要求停止正在运行的服务。详细参数与示例见[资源库指南](library.zh-CN.md#在对话中管理-mcp-服务)。

更新和删除先读取目标条目的 `revision`，不要使用主机设置 revision；创建只需要稳定的
`request_id` 和新条目配置。写入始终由发起管理员确认，最终事务重新核对身份、条目版本、
传输字段及项目引用。修改与脱敏成功 operation 一起提交，成功时同步返回 `succeeded`，
不是后台任务的 `accepted`；失败直接报错并回滚。断线后仍可用已有操作查询恢复成功结果。

使用 `private_credentials` 请求 Token、自定义请求头或环境变量的私密输入；同键不可同时
提供普通凭据 patch 和私密输入。查询和操作结果不回显秘密。仅发起管理员可见的审批展示
HTTP 服务 origin（不含路径/query），或 stdio 的完整命令、参数及修改前配置，但不展示环境
变量或请求头凭据值；可执行详情不进入共享审计。私密环境输入保留换行并支持显式空值，
Bearer Token 必须非空白；非法答案保留原表单供修正。私密答案 JSON 总量最多 1 MiB，只有
对应的活跃审批使用匹配的有界请求解码预算。查询按编码字节分页，成功 operation 在提交前
校验传输预算；资源锁等待可取消，原登录有效期覆盖至提交。保存配置不连接服务或执行命令、
不自动绑定项目或选入对话；后续使用仍遵循资源库的下一安全轮次语义。

## Desktop 开机自启

`admin.settings.startup.get` 返回 `supported`、系统实际的 `enabled`、`scope: "host_desktop"` 和启动项专用 `revision`。它控制当前主机用户登录系统后启动 Desktop，不是服务配置中的 `auto_start`（应用启动时开启 Spool 服务），也不改变浏览器或手机的启动行为。无 Desktop 原生回调时返回 `supported: false`，不能执行开关写入。

修改先读取 `startup.get`，再调用 `startup.set`，必须提供其返回的 `revision`、稳定的 `request_id` 和明确的 `enabled: true` 或 `enabled: false`；不能使用 `admin.settings.get` 的 revision。审批展示主机、当前值和目标值，管理员确认后返回 operation ID；只有 `succeeded` 且实际状态读回匹配才表示修改完成。重复相同请求不会重复注册或移除系统启动项。

Desktop 或系统设置在审批期间手动切换启动项、主机配置变化或原生宿主被替换，都会使旧 revision 失效；重新读取并用新的 `request_id` 请求。

最终执行在 UI 回调中核对管理员权限和配置，并保持本进程的配置、授权写入及宿主替换保护直到系统修改结束。配置锁或数据库连接繁忙时快速拒绝，不让 UI 长时间等待；查询操作失败状态后重新读取，再用新的 `request_id` 重试。

系统注册失败、需要系统批准或未使用打包 Desktop 时，操作失败并提供固定检查指引，不回显可能含本地路径的原生错误。macOS、Windows 和 Linux 沿用 MyGo 的本机登录启动机制，不新增隐藏窗口启动行为；系统接口没有跨外部工具的事务保证。

## 凭据与权限撤销

配置查询和审批预览不会返回代理密码、Tailscale Auth Key 或 Relay 注册令牌。代理用户名/密码通过 `admin.settings.update` 的 `proxy_credentials: true` 请求私密输入；Auth Key 使用审批表单。Relay 注册在未传令牌时也提供私密输入框；若用户已经在指令中明确提供令牌，可传 `registration_token`，主机审批、审计与操作结果均不回显它。审批表单适合避免令牌进入聊天或 Agent 工具调用记录；审批答案不写入会话审计或持久化操作结果。

每次发现、调用、审批后及实际执行前均核对有效管理员登录；角色撤销、账号禁用和退出登录会使后续操作失效。慢速网络操作也会监听身份撤销并取消。批准后已完成的外部操作不会因之后的撤权而回滚。

## 升级的排队语义

先调用 `admin.settings.updates.check`，再通过 `admin.settings.updates.get` 取得已校验的可用版本。`admin.settings.updates.install` 必须指定该 `version`；可用 `restart: true` 请求安装后在空闲时重启，也可以安装完成后调用 `admin.settings.updates.restart`。原有自动更新策略仍有效。

安装和重启均等待全部聊天及其清理工作结束。因此发起请求的 Agent 收到排队成功后应结束本回合，不能留在该回合中一直等待安装完成。排队成功表示调度已接受，通过 `admin.settings.updates.get` 的 `RequestedVersion`、`Installing`、`Installed` 和错误状态跟踪实际升级。安装及重启前再次检查请求管理员的登录与角色；在等待期间撤权或退出会阻止请求。队列不跨进程重放。下载、版本校验、签名验证和空闲锁沿用现有官方更新器。

## 中继公网访问和设备配对

用户可以要求“设置中继地址并注册、启用中继连接，再开启中继公网访问并返回地址”。Agent 按顺序保存 `relay_url`、注册、保存 `relay_enabled: true` 和 `relay_web_enabled: true`、应用 `relay` 入口；每项写操作都由发起管理员确认。等待 `admin.settings.status` 的 `relay.state` 为 `connected` 且 `relay.web_url` 非空后，返回该真实地址，不能按输入地址猜测。Relay 服务端也必须配置并支持公网 Web 入口。

设备配对先批准 `relay.pairing.create`，从操作结果取得 `invitation_id`，再用 `relay.pairing.get` 获取五分钟内有效、单设备使用的配对码。码仅由创建邀请的管理员读取，临时留在内存，不写入操作历史。手机提交后用 `relay.devices.list` 查看待审批请求，管理员核对手机上的指纹，再通过 `relay.devices.decide` 对相同 `pairing_request_id` 和 `device_id` 作决定。设备名称只是提示，不代替指纹核对；配对也不代替 Spool 账号登录。邀请取消或作出决定后不再返回配对码。`relay.devices.revoke` 会断开设备并轮换接入凭据，其他设备沿用既有凭据同步机制。以上能力都在 `admin.settings.` 下。

Web、Tailscale 和 Relay 的保存与应用分开；`admin.settings.get` 是已保存值，`admin.settings.status` 是运行状态与待应用列表。ADB 立即生效，`admin.settings.adb.status` 区分 `disabled`、`adb_missing`、`service_stopped`、`ready` 和 `devices_attached`，并返回共享设备的成员、USB/无线传输类型和主机本地 serial；关闭桥接会分离所有共享设备。手机授权与每成员许可仍各自有效。Voxl 安装、升级和开关沿用现有主机安装器及权限要求；macOS 的屏幕录制和辅助功能许可仍由系统设置确认。
