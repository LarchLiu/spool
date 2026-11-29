# 远程桌面连接与撤销

## 流程概述

主机管理者安装、启用桌面助手并授予用户许可；用户显式连接后获得只属于当前用户及本次登录的桌面访问资格，可使用桌面交互及开放的音视频、文件能力。[ref: internal/workspace/remote_desktop.go:275] [ref: internal/workspace/remote_desktop.go:31] [ref: internal/workspace/remote_desktop.go:128]

```mermaid
flowchart TD
    start["用户点击连接远程桌面"] --> available{"主机助手可用且用户获许可？"}
    available -->|"否"| unavailable["提示不可用或无权限"]
    available -->|"是"| grant["建立绑定用户与本次登录的连接许可"]
    grant --> request["页面与连接携带许可访问桌面"]
    request --> valid{"来源、许可和当前身份有效？"}
    valid -->|"否"| unavailable
    valid -->|"是"| acquire["按需取得桌面助手并转送许可功能"]
    acquire --> watch["持续监测退出、授权变化与助手停止"]
    watch --> finishNode{"用户断开、管理员踢出或权限失效？"}
    finishNode -->|"否"| watch
    finishNode -->|"是"| close["取消对应许可并关闭连接"]
    close --> reconnect["需要新的显式连接操作才能恢复已撤销许可"]
```

## 关键节点

1. 账号拥有桌面许可且主机助手可用才允许连接；服务关闭过程中拒绝新连接。连接资格由明确用户操作建立，不能由自动重试自行创建。[ref: internal/workspace/remote_desktop.go:25] [ref: internal/workspace/remote_desktop.go:29]
2. 许可绑定用户及当前登录。创建新许可时会清理超过十分钟无活动且没有连接的旧许可；这不是严格定时的会话超时策略。[ref: internal/workspace/remote_desktop.go:47] [ref: internal/workspace/remote_desktop.go:70]
3. 桌面请求限定在明确开放的页面、音视频、连接、状态及文件入口；涉及实际桌面访问的请求须有有效许可，并检查来源。[ref: internal/workspace/remote_desktop.go:117]
4. 按需取得桌面助手，失败返回暂不可用；连接过程中订阅授权变化并每五秒复核身份、用户许可及助手可用性，发现失效即取消。[ref: internal/workspace/remote_desktop.go:174] [ref: internal/workspace/remote_desktop.go:199]
5. 主动断开移除对应连接许可，管理者也可断开某位用户的许可；旧连接的自动重试不能重新获得被撤销许可。[ref: internal/workspace/remote_desktop.go:29] [ref: internal/workspace/remote_desktop.go:81] [ref: internal/workspace/remote_desktop.go:319]

## 异常、逆向与兜底

安装或助手启动失败需要管理者修复；账号失效需重新登录，已撤销桌面许可需再次显式连接。断开桌面不会回滚用户已在主机完成的操作；远程桌面文件传输也不适用聊天附件的容量与项目上传许可。[ref: internal/workspace/remote_desktop.go:180] [ref: internal/workspace/remote_desktop.go:128] [ref: internal/workspace/attachments.go:26] [ref: internal/workspace/management.go:590]
