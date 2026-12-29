# Repository Instructions

## Documentation Scope

- Keep `README.md` and `README.zh-CN.md` concise and aligned (purpose, features, prerequisites, basic commands, links to `docs/`). Do not append task notes or verification logs to READMEs.
- Use Bun for repository-owned JavaScript tooling and tests. Do not introduce a Python runtime dependency for dev, test, build, or release scripts.

## Cross-Client Consistency

- For every change, assess Desktop, Web/PWA, and Android together. Keep shared behavior, UI semantics (icons, labels), and API/data contracts consistent across affected clients, including generated assets. Preserve intentional platform differences and report any remaining gap in handoff.
- Server HTTP handlers reject unknown fields (`decodeJSON` uses `DisallowUnknownFields()`, multipart uses a field allowlist). For new optional fields on existing requests, clients must omit the key when empty/default and send it only when used — except where an explicit empty value clears existing state on a compatible server.

## Storage, Cache, And Isolation

- Reuse standard tool caches; never override `GOCACHE` in repository scripts, never create task/worktree-specific Go caches, never duplicate `GOMODCACHE`/`GOPATH`, and do not routinely run `go clean -*cache` or `go env -w`. Keep Gradle user cache at its default (`~/.gradle/`) and Gradle project cache at `build/cache/gradle-project/android/`. If a standard cache needs permissions or network access, ask instead of inventing a replacement.
- For commands without built-in isolation, use `sh tools/run.sh <task> <command>` (or `sh android/tools/run.sh <command>`), which owns `<system-temp>/spool-<user>/spool/<task>.XXXXXX/`, exports `SPOOL_RUN_ROOT`, `TMPDIR`, `TMP`, `TEMP`, `GOTMPDIR`, cleans up after owned processes exit, and preserves shared caches. Run targets that already invoke these wrappers (including `make test-go` and `make test-race`) directly; do not add an outer `run.sh`. Do not write new scratch data under `build/tmp/`.
- Keep scratch task names concise and avoid unnecessary nested run roots: inherited `TMPDIR` makes each wrapper's paths longer. Claude native session conversion rejects encoded project directory names longer than 200 UTF-16 code units, which can surface as a generic HTTP 409 conversion/history-unavailable error even when history exists. Check the actual project path length and underlying conversion error before blaming missing CLI/history; do not bypass isolation or relax production validation to make unrelated tests pass.
- Prefer `t.TempDir()`. Register cleanup immediately (`t.Cleanup`, `t.after`, `finally`, shell trap). In `TestMain`, clean up explicitly after `m.Run()` before `os.Exit`, and ensure helper subprocesses that exit early do not create unowned temporary homes. Stop and wait for owned child processes before deleting their files.
- Never test against or clean `~/.spool`, `~/.spool-dev`, real provider homes, or a developer database. Point disposable app/smoke runs (`SPOOL_HOME` / `-data-dir`) and mock provider homes inside the run root.
- Retain only needed diagnostics under `build/artifacts/<task>/` (or `smoke-results/`) without credentials or native histories; reuse that directory instead of accumulating timestamped copies. Cleanup is limited to the current run's owned scratch dir — deleting historical artifacts, caches, or system temp files requires explicit user approval and scoped paths.

## Running Checks

Choose the smallest relevant check for the diff; do not run `make test`, `go test ./...`, or `go test -race ./...` after every edit. See `docs/testing.md` for full local commands matching CI.

- **Docs/comments**: review and check formatting/links only. **Scripts/build config**: syntax check and `make -n`.
- **Go**: run `make test-go GO_PACKAGES=...` (narrow with `GO_TEST_FLAGS='-run <pattern>'`, then rerun affected packages unfiltered) and `make vet-go GO_PACKAGES=...`. Add `make test-race` for goroutines, synchronization, shared mutable state, cancellation, or process/session lifecycle. `sdk/acp/` is a separate module; root `./...` skips it, so include `spool/sdk/acp/...` when touching it.
- **Web/tools**: run `make test-web WEB_TESTS=./test/<file>` or `make test-tools TOOLS_TESTS=tools/<file>`. `test-web` rebuilds fixtures and runs `WEB_TEST_JOBS=2` isolated Bun file workers by default (tests inside each file stay serial; use `WEB_TEST_JOBS=1` for diagnostics). Add a frontend type check for TypeScript changes.
- **Visual suites**: default `make test-web` (and CI) skips the local appearance/typography/theme presentation suites listed in `tools/web-test.mjs`. Run `make test-web-visual` when changing styling or layout.
- **Browser/platform**: run `CHROME_BIN=/path/to/chrome make test-browser BROWSER_TESTS=<pattern>` (after `make web`), Android, container, or packaging checks only when changed behavior requires them. `test-go` and `test-race` disable browser opt-ins.
- **Full suite**: reserve `make test` / `make test-race` for broad cross-subsystem changes, dependency/toolchain upgrades, explicit requests, or unresolved integration concerns. Report the exact scope checked and anything skipped.

## Test Design

- Test observable behavior, rendered semantics, and cross-component contracts — not implementation source, CSS declarations, or incidental wording.
- Share read-only browser fixture servers within a file, keeping each test's browser context/profile and mutable state isolated. Always set an explicit browser locale matching assertions. Check rendered geometry with a useful CSS-pixel tolerance (normally 0.5–1 px), not subpixel rounding thresholds.
- Keep representative MCP/JS transport tests; run boundary matrices through the production capability dispatcher with real grants/validation/approvals/storage without launching a new guest per assertion.
- Keep browser and packaged desktop smoke checks focused on short user-visible flows (cover permission/protocol matrices in backend tests; keep cross-window focus probes out of mandatory packaging smoke, while retaining minimized/tray-hidden restore checks).
- Reuse per-process immutable fixture templates (e.g. Voxl helper, `agentfixture.Main`, workspace `testStore(t)` schema bytes) with private copies/hard links and independent databases/runtime state; use `OpenStore` directly for first-start, migration, and recovery tests.
