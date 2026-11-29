# AI 会话发送、排队、停止与继续

## 流程概述

项目成员创建会话、选择 AI 工具并提交任务，在执行期间查看结果、追加要求或停止，随后可继续该会话。任务在主机执行，关闭或断开客户端连接不等同于向任务发出停止指令。[ref: internal/workspace/server.go:462] [ref: internal/workspace/server.go:1027] [ref: internal/workspace/turn_control.go:125]

```mermaid
flowchart TD
    start["用户选择会话并发送任务"] --> auth{"当前有控制资格，工具与选择有效？"}
    auth -->|"否"| reject["返回权限或配置错误"]
    auth -->|"是"| busy{"会话正在运行？"}
    busy -->|"是"| delivery{"要求排队或插入？"}
    delivery -->|"排队"| queue["进入有容量限制的待发队列"]
    delivery -->|"插入"| steer["向当前执行补充指令，必要时转待发"]
    delivery -->|"都不是"| conflict["提示当前会话忙碌"]
    busy -->|"否"| fork{"已使用的会话要更换 AI 工具？"}
    fork -->|"是"| newchat["建立独立的新会话"]
    fork -->|"否"| admit["检查目录与主机状态，登记新回合"]
    newchat --> admit
    admit --> run["主机执行并持续展示结果"]
    run --> approval["需要时等待人工审批或回答"]
    approval --> result{"本回合怎样结束？"}
    result -->|"正常结束"| success["保存结果，自动发送下一条待发消息"]
    result -->|"执行错误"| failed["记录失败，保留队列供用户决定"]
    result -->|"用户停止"| stopped["保存部分结果并停止执行"]
    result -->|"服务重启"| interrupted["标记中断，等待用户继续"]
    queue --> run
    steer --> run
```

队列到执行的箭头表示当前回合正常结束后再启动；它不表示两条消息在同一会话中并行运行。[ref: internal/workspace/server.go:1043] [ref: internal/workspace/store.go:349]

## 关键节点

1. 新建会话要求项目允许本人创建；发送要求当前有会话控制权。校验工具安装和启用状态、模型、思考级别、权限模式及消息材料。[ref: internal/workspace/management.go:596] [ref: internal/workspace/server.go:756] [ref: internal/workspace/server.go:860]
2. 忙碌时按用户意图排队或补充当前执行；队列上限 20 条，原生命令不能排入正在运行的普通消息流程。插入失败只有“当前无可接收回合”等特定情况会转待发，其他错误直接反馈。[ref: internal/workspace/message_queue.go:17] [ref: internal/workspace/message_queue.go:90] [ref: internal/workspace/message_queue.go:444]
3. 已使用的会话更换 AI 工具会分叉；原会话继续保留，双方后续上下文独立。分叉失败或启动失败会清理该次未成功使用的新分叉。[ref: internal/workspace/server.go:908] [ref: internal/workspace/server.go:929] [ref: internal/workspace/session_conversion.go:16]
4. 检查工作目录、服务停机或升级状态，登记运行回合后由主机继续执行；材料写入失败、工具启动失败等进入失败处理。客户端收到受理不代表工作完成。[ref: internal/workspace/server.go:989] [ref: internal/workspace/server.go:1014] [ref: internal/workspace/server.go:1203]
5. 人工请求按[审批流程](approval-and-questions.md)处理。正常完成、错误、取消分别进入完成、失败或停止状态；结果保存出错会明确显示保存失败。[ref: internal/workspace/server.go:1227] [ref: internal/workspace/server.go:1180] [ref: internal/workspace/server.go:1384]
6. 停止须指定当前回合；重复停止同一已结束回合可安全返回，旧回合停止不能误停新回合。先保存部分结果，再取消执行；未被模型消费的插入消息可退回队列。[ref: internal/workspace/turn_control.go:112] [ref: internal/workspace/turn_control.go:136] [ref: internal/workspace/turn_control.go:169]
7. 后续继续发送形成新回合；历史按需分页读取。归档、删除和原生命令有独立忙碌保护，不能在运行中任意执行；重启遗留的运行状态会改为中断。[ref: internal/workspace/server.go:717] [ref: internal/workspace/session_archive.go:27] [ref: internal/workspace/goal_command.go:50] [ref: internal/workspace/store.go:852]
8. 用户显式发送 Wiki 命令时，主机在原始输入校验后加入内置任务说明，按正常 AI 回合执行；菜单选择本身不启动任务。创建和更新会维护项目文档，询问及评估默认只读，具体边界见 [Wiki 维护流程](wiki-lifecycle.md)。[ref: internal/agent/process.go:258] [ref: internal/builtinskills/wiki.go:26] [ref: web/src/main.tsx:2003]

## 异常、逆向与兜底

失败和停止不会自动回滚 AI 已做的文件修改，用户需要查看 Git 变更决定保留或撤回。待发消息属于主机进程内存，服务重启可能丢失；成功回合后的下一条消息若启动失败，会退回队列。更新期间拒绝新执行并提示稍后重试，不把失败当作自动重发授权。[ref: internal/workspace/turn_control.go:66] [ref: internal/workspace/workspace_git_operations.go:370] [ref: internal/workspace/message_queue.go:32] [ref: internal/workspace/message_queue.go:206] [ref: internal/workspace/server.go:925]
