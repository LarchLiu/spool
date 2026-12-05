import { requireRunTemp } from "../../tools/test-scratch.mjs";
// Actual main.tsx turn JSX with synthetic transcripts and an owned browser.
import assert from "node:assert/strict";
import fs from "node:fs/promises";
import path from "node:path";
import { createRequire } from "node:module";
import { fileURLToPath } from "node:url";
const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../..");
requireRunTemp();
const require = createRequire(path.join(root, "web/package.json"));
const { createServer } = await import(require.resolve("vite"));
const { default: react } = await import(require.resolve("@vitejs/plugin-react"));
const { chromium, webkit } = createRequire(path.join(process.env.SPOOL_NODE_MODULES || path.join(root, "web/node_modules"), "__turn_exchanges__.cjs"))("playwright");
const output = path.join(root, "build/artifacts/turn-exchanges");
const localPath = "/__turn-exchanges";
const remotePath = `/web/${"a".repeat(52)}${localPath}`;
const source = await fs.readFile(path.join(root, "web/src/main.tsx"), "utf8");
const at = source.indexOf("chat.turns.map((turn) => {");
const end = source.indexOf("\n              })", at);
assert.ok(at >= 0 && end > at, "Inspect the moved production turn JSX");
const turns = source.slice(at, end) + "\n              })";
const script = `import React,{useState} from 'react';import {createRoot} from 'react-dom/client';import {flushSync} from 'react-dom';
import {TurnResponse} from '/src/tool-activity.tsx';import {UserMessage,hasUserMessage} from '/src/user-message.tsx';
import {MessageFooter} from '/src/message-footer.tsx';import {TurnOperatorAvatar,TurnActions} from '/src/turn-identity.tsx';
import {turnOperator} from '/src/chat-state.ts';import {AttachmentCards,ImagePreview} from '/src/attachments.tsx';
import {TurnError} from '/src/turn-error.tsx';
import {userName} from '/src/user-name.ts';
import {turnExchanges,exchangeFiles} from '/src/turn-exchanges.ts';import {TurnWorkSummary} from '/src/turn-work-summary.tsx';
import {translator} from '/src/i18n.ts';import '/src/style.css';
const displayUser={id:'alice',nickname:'Alice',source_server_id:'server-a',source_server_name:'Server A'},bob={id:'bob',nickname:'Bob'};
const resolveProfile=id=>id==='bob'?bob:displayUser,t=translator('en'),locale='en',visibleDeliveries=[];
const fail=()=>{};
function DeliveryStatus(){return null}
function ChatStatusIndicator(){return <span role="status">Working</span>}function ApprovalCard(){return null}
function Scene(){const [chat,setChat]=useState({turns:[]}),[preview,setPreview]=useState(null);window.bind=next=>flushSync(()=>setChat(next));
return <div className="history-inner">{${turns}}{preview&&<ImagePreview {...preview} t={t} onClose={()=>setPreview(null)}/>}</div>}
createRoot(document.getElementById('root')).render(<Scene/>);`;
const pixel = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAABAAAAAICAIAAAB/FOjAAAAAFUlEQVR4nGMIKvAiCTGMaiigQSgBAKOChgFuUiZCAAAAAElFTkSuQmCC";
const user = (text, timestamp) => ({ role: "user", kind: "text", text, timestamp });
const answer = text => ({ role: "assistant", kind: "text", phase: "final_answer", text });
const initial = backend => ({ id: "chat", user_id: "alice", project_id: "project", transcript: { parts: [
  user("Initial request", 1000), answer("First answer"), { ...user("Follow up", 4000), user_id: "bob", input_id: "bob-steer" },
  { role: "user", kind: "image", name: "followup.png", image_url: pixel, text: "[image]", user_id: "bob", input_id: "bob-steer" },
  { role: "user", kind: "context", name: "notes.txt", file_path: "/work/notes.txt", text: "notes.txt", user_id: "bob", input_id: "bob-steer" }, answer("Second answer"),
] }, turns: [{ id: "turn", backend, started_at: 1000, status: "running", part_start: 0, input_end: 1, part_end: 6,
  attachments: [{ id: "uploaded", name: "first.txt", media_type: "text/plain", size: 4 }] }] });
