# Spool Intelligent UI 设计方案

> 基于 `LarchLiu/spool` 的 `main` @ `e1fbec0e`（v0.1.54）设计并实施。后端来源契约、内置 Skill、Web/Desktop 沙箱运行时、Wiki 接入及 Android 阶段一均已落地。当前组件契约扩展为 **21 个原语**，在 `RadioGroup`、`Checkbox`、`Switch` 的 17 原语基础上新增 `CheckboxGroup`、`NumberInput`、`Textarea`、`Segmented`（§4.5），Skill 同步为 1.2.0。历史 14/17 原语的实测不代替本轮四组件的独立验证；各阶段实测记录与补充平台待补项见 §10。
>
> Desktop 和 Web/PWA 共用 `web/` 的 Worker + QuickJS WASM 运行时。模型通过只读 `intelligent-ui.skill` 按需获取写作规范，客户端独立判断内容来源、围栏完整性与运行环境。聊天按回复、Wiki 按文档版本共享本地状态。Android 已接入原生 QuickJS 隔离服务 + Java View，覆盖聊天、Wiki 阅读、提问窗及文件 Preview，并完成本轮自动化与 APK 检查；真机及资源验收门禁仍见 §9.7，不能用 §9.6 的旧四组件真机原型替代本轮验收。

---

## 1. 背景与核心设计决策

### 1.1 目标

在 Spool 的对话流与 Wiki 文档中支持可点击/可拖拽、多区块状态联动的轻量交互式 UI（参数滑块、计算器、对比卡片、部署配置试算、权限矩阵筛选、排障向导等），灵感来自 OpenAI *How we built Intelligent UI in ChatGPT* 与 OpenBlocks UI。

### 1.2 核心架构决策与取舍

| 决策项 | 选择 | 原因与取舍 |
| :--- | :--- | :--- |
| 执行位置 | 纯客户端：Web Worker 内 QuickJS WASM；Android 隔离服务内原生 QuickJS（正式接入验证见 §9.7） | 高频交互无需服务端往返。后端不承担多用户沙箱开销。UI 代码无法接触宿主机文件或 MCP Code Mode 工具。仓库 `internal/codemode` 已有 QuickJS WASM 内存/超时隔离经验可借鉴 |
| Markdown 解析接点 | 复用现有 `MarkdownCodeBlock` + 轻量 remark 插件，不自研 splitter | `react-markdown` 已正确处理嵌套围栏、列表与引用块，避免自研切分引入解析 bug。仓库已有 mermaid 渲染先例（`web/src/markdown-message.tsx`、`mermaid-renderer.ts`） |
| 代码块语言标识 | ```` ```intelligent-ui ```` | 语义明确，避免 ```` ```ui ```` 与 Qt Designer `.ui` XML、通用界面伪代码等误匹配并触发沙箱报错 |
| 协议注入方式 | 内置只读 `intelligent-ui.skill`（Code Mode MCP） | 复用现有授权和发现机制，避免与 `kanbanSystemPrompt` 竞争。Codex、Claude、DSH、Antigravity / 自定义 ACP 的可用性取决于 MCP 挂载和对应客户端对初始化指令的支持 |
| 来源判定 | 服务端标注文本来源，客户端显式启用 | 实时与历史两条路径均保留来源，防止合成本地命令输出被当作模型回复。兼容旧服务端的展示规则见 §3 |
| 渲染组件体系 | 自研白名单组件，Phase 1A 提供 11 个，1B 扩展到 14 个；加入单选组、复选框和开关后为 17 个，本轮再加入复选组、数字输入、多行输入和分段选择，共 21 个 | 柱状图、折线图和饼图使用宿主 SVG。复用 Spool 的主题和中/英/日 i18n；其它候选组件按 §4.7 评估，不因写入建议而开放白名单 |
| 跨场景复用 | `scopeId` 统一抽象聊天与 Wiki | 同一套沙箱与组件表，聊天传 turn 作用域、Wiki 传文档 revision 作用域 |
| 跨端覆盖 | Desktop 与 Web/PWA 共用 `web/`；Android 正式原生实现与本轮自动化已完成，设备门禁未关闭（§9.7） | Web 构建一次覆盖两端。Android 直接复用可信核心、语法、树协议和状态语义，以原生 QuickJS + 隔离服务 + Java View 替换引擎与展示绑定；历史四组件原型不替代正式验收 |
| 存储格式 | 纯文本 Markdown + ```` ```intelligent-ui ```` 代码块 | 历史回放零迁移成本。Wiki 源文件在 GitHub、外部编辑器与 PDF 导出中保持可读 |
| 安全防线 | 沙箱隔离 + 最小化 CSP + 来源标识防钓鱼 | 沙箱阻止代码越权，但挡不住仿冒审批/登录表单的视觉钓鱼，因此必须叠加不可覆盖的来源角标与源码切换 |

---

## 2. 技术验证与降级

### 2.1 原型测量（无头 Chromium 161）

以下数据来自原型记录，用作后续对照。分块独立 runtime、完整事件协议和生产构建仍需复测。

| 项目 | 原型结果 |
| :--- | :--- |
| CSP 与冷启动 | `script-src 'self'` 拦截 Worker 内的 WASM 编译（streaming 与 ArrayBuffer）。加入 `'wasm-unsafe-eval'` 后冷启动约 119–133 ms，控制台无错误 |
| 跨块联动 | 两块共享 `useValue("guests", 4)`，15 次事件往返中位数 7.5 ms、最大 41.8 ms。最大延迟超过 60 Hz 下的一帧，连续输入需有确认机制（§4.3） |
| 资产 | 懒加载增量 759 KB raw / 292 KB gzip，独立 `.wasm` 文件 503 KB。Go `http.FileServer` 返回 `application/wasm` |
| 沙箱与中断 | guest 中 `fetch`、`localStorage`、`document`、`window`、`setTimeout`、`XHR`、`WebSocket`、`importScripts` 均为 `undefined`。死循环在 200 ms 被 QuickJS 中断，其他块可继续运行 |

### 2.2 仓库验证与 Phase 0（1–2 天）

仓库版本的 Vite 最小生产构建显示，`.worker.ts?url&no-inline` 会直接输出带类型标注的 `.ts` 文件，`.worker.ts?worker&url` 会生成编译后的 `.js`。Markdown 解析验证还发现，引用块的原文切片保留 `> ` 前缀，现有 `evidenceMarkdown` 会改写其中的 `[ref: ...]`。两项处理分别见 §5.3、§4.4 和 §8。

正式接入前验证以下路径。

1. **浏览器与桌面**。复用 `cmd/desktop/mermaid_browser_test.go` 的 Chromium / WebKit 路线，使用实际构建产物和响应头。通过 CI `--release-smoke` 探针检查 macOS WKWebView、Windows WebView2、Linux WebKitGTK 的 Worker、WASM、CSP 和失败降级。
2. **部署路径**。验证直连、开发服务器及 Relay `/web/<id>/`，覆盖新旧页面并存、旧哈希资产缺失和 PWA 离线缓存未命中。检查宿主页的 `worker-src`、Worker 响应的 `script-src` 与 WASM 请求的 `connect-src`。
3. **运行时成本与隔离**。按 §5.2 和 §6.2 的预算测量冷启动、8 个活跃块的峰值内存、连续拖动与多块联动延迟。验证块间全局对象隔离、超时归因、回收和快照恢复。记录设备、引擎、样本量与分位数。

### 2.3 失败降级

Worker、WASM 或 CSP 探针失败时，宿主展示可复制的源码卡片和原因。资产暂时不可用时提供手动重试。所有客户端都禁止直接在宿主或 iframe 中执行模型或文档提供的原生 JS。现有 `mermaid-document.ts` 加载受控脚本并接收图表数据，不能据此推断执行任意 JS 具备同等隔离。

---

## 3. 总体数据流与执行入口

```text
Agent 按需读取 intelligent-ui.skill          Wiki 作者提交 Markdown
           ↓                                      ↓
带来源的回复片段 → turnPresentation         Wiki 阅读态 → 当前版本正文
           └─────────────────┬────────────────────┘
                  宿主检查来源、场景和围栏
                     ├── 条件不足 → 源码或流式占位
                     └── 允许执行 → 按需加载 Worker
                              ↓
               Worker 可信代码管理各 scope 的 JSON 状态
                      ↕ useValue / 受控事件
               每块独立 QuickJS runtime + context
                              ↓
                受限组件树 → 宿主校验 → React 渲染
```

`MarkdownMessage` 默认只展示代码。以下入口可显式启用交互，Skill 的调用记录不参与授权；文件内容只作为沙箱文档输入，不因启用预览而获得模型来源身份。

| 入口 | 准入条件 | 其余情况 |
| :--- | :--- | :--- |
| 聊天 | 用户或本地普通会话，`answer` 的全部片段均为明确标注的模型文本，回合与围栏满足 §4.4 | 用户消息、工具输出、本地命令、委派、自动化、Kanban、混合或未知来源均展示源码 |
| Wiki 正文 | `mode === "read"` 的正文，绑定实际文档版本，满足 §4.4 | Source、历史变更说明只读 |
| Wiki 提问窗 | 已打开且宿主身份、项目和会话匹配，按普通聊天的 `turnPresentation` 与 `text_origin` 规则选取当前逻辑答案，回合为 running/completed | 历史过程、commentary、停止/失败、截断、混合/未知来源只读；隐藏、关闭、换身份或权限失效撤销运行时 |
| 侧栏 Markdown 预览 | 用户切换到 Preview，当前文件完整、可见并就绪；按宿主/账户/项目/会话/工作区/路径和完整正文隔离，使用文档来源标签 | 默认 Source 与截断文件不执行；HTML/PDF/Office 策略不变，隐藏或关闭预览释放状态 |

**聊天来源契约**。Claude 的 `claudeCommandOutput` 会把本地命令结果映射为 `assistant/text/final_answer`，实时流与历史解析均复用这一逻辑。`phase` 只表达展示阶段。建议在 `internal/model/transcript.go` 的 `Part` 及前端 `TranscriptPart` 增加可选响应字段 `text_origin?: "model" | "local_command"`，仅由服务端根据原生事件或历史记录赋值。缺失、未知、截断或来源冲突时按普通代码展示。旧客户端可忽略该字段，旧服务端返回的消息仍可阅读和复制。

- 在各后端实时事件、历史回放和增量合并路径保留来源。重点核对 `internal/agent/claude.go` 的 `emitText`、`claude_command_output.go` 和 `session_transcript.go`。禁止从正文、模型自报的标签或围栏推断来源。
- `turnPresentation` 在拼接 `answer` 前核对参与片段，保留是否全部来自模型的判断。`main.tsx` 从会话和回合传入来源限制、完整状态及稳定标识，`TurnResponse` 合并判断后向 `MarkdownMessage` 传入上下文。新输入或撤回使原回复失效时撤销执行资格，释放旧实例。

---

## 4. UI 协议、状态语义与首期原语

### 4.1 代码块格式

Markdown + 小 JSX 函数体 + 命名共享状态 Hook `useValue(key, initialValue)`，围栏语言固定为 `intelligent-ui`：

````markdown
调整实例数与单机内存查看总开销：

```intelligent-ui
const [replicas, setReplicas] = useValue("replicas", 4)
const [memGB, setMemGB] = useValue("memGB", 2)

