# P2：本地字号通道与布局保护

本阶段实现 [统一排版方案](typography-design.zh-CN.md) 的动态机制。
**不开放正式字号设置，不迁移正式组件字阶，不修改账户或远端 API。**
生成的角色数据仍是候选值，只有开发候选场景应用新字号；P3 才逐批绑定正式组件。

## 本地权威来源

| 平台    | 保存位置                                                                           | 更新与通知                                                          |
| ------- | ---------------------------------------------------------------------------------- | ------------------------------------------------------------------- |
| Web/PWA | 按 `appBasePath()` 隔离的 `spool.typography.v1`，只保存 `{ "text_size": "large" }` | 写入页立即更新；成功写入后其他页通过 `storage` 重读；恢复前台复核。 |
| Desktop | 本机 Store 的独立 `ui:desktop:typography` 键                                       | 私有设置桥写入，受管窗口接收宿主只读初值与事件；不使用浏览器字号。  |
| Android | 现有 `MainActivity` 本地偏好文件的独立 `text_size` 键                              | 主线程统一入口更新与订阅，恢复前台重读；切换服务器不改变本机字号。  |

主题和语言仍使用原来的字段与保存逻辑，旧客户端整份写回它们不会清除新字号键。
三端统一 `small | normal | large` 和缺省 `normal`，不要求相同物理存储或像素度量。

### Web/PWA

`web/src/typography-preferences.ts` 提供纯通道与可测试的偏好入口，
`web/src/typography.ts` 提供每个文档唯一的运行时实例：

- `getSnapshot / subscribe / update / reset / refresh`；快照包含模式、保存状态和失败提示。
- 非法主动写入拒绝并保留值；读取损坏、旧数据或未知模式只回退字号。
- 相同模式不重复保存或重排；连续选择按提交顺序保存，旧响应不覆盖较新的本页选择。
- 普通保存失败回到最后成功值；存储在读取时已不可用则明确标注「仅本页生效」，不声称已保存。
- 外部更新只重读、不回写；忽略其他路径、其他键与 session storage 的变化。
- `usePresentation` 在首次测量前接入初值并同步 `data-text-size`；截图编辑器单独初始化。
  本阶段正式入口不导入生成 CSS，因此没有提前改变正式字体。

### Desktop

设置桥使用独立的 `Typography` 和 `SetTypography` 方法，写入仍验证私有设置页身份。
宿主只读快照为 `window.spoolDesktopTypography = { text_size, sequence }`，
DOM 通知为 `spool:typography-changed`。`sequence` 是宿主会话内的通知顺序，不持久化，
也不是布局度量版本。先订阅再读取初值，忽略旧序号或重复事件。
原 Windows `spool:appearance` 字符串协议保持不变，普通聊天页面没有字号写桥权限。

### Android

`NativeTypographyPreferences` 使用应用本地权威入口，提供
`snapshot / subscribe / update / restoreDefault / refresh`。
失败保留最后成功值，避免 SharedPreferences 失败写入的内存值被错误发布。
`MainActivity` 的新字号订阅仅更新度量快照，**不调用完整 `render()`**，
不停止录音、关闭预览或销毁 Markwon/IUI 会话。

## 度量版本与状态保护

`typographyRevision` 只描述当前渲染环境，不写入偏好、不作为跨窗口序号：

- 字号模式、字体、字重、行高、字距、宽度、语言或系统字体度量改变时使旧测量失效。
- 纯颜色变化不增加新增排版度量版本；不扫描整段聊天历史来重测。
- 手动/异步结果同时校验版本、内容及可用宽度；迟到结果不得用于新布局。
- Web 在应用变量前记录阅读条目的稳定 ID 与视口偏移，布局后先重测再校正；
  快速更新合并恢复批次，用户操作或页面离开后取消旧校正。
