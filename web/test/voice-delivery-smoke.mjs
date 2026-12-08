// 在实际 App 中使用模拟麦克风和 API 验证录音、重试及排队编辑。
import assert from "node:assert/strict";
import { mkdir } from "node:fs/promises";
import { createRequire } from "node:module";
import path from "node:path";
import { fileURLToPath } from "node:url";
import react from "@vitejs/plugin-react";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import { createTestViteServer, mockDesktopNavigation } from "./vite-fixture.mjs";

requireRunTemp();
const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../..");
const require = createRequire(path.join(process.env.SPOOL_NODE_MODULES || path.join(root, "web/node_modules"), "__voice_delivery__.cjs"));
const { chromium } = require("playwright");
const screenshotDir = process.argv.includes("--screenshots") ? path.join(root, "build/artifacts/voice-composer") : null;
const cleanup = [];
const server = await createTestViteServer({ after: fn => cleanup.push(fn) }, {
  configFile: false,
  root: path.join(root, "web"),
  plugins: [react(), mockDesktopNavigation()],
  server: { host: "127.0.0.1", port: 0 },
});
let browser;
let stage = "启动浏览器";
const gates = [];

function requestGate() {
  let entered, release;
  const started = new Promise(resolve => { entered = resolve; });
  const result = new Promise(resolve => { release = resolve; });
  return { entered, started, release, result };
}

function fixture(id, title, running) {
  return {
    id, title, project_id: "project", user_id: "owner", backend: "codex",
    can_control: true, status: running ? "running" : "ready", permission_mode: "ask", updated_at: 1,
    transcript: { parts: running ? [{ role: "user", kind: "text", text: "A turn is running" }] : [] },
    turns: running ? [{ id: "turn", status: "running", started_at: Date.now(), part_start: 0, input_end: 1, part_end: 1 }] : [],
  };
}