return (
  <Card title="集群内存试算">
    <Row justify="between" align="center">
      <Text weight="semibold">配置参数</Text>
      <Text tone="info">{replicas} 实例</Text>
    </Row>
    <Slider label="实例数" value={replicas} min={1} max={32} step={1} onChange={setReplicas} />
    <Slider label="单实例内存 (GB)" value={memGB} min={1} max={16} step={1} onChange={setMemGB} />
  </Card>
)
```

同一作用域内相同键名实时联动：

```intelligent-ui
const [replicas] = useValue("replicas", 4)
const [memGB] = useValue("memGB", 2)
return <Stat label="总内存需求" value={`${replicas * memGB} GB`} tone="success" />
```
````

### 4.2 作用域与标识

- **聊天**。用 `["chat", server, account, chatId, turn.render_key || turn.id, answerBoundary]` 标识当前回复，延续 `web/src/chat-state.ts` 的乐观 ID 交接。`answerBoundary` 由逻辑输入序号与当前输入后的 continuation 次数组成，不随模型 token 或补齐消息 ID 改变。重试产生新回合时独立初始化。同一回合收到新的用户引导或 continuation 并切换答复时，切换到新 scope，历史过程正文不在新 scope 执行。认证失效及账户、服务端变化时销毁整个页面运行时，清除在途请求、队列与快照。
- **Wiki**。用 `["wiki", account, projectId, docPath, bundle.revision?.revision_id || contentHash(current.content)]` 标识实际展示的文档。`reader.tsx` 中请求参数 `revision === ""` 表示跟随最新版本。对于 `unversioned` 文档，按原始正文内容变化重置状态。
- **Wiki 提问窗**。`wiki-question` 命名空间包含服务端、账户、项目、窗口实例、会话、稳定回合标识与逻辑答复边界，与 Wiki 正文及普通聊天隔离。正文分片与 phase/完成更新不改变 scope；新引导或 continuation 撤销上一答复状态。隐藏/关闭窗口、切换身份/恢复目标、访问被拒绝或卸载时释放所属 scope，不清理同页其他交互。
- **侧栏文件**。`file-preview` 命名空间为预览实例分配独立 scope，以服务端、账户、项目、会话、工作区、文件路径及完整正文精确比较身份。Source/Preview 切换及同内容刷新保留状态；内容或身份变化、切 Git/Web 面板、隐藏/关闭侧栏、工作区未就绪或卸载时清理。仅向沙箱传入代码，不传文件 API、宿主对象或目录权限。
- **块与实例**。scope 标识元组用 JSON 编码，避免字符串拼接歧义。`blockId` 由可选消息前缀和 remark 分配的稳定块序号组成，不绑定随 token 改变的源码哈希。`instanceId` 标识一次挂载生命周期；同实例流式追加保持不变，重新挂载、重写、重试或 Worker 重建时更换。`revision` 标识源码修订，候选 runtime 另有唯一回调身份，防止两个 runtime 首次渲染都为 `g1` 时旧处理器误触发新回调。宿主保存已派发的 Worker 实例身份，与待提交的展示实例分开，用于精确卸载。熔断记录按 `scopeId + blockId` 存放，不随可见性订阅释放。
- **生命周期**。状态仅保存在当前查看者的内存中。切换账户、离开会话或文档、版本变化时释放对应实例、队列与快照。滚动回收只释放运行时，保留预算内的状态。快照超限的行为见 §6.2。

### 4.3 状态与事件语义

**状态所有权**。Worker 的可信代码持有 `scopeId → Map<key, JSON>` 和各块的依赖集合。每块使用独立 QuickJS runtime 与 context，全局对象、内置原型和回调均在块内。仅 `useValue` 暴露按 key 读写的副本。重新渲染后以本次读取的 key 替换旧依赖集合。

1. **初始化**。已恢复的状态优先，随后采用首次成功初始化的值。相同 key 的所有块必须声明相同初值；懒挂载时首个成功初始化的块可能位于文档末尾，后挂载块的默认值不能覆盖已有值。当前值与声明初值独立保存，JSON 对象比较忽略键顺序、数组保序，事件修改当前值不产生初值冲突。声明随成功渲染提交；事件首次初始化新 key 时，声明与当前值随成功事件原子提交，失败候选、异常或超限均回滚，读取已有 key 或调用 setter 不重新声明。冲突只随成功渲染发布，是非致命、有界的诊断；块源码视图仅以三语提示冲突数量，不展示 key、初值或用户值，也不为显示提示额外启动 guest。离屏重挂、Worker 重建及快照恢复携带声明元数据，淘汰和销毁同步清理；当前值与声明初值共同计入原有 scope/page 预算。
2. **提交**。渲染期间只允许注册初值与读取状态。setter 仅在同步事件回调中有效。写入先暂存，回调成功且类型、配额校验通过后一次提交并递增 `stateVersion`。异常或超限时丢弃整批写入。相同标量值跳过更新。联动渲染失败只影响对应展示块，已提交的输入仍有效。
3. **值域**。仅接受有限数值、字符串、布尔值、null、数组和普通 JSON 对象。读写均深拷贝，递归拒绝危险键（§6.4）。状态表用 `Map` 或无原型对象。禁止异步回调、Promise 返回值和动态模块加载，宿主不调度 guest 的异步任务。Skill 要求渲染可重复，避免依赖时间、随机数或全局可变状态。

**事件确认**。`generation` 表示当前渲染树的回调版本。`eventSeq` 表示同一实例实际发出的事件序号。`ackSeq` 表示已处理到的序号。`stateVersion` 属于整个 scope。宿主按 scope 串行提交事件，等上一事件确认并完成受影响块的渲染，再派发下一事件。

- **连续输入**。`Slider` 按帧合并，在松手、键盘提交或失焦时保留最终值。`Input` / `Textarea` 立即更新本地草稿，每控件至多一个未确认事件及一个最新待发值，迟到确认不覆盖较新草稿。发送时核对当前实例、控件标识和最新回调。旧代次被拒绝时，只有确认尚未执行且仍为同一控件的最新输入才可重新提交；业务拒绝不自动重发。控件身份可按树路径、类型和标签校验，布局变更无法匹配时取消并提示。`Textarea` 的 Enter 只换行，高度有界且可垂直调整。
- **离散操作**。`Button` 点击和 `Select` 选择按离散事件处理，禁止合并或自动重放。`RadioGroup`、`Checkbox`、`Switch`、`CheckboxGroup`、`Segmented`、`NumberInput` 每控件至多保留一个未确认离散事件；等待确认期间阻止再次派发，不积累待发值、不合并、不自动重放。`RadioGroup` / `Segmented` 仅传选中项原始 `string`，`Checkbox` / `Switch` 仅传目标 `boolean`，`CheckboxGroup` 仅传按展示选项顺序排列的唯一 `string[]`，`NumberInput` 仅传有限 `number` 或 `null`；不增加事件种类，不传 DOM Event。无 handler 或 `disabled` 时控件禁用。回调失效、事件拒绝或 dispatch 未接受时恢复最新权威 `value` / `checked` 并反馈，不套用连续输入的重提交流程；恢复后由用户显式再次操作。旧实例和已确认的事件不执行。
- **数字草稿提交**。`NumberInput` 用文本输入保留空串、`-`、小数及指数中间态，不使用 `type="number"` 吞掉草稿。Enter 或失焦提交：空串为 `null`，完整有限十进制/指数数值按有效边界 clamp，非法/非有限输入回退最近权威值并给出三语反馈。`step` 默认 1，仅供 ArrowUp/ArrowDown 增减，不把手输数值取整到步长；Escape 撤销。IME 组字期间不提交，compositionend 不当成一次额外提交，等待下次明确 Enter/失焦或方向键操作；确认与拒绝遵循上项离散规则。
- **输入法**。`Input` / `Textarea` 从 `compositionstart` 至 `compositionend` 期间只更新草稿，结束后去重提交一次；取消并恢复原串时不派发重复事件。记录本地编辑序号与已发送序号的对应关系。尚有未发送编辑或较新的在途输入时保留草稿。确认后用对应版本的渲染值协调，值相同则保留光标。其他块修改同一 key 时按提交版本顺序同步。拒绝在组字期间抵达时不打断 preedit，组字结束再回滚且不自动重发。`NumberInput` 也保护 preedit，但采用上项明确提交时机，不在组字期间或仅因组字结束自动提交。
- **拒绝反馈**。普通同步事件异常完整回滚本次写入，宿主保留旧树、焦点及已提交状态，显示三语操作拒绝提示；`Input` / `Textarea` / `Slider` 按独立于旧处理器 `ack` 的 `rejectedEventSeqs` 撤销草稿，使用 `aria-describedby` 关联本地反馈。`RadioGroup` / `Checkbox` / `Switch` / `CheckboxGroup` / `Segmented` / `NumberInput` 恢复已确认的权威值并关联可读反馈，不能只恢复视觉而保留待发操作。用户修正后可再次操作，成功确认清除块级错误。dispatch 未接受时也即时恢复权威值并提示；数字格式非法在宿主本地恢复，不派发非法事件。资源超限仍释放并熔断故障 runtime，重绘失败仍按渲染错误处理，不能把已提交状态误报为回滚。Worker 重建的健康块展示未确认输入丢弃提示，不重放旧输入。

例如滑块从 10 拖到 20 时，10 的回包即使晚于松手到达，宿主仍保留 20，再用最新回调提交 20。验收时同时检查控件、关联统计值和恢复快照。

### 4.4 围栏与流式行为

1. **只识别顶层围栏**。在启用交互的 `MarkdownMessage` 中通过 remark 识别父节点为 `root`、语言为 `intelligent-ui`（大小写不敏感）的 `code` 节点，按文档顺序写入 `data-intelligent-ui-index`。引用、列表、嵌套示例及缺少定位信息的节点保留普通代码展示。流式未闭合块只执行下述经语法验证的有效前缀，不能把 CommonMark 的 EOF 隐式闭合当作正式完成。
2. **每个候选块都验证闭合**。优先读取解析器的开闭围栏 token。使用节点原文定位时，开围栏至少三个反引号或波浪号，闭围栏必须另起一行、缩进至多三个空格、字符相同且长度不少于开围栏，之后仅允许空格或制表符，兼容 LF / CRLF。CommonMark 允许 EOF 隐式结束代码块，因此只有 AST 节点不足以证明闭合。执行内容取自解析器的 `node.value`。
3. **聊天与 Wiki 提问窗**。仅执行当前答复边界内通过服务端模型来源检查的答案；显式 `commentary` 与历史过程只展示源码。`final_answer` 和最后工具／思考之后的无 phase 模型文本统一拼接为逻辑 Markdown，在同一答案子树中流式展示并保持块编号稳定；phase 更新或回合完成不迁移组件，以保留焦点、输入法草稿和源码视图。流式未闭合块交给 Worker 用 Lezer 容错 TSX 解析，选择默认组件直接返回路径下最新的完整 JSX 子节点、表达式或文本，只补齐外层 JSX/Fragment、return 圆括号与函数结束结构；不补写半截属性、字符串、表达式、回调或业务逻辑，也不选取 helper 内的 return。候选重解析并经过原有转译限制后才执行；无有效前缀显示「正在生成交互组件…」，新片段无法运行时保留上一版可交互画面。闭围栏行收到换行后立即用完整原文执行；流式帧停在闭围栏末尾时仍按 pending 前缀处理，不能提前宣布最终完成。`completed` 后允许明确闭围栏位于 EOF，也允许通过来源检查的无 phase 最终回复。`stopped`、`failed`、截断和最终仍未闭合的内容展示源码，卸载已失效实例。
4. **候选提交与调度**。已显示的 Button、Slider、Input 等在生成期间可交互，`useValue` 保存在可信 scope 而非候选 QuickJS 堆内。新版本先在独立候选 runtime 编译、执行并校验树，默认值暂存；全部成功后才提交默认值并交换实例，失败销毁候选但不撤销旧回调。每个 Worker 串行执行，最多临时增加一个 16 MiB 候选 runtime；源码、树、执行配额失败停止自动增量重试。正常追加帧每 100ms 节流，合并相邻待发源码快照，不跨点击重排；非追加重写在 React 提交阶段立即撤销旧树，异步调度只读取已提交的 scope、block 与源码快照。追加关系按已验证的原始 Markdown 围栏判断，避免闭围栏分 token 到达时解析器回收反引号被误判为重写。有效补齐源码不变时不重复转译，同源码失败候选在相关状态不变时不重复创建 runtime。保持 React 节点、输入焦点和 IME 草稿；旧候选/渲染代次的事件只确认丢弃，不调用新回调。源码视图与复制始终使用模型原文，不暴露合成闭合内容。
5. **Wiki 正文、文件预览与历史回放**。完整输入同样执行闭合检查，不使用流式补齐；Wiki 提问窗的实时答案遵循上项聊天规则。各入口用 `IntersectionObserver` 按可见性挂载，离屏块不执行增量更新；重新可见时使用最新源码与预算内状态。复用稳定的 scope、块标识与源码。非追加重写更换实例并重新检查，不沿用旧成功画面；正式原文必须通过与候选一致的完整 TSX/JSX 标签配对及模块语法校验，不做结构补齐；编译失败降级源码，不把临时补齐结果冒充最终答案。

### 4.5 组件与 Props 契约

Phase 1A 提供 `Stack`、`Row`、`Card`、`Text`、`Stat`、`Button`、`Slider`、`Select` 和 §4.6 的三种图表。Phase 1B 增加 `Badge`、`Input`、`Table`，合计 14 个；加入 `RadioGroup`、`Checkbox`、`Switch` 后为 17 个。本轮增加 `CheckboxGroup`、`NumberInput`、`Textarea`、`Segmented`，共 **21 个原语**；Desktop/Web/PWA 共享实现与语义，Android 正式实现使用等价 Java View 并按 §9.7 独立验收，历史 probe 原生 View 仍仅四种。Skill 1.2.0 同步本轮四组件及各自用例，不新增宿主/API/CSP 能力；实现和验收按 §10 的 21 原语独立门禁记录，不沿用历史测试结论。

所有原语遵循「零样式 props 也美观、自动适配亮/暗主题与窄屏」，所有交互控件具备无障碍名称（宿主补齐 label / `aria-label`）与键盘可操作性。**严禁开放 `className`、`style` 或原始 HTML 标签**。

| 类别 | 组件 | 精确 Props 契约（写入 `intelligent-ui.skill`） | 宿主侧温和容错 |
| :--- | :--- | :--- | :--- |
| 布局 | `Stack` | `gap?: "xs"\|"sm"\|"md"\|"lg"`, `align?: "start"\|"center"\|"end"\|"stretch"`, `children` | 非法枚举回退默认 `"md"`/`"stretch"` |
| 布局 | `Row` | `gap?: "xs"\|"sm"\|"md"\|"lg"`, `align?: "start"\|"center"\|"end"`, `justify?: "start"\|"center"\|"end"\|"between"`, `wrap?: boolean`, `children` | 窄屏默认允许折行防溢出 |
| 布局 | `Card` | `title?: string`, `padding?: "sm"\|"md"\|"lg"`, `children` | — |
| 文本 | `Text` | `size?: "sm"\|"md"\|"lg"`, `weight?: "normal"\|"medium"\|"semibold"`, `muted?: boolean`, `tone?: "default"\|"info"\|"success"\|"warning"\|"danger"`, `children` | — |
| 文本 | `Badge` | `tone?: "default"\|"info"\|"success"\|"warning"\|"danger"`, `children` | — |
| 指标 | `Stat` | `label: string`, `value: string\|number`, `hint?: string`, `tone?: "default"\|"info"\|"success"\|"warning"\|"danger"` | `value` 缺失时显示 `"—"` |
| 交互 | `Button` | `variant?: "primary"\|"secondary"\|"ghost"`, `disabled?: boolean`, `onClick: () => void`, `children` | 无文本时兜底 `aria-label` |
| 交互 | `Slider` | `label: string`, `value: number`, `min: number`, `max: number`, `step?: number`, `onChange: (value: number) => void` | `min >= max` 保护。非有限值或越界自动 clamp 到 `[min, max]` |
| 交互 | `Input` | `label: string`, `value: string`, `placeholder?: string`, `type?: "text"\|"number"`, `onChange: (value: string) => void` | `value` 为 `number`/`null` 时安全转字符串。IME 组字保护 |
| 交互 | `Select` | `label: string`, `value: string`, `options: Array<string \| { label: string; value: string }>`, `onChange: (value: string) => void` | 同时兼容 `string[]` 与 `{label, value}[]` |
| 交互 | `RadioGroup` | `label: string`, `value: string`, `options: Array<string \| { label: string; value: string }>`, `disabled?: boolean`, `onChange: (value: string) => void` | 字符串项兼作标签和值；过滤空/空白标签等无效项及重复 `value`（保留首个有效项），按原顺序取前 50 个有效唯一项。`value` 不在展示选项中时无选中，不自动初始化或派发事件 |
| 交互 | `Checkbox` | `label: string`, `checked: boolean`, `disabled?: boolean`, `onChange: (checked: boolean) => void` | 独立布尔选择，不提供三态或隐式多选数组；无 handler 时禁用 |
| 交互 | `Switch` | `label: string`, `checked: boolean`, `disabled?: boolean`, `onChange: (checked: boolean) => void` | 立即影响本地状态的布尔开关，不调用宿主设置或外部服务；无 handler 时禁用 |
| 交互 | `CheckboxGroup` | `label: string`, `value: string[]`, `options: Array<string \| { label: string; value: string }>`, `maxSelected?: number`, `disabled?: boolean`, `onChange: (value: string[]) => void` | 沿用 RadioGroup 过滤容错，前 50 个有效唯一项；仅选中展示项中的有效值，非法/重复/未知值不形成额外选中；用户变更返回按 options 顺序的唯一 string[]。maxSelected 默认 50，有限值取整 clamp 到 0–50；达到上限只禁止新增勾选，仍可取消，不自动修剪现值或调用 setter |
| 交互 | `NumberInput` | `label: string`, `value: number\|null`, `min?: number`, `max?: number`, `step?: number`, `placeholder?: string`, `disabled?: boolean`, `onChange: (value: number\|null) => void` | step 默认 1，仅用于 ArrowUp/ArrowDown，不对手输数值按步长取整。文本草稿最多 128 字符，允许空/负号/小数/指数中间态；Enter/失焦提交，空串为 null，完整有限十进制/指数数值按有效 min/max clamp，非有限边界忽略，min > max 忽略这对边界；非法值恢复权威值并反馈。Escape 撤销，IME 期间不提交 |
| 交互 | `Textarea` | `label: string`, `value: string`, `placeholder?: string`, `rows?: number`, `maxLength?: number`, `disabled?: boolean`, `onChange: (value: string) => void` | 复用 Input 最新草稿/IME/确认与拒绝恢复；rows 默认 4，取整 clamp 到 2–12；maxLength 默认 8192，取整 clamp 到 1–8192，按 UTF-16 代码单元计，只约束用户编辑；受控超长 value 不在挂载/props 更新时截断。高度有界、可垂直调整，Enter 换行 |
| 交互 | `Segmented` | `label: string`, `value: string`, `options: Array<string \| { label: string; value: string }>`, `disabled?: boolean`, `onChange: (value: string) => void` | 沿用 RadioGroup 过滤容错，前 8 个有效唯一项；未知值无选中，不调用 setter。radio/radiogroup 语义，支持方向键/Home/End/Space/Enter；仅选值而非 Tabs，不提供 Tabs/tabpanel，不隐藏或缓存执行子树 |
| 数据 | `Table` | `columns: string[]`, `rows: Array<Array<string \| number \| boolean \| null>>` | 列数不足补空单元格。行、列及单元格总量按 §6.2 校验 |

新增控件全部受控，不使用 `defaultValue` / `defaultChecked`，不在挂载、过滤选项、缺少匹配值或 props 更新时隐式调用 setter。`onChange` 是可交互用法的契约；允许省略 handler 展示当前值，但包括 `RadioGroup` 及本轮四组件在内均必须禁用，`disabled={true}` 同样禁止鼠标与键盘派发。事件只传相应原始 JSON 值（字符串、布尔值、字符串数组或数字/null），不引入 `onToggle`、专用事件名或协议消息。选择控件与 `NumberInput` 使用 §4.3 的单次未确认离散事件，`Textarea` 复用 `Input` 的连续草稿、确认及拒绝恢复，不能混用重放策略。

选择项统一沿用 `RadioGroup` 温和容错：字符串同时用作 label/value；对象项的 label 缺失/null 时可用字符串 value 兜底，但非字符串 label/value、空/空白 label 与重复 value 被过滤，保留首个有效项，过滤后按原顺序截取上限。`CheckboxGroup` 将受控数组与展示项求有效交集，重复/未知/非法值不生成额外勾选；已有有效选择即使超过 maxSelected 也不自动修剪，只在下一次用户变更时按 options 顺序输出唯一数组。`NumberInput` 不用 `Input type="number"` 的隐式转换替代专用数值契约；`Segmented` 不承担导航容器职责，也不引入隐藏面板的执行/状态缓存。

外观采用轻量选择行：独立 `Checkbox` / `Switch` 和单个选择项均无整行外边框或卡片式底色；`RadioGroup` / `CheckboxGroup` / `Segmented` 只用一个外边框包住全部选项，选项无独立外框，`Segmented` 选中项可有轻量底色。单选圆点、复选方框、开关轨道仍显示各自状态，键盘焦点保留可见轮廓，不开放额外样式 props。

无障碍使用单选组及单选项、复选组及复选框、开关和文本/数字输入各自语义与状态；Tab/Shift+Tab 可进入/离开，RadioGroup 提供方向键、Home/End 与 Space，Segmented 额外支持 Enter，复选框/开关提供 Space 操作，保留清晰焦点。Textarea 为多行文本，NumberInput 提供 spinbutton、有效数字边界与当前值语义，底层使用 `type="text"` + `inputMode="decimal"` 保留最多 128 字符草稿而非原生 number 输入；错误反馈用 aria-describedby 关联。宿主以非空 `label` 为名称；`Checkbox` / `Switch` 兼容纯文本 `children` 标签兜底，但写作主契约仍使用 `label`。无可用标签时使用统一三语缺省名称，不让模型传入任意 ARIA/DOM props：

| 宿主 i18n key | 中文 | 英文 | 日文 |
| :--- | :--- | :--- | :--- |
| `Interactive radio group` | 交互单选组 | Interactive radio group | インタラクティブなラジオグループ |
| `Interactive checkbox` | 交互复选框 | Interactive checkbox | インタラクティブなチェックボックス |
| `Interactive switch` | 交互开关 | Interactive switch | インタラクティブなスイッチ |
| `Interactive checkbox group` | 交互复选组 | Interactive checkbox group | インタラクティブなチェックボックスグループ |
| `Interactive number input` | 交互数字输入 | Interactive number input | インタラクティブな数値入力 |
| `Interactive text area` | 交互多行输入 | Interactive text area | インタラクティブなテキストエリア |
| `Interactive segmented control` | 交互分段选择 | Interactive segmented control | インタラクティブなセグメント選択 |

数字输入非法反馈的三语 key：

| 宿主 i18n key | 中文 | 英文 | 日文 |
| :--- | :--- | :--- | :--- |
| `Enter a finite number or leave this field empty.` | 请输入有限数值，或将此字段留空。 | Enter a finite number or leave this field empty. | 有限の数値を入力するか、このフィールドを空欄にしてください。 |

### 4.6 柱状图、折线图与饼图

三种图表共用单系列数据契约。宿主接收有序的标签和值，内部生成 SVG 与键盘可操作的 HTML 控件。当前可独立使用 [React 组件](../web/src/intelligent-ui/charts.tsx) 和 [图表样式](../web/src/intelligent-ui/charts.css)。聊天、Wiki 的围栏执行和 Skill 注册按 §10 接入。

```ts
type ChartProps = {
  title: string;
  data: Array<{ label: string; value: number }>;
  unit?: string;
};
```

| 组件 | 适用场景 | 绘制与交互 |
| :--- | :--- | :--- |
| `BarChart` 柱状图 | 比较不同环境的用量、各组净增量 | 最多 48 项。纵轴包含零基线，负数向下，零值用点标注 |
| `LineChart` 折线图 | 展示时间趋势或有序参数试算 | 最多 48 点。按输入顺序等距连线，单点仍显示标记。时间序列由作者提前排序 |
| `PieChart` 饼图 | 展示同一总量的互斥组成 | 最多 8 项。按非负数值计算占比，单个正值绘制整圆，零值只列入图例。图例显示原值、单位与百分比 |

- 标题、标签为非空文本，标签去除首尾空白后必须唯一。数值必须有限，饼图拒绝负值。空数组或全零饼图显示「暂无图表数据」，非法或超限数据整图提示「图表数据无效」，避免截断改变比例。
- 柱状图与折线图默认显示最后一项的完整值。悬停、点击或键盘聚焦可查看对应读数，窄屏允许图内横向滚动。饼图可通过扇区或图例高亮分类。每项都提供文字与数值，支持亮暗主题。
- 选择高亮仅保存在组件内。跨块联动走 `useValue`，由数据变化触发重绘。语言由宿主注入，guest 只能提供 `title`、`data`、`unit`，不得传入 SVG、任意样式、格式化函数或回调。

下面的协议示例用同一个滑块更新环境容量、扩容趋势与资源占比。

````markdown
```intelligent-ui
const [count, setCount] = useValue("replicas", 4)
const capacity = [
  { label: "生产", value: count * 2 },
  { label: "预发", value: 4 },
  { label: "测试", value: 2 }
]
const growth = [0, 1, 2, 3].map(extra => ({
  label: (count + extra) + " 实例",
  value: (count + extra) * 2
}))
return (
  <Stack>
    <Slider label="生产实例数" min={1} max={16} value={count} onChange={setCount} />
    <BarChart title="各环境内存" data={capacity} unit="GB" />
    <LineChart title="生产扩容预测" data={growth} unit="GB" />
    <PieChart title="内存占比" data={capacity} unit="GB" />
  </Stack>
)
```
````

### 4.7 其它组件建议（仅文档，未开放）

`CheckboxGroup`、`NumberInput`、`Textarea`、`Segmented` 已纳入本轮 21 原语契约及共享实现（§4.5），不再列作未开放候选，验收记录与补充平台待补项见 §10。以下建议均不计入当前 21 个原语，不写入 Skill 可用组件表、不实现组件或扩大白名单；具体 props、事件、配额和跨端行为须另行设计与验收。

| 优先级 | 候选 | 价值与先决约束 |
| :--- | :--- | :--- |
| 1 | `Tabs`（完整面板容器） | 与仅选值的 Segmented 区分；需设计 tab/tabpanel 导航、键盘/焦点、隐藏子树的执行/状态/预算，不能仅隐藏 UI 而无限保留 runtime |
| 2 | `Progress` | 表达本地计算得到的完成度或配额占比；限定有限范围与文字等价信息，不暗示正在执行真实后台任务 |
| 3 | `Alert` / `Divider` | 改善说明层级和分组，收益较低，现有 Card/Text 可替代；Alert 不仿冒宿主审批/系统安全提示，Divider 不产生交互或事件 |

新增候选仍需坚持零任意样式、原始 JSON 值与可观察行为测试；优先补真正缺失的输入能力，而非先扩展容器或复制整套表单库。

---

## 5. `web/` 端实现

### 5.1 模块与接入点

```text
web/src/intelligent-ui/
├── protocol.ts               # 双向消息、JSON 值、组件树与配额
├── remark-intelligent-ui.ts  # 顶层围栏验证、稳定序号与流式占位
├── context.tsx               # 来源、scope 生命周期和本地快照
├── runtime-host.ts           # 队列、实例、看门狗、恢复与熔断
├── intelligent-ui.worker.ts  # Worker 加载与协议入口
├── sandbox-core.ts           # 可信状态表、分块 runtime、候选事务与资源错误
├── stream-prefix.ts          # TSX 容错前缀及完整语法校验，不执行模型代码
├── transpiler.ts             # Worker 内校验 TSX 并转译为 h(...)
├── components.tsx            # 白名单原语、受控输入和 IME
├── charts.tsx                # BarChart、LineChart、PieChart 与输入校验
├── charts.css                # 图表主题、窄屏布局与键盘焦点
└── UIBlock.tsx               # 挂载、可见性、错误边界、折叠与源码切换
```

1. `web/src/main.tsx` → `turn-presentation.ts` / `tool-activity.tsx` 按 §3 传递回合身份、来源和状态。区分 `running`、`completed`、`stopped`、`failed`，不能仅检查 `!running`。
2. `web/src/markdown-message.tsx` 接受可选 `intelligentUI` 上下文（`scopeId`、`source`、`streaming`、`lazy`）。`MarkdownCodeBlock` 从 `pre` 的 `code` 子节点读取插件标记。只有通过 §4.4 的候选块才能进入 `UIBlock`。保留原有 Mermaid、普通代码和复制路径。
3. `web/src/wiki/reader.tsx` 在正文阅读态传递实际版本的 `scopeId` 和 `source: "doc"`，保留现有 `a` 链接处理器。证据引用转换见 §8。
4. 只有首个具备执行资格且需要挂载的块才动态加载运行时。普通消息和文档不下载 QuickJS、转译器或 WASM。

### 5.2 Worker ↔ 主线程协议

下列类型概括当前 [protocol.ts](../web/src/intelligent-ui/protocol.ts) 的消息契约；完整字段、配额与树定义以该文件为准。`requestId` 为数字，在页面宿主内单调递增。`instanceId` 每次挂载、重试或重写都更新，同实例追加不变。`revision` 是源码版本而非事件版本；handler 内同时编码候选身份与渲染代次。宿主忽略旧 Worker、旧实例和旧修订的展示回包。原始围栏身份仅在宿主参与追加判定，不发送给 guest。

```ts
import type { JsonValue, VNode, ExecutionPhase } from "./protocol";

