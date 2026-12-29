import test from "node:test";
import assert from "node:assert/strict";
import { agentConfigDraftSections, normalizeAgentConfigSelection, optionalAgentConfigOptions } from "../src/agent-config.ts";
import { fileURLToPath } from "node:url";
import { createTestViteServer } from "./vite-fixture.mjs";

const backend = "acp:test";
const permission = (id) => ({ id, name: id, category: "permission", type: "boolean", current_value: true });

test("合法原型属性 ID 使用目录中的实际分类", () => {
  for (const id of ["constructor", "toString", "__proto__"])
    assert.deepEqual(agentConfigDraftSections(backend, [permission(id)], { [id]: false }), { [id]: "permission" });
});

test("仍在目录中的选项改分类后不沿用旧分区", () => {
  assert.deepEqual(agentConfigDraftSections(backend, [permission("guard")], { guard: false }, { guard: "model" }), { guard: "permission" });
});

const model = { id: "model", name: "Model", category: "model", type: "select", current_value: "alpha", options: [{ value: "alpha", name: "Alpha" }] };
const options = [model, permission("guard"), permission("constructor")];
const normalize = (selection, schema = options, scope = "context\0catalog") =>
  normalizeAgentConfigSelection(selection, backend, scope, schema, "context\0");

test("归一化只删除无效本地覆盖，保留 false 与合法特殊 ID", () => {
  const original = { backend, scope: "context\0catalog", values: { model: "removed", guard: false, constructor: false, gone: "old" } };
  const result = normalize(original);
  assert.deepEqual(result.values, { guard: false, constructor: false });
  assert.deepEqual(result.sections, { guard: "permission", constructor: "permission" });
  assert.deepEqual(original.values, { model: "removed", guard: false, constructor: false, gone: "old" });
  assert.equal(normalize(result), result, "无变化时保留对象引用");
});

test("无可信 schema 时保留草稿，明确空目录才移除覆盖", () => {
  const original = { backend, scope: "context\0catalog", values: { model: "alpha" } };
  assert.equal(normalizeAgentConfigSelection(original, backend, "context\0catalog", undefined), original);
  assert.equal(normalize(original, []), undefined);
});

test("首次相同上下文指纹迁移，真实作用域变化回退默认", () => {
  const original = { backend, scope: "context\0", values: { model: "alpha" } };
  assert.equal(normalize(original).scope, "context\0catalog");
  assert.equal(normalize({ ...original, scope: "different\0catalog" }), undefined);
  assert.equal(normalize({ ...original, scope: "context\0old-catalog" }), undefined);
});

test("scope 与 schema 独立：未知schema仅在两个非空指纹不同才删除", () => {
  const original = { backend, scope: "context\0catalog", values: { model: "alpha" } };
  assert.equal(normalizeAgentConfigSelection(original, backend, "context\0", undefined, "context\0"), original);
  assert.equal(normalizeAgentConfigSelection(original, backend, "context\0changed", undefined, "context\0"), undefined);
  assert.equal(normalize(original, options, "context\0").scope, original.scope, "缺scope不丢已知指纹");
  assert.equal(normalize({ ...original, scope: "context\0" }).scope, original.scope);
});

test("其他 backend 的草稿不借当前目录清理或改贴作用域", () => {
  const original = { backend: "acp:other", scope: "other", values: { model: "beta" } };
  assert.equal(normalize(original), original);
});

test("全部失效后省略配置字段，不伪造默认值或清除请求", () => {
  const result = normalize({ backend, scope: "context\0catalog", values: { model: "beta" } });
  assert.equal(result, undefined);
  assert.deepEqual(optionalAgentConfigOptions(backend, result), {});
});

