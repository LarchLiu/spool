# 项目建立、成员授权与归档

## 流程概述

主机管理者选择实际目录建立项目，分配成员及各类权限；客户端据此看到可用项目、会话和文件。预期结果是让每位成员只获得明确分配的查看和操作资格。[ref: internal/workspace/management.go:415] [ref: internal/workspace/management.go:602]

```mermaid
flowchart TD
    start["管理者填写项目、目录与成员"] --> valid{"名称、目录和计划配置有效？"}
    valid -->|"否"| fail["返回原因，保留原项目配置"]
    valid -->|"是"| move{"已有会话且要求更换目录？"}
    move -->|"是"| newproject["拒绝迁移目录，提示新建项目"]
    move -->|"否"| members["拆分自己的会话、共享会话与上传权限"]
    members --> owners{"自动化负责人仍满足成员规则？"}
    owners -->|"否"| fail
    owners -->|"是"| save["一起保存项目、成员与计划"]
    save --> publish["刷新可用项目和会话导航"]
    publish --> visit{"账号启用、项目未归档且成员关系有效？"}
    visit -->|"否"| denied["拒绝项目及其常规会话访问"]
    visit -->|"是"| detail["按会话可见性与操作权限继续判断"]
```

## 关键节点

1. 项目名称、可用目录必须有效；启用自动化还会识别目标仓库。已有会话的项目不允许改绑目录，防止旧会话指向另一份代码。[ref: internal/workspace/management.go:418] [ref: internal/workspace/management.go:431] [ref: internal/workspace/management.go:482]
2. 为每位成员分别设置共享会话只读或可控制、自己的会话只读或可创建、文件是否可上传。缺省共享权限为可控制、个人权限为可创建，上传为关闭。[ref: internal/workspace/management.go:447]
3. 保存时剔除禁用成员，并重新验证自动化归属人和负责人是否合格；不合格则整个保存失败，不留下半套成员配置。[ref: internal/workspace/management.go:472] [ref: internal/workspace/management.go:507] [ref: internal/workspace/management.go:534]
4. 提交后刷新导航；项目被归档或成员被移除后，常规项目访问判断不再通过。归档字段不负责删除项目文件。[ref: internal/workspace/management.go:540] [ref: internal/workspace/management.go:547]
5. 成员进入具体会话时，再检查会话归属、项目共享、本机会话共享或任务协作者关系；可见并不自动等于可以发送、停止或批准。[ref: internal/workspace/management.go:555] [ref: internal/workspace/preferences.go:118] [ref: internal/workspace/preferences.go:122]

## 异常、逆向与兜底

名称、目录、成员、计划不合法时事务撤销，原配置继续有效。恢复归档项目可由管理者重新保存为未归档，但账号、成员和原生会话可见性仍要各自满足；不能承诺恢复后所有历史会话自动重新出现。[ref: internal/workspace/management.go:472] [ref: internal/workspace/management.go:493] [ref: internal/workspace/management.go:561]
