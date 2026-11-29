# 身份与授权

## 业务目标

确保每次项目访问、AI 操作、文件上传和设备使用都对应当前有效的身份与独立授权。[ref: internal/workspace/server.go:287] [ref: internal/workspace/management.go:547]

## 功能能力清单

| 功能名称 | 触发方式 | 适用角色 | 业务目的 | 涉及核心数据 | 关联流程文档 |
| --- | --- | --- | --- | --- | --- |
| 账号创建、修改、禁用与移除 | 主机管理页面或管理命令 | 主机管理者 | 分配身份并终止访问；保留历史归属 [ref: internal/workspace/management.go:224] | 账号、登录凭据、历史归属 | [登录与撤销](../flows/login-and-revocation.md) |
| 登录与退出 | 用户操作 | 启用的本地账号 | 建立或撤销设备上的登录资格 [ref: internal/workspace/server.go:258] | 账号、登录记录、推送订阅 | [登录与撤销](../flows/login-and-revocation.md) |
| 项目成员与会话权限配置 | 主机管理操作 | 主机管理者 | 分开配置自己的会话、共享会话与文件上传 [ref: internal/workspace/management.go:447] | 项目、成员、授权 | [项目授权](../flows/project-access.md) |
| 持续检查会话操作资格 | 每次读取或操作会话 | 项目成员、任务负责人 | 防止失效权限继续发送、停止或审批 [ref: internal/workspace/server.go:684] [ref: internal/workspace/server.go:756] | 项目、会话、协作者 | [发送与控制](../flows/chat-turn.md)、[审批](../flows/approval-and-questions.md) |
| 联邦身份进入本机 | 来源服务器凭据兑换 | 联邦访问者 | 在目标主机获得受限的本地映射身份 [ref: internal/workspace/federation.go:297] | 来源身份、映射账号、登录记录 | [信任与登录](../flows/federation-trust-login.md) |

## 核心业务规则与限制

- 新本地账号必须设置密码，密码长度为 12–72 字节；用户名至多 64 字节，昵称至多 100 字节。这里是字节数，不能直接承诺相同数量的中文字符。[ref: internal/workspace/management.go:240]
- 登录按来源地址限流：每个十分钟窗口至多接纳 20 次登录尝试，成功尝试也计入；不是“连续失败 20 次锁账号”。本地登录有效期为七天。[ref: internal/workspace/auth.go:188] [ref: internal/workspace/federation_store.go:79]
- 修改现有本地账号会撤销该账号原有登录和推送订阅，即使没有更改密码。禁用、从管理列表移除与删除历史不是同一动作；已移除账号不可恢复。[ref: internal/workspace/management.go:224] [ref: internal/workspace/management.go:284] [ref: internal/workspace/management.go:329]
- 项目访问须同时满足账号启用、项目未归档、仍为项目成员。拥有会话地址不构成访问许可。[ref: internal/workspace/management.go:547] [ref: internal/workspace/server.go:684]
- 自己的普通会话由个人创建权限控制；共享会话控制权限与其分开。自动化负责人可通过协作者资格控制任务会话，但仍须满足项目访问条件。[ref: internal/workspace/preferences.go:122] [ref: internal/workspace/management.go:572]
- 文件上传是单独许可，默认未开启；远程桌面与手机共享也有账号级独立开关。[ref: internal/workspace/management.go:467] [ref: internal/workspace/management.go:590] [ref: internal/workspace/management.go:295]
- Wiki 阅读、历史与源码入口每次核对当前项目资格；只读成员也可读取，无须具备会话控制权。窗口绑定的账号若与当前登录不符，拒绝读取；源码还沿用项目文件保护规则。新增阅读入口没有开放额外写入许可。[ref: internal/workspace/project_plugins.go:26] [ref: internal/workspace/project_plugins.go:35] [ref: internal/workspace/project_plugins.go:41]
- 远程浏览器访问要求加密连接，或由明确受信的加密代理转入；声明公开地址本身不建立信任。修改请求还须通过来源与会话校验。[ref: internal/workspace/web_security.go:130] [ref: internal/workspace/auth.go:142]

## 三端口径

Desktop 的本机管理页面负责配置；Web/PWA 和 Android 的工作区共同接受服务端授权判断。Android 的服务器设置用于连接管理，不应被描述为完整的主机人员管理入口。[ref: cmd/desktop/settings_web.go:694] [ref: internal/workspace/server.go:756] [ref: android/README.md:98]
