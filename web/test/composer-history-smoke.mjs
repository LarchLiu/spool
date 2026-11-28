// Production composer keyboard behavior in Web and desktop shells.
// Run: sh tools/run.sh composer-history bun web/test/composer-history-smoke.mjs
import assert from "node:assert/strict";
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
const require = createRequire(
  path.join(
    process.env.SPOOL_NODE_MODULES || path.join(root, "web/node_modules"),
    "__composer_history__.cjs",
  ),
);
const { chromium } = require("playwright");
const cleanup = [];
const server = await createTestViteServer(
  { after: (fn) => cleanup.push(fn) },
  {
    configFile: false,
    root: path.join(root, "web"),
    plugins: [react(), mockDesktopNavigation()],
    server: { host: "127.0.0.1", port: 0 },
  },
);
const fixture = (id, messages) => ({
  id,
  title: id,
  project_id: "project",
  user_id: "owner",
  backend: "codex",
  status: "completed",
  updated_at: 1,
  permission_mode: "ask",
  turns: messages.map((message, index) => ({
    id: `${id}-${index}`,
    part_start: index * 2,
    input_end: index * 2 + 1,
    part_end: index * 2 + 2,
    status: "completed",
    started_at: index + 1,
  })),
  transcript: {
    parts: messages.flatMap((text) => [
      { role: "user", kind: "text", text },
      { role: "assistant", kind: "text", text: `Answer to ${text}` },
    ]),
  },
});
let browser;
try {
  await server.listen();
  browser = await chromium.launch({ channel: "chrome", headless: true });
  for (const desktop of [false, true]) {
    const context = await browser.newContext({
      viewport: { width: 1280, height: 800 },
      serviceWorkers: "block",
    });
    try {
      const page = await context.newPage();
      page.setDefaultTimeout(10000);
      const errors = [],
        submissions = [];
      let releaseCreation;
      let creationGate;
      let rejectMessage = false, messageGate, releaseMessage, createdCount = 0;
      const rejectedBodies = [];
      page.on("pageerror", (error) => errors.push(String(error)));
      await page.addInitScript((desktop) => {
        localStorage.setItem(
          "spool.ui-preferences.v1",
          JSON.stringify({ language: "en", theme: "light" }),
        );
        if (desktop) {
          window.spoolDesktop = true;
          window.mygo = { platform: "darwin" };
        }
        window.WebSocket = class extends EventTarget {
          readyState = 0;
          constructor() { super(); window.workspaceSocket = this; }
          send() {}
          close() {
            this.readyState = 3;
          }
        };
      }, desktop);
      const messages = [
        "Oldest input",
        "Two lines\nSecond line",
        "/review",
        "Latest input",
      ];
      const chats = [
        fixture("Chat A", messages),
        fixture("Chat B", ["Other conversation"]),
        {
          ...fixture("Read-only chat", ["Read-only conversation"]),
          project_id: "read-only",
          can_control: false,
        },
      ];
      const projects = [
        { id: "project", name: "Project" },
        { id: "other", name: "Other project" },
        { id: "read-only", name: "Read-only project", can_create: false },
      ];
      const publishNavigation = () => page.evaluate(data => window.workspaceSocket.onmessage({ data: JSON.stringify({ type: "navigation", data }) }), { projects, chats });
      await page.route("**/api/**", async (route) => {
        const request = route.request(),
          endpoint = new URL(request.url()).pathname;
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
        if (endpoint === "/api/login")
          return json({ user: { id: "owner", nickname: "Owner" }, csrf: "fixture" });
        if (endpoint === "/api/version") return json({ version: "fixture" });
        if (endpoint === "/api/profiles")
          return json({
            revision: 1,
            people: [{ id: "owner", nickname: "Owner" }],
          });
        if (endpoint === "/api/federation/agents") return json([]);
        if (endpoint === "/api/navigation")
          return json({
            projects,
            chats,
          });
        const commands = ["review", "reset"].map((name) => ({
          name,
          description: name,
          builtin: true,
          kind: "prompt",
        }));
        commands.push({ name: "resume", description: "resume", builtin: true, kind: "client" });
        if (endpoint === "/api/agents")
          return json([
            {
              backend: "codex",
              enabled: true,
              installed: true,
              catalog: { models: [], commands },
            },
          ]);
        if (endpoint === "/api/permissions")
          return json({
            backend: "codex",
            default: "ask",
            modes: [{ id: "ask", available: true }],
            commands,
          });
        if (endpoint === "/api/chats" && request.method() === "POST") {
          if (creationGate) await creationGate;
          const created = fixture(++createdCount === 1 ? "Created chat" : `Created ${createdCount}`, []);
          created.project_id = request.postDataJSON().project_id;
          chats.unshift(created);
          return json(created);
        }
        const chat = chats.find((chat) =>
          endpoint.startsWith(`/api/chats/${encodeURIComponent(chat.id)}`),
        );
        if (endpoint.endsWith("/messages") && request.method() === "POST") {
          if (messageGate) await messageGate;
          if (rejectMessage) {
            rejectedBodies.push(request.postData());
            return route.fulfill({ status: 409, contentType: "application/json", body: JSON.stringify({ error: "Draft rejected" }) });
          }
          const message = request.postDataJSON().message;
          submissions.push(message);
          Object.assign(chat, fixture(chat.id, [...messages, message]));
          chat.updated_at++;
          return json(chat);
        }
        if (endpoint.endsWith("/events"))
          return route.fulfill({
            contentType: "text/event-stream",
            body: `event: snapshot\ndata: ${JSON.stringify(chat)}\n\n`,
          });
        if (endpoint.endsWith("/workspace"))
          return json({ path: "/work", kind: "main", available: true });
        if (chat && endpoint === `/api/chats/${encodeURIComponent(chat.id)}`)
          return json(chat);
        return json({ path: ".", entries: [], truncated: false });
      });
      // The native shell consumes this account-cleanup navigation.
      await page.route("**/__desktop/remote-desktop-close", route => route.fulfill({ status: 204 }));
      await page.goto(
        `http://127.0.0.1:${server.httpServer.address().port}/?chat=${encodeURIComponent(chats[0].id)}`,
      );
      const composer = page.locator("#chat-message");
      await page.getByText("Answer to Latest input", { exact: true }).waitFor();
      const expectFocus = () =>
        page.waitForFunction(
          () =>
            document.activeElement === document.getElementById("chat-message"),
        );
      const expectValue = async (expected) => {
        try {
          await page.waitForFunction(expected => document.getElementById("chat-message")?.value === expected, expected);
        } catch (error) {
          throw new Error(`Expected ${JSON.stringify(expected)}, got ${JSON.stringify(await composer.inputValue())}`, { cause: error });
        }
      };
      const caret = (start, end = start) =>
        composer.evaluate(
          (element, [start, end]) => element.setSelectionRange(start, end),
          [start, end],
        );
      const expectCaretAtEnd = async () => {
        const selection = await composer.evaluate((element) => ({
          start: element.selectionStart,
          end: element.selectionEnd,
          length: element.value.length,
        }));
        assert.deepEqual(
          [selection.start, selection.end],
          [selection.length, selection.length],
        );
      };

      await expectFocus();
      await page.keyboard.insertText("Ready to type");
      await expectValue("Ready to type");

      // Walk back without wrapping and forward to the original draft/selection.
      await composer.fill("Unsent draft");
      await caret(4);
      for (const expected of [...messages].reverse()) {
        // Multiline inputs keep normal arrow movement until the text boundary.
        if ((await composer.inputValue()).includes("\n")) await caret(0);
        await composer.press("ArrowUp");
        await expectValue(expected);
        await expectCaretAtEnd();
      }
      await caret(3);
      await composer.press("ArrowUp");
      await expectValue(messages[0]);
      await expectCaretAtEnd();
      for (const expected of [...messages.slice(1), "Unsent draft"]) {
        await caret((await composer.inputValue()).length);
        await composer.press("ArrowDown");
        await expectValue(expected);
        if (expected !== "Unsent draft") await expectCaretAtEnd();
      }
      assert.deepEqual(
        await composer.evaluate((element) => [
          element.selectionStart,
          element.selectionEnd,
        ]),
        [4, 4],
      );
      await composer.press("ArrowDown");
      await expectValue("Unsent draft");
      await composer.fill("");
      await composer.press("ArrowUp");
      await expectValue("Latest input");
      await composer.press("ArrowDown");
      await expectValue("");

      // Editing a recalled message starts a new draft and preserves the edit.
      await composer.press("ArrowUp");
      await expectCaretAtEnd();
      await composer.press("!");
      await composer.press("ArrowDown");
      await expectValue("Latest input!");
      await composer.press("ArrowUp");
      await expectValue("Latest input");
      await composer.press("ArrowDown");
      await expectValue("Latest input!");

      // Cursor movement, selection, modifiers and IME leave the text intact.
      for (const text of [
        "First line\nLast line",
        "Wrapped words ".repeat(100),
      ]) {
        await composer.fill(text);
        await composer.press("ArrowUp");
        await expectValue(text);
        await composer.press("ArrowDown");
        await expectValue(text);
      }
      await composer.fill("Selection");
      await caret(0, 4);
      await composer.press("ArrowUp");
      await expectValue("Selection");
      for (const shortcut of [
        "Shift+ArrowUp",
        "Alt+ArrowUp",
        "Control+ArrowUp",
        "Meta+ArrowUp",
      ]) {
        await caret(0);
        await composer.press(shortcut);
        await expectValue("Selection");
      }
      await composer.fill("");
      for (const extra of [{ isComposing: true }, { keyCode: 229 }]) {
        await composer.evaluate(
          (element, extra) =>
            element.dispatchEvent(
              new KeyboardEvent("keydown", {
                key: "ArrowUp",
                bubbles: true,
                ...extra,
              }),
            ),
          extra,
        );
        await expectValue("");
      }

      // Slash menu navigation takes priority; recalled commands keep browsing.
      await composer.fill("/");
      await page.locator("#slash-command-menu").waitFor();
      await composer.press("ArrowDown");
      await expectValue("/");
      assert.equal(await composer.getAttribute("aria-activedescendant"), "slash-command-1");
      await composer.fill("");
      await composer.press("ArrowUp");
      await composer.press("ArrowUp");
      await expectValue("/review");
      assert.equal(await composer.getAttribute("aria-expanded"), "false");
      await composer.press("ArrowUp");
      await expectValue(messages[1]);

      const sendMessage = page.getByRole("button", { name: "Send message", exact: true });
      const waitUntilSendable = () => page.waitForFunction(() => {
        const send = document.querySelector('button.send[aria-label="Send message"]');
        return send && !send.disabled;
      });
      // Sending a recalled input resets browsing; chat navigation resets scope.
      await composer.fill("");
      await composer.press("ArrowUp");
      await waitUntilSendable();
      const accepted = page.waitForResponse((response) =>
        new URL(response.url()).pathname.endsWith("/messages"),
      );
      await composer.press("Enter");
      await accepted;
      await expectValue("");
      await composer.press("ArrowUp");
      await expectValue("Latest input");
      assert.deepEqual(submissions, ["Latest input"]);
      await page
        .locator(".nav-chat")
        .filter({ hasText: "Chat B" })
        .first()
        .click();
      await page
        .getByText("Answer to Other conversation", { exact: true })
        .waitFor();
      await expectFocus();
      await page.keyboard.insertText("Switched chat draft");
      await expectValue("Switched chat draft");
      await composer.fill("");
      await composer.press("ArrowUp");
      await expectValue("Other conversation");
      await composer.press("ArrowDown");
      await expectValue("");

      const openChat = async (name) => {
        await page.locator(".nav-chat-open").filter({ hasText: name }).first().click();
        await expectFocus();
      };
      // Existing conversations retain exact text and live attachment previews.
      await openChat("Chat A");
      await expectValue("Latest input");
      const savedText = "  Unsent message\nWith trailing spaces  \n";
      await composer.fill(savedText);
      await page.locator('input[type="file"][aria-label="Add files or images"]').setInputFiles({
        name: "draft-image.png", mimeType: "image/png",
        buffer: Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aT1sAAAAASUVORK5CYII=", "base64"),
      });
      await page.locator(".composer-attachments").getByRole("button", { name: "Preview draft-image.png", exact: true }).waitFor();
      await openChat("Chat B");
      await expectValue("");
      assert.equal(await page.locator(".composer-attachments").count(), 0);
      await composer.fill("Independent B draft");
      await openChat("Chat A");
      await expectValue(savedText);
      await page.waitForFunction(() => document.querySelector(".composer-attachments img")?.naturalWidth === 1);
      const cachedAttachmentURL = await page.locator(".composer-attachments img").getAttribute("src");
      await openChat("Chat B");
      await expectValue("Independent B draft");
      await composer.fill("");
      await openChat("Chat A");
      await openChat("Chat B");
      await expectValue("");

      // The project's new-chat draft survives repeated opens and navigation.
      let newDraft = "";
      for (const draft of ["First new draft", "Second new draft"]) {
        await page
          .getByRole("button", { name: "New chat in Project", exact: true })
          .click();
        await expectFocus();
        await expectValue(newDraft);
        await composer.fill(draft);
        await expectValue(draft);
        newDraft = draft;
      }
      await openChat("Chat A");
      await expectValue(savedText);
      await page.getByRole("button", { name: "New chat in Project", exact: true }).click();
      await expectValue(newDraft);
      await page.getByRole("button", { name: "New chat in Other project", exact: true }).click();
      await expectValue("");
      await composer.fill("Other project's draft");
      await page.getByRole("button", { name: "New chat in Project", exact: true }).click();
      await expectValue(newDraft);
      await page.getByRole("button", { name: "New chat in Other project", exact: true }).click();
      await expectValue("Other project's draft");

      // Assigning the first chat ID keeps text typed while creation is pending.
      await page.getByRole("button", { name: "New chat in Project", exact: true }).click();
      await composer.fill("First message");
      await waitUntilSendable();
      creationGate = new Promise(resolve => { releaseCreation = resolve; });
      const creating = page.waitForRequest(request => new URL(request.url()).pathname === "/api/chats" && request.method() === "POST");
      await composer.press("Enter");
      await creating;
      await expectValue("");
      await composer.fill("Newer draft during first send");
      const firstSent = page.waitForResponse(response => new URL(response.url()).pathname.endsWith("/messages"));
      releaseCreation();
      await firstSent;
      await expectValue("Newer draft during first send");
      await openChat("Chat B");
      await expectValue("");
      await openChat("Created chat");
      await expectValue("Newer draft during first send");
      await page.getByRole("button", { name: "New chat in Project", exact: true }).click();
      await expectValue("");
      await openChat("Created chat");
      await expectValue("Newer draft during first send");
      rejectMessage = true;
      await composer.fill("  Failed send draft  ");
      await sendMessage.click();
      await page.getByRole("alert").filter({ hasText: "Draft rejected" }).waitFor();
      await expectValue("  Failed send draft  ");
      await openChat("Chat B");
      await openChat("Created chat");
      await expectValue("  Failed send draft  ");

      const imageInput = page.locator('input[type="file"][aria-label="Add files or images"]');
      const image = Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aT1sAAAAASUVORK5CYII=", "base64");
      const pauseMessage = () => {
        messageGate = new Promise(resolve => { releaseMessage = resolve; });
        return page.waitForRequest(request => request.method() === "POST" && new URL(request.url()).pathname.endsWith("/messages"));
      };
      const finishMessage = async () => {
        const replied = page.waitForResponse(response => new URL(response.url()).pathname.endsWith("/messages"));
        releaseMessage(); messageGate = undefined;
        await replied;
      };
      const imageLoaded = () => page.waitForFunction(() => document.querySelector(".composer-attachments img")?.naturalWidth === 1);
      const exact = "  Rejected image\nwith trailing spaces  \n";
      for (const newer of [false, true]) {
        await composer.fill(exact);
        await imageInput.setInputFiles({ name: "retry.png", mimeType: "image/png", buffer: image });
        await imageLoaded();
        await waitUntilSendable();
        const uploadStarted = pauseMessage();
        await sendMessage.click();
        await uploadStarted;
        await expectValue("");
        if (newer) await composer.fill("Newer input in the origin");
        await openChat("Chat B");
        await composer.fill("Keep B independent");
        await finishMessage();
        await expectValue("Keep B independent");
        await openChat("Created chat");
        if (newer) {
          await expectValue("Newer input in the origin");
          const edit = page.getByRole("button", { name: "Edit message", exact: true });
          await edit.waitFor();
          assert.equal(await edit.isEnabled(), false);
          await composer.fill("");
          await edit.click();
        }
        await expectValue(exact);
        await imageLoaded();
        await page.getByRole("button", { name: "Remove retry.png", exact: true }).click();
        assert.match(rejectedBodies.at(-1), /filename="retry.png"/);
      }
      // If creation completed in the background, the project draft never adopted its ID.
      await page.getByRole("button", { name: "New chat in Project", exact: true }).click();
      await composer.fill("  Background first message\n");
      await waitUntilSendable();
      creationGate = new Promise(resolve => { releaseCreation = resolve; });
      const backgroundCreating = page.waitForRequest(request => new URL(request.url()).pathname === "/api/chats" && request.method() === "POST");
      const backgroundSending = pauseMessage();
      await composer.press("Enter");
      await backgroundCreating;
      await openChat("Chat B");
      releaseCreation(); creationGate = undefined;
      await backgroundSending;
      await finishMessage();
      await expectValue("Keep B independent");
      await page.getByRole("button", { name: "New chat in Project", exact: true }).click();
      await expectValue("  Background first message\n");
      await openChat("Created 2");
      await expectValue("");

      // A navigation command consumes only its origin; the destination's draft stays put.
      await composer.fill("/resume Chat B");
      await sendMessage.click();
      await expectValue("Keep B independent");
      await openChat("Created 2");
      await expectValue("");

      // An authoritative removal prunes inactive drafts and revokes only their URLs.
      const removed = fixture("Removed chat", []);
      chats.push(removed);
      await publishNavigation();
      await openChat(removed.id);
      await composer.fill("Draft for removed chat");
      await imageInput.setInputFiles({ name: "removed.png", mimeType: "image/png", buffer: image });
      await imageLoaded();
      const removedURL = await page.locator(".composer-attachments img").getAttribute("src");
      await openChat("Chat B");
      chats.splice(chats.indexOf(removed), 1);
      await publishNavigation();
      await page.waitForFunction(url => fetch(url).then(() => false, () => true), removedURL);
      assert.equal(await page.evaluate(url => fetch(url).then(response => response.ok), cachedAttachmentURL), true);

      // The global count bound evicts the oldest unopened draft, including its image URL.
      const overflow = Array.from({ length: 32 }, (_, i) => fixture(`Overflow-${String(i).padStart(2, "0")}`, []));
      for (const [index, item] of overflow.entries()) {
        item.updated_at = 100 + index;
        chats.push(item);
        await publishNavigation();
        await openChat(item.id);
        await composer.fill(`Draft for ${item.id}`);
      }
      await page.waitForFunction(url => fetch(url).then(() => false, () => true), cachedAttachmentURL);
      await expectValue("Draft for Overflow-31");
      chats.splice(chats.length - overflow.length, overflow.length);
      await publishNavigation();

      await page
        .locator(".nav-chat-open")
        .filter({ hasText: "Read-only chat" })
        .first()
        .click();
      await page
        .getByText("Answer to Read-only conversation", { exact: true })
        .waitFor();
      assert.equal(await composer.isDisabled(), true);
      assert.equal(
        await composer.evaluate(element => document.activeElement === element),
        false,
      );
      await page.keyboard.insertText("Cannot edit");
      await expectValue("");

      // Expiring an account clears both active and cached drafts and blob URLs.
      await openChat("Chat A");
      await imageInput.setInputFiles({ name: "expire.png", mimeType: "image/png", buffer: image });
      await imageLoaded();
      const expiredURL = await page.locator(".composer-attachments img").getAttribute("src");
      await page.getByRole("button", { name: "New chat in Other project", exact: true }).click();
      await composer.fill("Account-owned local draft");
      await page.evaluate(() => window.dispatchEvent(new Event("auth-expired")));
      if (desktop) await page.locator(".desktop-server-welcome").getByRole("button", { name: "Sign in", exact: true }).click();
      await page.getByRole("textbox", { name: "Username", exact: true }).fill("owner");
      await page.getByLabel("Password", { exact: true }).fill("fixture-password");
      await page.getByRole("button", { name: "Enter workspace", exact: true }).click();
      await openChat("Chat A");
      await expectValue("");
      assert.equal(await page.locator(".composer-attachments").count(), 0);
      assert.equal(await page.evaluate(url => fetch(url).then(() => false, () => true), expiredURL), true);
      await openChat("Created chat");
      await expectValue("");
      await page.getByRole("button", { name: "New chat in Other project", exact: true }).click();
      await expectValue("");
      assert.deepEqual(errors, []);
      console.log({
        shell: desktop ? "desktop" : "web",
        historyRecall: true,
        historyCaretAtEnd: true,
        draftRestored: true,
        perChatDrafts: true,
        attachmentDrafts: true,
        perProjectNewChatDrafts: true,
        firstSendDraftAdoption: true,
        failedSendDraftRestored: true,
        expiredAccountDraftsCleared: true,
        editing: true,
        cursorAndIME: true,
        slashMenu: true,
        sendAndNavigation: true,
        navigationFocus: true,
        repeatedNewDraftFocus: true,
        readOnlyUnfocused: true,
      });
    } finally {
      await context.close();
    }
  }
} finally {
  if (browser) await browser.close();
  for (const dispose of cleanup.reverse()) await dispose();
}
