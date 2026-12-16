import assert from "node:assert/strict";
import test from "node:test";
import { createElement as h } from "react";
import { renderToStaticMarkup as render } from "react-dom/server";
import { fileURLToPath } from "node:url";
import { createTestViteServer } from "./vite-fixture.mjs";
import { turnForkMode, turnForkRequest, chatHasPendingApproval, chatAgentControl } from "../src/agent-presentation.ts";

const t = key => key;
const chat = { id: "chat", project_id: "project", backend: "acp:antigravity", title: "ACP operations", status: "ready", updated_at: 1, can_edit: true, can_delete: true,
  agent_state: { status: "ready", connected: true, capabilities: { fork: true } },
  transcript: { source: "acp-spool", parts: [{ id: "p1", kind: "text", role: "assistant", text: "Retained answer" }] },
  turns: [{ id: "turn1", fork_mode: "session", status: "completed", part_start: 0, input_end: 0, part_end: 1 }],
};

test("回复分叉使用服务端位置能力，Local会话保留fork，完整fork省略空字段", async context => {
  const previous = Object.getOwnPropertyDescriptor(globalThis, "navigator");
  Object.defineProperty(globalThis, "navigator", { configurable: true, value: { languages: ["en"] } });
  context.after(() => { if (previous) Object.defineProperty(globalThis, "navigator", previous); else delete globalThis.navigator; });
  const { MessageFooter } = await import("../src/message-footer.tsx");
  const tail = chat.turns[0], earlier = { ...tail, id: "earlier", fork_mode: undefined };
  for (const origin of [{}, {local_session:true}, {origin_kind:"local"}]) {
    const value = { ...chat, ...origin, turns:[earlier,tail] };
    assert.equal(turnForkMode(value, earlier), undefined);
    assert.equal(turnForkMode(value, tail), "session");
    assert.equal(turnForkMode(value, { ...tail, fork_mode: "future" }), undefined);
    assert.deepEqual(turnForkRequest(value, tail), {backend:chat.backend});
    const reply = {...earlier, fork_mode:"reply"};
    assert.equal(turnForkMode(value,reply), "reply");
    assert.deepEqual(turnForkRequest(value,reply), {backend:chat.backend,turn_id:"earlier"});
    // A page ending at an earlier reply must not acquire a full-session action.
    assert.equal(turnForkMode({...value,turns:[earlier]},earlier), undefined);
    assert.equal(turnForkMode({...value,automation_chat:true},tail), undefined);
    assert.equal(turnForkMode({...value,project_plugin:"wiki"},tail), undefined);
    if (origin.local_session || origin.origin_kind) assert.equal(chatAgentControl(value,"rename"),false);
  }
  const reply = render(h(MessageFooter,{role:"assistant",text:"Answer",t,onFork:()=>{},forkMode:"reply"}));
  const full = render(h(MessageFooter,{role:"assistant",text:"Answer",t,onFork:()=>{},forkMode:"session",forkDisabled:true}));
  assert.match(reply,/aria-label="Fork from here"/);
  assert.match(full,/aria-label="Fork conversation"/);
  assert.match(full,/disabled=""/);
  assert.match(full,/lucide-split/);
  assert.equal(turnForkMode({...chat,backend:"codex"},{...tail,fork_mode:undefined,native_turn_id:"native"}),"reply");
  assert.equal(chatHasPendingApproval(chat), false);
  assert.equal(chatHasPendingApproval({...chat, agent_state: {...chat.agent_state, pending_approval: {id: "a1"}}}), true);
  assert.equal(chatHasPendingApproval({...chat, turns: [{...tail, pending_approval: {id: "a2"}}]}), true);
});

async function browserFixture(context, fixture) {
  const id = "virtual:acp-operations";
  const server = await createTestViteServer(context, { root: fileURLToPath(new URL("..", import.meta.url)), configFile: false, logLevel: "error", appType: fixture ? "custom" : "spa",
    server: { host: "127.0.0.1", port: 0, watch: null, hmr: false }, esbuild: { jsx: "automatic" },
    ...(fixture && { plugins: [{ name: "acp-operations", resolveId(source) { if (source === id) return "\0" + id; }, load(source) { if (source === "\0" + id) return fixture; },
      configureServer(server) { server.middlewares.use((request, response, next) => { if (request.url !== "/operations") return next(); response.setHeader("Content-Type", "text/html"); response.end('<div id="root"></div><script type="module" src="/@id/' + id + '"></script>'); }); } }] }),
  });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
  context.after(() => browser.close());
  const page = await browser.newPage({ viewport: { width: 360, height: 850 } });
  return { page, url: `http://127.0.0.1:${server.httpServer.address().port}` };
}

