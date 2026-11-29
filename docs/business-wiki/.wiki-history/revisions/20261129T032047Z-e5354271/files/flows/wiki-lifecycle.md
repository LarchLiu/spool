# 项目 Wiki 维护、修订与版本发布

## 流程概述

会话操作者从 Wiki 二级菜单选择创建、更新、修订、重新生成、询问或评估，选择只填入草稿，发送后由主机上的 AI 工具执行。写入产物保存在项目 Wiki 目录，阅读与版本比较另有[独立只读入口](wiki-reading.md)。[ref: web/src/slash-commands.ts:29] [ref: web/src/main.tsx:2003] [ref: internal/builtinskills/wiki.go:24]

```mermaid
flowchart TD
    menu["选择 Wiki 操作并补全草稿"] --> send["发送并检查会话控制权及工具条件"]
    send --> valid{"操作及必填内容有效？"}
    valid -->|"否"| reject["提示修正"]
    valid -->|"是"| inject["提供本次任务说明、版本与修订约定"]
    inject --> mode{"是否写入 Wiki？"}
    mode -->|"询问或评估"| read["读取文档与历史，必要时回查源码后回答"]
    mode -->|"创建、更新、修订或重新生成"| existing{"修订时已有 Wiki？"}
    existing -->|"否"| missing["提示先创建，不擅自建库"]
    existing -->|"是或其他写入操作"| lock{"可取得排他写入资格？"}
    lock -->|"否"| busy["报告占用，保留原产物"]
    lock -->|"是"| preserve["核对成功历史，必要时留存工作副本并登记运行"]
    preserve --> clarify{"修订在改写前确需澄清？"}
    clarify -->|"是"| awaitInput["保存可共享摘要并释放锁等待；恢复时重新核对"]
    awaitInput --> lock
    clarify -->|"否"| progress["记录进行中，保留上次成功指针"]
    progress --> analyze["分析源码或修订要求，更新文档与图谱"]
    analyze --> check{"全套产物及源码一致性通过？"}
    check -->|"否"| failed["保留未完成状态与旧指针"]
    check -->|"是"| unchanged{"有效更新且内容、范围、基线及要求均未变？"}
    unchanged -->|"是"| noop["只记无变化检查，沿用原版"]
    unchanged -->|"否，包括仅新增修订结果"| snapshot["保存完整候选快照并重新核对"]
    snapshot --> publish["完成快照后一次替换根状态发布"]
    publish --> finish["完成运行记录并释放锁"]
```

图中写入分支是内置执行约定，应用负责命令校验与说明注入，AI 执行者负责互斥、文件改写和发布。阅读器已有独立摘要检查，但不能替代生成时的规则核实或共享内容筛选。[ref: internal/builtinskills/wiki.go:50] [ref: skills/business-wiki/references/version-history.md:53] [ref: internal/wiki/reader.go:309]

## 六项操作与边界

| 操作 | 使用时机 | 结果与限制 | 依据 |
| --- | --- | --- | --- |
| 创建 | 首次建库 | 生成初始文档和版本；已有完整 Wiki 时提示更新或重新生成 | [ref: internal/builtinskills/wiki.go:25] |
| 更新 | 源码变化 | 有效基线时比较变更；前次源码含未提交内容或基线失效时全量核对；真正无变化只登记检查 | [ref: internal/builtinskills/wiki.go:27] [ref: skills/business-wiki/SKILL.md:65] |
| 修订 | 调整事实、遗漏、术语或表达 | 必须已有 Wiki；只保存可共享的要求摘要与处理结果；即使只有修订记录变化也发布版本 | [ref: internal/builtinskills/wiki.go:29] [ref: skills/business-wiki/references/content-revision.md:17] |
| 重新生成 | 重查当前全范围 | 沿用已有范围，保留历史与用户文件，忽略增量跳过条件 | [ref: internal/builtinskills/wiki.go:34] |
| 询问 | 查规则、历史或版本差异 | 须有问题，默认只读，必要时回查源码，不创建运行或版本 | [ref: internal/builtinskills/wiki.go:36] |
| 评估 | 讨论需求影响 | 须有需求描述，核实流程、状态和三端影响，默认不改文件 | [ref: internal/builtinskills/wiki.go:41] |

## 关键节点与数据变化