try {
  await server.listen();
  browser = await chromium.launch({ channel: "chrome", headless: true });
  const desktop = process.argv.includes("--desktop");
  const page = await browser.newPage({ viewport: { width: 1280, height: 800 }, deviceScaleFactor: screenshotDir ? 2 : 1, serviceWorkers: "block" });
  if (desktop) await page.route("**/__desktop/meeting?*", async route => {
    const request = route.request();
    await route.fulfill({ status: 204 });
    await request.frame().evaluate(id => {
      window.dispatchEvent(new CustomEvent("spool:meeting-reply", { detail: { id, snapshot: { supported: false } } }));
    }, new URL(request.url()).searchParams.get("id"));
  });
  if (screenshotDir) await mkdir(screenshotDir, { recursive: true });
  const capture = async (name) => {
    if (!screenshotDir) return;
    await page.evaluate(() => document.fonts.ready);
    await page.locator("form.composer").screenshot({ path: path.join(screenshotDir, `web-${name}.png`), animations: "disabled", caret: "hide" });
  };
  page.setDefaultTimeout(10_000);
  const errors = [];
  page.on("pageerror", error => errors.push(String(error)));
  page.on("console", message => { if (message.type() === "error" && message.text().includes("Spool rendering failed")) errors.push(message.text()); });
  await page.addInitScript(desktop => {
    localStorage.setItem("spool.ui-preferences.v1", JSON.stringify({ language: "en", theme: "light" }));
    if (desktop) {
      window.spoolDesktop = true;
      window.mygo = { platform: "darwin" };
    }
    window.WebSocket = class extends EventTarget {
      readyState = 0;
      send() {}
      close() { this.readyState = 3; }
    };
    const createObjectURL = URL.createObjectURL.bind(URL);
    window.__voiceURLs = [];
    URL.createObjectURL = blob => {
      const url = createObjectURL(blob);
      if (blob.type === "audio/wav") window.__voiceURLs.push(url);
      return url;
    };
    const mic = window.__mic = { asks: 0, stopped: 0, contexts: 0, processor: null, grant: null };
    navigator.mediaDevices.getUserMedia = () => {
      mic.asks++;
      return new Promise(resolve => {
        mic.grant = () => {
          mic.grant = null;
          resolve({ getTracks: () => [{ stop: () => { mic.stopped++; } }] });
        };
      });
    };
    window.AudioContext = class {
      state = "running";
      sampleRate = 16000;
      destination = {};
      constructor() { mic.contexts++; }
      createMediaStreamSource() { return { connect() {}, disconnect() {} }; }
      createScriptProcessor() {
        return mic.processor = { connect() {}, disconnect() {}, onaudioprocess: null };
      }
      createGain() { return { gain: {}, connect() {}, disconnect() {} }; }
      async close() { this.state = "closed"; }
    };
  }, desktop);

  const chats = {
    "chat-A": fixture("chat-A", "Chat A", true),
    "chat-B": fixture("chat-B", "Chat B", false),
  };
  const audio = { id: "voice-1", url: "/api/chats/chat-A/voice?id=voice-1", media_type: "audio/wav", size: 16044, duration_ms: 500, waveform: [25, 50, 75] };
  const storedAudio = { ...audio, url: "/api/chats/chat-B/voice?id=voice-1", size: 160044, duration_ms: 5000 };
  chats["chat-B"].transcript.parts = [{ role: "user", kind: "text", text: "Saved transcript", voice: storedAudio }];
  chats["chat-B"].turns = [{ id: "saved-turn", status: "completed", started_at: 1, part_start: 0, input_end: 1, part_end: 1 }];
  const deleted = { id: "deleted", number: 12, title: "Deleted card", unavailable: true };
  const replacement = { id: "replacement", number: 13, title: "Available card" };
  const uploads = [], edits = [], creations = [];
  const holdRequest = () => {
    const gate = requestGate();
    gates.push(gate);
    return gate;
  };
  let createGate, uploadGate, owner = "owner";
  let allowPlayback = true, deniedPlayback = 0;
  const user = () => ({ id: owner, nickname: owner === "owner" ? "Owner" : "Other user" });
  await page.route("**/api/**", async route => {
    const request = route.request(), { pathname } = new URL(request.url());
    const json = (value, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(value) });
    if (pathname === "/api/me") return json({ user: user(), csrf: "fixture" });
    if (pathname === "/api/login") {
      owner = request.postDataJSON().username;
      return json({ user: user(), csrf: "fixture-new" });
    }
    if (pathname === "/api/version") return json({ version: "fixture" });
    if (pathname === "/api/profiles") return json({ revision: 1, people: [user()] });
    if (pathname === "/api/navigation") return json({ projects: [{ id: "project", name: "Project", can_create: true }], chats: Object.values(chats).filter(chat => chat.user_id === owner) });
    if (pathname === "/api/chats" && request.method() === "POST") {
      const index = creations.push(request.postDataJSON());
      const chat = fixture(`created-${index}`, `Created ${index}`, false);
      chat.user_id = owner;
      const gate = createGate;
      createGate = null;
      gate?.entered();
      await gate?.result;
      chats[chat.id] = chat;
      return json(chat, 201);
    }
    if (pathname === "/api/federation/agents" || pathname === "/api/remote-calls") return json([]);
    if (pathname === "/api/agents") return json(["codex", "claude"].map(backend => ({ backend, enabled: true, installed: true, catalog: { models: [] } })));
    if (pathname === "/api/permissions") return json({ backend: new URL(request.url()).searchParams.get("backend") || "codex", default: "ask", modes: [{ id: "ask", available: true }] });
    if (pathname === "/api/asr") return json({ enabled: true, installed: true, ready: true, max_duration_ms: 120000, max_bytes: 4194304 });
    if (pathname === "/api/project-plugins/project/kanban") {
      const query = new URL(request.url()).searchParams.get("search");
      return json({ collections: [], items: query === "#13" ? [replacement] : [], next_cursor: "" });
    }
    const match = /^\/api\/chats\/([^/]+)(?:\/([^/]+))?$/.exec(pathname);
    if (!match || !chats[match[1]]) return json({ path: ".", entries: [], truncated: false });
    const chat = chats[match[1]], action = match[2];
    if (!action) return json(chat);
    if (action === "events") return route.fulfill({ contentType: "text/event-stream", body: `event: snapshot\ndata: ${JSON.stringify(chat)}\n\n` });
    if (action === "voice") {
      assert.equal(new URL(request.url()).searchParams.get("id"), audio.id);
      if (chat.id === "chat-B") {
        if (!allowPlayback) {
          deniedPlayback++;
          return json({ error: "Access revoked" }, 403);
        }
        const wav = Buffer.alloc(storedAudio.size);
        uploads[0].bytes.copy(wav, 0, 0, 44);
        wav.writeUInt32LE(wav.length - 8, 4);
        wav.writeUInt32LE(wav.length - 44, 40);
        return route.fulfill({ contentType: "audio/wav", headers: { "Cache-Control": "private, no-store" }, body: wav });
      }
      return route.fulfill({ contentType: "audio/wav", body: uploads.at(-1).bytes });
    }
    if (action === "workspace") return json({ path: "/work", kind: "main", available: true });
    if (action === "messages" && request.method() === "POST") {
      const form = await new Response(request.postDataBuffer(), { headers: { "Content-Type": request.headers()["content-type"] } }).formData();
      const voice = form.get("voice");
      const client = form.get("client_message_id");
      uploads.push({ chat: chat.id, message: form.get("message"), delivery: form.get("delivery"),
        backend: form.get("backend"), client, bytes: Buffer.from(await voice.arrayBuffer()),
        files: await Promise.all(form.getAll("files").map(async file => [file.name, await file.text()])) });
      const gate = uploadGate;
      uploadGate = null;
      gate?.entered();
      const status = await gate?.result;
      if (status === 401) return json({ error: "Previous account signed out" }, 401);
      if (status === 503 || uploads.length === 1) return json({ error: "Voice transcription is busy; try again shortly", code: "asr_busy" }, 503);
      chat.updated_at++;
      if (!chat.id.startsWith("created-")) {
        chat.queued_messages = [{ id: "queued", client_message_id: client, message: `${form.get("message")}\nOriginal transcript`,
          voice: audio, attachments: ["context.txt"], created_at: 2, kanban_item_ids: [deleted.id],
          send_error: "Kanban item #12 is unavailable in this project" }];
      } else {
        chat.transcript.parts = [{ role: "user", kind: "text", text: `${form.get("message")}\nNew chat transcript`, client_message_id: client,
          voice: { ...audio, url: `/api/chats/${chat.id}/voice?id=voice-1` } }];
        chat.turns = [{ id: `turn-${chat.id}`, status: "completed", started_at: 1, part_start: 0, input_end: 1, part_end: 1 }];
      }
      return json(chat, 202);
    }
    if (action === "queue" && request.method() === "POST") {
      const payload = request.postDataJSON();
      if (payload.id !== "queued") return json({ error: "Unexpected queue request" }, 400);
      const entry = chat.queued_messages[0];
      if (payload.action === "voice_draft") return json({ message: entry.message, can_select: true,
        items: entry.kanban_item_ids.map(id => id === deleted.id ? deleted : replacement) });
      if (payload.action !== "edit_voice") return json({ error: "Unexpected queue request" }, 400);
      edits.push(payload);
      const ids = payload.kanban_item_ids ?? entry.kanban_item_ids;
      if (ids.includes(deleted.id)) return json({ error: "Kanban item #12 is unavailable in this project" }, 400);
      entry.message = payload.message;
      entry.kanban_item_ids = ids;
      delete entry.send_error;
      chat.updated_at++;
      return json(chat);
    }
    return json({ path: ".", entries: [], truncated: false });
  });

  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/?chat=chat-A`);
  const openChat = title => page.locator(".nav-chat-open").filter({ hasText: title }).first().click();
  const toVoice = page.getByRole("button", { name: "Switch to voice input" });
  const toText = page.getByRole("button", { name: "Switch to text input" });
  const sendControl = page.locator("form.composer .composer-actions");
  const record = sendControl.getByRole("button", { name: "Start voice recording" });
  const finish = sendControl.getByRole("button", { name: "Finish voice recording" });
  const finishArea = page.locator(".composer-voice-input").getByRole("button", { name: "Finish voice recording" });
  const sendVoice = page.getByRole("button", { name: "Send voice message" });
  const preview = page.getByRole("group", { name: "Recorded voice message" });
  const bar = page.getByRole("region", { name: "Voice recording" });
  const composer = page.locator("#chat-message");
  const holdArea = page.getByRole("button", { name: "Hold to record", exact: true });
  const composerBox = page.locator("form.composer");
  const checkComposerHeight = async (expected) => {
    assert.equal((await composerBox.boundingBox()).height, expected);
  };
  const pressRecord = async (target = record) => {
    const { x, y, width, height } = await target.boundingBox();
    await page.mouse.move(x + width / 2, y + height / 2);
    await page.mouse.down();
  };
  const giveSamples = () => page.evaluate(() => {
    for (const amplitude of [.04,.07,.12,.25,.44,.32,.2,.1,.07,.13,.21,.36,.23,.5,.32,.17,.08,.1,.26,.35,.22,.17,.09,.04]) {
      const samples = Float32Array.from({ length: 2048 }, (_, i) => amplitude * Math.sin(i * .132));
      window.__mic.processor.onaudioprocess({ inputBuffer: { getChannelData: () => samples } });
    }
  });
  stage = "在权限请求完成前松手";
  await page.getByText("A turn is running", { exact: true }).waitFor();
  await capture("idle");
  const desktopComposerHeight = (await composerBox.boundingBox()).height;
  await toVoice.click();
  await holdArea.waitFor();
  await checkComposerHeight(desktopComposerHeight);
  await capture("voice-mode");
  await pressRecord(holdArea);
  await page.waitForFunction(() => window.__mic.asks === 1);
  await page.mouse.up();
  await record.waitFor();
  assert.equal(await preview.count(), 0);
  await openChat("Chat B");
  await composer.fill("Draft in B");
  await page.evaluate(() => window.__mic.grant());
  await page.waitForFunction(() => window.__mic.stopped === 1);
  assert.equal(await page.evaluate(() => window.__mic.contexts), 0);
  assert.equal(await bar.count(), 0);
  assert.equal(uploads.length, 0);

  stage = "录音及跨对话重试";
  await openChat("Chat A");
  await composer.fill("Typed context");
  await page.locator('input[type="file"][aria-label="Add files or images"]').setInputFiles({ name: "context.txt", mimeType: "text/plain", buffer: Buffer.from("file contents") });
  await page.getByText("context.txt", { exact: true }).waitFor();
  const send = page.locator("form.composer .composer-actions").getByRole("button", { name: "Send message", exact: true });
  await send.evaluate(button => { window.__composerSend = button; });
  const toggleBeforeAttachments = await toVoice.evaluate(button => {
    const add = button.parentElement.querySelector(".attachment-add");
    return !!(button.compareDocumentPosition(add) & Node.DOCUMENT_POSITION_FOLLOWING);
  });
  assert.equal(toggleBeforeAttachments, true);
  await toVoice.click();
  assert.equal(await composer.count(), 0);
  await record.waitFor();
  await pressRecord();
  await page.waitForFunction(() => window.__mic.asks === 2);
  await page.evaluate(() => window.__mic.grant());
  await bar.waitFor();
  await giveSamples();
  if (screenshotDir) await page.getByRole("timer").filter({ hasText: "0:03 / 2:00" }).waitFor();
  await capture("recording");
  await page.mouse.up();
  await preview.waitFor();
  await capture("recorded");
  assert.equal(uploads.length, 0);
  assert.equal(await sendVoice.count(), 1);
  assert.equal(await sendVoice.evaluate(button => button === window.__composerSend), true);
  await toText.click();
  assert.equal(await composer.inputValue(), "Typed context");
  assert.equal(await preview.count(), 1);
  await composer.fill("Typed context, edited after recording");
  await sendVoice.click();
  const retry = page.getByRole("button", { name: "Retry", exact: true });
  await retry.waitFor();
  assert.equal(await page.evaluate(() => window.__mic.stopped), 2);
  assert.equal(uploads.length, 1);
  assert.equal(uploads[0].bytes.subarray(0, 4).toString(), "RIFF");
  assert.deepEqual(uploads[0].files, [["context.txt", "file contents"]]);
  assert.equal(uploads[0].message, "Typed context, edited after recording");
  assert.equal(uploads[0].delivery, "queue");
  await composer.fill("New draft in A");
  await openChat("Chat B");
  assert.equal(await composer.inputValue(), "Draft in B");
  assert.equal(await retry.count(), 0);
  await openChat("Chat A");
  await retry.click();
  const queue = page.locator('[data-queue-id="queued"]');
  await queue.waitFor();
  assert.equal(uploads.length, 2);
  assert.equal(uploads[1].chat, "chat-A");
  assert.deepEqual(uploads[1].bytes, uploads[0].bytes);
  assert.deepEqual(uploads[1].files, uploads[0].files);
  assert.equal(uploads[1].message, "Typed context, edited after recording");
  assert.ok(uploads[0].client);
  assert.equal(uploads[1].client, uploads[0].client);
  assert.equal(await composer.inputValue(), "New draft in A");

  stage = "原位编辑排队语音";
  const openEditor = async () => {
    await queue.getByRole("button", { name: "Queued message actions" }).click();
    await page.getByRole("menuitem", { name: "Edit message" }).click();
  };
  await openEditor();
  const dialog = page.getByRole("dialog", { name: "Edit message" });
  const editor = dialog.getByRole("textbox", { name: "Message", exact: true });
  assert.equal(await editor.inputValue(), "Typed context, edited after recording\nOriginal transcript");
  await editor.fill("Canceled correction");
  await dialog.getByRole("button", { name: "Cancel", exact: true }).click();
  await editor.waitFor({ state: "detached" });
  assert.equal(edits.length, 0);
  assert.equal(await queue.count(), 1);
  await openEditor();
  await dialog.getByText("#12 Deleted card (Unavailable)", { exact: true }).waitFor();
  const corrected = "Corrected transcript references #12 and #13 as text";
  await editor.fill(corrected);
  const saveEditor = dialog.getByRole("button", { name: "Save", exact: true });
  await saveEditor.click();
  await dialog.getByRole("alert").getByText("Kanban item #12 is unavailable in this project").waitFor();
  await dialog.getByRole("button", { name: "Remove reference to #12" }).click();
  await saveEditor.click();
  await editor.waitFor({ state: "detached" });
  await queue.getByText(corrected, { exact: true }).waitFor();
  await queue.getByRole("button", { name: "Steer", exact: true }).waitFor();
  await openEditor();
  await dialog.getByRole("button", { name: "Search items", exact: true }).click();
  await dialog.getByRole("searchbox", { name: "Search items" }).fill("#13");
  await dialog.getByRole("button", { name: "#13 Available card" }).click();
  await dialog.getByRole("button", { name: "Remove reference to #13" }).waitFor();
  await saveEditor.click();
  await editor.waitFor({ state: "detached" });
  assert.deepEqual(edits, [
    { id: "queued", action: "edit_voice", message: corrected },
    { id: "queued", action: "edit_voice", message: corrected, kanban_item_ids: [] },
    { id: "queued", action: "edit_voice", message: corrected, kanban_item_ids: [replacement.id] },
  ]);
  assert.equal(await queue.getByTitle("Voice message", { exact: true }).count(), 1);
  assert.equal(await queue.getByRole("img", { name: "Attachments: context.txt" }).count(), 1);
  assert.equal(await composer.inputValue(), "New draft in A");

  stage = "用上方录音区的键盘操作录音，取消后回到录音键";
  await toVoice.click();
  await holdArea.press("Enter");
  await page.waitForFunction(() => window.__mic.asks === 3);
  await page.evaluate(() => window.__mic.grant());
  await page.waitForFunction(() => window.__mic.contexts === 2 && !!window.__mic.processor?.onaudioprocess);
  await finishArea.waitFor();
  await giveSamples();
  assert.equal(await finishArea.evaluate(button => button === document.activeElement), true);
  await page.keyboard.down("Enter");
  await preview.waitFor();
  await page.keyboard.down("Enter");
  await page.keyboard.up("Enter");
  assert.equal(uploads.length, 2);
  await sendVoice.press("Escape");
  await record.waitFor();
  assert.equal(await preview.count(), 0);
  assert.equal(uploads.length, 2);
  await toText.click();
  assert.equal(await composer.inputValue(), "New draft in A");

  stage = "移动触摸松开、取消及切换会话";
  const touch = await page.context().newCDPSession(page);
  await touch.send("Emulation.setTouchEmulationEnabled", { enabled: true, maxTouchPoints: 1 });
  await page.setViewportSize({ width: 390, height: 780 });
  await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
  const phoneComposerHeight = (await composerBox.boundingBox()).height;
  await toVoice.click();
  for (const [request, end] of [[4, "touchCancel"], [5, "touchEnd"]]) {
    await holdArea.waitFor();
    await checkComposerHeight(phoneComposerHeight);
    const { x, y, width, height } = await holdArea.boundingBox();
    await touch.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: [{ x: x + width / 2, y: y + height / 2 }] });
    await page.waitForFunction(asks => window.__mic.asks === asks, request);
    await page.evaluate(() => window.__mic.grant());
    await page.waitForFunction(contexts => window.__mic.contexts === contexts && !!window.__mic.processor?.onaudioprocess, request - 1);
    await giveSamples();
    await bar.waitFor();
    await checkComposerHeight(phoneComposerHeight);
    await touch.send("Input.dispatchTouchEvent", { type: end, touchPoints: [] });
    if (end === "touchCancel") {
      await record.waitFor();
      assert.equal(await preview.count(), 0);
    } else {
      await preview.waitFor();
    }
    await checkComposerHeight(phoneComposerHeight);
    assert.equal(uploads.length, 2);
  }
  await touch.send("Emulation.setTouchEmulationEnabled", { enabled: false });
  await touch.detach();
  await page.setViewportSize({ width: 1280, height: 800 });
  await openChat("Chat B");
  assert.equal(await composer.inputValue(), "Draft in B");
  assert.equal(await preview.count(), 0);
  await openChat("Chat A");
  assert.equal(await composer.inputValue(), "New draft in A");
  assert.equal(await preview.count(), 0);

  stage = "暂停后重新校验播放权限";
  await page.evaluate(() => {
    const Audio = window.Audio;
    window.Audio = function (...args) {
      return window.__playback = new Audio(...args);
    };
  });
  await openChat("Chat B");
  const play = page.getByRole("button", { name: "Play voice message" });
  await play.click();
  await page.waitForFunction(() => window.__playback?.currentTime > 0);
  await page.getByRole("button", { name: "Pause voice message" }).click();
  allowPlayback = false;
  await play.click();
  await page.getByText("Could not play voice message", { exact: true }).waitFor();
  assert.ok(deniedPlayback > 0);

  const newChat = async () => {
    const button = page.getByRole("button", { name: "New chat in Project", exact: true });
    await page.locator(".project-row").filter({ has: button }).hover();
    await button.click();
    await page.locator(".welcome").waitFor();
  };
  const recordVoice = async () => {
    await toVoice.click();
    await record.press("Enter");
    await page.waitForFunction(() => !!window.__mic.grant);
    await page.evaluate(() => window.__mic.grant());
    await finish.waitFor();
    await giveSamples();
    await finish.press("Enter");
    await preview.waitFor();
    return page.evaluate(() => window.__voiceURLs.at(-1));
  };
  const waitForRevocation = url => page.waitForFunction(value => fetch(value).then(() => false, () => true), url);

  stage = "离开新建草稿后创建成功、上传失败并重试";
  await newChat();
  await composer.fill("First voice note");
  const firstVoiceURL = await recordVoice();
  const creating = createGate = holdRequest();
  const failing = uploadGate = holdRequest();
  await sendVoice.click();
  await creating.started;
  await openChat("Chat B");
  await composer.waitFor();
  creating.release();
  await failing.started;
  assert.equal(uploads.at(-1).chat, "created-1");
  assert.equal(await composer.inputValue(), "Draft in B");
  failing.release(503);
  // Visiting the created chat must not expose the failed recording there.
  await openChat("Created 1");
  await page.locator(".welcome").waitFor();
  assert.equal(await retry.count(), 0);
  await composer.fill("Draft already in Created 1");
  await newChat();
  await retry.waitFor();
  assert.ok(await page.evaluate(url => fetch(url).then(response => response.ok), firstVoiceURL));
  await composer.fill("Unrelated draft in New chat");
  const picker = page.getByRole("button", { name: "Choose agent and model" });
  await picker.click();
  const otherAgent = page.getByRole("group", { name: "Claude", exact: true }).getByRole("button", { name: "CLI default" });
  await otherAgent.click();
  assert.equal(await otherAgent.getAttribute("aria-pressed"), "true");
  await picker.click();
  const firstUpload = uploads.at(-1);
  assert.equal(firstUpload.backend, "codex");
  const retrying = uploadGate = holdRequest();
  await retry.click();
  await retrying.started;
  assert.equal(creations.length, 1);
  assert.deepEqual(uploads.at(-1), firstUpload);
  retrying.release();
  await page.locator(".chat-heading").getByText("Created 1", { exact: true }).waitFor();
  await page.getByRole("button", { name: "Show transcript", exact: true }).click();
  await page.getByText("New chat transcript", { exact: false }).waitFor();
  assert.equal(await composer.inputValue(), "Draft already in Created 1");
  await waitForRevocation(firstVoiceURL);
  await newChat();
  assert.equal(await composer.inputValue(), "Unrelated draft in New chat");
  assert.equal(await retry.count(), 0);

  // Desktop 登录由原生端管理，只在 Web 验证从网页表单切换到另一个账号。
  if (!desktop) {
    stage = "切换账号后清除旧录音并忽略迟到的请求";
    const oldVoiceURL = await recordVoice();
    const oldUpload = uploadGate = holdRequest();
    await sendVoice.click();
    await oldUpload.started;
    const delayed401 = page.waitForEvent("requestfailed", request => new URL(request.url()).pathname === "/api/chats/created-2/messages");
    await page.evaluate(() => window.dispatchEvent(new Event("auth-expired")));
    await delayed401;
    await waitForRevocation(oldVoiceURL);
    await page.getByRole("textbox", { name: "Username", exact: true }).fill("other");
    await page.getByLabel("Password", { exact: true }).fill("fixture-password");
    await page.getByRole("button", { name: "Enter workspace", exact: true }).click();
    await newChat();
    assert.equal(await composer.inputValue(), "");
    await composer.fill("Draft for other user");
    oldUpload.release(401);
    await page.getByRole("button", { name: "Switch to voice input" }).waitFor();
    assert.equal(await composer.inputValue(), "Draft for other user");
    assert.equal(await retry.count(), 0);
    assert.equal(await page.locator(".nav-chat-open").filter({ hasText: "Created 2" }).count(), 0);
  }
  assert.deepEqual(errors, []);
  console.log(desktop ? "已验证 Desktop 语音布局、录音交互、队列编辑、回放授权及草稿重试。"
    : "已验证 Web/PWA 语音布局、录音交互、队列编辑、回放授权、草稿重试及跨账号录音清理。");
} catch (error) {
  throw new Error(`语音浏览器回归失败：${stage}`, { cause: error });
} finally {
  for (const gate of gates) gate.release();
  if (browser) await browser.close();
  for (const close of cleanup.reverse()) await close();
}
