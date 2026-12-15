# Repository Instructions

## Documentation Scope

Keep `README.md` and `README.zh-CN.md` concise and aligned: project purpose,
features, prerequisites, simple development commands, and links to detailed
guides. Put deployment and operational details in `docs/` or the relevant
component guide. Keep agent test selection and cache policies in this file.
Do not append task-specific implementation notes or verification logs to READMEs.

Use Bun for repository-owned JavaScript tooling and tests. Do not introduce a
Python runtime dependency for development, test, build, or release scripts.

## Cross-Client Consistency

For every change, assess whether Desktop, Web/PWA, and Android need corresponding
updates. Keep shared behavior, UI semantics (including icons and labels), and
API/data contracts consistent across affected clients. Check platform-specific
implementations and generated assets even when Desktop and Web share code.
Apply and validate matching changes where needed, preserve intentional platform
differences, and mention any relevant remaining inconsistency in the handoff.

Server HTTP handlers reject unknown fields (`decodeJSON` enables
`DisallowUnknownFields()`, and multipart handlers enforce a field allowlist).
When adding a new optional field to an existing API request (JSON or multipart),
clients must omit the key when it is empty or at its default value and include
it only when the new feature is actually used — except where an explicit empty
value is required to clear existing state on a compatible server. This keeps
newer Desktop, Web/PWA, and Android clients working against older servers during
staged upgrades without weakening server-side validation.

## Development And Test Storage

Keep reusable caches separate from disposable test data. Use each tool's standard
cache location where available. Temporary files, cloned test fixtures, binaries,
and browser profiles must belong to an owned per-run directory under a `spool/`
namespace in the system/user temporary directory.
Repository-relative paths below are already covered by `.gitignore`.

| Purpose | Required location | Lifetime |
| --- | --- | --- |
| Go build/test cache (`GOCACHE`) | Tool default from `go env GOCACHE`; preserve an explicit caller override | Share across projects, worktrees, tasks, and runs |
| Go module cache (`GOMODCACHE`) | Existing `go env GOMODCACHE` location | Shared; do not duplicate |
| Gradle user cache (`GRADLE_USER_HOME`) | Tool default (`~/.gradle/`); preserve an explicit caller override | Share across projects and worktrees |
| Gradle project cache | `build/cache/gradle-project/android/` | Reuse within this checkout; do not share across source trees |
| Per-run scratch space | `<system-temp>/spool-<user>/spool/<task>.XXXXXX/` | Remove when the owning run exits |
| Go compiler/linker scratch (`GOTMPDIR`) | `<run>/go/` | Same as the owning run |
| Other tool/test temporary files (`TMPDIR`, `TMP`, `TEMP`) | `<run>/tmp/` | Same as the owning run |
| Disposable app data and browser profiles | Subdirectories of `<run>/` | Same as the owning run |
| Logs, screenshots, coverage, and diagnostic reports to retain | `build/artifacts/<task>/` | Keep only the latest useful set |
| Normal build/package output | Existing `build/` layout | Reuse existing output paths |

Existing tool-managed `web/node_modules/`, `web/.test-build/`, `frontend/`,
`.mygo/`, and `smoke-results/` remain valid. Do not copy their outputs elsewhere
just to rerun a check. Keep reusable test helpers in the source tree rather than
leaving one-off scripts in a system temporary directory.

The system temporary directory is suitable for disposable runs, not reusable
caches. The private `spool-<user>/` parent keeps users independent when the OS
temporary directory is shared. Its `spool/` namespace may contain uniquely named
runs; never share one mutable run directory between tasks. Capture the original
temporary base before overriding `TMPDIR`. OS cleanup is best effort and has no
guaranteed deadline, so every run must still clean up its own files. Do not create new
scratch data under `build/tmp/`; existing historical files need separate,
explicitly authorized cleanup.

### Go Cache Rules

- Let Go choose its standard user cache for local build, test, vet, run,
  generate, and MyGo invocations, including commands started through `make`.
  Do not set `GOCACHE` in repository scripts; preserve an explicit caller or CI
  override. Use `go env GOCACHE` to inspect the effective location.
- Do not create task-, timestamp-, platform-, or feature-specific Go caches such
  as `spool-gocache`, `spool-go-cache`, `spool-side-fix-go-cache`, or
  `codex-go-cache` in a system temporary directory. Go manages cache keys itself.
- Additional worktrees use the same standard user cache rather than creating
  a cache for each worktree. Never use a different source tree's generated
  binaries or frontend output as a shortcut.
- Preserve the existing shared `GOMODCACHE`/`GOPATH`. Do not copy downloaded
  modules into scratch space or change persistent configuration with `go env -w`.
- If the standard cache or module cache needs permissions or network access,
  request approval; do not silently invent another cache directory to bypass
  restrictions. Do not migrate or delete existing caches without user approval.
