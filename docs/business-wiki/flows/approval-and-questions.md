# 执行审批与交互问题

## 流程概述

AI 工具在当前执行中请求命令、文件或其他操作许可，或需要用户回答问题；系统把请求展示给有控制权的人员，记录其决定，再交回工具。请求可包含选项、表单、反馈或外部页面提示，实际能力由工具提供。[ref: internal/model/permissions.go:58] [ref: internal/workspace/composer_api.go:246]

```mermaid
flowchart TD
    request["AI 提出审批或输入请求"] --> live{"原执行回合仍在运行？"}
    live -->|"否"| cancelled["请求取消"]
    live -->|"是"| pending["展示待处理请求并通知可操作人员"]
    pending --> response["用户选择决定或填写答案"]
    response --> access{"当前仍有控制权，且请求仍待处理？"}
    access -->|"否"| stale["拒绝过期或无权决定"]
    access -->|"是"| valid{"所选决定与表单内容有效？"}
    valid -->|"否"| correct["提示修正，继续等待"]
    correct --> response
    valid -->|"是"| audit{"操作者记录保存成功？"}
    audit -->|"否"| retry["反馈失败，未交付决定"]
    retry --> response
    audit -->|"是"| deliver["锁定本次决定并交给 AI 工具"]
    deliver --> continue["工具依照批准、拒绝、取消或回答继续处理"]
    pending -->|"执行取消或服务关闭"| cancelled
```

## 关键节点

1. 请求必须来自仍在执行的当前回合。系统生成独立请求标识，把待处理请求附到会话，并发出提醒；等待过程中回合仍属于运行中。[ref: internal/workspace/composer_api.go:246]
2. 用户只能选择当前请求实际提供的决定，不能自行扩大批准范围。交互表单还会校验答案和字段约束；拒绝类决定会去掉提交内容。[ref: internal/model/permissions.go:73] [ref: internal/model/permissions.go:89] [ref: internal/model/permissions.go:113] [ref: internal/model/approval_fields.go:43]
3. 服务端核对用户当前控制权、会话、回合、请求是否对应，并拒绝重复或过期提交；两名操作者不能分别让同一请求执行两次决定。[ref: internal/workspace/composer_api.go:306]
4. 先保存决定的操作者及摘要，再锁定为已决定并交给工具。审计记录写入失败时不会把决定放行。[ref: internal/workspace/composer_api.go:322]
5. 决定送达或取消后，系统移除待处理请求。停止回合、执行上下文取消或服务关闭会结束等待；在已检查的等待逻辑中未发现统一的“若干分钟自动批准/拒绝”规则。[ref: internal/workspace/composer_api.go:264]

## 异常、逆向与兜底

校验错误可修正后重交；已失效请求应刷新当前会话，不能凭旧界面继续操作。批准或拒绝只回答当前工具请求，工具如何继续或失败由其执行语义决定，不能把“拒绝一次命令”直接写成“整个任务已取消”。远端任务的审批也必须走人工控制入口，AI 自动委派工具没有代批能力。[ref: internal/workspace/composer_api.go:313] [ref: internal/workspace/server.go:1227] [ref: internal/workspace/agent_mcp.go:136]
