# 变更决策与风险评估手册

本手册依据当前实现判断影响，不提供生产故障发生率或合规结论。复杂度分级是对涉及业务域、外部依赖和状态迁移的评估，不能替代排期估算。

## 高耦合业务枢纽

| 枢纽 | 同时影响的业务 | 评审重点 | 依据 |
| --- | --- | --- | --- |
| 项目及成员授权 | 导航、会话创建、共享控制、文件、上传、自动化负责人、远端委派 | 拆清自己的会话、共享会话、上传与协作者权限，核对三端提示和服务端资格 | [ref: internal/workspace/management.go:447] [ref: internal/workspace/preferences.go:122] [ref: internal/workspace/federation_agents.go:227] |
| 会话及回合身份 | 发送、排队、停止、审批、历史、参与者、通知、自动化及远端任务 | 不能只新增显示状态；必须维护旧回合晚到结果、操作者归属和当前请求关联 | [ref: internal/model/session.go:32] [ref: internal/workspace/composer_api.go:313] [ref: internal/workspace/server.go:1176] |
| 原生会话与主机文件 | 历史、改名、归档、删除、分叉、工作目录、项目外引用 | 同时考虑 Spool 记录和工具原生记录；历史失效也可能影响文件引用授权 | [ref: internal/workspace/session_archive.go:64] [ref: internal/workspace/session_delete.go:44] [ref: internal/workspace/session_external_files.go:175] |
| Issue 共享台账与认领归属 | 定时处理、标签并发、失败恢复、负责人续办、PR 核验 | 不可用固定超时直接抢占；运行结束、释放占用、交付完成必须保持独立 | [ref: internal/issues/ledger.go:252] [ref: internal/workspace/issues_scheduler.go:332] [ref: internal/workspace/issues_followup.go:17] |
| 服务器身份与方向信任 | 联邦登录、映射账号、撤销传播、远端 AI、部分中继路径 | 用户送出范围和项目接收范围分别评审，兼顾离线复核和旧消息到达 | [ref: internal/workspace/federation_trust.go:155] [ref: internal/workspace/federation_trust.go:192] [ref: internal/workspace/federation_lifecycle.go:146] |
| Wiki 版本、文件集合和修订摘要 | 阅读、历史比较、AI 维护、用户表达约定及三端窗口 | 先保存完整快照再发布指针；区分内容校验与摘要一致；修订摘要按项目成员共享边界筛选 | [ref: internal/wiki/reader.go:248] [ref: internal/wiki/reader.go:309] [ref: skills/business-wiki/references/content-revision.md:7] |

## 当前业务限制与风险

