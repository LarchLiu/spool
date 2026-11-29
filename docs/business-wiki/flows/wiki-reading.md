# 项目 Wiki 阅读、源码依据与版本比较

## 流程概述

当前项目成员从侧栏书本入口打开独立阅读器，阅读和搜索知识、查看关联内容及源码依据，也可切换已发布版本和比较两版差异。读取不依赖当前会话控制权，不启动 AI，不改写 Wiki。[ref: web/src/project-plugins.tsx:56] [ref: internal/workspace/project_plugins.go:26] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeProjectRow.java:40]

```mermaid
flowchart TD
    entry["成员点击项目书本入口"] --> window["打开绑定服务器、项目和账号的阅读窗口"]
    window --> access{"当前身份、项目及绑定账号合格？"}
    access -->|"否"| deny["拒绝读取并清除阅读器内容"]
    access -->|"是"| root["定位项目默认 Wiki 目录与根状态"]
    root --> published{"根状态有成功版本指针？"}
    published -->|"有"| chain["沿成功父链选择版本，不读取候选目录"]
    chain --> verify{"状态、文件摘要与读取预算通过？"}
    verify -->|"否"| error["显示损坏、版本不可用或响应过大"]
    verify -->|"是"| bundle["返回所选完整文档和图谱"]
    published -->|"没有且首次生成中"| wait["提示等待发布，不展示半成品"]
    published -->|"没有且未生成中"| legacy["旧文档标为未版本化；没有文档则提示创建"]
    legacy --> bundle
    bundle --> action{"阅读者选择什么？"}
    action -->|"阅读或搜索"| read["查看正文、目录、关联内容与文档原文"]
    action -->|"源码依据"| source["按项目文件权限读取当前源码并提示基线差异"]
    action -->|"历史或比较"| compare["重新读取选中快照，展示文档差异和图谱条目变化"]
    read --> refresh["定期或手动刷新，继续检查当前资格"]
    source --> refresh
    compare --> refresh
    refresh --> access
```

## 关键节点与业务规则

1. **窗口与账号绑定。** Desktop 使用独立桌面窗口，相同服务器、账号和项目的窗口可重新聚焦；Web/PWA 使用独立浏览器窗口，弹窗受阻时提供手动打开链接；Android 使用原生全屏窗口。账号或项目不匹配会拒绝读取，不能借旧窗口跨账号获取项目内容。[ref: cmd/desktop/project_plugins.go:65] [ref: web/src/project-plugins.tsx:73] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeWikiReader.java:39] [ref: internal/workspace/project_plugins.go:26] [ref: internal/workspace/project_plugins.go:35]
2. **只读与路径边界。** 服务端每次检查登录和项目成员资格，只接受读取请求。当前阅读器固定定位项目的默认 Wiki 目录，拒绝不合规路径、符号链接与非普通文件；不能自行打开任意主机目录。[ref: internal/workspace/server.go:287] [ref: internal/workspace/project_plugins.go:26] [ref: internal/wiki/reader.go:21] [ref: internal/wiki/reader.go:97] [ref: internal/wiki/reader.go:184]
3. **选择可读取版本。** 有成功指针时从该版沿父链查找，最多遍历 100 个节点；所指定版本须在该链中，不能凭目录存在读取未发布或孤立快照。当前版本损坏拒绝读取，更早缺口可保留已核实的前段并提示历史不完整。更新期间仍读旧成功版，首次生成未成功则不暴露工作文件。[ref: internal/wiki/reader.go:208] [ref: internal/wiki/reader.go:214] [ref: internal/wiki/reader.go:273]
4. **独立验证文件一致性。** 成功版须有完成状态，版本号、源码基线、未提交标记和文件集合相符，每份受管理文件的摘要匹配。导入留存标为未验证，旧文档没有版本时标为未版本化。此检查可发现缺失或内容变化，不能证明文档业务判断与源码一致。[ref: internal/wiki/reader.go:245] [ref: internal/wiki/reader.go:292] [ref: internal/wiki/reader.go:309]
5. **容量边界。** 单文件最多 2 MiB，最多 256 个文件，产物内容合计最多 16 MiB，完整编码响应另有 16 MiB 上限；历史摘要和编码开销也计入响应。过大时返回错误，不自动分页拆分知识库。[ref: internal/wiki/reader.go:22] [ref: internal/wiki/reader.go:294] [ref: internal/workspace/project_plugins.go:75]
6. **阅读与关联。** 可以搜索标题、路径和正文，查看文档目录、原文、入链出链及图谱关联。来源证据从正文与图谱提取，关联展示以已记录关系为边界，不能当作完整自动依赖分析。[ref: web/src/wiki/reader.tsx:366] [ref: web/src/wiki/model.ts:122] [ref: web/src/wiki/model.ts:166] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeWikiReader.java:213]
7. **源码依据读取当前文件。** 点击引用后按项目文件保护规则读取当前源码，界面提示其可能不同于 Wiki 基线。历史版本的行号不能证明当前同一行仍是原规则，需由 AI 或人工另查对应提交；不可恢复的旧未提交源码需明确说明。[ref: internal/workspace/project_plugins.go:41] [ref: web/src/wiki/reader.tsx:903] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeWikiReader.java:261] [ref: skills/business-wiki/references/version-history.md:78]
8. **历史与差异。** 两版都重新经授权读取，比较 Markdown 原始内容，并按图谱集合和条目身份显示增删改；新版本的变化说明随比较展示。条目对象字段排序被归一化，但关系数组重排仍可能被标作修改，界面不自动判断业务规则是否改变。修订版本可展开项目成员可见的要求摘要与处理结果，旧版兼容字段也可能显示。[ref: web/src/wiki/reader.tsx:928] [ref: web/src/wiki/model.ts:206] [ref: web/src/wiki/model.ts:230] [ref: web/src/wiki/reader.tsx:1181] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeWikiReader.java:300]

## 异常、逆向与兜底

没有 Wiki 时仅提示从会话创建；读取损坏、权限失效或网络失败时展示错误并清空阅读数据，用户可手动刷新。共享界面可见时每 30 秒及恢复焦点重查，Android 窗口存续时安排每 30 秒重查；账号切换等主机生命周期也会关闭相应窗口。不能承诺已显示内容在任何撤权时刻即时消失，已获合法访问的用户也可能保存内容。[ref: web/src/wiki/reader.tsx:141] [ref: android/app/src/main/java/com/cloudgeek/spool/android/NativeWikiReader.java:80] [ref: cmd/desktop/chat.go:275] [ref: android/app/src/main/java/com/cloudgeek/spool/android/MainActivity.java:1809]

## 覆盖与未知项

三端入口和共同数据契约已分别核实；本次未运行浏览器和 Android 产品交互测试。生成任务允许自定义目录，阅读器尚无对应目录选择入口。当前仅有随应用发布的 Wiki 插件，没有第三方安装机制。失败、无变化或待澄清运行不在阅读器成功父链列表中，可用会话询问运行记录。[ref: internal/wiki/reader.go:21] [ref: skills/business-wiki/SKILL.md:51] [ref: internal/workspace/project_plugins.go:22] [ref: internal/wiki/reader.go:214] [ref: skills/business-wiki/references/content-revision.md:17]
