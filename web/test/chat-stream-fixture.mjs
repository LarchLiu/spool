import { fileURLToPath } from "node:url";
import { createTestViteServer, mockDesktopNavigation } from "./vite-fixture.mjs";

// Browser 与原生 WebView 加载同一真实聊天页，仅替换网络和合成事件。
export function streamChat() {
  const parts = [], turns = [];
  for (let index = 0; index < 12; index++) {
    const start = parts.length;
    parts.push({ id: `input-${index}`, role: "user", kind: "text", text: `Question ${index}` });
    parts.push({ id: `answer-${index}`, role: "assistant", kind: "text", phase: "final_answer", text: `Stable answer ${index}\n\n${"Unchanged history. ".repeat(12)}` });
    turns.push({ id: `turn-${index}`, backend: "acp:antigravity", status: "completed", started_at: index + 1, finished_at: index + 2, part_start: start, input_end: start + 1, part_end: parts.length });
  }
  const start = parts.length;
  parts.push({ id: "live-input", role: "user", kind: "text", text: "Streaming question" });
  parts.push({ id: "step-24", role: "assistant", kind: "text", phase: "commentary", text: "Streaming response" });
  turns.push({ id: "live-turn", native_turn_id: "native-turn", backend: "acp:antigravity", status: "running", started_at: Date.now(), part_start: start, input_end: start + 1, part_end: parts.length });
  return { id: "stream-chat", project_id: "project", user_id: "owner", backend: "acp:antigravity", title: "Streaming fixture", status: "running", updated_at: 1, can_control: true, can_edit: true, can_delete: true,
    agent_state: { status: "running", connected: true, capabilities: {} }, transcript: { source: "acp-spool", parts }, turns };
}

export function installStreamProbe(initial, resumed) {
  window.streamCurrent = initial;
  window.streamSources = [];
  window.EventSource = class {
    constructor(url) {
      this.url = url;
      this.listeners = {};
      window.streamSources.push(this);
      if (url.includes("/chats/")) queueMicrotask(() => this.emit("snapshot", window.streamCurrent));
    }
    addEventListener(name, handler) { (this.listeners[name] ||= []).push(handler); }
    emit(name, value) { for (const handler of this.listeners[name] || []) handler({ data: JSON.stringify(value) }); }
    close() { this.closed = true; }
  };
  const delay = ms => new Promise(resolve => setTimeout(resolve, ms));
  const frame = () => new Promise(resolve => requestAnimationFrame(resolve));
  const waitForChat = async () => {
    for (let attempt = 0; attempt < 300; attempt++) {
      if (document.querySelector('.turn')) return;
      await delay(50);
    }
    throw new Error("Streaming fixture did not render");
  };
  const emit = async (kind, next) => {
    window.streamCurrent = next;
    const source = window.streamSources.findLast(source => source.url.includes("/chats/") && !source.closed);
    if (!source) throw new Error("No active chat stream");
    source.emit(kind, kind === "turn" ? { ...next, turn: next.turns.at(-1) } : next);
    await frame();
    await frame();
  };
  window.spoolStreamProbe = {
    waitForChat, emit,
    async run({ scenario = "history" } = {}) {
      await waitForChat();
      await delay(250); // 不将初始回合的预期入场计为重复动画。
      const old = [...document.querySelectorAll(".turn")];
      const animations = [], removed = new Set(), samples = [], lifecycle = [];
      const onAnimation = event => { if (old.includes(event.target) || scenario === "history" && event.target.dataset?.turnId === "live-turn" && old.some(node => node.dataset.turnId?.startsWith("pending-"))) animations.push({ id: event.target.dataset.turnId, name: event.animationName }); };
      const onHide = () => lifecycle.push("pagehide");
      document.addEventListener("animationstart", onAnimation);
      window.addEventListener("pagehide", onHide);
      const observer = new MutationObserver(() => old.forEach(node => { if (!node.isConnected) removed.add(node.dataset.turnId); }));
      observer.observe(document.getElementById("root"), { childList: true, subtree: true });
      let sampling = true;
      const sample = () => {
        if (!sampling) return;
        const history = document.querySelector(".history");
        const continued = scenario === "history" && old.some(node => node.dataset.turnId?.startsWith("pending-")) ? document.querySelector('[data-turn-id="live-turn"]') : null;
        const tracked = continued ? [...new Set([...old, continued])] : old;
        samples.push({ scroll: history?.scrollTop, turns: tracked.map(node => ({ id: node.dataset.turnId, connected: node.isConnected, opacity: Number(getComputedStyle(node).opacity), y: node.getBoundingClientRect().y })) });
        requestAnimationFrame(sample);
      };
      requestAnimationFrame(sample);
      try {
        let current = structuredClone(window.streamCurrent);
        if (scenario === "history") {
          const input = document.getElementById("chat-message");
          if (!input || !input.form) throw new Error("History composer is unavailable");
          Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value").set.call(input, "Streaming question");
          input.dispatchEvent(new Event("input", { bubbles: true }));
          await frame();
          input.form.requestSubmit();
          for (let attempt = 0; attempt < 100; attempt++) {
            const pending = document.querySelector('[data-turn-id^="pending-"]');
            if (pending) { await delay(220); old.push(pending); break; }
            await delay(10);
          }
          for (let attempt = 0; attempt < 100; attempt++) {
            if (document.querySelector('[data-turn-id="live-turn"]')) break;
            await delay(20);
          }
          current = structuredClone(resumed);
          for (let index = 0; index < 4; index++) {
            current = structuredClone(current);
            current.updated_at++;
            current.transcript.parts.at(-1).text += ` token-${index}`;
            await emit("turn", current);
            await delay(80);
          }
          // 同一会话由原生权威快照接管，正文不变，不让旧回合再次入场。
          current = structuredClone(current);
          current.updated_at++;
          current.status = "ready";
          current.turns.at(-1).status = "completed";
          current.transcript.parts.at(-1).phase = "final_answer";
          current.transcript.source = "antigravity-native";
          current.transcript.source_id = "native-generation-2";
          await emit("snapshot", current);
        } else if (scenario === "ordinary") {
          for (let index = 0; index < 16; index++) {
            current = structuredClone(current);
            current.updated_at++;
            current.transcript.parts.at(-1).text += ` token-${index}`;
            await emit(index % 2 ? "turn" : "snapshot", current);
            await delay(30);
          }
        } else if (scenario === "tools") {
          for (let index = 0; index < 3; index++) {
            current = structuredClone(current);
            current.updated_at++;
            current.transcript.parts.push({ id: `read-${index}`, role: "assistant", kind: "tool_use", name: "Read", text: JSON.stringify({ file_path: `file-${index}.txt` }) });
            current.turns.at(-1).part_end++;
            await emit("turn", current);
            await delay(100);
          }
        } else if (scenario === "final") {
          current.updated_at++;
          current.transcript.parts.at(-1).phase = "final_answer";
          await emit("turn", current);
          await delay(200);
          current = structuredClone(current);
          current.updated_at++;
          current.status = "ready";
          current.turns.at(-1).status = "completed";
          await emit("snapshot", current);
        } else if (scenario === "scroll") {
          const history = document.querySelector(".history");
          history.scrollTop = Math.max(0, history.scrollHeight - history.clientHeight - 600);
          await delay(100);
          const before = history.scrollTop;
          current.updated_at++;
          current.transcript.parts.at(-1).text += "\n\n" + "Long streaming update. ".repeat(100);
          await emit("turn", current);
          await delay(100);
          return { scenario, before, after: history.scrollTop, animations, removed: [...removed], lifecycle };
        } else throw new Error(`Unknown scenario: ${scenario}`);
        await delay(250);
        return { scenario, animations, removed: [...removed], lifecycle, frames: samples.length,
          transparent: samples.filter(sample => sample.turns.some(turn => turn.connected && turn.opacity < 0.99)).length,
          oldTurns: old.length, currentTurns: document.querySelectorAll(".turn").length, text: document.querySelector('[data-turn-id="live-turn"]')?.textContent };
      } finally {
        sampling = false;
        observer.disconnect();
        document.removeEventListener("animationstart", onAnimation);
        window.removeEventListener("pagehide", onHide);
      }
    },
  };
}

