# P3：正式组件分批迁移

本阶段联合实施[排版方案](typography-design.zh-CN.md)和[外观方案](appearance-design.zh-CN.md)。
**第一批聊天、输入和基础界面已接入并通过相关自动检查；不代表 P3 全部完成，也不开放 P5 正式设置。**
保留 P2 的独立字号/外观存储、宿主权限与事件、失败保护及分类版本，不修改账户或远端 API。

## 第一批范围

| 范围       | Web/PWA 与 Desktop WebView                                                            | Android 原生                                                                  |
| ---------- | ------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------- |
| 聊天输入   | 正式 `ChatComposer` / `ChatComposerInput` 绑定 `text.input`，语音提示沿用同一输入度量 | 正式 Composer 绑定 `text.input`，保留同一个 Editable、焦点和选区              |
| 用户正文   | 正式 `UserMessage` 气泡使用 `text.body`；八行折叠仍按实际行框测量，展开状态不重置     | 正式 `NativeMessage` 的纯文本用户段落使用 `text.body`；完整富文本链未迁移     |
| 助手正文   | `.assistant-text` 的普通正文继承 `text.body`，保留链接、引用和粗体语义                | Markwon、prototype 与完整助手富文本留到下一批，不以放大宿主冒充实际 span 迁移 |
| 作者与时间 | 正式 `MessageFooter` 使用 `text.meta`，时间保留等宽数字语义                           | 正式消息作者、时间与聊天 Header 元信息使用 `text.meta`                        |
| 输入区控件 | 模型/权限按钮文字使用 `text.ui`；辅助说明使用 `text.meta`                             | 模型/权限控件使用 `text.ui`，局部发送/基础图标保留原状态语义                  |
| 会话导航   | 会话列表名称使用 `text.ui`，时间使用 `text.meta`，列表允许随文字自然增高              | 本批接聊天 Header 导航；原生会话列表仍待下一批                                |

Desktop 共享上述 Web 正式组件和生成 CSS；仍先等待宿主字号初值再挂载。
首次 `normal` 与默认值相同也必须应用，迟到序号不能覆盖当前模式。
没有增加普通受管页面的写权限，也没有改动旧 Windows 外观事件协议。

### 与 P0 的有意差异

本批直接使用共享角色，不在生产组件新建旧字号常量或临时倍率；消息展开/收起也按按钮用途统一使用 `text.ui`：

| 项目          | P0                             | 第一批正常模式                                        |
| ------------- | ------------------------------ | ----------------------------------------------------- |
| 用户正文      | Web 14px / 1.75                | 15px / 共享 `reading` 1.75                            |
| 助手普通正文  | Web 14px / 1.85                | 15px / 共享 `reading` 1.75；字体度量与换行有意改变    |
| 输入          | Web 宽屏 14px / 1.6，窄屏 16px | 宽屏 15px / 1.65；720px 内至少 16px，大字保留 18px    |
| 会话名称      | Web 13px，行容器固定 31px      | `text.ui` 14px / 1.5；最小高度保留，允许增高          |
| 时间与作者    | Web 时间约 11px                | `text.meta` 12px / 1.5                                |
| 模型/权限按钮 | Web 原有 10/11px               | 两端统一按按钮用途使用 `text.ui`，正常 14px / regular |

Android 使用对应浮点 sp 和平台 SP 转换，不手乘 `scaledDensity`；系统字体缩放和 CJK 回退继续有效。
本批数值仍待 P4 视觉校准，不能把浏览器 px 与原生实际物理像素视为相同。
正文继承会影响尚未单独迁移的相对单位标题/行内代码；完整标题和代码角色、语法主题不是本批验收范围。

## 外观与状态保护

- `ui/design-tokens.json` 新增共享 `presentation.densitySpacing` 和 `cornerScale`，由原生成器输出 CSS、TypeScript 和 Android 方法。标准因子固定为 1；紧凑/舒适间距为 0.75/1.25，小/圆润圆角为 0.5/1.5。各端乘自身已有组件几何，不乘字号，不缩小原有按钮目标，不改变头像、状态点和胶囊语义。
- Web 在 P2 的同一布局批次提交密度与圆角属性；输入内边距、气泡和会话列表间距局部响应。Android 对已登记的可见控件局部更新，回收/重绑定时读取当前快照，仍使用双版本票据和阅读保护。
- 正文、次要文字、链接、错误和主按钮前景继续引用现有颜色角色。输入 placeholder 不再使用装饰性的 `--subtle`。增强对比度的首批文字/边界引用已有正文色；完整对比度校准仍在 P4。
- `web/src/style.css` 仍是唯一生产亮暗色值源，Android 继续使用对应 `WebPalette`。不在本批生产应用未校验的自定义配色、五套风格或主题派生算法；开发配色草稿仍在隔离预览中验证。
- Web 同时处理首批 CSS 动画和 JS 主动贴底的平滑滚动；Android 处理局部状态图标、普通历史和 Recycler 历史的主动贴底。系统减少动效优先，中途改变策略只终止自有动画并落到既有滚动终态，保留跟随；进度、录音和运行状态保留原静态图标/文字。减少透明效果仅迁移本批顶栏，强制颜色继续允许系统替换。
- 应用内字号、密度和局部外观更新不重建输入或消息业务对象。Android 正式 theme/语言的既有 `render()` 路径本批仍保留；这不是全应用无重建主题迁移。

