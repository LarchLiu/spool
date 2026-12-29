import assert from "node:assert/strict";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { createTestViteServer } from "./vite-fixture.mjs";

const choices = Array.from({ length: 40 }, (_, index) => ({ value: `model-${index}`, name: `Model ${index}` }));
function catalog(model = "model-0", source = "candidate", scope = "native-source", modelChoices = choices) {
  return { source, scope, config_options: [{ id: "model", name: "Model", category: "model", type: "select",
    current_value: source === "candidate" ? null : model, options: modelChoices },
    ...(model === "model-39" ? [] : [{ id: "reasoning_effort", name: "Reasoning", category: "thought_level", type: "select",
      current_value: source === "candidate" ? null : `${model}-effort`,
      options: [{ value: `${model}-effort`, name: `${model} effort` }, { value: `${model}-high`, name: `${model} high` }] }]),
    { id: "permission", name: "Permission", category: "permission", type: "select", current_value: source === "confirmed" ? "read-only" : null,
      options: [{ value: "read-only", name: "Read only" }, { value: "workspace-write", name: "Workspace write" }] }] };
}
async function fixture(context, connected = false, preview = false) {
  const id = "virtual:dsh-model-stability";
  const source = `
    import {createElement as h,useState} from "react";
    import {createRoot} from "react-dom/client";
    import {useAgentConfig} from "/src/use-agent-config.ts";
    import {AgentModelMenu} from "/src/agent-model-menu.tsx";
    import {agentConfigPermissionLabel,agentConfigPermissionControls,AgentConfigOptions} from "/src/agent-config-controls.tsx";
    import "/src/style.css";
    const agent={backend:"deepseek-harness",enabled:true,installed:true,version:"v1",capabilities:{config_catalog:true},catalog:{models:[]}};
    const nativeAgent={backend:"codex",enabled:true,installed:true,catalog:{models:[]}};
    const request=async(path,body,signal)=>{const response=await fetch("/fixture"+path,{method:body===undefined?"GET":"POST",body:body===undefined?undefined:JSON.stringify(body),signal});
      const value=await response.json();if(!response.ok)throw new Error(value.error);return value;};
    function App(){
      const [scope,setScope]=useState("account"),[draft,setDraft]=useState(),[state,setState]=useState(${connected ? JSON.stringify({ status: "ready", connected: true, capabilities: { config: true }, config_options: catalog("model-0", "confirmed").config_options }) : "undefined"});
      const [selection,setSelection]=useState({backend:${preview ? '"codex"' : 'agent.backend'},model:"",effort:""});
      const selectedAgent=selection.backend===agent.backend?agent:nativeAgent;
      const config=useAgentConfig({scope,executionScope:"cwd",projectID:"project",chatID:${connected ? '"chat"' : '""'},backend:selection.backend,enabled:true,agent:selectedAgent,state,selection:draft,onDraft:setDraft,onState:setState,request});
      window.config=config;window.setScope=setScope;
      return h("div",{style:{position:"absolute",bottom:"70px",left:"20px",width:"min(600px, calc(100vw - 40px))"}},
        h(AgentModelMenu,{agents:${preview ? '[nativeAgent,agent]' : '[agent]'},selection,onChange:setSelection,t:key=>key,agentConfig:config,agentConfigPreview:config.preview}),
        h("output",{id:"permission-label"},agentConfigPermissionLabel(agent.backend,config,key=>key)),
        h("div",{id:"permission-menu",hidden:true},h(AgentConfigOptions,{config:agentConfigPermissionControls(config),options:agentConfigPermissionControls(config).options.filter(option=>option.category==="permission"),backend:agent.backend,allowDefault:false,t:key=>key,onError(){}})),
        h("output",{id:"snapshot",style:{display:"none"}},JSON.stringify({draft:draft?.values||{},options:config.options,source:config.source,loading:config.loading,pending:config.selectionPending,saving:config.saving,editable:config.editable,error:config.error})))
    }
    createRoot(document.getElementById("root")).render(h(App));`;
  const server = await createTestViteServer(context, {
    root: fileURLToPath(new URL("..", import.meta.url)), configFile: false, logLevel: "error", appType: "custom",
    server: { host: "127.0.0.1", port: 0, watch: null, hmr: false }, esbuild: { jsx: "automatic" },
    plugins: [{ name: id, resolveId(value) { if (value === id) return "\0" + id; }, load(value) { if (value === "\0" + id) return source; },
      configureServer(server) { server.middlewares.use((req, res, next) => { if (req.url !== "/models") return next(); res.setHeader("Content-Type", "text/html"); res.end('<div id="root"></div><script type="module" src="/@id/' + id + '"></script>'); }); } }],
  });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
  context.after(() => browser.close());
  const page = await browser.newPage({ locale: "en-US", viewport: { width: 1100, height: 800 } });
  const errors = [], reads = [], writes = [], held = [];
  let holdReads = false, holdWrites = false, waiter;
  const nextHeld = () => held.length ? Promise.resolve(held.shift()) : new Promise(resolve => { waiter = resolve; });
  page.on("pageerror", error => errors.push(error.message));
  await page.route("**/fixture/**", async route => {
    const url = new URL(route.request().url()), params = url.searchParams;
    const values = route.request().method() === "POST" ? route.request().postDataJSON().config_options : JSON.parse(params.get("config_options") || "{}");
    const write = route.request().method() === "POST";
    (write ? writes : reads).push(values);
    const response = write ? { status: "ready", connected: true, capabilities: { config: true }, config_options: catalog(values.model || "model-0", "confirmed").config_options
      .map(option => option.category === "permission" && values.permission ? { ...option, current_value: values.permission } : option) }
      : catalog(values.model || "model-0");
    if (write ? holdWrites : holdReads) {
      if (waiter) { const resolve = waiter; waiter = undefined; resolve({ route, response }); }
      else held.push({ route, response });
    } else await route.fulfill({ json: response });
  });
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/models`);
  if (preview) await page.getByRole("tab", { name: "DeepSeek Harness", exact: true }).click();
  await page.getByRole("radio", { name: "Model 0", exact: true }).waitFor();
  await page.waitForFunction(() => !JSON.parse(document.querySelector("#snapshot").textContent).loading);
  return { page, errors, reads, writes, held, nextHeld, holdReads: value => { holdReads = value; }, holdWrites: value => { holdWrites = value; } };
}
async function remember(page, name) {
  await page.getByRole("radio", { name, exact: true }).scrollIntoViewIfNeeded();
  await page.evaluate(name => {
    const node = [...document.querySelectorAll('button[role="radio"]')].find(node => node.textContent.trim() === name);
    window.modelRow = node; window.modelList = document.querySelector(".agent-model-list");
    window.modelDefault = [...document.querySelectorAll('button[role="radio"]')].find(node => node.textContent.trim() === "Default");
  }, name);
  return metrics(page);
}
async function metrics(page) {
  return page.evaluate(() => {
    const rect = node => { const box = node.getBoundingClientRect(); return { x: box.x, y: box.y, width: box.width, height: box.height }; };
    return { mounted: window.modelRow?.isConnected, listSame: window.modelList === document.querySelector(".agent-model-list"),
      defaultMounted: window.modelDefault ? window.modelDefault.isConnected : undefined,
      scroll: document.querySelector(".agent-model-list").scrollTop, focus: document.activeElement === window.modelRow,
      box: rect(document.querySelector(".model-popover")), listBox: rect(document.querySelector(".agent-model-list")) };
  });
}
function stable(before, after, focus = true, listSize = true) {
  assert.equal(after.mounted, true); assert.equal(after.listSame, true);
  if (before.defaultMounted) assert.equal(after.defaultMounted, true);
  assert.ok(Math.abs(after.scroll - before.scroll) <= 1, `scroll moved: ${before.scroll} -> ${after.scroll}`);
  assert.deepEqual(after.box, before.box);
  assert.equal(after.listBox.y, before.listBox.y);
  if (listSize) assert.deepEqual(after.listBox, before.listBox);
  if (focus) assert.equal(after.focus, true);
}
async function flush(page) {
  await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
}

test("DSH 新草稿慢目录刷新不卸载模型行，保留滚动、焦点和浮层几何", {
  timeout: 60_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
}, async context => {
  const f = await fixture(context), { page } = f;
  f.holdReads(true);
  const before = await remember(page, "Model 25");
  await page.getByRole("radio", { name: "Model 25", exact: true }).click();
  await page.waitForFunction(() => JSON.parse(document.querySelector("#snapshot").textContent).pending);
  await flush(page);
  stable(before, await metrics(page));
  assert.equal(await page.getByRole("radio", { name: "Model 25", exact: true }).getAttribute("aria-disabled"), "true");
  assert.equal(await page.getByRole("slider").isDisabled(), true, "目录刷新期间保留只读思考展示，不采用旧 schema 执行");
  await page.waitForFunction(() => JSON.parse(document.querySelector("#snapshot").textContent).draft.model === "model-25");
  assert.deepEqual(f.reads.at(-1), { model: "model-25" });
  const readCount = f.reads.length;
  await page.evaluate(() => [...document.querySelectorAll('button[role="radio"]')].find(node => node.textContent.trim() === "Model 26").click());
  await flush(page);
  assert.equal(f.reads.length, readCount, "等待当前 schema 时快速重复选择不发新请求");
  assert.equal(await page.evaluate(() => JSON.parse(document.querySelector("#snapshot").textContent).draft.model), "model-25");
  await (await f.nextHeld()).route.fulfill({ json: catalog("model-25") });
  await page.waitForFunction(() => !JSON.parse(document.querySelector("#snapshot").textContent).pending);
  stable(before, await metrics(page));
  await page.getByRole("slider").waitFor();
  f.holdReads(false);
  await page.evaluate(() => window.config.change({ reasoning_effort: "model-25-effort" }));
  await page.getByRole("radio", { name: "Model 39", exact: true }).scrollIntoViewIfNeeded();
  const bottom = await remember(page, "Model 39");
  await page.getByRole("radio", { name: "Model 39", exact: true }).click();
  await page.waitForFunction(() => { const state = JSON.parse(document.querySelector("#snapshot").textContent); return state.draft.model === "model-39" && !state.pending && !Object.hasOwn(state.draft, "reasoning_effort"); });
  stable(bottom, await metrics(page), true, false);
  assert.equal(await page.getByRole("slider").count(), 0);
  assert.deepEqual(f.errors, []); assert.equal(f.writes.length, 0);
  await page.setViewportSize({ width: 390, height: 660 });
  const box = await page.locator(".model-popover").boundingBox();
  assert.ok(box.x >= 0 && box.x + box.width <= 390 && box.y >= 0 && box.y + box.height <= 660, "窄屏浮层保持可见");
});

test("DSH 草稿读取失败保留展示但禁用执行，默认刷新和真实 choices 变更正确生效", {
  timeout: 60_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
}, async context => {
  const f = await fixture(context), { page } = f;
  f.holdReads(true);
  const before = await remember(page, "Model 30");
  await page.getByRole("radio", { name: "Model 30", exact: true }).click();
  await page.waitForFunction(() => JSON.parse(document.querySelector("#snapshot").textContent).pending);
  await (await f.nextHeld()).route.fulfill({ status: 503, json: { error: "directory unavailable" } });
  await page.getByRole("alert").waitFor();
  stable(before, await metrics(page), true, false);
  assert.equal(await page.getByRole("radio", { name: "Model 30", exact: true }).getAttribute("aria-disabled"), "true");
  await page.evaluate(() => window.config.retry());
  await page.waitForFunction(() => JSON.parse(document.querySelector("#snapshot").textContent).loading);
  await (await f.nextHeld()).route.fulfill({ json: catalog("model-30") });
  await page.waitForFunction(() => !JSON.parse(document.querySelector("#snapshot").textContent).pending);
  await page.getByRole("radio", { name: "Default", exact: true }).scrollIntoViewIfNeeded();
  const defaultBefore = await remember(page, "Default");
  await page.getByRole("radio", { name: "Default", exact: true }).click();
  await page.waitForFunction(() => JSON.parse(document.querySelector("#snapshot").textContent).loading);
  stable(defaultBefore, await metrics(page));
  assert.deepEqual(f.reads.at(-1), {});
  await (await f.nextHeld()).route.fulfill({ json: catalog("model-0") });
  await page.waitForFunction(() => !JSON.parse(document.querySelector("#snapshot").textContent).loading);
  await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await page.waitForFunction(() => !!JSON.parse(document.querySelector("#snapshot").textContent).editable);
  await flush(page);
  await (await f.nextHeld()).route.fulfill({ json: catalog("model-0", "candidate", "native-source", choices.slice(0, 5)) });
  await page.getByRole("radio", { name: "Model 30", exact: true }).waitFor({ state: "detached" });
  assert.equal(await page.getByRole("radio").count(), 6);
  await page.evaluate(() => window.setScope("different-account"));
  await page.getByRole("radio", { name: "Model 0", exact: true }).waitFor({ state: "detached" });
  assert.deepEqual(f.errors, []);
});

test("从其他 Agent 预览首次选择 DSH 保留模型行和滚动，展示缓存不变成执行 schema", {
  timeout: 60_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
}, async context => {
  const f = await fixture(context, false, true), { page } = f;
  f.holdReads(true);
  const before = await remember(page, "Model 25");
  await page.getByRole("radio", { name: "Model 25", exact: true }).click();
  await page.waitForFunction(() => JSON.parse(document.querySelector("#snapshot").textContent).pending);
  stable(before, await metrics(page));
  const pending = await page.evaluate(() => JSON.parse(document.querySelector("#snapshot").textContent));
  assert.equal(pending.draft.model, "model-25");
  assert.deepEqual(pending.options, [], "目标执行 schema 未返回时不借预览目录执行");
  assert.equal(pending.editable, false);
  await (await f.nextHeld()).route.fulfill({ json: catalog("model-25") });
  await page.waitForFunction(() => !JSON.parse(document.querySelector("#snapshot").textContent).pending);
  stable(before, await metrics(page));
  assert.deepEqual(f.errors, []); assert.equal(f.writes.length, 0);
});

test("DSH 独立保存权限更新已确认展示并保留未发送模型草稿", {
  timeout: 60_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
}, async context => {
  const f = await fixture(context, true), { page } = f;
  await page.getByRole("radio", { name: "Model 25", exact: true }).click();
  await page.waitForFunction(() => { const state = JSON.parse(document.querySelector("#snapshot").textContent); return state.draft.model === "model-25" && !state.pending; });
  f.holdWrites(true);
  await page.evaluate(() => { window.permissionSave = window.config.change({ permission: "workspace-write" }); });
  const save = await f.nextHeld();
  await page.waitForFunction(() => document.querySelector("#permission-label").textContent === "Workspace write");
  assert.equal(await page.locator('#permission-menu button[role="radio"][aria-checked="true"]').textContent(), "Workspace write");
  await save.route.fulfill({ json: save.response });
  assert.equal(await page.evaluate(() => window.permissionSave), true);
  assert.equal(await page.locator("#permission-label").innerText(), "Workspace write");
  assert.equal(await page.evaluate(() => JSON.parse(document.querySelector("#snapshot").textContent).draft.model), "model-25");
  assert.deepEqual(f.writes, [{ permission: "workspace-write" }], "权限保存不携带未发送的模型草稿");
  assert.deepEqual(f.errors, []);
});

test("DSH 短视口保留可见模型行并能滚动访问完整思考控件", {
  timeout: 60_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
}, async context => {
  const f = await fixture(context), { page } = f;
  await page.setViewportSize({ width: 740, height: 360 });
  const groups = await page.locator(".agent-model-groups").boundingBox();
  assert.ok(groups.height > 0, "短屏模型区域不能被思考区挤到零高度");
  assert.ok(await page.evaluate(() => [...document.querySelectorAll('.agent-model-groups button[role="radio"]')].some(row => {
    const box = row.getBoundingClientRect(), group = row.closest(".agent-model-groups").getBoundingClientRect();
    return box.bottom > Math.max(0, group.top) && box.top < Math.min(innerHeight, group.bottom);
  })), "短屏至少有模型行处于可见区域");
  await page.getByRole("radio", { name: "Model 25", exact: true }).click();
  await page.waitForFunction(() => { const state = JSON.parse(document.querySelector("#snapshot").textContent); return state.draft.model === "model-25" && !state.pending; });
  const slider = page.getByRole("slider");
  await slider.scrollIntoViewIfNeeded();
  const box = await slider.boundingBox();
  assert.ok(box.y >= 0 && box.y + box.height <= 360, "思考 slider 可滚动到视口内");
  await slider.focus(); await slider.press("End");
  assert.equal(await slider.getAttribute("aria-valuetext"), "model-25 high");
  await page.getByRole("radio", { name: "Model 0", exact: true }).click();
  await page.waitForFunction(() => { const state = JSON.parse(document.querySelector("#snapshot").textContent); return state.draft.model === "model-0" && !state.pending; });
  assert.deepEqual(f.errors, []); assert.deepEqual(f.writes, []);
});

test("DSH 已连接聊天选模只改本地草稿，目标 schema 等待及读取失败不应用旧会话配置", {
  timeout: 60_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
}, async context => {
  const f = await fixture(context, true), { page } = f;
  const permission = async () => {
    assert.equal(await page.locator("#permission-label").innerText(), "Read only");
    assert.equal(await page.locator('#permission-menu button[role="radio"][aria-checked="true"]').textContent(), "Read only");
  };
  await permission();
  f.holdReads(true);
  const before = await remember(page, "Model 25");
  await page.getByRole("radio", { name: "Model 25", exact: true }).click();
  await page.waitForFunction(() => JSON.parse(document.querySelector("#snapshot").textContent).pending);
  assert.equal(await page.getByText("Saving…", { exact: true }).count(), 0);
  await permission();
  stable(before, await metrics(page));
  assert.equal(await page.getByRole("slider").isDisabled(), true);
  await (await f.nextHeld()).route.fulfill({ json: catalog("model-25") });
  await page.waitForFunction(() => !JSON.parse(document.querySelector("#snapshot").textContent).pending);
  stable(before, await metrics(page));
  await permission();
  await page.evaluate(() => window.config.change({ reasoning_effort: "model-25-high" }));
  assert.equal(await page.getByRole("slider").getAttribute("aria-valuetext"), "model-25 high");
  assert.equal(await page.evaluate(() => JSON.parse(document.querySelector("#snapshot").textContent).saving), false);
  const bottom = await remember(page, "Model 39");
  await page.getByRole("radio", { name: "Model 39", exact: true }).click();
  await page.waitForFunction(() => JSON.parse(document.querySelector("#snapshot").textContent).pending);
  stable(bottom, await metrics(page));
  await (await f.nextHeld()).route.fulfill({ status: 503, json: { error: "directory unavailable" } });
  await page.getByRole("alert").waitFor();
  stable(bottom, await metrics(page), true, false);
  assert.equal(await page.getByRole("radio", { name: "Model 39", exact: true }).getAttribute("aria-checked"), "true");
  assert.equal(await page.evaluate(() => JSON.parse(document.querySelector("#snapshot").textContent).pending), true, "目标目录失败时继续阻止提交，不能用旧 live schema 放行");
  assert.equal(await page.evaluate(() => window.config.change({ reasoning_effort: "model-0-high" })), false);
  await permission();
  assert.deepEqual(f.writes, [], "选模、思考和读取失败均不写入原生会话");
  assert.deepEqual(f.errors, []);
});
