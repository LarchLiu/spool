# P0：排版开发预览与基线

本页记录 [统一排版方案](typography-design.zh-CN.md) 的首阶段入口与边界。
P0 只建立可复现的现状与候选实验，不接入生产字号偏好，不改变生产组件排版，
不开放「外观 → 文字大小」。[P1 共享排版基础](typography-p1.zh-CN.md) 与
[P2 动态机制](typography-p2.zh-CN.md) 已接入预览；P3–P5 尚未实施，不能将预览能力当作已经上线。

## Web 开发预览

在仓库根目录运行（Bun 必须在 `PATH` 中）：

```sh
sh tools/run.sh typography-preview bun run --bun --cwd web dev:typography
```

访问 `http://127.0.0.1:9982/dev/typography`，退出命令时由运行包装器清理自有进程和临时数据。
预览使用独立的 `web/typography-preview.config.mjs`：

- 只监听 loopback，无业务 API 代理，不需要后端、登录或真实项目。
- 正式页面不可访问；只读看板、空人员列表由合成 API 应答，其他 API 和所有写入拒绝。
- Bootstrap 在导入生产组件前将整个预览文档的 local/session storage 替换为内存存储，
  隔离 Wiki 等子组件的隐式布局保存；不读取或写入主题、语言、字号等正式偏好。
- 不注册 Service Worker，不加入生产 HTML 白名单，不放进 `public/`，开发配置拒绝 build。
- 生产模块图测试检查全部八个正式入口和动态 chunk，确保没有预览模块或合成文本。

### 基线与候选

默认是**当前基线**：真实组件继续使用原有字号、行高和间距。
字阶、角色展示单独标注为实验样本，不能拿它们代替现状测量。

**候选实验**可切换小字、正常、大字，并独立试验正文行高、阅读宽度和场景间距。
字号和角色已改用 P1 的共享定义、生成解析器与 CSS，临时字阶表已移除，不维护第二份配置。
实验样式只作用于预览场景；P2 已接入输入重测、锚点恢复和内存字号通道，正式字阶绑定仍留到 P3。
主题和三种语言只影响预览文档。场景宽度控件设置最大容器宽度；
真实 media query、浏览器缩放和可用视口仍须用浏览器窗口或响应式模式验证。

### 场景覆盖与真实性

| 场景                                 | 使用的现状实现                                | P0 边界                                            |
| ------------------------------------ | --------------------------------------------- | -------------------------------------------------- |
| 字阶和语义角色                       | P1 生成定义与解析器的开发实验样本             | 候选值待 P4 校准，尚未绑定正式界面。               |
| 导航、长名称、时间                   | 生产导航样式与 `SidebarChatTime`              | 不构造真实侧栏业务状态。                           |
| 聊天、长回复、八行折叠               | `UserMessage`、`MarkdownMessage` 与原正文容器 | 合成阅读区有稳定消息 ID；不启动流式业务。          |
| 六级标题、嵌套列表、引用、表格、代码 | 生产 Markdown 渲染器                          | 保留原有标题语义与宽内容滚动。                     |
| 多行草稿、语音提示                   | `AutosizeTextarea` 与生产 Composer 样式       | 提示仅展示，不申请麦克风或录音。                   |
| 设置名称、说明、表单                 | `Card`、`Row`、`TextField`、`Toggle`          | 页面内模拟，不调用设置桥。                         |
| 工具摘要与详情                       | `ToolActivityList`                            | 只使用内联合成结果，不取真实工具详情。             |
| Diff                                 | 已安装 Pierre `FileDiff` 的公开 API           | 读取 Shadow DOM 的实际文字样式，不以宿主字号代替。 |
| IUI                                  | 生产 Markdown 围栏、Worker 与宿主表单         | 使用合成源码与本地状态，不执行宿主操作。           |
| Wiki                                 | 生产 `WikiReader`、内存 `WikiHost`            | 无真实项目；禁止问答和源文件操作。                 |
| 看板                                 | 生产 `KanbanBoard`、只读合成 API              | 不允许保存或派发任务。                             |
| 会议                                 | 生产 CSS 的转录结构样本                       | 不是完整会议组件或录音/播放生命周期验收。          |

## 共享文本与 Android

`ui/typography-fixtures.json` 是这批合成样本文本的唯一来源，包含简体中文、英文、日文，
标点、路径、长名称、`I/l/1`、数字、正文、草稿和表单内容。Web 和 Android 直接消费同一文件。
它是测试内容，不是设计 token 或设备偏好。

Android 复用隔离 `nativeVerify` 包中的 `NativeVisualProbeActivity`，增加 `screen=typography`。
共享 JSON 只复制到该变体的 assets，不进入生产 `main/assets`。
预览保持无 INTERNET 权限、无生产 `MainActivity`、不写正式外观偏好。
生产默认 Markwon 与旧 NativeMarkdown 的样本需要分开标注，不能以旧渲染器代表生产聊天。

