// Production App with synthetic titles; run through tools/run.sh.
import assert from "node:assert/strict";
import { mkdir, writeFile } from "node:fs/promises";
import { createRequire } from "node:module";
import path from "node:path";
import { fileURLToPath } from "node:url";
import react from "@vitejs/plugin-react";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import { createTestViteServer } from "./vite-fixture.mjs";

requireRunTemp();
const root = path.resolve(
  path.dirname(fileURLToPath(import.meta.url)),
  "../..",
);
const require = createRequire(
  path.join(
    process.env.SPOOL_NODE_MODULES || path.join(root, "web/node_modules"),
    "__chat_title__.cjs",
  ),
);
const { chromium, webkit } = require("playwright");
const output = path.join(root, "build/artifacts/chat-title");
const cleanup = [],
  reports = [];
const server = await createTestViteServer(
  { after: (fn) => cleanup.push(fn) },
  {
    configFile: false,
    root: path.join(root, "web"),
    plugins: [react()],
    server: { host: "127.0.0.1", port: 0 },
  },
);
const longTitle = "完整标题中文 English ".repeat(100) + "末尾✅";
const titles = [longTitle, "Wide title ".repeat(17) + "end", "Short title"];
const now = new Date("2026-11-26T12:34:00Z");
const updatedAt = [
  now,
  new Date("2026-10-29T10:12:00Z"),
  new Date("2025-10-29T10:12:00Z"),
];
const chats = titles.map((title, index) => ({
  id: `title-${index}`,
  title,
  backend: index === 2 ? "claude" : "codex",
  project_id: "project",
  user_id: "owner",
  can_control: true,
  status: "completed",
  updated_at: updatedAt[index].getTime(),
  turns: index === 0 ? [{
    id: "audited-turn", user_id: "owner", backend: "codex", status: "completed",
    started_at: now.getTime(), finished_at: now.getTime(),
    part_start: 0, input_end: 1, part_end: 1,
    actions: [{ id: "approval-audit", kind: "approve", user_id: "owner", created_at: now.getTime() }],
  }] : [],
  transcript: { parts: index === 0 ? [{ role: "user", kind: "text", text: "Original prompt" }] : [] },
}));
let browser;
try {
  await mkdir(output, { recursive: true });
  await server.listen();
  const origin = `http://127.0.0.1:${server.httpServer.address().port}`;
  for (const [engine, type, launch] of [
    ["chromium", chromium, { channel: "chrome" }],
    ["webkit", webkit, { executablePath: process.env.WEBKIT_BIN }],
  ]) {
    browser = await type.launch({ ...launch, headless: true });
    try {
      for (const width of [1600, 390]) {
        const context = await browser.newContext({
          viewport: { width, height: 820 },
          serviceWorkers: "block",
          timezoneId: engine === "webkit" ? "UTC" : undefined,
        });
        const page = await context.newPage();
        const errors = [];
        try {
          const cdp = engine === "chromium" ? await context.newCDPSession(page) : null;
          if (cdp) await cdp.send("Emulation.setTimezoneOverride", { timezoneId: "UTC" });
          await page.clock.setFixedTime(now);
          page.setDefaultTimeout(8000);
          page.on("pageerror", (error) =>
            errors.push(error.stack || String(error)),
          );
          page.on("console", (message) => {
            if (
              message.type() === "error" &&
              message.text().includes("Spool rendering failed")
            )
              errors.push(message.text());
          });
          await page.addInitScript(() => {
            localStorage.setItem(
              "spool.ui-preferences.v1",
              JSON.stringify({ language: "en", theme: "light" }),
            );
            localStorage.setItem(
              "spool.panel-layout.v1",
              JSON.stringify({ leftOpen: true, rightOpen: false }),
            );
            window.WebSocket = class extends EventTarget {
              readyState = 0;
              send() {}
              close() {
                this.readyState = 3;
              }
            };
          });
          await page.route("**/api/**", async (route) => {
            const endpoint = new URL(route.request().url()).pathname;
            const json = (value) =>
              route.fulfill({
                contentType: "application/json",
                body: JSON.stringify(value),
              });
            if (endpoint === "/api/me")
              return json({
                user: { id: "owner", nickname: "Owner" },
                csrf: "fixture",
              });
            if (endpoint === "/api/version")
              return json({ version: "fixture" });
            if (endpoint === "/api/federation/agents") return json([]);
            if (endpoint === "/api/adb")
              return json({ available: false, reason: "disabled" });
            if (endpoint === "/api/profiles")
              return json({
                revision: 1,
                people: [{ id: "owner", nickname: "Owner" }],
              });
            if (endpoint === "/api/navigation")
              return json({
                projects: [
                  { id: "project", name: "Project", can_create: true },
                ],
                chats,
                sidebar: { revision: 1, pinned: ["title-2"] },
              });
            if (endpoint === "/api/agents")
              return json(
                ["codex", "claude"].map((backend) => ({
                  backend,
                  enabled: true,
                  installed: true,
                  catalog: { models: [] },
                })),
              );
            if (endpoint === "/api/permissions")
              return json({
                backend: "codex",
                default: "ask",
                modes: [{ id: "ask", available: true }],
              });
            const chat = chats.find((chat) =>
              endpoint.startsWith(`/api/chats/${chat.id}`),
            );
            if (endpoint.endsWith("/events"))
              return route.fulfill({
                contentType: "text/event-stream",
                body: `event: snapshot\ndata: ${JSON.stringify(chat)}\n\n`,
              });
            if (chat && endpoint === `/api/chats/${chat.id}`) return json(chat);
            if (endpoint.endsWith("/workspace"))
              return json({ path: "/work", kind: "main", available: true });
            return json({ path: ".", entries: [], truncated: false });
          });
          await page.goto(origin + "/?chat=title-0");
          const trigger = page.locator(".chat-title-trigger");
          const tooltip = page.getByRole("tooltip");
          await trigger.waitFor();
          const assertSidebarMetadata = async (chat, row) => {
            const metadata = tooltip.locator(".chat-title-tooltip-meta");
            const icon = metadata.getByRole("img", {
              name: chat.backend === "claude" ? "Claude" : "Codex",
            });
            await icon.waitFor();
            assert.ok(
              await icon.evaluate((el) =>
                [...el.querySelectorAll("path")].some((path) => {
                  const fill = path.getAttribute("fill");
                  return fill && fill !== "currentColor" && fill !== "none";
                }),
              ),
              "The agent icon uses its brand colors",
            );
            const expected = await page.evaluate(async (timestamp) => {
              const { messageTime } = await import("/src/message-footer.tsx");
              return messageTime(timestamp, document.documentElement.lang);
            }, chat.updated_at);
            const time = metadata.locator("time");
            assert.equal(await time.textContent(), expected.label);
            assert.equal(
              await time.getAttribute("datetime"),
              expected.dateTime,
            );
            assert.equal(await time.getAttribute("title"), expected.title);
            const iconBox = await icon.boundingBox();
            const timeBox = await time.boundingBox();
            const titleBox = await tooltip
              .locator(".chat-title-tooltip-title")
              .boundingBox();
            assert.ok(
              timeBox.x >= iconBox.x + iconBox.width &&
                timeBox.y < iconBox.y + iconBox.height,
            );
            assert.ok(
              titleBox.y >= timeBox.y + timeBox.height,
              "Agent and update time appear above the title",
            );
            const rowBox = await row.locator("..").boundingBox();
            const box = await tooltip.boundingBox();
            assert.ok(
              Math.abs(box.y - rowBox.y) < 1,
              "The tooltip top aligns with the list row",
            );
          };
          const assertFullTooltip = async (sidebarRow) => {
            await tooltip.waitFor();
            assert.equal(
              await tooltip.locator(".chat-title-tooltip-title").textContent(),
              longTitle,
            );
            if (sidebarRow) await assertSidebarMetadata(chats[0], sidebarRow);
            else
              assert.equal(
                await tooltip.locator(".chat-title-tooltip-meta").count(),
                0,
              );
            const box = await tooltip.boundingBox();
            assert.ok(box.x >= 8 && box.x + box.width <= width - 7);
            assert.ok(box.y >= 8 && box.y + box.height <= 813);
            assert.ok(
              await tooltip.evaluate((el) => el.scrollWidth <= el.clientWidth),
              "The title wraps without horizontal clipping",
            );
            await tooltip.hover();
            await tooltip.evaluate((el) => {
              el.scrollTop = el.scrollHeight;
            });
            assert.ok(
              await tooltip.evaluate(
                (el) => el.scrollTop + el.clientHeight >= el.scrollHeight - 1,
              ),
              "The complete title can be read by scrolling",
            );
          };
          await trigger.hover();
          await page.waitForTimeout(250);
          assert.equal(
            await tooltip.count(),
            0,
            "A brief hover does not show the title",
          );
          await page.mouse.move(width - 10, 400);
          await page.waitForTimeout(750);
          assert.equal(
            await tooltip.count(),
            0,
            "Leaving cancels the pending tooltip",
          );
          await trigger.hover();
          await assertFullTooltip();
          assert.ok((await tooltip.boundingBox()).width <= 360);
          await page.screenshot({
            path: path.join(output, `${engine}-${width}-header.png`),
          });
          await page.keyboard.press("Escape");
          await tooltip.waitFor({ state: "detached" });
          await trigger.focus();
          await assertFullTooltip();
          await page.keyboard.press("Escape");

          const audit = page.locator(".turn-actions time");
          const promptTime = page.locator(".message-footer-user time");
          await audit.waitFor();
          await promptTime.waitFor();
          const originalTime = await audit.textContent();
          assert.equal(await promptTime.textContent(), originalTime);
          const midnight = Date.parse("2026-11-27T00:00:00Z");
          await page.clock.setFixedTime(midnight);
          await page.evaluate(() => window.dispatchEvent(new Event("focus")));
          await page.waitForFunction(original => {
            const auditTime = document.querySelector(".turn-actions time")?.textContent;
            const footerTime = document.querySelector(".message-footer-user time")?.textContent;
            return auditTime && auditTime !== original && auditTime === footerTime;
          }, originalTime);
          await page.clock.setFixedTime(now);
          await page.evaluate(() => window.dispatchEvent(new Event("focus")));

          await trigger.click();
          await page.getByRole("menu", { name: "Chat options" }).waitFor();
          assert.equal(
            await tooltip.count(),
            0,
            "Opening actions hides the title tooltip",
          );
          await page.keyboard.press("Escape");

          if (width < 500)
            await page
              .getByRole("button", { name: "Open sidebar", exact: true })
              .click();
          const row = page
            .locator(".recents .nav-chat-open")
            .filter({ hasText: longTitle });
          await row.hover();
          await page.waitForTimeout(250);
          assert.equal(await tooltip.count(), 0);
          await assertFullTooltip(row);
          const sidebarTip = await tooltip.boundingBox();
          assert.ok(sidebarTip.width <= 300);
          if (width >= 500) {
            const sidebar = await page.locator(".sidebar").boundingBox();
            assert.ok(
              sidebarTip.x >= sidebar.x + sidebar.width,
              "Sidebar title appears to the right of the sidebar",
            );
          }
          await tooltip.evaluate((el) => {
            el.scrollTop = 0;
          });
          await page.screenshot({
            path: path.join(output, `${engine}-${width}-sidebar.png`),
          });
          await page.keyboard.press("Escape");
          await row.focus();
          await row.press("Tab");
          await page.keyboard.press("Shift+Tab");
          await tooltip.waitFor();
          await row.press("Shift+F10");
          await page.getByRole("menu", { name: "Chat options" }).waitFor();
          assert.equal(await tooltip.count(), 0);
          await page.keyboard.press("Escape");

          const select = async (title) => {
            await page
              .locator(".recents .nav-chat-open")
              .filter({ hasText: title })
              .click();
            await page.waitForFunction(
              (title) =>
                document.querySelector(".chat-title-trigger strong")
                  ?.textContent === title,
              title,
            );
            await page.mouse.move(width - 10, 400);
            await tooltip.waitFor({ state: "detached" });
          };
          if (width >= 500) {
            await select(titles[1]);
            await page
              .getByRole("button", { name: "Collapse sidebar", exact: true })
              .click();
            const label = trigger.locator("strong");
            const layout = await label.evaluate((el) => ({
              width: el.clientWidth,
              full: el.scrollWidth,
            }));
            assert.ok(
              layout.width <= width / 2,
              "Header title keeps its original 50vw limit",
            );
            const actions = await page.locator(".header-actions").boundingBox();
            const heading = await trigger.boundingBox();
            assert.ok(heading.x + heading.width <= actions.x);
            await page.screenshot({
              path: path.join(output, `${engine}-wide-header.png`),
            });
            await page
              .getByRole("button", { name: "Open sidebar", exact: true })
              .click();
          }
          await select(titles[2]);
          assert.ok(
            await trigger
              .locator("strong")
              .evaluate((el) => el.scrollWidth <= el.clientWidth),
            "A title that fits is shown completely",
          );
          await trigger.hover();
          await page.waitForTimeout(800);
          assert.equal(
            await tooltip.count(),
            0,
            "A fully visible short title needs no tooltip",
          );
          if (width < 500)
            await page
              .getByRole("button", { name: "Open sidebar", exact: true })
              .click();
          for (const section of ["pinned", "recents", "projects"]) {
            const shortRow = page
              .locator(`.${section} .nav-chat-open`)
              .filter({ hasText: titles[2] });
            assert.ok(
              await shortRow
                .locator(".nav-chat-title")
                .evaluate((el) => el.scrollWidth <= el.clientWidth),
              "The short sidebar title fits without truncation",
            );
            await shortRow.hover();
            await tooltip.waitFor();
            assert.equal(
              await tooltip.locator(".chat-title-tooltip-title").textContent(),
              titles[2],
            );
            await assertSidebarMetadata(chats[2], shortRow);
            assert.equal(await tooltip.getAttribute("data-side"), "right");
            assert.equal(
              await shortRow.getAttribute("aria-describedby"),
              await tooltip.getAttribute("id"),
            );
            if (width >= 500) {
              const sidebar = await page.locator(".sidebar").boundingBox();
              const box = await tooltip.boundingBox();
              assert.ok(
                box.x >= sidebar.x + sidebar.width,
                "A fully visible sidebar title also shows its tooltip to the right",
              );
            }
            await page.screenshot({
              path: path.join(
                output,
                `${engine}-${width}-${section}-short.png`,
              ),
            });
            await page.mouse.move(width - 10, 400);
            await tooltip.waitFor({ state: "detached" });
          }
          await page.setViewportSize({ width, height: 600 });
          assert.ok(
            await page.evaluate(
              () => document.documentElement.scrollWidth <= window.innerWidth,
            ),
            "Header stays within the viewport",
          );
          // 消息页脚仍在计时；侧栏重开要立即读到新年龄，不等下一分钟。
          await select(titles[0]);
          await promptTime.waitFor();
          if (width < 500)
            await page.getByRole("button", { name: "Open sidebar", exact: true }).click();
          const age = row.locator("..").locator(".nav-chat-time");
          assert.equal(await age.textContent(), "now");
          await page.getByRole("button", { name: width < 500 ? "Close sidebar" : "Collapse sidebar", exact: true }).click();
          await page.clock.setFixedTime(now.getTime() + 70_000);
          await page.getByRole("button", { name: "Open sidebar", exact: true }).click();
          assert.equal(await age.textContent(), "1m");

          // 提示框保持打开时，跨午夜更新日期格式。
          await page.clock.setFixedTime(midnight - 30_000);
          await page.evaluate(() => window.dispatchEvent(new Event("focus")));
          await row.hover();
          await tooltip.waitFor();
          const tooltipId = await tooltip.getAttribute("id");
          const time = tooltip.locator("time");
          const expectedTime = (withDate, zone) => page.evaluate(({ timestamp, withDate, zone }) => {
            return new Intl.DateTimeFormat("en", {
              ...(withDate ? { month: "2-digit", day: "2-digit" } : {}),
              hour: "2-digit", minute: "2-digit", hour12: false, timeZone: zone,
            }).format(timestamp);
          }, { timestamp: chats[0].updated_at, withDate, zone });
          const expectLabel = label => page.waitForFunction(({ id, label }) =>
            document.getElementById(id)?.querySelector("time")?.textContent === label,
          { id: tooltipId, label });
          await expectLabel(await expectedTime(false));
          const originalTitle = await time.getAttribute("title");
          await page.clock.setFixedTime(midnight + 30_000);
          await page.clock.runFor(60_000);
          await expectLabel(await expectedTime(true));
          assert.equal(await time.getAttribute("title"), originalTitle);
          assert.equal(await time.getAttribute("datetime"), updatedAt[0].toISOString());

          if (cdp && width >= 500) {
            const nextZone = "Pacific/Honolulu";
            await cdp.send("Emulation.setTimezoneOverride", { timezoneId: nextZone });
            await page.evaluate(() => window.dispatchEvent(new Event("focus")));
            await expectLabel(await expectedTime(false, nextZone));
            const zoneTitle = await time.getAttribute("title");
            assert.notEqual(zoneTitle, originalTitle);
            await cdp.send("Emulation.setTimezoneOverride", { timezoneId: "UTC" });
            await page.evaluate(() => document.dispatchEvent(new Event("visibilitychange")));
            await expectLabel(await expectedTime(true));
            assert.equal(await time.getAttribute("title"), originalTitle);
            await cdp.detach();
          }
          assert.deepEqual(errors, []);
          reports.push({
            engine,
            width,
            completeTitle: true,
            delayedHover: true,
            keyboard: true,
            wrappingAndScroll: true,
            headerLayout: true,
            shortSidebarTooltip: true,
            sessionMetadata: true,
            openTooltipUpdatesAtMidnight: true,
            ...(engine === "chromium" && width >= 500 && { openTooltipUpdatesAfterTimeZoneChange: true }),
            rowTopAlignment: true,
          });
        } catch (error) {
          await page.screenshot({ path: path.join(output, "failure.png") });
          console.error({ engine, width, errors, error: error.stack });
          throw error;
        } finally {
          await context.close();
        }
      }
    } finally {
      await browser.close();
      browser = undefined;
    }
  }
  console.log(JSON.stringify(reports, null, 2));
} finally {
  await writeFile(
    path.join(output, "browser-report.json"),
    JSON.stringify(reports, null, 2) + "\n",
  );
  await browser?.close();
  for (const close of cleanup.reverse()) await close();
}