- Web 聊天与 Wiki 注册阅读保护，`AutosizeTextarea` 在内容和宽度不变时也按新行高重测，
  用户消息的八行折叠同步复核。输入节点和业务对象不重建，不重放 IUI 操作。
- Android 的 `NativeTypographyRuntime / Protection / Session` 提供相应契约；
  可见绑定局部更新，屏外绑定保持失效、可见时再应用。开发场景使用真实输入对象、
  原生阅读锚点与 StaticLayout 测量缓存验证，不依赖重新打开 Activity。

Android 的新增缓存不因纯色变化失效，但原有正式主题切换仍沿用旧 `render()` 路径。
这不是本阶段完成了主题或全组件的无重建迁移；相关正式绑定留给 P3。

## 开发入口与检查

[P0 预览](typography-p0.zh-CN.md) 继续隔离整页 local/session storage。
现有实验字号与「恢复实验默认」调用同一偏好入口，但保存只发生在预览内存存储中，
不读取用户真实设备偏好。报告额外包含保存状态和当前度量版本。

Android 隔离验证场景使用 `screen=typography` 和 `typography_candidate=true`，
开发字号通道同样只驻内存，不修改生产外观偏好。

```sh
sh tools/run.sh typography-typecheck bun run --bun --cwd web check
make test-web WEB_TESTS='./test/typography-preferences.test.mjs ./test/typography-layout.test.mjs ./test/typography-runtime.test.mjs ./test/autosize-textarea.test.mjs ./test/runtime.test.mjs'
CHROME_BIN='/path/to/chrome' make test-web \
  WEB_TESTS='./test/typography-dynamic.browser.test.mjs ./test/typography-preview.browser.test.mjs ./test/typography-preview.test.mjs'
sh tools/run.sh typography-android-test sh android/tools/gradle.sh --offline --no-daemon \
  :app:testNativeVerifyUnitTest \
  --tests com.cloudgeek.spool.android.NativeTypographyPreferencesTest \
  --tests com.cloudgeek.spool.android.NativeTypographyMechanismTest \
  --tests com.cloudgeek.spool.android.NativeTypographyProbeTest \
  --tests com.cloudgeek.spool.android.NativeTypographyTest \
  --tests com.cloudgeek.spool.android.NativeComposerCommandsTest \
  --tests com.cloudgeek.spool.android.NativeIUIRendererTest
make test-go GO_PACKAGES='./internal/workspace ./cmd/desktop' GO_TEST_FLAGS='-run TestDesktopTypography'
make vet-go GO_PACKAGES='./internal/workspace ./cmd/desktop'
make test-race GO_PACKAGES='./internal/workspace ./cmd/desktop' GO_TEST_FLAGS='-run TestDesktopTypography'
make check-design-tokens
sh tools/run.sh typography-sync-check bun android/tools/sync-web-ui.mjs --check
```

Web 浏览器测试使用工具创建的全新 profile 验证真实 storage 事件、重载与路径隔离；
Desktop 注入协议在浏览器中模拟验证，不能替代原生窗口验收。
最新 Web 动态截图与报告位于 `build/artifacts/typography-p2/`。

本轮 Web scoped 检查为 81 项通过，Android 六个相关类为 132 项通过（新增偏好/机制 14 项）。
Go 两个受影响包的普通测试和 vet 通过，新增排版相关 race 通过，Desktop 完整 race 通过。
两个包一起跑完整 race 的一次尝试达到命令时限，workspace 未完成，不计为通过；
没有为重复全量检查另建缓存或重新运行已通过的无关套件。

## 阶段边界

正式字号设置、全组件/Shadow DOM/Canvas 的角色绑定、正式 Markdown prototype 和复用项迁移、
共享色板迁移与视觉校准均未在本阶段实施。
Desktop 原生嵌入和独立窗口、安装态 PWA、Android 实机、系统大字体/非线性缩放及真实 IME，
仍须按方案矩阵验收；不能用数据或模拟协议测试替代这些平台结果。