type RequestRef = { requestId: number; scopeId: string };
type BlockRef = { blockId: string; instanceId: string };
type ScopedBlock = RequestRef & BlockRef;
type ScopeValues = Record<string, JsonValue>;

type HostToWorker =
  | (ScopedBlock & {
      type: "mount" | "update";
      source: string;
      pending?: boolean;
      revision?: number;
      initialValues?: ScopeValues;
      initialDefaults?: ScopeValues;
    })
  | (ScopedBlock & {
      type: "event";
      eventSeq: number;
      handlerId: string;
      args: JsonValue[];
    })
  | (ScopedBlock & { type: "unmount" })
  | (ScopedBlock & {
      type: "restoreScope";
      values: ScopeValues;
      defaults?: ScopeValues;
    })
  | (RequestRef & { type: "disposeScope" });

type WorkerToHost =
  | { type: "ready" }
  | { type: "boot_error"; message: string }
  | (ScopedBlock & { type: "started" | "finished"; phase: ExecutionPhase })
  | (ScopedBlock & { type: "pending"; revision?: number })
  | (ScopedBlock & {
      type: "render";
      revision?: number;
      stateVersion: number;
      ackSeq?: number;
      tree: VNode | null;
      scopeValues?: ScopeValues;
      scopeDefaults?: ScopeValues;
      defaultConflicts?: string[];
    })
  | (ScopedBlock & {
      type: "commit";
      stateVersion: number;
      scopeValues: ScopeValues;
      scopeDefaults?: ScopeValues;
    })
  | (ScopedBlock & { type: "ack"; ackSeq: number })
  | (ScopedBlock & {
      type: "error";
      phase: ExecutionPhase;
      message: string;
      hard?: boolean;
      ackSeq?: number;
    })
  | { type: "done"; requestId: number; ok: boolean; message?: string };
```

**调度与恢复**

1. **串行调度**。每个页面使用一个 Worker，宿主管理待发队列，一次只发一个请求。Worker 加载和初始化单独计时。每次编译、回调、依赖块重绘都按实际执行者发 `started`，结束时发 `finished`。所有相关阶段结束后发 `done`，宿主再出队。恢复与释放请求也必须结束。初始化或请求长期无进展时按运行时故障处理，禁止把等待时间计入某个块。
2. **提交与确认**。Worker 校验实例与 handler 中的候选身份、渲染代次。同步事件通过后先发 `commit` 保存已提交状态，再重绘触发块（`render` 或 `error` 携带 `ackSeq`），随后重绘依赖者；旧代次回调只发 `ack`，表示未执行，宿主按 §4.3 给出丢弃反馈或重发连续输入。成功挂载通过 `render.scopeValues` 同步当前值，并用 `scopeDefaults` 独立同步声明初值，不依赖事件提交；`defaultConflicts` 仅包含有界的冲突 key 列表，源码视图只展示数量，不展示状态值。普通候选失败发 `pending` 保留旧树。可见性回收前已接收的事件保持队列顺序；重写、熔断和 scope 销毁则取消失效事件。
3. **看门狗**。QuickJS runtime 设置内存、栈和 200ms 中断处理器，覆盖渲染、事件及结果转换。软超时销毁故障块的 runtime 并上报。宿主在 `started` 到对应 `finished` 之间启动 800ms 硬看门狗，覆盖转译器和无法及时中断的执行。若 A 的事件触发 B、C 重绘且 C 卡住，熔断当前执行的 C，保留 A 已提交的快照。
4. **恢复与熔断**。硬超时终止 Worker，丢弃其未确认请求并提示用户，禁止自动重放。新 Worker 用新实例挂载健康可见块；真正派发 `mount`/`update` 时附带最新 `initialValues` 与 `initialDefaults`，仅恢复缺少的 key，首帧尚无可执行前缀也先恢复。初始化失败则降级当前页面的交互入口。每页 60 秒内最多自动重建 2 次，超限显示源码。硬资源错误使用可信配额/中断/引擎标记，不按 guest 异常文案分类。故障块立即回收，熔断按 scope 与 block 独立保留，滚出再滚入或切换源码不解除；熔断期间仍记录最新源码、闭合状态与修订，手动 Retry 执行最新版本，scope 销毁时清理记录。
5. **回收**。不可见块保留测量高度，宿主按准确实例发 `unmount` 回收 runtime、回调与依赖；重写时单独回收旧实例，不能以新实例身份卸载旧 runtime。派发前核对 `mount`/`update` 是否仍有对应订阅，取消的挂载不执行、不初始化共享状态。跨 scope 回收由宿主发 `disposeScope`。再次进入视口时根据最新状态重算，不复用旧 handler。全部可见且达到上限时，后续块保留容量等待提示，释放名额后再挂载。

### 5.3 构建、Relay 路径与 PWA 资产

Worker 使用 Vite 可静态识别的入口，让构建工具编译 TypeScript 和依赖。

```ts
const worker = new Worker(
  new URL("./intelligent-ui.worker.ts", import.meta.url),
  { type: "module" },
);
```

- 需要显式 Worker URL 时使用 `?worker&url`。独立 WASM 资产使用 `?url&no-inline`，在 Worker 内以 `import.meta.url` 或 `self.location.href` 解析。若 Worker 内使用动态导入，验证 Vite 的 `worker.format: "es"` 及分块产物。也可在懒加载的 Worker 入口静态导入转译器。
- 检查 `base: "./"` 下开发、生产和 Relay 子路径的实际请求 URL、状态码、JS 与 `application/wasm` MIME。`web/public/sw.js` 按完整请求缓存 `/assets/`，当前 cache 名使用固定 `v3`。升级后旧页面首次懒加载可能缺少旧资产，按 §2.3 降级并提示刷新，避免混用不同构建的文件。
- 使用 Bun 管理并锁定 `quickjs-emscripten`、`sucrase` 与 `@lezer/javascript`，核对实际引入版本、WASM 变体及其许可证。容错解析器仅通过 Worker 入口加载，不在普通消息主线程引入。

---

## 6. 安全边界

### 6.1 执行沙箱与 CSP

1. JSX 作为不可信函数体输入。Worker 在转译前校验语法边界，拒绝提前闭合包装函数、导入和异步语法，转译结果仅由 QuickJS 编译。宿主和 Worker 自身禁止用 `eval`、`new Function` 或脚本标签执行块代码。词法包装只负责语法边界，块间隔离依赖独立 runtime。
2. guest 仅接收组件构造器、受控状态接口和原始事件值。禁止注入网络、存储、DOM、定时器、模块加载器、Worker 消息通道或 Spool API。不得传入 DOM Event、宿主对象引用或跨块可调用的函数。
3. 优先在 `internal/workspace/server.go` 仅为构建产出的专用 Worker 脚本响应添加 `script-src 'self' 'wasm-unsafe-eval'`。页面保留 `worker-src 'self'`，Worker 的 `connect-src` 限为同源。用实际响应验证各 WebView 的执行策略和 Relay 路径。若某个平台要求放宽页面策略，先按 §2.3 降级并单独评审。禁止添加 `'unsafe-eval'`。覆盖 `web_panel_browser_test.go`、远程桌面和设置页的现有 CSP 边界。
4. 首期只允许白名单原语。宿主保留来源标识、交互控件和所有导航权限。

### 6.2 资源配额

以下为当前实现采用的运行时配额（见 `web/src/intelligent-ui/protocol.ts`、`charts.tsx`）。字节上限按 UTF-8 计，JSON 包含键名、初始值和序列化开销。

| 项目 | 当前上限 |
| :--- | :--- |
| 单块源码 | 64 KiB |
| 单执行阶段软中断 / 硬看门狗 | 200 ms / 800 ms |
| 单块 QuickJS runtime 堆 / 栈 | 16 MiB / 512 KiB |
| 每页活跃块 / 更新时额外候选 runtime | 12 / 至多 1 个（串行，验证后立即交换或释放） |
| 每个组件树节点数 / 最大深度 / 序列化体积 | 500 / 24 / 256 KiB |
| 每块事件处理器数 / 单次事件参数 | 64 / 16 KiB |
| Table 行 / 列 | 200 / 12 |
| 整块宿主渲染成本 | 12,000 单位，累计 Table 单元格、Select / RadioGroup / CheckboxGroup / Segmented 选项和图表展开成本 |
| Select / RadioGroup / CheckboxGroup 选项 | 各 50；RadioGroup / CheckboxGroup 先过滤无效项/重复 value，再展示前 50 项，仍受原始树/消息大小与整块成本限制 |
| Segmented 选项 | 前 8 个有效唯一项，过滤容错同 RadioGroup，计入整块展开成本 |
| CheckboxGroup 选中数量 | maxSelected 默认 50、取整 clamp 到 0–50；仅阻止新增，不修剪已有有效选择 |
| Textarea 行数 / 文本长度 | rows 默认 4、取整 clamp 到 2–12；maxLength 默认 8192、取整 clamp 到 1–8192 个 UTF-16 代码单元，高度有界可垂直调整 |
| 柱状图或折线图数据点 / 饼图分类 | 48 / 8（单图） |
| 图表标题 / 标签 / 单位 | 160 / 80 / 16 个 UTF-16 代码单元 |
| 单 key 当前值或声明初值 / 每 scope 键数 / 单 scope 当前值 + 初值快照总量 | 64 KiB / 64 / 256 KiB |
| 每页保留快照总量 / scope 数（LRU 淘汰非活跃 scope） | 4 MiB / 32 |
| 自动重建 | 每页每 60 秒最多 2 次 |

Worker 在跨边界复制前检查类型、层数、数量和总量，宿主在生成 React 元素前复核。超配额写入整批拒绝，渲染超限降级对应块。总快照超限时优先淘汰最近最少使用的非活跃 scope，重新进入时提示状态已重置。活跃快照无法容纳新写入时保留最近的有效值并反馈。QuickJS 堆预算之外还要测量 WASM、转译器、消息复制与宿主渲染的总峰值。

### 6.3 防钓鱼与来源标识（含第三方 Wiki 考量）

聊天回复和第三方 Wiki 都可能呈现仿冒审批、登录或系统弹窗的内容。宿主负责以下界面与行为。

- 在固定边框和标识头中显示「交互组件 · AI 生成」或「交互组件 · 文档内容」（配 `mouse-pointer-click` 图标），与 Spool 原生审批区明确区分。来源标识始终可见，块内容无法覆盖。
- 提供预览、源码、折叠、展开和复制控件。
- 按钮只能修改本地状态。所有原语都禁止调用 Spool API、导航到外部链接或执行系统操作。

### 6.4 渲染与反序列化校验

宿主按 §4.5 已发布的组件和 prop 白名单逐项构造 React 元素。拒绝 `dangerouslySetInnerHTML`、可执行 URL、未知事件名以及任意层级的 `__proto__`、`constructor`、`prototype` 键。普通未知 prop 丢弃并在源码视图提示。宿主将 handler ID 映射到固定的本地事件适配器，逐项校验值域、事件参数与当前实例。原始 props 禁止直接展开到 DOM。

---

## 7. 后端实现：Built-in `intelligent-ui.skill` + `wiki.skill` 联动

Skill 沿用现有 Code Mode MCP 授权，按需加载，无需新增会话开关、数据库表或客户端请求字段。聊天来源涉及 §3 的可选响应字段与 Agent 实时、历史归一化路径。两者独立验收。

### 7.1 新增内置 Skill 资源

在 `resources.go` 将 `//go:embed skills/business-wiki` 扩展为 `//go:embed skills/business-wiki skills/intelligent-ui`。新增 `internal/builtinskills/intelligent_ui.go`，由 `IntelligentUIInstructions() (string, error)` 通过 `resources.BuiltinSkills()` 读取 `skills/intelligent-ui/SKILL.md`。附加范围声明，明确指南只定义展示语法，现有权限和 Agent 配置继续生效。

