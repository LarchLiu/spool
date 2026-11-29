// The standalone production entry reuses the workspace session, prompts only
// when needed, and resumes an authorized direct link without leaving the page.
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
const { chromium, webkit } = require("playwright");
const engine = process.env.SPOOL_WIKI_BROWSER || "chromium";
assert.ok(["chromium", "webkit"].includes(engine));
const output = path.join(root, "build/artifacts/wiki-login");
const relay = `/web/${"a".repeat(52)}/`;
const cleanup = [];
const fixture = {
  project_id: "project-123",
  account_id: "account-123",
  project_name: "Spool",
  status: "published",
  updating: false,
  state: { source_sha: "baseline" },
  revision: {
    revision_id: "version-1",
    created_at: "2026-11-29T00:00:00Z",
    validation: "passed",
  },
  revisions: [],
  graph: {},
  documents: [
    {
      path: "index.md",
      title: "Project Wiki",
      content: "# Project Wiki\n\nWelcome",
    },
    {
      path: "domains/access.md",
      title: "Access",
      content: "# Access\n\n## Roles\nMembers can read this Wiki.",
    },
  ],
};
let browser;
let apiRequest;
try {
  await mkdir(output, { recursive: true });
  const server = await createTestViteServer(
    { after: (f) => cleanup.push(f) },
    {
      configFile: false,
      root: path.join(root, "web"),
      plugins: [
        react(),
        {
          name: "relay-mount",
          configureServer(server) {
            server.middlewares.use((req, _res, next) => {
              if (req.url?.includes("/api/")) {
                void apiRequest(req, _res).catch((error) => {
                  console.error(error);
                  _res.statusCode = 500;
                  _res.end();
                });
                return;
              }
              if (req.url?.startsWith(relay))
                req.url = "/" + req.url.slice(relay.length);
              next();
            });
          },
        },
      ],
      server: { host: "127.0.0.1", port: 0 },
    },
  );
  await server.listen();
  const base = server.resolvedUrls.local[0];
  browser =
    engine === "webkit"
      ? await webkit.launch({
          executablePath: process.env.WEBKIT_BIN,
          headless: true,
        })
      : await chromium.launch({ channel: "chrome", headless: true });
  for (const [width, theme, locale, prefix] of [
    [1440, "light", "en", "/"],
    [390, "dark", "zh-CN", relay],
  ]) {
    const context = await browser.newContext({
      viewport: { width, height: 850 },
      serviceWorkers: "block",
    });
    const sessionRequests = [];
    const errors = [],
      requests = [],
      logins = [];
    let expired = false,
      forbidden = false,
      failIdentity = false;
    const loginGate = Promise.withResolvers();
    try {
      await context.addInitScript(
        ({ prefix, theme, locale }) => {
          localStorage.setItem(
            (prefix === "/" ? "" : prefix) + "spool.ui-preferences.v1",
            JSON.stringify({ theme, language: locale }),
          );
        },
        { prefix, theme, locale },
      );
      // Use HTTP fixtures to test the actual browser's cookie exchange. WebKit
      // does not expose all Cookie headers on intercepted Playwright requests.
      apiRequest = async (req, res) => {
        const url = new URL(req.url, base);
        const headers = req.headers;
        const reply = (status, json) => {
          res.statusCode = status;
          res.setHeader("Content-Type", "application/json");
          res.setHeader("Cache-Control", "no-store");
          res.end(JSON.stringify(json));
        };
        sessionRequests.push({
          path: url.pathname,
          hasCookie: !!headers.cookie,
        });
        requests.push(url.pathname);
        assert.ok(
          url.pathname.startsWith(prefix + "api/"),
          "Identity, login and Wiki requests retain their server mount",
        );
        const endpoint = url.pathname.slice(prefix.length + 3);
        const username = headers.cookie?.match(
          /wiki_session=(member|other|outsider)/,
        )?.[1];
        const account = username === "other" ? "account-456" : "account-123";
        const identity = {
          user: { id: account },
          csrf: "wiki-csrf-" + account,
        };
        if (endpoint === "/login") {
          assert.equal(req.method, "POST");
          const chunks = [];
          for await (const chunk of req) chunks.push(chunk);
          const input = JSON.parse(Buffer.concat(chunks).toString());
          logins.push(input);
          if (input.password !== "correct-password")
            return reply(401, { error: "Incorrect username or password" });
          await loginGate.promise;
          expired = false;
          res.setHeader(
            "Set-Cookie",
            `wiki_session=${input.username}; Path=${prefix}; HttpOnly; SameSite=Strict`,
          );
          return reply(200, identity);
        }
        if (endpoint === "/me" && failIdentity)
          return reply(503, { error: "Workspace temporarily unavailable" });
        if (!username || expired)
          return reply(401, { error: "Sign in required" });
        if (endpoint === "/me") return reply(200, identity);
        assert.equal(req.method, "GET");
        // A foreground refresh from the old reader can overlap identity
        // verification after another tab changes accounts. The server rejects
        // that old binding until the reader is recreated for the new account.
        if (url.searchParams.get("account") !== account)
          return reply(403, {
            error: "This window belongs to another account. Open Wiki again.",
          });
        if (forbidden || username === "outsider")
          return reply(404, { error: "Project plugin is unavailable" });
        if (endpoint === "/project-plugins/project-123/wiki/agents")
          return reply(200, {
            can_ask: true,
            agents: [
              {
                backend: "codex",
                enabled: true,
                installed: true,
                catalog: {
                  defaultModel: "fixture",
                  models: [{ model: "fixture" }],
                },
              },
            ],
          });
        if (endpoint === "/project-plugins/project-123/wiki/permissions")
          return reply(200, { modes: [] });
        const conversation = endpoint.match(
          /^\/project-plugins\/project-123\/wiki\/conversations\/(wiki-chat-(?:123|456))$/,
        )?.[1];
        if (conversation)
          return reply(200, {
            id: conversation,
            project_id: "project-123",
            backend: "codex",
            status: "ready",
            title: conversation,
            turns: [
              {
                id: "turn-123",
                status: "completed",
                part_start: 0,
                input_end: 1,
                part_end: 2,
                started_at: 1,
              },
            ],
            transcript: {
              parts: [
                {
                  role: "user",
                  kind: "text",
                  text: "/wiki ask Notification question",
                },
                {
                  role: "assistant",
                  kind: "text",
                  text: `Answer for ${conversation}`,
                },
              ],
            },
          });
        assert.equal(endpoint, "/project-plugins/project-123/wiki");
        return reply(200, { ...fixture, account_id: account });
      };
      const page = await context.newPage();
      page.setDefaultTimeout(15_000);
      page.on("pageerror", (error) => errors.push(String(error)));
      const directLink = new URL(prefix + "wiki.html", base);
      directLink.search = new URLSearchParams({
        project: "project-123",
        doc: "domains/access.md",
        server: "Development",
        ...(width > 720 ? { account: "link-owner" } : {}),
      });
      directLink.hash = "roles";
      const signIn = page.locator(".wiki-access-content").getByRole("button", {
        name: locale === "en" ? "Sign in" : "登录",
        exact: true,
      });
      const dialog = page.getByRole("dialog");
      const submit = dialog.getByRole("button", {
        name: locale === "en" ? "Sign in" : "登录",
        exact: true,
      });
      const username = dialog.getByRole("textbox", {
        name: locale === "en" ? "Username" : "用户名",
        exact: true,
      });
      const password = dialog.locator('input[name="password"]');
      const accessArticle = page
        .locator(".wiki-article h1")
        .filter({ hasText: "Access" });

      await page.goto(directLink.href);
      await signIn.waitFor();
      assert.equal(
        requests.filter((p) => p.includes("project-plugins")).length,
        0,
        "Anonymous links do not fetch private documents",
      );
      assert.equal(await dialog.count(), 0, "Login opens on request");
      await page.screenshot({
        path: path.join(output, `signed-out-${width}-${theme}.png`),
      });
      await signIn.click();
      await dialog.waitFor();
      assert.equal(
        await username.evaluate((input) => input === document.activeElement),
        true,
      );
      await page.keyboard.press("Escape");
      await dialog.waitFor({ state: "detached" });
      assert.equal(
        await signIn.evaluate((button) => button === document.activeElement),
        true,
        "Dismissing the modal returns focus to its trigger",
      );
      await signIn.click();
      await username.fill("member");
      await password.fill("wrong-password");
      await submit.click();
      await dialog
        .getByRole("alert")
        .filter({ hasText: "Incorrect username or password" })
        .waitFor();
      assert.equal(await username.inputValue(), "member");
      // Returning from another tab while still signed out preserves the form.
      await Promise.all([
        page.waitForResponse((response) =>
          new URL(response.url()).pathname.endsWith("/api/me"),
        ),
        page.evaluate(() => window.dispatchEvent(new Event("focus"))),
      ]);
      assert.equal(await password.inputValue(), "wrong-password");
      await page.screenshot({
        path: path.join(output, `login-${width}-${theme}.png`),
      });
      if (width < 720) {
        await page.setViewportSize({ width: 320, height: 620 });
        assert.equal(
          await page.evaluate(
            () => document.documentElement.scrollWidth > innerWidth,
          ),
          false,
        );
        const bounds = await dialog.boundingBox(),
          button = await submit.boundingBox();
        assert.ok(
          button.x >= bounds.x &&
            button.x + button.width <= bounds.x + bounds.width,
          "Narrow form stays inside the dialog",
        );
        await page.setViewportSize({ width, height: 850 });
      }
      await password.fill("correct-password");
      await password.press("Enter");
      await dialog
        .getByRole("button", {
          name: locale === "en" ? "Signing in…" : "正在登录…",
          exact: true,
        })
        .waitFor();
      assert.equal(await username.isDisabled(), true);
      loginGate.resolve();
      await accessArticle.waitFor();
      assert.equal(await dialog.count(), 0);
      assert.equal(new URL(page.url()).pathname, directLink.pathname);
      assert.equal(
        new URL(page.url()).searchParams.get("doc"),
        "domains/access.md",
      );
      assert.equal(new URL(page.url()).hash, "#roles");
      assert.equal(logins.length, 2);
      await page.reload();
      await accessArticle.waitFor();
      assert.equal(
        logins.length,
        2,
        "Existing Spool login survives opening/reloading the Wiki link",
      );
      assert.equal(await signIn.count(), 0);
      const existingSession = await context.newPage();
      await existingSession.goto(directLink.href);
      await existingSession
        .locator(".wiki-article h1")
        .filter({ hasText: "Access" })
        .waitFor();
      assert.equal(
        await existingSession
          .locator(".wiki-access, .wiki-login-dialog")
          .count(),
        0,
        "Opening a new Wiki tab reuses the existing workspace session",
      );
      assert.equal(logins.length, 2);
      await existingSession.close();

      await page
        .locator(".wiki-toolbar")
        .getByRole("button", {
          name: locale === "en" ? "Ask Wiki" : "询问 Wiki",
          exact: true,
        })
        .click();
      const question = page.locator(".wiki-question-window[open] textarea");
      await question.fill("A draft kept across identity checks");
      failIdentity = true;
      await Promise.all([
        page.waitForResponse(
          (response) =>
            new URL(response.url()).pathname.endsWith("/api/me") &&
            response.status() === 503,
        ),
        page.evaluate(() => window.dispatchEvent(new Event("focus"))),
      ]);
      await page.waitForFunction(
        () =>
          document.querySelector(".wiki-question-window[open] textarea")
            ?.value === "A draft kept across identity checks",
      );
      failIdentity = false;
      await Promise.all([
        page.waitForResponse(
          (response) =>
            new URL(response.url()).pathname.endsWith("/api/me") &&
            response.ok(),
        ),
        page.evaluate(() => window.dispatchEvent(new Event("focus"))),
      ]);
      assert.equal(
        await question.inputValue(),
        "A draft kept across identity checks",
      );

      const notification = new URL(directLink);
      notification.searchParams.set("account", "account-123");
      notification.searchParams.set("conversation", "wiki-chat-123");
      const notified = await context.newPage();
      await notified.goto(notification.href);
      const notifiedQuestion = notified.locator(".wiki-question-window[open]");
      await notifiedQuestion.getByText("Answer for wiki-chat-123").waitFor();
      await notifiedQuestion
        .locator("textarea")
        .fill("First conversation draft");
      const openNotification = (id) =>
        notified.evaluate(
          (id) =>
            new Promise((resolve) => {
              const channel = new MessageChannel();
              channel.port1.onmessage = (event) => {
                channel.port1.close();
                resolve(event.data?.handled === true);
              };
              navigator.serviceWorker.dispatchEvent(
                new MessageEvent("message", {
                  ports: [channel.port2],
                  data: {
                    type: "OPEN_WIKI_CONVERSATION",
                    id,
                    project: "project-123",
                    account: "account-123",
                  },
                }),
              );
            }),
          id,
        );
      assert.equal(await openNotification("wiki-chat-456"), true);
      await notifiedQuestion.getByText("Answer for wiki-chat-456").waitFor();
      assert.equal(await openNotification("wiki-chat-123"), true);
      await notifiedQuestion.getByText("Answer for wiki-chat-123").waitFor();
      assert.equal(
        await notifiedQuestion.locator("textarea").inputValue(),
        "First conversation draft",
      );
      await notified.close();

      expired = true;
      await page
        .getByRole("button", {
          name: locale === "en" ? "Refresh" : "刷新",
          exact: true,
        })
        .click();
      await signIn.waitFor();
      assert.equal(
        await page
          .locator(".wiki-article, .wiki-document-list, .wiki-question-window")
          .count(),
        0,
        "Session expiry removes private reader state",
      );
      assert.equal(await page.title(), "Wiki · Spool");
      // A workspace login in another tab is adopted on return, without a second login.
      expired = false;
      await page.evaluate(() => window.dispatchEvent(new Event("focus")));
      await accessArticle.waitFor();
      assert.equal(logins.length, 2);
      await context.addCookies([
        {
          name: "wiki_session",
          value: "other",
          domain: new URL(base).hostname,
          path: prefix,
          httpOnly: true,
        },
      ]);
      await Promise.all([
        page.waitForResponse((response) =>
          response.url().includes("account=account-456"),
        ),
        page.evaluate(() => window.dispatchEvent(new Event("focus"))),
      ]);
      await accessArticle.waitFor();
      assert.equal(
        await page.evaluate(() =>
          Object.keys(sessionStorage).some((key) =>
            key.includes(":account-456:"),
          ),
        ),
        true,
        "Account changes remount the reader under the new identity",
      );

      forbidden = true;
      await page
        .getByRole("button", {
          name: locale === "en" ? "Refresh" : "刷新",
          exact: true,
        })
        .click();
      await page
        .getByRole("alert")
        .filter({ hasText: "Project plugin is unavailable" })
        .waitFor();
      assert.equal(
        await signIn.count(),
        0,
        "A signed-in user without project access is denied instead of asked to log in again",
      );
      assert.equal(await page.locator(".wiki-article").count(), 0);
      forbidden = false;
      failIdentity = true;
      await page.reload();
      await page
        .getByRole("alert")
        .filter({ hasText: "Workspace temporarily unavailable" })
        .waitFor();
      failIdentity = false;
      await page
        .getByRole("button", {
          name: locale === "en" ? "Retry" : "重试",
          exact: true,
        })
        .click();
      await accessArticle.waitFor();
      assert.deepEqual(errors, []);
      console.log(
        `Wiki login ${engine}: ${width}px ${theme}, ${prefix === "/" ? "direct" : "relay"} passed`,
      );
    } catch (error) {
      console.error(error.stack || error);
      console.error({ sessionRequests });
      const page = context.pages().at(-1);
      if (page)
        await page.screenshot({
          path: path.join(output, `failure-${engine}.png`),
        });
      throw error;
    } finally {
      loginGate.resolve();
      await context.close();
    }
  }
  // Native windows keep the host's original account boundary and reader flow.
  const context = await browser.newContext({ serviceWorkers: "block" });
  try {
    let wikiRequests = 0;
    await context.addInitScript(() => {
      window.spoolDesktop = true;
    });
    await context.route("**/api/**", (route) => {
      assert.equal(
        new URL(route.request().url()).searchParams.get("account"),
        "account-123",
      );
      wikiRequests++;
      return route.fulfill({
        status: 403,
        json: {
          error: "This window belongs to another account. Open Wiki again.",
        },
      });
    });
    const page = await context.newPage();
    await page.goto(base + "wiki.html?project=project-123&account=account-123");
    await page
      .getByRole("alert")
      .filter({ hasText: /another account|其他账号|別のアカウント/ })
      .waitFor();
    assert.equal(wikiRequests, 1);
    assert.equal(
      await page.locator(".wiki-access, .wiki-login-dialog").count(),
      0,
      "Desktop has no separate Web login flow",
    );
    console.log("Wiki login: desktop account binding passed");
  } finally {
    await context.close();
  }
} finally {
  if (browser) await browser.close();
  for (const close of cleanup.reverse()) await close();
}
