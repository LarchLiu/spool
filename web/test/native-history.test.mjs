import assert from "node:assert/strict";
import test from "node:test";
import { createElement as h } from "react";
import { renderToStaticMarkup as render } from "react-dom/server";
import { fileURLToPath } from "node:url";
import { nativeHistoryMetadata, nativeHistoryStatusKey } from "../src/native-history.ts";
import { reconcile, reconcileMetadata } from "../src/chat-state.ts";
import { mergeNavigationChats } from "../src/workspace-stream.ts";
import { libraryMCPAvailable, libraryMCPTransportCatalog, libraryMCPItems, optionalLibraryMCPIDs } from "../src/chat-library.ts";
import { createTestViteServer } from "./vite-fixture.mjs";

const t = key => key;
const source = { source_id: "opaque", version: "v1", status: "partial", skipped_steps: 2 };
const chat = { id: "native", project_id: "project", backend: "acp:antigravity", title: "History", local_session: true,
  native_history: source, updated_at: 1, status: "ready", transcript: { parts: [] }, turns: [] };

test("原生来源在 metadata、SSE快照和导航中缺字段保留，null清除，旧版本不覆盖", () => {
  assert.deepEqual(nativeHistoryMetadata({}), {});
  assert.deepEqual(nativeHistoryMetadata({ native_history: null }), { native_history: null });
  const legacy = { id: chat.id, updated_at: 2 };
  assert.equal(reconcileMetadata(chat, legacy).native_history, source);
  assert.equal(reconcileMetadata(chat, { ...legacy, native_history: null }).native_history, null);
  const snapshot = { ...chat, updated_at: 2 }; delete snapshot.native_history;
  assert.equal(reconcile(chat, snapshot).native_history, source);
  assert.equal(mergeNavigationChats([chat], [snapshot])[0].native_history, source);
  assert.equal(mergeNavigationChats([chat], [{ ...snapshot, native_history: null }])[0].native_history, null);
  assert.equal(reconcileMetadata(chat, { ...legacy, updated_at: 0, native_history: null }), chat);
  assert.equal(nativeHistoryStatusKey({ ...source, status: "complete" }), "");
  assert.equal(nativeHistoryStatusKey({ ...source, status: "pending" }), "Native history is waiting to sync");
});

test("第三方HTTP MCP使用专属能力，空状态回退目录，已准备后以会话为准", () => {
  const agent = { capabilities: { library_mcp: true } };
  assert.equal(libraryMCPAvailable(chat.backend, { capabilities: { mcp: true } }), false);
  for (const partial of [{}, { capabilities: null }]) {
    assert.equal(libraryMCPAvailable(chat.backend, partial), false);
    assert.equal(libraryMCPAvailable(chat.backend, partial, agent), true);
  }
  for (const capabilities of [undefined, null, {}, { mcp: true }, { library_mcp: false }])
    assert.equal(libraryMCPAvailable(chat.backend, { status: "ready", capabilities }, agent), false);
  assert.equal(libraryMCPAvailable(chat.backend, { status: "ready", capabilities: { library_mcp: true } }, { capabilities: { library_mcp: false } }), true);
  assert.equal(libraryMCPAvailable(chat.backend, { capabilities: { library_mcp: true } }), true);
  assert.equal(libraryMCPAvailable(chat.backend, { status: "not_prepared", capabilities: { library_mcp: false } }, agent), true);
  assert.deepEqual(optionalLibraryMCPIDs({ ids: ["http"] }, chat.backend), {});
  assert.deepEqual(optionalLibraryMCPIDs({ ids: [] }, chat.backend, true), { library_mcp_ids: [] });
  assert.deepEqual(optionalLibraryMCPIDs(null, chat.backend, true), {});
  const catalog = { version: 1, mcps: ["http", "stdio", "sse", ""].map((transport, index) => ({
    id: String(index), kind: "mcp", name: transport, enabled: true, transport,
  })), default_mcp_ids: ["1"], selected_mcp_ids: ["1"] };
  const filtered = libraryMCPTransportCatalog(catalog, chat.backend, "This MCP transport is not supported by this agent", { library_mcp: true });
  assert.deepEqual(filtered.mcps.map(item => item.enabled), [true, false, false, false]);
  assert.deepEqual(filtered.default_mcp_ids, ["1"]);
  assert.equal(libraryMCPItems(filtered, ["missing"]).find(item => item.id === "missing").enabled, false);
  assert.equal(catalog.mcps[1].enabled, true);
  assert.deepEqual(libraryMCPTransportCatalog(catalog, "codex", "reason").mcps.map(item => item.enabled), [true, true, false, false]);
});

async function notice(context) {
  const previous = Object.getOwnPropertyDescriptor(globalThis, "navigator");
  Object.defineProperty(globalThis, "navigator", { configurable: true, value: { languages: ["en"] } });
  context.after(() => { if (previous) Object.defineProperty(globalThis, "navigator", previous); else delete globalThis.navigator; });
  return (await import("../src/native-history-notice.tsx")).NativeHistoryNotice;
}

