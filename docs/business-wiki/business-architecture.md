# 业务整体架构分析

## 业务域全景

```mermaid
flowchart LR
    users["项目成员与任务负责人"] --> clients["Desktop / Web / Android"]
    owner["主机管理者"] --> access["身份与授权"]
    clients --> access
    access --> workspace["项目与文件资产"]
    access --> ai["AI 会话与执行"]
    access --> collaboration["团队协作与通知"]
    workspace --> ai
    automation["自动化交付"] --> workspace
    automation --> ai
    ai --> data["共享业务记录与主机原生会话"]
    collaboration --> data
    workspace --> data
    automation --> github["GitHub Issue 与 PR"]
    ai --> providers["Codex / Claude Code 及模型服务"]
    ai --> wiki["项目 Wiki 文档、图谱与版本快照"]
    clients --> reader["项目 Wiki 只读阅读器"]
    access --> reader
    reader --> wiki
    wiki --> workspace
    clients --> connectivity["跨设备与跨服务器访问"]
    connectivity --> access
    connectivity --> peers["中继 / 专用网络 / 其他服务器"]
    clients --> devices["远程桌面与设备共享"]
    access --> devices
    devices --> hardware["主机桌面与获授权手机"]
    collaboration --> push["系统通知与浏览器推送"]
```

图中权限、会话、文件和自动化共享同一主机业务核心；远程入口接入后仍回到同一套账号与项目判断。其他服务器拥有自己的项目和执行环境，委派不会把目标端的全部历史迁回来源端。[ref: internal/workspace/ingress.go:19] [ref: internal/workspace/management.go:547] [ref: internal/workspace/federation_agents.go:201] [ref: internal/workspace/agent_mcp.go:140]

## 业务域职责

| 业务域 | 管理范围 | 与相邻业务域的分工 | 功能文档 |
| --- | --- | --- | --- |
| 身份与授权 | 账号启停、登录、项目成员授权、会话操作资格 | 为所有动作判断资格；AI 执行权限与设备配对还各有独立约束 | [身份与授权](domains/access.md) |
| 项目与文件资产 | 项目目录、文件浏览上传、工作副本、Git 操作、外部文件边界、Wiki 阅读与版本比较 | 提供获授权的工作材料；Wiki 阅读无须启动会话，维护由 AI 执行域完成 | [项目与文件](domains/workspace.md) |
| AI 会话与执行 | 工具与模型选择、发送、续聊、排队、停止、审批、历史、会话维护及 Wiki 维护修订 | 维护执行过程；Issue 交付须自动化域核验，Wiki 发布须检查产物与版本状态 | [AI 会话](domains/agent.md) |
| 团队协作与通知 | 共享会话、在线成员、私信、临时群聊、执行通知 | 会话协作依赖项目授权；人员聊天只保有实时队列和临时成员关系 | [协作与通知](domains/collaboration.md) |
| 自动化交付 | 定时领取 Issue、隔离工作、恢复、PR 与关闭核验 | 复用 AI 执行；共享台账控制任务占用与恢复次序 | [自动化交付](domains/automation.md) |
| 跨设备与跨服务器访问 | 多服务器接入、中继配对、专用网络、服务器信任、联邦登录、远端 AI 委派 | 连接成功不等于获得项目权限；每台目标主机仍负责自己的授权与执行 | [远程访问](domains/connectivity.md) |
| 远程桌面与设备共享 | 按用户开放主机桌面、浏览器 USB 或 Android 手机共享、断开与撤销 | 主机级、账号级及设备侧许可共同决定可用性；项目权限不是这些权限的替代品 | [设备能力](domains/devices.md) |

职责划分来自实际入口与共享数据，不代表仓库存在同名组织部门。[ref: internal/workspace/server.go:295] [ref: internal/workspace/store.go:55] [ref: internal/workspace/direct_messages.go:50]

## 管理决策需要理解的架构特征