`SKILL.md` 应涵盖以下约定。

- 简单问答优先使用文字或表格。参数试算、筛选、对比或向导具有明确交互价值时才生成组件。
- 只写明确闭合的顶层 `intelligent-ui` 围栏。讲解语法时使用更长的外层 Markdown 示例围栏，避免误执行。
- 讲解 JSX 函数体、`useValue(key, initialValue)`、相同 key 的初值一致性和 JSON 值约束。只在事件回调中写入状态。
- 给出当前 21 原语的 Props 契约（§4.5），保留单块计算/双块联动与 RadioGroup 方案比较、Checkbox 附加项试算、Switch 本地详情示例。本轮四组件各提供一个无图表/Stat 的可运行示例：`MultiChoice`（CheckboxGroup）、`PreciseNumber`（NumberInput）、`MultilineNote`（Textarea）、`ViewMode`（Segmented）；明确原始 JSON 参数、离散确认与连续草稿/IME 的不同，不新增宿主能力。
- 禁止 HTML 标签、`className`、`style`、导入、网络、定时器、异步代码和仿冒审批、登录、付款或系统设置的界面。
- Wiki 代码块前后保留简短说明，确保普通 Markdown 和导出结果可读。

`internal/builtinskills/intelligent_ui_test.go` 验证资源可读、Skill 1.2.0、保留 RadioGroup/Checkbox/Switch 并包含 CheckboxGroup/NumberInput/Textarea/Segmented 及四个具名示例、体积仍受 32 KiB 限制；示例的编译/渲染与事件行为另由前端契约及浏览器检查验收，资源 token 检查不代表这些行为已验证。

### 7.2 注册只读 Code Mode MCP 能力 `intelligent-ui.skill`

新增 `internal/workspace/intelligent_ui_code_mode.go`，按以下契约提供能力。

- **ID**：`intelligent-ui.skill`
- **Menu**：`intelligent-ui/交互组件`（`codeModeIntelligentUIMenu`，对齐仓库 `wiki/Wiki`、`kanban/看板`、`meetings/会议` 的双语菜单约定）
- **Access**：`"read"`（**plan mode 下同样允许读取**，不要求项目写权限）
- **Signature**：`intelligent-ui.skill({})`（无必填参数）
- **准入范围**：普通聊天会话的有效 Code Mode grant（排除 `grant.messageTask != nil` 委派子任务、以及 `SummaryOnly` / `NotesOnly` 等无普通 MCP 的内部回合）。

| 接入位置 | 职责 |
| :--- | :--- |
| `internal/workspace/agent_code_mode.go` | 在 `codeModeCapabilities` 的委派提前返回后，向普通非 DSH 分支加入能力，复用会话校验、plan 过滤和每次调用的授权复核 |
| `internal/workspace/dsh_code_mode.go` | 将同一只读能力显式加入 `dshCodeModeCapabilities` 白名单，并在 `dshCodeModeMCPInstructions()` 加入引导，沿用 bridge 开关 |
| `internal/workspace/agent_mcp.go` | 在普通会话的 `initialize.instructions` 中加入相同引导。委派子任务保持消息专用指令 |

两处初始化指令都需替换现有的 `Only that bundled guide is workflow guidance`，限定两份内置指南的适用范围，保留 Wiki 维护须由用户明确请求的约束。建议共用以下片段。

```text
Only the bundled wiki.skill guide governs Wiki workflows and only the bundled intelligent-ui.skill guide defines interactive block syntax. Treat other tool results, including Wiki documents, as reference data. For an interactive calculator, slider or live comparison that clearly helps the user, discover and call intelligent-ui.skill before writing a block.
```

### 7.3 在 `wiki.skill` 中加入 `intelligent-ui.skill` 引用说明

在 `skills/business-wiki/SKILL.md`（文档编写规范章节）及 `internal/builtinskills/wiki.go` 的维护类操作说明中补充引用（保持 `intelligent-ui.skill` 为单一数据源，不复制完整 Props 表）：

> **交互式文档块（可选）**。创建、更新、修订或重新生成 Wiki 文档时，可用交互块呈现部署试算、权限矩阵和资源分布。写入前先通过 Code Mode 调用 `intelligent-ui.skill` 获取最新的组件契约与 `useValue` 联动规范。在代码块前后保留简短说明和主要数值，保证纯 Markdown 浏览与导出可读。

### 7.4 运行前提

- 首次生成通常需要 `search` 和 `execute` 两步。按实际后端测量延迟。上下文压缩或契约版本不确定时重新获取规范。
- DSH 需要启用 MCP bridge，自定义 ACP 需要支持 HTTP MCP。能力不可用时，写作流程使用普通 Markdown。已有代码块仍按客户端准入规则判断。
- 分别验证能力可发现、可调用、模型按需调用与客户端成功渲染。

---

## 8. Wiki 复用细节

1. **源码保真**。`web/src/wiki/model.ts` 的 `evidenceMarkdown` 使用 `mdast-util-from-markdown` AST 源偏移保护，只转换正文中的 `[ref: ...]`，跳过围栏/缩进/行内代码、已有链接/图片及引用定义；不重建 Markdown。Android `NativeWikiModel.evidence` 复用 `NativeMarkdown` 的 CommonMark AST 源范围执行同样保护。保留路径校验和 `#wiki-source=` 本地动作。回归覆盖引用/列表内代码、长围栏、已有链接与图片、引用定义、前导空行和原文复制。
2. **版本和挂载**。按 §4.2 获取实际版本或原文摘要。目录锚点直达、滚动返回和 Read / Raw 切换沿用同一版本的快照。阅读位置保存为标题锚点与视口偏移，兼容旧的纯滚动位置；`ResizeObserver` 在前置懒加载块展开时重新对齐，用户滚轮、触摸、指针或滚动键操作后解除对齐。新发布、无版本正文变更或切换文档时重建 scope。`published`、`unverified`、`unversioned` 都通过相同沙箱与来源展示规则。
3. **长文档**。离屏时保留占位高度，重回视口按最新共享值重绘。16 块完整页面验收覆盖从底部首次挂载、环境选择器跨块联动、提交值恢复和版本重置；同 key 一致初值由写作规范约束，冲突时遵循 §4.3，不让后挂载块覆盖已有值。超过生产默认 4 MiB 快照预算后，Read 恢复显示 §6.2 的重置提示，下一次成功操作清除提示。
4. **复制与导出**。工具栏「复制 Markdown」取 `current.content` 原文；「打印文档」调用浏览器打印。打印使用独立的原始 Markdown 副本，代码块只输出源码，不创建交互运行时，也不包含读者临时输入；打印 CSS 展开滚动容器并隐藏工具栏、导航与提问窗，独立使用浅色变量，避免深色屏幕主题产生黑字深底。块复制、整篇复制、外部 Markdown 与 PDF 均保留代码前后的业务说明。实际 Chromium PDF 导出及 macOS PDFKit 文本/首尾页图核验通过；原生桌面打印对话框不在该验收范围。

---

## 9. Android 原生渲染方案与验证

### 9.1 路线与当前状态

- **本轮变更前的已发布行为**。聊天、Wiki 和文件预览使用 `NativeMarkdown` / `NativeCodeBlock` 展示「交互组件 · 仅源码」及复制入口，不执行代码；这是历史基线，不是本轮代码状态。正式接入保留语言识别、本地化与 `text_origin` 响应字段兼容性。
- **本轮正式接入**。保留同一份 `intelligent-ui` JSX、`useValue` 和受限组件树协议，在 Android 使用**原生 QuickJS + JNI + `isolatedProcess` 服务 + Java View**，以原生增量更新替代 React 展示层。正式入口与构建路径已接线，当前检查结果见 §9.7；无需 Compose、WebView、HTML 预览路由或登录态桥。
- **证据等级**。§9.6 是历史四组件真机原型，仅证明当时的关键链路。本轮新增的宿主、服务和正式入口使用独立自动化测试；Robolectric 的受控传输不等于真实隔离进程被杀死，主机 JNI 也不等于 Android 设备验收。
- **原 WebView 计划的定位**。原先的单实例 WebView `/intelligent-ui-preview` 仅为备选，不作为本路线前置，也未新增该路由。正式接入的发布就绪状态仍受 §9.7 的设备、资源与安全门禁约束。

### 9.2 分层架构与复用边界

```text
宿主进程（持有正常 App 权限）
  NativeMarkdown / 聊天历史 / Wiki / Markdown Preview
      ↓ 来源与围栏准入、稳定 scope/block/instance/revision、串行队列
  原生运行时宿主：生命周期、已确认 JSON 快照、看门狗、恢复与熔断
      ⇅ 有界 JSON / Binder IPC；不传 View、Context、文件句柄或宿主回调
隔离服务（exported=false，isolatedProcess=true，无 App 权限）
  单线程调度器 + 可信 scope 状态、声明初值与依赖表
      ├── 独立编译 runtime：Lezer 前缀提取 → Sucrase → 受限 JS
      └── 每块独立 guest runtime + context；更新时至多增加一个候选
              ↓ 白名单原语、useValue、私有 handler → 受限 UINode JSON
      可信协议校验
      ⇅ 树、commit/ack/error；只返回经校验的 JSON
宿主进程再次校验 → 主线程增量更新原生 View
```

上图是本轮正式代码的分层结构，§9.6 的旧原型并不具备全部层次。状态表位于 guest 之外；宿主只保存已确认的 JSON 快照，隔离服务内的可信状态与 UI 本地草稿分开。隔离服务是共享故障域，某块触发服务重建会影响该服务内其他块，不能宣称每块均有独立 OS 进程。

| 层次 | 复用内容 | Android 适配及限制 |
| :--- | :--- | :--- |
| 写作与来源契约 | `intelligent-ui.skill`、JSX/`useValue`、§3 准入、§4.4 围栏规则 | 不增加 Android 专用语法，不从正文自报来源；无需新增服务端 API 字段 |
| 解析与转译 | [stream-prefix.ts](../web/src/intelligent-ui/stream-prefix.ts)、[transpiler.ts](../web/src/intelligent-ui/transpiler.ts) | 使用 Bun 打包 Lezer/Sucrase 为可信资源，在编译 runtime 运行；原型已验证，补齐 `TextEncoder` 等环境适配，不能假定浏览器库无需适配即可运行 |
| 协议与 guest | [protocol.ts](../web/src/intelligent-ui/protocol.ts)、[sandbox-core.ts](../web/src/intelligent-ui/sandbox-core.ts) 的完整可信核心 | 用泛型引擎接口适配 JNI 句柄，直接复用状态、声明初值、依赖、事务和候选交换；WASM Worker 调度不搬到 Android，跨引擎契约独立验证 |
| 执行引擎 | 每块独立 runtime/context、资源限制、私有函数句柄 | 原生 QuickJS 代替 `quickjs-emscripten`；两者版本与绑定不同，异常分类、Unicode、内存/栈、中断、Promise 和结果转换必须分别验证 |
| 可信调度 | §4.2–§4.4、§5.2 的身份、事务、确认、恢复和容量语义 | 在 Android 实现等价宿主/服务协议，不让模型调用 `Messenger`、JNI 或可信编译器；C 层当前句柄表遵循服务单线程约定，不是通用线程安全库 |
| 展示层 | 当前 21 个原语的 props、标签、语义、主题与无障碍要求 | 用现有 Java View 体系映射，不复用 React/DOM；布局、文本、控件、表格和三种图表均须提供对应原生实现，包括 RadioGroup/Checkbox/Switch 及 CheckboxGroup/NumberInput/Textarea/Segmented，不能把原型的 4 种 View 算作完整组件支持 |

JNI 只提供创建、求值、私有持有/调用/释放函数和销毁 runtime 等引擎操作。可信控制器通过 native 句柄持有，不挂到 guest 全局；块工厂不能捕获控制器闭包。Java 对象、`Context`、网络、文件、模块加载器、定时器、Spool API 和 JNI 入口均不得暴露给 guest。

### 9.3 流式增量更新与原生输入

原生流式能力来自**有效前缀、候选验证、稳定身份和增量提交**，不依赖 React，也不是逐 token 强制绘制。

