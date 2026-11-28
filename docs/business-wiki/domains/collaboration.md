# 团队协作与通知

## 业务目标

让成员共同跟踪项目工作、即时沟通，并在需要关注的执行节点收到与其权限相符的提醒。[ref: internal/workspace/management.go:555] [ref: internal/workspace/direct_messages.go:130] [ref: internal/workspace/web_push.go:381]

## 功能能力清单

| 功能名称 | 触发方式 | 适用角色 | 业务目的 | 涉及核心数据 | 关联流程文档 |
| --- | --- | --- | --- | --- | --- |
| 项目共享会话与任务负责人协作 | 管理配置后成员查看或操作 | 项目成员、任务负责人 | 共同阅读、接管或审批工作 [ref: internal/workspace/management.go:555] | 会话、成员、协作者 | [协作与人员消息](../flows/collaboration-messaging.md) |
| 在线成员与资料展示 | 客户端保持连接、上报可见性 | 已登录用户 | 找到可沟通人员并识别参与者 [ref: internal/workspace/server.go:325] [ref: internal/workspace/server.go:434] | 资料、在线状态 | [协作与人员消息](../flows/collaboration-messaging.md) |
| 私信、临时群组及在线群聊 | 用户创建、邀请与发送 | 在线用户；临时群成员 | 进行即时沟通 [ref: internal/workspace/direct_messages.go:130] [ref: internal/workspace/direct_messages.go:234] | 临时群、实时消息 | [协作与人员消息](../flows/collaboration-messaging.md) |
| 完成、失败与待审批提示 | 执行结束或 AI 请求审批 | 会话归属人、负责人、参与者中的获授权人员 | 将注意力引回待处理工作 [ref: internal/workspace/server.go:1189] [ref: internal/workspace/composer_api.go:263] | 执行事件、会话访问权 | [通知分发](../flows/notifications.md) |
| 浏览器推送订阅与撤销 | 用户许可、订阅、退出登录 | 支持推送的浏览器用户 | 接收后台提醒 [ref: internal/workspace/web_push.go:142] [ref: internal/workspace/auth.go:95] | 推送订阅、登录记录 | [通知分发](../flows/notifications.md) |
| 外观、语言、头像与侧栏偏好 | 用户操作 | 已登录用户 | 提供个人化工作环境 [ref: internal/workspace/server.go:332] [ref: internal/workspace/server.go:355] | 用户资料、偏好、导航 | [协作与人员消息](../flows/collaboration-messaging.md) |

## 核心业务规则与限制

- 共享可见与共享控制分开授权；关闭项目范围共享后，任务协作者仍可在项目资格有效时访问其任务会话。分享本机原生会话还需要另外开启本机会话共享并保持发现可见。[ref: internal/workspace/management.go:555] [ref: internal/workspace/preferences.go:118] [ref: internal/workspace/preferences.go:122]
- 私信目标必须是另一位在线用户；每条消息须非空、有效文本且不超过 2000 个字符。在线状态通过有效身份过滤，但实时队列接纳不等于对方已阅读。[ref: internal/workspace/direct_messages.go:123] [ref: internal/workspace/direct_messages.go:104]
- 临时群须有 2–32 位成员，邀请对象需在线且有连接；群名至多 80 个字符。每人最多创建 16 个尚存临时群，主机最多 256 个。[ref: internal/workspace/direct_messages.go:14] [ref: internal/workspace/direct_messages.go:234]
- 人员消息没有服务端历史归档；临时群最后一个成员连接离开后被清理。积压客户端会被断开，而不是让系统继续接受无界消息。[ref: internal/workspace/direct_messages.go:50] [ref: internal/workspace/direct_messages.go:75] [ref: internal/workspace/direct_messages.go:93]
- 会话通知不是向所有能看共享会话的人广播：推送候选通常为归属人、协作者与本回合参与者，并再校验当前访问权；审批提醒还要求控制权。[ref: internal/workspace/web_push.go:343] [ref: internal/workspace/web_push.go:381]
- 通知保留和投递有容量、期限与失效检查；不能替代持久待办或已读审计。具体机制见通知流程。[ref: internal/workspace/desktop_notifications.go:34] [ref: internal/workspace/web_push.go:275]

## 三端口径

三端共享人员消息和会话事件的业务来源；Desktop 系统通知、Web Push、Android 原生会话提示的到达条件不同。Android 手机共享的持续通知用于让用户随时停止设备共享，不能等同于 AI 任务后台推送。[ref: internal/workspace/desktop_notifications.go:14] [ref: web/src/web-push.ts:14] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeSessionNotifications.java:9] [ref: android/app/src/main/java/com/cloudgeek/spool/android/AdbShareService.java:28]
