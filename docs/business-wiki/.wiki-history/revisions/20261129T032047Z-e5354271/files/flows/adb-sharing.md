# 手机配对、共享到主机与停止

## 流程概述

用户通过支持 USB 的浏览器连接手机，或在 Android 应用中配对无线调试，将手机的调试连接共享给工作主机。主机和人员须分别获许可，手机端保留明确的选择和停止入口。[ref: web/src/adb-usb.ts:1] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeAdbSettings.java:81] [ref: internal/workspace/adb_bridge.go:70]

```mermaid
flowchart TD
    start["用户选择共享手机"] --> available{"主机已开启、用户获许可且工具可用？"}
    available -->|"否"| refuse["提示缺少授权、主机关闭或工具缺失"]
    available -->|"是"| mode{"采用哪种设备接入？"}
    mode -->|"浏览器 USB"| usb["用户选择并授权 USB 设备"]
    mode -->|"Android 无线调试"| pair["手机启用无线调试并按需输入配对码"]
    usb --> hello["在十秒握手内核对来源和当前登录"]
    pair --> hello
    hello --> valid{"主机、人员及许可代次仍有效？"}
    valid -->|"否"| close["停止连接并清理当前共享"]
    valid -->|"是"| attach["把设备连接接入主机调试服务"]
    attach --> use["主机工具可按设备标识使用手机"]
    use --> watch["持续检查授权、连接与用户停止操作"]
    watch --> ended{"任一许可失效或用户停止？"}
    ended -->|"是"| close
    ended -->|"否"| use
```

## 关键节点

1. 查询可用性区分用户未授权、主机未开启、主机缺少调试工具三种原因，帮助用户找到正确处理者。[ref: internal/workspace/adb_bridge.go:70]
2. 浏览器 USB 与 Android 无线调试是两种设备来源，业务目的相同。Android 提示先在手机开发者选项进入无线调试配对；共享通知必须可用，便于随时停止。[ref: web/src/adb-usb.ts:1] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeAdbSettings.java:123] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeAdbSettings.java:131]
3. 连接先检查请求来源、主机开关和用户许可；初次握手十秒内须提供正确登录校验信息，并声明配对还是接入设备。[ref: internal/workspace/adb_bridge.go:90] [ref: internal/workspace/adb_bridge.go:128]
4. 配对请求仅进行配对交换，接入请求才把设备连接交给主机并取得标识；AI 或人员后续通过主机已有工具使用它。[ref: internal/workspace/adb_bridge.go:182] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeAdbSettings.java:81]
5. 系统订阅授权变化并每五秒复核，比较主机及用户许可代次；先撤销再立即重开仍会结束旧连接，防止旧共享在重新授权后复活。[ref: internal/workspace/adb_bridge.go:144]
6. 手机用户可从共享界面或 Android 持续通知停止；退出、服务关闭及资格失效也会取消服务端连接并收尾。[ref: android/app/src/main/java/com/cloudgeek/spool/android/AdbShareService.java:28] [ref: internal/workspace/adb_bridge.go:118] [ref: internal/workspace/adb_bridge.go:174]

## 异常、逆向与兜底

握手、配对和授权失败不会放行共享；网络或设备侧失败会结束本次连接。需要恢复时重新检查当前服务器与手机配对条件，再由用户发起共享，不能把关闭许可后重新打开视为恢复旧连接。系统不会记录配对码和会话校验信息到日志。[ref: internal/workspace/adb_bridge.go:128] [ref: internal/workspace/adb_bridge.go:145] [ref: internal/workspace/adb_bridge.go:182]
