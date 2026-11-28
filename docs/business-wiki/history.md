# 更新记录与版本差异

本 Wiki 按 business-wiki **1.2.0** 维护版本。文档版本与源码提交分开记录，历史位于本项目的 `.wiki-history/`，不依赖 Git 提交才能保存。[ref: skills/business-wiki/SKILL.md:52]

## 本次整理的起点

最早产物原样留存为 `20261128T184755Z-0346b796`：25 份 Markdown、1 份图谱，以及单独保存的原始状态。该留存的 `kind` 为 `import`、`validation` 为 `unverified`，表示“更新前留存，未校验”，不计为历史成功发布。原状态记录的源码提交为 `0429488f4caadabaa5746fa3027e85171aa59172`、更新时间为 `2026-11-28T17:24:16.284Z`；原始状态未提供新版要求的源码范围、skill 版本及完整 dirty 标记，未对此补造旧事实。

本次整理以该导入留存为父版本，按当前工作区重新核对七个业务域；新增 Wiki 维护流程和本指南，规范图谱分析状态、未知项与风险源码字段，更新 Android 移位引用，补齐完整状态及版本历史。当前工作区含尚未提交的 Wiki 功能源码，详情见[业务全景](overview.md)与[校验记录](validation.json)。旧版引用保留原样，按旧版记录的基线解释。

## 在 Spool 中查询

在会话中发送以下命令；选择菜单项后仍需发送才开始读取：

```text
/wiki ask 查看 Wiki 更新记录
/wiki ask 比较最近两个版本，说明业务变化、文档增删改和图谱关系变化
/wiki ask 比较版本 <旧版本ID> 与 <新版本ID>
```

询问只读取文档、状态和快照，不更新状态或运行记录、不生成新版本、不自动恢复工作文件。没有前版、版本缺失或摘要不符时，应直接报告缺口。[ref: internal/builtinskills/wiki.go:35] [ref: skills/business-wiki/SKILL.md:361]

## 从文件查看

1. 读取本目录 `.business-wiki-state.json` 的 `status` 和 `revision_id`；版本指针为空表示尚无成功版本。进行中状态仍可保留最后成功指针，读取该快照自身的完成状态及摘要，不把工作文件当作已发布内容。[ref: skills/business-wiki/references/version-history.md:20]
2. 打开 `.wiki-history/revisions/<版本ID>/changes.md` 查看业务变化和文件清单；`revision.json` 保存父版本、源码基线与逐文件 SHA-256；`state.json` 保存该版完整状态；`files/` 保存当版完整原始字节。[ref: skills/business-wiki/references/version-history.md:5]
3. 沿 `parent_revision_id` 查看前版，结合 `.wiki-history/runs/` 区分成功、失败、未完成与无变化检查。导入留存单独标为未校验，不用它证明旧内容已经通过当前标准。[ref: skills/business-wiki/references/version-history.md:75]

从仓库根目录比较两个实际版本，可用：

```sh
git diff --no-index -- \
  docs/business-wiki/.wiki-history/revisions/<旧版本ID>/files \
  docs/business-wiki/.wiki-history/revisions/<新版本ID>/files
```

此命令仅读取快照；退出码 `1` 表示存在差异。图谱应按稳定 ID 比较功能、实体、外部服务、风险和关联集合，区分业务变化、证据补全、行号移动及时间更新，不能只把整个 JSON 的文本差异当作功能增删。[ref: skills/business-wiki/references/version-history.md:73]

## 读取限制

本次是首次补建历史，没有更早的可还原 Wiki 成功版本。快照保存文档，不自动保存未提交源码；源代码 SHA 相同不代表两版分析了相同工作区内容。本版的源码摘要用于检查分析时内容是否一致，不能代替源码备份。[ref: skills/business-wiki/references/version-history.md:49] [ref: skills/business-wiki/references/version-history.md:77]

当前已实现的是 Wiki 命令及按请求提供说明，查询结果由 AI 根据文件给出。独立 Wiki 窗口、历史时间线和可视化差异阅读仍待实现；本指南提供当前可用的会话与文件读取方式。[ref: internal/builtinskills/wiki.go:52]
