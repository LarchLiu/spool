// Exercise the production reader and its floating question window with the
// scoped host protocol, using an isolated browser and no real provider data.
import assert from "node:assert/strict";
import { mkdir } from "node:fs/promises";
import { createRequire } from "node:module";
import path from "node:path";
import { fileURLToPath } from "node:url";
import react from "@vitejs/plugin-react";
import { createTestViteServer } from "./vite-fixture.mjs";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
requireRunTemp();
const root = path.resolve(
  path.dirname(fileURLToPath(import.meta.url)),
  "../..",
);
const require = createRequire(
  path.join(
    process.env.SPOOL_NODE_MODULES || path.join(root, "web/node_modules"),
    "__wiki__.cjs",
  ),
);
const { chromium, webkit } = require("playwright"),
  cleanup = [];
const engine = process.env.SPOOL_WIKI_BROWSER || "chromium";
assert.ok(["chromium", "webkit"].includes(engine));
const output = path.join(root, "build/artifacts/wiki-questions");
const fixture = {
  project_id: "project-123",
  account_id: "account-123",
  project_name: "Spool",
  status: "published",
  updating: false,
  revision: {
    revision_id: "version-1",
    created_at: "2026-11-29T00:00:00Z",
    validation: "passed",
  },
  state: { source_sha: "baseline" },
  documents: [
    {
      path: "index.md",
      title: "Project Wiki",
      content: "# Project Wiki\n\n## Start\nWelcome",
    },
    {
      path: "domains/access.md",
      title: "Access",
      content: "# Access\n\n## Roles\nMembers",
    },
  ],
  revisions: [
    { revision_id: "version-1", created_at: "2026-11-29T00:00:00Z", validation: "passed" },
    { revision_id: "version-0", created_at: "2026-11-28T00:00:00Z", validation: "passed" },
  ],
  graph: {},
};
function historyPage(chat, start, end = chat.turns.length, before = "") {
  const base = chat.turns[start]?.part_start || 0;
  return {
    ...chat,
    turns: chat.turns.slice(start, end).map(turn => ({
      ...turn,
      part_start: turn.part_start - base,
      input_end: turn.input_end - base,
      part_end: turn.part_end - base,
    })),
    transcript: { parts: chat.transcript.parts.slice(base, chat.turns[end - 1]?.part_end || 0) },
    history: { before, has_more: !!before },
  };
}
let browser;
try {
  await mkdir(output, { recursive: true });
  const server = await createTestViteServer(
    { after: (f) => cleanup.push(f) },
    {
      configFile: false,
      root: path.join(root, "web"),
      plugins: [react()],
      server: { host: "127.0.0.1", port: 0 },
    },
  );
  await server.listen();
  browser = engine === "webkit"
    ? await webkit.launch({ executablePath: process.env.WEBKIT_BIN, headless: true })
    : await chromium.launch({ channel: "chrome", headless: true });
  for (const [width, theme, locale] of [
    [1440, "light", "en"],
    [390, "dark", "zh-CN"],
  ]) {
    const context = await browser.newContext({
      viewport: { width, height: 950 },
      serviceWorkers: "block",
    });
    let chat = null,
      archive = null,
      created = 0,
      complete = false,
      rejectSend = false,
      revoked = false,
      missingLatest = false;
    const writes = [],
      historyCursors = [],
      errors = [];
    try {
      await context.addInitScript(
        ({ theme, locale, desktop }) => {
          localStorage.setItem(
            "spool.ui-preferences.v1",
            JSON.stringify({ theme, language: locale }),
          );
          if (desktop) {
            window.spoolDesktop = true;
            window.mygo = { platform: "darwin" };
          }
        },
        { theme, locale, desktop: width === 1440 },
      );
      await context.route("**/api/**", async (route) => {
        const req = route.request(),
          url = new URL(req.url());
        if (url.pathname === `/api/chats/${chat?.id}/attachments`) {
          const attachment = chat.turns.flatMap(turn => turn.attachments || []).find(file => file.id === url.searchParams.get("id"));
          assert.ok(attachment, "Sent cards use their own conversation's attachment identity");
          return route.fulfill({ contentType: attachment.media_type, body: attachment.media_type.startsWith("image/")
            ? Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+ip1sAAAAASUVORK5CYII=", "base64") : "Members may read the Wiki" });
        }
        if (url.pathname === "/api/me")
          return route.fulfill({
            json: { user: { id: "account-123" }, csrf: "wiki-csrf" },
          });
        if (!url.pathname.startsWith("/api/project-plugins/")) {
          errors.push("Unexpected request: " + url.pathname);
          return route.fulfill({status: 404, json: {error: "Unexpected test request"}});
        }
        assert.equal(url.searchParams.get("account"), "account-123");
        if (revoked)
          return route.fulfill({
            status: 403,
            json: { error: "Project access revoked" },
          });
        const suffix = url.pathname.replace(
          "/api/project-plugins/project-123/wiki",
          "",
        );
        if (suffix === "") {
          const version = url.searchParams.get("revision") || "version-1";
          if (missingLatest && version === "version-1")
            return route.fulfill({ status: 404, json: { code: "wiki_revision_unavailable", error: "Wiki version is unavailable" } });
          if (version === "version-0") await new Promise(resolve => setTimeout(resolve, 400));
          return route.fulfill({ json: { ...fixture, revision: fixture.revisions.find(item => item.revision_id === version) } });
        }
        if (suffix === `/conversations/${chat?.id}/history`) {
          const before = url.searchParams.get("before");
          historyCursors.push(before);
          if (before === "after-archive-1") {
            if (historyCursors.length === 1) {
              await new Promise(resolve => setTimeout(resolve, 400));
              return route.fulfill({ status: 503, json: { error: "Native session history is unavailable" } });
            }
            return route.fulfill({ json: historyPage(archive, 1, 2, "after-archive-0") });
          }
          assert.equal(before, "after-archive-0");
          return route.fulfill({ json: historyPage(archive, 0, 1) });
        }
        if (suffix === "/permissions")
          return route.fulfill({
            json: {
              backend: "codex",
              default: "ask",
              current: "ask",
              modes: [
                { id: "ask", available: true },
                { id: "fullAccess", available: true },
              ],
            },
          });
        if (suffix === "/agents")
          return route.fulfill({
            json: {
              can_ask: true,
              agents: [
                {
                  backend: "codex",
                  enabled: true,
                  installed: true,
                  catalog: {
                    models: [
                      { model: "fixture-model", displayName: "Fixture model" },
                    ],
                  },
                },
              ],
            },
          });
        if (suffix === "/source")
          return route.fulfill({
            json: {
              path: "src/access.go",
              name: "access.go",
              kind: "text",
              content: "package access\n// Roles",
              media_type: "text/plain",
              truncated: false,
            },
          });
        if (req.method() === "POST") {
          assert.equal(req.headers()["x-csrf-token"], "wiki-csrf");
          let body;
          if (
            req.headers()["content-type"]?.startsWith("multipart/form-data")
          ) {
            const form = await new Request(req.url(), {
              method: "POST",
              headers: req.headers(),
              body: req.postDataBuffer(),
            }).formData();
            body = Object.fromEntries(
              [...form.entries()].filter(([key]) => key !== "files"),
            );
            body.question = body.message;
            body.files = await Promise.all(
              form
                .getAll("files")
                .map(async (file) => ({
                  name: file.name,
                  media_type: file.type,
                  size: file.size,
                  text: await file.text(),
                })),
            );
            body.document = url.searchParams.get("document");
            body.revision = url.searchParams.get("revision");
          } else body = req.postDataJSON();
          writes.push({ suffix, body });
          if (suffix === "/conversations") {
            created++;
            complete = false;
            chat = {
              id: "conversation-" + created,
              project_id: "project-123",
              user_id: "account-123",
              backend: "codex",
              status: "ready",
              transcript: { parts: [] },
              turns: [],
            };
          } else if (suffix.endsWith("/messages")) {
            if (rejectSend)
              return route.fulfill({
                status: 503,
                json: { error: "Agent is temporarily unavailable" },
              });
            complete = false;
            const start = chat.transcript.parts.length;
            chat.transcript.parts.push(
              {
                role: "user",
                kind: "text",
                text:
                  "/wiki ask " +
                  body.question +
                  "\n\n<app-context>\nWiki reader context: {}\n</app-context>",
              },
              { role: "tool", kind: "tool_result", text: "Hidden tool process" },
              {
                role: "assistant",
                kind: "text",
                text: "## Answer\n\n**Role rules**\n\n| Role | Access |\n| --- | --- |\n| Member | Read |\n\n[Access](domains/access.md#roles) [ref: src/access.go:2]\n\n```go\npackage access\n```",
              },
            );
            chat.status = "running";
            chat.turns.push({
              id: "turn-" + chat.turns.length,
              status: "running",
              part_start: start,
              input_end: start + 1,
              part_end: chat.transcript.parts.length,
              attachments: body.files.map((file, index) => ({ id: `file-${chat.turns.length}-${index}`, name: file.name, media_type: file.media_type, size: file.size })),
              started_at: 1,
            });
          } else if (suffix.endsWith("/stop")) {
            assert.equal(body.turn_id, chat.turns.at(-1).id);
            complete = true;
            chat.status = "completed";
            chat.turns.at(-1).status = "stopped";
            chat.turns.at(-1).error = "Stopped execution";
          } else throw new Error("Unexpected mutation " + suffix);
        } else if (complete && chat?.status === "running") {
          chat.status = "completed";
          chat.turns.at(-1).status = "completed";
        }
        return route.fulfill({ json: archive && chat ? { ...chat, history: { before: "after-archive-1", has_more: true } } : chat });
      });
      const page = await context.newPage();
      page.on("pageerror", (error) => errors.push(String(error)));
      page.on("console", (message) => {
        if (message.type() === "error" && !message.text().startsWith("Failed to load resource")) errors.push(message.text());
      });
      page.setDefaultTimeout(15_000);
      await page.goto(
        server.resolvedUrls.local[0] +
          "wiki.html?project=project-123&account=account-123&server=Development",
      );
      await page.locator(".wiki-article h1").waitFor();
      await page.locator(".wiki-ask-button").click();
      const popup = page.locator(".wiki-question-window");
      await popup.waitFor({ state: "visible" });
      const focusWithoutHighlight = async (control, keyboard = true) => {
        const focus = await control.evaluate(element => {
          const outlines = [];
          for (let node = element; node; node = node.parentElement) {
            const style = getComputedStyle(node);
            if (style.outlineStyle !== "none" && parseFloat(style.outlineWidth) > 0)
              outlines.push({ target: node.className, outline: style.outline });
            if (node.matches(".wiki-question-window")) break;
          }
          return { target: element.className, active: document.activeElement?.className,
            focused: element === document.activeElement, focusVisible: element.matches(":focus-visible"),
            outlines };
        });
        assert.ok(focus.focused && (!keyboard || focus.focusVisible) && focus.outlines.length === 0,
          `Wiki question controls retain focus without highlighting themselves or their containers: ${JSON.stringify(focus)}`);
      };
      const frame = control => control.evaluate(element => {
        const style = getComputedStyle(element);
        return { border: style.border, shadow: style.boxShadow, background: style.backgroundColor };
      });
      assert.equal(
        await popup
          .getByText(
            "Saved in project chats. Closing this window does not stop the answer.",
            { exact: true },
          )
          .count(),
        0,
      );
      assert.equal(
        created,
        0,
        "Opening the window does not create a chat or start inference",
      );
      await popup.locator(".picker-summary").waitFor({ state: "visible" });
      await page.waitForFunction(
        () => !document.querySelector(".picker-summary").disabled,
      );
      if (width === 1440) {
        const saved = await popup.boundingBox();
        const drag = async (control, dx, dy = 0) => {
          const box = await control.boundingBox();
          await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
          await page.mouse.down();
          await page.mouse.move(box.x + box.width / 2 + dx, box.y + box.height / 2 + dy);
          await page.mouse.up();
        };
        for (const [pageWidth, windowWidth, labels] of [
          [399, 375, false], [400, 376, true], [411, 387, true],
          [480, 300, true], [600, 300, true], [601, 431, false],
          [601, 432, true], [1200, 431, false], [1200, 432, true], [1200, 600, true],
        ]) {
          await page.setViewportSize({ width: pageWidth, height: 950 });
          await page.waitForFunction(() => document.querySelector(".wiki-question-window").getBoundingClientRect().right <= innerWidth - 12);
          let box = await popup.boundingBox();
          await drag(popup.locator(".direct-message-drag"), 12 - box.x);
          box = await popup.boundingBox();
          await drag(popup.locator('[data-edge="e"]'), windowWidth - box.width);
          assert.equal(Math.round((await popup.boundingBox()).width), windowWidth);
          for (const selector of [".permission-summary > span", ".picker-summary > span"]) {
            // At the 300px minimum, flex shrink can exhaust a label's width even
            // when the page breakpoint permits it. Match Android's GONE/VISIBLE
            // policy, then verify readable labels when the window has room.
            assert.equal(await popup.locator(selector).evaluate(element => getComputedStyle(element).display !== "none"), labels, `Web labels at page/window ${pageWidth}/${windowWidth}`);
            if (labels && windowWidth >= 376) assert.ok(await popup.locator(selector).isVisible());
          }
          assert.equal(await popup.locator("textarea").evaluate(element => getComputedStyle(element).fontSize), pageWidth <= 600 ? "16px" : "14px");
          if (pageWidth === 400 || pageWidth === 1200 && windowWidth === 600)
            await page.screenshot({ path: path.join(output, `questions-empty-${pageWidth}-${theme}-${engine}.png`) });
        }
        await page.setViewportSize({ width, height: 950 });
        let box = await popup.boundingBox();
        await drag(popup.locator('[data-edge="e"]'), saved.width - box.width);
        box = await popup.boundingBox();
        await drag(popup.locator(".direct-message-drag"), saved.x - box.x, saved.y - box.y);
      }
      // Safari's default Tab navigation skips buttons; Option-Tab includes all controls.
      const tab = engine === "webkit" ? "Alt+Tab" : "Tab";
      const checkControlsWithoutHighlight = async (container = popup, activateKeyboard = true) => {
        // Custom-select menus already use arrow-key focus; Tab dismisses them.
        if (activateKeyboard) await page.keyboard.press(tab);
        const controls = container.locator("button, input, textarea, select, summary, a[href], [tabindex]");
        for (const control of await controls.all()) {
          if (!await control.isVisible() || !await control.isEnabled()) continue;
          await control.focus();
          await focusWithoutHighlight(control);
        }
      };
      await checkControlsWithoutHighlight();
      const original = await popup.boundingBox(),
        move = popup.locator(".direct-message-drag");
      const close = popup.locator("header button").last();
      await close.focus();
      const idleTitle = await frame(move);
      await page.keyboard.press(`Shift+${tab}`);
      await focusWithoutHighlight(popup.locator("header > button").first());
      await page.keyboard.press(`Shift+${tab}`);
      await focusWithoutHighlight(move);
      assert.deepEqual(await frame(move), idleTitle, "Focusing the title does not add a border, shadow or background highlight");
      await page.screenshot({ path: path.join(output, `questions-title-focus-${width}-${theme}.png`) });
      await move.press("ArrowLeft");
      assert.equal((await popup.boundingBox()).x, Math.max(12, original.x - 10));
      await move.press("ArrowUp");
      assert.equal((await popup.boundingBox()).y, original.y - 10);
      const handle = await move.boundingBox();
      await page.mouse.move(handle.x + 30, handle.y + 10);
      await page.mouse.down();
      await page.mouse.move(handle.x + 10, handle.y - 20);
      await page.mouse.up();
      assert.equal(
        (await popup.boundingBox()).y,
        original.y - 40,
        "Pointer drag moves the actual question window",
      );
      const resize = popup.locator('[data-edge="n"]');
      const before = await popup.boundingBox();
      await popup.locator('[data-edge="e"]').focus();
      await page.keyboard.press(`Shift+${tab}`);
      await focusWithoutHighlight(resize);
      await resize.press("ArrowUp");
      assert.equal((await popup.boundingBox()).height, before.height + 10);
      const corner = await popup.locator('[data-edge="nw"]').boundingBox();
      await page.mouse.move(corner.x + 9, corner.y + 9);
      await page.mouse.down();
      await page.mouse.move(corner.x - 1, corner.y - 1);
      await page.mouse.up();
      assert.ok((await popup.boundingBox()).height > before.height + 10, "Corner drag increases the floating window height");
      const question = popup.locator("textarea"),
        send = popup.locator('button[type="submit"]');
      await popup.locator(".wiki-question-log").focus();
      const composer = popup.locator(".wiki-question-composer");
      const idleComposer = await frame(composer), idleInput = await frame(question);
      await page.keyboard.press(tab);
      await focusWithoutHighlight(question);
      assert.deepEqual(await frame(composer), idleComposer, "Focusing the input does not highlight the composer frame");
      assert.deepEqual(await frame(question), idleInput, "Focusing the input does not add a border or shadow");
      await page.screenshot({ path: path.join(output, `questions-input-focus-${width}-${theme}.png`) });
      await page.keyboard.press(tab);
      await focusWithoutHighlight(popup.locator("button.attachment-add"));
      await question.click();
      await focusWithoutHighlight(question, false);
      const model = popup.locator(".picker-summary");
      await question.fill("Enable the send button");
      await send.focus();
      await page.keyboard.press(`Shift+${tab}`);
      await focusWithoutHighlight(model);
      await question.clear();
      await model.press("Enter");
      await page.keyboard.press(tab);
      const modelOption = popup.getByRole("button", { name: "Fixture model", exact: true });
      await focusWithoutHighlight(modelOption);
      await checkControlsWithoutHighlight(popup.locator(".model-popover"));
      await modelOption.press("Enter");
      await popup.locator(".picker-summary").click();
      await popup.locator(".permission-summary").press("Enter");
      await checkControlsWithoutHighlight(popup.locator(".permission-picker"));
      await popup.locator(".permission-option.danger").click();
      await popup.locator(".bypass-confirmation").waitFor();
      await checkControlsWithoutHighlight(popup.locator(".permission-picker"));
      await popup.locator(".permission-summary").click();
      await popup
        .locator("input[type=file]")
        .setInputFiles([{
          name: "requirements.md",
          mimeType: "text/markdown",
          buffer: Buffer.from("Members may read the Wiki"),
        }, {
          name: "acceptance.md", mimeType: "text/markdown", buffer: Buffer.from("Show the sent attachments"),
        }]);
      await popup.locator(".attachment-card").first().waitFor();
      await checkControlsWithoutHighlight(popup.locator(".composer-attachments"));
      assert.equal(await popup.locator(".file-excerpt").first().textContent(), "Members may read the Wiki", "The shared attachment preview reads the selected file bytes");
      if (width === 1440) {
        await popup.locator(".composer-screenshot > a").evaluate(link => link.addEventListener("click", event => {
          // Stand in for native OnWillNavigate; React still receives the click
          // and starts its token-bound receiver before this queued result.
          event.preventDefault();
          const token = new URL(link.href).searchParams.get("token");
          setTimeout(() => window.dispatchEvent(new CustomEvent("spool:screenshot", { detail: {
            token, files: [{ name: "Screenshot.png", type: "image/png", modified: 1,
              data: "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+ip1sAAAAASUVORK5CYII=" }],
          } })), 50);
        }));
        await popup.locator(".composer-screenshot > a").click();
        await popup.locator(".image-card").waitFor();
        assert.equal(await question.evaluate(element => element === document.activeElement), true, "Screenshot returns focus to the Wiki draft");
      } else assert.equal(await popup.locator(".composer-screenshot").count(), 0);
      await question.fill("Explain **permissions**");
      await send.click();
      await popup.locator(".wiki-question-message.assistant table").waitFor();
      const sentFiles = popup.locator(".wiki-question-message.user .attachment-cards").first();
      assert.equal(await sentFiles.locator(".attachment-card").count(), width === 1440 ? 3 : 2);
      assert.deepEqual(await sentFiles.locator(".attachment-name").allTextContents(), ["requirements.md", "acceptance.md"]);
      const geometry = await sentFiles.evaluate(element => {
        const box = element.getBoundingClientRect();
        return [...element.querySelectorAll(".attachment-card")].every(card => {
          const rect = card.getBoundingClientRect();
          return rect.left >= box.left && rect.right <= box.right + 1;
        });
      });
      assert.ok(geometry, "Sent cards wrap within the floating log at narrow widths");
      assert.equal(await popup.locator(".composer-attachments").count(), 0, "Accepted files leave the draft and remain on the sent message");
      assert.equal(await popup.getByText("Hidden tool process", { exact: true }).count(), 0);
      assert.equal(await popup.locator(".chat-status-grid-beat > span").count(), 9);
      assert.equal(await popup.locator(".chat-status-grid-beat > span").first().evaluate(element => getComputedStyle(element).animationName), "chat-status-grid-beat");
      if (width === 1440) {
        const image = sentFiles.locator("img");
        await image.waitFor();
        await page.waitForFunction(() => document.querySelector(".wiki-question-message.user img")?.naturalWidth > 0);
        await sentFiles.locator(".image-card button").click();
        await page.locator(".image-preview img").waitFor();
        await checkControlsWithoutHighlight(popup.locator(".image-preview"));
        await page.locator(".image-preview .icon").last().click();
      }
      await checkControlsWithoutHighlight();
      await page.screenshot({ path: path.join(output, `questions-running-${width}-${theme}.png`) });
      assert.equal(created, 1);
      assert.equal(writes.at(-1).body.document, "index.md");
      assert.equal(writes.at(-1).body.revision, "version-1");
      assert.equal(writes.at(-1).body.model, "fixture-model");
      assert.equal(writes.at(-1).body.files[0].name, "requirements.md");
      assert.equal(writes.at(-1).body.files.length, width === 1440 ? 3 : 2);
      // WebKit's routing protocol omits file bytes from postDataBuffer. Its
      // live preview above checks the File; Chromium and Go cover wire bytes.
      if (engine === "chromium") assert.equal(
        writes.at(-1).body.files[0].text,
        "Members may read the Wiki",
      );
      assert.equal(writes.at(-1).body.permission_mode, "ask");
      assert.equal(
        await popup.locator(".wiki-question-message.user p").textContent(),
        "Explain **permissions**",
      );
      assert.equal(
        await popup
          .locator(".wiki-question-message.assistant strong")
          .textContent(),
        "Role rules",
      );
      assert.equal(
        await popup.locator(".wiki-question-message.assistant pre").count(),
        1,
      );
      chat.turns[0].pending_approval = {
        id: "focus-approval", title: "Review Wiki scope", kind: "input",
        fields: [
          { name: "note", label: "Review note", type: "string" },
          { name: "confirmed", label: "Scope confirmed", type: "boolean" },
          { name: "scope", label: "Review scope", type: "string", options: [
            { value: "project", label: "Project" }, { value: "document", label: "Document" },
          ] },
        ],
        feedback: true,
      };
      const approval = popup.locator(".approval-card");
      await approval.waitFor();
      await checkControlsWithoutHighlight(approval);
      await approval.locator(".custom-select-trigger").press("ArrowDown");
      await checkControlsWithoutHighlight(popup.locator(".custom-select-menu"), false);
      await page.keyboard.press("Escape");
      delete chat.turns[0].pending_approval;
      await approval.waitFor({ state: "detached" });
      const currentBounds = await popup.boundingBox();
      await popup.locator("header button").last().click();
      await popup.waitFor({ state: "hidden" });
      assert.equal(
        writes.filter((x) => x.suffix.endsWith("/stop")).length,
        0,
        "Closing does not stop the task",
      );
      if (width === 1440) {
        await page.evaluate((id) => {
          window.spoolNotificationTarget = { url: `/?chat=${id}`, user: "account-123" };
          window.dispatchEvent(new Event("spool:notification-changed"));
        }, chat.id);
      } else await page.locator(".wiki-ask-button").click();
      await popup.waitFor({ state: "visible" });
      if (width === 1440) {
        await question.fill("Keep this draft when the same notification reopens");
        await popup.locator("header button").last().click();
        await popup.waitFor({ state: "hidden" });
        await page.evaluate((id) => {
          window.spoolNotificationTarget = { url: `/?chat=${id}`, user: "account-123" };
          window.dispatchEvent(new Event("spool:notification-changed"));
        }, chat.id);
        await popup.waitFor({ state: "visible" });
        assert.equal(await question.inputValue(), "Keep this draft when the same notification reopens");
        await question.clear();
      }
      assert.deepEqual(
        await popup.boundingBox(),
        currentBounds,
        "Reopening keeps its geometry",
      );
      complete = true;
      await popup.locator(".chat-status-grid-beat").waitFor({ state: "detached" });
      await send.waitFor({ state: "visible" });
      const failedTurn = chat.turns[0];
      Object.assign(failedTurn, { status: "failed", error: "Wiki agent failure", finished_at: 2 });
      chat.status = "failed";
      const dismissLabel = locale === "en" ? "Dismiss" : "关闭";
      const turnFailure = popup.getByRole("alert").filter({ hasText: "Wiki agent failure" });
      await turnFailure.waitFor();
      await checkControlsWithoutHighlight(turnFailure);
      await turnFailure.getByRole("button", { name: dismissLabel, exact: true }).click();
      await Promise.all([
        page.waitForResponse(response => response.request().method() === "GET" && new URL(response.url()).pathname.endsWith(`/conversations/${chat.id}`)),
        turnFailure.waitFor({ state: "detached" }),
      ]);
      assert.equal(await turnFailure.count(), 0, "Dismissed turn errors stay hidden through polling snapshots");
      failedTurn.finished_at = 3;
      await turnFailure.waitFor();
      await turnFailure.getByRole("button", { name: dismissLabel, exact: true }).click();
      failedTurn.error = "Previous turn failure";
      const previousFailure = popup.getByRole("alert").filter({ hasText: "Previous turn failure" });
      await previousFailure.waitFor();
      await popup.getByRole("link", { name: "Access", exact: true }).click();
      await page
        .locator(".wiki-article h1")
        .filter({ hasText: "Access" })
        .waitFor();
      assert.equal(
        await popup.isVisible(),
        true,
        "Citations navigate without losing the conversation",
      );
      await popup.locator(".wiki-evidence").click();
      await page.locator(".wiki-source-dialog").waitFor();
      await page.keyboard.press("Escape");
      await popup
        .locator(".wiki-question-context .custom-select-trigger")
        .press("ArrowDown");
      await focusWithoutHighlight(popup.getByRole("option").first());
      await checkControlsWithoutHighlight(popup.locator(".custom-select-menu"), false);
      await popup
        .getByRole("option", {
          name: locale === "en" ? "Entire Wiki" : "整个 Wiki",
          exact: true,
        })
        .click();
      await question.fill("Which clients?");
      await popup.locator("input[type=file]").setInputFiles({
        name: "revision-draft.md",
        mimeType: "text/markdown",
        buffer: Buffer.from("Keep this attachment across the revision change"),
      });
      await popup.locator(".composer-attachments .attachment-card").waitFor();
      await page.locator(".wiki-mode button").last().click();
      await page.locator(".wiki-revision").last().locator("button").press("Enter");
      await page.locator(".wiki-center [role=status]").waitFor();
      assert.ok(await popup.isVisible(), "Switching revisions does not close the popup while loading");
      assert.equal(await send.isEnabled(), false, "Cannot send against an unresolved snapshot");
      await popup.locator('.wiki-question-context [title="version-0"]').waitFor();
      assert.equal(await question.inputValue(), "Which clients?");
      assert.equal(await popup.locator(".composer-attachments .attachment-name").textContent(), "revision-draft.md");
      assert.deepEqual(await popup.boundingBox(), currentBounds, "Revision changes preserve floating geometry");
      await question.press("Enter");
      await page.waitForFunction(
        () =>
          document.querySelectorAll(".wiki-question-message.user").length === 2,
      );
      assert.equal(created, 1, "Follow-up uses the same conversation");
      await previousFailure.waitFor();
      assert.equal(await popup.locator(".wiki-question-log").evaluate(log => log.textContent.indexOf("Previous turn failure") < log.textContent.indexOf("Which clients?")), true, "A historical turn's failure stays beside that turn's messages");
      assert.equal(await sentFiles.locator(".attachment-card").count(), width === 1440 ? 3 : 2, "Follow-ups keep earlier attachments on their original message without duplication");
      assert.equal(writes.at(-1).body.document, "");
      assert.equal(writes.at(-1).body.revision, "version-0");
      assert.equal(writes.at(-1).body.files[0].name, "revision-draft.md");
      await popup
        .locator('button[type="button"]')
        .filter({ has: page.locator("svg.lucide-square") })
        .click();
      await send.waitFor({ state: "visible" });
      assert.ok(writes.at(-1).suffix.endsWith("/stop"));
      assert.equal(await popup.locator(".chat-status-grid-beat").count(), 0, "Stopping removes the shared loading animation");
      assert.equal(await popup.getByRole("alert").filter({ hasText: "Stopped execution" }).count(), 0, "Stopped turns suppress their error like the main chat");
      await question.fill("Keep this draft through an unavailable revision");
      missingLatest = true;
      await page.locator(".wiki-center .wiki-notice button").press("Enter");
      await page.locator(".wiki-center [role=alert]").waitFor();
      assert.ok(await popup.isVisible());
      assert.equal(await question.inputValue(), "Keep this draft through an unavailable revision");
      assert.equal(await send.isEnabled(), false);
      missingLatest = false;
      await page.locator(".wiki-center [role=alert] button").press("Enter");
      await popup.locator('.wiki-question-context [title="version-1"]').waitFor();
      assert.equal(await question.inputValue(), "Keep this draft through an unavailable revision");
      // Reopen with a fresh page so previously visible turns cannot mask a broken cursor.
      archive = {
        ...chat,
        transcript: { parts: [
          { role: "user", kind: "text", text: "Oldest question" },
          { role: "assistant", kind: "text", text: "Oldest answer" },
          { role: "user", kind: "text", text: "Earlier question" },
          { role: "assistant", kind: "text", text: "Earlier answer" },
        ] },
        turns: [0, 1].map(i => ({
          id: `archive-${i}`, status: "completed", part_start: i * 2,
          input_end: i * 2 + 1, part_end: i * 2 + 2, started_at: i,
        })),
      };
      const wikiURL = new URL(page.url());
      wikiURL.searchParams.set("conversation", chat.id);
      await page.goto(wikiURL.href);
      await popup.waitFor();
      const earlier = popup.getByText("Earlier question", { exact: true }),
        oldest = popup.getByText("Oldest question", { exact: true }),
        older = popup.getByRole("button", { name: locale === "en" ? "Load older messages" : "加载更早的消息", exact: true });
      await older.waitFor();
      assert.equal(await earlier.count(), 0, "Initial view is only the newest page");
      await older.click();
      await popup.getByRole("button", { name: locale === "en" ? "Loading earlier messages…" : "正在加载更早的消息…", exact: true }).waitFor();
      await popup.getByRole("button", { name: locale === "en" ? "Retry loading earlier messages" : "重试加载更早的消息", exact: true }).click();
      await earlier.waitFor();
      assert.equal(await oldest.count(), 0, "First page preserves the next older cursor");
      await page.waitForResponse(response => response.request().method() === "GET" && new URL(response.url()).pathname.endsWith(`/conversations/${chat.id}`));
      assert.equal(await earlier.count(), 1, "Latest-window polling does not lose or duplicate loaded messages");
      await older.press("Enter");
      await oldest.waitFor();
      await older.waitFor({ state: "detached" });
      await focusWithoutHighlight(popup.locator(".wiki-question-log"));
      assert.deepEqual(historyCursors, ["after-archive-1", "after-archive-1", "after-archive-0"]);
      await page.waitForResponse(response => response.request().method() === "GET" && new URL(response.url()).pathname.endsWith(`/conversations/${chat.id}`));
      assert.equal(await older.count(), 0, "A new tail cannot restore an exhausted cursor");
      assert.equal(await oldest.count(), 1);
      rejectSend = true;
      await question.fill("Keep this draft on failure");
      await send.click();
      await popup
        .getByRole("alert")
        .filter({ hasText: "Agent is temporarily unavailable" })
        .waitFor();
      assert.equal(await question.inputValue(), "Keep this draft on failure");
      const requestFailure = popup.getByRole("alert").filter({ hasText: "Agent is temporarily unavailable" });
      await checkControlsWithoutHighlight(requestFailure);
      await requestFailure.getByRole("button", { name: dismissLabel, exact: true }).click();
      await requestFailure.waitFor({ state: "detached" });
      assert.equal(await question.inputValue(), "Keep this draft on failure", "Dismissing a request failure preserves the draft");
      await send.click();
      await requestFailure.waitFor();
      rejectSend = false;
      await page.screenshot({
        path: path.join(output, `questions-${width}-${theme}.png`),
      });
      assert.equal(
        await page.evaluate(
          () => document.documentElement.scrollWidth > innerWidth,
        ),
        false,
      );
      await popup.locator("header button").first().click();
      assert.equal(await popup.locator(".wiki-question-message").count(), 0);
      assert.equal(await popup.locator(".picker-summary").isEnabled(), true);
      revoked = true;
      await page.evaluate(() => window.dispatchEvent(new Event("focus")));
      await page
        .locator(".wiki-question-window")
        .waitFor({ state: "detached" });
      assert.deepEqual(errors, []);
    } catch (error) {
      const page = context.pages().at(-1);
      if (page)
        await page.screenshot({ path: path.join(output, "failure.png"), timeout: 2000 }).catch(() => {});
      console.error({ url: page?.url(), errors: errors.slice(0,10) });
      throw error;
    } finally {
      await context.close();
    }
  }
  console.log(
    `Wiki questions (${engine}): desktop/mobile floating drag, resize, close/reopen, Markdown, scoped multi-turn requests, citations, stop, failure draft and revoked access passed.`,
  );
} finally {
  if (browser) await browser.close();
  for (const close of cleanup.reverse()) await close();
}
