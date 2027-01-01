# Superagent 实际环境烟测

A/B/C1 的受控生产链验证与实际环境试用是两类证据。本文只补充实际环境验证，不扩大 C1 授权、不实现 C2，也不把 Docker 作为普通用户的前置条件。

## 环境与隔离

- 使用仓库指定的 Go/Bun 版本；所有命令在仓库根目录执行。若 Bun 未在 PATH，先执行 `export PATH="$HOME/.bun/bin:$PATH"`。
- 不带隔离的命令通过 `tools/run.sh` 或 `android/tools/run.sh` 执行；Make 测试目标和 Android 构建脚本已经包含 wrapper，不再嵌套。保留标准 Go/Gradle 缓存。
- 只使用一次性 Spool 数据库、测试项目、浏览器 profile 和 provider homes；不要使用或清理开发者的 `~/.spool`、`~/.spool-dev`、真实 Agent histories 或数据库。
- 先检查输出目录；不得删除历史 artifacts。下面的 Desktop 命令在目录已存在时拒绝覆盖。PWA 用 `SPOOL_PWA_ARTIFACT_TASK` 指定有界目录名；首次运行选未使用的目录，后续只复用当前任务自有目录。
- 实际模型与跨机器执行还需确定测试服务器/项目、可使用的 provider/model、认证方式及调用费用上限。只外发合成测试项目，不发送当前私有仓库、个人资料或原生历史。

## Desktop：当前源码的完整包与真实窗口

在 macOS GUI 会话中执行以下 Apple Silicon 示例；Intel 将两处 `darwin-arm64` 改为 `darwin-amd64`。

```sh
export RELEASE_TAG="v$(bun -p 'require("./mygo.json").version')"
sh tools/run.sh pkg make package
sh tools/run.sh pkg-archive bun tools/package-release.mjs darwin-arm64
sh tools/run.sh pkg-smoke bun --eval '
import { smokeRelease } from "./tools/smoke-release.mjs";
import { mkdir } from "node:fs/promises";
import { join } from "node:path";
const root = process.cwd();
const artifacts = join(root, "build", "artifacts");
await mkdir(artifacts, { recursive: true });
const output = join(artifacts, "superagent-desktop");
await mkdir(output);
process.chdir(output);
await smokeRelease(join(root, "build", "darwin-arm64"), "darwin-arm64");
'
```

`make package` 构建 `.app`，`package-release.mjs` 另生成无长期签名密钥的归档；不要改用会创建提交/tag 的 `make release`。这些命令不安装到 `/Applications`，不替换正在使用的 App。归档烟测核验签名、helper、包内原生程序和 WebView，并隔离数据/原生浏览器存储及 Agent homes。

检查 `build/artifacts/superagent-desktop/smoke-results/report.json`、`startup.log` 和截图，必须看到真实界面而非空白窗口。覆盖登录页、设置导航、管理表单、主题/语言和关闭隐藏后恢复等短流程。部分输入及系统响应是受控 fixture：不代表真实模型、系统通知授权、公网 Relay 或跨机器任务通过，也不代表 Developer ID/公证/Gatekeeper 分发验证。

正常启动 `.app` 的 `--data-dir` **不隔离** macOS Application Support、WebKit、Keychain 和单实例身份。需要额外手工真实模型试用时，使用独立 macOS 测试用户或带 GUI 的 VM；不要因新包聚焦了旧实例而误报通过。

## PWA：真正安装，而非模拟 standalone

Desktop 构建已刷新 `frontend/`；若单独运行 PWA 验证，先 `make web`。需要可执行 Chrome 和 Playwright（仓库 `web/node_modules/playwright`）。

```sh
CHROME_BIN='/Applications/Google Chrome.app/Contents/MacOS/Google Chrome' \
SPOOL_PWA_INSTALL=1 SPOOL_PWA_ARTIFACT_TASK=superagent-pwa \
make test-browser BROWSER_TESTS='^TestPWABusinessBrowser' \
  GO_TEST_FLAGS='-count=1 -v -timeout=6m'
```

测试启动正式 `NewApp` 和私有数据库，使用随机 loopback origin、新 profile、实际 `PWA.install` / `PWA.launch`：

