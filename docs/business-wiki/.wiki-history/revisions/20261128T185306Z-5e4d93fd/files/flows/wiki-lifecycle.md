# 项目 Wiki 创建、更新与版本查询

## 流程概述

获会话控制权的成员从 `/` 菜单进入 Wiki，再选择创建、更新、重新生成、询问或评估变更。选择只填入命令草稿，发送后由当前主机上的 AI 工具执行；项目知识以文档、影响图谱及版本快照保存在项目 Wiki 目录。[ref: web/src/slash-commands.ts:29] [ref: web/src/main.tsx:2003] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeComposerCommands.java:168] [ref: internal/builtinskills/wiki.go:26]

```mermaid
flowchart TD
    menu["成员进入 Wiki 二级菜单并选择操作"] --> draft["填入草稿，按需补充问题或需求"]
    draft --> send["用户发送，检查会话控制权与工具条件"]
    send --> valid{"操作和必填内容有效？"}
    valid -->|"否"| reject["提示修正，不执行 Wiki 任务"]
    valid -->|"是"| inject["为本次请求提供内置任务说明与版本约定"]
    inject --> mode{"本次要写入 Wiki？"}
    mode -->|"询问或评估"| read["读取文档与快照，过期或未知时回查源码"]
    read --> answer["回答问题、历史差异或变更影响，不写新版本"]
    mode -->|"创建、更新或重新生成"| lock{"执行者能取得排他写入资格？"}
    lock -->|"否"| wait["报告占用，保留现有产物"]
    lock -->|"是"| preserve["登记运行，核对历史，必要时原样留存旧产物"]
    preserve --> progress["记录进行中，保留最后成功版本指针"]
    progress --> analyze["核对源码与范围，更新文档、关系图谱和证据"]
    analyze --> check{"产物校验及源码一致性检查通过？"}
    check -->|"否"| failed["记录失败或未完成，不推进成功版本"]
    check -->|"是"| unchanged{"已有有效版本且内容、范围、基线均未变化？"}
    unchanged -->|"是，且非重新生成或升级"| noop["只记录无变化检查，沿用原版本"]
    unchanged -->|"否"| snapshot["保存完整候选快照并重读核对摘要与元数据"]
    snapshot --> publish["先完成快照，再一次替换根状态发布成功版本"]
    publish --> finish["完成运行记录，展示变化说明并释放写入资格"]
```

写入分支描述的是 **skill 约定的执行流程**。当前应用负责菜单、请求校验与说明注入，没有独立 Wiki 服务替执行者完成锁定和验收；发现历史损坏须在改写前停止，不能把图中的每一步都视为服务端自动事务。[ref: internal/builtinskills/wiki.go:52] [ref: skills/business-wiki/SKILL.md:65] [ref: skills/business-wiki/references/version-history.md:51]

## 五项操作与边界

| 操作 | 使用时机 | 预期结果与限制 | 依据 |
| --- | --- | --- | --- |
| 创建 Wiki | 当前项目首次建库 | 分析范围并生成初始文档、图谱和首个成功版本；已有完整 Wiki 时提示更新或重新生成 | [ref: internal/builtinskills/wiki.go:26] |
| 更新 Wiki | 源码或知识内容变化 | 比较变更、更新相关内容并校验全套产物；基线无效或上次含未提交源码时全量复核 | [ref: internal/builtinskills/wiki.go:28] [ref: skills/business-wiki/SKILL.md:65] |
| 重新生成 | 需要重新分析当前全部范围 | 保留旧历史与用户维护文件，忽略增量跳过条件，校验后产生新版本 | [ref: internal/builtinskills/wiki.go:30] |
| 询问 Wiki | 了解规则、更新记录或版本差异 | 须填写问题，默认只读；可读取文档、快照并回查对应源码 | [ref: internal/builtinskills/wiki.go:35] |
| 评估变更 | 讨论需求影响 | 须填写需求描述，分析功能、流程、状态和客户端；默认不改文档或状态 | [ref: internal/builtinskills/wiki.go:40] |

