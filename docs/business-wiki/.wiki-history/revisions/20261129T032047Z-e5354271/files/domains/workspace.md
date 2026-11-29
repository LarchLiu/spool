# 项目与文件资产

## 业务目标

把主机上的项目目录、相关工作副本和可交付文件呈现给获授权用户，并限制文件读写和版本操作的范围。[ref: internal/workspace/management.go:415] [ref: internal/workspace/session_files.go:158]

## 功能能力清单

| 功能名称 | 触发方式 | 适用角色 | 业务目的 | 涉及核心数据 | 关联流程文档 |
| --- | --- | --- | --- | --- | --- |
| 建立项目与归档项目 | 主机管理操作 | 主机管理者 | 绑定真实目录、成员和共享口径 [ref: internal/workspace/management.go:415] | 项目、目录、成员 | [项目授权](../flows/project-access.md) |
| 文件树、预览与下载 | 项目或会话文件面板 | 获授权成员 | 查看文本、图片和文档等工作材料 [ref: internal/workspace/project_files.go:138] | 项目文件、会话 | [文件与 Git](../flows/files-and-git.md) |
| 跟随会话目录、切换工作副本 | 文件面板选择 | 会话可见用户 | 查看 AI 当前实际工作目录及登记的工作副本 [ref: internal/workspace/session_files.go:175] | 会话、项目、工作副本 | [文件与 Git](../flows/files-and-git.md) |
| 上传项目文件 | 用户选择目标目录上传 | 独立获上传权限的成员 | 向项目添加文件而不覆盖同名文件 [ref: internal/workspace/project_upload.go:18] | 项目文件、上传许可 | [文件与 Git](../flows/files-and-git.md) |
| 查看变更与版本记录，暂存、撤回暂存、丢弃、提交、拉取远端信息和推送 | Git 面板操作 | 可读成员；写操作须具备对应控制资格 | 复核并交付代码变更 [ref: internal/workspace/workspace_git_operations.go:370] | 工作副本、版本、暂存内容 | [文件与 Git](../flows/files-and-git.md) |
| 读取会话引用的项目外文件 | 点击会话文件引用 | 会话可见用户 | 获取对话使用的外部材料，保留项目边界 [ref: internal/workspace/session_external_files.go:154] | 会话引用、附件、项目文件策略 | [文件与 Git](../flows/files-and-git.md) |
| Wiki 阅读、搜索、源码依据与版本比较 | 项目侧栏书本入口 | 当前项目成员，含只读成员 | 阅读业务知识并比较已发布版本 [ref: internal/workspace/project_plugins.go:26] [ref: web/src/wiki/reader.tsx:928] | 项目、Wiki 产物、版本快照、源码文件 | [Wiki 阅读](../flows/wiki-reading.md) |

## 核心业务规则与限制

- 项目必须绑定可用目录，名称非空且不超过 120 字节。项目产生会话后不能更换目录，迁移到新目录需新建项目。[ref: internal/workspace/management.go:418] [ref: internal/workspace/management.go:482]
- 归档项目不再满足常规访问条件；归档不是删除磁盘文件。[ref: internal/workspace/management.go:493] [ref: internal/workspace/management.go:547]
- 文件浏览会拦截敏感配置、凭据与内部会话目录；路径别名和符号链接解析后仍须留在许可范围。[ref: internal/workspace/project_files.go:31] [ref: internal/workspace/project_files.go:45]
- 项目上传一次只允许一个文件，文件上限为 64 MiB；同名文件返回冲突，临时写入失败会清理暂存文件。聊天附件采用另一组限制，见 [AI 会话域](agent.md)。[ref: internal/workspace/project_upload.go:14] [ref: internal/workspace/project_upload.go:75]
- 文件面板可选范围来自项目及登记的工作副本，并再次检查项目归属；请求中随意填写绝对目录不能扩展范围。[ref: internal/workspace/session_files.go:175] [ref: internal/workspace/session_files.go:217]
- 项目外文件一般须由会话实际引用且项目允许读取；用户自己上传的附件有独立识别。受保护目录、应用数据及工具的原生会话文件仍被拦截；原生历史不可读时可能返回暂不可用。[ref: internal/workspace/session_external_files.go:159] [ref: internal/workspace/session_external_files.go:192]
- Git 写操作校验用户刚看到的分支、版本和必要的暂存内容；内容已变则要求刷新。提交会检查全部已暂存路径，远端操作要求有仓库根目录访问权，不能只凭子目录权限推送整个仓库。[ref: internal/workspace/workspace_git_operations.go:404] [ref: internal/workspace/workspace_git_operations.go:495] [ref: internal/workspace/workspace_git_operations.go:517]
- Wiki 阅读器固定读取项目内 `docs/business-wiki/`；有成功版本时读取完整快照并核对摘要，不直接展示正在改写的工作文件。没有历史的旧文档可作为未版本化内容读取，不能标作已校验发布。[ref: internal/wiki/reader.go:21] [ref: internal/wiki/reader.go:208] [ref: internal/wiki/reader.go:276] [ref: internal/wiki/reader.go:309]
- Wiki 最多读取 256 个受管理文件，单文件最多 2 MiB，产物合计和完整响应分别受 16 MiB 预算限制；达到产物预算也不保证编码后的响应仍能容纳。历史沿成功父链读取，最多遍历 100 个节点，不扫描候选或孤立版本；损坏的当前版本拒绝读取，更早历史缺口可保留已核实前段并提示不完整。[ref: internal/wiki/reader.go:22] [ref: internal/wiki/reader.go:214] [ref: internal/wiki/reader.go:292] [ref: internal/workspace/project_plugins.go:75]
- 历史版本的源码依据打开当前项目文件，仍受敏感文件和路径范围检查，不能作为旧版本源码副本。文档关联由链接及图谱已列关系计算，不承诺穷尽全部业务影响。[ref: internal/workspace/project_plugins.go:41] [ref: web/src/wiki/reader.tsx:903] [ref: web/src/wiki/model.ts:166]

## 三端口径

三端复用文件与 Git 服务端规则，Android 有独立原生文件和 Git 面板。主机文件上传、聊天附件和远程桌面文件传输属于不同入口，容量及权限不能混用。[ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeGitPanel.java:105] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeFileModel.java:63] [ref: internal/workspace/attachments.go:26] [ref: internal/workspace/remote_desktop.go:128]

三端均有项目书本图标、文档导航/搜索、目录、关联内容、源码与历史比较。Desktop 保持独立窗口，Web/PWA 使用浏览器窗口并提供弹窗失败的恢复链接，Android 使用原生窗口。共享界面在可见时每 30 秒及焦点恢复时重读，Android 在窗口存续期间安排每 30 秒重读；失权或读取失败后清除已有阅读内容，但已呈现内容的撤销不等于服务器主动即时收回所有屏幕内容。[ref: web/src/project-plugins.tsx:73] [ref: cmd/desktop/project_plugins.go:65] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeWikiReader.java:80] [ref: web/src/wiki/reader.tsx:141]