1. **资格与材料校验。** 发送仍要求会话控制权、有效工具及材料；菜单不会自行执行，命令也不能绕过忙碌保护。修订、询问和评估在共享界面、Android 及主机入口都有必填检查。[ref: internal/workspace/server.go:758] [ref: internal/workspace/message_queue.go:444] [ref: web/src/slash-commands.ts:71] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeWikiCommands.java:51] [ref: internal/builtinskills/wiki.go:29]
2. **按请求追加内置资源。** 主机在原始输入校验后，为显式 Wiki 请求附加任务、版本和修订说明；不安装到工具目录、不改配置。普通后续输入不重复注入，但说明可能仍存在于工具原生历史中；相关自然语言补充可在同一修订任务继续。[ref: internal/agent/process.go:258] [ref: internal/builtinskills/wiki.go:50] [ref: internal/agent/user_text.go:170] [ref: skills/business-wiki/references/content-revision.md:14]
3. **保护更新前知识。** 沿用指定或已有独立目录，否则用默认目录；先确认成功快照可读，工作副本有编辑时原样导入留存。已登记成功历史损坏则停止，不能覆盖。进行中状态保留最后成功指针，供读者继续使用旧版。[ref: skills/business-wiki/SKILL.md:51] [ref: skills/business-wiki/SKILL.md:65] [ref: skills/business-wiki/references/version-history.md:53]
4. **修订任务独立于版本。** 尚未发布时更新当前运行摘要，发布后继续补充则建立新运行和新版本，沿用同一修订任务身份；正常父版本始终指向项目最新成功版。改写前确需澄清时可保存可共享摘要并释放锁，恢复时重查现场；已改写不能伪装成尚未开始。[ref: skills/business-wiki/references/content-revision.md:12] [ref: skills/business-wiki/references/content-revision.md:13] [ref: skills/business-wiki/references/content-revision.md:15]
5. **项目共享边界。** 不将聊天原话、私聊引用、敏感内容或澄清对话写入任何 Wiki 产物和记录。要求与源码不符时说明未采纳或部分采纳；持续适用的写作口径保存在完成状态，后续更新和重新生成继续读取。[ref: skills/business-wiki/references/content-revision.md:7] [ref: skills/business-wiki/references/content-revision.md:16] [ref: skills/business-wiki/references/content-revision.md:55]
6. **校验与发布。** 检查全套链接、图谱关系、源码引用与图表，再核对源码未变；保存完整候选文档、状态、摘要和说明，重读后移入不可覆盖的版本目录，最后一次替换根状态发布。仅新增可共享修订结果也产生记录版本，不能被无变化快捷路径跳过。[ref: skills/business-wiki/SKILL.md:266] [ref: skills/business-wiki/references/version-history.md:61] [ref: skills/business-wiki/references/content-revision.md:17]
7. **历史查询与比较。** AI 可按成功父链查询并结合运行记录解释失败、等待和无变化检查；阅读器展示成功父链和修订摘要，未完成运行另用会话询问。历史查看不恢复工作文件，具体方式见[版本指南](../history.md)。[ref: skills/business-wiki/references/version-history.md:76] [ref: internal/wiki/reader.go:214] [ref: skills/business-wiki/references/content-revision.md:17]

## 异常、逆向与兜底

无写入资格、旧快照损坏或留存失败时停止改写；校验失败或中断保留旧成功指针，工作文件可能已有部分变化。候选快照存在和 AI 回合完成均不足以证明发布成功，需核对根状态与运行记录；重试不自动删除旧锁或历史。回退须有明确请求，本流程没有自动回滚用户源码的授权。[ref: skills/business-wiki/SKILL.md:65] [ref: skills/business-wiki/SKILL.md:72] [ref: skills/business-wiki/references/version-history.md:63] [ref: skills/business-wiki/references/version-history.md:68]

## 客户端覆盖与证据边界

三端均有六项命令和参数校验；命令维护和修订属于 AI 按约定执行，图谱标为部分分析。阅读器已实现的只读、快照一致性检查及窗口差异见[阅读流程](wiki-reading.md)。本流程不把执行约定等同于后台独立强制验收。[ref: web/src/slash-commands.ts:29] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeWikiCommands.java:11] [ref: internal/builtinskills/wiki.go:50]
