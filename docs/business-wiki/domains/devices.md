# 远程桌面与设备共享

## 业务目标

在用户明确连接和管理员分别授权的前提下，把主机桌面或用户手机提供给远端工作流程。[ref: internal/workspace/remote_desktop.go:29] [ref: internal/workspace/adb_bridge.go:95]

## 功能能力清单

| 功能名称 | 触发方式 | 适用角色 | 业务目的 | 涉及核心数据 | 关联流程文档 |
| --- | --- | --- | --- | --- | --- |
| 安装并启用远程桌面助手、授予人员权限 | 主机管理操作 | 主机管理者 | 开放受控桌面能力 [ref: internal/workspace/remote_desktop.go:275] [ref: internal/workspace/management.go:295] | 主机设置、账号许可、助手状态 | [远程桌面](../flows/remote-desktop.md) |
| 显式连接桌面及音视频、文件能力 | 用户操作 | 获桌面许可的用户 | 远程操控工作主机 [ref: internal/workspace/remote_desktop.go:31] [ref: internal/workspace/remote_desktop.go:128] | 登录、桌面连接许可、活动连接 | [远程桌面](../flows/remote-desktop.md) |
| 主动断开或管理员断开某用户桌面 | 用户或管理员操作 | 连接用户、主机管理者 | 结束当前连接并阻止旧连接自动恢复 [ref: internal/workspace/remote_desktop.go:81] [ref: internal/workspace/remote_desktop.go:319] | 桌面连接许可、账号 | [远程桌面](../flows/remote-desktop.md) |
| 启用主机 ADB 能力及用户许可 | 主机管理操作 | 主机管理者 | 决定谁可共享手机到主机 [ref: internal/workspace/adb_bridge.go:199] [ref: internal/workspace/management.go:298] | 主机开关、用户许可 | [手机共享](../flows/adb-sharing.md) |
| 浏览器 USB 手机共享 | 用户选择设备并授权 | 支持 USB 接入的浏览器用户 | 把连接浏览器的手机提供给主机调试工具 [ref: web/src/adb-usb.ts:1] [ref: internal/workspace/adb_bridge.go:188] | 用户许可、设备连接 | [手机共享](../flows/adb-sharing.md) |
| Android 无线配对与本机手机共享 | 用户开启无线调试并输入配对码 | 获授权的 Android 用户 | 将当前手机共享给选定主机并保持可停止提示 [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeAdbSettings.java:123] [ref: android/app/src/main/java/com/cloudgeek/spool/android/AdbShareService.java:28] | 手机配对、共享连接、持续通知 | [手机共享](../flows/adb-sharing.md) |

## 核心业务规则与限制

- 桌面许可绑定用户及当前登录，用户须显式连接；普通页面重试不能重新创建已被断开的连接许可。[ref: internal/workspace/remote_desktop.go:29] [ref: internal/workspace/remote_desktop.go:54] [ref: internal/workspace/remote_desktop.go:70]
- 远程桌面转发只开放列举的页面、连接、状态和文件入口；用户许可和有效登录持续复核。连接闲置许可的十分钟清理发生在创建新许可时，不应描述成严格十分钟自动踢人。[ref: internal/workspace/remote_desktop.go:47] [ref: internal/workspace/remote_desktop.go:128] [ref: internal/workspace/remote_desktop.go:199]
- 手机共享要求主机功能开启、用户许可开启、主机调试工具可用；建立连接还要核对请求来源和登录校验信息，首次握手限时十秒。[ref: internal/workspace/adb_bridge.go:70] [ref: internal/workspace/adb_bridge.go:90] [ref: internal/workspace/adb_bridge.go:128]
- 手机共享每五秒及授权变更时复核资格；系统保留撤销代次，短时间关掉又打开许可也不会让旧连接继续使用。[ref: internal/workspace/adb_bridge.go:39] [ref: internal/workspace/adb_bridge.go:144]
- 手机端配对与连接是两步；共享结束会释放当前连接。Android 要求共享通知可用，用户可以从持续通知停止共享。[ref: internal/workspace/adb_bridge.go:185] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeAdbSettings.java:81] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeAdbSettings.java:131]

## 三端口径

桌面连接与许可检查已纵向复核；第三方桌面助手内部如何处理上传、文件保留和失败恢复未深度拆解。图谱中的桌面连接功能标为 `partial`，其文件规则不能从项目上传或聊天附件规则推定。[ref: internal/workspace/remote_desktop.go:128] [ref: internal/workspace/remote_desktop.go:180]

桌面服务来自主机，Android 也通过显式连接取得桌面许可。手机共享保留有意差异：浏览器侧通过 USB，Android 通过本机无线调试及持续通知。不可承诺任意浏览器都支持 USB，也不可把共享手机描述成在手机上运行 AI 服务。[ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeDesktopConnection.java:48] [ref: web/src/adb-usb.ts:1] [ref: android/README.md:3] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeAdbSettings.java:123]
