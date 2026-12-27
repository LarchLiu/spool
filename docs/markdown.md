# Markdown and Mermaid

User message bubbles show pasted SVG documents as selectable `svg` source blocks
with a copy action, including documents whose opening tag spans several lines.
Existing fenced and inline code samples keep their original Markdown handling.
Other raw HTML/XML in user messages remains literal text; the message copy action
still copies the original prompt. This behavior is shared by Web, Desktop and
Android.

Web, Desktop and Android render fenced `mermaid` blocks as diagrams in messages,
expanded Markdown details and Markdown file previews. For example:

````markdown
```mermaid
flowchart LR
  A[开始] --> B{检查通过?}
  B -->|是| C[完成]
  B -->|否| A
```
````

Diagram colors follow the selected light/dark theme. The code header's copy
button copies the original Mermaid source. While a streamed diagram is incomplete,
or when its syntax cannot be rendered, the block displays selectable source.
Subsequent source updates retry rendering. Inline Markdown summaries remain text.

Two icons immediately before Copy switch between diagram/source and open a large
diagram viewer. The viewer supports zoom in/out, fit to window, drag to pan,
pinch to zoom and Ctrl/Command + wheel zoom. Close it with its close icon, Escape
or Android Back. The viewer shows a loading indicator while rendering and only
falls back to source after a render error. Source changes also update an open
viewer. Source uses Mermaid syntax highlighting in both themes while retaining
selectable/copyable text.

The Mermaid library ships with the application; rendering requires no external
diagram service or CDN. All clients use the same isolated document and strict
Mermaid configuration. Web/Desktop serialize first renders through one temporary
sandboxed iframe and release it when the queue is empty. Finished diagrams use
static SVG images; the inline diagram and enlarged viewer share the same vector,
and pan/zoom runs in the host UI. Identical pending requests share one compilation.
The Web/Desktop memory cache holds at most 32 results within an estimated 8 MiB
budget, keyed by source and theme. Android keeps its native Markdown layout: an
offline WebView generates the first SVG, then releases that WebView and draws the
vector natively, including pan and zoom. Its bounded memory cache also lets
recycled history rows and the enlarged viewer reuse completed vectors.

No diagram source or cache is written to disk. The document blocks remote
resources; diagram links and callbacks are not activated. Web/Desktop display
SVGs in image mode, without inserting their markup into the application DOM.
The Android bridge accepts the render revision, success state, height and bounded
SVG output; both clients validate exported resources and dimensions. Unmounted
diagrams cancel unwanted compilation and reject stale results. Cache eviction,
changed source or theme, or restarting the client can require another compilation.

## Development

Install Web dependencies with Bun before building Android. Gradle's
`prepareMermaidAssets` generates the Android document and license under
`build/android/mermaid/assets/` using the pinned Web dependency and shared frame.
Generated library bundles are not committed.

仓库根目录中的常规检查：

```sh
make test-web WEB_TESTS=./test/markdown-message.test.mjs
sh tools/run.sh mermaid-types bun run --bun --cwd web check
sh tools/run.sh mermaid-native sh android/tools/gradle.sh \
  :app:testNativeVerifyUnitTest --tests '*NativeMermaidTest' --tests '*NativeCodeBlockTest'
```

### 浏览器到 Android 原生矢量的集成检查

使用已安装的 Google Chrome（或用 `CHROME_BIN` 指定 Chromium 可执行文件）、
Web 依赖中的 Playwright，以及与其版本匹配的 WebKit。若尚未安装 WebKit：

```sh
sh tools/run.sh mermaid-webkit bun web/node_modules/playwright/cli.js install webkit
```

运行完整链路：

```sh
make test-mermaid
# Gradle 依赖已缓存时，可显式离线运行：
sh tools/run.sh mermaid-test bun android/tools/check-mermaid.mjs --offline
```

该入口每次使用当前依赖和共享 frame 重新生成正式 Android 离线文档，在 Chromium
和 WebKit 中调用真实 `SpoolMermaid.snapshot` 桥，生成流程图、时序图、类图、状态图、
饼图、甘特图、矩形树图及深色流程图，共 16 份 SVG。浏览器保留文档的生产 CSP，
阻止外部请求，并检查脚本和 CSP 错误。它不伪造矢量，也不改变生产图形或色板。

SVG 位于本轮独立临时目录，通过 `SPOOL_MERMAID_VECTOR_DIR` 传给 API 26/35 的
`NativeMermaidTest`；同时运行完整 `NativeCodeBlockTest`。入口只强制这次 Gradle
测试任务重跑，检查 fresh JUnit XML、两个 SDK 的集成方法及全部选中测试，
任何失败、错误、跳过或原生图片缺失都会使命令失败。常规原生单测没有浏览器夹具时
仍会跳过这两个集成方法；不能把常规单测成功当作这条链路已经通过。

浏览器/原生图片、实际 SVG、JUnit XML、Gradle 日志及带状态的 `summary.json`
保存在 `build/artifacts/android-mermaid/`，仅保留最新诊断；临时服务器、浏览器及
夹具由本轮关闭和清理。不依赖真实账号、设备或应用数据，也不代替 Android 实机验收。

独立检查 Desktop 网关的 sandbox 脚本策略、图形更新、缩放和链接隔离：

```sh
sh tools/run.sh mermaid-desktop env SPOOL_MERMAID_BROWSER=1 \
  go test ./cmd/desktop -run TestDesktopMermaidBrowser -v
```