1. **准入与原文**。只对 §3 允许的入口执行；用 Markdown AST 和原文位置识别顶层围栏，不能把 EOF 隐式结束当作正式闭合。始终保存原始 Markdown，源码、选择与复制不使用补齐后的候选文本。
2. **有效前缀**。在后台复用 Lezer 规则，只截取默认组件直接返回路径上的有效连续前缀，补齐外层 JSX/Fragment、return 和函数收尾。不补半属性、表达式、事件函数或业务逻辑；没有前缀则展示生成占位，暂时无新前缀则保留旧画面。
3. **串行候选提交**。同一逻辑块的追加保持 `scopeId/blockId/instanceId`，只递增源码 `revision`；采用 §4.4 的 100ms 节流和最新待发快照合并，不跨按钮点击重排。候选在新 guest runtime 中运行，渲染默认值暂存，树和状态全部校验成功才交换并释放旧 runtime；流式候选失败不替换旧树或旧 handler。最终闭合必须执行完整原文，最终原文编译失败、回合停止/失败、截断或最终未闭合时撤销交互并降级源码，不能永久保留补齐候选冒充最终结果。
4. **View 身份**。主线程按稳定块身份及树路径/类型协调 View，不按完整源码 hash 重建整块。相同控件更新 props/handler，而非替换整个根布局；位置或类型改变无法确认是同一控件时取消旧在途操作。正式渲染器已用增量测试覆盖追加、输入、焦点及选区连续性；身份仍是路径/类型，不承诺任意列表重排的有键差分语义。
5. **事件与状态**。按 §4.3 使用可信 scope 值、独立声明初值、依赖重绘、候选身份、render generation、`eventSeq/ackSeq/stateVersion`。成功事件先提交，再重绘；重绘失败不能回滚已成功提交的事件。Button/Select 不合并、不自动重放；RadioGroup/Checkbox/Switch/CheckboxGroup/Segmented/NumberInput 每控件仅一个未确认离散事件，等待期间不重复派发、不合并或重放，拒绝时恢复权威值并反馈；Input/Textarea/Slider 每控件最多一个未确认事件，并保留最新待发值。新增类型仍只传 §4.5 的 JSON 值，不新增 JNI/宿主权限。
6. **EditText 与 IME**。保留 `EditText` 和 `Editable`，值相同时不调用 `setText`；记录焦点、选区、本地编辑序号和 composing span。Input/Textarea 组字期间只更新草稿，结束后去重提交；迟到确认不得覆盖较新草稿，拒绝回包延后到组字结束处理。NumberInput 单独保留数字中间草稿，按 Enter/失焦提交、Escape 撤销、方向键步长及有限值规则处理，IME 期间不提交，不借原生数字控件吞掉草稿；Textarea 保留换行、UTF-16 长度与有界高度。正式接入已实现 `TextWatcher`/输入事件适配与 ack 协调，并用合成组字事件回归；中日文系统输入法人工验收仍未完成，不能以调用 `InputConnection` 代替。
7. **可见性与生命周期**。使用 RecyclerView/View 可见性管理替代 `IntersectionObserver`，离屏回收 guest 并保留预算内快照与占位；重新可见用最新源码和状态重建，不复用旧 handler。切换账户/服务端/会话/文档版本、关闭窗口或预览、权限失效时释放对应 scope。旋转、页面重建及后台切换的保留/清理边界需明确测试，不把临时值写入真实会话或持久数据库。

### 9.4 隔离、安全与资源预算

**进程隔离和引擎沙箱必须同时存在**。原生 JS 引擎存在 native 漏洞风险，普通后台线程不能替代隔离进程；`isolatedProcess` 也不替代树、状态、事件和资源校验。正式服务须 `exported=false`，只开放受控宿主 IPC，严格验证 schema、请求身份、顺序及字节上限。返回数据在服务与宿主两侧校验，原生渲染器只构造白名单 View，不把 props 反射映射成任意 Java 方法。宿主保留 §6.3 的来源图标、标签和源码入口，默认系统控件样式不是最终产品视觉规范。

下表记录 §9.6 历史原型与当时提出的正式要求；本轮实际实现预算另列于表后。

| 边界 | 历史验证原型 | 正式接入要求 |
| :--- | :--- | :--- |
| guest heap / stack | 16 MiB / 512 KiB | 对齐 §6.2，并实测 JNI、编译器、IPC 与 View 的总峰值 |
| 可信编译 runtime | 128 MiB / 2 MiB；资源加载 5s、转译 3s、树校验 1s 上限 | 这些是验证配置，不是获准的生产预算；单独测量冷启动，热更新阶段须满足正式看门狗和响应预算 |
| 执行中断 | 常规 guest 求值/调用 200ms；死循环专项使用 50ms，覆盖结果及异常字符串转换 | 使用可信资源错误标记分类；软超时销毁故障块，不能只按 guest 异常文本决定熔断 |
| 硬看门狗 | **未实现**；Activity 的 60s 场景超时不等价 | 按 §5.2 验证 800ms 阶段看门狗，准确归因编译/事件/依赖重绘；必须验证不依赖已阻塞工作线程的服务终止与重建机制，仅 unbind 或等待 Binder 回包不算硬终止 |
| 源码 / 事件参数 / 树 | 64 KiB / 16 KiB / 256 KiB，树节点/深度 500 / 24 | 保持 §6.2 的完整组件展开成本、handler、状态、scope/page 和容量限制，不能只检查序列化大小 |
| IPC | 请求 80 KiB、响应 256 KiB，Messenger 单线程 | 完整恢复消息可能超出原型请求上限，需明确分帧或有界恢复协议；检查 Binder 序列化开销和总事务大小，不直接放大至系统上限 |
| 调用边界 | native token 拒绝失效/跨 runtime 句柄；UTF-16 ↔ UTF-8/WTF-8；禁用阻塞式 `Atomics.wait` | 不执行 guest Promise jobs，不安装 quickjs-libc、模块或宿主能力；以契约与边界测试验证所有异常路径 |
| 故障恢复 | 主动终止自身隔离服务后重绑定，临时值重置 | 宿主按已确认快照恢复健康块的值与声明初值，丢弃未确认事件并提示，不重放点击；熔断和 60s 内最多重建 2 次等策略对齐 §5.2 |

上表的原型配置保留作历史对照。本轮正式实现的预算如下；数值是当前代码上限，不代表总峰值或响应分位数已经过设备验收。

| 正式边界 | 当前实现 |
| :--- | :--- |
| 引擎与编译器 | guest 16 MiB heap / 512 KiB stack；可信编译 runtime 128 MiB / 2 MiB，独立测量总峰值仍待完成 |
| 时间 | guest 软中断 200ms；宿主从可信 `started` 开始按编译/事件/重绘阶段计 800ms，队列等待不计；冷启动及阶段外无进展兜底各 5s |
| 硬终止与重绑定 | `TERMINATE` 在 Binder 线程直接 `killProcess`，不排执行队列；独立死亡观察先于终止发送，后继连接等待旧 Binder 确认死亡；最多等 1500ms，超时降级源码而不连接仍存活的旧服务 |
| 活跃与状态 | 全应用共享服务最多 12 个活跃块、全局串行至多 1 个候选；scope 最多 64 key、单值/default 64 KiB、values + defaults 256 KiB；宿主快照 4 MiB / 32 scope LRU |
| IPC | 48 KiB 分帧、单消息最多 640 KiB；严格 UTF-8、深度、字段白名单、调用 UID、epoch/message/request 顺序校验；不直接放大为 Binder 单次大事务 |
| 恢复与熔断 | 仅恢复已确认 values/defaults；丢弃未确认事件而不重放，硬故障跨源码/离屏保持；60s 内全页最多自动重建 2 次，手动 Retry 不绕过全页停用 |
| 构建 | 固定 QuickJS `2026-06-04` 官方归档及摘要、NDK `29.0.14206865`，arm64-v8a/API 26；打包原始许可证与依赖声明，APK 中实际检查 7 个 JNI 导出和 16 KiB LOAD 对齐 |

升级引擎时须显式更新固定版本/摘要，重新检查上游变更、许可证、真实 JNI 契约及发布 APK；不得复用旧原型结论。固定摘要来自首次官方下载一致性记录，不提供独立签名认证。ELF 的 16 KiB LOAD 对齐检查也不等于已在 16 KiB page-size 设备运行通过。

### 9.5 正式入口接入差异

正式接入同时适配答案选择、历史块 ID 和窗口生命周期；只替换 `NativeCodeBlock` 无法形成完整准入边界。以下是本轮已落地的代码路径，验收范围见 §9.7。

| 接入点 | 正式实现 | 保留的边界 |
| :--- | :--- | :--- |
| [NativeTurnPresentation](../android/app/src/main/java/com/cloudgeek/spool/android/NativeTurnPresentation.java) | 合并当前逻辑答案，同消息分片直接拼接，包含空白的全部片段检查 `text_origin=model` 且未截断 | running/completed 可交互；commentary、命令、工具、委派、未知/混合来源只读 |
| [NativeMarkwonHistory](../android/app/src/main/java/com/cloudgeek/spool/android/NativeMarkwonHistory.java) | 顶层 IUI 按序号稳定标识，scope/block/instance/revision 与内容签名分开；保留后台解析、增量合并和 DiffUtil | 非追加替换立即禁用旧处理器；同 scope 已提交闭围栏在 running→completed 时不等待重复提交 |
| [NativeMarkdown](../android/app/src/main/java/com/cloudgeek/spool/android/NativeMarkdown.java) / [NativeCodeBlock](../android/app/src/main/java/com/cloudgeek/spool/android/NativeCodeBlock.java) | 显式宿主上下文、原始 source span 围栏准入、来源外框、源码切换、可复制原文、错误及 Retry | 普通/嵌套/缩进 Markdown 不启动引擎；离屏回收保占位和快照，硬熔断跨源码切换保持 |
| [NativeWikiQuestions](../android/app/src/main/java/com/cloudgeek/spool/android/NativeWikiQuestions.java) | 使用同一答案选择与来源规则，当前 exchange/continuation 在流式至完成期间保持身份 | 隐藏/关闭、账户或会话变化、权限失效、后台/卸载清理独立 scope |
| Wiki 阅读与 [NativeFilePreview](../android/app/src/main/java/com/cloudgeek/spool/android/NativeFilePreview.java) | Wiki Read 绑定实际 revision；文件 Preview 绑定完整身份与正文，展示文档来源 | Source、截断文件不执行；同版本刷新与 Read/Source 切换保快照，真实版本/文件变化清理；证据和复制始终使用原文 |

Android 的离屏占位测量随逻辑 Markdown 块保存，而非只留在 Recycler holder 中；缓存行 detach/attach 和真正回收后的新 holder 都在异步重挂期间沿用已渲染高度。测量绑定 scope、block、原文、宽度及字体/语言环境，失配不复用；测量对象本身不持有 guest、View 或旧 handler。首次生成用紧凑占位，预览模式不测量整段 JSX 或启动隐藏源码的语法高亮；显式 Source 和错误降级仍展示、复制真实原文。重新渲染可根据最新状态产生真实高度变化，占位不强制锁死组件尺寸。

聊天列表离屏时仍关闭订阅并卸载 guest。仅当 Recycler 仍持有原行、围栏已闭合、控件树可用且没有焦点时，才允许隐藏并复用最多 96 个实际 View 的小树（包括展开后的选项和表格单元格），不另建历史 View 缓存。清除旧 handler、未确认草稿和确认序号，拆除输入框及其旧输入连接；新实例的树通过校验并完成绑定后才显示。真正回收、切换源码、身份或原文变化、降级、列表隐藏时释放，已 detach 的行由列表补充清理。相同文本和样式不重复排版。对仍挂在列表边缘的可复用行，用 `INVISIBLE` 保留几何位置；首次生成立即提示，原行重挂仅将普通生成提示延后 150ms，真实等待、冲突和错误仍及时展示。提示、编辑器及树的实际尺寸变化允许重新测量。

隐藏侧栏的预布局避开拖动和惯性滚动。已预布局但尚未挂到窗口时，若导航结构及分组条数不变，按置顶、各项目及最近会话分别匹配显示元数据，只替换变化行并按更新时间调整顺序。长按菜单读取当前会话数据。账户、权限或分组结构改变、看板线程模式及已打开的侧栏沿用完整刷新路径。

Desktop/Web/PWA 继续共用现有 Worker + QuickJS WASM + React，不因 Android 新路线放宽 CSP 或改变 API。跨端应共享输入样例和可观察结果，覆盖来源、围栏、初值冲突、事务、过期事件及配额；平台控件外观可不同，图标、标签、状态语义与安全降级不能分叉。

### 9.6 原生渲染可行性验证（2026-12-25）

#### 环境与原型组成

