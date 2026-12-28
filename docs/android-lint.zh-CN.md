# Android lint 检查与例外边界

Android lint 应保留全部检查，不用全局 `disable` 或 baseline 隐藏新增问题。
确属平台或工具误判时，先验证实际调用路径，再在具体类、方法、字段或资源处使用单项例外，并用注释说明原因。

## 运行检查

从仓库根目录运行，沿用自有临时目录与标准工具缓存：

```sh
sh android/gradlew --no-daemon --max-workers=1 :app:lintDebug
sh android/gradlew --no-daemon --max-workers=1 :app:lintRelease
```

报告位于 `build/android/gradle/app/reports/lint-results-<variant>.{xml,html}`。
行为修改同时运行相关 `:app:testDebugUnitTest` 或 `:app:testNativeVerifyUnitTest`，
把 `--tests` 紧跟对应测试 task；不要因为改了注释或构造器检查例外就默认运行全仓测试。
构建与环境要求见 [Android 构建说明](../android/README.md#build)。

## 必须修复的实现问题

- 新 API 的调用和常量应有实际 SDK 守卫，不能只加 lint 抑制。
  唯一纯常量例外是已核实与 API 23 同值、被编译期内联的简单换行策略；集中在 `NativeUi.simpleBreakStrategy`，并覆盖 API 26/35 行为回归。
- 字体样式返回明确的 `Typeface` 样式常量；不能用屏蔽 `WrongConstant` 替代类型约束。
- 点击路径保留 `performClick()` 与无障碍操作；不要为消警告让拖动、选择或轻触重复执行业务动作。
- 绘制与布局热路径复用缓存，保持原始几何、颜色和失效条件。分数密度下按整体尺寸取整，避免各段重复进位。
- 浏览器参考启用正式外观运行时，并通过共享角色字体变量加载同源测试字体；不能仅修改根字体或用静态色板代替当前客户端，也不能放宽物理像素阈值来掩盖差异。
- 命令前缀、文件名和时间数值不翻译；产品文案仍使用本地化入口，组合文案保留已登记片段的来源。
- 逻辑尾侧的搜索清除按钮与占位使用相对方向 API；不能把物理坐标直接当作逻辑方向。
  清除框随实际字号采用 [Chromium 的原生尺寸规则](https://chromium.googlesource.com/chromium/src/+/refs/heads/main/third_party/blink/renderer/core/layout/layout_theme_default.cc)，不固定为旧字阶的 8px。
- 应用原生库按固定库名加载，不保留可由外部输入决定的动态路径。
- 无用资源同步从默认、中文和日文资源中移除。新版平台资源应与最低支持版本一起验证。

## 有意保留的窄例外

### 程序化控件构造

`NativeUi`、工作区回调、文档源和状态等是控件的必要依赖。
只有已经核实不用于 XML/布局工具反射创建的具体类，才允许单项 `ViewConstructor` 例外。
不要添加缺少业务依赖、只能生成不可用控件的 `Context` 构造器。
用于 XML 的控件继续提供真实的标准构造器，不适用此例外。

### 物理布局语义

Office 文档的 `left/right` 属于原文件格式；Wiki 目录沿用 Web 的物理左边轨迹；
浮层窗口的位置来自屏幕物理坐标。这些路径不能为消除 `RtlHardcoded` 而机械改成 `START/END`。
例外只覆盖对应的布局函数，不关闭其他控件的 RTL 检查。

### 持久化、通知与进程状态

需要确认落盘结果、回滚失败写入或按持久化状态决定后续动作的路径保留 `commit()`，
不能改成无法报告失败的 `apply()`。只对已经核实的具体方法保留 `ApplySharedPref` 例外。

FCM 的默认应用回调与独立 named Firebase app 不是同一条 token 更新路径。
项目使用后者时，须验证各应用的 token 轮换和订阅隔离，不能把默认应用 token 广播给所有服务器。
进程级会议状态只能持有 Application context，不能保留 Activity context。

### 平台资源与语言

预测返回属性用于 Android 13 及以上；旧版平台忽略该属性，Java 回调仍按 SDK 守卫。
界面语言随 APK 打包，Gradle 关闭语言拆分，局部配置上下文不需要 Play Core 下载语言包。
涉及框架私有资源 ID 的反射查询，应限制在确实没有公开资源 ID 的具体路径。
Android 8–12 的兼容启动图标不声明新版 `monochrome`；同名 `v33` 资源提供真实主题轮廓。
只有旧资源可以保留 `MonochromeLauncherIcon` 单项例外，并须分别验证旧版图标和新版轮廓。

## 工具链版本提醒

Gradle 与 AGP 使用仓库已固定、带校验和的版本。更新可用的提醒不是运行时缺陷，
不为降低警告计数而直接升级，也不屏蔽该提醒。工具链升级应单独验证构建、测试和 CI 兼容性。
