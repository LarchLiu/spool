# 聊天语音消息

[English](chat-voice.md)

macOS、Windows、Linux Desktop 的聊天语音使用系统 WebView 中共用的 Web Audio
录音器；Web/PWA 复用同一实现，Android 保留已有的原生录音器。客户端编码为单声道
16 kHz PCM WAV，使用现有语音消息 API，录音、预览、取消和发送的行为保持一致。

Linux Desktop 创建聊天 WebView 时会开启 WebKitGTK 的 `enable-media-stream`。
MyGo 0.10 没有开启或公开这个设置，因此 Spool 通过公开的 GTK API 找到新建的
WebView，在加载页面前配置。这里使用动态库调用，不需要 CGO。页面仍不受原生桥信任；
麦克风授权要求配置的聊天来源、已提交的页面来源匹配。外部网页的原生面板没有麦克风
权限处理器。

内嵌预览通过 iframe 的 `allow` 策略明确拒绝麦克风。工作区和 Desktop 静态资源响应
还设置 `Permissions-Policy` 与旧版 `Feature-Policy`。WebKitGTK 的原生权限回调
报告的是顶层页面 URL，且不能稳定执行上述响应头限制，因此必须同时保留 iframe 的
麦克风限制和已有沙箱，不向内嵌页面委托麦克风权限。

Linux 录音失败时，先检查桌面会话的默认麦克风和静音状态，再检查发行版的
WebKitGTK/GStreamer 音频组件。模拟麦克风测试无法证明实体设备可用。
Web/PWA 的浏览器录音要求安全上下文（HTTPS 或回环地址）。Desktop 的远程连接
使用本机聊天资源，录的是运行 Desktop 的电脑，不是远程服务器。

项目会议使用独立的原生后台录音器，以便关闭会议窗口后继续录音。macOS 会议后端
通过 CGO 调用 Objective-C 系统 API，这就是 macOS 开发、打包命令及 build/release
工作流开启 CGO 的原因。Linux 聊天录音不需要这个后端。

## 在 Box 验证 Linux

需要已登录的 Box CLI，以及安装 GTK 3、WebKitGTK 4.1 或 4.0、带 dummy 驱动的
Xorg、xauth 和 D-Bus 的 x86_64 Linux Box：

```sh
sh tools/run.sh chat-voice-linux-box bun tools/chat-voice-linux-box.mjs main
```

执行器在本机交叉编译当前原生测试，打包生产 TypeScript 录音器；在 Box 中创建独立
显示会话和临时 WebView 配置，使用 WebKit 的模拟麦克风，检查非静音 WAV、麦克风
轨道释放、iframe 录音拒绝。它不会打开实体麦克风、修改现有桌面显示会话或传输应用
数据。临时进程和文件会在退出时清理，最新诊断报告保存在
`build/artifacts/chat-voice-linux-box/`。
