# 核心业务资产与状态

## 业务对象关系

一个用户可通过成员授权加入多个项目；项目包含会话，会话包含多次执行回合，回合可产生人工请求和操作记录。自动化 Issue 任务关联执行轮次、任务会话、工作副本与 PR；远端委派则把来源会话关联到目标主机的任务和会话。信任关系约束两个服务器之间允许的方向和范围。[ref: internal/workspace/store.go:55] [ref: internal/workspace/federation_store.go:21] [ref: internal/workspace/issues_scheduler.go:269]

```mermaid
erDiagram
    User["用户"]
    Membership["项目成员授权"]
    Project["项目"]
    Session["AI 会话"]
    Turn["执行回合"]
    Approval["人工请求"]
    Action["操作记录"]
    IssueTask["Issue 任务"]
    Run["自动化运行轮次"]
    PullRequest["代码审阅请求"]
    Server["服务器"]
    Trust["方向信任授权"]
    RemoteTask["远端委派任务"]
    WikiArtifact["项目 Wiki 文档与图谱"]
    WikiRevision["Wiki 版本快照"]
    User ||--o{ Membership : "获得"
    Project ||--o{ Membership : "分配"
    Project ||--o{ Session : "容纳"
    User |o--o{ Session : "归属"
    Session ||--o{ Turn : "接续"
    Turn ||--o{ Approval : "触发"
    Turn ||--o{ Action : "留存"
    Project ||--o{ IssueTask : "处理"
    IssueTask ||--o{ Run : "经历"
    IssueTask ||--o{ PullRequest : "关联"
    Run }o--o| Session : "关联"
    Server ||--o{ Trust : "维护"
    Session ||--o{ RemoteTask : "发起"
    RemoteTask }o--|| Server : "交付执行"
    RemoteTask }o--|| Session : "绑定目标会话"
    Project ||--o{ WikiArtifact : "保存知识产物"
    WikiRevision }o--|{ WikiArtifact : "留存受管理产物"
```

这是业务关系图，不是存储结构承诺：人工请求和部分实时状态保存在运行内存中，Issue 台账和原生会话还在独立文件中；一条自动化运行记录可能在尚未选到任务会话前就失败。[ref: internal/workspace/composer_api.go:238] [ref: internal/workspace/issues_scheduler.go:183] [ref: internal/workspace/issues_scheduler.go:197] [ref: internal/workspace/server.go:715]

Wiki 产物和版本快照是项目目录中的文件，版本通过父版本关联；它们不是新增的会话数据库记录。图中的“留存”表示每版保存完整文档字节，同名文档可出现在多个版本中。根状态的进行中/完成与运行记录的完成/失败/无变化是维护结果，不能当作 AI 会话执行状态；本页仍只绘制原有五类核心状态机，维护分支见 [Wiki 流程](../flows/wiki-lifecycle.md)。[ref: skills/business-wiki/references/version-history.md:5] [ref: skills/business-wiki/references/version-history.md:20] [ref: skills/business-wiki/references/version-history.md:60]

## 一、项目可用状态

```mermaid
stateDiagram-v2
    state "可访问候选项目" as Active
    state "已归档项目" as Archived
    [*] --> Active: "管理者建立未归档项目"
    Active --> Archived: "管理者保存为归档"
    Archived --> Active: "管理者恢复为未归档"
```

项目的实际字段是是否归档；图中的“候选”强调还须通过启用账号和成员资格判断。归档不删除磁盘目录；恢复项目也不绕过账号、会话归档与本地历史可见性判断。[ref: internal/workspace/management.go:50] [ref: internal/workspace/management.go:493] [ref: internal/workspace/management.go:547] [ref: internal/workspace/management.go:561]

## 二、会话当前执行状态

```mermaid
stateDiagram-v2
    state "就绪" as Ready
    state "运行中" as Running
    state "本回合完成" as Completed
    state "本回合失败" as Failed
    state "已停止" as Stopped
    state "服务重启导致中断" as Interrupted
    [*] --> Ready: "新建会话"
    Ready --> Running: "接纳首次任务"
    Running --> Completed: "执行正常返回并保存"
    Running --> Failed: "执行或保存失败"
    Running --> Stopped: "停止或执行取消"
    Running --> Interrupted: "重启恢复遗留运行状态"
    Completed --> Running: "用户继续或启动下一条待发消息"
    Failed --> Running: "用户重新提交"
    Stopped --> Running: "用户继续"
    Interrupted --> Running: "用户继续"
```

状态对应就绪、运行中、完成、失败、停止、中断六种执行结果；会话可反复进入新回合。等待人工审批仍属于运行中；“完成”只表示当前回合结束，不代表 Issue 已交付，也不代表文件已提交。[ref: internal/model/session.go:21] [ref: internal/workspace/store.go:349] [ref: internal/workspace/server.go:1382] [ref: internal/workspace/store.go:852] [ref: internal/workspace/composer_api.go:254]

会话归档、删除和项目归档是另外的可见性或维护动作，不应新增成上述执行状态。旧回合晚到结果也不能覆盖已经开始的新回合。[ref: internal/workspace/session_archive.go:64] [ref: internal/workspace/session_delete.go:57] [ref: internal/workspace/server.go:1174]

## 三、人工请求生命周期