## 关键节点

1. **先检查操作资格。** Wiki 沿用当前项目和会话，发送仍要求控制权、工具可用和有效权限选择。会话忙碌时的命令不能插入当前执行或当作普通待发消息；菜单选择也不会绕过发送按钮立即执行。[ref: internal/workspace/server.go:754] [ref: internal/workspace/server.go:858] [ref: internal/workspace/message_queue.go:444] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeComposerCommands.java:168]
2. **按本次请求提供任务说明。** 主机在原始输入校验后，读取随应用内置的标准 skill 及版本约定，再交给 AI；普通输入原样通过。说明要求只处理本次显式 Wiki 任务，禁止安装 skill 或修改 AI 工具配置。后续普通消息不重新注入，既有说明可能仍在工具原生历史中。[ref: resources.go:18] [ref: internal/agent/process.go:258] [ref: internal/builtinskills/wiki.go:16] [ref: internal/builtinskills/wiki.go:52]
3. **写入前保护旧知识。** 默认使用项目内已有的独立 Wiki 目录，否则使用 `docs/business-wiki/`；只管理本 skill 的产物。执行者先确认互斥、登记运行及核对上一成功快照。首次迁移旧文档时，原样保存旧文件和旧状态并标为未校验导入，不补造以往成功版本。[ref: skills/business-wiki/SKILL.md:51] [ref: skills/business-wiki/references/version-history.md:51]
4. **区分文档版本与源码基线。** Wiki 版本号独立于源码提交；每版保存完整文档字节、状态、摘要和变化说明。同一源码提交可有多个 Wiki 版本；含未提交源码时，文档可以还原，源码 SHA 本身不能还原那部分代码。[ref: skills/business-wiki/references/version-history.md:19] [ref: skills/business-wiki/references/version-history.md:49]
5. **校验后才发布。** 全套文档须通过链接、图谱字段/关系、源码引用和图表校验，并复核分析期间源码未变。执行者保存并校验候选快照，先完成版本目录，再一次替换根状态的完成标志和版本指针；根状态是唯一发布点。[ref: skills/business-wiki/SKILL.md:244] [ref: skills/business-wiki/references/version-history.md:60]
6. **从快照比较历史。** 默认比较当前成功版本与其父版本，展示业务摘要、文档增删改和图谱关系变化；导入留存、失败记录和无变化检查分别标识。查询不自动生成新版本，也不回滚工作文件，查看方法见[版本指南](../history.md)。[ref: skills/business-wiki/references/version-history.md:69] [ref: internal/builtinskills/wiki.go:35]

## 异常、逆向与兜底

无写入资格、旧成功快照损坏或旧内容无法留存时，应停止改写。执行失败或被中断时，当前工作文件可能已有部分变化，根状态继续指向上一成功版本；首次尚无成功版本则保持空指针。候选快照或 AI 的完成回复不能代替成功发布证据，重试前需先核对运行记录、占用与文件摘要，不自动删除旧锁或历史。[ref: skills/business-wiki/SKILL.md:65] [ref: skills/business-wiki/references/version-history.md:52] [ref: skills/business-wiki/references/version-history.md:64]

## 客户端覆盖与证据边界

Desktop/Web/PWA 使用共享菜单，Android 有独立原生菜单，五项操作、必填校验与返回上级的语义一致，Wiki 位于 Skills 分组之前。当前核实的是这些入口和主机按请求注入说明；写入互斥、快照校验与只读执行仍依赖 AI 遵守说明，图谱标为 `partial`。项目文件可承载产物阅读，独立阅读窗口与插件化尚未交付。[ref: web/src/main.tsx:1542] [ref: web/src/slash-commands.ts:87] [ref: web/src/main.tsx:3238] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeWikiCommands.java:11] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeComposerCommands.java:154] [ref: internal/builtinskills/wiki.go:52]