## 开发预览与验证

新增独立 `/dev/chat-presentation`，复用 P0 的 loopback-only Vite 配置、整页内存存储隔离及生产组件，
场景外壳不覆盖字号、行高、颜色或密度。它不读真实账号/历史/设备偏好，不访问业务 API，不进入生产 chunk。

P0 `/dev/typography` 的原始基线在仅开发 CSS 中显式保留，不修改旧独立预期来掩盖生产差异。
候选场景仍用于检查下一批尚未迁移的组件，不能以候选成功代替正式绑定。

已检查的 Web 范围：

- 三模式 × 三语言 × 双主题 × 320/768/1280px，共 54 组真实 Chromium 正式组件测量；独立验证 body/input/ui/meta 数值、字重、行框、链接语义和溢出，不改变 16px 浏览器根字号。
- 原输入节点、草稿、焦点、选区、模拟 composition、Enter 不误提交、消息展开、历史段落锚点、贴底跟随。
- 一次字号提交在实际布局帧只通知一次正式测量；密度只改布局版本，配色/增强对比度/动效不推进文字度量；发送按钮保留原目标。
- Desktop 实际 preload 的首次大字、迟到序号与重载后的正常初值；这不替代真实原生窗口验证。
- P0 全部原始基线、P2 动态机制、偏好/运行时/设置桥和相关历史测试；生产模块图检查不包含开发预览或合成 fixture。

Web 类型检查、19 个相关文件的 125 项测试已通过；最后对齐 Android 的模型/权限及消息展开按钮后，重跑首批、P0 原始基线和用户消息 3 个文件的 12 项检查通过。
生成器 8 项测试、3 个生成产物与 174 个 Web/native 同步资产检查通过；没有运行无关的全仓库测试或 Go/race。

Android 最终 scoped 检查共 **72 项通过，失败、错误、跳过均为 0**，已核对实际 XML：

| 检查范围                                         | 项数 |
| ------------------------------------------------ | ---: |
| `NativeChatPresentationTest`                     |   12 |
| `MainActivityChatPresentationTest`               |    4 |
| `NativeMessageTest`                              |   23 |
| `NativeTypographyMechanismTest`                  |   15 |
| `NativeAppearanceProbeTest`                      |   16 |
| `MainActivityAppearanceTest` 正式 theme 相关方法 |    2 |

两类新增 P3 测试和正式 theme 相关方法覆盖 API 26/35。检查包含三档窄宽输入、720/721dp 边界、系统字体缩放、
原 Editable/选区、局部分类、回收项、阅读锚点和两条 latest 路径的动态减少动效。
每次主线程 motion 更新前后严格比较待执行 IO Runnable 列表和请求记录，不允许新增、复制或替换；
夹具已有的正常后台任务不被误判为本次更新新增，最终实际请求仍为空。
这些检查使用 Robolectric 和隔离数据，不替代真实设备、字体渲染或 IME 验收。

检查入口：

```sh
export PATH="$HOME/.bun/bin:$PATH"
make test-tools TOOLS_TESTS=tools/generate-design-tokens.test.mjs
sh tools/run.sh typography-p3-typecheck bun run --bun --cwd web tsc --noEmit
CHROME_BIN='/path/to/chrome' make test-web WEB_TESTS=./test/chat-presentation.browser.test.mjs
make check-design-tokens
sh tools/run.sh typography-p3-sync bun android/tools/sync-web-ui.mjs --check
sh tools/run.sh android-p3-final sh android/tools/gradle.sh --offline \
  :app:testNativeVerifyUnitTest \
  --tests 'com.cloudgeek.spool.android.NativeChatPresentationTest' \
  --tests 'com.cloudgeek.spool.android.MainActivityChatPresentationTest' \
  --tests 'com.cloudgeek.spool.android.NativeMessageTest' \
  --tests 'com.cloudgeek.spool.android.NativeTypographyMechanismTest' \
  --tests 'com.cloudgeek.spool.android.NativeAppearanceProbeTest' \
  --tests '*MainActivityAppearanceTest.rapidChoicesUpdateTheDialogAndWorkspaceImmediatelyWithoutReconnecting*'
```

Android 使用现有 SDK/JBR、默认共享 Gradle 用户缓存和本 checkout 的项目缓存；未执行 ADB/install 或全量 Android 套件。
合成测量和截图保存在 `build/artifacts/typography-p3/`；不保留真实数据、数据库或浏览器 profile。

## 下一批与剩余平台边界

下一批先补齐三端聊天富文本与会话列表：Android Markwon/span/prototype/复用项、六级标题、阅读字体/行距/宽度；
然后逐批处理 Wiki、代码/文件/Pierre Shadow DOM、IUI 真表单/Canvas、看板、会议、设置和其他独立窗口。
代码配色、密度与动效必须使用对应生产接口，不能只染宿主或缩放位图。

真实 Desktop 嵌入及独立窗口、安装态 PWA、浏览器 200% 缩放、Android 实机/OEM、系统大字和真实 IME 仍待验收。
本批模拟 composition 与 Robolectric 不替代真实输入法或平台窗口结果。
外部网页、远程画面、PDF、Office 原文、图片和打印内容保持自身规则。
P4 的共享色板/派生与可读性校验、P5 的统一设置/主题库/导入导出未实施。
