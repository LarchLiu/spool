import assert from "node:assert/strict";
import test from "node:test";
import { createElement as h } from "react";
import { renderToStaticMarkup as render } from "react-dom/server";
import { AgentModelMenu } from "../src/agent-model-menu.tsx";
import { fileURLToPath } from "node:url";
import { mkdir } from "node:fs/promises";
import { createTestViteServer } from "./vite-fixture.mjs";

const t = (key) => key;

const agents = [
  {
    backend: "codex",
    enabled: true,
    installed: true,
    catalog: {
      defaultModel: "gpt-6.1-codex",
      defaultEffort: "high",
      models: [
        {
          model: "gpt-6.1-codex",
          displayName: "GPT-6.1 Codex",
          defaultReasoningEffort: "medium",
          supportedReasoningEfforts: [{ reasoningEffort: "low" }, { reasoningEffort: "medium" }, { reasoningEffort: "high" }],
        },
      ],
    },
  },
  {
    backend: "claude",
    enabled: true,
    installed: true,
    catalog: {
      defaultModel: "claude-sonnet",
      defaultEffort: "",
      models: [
        {
          model: "claude-sonnet",
          displayName: "Claude Sonnet",
          defaultReasoningEffort: "",
          supportedReasoningEfforts: [{ reasoningEffort: "low" }, { reasoningEffort: "high" }],
        },
      ],
    },
  },
  {
    backend: "acp:antigravity",
    enabled: true,
    installed: false,
    catalog: { models: [] },
  },
];

test("AgentModelMenu 左侧纵向展示 Agent 图标列表，右侧只渲染当前选中 Agent 的模型，保留 thinking level 并移除底部说明文本", () => {
  const html = render(
    h(AgentModelMenu, {
      agents,
      selection: { backend: "codex", model: "gpt-6.1-codex", effort: "high" },
      currentBackend: "codex",
      t,
      onChange: assert.fail,
    }),
  );
  assert.match(html, /class="agent-model-rail" role="tablist" aria-orientation="vertical"/);
  assert.match(html, /data-backend="codex" aria-selected="true"/);
  assert.match(html, /data-backend="claude" aria-selected="false"/);
  assert.match(html, /data-backend="acp:antigravity" aria-selected="false" aria-label="Antigravity · Not installed"[^>]*disabled=""/);
  assert.match(html, /class="agent-model-list"/);
  assert.match(html, /GPT-6\.1 Codex/);
  assert.doesNotMatch(html, /Claude Sonnet/);
  assert.match(html, /class="model-effort"/);
  assert.match(html, /aria-label="Reasoning level"/);
  assert.doesNotMatch(html, /Applies to the next message|Only sending with another agent|creates a new chat/);
});

test("AgentModelMenu 显式内联模式默认展示第一个可用 Agent 的模型且不预选模型", () => {
  const html = render(
    h(AgentModelMenu, {
      inline: true,
      agents: [agents[2], agents[1], agents[0]],
      t,
      onChange: assert.fail,
    }),
  );
  assert.match(html, /class="model-popover model-menu-inline"/);
  assert.match(html, /data-backend="claude" aria-selected="true"/);
  assert.match(html, /Claude Sonnet/);
  assert.doesNotMatch(html, /GPT-6\.1 Codex/);
  assert.doesNotMatch(html, /aria-pressed="true"/);
});

const cachedOptions = [
  { id: "model", name: "Agent model", category: "model", type: "select", current_value: null,
    options: [{ value: "alpha", name: "Cached Alpha" }, { value: "beta", name: "Cached Beta" }] },
  { id: "mode", name: "Execution mode", type: "select", current_value: null,
    options: [{ value: "default", name: "Default mode" }, { value: "plan", name: "Plan mode" }] },
  { id: "thought_level", name: "Thinking depth", type: "select", current_value: null,
    options: [{ value: "low", name: "Quick" }, { value: "high", name: "Deep" }] },
  { id: "guard", name: "Guard", category: "permission", type: "boolean", current_value: null },
  { id: "speed", name: "Response speed", category: "speed", type: "select", current_value: null,
    options: [{ value: "fast", name: "Fast" }, { value: "normal", name: "Normal" }] },
  { id: "custom", name: "Custom setting", type: "boolean", current_value: null },
];

