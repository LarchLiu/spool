import assert from "node:assert/strict";
import { mkdir } from "node:fs/promises";
import { createRequire } from "node:module";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import react from "@vitejs/plugin-react";
import { createServer } from "vite";
import { requireRunTemp } from "../../tools/test-scratch.mjs";

const root = fileURLToPath(new URL("../", import.meta.url));
const output = fileURLToPath(
  new URL("../../build/artifacts/remote-agents/", import.meta.url),
);
const { chromium } = createRequire(
  join(
    process.env.SPOOL_NODE_MODULES || join(root, "node_modules"),
    "__remote__.cjs",
  ),
)("playwright");
const route = "/__remote_agents";
const entry = route + ".tsx";
const plugin = {
  name: "remote-agents-smoke",
  resolveId: (id) => (id === entry ? id : undefined),
  load: (id) =>
    id !== entry
      ? undefined
      : `
    import {StrictMode, useState} from "react";
    import {createRoot} from "react-dom/client";
    import {translator} from "/src/i18n.ts";
    import {RemoteCalls, RemoteTargetChip, RemoteTargetMenu, useRemoteAgents} from "/src/remote-agents.tsx";
    import {api} from "/src/api.ts";
    import {AgentModelMenu} from "/src/agent-model-menu.tsx";
    import "/src/style.css";
    function Fixture() {
      const [draft, setDraft] = useState("");
      const [focused, setFocused] = useState(false);
      const [error, setError] = useState("");
      const [picker, setPicker] = useState(false);
      const [scope, setScope] = useState("first");
      const [writable, setWritable] = useState(true);
      const remote = useRemoteAgents({account: "user", originChat: "parent-chat", scope, enabled: writable, draft, focused, disabled: false, onDraft: setDraft, onError: e => {window.remoteErrors = (window.remoteErrors || 0) + 1; setError(String(e));}});
      const send = async () => { try { setError(""); if(remote.open) {remote.select();return;} if(remote.target) await remote.send(draft); else await api("/chats/parent-chat/messages", {message: draft}); setDraft(""); } catch(e) {setError(String(e));} };
      return <main style={{maxWidth: 700, margin: "auto", padding: 16}}>
        <div style={{minHeight: 350}} />
        {error && <p role="alert">{error}</p>}
        <form className="composer" onSubmit={e => {e.preventDefault(); void send();}}>
          {remote.open && <RemoteTargetMenu remote={remote} t={translator("en")} />}
          <RemoteTargetChip remote={remote} t={translator("en")} />
          <RemoteCalls remote={remote} t={translator("en")} onError={e => setError(String(e))} onContext={text => {remote.clearTarget();setDraft(text);}} onOpenChat={() => { throw new Error("Use the real workspace to open a chat"); }} />
          <textarea id="chat-message" aria-label="Message" value={draft} disabled={remote.busy} onChange={e => setDraft(e.target.value)} onFocus={() => setFocused(true)} onBlur={e => {if(!e.relatedTarget?.closest(".slash-command-menu")) setFocused(false);}} onKeyDown={e => {if(remote.onKeyDown(e)) return; if(e.key === "Enter" && !e.shiftKey) {e.preventDefault(); void send();}}} />
          <div className="composer-bottom"><div className="model-picker"><button type="button" onClick={() => setPicker(!picker)}>Choose agent and model</button>
            {picker && <AgentModelMenu agents={remote.agents} selection={remote.selection} t={translator("en")} onChange={remote.setSelection} />}</div>
          <button type="submit" disabled={(remote.target && !remote.ready) || remote.busy || !draft.trim()}>Send message</button></div>
        </form><button onClick={() => setScope("second")}>Switch local chat</button>
        <button onClick={() => setWritable(!writable)}>Toggle composer</button>
      </main>;
    }
    createRoot(document.getElementById("root")).render(<StrictMode><Fixture /></StrictMode>);
  `,
  configureServer(server) {
    server.middlewares.use(async (req, res, next) => {
      if (req.url !== route) return next();
      res.setHeader("Content-Type", "text/html");
      res.end(
        await server.transformIndexHtml(
          route,
          `<!doctype html><html lang="en"><div id="root"></div><script type="module" src="${entry}"></script></html>`,
        ),
      );
    });
  },
};
const server = await createServer({
  root,
  configFile: false,
  cacheDir: join(requireRunTemp(), "vite-cache"),
  plugins: [plugin, react()],
  server: { host: "127.0.0.1", port: 0, strictPort: true },
});
const calls = [];
const receipts = [];
let failFirst = true;
let projectWritable = true;
let serversDown = false;
let noServers = false;
let historyWait;
let waitForLocalTask;
let waitForLocalHistory;
let localReceipt, localDetail;
let callsUnavailable = false;
let delegateWait;
const unreachable = [];
const localMessages = [];
const model = (id) => ({
  model: id,
  displayName: id,
  description: "Provider guidance",
  summary: { text: "Maintained model guidance" },
  defaultReasoningEffort: "low",
  supportedReasoningEfforts: [
    { reasoningEffort: "low" },
    { reasoningEffort: "high" },
  ],
});
let browser;
try {
  // Vite treats configured port 0 as its default; bind the owned HTTP server
  // directly so concurrent smoke runs receive independent ephemeral ports.
  await new Promise((resolve, reject) => {
    server.httpServer.once("error", reject);
    server.httpServer.listen(0, "127.0.0.1", resolve);
  });
  browser = await chromium.launchPersistentContext(
    join(requireRunTemp(), "chrome"),
    {
      channel: "chrome",
      headless: true,
      viewport: { width: 960, height: 900 },
    },
  );
  const page = browser.pages()[0];
  page.setDefaultTimeout(10000);
  const errors = [];
  page.on("pageerror", (error) => errors.push(String(error)));
  await page.route("**/api/chats/parent-chat/messages*", async (route) => {
    localMessages.push(route.request().postDataJSON());
    await route.fulfill({ json: { ok: true } });
  });
  await page.route("**/api/federation/agents", async (route) => {
    const input = route.request().postDataJSON();
    calls.push(input);
    assert.equal(input.origin_chat, "parent-chat");
    const respond = (json, status = 200) => route.fulfill({ status, json });
    switch (input.operation) {
      case "servers":
        if (serversDown)
          return respond({ error: "Server list unavailable" }, 503);
        return respond(
          noServers ? [] : [{ id: "remote-server", name: "Trusted server" }],
        );
      case "projects":
        return respond([
          { id: "project-read", name: "Read only", can_create: false },
          {
            id: "project-write",
            name: "Remote project",
            can_create: projectWritable,
            summary: { text: "Remote project purpose" },
          },
        ]);
      case "agents":
        return respond(
          ["codex", "claude"].map((backend) => ({
            backend,
            enabled: true,
            installed: true,
            summary: { text: "Maintained agent guidance" },
            catalog: {
              defaultModel: backend + "-one",
              models: [model(backend + "-one"), model(backend + "-two")],
            },
          })),
        );
      case "calls":
        return callsUnavailable ? respond({ error: "Call list unavailable" }, 503) :
          respond(receipts.map(call => call.server === "local" && localReceipt ? {...call, task: localReceipt} : call));
      case "delegate": {
        if (failFirst) {
          failFirst = false;
          return respond({ error: "Temporary connection failure" }, 502);
        }
        const task = {
          task_id: "task-" + receipts.length,
          request_id: input.request_id,
          conversation_id: input.conversation_id || "remote-conversation",
          turn_id: "remote-turn",
          project_id: input.project,
          project_name: "Remote project",
          agent: input.agent,
          model: input.model,
          reasoning_effort: input.reasoning_effort,
          status: "awaiting_approval",
          progress: "Unfinished remote update",
          // Stale/older servers may still put partial output in text. The
          // browser must not offer it as a completed result either.
          text: "Unfinished result must not enter context",
          pending_approval: {
            id: "approval-" + receipts.length,
            title: "Remote approval",
            fields: [
              {
                name: "confirm",
                label: "Confirm remote action",
                type: "boolean",
              },
            ],
          },
        };
        receipts.unshift({
          server: input.server,
          request_id: input.request_id,
          message: input.message,
          task,
        });
        if (delegateWait) await delegateWait;
        return respond(task);
      }
      case "task": {
        const call = receipts.find(
          (call) => call.task.task_id === input.task_id,
        );
        if (call.unreachable) {
          unreachable.push(Date.now());
          return respond({ error: "Remote server unreachable" }, 502);
        }
        if (input.server === "local" && waitForLocalTask) {
          const snapshot = { ...call.task, progress: "Late revoked task progress" };
          await waitForLocalTask;
          return respond(snapshot);
        }
        return respond(input.server === "local" && localDetail ? localDetail : call.task);
      }
      case "approve": {
        assert.equal(input.approval.turn_id, input.server === "local" ? "local-turn" : "remote-turn");
        assert.equal(input.approval.content.confirm, true);
        const task = receipts.find(
          (call) => call.task.task_id === input.task_id,
        ).task;
        task.status = "completed";
        task.text = input.server === "local" ? "**Local final answer**" : "**Remote result to use as context**";
        delete task.progress;
        delete task.pending_approval;
        return respond({ ok: true });
      }
      case "cancel": {
        const task = receipts.find(
          (call) => call.task.task_id === input.task_id,
        ).task;
        task.status = "stopped";
        delete task.pending_approval;
        return respond(task);
      }
      case "history":
        if (input.server === "local") {
          assert.equal(input.conversation_id, "local-child");
          if (waitForLocalHistory) await waitForLocalHistory;
          return respond({ conversation_id: "local-child", turns: [{ id: "local-turn", messages: [{ role: "assistant", text: "**Local child transcript**" }] }], next: "" });
        }
        if (historyWait) await historyWait;
        return respond({
          conversation_id: "remote-conversation",
          turns: [
            {
              id: input.before ? "older-turn" : "new-turn",
              messages: [
                {
                  role: "assistant",
                  text: input.before
                    ? "**Earlier remote history**"
                    : "**Latest remote history**",
                },
                { role: "user", text: "Literal *task* text" },
              ],
              truncated: !!input.before,
            },
          ],
          next: input.before ? "" : "older-cursor",
        });
      default:
        throw new Error("Unexpected operation " + input.operation);
    }
  });
  await page.goto(
    `http://127.0.0.1:${server.httpServer.address().port}${route}`,
  );
  const draft = page.getByRole("textbox", { name: "Message", exact: true });
  const menu = page.getByRole("listbox");
  const send = page.getByRole("button", { name: "Send message", exact: true });
  const callsControl = page.locator(".remote-calls-control > button");
  const callsDialog = page.getByRole("dialog");
  const openTask = async (index = 0) => {
    await callsControl.click();
    await callsDialog.locator(".remote-calls-list > button").nth(index).click();
  };
  const closeCalls = async () => {
    await callsDialog
      .getByRole("button", { name: "Close", exact: true })
      .click();
    await callsDialog.waitFor({ state: "detached" });
    await page.waitForFunction(() =>
      document.activeElement?.closest(".remote-calls-control"),
    );
  };
  const sendLocal = () =>
    Promise.all([
      page.waitForResponse((response) =>
        response.url().includes("/api/chats/parent-chat/messages"),
      ),
      send.click(),
    ]);
  await draft.focus();
  await draft.fill("@");
  const serverRow = page.getByRole("option", {
    name: "Trusted server",
    exact: true,
  });
  await serverRow.waitFor();
  assert.equal(
    await serverRow.locator(".remote-server-next").count(),
    1,
    "Server row must have a right chevron",
  );
  assert.equal(
    calls.filter((call) => call.operation === "delegate").length,
    0,
    "Typing @ must not launch an agent",
  );
  await draft.press("Enter");
  await page
    .getByRole("option", {
      name: "Remote project Remote project purpose",
      exact: true,
    })
    .waitFor();
  await draft.press("ArrowDown");
  await draft.press("Enter");
  await page
    .getByText("@Trusted server/Remote project", { exact: true })
    .waitFor();
  assert.equal(
    await draft.inputValue(),
    "",
    "Target selector must not become message text",
  );
  await page
    .getByRole("button", { name: "Choose agent and model", exact: true })
    .click();
  await page.getByRole("button", { name: "claude-two", exact: true }).click();
  await page
    .getByRole("slider", { name: "Reasoning level", exact: true })
    .fill("2");
  await page
    .getByRole("button", { name: "Choose agent and model", exact: true })
    .click();
  await draft.fill("Analyze the remote project");
  await send.click();
  await page
    .getByRole("alert")
    .filter({ hasText: "Temporary connection failure" })
    .waitFor();
  await send.click();
  await callsControl
    .filter({ hasText: "Agent calls · 1 · Approval required" })
    .waitFor();
  assert.equal(
    await page.locator(".remote-agent-task").count(),
    0,
    "Call details stay out of the transcript and composer until opened",
  );
  await openTask();
  await page.getByText("Remote approval", { exact: true }).waitFor();
  assert.equal(
    await page
      .getByRole("button", { name: "Use result as context", exact: true })
      .count(),
    0,
  );
  const firstTask = callsDialog.locator(".remote-agent-task");
  await firstTask
    .getByText("Analyze the remote project", { exact: true })
    .waitFor();
  await firstTask
    .getByText("Unfinished remote update", { exact: true })
    .waitFor();
  assert.equal(
    await firstTask
      .getByText("Unfinished result must not enter context", { exact: true })
      .count(),
    0,
  );
  const submitted = calls.filter((call) => call.operation === "delegate");
  assert.equal(
    submitted[0].request_id,
    submitted[1].request_id,
    "Retry must reuse request ID",
  );
  assert.equal(submitted[1].agent, "claude");
  assert.equal(submitted[1].model, "claude-two");
  assert.equal(submitted[1].reasoning_effort, "high");
  assert.equal(submitted[1].message, "Analyze the remote project");
  assert.equal(submitted[1].context, undefined);
  assert.ok(
    !JSON.stringify(submitted[1]).includes("@Trusted server/"),
    "Routing label must stay out of request message",
  );
  await page.getByRole("checkbox", { name: "Confirm remote action" }).check();
  await page.getByRole("button", { name: "Allow once", exact: true }).click();
  assert.equal(
    calls.filter((call) => call.operation === "delegate").length,
    2,
    "Approval submission must not submit the composer form",
  );
  await page
    .getByText("Remote result to use as context", { exact: true })
    .waitFor();
  assert.equal(
    await firstTask
      .locator("strong")
      .filter({ hasText: "Remote result to use as context" })
      .count(),
    1,
    "Final answers use Markdown rendering",
  );
  await page
    .getByRole("button", { name: "Remote history", exact: true })
    .click();
  await page.getByText("Latest remote history", { exact: true }).waitFor();
  assert.equal(
    await callsDialog
      .locator("strong")
      .filter({ hasText: "Latest remote history" })
      .count(),
    1,
    "History renders assistant Markdown",
  );
  await callsDialog.getByText("Literal *task* text", { exact: true }).waitFor();
  await page.getByRole("button", { name: "Load older messages" }).click();
  await page.getByText("Earlier remote history", { exact: true }).waitFor();
  await callsDialog
    .getByText("Output truncated. Read remote history for details.", {
      exact: true,
    })
    .waitFor();
  await callsDialog.getByRole("button", { name: "Back", exact: true }).click();
  let releaseHistory;
  historyWait = new Promise((resolve) => {
    releaseHistory = resolve;
  });
  const pendingHistory = page.waitForResponse(
    (response) =>
      response.url().endsWith("/api/federation/agents") &&
      response.request().postDataJSON().operation === "history",
  );
  await callsDialog
    .getByRole("button", { name: "Remote history", exact: true })
    .click();
  await callsDialog
    .getByRole("status")
    .filter({ hasText: "Loading conversation…" })
    .waitFor();
  await callsDialog.getByRole("button", { name: "Back", exact: true }).click();
  releaseHistory();
  historyWait = undefined;
  await (await pendingHistory).finished();
  await callsDialog
    .getByText("Remote result to use as context", { exact: true })
    .waitFor();
  await closeCalls();
  assert.ok(
    await callsControl.evaluate(
      (element) => document.activeElement === element,
    ),
    "Closing returns focus to the calls entry",
  );
  await mkdir(output, { recursive: true });
  for (const width of [960, 390]) {
    await page.setViewportSize({ width, height: 900 });
    await draft.fill("");
    await draft.fill("@");
    await draft.focus();
    await menu.waitFor();
    const bounds = await menu.boundingBox();
    assert.ok(bounds.x >= 0 && bounds.x + bounds.width <= width);
    assert.ok(
      await page.evaluate(
        () => document.documentElement.scrollWidth <= innerWidth,
      ),
      "Composer and remote calls must fit viewport",
    );
    await page.screenshot({ path: join(output, `remote-${width}.png`) });
    await draft.press("Escape");
    await callsControl.click();
    const dialogBounds = await callsDialog.boundingBox();
    assert.ok(
      dialogBounds.x >= 0 && dialogBounds.x + dialogBounds.width <= width,
      "Calls dialog fits the viewport",
    );
    assert.ok(
      await callsDialog.evaluate(
        (element) => element.scrollWidth <= element.clientWidth,
      ),
      "Calls list has no horizontal overflow",
    );
    await page.screenshot({ path: join(output, `remote-calls-${width}.png`) });
    await callsDialog.locator(".remote-calls-list > button").first().click();
    await firstTask.waitFor();
    assert.equal(
      await callsDialog.locator(".remote-agent-history").count(),
      0,
      "A closed history request cannot replace reopened task details",
    );
    assert.ok(
      await callsDialog
        .locator(".remote-calls-body")
        .evaluate((element) => element.scrollWidth <= element.clientWidth),
      "Task details have no horizontal overflow",
    );
    await page.screenshot({ path: join(output, `remote-task-${width}.png`) });
    await closeCalls();
  }
  await openTask();
  await page
    .getByRole("button", { name: "Continue conversation", exact: true })
    .click();
  await callsDialog.waitFor({ state: "detached" });
  await draft.fill("Follow up");
  await send.click();
  await openTask();
  await page
    .getByRole("button", { name: "Stop response", exact: true })
    .click();
  await firstTask.getByRole("status").filter({ hasText: "Stopped" }).waitFor();
  assert.equal(
    calls.filter((call) => call.operation === "delegate").at(-1)
      .conversation_id,
    "remote-conversation",
  );
  await callsDialog.getByRole("button", { name: "Back", exact: true }).click();
  assert.ok(
    (
      await callsDialog
        .locator(".remote-calls-list > button")
        .first()
        .innerText()
    ).includes("Stopped"),
    "Most recent calls appear first",
  );
  await callsDialog.locator(".remote-calls-list > button").nth(1).click();
  await page
    .getByRole("button", { name: "Use result as context", exact: true })
    .click();
  const context = JSON.parse(await draft.inputValue());
  assert.equal(context.remote_server, "remote-server");
  assert.equal(context.reference_output, "**Remote result to use as context**");
  assert.ok(!JSON.stringify(context).includes("Unfinished"));
  await callsDialog.waitFor({ state: "detached" });
  await draft.focus();
  // MCP calls are created by the server while the local agent runs. They must
  // appear through receipt polling without selecting a remote composer target.
  receipts.unshift({
    server: "remote-server",
    request_id: "mcp-request",
    message: "Agent delegated task",
    task: {
      task_id: "mcp-task",
      request_id: "mcp-request",
      conversation_id: "mcp-conversation",
      project_id: "project-write",
      project_name: "Remote project",
      agent: "codex",
      model: "codex-two",
      status: "running",
      progress: "MCP remote work in progress",
    },
  });
  await callsControl
    .filter({ hasText: "Agent calls · 3 · Running" })
    .waitFor();
  await openTask();
  const mcpTask = callsDialog
    .locator(".remote-agent-task")
    .filter({ hasText: "codex-two" });
  await mcpTask
    .getByText("MCP remote work in progress", { exact: true })
    .waitFor();
  assert.equal(
    await mcpTask
      .getByRole("button", { name: "Use result as context", exact: true })
      .count(),
    0,
  );
  receipts[0].task.status = "completed";
  receipts[0].task.text = "**MCP final answer**";
  delete receipts[0].task.progress;
  await mcpTask.getByText("MCP final answer", { exact: true }).waitFor();
  await mcpTask
    .getByRole("button", { name: "Use result as context", exact: true })
    .click();
  assert.equal(
    JSON.parse(await draft.inputValue()).reference_output,
    "**MCP final answer**",
  );
  await callsDialog.waitFor({ state: "detached" });
  await openTask();
  projectWritable = false;
  const agentsBeforeResume = calls.filter(
    (call) => call.operation === "agents",
  ).length;
  await mcpTask
    .getByRole("button", { name: "Continue conversation", exact: true })
    .click();
  await callsDialog
    .getByRole("alert")
    .filter({ hasText: "Read-only" })
    .waitFor();
  assert.equal(
    await page
      .getByRole("button", { name: "Remove remote target", exact: true })
      .count(),
    0,
    "Permission revocation must block continuation without setting a target",
  );
  assert.equal(
    JSON.parse(await draft.inputValue()).reference_output,
    "**MCP final answer**",
  );
  assert.equal(
    calls.filter((call) => call.operation === "agents").length,
    agentsBeforeResume,
  );
  await closeCalls();
  projectWritable = true;
  await page.mouse.move(0, 0);
  await draft.fill("Keep this text @Trust");
  await draft.focus();
  await page.getByRole("option", { name: "Trusted server", exact: true }).waitFor();
  await draft.press("Enter");
  const readOnly = page.getByRole("option", {
    name: "Read only Read-only",
    exact: true,
  });
  await readOnly.waitFor();
  assert.ok(
    await readOnly.isDisabled(),
    "Read-only projects must be disabled in the selector",
  );
  // Pointer selection and prior actions can leave a different row active.
  // Select the read-only row for the keyboard check explicitly.
  if (await readOnly.getAttribute("aria-selected") !== "true") await draft.press("ArrowUp");
  assert.equal(await readOnly.getAttribute("aria-selected"), "true");
  await readOnly.dispatchEvent("click");
  await draft.press("Enter");
  await draft.press("Tab");
  assert.equal(
    await draft.inputValue(),
    "Keep this text @",
    "Read-only selection must leave the draft and selector unchanged",
  );
  assert.equal(
    await page
      .getByRole("button", { name: "Remove remote target", exact: true })
      .count(),
    0,
  );
  assert.ok(await menu.isVisible());
  await page
    .getByRole("option", {
      name: "Remote project Remote project purpose",
      exact: true,
    })
    .click();
  assert.equal(
    await draft.inputValue(),
    "Keep this text",
    "Writable selection preserves the task body",
  );
  await page.getByRole("button", { name: "Remove remote target", exact: true }).waitFor();
  await openTask();
  await page
    .getByRole("button", {
      name: "Switch local chat",
      exact: true,
      includeHidden: true,
    })
    .evaluate((button) => button.click());
  await callsDialog.waitFor({ state: "detached" });
  assert.equal(
    await page
      .getByRole("button", { name: "Remove remote target", exact: true })
      .count(),
    0,
    "Target must not leak into another local chat",
  );
  // Text ending in "@word" that names no server is a message, not a menu.
  await draft.fill("Ask @nobody");
  await draft.focus();
  assert.equal(
    await page.locator("#remote-target-menu").count(),
    0,
    "A mention that matches no server opens no menu",
  );
  await Promise.all([
    page.waitForResponse((response) =>
      response.url().includes("/api/chats/parent-chat/messages"),
    ),
    draft.press("Enter"),
  ]);
  assert.equal(localMessages.at(-1).message, "Ask @nobody");
  await draft.fill("@Trust");
  await serverRow.waitFor();
  await draft.press("ArrowLeft");
  assert.equal(
    await draft.evaluate((element) => element.selectionStart),
    5,
    "The server list leaves the caret keys to the text",
  );
  await draft.press("Escape");
  // A temporary failure of remote discovery must not stop local messages.
  const toggle = page.getByRole("button", {
    name: "Toggle composer",
    exact: true,
  });
  await toggle.click();
  serversDown = true;
  await toggle.click();
  await page
    .getByRole("alert")
    .filter({ hasText: "Server list unavailable" })
    .waitFor();
  serversDown = false;
  await draft.fill("Task after an interruption");
  await sendLocal();
  assert.deepEqual(localMessages.at(-1), { message: "Task after an interruption" });
  // An unreachable server is reported once and asked less often, not every
  // 1.5 seconds; its task still updates when the server returns.
  const reportedBefore = await page.evaluate(() => window.remoteErrors || 0);
  receipts.unshift({
    server: "remote-server",
    request_id: "offline-request",
    message: "Task on an unreachable server",
    unreachable: true,
    task: {
      task_id: "offline-task",
      request_id: "offline-request",
      conversation_id: "offline-conversation",
      project_id: "project-write",
      project_name: "Remote project",
      agent: "codex",
      model: "codex-offline",
      status: "running",
    },
  });
  await page
    .getByRole("alert")
    .filter({ hasText: "Remote server unreachable" })
    .waitFor();
  for (let waited = 0; unreachable.length < 2; waited += 100) {
    assert.ok(waited < 9000, "Polling stopped after a failure");
    await page.waitForTimeout(100);
  }
  assert.ok(
    unreachable[1] - unreachable[0] >= 2500,
    "A failing server is still polled at the normal rate",
  );
  assert.equal(
    (await page.evaluate(() => window.remoteErrors)) - reportedBefore,
    1,
    "The same polling failure was reported repeatedly",
  );
  receipts[0].unreachable = false;
  receipts[0].task.status = "completed";
  receipts[0].task.text = "Recovered remote answer";
  await callsControl.filter({ hasText: "Completed" }).waitFor();
  await openTask();
  await page.getByText("Recovered remote answer", { exact: true }).waitFor();
  await page.keyboard.press("Escape");
  await callsDialog.waitFor({ state: "detached" });
  // An imported native session has historical snapshots but no local live
  // delegation records or available trusted servers. Its entry still appears.
  noServers = true;
  receipts.splice(
    0,
    receipts.length,
    ...["completed", "awaiting_approval"].map((status, index) => ({
      server: "original-server",
      server_name: "Original PC",
      history_only: true,
      request_id: "historical-request-" + index,
      message: "Historical task " + index,
      task: {
        task_id: "historical-task-" + index,
        conversation_id: "original-conversation",
        project_id: "original-project",
        project_name: "Historical project",
        agent: "codex",
        status,
        text:
          status === "completed" ? "**Historical final answer**" : undefined,
        pending_approval:
          status === "awaiting_approval"
            ? { id: "obsolete-approval", title: "Obsolete approval" }
            : undefined,
      },
    })),
  );
  const beforeHistory = calls.length;
  await page.reload();
  await callsControl
    .filter({ hasText: "Agent calls · 2 · Completed" })
    .waitFor();
  await openTask();
  await callsDialog
    .getByRole("heading", {
      name: "@Original PC/Historical project",
      exact: true,
    })
    .waitFor();
  await callsDialog
    .getByText("Historical final answer", { exact: true })
    .waitFor();
  await callsDialog
    .getByText(
      "Historical remote call. Open the original server to refresh or continue.",
      { exact: true },
    )
    .waitFor();
  for (const action of [
    "Continue conversation",
    "Remote history",
    "Stop response",
  ]) {
    assert.equal(
      await callsDialog
        .getByRole("button", { name: action, exact: true })
        .count(),
      0,
      "Historical snapshots grant no live task actions",
    );
  }
  await callsDialog
    .getByRole("button", { name: "Use result as context", exact: true })
    .click();
  assert.equal(
    JSON.parse(await draft.inputValue()).reference_output,
    "**Historical final answer**",
  );
  await openTask(1);
  assert.equal(
    await callsDialog.getByText("Obsolete approval", { exact: true }).count(),
    0,
  );
  assert.equal(
    await callsDialog
      .getByRole("button", { name: "Use result as context", exact: true })
      .count(),
    0,
  );
  await page.screenshot({ path: join(output, "historical-remote-call.png") });
  await closeCalls();
  assert.ok(
    calls
      .slice(beforeHistory)
      .every(
        (call) =>
          !["task", "approve", "cancel", "history", "projects"].includes(
            call.operation,
          ),
      ),
    "Historical records must not trigger remote control or polling requests",
  );
  // Local reports share the existing task lifecycle without a composer target.
  const localTask = {
    task_id: "local-task", conversation_id: "local-child", turn_id: "local-turn",
    project_id: "project-one", project_name: "Workspace", agent: "codex",
    status: "awaiting_approval", progress: "Local progress", truncated: true,
    pending_approval: {
      id: "local-approval", title: "Local approval",
      fields: [{ name: "confirm", label: "Confirm local action", type: "boolean" }],
    },
  };
  receipts.unshift({ server: "local", request_id: "local-request", task: localTask });
  const beforeLocal = calls.length;
  await callsControl.filter({ hasText: "Agent calls · 3 · Approval required" }).waitFor();
  await openTask();
  await callsDialog.getByRole("heading", { name: "Local / Workspace", exact: true }).waitFor();
  await callsDialog.getByText("Local progress", { exact: true }).waitFor();
  await callsDialog.getByText("Output truncated. Read conversation history for details.", { exact: true }).waitFor();
  await callsDialog.getByRole("button", { name: "Stop response", exact: true }).waitFor();
  await callsDialog.getByRole("button", { name: "Open child chat", exact: true }).waitFor();
  const localInput = callsDialog.getByRole("checkbox", { name: "Confirm local action" });
  await localInput.check();
  const originalInput = await localInput.elementHandle();
  localReceipt = { ...localTask, status: "running", progress: "Stored receipt", pending_approval: undefined, updated_at: 5 };
  localDetail = { ...localTask, progress: "Latest live progress", updated_at: 10 };
  await callsDialog.getByText("Latest live progress", { exact: true }).waitFor();
  assert.ok(await originalInput.evaluate(input => input.isConnected && input.checked), "Stored receipts and live progress cannot remount the approval form");
  localDetail = { ...localReceipt, updated_at: 9 };
  await page.waitForResponse(response => response.request().postData()?.includes('"task_id":"local-task"') && response.request().postDataJSON().operation === "task");
  await page.waitForResponse(response => response.request().postData()?.includes('"operation":"calls"'));
  assert.ok(await originalInput.evaluate(input => input.isConnected && input.checked), "Outdated task detail cannot dismiss a newer approval");
  localDetail = { ...localReceipt, updated_at: 11 };
  await localInput.waitFor({ state: "detached" });
  localDetail = { ...localTask, updated_at: 12, pending_approval: { ...localTask.pending_approval, id: "replacement", title: "Replacement approval" } };
  await callsDialog.getByText("Replacement approval", { exact: true }).waitFor();
  assert.equal(await localInput.isChecked(), false);
  await localInput.check();
  // 审批后返回真实的终态，而不是测试替身中的实时详情。
  localReceipt = localDetail = undefined;
  await callsDialog.getByRole("button", { name: "Allow once", exact: true }).click();
  await callsDialog.getByText("Local final answer", { exact: true }).waitFor();
  assert.equal(await callsDialog.getByRole("button", { name: "Continue conversation", exact: true }).count(), 0);
  await callsDialog.getByRole("button", { name: "Conversation history", exact: true }).click();
  await callsDialog.getByText("Local child transcript", { exact: true }).waitFor();
  await callsDialog.getByRole("button", { name: "Back", exact: true }).click();
  await callsDialog.getByRole("button", { name: "Use result as context", exact: true }).click();
  assert.equal(JSON.parse(await draft.inputValue()).reference_output, "**Local final answer**");
  localTask.status = "running";
  localTask.turn_id = "local-stop-turn";
  await callsControl.filter({ hasText: "Agent calls · 3 · Running" }).waitFor();
  await openTask();
  await callsDialog.getByRole("button", { name: "Stop response", exact: true }).click();
  await callsDialog.getByRole("status").filter({ hasText: "Stopped" }).waitFor();
  await closeCalls();
  assert.ok(["task", "approve", "history", "cancel"].every(operation =>
    calls.slice(beforeLocal).some(call => call.operation === operation && call.server === "local")));
  assert.ok(calls.slice(beforeLocal).every(call => !["delegate", "projects", "agents"].includes(call.operation)));

  // A temporary error is not revocation. A successful omission is, even if
  // both detail/history and live task requests are still in flight.
  const responseTo = (operation, server) => page.waitForResponse(response => {
    if (!response.url().endsWith("/api/federation/agents")) return false;
    const input = response.request().postDataJSON();
    return input.operation === operation && (!server || input.server === server);
  });
  let releaseTask, releaseLocalHistory;
  waitForLocalTask = new Promise(resolve => { releaseTask = resolve; });
  waitForLocalHistory = new Promise(resolve => { releaseLocalHistory = resolve; });
  const lateTask = responseTo("task", "local");
  const taskRequested = page.waitForRequest(req => req.url().endsWith("/api/federation/agents") &&
    req.postDataJSON().operation === "task" && req.postDataJSON().server === "local");
  localTask.status = "running";
  localTask.turn_id = "local-revoked-turn";
  localTask.progress = "Visible before revocation";
  await taskRequested;
  await openTask();
  await callsDialog.getByText("Visible before revocation", { exact: true }).waitFor();
  callsUnavailable = true;
  await responseTo("calls");
  await callsDialog.getByText("Visible before revocation", { exact: true }).waitFor();
  const lateHistory = responseTo("history", "local");
  await callsDialog.getByRole("button", { name: "Conversation history", exact: true }).click();
  await callsDialog.getByText("Loading conversation…", { exact: true }).waitFor();
  receipts.shift();
  callsUnavailable = false;
  await callsDialog.locator(".remote-calls-list > button").nth(1).waitFor();
  assert.equal(await callsDialog.locator(".remote-calls-list > button").count(), 2);
  assert.equal(await callsDialog.getByText(/Local \/ Workspace/).count(), 0);
  const beforeRelease = calls.length;
  releaseTask(); releaseLocalHistory();
  await Promise.all([lateTask, lateHistory]);
  await responseTo("calls");
  assert.equal(await callsDialog.getByText(/Late revoked task progress|Local child transcript/).count(), 0);
  assert.ok(calls.slice(beforeRelease).every(call => call.operation !== "task" || call.server !== "local"));
  await closeCalls();

  // 客户端必须完整展示服务端已筛选的回执，不再截断到 20 条。
  const historyCount = receipts.length;
  const moreHistory = Array.from({length: 20}, (_, index) => ({
    ...receipts[0], task: {...receipts[0].task, task_id: `extra-${index}`, project_name: `Extra ${index}`},
  }));
  receipts.push(...moreHistory);
  await callsControl.filter({ hasText: "Agent calls · 22 · Completed" }).waitFor();
  await callsControl.click();
  await callsDialog.getByRole("button", { name: /Extra 19/ }).waitFor();
  await closeCalls();
  receipts.splice(historyCount);
  await callsControl.filter({ hasText: "Agent calls · 2 · Completed" }).waitFor();

  // The server can record an own send before delivering its response. If the
  // listed receipt is then revoked, the late delegate reply must not re-add it.
  noServers = false;
  let releaseDelegate;
  await draft.focus();
  await draft.fill("@Trust");
  await serverRow.waitFor();
  await serverRow.click();
  await page.getByRole("option", { name: "Remote project Remote project purpose" }).click();
  await draft.fill("Wait for the delegate receipt");
  delegateWait = new Promise(resolve => { releaseDelegate = resolve; });
  const lateDelegate = responseTo("delegate", "remote-server");
  await send.click();
  await callsControl.filter({ hasText: "Agent calls · 3 · Approval required" }).waitFor();
  assert.equal(receipts.shift().message, "Wait for the delegate receipt");
  await callsControl.filter({ hasText: "Agent calls · 2 · Completed" }).waitFor();
  releaseDelegate();
  await lateDelegate;
  await draft.waitFor({ state: "visible" });
  await page.waitForFunction(() => !document.querySelector("#chat-message").disabled);
  assert.match(await callsControl.innerText(), /Agent calls · 2 · Completed/);
  assert.equal(await page.getByRole("button", { name: "New remote conversation" }).count(), 0);
  delegateWait = undefined;

  // Exercise the real composer on both direct and relay paths without an MCP capability flag.
  const workspace = await browser.newPage();
  workspace.setDefaultTimeout(10000);
  const workspaceErrors = [];
  workspace.on("pageerror", (error) => workspaceErrors.push(String(error)));
  workspace.on("console", (message) => {
    if (message.text().startsWith("Spool rendering failed")) workspaceErrors.push(message.text());
  });
  const origin = `http://127.0.0.1:${server.httpServer.address().port}`;
  const relayPath = `/web/${"a".repeat(52)}/`;
  await workspace.route(origin + relayPath, async (route) => {
    await route.fulfill({ response: await route.fetch({ url: origin + "/" }) });
  });
  const workspaceChat = {
    id: "chat-one", title: "Workspace chat", project_id: "project-one",
    backend: "codex", status: "completed", can_control: true,
    updated_at: 1, turns: [], transcript: { parts: [] },
  };
  const childChat = { ...workspaceChat, id: "local-child", title: "Delegated child chat", origin_kind: "agent_delegation", can_edit: false, can_stop: true };
  const mainCheckout = { path: "/work/project", kind: "main", available: true };
  const worktree = { path: "/work/review", kind: "worktree", branch: "review", available: true };
  const workspaceMessages = [];
  const workspaceRequests = [];
  const workspaceAgentInputs = [];
  await workspace.route("**/api/**", async (route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname;
    workspaceRequests.push(path);
    const json = (value) => route.fulfill({ json: value });
    if (path.endsWith("/api/me")) return json({
      user: { id: "owner", nickname: "Owner" }, csrf: "fixture",
    });
    if (path.endsWith("/api/version")) return json({ version: "fixture" });
    if (path.endsWith("/api/navigation")) return json({
      projects: [{ id: "project-one", name: "Workspace", can_create: true, can_upload: true }],
      chats: [workspaceChat],
    });
    if (path.endsWith("/api/agents")) return json([{
      backend: "codex", enabled: true, installed: true,
      catalog: { models: [model("local")], defaultModel: "local" },
    }]);
    if (path.endsWith("/api/permissions")) return json({
      backend: "codex", default: "ask", modes: [{ id: "ask", available: true }],
      commands: [
        { name: "MCP", description: "Legacy provider command", builtin: true, kind: "control" },
        { name: "review", description: "Review code", builtin: true, kind: "prompt" },
      ],
    });
    if (path.endsWith("/api/federation/agents")) {
      const input = request.postDataJSON();
      workspaceAgentInputs.push(input);
      if (input.operation === "servers") return json([{ id: "remote-server", name: "Trusted server" }]);
      if (input.operation === "calls" && input.origin_chat === "chat-one") return json([{
        server: "local", task: { ...localTask, status: "completed" },
      }]);
      return json([]);
    }
    if (path.endsWith("/api/profiles")) return json({ revision: 1, people: [] });
    if (path.endsWith("/chats/local-child/workspace")) return json({ ...worktree, workspaces: [worktree, mainCheckout] });
    if (path.endsWith("/chats/local-child/git")) return json({
      repository: true, branch: "review", writable: false, commits: [],
      files: [{ path: "child-report.md", status: " M", additions: 1, deletions: 0, staged: false }],
    });
    if (path.endsWith("/chats/chat-one/workspace")) return json(mainCheckout);
    if (path.endsWith("/files")) return json({
      path: ".", truncated: false,
      entries: path.endsWith("/chats/local-child/files") ? [{ name: "child-report.md", path: "child-report.md", kind: "file" }] : [],
    });
    if (path.endsWith("/chats/chat-one/events") || path.endsWith("/chats/local-child/events")) return route.fulfill({
      contentType: "text/event-stream",
      body: `event: snapshot\ndata: ${JSON.stringify(path.endsWith("/local-child/events") ? childChat : workspaceChat)}\n\n`,
    });
    if (path.endsWith("/messages")) {
      const multipart = request.headers()["content-type"]?.startsWith("multipart/");
      workspaceMessages.push(multipart ? await new Response(request.postDataBuffer(), {
        headers: { "content-type": request.headers()["content-type"] },
      }).formData() : request.postDataJSON());
      const now = Date.now();
      workspaceChat.updated_at = now;
      workspaceChat.turns.push({
        id: `completed-${workspaceMessages.length}`, status: "completed", backend: "codex",
        part_start: 0, input_end: 0, part_end: 0, started_at: now, completed_at: now,
      });
      return json(workspaceChat);
    }
    if (path.endsWith("/chats/local-child")) return json(childChat);
    if (path.endsWith("/chats/chat-one")) return json(workspaceChat);
    return json({});
  });
  const workspaceDraft = workspace.locator("#chat-message");
  const sendFromWorkspace = async () => {
    const response = workspace.waitForResponse((response) => new URL(response.url()).pathname.endsWith("/messages"));
    await workspace.getByRole("button", { name: "Send message", exact: true }).click();
    await response;
  };
  const openWorkspace = async (url) => {
    await workspace.goto(url);
    await workspaceDraft.fill("/").catch(async (error) => {
      throw new Error(`${url}: ${workspaceErrors.join("; ")}\n${(await workspace.locator("body").innerText()).slice(0, 1500)}`, { cause: error });
    });
  };
  for (const url of [origin, origin + relayPath]) {
    await openWorkspace(url);
    await workspace.getByRole("option", { name: /Code review/ }).waitFor();
    assert.equal(await workspace.getByRole("option", { name: /mcp/i }).count(), 0);
    await workspaceDraft.fill("/MCP");
    await workspace.getByRole("status").filter({ hasText: "No matching agent commands" }).waitFor();
    assert.equal(await workspace.getByRole("listbox", { name: "MCP tools" }).count(), 0);
    const before = workspaceMessages.length;
    await workspace.getByRole("button", { name: "Send message", exact: true }).click();
    await workspace.getByRole("alert").filter({ hasText: "No matching agent commands" }).waitFor();
    assert.equal(workspaceMessages.length, before);

    await workspaceDraft.fill("Work @Trust");
    await workspace.getByRole("option", { name: "Trusted server" }).waitFor();
    await workspaceDraft.fill("Use tools automatically");
    await sendFromWorkspace();
    assert.equal(workspaceMessages.at(-1).message, "Use tools automatically");
    assert.equal(Object.hasOwn(workspaceMessages.at(-1), "mcp_servers"), false);
    await workspaceDraft.fill("Use attached context");
    await workspace.locator('input[aria-label="Add files or images"]').setInputFiles({
      name: "note.txt", mimeType: "text/plain", buffer: Buffer.from("context"),
    });
    await sendFromWorkspace();
    assert.equal(workspaceMessages.at(-1).get("files")?.name, "note.txt");
    assert.equal(workspaceMessages.at(-1).has("mcp_servers"), false);

    if (url === origin) {
      await workspace.getByRole("button", { name: "Chat options: Workspace chat", exact: true }).click();
      await workspace.getByRole("menuitem", { name: "Delete", exact: true }).click();
      const confirmation = workspace.getByRole("dialog", { name: "Delete chat" });
      await confirmation.getByText(/Agent call records.*local delegated conversations.*does not delete working files/i).waitFor();
      await workspace.keyboard.press("Escape");
      await confirmation.waitFor({ state: "detached" });
    }
    await workspaceDraft.fill("@local");
    assert.equal(await workspace.getByRole("listbox", { name: "Server", exact: true }).count(), 0);
    await workspace.getByRole("button", { name: /^Agent calls/ }).click().catch(async (error) => {
      throw new Error(`${url}: ${workspaceErrors.join("; ")}\n${JSON.stringify(workspaceAgentInputs.slice(-15))}\n${(await workspace.locator("body").innerText()).slice(0, 2500)}`, { cause: error });
    });
    const dialog = workspace.getByRole("dialog");
    await dialog.getByRole("button", { name: "Local / Workspace · Completed" }).click();
    const priorRequests = workspaceRequests.length;
    await dialog.getByRole("button", { name: "Open child chat", exact: true }).click();
    await dialog.waitFor({ state: "detached" });
    await workspace.getByText("Delegated child chat", { exact: true }).waitFor();
    assert.equal(await workspaceDraft.isDisabled(), true);
    const openFiles = workspace.getByRole("button", { name: "Open file sidebar", exact: true });
    if (await openFiles.isVisible()) await openFiles.click();
    const childFile = workspace.locator('[data-item-path="child-report.md"]');
    await childFile.waitFor().catch(async (error) => {
      throw new Error(`${url}: ${workspaceRequests.slice(priorRequests).join(", ")}\n${await workspace.locator(".file-sidebar").innerText()}`, { cause: error });
    });
    await childFile.click({ button: "right" });
    assert.equal(await workspace.getByRole("menuitem", { name: "Upload files", exact: true }).isDisabled(), true);
    await workspace.keyboard.press("Escape");
    const directories = workspace.getByRole("button", { name: "Switch directory", exact: true });
    const git = workspace.getByRole("tab", { name: "Git panel", exact: true });
    await directories.click();
    const checkoutFiles = workspace.waitForRequest((request) => {
      const url = new URL(request.url());
      return url.pathname.endsWith("/chats/local-child/files") && url.searchParams.get("workspace") === mainCheckout.path;
    });
    await workspace.getByRole("option", { name: /project · Main checkout/ }).click();
    await checkoutFiles;
    await git.click();
    const stage = workspace.getByRole("button", { name: "Stage all", exact: true });
    await stage.waitFor();
    assert.equal(await stage.isDisabled(), true);
    assert.ok(workspaceRequests.slice(priorRequests).some(path => path.endsWith("/chats/local-child/git")));
    assert.ok(workspaceRequests.slice(priorRequests).some(path => path.endsWith("/chats/local-child")));
    assert.ok(workspaceRequests.slice(priorRequests).some(path => path.endsWith("/chats/local-child/workspace")));
  }
  assert.deepEqual(workspaceErrors, []);
  await workspace.close();

  assert.deepEqual(errors, []);
  console.log(
    "Android-style remote calls entry, list and live details, Markdown history, approvals outside the composer form, close/back navigation, late history isolation, no legacy MCP entry, read-only project denial, chat isolation, quiet polling failures and narrow layouts passed",
  );
} finally {
  await browser?.close();
  await server.close();
}
