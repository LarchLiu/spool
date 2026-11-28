// Production chat links route into the real right sidebar, using isolated API/site fixtures.
// Run: sh tools/run.sh message-web-links bun --install=fallback web/test/message-web-links-smoke.mjs
import assert from "node:assert/strict";
import { mkdir, writeFile } from "node:fs/promises";
import { createRequire } from "node:module";
import path from "node:path";
import { fileURLToPath } from "node:url";
import react from "@vitejs/plugin-react";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import {
  createTestViteServer,
  mockDesktopNavigation,
} from "./vite-fixture.mjs";

requireRunTemp();
const root = fileURLToPath(new URL("../../", import.meta.url));
const { chromium, webkit } = createRequire(
  path.join(
    process.env.SPOOL_NODE_MODULES || path.join(root, "web/node_modules"),
    "__message_links__.cjs",
  ),
)("playwright");
const output = path.join(root, "build/artifacts/message-web-links");
const cleanup = [],
  reports = [];
let siteRequests = 0;
const server = await createTestViteServer(
  { after: (fn) => cleanup.push(fn) },
  {
    configFile: false,
    root: path.join(root, "web"),
    plugins: [
      react(),
      mockDesktopNavigation(),
      {
        name: "message-web-site",
        configureServer(vite) {
          vite.middlewares.use((req, res, next) => {
            if (!req.url.startsWith("/__message-site")) return next();
            siteRequests++;
            res.setHeader("Content-Type", "text/html");
            res.end(
              '<!doctype html><h1>Message website</h1><button onclick="this.textContent=String(Number(this.textContent)+1)">0</button>',
            );
          });
        },
      },
    ],
    server: { host: "127.0.0.1", port: 0 },
  },
);
try {
  await mkdir(output, { recursive: true });
  await server.listen();
  const origin = `http://127.0.0.1:${server.httpServer.address().port}`;
  const userURL = `${origin}/__message-site/user?a=a%26b#details`;
  const assistantURL = `${origin}/__message-site/assistant`;
  const chat = {
    id: "chat",
    title: "Message link routing",
    project_id: "project",
    user_id: "owner",
    backend: "codex",
    status: "completed",
    updated_at: 1,
    turns: [
      {
        id: "turn",
        status: "completed",
        part_start: 0,
        input_end: 1,
        part_end: 2,
      },
    ],
    transcript: {
      parts: [
        { role: "user", kind: "text", text: `User link: ${userURL}` },
        {
          role: "assistant",
          kind: "text",
          text: `[Assistant website](${assistantURL}) [Source](README.md:12) [Email](mailto:team@example.com)`,
        },
      ],
    },
  };
  for (const [engine, driver, launch] of [
    ["chromium", chromium, { channel: "chrome" }],
    ["webkit", webkit, { executablePath: process.env.WEBKIT_BIN }],
  ]) {
    const browser = await driver.launch({ ...launch, headless: true });
    try {
      for (const [surface, width] of [
        ["web", 1280],
        ["desktop", 1280],
        ["pwa-mobile", 390],
      ]) {
        const context = await browser.newContext({
          viewport: { width, height: 900 },
          serviceWorkers: "block",
        });
        const page = await context.newPage();
        const errors = [],
          popups = [];
        page.on("pageerror", (error) => errors.push(String(error)));
        context.on("page", (popup) => popups.push(popup));
        page.setDefaultTimeout(15000);
        await page.addInitScript((desktop) => {
          if (window !== window.top) return;
          localStorage.setItem(
            "spool.ui-preferences.v1",
            JSON.stringify({ language: "en", theme: "light" }),
          );
          localStorage.setItem(
            "spool.panel-layout.v1",
            JSON.stringify({ leftOpen: false, rightOpen: false }),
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
        }, surface === "desktop");
        await page.route("**/api/**", (route) => {
          const endpoint = new URL(route.request().url()).pathname;
          let value = [];
          if (endpoint === "/api/me")
            value = {
              user: { id: "owner", nickname: "Owner" },
              csrf: "fixture",
            };
          else if (endpoint === "/api/version") value = { version: "fixture" };
          else if (endpoint === "/api/profiles")
            value = {
              revision: 1,
              people: [{ id: "owner", nickname: "Owner" }],
            };
          else if (endpoint === "/api/navigation")
            value = {
              projects: [{ id: "project", name: "Project" }],
              chats: [chat],
            };
          else if (endpoint === "/api/agents")
            value = [
              {
                backend: "codex",
                enabled: true,
                installed: true,
                catalog: { models: [] },
              },
            ];
          else if (endpoint === "/api/permissions")
            value = {
              backend: "codex",
              default: "ask",
              modes: [{ id: "ask", available: true }],
            };
          else if (endpoint.endsWith("/events"))
            return route.fulfill({
              contentType: "text/event-stream",
              body: `event: snapshot\ndata: ${JSON.stringify(chat)}\n\n`,
            });
          else if (endpoint.endsWith("/workspace"))
            value = { path: "/repo", kind: "main", available: true };
          else if (endpoint.endsWith("/files"))
            value = { path: ".", entries: [] };
          else if (endpoint.endsWith("/file"))
            value = {
              path: "README.md",
              name: "README.md",
              kind: "text",
              media_type: "text/markdown",
              content: `# Source preview\n\n[Preview website](${assistantURL})`,
              size: 30,
            };
          else if (endpoint === "/api/chats/chat") value = chat;
          return route.fulfill({ json: value });
        });
        try {
          const before = siteRequests;
          await page.goto(`${origin}/?chat=chat`);
          const userLink = page
            .locator(".user-bubble")
            .getByRole("link", { name: userURL, exact: true });
          const assistantLink = page
            .locator(".assistant-text")
            .getByRole("link", { name: "Assistant website", exact: true });
          const close = () =>
            page
              .getByRole("button", {
                name: "Collapse file sidebar",
                exact: true,
              })
              .click();
          const address = page.getByRole("textbox", {
            name: "Web address",
            exact: true,
          });
          await userLink.waitFor();
          await assistantLink.waitFor();
          assert.equal(
            siteRequests,
            before,
            "rendering a message must not preload its URL",
          );
          assert.equal(await page.locator(".web-panel-frame").count(), 0);
          const chatLocation = page.url();
          await userLink.click();
          let frame = page.frameLocator(".web-panel-frame");
          await frame
            .getByRole("heading", { name: "Message website" })
            .waitFor();
          assert.equal(await address.inputValue(), userURL);
          assert.equal(page.url(), chatLocation);
          assert.equal(
            popups.length,
            0,
            "a normal click must not open a browser tab",
          );
          if (width <= 900)
            assert.match(
              await page.locator(".file-sidebar").getAttribute("class"),
              /open/,
            );
          else
            assert.doesNotMatch(
              await page.locator(".app").getAttribute("class"),
              /right-collapsed/,
            );
          await frame.getByRole("button", { name: "0", exact: true }).click();
          await close();
          // Keyboard activation also reopens the panel and navigates again.
          await userLink.focus();
          await userLink.press("Enter");
          frame = page.frameLocator(".web-panel-frame");
          await frame.getByRole("button", { name: "0", exact: true }).waitFor();
          assert.equal(await address.inputValue(), userURL);
          await close();
          await assistantLink.click();
          await page.waitForFunction(
            (url) =>
              document.querySelector(".web-panel-address input").value === url,
            assistantURL,
          );
          assert.equal(
            await page.locator(".web-panel-frame").getAttribute("src"),
            assistantURL,
          );
          await close();
          await page
            .locator(".history .local-file-link", { hasText: "Source" })
            .click();
          await page
            .getByRole("button", { name: "Preview", exact: true })
            .click();
          await page
            .getByRole("heading", { name: "Source preview", exact: true })
            .waitFor();
          assert.equal(
            await page.locator(".web-panel").isVisible(),
            false,
            "local links still open Project preview",
          );
          // A nested file context must retain the same Web navigation action.
          await page
            .getByRole("link", { name: "Preview website", exact: true })
            .click();
          await address.waitFor();
          assert.equal(await address.inputValue(), assistantURL);
          await page
            .locator(".file-sidebar")
            .screenshot({
              path: path.join(output, `${engine}-${surface}.png`),
            });
          const external = page.getByRole("link", {
            name: "Open in Browser",
            exact: true,
          });
          const popupPromise = context.waitForEvent("page");
          await external.click();
          const popup = await popupPromise;
          await popup
            .getByRole("heading", { name: "Message website" })
            .waitFor();
          await popup.close();
          assert.equal(
            popups.length,
            1,
            "explicit external action still opens a browser tab",
          );
          await close();
          // Modifiers keep the browser's explicit new-tab behavior.
          const modifiedPopup = context.waitForEvent("page");
          await assistantLink.click({ modifiers: ["Shift"] });
          const modified = await modifiedPopup;
          await modified
            .getByRole("heading", { name: "Message website" })
            .waitFor();
          await modified.close();
          assert.equal(await page.locator(".web-panel").isVisible(), false);
          assert.equal(
            await page
              .getByRole("link", { name: "Email", exact: true })
              .getAttribute("href"),
            "mailto:team@example.com",
          );
          assert.deepEqual(errors, []);
          reports.push({
            engine,
            surface,
            userAndAssistant: true,
            keyboardAndRepeat: true,
            filePreview: true,
            externalAction: true,
          });
        } catch (error) {
          console.error({ engine, surface, errors, stack: error.stack });
          await page.screenshot({
            path: path.join(output, `${engine}-${surface}-failure.png`),
          });
          throw error;
        } finally {
          await context.close();
        }
      }
    } finally {
      await browser.close();
    }
  }
  await writeFile(
    path.join(output, "report.json"),
    JSON.stringify(reports, null, 2) + "\n",
  );
  console.log(
    `Verified chat-to-Web routing in ${reports.length} Chrome/WebKit desktop and mobile scenes.`,
  );
} finally {
  for (const dispose of cleanup.reverse()) await dispose();
}
