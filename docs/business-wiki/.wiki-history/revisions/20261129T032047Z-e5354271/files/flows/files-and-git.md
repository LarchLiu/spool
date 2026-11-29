# 文件访问、上传与 Git 交付

## 流程概述

成员从项目或会话文件面板查看工作材料、切换工作副本，获单独许可后上传文件，具备控制权时执行版本操作。预期结果是在获授权的范围内查看和交付真实主机文件。[ref: internal/workspace/project_files.go:86] [ref: internal/workspace/server.go:693]

```mermaid
flowchart TD
    start["打开项目或会话文件面板"] --> access{"项目或会话访问资格有效？"}
    access -->|"否"| denied["拒绝访问"]
    access -->|"是"| scope["定位当前目录与登记的工作副本"]
    scope --> action{"选择什么操作？"}
    action -->|"浏览或下载"| safe{"路径、引用与敏感文件检查通过？"}
    safe -->|"否"| denied
    safe -->|"是"| read["读取真实文件并返回内容"]
    action -->|"项目上传"| upload{"有上传许可且名称、大小有效？"}
    upload -->|"否"| denied
    upload -->|"是"| stage["在目标目录暂存文件"]
    stage --> exists{"同名文件已存在或写入失败？"}
    exists -->|"是"| clean["清理暂存并返回失败"]
    exists -->|"否"| publish["发布新文件"]
    action -->|"Git 写操作"| control{"控制权、路径和当前版本仍匹配？"}
    control -->|"否"| refresh["要求刷新或补足权限"]
    control -->|"是"| git["执行选定版本操作并返回结果"]
```

## 关键节点

1. 未选会话时以项目范围读取；已有会话则依据会话工作目录、登记工作副本及项目归属限定范围。会话 Git 写操作要求会话控制权，项目 Git 写操作要求可创建会话的项目资格。[ref: internal/workspace/project_files.go:118] [ref: internal/workspace/server.go:701] [ref: internal/workspace/session_files.go:175]
2. 相对路径和解析后的真实路径都要通过检查，内部目录和凭据文件被排除。项目外引用还要核实会话引用、项目设置及附件身份，不能由一个任意绝对路径读取主机文件。[ref: internal/workspace/project_files.go:31] [ref: internal/workspace/project_files.go:47] [ref: internal/workspace/session_external_files.go:154]
3. 上传由独立许可控制，一次一个、不超过 64 MiB。先在目标目录暂存，完成后以不覆盖方式发布；同名冲突、取消、写入不完整均不会覆盖既有文件。[ref: internal/workspace/project_files.go:92] [ref: internal/workspace/project_upload.go:14] [ref: internal/workspace/project_upload.go:69]
4. Git 操作只接受已定义的暂存、撤回暂存、丢弃、提交、获取远端信息与推送。先核对用户所见分支和版本；丢弃和提交还核对暂存状态，提交检查全部已暂存内容的访问范围。[ref: internal/workspace/workspace_git_operations.go:370] [ref: internal/workspace/workspace_git_operations.go:404] [ref: internal/workspace/workspace_git_operations.go:495]
5. 获取远端信息和推送须有仓库根范围授权，并核对当前远端目标；推送绑定已核对的本地版本。执行前再次检查分支是否变化，避免旧界面把变更送往不同目标。[ref: internal/workspace/workspace_git_operations.go:517] [ref: internal/workspace/workspace_git_operations.go:540]

## 异常、逆向与兜底

目录不可用、路径越界或引用无法核实会拒绝读取；权威历史暂不可用时返回暂不可用，不能改用更宽的文件范围。上传失败清理暂存；Git 冲突或目标变化要求刷新后人工复核。丢弃工作变更和推送代码会影响真实资产，在已检查范围内未发现涵盖所有 Git 操作的自动业务回滚流程。[ref: internal/workspace/session_files.go:159] [ref: internal/workspace/session_external_files.go:182] [ref: internal/workspace/project_upload.go:75] [ref: internal/workspace/workspace_git_operations.go:475] [ref: internal/workspace/workspace_git_operations.go:548]