| 编号 / 级别 | 现状及其业务影响 | 管理建议 | 溯源 |
| --- | --- | --- | --- |
| R01 / 高 | AI 待发队列只存在主机进程内存，重启可能丢失；每会话最多 20 条 | 若承诺无人值守或可靠排程，应先定义持久队列、重启恢复和取消口径 | [ref: internal/workspace/message_queue.go:17] [ref: internal/workspace/message_queue.go:32] |
| R02 / 高 | 人员私信无服务端历史归档，群关系是临时的；实时队列接纳不等于已读 | 不用它承载必须留痕或必达的审批意见、公告；如扩展，先定义留存和回执 | [ref: internal/workspace/direct_messages.go:50] [ref: internal/workspace/direct_messages.go:75] [ref: internal/workspace/direct_messages.go:104] |
| R03 / 高 | 联邦资格正常十分钟复核，网络失败有最长 24 小时离线新鲜度窗口，撤销传播可能延迟 | 在可用性与撤销时效之间明确取舍；对高敏项目决定是否需要更短窗口或离线拒绝策略 | [ref: internal/workspace/federation_store.go:75] [ref: internal/workspace/auth.go:52] [ref: internal/workspace/federation_lifecycle.go:102] |
| R04 / 中 | 自动化执行约定固定从 `dev` 开始并以其为 PR 目标，分支和工作副本命名也固定 | 接入默认分支不同的仓库前先改成明确可配置的项目策略 | [ref: internal/workspace/issues_prompt.go:67] [ref: internal/workspace/issues_prompt.go:73] [ref: internal/workspace/issues_scheduler.go:281] |
| R05 / 高 | 隔离副本创建、测试通过后再推送、禁止自动合并等部分约束通过给 AI 的执行约定落实；后端独立核验 PR 状态，但不等于独立验证每项测试都通过 | 对交付质量有强保证时，结合外部必需检查及可验证验收条件；不能只看 AI 摘要或 PR 已存在 | [ref: internal/workspace/issues_prompt.go:68] [ref: internal/workspace/issues_prompt.go:71] [ref: internal/workspace/issues_state.go:129] |
| R06 / 中 | 项目产生会话后不允许更换目录 | 主机迁移或仓库重组前规划新项目、历史归属和文件访问迁移，避免把改目录视为普通设置项 | [ref: internal/workspace/management.go:482] |
| R07 / 中 | 通知队列 128 条、事件五分钟有效、单次发送十秒，在已检查投递链路中未发现持久必达重试 | 需要工作流催办时新增可查询待办和升级提醒，通知到达不能作为审批时限起点的唯一证据 | [ref: internal/workspace/web_push.go:275] [ref: internal/workspace/web_push.go:328] [ref: internal/workspace/web_push.go:510] |
| R08 / 中 | 在已检查的人工请求等待逻辑中未发现统一业务超时策略，停止或服务关闭才取消其等待；等待时仍占有运行回合和可能的自动化槽位 | 定义负责人值守、超时拒绝、转交或提醒政策，再评估执行与恢复联动 | [ref: internal/workspace/composer_api.go:274] [ref: internal/workspace/issues_scheduler.go:332] |
| R09 / 中 | 选择的默认执行权限按项目和 AI 工具共享，不是每位用户自己的偏好；获资格操作者的选择可影响同项目后续工作 | 权限模式产品设计要明确作用范围、提示与变更记录，不能包装为个人外观偏好 | [ref: internal/workspace/permission_preferences.go:10] [ref: internal/workspace/composer_api.go:177] [ref: internal/workspace/composer_api.go:223] |
| R10 / 高 | 原生 AI 工具同时提供历史、元数据、模型与许可目录，升级或原生文件不可用会影响多项业务 | 将工具版本兼容与历史迁移作为发布评审项目，区分暂不可读与记录不存在 | [ref: internal/workspace/server.go:717] [ref: internal/workspace/composer_api.go:128] [ref: internal/workspace/session_archive.go:64] |
| R11 / 中 | 聊天附件与项目上传的上限分别为六个 / 单个 4 MiB / 总 16 MiB，以及单个 64 MiB；桌面文件入口另有规则 | 扩大文件能力时逐入口评审，并核对三端选择器、错误提示及服务端限制 | [ref: internal/workspace/attachments.go:26] [ref: internal/workspace/project_upload.go:14] [ref: internal/workspace/remote_desktop.go:128] |
| R12 / 中 | Wiki 写入互斥、业务事实校验、发布及可共享摘要筛选仍由 AI 按约定执行；阅读器已能复核选中快照摘要，但不能验证事实或自动脱敏。旧版兼容字段若含私聊信息，阅读端仍可能展示 | 发布前检查共享摘要、运行记录和成功指针；不要将回合完成或“可打开”当作内容验收。旧版敏感记录需单独评审，不因升级自动清理不可变历史 | [ref: internal/builtinskills/wiki.go:50] [ref: internal/wiki/reader.go:309] [ref: skills/business-wiki/references/content-revision.md:7] [ref: web/src/wiki/reader.tsx:1213] |
| R13 / 中 | 生成可选其他独立目录，阅读器固定默认目录；选中产物最多 256 文件、单文件 2 MiB、合计 16 MiB，编码响应还另限 16 MiB；大规模历史摘要也占响应预算 | 自定义目录或知识库扩容前确认阅读入口、分页和预算；不能只扩大生成范围便承诺各端可读 | [ref: skills/business-wiki/SKILL.md:51] [ref: internal/wiki/reader.go:21] [ref: internal/wiki/reader.go:22] [ref: internal/workspace/project_plugins.go:75] |
| R14 / 中 | 历史文档源码按钮打开当前文件；图谱比较仍可能把关系数组重排列为修改，界面没有自动区分证据更新与业务规则变化 | 决策时结合两版源码基线和变化说明核实；旧未提交源码不可恢复时保留未知，不把图谱修改数当成功能改动数 | [ref: internal/workspace/project_plugins.go:41] [ref: web/src/wiki/reader.tsx:903] [ref: web/src/wiki/model.ts:230] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeWikiReader.java:378] |