let server, browser;
const errors = [];
async function assertWorkflowAlignment(page) {
  const edges = await page.locator(".turn").last().evaluate(turn => {
    const edge = selector => turn.querySelector(selector).getBoundingClientRect().right;
    return {
      answer: edge(".assistant-text"),
      workflow: edge(".tool-activity-list"),
      initial: edge(".user-row .user-message"),
      followup: edge(".tool-progress-user .user-message"),
      initialFooter: edge(".user-row .message-footer"),
      followupFooter: edge(".tool-progress-user .message-footer"),
    };
  });
  assert.ok(Math.abs(edges.workflow - edges.answer) < 1, JSON.stringify(edges));
  assert.ok(Math.abs(edges.followup - edges.initial) < 1, JSON.stringify(edges));
  assert.ok(Math.abs(edges.followupFooter - edges.initialFooter) < 1, JSON.stringify(edges));
}
const plugin = { name: "turn-exchanges-smoke", resolveId: id => id === "/__turn-exchanges.tsx" ? id : undefined,
  load: id => id === "/__turn-exchanges.tsx" ? script : undefined, configureServer(instance) {
    instance.middlewares.use(async (req, res, next) => {
      if (req.url === localPath || req.url === remotePath) { res.setHeader("Content-Type", "text/html"); res.end(await instance.transformIndexHtml(req.url, '<!doctype html><div id="root"></div><script type="module" src="/__turn-exchanges.tsx"></script>')); return; }
      next();
    });
  } };
