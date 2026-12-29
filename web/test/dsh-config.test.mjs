import assert from "node:assert/strict";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { createTestViteServer } from "./vite-fixture.mjs";
import { invalidAgentConfigIDs, isAgentConfigCatalog, normalizeAgentConfigSelection, optionalAgentConfigOptions } from "../src/agent-config.ts";

const modelOption = { id: "model", name: "Model", category: "model", type: "select", current_value: null,
  options: ["alpha", "beta", "plain"].map(value => ({ value, name: value })) };
const catalog = model => ({ source: "candidate", scope: "same-native-source", config_options: [modelOption,
  ...(model === "plain" ? [] : [{ id: "reasoning_effort", name: "Reasoning", category: "thought_level", type: "select", current_value: null,
    options: [{value: "", name: "Default"}, {value: model + "-effort", name: model + " effort"}] }])] });

test("DSH 历史 metadata 独立校验，不污染 candidate 当前值或可提交 schema", () => {
  const current = catalog("alpha");
  const historical = { ...modelOption, current_value: "retired", options: [{ value: "retired", name: "Retired model" }] };
  const response = { ...current, history_config_options: [historical] };
  assert.equal(isAgentConfigCatalog(current), true, "兼容缺省历史字段的老 server");
  assert.equal(isAgentConfigCatalog(response), true, "历史 ID 和主 schema ID 互相独立");
  assert.equal(isAgentConfigCatalog({ ...current, history_config_options: [] }), true);
  assert.equal(isAgentConfigCatalog({ source: "unavailable", config_options: [], history_config_options: [historical] }), true);
  for (const history of [null, {}, [historical, historical], [{ ...historical, current_value: null }],
    [{ ...historical, current_value: false }], [{ ...historical, options: [{ value: false, name: "Invalid" }] }]])
    assert.equal(isAgentConfigCatalog({ ...current, history_config_options: history }), false);
  assert.equal(isAgentConfigCatalog({ ...response, config_options: [historical] }), false, "candidate 仍要求 current_value=null");
  assert.equal(isAgentConfigCatalog({ ...current, history_config_options: [{ ...historical, current_value: "" }] }), true, "显式空默认值仍是已确认值");
  assert.deepEqual(invalidAgentConfigIDs(response.config_options, { model: "retired", reasoning_effort: "retired-effort" }), ["model", "reasoning_effort"]);
  const saved = normalizeAgentConfigSelection({ backend: "deepseek-harness", values: { model: "retired" } }, "deepseek-harness", "context", response.config_options);
  assert.deepEqual(optionalAgentConfigOptions("deepseek-harness", saved), {}, "历史值不会变成提交字段");
});

test("DSH model drafts refresh reasoning before the first message and retain only valid effort", {
  timeout: 30_000, skip: !process.env.CHROME_BIN && "requires CHROME_BIN",
}, async context => {
  const id = "virtual:dsh-config-draft";
  const fixture = `
    import {createElement as h,useState} from "react";
    import {createRoot} from "react-dom/client";
    import {useAgentConfig} from "/src/use-agent-config.ts";
    import {AgentModelMenu} from "/src/agent-model-menu.tsx";
    const agent={backend:"deepseek-harness",enabled:true,installed:true,version:"v1",capabilities:{config_catalog:true},catalog:{models:[]}};
    const request=async(path,body,signal)=>{if(body!==undefined)throw new Error("unexpected write");return (await fetch("/catalog"+path,{signal})).json();};
    function App(){
      const [draft,setDraft]=useState(), [selection,setSelection]=useState({backend:agent.backend,model:"",effort:""});
      const config=useAgentConfig({scope:"account",executionScope:"cwd",projectID:"project",chatID:"",backend:agent.backend,enabled:true,agent,selection:draft,onDraft:setDraft,onState:()=>{},request});
      window.config=config;
      return h("div",null,h(AgentModelMenu,{agents:[agent],selection,onChange:setSelection,t:key=>key,agentConfig:config}),
        h("output",{id:"snapshot"},JSON.stringify({draft:draft?.values||{},options:config.options,loading:config.loading,pending:config.selectionPending})))
    }
    createRoot(document.getElementById("root")).render(h(App));`;
  const server = await createTestViteServer(context, {
    root: fileURLToPath(new URL("..", import.meta.url)), configFile: false, logLevel: "error", appType: "custom",
    server: {host: "127.0.0.1", port: 0, watch: null, hmr: false}, esbuild: {jsx: "automatic"},
    plugins: [{name: id, resolveId(source) {if (source === id) return "\0" + id;}, load(source) {if (source === "\0" + id) return fixture;},
      configureServer(server) {server.middlewares.use((req,res,next) => {if (req.url !== "/draft") return next(); res.setHeader("Content-Type", "text/html"); res.end('<div id="root"></div><script type="module" src="/@id/' + id + '"></script>');});}}],
  });
  await server.listen();
  const {chromium} = await import("playwright");
  const browser = await chromium.launch({executablePath: process.env.CHROME_BIN, headless: true});
  context.after(() => browser.close());
  const page = await browser.newPage({ locale: "en-US" });
  const reads = [], errors = [];
  page.on("pageerror", error => errors.push(error.message));
  await page.route("**/catalog/agents/config?**", async route => {
    const params = new URL(route.request().url()).searchParams;
    const draft = JSON.parse(params.get("config_options") || "{}");
    reads.push({draft, chat: params.get("chat_id")});
    await route.fulfill({contentType: "application/json", body: JSON.stringify(catalog(draft.model || "alpha"))});
  });
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/draft`);
  await page.getByRole("radio", {name: "alpha", exact: true}).waitFor();
  assert.deepEqual(reads, [{draft: {}, chat: null}], "default requests omit optional config_options");
  assert.equal(await page.evaluate(() => window.config.change({ model: "retired", reasoning_effort: "retired-effort" })), false,
    "生产 Hook 拒绝当前 schema 外的值，不生成草稿或目录请求");
  await page.evaluate(() => window.config.change({reasoning_effort: "alpha-effort"}));
  await page.getByRole("radio", {name: "beta", exact: true}).click();
  await page.waitForFunction(() => {
    const state = JSON.parse(document.querySelector("#snapshot").textContent);
    return state.draft.model === "beta" && !Object.hasOwn(state.draft, "reasoning_effort") && state.options.some(option => option.options?.some(choice => choice.value === "beta-effort"));
  });
  assert.deepEqual(reads.at(-1), {draft: {model: "beta"}, chat: null}, "directory request carries only model, without obsolete effort");
  await page.evaluate(() => window.config.change({reasoning_effort: "beta-effort"}));
  await page.waitForFunction(() => JSON.parse(document.querySelector("#snapshot").textContent).draft.reasoning_effort === "beta-effort");
  await page.getByRole("radio", {name: "plain", exact: true}).click();
  await page.waitForFunction(() => {
    const state = JSON.parse(document.querySelector("#snapshot").textContent);
    return state.draft.model === "plain" && !Object.hasOwn(state.draft, "reasoning_effort") && !state.options.some(option => option.category === "thought_level");
  });
  assert.deepEqual(reads.at(-1).draft, {model: "plain"});
  assert.deepEqual(errors, []);
});