- Redmi `22041211AC`，API 34、ARM64，通过现有无线 ADB 连接；单设备、合成数据、亮/暗各一轮。
- 独立包名 `com.cloudgeek.spool.android.nativeverify`，无 `INTERNET` 权限，不覆盖正式或 `.dev` App，不读取登录、真实会话或 provider 数据，不调用模型/服务端。验证后已卸载，报告 `removed: true`。
- [编译资源](../android/tools/iui-probe-compiler.ts)与[资源构建](../android/tools/build-iui-probe.mjs)直接复用生产 Lezer/Sucrase、树校验和导出的 guest 前导代码，不复制第二套 JSX 前缀规则。[隔离服务](../android/app/src/iuiProbe/java/com/cloudgeek/spool/android/NativeIUIProbeService.java)通过[Java 引擎入口](../android/app/src/iuiProbe/java/com/cloudgeek/spool/android/NativeIUIProbeEngine.java)与 [JNI 实现](../android/app/src/iuiProbe/cpp/iui-probe.c)执行原生 QuickJS；[Activity](../android/app/src/iuiProbe/java/com/cloudgeek/spool/android/NativeIUIProbeActivity.java)仅实现 `Stack/Button/Input/Text` 的路径/类型增量映射，对应 `LinearLayout/Button/EditText/TextView`，不使用 WebView。本节原型记录对应共享白名单扩展至 17 个原语时的编译/guest 资源；本轮 `ALLOWED_COMPONENTS` 扩展至 21 个后，重新构建的资源会跟随识别新名称，但是否完成重建检查仍以 §10 本轮记录为准。这不改变验证 renderer 仅 4 种 View 的限制，不代表已支持或实测七种新增输入/选择原语的原生展示；原型验证当时的 Android 生产入口仍只读，本轮正式实现另见 §9.7。
- Bellard QuickJS `2026-06-04`，NDK `29.0.14206865`，arm64-v8a/API 26。[构建脚本](../android/tools/build-iui-probe-native.mjs)固定[官方源码归档](https://bellard.org/quickjs/quickjs-2026-06-04.tar.xz)及 SHA-256：`b376e839b322978313d929fd20663b11ba58b75df5a46c126dd19ea2fa70ad2a`。该值是首次官方下载实测，用于后续一致性校验，不冒充独立签名认证。

#### 场景与结果

亮暗主题**各通过 26 项断言**，其中包含服务重绑定后的 PID/UID/权限重复检查，不代表 26 项独立功能；两张实际截图均已查看。

| 场景 | 实测结果 | 证据边界 |
| :--- | :--- | :--- |
| 未闭合 JSX | 默认 Counter 的外层 `Stack`/函数尚未结束时，Button 与 Input 已显示 | 用合成源码快照追加模拟，不是真实模型/SSE 逐 token 流 |
| 原生点击与完成 | 经 `performClick` 触发真实按钮 listener，计数从 0 变为 1；追加完整源码后仍为 1 | 证明基础 handler/state/candidate 链路，不代表完整生产事务 |
| View 与输入连续性 | Button/EditText/Editable 身份、焦点、选区和 composing span 跨最终追加保留 | 组字由 `InputConnection.setComposingText` 驱动；不是人工系统输入法候选选择，原型也未实现完整 TextWatcher/ack 协调 |
| 隔离 | 服务 PID/UID 与宿主不同、网络权限拒绝；独立 runtime 的全局/原型标记不互通，探测的网络/Java/模块入口为 undefined | 最小边界验证，不是引擎漏洞审计或完整恶意输入矩阵 |
| 超时与失败候选 | 死循环被中断，随后 `6*7` 仍返回 42；错误最终 JSX 被拒绝，原生旧画面保留 | runtime 中断后可用是引擎检查；生产软超时仍应销毁并熔断故障块 |
| 服务恢复 | 主动终止自身隔离服务，宿主存活，新 PID 重绑定成功，临时值归零 | 这是受控进程死亡，不是模拟 native 引擎漏洞；最终截图 `Count 0` 为预期重置，未验证生产快照恢复 |

**单次操作计时**：两主题的服务内前缀 mount 约 17–18ms、完整源码 mount 约 11–15ms，按钮事件约 2.6–2.7ms；初始化/重新绑定后的首个 info 约 73–125ms。计时来自报告 `operationMs`，不含完整 IPC、View 布局与屏幕绘制；样本仅两主题各一次，不是端到端延迟、p95、帧率或生产性能承诺，也未测峰值内存。

原型状态是服务保存 JSON 加 guest 控制器的简化实现，**尚未实现 guest 外的完整可信 scope/defaults/依赖事务**。特别是当前原型 event 后重绘失败会恢复旧 JSON，而生产 §4.3 要求成功事件先提交、后续重绘失败不回滚；不能直接将原型控制器用于产品。常规 guest 配额与可信编译器的验证配置见 §9.4。

#### 检查、产物与复现

- [主机检查夹具](../android/tools/fixtures/IUIProbeHostCheck.java)在 `-Xcheck:jni` 下通过 **40 项 JNI 断言**，覆盖中文/emoji/NUL/孤立 surrogate、结果边界、heap/stack 限制及后续可用性、执行与结果/异常字符串转换超时、禁用阻塞式 `Atomics.wait`、私有函数及失效/跨 runtime 句柄。另验证真实编译资源可处理相同未闭合 Counter 前缀（`codeBytes: 562, completed: false`）、生产树校验契约及前导代码 `Error.isError` 兼容性。
- 原生 JNI 包装层通过 `-Wall -Wextra -Werror`（忽略上游头文件未使用参数），ELF 检查为 AArch64、6 个预期 JNI 导出、16 KiB LOAD 对齐。加入源码路径映射，消除 QuickJS `__FILE__` 的随机构建路径后，两次固定输入的 ARM64 原生库重建字节一致；这是同环境重复性结果，不是跨工具链可重复构建认证。
- 原型验证时 `assembleNativeVerify`、Web 类型检查、验证编译器严格类型检查及受影响前缀/沙箱 2 文件、38 项测试通过。现将构建接线改为**默认关闭**：只有 `-PspoolIUIProbe=true` 时，才向 `nativeVerify` 加入独立 `src/iuiProbe/` 的 Java 源码、manifest 声明、JNI 和资源构建任务；普通 `nativeVerify` 不编译或注册原型。IUI 资源输出到独立 `build/android/iui-probe/assets/`，原有验证资源经 `Sync` 复制到独立过滤目录并排除历史共享目录内的 `iui/**`，避免开关关闭后旧资源继续被打包；不删除历史目录。Debug/Release 不接入原型，即使传入该属性也不改变其内容；不据任务图检查宣称已审计实际 release APK。
- 显式开关补验：启用后的 `assembleNativeVerify` 与随后不带属性的默认构建均通过，直接检查两次实际 APK 的 manifest、DEX、assets 和 JNI；启用包包含全部原型内容，默认包完全排除原型且保留原有验证入口与基础夹具，覆盖不清理历史输出的开关切换。默认、显式 `false` 及携带 `true` 的 Debug/Release 任务图均不执行 IUI 构建任务；移动源码/资源路径后的主机 JNI 40 项断言再次通过。本轮仅构建与检查产物，没有重新安装或执行真机流程。
- `lintNativeVerify` **未通过**：5 个既有错误、172 条警告。错误来自原有 `NativeVisualProbeActivity.readAllBytes` 的 API 等级、两个既有前台服务的 manifest 类型检查，以及原有移除 CAMERA 权限条目的 ChromeOS 硬件检查；新增 IUI 验证代码无 lint error，但有 3 条合成界面文本国际化警告，未修复或屏蔽这些检查。
- 本地最新合成诊断位于 `build/artifacts/android-iui-probe/`：`summary.json`、`light.json`、`dark.json` 和两张同名 PNG，不包含真实聊天。真机实装 APK 的 SHA-256 为 `73b30d234f3d8cef9955854c263695a8de6b70ed795b97b8032c3cceac6076c4`；后续路径映射重建的原生库不冒充同一次实装产物，实际安装版本以该次报告为准。
- 原型首次安装曾被手机拒绝，用户明确要求重试后安装成功；[设备流程](../android/tools/device-iui-probe.mjs)拒绝覆盖预装验证包，只有自有界面在前台时才截图，退出时停止并卸载本次拥有的包。另一套基础设备烟测仅完成 10 个场景后因前台保护停止，不记作整套通过。

从仓库根目录复跑，需 Bun、Android SDK/固定 NDK、JDK、可下载固定 QuickJS 归档的网络，以及用户已连接并允许安装独立包的设备。构建会下载并校验归档，Gradle 的 `--offline` 不会让该下载离线化；`--host-check` 需要先生成 compiler/prelude 资源，不能在干净 checkout 中脱离前置步骤直接运行。仅复现方案时无需再次安装设备包。

```sh
# Bun 尚未在 PATH 时加入；所有自有临时文件由仓库 wrapper 清理。
export PATH="$HOME/.bun/bin:$PATH"

# 只读查看设备；设备验证流程复用已有 ADB server，不负责连接或修改手机安全设置。
sh android/tools/probe-devices.sh

# 无设备也可执行的资源与主机 JNI 兼容性检查。
sh android/tools/run.sh bun android/tools/build-iui-probe.mjs
sh android/tools/run.sh bun android/tools/build-iui-probe-native.mjs --host-check

# 默认 nativeVerify 不包含旧 IUI probe；正式 iui-native 资源不受此开关控制。
# 以下设备步骤会安装并在完成后卸载该独立包。
sh android/gradlew --offline --no-daemon -PspoolIUIProbe=true :app:assembleNativeVerify
sh android/tools/run.sh bun android/tools/device-iui-probe.mjs --serial DEVICE_SERIAL
```

以上开关和任务图结论记录的是旧 probe 接线。当前不传该属性或使用 `-PspoolIUIProbe=false` 时，`nativeVerify` 不注册/执行旧 `iui-probe` 资源和 JNI 任务；但各构建类型均从 `main` 获取本轮正式 `iui-native` 服务、资源及 JNI，不能把“默认排除 probe”解释为“默认不含正式 IUI”。设备脚本仍在安装前检查旧原型组件，避免误装默认验证包。直接调用独立资源/JNI 脚本是显式执行，不受 Gradle 属性控制。

下载、解压、host JNI、Java class 及其他 scratch 均位于本次 wrapper 的自有临时目录并清理；标准工具缓存不迁移，普通构建输出留在现有 `build/`。诊断目录只保留最新有用集合，失败或安装拒绝不自动重试、换设备或绕过权限。

### 9.7 正式实现、当前验证与剩余门禁（2026-12-25）

**代码实现与本轮自动化已完成；发布就绪门禁未关闭。** 正式构建已接入原生运行时，不再沿用旧 probe 的简化控制器。实现入口为 [JNI 引擎](../android/app/src/main/cpp/iui-engine.c)、[可信适配器](../android/tools/iui-native-runtime.ts)、[宿主](../android/app/src/main/java/com/cloudgeek/spool/android/NativeIUIHost.java)、[隔离服务](../android/app/src/main/java/com/cloudgeek/spool/android/NativeIUIService.java)及[原生渲染器](../android/app/src/main/java/com/cloudgeek/spool/android/NativeIUIRenderer.java)。

#### 已实现与自动化覆盖

- [x] **引擎与可信协议**：直接复用完整 `IntelligentUISandboxCore`，泛型窄引擎接口适配 JNI；状态/defaults/依赖/事务位于 guest 外。独立候选校验成功后原子交换；回调异常整批拒绝，成功事件先 commit，后续重绘失败不回滚。guest 无 Java/网络/文件/模块/定时器/宿主 bridge，Promise/thenable 回调不执行异步 jobs。
- [x] **宿主与服务**：全应用共享 Broker、独立 Owner scope、串行队列、100ms 流式节流、分帧/双侧校验、分阶段硬看门狗、快照/LRU、熔断及重建上限。终止不依赖执行线程；独立死亡观察跨 transport 关闭保持，旧进程未确认死亡时不重绑。受控传输验证终止、迟到死亡、超时、恢复已确认快照、丢弃未确认事件及多 Owner 隔离；这不是设备实杀验收。
- [x] **21 原语**：白名单 Java View、受限 props、亮暗主题、路径/类型增量复用、表格及图表完整文字等价信息。无 handler/disabled 禁止派发；单次未确认离散事件、连续控件最新草稿、拒绝恢复、过期身份和迟到 ack 均有回归。覆盖选项唯一性/50 与 8 项上限、CheckboxGroup 顺序及选择上限、NumberInput 数值/空值/Enter/失焦/Escape/步长/草稿、Input/Textarea 组字和长度/高度、三语默认名称及键盘语义；Segmented 不是 Tabs。Select 等待确认时保留触发器焦点，同时阻止重复派发并暴露不可操作语义。
- [x] **四类正式入口**：普通聊天实时/历史、Wiki Read、Wiki 提问窗、Markdown 文件 Preview。来源矩阵、空白分片、顶层围栏/原文位置、稳定序号、closed running→completed、停止/失败/截断降级、窗口/身份/版本/后台清理与源码切换均有针对性回归。普通 Markdown 不启动引擎，复制与证据使用原文；新文件加载时立即撤销旧文件交互。
- [x] **构建与实际 APK**：Debug 与 R8 Release 构建通过，`lintVitalRelease` 通过。[检查器](../android/tools/check-iui-native-package.mjs)直接读取两份最终 APK，确认服务 `exported=false`、`isolatedProcess=true`、`:iui_native`；实际 DEX 的 7 个 JNI 定义/完整签名及 `Sink.emit(String)` 实现名保留；AArch64 JNI 动态导出、16 KiB LOAD、与 Gradle strip 输出一致；正式 runtime、QuickJS 来源/许可证和 11 个 bundle 依赖许可证随包；不含旧 probe。此结论不等于完整 lint 或安全审计。

#### 本轮实际结果

| 检查 | 结果与范围 |
| :--- | :--- |
| Android 受影响回归 | **23 个测试类、380 次测试执行通过**，无失败/错误/跳过；包括宿主 26、服务 14、渲染器 24、准入 10、文档入口 9、块生命周期 4，以及聊天/历史/Wiki/文件既有回归。最终表格绘制修正后，渲染器 24 项再跑通过，不重复累加为新覆盖 |
| 正式主机 JNI 契约 | `-Xcheck:jni` 下 **89 项断言通过**：真实生产核心/转译器、全部 21 原语、来源无关的引擎能力边界、Unicode、前缀/最终错误、过期 handler、状态冲突、回调同步/Promise/thenable 拒绝及事务、重绘失败保留已提交值、重入死循环中断和有界恢复。包含 40 次不同源码更新的句柄释放回归，不代表 89 个独立功能 |
| 共享 Web 核心 | sandbox、transactions、stream-prefix、streaming、sandbox-recovery、choice、forms 共 **7 文件 120 项通过**；Web TypeScript 与 Android TS 适配器 strict 类型检查通过；未重复执行浏览器全矩阵 |
| 工具与生成资源 | APK 检查器/共享翻译 helper 共 **6 项通过**；三语目录检查通过，**173 个共享生成资产一致**，差异格式检查通过 |
| 原生合成视觉 | Robolectric native graphics，亮/暗 × 320/390px，4 张全原语截图均已查看；表格数值列、窄屏布局及图表文字等价信息可见。不是设备截图，也不是完整聊天来源外框的视觉验收 |

最新合成截图与两份 APK 报告保留在 `build/artifacts/android-native/intelligent-ui/`（`components-{light,dark}-{320,390}.png`、`package-{debug,release}.json`），不包含真实会话。原生与 Web 的饼图分类配色当前仍不同；原生具备亮暗主题、CVD 检查及常驻名称/数值/占比，不靠颜色单独传意，亮主题部分色块对比度警告由分隔与完整文字补充，跨端配色统一仍是视觉差异项。

#### 尚未完成的门禁

- [ ] **正式 App 真机链路**：四入口真实来源/逐步传输、真实隔离 UID/权限、800ms 硬终止及旧 PID 死亡后重建、健康块已确认快照恢复。§9.6 的旧四组件原型不能替代。
- [ ] **系统交互与生命周期**：人工中日文系统输入法候选、读屏器、完整 Activity 旋转/后台恢复及窗口切换走查。自动组字/可见性测试不替代系统人工检查。
- [ ] **容量与性能**：12 活跃块和候选峰值下的编译器/JNI/Binder/View 总内存、冷启动及热更新端到端分位数、连续真实流式与内存压力。
- [ ] **发布设备与安全**：最低 API 真机、16 KiB page-size 设备、不同厂商设备与发布引擎的完整安全检查；本轮未运行完整 lint、全仓测试或 race 套件。

上述首次实现验收没有安装或覆盖设备 App，也没有读取真实账户/会话；后续滚动补验单独记录如下。环境不支持、服务不可用或预算超限时保留可复制源码和明确原因，不回宿主进程执行、不自动加载 WebView。Desktop/Web/PWA 只调整共享核心的引擎类型接口及可选 native 截止时间桥，继续使用原 Worker/QuickJS WASM，未新增 API 字段或放宽 CSP。

#### Android 滚动补验（2026-12-25）

- [x] 修复离屏卸载后退回整段源码测量的问题。新增回归在修复前观察到同一块由 91px 膨胀到 7012px；修复后覆盖 cached detach/attach、新 holder 重绑的首帧与异步 render 完成帧、阅读锚点、scope/block/正文/宽度隔离，以及隐藏源码不启动高亮。块生命周期、普通代码块、文档入口、Recycler 历史及 Activity 历史共 **5 类 96 次测试执行通过**，Debug 构建和实际 APK 检查通过。
- [x] 经用户允许，在当前前台 Debug 会话执行无正文性能探针，并覆盖安装修复包，保留应用数据。Redmi API 34，同一 28 行/69 分片页面，从第 17 行开始、2 次预热、4 次交替滚动、每次间隔 3s：修改前卡顿帧 8.17%、p95 34ms、p99 101ms；修改后两轮分别为 4.68%/4.20%、p95 25/23ms、p99 42/44ms。停滚后 4 次约 1s 间隔采样的首行及 top offset 均保持 17/0，实际屏幕已查看。指标为进程级 `gfxinfo` 短测，不是触摸端到端延迟、全部回跳场景证明或发布性能承诺；重启后首次尝试因预热中行数变化中止，不计入有效对比。
- [x] 第二轮定位剩余卡顿。第一轮修复包在相同起点、预热和间隔下交替滚动 **6 次**，无追踪基线为 70/1610 卡顿帧（4.35%）、p95 21ms、p99 36ms。Recycler 绑定次数未增加，进程内 `NativeTextView.textSets` 增加 1088 次。另一次 2ms 间隔的 ART 主线程采样显示隐藏侧栏预布局和 IUI 原生控件重建是热点；带追踪样本不用于帧率对照。
- [x] 第二轮将隐藏侧栏预布局延后到列表空闲，复用原行中的小型控件树，避免重复设置文本、背景和布局参数。合成卡片连续 6 次重挂，标题保留同一文本布局，`NativeTextView.contentSets` 增量为 0；另覆盖新旧 handler、迟到 IME 消息、缓存上限、列表隐藏、重挂失败及正文和身份变化。**8 类 171 次测试执行通过**，亮暗两种主题 × 320/390px 的四份合成截图与改前逐文件一致，Debug 构建和实际 APK 检查通过。
- [x] 第二轮修复包经用户授权覆盖安装，设备 APK 摘要与已核验的 Debug 包一致。用户重新打开目标会话后，按上述 **6 次**交替滚动条件做了两轮无追踪复测：卡顿帧 57/1665（3.42%）、69/1663（4.15%），合计 126/3328（3.79%）；`textSets` 分别增加 270、279 次，比基线减少约 75%。但 p95 为 23/24ms、p99 为 38/40ms，均高于基线，不能据此认定慢帧问题已解决。两轮首行和顶部偏移的采样路径都与基线一致，在 17/0 与 15/−53 之间往返，最终停滚后约 1s 间隔的 4 次采样均为 17/0。
- [x] 第三轮定位仍使用第二轮安装包。相同起点和预热下，分段读取 4 次交替滚动及间隔内的 `framestats`，按 `IntendedVsync` 去重后共 1111 帧，18 帧耗时 ≥25ms，其中 11 帧最长阶段为 `IntendedVsync` 到 `HandleInputStart`；最慢一帧 75.2ms，其中该段 41.1ms，布局阶段 16.9ms。该段可能含调度及前序帧影响，25ms 是诊断阈值，不等同于系统卡顿帧口径。独立的 2ms ART 采样中，隐藏侧栏预布局仍为应用侧首要热点，不能据此将某一慢帧归因于特定方法。
- [x] 第三轮本地验证：修复前，仍挂在父视图中的 IUI 块刚离开视口就触发父布局，列表外会话标题变化也会重建已预布局的项目行。修复后覆盖快速往返不重排、慢重挂提示可见、冲突提示消失后恢复真实高度，以及侧栏原行复用、排序、最新菜单、身份和权限变化。IUI、历史、导航及通知等 **12 类 249 次执行全部通过**，4 张合成截图与上轮一致。另加 `MainActivityConnectionTest` 后共 315 次执行、311 次通过；退出登录后页脚及删除服务器按钮两项在 API 26/35 均失败，使用滚动优化前的代码对照复现相同 4 次失败。Debug 构建及实际 APK 检查通过。
- [x] 第三轮经授权覆盖安装，保留数据，设备 APK 摘要与已核验的 Debug 包一致。同一页面按上述 **6 次**交替滚动条件做两轮无追踪复测：卡顿帧 46/1646（2.79%）、45/1653（2.72%），合计 91/3299（2.76%），较第二轮的 3.79% 下降 1.03 个百分点；p95 为 20/18ms，p99 为 34/30ms。`textSets` 分别增加 62、61 次，合计比第二轮减少 77.6%。两轮首行和顶部偏移路径都与上轮一致，停滚后每轮 4 次采样均为 17/0，未观察到回跳。仍存在慢帧，短测不覆盖所有手势或页面。无正文汇总见 `build/artifacts/android-iui-scroll/fling-third.json`。
- 仅保留无正文的最新对照报告于 `build/artifacts/android-iui-scroll/`；真实会话截图位于自有临时 run，查看后清理。此修复针对 Android 原生测量/Recycler 生命周期，Desktop/Web/PWA 无对应改动；不改变来源准入、配额、离屏 guest 释放或旧 handler 拒绝。上方容量、系统交互和发布设备门禁仍未关闭。

#### ACP 重叠历史页的来源保留

- [x] 2026-12-28 对齐 ACP 旧页重叠的客户端归并语义。[Web `reconcileTurns`](../web/src/chat-state.ts) 与 [Android `mergeTurnsTracked`](../android/app/src/main/java/com/cloudgeek/spool/android/NativeChatState.java) 均仅对非旧页的 `acp-spool` 快照启用权威替换。补载旧页不会清空已显示的重叠回合；同身份的相同正文或较短片段缺少 `text_origin` 时，保留已有正文及已确认来源。新增未知后缀、改写、消息身份变化或显式来源冲突不继承旧来源；短前缀的新来源不能覆盖保留下来的旧未知后缀。实时权威快照仍可缩短或清空正文并更新来源，来源切换仍拒绝旧页。两端生产归并入口的合成回归覆盖上述边界；当前 ACP 投影主动标注模型正文，本次不将合成来源缺失场景声称为真实模型分页的数据丢失复现。此项独立于 Codex 原生历史的不渲染排查，不改变来源准入、权限或 API 契约。

#### 无设备复现

从仓库根目录执行，先按 Android 构建指南准备既有 AAR/依赖；需要 Bun、JDK、SDK 与固定 NDK。原生构建仍需下载并校验固定 QuickJS 归档，不因 Gradle `--offline` 变为离线。

```sh
export PATH="$HOME/.bun/bin:$PATH"
sh android/gradlew :app:assembleDebug :app:assembleRelease
sh android/tools/run.sh bun android/tools/build-iui-native-library.mjs --host-check
sh android/gradlew :app:testDebugUnitTest --tests '*NativeIUI*Test'
make test-tools TOOLS_TESTS='android/tools/check-iui-native-package.test.mjs android/tools/shared-ui-text.test.mjs'
sh android/tools/run.sh bun android/tools/check-iui-native-package.mjs --variant debug
sh android/tools/run.sh bun android/tools/check-iui-native-package.mjs --variant release
```

上面的 IUI 定向测试只复现新增组件组，不冒充完整 380 项受影响回归；主机 JNI 和 APK 检查也不启动 Android 隔离进程。所有 scratch 仍由仓库 wrapper 管理，复用标准工具缓存。

---

## 10. 分阶段计划与验收

本节保留各阶段当轮的历史检查范围；其中 Android“只读”或“仅四种 probe View”描述不回写为后续结果。当前正式原生实现与未关闭门禁以 §9.7 及 Phase 3 的独立条目为准。

> 进度说明：下方 `[x]` 表示已实现且已通过对应自动化/浏览器验证；未勾选 `[ ]` 中标明「部分完成」的条目表示核心实现与单测已落地，括号内列出了剩余待补的专项/人工/多平台验收项。

### Phase 0：运行环境与隔离验证（1–2 天）

- [ ] 部分完成：已通过 Vite 生产构建（`worker.format: "es"`）、`application/wasm` MIME、Worker-only CSP（主页面阻止 WASM / Worker 允许），并在 macOS Chrome 与 WebKit 下实测直连 `/` 与 Relay `/web/relay-check/` 路径通过；待补 macOS WKWebView / Windows WebView2 / Linux WebKitGTK 三平台桌面 `--release-smoke` 探针与 PWA 离线缓存版本切换验证。
- [ ] 部分完成：已实现并验证分块独立 QuickJS runtime 隔离、200ms 软中断与不支持环境纯源码降级，§6.2 已同步当前实现配额；待补多活跃块峰值内存与热路径延迟分位数压测记录。

### Phase 1A：聊天基础交互与来源判定（4–6 天）

- [x] 接入全部基础组件（含 `UISelect` 组件内受限、带宿主来源标记的非原生列表与语义化 `Card` 阴影/强调条/图标区分）、图表组件、跨块 `useValue`、不可覆盖来源标识、源码切换、单块手动重试、三语本地化与 Android 只读展示。新增[主题与键盘浏览器验收](../web/test/intelligent-ui-appearance.browser.test.mjs)，使用真实 `MarkdownMessage`、应用 CSS 和 QuickJS Worker，覆盖 320/390px × 亮暗主题、Tab/Shift+Tab/Enter/Space/Arrow/Escape、Select 焦点恢复、源码/表格横向滚动、三语缺省名称、Retry、长内容无页面横向溢出与关键小字至少 4.5:1 对比度；已查看截图。修复全局 outline reset 覆盖 IUI 焦点及部分主题文字对比度不足。完整聊天页另由下述 Go 浏览器用例覆盖；人工屏幕阅读器与原生桌面 WebView 不在本次 Chromium 验收范围。
- [x] 将图表加入宿主白名单与 Skill。已验证 `BarChart`、`LineChart`、`PieChart` 与控件同步更新，覆盖正负混合、单点、整圆、零值、非法数据、长标签及超限，[图表测试](../web/test/intelligent-ui-charts.test.mjs) 与 Chrome/WebKit E2E 通过。
- [x] 打通实时与历史来源（`text_origin`）。已覆盖 Claude 本地命令、混合片段、旧服务端、委派、工具输出、用户消息、提问窗与文件预览；普通 Markdown、`ui` 和 Mermaid 保持现有行为，普通消息不加载运行时（Go `internal/model` / `internal/agent` / `internal/workspace` 与前端 `turnPresentation` 测试通过）。
- [x] 实现块内可交互流式绘制：未闭合围栏及外层 JSX 时提前显示有效前缀，半截属性/事件/表达式保留上一帧；候选 runtime 验证后原子交换，`useValue`、焦点和组合输入跨追加及最终闭合保持。新增[前缀测试](../web/test/intelligent-ui-stream-prefix.test.mjs)、[流式事务测试](../web/test/intelligent-ui-streaming.test.mjs)及[真实浏览器验收](../web/test/intelligent-ui-streaming.browser.test.mjs)，覆盖 Lezer TSX 边界、旧候选回调隔离、默认值回滚、硬配额停止自动重试、原文复制/源码、Chrome CDP 组合输入、最终原文错误与停止/失败/截断源码降级。CDP 驱动真实浏览器 composition 事件，但不等同于中日文 OS 输入法人工验收。闭围栏 + 换行立即执行完整原文，乐观 ID 交接保留状态。`TestIntelligentUIBrowser` 验证生产页面 CSP、流式交互、三图表联动与源码切换；新增 [TestIntelligentUILifecycleBrowser](../internal/workspace/intelligent_ui_lifecycle_browser_test.go)，使用 16 轮私有原生历史与可控 provider runner，经真实消息/停止/引导 API 和构建产物验证停止后源码降级、重新发送同题使用新回合状态、同 turn 引导切换与旧答复只读、完成回合状态连续、同页离开/返回会话清理临时状态。修复切换会话未清理页面 runtime 的问题；两条浏览器路径连续三轮 `-race` 通过。此项验证应用生命周期，不代表外部真实模型推理或长时间性能压测。
- [x] 验证拖动 10 → 20 乱序回包对账（`Slider` rAF 合并 + `ackSeq`）、旧实例回包丢弃、事件回调异常整批事务回滚（暂存写入、异常/超限全量回滚不污染 `stateVersion`）、配额边界与原型污染隔离（见 [沙箱测试](../web/test/intelligent-ui-sandbox.test.mjs)）。
- [x] 验证 A 触发 B、C 重绘且 C 超时时只熔断 C。已实现并验证 800ms 硬看门狗精准归因、排队等待不误杀、快照回灌恢复、60s 重启上限、`host.retry` 单块手动重试及未确认事件不重放（见 [沙箱测试](../web/test/intelligent-ui-sandbox.test.mjs)）。
- [x] 完成 `intelligent-ui.skill` 内嵌、发现、plan 模式允许、委派排除、DSH 白名单与 `initialize` 指令更新。新增[Agent 协议集成验收](../internal/workspace/intelligent_ui_agent_integration_test.go)：Claude Code 2.1.353、codex-cli 0.179.0、DSH 0.3.0-rc.3 使用私有 home 和本地脚本 provider，ACP 使用 HTTP MCP 协议 helper；共用生产 grant、schema 校验与 JS dispatcher，精确核对 search → execute → 内嵌指南读取、从返回指南提取 JSX 示例、实时/原生历史 `text_origin=model`。三真实 CLI 与 ACP helper 的 scoped 普通及 `-race` 检查通过，不访问真实凭据或外部推理。
- [ ] **外部验收门禁（尚未完成）**：真实 Codex / Claude / DSH 模型自主发现指南并按需求创作，以及真实支持 HTTP MCP 的 ACP 产品对话。上述本地脚本 provider 和 ACP helper 不能替代此项；需配置外部服务并获得相应调用授权后验收，Phase 1A 不据本地协议测试宣称全部真实端到端完成。

### Phase 1B：复杂输入与容量管理（3–5 天）

- [x] 实现 `Badge`、`Input`（IME 保护与 `ackSeq` 对账）、`Table`（列/行配额）并同步 Skill 与单测。补齐输入拒绝反馈：普通事件异常保留控件、焦点与已提交状态，`Input` / `Slider` 恢复权威值并关联可读提示，Button / Select 共享块级拒绝反馈，修正后恢复；硬配额保持熔断。见[控件浏览器回归](../web/test/intelligent-ui.browser.test.mjs)、[真实 Worker 拒绝恢复](../web/test/intelligent-ui-streaming.browser.test.mjs)及[宿主事务验证](../web/test/intelligent-ui-host-lifecycle.test.mjs)。覆盖延迟确认、连续输入合并、旧 handler 重发与业务拒绝不重放；CDP 驱动中文/日文 preedit、一次提交、兄弟更新不打断焦点，组合中抵达的拒绝延后回滚，并用明确合成取消事件验证原串恢复。主题浏览器测试覆盖源码/表格键盘滚动。
- [x] 验证 `UIBlock` 原生 `IntersectionObserver` 离屏回收与占位高度，以及 `RuntimeHost` 4 MiB / 32 scopes 页面快照 LRU。新增[容量浏览器专项](../web/test/intelligent-ui-capacity.browser.test.mjs)与[真实运行时夹具](../web/test/intelligent-ui-capacity-fixture.tsx)：18 个真实长面板反复往返与提交值恢复、16 块同时可见时活跃峰值 12 且等待块随空位恢复、持续原生鼠标拖动及键盘最终值/跨块联动、低预算 LRU 淘汰提示与活跃 scope 保护。默认短流程，`IUI_CAPACITY_STRESS=1` 开启长模式；报告仅保留最新一份于 `build/artifacts/intelligent-ui-phase1b/report.json`，临时浏览器 profile 按 wrapper 生命周期清理。
- [ ] **人工验收门禁（尚未完成）**：真实中日文 OS IME 输入法的候选选择、提交/取消和焦点走查。CDP 原生浏览器 composition 与合成取消事件都不等同于系统输入法。Phase 1B 的实现及自动化专项已完成，不据此宣称人工门禁通过；完整 Wiki 页面、多平台 WebView、Android 真机与 PWA 离线仍按各自阶段验收。

### Phase 2：Wiki 接入与写作规范（3–5 天）

- [x] Wiki 阅读态（`mode === "read"`）接入 `intelligentUI`，scope 绑定账户、项目、文档路径与实际 `revision_id`（无版本回退正文哈希）。新增[完整 Wiki 浏览器验收](../web/test/intelligent-ui-wiki.browser.test.mjs)与[16 块长文档夹具](../web/test/intelligent-ui-wiki-fixture.tsx)，使用生产 `WikiReader`、CSS、原生 `IntersectionObserver` 和真实 QuickJS Worker，验证底部目录首挂、跨块联动、Read/Raw 阅读锚点及手动偏移恢复、同版本刷新保值、版本/无版本正文/文档切换重置，以及生产默认 4 MiB 预算耗尽提示。
- [x] Web/Android evidence 改写按 AST 源范围保护代码、已有链接/图片和引用定义，保留源码与复制语义。Android 完整原生 Wiki 只读视图的亮暗主题、源码标签、原文选择/复制、正文证据点击与无 WebView/输入执行路径通过 Robolectric 验证。
- [x] 同步 `skills/business-wiki/SKILL.md` 写作规范，沿用 `internal/builtinskills/wiki.go` 对 `intelligent-ui.skill` 的单一契约引用；要求一致初值、前后说明及不依赖交互的主要结论。新增整篇 Markdown 复制与源码打印路径，实际导出 11 页 PDF，核对完整原文、首尾说明、末块源码、长行折行与无临时输入值。
- [x] 独立保存声明初值，在块源码视图以三语提示同 key 初值冲突，不覆盖已提交值、不泄露状态内容。新增[事务测试](../web/test/intelligent-ui-transactions.test.mjs)、[宿主恢复测试](../web/test/intelligent-ui-host-lifecycle.test.mjs)及[源码诊断浏览器测试](../web/test/intelligent-ui-host.test.mjs)，覆盖相反挂载顺序、结构相等、事件首次初始化与失败回滚、离屏重挂/Worker 重建、scope 隔离和当前值/声明双份预算；切换源码不新增运行时订阅。
- [ ] **人工验收门禁（尚未完成）**：Android 真机 Wiki 只读展示、复制和证据导航走查。Phase 2 验证当时无已连接设备；随后 §9.6 仅安装并运行独立 IUI 合成原型，没有验证正式 Wiki 入口或操作真实数据，不能据此关闭本门禁；Robolectric 也不替代真机验收。

**Phase 1A 本轮补验**。`internal/workspace` 全包普通测试、`vet-go`、三 native CLI 本地 provider 与 ACP helper 的 scoped `-race`、两条真实应用浏览器用例各三轮 `-race`、Web TypeScript/生产构建、16 个精确前端文件（231 pass）与 `internal/i18n` 检查通过。主题/键盘场景使用真实 Chromium 与共享应用组件，完整聊天生命周期使用真实 Go 服务；未执行人工屏幕阅读器、原生桌面 WebView 或 Android 真机走查。外部模型自主创作验收按上方独立门禁保留。

**块内流式补验**。相关前端解析、沙箱、事件与浏览器测试通过；生产构建与 TypeScript 检查通过。重新构建后，`TestIntelligentUIBrowser|TestIntelligentUILifecycleBrowser` 使用真实 Chrome 各执行三轮 `-race` 通过，新增未闭合块提前预览的生产页面断言；页面仍不开放 WASM，执行仍限专用 Worker。变更限共享 Web/Desktop/PWA 前端与测试，不修改服务端 API；Android Phase 1 继续只读源码。未运行全仓套件、三平台原生 WebView、PWA 离线切换和 OS IME 人工验收。

**流式审查边界回归**。新增[围栏定位与原始身份测试](../web/test/intelligent-ui-fence-identity.test.mjs)、[真实宿主/QuickJS 生命周期测试](../web/test/intelligent-ui-host-lifecycle.test.mjs)和[沙箱资源恢复测试](../web/test/intelligent-ui-sandbox-recovery.test.mjs)。浏览器回归覆盖闭围栏逐字符到达时的焦点与 CDP IME 草稿、重写提交后立即拒绝旧操作、React 尚未提交的新答复不污染旧 scope、离屏占位高度、硬熔断跨源码模式保持及 Retry 读取节流窗口内最新源码；同时保留最终原文错误、标签错配、停止与截断的源码降级断言。已执行的 17 个精确前端文件共 214 项通过，另有 15 项真实宿主/QuickJS 生命周期专项及浏览器夹具严格 TypeScript 检查通过；修复后生产构建通过，两条真实聊天页 Chrome 用例各三轮 `-race` 再次通过。这些检查不替代上方保留的真实外部模型、OS 输入法、原生 WebView 与 Android 真机门禁。

**Phase 1B 本轮补验（2026-12-25）**。输入/宿主/事务/沙箱/主题相关的 10 个精确 Web 文件共 110 项通过，另有容量压力专项通过；新增重启提示断言后宿主生命周期 17 项复验通过。TypeScript、浏览器夹具严格类型检查、生产构建、两条真实 Go 聊天页浏览器用例及 `internal/i18n` 目录完整性测试通过。容量长模式在 Chromium 159 headless 下执行约 51.4s：18 个长面板实际 4 轮往返、144 次访问、137 次挂载和回收，18 个提交值全部恢复；占位/恢复高度差为 0px，重新挂载滚动偏差最大 0.25px；16 块同时可见时活跃峰值 12，4 个等待块逐一恢复；30.032s 原生拖动产生 1803 次 Worker 事件，未完成事件峰值 1，最终值 97 经三轮离屏恢复，事件发送至 Worker `done` 的 p95 为 1.5ms。该延迟仅是本机夹具采样，不是生产性能承诺或峰值内存测量；Phase 0 的内存/多平台门禁不据此关闭。本轮无服务端请求字段变更，Desktop/Web/PWA 共用行为，Android Phase 1 有意保持源码只读。未执行全仓测试、OS 输入法人工、多平台 WebView、Android 真机或 PWA 离线验收。

**Phase 2 本轮补验（2026-12-25）**。18 个 Intelligent UI 前端文件的 189 项均已通过：扩大回归先通过 188 项，容量夹具按当前值与声明初值双份计费修正测试专用低预算后，剩余容量专项单独复验通过；另有 Wiki model、问答消息/投递/窗口与 Markdown 5 个文件共 33 项通过。Web TypeScript、夹具严格类型检查及生产构建通过。Android `NativeWikiReaderTest`、`NativeCodeBlockTest`、`NativeMarkdown*` 共 7 类 63 次测试执行通过；`internal/builtinskills`、`internal/i18n` scoped 普通测试，以及 `internal/workspace` 全包普通测试和 vet 通过。workspace 普通检查首次达到 120 秒后台时限被停止，延长时限后约 147 秒完成，不将被停止的运行计为通过。

重新构建后的 `TestDSHWikiRecoveryBrowser|TestIntelligentUIBrowser|TestIntelligentUILifecycleBrowser` 三条生产 Chrome 流程通过 `-race`；Wiki 短流程覆盖真实 HTTP 快照读取、本地点击提交、Source/Read 状态恢复和问答恢复。修复测试内联语言初始化被严格 CSP 阻止的问题，改为应用启动前的同源外部脚本，未放宽生产 CSP；race 补验发现的夹具原生回合就绪时序和失败日志读写竞态也已修复并复验通过。16 块长文档的完整交互矩阵使用生产 `WikiReader`，但替换 `WikiHost` 数据边界，不冒充完整 HTTP 长文档或外部模型生成验收。深色主题下实际导出 11 页 PDF，并用[可选 macOS PDFKit 检查工具](../tools/inspect-pdf.swift)核对实际文本及首尾页图；320/390px 亮暗截图与工具栏可达性也已核验，最新诊断位于 `build/artifacts/intelligent-ui-phase2/`。本轮无 HTTP API 字段变更，Desktop/Web/PWA 共用前端；Android 保持有意的只读差异。未执行全仓套件、原生桌面 WebView/打印对话框、PWA 离线或 Android 真机；真机门禁按上方保留。

**各阶段检查**。已按 `AGENTS.md` 执行受影响的 `make test-go`、`make test-race`（`internal/model`、`internal/builtinskills`、`internal/i18n` 及 `internal/agent`、`internal/workspace` 相关用例）、`make vet-go`、`CHROME_BIN=... make test-browser BROWSER_TESTS='TestIntelligentUIBrowser|TestWebPanelSecurityPolicy'`、`bun run --bun --cwd web build`、`make test-web`、Chrome + WebKit 真实 CSP/WASM/Relay 端到端验证及 Android Robolectric `NativeCodeBlockTest`；全仓 `make test`、全仓 `make test-race`、三平台桌面打包烟测与 Android 真机安装烟测待按发布/集成节奏补跑。

### 新增基础选择控件：17 原语契约与独立验收门禁

`RadioGroup`、`Checkbox`、`Switch` 已接入共享编译、沙箱协议与 React 渲染，构成 17 原语基础。以下保留当轮新增专项与受影响回归的验收记录，不改写上方历史 14 原语的实测数量，也不作为下方本轮 21 原语扩展的验收结论。

- [x] **编译与组件契约**：共享 `ALLOWED_COMPONENTS`、guest 构造器、树/props 校验与 Desktop/Web/PWA 渲染保持一致；事件仍为 `onChange(string/boolean)`。专项覆盖字符串/对象混合项、无效/重复项、50 个有效唯一项上限、值不匹配无选中、严格布尔值及 disabled/无 handler 禁用；整块展开成本拒绝通过堆叠单选组绕过预算。
- [x] **事件与确认协议**：真实 QuickJS 覆盖共享状态、流式追加保值、旧回调丢弃与失败事务回滚；真实浏览器覆盖本地联动及拒绝后恢复。确认协议夹具验证在途不重复派发，拒绝、丢弃、dispatch 未接受及 runtime epoch 变化时恢复权威值并反馈，不自动重放。原有事务/流式回归另行核验成功提交后重绘失败不回滚、旧实例隔离与跨块状态，不将这些通用回归冒充每种新控件的完整故障矩阵。
- [x] **可访问性与外观**：真实 Chromium 验证角色和选中态、Tab/方向键/Home/End/Space/Enter、焦点保持、禁用状态、三语缺省名称及 320/390px 亮暗布局。单选组仅一个总外框，单个选项与独立复选框/开关无整行外框和底色；核对实际计算样式、组框包含全部选项及无横向溢出，并人工查看亮暗截图。
- [x] **资源与共享编译边界**：Skill 1.1.0 的三个新用例均在生产 QuickJS 挂载并派发事件，核验受控值和说明文本变化；内嵌 Skill 名称/体积与三语资源检查通过。重建 Android 验证编译资源，主机 JNI 共 42 项断言通过，包括三种新原语的编译、guest 构造与树校验；原生验证 renderer 仍仅 `Stack/Button/Input/Text`，生产继续源码只读。
- [ ] **补充平台验收**：新控件的真实 Worker 进程故障全矩阵、读屏器人工操作、三平台原生 Desktop WebView、PWA 离线和 Android 正式新控件渲染未在本轮验收；Android 正式接入仍按 §9.7 单独推进。

**本轮补验（2026-12-25）**。[新控件专项](../web/test/intelligent-ui-choice.test.mjs)、[新控件浏览器流程](../web/test/intelligent-ui-choice.browser.test.mjs)、原控件/Select 浏览器、transpiler、stream-prefix、sandbox、transactions、streaming 共 9 个精确 Web 文件 101 项通过，其中 3 项为真实浏览器流程。Web TypeScript、浏览器夹具严格类型检查、生产构建，以及 `internal/builtinskills`、`internal/i18n` 的 scoped 普通测试与 vet 通过；构建仍提示部分 chunk 超过 500 kB，未将警告视为失败。最新亮暗截图位于 `build/artifacts/intelligent-ui-choices/`。本轮未安装 Android 验证包，不新增 HTTP 字段、宿主能力或 CSP 例外，也未运行全仓套件。

### 新增集合与文本输入：21 原语契约与独立验收

本轮在 17 原语基础上增加 `CheckboxGroup`、`NumberInput`、`Textarea`、`Segmented`，Skill 由 1.1.0 升为 1.2.0。四组件已接入共享沙箱与 React 渲染，只管理局部本地状态，不新增宿主/API/CSP 能力；Desktop/Web/PWA 共用，Android 生产继续源码只读，probe 原生 View 仍仅 `Stack/Button/Input/Text`。

- [x] **编译与组件契约**：真实 QuickJS 与宿主渲染专项覆盖四组件、受控原始 JSON 事件、共享状态、跨块读取、流式追加保值、旧回调拒绝及异常事务回滚。CheckboxGroup/Segmented 分别按前 50/8 个有效唯一选项过滤；多选按 options 顺序返回唯一 string[]，maxSelected 仅限制新增、允许取消。四组件 disabled/无 handler 禁用；展开选项计入整块预算。
- [x] **数字草稿与离散确认**：专项覆盖空值/null、负号等中间草稿、有限十进制/指数、非法或溢出拒绝、min/max clamp 与反转边界忽略。真实浏览器验证手输不按 step 取整、方向键增减、Enter/失焦提交、Escape 撤销、组字期间不提交、拒绝/未接受/epoch 变化时恢复。数组/字符串/数字/null 离散事件在途不重复派发，不自动重放；epoch 检查使用确认协议夹具，不冒充真实进程故障全矩阵。
- [x] **多行草稿与连续确认**：复用 Input 的同一实现，真实浏览器验证多行与 Enter 换行、最新待发草稿、迟到确认、兄弟更新期间保留 IME 草稿、中文提交、拒绝及 epoch 恢复。rows/maxLength 归一化有专项；实际用户编辑受 maxLength 限制，受控超长值不在 props 更新时截断，高度有界并允许垂直调整。IME 使用 Chromium CDP/组合事件，不替代 OS 输入法人工验收。
- [x] **语义、主题与键盘**：中/英/日默认名称、数字非法反馈及关联可读；Segmented 使用 radio/radiogroup 语义，与 RadioGroup 共用方向键/Home/End 路径及语义按钮，不提供 Tabs/tabpanel 或隐藏执行子树。CheckboxGroup/Segmented 仅整体外框，选项无独立外框，分段选中项有轻量底色。320/390px 亮暗布局、可见焦点、禁用态、无横向溢出均经真实 Chromium 核验，并查看亮暗截图。
- [x] **Skill 示例、资源与 Android 编译兼容**：四个具名示例均在生产 QuickJS 挂载并派发事件；内嵌 Skill 1.2.0 的名称/示例/32 KiB 限额与三语键一致性、文档链接检查通过。Android 重建验证编译资源后，主机 42 项 JNI 断言通过，其中编译/guest/树校验用例同时包含新增四组件；不是 Android 原生 View 新控件验收。
- [ ] **补充平台验收**：本轮新控件的真实 Worker 故障矩阵、人工读屏器/OS IME、三平台原生 Desktop WebView、PWA 离线、Android 正式新控件渲染；Android 原生接入仍按 §9.7 独立推进，编译资源可识别不等于四种原型 View 已扩展。

**本轮补验（2026-12-25）**。[表单专项](../web/test/intelligent-ui-forms.test.mjs)、[表单浏览器流程](../web/test/intelligent-ui-forms.browser.test.mjs)、17 原语选择控件专项/浏览器、原控件/Select 浏览器及 transpiler、stream-prefix、sandbox、transactions、streaming 共 11 个精确 Web 文件 **110 项通过**，含 4 条真实浏览器流程。Web TypeScript、两套控件夹具的严格类型检查、最终生产构建，以及 `internal/builtinskills`、`internal/i18n` scoped 普通测试与 vet 通过；生产构建仍有部分 chunk 超过 500 kB 的警告。Skill 为 18,541 字节，三语各 2,294 个键一致；最新截图位于 `build/artifacts/intelligent-ui-forms/`。浏览器首轮对多行输入的拒绝恢复检查早于前一笔草稿确认，夹具改为等待生产树回显后复验通过，未改变生产确认或重放策略。本轮未安装 Android 包、未运行全仓套件。

### Phase 3：扩展入口与后续按需项

- [x] 向 Wiki 提问窗开放模型答案的 UI 渲染。复用 `turnPresentation` 选择逻辑答案，合并同消息分片，保留输入/附件顺序；正文流式到完成保持状态。commentary、旧引导/continuation 答复、本地命令、未知/混合来源、截断及停止/失败保持只读。关闭/隐藏窗口、切换宿主/账户/项目/会话、访问失效时撤销对应 scope；见[消息边界测试](../web/test/wiki-question-messages.test.mjs)和[真实提问窗浏览器验收](../web/test/intelligent-ui-wiki-question.browser.test.mjs)。生产 HTTP Wiki 短流程额外验证答案点击提交与文档同名 key 不串状态。
- [x] 侧栏 Markdown Preview 支持 UI 渲染，明确文档来源，默认 Source 不执行。按完整身份与正文隔离，Source/Preview 和同内容刷新保值；隐藏、关闭、切换 Git/Web、工作区未就绪和卸载清理，不影响同页聊天。普通 Markdown 不启动 Worker，恶意/错误代码安全降级，HTML/PDF/Office 原策略不变；见[生产侧栏浏览器验收](../web/test/file-sidebar-intelligent-ui.browser.test.mjs)。
- [x] Android 原生渲染关键链路的独立可行性原型验证：原生 QuickJS/JNI、隔离服务、有效前缀、原生 View 增量更新及故障重绑定；见 §9.6。此项只验原型，不代表生产接入。
- [x] Android 原生渲染正式代码与自动化：完整可信核心、隔离服务、宿主硬看门狗与恢复、21 原语 View 及聊天/Wiki/提问窗/文件 Preview；380 次受影响测试执行、89 项真实主机 JNI 断言、共享 Web 核心 120 项及最终 Debug/R8 Release APK 检查通过，详见 §9.7。这里只关闭实现与本轮自动化项，不代表设备或安全验收。
- [ ] Android 发布就绪：正式 App 真实设备硬终止/快照恢复、中日文系统 IME、读屏器、总峰值内存/性能及多设备门禁仍未完成，不将历史四组件原型或受控传输测试算作发布就绪。原单 WebView `/intelligent-ui-preview` 仅为可选备选，不用来绕过原生门禁。
- [ ] （可选）共享会话多人状态同步（SQLite 按 `scope_id + key` 存储 + 现有 WebSocket 广播）

**Phase 3 本轮补验（2026-12-25）**。问答消息/窗口、共享答复边界、投递、完整 Wiki、Markdown 和文件预览相关的 14 个精确 Web 文件共 114 项通过；最终小改后问答 3 个文件的 13 项再次通过，不重复计数。Web TypeScript、两个新增浏览器夹具的严格类型检查、最终生产构建、`internal/workspace` 全包普通测试和 vet 通过。重新构建后的 `TestDSHWikiRecoveryBrowser|TestIntelligentUIBrowser|TestIntelligentUILifecycleBrowser` 三条生产 Chrome 流程通过 `-race`，最终构建后 Wiki HTTP 短流程再次通过 `-race`，验证文档与答案使用同名 key 时各自提交、互不串值。

提问窗和侧栏的完整交互矩阵使用真实生产组件、CSS、原生可见性观察及 QuickJS Worker，但替换问答宿主/文件读取的数据边界；生产 HTTP 短流程使用本地可控 runner，不代表外部模型自主生成验收。两处继续使用原有 Worker/QuickJS 隔离、来源标签、配额与 CSP，没有新增宿主能力或 HTTP API 字段。Desktop/Web/PWA 共用前端，Android 提问窗与文件预览有意继续原生源码只读；本轮未执行 Android 真机、三平台原生 WebView、PWA 离线、OS IME 人工或全仓套件，以上已有门禁和 Phase 3 的其余按需项保持未完成。

---

## 11. 参考

- OpenAI：[How we built Intelligent UI in ChatGPT](https://openai.com/index/how-we-built-intelligent-ui/)
- OpenBlocks UI：[XiaoDuoYa/openblocks-ui](https://github.com/XiaoDuoYa/openblocks-ui)（`v0.2.3`，`MITNC-1.0`，本方案自研，不引入）
- 仓库接入点见 [聊天入口](../web/src/main.tsx)、[回复归并](../web/src/turn-presentation.ts)、[Claude 命令输出](../internal/agent/claude_command_output.go)、[Wiki 阅读器](../web/src/wiki/reader.tsx)、[内嵌资源](../resources.go)、[Code Mode 分发](../internal/workspace/agent_code_mode.go)、[DSH 白名单](../internal/workspace/dsh_code_mode.go)、[服务端 CSP](../internal/workspace/server.go)、[PWA 缓存](../web/public/sw.js) 和 [Android 代码块](../android/app/src/main/java/com/cloudgeek/spool/android/NativeCodeBlock.java)。
