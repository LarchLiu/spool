// Production workspace with isolated synthetic navigation and API data.
import assert from "node:assert/strict";
import { mkdir } from "node:fs/promises";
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
const root = path.resolve(
  path.dirname(fileURLToPath(import.meta.url)),
  "../..",
);
const { chromium } = createRequire(
  path.join(root, "web/node_modules/__kanban-chats.cjs"),
)("playwright");
const cleanup = [],
  output = path.join(root, "build/artifacts/kanban-chats");
const server = await createTestViteServer(
  { after: (fn) => cleanup.push(fn) },
  {
    configFile: false,
    root: path.join(root, "web"),
    plugins: [
      react(),
      mockDesktopNavigation(),
      {
        name: "mock-meeting",
        enforce: "pre",
        resolveId: (id) =>
          id === "./desktop-meetings" ? "\0mock-meeting" : undefined,
        load: (id) =>
          id === "\0mock-meeting"
            ? "export function useDesktopMeeting(){return {snapshot:{supported:false},reload(){}}} export async function controlDesktopMeeting(){}"
            : undefined,
      },
    ],
    server: { host: "127.0.0.1", port: 0, watch: null, hmr: false },
  },
);
const deletionOnly = process.argv.includes("--deletion-only");
let browser;
try {
  await mkdir(output, { recursive: true });
  await server.listen();
  browser = await chromium.launch({ channel: "chrome", headless: true });
  for (const { width, desktop = false } of [
    { width: 1280 },
    { width: 500 },
    { width: 1280, desktop: true },
  ]) {
    if (deletionOnly && !desktop) continue;
    const context = await browser.newContext({
      viewport: { width, height: 900 },
      serviceWorkers: "block",
      hasTouch: width < 720,
    });
    try {
      const page = await context.newPage();
      page.setDefaultTimeout(10000);
      const errors = [],
        writes = [];
      let relatedReads = 0,
        releaseRelated;
      const relatedReady = new Promise((resolve) => {
        releaseRelated = resolve;
      });
      page.on("pageerror", (e) => errors.push(String(e)));
      await page.addInitScript((desktop) => {
        if (desktop) {
          window.spoolDesktop = true;
          window.spoolServers = {
            selected: "local",
            selection: "local:0",
            entries: [
              { id: "local", name: "Local", local: true, status: "connected" },
              { id: "other", name: "Other", local: false, status: "connected" },
            ],
          };
        }
        localStorage.setItem(
          "spool.ui-preferences.v1",
          JSON.stringify({ language: "en", theme: "light" }),
        );
        window.spoolTestChatStreams = new Map();
        window.EventSource = class extends window.EventSource {
          constructor(url) {
            super(url);
            window.spoolTestChatStreams.set(new URL(url, location.href).pathname, this);
          }
        };
        window.WebSocket = class extends EventTarget {
          readyState = 0;
          constructor() {
            super();
            queueMicrotask(() => {
              this.readyState = 1;
              this.onopen?.();
              this.onmessage?.({
                data: JSON.stringify({ type: "ready", data: true }),
              });
            });
          }
          send() {}
          close() {
            this.readyState = 3;
          }
        };
      }, desktop);
      const project = { id: "project", name: "Example", can_create: true };
      const chats = [
        {
          id: "initial",
          title: "Ordinary chat",
          project_id: project.id,
          user_id: "owner-123",
          backend: "codex",
          status: "completed",
          updated_at: 1,
          turns: [],
          transcript: { parts: [] },
          can_control: true,
          can_edit: true,
        },
      ];
      chats.push({
        ...chats[0],
        id: "running-chat",
        title: "Running chat",
        status: "running",
        turns: [
          {
            id: "turn",
            status: "running",
            started_at: Date.now(),
            part_start: 0,
            input_end: 1,
            part_end: 1,
          },
        ],
        transcript: {
          parts: [{ role: "user", kind: "text", text: "Initial message" }],
        },
      });
      const longTitle =
        "Write tests " +
        "Preserve a stable item reference across long project discussions. ".repeat(
          6,
        );
      const items = [
        {
          id: "one",
          number: 12,
          title: "Fix login",
          description: "Preserve session",
          status: "ready",
        },
        {
          id: "two",
          number: 13,
          title: longTitle,
          description: "Regression checks",
          status: "draft",
        },
        { id: "done", number: 14, title: "Completed item", status: "done" },
        {
          id: "canceled",
          number: 15,
          title: "Canceled item",
          status: "canceled",
        },
      ];
      if (desktop) chats.push({ ...chats[0], id: "desktop-linked", title: "Linked desktop chat", kanban_item_ids: ["one"] });
      let createdCount = 0;
      await page.route("**/api/**", (route) => {
        const request = route.request(),
          { pathname: endpoint, searchParams: q } = new URL(request.url());
        const json = (value, status = 200) =>
          route.fulfill({
            status,
            contentType: "application/json",
            body: JSON.stringify(value),
          });
        if (endpoint === "/api/me")
          return json({
            user: { id: "owner-123", nickname: "Owner" },
            csrf: "fixture",
          });
        if (endpoint === "/api/version") return json({ version: "fixture" });
        if (endpoint === "/api/profiles")
          return json({
            revision: 1,
            people: [{ id: "owner-123", nickname: "Owner" }],
          });
        if (endpoint === "/api/navigation")
          return json({
            projects: [project],
            chats,
            sidebar: { revision: 1, pinned: [] },
          });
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
        if (endpoint === "/api/federation/agents") return json([]);
        if (endpoint === "/api/project-plugins/project/kanban") {
          assert.equal(q.get("active"), "true");
          const search = q.get("search") || "";
          return json({
            items: items.filter(
              (i) =>
                !["done", "canceled"].includes(i.status) &&
                `#${i.number} ${i.title} ${i.description}`
                  .toLowerCase()
                  .includes(search.toLowerCase()),
            ),
            collections: [],
            views: [],
            can_edit: true,
            next_cursor: "",
          });
        }
        if (endpoint === "/api/project-plugins/project/kanban/items/one") return json(items[0]);
        if (
          endpoint === "/api/project-plugins/project/kanban/items/one/chats"
        ) {
          relatedReads++;
          const reply = () =>
            json({
              items: chats.filter((c) => c.kanban_item_ids?.includes("one")),
              next_cursor: "",
            });
          return relatedReads === 1 ? relatedReady.then(reply) : reply();
        }
        if (endpoint === "/api/chats" && request.method() === "POST") {
          const input = request.postDataJSON();
          writes.push(input);
          const chat = {
            ...chats[0],
            id: ++createdCount === 1 ? "ordinary-created" : "linked-chat",
            title: createdCount === 1 ? "New ordinary chat" : "New item chat",
            kanban_item_ids: [],
          };
          chats.push(chat);
          return json(chat, 201);
        }
        const chat = chats.find((c) =>
          endpoint.startsWith(`/api/chats/${c.id}`),
        );
        if (endpoint.endsWith("/kanban-items"))
          return json({ items: items.filter(item => chat?.kanban_item_ids?.includes(item.id)) });
        if (endpoint.endsWith("/messages")) {
          const input = request.postDataJSON();
          writes.push(input);
          chat.kanban_item_ids = [...new Set([...(chat.kanban_item_ids || []), ...(input.kanban_item_ids || [])])];
          return json(chat, 202);
        }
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

      const workspaceURL = server.resolvedUrls.local[0];
      await page.goto(workspaceURL + "?chat=initial");
      const draft = page.locator(".composer textarea");
      await draft.waitFor();
      const menu = page.getByRole("listbox", {
        name: "Kanban items",
        exact: true,
      });
      const serverSent = (id) =>
        page.waitForResponse(
          (response) =>
            new URL(response.url()).pathname === `/api/chats/${id}/messages`,
        );
      if (desktop) {
        await page.goto(workspaceURL + "?chat=desktop-linked");
        await page.locator(".kanban-reference-header").getByText("#12 Fix login", {exact:true}).waitFor();
        assert.equal(await draft.inputValue(), "");
        assert.equal(await page.locator(".kanban-reference-chip button").count(), 0);
        // Deliver deletion metadata while the polling fixture still returns
        // the old card, so only the authoritative chat revision can clear it.
        await page.evaluate(() => {
          window.spoolTestChatStreams.get("/api/chats/desktop-linked/events").dispatchEvent(
            new MessageEvent("metadata", {
              data: JSON.stringify({ id: "desktop-linked", updated_at: 2, kanban_item_ids: [] }),
            }),
          );
        });
        await page.locator(".kanban-reference-header").waitFor({ state: "detached" });
        if (deletionOnly) {
          assert.deepEqual(errors, []);
          continue;
        }
        await page.goto(workspaceURL + "?chat=initial");
        await page.locator(".kanban-reference-header").waitFor({state:"detached"});
        const projectRow = page.locator(".project-row");
        const tree = page.locator(".kanban-session-tree");
        const showItems = page.getByRole("button", {
          name: "Show Kanban items",
          exact: true,
        });
        const showChats = page.getByRole("button", {
          name: "Show project chats",
          exact: true,
        });
        await projectRow.hover();
        await showItems.click();
        await tree.getByText("#12 Fix login", { exact: true }).waitFor();
        const select = (id, startedAt) =>
          page.evaluate(
            ({ id, startedAt }) => {
              window.spoolServers = {
                ...window.spoolServers,
                selected: id,
                selection: `${id}:${startedAt}`,
                transition: {
                  from: window.spoolServers.selected,
                  started_at: startedAt,
                },
              };
              window.dispatchEvent(new CustomEvent("spool:servers-changed"));
            },
            { id, startedAt },
          );
        await select("other", 1);
        await projectRow.hover();
        await showItems.waitFor();
        await tree.waitFor({ state: "detached" });
        await select("local", 2);
        await projectRow.hover();
        await showChats.waitFor();
        await tree.getByText("#12 Fix login", { exact: true }).waitFor();
        await page.reload();
        await projectRow.hover();
        await showChats.waitFor();
        await tree.getByText("#12 Fix login", { exact: true }).waitFor();
        await page.evaluate(() => {
          window.spoolNotificationTarget = {url:"/?project=project&kanban_item=one&account=owner-123",user:"owner-123"};
          window.dispatchEvent(new CustomEvent("spool:notification-changed"));
        });
        const draftHeader = page.locator(".kanban-reference-header");
        await draftHeader.getByText("#12 Fix login", {exact:true}).waitFor();
        assert.equal(await draft.inputValue(), "");
        assert.equal(writes.length, 0, "A board window opens a local Desktop draft");
        await draftHeader.getByRole("button", {name:"Remove reference to #12",exact:true}).click();
        await draftHeader.waitFor({state:"detached"});
        assert.deepEqual(errors, []);
        continue;
      }
      await draft.fill("Log mentions #12. Review #login");
      await page
        .getByRole("listbox", { name: "Kanban items", exact: true })
        .waitFor();
      const option = page.getByRole("option", {
        name: "#12 Fix login Preserve session",
        exact: true,
      });
      await option.click();
      assert.equal(await draft.inputValue(), "Log mentions #12. Review #12 ");
      await page
        .locator(".kanban-reference-header")
        .getByText("#12 Fix login", { exact: true })
        .waitFor();
      assert.ok(await draft.evaluate((el) => document.activeElement === el));
      await page
        .getByRole("button", { name: "Remove reference to #12", exact: true })
        .click();
      assert.equal(await draft.inputValue(), "Log mentions #12. Review #12 ");
      await page.locator(".kanban-reference-header").waitFor({ state: "detached" });
      await draft.fill("#13");
      await page.getByRole("option").filter({ hasText: "#13" }).waitFor();
      await draft.press("Enter");
      assert.equal(await draft.inputValue(), "#13 ");
      assert.equal(writes.length, 0);
      await page
        .locator(".kanban-reference-header")
        .getByText("#13 " + longTitle, { exact: true })
        .waitFor();
      const selectedTitle = page.locator(".kanban-reference-chip > span");
      assert.equal(
        await selectedTitle.getAttribute("title"),
        "#13 " + longTitle,
      );
      assert.ok(
        await selectedTitle.evaluate(
          (el) =>
            el.scrollWidth > el.clientWidth &&
            el.getBoundingClientRect().height < 30,
        ),
        "Long reference titles remain on one visible line with overflow",
      );
      await selectedTitle.hover();
      await page.screenshot({
        path: path.join(output, `reference-title-${width}.png`),
        animations: "disabled",
      });
      const delivered = serverSent("initial");
      await page
        .getByRole("button", { name: "Send message", exact: true })
        .click();
      await delivered;
      assert.deepEqual(writes.at(-1).kanban_item_ids, ["two"]);
      await page.waitForFunction(() => document.querySelector(".composer textarea").value === "");
      await page.locator(".kanban-reference-header").getByText("#13 " + longTitle, {exact:true}).waitFor();
      assert.equal(await page.locator(".kanban-reference-chip button").count(), 0);
      await draft.fill("`#12");
      await page
        .getByRole("listbox", { name: "Kanban items", exact: true })
        .waitFor({ state: "detached" });
      if (width < 720)
        await page
          .getByRole("button", { name: "Open sidebar", exact: true })
          .click();
      await page.locator(".project-row").hover();
      await page
        .getByRole("button", { name: "Show Kanban items", exact: true })
        .click();
      const tree = page.locator(".kanban-session-tree");
      await tree.getByText("#12 Fix login", { exact: true }).waitFor();
      assert.equal(await tree.getByText("Completed item").count(), 0);
      assert.equal(await tree.getByText("Canceled item").count(), 0);
      const toggle = tree.getByRole("button", {
        name: "#12 Fix login",
        exact: true,
      });
      const itemRow = tree.locator(".kanban-item-row").filter({
        has: page.getByRole("button", { name: "#12 Fix login", exact: true }),
      });
      const create = itemRow.getByRole("button", {
        name: "New chat for #12",
        exact: true,
      });
      assert.equal(relatedReads, 0, "Collapsed items do not load their chats");
      if (width >= 720) {
        await page.mouse.move(1000, 30);
        await page.locator(".project-toggle").focus();
        const idleColor = await itemRow.evaluate(
          (el) => getComputedStyle(el).backgroundColor,
        );
        const bounds = await itemRow.boundingBox();
        assert.equal(
          await create.evaluate((el) => Number(getComputedStyle(el).opacity)),
          0,
        );
        await itemRow.hover();
        assert.equal(
          await create.evaluate((el) => Number(getComputedStyle(el).opacity)),
          1,
        );
        assert.notEqual(
          await itemRow.evaluate((el) => getComputedStyle(el).backgroundColor),
          idleColor,
          "Hovering highlights the item row",
        );
        assert.deepEqual(
          await itemRow.boundingBox(),
          bounds,
          "Revealing + keeps the item title in place",
        );
        await page.mouse.move(1000, 30);
        await toggle.focus();
        await page.keyboard.press("Tab");
        assert.equal(
          await create.evaluate((el) => Number(getComputedStyle(el).opacity)),
          1,
          "Keyboard focus reveals +",
        );
      } else
        assert.equal(
          await create.evaluate((el) => Number(getComputedStyle(el).opacity)),
          1,
          "Touch users can create a chat without hover",
        );
      await toggle.press("Space");
      assert.equal(await toggle.getAttribute("aria-expanded"), "true");
      const region = page.locator(
        '[id="' + (await toggle.getAttribute("aria-controls")) + '"]',
      );
      await region
        .getByRole("status")
        .filter({ hasText: "Loading…" })
        .waitFor();
      // An in-flight read, repeated clicks and board polling cannot override disclosure state.
      await toggle.click();
      assert.equal(await toggle.getAttribute("aria-expanded"), "false");
      await toggle.click();
      await region.getByText("No related chats", { exact: true }).waitFor();
      releaseRelated();
      for (let index = 0; index < 3; index++) {
        await toggle.click();
        assert.equal(await toggle.getAttribute("aria-expanded"), "false");
        await toggle.click();
        assert.equal(await toggle.getAttribute("aria-expanded"), "true");
        await region.getByText("No related chats", { exact: true }).waitFor();
      }
      if (width >= 720) {
        await page.locator(".project-toggle").focus();
        await region.getByText("No related chats", { exact: true }).hover();
        assert.equal(
          await create.evaluate((el) => Number(getComputedStyle(el).opacity)),
          0,
          "Hovering the conversation area does not reveal the item action",
        );
      }
      await page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname ===
          "/api/project-plugins/project/kanban",
      );
      assert.equal(
        await toggle.getAttribute("aria-expanded"),
        "true",
        "Board refresh retains the expanded item",
      );
      const beforeDraft = { writes: writes.length, chats: chats.length };
      await itemRow.hover();
      await create.click();
      if (width >= 720)
        assert.equal(
          await toggle.getAttribute("aria-expanded"),
          "true",
          "The + action does not collapse the item",
        );
      const linkedHeader = page.locator(".kanban-reference-header");
      await linkedHeader.getByText("#12 Fix login", {exact:true}).waitFor();
      assert.equal(await draft.inputValue(), "");
      assert.equal(writes.length, beforeDraft.writes, "Opening an item draft does not create a chat");
      assert.equal(chats.length, beforeDraft.chats);
      await linkedHeader.getByRole("button", {name:"Remove reference to #12", exact:true}).click();
      await linkedHeader.waitFor({state:"detached"});
      await draft.fill("Ordinary first message");
      await Promise.all([serverSent("ordinary-created"), page.getByRole("button", {name:"Send message", exact:true}).click()]);
      assert.deepEqual(writes.at(-1).kanban_item_ids, []);
      assert.equal(chats.find(chat => chat.id === "ordinary-created").kanban_item_ids.length, 0);
      // The board's new-chat link also opens an unsaved draft and consumes its URL.
      const afterOrdinary = writes.length;
      await page.goto(workspaceURL + "?project=project&kanban_item=one&account=owner-123");
      await linkedHeader.getByText("#12 Fix login", {exact:true}).waitFor();
      assert.equal(writes.length, afterOrdinary);
      assert.equal(await linkedHeader.getByRole("button").count(), 1);
      await page.goto(workspaceURL + "?chat=initial");
      assert.equal(chats.length, beforeDraft.chats + 1, "Leaving without sending creates no item chat");
      await page.goto(workspaceURL + "?project=project&kanban_item=one&account=owner-123");
      await linkedHeader.getByText("#12 Fix login", {exact:true}).waitFor();
      assert.equal(await draft.inputValue(), "");
      await draft.fill("Solve this requirement");
      await Promise.all([serverSent("linked-chat"), page.getByRole("button", {name:"Send message", exact:true}).click()]);
      await page.waitForFunction(() => document.querySelector(".composer textarea").value === "");
      await linkedHeader.getByText("#12 Fix login", {exact:true}).waitFor();
      assert.equal(writes.at(-1).message, "Solve this requirement");
      assert.deepEqual(writes.at(-1).kanban_item_ids, ["one"], "The first send admits the selected item without changing its body");
      assert.equal(await linkedHeader.getByRole("button").count(), 0, "Established context cannot be removed");
      await draft.fill("Continue this discussion");
      await Promise.all([serverSent("linked-chat"), page.getByRole("button", {name:"Send message", exact:true}).click()]);
      assert.deepEqual(writes.at(-1).kanban_item_ids, []);
      if (width < 720)
        await page
          .getByRole("button", { name: "Open sidebar", exact: true })
          .click();
      // Expanded rows fetch the endpoint independently of the main chat list.
      if ((await toggle.getAttribute("aria-expanded")) !== "true")
        await toggle.click();
      await tree
        .locator(".nav-chat-title")
        .filter({ hasText: "New item chat" })
        .waitFor();
      const projectLabel = await page
        .locator(".project-toggle span")
        .boundingBox();
      const itemLabel = await tree
        .locator(".kanban-item-toggle > span")
        .first()
        .boundingBox();
      const chatLabel = await tree
        .locator(".nav-chat-title")
        .filter({ hasText: "New item chat" })
        .boundingBox();
      assert.ok(
        itemLabel.x > projectLabel.x && chatLabel.x > itemLabel.x,
        "Project, item and chat titles have progressively deeper indentation",
      );
      await page.screenshot({
        path: path.join(output, `workspace-${width}.png`),
        animations: "disabled",
      });
      await page.goto(workspaceURL + "?chat=linked-chat");
      await linkedHeader.getByText("#12 Fix login", {exact:true}).waitFor();
      if (width === 1280) {
        items[0].title = "Updated login requirement";
        await linkedHeader.getByText("#12 Updated login requirement", {exact:true}).waitFor();
        items[0].title = "Fix login";
      }
      await page.goto(workspaceURL + "?chat=initial");
      await page.locator(".kanban-reference-header").getByText("#13 " + longTitle, {exact:true}).waitFor();
      await draft.fill("Send #login");
      await menu.getByRole("option").filter({ hasText: "#12" }).waitFor();
      const sendButton = page.getByRole("button", {
        name: "Send message",
        exact: true,
      });
      // Keep focus in the composer until submission so blur cannot hide the bug.
      await sendButton.evaluate((button) => {
        button.addEventListener(
          "mousedown",
          (event) => event.preventDefault(),
          { once: true },
        );
      });
      await Promise.all([serverSent("initial"), sendButton.click()]).catch(
        (cause) => {
          throw new Error("Send must submit the draft with the picker open", {
            cause,
          });
        },
      );
      assert.equal(writes.at(-1).message, "Send #login");
      assert.deepEqual(writes.at(-1).kanban_item_ids, []);

      await draft.fill("Raw #12 and #999 are strings");
      await Promise.all([serverSent("initial"), sendButton.click()]);
      assert.equal(writes.at(-1).message, "Raw #12 and #999 are strings");
      assert.deepEqual(writes.at(-1).kanban_item_ids, []);

      await draft.fill("Choose #12");
      await menu.getByRole("option").filter({hasText:"#12"}).click();
      await Promise.all([serverSent("initial"),sendButton.click()]);
      assert.deepEqual(writes.at(-1).kanban_item_ids,["one"]);
      await draft.fill("Again #12 as text");
      assert.equal(await page.locator(".kanban-reference-chip button").count(),0);
      await Promise.all([serverSent("initial"),sendButton.click()]);
      assert.deepEqual(writes.at(-1).kanban_item_ids,[]);

      await page.goto(workspaceURL + "?chat=running-chat");
      await page.getByText("Initial message", { exact: true }).waitFor();
      await draft.fill("Steer #login");
      await menu.getByRole("option").filter({ hasText: "#12" }).waitFor();
      await Promise.all([
        serverSent("running-chat"),
        draft.press("Control+Enter"),
      ]).catch((cause) => {
        throw new Error(
          "Ctrl+Enter must steer the draft with the picker open",
          { cause },
        );
      });
      assert.equal(writes.at(-1).message, "Steer #login");
      assert.equal(writes.at(-1).delivery, "steer");
      assert.deepEqual(writes.at(-1).kanban_item_ids, []);
      await draft.fill("Choose #12");
      await menu.getByRole("option").filter({hasText:"#12"}).click();
      await Promise.all([serverSent("running-chat"),draft.press("Control+Enter")]);
      assert.deepEqual(writes.at(-1).kanban_item_ids,["one"]);
      assert.deepEqual(errors, []);
    } catch (error) {
      const page = context.pages()[0];
      if (page) {
        console.error("Kanban smoke failure", { width, desktop, url: page.url(), header: await page.locator(".kanban-reference-header").allTextContents() });
        await page.screenshot({path:path.join(output,"failure.png"),animations:"disabled"});
      }
      throw error;
    } finally {
      await context.close();
    }
  }
  console.log(
    deletionOnly
      ? "Deleting the last linked Kanban item clears the permanent chat label."
      : "Kanban reference selection, explicit send and steer, sidebar mode persistence, and related chats passed.",
  );
} finally {
  if (browser) await browser.close();
  for (const close of cleanup.reverse()) await close();
}
