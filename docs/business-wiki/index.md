# Spool 业务知识库

面向业务管理者、产品负责人和架构决策者。阅读基线、角色权限及平台边界请先看[业务全景](overview.md)，各业务域如何协作见[整体架构](business-architecture.md)。

本版按 business-wiki **1.2.0** 整理，包含七个业务域、44 项功能能力、十四条核心操作流程及五类对象状态机。功能数按各业务域能力清单的一行计一项，覆盖真实业务入口，不等同于接口数量。

## 功能域导航

| 业务域 | 主要业务问题 |
| --- | --- |
| [身份与授权](domains/access.md) | 谁能进入、查看、操作和上传？ |
| [项目与文件资产](domains/workspace.md) | 工作目录和代码交付有哪些边界？ |
| [AI 会话与执行](domains/agent.md) | 如何开始、继续、干预和维护 AI 工作？ |
| [团队协作与通知](domains/collaboration.md) | 如何共同工作、沟通和收到提醒？ |
| [自动化交付](domains/automation.md) | Issue 如何领取、执行、恢复并确认交付？ |
| [跨设备与跨服务器访问](domains/connectivity.md) | 如何远程连接、互认身份并委派任务？ |
| [远程桌面与设备共享](domains/devices.md) | 如何开放桌面和手机能力并撤销？ |

## 核心操作流程

1. [登录、退出与账号撤销](flows/login-and-revocation.md)
2. [项目建立、成员授权与归档](flows/project-access.md)
3. [AI 会话发送、排队、停止与继续](flows/chat-turn.md)
4. [执行审批与交互问题](flows/approval-and-questions.md)
5. [文件访问、上传与 Git 交付](flows/files-and-git.md)
6. [会话协作、私信与临时群聊](flows/collaboration-messaging.md)
7. [定时 Issue 处理到交付核验](flows/issue-to-delivery.md)
8. [中继注册、设备配对与撤销](flows/relay-pairing.md)
9. [服务器信任、跨服务器登录与撤销](flows/federation-trust-login.md)
10. [远端 AI 任务委派、人工干预与结果回收](flows/remote-agent-delegation.md)
11. [远程桌面连接与撤销](flows/remote-desktop.md)
12. [手机配对、共享到主机与停止](flows/adb-sharing.md)
13. [工作通知订阅、权限过滤与分发](flows/notifications.md)
14. [项目 Wiki 创建、更新与版本查询](flows/wiki-lifecycle.md)

## 状态、风险与后续问答

- [五类核心资产的关系与状态图](diagrams/entities-and-states.md)
- [高耦合枢纽、十二项风险及五类改造建议](impact-and-risks.md)
- [机器可读影响图谱](impact-graph.json)
- [更新记录与版本差异的查看方法](history.md)
- [本版产物校验结果](validation.json)

每条关键业务结论附 ref 溯源锚点，包含仓库相对路径与行号，对应[全景文档](overview.md)记录的提交及当时的工作区内容。本版含未提交源码，提交 SHA 不能单独还原全部证据。后续问答先按功能或业务对象查图谱，再进入流程与引用源码核实；建议中的复杂度和风险级别是分析判断，不是新增系统规则。

图谱中 41 项功能的已列关系已核实，3 项标为 `partial`：工具原生命令的第三方执行细节、桌面助手内部文件处理，以及 Wiki 执行约定的独立强制验收。具体缺口见各条目的 `unknowns` 和对应业务文档；它们不影响已列入口、权限与流程的事实说明。

当前状态保存在本目录的 `.business-wiki-state.json`，采用 schema **3.0.0**：`source_sha` 记录源码提交，`source_dirty` 记录是否包含未提交源码，`revision_id` 指向最后成功快照。业务域和流程映射列出实际来源文件；新文件、删除/重命名和共享契约变化仍须重新判定范围。更新期间应读取最后成功快照，不能把进行中的工作文件当作已发布版本。首次旧产物留存明确标为“未校验导入”，详情见[版本说明](history.md)。