```mermaid
stateDiagram-v2
    state "等待有权人员处理" as Pending
    state "已批准或已提交回答" as Accepted
    state "已拒绝或用户选择取消" as Rejected
    state "执行取消或服务关闭" as Cancelled
    [*] --> Pending: "当前运行回合产生请求"
    Pending --> Accepted: "有效决定先保存操作者记录再交付"
    Pending --> Rejected: "保存拒绝类决定并交付"
    Pending --> Cancelled: "执行上下文取消或服务关闭"
    Accepted --> [*]: "移除待处理请求"
    Rejected --> [*]: "移除待处理请求"
    Cancelled --> [*]: "移除待处理请求"
```

这些是业务生命周期标签，不是新增的持久状态枚举。请求在运行内存中等待，决定保存为回合操作记录；字段校验或记录失败时仍待处理，重复或旧回合决定被拒绝。在已检查的等待逻辑中未发现统一自动到期批准规则，服务重启也不会恢复原请求等待对象。[ref: internal/workspace/composer_api.go:238] [ref: internal/workspace/composer_api.go:264] [ref: internal/workspace/composer_api.go:306] [ref: internal/model/permissions.go:113]

## 四、Issue 任务交付状态

```mermaid
stateDiagram-v2
    state "待处理" as Open
    state "处理中或等待恢复" as Processing
    state "存在开放 PR，等待审阅" as Review
    state "Issue 已关闭" as Closed
    [*] --> Open: "发现未关闭且未有交付的 Issue"
    Open --> Processing: "台账认领并登记执行归属"
    Processing --> Processing: "失败保留进度或后续恢复"
    Processing --> Open: "任务明确放弃且清空认领信息"
    Open --> Review: "远端核验存在开放 PR"
    Processing --> Review: "远端核验存在开放 PR"
    Open --> Closed: "远端核验 Issue 关闭"
    Processing --> Closed: "远端核验 Issue 关闭"
    Review --> Closed: "远端核验 Issue 关闭"
    Review --> Processing: "无开放 PR 且仍有执行记录"
    Review --> Open: "无开放 PR 且无执行记录"
    Closed --> Open: "重新打开且无开放 PR 或执行记录"
    Closed --> Review: "重新打开且仍有开放 PR"
    Closed --> Processing: "重新打开且仍有可恢复执行记录"
```

任务实际状态分别为待处理、处理中、有开放 PR、Issue 关闭。远端快照同步优先判断 Issue 关闭，其次开放 PR，再判断执行记录；PR 已合并不等于 Issue 必然关闭。放弃须清空归属和工作定位，保留历史，并由系统校验合并。[ref: internal/issues/ledger.go:135] [ref: internal/issues/ledger.go:193] [ref: internal/issues/task.go:62] [ref: internal/workspace/issues_prompt.go:71]

每次自动化运行另有运行中、结束、失败三种结果；没有候选 Issue 也能结束一轮，不能把“本轮结束”计入 Issue 交付完成率。[ref: internal/workspace/issues_scheduler.go:183] [ref: internal/workspace/issues_scheduler.go:229]

## 五、单方向服务器信任

```mermaid
stateDiagram-v2
    state "无此方向授权" as None
    state "申请待处理" as Pending
    state "本端已建立此方向授权" as Granted
    state "申请被拒绝" as Rejected
    state "申请已过期" as Expired
    state "此方向已撤销" as Revoked
    [*] --> None
    None --> Pending: "提交或接收有效申请"
    Pending --> Granted: "本端批准或本端核验批准回执"
    Pending --> Rejected: "管理者拒绝或收到拒绝回执"
    Pending --> Expired: "申请超过有效期"
    Pending --> Revoked: "有效撤销先于回执确认到达"
    Granted --> Revoked: "本端撤销或接收对端有效撤销"
    Rejected --> Pending: "重新申请"
    Expired --> Pending: "重新申请"
    Revoked --> Pending: "重新申请并重新核验"
```

图按本端单个方向表达，申请、授权与撤销同步是不同记录；“过期”是申请无效的业务描述，不能当作已建立授权的期限。目标可先批准，来源稍后确认回执，因此两端界面可能短暂不同步。已撤销方向的旧回执或旧撤销通知不能覆盖后来新授权。[ref: internal/workspace/federation_trust.go:550] [ref: internal/workspace/federation_trust.go:623] [ref: internal/workspace/federation_trust.go:749] [ref: internal/workspace/federation_trust_revocation.go:181]

## 关键状态口径对照

| 用户看到的事实 | 可以证明什么 | 仍需核实什么 |
| --- | --- | --- |
| AI 本回合完成 | 本次执行正常结束 | 文件验证、提交、PR 和 Issue 是否完成 [ref: internal/workspace/server.go:1382] [ref: internal/workspace/issues_state.go:129] |
| 自动化本轮结束 | 本轮运行收尾完成 | 是否领到 Issue、是否仍处理中 [ref: internal/workspace/issues_scheduler.go:186] [ref: internal/workspace/issues_scheduler.go:229] |
| 有开放 PR | 存在可审阅的交付入口 | 是否通过审阅、是否合并、Issue 是否关闭 [ref: internal/issues/ledger.go:224] |
| 设备已配对 | 设备获得主机接入资格 | 人员是否登录且具备项目访问权 [ref: relay/devices.go:346] [ref: internal/workspace/server.go:287] |
| 本端信任已撤销 | 本地对应方向不再放行 | 对端是否已收到撤销同步 [ref: internal/workspace/federation_trust_revocation.go:145] [ref: internal/workspace/federation_trust.go:129] |
| Wiki 已发布成功版本 | 完整快照已保存、根状态指向该版本 | 图谱的未知项、未提交源码以及后续源码变化；AI 回合结束本身不足以证明发布 [ref: skills/business-wiki/references/version-history.md:60] [ref: skills/business-wiki/SKILL.md:324] |