```sh
sh android/gradlew :app:assembleNativeVerify
# 设备操作另行确认；脚本使用独立验证包，拒绝覆盖已存在的验证安装。
sh android/tools/run.sh bun android/tools/device-ui-smoke.mjs --serial DEVICE_SERIAL
```

不连接设备的最小编译与 scoped 原生检查：

```sh
sh tools/run.sh android-typography-compile \
  sh android/tools/gradle.sh --offline --no-daemon \
  :app:prepareNativeVerifyAssets :app:compileNativeVerifyJavaWithJavac
sh tools/run.sh android-typography-test \
  sh android/tools/gradle.sh --offline --no-daemon \
  :app:testNativeVerifyUnitTest \
  --tests com.cloudgeek.spool.android.NativeTypographyProbeTest
```

这批检查已通过 API 35 Robolectric 的两项测试，包含三语言 × components/markwon/iui 共九组场景，
但不能替代 API 26/35 实机、系统大字体、非线性缩放、OEM 字体和真实输入法验收。
设备脚本另外覆盖三语言 × 双主题 × 三组 typography 场景；本轮未执行设备安装或采图。
设备截图必须来自隔离验证包，不使用开发者的生产应用数据。

## 截图与布局测量

```sh
make test-web WEB_TESTS=./test/typography-preview.test.mjs
CHROME_BIN='/path/to/chrome' make test-web WEB_TESTS=./test/typography-preview.browser.test.mjs
sh tools/run.sh typography-typecheck bun run --bun --cwd web check
```

浏览器检查使用真实 Chromium，在 320、768、1280px 视口分别采集三语言 × 浅/深色基线。
输出位于 `build/artifacts/typography-p0/`，每次覆写同名文件，不积累时间戳目录：

- `*-baseline.png`：各场景现状截图。
- `*-large-candidate.png`：明确标注的候选实验截图，不是上线后的视觉基准。
- `measurements.json`：计算字号、行高、字重、字体族、文字范围行位置数量、可用宽度、
  真实几何、滚动/裁切、Shadow DOM 与阅读锚点。文字范围行位置数量不是 textarea 的原生行数。
- `last-page.png`、`browser-diagnostics.json`：最近一次页面及错误诊断，用于解释失败。

页面里的「记录布局测量」提供同样的当前快照，只展示可复制的 JSON，不保存正式偏好。
预期的八行折叠、长名称省略、宽表格/代码滚动与现有布局问题均记录下来，
不能在 P3 迁移时全部当成新回归，也不能在 P0 擅自修正现状来掩盖它们。
P2 的动态重测、旧异步结果失效和状态保护见 [阶段说明](typography-p2.zh-CN.md)；P4 才校准颜色、段距与阅读宽度。

## 入口清单与平台例外

| 入口或域                                    | 后续需覆盖                              | 例外与当前验证边界                                                           |
| ------------------------------------------- | --------------------------------------- | ---------------------------------------------------------------------------- |
| `index.html`                                | Web/PWA、Desktop 聊天与内嵌面板         | 开发预览的 Chromium 不是完整业务会话验收。                                   |
| `desktop.html`、`servers.html`              | Desktop 设置与服务器独立 WebView        | 原生设置回退、启动失败页、托盘和窗口 chrome 另测。                           |
| `wiki.html`、`kanban.html`、`meetings.html` | Web 页面与 Desktop 独立顶层窗口         | 本机预览不代表远端服务器不同版本的 CSS。                                     |
| `remote-desktop.html`                       | 宿主标题、连接提示、菜单、搜索与按钮    | 远程画面和 voxl iframe 保留自身规则。                                        |
| `screenshot.html`                           | 截图编辑器的文字工具与宿主控件          | 先导入共享 CSS 后覆盖根样式，未走普通 presentation 路径。                    |
| `offline.html`                              | PWA 离线回退                            | 内联样式独立；安装态、SW 缓存与离线页不由主页面预览代表。                    |
| 原文预览                                    | 宿主工具栏、导航、错误提示              | HTML、PDF、外部网页与打印排版保留原文规则；Office 在宿主 DOM，须区分文档域。 |
| 第三方/手动绘制                             | Pierre 文件树/Diff、IUI、Canvas 文字    | 不是外部原文豁免；后续需要实际文字测量，不缩放位图冒充排版。                 |
| Android 原生                                | 聊天、Wiki、IUI、设置、看板、会议和输入 | 单个合成页面不能替代全部页面、生命周期与系统配置验收。                       |

**阶段门禁：** P0 的实现与浏览器自动检查可独立交付；Android 实机截图、
macOS/Windows/Linux 原生窗口、安装态 PWA、真实输入法和缩放矩阵仍须明确记录验证状态。
未完成的平台不宣称通过，后续阶段也不因为开发预览存在而视为已完成。
