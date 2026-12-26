# P2：本地外观通道、分类更新与布局保护

本阶段实现 [统一排版方案](typography-design.zh-CN.md) 与
[外观方案](appearance-design.zh-CN.md) 的联合动态机制，保留已实现的独立字号通道。
**不开放正式外观设置，不迁移全部正式组件，不修改账户或远端 API。**
P2 交付时，生成角色只在开发候选场景应用；后续正式绑定和基线差异见 [P3 阶段说明](typography-p3.zh-CN.md)。本页保留 P2 的交付边界，不代表当前所有组件都未迁移。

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

## 独立外观通道与组合快照

新增偏好按 `palette / reading / code / layout / accessibility` 五组更新与恢复。
完整快照带 `version: 1`，不包含字号、主题、语言或运行时版本。现有字号键和事件不改名，
也不把新增字段塞进字号通道。主题库、导入导出与实际主题派生算法留到 P4/P5。

| 平台    | 新增保存位置                                            | 写入与同步                                                                                                        |
| ------- | ------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------- |
| Web/PWA | 同 `appBasePath()` 前缀的 `spool.appearance.v1.<group>` | 每组独立键；提交前重读合并，仅写该组；同页直通知，其他页 `storage`，恢复前台复核。                                |
| Desktop | 本机 `ui:desktop:appearance`                            | 私有设置桥 `Appearance / UpdateAppearance(group, patch) / ResetAppearance(group)`；宿主串行保存并发布带序号快照。 |
| Android | 应用私有 `appearance_v1` 命名空间                       | 应用共享入口、主线程更新与通知，恢复前台重读；不接远端 API。                                                      |

Desktop 的 patch 传 JSON 对象，不传字符串。新事件为 `spool:appearance-preferences-changed`，
只读 getter 为 `window.spoolDesktopAppearancePreferences`，快照形状为
`{ preferences, sequence, read_only? }`。受管页面与窗口复用字号的权限门禁和生命周期回放；
普通页面不可写，旧 Windows `spool:appearance` 字符串协议及截图动作权限保持不变。

- 缺失字段取默认值，损坏只回退坏字段/色彩角色，不修复写盘；非法主动写入拒绝。
- 缺失版本兼容 v1；显式版本不是数字 1 时只读且禁止更新/恢复。Web 仅锁定对应组，
  Desktop 整份存储锁定，Android 按组保护；不能用较旧客户端覆盖未知版本。
- `custom_colors` 在组 patch 中是原子替换，要求有效内置 `base`；亮暗独立，色值只接受不透明
  `#RRGGBB`。省略角色清除旧覆盖，`null` 清除整个自定义对象；其他普通字段不接受 `null`。
- 直接改色取消本地主题 ID；切内置风格保留自定义值。读取已保存的颜色与 ID 可共存，
  不因 JSON 字段顺序执行取消关联。ID 非空白、无 Unicode 控制字符、最多 128 个码点。
- 失败保留最近成功值；Web 存储不可用明确为“仅本页生效”；只读和未知版本状态可见。

Web `AppearanceSnapshot`、Android `NativeAppearanceSnapshot / Runtime` 组合现有显示模式、
现有字号、新增偏好及可检测系统信号，不成为整份持久化写入来源。Web 订阅增强对比度、
减少动效、减少透明和强制颜色媒体信号，并复核前台、字体加载及窗口环境；Android 使用实际
可检测的系统信号，不把不支持的透明检测伪装成能力。系统订阅随所属运行时关闭。

### 草稿与开发预览

草稿只编辑一组，不写盘或广播；连续取色按绘制帧合并。取消、Esc 或 Android 返回丢弃草稿；
应用只提交相对基线的字段变化。保存失败保留草稿，同组外部变化保留草稿并提示重新加载或
确认覆盖，不用过期整份快照覆盖其他组、字号或语言。

Web 独立预览新增阅读、代码、密度和辅助项，以及亮暗配色草稿；Android 隔离验证场景提供
对应内存入口和草稿。候选局部绑定只验证更新机制，不代表正式色板、对比度、全组件绑定或
系统壳已经迁移；预览仍不读写真实用户偏好。

## 度量版本与状态保护

运行时版本不写入偏好，不作为跨窗口序号：

