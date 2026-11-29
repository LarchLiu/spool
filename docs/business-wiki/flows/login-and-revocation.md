# 登录、退出与账号撤销

## 流程概述

用户在客户端输入本地账号密码，获得当前设备的登录资格；主机管理者可通过修改或禁用账号撤销既有登录。来源服务器身份使用另外的[联邦登录流程](federation-trust-login.md)。[ref: internal/workspace/server.go:258] [ref: internal/workspace/management.go:284]

## 端到端流程

```mermaid
flowchart TD
    start["用户提交账号密码"] --> origin{"请求来源与连接方式合格？"}
    origin -->|"否"| refused["拒绝请求"]
    origin -->|"是"| rate{"来源地址仍在尝试限额内？"}
    rate -->|"否"| limited["提示稍后重试"]
    rate -->|"是"| account{"账号启用且密码正确？"}
    account -->|"否"| invalid["返回统一的登录失败提示"]
    account -->|"是"| saved["保存有期限的登录资格"]
    saved --> workspace["返回用户资料并进入工作区"]
    workspace --> action{"发生退出或账号变更？"}
    action -->|"退出"| logout["删除本次登录与绑定推送"]
    action -->|"账号变更"| revoke["撤销该本地账号既有登录与推送"]
    logout --> finishNode["后续请求须重新认证"]
    revoke --> finishNode
```

## 关键节点

1. 先检查连接与来源，再按来源地址记录登录尝试。每十分钟最多接纳 20 次尝试，不按用户名计算连续失败次数。[ref: internal/workspace/server.go:198] [ref: internal/workspace/server.go:258] [ref: internal/workspace/auth.go:188]
2. 校验本地账号密码和启用状态；来自其他服务器的映射账号不能使用本地密码登录。不存在的账号、错误密码与禁用账号对外使用相同失败提示。[ref: internal/workspace/auth.go:57]
3. 保存登录资格后返回用户资料、偏好与可用服务器目标。本地登录期限为七天；写入未成功则不会提交完整登录事务。[ref: internal/workspace/auth.go:69] [ref: internal/workspace/federation_store.go:79] [ref: internal/workspace/server.go:486]
4. 后续修改业务数据须同时通过登录、来源和会话校验；具体项目权限另行判断，登录本身不授予所有项目访问权。[ref: internal/workspace/server.go:287] [ref: internal/workspace/auth.go:142] [ref: internal/workspace/management.go:547]
5. 用户退出清除本次登录绑定的推送。管理者修改现有本地账号时会撤销该账号全部既有登录和推送；禁用账号保留历史归属，管理列表移除是进一步动作。[ref: internal/workspace/auth.go:89] [ref: internal/workspace/management.go:284] [ref: internal/workspace/management.go:329]

## 异常、逆向与兜底

失败登录不会建立工作区身份；超限需等待来源窗口释放。退出影响当前登录，账号修改的撤销范围更大，管理人员应预告由此造成的重新登录。登录写入失败由事务撤销；修改账号不会回滚已经由 AI 完成的项目文件变更。[ref: internal/workspace/auth.go:66] [ref: internal/workspace/auth.go:71] [ref: internal/workspace/management.go:262]
