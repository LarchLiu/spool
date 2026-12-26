# P1：共享排版定义与生成基础

本阶段落实 [统一排版方案](typography-design.zh-CN.md) 的设计基础。
**P1 不改变正式界面的排版，不保存字号偏好，也不开放设置。**
Web/Android 的独立预期测试验证同一模式、角色和场景约束的解析结果；
Desktop 与 Web/PWA 使用同一份 TypeScript/CSS 产物，但原生窗口、系统字体及安装态验收仍另行执行。

## 单一来源

- `ui/design-tokens.json`：候选字号、默认模式、平台字体映射、字重、相对行高、字距、
  阅读间距、宽度、编辑下限、颜色引用和语义角色。
- `ui/design-tokens.schema.json`：结构、枚举、必填属性和范围。
- `tools/generate-design-tokens.mjs`：唯一校验与生成入口。

三模式为 `small | normal | large`，默认 `normal`；七档为 `xs` 至 `3xl`。
当前十一角色只引用基础值，不在组件里再填写字号。
需要同义角色时可使用 `{ "alias": "text.secondary" }`；别名必须指向现有角色且不得循环。
新增用途优先复用既有角色，不因为组件名不同就添加字阶。

**数值仍是候选，不是 P4 已评审的最终视觉值。** 例如 `text.body.normal` 解析为 15，
但正式聊天界面仍保留现有 14px；只有开发预览的候选模式应用新值。

## 生成与漂移检查

从仓库根目录执行，Bun 和已安装的 Web 开发依赖须可用：

```sh
make design-tokens
make check-design-tokens
# 等价的直接入口同样应由运行包装器启动。
sh tools/run.sh design-tokens bun tools/generate-design-tokens.mjs
sh tools/run.sh design-tokens-check bun tools/generate-design-tokens.mjs --check
```

生成器输出并维护：

| 产物                                                                          | 用途                                                                         |
| ----------------------------------------------------------------------------- | ---------------------------------------------------------------------------- |
| `web/src/generated/typography.css`                                            | 档位、角色、字体、行高、字距、颜色引用和阅读变量；按 `data-text-size` 切换。 |
| `web/src/generated/typography.ts`                                             | 模式/角色类型、只读定义、模式读取回退与角色解析器。                          |
| `android/app/src/main/java/com/cloudgeek/spool/android/NativeTypography.java` | 浮点 sp、相对度量、字体和颜色引用；不包含 View 绑定或系统缩放。              |

`--check` 只比较，不创建、修复或覆写产物；缺失或漂移即失败。
全部校验通过后才写文件，输入非法时不产生部分生成结果。
相同定义不受 JSON 对象插入顺序影响，生成结果没有时间戳。
Web 的生成目录由 `.prettierignore` 排除，普通源码格式化不会改写生成物。

校验覆盖缺档、缺模式、非法枚举、非有限数值、非正字号/行高、未知基础引用、
未知或循环角色别名、同档模式反向变化、同模式字阶倒置及平台映射错误。
校验器只实现仓库 schema 使用的关键字；新增未实现关键字会失败，不静默放宽检查。

## 解析契约

Web 使用 `parseTextSize(value)` 读取旧数据或未知值，只回退到默认模式。
`resolveTypography(role, mode, options)` 拒绝直接传入非法模式、角色或颜色，
返回独立只读快照，始终从基础值解析，不从旧字号累乘。
`narrowEditor` 仅约束 `text.input`：小字/正常不少于 16，大字不被锁死上限，正文不受影响。

Android 提供对应的 `parseTextSize`、`resolve`、`fontSize` 等方法。
结果是浮点 sp 和相对行高/字距，不手乘 `scaledDensity`，不改系统 `fontScale`，
不在生成文件里进行 TextView、Canvas 或预计算缓存绑定。
实际平台度量与绑定留给 P2/P3，不能把数据一致当作物理像素一致。

CSS 只在带 `data-text-size` 的作用域定义变量，不设置根字号、整页 `zoom` 或通用文字颜色。
角色颜色可按链接、错误、选中背景明确覆写；不会自动覆盖代码高亮和 IUI 状态色。
行距、间距与宽度保持独立基础值，不附带持久化未开放的选项。

## 颜色边界与现有同步链

P1–P3 继续以 `web/src/style.css` 为唯一可编辑色值来源。
JSON 只记录 `primary/secondary/tertiary/link/error/onPrimary` 对应的现有 CSS 变量与 WebPalette 字段，
不抄十六进制值，不接入 `palette.css`，也不进行对比度调色。
未校准的 `--subtle` 不允许作为必要信息角色的颜色引用。

`android/tools/web-palette-bindings.mjs` 保存 WebPalette 的唯一字段映射，
现有 `sync-web-ui.mjs` 使用它，并在完整同步/检查时调用同一排版生成器。
`onPrimary` 只是由现有 `--color-on-primary` 派生的新增只读字段；其他色值没有调整。
`--text-only` 继续保持原来的纯文字 scoped 范围。

```sh
sh tools/run.sh typography-sync-check bun android/tools/sync-web-ui.mjs --check
```

P4 再将共享色值移入 JSON，并在同一变更中改造 CSS 和同步工具；
不能现在保留两份可编辑色板，也不能假设 PostCSS 自动展开 CSS import。

## P0 预览与验证

[P0 开发预览](typography-p0.zh-CN.md) 已移除临时字号/角色表，改用生成的定义、解析器和 CSS。
字阶与角色样本取自共享定义；正式场景的基线仍使用原有生产样式，
候选场景才引用新角色变量。独立行距/宽度实验及内存存储隔离保持不变。

```sh
make test-tools TOOLS_TESTS=tools/generate-design-tokens.test.mjs
make test-web WEB_TESTS=./test/typography.test.mjs
CHROME_BIN='/path/to/chrome' make test-web \
  WEB_TESTS='./test/typography-preview.test.mjs ./test/typography-preview.browser.test.mjs'
sh tools/run.sh typography-typecheck bun run --bun --cwd web check
sh tools/run.sh typography-android-test sh android/tools/gradle.sh --offline --no-daemon \
  :app:testNativeVerifyUnitTest \
  --tests com.cloudgeek.spool.android.NativeTypographyTest \
  --tests com.cloudgeek.spool.android.NativeTypographyProbeTest
```

独立预期覆盖三模式、七档、十一角色、字体、字重、行高、颜色引用和编辑下限，
不是只比较同一生成器的两个产物；生成器测试另外验证改一处基础值的传播及只读检查行为。
浏览器检查继续验证生产入口排除、原基线、多行草稿、IUI、Shadow DOM 与偏好隔离。

## 下一阶段

[P2](typography-p2.zh-CN.md) 已接入本地偏好读写、订阅、Desktop 初值/事件、排版版本、重测和锚点保护，
仍不开放正式设置，真实平台验收尚未补齐。P3 才分批绑定生产组件；P4 视觉校准；P5 完成验收后开放设置。
本阶段未验证的 Desktop 原生窗口、安装态 PWA、Android 实机、系统大字体和真实输入法，
继续列为后续平台验收项，不能因为生成检查通过而视为已经完成。
