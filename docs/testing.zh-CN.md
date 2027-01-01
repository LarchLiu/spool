# 开发验证

使用 `go.mod` 和 `.bun-version` 指定的 Go、Bun 版本，在仓库根目录执行命令。
Make 测试目标通过 `tools/run.sh` 管理临时文件和子进程，保留工具的标准缓存。

## 本地对齐 Build / Release 验证

将 `CHROME_BIN` 指向可执行的 Chrome 或 Chromium，例如 macOS：

```sh
export CHROME_BIN='/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'
```

Linux CI 使用 `/usr/bin/google-chrome`。运行相同范围的前端和后端验证：

```sh
make web
make test-tools
make test-web
make test-browser GO_TEST_FLAGS='-v -timeout=5m'
make test-race GO_TEST_FLAGS='-v -timeout=25m'
make vet-go
```

Go 的 25 分钟超时适用于每个完整测试包，不是单个用例或生产操作的时限。
CI 保留 30 分钟任务上限，为准备与编译留出余量。

修改样式或布局时，按需在本地运行视觉、排版与主题呈现浏览器测试（`make test-web`
默认跳过它们以控制 CI 耗时）：

```sh
make test-web-visual
```

CI 在轻量 `prepare` 后并行执行 `web-test`、`browser-test`、`go-check`（四个
`workspace` race 分片和 `remaining` 分组）、`go-vet` 与各平台构建，覆盖独立 ACP SDK 模块。
浏览器集成检查使用 `make web` 刚生成的 `frontend/`。平台打包和原生冒烟检查
仍需对应平台环境。[Superagent 实际环境烟测](superagent-smoke.zh-CN.md) 提供
Desktop 归档、安装态 PWA、真实 Android 与真实 Agent 试用流程及隔离边界。
不同机器的浏览器与字体版本可能不同；测试应明确指定浏览器语言。

`make test` 运行工具、Web、普通 Go 测试及 vet，设置 `CHROME_BIN` 后还会运行
浏览器集成检查。Race 检测需另跑 `make test-race`；未设置 `CHROME_BIN` 时，
Web 浏览器用例会跳过。

## 开发时选择检查范围

```sh
make test-web WEB_TESTS=./test/preferences.test.mjs
make test-web WEB_TEST_JOBS=1 WEB_TESTS=./test/chrome-presentation.browser.test.mjs
make test-go GO_PACKAGES=./internal/agent
make vet-go GO_PACKAGES=./internal/agent
make test-race GO_PACKAGES=./internal/agent
```

Web 检查会重新编译测试夹具，默认使用两个隔离的文件 worker，文件内仍串行。
`WEB_TEST_JOBS=1` 用于诊断失败或资源较少的机器。按改动行为选择检查范围，
集成和发布验证再运行上面的完整范围。

## 夹具与 CI 说明

- `tools/ci-go-test.mjs` 按 `go list ./... spool/sdk/acp/...` 实时划分为
  `workspace` 与 `remaining` 两组。`tools/ci-go-shard.mjs` 使用相同编译标志从真实
  测试可执行文件发现顶层测试、示例和 fuzz 种子，将排序后的名称分配给四个互不
  重叠的 `workspace` 分片，保留每个父用例的全部子用例。使用 `GO_TEST_SHARD=1/4`
  至 `4/4` 复现单个分片，不与测试筛选标志或测试可执行文件参数组合。例如：

  ```sh
  CHROME_BIN= SPOOL_WEB_PANEL_BROWSER=0 GO_TEST_SHARD=1/4 \
    sh tools/run.sh go-ci bun tools/ci-go-test.mjs test workspace -race -v -timeout=25m
  ```

  不支持分片的旧来源仅由第一个分片执行原 workspace 分组。`go-vet` 独立并行并
  复用非 `-race` 缓存，避免紧跟 `-race` 后重新编译。
- Voxl 夹具、`agentfixture.Main`（硬链接可执行模板，子进程仅省略默认 race 退出
  等待并保留调用者 `GORACE`）与 workspace `testStore(t)`（内存空库模板）复用进程级
  不可变夹具，数据库与运行态仍按测试隔离。
- `test-go` / `test-race` 通过 `tools/go-test.mjs` 解析 `go test -json` 并汇总最慢
  的未缓存包和用例（`GO_TEST_FLAGS=-v` 保留完整输出）。
