# 中继注册、设备配对与撤销

## 流程概述

主机管理者注册中继并生成邀请，设备用户扫描或录入后核对主机身份，管理者再核对设备指纹并批准；设备取得接入资格后仍要登录 Spool。可选的中继 Web 发布走浏览器入口，不等同于原生设备配对。[ref: internal/workspace/relay.go:267] [ref: android/README.md:19] [ref: internal/workspace/server.go:183]

```mermaid
flowchart TD
    setup["管理者注册并启用主机中继"] --> invite["生成五分钟单设备邀请"]
    invite --> client["设备核对中继地址及主机身份后提交申请"]
    client --> valid{"邀请有效且未绑定另一设备？"}
    valid -->|"否"| rescan["拒绝配对，申请新邀请"]
    valid -->|"是"| pending["主机展示待批准设备与指纹"]
    pending --> decide{"管理者批准？"}
    decide -->|"否或已过期"| rescan
    decide -->|"是"| save{"设备许可持久保存成功？"}
    save -->|"否"| rollback["恢复原许可集合并反馈失败"]
    save -->|"是"| paired["设备取得接入资格"]
    paired --> login["用户通过普通 Spool 账号登录"]
    login --> access["按账号及项目授权使用工作区"]
    access --> revoke["管理者撤销设备"]
    revoke --> close["保存撤销并关闭该设备连接"]
```

## 关键节点

1. 主机完成中继注册、建立外连，并为已配对设备提供中继和局域网入口；中继故障时主机有重连机制。局域网发现只提示地址，不能代替主机身份核对。[ref: internal/workspace/relay.go:153] [ref: relay/host.go:178] [ref: android/README.md:37]
2. 一次邀请有效五分钟，仅一个设备请求可占用；新邀请替换未完成邀请。请求和邀请只在本次服务运行中保存，设备获批准后的许可才持久化。[ref: relay/devices.go:21] [ref: relay/devices.go:55] [ref: relay/devices.go:153] [ref: relay/devices.go:437]
3. 批准时核对请求标识与期限，设备数量不得超过 256。保存失败时恢复先前许可集合；批准结果在原邀请期限内保留给该设备领取。[ref: relay/devices.go:190]
4. 配对后仅放行设备接入，工作区仍检查登录和项目授权。原生设备与浏览器 Web 发布是不同准入路径，Web 发布开关也单独控制。[ref: relay/devices.go:346] [ref: internal/workspace/server.go:287] [ref: internal/workspace/management.go:547] [ref: internal/workspace/relay.go:52]
5. 撤销先保存设备集合，再关闭该设备全部跟踪连接；若保存撤销失败，则恢复许可并报错，不能把界面点击当作撤销成功。[ref: relay/devices.go:223]

## 异常、逆向与兜底

过期、拒绝或被其他设备占用的邀请需要重新生成，重启后未完成配对也需重来。中继注册被服务端拒绝有专门停用处理，应修复注册状态后恢复；普通网络断线可以重连，但这不改变账号授权。设备撤销与账号退出是两类动作，撤销一台设备并不等于禁用该用户在所有设备上的账号。[ref: relay/devices.go:551] [ref: relay/devices.go:55] [ref: internal/workspace/relay.go:205] [ref: internal/workspace/auth.go:89]
