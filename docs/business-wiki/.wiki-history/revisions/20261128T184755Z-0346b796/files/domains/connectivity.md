# 跨设备与跨服务器访问

## 业务目标

让用户从合适的网络入口接入工作主机，并在明确的服务器信任和项目授权内使用其他主机的工作能力。[ref: internal/workspace/ingress.go:19] [ref: internal/workspace/federation_trust.go:550]

## 功能能力清单

| 功能名称 | 触发方式 | 适用角色 | 业务目的 | 涉及核心数据 | 关联流程文档 |
| --- | --- | --- | --- | --- | --- |
| 本机、公开加密地址与专用网络访问 | 主机配置、用户连接 | 主机管理者、成员 | 从不同网络进入同一工作区 [ref: internal/workspace/ingress.go:35] [ref: internal/workspace/tailnet.go:25] | 主机配置、连接、登录 | [登录](../flows/login-and-revocation.md) |
| 多服务器连接与切换 | Desktop/Android 用户操作 | 使用多台主机的成员 | 在各主机独立身份和工作区间切换 [ref: README.md:20] [ref: android/README.md:114] | 服务器连接资料、登录 | [信任与登录](../flows/federation-trust-login.md) |
| 中继注册、邀请、设备审批与撤销 | 主机管理者和设备用户共同操作 | 主机管理者、设备用户 | 让已核对身份的设备安全接入 [ref: internal/workspace/relay.go:243] [ref: internal/workspace/relay.go:491] | 主机身份、注册、邀请、设备 | [中继配对](../flows/relay-pairing.md) |
| 可选中继 Web/PWA 发布 | 主机管理配置 | 浏览器用户 | 提供浏览器访问地址，仍使用账号登录 [ref: internal/workspace/relay.go:105] [ref: internal/workspace/server.go:183] | 发布状态、登录 | [中继配对](../flows/relay-pairing.md) |
| 服务器信任申请、批准、撤销与授权范围设置 | 两侧主机管理者操作 | 主机管理者 | 决定身份互认方向、允许用户与目标项目 [ref: internal/workspace/federation_trust.go:155] [ref: internal/workspace/federation_trust.go:550] | 信任申请、方向授权、项目策略 | [信任与登录](../flows/federation-trust-login.md) |
| 跨服务器登录与持续复核 | 用户切换、后台定时 | 联邦访问者 | 以来源身份进入目标端受限工作区 [ref: internal/workspace/federation.go:273] [ref: internal/workspace/federation_lifecycle.go:72] | 一次性凭据、映射账号、登录记录 | [信任与登录](../flows/federation-trust-login.md) |
| 远端 AI 任务发现、委派、查询、人工审批与取消 | 用户远程调用面板或当前 AI 的受限工具 | 本地身份的会话操作者 | 在目标主机执行任务并取回指定结果 [ref: internal/workspace/federation_agents.go:154] [ref: internal/workspace/agent_mcp.go:131] | 来源会话、远端任务、目标会话 | [远端 AI 委派](../flows/remote-agent-delegation.md) |

## 核心业务规则与限制

- 接入层、设备准入、账号登录、项目授权分别检查。设备配对批准只建立设备接入资格，之后仍需普通 Spool 账号登录。[ref: relay/devices.go:346] [ref: internal/workspace/server.go:287] [ref: internal/workspace/management.go:547]
- 中继邀请有效五分钟，同一邀请只容纳一个设备请求；重新邀请会替换尚未完成的邀请。已配对设备最多 256 个；等待中的邀请与审批请求不跨服务重启保存。[ref: relay/devices.go:21] [ref: relay/devices.go:55] [ref: relay/devices.go:161] [ref: relay/devices.go:201] [ref: relay/devices.go:442]
- 中继设备身份核对和应用账号授权互不替代；设备撤销会清除持久许可并关闭该设备连接，保存失败则恢复原许可。[ref: relay/devices.go:223]
- 服务器信任是有方向的：允许把本端用户送往对端，与接受对端用户进入本端，分别管理。申请消息有效七天，但已建立的授权不会因为申请到期而自动失效。[ref: internal/workspace/federation_trust.go:19] [ref: internal/workspace/federation_trust.go:155] [ref: internal/workspace/federation_trust.go:192] [ref: internal/workspace/federation_trust.go:749]
- 跨服务器兑换凭据有效一分钟；持续登录正常每十分钟复核，网络错误后一分钟重试，距最后成功复核超过 24 小时不能继续认证。该窗口不是凭据有效期，也不是无条件的离线访问保证。[ref: internal/workspace/federation_store.go:75] [ref: internal/workspace/auth.go:52] [ref: internal/workspace/federation_lifecycle.go:102]
- 远端任务每次操作重新兑换来源资格；新建、继续和重试委派均要求目标项目允许创建会话。相同请求标识和相同输入复用既有任务；标识相同而输入不同会拒绝。[ref: internal/workspace/federation_agents.go:133] [ref: internal/workspace/federation_agents.go:227] [ref: internal/workspace/federation_agents.go:239]
- 远端只接收显式提供的上下文，额外上下文至多 64 KiB；工具自动委派采用目标项目默认权限，不能由 AI 自选放宽模式，也不能代替人批准远端请求。联邦访问者不得再转委派。[ref: internal/workspace/federation_agents.go:203] [ref: internal/workspace/agent_mcp.go:136] [ref: internal/workspace/agent_mcp.go:295] [ref: internal/workspace/federation_agents.go:639]

## 三端口径

Desktop 与 Android 支持多服务器资料和中继设备配对；Web/PWA 按当前访问地址进入，另有联邦目标入口。三端有远端业务入口，Android 使用独立原生远端面板；信任管理仍属主机管理职责。[ref: README.md:20] [ref: internal/workspace/server.go:296] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeRemoteAgents.java:1] [ref: cmd/desktop/settings_web.go:297]
