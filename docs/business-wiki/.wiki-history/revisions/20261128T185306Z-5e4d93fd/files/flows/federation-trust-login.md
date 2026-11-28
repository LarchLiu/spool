# 服务器信任、跨服务器登录与撤销

## 流程概述

两台 Spool 主机先由管理者确认身份及信任方向，再配置允许送出的用户和接收的项目权限。用户从来源主机进入目标主机时，目标端兑换短期凭据，建立受控映射身份并持续复核。[ref: internal/workspace/federation_trust.go:155] [ref: internal/workspace/federation_trust.go:192] [ref: internal/workspace/federation.go:273]

```mermaid
flowchart TD
    apply["来源管理者核对目标身份并提交信任申请"] --> inbox{"目标接受申请且消息有效？"}
    inbox -->|"否"| denied["拒绝或等待重新申请"]
    inbox -->|"是"| decide["目标管理者核对来源并批准方向与项目范围"]
    decide --> receipt["来源核验回执并完成本方向授权"]
    receipt --> policy["限定可送出的用户与目标接收策略"]
    policy --> ticket["用户在来源申请一分钟登录凭据"]
    ticket --> redeem{"目标接受来源且能向来源兑换资格？"}
    redeem -->|"否"| loginfail["拒绝登录或提示来源不可用"]
    redeem -->|"是"| mapped["建立或更新映射账号与目标项目权限"]
    mapped --> session["建立目标登录，用户进入工作区"]
    session --> check["后台复核来源资格与撤销"]
    check --> result{"来源复核结果？"}
    result -->|"仍有效"| session
    result -->|"明确撤销"| revoke["撤销关联访问"]
    result -->|"网络暂不可用"| retry["限期内重试，超出离线窗口拒绝认证"]
    retry --> check
```

## 关键节点

1. 信任申请绑定双方身份、目标与有效期限；管理者批准时确认项目与返回路线，回执再由发起端核验。相同决定可重复确认，已决定申请不能直接改成另一种决定。[ref: internal/workspace/federation_trust.go:87] [ref: internal/workspace/federation_trust.go:550] [ref: internal/workspace/federation_trust.go:623]
2. 信任按方向成立，允许己方用户前往对方和接受对方用户不是同一个配置；双方互访需要分别建立对应方向。申请有效七天，已建立授权不随申请到期自动撤销。[ref: internal/workspace/federation_trust.go:155] [ref: internal/workspace/federation_trust.go:192] [ref: internal/workspace/federation_trust.go:749]
3. 来源端依据当前身份和目标规则签发短期凭据；目标兑换时须接受来源，并实时向来源核对。凭据期限为一分钟，不能作为长期登录密码重复使用。[ref: internal/workspace/federation.go:273] [ref: internal/workspace/federation.go:297] [ref: internal/workspace/federation_store.go:75]
4. 目标端建立或同步映射账号，再依据目标策略建立项目资格与登录；来源不可用时新兑换返回暂不可用，不能跳过核验。[ref: internal/workspace/federation.go:326] [ref: internal/workspace/federation.go:346]
5. 已有登录正常每十分钟复核；失败后按一分钟的重试间隔处理，最后成功复核超过 24 小时后不能继续认证。后台每 15 秒维护到期事项，不意味着所有身份每 15 秒跨网检查一次。[ref: internal/workspace/federation_store.go:75] [ref: internal/workspace/federation_lifecycle.go:50] [ref: internal/workspace/federation_lifecycle.go:102] [ref: internal/workspace/auth.go:52]
6. 来源退出或撤销会向对端传播，网络失败时保留重试事项；目标已撤销的关系不能被延迟到达的旧肯定答复重新建立。[ref: internal/workspace/federation_lifecycle.go:86] [ref: internal/workspace/federation_lifecycle.go:146]

## 异常、逆向与兜底

身份、签名、有效期或目标不匹配时拒绝；控制通道可使用公开加密地址、专用网络或绑定主机身份的中继路线。撤销时本地约束与对端同步是两件事，离线对端的完成时间不能承诺即时；管理者应查看待同步状态，需要恢复时重新建立有效授权，而不是重放过期申请。[ref: internal/workspace/federation.go:118] [ref: internal/workspace/federation_transport.go:71] [ref: internal/workspace/federation_trust.go:129] [ref: internal/workspace/federation_trust_revocation.go:302]
