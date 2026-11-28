# Wiki 更新说明

- 本版：`20261128T185306Z-5e4d93fd`
- 父版：`20261128T184755Z-0346b796`（更新前原样留存，未校验；此前没有成功版本）
- 操作：update；旧状态不符合最新标准，执行全量范围复核与历史迁移。
- 发布准备时间：`2026-11-28T18:58:47.338Z`；运行：`20261128T184755Z-e7ba0cd1`。
- skill：1.2.0；状态 schema：3.0.0；图谱 schema：1.0.0。
- 前后源码提交均为 `0429488f4caadabaa5746fa3027e85171aa59172`；旧版完整 dirty 标记未知，新版 source_dirty 为 true，包含当前尚未提交的 Wiki 功能源码。相同 SHA 不表示相同工作区。
- 本版源码根目录：`/Users/alex/Work/cloudgeek/spool`；范围：`["."]`。旧状态未提供规范化根目录与范围，未反填导入状态；本次没有将任何已知业务能力移出范围。

## 业务变化与整理

1. 保留原有七个业务域和已核实的规则，补充当前工作区新增的五项 Wiki 操作：创建、更新、重新生成、询问、评估变更；按一项能力计数，43 → 44 项，核心流程 13 → 14 条。
2. 说明共享 Desktop/Web/PWA 与 Android 原生入口、选择填草稿/发送才执行、按请求注入资源、默认只读问答，以及文档和版本随项目保存。区分应用代码已实现的入口、skill 执行约定和未来独立阅读器/插件计划。
3. 建立原始导入留存和本次完整成功快照；旧状态自含产物、last_sha、工作区干净等旧口径由新状态替代。原始导入文件及状态字节完全保留，不补造旧版验证。
4. 校正 Android 两处来源行号的映射（4520 → 4524，4811 → 4820），补充新版来源和实际依赖映射；对未发现的回滚/超时/持久重试使用已检查范围限定。

## 新增产物

- `flows/wiki-lifecycle.md`
- `history.md`
- `validation.json`

## 修改产物

- `business-architecture.md`
- `diagrams/entities-and-states.md`
- `domains/agent.md`
- `domains/devices.md`
- `flows/approval-and-questions.md`
- `flows/chat-turn.md`
- `flows/files-and-git.md`
- `flows/notifications.md`
- `impact-and-risks.md`
- `impact-graph.json`
- `index.md`
- `overview.md`

## 删除产物

- 无。

未列入修改的原有受管理产物按原始字节保留；没有删除用户维护文件。状态文件单独保存为 state.json，不属于 files/ 的产物集合。

## 图谱变化

- 保留原有稳定 ID；新增功能 ai_wiki、实体 WikiArtifact/WikiRevision、风险 R12；无业务域或原有功能下线。实体 29 → 31，风险 11 → 12，外部服务保持 9 个。
- 全部功能补齐 analysis_status 与 unknowns；41 项已列关系核实，3 项 partial 为 ai_commands、dv_desktop_connect、ai_wiki，具体缺口写入条目。
- 风险源码字段 code_ref 统一为 code_refs 数组，补齐 source_dirty；多服务器切换来源从说明文档补为 Desktop/Android 实际入口。
- 修正 au_config 的写入关系：配置计划本身不直接创建会话，保留 AutomationSchedule；实际任务会话创建属于执行流程。
- 行号、生成时间及证据补全与业务新增分开说明；图谱是检索入口，不承诺全部传递依赖。

## 校验与未知项

- 29 份受管理产物（27 Markdown、图谱及校验报告），7 域、44 功能、14 流程、5 类状态机。
- 98 处内部链接、789 处正文源码引用、96 处图谱源码引用通过检查；关键权限、限额、异常、恢复与风险语义已回查。86 个实际依赖文件保存内容摘要，旧来源 69 个中 68 个摘要保持一致，Android 主入口因新增命令更新。
- 使用仓库 Mermaid 11.16.0 在隔离 Chrome 中实际解析并渲染全部 21 图；JSON 字段、枚举、ID、关系、数量及映射通过校验。详情见 files/validation.json。
- 开始和结束的源码 HEAD、2093 个范围内普通文件路径及内容摘要一致；快照另逐文件核对原始字节与 SHA-256 后发布。
- 未逐条分析第三方原生命令与桌面助手内部文件规则；Wiki 发布仍依赖执行者遵守说明。未运行产品测试、第三方联调或生产性能测量。
- 含未提交源码，快照可还原文档，不能单凭提交 SHA 还原当时全部源码。

## 查看差异

在 Spool 发送 `/wiki ask 比较最近两个版本`，或从仓库根目录执行：

```sh
git diff --no-index -- \
  docs/business-wiki/.wiki-history/revisions/20261128T184755Z-0346b796/files \
  docs/business-wiki/.wiki-history/revisions/20261128T185306Z-5e4d93fd/files
```

退出码 1 表示存在差异。图谱按稳定 ID 与关系集合比较，历史源码引用属于各自基线。更多方法见 [版本指南](files/history.md)。
