import test from "node:test";
import assert from "node:assert/strict";
import { fileURLToPath } from "node:url";
import { createTestViteServer } from "./vite-fixture.mjs";

// 只替换麦克风设备；录制、WAV、composer 和 multipart 都走生产路径。
function microphone() {
  Object.defineProperty(navigator, "mediaDevices", { configurable: true, value: {
    getUserMedia: async () => ({ getTracks: () => [{ stop() {} }] }),
  } });
  window.AudioContext = class {
    state = "running"; sampleRate = 16000; destination = {};
    createMediaStreamSource() { return { connect() {}, disconnect() {} }; }
    createScriptProcessor() { return window.microphoneProcessor = { connect() {}, disconnect() {} }; }
    createGain() { return { gain: {}, connect() {}, disconnect() {} }; }
    async close() { this.state = "closed"; }
  };
}

async function refreshAgentCatalog(page, backend, chatID, scope) {
  const matches = value => {
    const url = new URL(value.url());
    return url.pathname === '/api/agents/config' && url.searchParams.get('backend') === backend && url.searchParams.get('chat_id') === chatID;
  };
  const refresh = () => page.evaluate(() => window.dispatchEvent(new Event('focus')));
  let active = true;
  // focus 可能与旧请求合并；旧响应完成后再刷新，只接受目标聊天的新 scope。
  const finished = request => {
    if (!matches(request)) return;
    void (async () => {
      const response = await request.response();
      if (!response || !active) return;
      const catalog = await response.json();
      if (active && catalog.scope !== scope) await refresh();
    })().catch(() => {});
  };
  page.on('requestfinished', finished);
  try {
    const [response] = await Promise.all([
      page.waitForResponse(async response => matches(response) && response.status() === 200 && (await response.json()).scope === scope),
      refresh(),
    ]);
    await response.finished();
  } finally {
    active = false;
    page.off('requestfinished', finished);
  }
}

