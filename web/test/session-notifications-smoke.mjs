// Production App notification routing and read state in browsers and desktop pages.
// Run through tools/run.sh; SPOOL_NODE_MODULES may locate shared Playwright.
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
    "__session_notifications__.cjs",
  ),
)("playwright");
const output = path.join(root, "build/artifacts/session-notifications");
const mount = "/web/" + "a".repeat(52) + "/";
const cleanup = [],
  reports = [];
const server = await createTestViteServer(
  { after: (fn) => cleanup.push(fn) },
  {
    configFile: false,
    root: path.join(root, "web"),
    plugins: [
      react(),
      mockDesktopNavigation(),
      {
        name: "session-notification-server-mount",
        transform(_source, id) {
          // 测试没有原生录音宿主，避免独立的状态轮询导致浏览器离开工作区。
          if (id.endsWith("/src/desktop-meetings.ts"))
            return `
              const snapshot = { supported: false };
              export function useDesktopMeeting() { return { snapshot, reload() {} }; }
              export async function controlDesktopMeeting() { return snapshot; }
            `;
        },
        configureServer(server) {
          server.middlewares.use((req, _res, next) => {
            if (req.url.startsWith(mount))
              req.url = "/" + req.url.slice(mount.length);
            next();
          });
        },
      },
    ],
    server: { host: "127.0.0.1", port: 0, hmr: false },
  },
);
const user = "user-12345678";
const now = new Date(2026, 10, 26, 12, 34);
const ageMinutes = [0, 120, 4_320, 86_400, 1, 1_051_200];
const chats = [
  "current",
  "completed",
  "failed",
  "approval",
  "running",
  "hidden-completed",
].map((name, index) => ({
  id: "chat-" + name + "-12345678",
  title: name,
  project_id: "project",
  user_id: user,
  backend: "codex",
  status: name === "running" ? "running" : "idle",
  updated_at: now.getTime() - ageMinutes[index] * 60_000,
  can_control: true,
  turns: [],
  transcript: { parts: [] },
}));
const projects = [
  {
    id: "project",
    name: "Project with a long name to check status icon spacing",
  },
  { id: "empty", name: "Empty project" },
];
let browser;
try {
  await mkdir(output, { recursive: true });
  await server.listen(0);
  const origin = `http://127.0.0.1:${server.httpServer.address().port}`;
  for (const [engine, type, launch] of [
    ["chromium", chromium, { channel: "chrome" }],
    ["webkit", webkit, { executablePath: process.env.WEBKIT_BIN }],
  ]) {
    browser = await type.launch({ ...launch, headless: true });
    try {
      for (const mode of ["web", "local", "remote"]) {
        const context = await browser.newContext({
          viewport: { width: 1280, height: 900 },
          serviceWorkers: "block",
        });
        try {
          const page = await context.newPage();
          await page.clock.install({ time: now });
          page.setDefaultTimeout(10000);
          const errors = [];
          page.on("pageerror", (error) => errors.push(String(error)));
          await page.addInitScript(
            ({ mode, user, chat }) => {
              const base =
                location.pathname.match(/^\/web\/[a-z2-7]{52}\//)?.[0] || "";
              localStorage.setItem(
                base + "spool.ui-preferences.v1",
                JSON.stringify({ language: "en", theme: "light" }),
              );
              // Control OS focus/visibility at the boundary, including cached native pages.
              window.fixtureFocused = true;
              window.fixtureVisible = true;
              document.hasFocus = () => window.fixtureFocused;
              Object.defineProperty(document, "visibilityState", {
                get: () => (window.fixtureVisible ? "visible" : "hidden"),
              });
              if (mode !== "web") {
                window.spoolDesktop = true;
                window.spoolDesktopViewAck = true;
                window.mygo = {
                  platform: "darwin",
                  locale: "en",
                  on: () => () => {},
                };
                window.spoolServers = {
                  entries: [
                    {
                      id: "local",
                      name: "Home",
                      local: true,
                      status: "connected",
                    },
                    {
                      id: "remote-1234",
                      name: "Remote",
                      local: false,
                      status: "connected",
                    },
                  ],
                  selected: mode === "local" ? "local" : "remote-1234",
                };
                if (mode === "local") window.spoolViewedChat = chat;
              }
              const BrowserEventSource = window.EventSource;
              window.EventSource = function (url) {
                const snapshot = window.fixtureWatchdogSnapshot;
                if (!snapshot || !String(url).includes(`/chats/${snapshot.id}/events`)) return new BrowserEventSource(url);
                const source = new EventTarget();
                source.close = () => {};
                queueMicrotask(() => source.dispatchEvent(new MessageEvent("snapshot", { data: JSON.stringify(snapshot) })));
                return source;
              };
              window.fixtureSockets = [];
              window.fixtureSent = [];
              window.fixtureDesktopViews = [];
              window.spoolTestDesktopView = (target) => {
                const view = new URL(target, location.href);
                if (window.fixtureDropNextDesktopView) {
                  window.fixtureDropNextDesktopView = false;
                  return;
                }
                window.fixtureDesktopViews.push(view.searchParams.get("chat"));
                window.dispatchEvent(new CustomEvent("spool:server-navigation-ack", { detail: target }));
                if (mode === "local") {
                  window.spoolViewedChat = view.searchParams.get("chat") || "";
                  window.dispatchEvent(new Event("spool:session-view-changed"));
                }
              };
              window.WebSocket = class extends EventTarget {
                readyState = 0;
                constructor() {
                  super();
                  window.fixtureSockets.push(this);
                }
                send(value) {
                  window.fixtureSent.push(JSON.parse(value));
                }
                close() {
                  this.readyState = 3;
                }
              };
              window.fixtureNotify = (
                chat,
                kind,
                owner = user,
                native = mode === "local",
              ) => {
                const note = { id: crypto.randomUUID(), chat, kind, user: owner };
                if (native) {
                  window.spoolSessionNotifications = [note];
                  window.dispatchEvent(
                    new Event("spool:session-notification-changed"),
                  );
                } else {
                  window.fixtureSocket.onmessage({
                    data: JSON.stringify({
                      type: "session_notification",
                      data: note,
                    }),
                  });
                }
              };
            },
            { mode, user, chat: chats[0].id },
          );
          let fallback;
          await page.route("**/api/**", async (route) => {
            const url = new URL(route.request().url());
            const endpoint = url.pathname.replace(
              /^\/web\/[a-z2-7]{52}/,
              "",
            );
            const json = (value) =>
              route.fulfill({
                contentType: "application/json",
                body: JSON.stringify(value),
              });
            if (endpoint === "/api/me")
              return json({
                user: { id: user, nickname: "Owner" },
                csrf: "fixture",
              });
            if (endpoint === "/api/version")
              return json({ version: "fixture" });
            if (endpoint === "/api/profiles")
              return json({
                revision: 1,
                people: [{ id: user, nickname: "Owner" }],
              });
            if (endpoint === "/api/navigation")
              return json({
                projects,
                chats,
                sidebar: { revision: 1, pinned: [chats[0].id] },
              });
            if (endpoint === "/api/tasks/summary") return json({});
            if (endpoint === "/api/agents")
              return json([
                {
                  backend: "codex",
                  enabled: true,
                  installed: true,
                  catalog: { models: [] },
                },
              ]);
            if (endpoint === "/api/permissions")
              return json({
                backend: "codex",
                default: "ask",
                modes: [{ id: "ask", available: true }],
              });
            const chat = chats.find((chat) =>
              endpoint.startsWith("/api/chats/" + chat.id),
            );
            if (fallback && endpoint === "/api/chats/" + chats[0].id) {
              const { snapshot, stall } = fallback;
              fallback.requests++;
              if (fallback.requests === 1) {
                stall.arrived.resolve();
                await stall.release.promise;
              }
              return json(snapshot);
            }
            if (chat && endpoint.endsWith("/events"))
              return route.fulfill({
                contentType: "text/event-stream",
                body: `event: snapshot\ndata: ${JSON.stringify(chat)}\n\n`,
              });
            if (chat && endpoint === "/api/chats/" + chat.id) return json(chat);
            if (endpoint.endsWith("/workspace"))
              return json({ path: "/work", kind: "main", available: true });
            if (endpoint.endsWith("/files"))
              return json({ path: ".", entries: [], truncated: false });
            return json([]);
          });
          await page.goto(
            origin + (mode === "remote" ? mount : "/") + "?chat=" + chats[0].id,
          );
          await page.locator(".composer textarea").waitFor();
          await page.waitForFunction(() =>
            window.fixtureSockets.some(
              (socket) => typeof socket.onopen === "function",
            ),
          );
          await page.evaluate(() => {
            window.fixtureSocket = window.fixtureSockets.find(
              (socket) => typeof socket.onopen === "function",
            );
            window.fixtureSocket.readyState = 1;
            window.fixtureSocket.onopen();
            window.fixtureSocket.onmessage({
              data: JSON.stringify({ type: "ready", data: true }),
            });
          });
          const row = (title) =>
            page.locator(".recents .nav-chat").filter({
              has: page.locator(".nav-chat-title", {
                hasText: new RegExp(`^${title}$`),
              }),
            });
          const expectAge = async (title, label) => {
            const time = row(title).locator(".nav-chat-time");
            await page.waitForFunction(
              ({ title, label }) =>
                [...document.querySelectorAll(".recents .nav-chat")].some(
                  (row) =>
                    row.querySelector(".nav-chat-title")?.textContent ===
                      title &&
                    row.querySelector(".nav-chat-time")?.textContent === label,
                ),
              { title, label },
            );
            return time;
          };
          await page.mouse.move(1100, 850);
          const currentAge = await expectAge("current", "now");
          await expectAge("completed", "2h");
          await expectAge("failed", "3d");
          await expectAge("approval", "2mo");
          assert.equal(
            await row("running").locator(".nav-chat-time").count(),
            0,
          );
          for (const section of ["pinned", "projects", "recents"]) {
            const time = page
              .locator(`.${section} .nav-chat`)
              .filter({
                has: page.locator(".nav-chat-title", { hasText: /^current$/ }),
              })
              .locator(".nav-chat-time");
            assert.equal(await time.textContent(), "now");
            assert.ok(await time.isVisible());
          }
          const timeBounds = await currentAge.boundingBox();
          const titleBounds = await row("current")
            .locator(".nav-chat-title")
            .boundingBox();
          const rowBounds = await row("current").boundingBox();
          assert.ok(
            titleBounds.x + titleBounds.width <= timeBounds.x &&
              timeBounds.x + timeBounds.width <= rowBounds.x + rowBounds.width,
          );
          await page.screenshot({
            path: path.join(output, `${engine}-${mode}-ages.png`),
          });
          await row("current").hover();
          assert.equal(
            await currentAge.isVisible(),
            false,
            "Hover hides the age to make room for row actions",
          );
          assert.ok(
            await row("current")
              .getByRole("button", { name: "Unpin chat", exact: true })
              .isVisible(),
          );
          assert.deepEqual(await row("current").boundingBox(), rowBounds);
          await page.mouse.move(1100, 850);
          assert.ok(await currentAge.isVisible());
          const expectStatus = async (title, kind) => {
            await page.waitForFunction(
              ({ title, kind }) => {
                const row = [
                  ...document.querySelectorAll(".recents .nav-chat"),
                ].find(
                  (row) =>
                    row.querySelector(".nav-chat-title")?.textContent === title,
                );
                return (
                  !!row &&
                  (row
                    .querySelector(".session-notification-icon")
                    ?.getAttribute("data-status") || "") === kind
                );
              },
              { title, kind },
            );
            if (kind)
              assert.equal(
                await row(title).locator(".nav-chat-time").count(),
                0,
                "Unread states replace the age",
              );
          };
          const notify = (
            chat,
            kind,
            owner = user,
            native = mode === "local",
          ) =>
            page.evaluate(
              ({ chat, kind, owner, native }) =>
                window.fixtureNotify(chat, kind, owner, native),
              { chat, kind, owner, native },
            );
          const project = page.locator(".project-group").filter({
            has: page.locator(
              '.project-toggle[aria-controls="project-chats-project"]',
            ),
          });
          const toggleProject = project.locator(".project-toggle");
          const summary = project.locator(".project-chat-status");
          const expectProjectStatuses = async (kinds, running = true) => {
            await page.waitForFunction(
              ({ kinds, running }) => {
                const row = document
                  .querySelector(
                    '.project-toggle[aria-controls="project-chats-project"]',
                  )
                  .closest(".project-row");
                const statuses = [
                  ...row.querySelectorAll(".session-notification-icon"),
                ].map((icon) => icon.dataset.status);
                return (
                  JSON.stringify(statuses) === JSON.stringify(kinds) &&
                  !!row.querySelector('[role="status"]') === running
                );
              },
              { kinds, running },
            );
          };
          assert.equal(
            await toggleProject.getAttribute("aria-expanded"),
            "true",
          );
          assert.equal(
            await summary.count(),
            0,
            "Expanded projects leave status icons on their conversation rows",
          );
          await toggleProject.click();
          await expectProjectStatuses([]);
          await page.mouse.move(1100, 850);
          assert.ok(await summary.isVisible());
          const expectSummaryAtRight = async () => {
            const bounds = await summary.boundingBox();
            const rowBounds = await project
              .locator(".project-row")
              .boundingBox();
            assert.ok(
              Math.abs(
                rowBounds.x + rowBounds.width - bounds.x - bounds.width - 9,
              ) < 1,
              "Collapsed project status aligns with the conversation rows' right edge",
            );
            return rowBounds;
          };
          await expectSummaryAtRight();
          assert.equal(await project.locator(".project-chats").count(), 0);
          assert.equal(
            await page
              .locator('.project-toggle[aria-controls="project-chats-empty"]')
              .locator("..")
              .locator(".project-chat-status")
              .count(),
            0,
          );
          const view = await page.evaluate(() =>
            window.fixtureSent.find((value) => value.type === "hello"),
          );
          assert.equal(
            view.focused,
            mode !== "local",
            "remote pages report the viewed session through their own socket",
          );
          assert.equal(view.chat, chats[0].id);
          assert.equal(!!view.explicit_read, mode === "remote");
          for (const chat of chats.slice(1, 4)) {
            await notify(chat.id, chat.title);
            await expectStatus(chat.title, chat.title);
          }
          await notify(chats[5].id, "completed");
          await expectProjectStatuses(["approval", "failed", "completed"]);
          assert.equal(
            await summary.getByRole("img").count(),
            3,
            "Repeated notification kinds only appear once, including off-page conversations",
          );
          const iconBounds = await summary.boundingBox();
          const toggleBounds = await toggleProject.boundingBox();
          assert.ok(toggleBounds.x + toggleBounds.width <= iconBounds.x + 1);
          const projectBounds = await expectSummaryAtRight();
          const loading = summary.locator('[role="status"]');
          const loadingAnimation = await loading.evaluateHandle((element) => ({
            animation: element.getAnimations()[0],
            time: element.getAnimations()[0].currentTime,
          }));
          await project.locator(".project-row").hover();
          assert.equal(
            await summary.evaluate(
              (element) => getComputedStyle(element).opacity,
            ),
            "0",
            "Hover hides project statuses",
          );
          assert.ok(await project.locator(".project-new").isVisible());
          assert.deepEqual(
            await project.locator(".project-row").boundingBox(),
            projectBounds,
          );
          await page.mouse.move(1100, 850);
          assert.equal(
            await summary.evaluate(
              (element) => getComputedStyle(element).opacity,
            ),
            "1",
            "Statuses return after hover",
          );
          assert.ok(
            await loading.evaluate((element, previous) => {
              const animation = element.getAnimations()[0];
              return (
                animation === previous.animation &&
                animation.playState === "running" &&
                animation.currentTime >= previous.time
              );
            }, loadingAnimation),
            "Hover preserves the running animation and its progress",
          );
          await loadingAnimation.dispose();
          await toggleProject.click();
          assert.equal(
            await summary.count(),
            0,
            "Expanding a project removes its summary",
          );
          assert.equal(
            await project.getByRole("status", { name: "Working" }).count(),
            1,
          );
          await toggleProject.click();
          await expectProjectStatuses(["approval", "failed", "completed"]);
          // The server suppresses events that finish while the remote
          // conversation is being viewed, before the frame reaches Desktop.
          if (mode !== "remote") await notify(chats[0].id, "completed");
          await expectStatus("current", "");
          await notify(chats[3].id, "failed", "another-user-12345678");
          // Local sockets cannot overwrite native state; remote pages ignore local native events.
          if (mode !== "web")
            await notify(chats[3].id, "failed", user, mode !== "local");
          await page.evaluate(
            () =>
              new Promise((resolve) =>
                requestAnimationFrame(() => requestAnimationFrame(resolve)),
              ),
          );
          await expectStatus("approval", "approval");
          if (mode === "remote")
            await page.screenshot({
              path: path.join(output, engine + "-remote.png"),
            });
          await row("completed").locator(".nav-chat-open").click();
          await expectStatus("completed", "");
          await expectAge("completed", "2h");
          assert.equal(
            await summary.count(),
            0,
            "Selecting a conversation reveals the project without duplicate summary icons",
          );
          await toggleProject.click();
          await expectProjectStatuses(["approval", "failed", "completed"]);
          await page
            .locator(".recents")
            .getByRole("button", { name: "Show more", exact: true })
            .click();
          await expectStatus("hidden-completed", "completed");
          await row("hidden-completed").locator(".nav-chat-open").click();
          await expectStatus("hidden-completed", "");
          await expectAge("hidden-completed", "2y");
          await toggleProject.click();
          await expectProjectStatuses(["approval", "failed"]);
          await row("completed").locator(".nav-chat-open").click();
          await page.waitForFunction(
            (id) =>
              window.fixtureSent.some(
                (value) => value.type === "view" && value.chat === id,
              ),
            chats[1].id,
          );
          if (mode === "local") {
            await page.evaluate(() => {
              window.spoolViewedChat = "";
              window.dispatchEvent(new Event("spool:session-view-changed"));
            });
          } else {
            await page.evaluate(() => {
              window.fixtureFocused = false;
              window.dispatchEvent(new Event("blur"));
            });
            assert.equal(
              await page.evaluate(() => window.fixtureSent.at(-1).focused),
              false,
            );
          }
          await notify(chats[1].id, "failed");
          await expectStatus("completed", "failed");
          if (mode === "local") {
            await page.evaluate((chat) => {
              window.spoolViewedChat = chat;
              window.dispatchEvent(new Event("spool:session-view-changed"));
            }, chats[1].id);
          } else {
            await page.evaluate(() => {
              window.fixtureFocused = true;
              window.dispatchEvent(new Event("focus"));
            });
          }
          if (mode === "remote") {
            await expectStatus("completed", "failed");
            const sent = await page.evaluate(() => window.fixtureSent.length);
            await row("completed").locator(".nav-chat-open").click();
            await page.waitForFunction(
              ({ id, sent }) => window.fixtureSent.slice(sent).some(
                (value) => value.type === "view" && value.read_chat === id && typeof value.read_event === "string",
              ),
              { id: chats[1].id, sent },
            );
          }
          await expectStatus("completed", "");
          if (mode !== "local") {
            await page.evaluate(() => {
              window.fixtureVisible = false;
              document.dispatchEvent(new Event("visibilitychange"));
            });
            await notify(chats[1].id, "approval");
            await expectStatus("completed", "approval");
            await page.evaluate(() => {
              window.fixtureVisible = true;
              document.dispatchEvent(new Event("visibilitychange"));
            });
            if (mode === "remote") {
              await expectStatus("completed", "approval");
              await row("completed").locator(".nav-chat-open").click();
            }
            await expectStatus("completed", "");
          }
          if (mode === "remote") {
            await page.evaluate(() => {
              window.fixtureFocused = false;
              window.dispatchEvent(new Event("blur"));
            });
            await page.evaluate(() => {
              window.fixtureFocused = true;
              window.dispatchEvent(new Event("spool:server-selected"));
            });
            // A parked WebView can dispatch queued frames only after the
            // desktop has focused it again. Neither ordering loses the badge.
            await notify(chats[1].id, "completed");
            await expectStatus("completed", "completed");
            await row("completed").locator(".nav-chat-open").click();
            await expectStatus("completed", "");
          }
          await expectStatus("failed", "failed");
          await expectStatus("approval", "approval");
          await toggleProject.click();
          await expectProjectStatuses(["approval", "failed"]);
          await page.evaluate(
            ({ projects, chats }) => {
              window.fixtureSocket.onmessage({
                data: JSON.stringify({
                  type: "navigation",
                  data: {
                    projects,
                    chats: chats.map((chat) =>
                      chat.status === "running"
                        ? { ...chat, status: "completed" }
                        : chat,
                    ),
                  },
                }),
              });
            },
            { projects, chats },
          );
          await expectProjectStatuses(["approval", "failed"], false);
          await expectAge("running", "1m");
          assert.equal(
            await toggleProject.getAttribute("aria-expanded"),
            "false",
            "Live updates do not reopen a collapsed project",
          );
          const expectViewedChat = (chat) => page.waitForFunction(
            ({ chat, mode }) => {
              const socketView = window.fixtureSent.filter((value) => value.type === "view").at(-1);
              const desktopView = window.fixtureDesktopViews.at(-1);
              return socketView?.chat === chat && (
                mode === "web"
                  ? desktopView === undefined
                  : desktopView === chat
              );
            },
            { chat, mode },
          );
          const tasks = page.getByRole("button", { name: "Tasks", exact: true });
          const backToChats = page.getByRole("button", { name: "Back to chats", exact: true });
          const isCurrent = (title) => row(title).locator('.nav-chat-open[aria-current="page"]');
          await isCurrent("completed").waitFor();
          await expectViewedChat(chats[1].id);
          if (mode !== "web") await page.evaluate(() => {
            window.fixtureDropNextDesktopView = true;
          });
          await tasks.click();
          await backToChats.waitFor();
          await expectViewedChat("");
          assert.equal(await page.locator(".composer textarea").isVisible(), false);
          await notify(chats[1].id, "completed");
          await expectStatus("completed", "completed");
          await backToChats.click();
          await isCurrent("completed").waitFor();
          await expectViewedChat(chats[1].id);
          // 后台收到的远端会话事件仍需显式标为已读。
          await expectStatus("completed", mode === "remote" ? "completed" : "");
          if (mode === "remote") {
            await tasks.click();
            await expectViewedChat("");
            await page.evaluate(({ chat, user }) => {
              window.spoolNotificationTarget = { url: "/?chat=" + chat, user };
              window.dispatchEvent(new Event("spool:notification-changed"));
            }, { chat: chats[3].id, user });
            await isCurrent("approval").waitFor();
            await expectViewedChat(chats[3].id);
            await expectStatus("approval", "");
          }
          await page.clock.fastForward(60_000);
          await expectAge("current", "1m");
          await expectAge("running", "2m");
          if (mode === "web") {
            const pauseAt = await page.evaluate(() => Date.now() + 60_000);
            await page.clock.pauseAt(pauseAt);
            // 模拟时钟跨过了工作区心跳超时时间，连接到最新的 fixture socket。
            await page.evaluate(() => {
              const socket = window.fixtureSocket = window.fixtureSockets.at(-1);
              if (socket.readyState === 0) {
                socket.readyState = 1;
                socket.onopen();
                socket.onmessage({ data: JSON.stringify({ type: "ready", data: true }) });
              }
            });
            const turn = { id: "watchdog-turn", backend: "codex", started_at: pauseAt, status: "running", part_start: 0, input_end: 0, part_end: 0 };
            const snapshot = { ...chats[0], updated_at: pauseAt, status: "running", turns: [turn] };
            const stall = { arrived: Promise.withResolvers(), release: Promise.withResolvers() };
            fallback = { snapshot, requests: 0, stall };
            await page.evaluate(value => { window.fixtureWatchdogSnapshot = value; }, chats[0]);
            const workLabel = page.locator(".work-label");
            try {
              await row("current").getByRole("button", { name: /current/ }).first().click();
              await page.getByRole("heading", { name: "What shall we build today?" }).waitFor();
              assert.equal(fallback.requests, 0, "Idle SSE snapshot does not start the watchdog");
              // 只有导航见到新轮次；会话 SSE 不发送启动、审批、进度或结束事件。
              await Promise.all([
                page.waitForRequest(request => new URL(request.url()).pathname === "/api/chats/" + snapshot.id),
                page.evaluate(({ projects, chats, snapshot }) => {
                  window.fixtureSocket.onmessage({ data: JSON.stringify({ type: "navigation", data: {
                    projects, chats: chats.map(chat => chat.id === snapshot.id
                      ? { ...chat, status: snapshot.status, updated_at: snapshot.updated_at } : chat),
                  } }) });
                }, { projects, chats, snapshot }),
              ]);
              await stall.arrived.promise;
              await row("current").getByRole("status", { name: "Working" }).waitFor();

              // 第一个 REST 请求一直挂起，第二个仍能恢复完整快照。
              const parts = [{ role: "assistant", kind: "text", text: "Recovered live progress" }];
              fallback.snapshot = {
                ...snapshot,
                updated_at: pauseAt + 1000,
                turns: [{ ...turn, part_end: parts.length, pending_approval: { id: "approval-1", title: "Recovered approval" } }],
                transcript: { parts },
              };
              await page.clock.runFor(1000);
              const approval = page.getByRole("form", { name: "Approval required" });
              await approval.getByText("Recovered approval").waitFor();
              await page.getByText("Recovered live progress", { exact: true }).waitFor();

              fallback.snapshot = {
                ...fallback.snapshot,
                status: "completed",
                updated_at: pauseAt + 2000,
                turns: [{ ...turn, part_end: parts.length, status: "completed", finished_at: pauseAt + 2000 }],
              };
              await page.clock.runFor(1000);
              await workLabel.getByText("Worked for 2s").waitFor();
              await approval.waitFor({ state: "detached" });
            } finally {
              stall.release.resolve();
            }
            const requestCount = fallback.requests;
            await page.clock.runFor(2000);
            await workLabel.getByText("Worked for 2s").waitFor();
            assert.equal(fallback.requests, requestCount, "The fallback stops polling after the turn ends");
          }
          if (mode === "remote") {
            assert.equal(await page.evaluate(({ chat, user }) => {
              const target = { url: "/?chat=" + chat, user };
              window.spoolNotificationTarget = target;
              window.dispatchEvent(new Event("spool:notification-changed"));
              window.spoolNotificationTarget = target;
              window.dispatchEvent(new Event("auth-expired"));
              return window.spoolNotificationTarget;
            }, { chat: chats[3].id, user }), undefined);
          }
          assert.deepEqual(errors, []);
          reports.push({
            engine,
            mode,
            threeStatuses: true,
            accountIsolation: true,
            readState: true,
            collapsedProjectStatuses: true,
            relativeAges: true,
            hoverHidesAge: true,
          });
          console.log(`${engine}/${mode}: session notifications passed`);
        } finally {
          await context.close();
        }
      }
    } finally {
      await browser.close();
      browser = undefined;
    }
  }
  await writeFile(
    path.join(output, "report.json"),
    JSON.stringify(reports, null, 2) + "\n",
  );
} finally {
  await browser?.close();
  for (const close of cleanup.reverse()) await close();
}
