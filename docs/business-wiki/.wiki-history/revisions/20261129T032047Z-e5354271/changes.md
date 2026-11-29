# Wiki 更新说明

版本：20261129T032047Z-e5354271
父版本：20261128T185306Z-5e4d93fd
操作：update（技能升级和旧基线含未提交源码，执行全量分析）
时间：2026-11-29T03:20:47.995Z

## 源码与范围

前基线：0429488f4caadabaa5746fa3027e85171aa59172，含未提交源码。
后基线：09ed65003337f610b85748bb96c3556ddcb87ddf，范围内无未提交源码。
前后范围均为当前 Spool 仓库工作区（.），排除第三方依赖、构建产物、锁文件与 Wiki 输出及历史。前版未提交源码不可仅由提交恢复；此次文档差异不等同于两提交间所有功能变化。

## 业务变化摘要

补齐三端 Wiki 阅读、成功快照与版本比较、修订摘要和表达约定；全量复核七域并更新风险与源码依据。

- 将独立阅读器从规划更正为已交付：项目成员可读成功快照、搜索、查看依据并比较版本；维护仍需要会话控制权。
- 补充第六项 Wiki 操作“修订”、可共享摘要和结果、多轮修订版本关联及持续表达约定。
- 说明阅读器按成功父链和摘要验证读取，生成端仍依赖 AI 执行约定；历史源码按钮读取当前文件。
- 补齐自定义生成目录与固定阅读目录差异、文件与响应预算、比较结果的业务解释边界。
- 共 7 域、46 功能、15 流程、6 状态机；其中维护运行状态图来自执行约定，另五类来自业务实现。其他业务规则已重新检查，74/86 个前版已记录来源内容摘要未变。

## 新增文档

- flows/wiki-reading.md

## 修改文档与图谱

- business-architecture.md
- diagrams/entities-and-states.md
- domains/access.md
- domains/agent.md
- domains/automation.md
- domains/collaboration.md
- domains/workspace.md
- flows/approval-and-questions.md
- flows/chat-turn.md
- flows/collaboration-messaging.md
- flows/files-and-git.md
- flows/issue-to-delivery.md
- flows/login-and-revocation.md
- flows/notifications.md
- flows/wiki-lifecycle.md
- history.md
- impact-and-risks.md
- impact-graph.json
- index.md
- overview.md
- validation.json

## 删除文档

无。

## 图谱变化

新增功能：ws_wiki_read、ai_wiki_revise；新增实体：WikiRun、WikiRevisionTask；新增风险：R13、R14。保留原条目身份，R12 更新为生成验收与共享摘要筛选边界，补齐关联及来源引用；其余部分差异只是行号和证据更新。图谱条目集合差异：

```json
{
  "domains": {
    "added": [],
    "modified": [],
    "removed": []
  },
  "features": {
    "added": [
      "ai_wiki_revise",
      "ws_wiki_read"
    ],
    "modified": [
      "acc_chat_access",
      "ai_create",
      "ai_send",
      "ai_history",
      "ai_manage",
      "ai_commands",
      "co_presence",
      "co_events",
      "ai_wiki"
    ],
    "removed": []
  },
  "entities": {
    "added": [
      "WikiRevisionTask",
      "WikiRun"
    ],
    "modified": [],
    "removed": []
  },
  "external_services": {
    "added": [],
    "modified": [],
    "removed": []
  },
  "risks": {
    "added": [
      "R13",
      "R14"
    ],
    "modified": [
      "R10",
      "R12"
    ],
    "removed": []
  }
}
```

## 校验与未知项

全部 30 份受管理产物非空，链接、字段类型/允许值/关系、数量口径、映射和源码行号范围通过；抽查权限、超时、异常、撤销和新增风险语义。核对 938 处正文引用、113 个图谱引用、103 个内部链接，开始与结束的 HEAD、路径及源码内容一致。完整结果见 files/validation.json。

23 张 Mermaid 图完成静态检查，现有无浏览器解析环境仅能解析 1 张，22 张因缺少 DOM 环境未完成解析；未验证渲染。沙箱内 Chrome 启动失败，自动审批拒绝沙箱外执行，未扩大权限。未执行产品运行时测试、Android 交互、外部服务联调或容量测量。第三方工具内部语义及生成约定执行仍保留未知项。

## 查看差异

在阅读器“历史”选择本版与父版比较，或从仓库根目录执行：

```sh
git diff --no-index -- docs/business-wiki/.wiki-history/revisions/20261128T185306Z-5e4d93fd/files docs/business-wiki/.wiki-history/revisions/20261129T032047Z-e5354271/files
```

退出码 1 表示存在差异。仅更新 Wiki 文件，没有修改业务源码或创建 Git 提交。
