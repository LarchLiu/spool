import assert from "node:assert/strict";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { createTestViteServer } from "./vite-fixture.mjs";
import {
  eligibleMeetingNotesAgents,
  meetingConfigCatalog,
  meetingConfigMatches,
  meetingConfigRequest,
  localMeetingForProject,
  matchingSegments,
  meetingChunkAt,
  meetingIndicatorState,
  meetingSelection,
  meetingTime,
  meetingTimeline,
  nextMeetingChunk,
} from "../.test-build/meetings-model.js";

const meetingAgent = (backend, overrides = {}) => ({
  backend, enabled: true, installed: true,
  catalog: { models: [], defaultModel: "", defaultEffort: "" },
  ...overrides,
});
const dsh = meetingAgent("deepseek-harness", {
  workflows: { notes: true, sections: true, dialogue: true, configuration: "default" },
});

test("meeting workflow discovery retains legacy agents and offers only verified DSH defaults", () => {
  const codex = meetingAgent("codex", { catalog: { models: [{ model: "codex-model", displayName: "Codex model" }] } });
  const claude = meetingAgent("claude");
  for (const workflow of ["notes", "dialogue"]) {
    assert.deepEqual(eligibleMeetingNotesAgents([dsh, claude, codex], workflow), [codex, claude, dsh]);
    assert.deepEqual(eligibleMeetingNotesAgents([codex, claude], workflow), [codex, claude]);
    assert.deepEqual(eligibleMeetingNotesAgents(null, workflow), []);
    assert.deepEqual(eligibleMeetingNotesAgents([
      meetingAgent("codex", { catalog: { models: [{ model: "", displayName: "Invalid" }] } }),
      meetingAgent("claude", { installed: false }),
    ], workflow), []);
  }
});

test("DSH notes require sections while dialogue has an independent workflow gate", () => {
  const dialogueOnly = { ...dsh, workflows: { ...dsh.workflows, notes: false, sections: false } };
  assert.deepEqual(eligibleMeetingNotesAgents([dialogueOnly], "notes"), []);
  assert.deepEqual(eligibleMeetingNotesAgents([dialogueOnly], "dialogue"), [dialogueOnly]);
  const notesOnly = { ...dsh, workflows: { ...dsh.workflows, dialogue: false } };
  assert.deepEqual(eligibleMeetingNotesAgents([notesOnly], "notes"), [notesOnly]);
  assert.deepEqual(eligibleMeetingNotesAgents([notesOnly], "dialogue"), []);
  assert.deepEqual(eligibleMeetingNotesAgents([{ ...dsh, workflows: { ...dsh.workflows, sections: false } }], "notes"), []);
});

test("DSH discovery never substitutes delegation readiness or an invented model catalog for a meeting preflight", () => {
  for (const invalid of [
    { workflows: undefined },
    { workflows: { ...dsh.workflows, configuration: "dynamic" } },
    { workflows: { ...dsh.workflows, notes: "true", dialogue: "true" } },
    { catalog: {} },
    { catalog: { models: null } },
    { catalog: { models: [{ model: "invented", displayName: "Invented" }] } },
    { enabled: false },
    { installed: false },
  ]) {
    for (const workflow of ["notes", "dialogue"])
      assert.deepEqual(eligibleMeetingNotesAgents([{ ...dsh, ...invalid }], workflow), []);
  }
});

