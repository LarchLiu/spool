import assert from "node:assert/strict";
import test from "node:test";
import { createElement as h } from "react";
import { renderToStaticMarkup as render } from "react-dom/server";
import { AgentCard, CachedAgentModels } from "../.test-build/components/web/src/settings-pages.js";
import { createTestViteServer } from "./vite-fixture.mjs";

const t = (key, values) => key.replace("{count}", String(values?.count));

test("DSH settings list models and descriptions from the native catalog", () => {
  const agent = {
    backend: "deepseek-harness", enabled: true, installed: true, executable: "",
    checked_at: 1, catalog: { models: [{
      model: '["provider","deepseek-model"]', displayName: "DeepSeek model",
      description: "Native catalog description",
      supportedReasoningEfforts: [{ reasoningEffort: "low" }, { reasoningEffort: "high" }],
    }] },
  };
  const before = structuredClone(agent);
  const html = render(h(AgentCard, { agent, data: { agents: [agent] }, run: async () => {}, t }));
  const list = html.match(/<details class="settings-models">[\s\S]*?<\/details>/)?.[0];
  assert.ok(list, "settings render a model list");
  assert.match(list, /<summary>1 models · checked /);
  assert.match(list, /<span>DeepSeek model<\/span>/);
  assert.match(list, /<small>low \/ high<\/small>/);
  assert.doesNotMatch(list, /cached models|No cached models/);
  assert.match(html, /Native catalog description/);
  assert.deepEqual(agent, before);
});

test("ACP settings retain cached models even when a native-style catalog is present", () => {
  const agent = {
    backend: "acp:antigravity", enabled: true, installed: true, executable: "",
    cached_models: [{ value: "acp-model", name: "Cached ACP model" }],
    catalog: { models: [{ model: "stale", displayName: "Stale catalog model" }] },
  };
  const html = render(h(AgentCard, { agent, data: { agents: [agent] }, run: async () => {}, t }));
  const list = html.match(/<details class="settings-models">[\s\S]*?<\/details>/)?.[0];
  assert.match(list, /1 cached models/);
  assert.match(list, /Cached ACP model/);
  assert.doesNotMatch(list, /Stale catalog model/);
});

test("Agent cached models form one read-only list deduplicated by real model ID", () => {
  const agent = { backend: "acp:antigravity", cached_models: [
    { value: "provider/alpha", name: "Alpha", group: "Provider" },
    { value: "provider/alpha", name: "Duplicate Alpha" },
    { value: "provider/beta", name: "" },
    { value: "other/alpha", name: "Alpha" },
    { value: "", name: "Invalid empty ID" },
  ] };
  const before = structuredClone(agent);
  const html = render(h(CachedAgentModels, { agent, t }));
  assert.match(html, /<summary>3 cached models<\/summary>/);
  assert.equal((html.match(/class="settings-cached-model-row"/g) || []).length, 3);
  assert.match(html, /title="provider\/alpha">Alpha<\/span><small>Provider/);
  assert.match(html, /title="provider\/beta">provider\/beta/);
  assert.match(html, /title="other\/alpha">Alpha/);
  assert.doesNotMatch(html, /Invalid empty ID|Duplicate Alpha|settings-cached-model-scope|settings-cached-model-cwd|<button|<input|<select|role="radio"|aria-checked|Agent default|No cached models/);
  assert.deepEqual(agent, before);
});

test("older settings responses and empty caches show an honest empty state", () => {
  for (const cached_models of [undefined, [], [{ value: "", name: "Invalid empty ID" }]]) {
    const html = render(h(CachedAgentModels, { agent: { backend: "acp:antigravity", cached_models }, t }));
    assert.match(html, /0 cached models/);
    assert.match(html, /No cached models available\./);
    assert.doesNotMatch(html, /settings-cached-model-row|Agent default/);
  }
});

test("project metadata never appears in the Agent model list", () => {
  const html = render(h(CachedAgentModels, { t, agent: { cached_models: [{ value: "wire", name: "Wire" }], project_id: "private-project", owner_id: "private-owner", cwd: "/private/workspace" } }));
  assert.match(html, />Wire<\/span>/);
  assert.doesNotMatch(html, /private-project|private-owner|\/private\/workspace/);
});