- Do not routinely run `go clean -cache`, `go clean -testcache`, or
  `go clean -modcache`. Use `go test -count=1` only when an uncached test execution
  is needed; it still reuses compiled packages.

### Running Checks

Choose checks from the behavior changed in the current diff. During iteration,
run the smallest relevant package, test case, or test file and expand only when
the affected dependencies or a failure warrant it. Do not use `make test`,
`go test ./...`, or `go test -race ./...` as a default after every edit.

- Prefer tests of observable behavior, rendered semantics, and cross-component
  contracts. Avoid tests that only match implementation source, CSS declarations,
  or incidental wording; verify layout in browser or visual checks when needed.
- Documentation and comments need review and formatting/link checks, not runtime
  suites. For scripts and build configuration, check syntax and the affected
  command paths; use `make -n` to inspect recipes without building applications.
- For Go changes, test the affected packages first. Include callers when a shared
  interface or behavior changes. Use `GO_TEST_FLAGS='-run <pattern>'` to narrow
  iteration, then run the affected packages without that filter before handoff.
  Run `vet-go` for the relevant packages when Go source changes.
- Use `test-race` for changes to goroutines, synchronization, shared mutable state,
  cancellation, or process/session lifecycle, or when investigating a race. Start
  with the affected packages. Full-repository race runs belong to broad concurrency
  changes, explicit requests, or build/release CI.
- For frontend or tool changes, select the affected test files with `WEB_TESTS`
  or `TOOLS_TESTS`. `test-web` recompiles test fixtures before running selected
  files; do not rely on stale `web/.test-build/` output. Add a frontend type check
  for TypeScript changes and broaden tests when shared state or contracts change.
- Run browser, Android, container, or packaging checks when the changed behavior
  needs that environment. Do not run unrelated platform checks for a local change.
- Run the ordinary full suite (`make test`) for broad changes across subsystems,
  dependency/toolchain upgrades, an explicit request, or unresolved integration
  concerns. Build/release CI retains full tests, race detection, and vet.
- Once relevant checks pass, repeat them only after changes that can affect their
  result. Report the actual scope checked and any relevant checks not run.

Scoped entry points (Go paths are repository-relative; Web paths are relative to
`web/`):

ACP SDK 是 `sdk/acp/` 下的独立模块，根模块的 `./...` 不会跨越模块边界。
默认 Make 和 Build／Release 的 Go 检查包含 `spool/sdk/acp/...`；修改 SDK 时，
显式 scoped 检查也应包含该 import pattern，并按影响加入 `internal/agent`。

```sh
make test-go GO_PACKAGES='spool/sdk/acp/... ./internal/agent'
make test-go GO_PACKAGES=./internal/agent
make vet-go GO_PACKAGES=./internal/agent
make test-race GO_PACKAGES=./internal/agent
make test-tools TOOLS_TESTS=tools/run.test.mjs
make test-web WEB_TESTS=./test/preferences.test.mjs
CHROME_BIN=/path/to/chrome make test-browser BROWSER_TESTS=TestPushBrowser
```

`test-go` and `test-race` run backend checks with browser opt-ins disabled.
After `make web`, use `test-browser` for the real-browser Go integration checks;
it requires an executable `CHROME_BIN` and defaults to all `Browser` tests.
`BROWSER_TESTS` narrows that pattern; `GO_TEST_FLAGS=-race` adds race detection
when investigating browser/server concurrency. `make test` includes browser
checks when `CHROME_BIN` is set. Build and Release run the full browser group
separately from the full backend race suite.

Build／Release 的 Go race 与 vet 按 `workspace`／`remaining` 两组验证；分组从实际
`go list` 结果生成，包含独立 ACP SDK，不维护固定全包清单。两组全部通过后才能进入
构建或发布；任一组失败会取消另一组。旧来源缺少分组工具时，仅 `remaining` 执行
原来的全量检查，另一组保留成功的空操作，避免跳过 job 阻断下游依赖。
验证分组的 setup-go 缓存输入应与 prepare 及另一组区分，避免先保存的不可变缓存
阻止后续 race 编译结果复用；缓存目录仍使用工具的标准位置。

Keep representative MCP/JavaScript transport tests. Business boundary matrices
should call the production capability dispatcher with real grants, schema
validation, approvals and storage, avoiding a new guest for every assertion.
Do not duplicate authorization logic in test fixtures or share mutable grants.

Keep browser smoke tests focused on a short user-visible flow. Cover permission
and protocol matrices in backend tests; keep unrelated settings and detailed
visual checks out of shared realtime scenarios.

Keep packaged desktop smoke checks focused on startup and native/Web integration.
Cross-window focus probes require a controlled interactive desktop; keep them
out of the mandatory packaging smoke path. Keep minimized and tray-hidden
activation checks, which exercise the shipped restore behavior.