test("真实 ACP 失败录音按原目标归一化，明确新选择和无覆盖可直接重试", {
  timeout: 90_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
}, async context => {
  const server = await createTestViteServer(context, {
    root: fileURLToPath(new URL("..", import.meta.url)), configFile: false, logLevel: "error",
    server: { host: "127.0.0.1", port: 0, watch: null, hmr: false }, esbuild: { jsx: "automatic" },
  });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
  context.after(() => browser.close());
  for (const scenario of ["narrowed", "fingerprint", "legacy-scope", "new-choice", "hydrated-choice", "known-source-change", "foreign-choice", "no-override", "unavailable", "queue", "queue-ended", "background-native", "catalog-timeout", "target-timeout"]) await context.test(scenario, async check => {
    const page = await browser.newPage({ locale: "en-US" }); check.after(() => page.close());
    page.setDefaultTimeout(8_000);
    await page.addInitScript(microphone);
    await page.addInitScript(() => {
      const original = window.setTimeout;
      window.setTimeout = (callback, delay, ...args) => original(callback, window.voiceTestTimeouts && delay === 25_000 ? 300 : delay, ...args);
    });
    const errors = [], messages = [], writes = [], reads = [];
    page.on("pageerror", error => errors.push(error.message));
    const backend = "acp:antigravity", capabilities = { config_catalog: true, media: true };
    const background = ['background-native', 'target-timeout'].includes(scenario);
    const queued = ['queue', 'queue-ended'].includes(scenario);
    const existing = queued || ['hydrated-choice', 'known-source-change'].includes(scenario);
    let directoryRevision = scenario === 'known-source-change' ? 'revision-a' : scenario === 'hydrated-choice' ? '' : undefined;
    let timeoutPending = false, reportTimeoutRequest;
    const timeoutRequest = new Promise(resolve => { reportTimeoutRequest = resolve; });
    let staleCatalog;
    let scope = 'same';
    let releaseCreation;
    const creation = new Promise(resolve => { releaseCreation = resolve; });
    check.after(() => releaseCreation());
    const options = [
      { id: "model", name: "Agent model", type: "select", current_value: null, options: [{ value: "alpha", name: "Alpha" }, { value: "beta", name: "Beta" }] },
      { id: "thought_level", name: "Thinking", type: "boolean", current_value: null },
    ];
    let created = existing, failed = false, catalogAvailable = true;
    const hold = () => new Promise(resolve => check.after(resolve));
    let current = { id: "voice-chat", project_id: "project", backend, title: "Voice chat", status: "ready", updated_at: 1,
      turns: [], transcript: { source: "acp-spool", parts: [] }, can_edit: true, can_delete: true };
    if (scenario === 'hydrated-choice') current = { ...current, native_history: { source_id: '', version: 'v1', status: 'complete' } };
    if (scenario === 'known-source-change') current = { ...current, local_session: true, native_history: { source_id: 'source-a', version: 'v1', status: 'complete' } };
    const nativeChat = { ...current, id: 'native-chat', backend: 'codex', title: 'Native chat' };
    await page.routeWebSocket("**/api/events?*", () => {});
    await page.route("**/api/**", async route => {
      const request = route.request(), url = new URL(request.url()), path = url.pathname;
      let body;
      if (request.method() === "POST") {
        if (request.headers()["content-type"]?.startsWith("multipart/form-data")) {
          const form = await new Request(request.url(), { method: "POST", headers: request.headers(), body: request.postDataBuffer() }).formData();
          body = Object.fromEntries([...form].filter(([, value]) => typeof value === "string"));
          const files = await Promise.all([...form].filter(([, value]) => typeof value !== "string").map(async ([field, value]) =>
            ({ field, name: value.name, bytes: Buffer.from(await value.arrayBuffer()).toString("base64") })));
          messages.push({ path, body, files });
        } else body = request.postDataJSON();
        writes.push({ path, body });
      }
      let result = {};
      if (path.endsWith("/events")) return route.fulfill({ contentType: "text/event-stream", body: "event: snapshot\ndata: " + JSON.stringify(path.includes('/native-chat/') ? nativeChat : current) + "\n\n" });
      if (path === "/api/version") result = { version: "test" };
      else if (path === "/api/me") result = { user: { id: "owner", nickname: "Owner" }, csrf: "fixture" };
      else if (path === "/api/navigation") result = { projects: [{ id: "project", name: "Project", archived: false, ...(directoryRevision !== undefined ? { directory_revision: directoryRevision } : {}) }], chats: [...(created ? [current] : []), ...(background ? [nativeChat] : [])], sidebar: {} };
      else if (path === "/api/agents") result = [{ backend, enabled: true, installed: true, version: "test", capabilities, catalog: { models: [] } },
        ...(background ? [{ backend: 'codex', enabled: true, installed: true, capabilities: { media: true }, catalog: { models: [] } }] : [])];
      else if (path === "/api/profiles") result = { revision: 1, people: [] };
      else if (path === "/api/asr") result = { enabled: true, installed: true, ready: true, max_duration_ms: 120000, max_bytes: 4194304 };
      else if (path === "/api/agents/config") {
        reads.push(url.searchParams.get("chat_id"));
        if (failed && timeoutPending && scenario === 'catalog-timeout') { reportTimeoutRequest(); await hold(); }
        result = failed && !catalogAvailable ? { source: "unavailable", config_options: [] } : {
          source: "candidate", ...(scenario === 'legacy-scope' && failed ? {} : { scope: failed && scenario === "fingerprint" ? "changed" : scope }),
          config_options: failed && (scenario === 'narrowed' || queued) ? options.map(option => option.id === "model"
            ? { ...option, options: option.options.filter(choice => choice.value !== "beta") } : option)
            : scope === 'foreign' ? options.map(option => option.id === 'model' ? { ...option, options: option.options.map(choice => choice.value === 'alpha' ? { ...choice, name: 'Foreign Alpha' } : choice) } : option) : options,
        };
      } else if (path === "/api/chats" && body) { if (background) await creation; created = true; result = current; }
      else if (path === "/api/chats/voice-chat/messages" && body) {
        if (messages.length === 1) {
          failed = true; catalogAvailable = scenario !== "unavailable";
          return route.fulfill({ status: 500, contentType: "application/json", body: JSON.stringify({ error: "voice upload failed" }) });
        }
        current = { ...current, updated_at: Date.now(), status: 'ready', turns: queued ? current.turns : [{ id: 'completed-voice-turn', backend, status: 'completed', user_id: 'owner', started_at: 1, finished_at: 2, part_start: 0, input_end: 0, part_end: 0 }] };
        result = current;
      } else if (path === "/api/chats/voice-chat") {
        if (failed && timeoutPending && scenario === 'target-timeout') { reportTimeoutRequest(); await hold(); }
        result = current;
      }
      else if (path === '/api/chats/native-chat') result = nativeChat;
      else if (path === '/api/permissions') result = { backend: url.searchParams.get('backend') || 'codex', mode: 'ask', modes: [{ id: 'ask', available: true }] };
      else if (path.endsWith("/workspace")) result = { path: "/fixture", branch: "main", kind: "main", available: true, workspaces: [] };
      else if (path.endsWith("/files")) result = { path: ".", entries: [] };
      else if (path === "/api/federation/agents" || /\/(?:online|people|federation|remote-agents|commands|kanban-items)$/.test(path)) result = [];
      if (path === '/api/agents/config' && staleCatalog && url.searchParams.get('backend') === backend && url.searchParams.get('chat_id') === 'voice-chat') {
        const pending = staleCatalog; staleCatalog = undefined;
        pending.started(result.scope);
        await pending.release;
      }
      await route.fulfill({ contentType: "application/json", body: JSON.stringify(result) }).catch(() => {});
    });
    await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/`);
    const model = page.getByRole("button", { name: "Choose agent and model", exact: true });
    if (background) await page.getByRole('main').getByRole('button', { name: 'New chat in Project', exact: true }).click();
    await model.click();
    if (background) await page.getByRole('tab', { name: 'Antigravity', exact: true }).click();
    await page.getByRole("radio", { name: "Beta", exact: true }).click();
    await page.getByRole("radiogroup", { name: "Thinking", exact: true }).getByRole("radio", { name: "Off", exact: true }).click();
    await page.keyboard.press("Escape");
    await page.locator("#chat-message").fill("Original voice text");
    await page.locator('input[type="file"][aria-label="Add files or images"]').setInputFiles({ name: "retry.txt", mimeType: "text/plain", buffer: Buffer.from("original attachment") });
    await page.getByRole("button", { name: "Switch to voice input", exact: true }).click();
    const start = page.getByRole("button", { name: "Start voice recording", exact: true });
    await start.focus(); await page.keyboard.press("Enter");
    await page.locator('.composer .send[aria-label="Finish voice recording"]').waitFor();
    await page.evaluate(() => window.microphoneProcessor.onaudioprocess({ inputBuffer: { getChannelData: () => new Float32Array(8192).fill(.1) } }));
    await page.locator('.composer .send[aria-label="Finish voice recording"]').focus(); await page.keyboard.press("Enter");
    if (queued) {
      current = { ...current, updated_at: 2, status: 'running', turns: [{ id: 'active-turn', backend, status: 'running', user_id: 'owner', started_at: 1, part_start: 0, input_end: 0, part_end: 0 }] };
      // EventSource 的自然重连读取真实新快照，不直接改页面内部状态。
      await page.waitForFunction(() => document.querySelector('.model-picker button')?.disabled || document.querySelector('button[aria-label="Choose agent and model"]')?.disabled, undefined, { timeout: 10000 });
    }
    const failedUpload = background ? page.waitForResponse(response => new URL(response.url()).pathname === '/api/chats/voice-chat/messages' && response.status() === 500, { timeout: 20000 }).catch(error => ({ error })) : undefined;
    await page.getByRole("button", { name: "Send voice message", exact: true }).click();
    if (background) {
      try {
        await page.getByRole('navigation', { name: 'Workspace', exact: true }).getByText('Native chat', { exact: true }).first().click();
        await page.getByRole('button', { name: 'Chat options: Native chat', exact: true }).waitFor();
      } catch (error) { throw new Error(JSON.stringify({ writes, errors, body: await page.locator('body').innerText() }), { cause: error }); }
      releaseCreation();
      const response = await failedUpload;
      if (response.error) throw response.error;
      await page.waitForFunction(() => !document.querySelector('button[aria-label="Choose agent and model"]')?.disabled);
      await page.getByRole('main').getByRole('button', { name: 'New chat in Project', exact: true }).click();
    }
    const retry = page.locator(".voice-retry-draft").getByRole("button", { name: "Retry", exact: true });
    await retry.waitFor();
    assert.deepEqual(JSON.parse(messages[0].body.config_options), { model: "beta", thought_level: false });
    assert.equal(messages[0].body.message, "Original voice text");
    if (['hydrated-choice', 'known-source-change'].includes(scenario)) {
      directoryRevision = 'revision-b';
      current = { ...current, updated_at: 3, local_session: true, native_history: { source_id: 'source-b', version: 'v1', status: 'complete' } };
      await Promise.all([
        page.waitForResponse(response => new URL(response.url()).pathname === '/api/navigation'),
        page.waitForResponse(response => new URL(response.url()).pathname === '/api/chats/voice-chat/events'),
        page.evaluate(() => window.dispatchEvent(new Event('focus'))),
      ]);
      await page.getByRole('navigation', { name: 'Workspace', exact: true }).getByRole('button', { name: /^Voice chat · Native history/ }).first().waitFor();
    }
    if (["new-choice", "hydrated-choice", "known-source-change", "no-override"].includes(scenario)) {
      await model.click();
      await page.getByRole("radiogroup", { name: "Agent model", exact: true }).getByRole("radio", { name: scenario !== "no-override" ? "Alpha" : "Agent default", exact: true }).click();
      await page.getByRole("radiogroup", { name: "Thinking", exact: true }).getByRole("radio", { name: scenario !== "no-override" ? "On" : "Agent default", exact: true }).click();
      await page.keyboard.press("Escape");
    }
    if (scenario === 'queue-ended') {
      current = { ...current, updated_at: 3, status: 'ready', turns: current.turns.map(turn => ({ ...turn, status: 'completed', finished_at: 2 })) };
      await page.waitForFunction(() => document.querySelector('button[aria-label="Choose agent and model"]')?.disabled === false, undefined, { timeout: 10000 });
    }
    if (scenario === 'foreign-choice') {
      await refreshAgentCatalog(page, backend, 'voice-chat', scope);
      let reportStarted, releaseCatalog;
      const started = new Promise(resolve => { reportStarted = resolve; });
      const release = new Promise(resolve => { releaseCatalog = resolve; });
      check.after(() => releaseCatalog());
      staleCatalog = { started: reportStarted, release };
      const [previousScope] = await Promise.all([started, page.evaluate(() => window.dispatchEvent(new Event('focus')))]);
      assert.equal(previousScope, 'same', '新 scope 到达前，已有旧目录请求在途');
      scope = 'foreign';
      const refreshed = refreshAgentCatalog(page, backend, 'voice-chat', scope);
      await page.evaluate(() => window.dispatchEvent(new Event('focus')));
      releaseCatalog();
      await refreshed;
      await model.click();
      await page.waitForFunction(() => document.querySelector('[data-config-id="model"] [role="radio"][aria-checked="true"]')?.textContent === 'Agent default');
      await page.getByRole('radiogroup', { name: 'Agent model', exact: true }).getByRole('radio', { name: 'Foreign Alpha', exact: true }).click();
      await page.getByRole('radiogroup', { name: 'Thinking', exact: true }).getByRole('radio', { name: 'On', exact: true }).click();
      await page.keyboard.press('Escape');
      scope = 'same';
    }
    if (background) {
      await model.click();
      assert.equal(await page.getByRole('tab', { name: 'Codex', exact: true }).getAttribute('aria-selected'), 'true', '原失败草稿已回到其他 backend 的编辑器');
      await page.keyboard.press('Escape');
    }
    if (scenario.endsWith('timeout')) {
      // 并发读先命中故障，整个超时阶段仍须阻塞重试的目标请求。
      timeoutPending = true;
      await page.evaluate(() => { window.voiceTestTimeouts = true; });
      const target = scenario === 'catalog-timeout'
        ? '/api/agents/config?project_id=project&backend=acp%3Aantigravity&chat_id=voice-chat'
        : '/api/chats/voice-chat';
      await Promise.all([timeoutRequest, page.evaluate(path => { void fetch(path).catch(() => {}); }, target)]);
      await retry.click();
      await page.locator('.voice-retry-draft').getByText('Request timed out', { exact: true }).waitFor();
      timeoutPending = false;
      await page.evaluate(() => { window.voiceTestTimeouts = false; });
      assert.equal(messages.length, 1, 'preflight超时不上传也不丢录音');
      assert.equal(await retry.isEnabled(), true, '25秒边界后pendingVoice/submission/deliver均已释放');
    }
    if (scenario === "unavailable") {
      await retry.click();
      await page.locator(".voice-retry-draft").getByText("Configuration not discovered yet", { exact: true }).waitFor();
      assert.equal(messages.length, 1, "未知 schema 保留失败录音，不误发或清理");
      catalogAvailable = true;
      await page.evaluate(() => window.dispatchEvent(new Event("focus")));
    }
    const readsBeforeRetry = reads.length;
    await Promise.all([
      page.waitForResponse(response => new URL(response.url()).pathname === '/api/chats/voice-chat/messages' && response.status() === 200),
      retry.click(),
    ]);
    await page.waitForFunction(() => !document.querySelector(".voice-retry-draft"));
    assert.equal(messages.length, 2);
    assert.equal(messages[1].path, messages[0].path, "重试仍发往原聊天");
    assert.equal(messages[1].body.backend, backend, '不会改投当前编辑器的 backend');
    assert.equal(messages[1].body.client_message_id, messages[0].body.client_message_id, "幂等 ID 不变");
    assert.equal(messages[1].body.message, messages[0].body.message);
    assert.equal(messages[1].body.voice_duration_ms, messages[0].body.voice_duration_ms);
    assert.equal(messages[1].body.voice_waveform, messages[0].body.voice_waveform);
    assert.deepEqual(messages[1].files, messages[0].files, "录音和附件字节不变");
    const expected = scenario === 'narrowed' || queued ? { thought_level: false } : ['new-choice', 'hydrated-choice'].includes(scenario) ? { model: "alpha", thought_level: true }
      : scenario === "no-override" || scenario === "fingerprint" ? undefined : { model: "beta", thought_level: false };
    assert.deepEqual(messages[1].body.config_options ? JSON.parse(messages[1].body.config_options) : undefined, expected);
    assert.equal(writes.filter(value => value.path === "/api/chats").length, existing ? 0 : 1, "零重复建聊");
    if (queued) for (const message of messages) assert.equal(message.body.delivery, 'queue', '原turn已结束也保留原队列语义');
    if (scenario === 'no-override') assert.equal(reads.length, readsBeforeRetry, '没有配置覆盖不查询无用目录');
    if (['foreign-choice', 'hydrated-choice', 'known-source-change'].includes(scenario)) {
      await model.click();
      assert.equal(await page.getByRole('radiogroup', { name: 'Agent model', exact: true }).getByRole('radio', { name: scenario === 'foreign-choice' ? 'Foreign Alpha' : 'Alpha', exact: true }).getAttribute('aria-checked'), 'true', scenario + ': 失败项采用或回退snapshot都不清当前新draft；' + await model.getAttribute('title'));
      await page.keyboard.press('Escape');
    }
    assert.equal(writes.some(value => /\/agent(?:\/config)?$/.test(value.path)), false, "没有自动配置重置 POST");
    assert.ok(reads.includes("voice-chat"), "验证实际目标目录");
    assert.deepEqual(errors, []);
  });
});