限额和默认值来自现有实现，风险级别及管理建议属于分析判断。当前已交付随应用发布的 Wiki 项目插件；第三方安装、其他插件或频道规划未计为现有能力。[ref: internal/workspace/project_plugins.go:22] [ref: web/src/project-plugin.ts:3]

## 常见改造场景评估

| 后续业务诉求 | 复杂度 | 主要影响范围 | 决策前应确定的口径 | 依据 |
| --- | --- | --- | --- | --- |
| 增加多级审批、转交、超时催办 | 高 | 身份授权、AI 执行、协作通知、远端人工干预 | 谁是有效决定人；一份决定是否足够；回合停止后审批是否失效；审计与超时如何恢复 | [ref: internal/workspace/composer_api.go:306] [ref: internal/workspace/federation_agents.go:171] |
| 增加第三种 AI 工具或切换模型服务 | 高 | 模型目录、权限发现、审批、历史、原生命令、分叉、三端选择器 | 历史可迁移范围、默认许可、能力降级和兼容版本；不能只添加一个名称 | [ref: internal/model/session.go:3] [ref: internal/model/permissions.go:26] [ref: internal/workspace/session_conversion.go:87] |
| 向无人值守团队交付扩展自动化 | 高 | 调度、任务台账、负责人、文件工作副本、GitHub 验收、通知 | 默认分支、标签并发、失败恢复、测试验收依据、交付完成率定义、等待人工的处理时限 | [ref: internal/workspace/issues_scheduler.go:95] [ref: internal/workspace/issues_state.go:139] [ref: internal/workspace/issues_prompt.go:67] |
| 新增离线消息、长期群组与合规留存 | 高 | 人员消息、成员生命周期、通知、账号撤销、三端同步 | 保存多久、谁可查询和删除、离线投递与已读定义、退出或移除成员后能否看历史 | [ref: internal/workspace/direct_messages.go:50] [ref: internal/workspace/direct_messages.go:75] [ref: internal/workspace/auth.go:95] |
| 新增服务器或调整远端接入范围 | 中；更换身份或收紧离线窗口为高 | 信任方向、来源用户、目标项目、网络路线、远端 AI 及撤销 | 身份是否延续、谁可访问、许可默认值、现有会话如何处理、网络中断是否继续放行 | [ref: internal/workspace/federation_trust.go:155] [ref: internal/workspace/federation_trust.go:192] [ref: internal/workspace/federation_lifecycle.go:146] |
| 假设场景：自定义 Wiki 目录、超大知识库或第三方项目插件 | 高 | 项目授权、目录选择、快照读取、响应预算、三端窗口、源码依据和历史比较 | 插件能读写什么、分发与升级方式、目录及分页策略、摘要和共享内容如何验收；当前缺少完整需求和容量测量 | [ref: internal/workspace/project_plugins.go:22] [ref: internal/wiki/reader.go:21] [ref: web/src/project-plugin.ts:3] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeProjectPlugins.java:9] |

## 三端变更影响判断

涉及会话状态、权限、审批、文件限制和远程调用时，应同时核对共享 Desktop/Web 界面、Desktop 本机能力与 Android 独立原生实现；不能只修改共享页面即宣布三端完成。只改主机调度配置时，重点验证任务会话在三端的展示与控制语义，不要求在手机复制主机管理页。设备来源和后台提醒继续保留平台差异。[ref: internal/workspace/server.go:756] [ref: android/app/src/main/java/com/cloudgeek/spool/android/MainActivity.java:4092] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeGitPanel.java:105] [ref: android/README.md:98]
