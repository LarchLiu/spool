# 会话协作、私信与临时群聊

## 流程概述

成员通过共享会话协作处理项目，或向在线人员、临时群发送即时消息。这两类交流的留痕方式不同：AI 会话关联原生工作历史，人员消息中心只维护实时队列与临时群关系。[ref: internal/workspace/management.go:555] [ref: internal/workspace/direct_messages.go:50]

```mermaid
flowchart TD
    start["用户进入协作工作区"] --> kind{"协作方式是什么？"}
    kind -->|"项目会话"| project{"项目资格及会话可见性有效？"}
    project -->|"否"| refuse["拒绝访问"]
    project -->|"是"| read["展示会话与参与者"]
    read --> control{"是否有会话控制权？"}
    control -->|"否"| readonly["只读跟踪工作"]
    control -->|"是"| operate["允许发消息、停止和人工审批"]
    kind -->|"人员消息"| valid{"文字、请求标识与目标有效？"}
    valid -->|"否"| invalid["反馈发送失败"]
    valid -->|"是"| target{"私信目标在线或属于可发言群？"}
    target -->|"否"| invalid
    target -->|"是"| deliver["加入接收方当前实时队列"]
    deliver --> accepted{"队列接纳成功？"}
    accepted -->|"否"| offline["断开积压连接或反馈离线"]
    accepted -->|"是"| notice["回报发送结果，按条件触发提醒"]
```

## 关键节点

1. 共享会话先校验项目成员资格，再按会话归属、共享开关或任务负责人关系决定可见性；操作时再校验控制权。共同看会话不等于每个人都能批准请求。[ref: internal/workspace/management.go:555] [ref: internal/workspace/server.go:754]
2. 工作区连接维持在线成员和资料；发私信时重新确认目标仍在线。消息要求非空、有效文本且不超过 2000 个字符，不能私信自己。[ref: internal/workspace/server.go:325] [ref: internal/workspace/server.go:434] [ref: internal/workspace/direct_messages.go:123]
3. 建立临时群或邀请时，要求邀请对象在线且已连接；成员总数 2–32，名称至多 80 字符，同时检查每位创建者和主机的群数量上限。[ref: internal/workspace/direct_messages.go:234]
4. 私信进入接收方当前连接的队列后才算接纳；同一发送者的其他连接可同步本次已接纳消息。临时群消息检查发送者成员资格，在线群聊则发给当前其他连接。[ref: internal/workspace/direct_messages.go:104] [ref: internal/workspace/direct_messages.go:174]
5. 只有实时投递形成的收件人集合才用于后续人员消息推送。服务端没有供离线用户补领的消息历史；群中最后一个成员连接离开会清理临时群。[ref: internal/workspace/direct_messages.go:153] [ref: internal/workspace/direct_messages.go:75]

## 异常、逆向与兜底

人员离线、成员不合格、消息非法会反馈具体失败。接收方积压时系统会断开其连接；当前机制没有服务端持久重投队列或对方已读保证。业务若需要审批意见留痕、公告必达或离线消息，应另行规划持久记录和回执，不能依赖临时聊天。[ref: internal/workspace/direct_messages.go:93] [ref: internal/workspace/direct_messages.go:130] [ref: internal/workspace/direct_messages.go:50]