test("生产 Hook 状态矩阵：新目录优先、失败基线不清理、明确实时空与pending接管", {
  timeout: 30_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
}, async context => {
  const id = "virtual:agent-config-normalize-matrix";
  const schema = [{ ...model, current_value: null, options: [{ value: "beta", name: "Beta" }] }, { ...permission("guard"), current_value: null }];
  const oldState = { status: "error", connected: false, capabilities: { config: true }, config_options: [model, permission("guard")] };
  const fixture = `
    import {createElement as h,useState} from "react";
    import {createRoot} from "react-dom/client";
    import {useAgentConfig} from "/src/use-agent-config.ts";
    import {agentConfigBaseScope,adoptAgentConfigSelection,optionalAgentConfigOptions} from "/src/agent-config.ts";
    const agent = {backend:${JSON.stringify(backend)},enabled:true,installed:true,version:"v1",capabilities:{config_catalog:true}};
    window.catalog = {source:"unavailable",scope:"catalog",config_options:[]};
    window.writes=[];
    const request = async (path,body,signal) => {
      if(body !== undefined) {window.writes.push(body);return window.savedState;}
      if(window.catalog === "pending") return new Promise((resolve,reject)=>{window.release=resolve;window.reject=reject;signal.addEventListener("abort",()=>reject(new Error("aborted")),{once:true});});
      return window.catalog;
    };
    function App() {
      const [draft,setDraft] = useState(), [state,setState] = useState(), [execution,setExecution] = useState("cwd");
      const base = agentConfigBaseScope("account/server","project",agent.backend,agent,execution);
      const config = useAgentConfig({scope:"account/server",executionScope:execution,projectID:"project",chatID:"chat",backend:agent.backend,
        enabled:true,agent,state,selection:draft,onDraft:setDraft,onState:setState,request});
      window.actions = {setState,refresh:catalog=>{window.catalog=catalog;window.release=undefined;config.retry();},change:config.change,
        draft:(values,fingerprint="catalog")=>setDraft({backend:agent.backend,scope:base+"\\0"+fingerprint,values}),
        adopt:()=>{window.catalog="pending";setExecution("target-cwd");setDraft(adoptAgentConfigSelection({backend:agent.backend,scope:base+"\\0catalog",values:{model:"beta",guard:false}},agent.backend,
          base+"\\0catalog","catalog",agentConfigBaseScope("account/server","project",agent.backend,agent),"chat"));}};
      return h("output",{id:"snapshot"},JSON.stringify({source:config.source,options:config.options,pending:config.selectionPending,
        editable:config.editable,error:config.error,payload:optionalAgentConfigOptions(agent.backend,draft),scope:draft?.scope,choices:config.choices}));
    }
    createRoot(document.getElementById("root")).render(h(App));`;
  const server = await createTestViteServer(context, {
    root: fileURLToPath(new URL("..", import.meta.url)), configFile: false, logLevel: "error", appType: "custom",
    server: { host: "127.0.0.1", port: 0, watch: null, hmr: false }, esbuild: { jsx: "automatic" },
    plugins: [{ name: id, resolveId(source) { if (source === id) return "\0" + id; }, load(source) { if (source === "\0" + id) return fixture; },
      configureServer(server) { server.middlewares.use((request, response, next) => { if (request.url !== "/matrix") return next(); response.setHeader("Content-Type", "text/html"); response.end('<div id="root"></div><script type="module" src="/@id/' + id + '"></script>'); }); } }],
  });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
  context.after(() => browser.close());
  const page = await browser.newPage({ locale: "en-US" });
  page.setDefaultTimeout(5_000);
  const errors = []; page.on("pageerror", error => errors.push(error.message));
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/matrix`);
  const snapshot = () => page.locator("#snapshot").evaluate(node => JSON.parse(node.textContent));
  const values = { model: "beta", guard: false };
  await page.evaluate(state => window.actions.setState(state), oldState);
  await page.waitForFunction(() => JSON.parse(document.querySelector("#snapshot").textContent).source === "confirmed");
  await page.evaluate(values => window.actions.draft(values), values);
  assert.deepEqual((await snapshot()).payload.config_options, values, "旧失败快照没有资格删掉新值");
  assert.equal((await snapshot()).options[0].current_value, "alpha", "旧快照仅作为显示基线");
  for (const status of ["error", "unavailable", "disconnected"]) {
    await page.evaluate(state => { window.actions.setState(state); window.actions.refresh({ source: "candidate", scope: "catalog", config_options: state.newSchema }); }, { ...oldState, status, newSchema: schema });
    await page.waitForFunction(() => JSON.parse(document.querySelector("#snapshot").textContent).source === "candidate");
    assert.deepEqual((await snapshot()).choices, values);
    assert.equal((await snapshot()).options[0].options[0].value, "beta", "新的可信catalog优先");
  }
  await page.evaluate(() => { window.actions.setState(undefined); window.actions.refresh({ source: "unavailable", config_options: [] }); });
  await page.waitForFunction(() => JSON.parse(document.querySelector("#snapshot").textContent).source === "unavailable");
  assert.deepEqual((await snapshot()).payload.config_options, values);
  for (const partial of [
    { status: "ready", connected: true, capabilities: {}, config_options: [] },
    { status: "ready", connected: true, capabilities: { config: false } },
    { status: "ready", connected: false, capabilities: { config: false }, config_options: [] },
  ]) {
    await page.evaluate(state => window.actions.setState(state), partial);
    assert.deepEqual((await snapshot()).payload.config_options, values, "partial或断线空不是实时空");
  }
  for (const config of [true, false]) {
    await page.evaluate(config => window.actions.setState({ status: "ready", connected: true, capabilities: { config }, config_options: [] }), config);
    await page.waitForFunction(() => !JSON.parse(document.querySelector("#snapshot").textContent).payload.config_options);
    assert.deepEqual((await snapshot()).options, []);
    if (!config) assert.equal((await snapshot()).editable, false);
    await page.evaluate(() => window.actions.setState(undefined));
    await page.evaluate(values => window.actions.draft(values), values);
  }
  await page.evaluate(() => window.actions.refresh({ source: "unavailable", scope: "changed", config_options: [] }));
  await page.waitForFunction(() => !JSON.parse(document.querySelector("#snapshot").textContent).payload.config_options);
  await page.evaluate(() => window.actions.adopt());
  await page.waitForFunction(() => JSON.parse(document.querySelector("#snapshot").textContent).pending);
  assert.deepEqual((await snapshot()).payload.config_options, values);
  assert.equal(await page.evaluate(() => window.actions.change({ guard: true })), false, "pending不提交接管覆盖");
  await page.evaluate(schema => window.release({ source: "candidate", config_options: schema }), schema);
  await page.waitForFunction(() => !JSON.parse(document.querySelector("#snapshot").textContent).pending);
  assert.deepEqual((await snapshot()).payload.config_options, values, "兼容缺可选scope的目标schema");
  assert.equal((await snapshot()).scope.includes("target-cwd"), true);
  const saved = { status: "ready", connected: true, capabilities: { config: true }, config_options: schema.map(option => ({ ...option, current_value: option.id === "model" ? "beta" : false })) };
  for (const outcome of ["catalog", "error"]) {
    await page.evaluate(({ state, saved }) => { window.savedState = saved; window.actions.setState(state); window.actions.refresh("pending"); }, { state: { ...oldState, status: "ready", connected: true }, saved });
    await page.waitForFunction(() => typeof window.release === "function");
    assert.equal(await page.evaluate(() => window.actions.change({ guard: false })), true, "实时state允许GET未结束时正常POST");
    await page.evaluate(({ outcome, catalog }) => outcome === "catalog" ? window.release(catalog) : window.reject(new Error("late old GET failed")),
      { outcome, catalog: { source: "confirmed", config_options: oldState.config_options } });
    await page.evaluate(state => window.actions.setState({ ...state, connected: false }), saved);
    assert.equal((await snapshot()).options[0].current_value, "beta", "POST之后断线仍显示新的确认基线");
    assert.equal((await snapshot()).options[0].options[0].value, "beta", "晚到旧GET不覆盖新schema");
    assert.equal((await snapshot()).error, "", "晚到旧GET错误也不覆盖成功保存");
    await page.evaluate(values => window.actions.draft(values), values);
    assert.deepEqual((await snapshot()).payload.config_options, values, "晚到旧目录不得误删新合法值");
  }
  assert.deepEqual(await page.evaluate(() => window.writes), [{ config_options: { guard: false } }, { config_options: { guard: false } }]);
  assert.deepEqual(errors, []);
});