test("浏览 ACP 缓存不切换 Agent，选择模型一步带入草稿，权限目录共享刷新且两列独立滚动", {
  timeout: 60_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
}, async context => {
  const id = "virtual:agent-model-preview";
  const fixture = `
    import "/src/style.css";
    import { createElement as h, useRef, useState } from "react";
    import { createRoot } from "react-dom/client";
    import { useAgentConfig } from "/src/use-agent-config.ts";
    import { ModelSelectionMemory } from "/src/model-selection.ts";
    import { ComposerModelPicker } from "/src/chat-composer.tsx";
    import { PermissionPicker } from "/src/permission-picker.tsx";
    const t = key => key;
    const agents = ${JSON.stringify([agents[0], agents[1], { ...agents[2], installed: true, version: "v1", capabilities: { config_catalog: true } }])};
    // 足够多的合法 Agent 和模型同时溢出两列。
    agents.push(...Array.from({length: 12}, (_, i) => ({ ...agents[2], backend: "acp:extra-" + i, display_name: "Extra " + i })));
    agents[0].catalog.models.push(...Array.from({length: 18}, (_, i) => ({ model: "extra-" + i, displayName: "Native model " + i })));
    const request = async (path, body, signal) => {
      const response = await fetch("/api/preview" + path, {signal, ...(body === undefined ? {} : {method:"POST",body:JSON.stringify(body)})});
      const value = await response.json();
      if (!response.ok) throw new Error(value.error);
      return value;
    };
    function App() {
      const memory = useRef(new ModelSelectionMemory()).current;
      const [selection, setSelection] = useState({backend: "codex", model: "gpt-6.1-codex", effort: "low"});
      const [draft, setDraft] = useState(), [actual, setActual] = useState(), [project, setProject] = useState("project-a"), [chat, setChat] = useState();
      const [open, setOpen] = useState(false), [permissions, setPermissions] = useState(false);
      const agent = agents.find(item => item.backend === selection.backend);
      const config = useAgentConfig({scope: "server/account/" + (chat?.id || ""), executionScope: "cwd", projectID: project,
        chatID: chat?.backend === selection.backend ? chat.id : "", previewChat: chat, backend: selection.backend,
        enabled: agent.enabled && agent.installed, previewEnabled: !chat?.id, agent, state: selection.backend.startsWith("acp:") ? actual : undefined, selection: draft, onDraft: setDraft, onState: setActual, request});
      window.navigate = (project = "project-b") => { setProject(project); setChat(undefined); setActual(undefined); setOpen(false); setSelection({backend:"codex",model:"gpt-6.1-codex",effort:"high"}); setDraft(undefined); };
      window.coldPreview = project => { setProject(project); setActual(undefined); setOpen(false); setChat(undefined);
        setSelection({backend:"codex",model:"gpt-6.1-codex",effort:"low"});
        setDraft({backend:"acp:antigravity",scope:"old-scope",values:{model:"beta"},sections:{model:"model"}}); };
      window.staleGuard = () => { setProject("guard-stale"); setOpen(false);
        setActual({status:"ready",connected:false,capabilities:{config:true},config_options:${JSON.stringify(cachedOptions)}
          .filter(option => option.id !== "guard").map(option => ({...option,current_value:option.id === "model" ? "alpha" : option.id === "mode" ? "default" : option.type === "boolean" ? true : option.id === "speed" ? "normal" : "low"}))}); };
      window.existingNative = () => setChat({id:"native-chat",backend:"codex"});
      window.disabledNative = () => { agents[0].enabled = false; setSelection(previous => ({...previous})); };
      window.emptyACP = () => { setChat({id:"empty-acp",backend:"acp:antigravity"}); setDraft({backend:"acp:antigravity",values:{mode:"plan",guard:false}}); };
      window.preparationFailed = (preserveOptions = false) => setActual(previous => ({status:"unavailable",connected:false,error:"ACP preparation failed",
        capabilities:{config:preserveOptions},config_options:preserveOptions ? previous.config_options : []}));
      window.live = () => setActual({status: "ready", connected: true, capabilities: {config: true}, config_options:
        ${JSON.stringify(cachedOptions)}.map(option => ({...option, current_value: option.id === "model" ? "alpha" : option.id === "mode" ? "default" : option.type === "boolean" ? true : option.id === "speed" ? "normal" : "low",
          options: option.id === "model" ? [{value:"alpha",name:"Live Alpha"}] : option.options})) });
      const value = {mode:"ask",saving:false,loading:false,failed:false,retry:()=>{},choose:async()=>true};
      return h("div", {style:{padding:"16px",paddingTop:"480px",width:"360px"}},
        h("output", {id:"selection"}, JSON.stringify(selection)), h("output", {id:"draft"}, JSON.stringify(draft?.values || {})),
        h("output", {id:"stale"}, String(config.staleDraft)), h("output", {id:"sections"}, JSON.stringify(draft?.sections || {})),
        h(ComposerModelPicker, {open, onOpen:setOpen, disabled:false, agents, selection, memory, currentBackend: chat?.backend, agentConfigPreview: config.preview,
          agentConfig: selection.backend.startsWith("acp:") ? config : undefined, onChange:setSelection, t}),
        h(PermissionPicker, {backend:selection.backend,value,disabled:false,open:permissions,onOpen:value=>{setPermissions(value);setOpen(false);},agentConfig:config,t}));
    }
    createRoot(document.getElementById("root")).render(h(App));`;
  const server = await createTestViteServer(context, {
    root: fileURLToPath(new URL("..", import.meta.url)), configFile: false, logLevel: "error", appType: "custom",
    server: { host: "127.0.0.1", port: 0, watch: null, hmr: false }, esbuild: { jsx: "automatic" },
    plugins: [{ name: id, resolveId(source) { if (source === id) return "\0" + id; }, load(source) { if (source === "\0" + id) return fixture; },
      configureServer(server) { server.middlewares.use((request, response, next) => { if (request.url !== "/preview") return next(); response.setHeader("Content-Type", "text/html"); response.end('<div id="root"></div><script type="module" src="/@id/' + id + '"></script>'); }); } }],
  });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
  context.after(() => browser.close());
  const page = await browser.newPage({ locale: "en-US", viewport: { width: 400, height: 900 } });
  const reads = [], writes = [], errors = [];
  let slow = false, release, directoryFailed = false, directoryUnavailable = false;
  context.after(() => release?.());
  page.on("pageerror", error => errors.push(error.message));
  await page.route("**/api/**", async route => {
    const request = route.request();
    if (request.method() !== "GET") { writes.push(request.url()); return route.fulfill({status:500, body:"unexpected write"}); }
    const params = new URL(request.url()).searchParams;
    const project = params.get("project_id"), chat = params.get("chat_id");
    reads.push({project, chat});
    if (directoryFailed) return route.fulfill({status:503,contentType:"application/json",body:JSON.stringify({error:"Directory unavailable"})});
    if (directoryUnavailable) return route.fulfill({contentType:"application/json",body:JSON.stringify({source:"unavailable",config_options:[]})});
    if (slow && project === "project-a") await new Promise(resolve => { release = resolve; });
    const confirmed = !!chat || project === "guard-stale";
    const options = confirmed ? cachedOptions.filter(option => project !== "guard-stale" || option.id !== "guard").map(option => ({...option, current_value: option.id === "model" ? "alpha" : option.id === "mode" ? "default" : option.type === "boolean" ? true : option.id === "speed" ? "normal" : "low"})) : cachedOptions;
    await route.fulfill({contentType:"application/json",body:JSON.stringify({source:confirmed ? "confirmed" : "candidate",scope:chat || project,config_options:options})}).catch(() => {});
  });
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/preview`);
  const open = () => page.getByRole("button", {name:"Choose agent and model",exact:true}).click();
  const tab = name => page.getByRole("tab", {name,exact:true});
  await open();
  assert.deepEqual(reads, []);
  const rail = page.locator(".agent-model-rail"), list = page.locator(".agent-model-list");
  await rail.hover(); await page.mouse.wheel(0, 120);
  await page.waitForFunction(() => document.querySelector(".agent-model-rail").scrollTop > 0);
  assert.equal(await list.evaluate(element => element.scrollTop), 0);
  const railScroll = await rail.evaluate(element => element.scrollTop);
  await list.hover(); await page.mouse.wheel(0, 120);
  await page.waitForFunction(() => document.querySelector(".agent-model-list").scrollTop > 0);
  assert.equal(await rail.evaluate(element => element.scrollTop), railScroll);
  await tab("Antigravity").click();
  await page.getByRole("radio", {name:"Cached Beta",exact:true}).waitFor();
  assert.equal(JSON.parse(await page.locator("#selection").textContent()).backend, "codex");
  assert.deepEqual(JSON.parse(await page.locator("#draft").textContent()), {});
  assert.equal(await page.getByRole("slider", {name:"Reasoning level",exact:true}).count(), 1, "仅浏览 Agent 不改变当前 thinking level");
  await page.getByRole("radio", {name:"Cached Beta",exact:true}).click();
  await page.waitForFunction(() => JSON.parse(document.querySelector("#selection").textContent).backend === "acp:antigravity");
  assert.deepEqual(JSON.parse(await page.locator("#draft").textContent()), {model:"beta"});
  const thinking = page.getByRole('slider', {name:'Thinking depth',exact:true});
  assert.equal(await thinking.inputValue(), '0');
  assert.equal(await thinking.getAttribute('aria-valuetext'), 'Agent default');
  const summary = page.getByRole('button', {name:'Choose agent and model',exact:true});
  assert.equal(await summary.getAttribute('title'), 'Cached Beta · Agent default');
  await thinking.focus(); await page.keyboard.press('End');
  assert.equal(await thinking.getAttribute('aria-valuetext'), 'Deep');
  assert.equal(await summary.getAttribute('title'), 'Cached Beta · Deep');
  assert.equal(await summary.locator('span').last().textContent(), '· Deep');
  await page.keyboard.press('Home');
  assert.equal(await summary.getAttribute('title'), 'Cached Beta · Agent default');
  assert.equal(await page.locator('.model-effort').getByRole('radio').count(), 0);
  assert.equal(await page.locator("#stale").textContent(), "false");
  await page.getByRole("group", {name:"Response speed",exact:true}).getByRole("radio", {name:"Fast",exact:true}).click();
  await page.getByRole("group", {name:"Custom setting",exact:true}).getByRole("radio", {name:"Off",exact:true}).click();
  assert.deepEqual(JSON.parse(await page.locator("#draft").textContent()), {model:"beta",speed:"fast",custom:false});
  for (const name of ["Response speed", "Custom setting"]) await page.getByRole("group", {name,exact:true}).getByRole("radio", {name:"Agent default",exact:true}).click();
  await page.getByRole("button", {name:"Permissions: Default",exact:true}).click();
  await page.getByRole("radio", {name:"Plan mode",exact:true}).click();
  assert.deepEqual(JSON.parse(await page.locator("#draft").textContent()), {model:"beta",mode:"plan"});
  await page.getByRole("button", {name:"Permissions: Plan mode",exact:true}).click();
  await page.getByRole("group", {name:"Guard",exact:true}).getByRole("radio", {name:"Off",exact:true}).click();
  assert.deepEqual(JSON.parse(await page.locator("#draft").textContent()), {model:"beta",mode:"plan",guard:false});
  // 切回原生后再从预览选模型，保留已有权限草稿和显式 false；恢复模型默认只清模型。
  await open(); await tab("Codex").click();
  await page.getByRole("button", {name:"GPT-6.1 Codex",exact:true}).click();
  assert.equal(JSON.parse(await page.locator("#selection").textContent()).effort, "low", "通过ACP真实模型切换也记住原生effort");
  await tab("Antigravity").click();
  await page.waitForFunction(() => document.querySelector('[role="radio"][aria-checked="true"]')?.textContent === "Cached Beta");
  assert.equal(await page.getByRole("radio", {name:"Cached Beta",exact:true}).getAttribute("aria-checked"), "true", "预览高亮相同目标作用域保存的模型草稿");
  await page.getByRole("radio", {name:"Cached Alpha",exact:true}).click();
  assert.deepEqual(JSON.parse(await page.locator("#draft").textContent()), {model:"alpha",mode:"plan",guard:false});
  await page.getByRole("group", {name:"Agent model",exact:true}).getByRole("radio", {name:"Agent default",exact:true}).click();
  assert.deepEqual(JSON.parse(await page.locator("#draft").textContent()), {mode:"plan",guard:false});
  await open();
  await page.evaluate(() => window.live()); await open();
  await page.getByRole("radio", {name:"Live Alpha",exact:true}).waitFor();
  assert.equal(await summary.getAttribute('title'), 'Live Alpha · Quick');
  assert.equal(await page.getByRole("radio", {name:"Cached Alpha",exact:true}).count(), 0);
  assert.deepEqual(writes, []);
  if (process.env.SPOOL_MODEL_PREVIEW_SCREENSHOT === "1") {
    const artifact = fileURLToPath(new URL("../../build/artifacts/acp-model-preview/", import.meta.url));
    await mkdir(artifact, {recursive:true});
    await page.locator(".model-popover").screenshot({path: artifact + "/model-picker.png"});
  }
  // 关闭/导航后，迟到的目录不能污染另一项目，也不能自动切换 Agent。
  await page.evaluate(() => window.navigate("project-a"));
  slow = true;
  await open(); await tab("Antigravity").click();
  await page.waitForFunction(() => document.querySelector('.agent-model-list [role="status"]'));
  await page.evaluate(() => window.navigate("project-b"));
  release?.();
  slow = false;
  // 新项目正常读取；旧目录不显示，刷新读不会产生写请求。
  await open(); await tab("Antigravity").click();
  await page.getByRole("radio", {name:"Cached Beta",exact:true}).waitFor();
  assert.equal(JSON.parse(await page.locator("#selection").textContent()).backend, "codex");
  await page.getByRole("radio", {name:"Cached Beta",exact:true}).click();
  await page.getByRole("button", {name:"Permissions: Default",exact:true}).click();
  await page.getByRole("radio", {name:"Plan mode",exact:true}).click();
  await page.keyboard.press("Escape"); await open();
  // 历史准备失败不能冒充目录失败；候选缓存和保留的确认目录都仍可选择。
  for (const preserveOptions of [false, true]) {
    await page.evaluate(() => window.live());
    await page.evaluate(preserve => window.preparationFailed(preserve), preserveOptions);
    await page.getByRole("radio", {name:"Cached Beta",exact:true}).waitFor();
    assert.equal(await page.getByRole("radio", {name:"Live Alpha",exact:true}).count(),0,"可信候选目录优先于失败旧AgentState");
    assert.equal(await page.getByText("ACP preparation failed", {exact:true}).count(), 0);
    assert.equal(await page.getByRole("button", {name:"Retry",exact:true}).count(), 0);
    await page.getByRole("button", {name:"Permissions: Plan mode",exact:true}).click();
    await page.getByRole("radio", {name:"Plan mode",exact:true}).waitFor();
    assert.equal(await page.getByText("ACP preparation failed", {exact:true}).count(), 0);
    await page.keyboard.press("Escape");
    await open();
  }
  // 真正的只读目录错误仍显示并可重试，不触发 Agent preparation。
  directoryFailed = true;
  await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  const directoryError = page.getByRole("alert").filter({hasText:"Directory unavailable"});
  await directoryError.waitFor();
  directoryFailed = false;
  await directoryError.getByRole("button", {name:"Retry",exact:true}).click();
  await directoryError.waitFor({state:"detached"});
  // 可信目录删除权限 ID 后自动清理，不增加专门恢复按钮。
  await page.getByRole('button', {name:'Permissions: Plan mode',exact:true}).click();
  await page.getByRole('group', {name:'Guard',exact:true}).getByRole('radio', {name:'Off',exact:true}).click();
  assert.equal(JSON.parse(await page.locator('#sections').textContent()).guard, 'permission');
  await page.evaluate(() => window.staleGuard()); await open();
  await page.waitForFunction(() => document.querySelector('#draft').textContent === '{}');
  assert.equal(JSON.parse(await page.locator('#sections').textContent()).guard, undefined);
  assert.equal(await page.locator('.agent-model-list').getByRole('button', {name:'Agent default',exact:true}).count(), 0);
  await page.getByRole('button', {name:'Permissions: Default mode',exact:true}).click();
  assert.equal(await page.getByRole('region', {name:'Permissions',exact:true}).getByRole('button', {name:'Clear selection',exact:true}).count(), 0);
  await page.getByRole('radio', {name:'Plan mode',exact:true}).click();
  assert.deepEqual(JSON.parse(await page.locator('#draft').textContent()), {mode:'plan'});
  // 旧 ACP 草稿＋冷目录或读取失败时，默认入口仍能实际切换后端并清除旧选择。
  for (const failure of ['unavailable', 'error']) {
    directoryUnavailable = failure === 'unavailable'; directoryFailed = failure === 'error';
    await page.evaluate(failure => window.coldPreview('cold-' + failure), failure);
    await open(); await tab('Antigravity').click();
    if (failure === 'error') await page.getByRole('alert').filter({hasText:'Directory unavailable'}).waitFor();
    else await page.getByText('Configuration not discovered yet', {exact:true}).waitFor();
    const defaultChoice = page.locator('.agent-model-list').getByRole('button', {name:'Agent default',exact:true});
    assert.equal(await defaultChoice.count(), 1); await defaultChoice.click();
    await page.waitForFunction(() => JSON.parse(document.querySelector('#selection').textContent).backend === 'acp:antigravity');
    assert.deepEqual(JSON.parse(await page.locator('#draft').textContent()), {});
    assert.deepEqual(writes, []);
  }
  directoryUnavailable = false; directoryFailed = false;
  // 已有聊天禁止跨ACP边界，即使是零回合；旧选择漂移仅允许返回聊天本身的Agent default。
  await page.evaluate(() => window.navigate("project-b"));
  await page.evaluate(() => window.disabledNative());
  await open(); await tab("Antigravity").click();
  await page.getByRole("radio", {name:"Cached Beta",exact:true}).click();
  assert.equal(JSON.parse(await page.locator("#selection").textContent()).backend, "acp:antigravity", "无chat时当前native被禁用也能选择可用ACP");
  await page.evaluate(() => window.navigate("project-b"));
  await page.evaluate(() => window.existingNative());
  await open();
  assert.equal(await tab("Antigravity").isDisabled(), true);
  assert.equal(await tab("Claude").isDisabled(), false, "原生之间仍可切换");
  const readsBeforeExisting = reads.length;
  await page.evaluate(() => window.emptyACP());
  assert.equal(await tab("Codex · Disabled").isDisabled(), true);
  assert.equal(await tab("Extra 0").isDisabled(), true);
  await tab("Antigravity").click();
  assert.equal(await page.getByRole("radio", {name:"Cached Beta",exact:true}).count(), 0);
  assert.equal(reads.length, readsBeforeExisting, "真实chat不能通过跨Agent preview获取目录");
  await page.getByRole("button", {name:"Agent default",exact:true}).click();
  await page.getByRole("radio", {name:"Cached Alpha",exact:true}).waitFor();
  assert.equal(reads.at(-1).chat, "empty-acp", "回到chat自身后才获取会话目录");
  assert.equal(JSON.parse(await page.locator("#selection").textContent()).backend, "acp:antigravity");
  assert.deepEqual(JSON.parse(await page.locator("#draft").textContent()), {mode:"plan",guard:false});
  assert.deepEqual(errors, []);
  assert.deepEqual(writes, []);
});

test("ACP preview 复用请求及目标草稿，clear/reset按ID清理且拒绝真实会话和异常confirmed", {
  timeout: 30_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
}, async context => {
  const id = "virtual:agent-model-preview-boundaries";
  const fixture = `
    import {createElement as h,useState} from "react";
    import {createRoot} from "react-dom/client";
    import {useAgentConfig,useAgentConfigPreview} from "/src/use-agent-config.ts";
    import {optionalAgentConfigOptions} from "/src/agent-config.ts";
    import {api} from "/src/api.ts";
    const agent = {backend:"acp:antigravity",enabled:true,installed:true,version:"v1",capabilities:{config_catalog:true}};
    const request = async (path,body,signal) => {
      if (body !== undefined) throw new Error("Unexpected write");
      return (await fetch("/intercept" + path,{signal})).json();
    };
    function App() {
      const [draft,setDraft] = useState({backend:agent.backend,values:{model:"beta",guard:false,speed:"fast",custom:false}});
      const [writable,setWritable] = useState(true), [chat,setChat] = useState(), [chatID,setChatID] = useState("");
      const [chosen,setChosen] = useState(0);
      const config = useAgentConfig({scope:"account",executionScope:"cwd",projectID:"project",chatID,previewChat:chat,
        backend:"codex",enabled:false,previewEnabled:writable,selection:draft,onDraft:setDraft,onState:()=>{},request});
      const preview = useAgentConfigPreview(config.preview,agent,()=>setChosen(value=>value+1));
      window.actions = {setWritable,setChat,setChatID,setDraft,
        change:values=>preview.change(values),clear:()=>preview.clear(),reset:ids=>preview.resetDraft(ids),retry:()=>preview.retry(),
        send:()=>api("/preview-message",optionalAgentConfigOptions(agent.backend,draft)),
        direct:source=>config.preview.choose(agent,{source,scope:"catalog",config_options:source === "unavailable" ? [] : ${JSON.stringify(cachedOptions)}.map(option=>({...option,current_value:source === "candidate" ? null : option.type === "boolean" ? true : option.options[0].value}))},{model:"alpha"})};
      return h("output",{id:"snapshot"},JSON.stringify({draft:draft?.values||{},choices:preview.choices,source:preview.source,editable:preview.editable,chosen}));
    }
    createRoot(document.getElementById("root")).render(h(App));`;
  const server = await createTestViteServer(context, {
    root: fileURLToPath(new URL("..", import.meta.url)), configFile:false, logLevel:"error", appType:"custom",
    server:{host:"127.0.0.1",port:0,watch:null,hmr:false},esbuild:{jsx:"automatic"},
    plugins:[{name:id,resolveId(source){if(source===id)return "\0"+id;},load(source){if(source==="\0"+id)return fixture;},
      configureServer(server){server.middlewares.use((request,response,next)=>{if(request.url!=="/boundaries")return next();response.setHeader("Content-Type","text/html");response.end('<div id="root"></div><script type="module" src="/@id/'+id+'"></script>');});}}],
  });
  await server.listen();
  const {chromium} = await import("playwright");
  const browser = await chromium.launch({executablePath:process.env.CHROME_BIN,headless:true});
  context.after(()=>browser.close());
  const page = await browser.newPage({ locale: "en-US" });
  const reads = [], errors = [];
  let source = "candidate";
  page.on("pageerror",error=>errors.push(error.message));
  await page.route("**/intercept/agents/config?**",async route=>{
    reads.push(route.request().url());
    const schema = [...cachedOptions, ...["__proto__", "constructor", "toString"].map(id=>({id,name:id,category:"permission",type:"boolean",current_value:null}))];
    const options = source === "candidate" ? schema : schema.map(option=>({...option,current_value:option.type === "boolean" ? true : option.options[0].value}));
    await route.fulfill({contentType:"application/json",body:JSON.stringify({source,scope:"catalog",config_options:options})});
  });
  const sent = [];
  await page.route("**/api/preview-message",async route=>{sent.push(route.request().postDataJSON());await route.fulfill({contentType:"application/json",body:"{}"});});
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/boundaries`);
  const snapshot = async ()=>JSON.parse(await page.locator("#snapshot").textContent());
  await page.waitForFunction(()=>JSON.parse(document.querySelector("#snapshot").textContent).editable);
  assert.equal(reads.length,1,"preview只使用注入的request，不回退默认api");
  assert.deepEqual((await snapshot()).choices,{model:"beta",guard:false,speed:"fast",custom:false});
  await page.evaluate(()=>window.actions.reset("model"));
  await page.waitForFunction(()=>!Object.hasOwn(JSON.parse(document.querySelector("#snapshot").textContent).draft,"model"));
  assert.deepEqual((await snapshot()).draft,{guard:false,speed:"fast",custom:false});
  assert.equal(await page.evaluate(()=>window.actions.change({model:"alpha"})),true);
  assert.deepEqual((await snapshot()).draft,{guard:false,speed:"fast",custom:false,model:"alpha"});
  await page.evaluate(()=>window.actions.reset());
  assert.deepEqual((await snapshot()).draft,{},"无ID reset清全部目标草稿，包括显式false");
  assert.equal(await page.evaluate(()=>window.actions.change({model:"beta",guard:false})),true);
  assert.equal(await page.evaluate(()=>window.actions.clear()),true);
  assert.deepEqual((await snapshot()).draft,{});
  assert.equal(await page.evaluate(()=>window.actions.change({custom:false})),true);
  assert.equal(await page.evaluate(()=>window.actions.change({})),true);
  assert.deepEqual((await snapshot()).draft,{});
  const special = Object.fromEntries(["__proto__","constructor","toString"].map(id=>[id,false]));
  assert.equal(await page.evaluate(values=>window.actions.change(JSON.parse(values)),JSON.stringify(special)),true);
  assert.deepEqual((await snapshot()).draft,special);
  await page.evaluate(()=>window.actions.send());
  assert.deepEqual(sent,[{config_options:special}],"preview特殊ID与false作为own key进入真实JSON请求");
  for(const id of Object.keys(special)) assert.equal(Object.hasOwn(sent[0].config_options,id),true);
  await page.evaluate(()=>window.actions.reset());
  for (const invalidSource of ["unavailable","confirmed"]) {
    assert.equal(await page.evaluate(value=>window.actions.direct(value),invalidSource),false);
  }
  await page.evaluate(()=>window.actions.setWritable(false));
  assert.equal(await page.evaluate(()=>window.actions.direct("candidate")),false);
  await page.evaluate(()=>window.actions.setWritable(true));
  for (const backend of ["codex","acp:antigravity"]) {
    await page.evaluate(backend=>window.actions.setChat({id:"real-chat",backend}),backend);
    assert.equal(await page.evaluate(()=>window.actions.direct("candidate")),false,"任何真实previewChat均拒绝导入");
  }
  await page.evaluate(()=>{window.actions.setChat(undefined);window.actions.setChatID("real-chat");});
  assert.equal(await page.evaluate(()=>window.actions.direct("candidate")),false,"chatID本身也禁止project preview");
  await page.evaluate(()=>window.actions.setChatID(""));
  await page.waitForFunction(()=>JSON.parse(document.querySelector("#snapshot").textContent).editable);
  source = "confirmed";
  await page.evaluate(()=>window.actions.retry());
  await page.waitForFunction(()=>JSON.parse(document.querySelector("#snapshot").textContent).source==="confirmed");
  const before = await snapshot();
  assert.equal(before.editable,false,"异常confirmed项目目录只读");
  assert.equal(await page.evaluate(()=>window.actions.change({model:"alpha"})),false);
  assert.equal(await page.evaluate(()=>window.actions.clear()),false);
  await page.evaluate(()=>window.actions.reset());
  assert.deepEqual(await snapshot(),before,"被拒绝的操作不切换Agent或修改草稿");
  assert.deepEqual(errors,[]);
});
