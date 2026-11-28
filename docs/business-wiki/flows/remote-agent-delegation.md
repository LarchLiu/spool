# 远端 AI 任务委派、人工干预与结果回收

## 流程概述

用户在当前会话的远程面板，或让当前 AI 使用已授权的远端工具，将明确的任务和选定上下文发送到可信主机。目标主机负责实际执行与历史保存，来源会话查询进度、结果或人工待审批事项。[ref: internal/workspace/federation_agents.go:826] [ref: internal/workspace/agent_mcp.go:131]

```mermaid
flowchart TD
    start["用户或当前 AI 选择可信主机与项目"] --> source{"来源是有效本地身份且可控制父会话？"}
    source -->|"否"| denied["拒绝委派"]
    source -->|"是"| discover["发现目标工具、模型与权限条件"]
    discover --> redeem["每次操作兑换一次性身份凭据"]
    redeem --> target{"目标允许创建会话且任务参数有效？"}
    target -->|"否"| denied
    target -->|"是"| prior{"相同请求标识已存在？"}
    prior -->|"输入不同"| conflict["拒绝复用标识"]
    prior -->|"输入相同且已启动"| reuse["返回既有任务供查询"]
    prior -->|"不存在或先前未能启动"| create["登记任务并新建或接续绑定的远端会话"]
    create --> run["目标主机开始执行"]
    run --> attention{"需要人工批准？"}
    attention -->|"是"| human["由有权用户在远程面板或目标端决定"]
    human --> run
    attention -->|"否"| result["查询完成、失败或停止状态与限定结果"]
    reuse --> result
    run -->|"用户要求取消"| cancel["目标核对控制权后停止，继续查询终态"]
```

## 关键节点

1. 来源登录仍有效，发起者必须是本机身份而非从第三方联邦登录而来的身份；实际委派须绑定可控制的父会话。跨服务器关系和控制路线也须有效。[ref: internal/workspace/federation_agents.go:639]
2. 先发现目标项目、工具、模型和权限。目标逐次兑换一次性凭据，不把长期来源登录凭证交给 AI；来源明确传入的额外上下文最多 64 KiB，并作为外来参考材料处理。[ref: internal/workspace/federation_agents.go:133] [ref: internal/workspace/federation_agents.go:203]
3. 新建、继续与重试都要求当前目标项目允许创建会话；继续既有远端会话还检查来源绑定、项目、工具和控制资格，不能借此访问目标端任意聊天。[ref: internal/workspace/federation_agents.go:227] [ref: internal/workspace/federation_agents.go:287]
4. 用来源主机、来源人员及请求标识定位幂等任务；相同标识输入不同会冲突。先前已启动任务直接复用；如果上次在回合启动前失败，允许以相同标识在预留会话中重新尝试。[ref: internal/workspace/federation_agents.go:206] [ref: internal/workspace/federation_agents.go:239]
5. 确认实际权限目录与主机可接纳后，保存任务凭据并启动目标执行。AI 工具调用固定采用目标项目默认模式，人工远程面板可提交的选择仍须目标验证；自动 AI 工具不提供远端代审批。[ref: internal/workspace/federation_agents.go:308] [ref: internal/workspace/federation_agents.go:333] [ref: internal/workspace/agent_mcp.go:295] [ref: internal/workspace/agent_mcp.go:136]
6. 任务查询返回状态、进度和待审批信息；人工审批使用相同的当前请求核验。一次来源等待最多 25 秒，超时只结束本次等待，不代表目标任务已失败。最终文字摘要最多 64 KiB，超出会标明截断；历史须显式分页读取。[ref: internal/workspace/federation_agents.go:171] [ref: internal/workspace/federation_agents.go:354] [ref: internal/workspace/federation_agents.go:501] [ref: internal/workspace/federation_agents.go:678] [ref: internal/workspace/agent_mcp.go:140]

## 异常、逆向与兜底

来源请求超时后，应使用既有任务或稳定请求标识查询，不能直接换新标识重发来假定上次未执行。只有上次明确未启动回合的失败才允许复用预留任务重新启动。取消后继续查询终态；取消不是回滚目标主机文件。委派关系不能跨更多服务器继续传递。[ref: internal/workspace/federation_agents.go:239] [ref: internal/workspace/federation_agents.go:378] [ref: internal/workspace/agent_mcp.go:138] [ref: internal/workspace/federation_agents.go:639]