try {
  await fs.mkdir(output, { recursive: true });
  server = await createServer({
    cacheDir: path.join(requireRunTemp(), "vite-cache"), configFile: false, root: path.join(root, "web"),
    plugins: [plugin, react()], optimizeDeps: { esbuildOptions: { sourcemap: false } },
    server: { host: "127.0.0.1", port: 0 },
  });
  await server.listen();
  const useWebKit = process.env.SPOOL_SMOKE_ENGINE === "webkit";
  browser = useWebKit ? await webkit.launch({ executablePath: process.env.WEBKIT_BIN, headless: true })
    : await chromium.launch({ channel: "chrome", headless: true });
  const page = await browser.newPage({ viewport: { width: 1100, height: 1000 } });
  const origin = `http://127.0.0.1:${server.httpServer.address().port}`;
  page.on("pageerror", error => errors.push(String(error)));
  await page.goto(origin + localPath);
  await page.waitForFunction(() => typeof window.bind === "function");
  for (const backend of ["codex", "claude"]) {
    const chat = initial(backend);
    await page.evaluate(chat => window.bind(chat), chat);
    assert.equal(await page.locator(".work-label-toggle").count(), 1);
    assert.deepEqual(await page.locator(".user-bubble").allTextContents(), ["Initial request"]);
    assert.deepEqual(await page.locator(".assistant-text").allTextContents(), ["Second answer"]);
    assert.equal(await page.getByText("First answer", { exact: true }).count(), 0);
    assert.equal(await page.getByText("Follow up", { exact: true }).count(), 0);
    await page.locator(".work-label-toggle").click();
    assert.deepEqual(await page.locator(".user-bubble").allTextContents(), ["Initial request", "Follow up"]);
    assert.deepEqual(await page.locator(".turn .message-author").allTextContents(), ["Alice · Server A", "Bob"]);
    assert.deepEqual(await page.locator(".assistant-text").allTextContents(), ["Second answer"]);
    assert.deepEqual(await page.locator(".turn .user-row, .turn .tool-progress-message, .turn .assistant").allTextContents().then(items => items.map(text => ["Initial request", "First answer", "Follow up", "Second answer"].find(label => text.includes(label)))), ["Initial request", "First answer", "Follow up", "Second answer"]);
    assert.equal(await page.locator(".user-row").nth(0).locator(".attachment-card").count(), 1);
    assert.equal(await page.locator(".user-row").nth(1).locator(".attachment-card").count(), 2);
    assert.equal(await page.locator(".user-row").nth(1).locator("time").getAttribute("datetime"), new Date(4000).toISOString());
    await assertWorkflowAlignment(page);
    assert.equal(await page.locator(".user-row").nth(1).locator("img[alt='followup.png']").count(), 1);
    // Append steering to the same live turn and preserve earlier message DOM.
    await page.evaluate(() => { window.originalBubble = document.querySelector(".user-bubble"); window.originalFollowup = document.querySelectorAll(".user-bubble")[1]; });
    chat.transcript.parts.push(user("Third request", 5000)); chat.turns[0].part_end++;
    await page.evaluate(chat => window.bind(chat), chat);
    assert.deepEqual(await page.locator(".user-bubble").allTextContents(), ["Initial request", "Follow up", "Third request"]);
    assert.ok(await page.evaluate(() => window.originalBubble === document.querySelector(".user-bubble") && window.originalFollowup === document.querySelectorAll(".user-bubble")[1]));
    assert.equal(await page.locator(".assistant-text").count(), 0);
    assert.match(await page.locator(".work-label-toggle").textContent(), /Working for/);
    chat.transcript.parts.push(answer("Third answer")); chat.turns[0].part_end++; chat.turns[0].status = "completed"; chat.turns[0].finished_at = 6000;
    await page.evaluate(chat => window.bind(chat), chat);
    assert.deepEqual(await page.locator(".assistant-text").allTextContents(), ["Third answer"]);
    assert.deepEqual(await page.locator(".user-bubble").allTextContents(), ["Initial request"]);
    assert.equal(await page.locator(".tool-progress-user").count(), 0);
    await page.locator(".work-label-toggle").click();
    assert.deepEqual(await page.locator(".tool-progress-message").allTextContents(), ["First answer", "Second answer"]);
    assert.deepEqual(await page.locator(".user-bubble").allTextContents(), ["Initial request", "Follow up", "Third request"]);
    assert.deepEqual(await page.locator(".turn .message-author").allTextContents(), ["Alice · Server A", "Bob", "Alice · Server A"]);
    await page.locator(".work-label-toggle").click();
    assert.deepEqual(await page.locator(".user-bubble").allTextContents(), ["Initial request"]);
    const older = { id: "older", backend, started_at: 1, finished_at: 2, status: "completed", part_start: 0, input_end: 1, part_end: 2 };
    chat.transcript.parts.unshift(user("Older request"), answer("Older answer"));
    for (const turn of chat.turns) { turn.part_start += 2; turn.input_end += 2; turn.part_end += 2; }
    chat.turns.unshift(older); await page.evaluate(chat => window.bind(chat), chat);
    assert.ok(await page.evaluate(() => window.originalBubble === document.querySelectorAll(".turn")[1].querySelector(".user-bubble")));
  }
  for (const [name, width] of [["desktop", 1100], ["mobile", 390]]) {
    await page.setViewportSize({ width, height: 1000 });
    const chat = initial("codex");
    chat.turns[0].status = "failed"; chat.turns[0].finished_at = 6000;
    chat.turns[0].error = "Codex thread/resume: this thread already has an active writer";
    delete chat.turns[0].attachments;
    chat.transcript.parts[0] = { role: "user", kind: "context", name: "codex-clipboard.png", file_path: "/tmp/剪贴板 screen.png", text: "codex-clipboard.png" };
    await page.route("**/api/chats/chat/file?**", route => route.fulfill({ contentType: "image/png", body: Buffer.from(pixel.split(",")[1], "base64") }));
    await page.evaluate(chat => window.bind(chat), chat);
    const alert = page.getByRole("alert");
    await alert.waitFor();
    const image = page.locator(".user-row img[alt='codex-clipboard.png']").first();
    await image.waitFor();
    assert.ok((await image.getAttribute("src")).endsWith("&image=1"));
    await page.waitForFunction(() => document.querySelector("img[alt='codex-clipboard.png']")?.naturalWidth > 0);
    await image.click();
    await page.getByRole("dialog").waitFor();
    assert.equal(await page.getByRole("dialog").locator("img").getAttribute("src"), await image.getAttribute("src"));
    await page.getByRole("button", { name: "Close preview", exact: true }).click();
    await alert.getByRole("button", { name: "Dismiss", exact: true }).click();
    assert.equal(await alert.count(), 0);
    await page.evaluate(chat => window.bind(chat), chat);
    assert.equal(await alert.count(), 0, "Repeated snapshots keep the same error dismissed");
    chat.turns[0].error = "A new agent error";
    await page.evaluate(chat => window.bind(chat), chat);
    assert.equal(await alert.innerText(), "A new agent error");
    await alert.getByRole("button", { name: "Dismiss", exact: true }).click();
    chat.turns[0].finished_at++;
    await page.evaluate(chat => window.bind(chat), chat);
    await alert.waitFor();
    await alert.getByRole("button", { name: "Dismiss", exact: true }).click();
    chat.turns[0].error = "";
    await page.evaluate(chat => window.bind(chat), chat);
    chat.turns[0].error = "A new agent error";
    await page.evaluate(chat => window.bind(chat), chat);
    await alert.waitFor();
    const next = { ...chat.turns[0], id: "next-turn", part_start: 6, part_end: 6 };
    await alert.getByRole("button", { name: "Dismiss", exact: true }).click();
    chat.turns.push(next);
    await page.evaluate(chat => window.bind(chat), chat);
    await alert.waitFor();
    assert.equal(await alert.count(), 1, "The same error in a new turn remains visible");
    chat.turns.pop();
    chat.turns[0].error = "Codex thread/resume: this thread already has an active writer";
    await page.evaluate(chat => window.bind(chat), chat);
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
    await page.screenshot({ path: path.join(output, name + ".png"), fullPage: true });
    await page.locator(".turn").last().locator(".work-label-toggle").click();
    await assertWorkflowAlignment(page);
    await page.screenshot({ path: path.join(output, name + "-expanded.png"), fullPage: true });
    await page.locator(".turn").last().locator(".work-label-toggle").click();
  }
  const clockStart = Date.UTC(2026, 10, 26, 12);
  const started = clockStart - 5000;
  const tasks = ["Parser", "Schema"].map((name, i) => ({
    role: "assistant", kind: "tool_use", name: "Agent", id: name, text: "Inspect " + name,
    tool: { kind: "task", status: "running", version: "1", bytes: 0, task: {
      id: name, started_at: started - i * 2000, agent_type: name, prompt: "Read the fixtures",
      steps: [{ kind: "read", name: "Read", path: "fixture.txt", status: "running" }],
    } },
  }));
  const parts = [user("Run checks", started), ...tasks];
  const live = { ...initial("claude"), transcript: { parts }, turns: [{
    id: "clock-turn", backend: "claude", started_at: started, status: "running", part_start: 0, input_end: 1, part_end: parts.length,
  }] };
  for (const view of [localPath, remotePath]) {
    const clockPage = await browser.newPage();
    clockPage.on("pageerror", error => errors.push(String(error)));
    try {
      await clockPage.clock.install({ time: clockStart - 60_000 });
      await clockPage.clock.pauseAt(clockStart);
      await clockPage.addInitScript(() => {
        // Both desktop views get this preload value, but only remote views
        // receive native foreground updates.
        window.spoolDesktop = true;
        window.spoolSessionForeground = false;
      });
      await clockPage.goto(origin + view);
      await clockPage.waitForFunction(() => typeof window.bind === "function");
      await clockPage.evaluate(chat => window.bind(chat), live);
      const metadata = clockPage.locator(".tool-task-meta");
      await metadata.last().waitFor();
      await clockPage.locator(".tool-task button").first().click();

      const durations = (expected) => {
        const duration = element => element?.textContent.match(/\b\d+s\b/)?.[0];
        const actual = [
          ...Array.from(document.querySelectorAll(".tool-task-meta"), duration),
          duration(document.querySelector(".work-label")),
          duration(document.querySelector(".tool-task-facts")),
        ];
        return expected ? actual.join(",") === expected : actual;
      };
      const readDurations = () => clockPage.evaluate(durations);
      async function expectDurations(parser, schema, work) {
        const expected = `${parser}s,${schema}s,${work}s,${parser}s`;
        await clockPage.waitForFunction(durations, expected, { timeout: 3000 });
      }
      const setForeground = value => clockPage.evaluate(value => {
        window.spoolSessionForeground = value;
        window.dispatchEvent(new Event("spool:session-foreground-changed"));
      }, value);
      const setVisibility = value => clockPage.evaluate(value => {
        Object.defineProperty(document, "visibilityState", { configurable: true, value });
        document.dispatchEvent(new Event("visibilitychange"));
      }, value);

      await expectDurations(5, 7, 5);
      await clockPage.clock.runFor(2000);
      if (view === remotePath) {
        assert.deepEqual(await readDurations(), ["5s", "7s", "5s", "5s"]);
        await setForeground(true);
      }
      await expectDurations(7, 9, 7);
      if (view === remotePath) await setForeground(false);
      else await setVisibility("hidden");
      await clockPage.clock.runFor(3000);
      assert.deepEqual(await readDurations(), ["7s", "9s", "7s", "7s"]);
      if (view === remotePath) await setForeground(true);
      else await setVisibility("visible");
      await expectDurations(10, 12, 10);

      const settled = structuredClone(live);
      settled.transcript.parts[1].tool.status = "completed";
      settled.transcript.parts[1].tool.duration_ms = 11_000;
      await clockPage.evaluate(chat => window.bind(chat), settled);
      await clockPage.clock.runFor(2000);
      await expectDurations(11, 14, 12);
    } finally {
      await clockPage.close();
    }
  }
  assert.deepEqual(errors, []);
  const report = { steeringKeepsEachSendersIdentity: true, oneDisclosurePerTurn: true, collapsedShowsInitialInputAndFinalAnswer: true, orderedInputsAndResponses: true, attachmentsStayWithInput: true, workflowMatchesAnswerWidth: true, userMessagesShareRightEdge: true, liveAppendPreservesExistingMessages: true, historyPrependPreservesExistingMessages: true, dismissibleTurnErrors: true, newErrorsReappear: true, nativeImagePathThumbnailAndPreview: true, codexAndClaude: true, liveDesktopClocksRespectVisibilityAndRemoteForeground: true, completedTaskDurationStaysFixed: true, javascriptErrors: errors };
  await fs.writeFile(path.join(output, "browser-report.json"), JSON.stringify(report, null, 2) + "\n"); console.log(report);
} finally { if (browser) await browser.close(); if (server) await server.close(); }