- `paletteRevision`：亮暗、风格、颜色、气泡、对比度、透明度及纯代码配色；只更新绘制。
- `typographyRevision`：字号、字体、字重、行高、字距、代码字号、语言或系统字体度量。
- `layoutRevision`：阅读宽度、界面密度与可用宽高变化；必要时重新测量换行，不改字号。
- 圆角和减少动效使用独立形状/策略标志，不推进文字或布局版本，不重启业务生命周期。
- 同次提交合成最终快照，布局重测与锚点恢复合并；纯颜色不全量重测文字。
- 手动/异步结果同时校验文字版本、布局版本、内容及可用宽度；迟到结果不得用于新布局。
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
make test-web WEB_TESTS='./test/appearance-preferences.test.mjs ./test/appearance-runtime.test.mjs ./test/typography-preferences.test.mjs ./test/typography-layout.test.mjs ./test/typography-runtime.test.mjs ./test/autosize-textarea.test.mjs ./test/runtime.test.mjs'
CHROME_BIN='/path/to/chrome' make test-web \
  WEB_TESTS='./test/appearance-dynamic.browser.test.mjs ./test/typography-dynamic.browser.test.mjs ./test/typography-preview.browser.test.mjs ./test/typography-preview.test.mjs'
sh tools/run.sh typography-android-test sh android/tools/gradle.sh --offline --no-daemon \
  :app:testNativeVerifyUnitTest \
  --tests com.cloudgeek.spool.android.NativeTypographyPreferencesTest \
  --tests com.cloudgeek.spool.android.NativeTypographyMechanismTest \
  --tests com.cloudgeek.spool.android.NativeTypographyProbeTest \
  --tests com.cloudgeek.spool.android.NativeTypographyTest \
  --tests com.cloudgeek.spool.android.NativeComposerCommandsTest \
  --tests com.cloudgeek.spool.android.NativeIUIRendererTest
sh tools/run.sh appearance-p2-android sh android/tools/gradle.sh --offline --no-daemon \
  :app:testNativeVerifyUnitTest \
  --tests com.cloudgeek.spool.android.NativeAppearancePreferencesTest \
  --tests com.cloudgeek.spool.android.NativeAppearanceRuntimeTest \
  --tests com.cloudgeek.spool.android.NativeAppearanceProbeTest
make test-go GO_PACKAGES='./internal/workspace ./cmd/desktop' \
  GO_TEST_FLAGS="-run 'TestDesktop(Appearance|Typography)'"
make vet-go GO_PACKAGES='./internal/workspace ./cmd/desktop'
make test-race GO_PACKAGES='./internal/workspace ./cmd/desktop' \
  GO_TEST_FLAGS="-run 'TestDesktop(Appearance|Typography)'"
make check-design-tokens
sh tools/run.sh typography-sync-check bun android/tools/sync-web-ui.mjs --check
```

Web 浏览器测试使用工具创建的全新 profile 验证真实 storage 事件、重载与路径隔离；
Desktop 注入协议在浏览器中模拟验证，不能替代原生窗口验收。
字号动态截图与报告位于 `build/artifacts/typography-p2/`，新增外观报告位于
`build/artifacts/appearance-p2/`；均只包含合成场景，不保留真实账号或浏览器 profile。

最新外观 P2 增量的实际检查：

- Web 类型检查通过；18 个相关测试文件共 113 项通过，包含真实 Chromium 外观/字号动态、
  草稿预览/取消/应用、原生 preload、正常初值解除门控后的系统策略重放、路径与跨页隔离。
- Android 最终独立外观检查共 21 项通过：偏好 9、运行时 7、开发场景 5，零失败/错误/跳过。
  共享排版修复由并行线程验证机制 15、生成数据 4、字号偏好 6、外观运行时 7，共 32 项通过；
  两组运行时测试有重合，不相加当成独立覆盖数。
- Go 两个受影响包完整普通测试、vet 与排版/外观相关 race 已通过。
  最后的版本、ID 与 BOM 纯校验对齐后，重跑相应定向测试及 vet 通过，未重复完整 race。
- 生成的 3 个排版产物、174 个 Web/native 同步资产、本地文档链接与差异格式检查通过。

前一轮字号 P2 的 Android 六类 132 项及 Desktop 完整 race 已通过；此前一起运行两个包的
完整 race 达到命令时限，workspace 未完成，不计为通过。本轮不以这些旧结果替代新增外观
与当前共享排版的定向验证，也未另建缓存或运行无关全量套件。

## 阶段边界

正式字号设置、全组件/Shadow DOM/Canvas 的角色绑定、正式 Markdown prototype 和复用项迁移、
共享色板迁移与视觉校准均未在本阶段实施。
Desktop 原生嵌入和独立窗口、安装态 PWA、Android 实机、系统大字体/非线性缩放及真实 IME，
仍须按方案矩阵验收；不能用数据或模拟协议测试替代这些平台结果。