test("verified meeting DSH Default uses the shared picker and existing notes/dialogue request fields", {
  timeout: 60_000, skip: !process.env.CHROME_BIN && "requires CHROME_BIN",
}, async context => {
  const id = "virtual:meeting-dsh-default";
  const fixture = `
    import "/src/style.css";
    import "/src/meetings.css";
    import { createElement as h, useEffect, useState } from "react";
    import { createRoot } from "react-dom/client";
    import { AgentModelMenu } from "/src/agent-model-menu.tsx";
    import { eligibleMeetingNotesAgents } from "/src/meetings-model.ts";
    import { meetingsAPI } from "/src/meetings-api.ts";
    const api = meetingsAPI("project", "account");
    function App() {
      const [workflow, setWorkflow] = useState("notes"), [agents, setAgents] = useState([]), [selection, setSelection] = useState();
      const [error, setError] = useState("");
      useEffect(() => {
        const controller = new AbortController();
        setSelection(undefined); setAgents([]);
        api.notesAgents("meeting", controller.signal).then(result => setAgents(eligibleMeetingNotesAgents(result.agents, workflow))).catch(e => setError(e.message));
        return () => controller.abort();
      }, [workflow]);
      const send = async () => {
        try {
          const signal = new AbortController().signal;
          if (workflow === "notes") await api.notes("meeting", selection, signal);
          else await api.generateDialogue("meeting", 2, [], selection, signal);
        } catch (e) { setError(e.message); }
      };
      return h("div", {style:{padding:"16px",width:"360px"}},
        h("button", {onClick:() => setWorkflow("dialogue")}, "Dialogue"),
        h("div", {className:"meeting-notes-agents"}, h(AgentModelMenu, {inline:true,agents,selection,t:key => key,onChange:setSelection})),
        h("output", {id:"selection"}, JSON.stringify(selection)),
        h("output", {id:"error"}, error),
        h("button", {disabled:!selection,onClick:send}, "Generate"));
    }
    createRoot(document.getElementById("root")).render(h(App));`;
  const server = await createTestViteServer(context, {
    root: fileURLToPath(new URL("..", import.meta.url)), configFile: false, logLevel: "error", appType: "custom",
    server: { host: "127.0.0.1", port: 0, watch: null, hmr: false }, esbuild: { jsx: "automatic" },
    plugins: [{ name: id, resolveId(source) { if (source === id) return "\0" + id; }, load(source) { if (source === "\0" + id) return fixture; },
      configureServer(server) { server.middlewares.use((request, response, next) => {
        if (request.url !== "/meeting-picker") return next();
        response.setHeader("Content-Type", "text/html");
        response.end('<div id="root"></div><script type="module" src="/@id/' + id + '"></script>');
      }); } }],
  });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
  context.after(() => browser.close());
  const page = await browser.newPage({ locale: "en-US", viewport: { width: 420, height: 800 } });
  page.setDefaultTimeout(5_000);
  const writes = [], errors = [];
  page.on("pageerror", error => errors.push(error.message));
  await page.route("**/api/**", async route => {
    const request = route.request(), url = new URL(request.url());
    let result;
    if (url.pathname === "/api/me") result = { user: { id: "account" }, csrf: "fixture" };
    else {
      assert.equal(url.searchParams.get("account"), "account");
      if (url.pathname.endsWith("/notes/agents")) result = { agents: [meetingAgent("codex"), dsh] };
      else {
        assert.equal(request.method(), "POST");
        writes.push({ path: url.pathname, body: request.postDataJSON() });
        result = { notes_chat_id: "notes-chat", status: "pending" };
      }
    }
    await route.fulfill({ contentType: "application/json", body: JSON.stringify(result) });
  });
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/meeting-picker`);
  for (const workflow of ["notes", "dialogue"]) {
    if (workflow === "dialogue") await page.getByRole("button", { name: "Dialogue", exact: true }).click();
    await page.getByRole("tab", { name: "DeepSeek Harness", exact: true }).click();
    assert.equal(await page.getByRole("button", { name: "Generate", exact: true }).isEnabled(), false);
    const defaultOption = page.getByRole("button", { name: "Default", exact: true });
    assert.equal(await defaultOption.getAttribute("aria-pressed"), "false");
    assert.equal(await page.getByRole("slider").count(), 0);
    await defaultOption.click();
    assert.deepEqual(JSON.parse(await page.locator("#selection").textContent()), { backend: "deepseek-harness", model: "", effort: "" });
    const written = page.waitForResponse(response => response.request().method() === "POST" && response.url().includes(`/meetings/meeting/${workflow}`));
    await page.getByRole("button", { name: "Generate", exact: true }).click();
    await written;
  }
  assert.deepEqual(writes, [
    { path: "/api/project-plugins/project/meetings/meeting/notes", body: { backend: "deepseek-harness", model: "", reasoning_effort: "" } },
    { path: "/api/project-plugins/project/meetings/meeting/dialogue", body: { speaker_count: 2, backend: "deepseek-harness", model: "", reasoning_effort: "" } },
  ]);
  assert.equal(await page.locator("#error").textContent(), "");
  assert.deepEqual(errors, []);
});

test("dynamic meeting candidates survive unready Default, but submission requires matching source and complete dependencies", () => {
  const model = '["other-provider","route"]';
  const catalog = { source: "candidate", scope: "stable-project-cwd", workflow: "notes", ready: false,
    dependencies: {}, config_options: [{ id: "model", name: "Model", category: "model", type: "select", current_value: null,
      options: [{ value: model, name: "Other authorized route" }] }] };
  const agent = { ...dsh, workflows: { ...dsh.workflows, notes: false, sections: false },
    dynamic_workflows: { notes: true, sections: true, dialogue: true, configuration: "dynamic" }, config_catalog: catalog };
  const offered = eligibleMeetingNotesAgents([agent], "notes");
  assert.equal(offered.length, 1);
  assert.equal(offered[0].capabilities.config_catalog, true);
  assert.equal(meetingConfigCatalog(catalog, "dialogue"), false);
  assert.equal(meetingConfigMatches(catalog, "notes", {model}), false);
  const selected = { ...catalog, dependencies: {model}, ready: true };
  assert.equal(meetingConfigMatches(selected, "notes", {model}, catalog.scope), true);
  assert.equal(meetingConfigMatches(selected, "notes", {model}, "different-cwd"), false);
  assert.equal(meetingConfigMatches(selected, "notes", {model, effort:"invalid"}), false);
  assert.equal(meetingConfigMatches({...selected, source:"unavailable", config_options:[]}, "notes", {model}), false);
  assert.equal(meetingConfigCatalog({...selected, config_options:[{...catalog.config_options[0], category:"permission"}]}, "notes"), false);
  assert.deepEqual(meetingConfigRequest({backend:"deepseek-harness", config_options:{}}), {});
  assert.deepEqual(meetingConfigRequest({backend:"codex", config_options:{model}}), {});
  assert.deepEqual(meetingConfigRequest({backend:"deepseek-harness", config_options:{model}}), {config_options:{model}});
});

const local = {
  project: "local-project",
  id: "local-meeting",
  status: "recording",
};

test("only matching recordings that are active or paused create an indicator", () => {
  assert.equal(meetingIndicatorState(local, "other-project"), undefined);
  assert.equal(meetingIndicatorState(undefined, local.project), undefined);
  assert.deepEqual(meetingIndicatorState(local, local.project), local);
  assert.equal(
    meetingIndicatorState({ ...local, status: "paused" }, local.project)
      ?.status,
    "paused",
  );
  for (const status of ["starting", "stopping"]) {
    assert.equal(
      meetingIndicatorState({ ...local, status }, local.project),
      undefined,
    );
  }
});

test("archive selection resumes the active meeting, but a deep link remains selected", () => {
  const meetings = [{ id: "archived-meeting", status: "recording" }];
  assert.equal(meetingSelection(null, local, meetings), local.id);
  const waitingForServer = { ...local, id: undefined };
  assert.equal(meetingSelection(null, waitingForServer, meetings), "");
  assert.equal(
    meetingSelection(meetings[0].id, waitingForServer, meetings),
    meetings[0].id,
  );
  assert.equal(
    meetingSelection(meetings[0].id, local, meetings),
    meetings[0].id,
  );
  assert.equal(
    meetingSelection(
      null,
      localMeetingForProject(local, "other-project"),
      meetings,
    ),
    meetings[0].id,
  );
  assert.equal(meetingSelection(null, undefined, []), "");
});

test("timeline seeks by audio offset and skips only missing intervals while playing", () => {
  const chunks = [
    { seq: 3, offset_ms: 9000, duration_ms: 3000 },
    { seq: 1, offset_ms: 0, duration_ms: 4000 },
  ];
  const timeline = meetingTimeline({
    duration_ms: 15000,
    uploaded_ms: 7000,
    chunks,
  });
  assert.deepEqual(
    timeline.chunks.map((chunk) => chunk.seq),
    [1, 3],
  );
  assert.equal(timeline.duration, 15000);
  assert.equal(timeline.hasGap, true);
  assert.equal(timeline.trailingGap, true);
  assert.equal(meetingChunkAt(timeline.chunks, 3999)?.seq, 1);
  assert.equal(meetingChunkAt(timeline.chunks, 4000), undefined);
  assert.equal(nextMeetingChunk(timeline.chunks, 4000)?.seq, 3);
  assert.equal(nextMeetingChunk(timeline.chunks, 12000), undefined);
  assert.equal(
    meetingTimeline({ duration_ms: 0, uploaded_ms: 0, chunks: [] }).hasGap,
    false,
  );
  assert.equal(meetingTime(3701000), "1:01:41");
});

test("transcript search combines locale-aware text with stable speaker identifiers", () => {
  const segments = [
    { id: "s1", text: "Résumé", speaker: "speaker-a" },
    { id: "s2", text: "Résumé", speaker: "speaker-b" },
    { id: "s3", text: "Something else" },
  ];
  assert.deepEqual(matchingSegments(segments, " RÉSUMÉ ", "speaker-b", "en"), [
    segments[1],
  ]);
  assert.deepEqual(matchingSegments(segments, "", "", "en"), segments);
  assert.deepEqual(matchingSegments(segments, "missing", "", "en"), []);
});
