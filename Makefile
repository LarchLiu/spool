version ?= patch
mode ?= debug
GO_PACKAGES ?= ./... spool/sdk/acp/...
GO_TEST_FLAGS ?=
TOOLS_TESTS ?= tools/*.test.mjs
WEB_TESTS ?= ./test
WEB_VISUAL_TESTS ?=
WEB_TEST_JOBS ?= 2
BROWSER_TESTS ?= Browser

DESKTOP_BUILD = sh tools/desktop-build-env.sh native

.PHONY: dev web desktop server test test-tools test-web test-web-visual test-go test-race test-browser test-mermaid vet-go package auto-format branding build apk release design-tokens check-design-tokens audit-palette

web: branding
	# Force dependency lifecycle scripts to use Bun as well.
	bun run --bun --cwd web bun install --frozen-lockfile
	bun run --bun --cwd web build

design-tokens:
	sh tools/run.sh design-tokens bun tools/generate-design-tokens.mjs

check-design-tokens:
	sh tools/run.sh design-tokens-check bun tools/generate-design-tokens.mjs --check

# 基线审计保留待校准项；PALETTE_AUDIT_FLAGS=--strict 可将任意不合格项作为失败。
audit-palette: check-design-tokens
	sh tools/run.sh palette-audit bun tools/audit-palette.mjs $(PALETTE_AUDIT_FLAGS)

dev: web
	bun tools/build-asr-helper.mjs native
	$(DESKTOP_BUILD) go run github.com/egoist/mygo/cmd/mygo@v0.11.1 dev

branding:
	go run ./tools/branding.go

desktop: web
	bun tools/build-asr-helper.mjs native build
	$(DESKTOP_BUILD) go build -ldflags "-X github.com/egoist/mygo.production=1" -o build/spool-desktop ./cmd/desktop

server: web
	bun tools/build-asr-helper.mjs native build
	CGO_ENABLED=0 go build -ldflags "-X main.production=1" -o build/spool-server ./cmd/server

# Full ordinary checks are explicit; use the scoped targets during development.
test: test-tools test-web test-go vet-go
ifneq ($(strip $(CHROME_BIN)),)
test: test-browser
endif

test-tools:
	sh tools/run.sh tools-test bun test $(TOOLS_TESTS)

# WEB_TESTS paths are relative to web/. Always refresh compiled test fixtures.
# Default ./test excludes local visual presentation suites; run test-web-visual to include them.
test-web:
	sh tools/run.sh web-test sh -eu -c 'cd web; bun run --bun test:prepare; WEB_TEST_JOBS=$(WEB_TEST_JOBS) exec bun ../tools/web-test.mjs ci "$$@"' web-tests $(WEB_TESTS)

test-web-visual:
	sh tools/run.sh web-visual-test sh -eu -c 'cd web; bun run --bun test:prepare; WEB_TEST_JOBS=$(WEB_TEST_JOBS) exec bun ../tools/web-test.mjs visual "$$@"' web-visual-tests $(WEB_VISUAL_TESTS)

test-go:
	CHROME_BIN= SPOOL_WEB_PANEL_BROWSER=0 sh tools/run.sh go-test bun tools/go-test.mjs $(GO_TEST_FLAGS) $(GO_PACKAGES)

test-race:
	CHROME_BIN= SPOOL_WEB_PANEL_BROWSER=0 sh tools/run.sh go-race bun tools/go-test.mjs -race $(GO_TEST_FLAGS) $(GO_PACKAGES)

# Build frontend/ with make web first. Pass GO_TEST_FLAGS=-race when needed.
test-browser:
	sh tools/run.sh browser-test sh -eu -c ': "$${CHROME_BIN:?Set CHROME_BIN to a Chrome/Chromium executable}"; test -x "$$CHROME_BIN"; exec bun tools/go-test.mjs "$$@"' browser-tests -run '$(BROWSER_TESTS)' $(GO_TEST_FLAGS) ./internal/workspace

# 先生成 Chromium/WebKit 的真实 SVG，再执行 Android 原生矢量与代码块检查。
test-mermaid:
	sh tools/run.sh mermaid-test bun android/tools/check-mermaid.mjs

vet-go:
	sh tools/run.sh go-vet go vet $(GO_PACKAGES)

auto-format:
	gofmt -w resources.go cmd internal tools sdk/acp
	bun run --bun --cwd web format

package: web
	$(DESKTOP_BUILD) go run github.com/egoist/mygo/cmd/mygo@v0.11.1 build -skip-dmg

build: apk

apk:
	sh android/tools/build-apk.sh "$(if $(filter release,$(MAKECMDGOALS)),release,$(mode))"

ifeq ($(filter build apk,$(MAKECMDGOALS)),)
release:
	bun tools/release.mjs "$(version)"
else
# In `make build apk release`, release selects the APK build type.
release: ;
endif
