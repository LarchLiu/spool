# 工作通知订阅、权限过滤与分发

## 流程概述

会话完成、失败、待审批或人员消息投递后，系统向符合资格的客户端发布提醒，并在用户已订阅且浏览器支持时尝试后台推送。提醒用于引导回工作区，业务结果仍以当前会话和授权查询为准。[ref: internal/workspace/server.go:1191] [ref: internal/workspace/composer_api.go:263] [ref: internal/workspace/web_push.go:258]

```mermaid
flowchart TD
    event["产生执行事件或已投递人员消息"] --> local["发布工作区事件与 Desktop 通知候选"]
    event --> subscribed{"存在浏览器推送订阅？"}
    subscribed -->|"否"| finishNode["结束后台推送处理"]
    subscribed -->|"是"| queue{"有可用队列容量？"}
    queue -->|"否"| drop["记录队列满，本条后台推送丢弃"]
    queue -->|"是"| current{"未超龄且事件仍有效？"}
    current -->|"否"| finishNode
    current -->|"是"| recipient["选择收件人并核对当前身份与业务权限"]
    recipient --> suppress{"当前已查看或其他已连接提示应抑制推送？"}
    suppress -->|"是"| finishNode
    suppress -->|"否"| send["调用订阅推送服务，等待本次结果"]
    send --> result{"推送服务返回什么？"}
    result -->|"成功"| accepted["已提交推送服务，等待设备展示"]
    result -->|"订阅已失效"| remove["清除对应失效订阅"]
    result -->|"网络或其他错误"| log["记录投递失败"]
```

## 关键节点

1. 完成、失败和待审批分别发布事件；人员消息推送使用实时投递已形成的收件人集合。Desktop 和已连接工作区先接收同一业务事件来源。[ref: internal/workspace/server.go:1191] [ref: internal/workspace/direct_messages.go:153] [ref: internal/workspace/web_push.go:265]
2. 浏览器用户需具备推送支持并明确授权，订阅绑定有效登录；显式退出会删除该登录下的订阅，自然过期则暂停其投递资格。[ref: web/src/web-push.ts:14] [ref: web/src/web-push.ts:115] [ref: internal/workspace/auth.go:95] [ref: internal/workspace/web_push.go:331]
3. 推送队列容量 128，满时记录并丢弃；入队超过五分钟不再投递。审批如果已经处理或失效，也不继续发送陈旧提醒。[ref: internal/workspace/web_push.go:275] [ref: internal/workspace/web_push.go:294] [ref: internal/workspace/web_push.go:317]
4. 会话候选收件人为归属人、协作者或本回合参与者，再核对当前会话访问权；审批还要求控制权。人员消息也再次检查接收关系，不能通知被移除的群成员。[ref: internal/workspace/web_push.go:343] [ref: internal/workspace/web_push.go:381]
5. 对当前已查看或已连接提示执行抑制后，再复核订阅与账号状态；每次投递最多等待十秒，通知在推送服务的有效期为 300 秒。返回订阅不存在或已失效时删除精确匹配订阅。[ref: internal/workspace/web_push.go:472] [ref: internal/workspace/web_push.go:510]
6. 会话事件另有最多 128 条、五分钟的内存保留，用于短时断线后恢复提示，并按登录和具体事件记录已读；它不提供持久跨重启的通知收件箱。[ref: internal/workspace/desktop_notifications.go:34] [ref: internal/workspace/desktop_notifications.go:91] [ref: internal/workspace/desktop_notifications.go:117]

## 异常、逆向与兜底

在已检查的推送投递链路中未发现持久自动重试或必达回执，服务商接纳也不等于用户已看到。无推送权限、浏览器不支持、队列满或网络失败时，用户应回到工作区查询结果。Android 的原生会话标识与手机共享持续通知不能据此推断具备等价 Web Push 离线投递能力。[ref: internal/workspace/web_push.go:367] [ref: internal/workspace/web_push.go:512] [ref: web/src/web-push.ts:115] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeSessionNotifications.java:9]
