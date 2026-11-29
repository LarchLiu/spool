# 更新记录与版本差异

本 Wiki 按 business-wiki **1.3.0** 维护，文档版本独立于源码提交，完整快照和运行记录随项目保存在本目录的隐藏历史目录中。查看不会生成版本，也不会恢复工作文件。[ref: skills/business-wiki/SKILL.md:52] [ref: skills/business-wiki/references/version-history.md:79]

## 本次更新与历史起点

首次接入历史时，最早的 25 份 Markdown、图谱和原始状态留存为 `20261128T184755Z-0346b796`，明确标为未校验导入；随后成功发布 `20261128T185306Z-5e4d93fd`。本次以上一成功版为父版，确认原快照完整且工作文件没有本地编辑，因此直接保留已有完整快照，没有重复导入留存。

本次全量重新核对现有七域，源码基线更新至 `09ed65003337f610b85748bb96c3556ddcb87ddf`，范围内无未提交源码。重点补齐独立阅读器、成功快照读取、三端窗口与版本比较、修订要求摘要及后续表达约定，新增一条阅读流程和维护运行状态图。准确版本号、增删改清单及校验结果以根状态指向版本的变化说明为准。

## 从阅读器查看

1. 在项目侧栏点击书本图标，打开 Wiki，进入“历史”。三端都可切换已保存版本及选择两版比较；Desktop 独立窗口、浏览器窗口和 Android 原生窗口保留平台差异。[ref: web/src/project-plugins.tsx:56] [ref: web/src/wiki/reader.tsx:928] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeWikiReader.java:283]
2. 列表来自成功版本父链，更新期间保留旧成功版；导入留存显示未验证，旧文档无版本时显示未版本化。失败、待澄清、无变化运行不在该列表中，更早历史有缺口时提示不完整，不推测缺口后的版本。[ref: internal/wiki/reader.go:208] [ref: internal/wiki/reader.go:214] [ref: internal/wiki/reader.go:245]
3. 修订版可展开“修订要求与处理结果”，查看项目成员可见的要求摘要、任务身份、逐项处理和涉及文档。新记录不应含聊天原话、私聊引用或澄清对话；旧格式兼容字段仍可能展示，发布者须遵守共享边界。[ref: web/src/wiki/reader.tsx:1181] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeWikiReader.java:300] [ref: skills/business-wiki/references/content-revision.md:7]
4. 比较显示 Markdown 增删改与文本差异、图谱条目变化及选中新版本的变化说明。当前界面不自动解释每个修改是否改变规则，数组重排也可能被标记；非相邻版本的业务摘要还须结合中间版本阅读。[ref: web/src/wiki/model.ts:206] [ref: web/src/wiki/model.ts:230] [ref: web/src/wiki/reader.tsx:928] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeWikiReader.java:355]

## 在会话中查询或继续修订

```text
/wiki ask 查看 Wiki 更新记录
/wiki ask 比较版本 <旧版本ID> 与 <新版本ID>
/wiki ask 查看修订 <修订任务ID> 的运行记录
/wiki revise 继续修订 <修订任务ID>：<新的可共享要求>
```

前三项只读，必要时查历史源码或运行记录；最后一项会按修订约定改写并发布新版。修订默认使用新任务身份，只有明确继续或连续任务上下文清楚时才关联原任务；新版本的正常父版仍是项目最新成功版。新增要求摘要或处理结果即使正文未变，也保存记录版本。[ref: internal/builtinskills/wiki.go:29] [ref: internal/builtinskills/wiki.go:36] [ref: skills/business-wiki/references/content-revision.md:14] [ref: skills/business-wiki/references/content-revision.md:15] [ref: skills/business-wiki/references/content-revision.md:17]

## 从文件查看和比较

先读本目录根状态，按其成功版本指针读取快照自身完成状态；进行中的工作文件可能只写入一部分。每版变化说明、版本元数据、完整状态及文件原始字节分别位于其快照目录中，逐文件摘要须一致。运行记录另外列出失败、未完成与无变化检查。[ref: skills/business-wiki/references/version-history.md:20] [ref: skills/business-wiki/references/version-history.md:61] [ref: skills/business-wiki/references/version-history.md:76]

从仓库根目录比较两个实际版本：

```sh
git diff --no-index -- \
  docs/business-wiki/.wiki-history/revisions/<旧版本ID>/files \
  docs/business-wiki/.wiki-history/revisions/<新版本ID>/files
```

退出码 1 表示有差异。业务评审应按稳定条目身份和关系集合核实图谱，忽略无语义的字段或数组顺序，区分规则变化、关系变化、证据补全与行号移动；不能仅按文本修改量判定业务变化。[ref: skills/business-wiki/references/version-history.md:74] [ref: skills/business-wiki/references/version-history.md:75]

## 证据与读取限制

旧引用属于各自源码基线。本次无未提交源码，但前版含未提交内容，快照可恢复文档，源码提交不能单独恢复当时全部源码；阅读器源码按钮仍打开当前文件。历史查询不会因此改写旧快照，也不自动清理旧记录。[ref: skills/business-wiki/references/version-history.md:49] [ref: skills/business-wiki/references/version-history.md:78] [ref: internal/workspace/project_plugins.go:41]

阅读器固定默认目录且有文件数量、大小和完整响应预算；遍历父链最多 100 个节点，不能当作无限历史检索。自定义目录、超大历史或未完成运行可通过会话按需查文件，遇到损坏应报告缺口，不伪造版本。新修订摘要的共享筛选由执行者负责，不是阅读器自动脱敏能力。[ref: internal/wiki/reader.go:21] [ref: internal/wiki/reader.go:214] [ref: internal/workspace/project_plugins.go:75] [ref: skills/business-wiki/references/content-revision.md:7]