test("配置保存导航取消会释放入口，旧请求不能覆盖新请求；目录和来源变化隔离草稿", {
  timeout: 30_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
}, async context => {
  const { page, url } = await browserFixture(context, `
    import {createElement as h, useState} from "react";
    import {createRoot} from "react-dom/client";
    import {useAgentConfig} from "/src/use-agent-config.ts";
    import {ChatTitleMenu} from "/src/chat-title-menu.tsx";
    import {chatAgentControl} from "/src/agent-presentation.ts";
    const option = {id:"model",name:"Model",type:"select",current_value:"initial",options:[{value:"initial",name:"Initial"},{value:"next",name:"Next"}]};
    const initial = {status:"ready",connected:true,capabilities:{config:true},config_options:[option]};
    window.saves=[]; window.reads=[]; window.catalogScope="source-a";
    const request = (path, body, signal) => {
      if (!body) { window.reads.push(path); const catalog={source:"candidate",scope:window.catalogScope,config_options:[{...option,current_value:null}]};
        return window.deferRead ? new Promise(resolve=>window.resolveRead=()=>resolve(catalog)) : Promise.resolve(catalog); }
      return new Promise((resolve,reject)=>window.saves.push({resolve,reject,signal,body}));
    };
    window.resolveSave = (index, model) => window.saves[index].resolve({...initial,config_options:[{...option,current_value:model}]});
    function App() {
      const [context,setContext]=useState({chatID:"a",enabled:true,connected:true,projectRevision:"project-a",path:"/work/a",agentRevision:"profile-a"});
      const [state,setState]=useState(initial), [draft,setDraft]=useState();
      window.configure = patch => setContext(old=>({...old,...patch}));
      const config=useAgentConfig({scope:"account/server",executionScope:JSON.stringify([context.projectRevision,context.path]),projectID:"project",chatID:context.chatID,
        backend:"acp:antigravity",enabled:context.enabled,agent:{version:"v1",config_revision:context.agentRevision,capabilities:{config_catalog:true}},
        state:context.connected?state:undefined,selection:draft,onDraft:setDraft,onState:setState,request});
      const local={id:"local",backend:"acp:antigravity",local_session:true,agent_state:{capabilities:{rename:true,fork:true}}};
      return h("div",{},
        h("button",{disabled:config.saving,onClick:()=>config.change({model:"next"})},"Save model"),
        h("button",{disabled:config.saving,onClick:()=>config.change({mode:"plan"})},"Save permission"),
        h("output",{"data-testid":"state"},JSON.stringify({saving:config.saving,stale:!!config.staleDraft,choices:config.choices,draft,source:config.source,model:state.config_options[0].current_value})),
        h(ChatTitleMenu,{title:"Local chat",pinned:false,onTogglePin(){},canManage:true,canRename:chatAgentControl(local,"rename"),canArchive:false,canDelete:false,t:key=>key,
          onRename(){},onArchive(){},onDelete(){},onError(){}}));
    }
    createRoot(document.getElementById("root")).render(h(App));`);
  page.setDefaultTimeout(5_000);
  page.on("pageerror", error => console.error("配置回归页面错误:", error.message));
  await page.goto(url + "/operations");
  const state = () => page.getByTestId("state").textContent().then(JSON.parse);
  const saving = page.getByRole("button", { name: "Save model", exact: true });
  const waitSaving = value => page.waitForFunction(value => JSON.parse(document.querySelector('[data-testid="state"]').textContent).saving === value, value);
  await page.waitForFunction(() => window.reads.length === 1);
  await saving.click(); await waitSaving(true);
  await page.evaluate(() => window.configure({ chatID: "b" })); await waitSaving(false);
  await page.evaluate(() => window.configure({ chatID: "a" }));
  await page.waitForFunction(() => window.reads.length === 3);
  assert.equal(await saving.isEnabled(), true);
  assert.equal(await page.getByRole("button", { name: "Save permission", exact: true }).isEnabled(), true);
  assert.equal(await page.evaluate(() => window.saves[0].signal.aborted), true);
  await saving.click(); await waitSaving(true);
  await page.evaluate(() => window.resolveSave(0, "stale"));
  assert.equal((await state()).model, "initial");
  assert.equal(await saving.isEnabled(), false, "旧请求 finally 不能清除新保存状态");
  await page.evaluate(() => window.resolveSave(1, "next")); await waitSaving(false);
  assert.equal((await state()).model, "next");
  await saving.click(); await waitSaving(true);
  await page.evaluate(() => window.configure({ enabled: false })); await waitSaving(false);
  await page.evaluate(() => window.configure({ enabled: true }));
  assert.equal(await saving.isEnabled(), true);
  await page.evaluate(() => window.saves[2].reject(new Error("old request rejected")));
  const firstSave = await page.evaluate(() => window.saves.length);
  await page.evaluate(() => { window.deferRead = true; window.configure({ chatID: "first-catalog" }); });
  await page.waitForFunction(() => !!window.resolveRead);
  await saving.click(); await waitSaving(true);
  await page.evaluate(() => window.resolveRead());
  await page.waitForFunction(() => !JSON.parse(document.querySelector('[data-testid="state"]').textContent).stale);
  assert.equal(await page.evaluate(index => window.saves[index].signal.aborted, firstSave), false, "首次目录补充作用域不取消正常保存");
  await page.evaluate(index => window.resolveSave(index, "first-confirmed"), firstSave); await waitSaving(false);
  assert.equal((await state()).model, "first-confirmed");
  await page.evaluate(() => { window.deferRead = false; window.configure({ chatID: "a", connected: false }); });
  await page.waitForFunction(() => JSON.parse(document.querySelector('[data-testid="state"]').textContent).source === "candidate");
  await saving.click();
  assert.equal((await state()).choices.model, "next");
  for (const patch of [{ projectRevision: "project-b" }, { path: "/work/tree" }, { agentRevision: "profile-b" }]) {
    const reads = await page.evaluate(() => window.reads.length);
    await page.evaluate(patch => window.configure(patch), patch);
    await page.waitForFunction(count => window.reads.length > count, reads);
    await page.waitForFunction(() => !JSON.parse(document.querySelector('[data-testid="state"]').textContent).draft);
    assert.equal((await state()).stale, false);
    assert.deepEqual((await state()).choices, {});
    await saving.click();
    assert.equal((await state()).stale, false);
  }
  await page.evaluate(() => { window.catalogScope = "source-b"; window.dispatchEvent(new Event("focus")); });
  await page.waitForFunction(() => !JSON.parse(document.querySelector('[data-testid="state"]').textContent).draft);
  assert.equal((await state()).stale, false);
  assert.deepEqual((await state()).choices, {});
  await page.getByRole("button", { name: "Chat options: Local chat", exact: true }).click();
  await page.getByRole("menu", { name: "Chat options" }).waitFor();
  assert.equal(await page.getByRole("menuitem", { name: "Rename", exact: true }).count(), 0);
});

