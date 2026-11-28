// Actual composer controls across desktop panels and mobile browser widths.
// Run: sh tools/run.sh composer-controls bun web/test/composer-controls-smoke.mjs
import assert from "node:assert/strict";
import { mkdir } from "node:fs/promises";
import { createRequire } from "node:module";
import path from "node:path";
import { fileURLToPath } from "node:url";
import react from "@vitejs/plugin-react";
import { translator } from "../src/i18n.ts";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import {
  createTestViteServer,
  mockDesktopNavigation,
} from "./vite-fixture.mjs";

requireRunTemp();
const root = path.resolve(
  path.dirname(fileURLToPath(import.meta.url)),
  "../..",
);
const require = createRequire(
  path.join(
    process.env.SPOOL_NODE_MODULES || path.join(root, "web/node_modules"),
    "__composer_controls__.cjs",
  ),
);
const { chromium, webkit } = require("playwright");
const output = path.join(root, "build/artifacts/composer-controls");
const cleanup = [];
const server = await createTestViteServer(
  { after: (fn) => cleanup.push(fn) },
  {
    configFile: false,
    root: path.join(root, "web"),
    plugins: [react(), mockDesktopNavigation()],
    server: { host: "127.0.0.1", port: 0, strictPort: true },
  },
);
const chat = {
  id: "chat",
  title: "Composer layout",
  project_id: "project",
  user_id: "owner",
  backend: "codex",
  model: "fixture-model",
  reasoning_effort: "high",
  permission_mode: "ask",
  status: "completed",
  updated_at: 1,
  turns: [],
  transcript: { parts: [] },
};
const model = {
  model: "fixture-model",
  displayName: "GPT-6.1 Sol · quya",
  defaultReasoningEffort: "high",
  supportedReasoningEfforts: [{ reasoningEffort: "high", description: "High" }],
};
async function panelBounds(page) {
  return page.evaluate(() => {
    const bounds = (selector) =>
      document.querySelector(selector).getBoundingClientRect();
    const composer = bounds(".composer");
    const controls = [
      ...document.querySelectorAll(
        ".composer-bottom button, .composer-bottom a[role=button]",
      ),
    ]
      .map((button) => button.getBoundingClientRect())
      .filter((r) => r.width > 0)
      .sort((a, b) => a.left - b.left);
    return {
      left: bounds(".sidebar").width,
      right: bounds(".file-sidebar").width,
      chat: bounds(".workspace").width,
      composer: document.querySelector(".composer").clientWidth,
      scrollbar:
        document.querySelector(".history").offsetWidth -
        document.querySelector(".history").clientWidth,
      maximum: Number(
        document
          .querySelector(".panel-resize-handle.right")
          .getAttribute("aria-valuemax"),
      ),
      controlsFit: controls.every(
        (r, i) =>
          r.left >= composer.left &&
          r.right <= composer.right &&
          (i === 0 || r.left >= controls[i - 1].right),
      ),
      overflow: document.documentElement.scrollWidth > innerWidth,
    };
  });
}
function readPanelPreferences() {
  return JSON.parse(localStorage.getItem("spool.panel-layout.v1"));
}
async function resizeViewport(page, width) {
  await page.setViewportSize({ width, height: 800 });
  // Let the resize event and React commit before checking responsive layout.
  await page.evaluate(
    () =>
      new Promise((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
      ),
  );
}
async function expectRightMaximum(page, leftWidth) {
  await page.waitForFunction(() => {
    const sidebar = document.querySelector(".file-sidebar");
    const handle = sidebar.querySelector(".panel-resize-handle.right");
    return Math.abs(sidebar.getBoundingClientRect().width - Number(handle.getAttribute("aria-valuemax"))) < 1;
  });
  const bounds = await panelBounds(page);
  assert.ok(
    Math.abs(bounds.left - leftWidth) < 1,
    "resizing right moved the left sidebar",
  );
  assert.ok(
    Math.abs(bounds.right - bounds.maximum) < 1,
    "right width differs from the accessible resize limit",
  );
  assert.equal(bounds.chat, 454 + bounds.scrollbar);
  assert.ok(bounds.composer >= 400);
  assert.equal(await page.locator(".permission-summary > span").isVisible(), true);
  assert.equal(await page.locator(".picker-summary > span").first().isVisible(), true);
  assert.ok(
    bounds.controlsFit,
    "composer controls overlap or overflow at the minimum chat width",
  );
  assert.equal(bounds.overflow, false);
  return bounds;
}
try {
  await mkdir(output, { recursive: true });
  await server.listen();
  for (const [engine, type, launch] of [
    ["chromium", chromium, { channel: "chrome" }],
    ["webkit", webkit, { executablePath: process.env.WEBKIT_BIN }],
  ]) {
    if (process.argv.includes("--engine=webkit") && engine !== "webkit")
      continue;
    const browser = await type.launch({ ...launch, headless: true });
    try {
      for (const desktop of [false, true]) {
        for (const locale of ["en", "zh-CN", "ja"]) {
          const page = await browser.newPage({
            viewport: { width: 1280, height: 800 },
            locale,
            colorScheme: "dark",
            // Keep synthetic API requests in Playwright's routing boundary.
            // WebKit bypasses page routes after a service worker takes control.
            serviceWorkers: "block",
          });
          const errors = [],
            saves = [],
            submissions = [];
          const t = translator(locale);
          let permissionMode = "ask",
            fullAccessAvailable = true,
            currentChat = structuredClone(chat);
          const { promise: workspaceReady, resolve: releaseWorkspace } = Promise.withResolvers();
          page.on("pageerror", (error) => errors.push(String(error)));
          await page.addInitScript(
            ({ desktop, locale }) => {
              localStorage.setItem(
                "spool.ui-preferences.v1",
                JSON.stringify({ language: locale, theme: "dark" }),
              );
              localStorage.setItem(
                "spool.panel-layout.v1",
                JSON.stringify({ leftOpen: true, rightOpen: true }),
              );
              if (desktop) {
                window.spoolDesktop = true;
                window.mygo = { platform: "darwin" };
              }
              window.WebSocket = class extends EventTarget {
                readyState = 0;
                send() {}
                close() {}
              };
              const Source = window.EventSource;
              window.__composerChatSources = [];
              window.EventSource = class extends Source {
                constructor(url, options) {
                  super(url, options);
                  window.__composerChatSources.push(this);
                }
              };
            },
            { desktop, locale },
          );
          await page.route("**/api/**", async (route) => {
            const endpoint = new URL(route.request().url()).pathname;
            let value = { path: ".", entries: [], truncated: false };
            if (endpoint === "/api/me")
              value = {
                user: { id: "owner", nickname: "Owner" },
                csrf: "fixture",
              };
            else if (endpoint === "/api/version")
              value = { version: "fixture" };
            else if (endpoint === "/api/profiles")
              value = {
                revision: 1,
                people: [{ id: "owner", nickname: "Owner" }],
              };
            else if (endpoint === "/api/federation/agents") value = [];
            else if (endpoint === "/api/navigation")
              value = {
                projects: [{ id: "project", name: "Project" }],
                chats: [currentChat],
              };
            else if (endpoint === "/api/agents")
              value = [
                {
                  backend: "codex",
                  enabled: true,
                  installed: true,
                  catalog: {
                    defaultModel: model.model,
                    defaultEffort: "high",
                    models: [model],
                  },
                },
              ];
            else if (endpoint === "/api/permissions") {
              if (route.request().method() === "POST") {
                permissionMode = route.request().postDataJSON().mode;
                saves.push(permissionMode);
              }
              value = {
                backend: "codex",
                default: permissionMode,
                current: permissionMode,
                modes: [
                  { id: "ask", available: true },
                  { id: "fullAccess", available: fullAccessAvailable },
                ],
              };
            } else if (endpoint === "/api/chats/chat/messages") {
              const submitted = route.request().postDataJSON();
              submissions.push(submitted);
              currentChat = {
                ...currentChat,
                permission_mode: permissionMode,
                status: "running",
                updated_at: 2,
                turns: [
                  {
                    id: "turn",
                    backend: "codex",
                    user_id: "owner",
                    permission_mode: permissionMode,
                    status: "running",
                    started_at: 2,
                    part_start: 0,
                    input_end: 1,
                    part_end: 1,
                  },
                ],
                transcript: {
                  parts: [
                    { role: "user", kind: "text", text: submitted.message },
                  ],
                },
              };
              return route.fulfill({ status: 202, json: currentChat });
            } else if (endpoint === "/api/chats/chat") value = currentChat;
            else if (endpoint.endsWith("/workspace")) {
              await workspaceReady;
              value = { path: "/work", kind: "main", available: true };
            } else if (endpoint.endsWith("/events"))
              return route.fulfill({
                contentType: "text/event-stream",
                body: `event: snapshot\ndata: ${JSON.stringify(currentChat)}\n\n`,
              });
            return route.fulfill({ json: value });
          });
          try {
            await page.goto(
              `http://127.0.0.1:${server.httpServer.address().port}/?chat=chat`,
            );
            await page.waitForFunction(() => {
              const button = document.querySelector(".picker-summary");
              return (
                button &&
                !button.disabled &&
                button.textContent.includes("GPT-6.1 Sol")
              );
            });
            assert.equal(
              await page.locator("html").getAttribute("lang"),
              locale,
            );
            assert.equal(
              await page.locator("html").getAttribute("data-theme"),
              "dark",
            );
            const closeFiles = page.getByRole("button", {
              name: t("Collapse file sidebar"), exact: true,
            });
            const openFiles = page.getByRole("button", {
              name: t("Open file sidebar"), exact: true,
            });
            const loading = page.getByRole("status").filter({ hasText: t("Loading session directory…") });
            await loading.waitFor();
            const refreshFiles = page.getByRole("button", { name: t("Refresh files"), exact: true });
            assert.equal(await refreshFiles.isDisabled(), true);
            const gitTab = page.getByRole("tab", { name: t("Git panel"), exact: true });
            assert.equal(await gitTab.evaluate((button) => {
              button.focus();
              return document.activeElement === button;
            }), false);
            await closeFiles.click();
            await openFiles.click();
            await page.getByRole("button", { name: t("Web panel"), exact: true }).click();
            await page.getByRole("textbox", { name: t("Web address") }).waitFor();
            await page.locator(".file-sidebar").getByRole("button", { name: t("Project panel"), exact: true }).click();
            await loading.waitFor();
            releaseWorkspace();
            await loading.waitFor({ state: "hidden" });
            assert.equal(await refreshFiles.isEnabled(), true);

            // Both sidebars may stay open when the composer can still show labels.
            for (const viewport of [
              1280, 1100, 1050, 1000, 980, 901, 900, 480, 1280,
            ]) {
              await resizeViewport(page, viewport);
              const bounds = await panelBounds(page);
              if (viewport > 900) {
                assert.ok(bounds.composer >= 400);
                assert.equal(await page.locator(".permission-summary > span").isVisible(), true);
                assert.equal(await page.locator(".picker-summary > span").first().isVisible(), true);
                if (viewport === 901) {
                  assert.equal(bounds.left, 0);
                  assert.ok(bounds.right >= 280);
                } else {
                  assert.ok(bounds.left >= 220);
                  assert.ok(bounds.right >= 280);
                }
              }
              assert.ok(
                bounds.controlsFit,
                `controls at ${viewport}: ${JSON.stringify(bounds)}`,
              );
              assert.equal(bounds.overflow, false);
              if (viewport === 1050) {
                const widths = await page.evaluate(() => [
                  document.querySelector(".sidebar").getBoundingClientRect()
                    .width,
                  document
                    .querySelector(".file-sidebar")
                    .getBoundingClientRect().width,
                ]);
                assert.ok(widths[0] >= 220 && widths[0] < 298);
                assert.ok(widths[1] >= 280 && widths[1] < 360);
              }
              if (
                desktop &&
                locale === "zh-CN" &&
                [1050, 980].includes(viewport)
              )
                await page.screenshot({
                  path: path.join(output, `${engine}-panels-${viewport}.png`),
                });
              assert.deepEqual(
                await page.evaluate(readPanelPreferences),
                { leftOpen: true, rightOpen: true, leftWidth: 298, rightWidth: 360 },
              );
            }
            const openSessions = page.getByRole("button", { name: t("Open sidebar"), exact: true });
            const handle = page.locator(".panel-resize-handle.right");
            await resizeViewport(page, 901);
            await openSessions.click();
            assert.equal((await panelBounds(page)).right, 0);
            await openFiles.click();
            assert.equal((await panelBounds(page)).left, 0);
            // Even in a one-sidebar layout, resize changes only its preference.
            await handle.press("End");
            const narrowWidth = (await expectRightMaximum(page, 0)).right;
            assert.equal((await page.evaluate(readPanelPreferences)).leftWidth, 298);
            await resizeViewport(page, 1920);
            assert.equal((await panelBounds(page)).left, 298);
            assert.equal((await panelBounds(page)).right, narrowWidth);
            await handle.dblclick();

            // Resizing from a fitted layout keeps the visible left width fixed.
            await resizeViewport(page, 1050);
            await page.waitForFunction(
              () =>
                document.querySelector(".sidebar").getBoundingClientRect()
                  .width < 298,
            );
            let leftWidth = (await panelBounds(page)).left;
            await handle.press("End");
            await expectRightMaximum(page, leftWidth);
            assert.equal((await page.evaluate(readPanelPreferences)).leftWidth, 298);
            await resizeViewport(page, 1920);
            assert.equal((await panelBounds(page)).left, 298);
            await handle.press("Home");
            await page.waitForFunction(
              () =>
                document.querySelector(".file-sidebar").getBoundingClientRect()
                  .width === 280,
            );
            const grip = await handle.boundingBox();
            leftWidth = (await panelBounds(page)).left;
            await page.mouse.move(
              grip.x + grip.width / 2,
              grip.y + grip.height / 2,
            );
            await page.mouse.down();
            await page.mouse.move(100, grip.y + grip.height / 2, { steps: 12 });
            await page.mouse.up();
            const expanded = await expectRightMaximum(page, leftWidth);
            assert.ok(expanded.right > 720 && expanded.right > 1920 * 0.42);
            await handle.press("ArrowLeft");
            assert.equal((await panelBounds(page)).right, expanded.right);
            // Window resizing fits a copy, then restores the chosen wide layout.
            await resizeViewport(page, 901);
            const fitted = await panelBounds(page);
            assert.ok(fitted.composer >= 400 && fitted.controlsFit);
            assert.equal(fitted.left, 0);
            await resizeViewport(page, 1920);
            await expectRightMaximum(page, leftWidth);
            await page
              .getByRole("button", { name: t("Collapse sidebar"), exact: true })
              .click();
            await handle.press("End");
            const single = await expectRightMaximum(page, 0);
            assert.equal(single.right + single.chat, 1920);
            await resizeViewport(page, 3840);
            await handle.press("End");
            const wide = await expectRightMaximum(page, 0);
            assert.equal(wide.right + wide.chat, 3840);
            if (desktop && locale === "zh-CN")
              await page.locator(".workspace").screenshot({
                path: path.join(output, `${engine}-chat-minimum.png`),
              });
            await handle.dblclick();
            await page.waitForFunction(
              () =>
                document.querySelector(".file-sidebar").getBoundingClientRect()
                  .width === 360,
            );
            await page
              .getByRole("button", { name: t("Open sidebar"), exact: true })
              .click();
            await resizeViewport(page, 1280);
            await page
              .getByRole("button", { name: t("Collapse sidebar"), exact: true })
              .click();
            await page
              .getByRole("button", {
                name: t("Collapse file sidebar"),
                exact: true,
              })
              .click();
            // Resize only the composer in a wide viewport, then the whole viewport.
            for (const [viewport, width, compact] of [
              [1280, 600, false],
              [1280, 482, false],
              [1280, 402, false],
              [1280, 401, true],
              [1280, 328, true],
              [1280, 600, false],
              [390, null, true],
              [399, null, true],
              [400, null, false],
              [411, null, false],
              [480, null, false],
              [1280, 600, false],
            ]) {
              await resizeViewport(page, viewport);
              await page.locator(".composer").evaluate((element, width) => {
                element.style.width = width ? `${width}px` : "";
              }, width);
              const permission = page.locator(".permission-summary");
              const picker = page.locator(".picker-summary");
              assert.equal(
                await permission.locator("span").isVisible(),
                !compact,
              );
              assert.equal(
                await picker.locator("span").first().isVisible(),
                !compact,
              );
              assert.equal(
                await picker.locator("span").last().isVisible(),
                !compact && viewport > 600,
              );
              assert.ok(await permission.getAttribute("title"));
              assert.match(await picker.getAttribute("title"), /GPT-6.1 Sol/);
              const bounds = await page
                .locator(".composer-bottom")
                .evaluate((element) => {
                  const surface = element
                    .closest(".composer")
                    .getBoundingClientRect();
                  const buttons = [
                    ...element.querySelectorAll("button, a[role=button]"),
                  ]
                    .map((button) => button.getBoundingClientRect())
                    .filter((r) => r.width > 0)
                    .sort((a, b) => a.left - b.left);
                  return buttons.map((r, index) => {
                    return (
                      r.left >= surface.left &&
                      r.right <= surface.right &&
                      (index === 0 || r.left >= buttons[index - 1].right)
                    );
                  });
                });
              assert.ok(
                bounds.every(Boolean),
                `controls overlap or overflow: ${engine}/${desktop}/${locale}/${viewport}/${width}`,
              );
              await permission.click();
              await page.locator(".permission-popover").waitFor();
              await page.keyboard.press("Escape");
              await picker.click();
              await page
                .locator(".model-popover .agent-model-option")
                .waitFor();
              await page.keyboard.press("Escape");
              if (desktop) {
                const screenshot = page.locator(".composer-screenshot > a");
                const hit = await screenshot.boundingBox();
                assert.equal(hit.width, 32);
                assert.equal(hit.height, 32);
                const icon = await screenshot.locator("svg").boundingBox();
                const plus = await page
                  .locator("button.attachment-add svg")
                  .boundingBox();
                assert.ok(icon.width < plus.width);
                await page.locator(".screenshot-mode").click();
                await page.locator(".screenshot-options a").waitFor();
                await page.keyboard.press("Escape");
              } else
                assert.equal(
                  await page.locator(".composer-screenshot").count(),
                  0,
                );
              if (
                locale === "zh-CN" &&
                (viewport === 411 ||
                  width === 328 ||
                  (width === 600 && viewport === 1280))
              ) {
                await page.locator("#chat-message").focus();
                await page.locator(".composer").screenshot({
                  path: path.join(
                    output,
                    `${engine}-${desktop ? "desktop" : "web"}-${viewport === 411 ? "phone-411" : compact ? "narrow" : "wide"}.png`,
                  ),
                });
              }
            }
            if (process.argv.includes("--panels-only")) {
              assert.deepEqual(errors, []);
              console.log({
                engine,
                surface: desktop ? "desktop" : "web",
                locale,
                minimumComposerWidth: 400,
                pendingDirectoryControls: true,
                dynamicPanelLimit: true,
                dragAndKeyboard: true,
                windowResizeAndRestore: true,
                composerBounds: true,
              });
              continue;
            }
            const summary = page.locator(".permission-summary");
            const fullAccess = page.locator(".permission-option").filter({
              has: page.locator("strong", { hasText: t("Full access") }),
            });
            await summary.click();
            await fullAccess.click();
            await page.locator(".bypass-confirmation").waitFor();
            assert.deepEqual(saves, []);
            await page
              .getByRole("button", { name: t("Cancel"), exact: true })
              .click();
            assert.deepEqual(saves, []);
            await fullAccess.click();
            await page
              .getByRole("button", {
                name: t("Enable full access"),
                exact: true,
              })
              .click();
            await page.waitForFunction(
              (label) =>
                document
                  .querySelector(".permission-summary")
                  .title.endsWith(label),
              t("Full access"),
            );
            assert.deepEqual(saves, ["fullAccess"]);
            assert.match(await summary.getAttribute("class"), /danger/);
            await summary.click();
            assert.equal(await fullAccess.getAttribute("aria-pressed"), "true");
            assert.equal(
              await page.locator(".permission-scope").textContent(),
              t("Full access · no sandbox or approval prompts"),
            );
            if (locale === "zh-CN")
              await page.locator(".permission-popover").screenshot({
                path: path.join(
                  output,
                  `${engine}-${desktop ? "desktop" : "web"}-full-access.png`,
                ),
              });
            await page.keyboard.press("Escape");
            await page
              .locator("#chat-message")
              .fill("Explicit full access request");
            const accepted = page.waitForResponse((response) =>
              new URL(response.url()).pathname.endsWith("/messages"),
            );
            await page.locator(".send").click();
            await (await accepted).finished();
            assert.equal(submissions.length, 1);
            assert.equal(submissions[0].permission_mode, "fullAccess");
            await page
              .getByRole("button", { name: t("Stop response"), exact: true })
              .waitFor();
            await page.waitForFunction(
              () => !document.querySelector(".attachment-add").disabled,
            );
            // Finish the accepted turn through the live subscription. Navigation
            // can interrupt unrelated workspace fetches, especially in WebKit.
            currentChat = {
              ...currentChat,
              status: "completed",
              updated_at: 3,
              turns: currentChat.turns.map((turn) => ({
                ...turn,
                status: "completed",
                finished_at: 3,
                part_end: 2,
              })),
              transcript: {
                parts: [
                  ...currentChat.transcript.parts,
                  {
                    role: "assistant",
                    kind: "text",
                    text: "Fixture completed.",
                  },
                ],
              },
            };
            await page.evaluate((snapshot) => {
              window.__composerChatSources
                .filter((source) => source.url.includes("/chats/chat/"))
                .at(-1)
                .dispatchEvent(
                  new MessageEvent("snapshot", {
                    data: JSON.stringify(snapshot),
                  }),
                );
            }, currentChat);
            await page.waitForFunction(
              () => !document.querySelector(".permission-summary").disabled,
            );
            await page
              .getByText("Fixture completed.", { exact: true })
              .waitFor();
            fullAccessAvailable = false;
            await summary.click();
            await page
              .locator(".permission-option")
              .filter({
                has: page.locator("strong", { hasText: t("Ask for approval") }),
              })
              .click();
            await page.waitForFunction(
              () =>
                !document
                  .querySelector(".permission-summary")
                  .classList.contains("danger"),
            );
            assert.deepEqual(saves, ["fullAccess", "ask"]);
            await summary.click();
            await fullAccess.waitFor();
            assert.equal(await fullAccess.isDisabled(), true);
            await page.waitForLoadState("networkidle");
            assert.deepEqual(errors, []);
            console.log({
              engine,
              surface: desktop ? "desktop" : "web",
              locale,
              responsiveLabels: true,
              menus: true,
              bounds: true,
              fullAccessSelectionAndSubmission: true,
              restrictedFullAccessDisabled: true,
            });
          } catch (error) {
            console.error({
              engine,
              desktop,
              locale,
              errors,
              permissionMode,
              saves,
              submissions,
              viewport: page.viewportSize(),
              panels: await panelBounds(page),
              stack: error.stack,
              state: await page
                .locator(".composer")
                .textContent()
                .catch(() => "no composer"),
            });
            await page.screenshot({
              path: path.join(
                output,
                `${engine}-${desktop ? "desktop" : "web"}-${locale}-failure.png`,
              ),
            });
            throw error;
          } finally {
            releaseWorkspace();
            await page.close();
          }
        }
      }
    } finally {
      await browser.close();
    }
  }
} finally {
  for (const dispose of cleanup.reverse()) await dispose();
}