test("缓存模型浏览器展示一份去重列表并随 Agent 快照更新", { timeout: 30_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN" }, async context => {
  const id = "virtual:cached-agent-models";
  const fixture = `
    import "/src/style.css";
    import "/src/settings.css";
    import { createElement as h, useState } from "react";
    import { createRoot } from "react-dom/client";
    import { CachedAgentModels } from "/src/settings-pages.tsx";
    import { ApplicationBoundary } from "/src/application-boundary.tsx";
    import { appearancePreferences } from "/src/appearance.ts";
    appearancePreferences();
    function App() {
      const [models, setModels] = useState(); window.setModels = setModels;
      return h("div", { className: "desktop-settings-shell" }, h(CachedAgentModels, { agent: { backend: "acp:antigravity", cached_models: models }, t: (key, values) => key.replace("{count}", String(values?.count)) }));
    }
    createRoot(document.getElementById("root")).render(h(ApplicationBoundary, null, h(App)));`;
  const server = await createTestViteServer(context, {
    root: new URL("..", import.meta.url).pathname, configFile: false, logLevel: "error", appType: "custom",
    server: { host: "127.0.0.1", port: 0, watch: null, hmr: false }, esbuild: { jsx: "automatic" },
    plugins: [{ name: id, resolveId(source) { if (source === id) return "\0" + id; }, load(source) { if (source === "\0" + id) return fixture; },
      configureServer(server) { server.middlewares.use((request, response, next) => { if (request.url !== "/models") return next(); response.setHeader("Content-Type", "text/html"); response.end('<div id="root"></div><script type="module" src="/@id/' + id + '"></script>'); }); } }],
  });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true }); context.after(() => browser.close());
  const page = await browser.newPage({ locale: "en-US", viewport: { width: 360, height: 800 } });
  const errors = [], requests = []; page.on("pageerror", error => errors.push(error.message));
  await page.route("**/api/**", route => { requests.push(route.request().url()); return route.abort(); });
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/models`);
  await page.getByText("0 cached models", { exact: true }).click();
  const empty = page.getByText("No cached models available.", { exact: true });
  await empty.waitFor();
  const emptyStyle = await empty.evaluate(element => {
    const style = getComputedStyle(element), summary = element.previousElementSibling;
    return { font: style.fontSize, color: style.color, muted: getComputedStyle(summary).color,
      gap: element.getBoundingClientRect().top - summary.getBoundingClientRect().bottom,
      bottom: style.marginBottom };
  });
  assert.equal(emptyStyle.font, "13px", "正常字阶空态使用共享 secondary 角色");
  assert.equal(emptyStyle.color, emptyStyle.muted);
  assert.ok(emptyStyle.gap >= 8 && emptyStyle.gap <= 12, "空态间距与模型行一致，不继承段落默认边距");
  assert.equal(emptyStyle.bottom, "0px");
  await page.evaluate(() => window.setModels([{ value: "", name: "Invalid empty ID" }]));
  await empty.waitFor();
  assert.equal(await page.locator(".settings-cached-model-row").count(), 0);
  await page.evaluate(() => window.setModels([
    { value: "wire-a", name: "Alpha", group: "Provider" },
    { value: "wire-a", name: "Duplicate Alpha" },
    { value: "wire-b", name: "Beta" },
    { value: "", name: "Invalid empty ID" },
  ]));
  await page.getByText("2 cached models", { exact: true }).waitFor();
  const rows = page.locator(".settings-cached-model-row"); assert.equal(await rows.count(), 2);
  assert.equal(await page.locator(".settings-models").count(), 1);
  assert.match(await rows.nth(0).innerText(), /Alpha.*Provider/s);
  assert.equal(await rows.nth(1).innerText(), "Beta");
  assert.equal(await page.getByText("Duplicate Alpha", { exact: true }).count(), 0);
  assert.equal(await page.getByRole("button").count(), 0);
  assert.equal(await page.getByText("No cached models available.", { exact: true }).count(), 0);
  await page.evaluate(() => window.setModels([{ value: "wire-c", name: "Gamma" }]));
  await page.getByText("Gamma", { exact: true }).waitFor(); assert.equal(await page.getByText("Alpha", { exact: true }).count(), 0);
  assert.deepEqual(requests, []); assert.deepEqual(errors, []);
});