test("Desktop新SSE资源保存且请求无新增默认键", { timeout: 30_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN" }, async context => {
  const { page, url } = await browserFixture(context, `import "/src/style.css"; import {createElement as h} from "react"; import {createRoot} from "react-dom/client"; import {LibraryPage} from "/src/settings-library.tsx";
    createRoot(document.getElementById("root")).render(h(LibraryPage,{data:{projects:[],library:[]},run:async command=>{window.command=command;return {};},t:key=>key}));`);
  await page.goto(url + "/operations");
  await page.getByRole("button", { name: "New MCP", exact: true }).click();
  await page.getByRole("button", { name: "MCP transport", exact: true }).click();
  const option = page.getByRole("option", { name: "Service address (SSE)", exact: true });
  assert.equal(await option.isEnabled(), true);
  await option.click();
  await page.getByLabel("Name", { exact: true }).fill("Legacy tools");
  await page.getByLabel("MCP service address", { exact: true }).fill("https://example.test/events");
  await page.locator("form").evaluate(form => form.requestSubmit());
  await page.waitForFunction(() => !!window.command);
  const command = await page.evaluate(() => window.command);
  assert.equal(command.kind, "save-library");
  assert.deepEqual(command.item.mcp, { transport: "sse", url: "https://example.test/events" });
  for (const key of ["library_sse", "supportsSSE", "credentials"]) assert.equal(Object.hasOwn(command, key), false);
});