1. **一台主机承载完整工作区，多入口共享。** 普通 Web、专用网络和中继接入共享同一业务核心；切换入口主要影响连接，任务执行属于主机工作区。主机不可用会同时影响这些访问方式。[ref: internal/workspace/ingress.go:11] [ref: internal/workspace/relay.go:153]
2. **记录存在两类权威来源。** 账号、项目、授权与任务关联由 Spool 保存，AI 原生会话与部分元数据由对应工具维护；历史不可用时不能用空白内容冒充完整历史。升级、迁移、留痕和删除策略必须同时考虑两类数据。[ref: internal/workspace/store.go:55] [ref: internal/workspace/server.go:717] [ref: internal/workspace/session_archive.go:64]
3. **提交与完成分开。** 发送消息得到受理结果后，执行继续进行；用户通过实时更新查看进度。会话内同时仅允许一个执行回合，另有内存待发队列；这限制了单个会话的并行度。[ref: internal/workspace/server.go:920] [ref: internal/workspace/server.go:1033] [ref: internal/workspace/store.go:349] [ref: internal/workspace/message_queue.go:32]
4. **自动化使用业务台账协调，外部交付需要再核验。** 相同项目与标签的任务不能无限并行；恢复中的旧任务优先于新任务。一次 AI 回合结束、一次调度运行结束和 Issue 已交付是不同事实。[ref: internal/workspace/issues_scheduler.go:95] [ref: internal/issues/ledger.go:281] [ref: internal/workspace/issues_state.go:139]
5. **跨服务器是受控协作关系。** 来源端限定哪些用户可以发起，目标端限定接收项目和权限；短期凭据逐次兑换，后台复核与撤销传播提供持续约束。这种结构扩大协作范围，也增加网络分区下的权限时效问题。[ref: internal/workspace/federation_trust.go:155] [ref: internal/workspace/federation_trust.go:192] [ref: internal/workspace/federation_agents.go:133] [ref: internal/workspace/federation_lifecycle.go:72]
6. **部分交互采用尽力而为的实时能力。** 人员聊天无服务端历史，通知队列有容量和期限，待发消息不跨主机进程重启保存。需要离线可靠消息或审计归档时，应视为产品能力扩展。[ref: internal/workspace/direct_messages.go:50] [ref: internal/workspace/web_push.go:275] [ref: internal/workspace/message_queue.go:32]
7. **Wiki 维护与阅读分开。** 主机将内置任务约定交给当前 AI 会话，AI 负责文档与版本写入；项目成员通过独立只读入口读取已发布快照，阅读端复核摘要与状态。更新时保留上一成功版本可读，首次生成尚未发布时不暴露半成品。修订摘要随版本保存，后续更新沿用已采纳的表达约定。[ref: internal/builtinskills/wiki.go:50] [ref: internal/wiki/reader.go:208] [ref: internal/wiki/reader.go:273] [ref: skills/business-wiki/references/content-revision.md:55]
8. **项目插件当前随应用发布。** Desktop、Web/PWA 与 Android 各自管理阅读窗口，共享项目授权与只读数据。现在只登记 Wiki，没有已交付的第三方安装市场或任意扩展执行能力；新增插件仍需分别核对三端容器和授权。[ref: internal/workspace/project_plugins.go:22] [ref: web/src/project-plugins.tsx:12] [ref: cmd/desktop/project_plugins.go:18] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeProjectPlugins.java:8]

## 扩展瓶颈与评审重点

容量规划应优先观察主机上的 AI 进程、原生历史读取、任务台账竞争与通知投递，而非仅统计前端用户数。不同标签可并行执行，但标签重叠会形成占用约束；跨服务器分担执行还要求目标端具备模型、项目与授权条件。[ref: internal/workspace/server.go:1203] [ref: internal/workspace/store.go:326] [ref: internal/issues/ledger.go:269] [ref: internal/workspace/federation_agents.go:256]

以上是依据当前结构作出的容量评审建议，仓库未提供可直接承诺的用户数或任务吞吐量，不能据此给出性能服务等级。