test("来源提示显示部分和不可用异常，正常和待同步隐藏", async context => {
  const NativeHistoryNotice = await notice(context);
  const html = render(h(NativeHistoryNotice, { chat, t }));
  assert.match(html, /Some history steps could not be read/);
  assert.doesNotMatch(html, /Native history · Read only|Connect to Spool|Connection management|<button/);
  assert.doesNotMatch(html, /Search history|Imported native history|Importing/);
  for (const status of ["pending", "complete"])
    assert.equal(render(h(NativeHistoryNotice, { chat: { ...chat, native_history: { ...source, status } }, t })), "");
  const unavailable = render(h(NativeHistoryNotice, { chat: { ...chat, native_history: { ...source, status: "unavailable" } }, t }));
  assert.match(unavailable, /Native history is unavailable/);
  assert.doesNotMatch(unavailable, /button|Connect to Spool/);
  const bound = render(h(NativeHistoryNotice, { chat: { ...chat, local_session: false, native_history: source }, t }));
  assert.match(bound, /Some history steps could not be read/); assert.doesNotMatch(bound, /Imported|<button/);
  assert.equal(render(h(NativeHistoryNotice, { chat: { ...chat, native_history: null }, t })), "");
});

test("窄屏仅异常历史提示，无常驻来源标签或Connect，不搜索或准备Agent", {
  timeout: 30_000, skip: !process.env.CHROME_BIN && "需要 CHROME_BIN",
}, async context => {
  const id = "virtual:native-history";
  const fixture = `import '/src/style.css'; import {createElement as h,useState} from 'react'; import {createRoot} from 'react-dom/client';
    import {NativeHistoryNotice} from '/src/native-history-notice.tsx';
    import {useAgentLibrary} from '/src/use-agent-library.ts'; import {libraryMCPTransportCatalog} from '/src/chat-library.ts';
    function App(){const [chat,setChat]=useState(${JSON.stringify(chat)}),[enabled,enable]=useState(false);
      window.setHistoryStatus=status=>setChat({...chat,native_history:{...chat.native_history,status}});
      const library=useAgentLibrary('account','project','','acp:antigravity',enabled), catalog=libraryMCPTransportCatalog(library.catalog?.library,'acp:antigravity','Unsupported transport',{library_mcp:true});
      return h('div',{}, h('button',{onClick:()=>enable(true)},'Enable Library'),
      h('output',{'data-testid':'library'},JSON.stringify(catalog?.mcps.map(item=>({id:item.id,enabled:item.enabled})))),
      h(NativeHistoryNotice,{chat,t:key=>key}),
      h('output',{'data-testid':'selected'},chat.id));} createRoot(document.getElementById('root')).render(h(App));`;
  const server = await createTestViteServer(context, {
    root: fileURLToPath(new URL("..", import.meta.url)), configFile: false, logLevel: "error", appType: "custom",
    server: { host: "127.0.0.1", port: 0, watch: null, hmr: false }, esbuild: { jsx: "automatic" },
    plugins: [{ name: "native-history", resolveId(source) { if (source === id) return "\0" + id; }, load(source) { if (source === "\0" + id) return fixture; },
      configureServer(server) { server.middlewares.use((request, response, next) => {
        if (request.url !== "/history-fixture") return next();
        response.setHeader("Content-Type", "text/html"); response.end('<div id="root"></div><script type="module" src="/@id/' + id + '"></script>');
      }); } }],
  });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true }); context.after(() => browser.close());
  const page = await browser.newPage({ locale: "en-US", viewport: { width: 360, height: 850 } });
  const requests = [];
  await page.route("**/api/**", async route => {
    const request = route.request(), url = new URL(request.url());
    requests.push({ path: url.pathname, query: url.searchParams.toString(), body: request.postData(), csrf: request.headers()["x-csrf-token"] });
    if (url.pathname === "/api/permissions") return route.fulfill({ contentType: "application/json", body: JSON.stringify({ backend: "acp:antigravity", modes: [], default: "", library: {
      version: 1, mcps: [{ id: "http", kind: "mcp", enabled: true, transport: "http" }, { id: "stdio", kind: "mcp", enabled: true, transport: "stdio" }], default_mcp_ids: [], selected_mcp_ids: [],
    } }) });
    return route.fulfill({ status: 501, contentType: "application/json", body: JSON.stringify({ error: "Unsupported" }) });
  });
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/history-fixture`);
  await page.getByText(/Some history steps could not be read/).waitFor();
  assert.equal(await page.getByRole("button", { name: "Connect to Spool", exact: true }).count(), 0);
  assert.equal(await page.getByRole("button", { name: "Search history", exact: true }).count(), 0);
  assert.deepEqual(requests, []);
  for (const status of ["complete", "pending"]) {
    await page.evaluate(status => window.setHistoryStatus(status), status);
    await page.locator('.native-history-notice').waitFor({ state: "detached" });
  }
  await page.evaluate(() => window.setHistoryStatus("unavailable"));
  await page.getByText("Native history is unavailable", { exact: true }).waitFor();
  assert.equal(await page.getByRole("button", { name: "Connect to Spool", exact: true }).count(), 0);
  assert.deepEqual(requests, []);
  await page.getByRole("button", { name: "Enable Library", exact: true }).click();
  await page.getByTestId("library").filter({ hasText: "stdio" }).waitFor();
  assert.deepEqual(JSON.parse(await page.getByTestId("library").textContent()), [{ id: "http", enabled: true }, { id: "stdio", enabled: false }]);
  const directory = requests.find(request => request.path === "/api/permissions");
  assert.equal(new URLSearchParams(directory.query).get("backend"), "acp:antigravity");
  assert.equal(new URLSearchParams(directory.query).get("project_id"), "project");
  assert.equal(requests.some(request => /\/search|\/agent|\/messages/.test(request.path)), false);
  assert.ok(await page.locator(".native-history-notice").evaluate(element => element.scrollWidth) <= 360);
});