for (const mode of ["session", "reply"]) test(`真实聊天回复底部分叉 ${mode}`, { timeout: 60_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN" }, async context => {
  const { page, url } = await browserFixture(context);
  const requests = [], errors = [];
  const current = { ...chat, local_session:true, turns: [{ ...chat.turns[0], id:"earlier", fork_mode:mode === "reply" ? "reply" : undefined, part_end:1 },{...chat.turns[0],id:"tail",part_start:1,input_end:1,part_end:2}], transcript:{...chat.transcript,parts:[...chat.transcript.parts,{id:"p2",kind:"text",role:"assistant",text:"Latest answer"}]} };
  page.on("pageerror", error => errors.push(error.message));
  page.on("dialog", dialog => dialog.accept());
  await page.addInitScript(initial => {
    window.current = initial; window.sources = [];
    window.EventSource = class {
      constructor(url) { this.url = url; this.listeners = {}; window.sources.push(this); if (url.includes("/chats/")) queueMicrotask(() => this.emit("snapshot", window.current)); }
      addEventListener(name, handler) { (this.listeners[name] ||= []).push(handler); }
      emit(name, value) { for (const handler of this.listeners[name] || []) handler({ data: JSON.stringify(value) }); }
      close() { this.closed = true; }
    };
  }, current);
  await page.route("**/api/**", async route => {
    const request = route.request(), path = new URL(request.url()).pathname, body = request.method() === "POST" ? request.postDataJSON() : undefined;
    requests.push({ method: request.method(), path, body });
    let result = {};
    if (path === "/api/version") result = { version: "test" };
    else if (path === "/api/me") result = { user: { id: "owner", nickname: "Owner" }, csrf: "fixture" };
    else if (path === "/api/navigation") result = { projects: [{ id: "project", name: "Project", archived: false }], chats: [current], sidebar: {} };
    else if (path === "/api/agents") result = [{ backend: chat.backend, enabled: true, installed: true, capabilities: chat.agent_state.capabilities, catalog: { models: [] } }];
    else if (path === "/api/profiles") result = { revision: 1, people: [] };
    else if (path.endsWith("/fork")) result = { ...current, id: "forked", title: "Forked conversation" };
    else if (path === "/api/chats/chat") result = current;
    else if (path.endsWith("/workspace")) result = { path: "/fixture", branch: "main", kind: "main", available: true, workspaces: [] };
    else if (path.endsWith("/files")) result = { path: ".", entries: [] };
    else if (path === "/api/federation/agents" || /\/(?:online|people|federation|remote-agents|commands|kanban-items)$/.test(path)) result = [];
    return route.fulfill({ contentType: "application/json", body: JSON.stringify(result) });
  });
  await page.goto(url + "/?chat=chat");
  await page.getByText("Retained answer", { exact: true }).waitFor();
  assert.equal(await page.locator("header").getByRole("button", { name: /Fork/ }).count(), 0);
  assert.equal(await page.getByRole("button", { name: "Fork conversation", exact: true }).count(), 1);
  assert.equal(await page.getByRole("button", { name: "Fork from here", exact: true }).count(), mode === "reply" ? 1 : 0);
  assert.equal(requests.some(request => /\/(?:fork|agent|messages)$/.test(request.path)), false);
  await page.getByRole("button", { name: mode === "reply" ? "Fork from here" : "Fork conversation", exact: true }).click();
  await page.getByRole("button", { name: "Forked conversation" }).first().waitFor();
  assert.deepEqual(requests.find(request => request.path.endsWith("/fork")).body, { backend: chat.backend, ...(mode === "reply" ? {turn_id:"earlier"} : {}) });
  assert.deepEqual(errors, []);
});