export async function createStreamFixture(context, { history = false } = {}) {
  const resumed = streamChat();
  resumed.updated_at = 2;
  resumed.transcript.source_id = "live-batch";
  const initial = history ? { ...resumed, status: "ready", updated_at: 1,
    agent_state: { ...resumed.agent_state, status: "ready" },
    native_history: { source_id: "native-session", status: "complete", version: "generation-1" },
    turns: resumed.turns.slice(0, -1), transcript: { source: "antigravity-native", source_id: "native-generation-1", parts: resumed.transcript.parts.slice(0, -2) } } : streamChat();
  if (history) resumed.native_history = { ...initial.native_history, status: "pending" };
  const init = `(${installStreamProbe.toString()})(${JSON.stringify(initial)}, ${JSON.stringify(resumed)});`;
  const api = {
    name: "spool-stream-fixture",
    transformIndexHtml: { order: "pre", handler() { return [{ tag: "script", children: init, injectTo: "head-prepend" }]; } },
    configureServer(server) {
      server.middlewares.use((request, response, next) => {
        const path = new URL(request.url, "http://127.0.0.1").pathname;
        if (!path.startsWith("/api/")) return next();
        let result = {};
        if (path === "/api/version") result = { version: "fixture" };
        else if (path === "/api/me") result = { user: { id: "owner", nickname: "Fixture" }, csrf: "fixture" };
        else if (path === "/api/navigation") result = { projects: [{ id: "project", name: "Fixture", archived: false }], chats: [initial], sidebar: {} };
        else if (path === "/api/agents") result = [{ backend: initial.backend, enabled: true, installed: true, capabilities: {}, catalog: { models: [] } }];
        else if (path === "/api/profiles") result = { revision: 1, people: [] };
        else if (path === "/api/chats/stream-chat") result = initial;
        else if (path.endsWith("/workspace")) result = { path: "/fixture", branch: "main", kind: "main", available: true, workspaces: [] };
        else if (path.endsWith("/files")) result = { path: ".", entries: [] };
        else if (/\/(?:online|people|federation|remote-agents|commands|kanban-items|history)$/.test(path)) result = [];
        response.setHeader("Content-Type", "application/json");
        if (path === "/api/chats/stream-chat/messages" && request.method === "POST") {
          // 让乐观回合先绘制，覆盖真正的历史续聊确认边界。
          request.resume();
          setTimeout(() => response.end(JSON.stringify(resumed)), 450);
          return;
        }
        response.end(JSON.stringify(result));
      });
    },
  };
  const server = await createTestViteServer(context, { root: fileURLToPath(new URL("..", import.meta.url)), configFile: false, logLevel: "error", appType: "spa",
    server: { host: "127.0.0.1", port: 0, watch: null, hmr: false }, esbuild: { jsx: "automatic" }, plugins: [api, mockDesktopNavigation()] });
  await server.listen();
  return { server, url: `http://127.0.0.1:${server.httpServer.address().port}/?chat=stream-chat` };
}