1. 安装独立窗口，从正式表单登录并选中聊天。
2. 打开“工作验收”，核查服务器的 B4/B5/C1 能力协商与无候选状态；不授予自动恢复权。
3. 切换聊天，关闭重开窗口，再关闭 Chrome 后冷启动，保留合成登录与指定聊天深链。
4. 真实断网，观察 Service Worker 离线页；恢复网络后回到正式业务入口。
5. 卸载当前运行安装的 PWA，确认全部自有浏览器关闭后删除 profile。

检查 `build/artifacts/superagent-pwa/report.json` 和五张截图。通过必须包含安装态身份、可见窗口、真实 WS/SW、一次登录、零模型请求和已确认的卸载/profile 清理。此项验证了真实 PWA 安装与生产 UI/API，不验证付费模型、真实任务委派、公网 HTTPS/Web Push 或后台 hidden 场景。

`SPOOL_PWA_ARTIFACT_TASK` 默认仍是 `p5-business-pwa`，只接受最多 64 字符的小写字母、数字、连字符目录名，不能传绝对路径或 `../`。普通业务验证不隐式运行单独授权的后台隐藏探测。

## Android：构建不等于真机业务流

```sh
sh android/tools/probe-devices.sh
make apk mode=debug
```

构建包含 lint 和原生语法资产包检查；输出为 `build/android/gradle/app/outputs/apk/debug/app-debug.apk`。先确认设备实际在线，不把旧设备记录当作当前连接。

完整真机试用应在独立测试设备/Android 用户中运行正式 `MainActivity`：连接一次性测试服务器、登录、打开工作验收、查看工作详情与人工动作、切换聊天、后台/前台恢复，再按授权范围验证真实通知。`com.cloudgeek.spool.android.dev` 已存在时不能默认覆盖或卸载；仅清理当前运行明确拥有的安装。

`device-ui-smoke.mjs` 的 `nativeVerify` 和 `device-release-renderer-smoke.mjs` 的 `releaseVerify` 都是隔离、无 Internet 权限的设备探针。它们可以验证物理设备渲染/IME或非 debuggable 收缩包，却不能替代真实服务端登录、Superagent 任务或通知业务流。没有连接设备时，真机项应标为阻塞，不用 Robolectric/模拟器结果冒充。

## 少量真实 Agent 与跨机器完整任务

使用两台明确授权的测试宿主、专用账号和合成 Git 项目，不把同机两个 loopback 服务称为“真实跨机器”。分别记录源码版本、客户端、provider/model、网络入口和测试范围，不保存凭据/原生历史。

建议只验证一个小任务：在合成项目中实现一个函数和 Bun 测试，拆分为本机/远端 required 项，冻结验收条件与候选身份。通过既有工作入口推进下列矩阵：

| 场景               | 必须观察的事实                                                                           |
| ------------------ | ---------------------------------------------------------------------------------------- |
| 委派至另一台机器   | 源/目标服务器、project/task/turn 精确匹配；回传证据与实际产物可读取                      |
| 稍长执行           | 能看到工作进展、待办责任与执行状态；刷新不是进展证明                                     |
| 用户停止/暂停      | 只停止准确 owned execution；核查实际退出与清理，不因取消请求已接受而报终态               |
| 候选返修           | 冻结失败原因与旧候选；新候选重新检查，不继承旧检查或自动接受                             |
| 人工继续           | 新合法用户回合、fresh 原生连接，旧 Attention/临时批准不重放                              |
| 正常宿主关闭后恢复 | 用户事先明确授权同一既定工作；重新核查权限、输入、前驱退出和预算；只产生一次准确自动回合 |
| 硬崩溃/未知退出    | 无法证明旧执行安全时交回人工，不自动重放副作用，不把这种保守处理误报为恢复失败           |
| 撤销/接管          | 旧自动回合无法再次派发或批准；准确停止/迟到结果仍保留                                    |

C1 可选试用建议限制为 1 次自动回合、累计 300 秒、有效 3600 秒，并逐次人工审批原生工具/检查。这个预算不是 token/费用上限，也不承诺预算到达时外部进程已经退出；调用费用仍须在试用前单独约定。默认关闭的工作也必须验证停止与人工恢复，不要求普通用户启用 C1。

最终验收依据是产物、检查、审核和持久工作事实，不是模型自称“完成”。任何真实模型、远端或真机条件缺失，都保留为明确未验证项，不补写成功记录。
