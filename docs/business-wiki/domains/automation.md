# 自动化交付

## 业务目标

按项目计划把 GitHub Issue 转化为可跟踪的 AI 工作和待审阅交付，并在中断后根据台账继续处理。[ref: internal/workspace/issues_scheduler.go:64] [ref: internal/issues/ledger.go:281]

## 功能能力清单

| 功能名称 | 触发方式 | 适用角色 | 业务目的 | 涉及核心数据 | 关联流程文档 |
| --- | --- | --- | --- | --- | --- |
| 配置 Issue 计划、标签、工具与负责人 | 主机管理页面或管理命令 | 主机管理者 | 决定自动处理范围和责任归属 [ref: internal/workspace/issues_settings.go:15] [ref: cmd/server/cli_issues.go:16] | 项目、计划、负责人 | [Issue 到交付](../flows/issue-to-delivery.md) |
| 定期发现与领取 Issue | 系统定时 | 调度系统 | 选择符合条件且未冲突的任务 [ref: internal/workspace/issues_scheduler.go:64] | Issue 快照、任务台账、调度运行 | [Issue 到交付](../flows/issue-to-delivery.md) |
| 隔离执行与任务会话 | 调度选中任务 | AI 执行者、任务负责人 | 在独立工作副本中处理并供人员跟进 [ref: internal/workspace/issues_scheduler.go:269] | 任务会话、分支、工作副本 | [Issue 到交付](../flows/issue-to-delivery.md) |
| 故障恢复和产出核验 | 执行结束、下一轮调度 | 调度系统、任务负责人 | 保留进度并以 GitHub 事实确认 PR 或关闭 [ref: internal/workspace/issues_state.go:106] | 台账、验证说明、PR | [Issue 到交付](../flows/issue-to-delivery.md) |
| 负责人继续任务会话 | 人工发送后续要求 | 具备控制权的任务负责人 | 审查后继续修正，复用自动化后续处理规则 [ref: internal/workspace/server.go:981] | 任务会话、执行回合、台账 | [Issue 到交付](../flows/issue-to-delivery.md) |

## 核心业务规则与限制

- 周期可配置为 1–10080 分钟；默认计划周期为 60 分钟。系统每 15 秒检查到期计划，实际开始时间还受占用和主机状态影响。[ref: internal/workspace/issues_settings.go:37] [ref: internal/workspace/issues_settings.go:102] [ref: internal/workspace/issues_scheduler.go:39]
- 仓库从项目的远端来源识别并保存，后续执行再次核对；启用时管理入口还会检查 GitHub 工具可用性。修改远端并不意味着既有计划自动迁往另一仓库。[ref: internal/workspace/management.go:431] [ref: internal/workspace/issues_scheduler.go:161] [ref: cmd/server/cli_issues.go:132]
- 归属人和所有任务负责人必须是项目成员，归属人须包含在负责人名单中。任务进入执行前重新核对负责人、项目与计划，避免配置已变仍按旧口径领取。[ref: internal/workspace/issues_settings.go:51] [ref: internal/workspace/issues_settings.go:155] [ref: internal/workspace/issues_scheduler.go:244]
- 标签为空表示不按标签筛选并占用项目级单一槽位；设置标签时可按标签并行，但同一 Issue 和重叠占用范围仍受台账约束。每次标签工作轮次最多选取一个 Issue。[ref: internal/workspace/issues_settings.go:86] [ref: internal/workspace/issues_scheduler.go:95] [ref: internal/workspace/issues_scheduler.go:229] [ref: internal/issues/ledger.go:269]
- 优先恢复已经结束执行者留下的处理中任务，再领取新任务；缺少恢复分支或工作副本时会报错并要求核实台账。[ref: internal/issues/ledger.go:281] [ref: internal/workspace/issues_scheduler.go:234]
- 新任务分支命名固定为 `codex/issue-编号-fix`，即便选择其他 AI 工具仍采用此命名；工作副本位于项目邻近的固定目录层级。名称是现状约定，不能作为实际使用工具的证据。[ref: internal/workspace/issues_scheduler.go:281]
- 执行约定要求 AI 从最新 `dev` 创建任务分支，在本 Issue 独立工作副本修改，验证通过才推送并创建以 `dev` 为目标的 PR，不自动合并或关闭 Issue。预先登记的工作副本路径只是预约，实际创建与这些操作依赖 AI 遵守约定；不能都视为系统独立强制验收。[ref: internal/workspace/issues_prompt.go:67] [ref: internal/workspace/issues_prompt.go:71]
- AI 只更新自己执行轮次的任务记录，共享台账由系统合并；AI 声称已经有 PR 或已关闭不能直接改变交付事实，必须再向 GitHub 核验。[ref: internal/issues/task.go:26] [ref: internal/issues/task.go:95] [ref: internal/workspace/issues_state.go:129]
- 运行结果的“结束/失败”与 Issue 的“待处理/处理中/有开放 PR/已关闭”分别记录。失败保留处理中状态、进度和恢复说明，并不自动丢弃分支或回滚文件。[ref: internal/workspace/issues_scheduler.go:186] [ref: internal/workspace/issues_state.go:123] [ref: internal/issues/ledger.go:224]

## 三端口径

计划在主机执行，与打开哪个客户端无关；Desktop/服务器管理命令承担配置，获授权客户端通过任务会话查看与干预。不能把 Android 连接设置误写成独立的任务调度器。[ref: cmd/server/cli_issues.go:16] [ref: internal/workspace/issues_scheduler.go:23] [ref: internal/workspace/server.go:981] [ref: android/README.md:3]
