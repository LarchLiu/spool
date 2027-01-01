# Development checks

Use the Go and Bun versions in `go.mod` and `.bun-version`. Run commands from
the repository root. Make test targets own their temporary files and child
processes through `tools/run.sh`, while preserving standard tool caches.

## Match Build / Release verification locally

Set `CHROME_BIN` to an executable Chrome or Chromium. For example, on macOS:

```sh
export CHROME_BIN='/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'
```

Linux CI uses `/usr/bin/google-chrome`. Run the same frontend and backend
verification scope:

```sh
make web
make test-tools
make test-web
make test-browser GO_TEST_FLAGS='-v -timeout=5m'
make test-race GO_TEST_FLAGS='-v -timeout=25m'
make vet-go
```

The 25-minute Go timeout applies to each whole test package, not to an individual
case or production operation. CI retains a 30-minute job limit for setup and
compilation overhead.

Run the local visual appearance, typography, and theme presentation browser suites
when changing styling or layout (`make test-web` skips them by default so CI
stays fast):

```sh
make test-web-visual
```

CI runs `web-test`, `browser-test`, `go-check` (four `workspace` race shards plus
the `remaining` group), `go-vet`, and platform builds concurrently after
lightweight `prepare`, including the separate ACP SDK module. Browser integration uses the
fresh `frontend/` output from `make web`. Platform packaging and native smoke
checks still require the corresponding platform environment. See the
[Superagent environment smoke guide (Chinese)](superagent-smoke.zh-CN.md) for
Desktop archive, installed PWA, physical Android, and real-agent trial boundaries.
Browser and font versions can differ across machines; keep the browser locale
explicit in tests.

`make test` runs tooling, Web tests, ordinary Go tests and vet. With `CHROME_BIN`
set it also runs browser integration. Race detection requires `make test-race`.
Without `CHROME_BIN`, Web browser cases are skipped.

## Select checks during development

```sh
make test-web WEB_TESTS=./test/preferences.test.mjs
make test-web WEB_TEST_JOBS=1 WEB_TESTS=./test/chrome-presentation.browser.test.mjs
make test-go GO_PACKAGES=./internal/agent
make vet-go GO_PACKAGES=./internal/agent
make test-race GO_PACKAGES=./internal/agent
```

Web checks refresh compiled fixtures and use two isolated file workers by
default; tests within a file remain serial. `WEB_TEST_JOBS=1` helps diagnose
failures and works on machines with fewer resources. Choose checks by changed
behavior; reserve the full scope above for integration and release verification.

## Fixtures and CI details

- `tools/ci-go-test.mjs` partitions `go list ./... spool/sdk/acp/...` into
  `workspace` and `remaining` groups. `tools/ci-go-shard.mjs` discovers top-level
  tests, examples, and fuzz seeds from the real test binaries using the same
  build flags, then distributes sorted names across four non-overlapping
  `workspace` shards. Each selected parent retains all its subtests. Set
  `GO_TEST_SHARD=1/4` through `4/4` to reproduce a shard; do not combine sharding
  with test-selection flags or test-binary arguments. For example:

  ```sh
  CHROME_BIN= SPOOL_WEB_PANEL_BROWSER=0 GO_TEST_SHARD=1/4 \
    sh tools/run.sh go-ci bun tools/ci-go-test.mjs test workspace -race -v -timeout=25m
  ```

  Older sources without sharding run the original workspace group only in the
  first shard. `go-vet` runs concurrently using the shared non-race Go cache so
  `go vet` does not recompile right after `-race`.
- Voxl helper tests, `agentfixture.Main` (hard-linked binary template, child
  processes skip default race exit delay while preserving caller `GORACE`), and
  workspace `testStore(t)` (in-memory empty schema template) reuse immutable
  per-process fixtures while keeping databases and runtime state private.
- `test-go` / `test-race` stream `go test -json` through `tools/go-test.mjs` and
  report the slowest uncached packages and tests (`GO_TEST_FLAGS=-v` keeps all
  output).
