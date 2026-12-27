# P5 统一设置实施进度

**状态：实施中，首批统一离散设置已接入，尚未完成 P5，未开放正式入口。** 本阶段沿用[统一排版方案](typography-design.zh-CN.md)及[外观与自定义主题方案](appearance-design.zh-CN.md)。P4 目前没有已知未修复的工程阻塞；打包 Desktop、安装态 PWA、真实 Android/OEM、系统大字、IME 和辅助技术验收仍是发布门槛，不能以本机 Chrome 或 Robolectric 代替。更新于 2026-12-27。

## 1. 首批范围

[共享设置模型](../ui/appearance-settings.json)定义相同的分组顺序、选项、三语文案键和图标。Web/PWA 与 Desktop 复用[统一面板](../web/src/personalization-settings-panel.tsx)，Android 从相同模型生成 `NativeAppearanceSettings`，由[原生设置区](../android/app/src/main/java/com/cloudgeek/spool/android/NativePersonalizationSection.java)消费；不手工维护第二套展示枚举或排版数值。

| 范围 | 已接入行为 |
| --- | --- |
| 五套内置风格 | 经典、暖纸、雾蓝、森林、石墨；选择风格保留之前的自定义副本，取消活动自建主题引用，不改变显示模式、字号或其他组。 |
| 独立字号 | 小字、正常、大字；沿用原字号通道，可独立恢复。 |
| 文字与阅读 | 系统/衬线字体、三档行距、三档阅读宽度。 |
| 代码 | 相邻字号档、跟随或固定亮暗配色，不影响行内代码的段落行框。 |
| 界面细节 | 密度、气泡风格、圆角；不缩小最小点击区域。 |
| 辅助显示 | 增强对比度、减少动态和透明效果；系统要求始终优先。 |
| 恢复与状态 | 按组恢复、独立字号恢复、二次确认恢复全部；保存失败、较新版本只读及 Web 仅本页有效均明确反馈。部分恢复失败不阻止其他组，支持只重试失败项。 |
| 三语与可访问性 | 中英日同一文案源、明确控件名称与选中状态、键盘选择/取消、可访问说明和状态反馈。 |

合计接入 12 个外观字段和 1 个独立字号选项；既有 `theme`、语言、启动、通知及其他设置保持原作用域。离散选项即时保存，不向账号偏好 API 增加字段。恢复全部仅操作新增五组与字号，不删除另存主题或修改显示模式、语言、通知、侧栏。

已有自定义配色仅展示当前状态，本批不增加直接选择 `custom` 的入口，避免绕过尚未完成的编辑与验证交互。恢复配色组会清除该组覆盖；切换内置风格则保留自定义副本，两者不可混淆。

## 2. 入口、存储与预览

- Web/PWA 弹窗及 Desktop 外观页已接入同一个适配器；Web `personalizationSettingsEnabled` 与 Android `NativeSettings.P5_ENABLED` 默认关闭。正式用户仍只看到原来的显示模式与语言入口，不把开发完成的一部分当作发布开放。
- 适配器复用现有 `appearancePreferences()` 和 `typographyPreferences()`。Desktop 仍只允许私有设置页调用原本机写桥，受管聊天窗口不会获得写权限；本批不增加 Go bridge 或远端 API。
- Web 每组独立键及 Relay 路径前缀、Desktop 本机配置、Android 私有分组存储均沿用 P2；不会保存派生色、系统检测结果或计算字号。较新版本组禁写，其他合法组仍可保存。
- 恢复全部逐项提交并核实保存结果；Web 的仅本页状态不能计作持久化成功。重试只发送上次失败目标，不覆盖已成功组之后的新选择。
- 隔离开发服务器增加 `/dev/personalization`，沿用 `bun run dev:typography`。启动前将页面的 local/session storage 替换为内存实现，不读写真实偏好。预览使用生产设置面板、用户消息、Markdown、代码及 composer；显示模式和语言仅在合成页面内变化。
- 预览不是正式设置中的自定义配色编辑器，也不开放真实账号、设备或服务管理操作。

## 3. 本批验证

| 范围 | 实际结果 |
| --- | --- |
| Web 本地契约与控件 | `personalization-settings.test.mjs`、`personalization-settings.browser.test.mjs`、`appearance-preferences.test.mjs`、`typography-preferences.test.mjs` 共 **39 项通过，0 失败**。浏览器组使用本机 Chrome，没有因缺少浏览器跳过。 |
| 浏览器覆盖 | 真实选项选择、保留 composer 草稿与原节点、原持久化配置合成哨兵不变、恢复确认/取消/Esc、部分失败及定向重试、未来版本只读、仅本页状态、中英日 320/640/1280 大字重排、最小点击区域、键盘焦点和 forced-colors 模拟。未产生 `/api/` 请求。 |
| Android 原生回归 | 首轮五类 scoped Robolectric 共 **77 项通过**；补齐定向 Retry 后，仅重跑新增 `NativePersonalizationSectionTest`，API 26/35 共 **24 项通过，0 失败、0 错误、0 跳过**。两轮不相加；后一次同任务报告替换了首轮 XML，当前 XML 是新增类 24 项。覆盖实际选择控件、三语、故障/只读、独立与全部恢复、只重试失败项、原字段保护、订阅生命周期及纯配色不触发文字/布局失效。 |
| 类型与生产构建 | `tsc --noEmit` 与八个正式 HTML 入口 Vite 构建通过；既有大 chunk 提示保留。 |
| 生成与文档 | 共享设置生成器及三语工具共 **5 项通过**；九个设计 token 产物与 **178 个 Web/native 资产**无漂移，四份相关文档的 49 个本地链接及 `git diff --check` 通过。 |
| 三语生成 | 三语各新增 74 个 key，77 个模型唯一文案均有覆盖；原有文案保留。共享文案工具 3 项及 `internal/i18n` 检查通过，正式同步生成 `NativeText.java`。 |

浏览器代表截图位于 `build/artifacts/appearance-p5/settings-light.png` 和 `settings-forced-colors.png`，已查看实际文字与布局。普通构建不包含独立开发预览入口。本批未运行无关的全仓 Go/race、设备安装或真实平台发布验收。

## 4. P5 尚未完成的工作

1. 正式自定义编辑器：浅/深变体切换、基本与高级颜色输入、按帧合并的隔离局部预览、双变体验证、冲突明细与建议修正、取消/返回、提交失败保留草稿及同组跨窗口冲突确认。
2. 独立本地主题库：稳定 ID、另存/重命名/复制/删除、活动项删除确认与运行时缺失回退、跨窗口刷新；Desktop 继续遵守私有设置页写权限。
3. 严格主题文件导入预览和导出分享；复用现有 v1 parser，不在确认前落库、不按同名覆盖、不包含账号、路径、聊天或设备偏好。
4. 将以上交互与本批控件整合为最终常用项/展开项布局，完成跨端关键流程和真实平台发布验收后，才统一开启正式设置门控。

不将本批 13 个离散设置、底层已有草稿机制或严格 parser 误报为完整 P5 已交付。
