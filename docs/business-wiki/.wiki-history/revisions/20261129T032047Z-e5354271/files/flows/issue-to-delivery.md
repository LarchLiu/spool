# 定时 Issue 处理到交付核验

## 流程概述

主机定期检查启用项目，从 GitHub Issue 中按配置选取任务，在独立任务会话与工作副本中交由 AI 处理，再依据 GitHub 事实和台账确认产出。失败、中断或仍未产出的任务保留进度，供后续轮次优先恢复。[ref: internal/workspace/issues_scheduler.go:64] [ref: internal/workspace/issues_scheduler.go:281] [ref: internal/workspace/issues_state.go:106]

```mermaid
flowchart TD
    tick["系统检查到期计划"] --> enabled{"项目未归档且计划到期、主机可接单？"}
    enabled -->|"否"| skip["本轮跳过"]
    enabled -->|"是"| reserve["登记下一次检查时间并预约标签槽位"]
    reserve --> preflight{"身份、工具、仓库与共享台账可用？"}
    preflight -->|"否"| error["记录失败或占用冲突"]
    preflight -->|"是"| select["同步 Issue，优先恢复再选新任务"]
    select --> candidate{"存在可领取且不冲突的 Issue？"}
    candidate -->|"否"| finish["结束本轮，等待下次计划"]
    candidate -->|"是"| admission{"负责人和计划仍有效？"}
    admission -->|"否"| error
    admission -->|"是"| claim["建立任务会话并保存认领、分支和恢复信息"]
    claim --> run["AI 在隔离工作副本中处理任务"]
    run --> result{"执行成功结束？"}
    result -->|"否"| keep["合并已有进度，保留处理中供恢复"]
    result -->|"是"| verify["合并任务记录并重新查询 GitHub"]
    verify --> delivered{"已关闭或存在开放 PR？"}
    delivered -->|"是"| mark["更新交付状态并保留审阅入口"]
    delivered -->|"否或无法核验"| keep
    keep --> finish
    mark --> finish
```

## 关键节点

1. 每 15 秒检查到期计划。到期时先推进计划时间，再按配置标签建立工作轮次；相同项目与标签已有轮次运行时不会再开一个。关闭服务或升级时停止接纳新任务。[ref: internal/workspace/issues_scheduler.go:39] [ref: internal/workspace/issues_scheduler.go:70]
2. 检查项目归属账号、AI 工具、实际仓库来源与 GitHub 工具，再取得共享任务台账访问资格。执行中还使用单任务占用，避免同一任务被并行执行。[ref: internal/workspace/issues_scheduler.go:150] [ref: internal/workspace/issues_scheduler.go:174] [ref: internal/workspace/issues_scheduler.go:307]
3. 从远端快照同步任务，先恢复已结束执行者留下的处理中任务，再选新任务；标签重叠的任务受共同占用限制，未配置标签则按项目整体占用。[ref: internal/workspace/issues_scheduler.go:202] [ref: internal/issues/ledger.go:269] [ref: internal/issues/ledger.go:281]
4. 在认领前重新确认计划和资格，建立由负责人控制的任务会话；新任务固定分支与工作副本位置，保存认领和恢复记录后才交给 AI。[ref: internal/workspace/issues_scheduler.go:244] [ref: internal/workspace/issues_settings.go:140] [ref: internal/workspace/issues_scheduler.go:281]
5. AI 获取任务说明、评论、仓库、工作副本及自己的任务记录；共享台账由系统维护。任务会话执行期间仍可出现人工审批，负责人应保持响应。[ref: internal/workspace/issues_scheduler.go:237] [ref: internal/workspace/issues_scheduler.go:324] [ref: internal/issues/task.go:26] [ref: internal/workspace/server.go:1227]

   执行约定要求 AI 使用独立工作副本、从最新 `dev` 开始，验证通过才推送并创建 PR；登记的工作副本路径不代表目录已经创建。这些要求有赖执行工具遵守任务约定，独立验收边界见风险 R05。[ref: internal/workspace/issues_prompt.go:67] [ref: internal/workspace/issues_prompt.go:71]
6. 等到实际执行清理结束并合并任务记录后才释放本轮占用。异常时最多用 30 秒的独立收尾窗口尝试合并本地进度；这不保证外部系统已恢复。[ref: internal/workspace/issues_scheduler.go:332] [ref: internal/workspace/issues_state.go:106]
7. AI 自报有 PR 或关闭不足以完成交付，系统还会查询 GitHub：Issue 关闭优先记为已关闭，其次存在开放 PR 记为待审阅，否则保持处理中或待处理。运行记录的结束/失败是另一条状态轴。[ref: internal/issues/task.go:95] [ref: internal/workspace/issues_state.go:129] [ref: internal/issues/ledger.go:224] [ref: internal/workspace/issues_scheduler.go:186]

## 异常、逆向与兜底

失败或中断保留处理中、分支、工作副本及恢复说明，下次符合条件的计划优先恢复；缺失恢复定位或台账归属冲突时要求人工核实。系统没有承诺无限自动重试次数，也不会因本轮失败自动回滚项目文件。负责人可进入原任务会话继续要求修正，后续消息走自动化专用续办流程。[ref: internal/workspace/issues_scheduler.go:234] [ref: internal/workspace/issues_scheduler.go:335] [ref: internal/workspace/issues_state.go:120] [ref: internal/workspace/server.go:983]