The wrapper prints wall time and exit status. `test-go` and `test-race` collect
package and test timings from the same `go test -json` execution and print the
slowest entries, excluding cached results and duplicate subtest totals. Pass
`GO_TEST_FLAGS=-v` to keep all test output. Timing does not disable Go caching;
use `-count=1` only for an intentional fresh measurement.

The Voxl test fixture prepares one immutable helper template per test process
and copies it into each test's private directory. Its template belongs to the
current run and is removed after `m.Run()`; databases and running helpers remain
independent. Installation and upgrade tests still invoke the production installer.

Agent 夹具的不可变启动模板由 `agentfixture.Main` 在测试开始前准备，
每个测试仅在私有目录建立硬链接，保留规范化后的私有可执行路径。所属 `TestMain`
在唯一一次 `m.Run()` 和自有子进程结束后清理模板；helper 子进程跳过普通模板
及临时 home 初始化。
子进程只省略 race runtime 的默认退出等待，保留 race 检测和调用者显式的 `GORACE`。
独立 Git 测试可以使用私有仓库和 Store 配合 `t.Parallel()`；修改进程环境或全局钩子的
测试必须保持串行。ACP 元信息测试复用 `acpMetadataChat` 和 `TestMain` 隔离的只读空
provider home；可变原生历史仍使用每测试独立的 home，不能共享。

Workspace `testStore(t)` reuses an empty schema generated once per test process
through `OpenStore`. After checkpointing and closing, its bytes stay in memory
and the template directory is removed. Each test gets a private database copy
and normal `OpenStore` checks; first-start, migration and recovery tests call
`OpenStore` directly. Do not share database connections or mutable fixture data.

Run commands from the repository root with `sh tools/run.sh <task> <command>`.
The wrapper creates a unique run in the system temporary directory, exports
`SPOOL_RUN_ROOT`, `TMPDIR`, `TMP`, `TEMP`, and `GOTMPDIR`, and removes the run
after its command and owned process group stop, including failure and handled
SIGINT/SIGTERM. It preserves reusable tool caches. Bun is required for this POSIX
wrapper. For example, for an agent-package change, after preparing
frontend assets if needed as described in `README.md`:

```sh
sh tools/run.sh agent-check sh -eu -c '
  go test ./internal/agent
  go vet ./internal/agent
'
```

Use a descriptive task name for each check. The random
suffix isolates concurrent runs; it is for scratch space, never for caches.
All Make test/vet targets wrap their checks automatically. `make test` runs tools,
Web, ordinary Go tests, and vet; race detection is an explicit `make test-race`
step. Android commands keep the convenient `sh android/tools/run.sh <command>`
entry point, backed by the same wrapper.
Browser checks validate that `TMPDIR` belongs to `SPOOL_RUN_ROOT`, without any
checkout-path requirement. For example:

```sh
sh tools/run.sh web-test bun run --bun --cwd web test
sh tools/run.sh dev make dev
```

### Isolation And Cleanup

- Prefer `t.TempDir()` in Go tests. When `os.MkdirTemp`, JavaScript `mkdtemp`, or a
  browser profile is necessary, use the configured temporary root and register
  cleanup immediately (`t.Cleanup`, `t.after`, `finally`, or a shell trap).
- A `TestMain` must explicitly clean up after `m.Run()` and before `os.Exit`;
  deferred cleanup does not run on `os.Exit`. Helper subprocesses that call
  `os.Exit` must not create their own unowned `TestMain` temporary homes first.
- Stop and wait for owned servers, browsers, agents, and other child processes
  before deleting their files. Do not kill unrelated processes or remove a run
  directory that belongs to another session.
- For disposable manual app/smoke tests, set `SPOOL_HOME` or `-data-dir` to a
  directory inside the run root. Mock provider homes must also be isolated there.
  Never test against or clean `~/.spool`, `~/.spool-dev`, real provider homes, or
  a developer's database. Normal persistent development data is not scratch.
- Clean the owned run on success, failure, and handled interruption. If a tool
  cannot honor these paths, document the exception and explicitly clean its
  owned temporary directory. After a crash or forced kill, inspect for leftovers
  and confirm no process is using them before proposing cleanup.
- Retain only diagnostics needed to explain a failure in
  `build/artifacts/<task>/` (or existing `smoke-results/`); avoid copying complete
  caches, source trees, app bundles, databases, or browser profiles as evidence.
  Never include credentials or native session histories in retained reports.
- Reuse a task's artifact directory after confirming it is not in use. Do not
  accumulate `final`, `final2`, timestamped, or randomly named diagnostic copies.
- Cleanup is limited to the current run's owned scratch directory. Removing
  historical artifacts, old caches, or system temporary files requires explicit
  user approval and a scoped list of paths. Never broadly delete `/tmp`,
  `$TMPDIR`, `go-build*`, or another project's files.
