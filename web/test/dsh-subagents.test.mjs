import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";

const t = (key, values = {}) => key.replace(/\{(\w+)\}/g, (_, name) => String(values[name] ?? `{${name}}`));
const child = { id: "native-child", parent_id: "native-root", root_id: "native-root", depth: 1, name: "Worker", label: "Review",
  mode: "continuable", running: true, active: true, can_interrupt: true, can_select_model: true,
  model: { provider: "deepseek", model: "reasoner", reasoning_effort: "high" } };
const models = [{ provider: "deepseek", provider_name: "DeepSeek", model: "reasoner", name: "Reasoner", efforts: ["low", "high"], default_effort: "high" }];

async function moduleWithAPI(context) {
  const navigator = Object.getOwnPropertyDescriptor(globalThis, "navigator"), fetch = globalThis.fetch;
  Object.defineProperty(globalThis, "navigator", { configurable: true, value: { languages: ["en"] } });
  context.after(() => { globalThis.fetch = fetch; if (navigator) Object.defineProperty(globalThis, "navigator", navigator); else delete globalThis.navigator; });
  return import("../src/dsh-subagents.tsx");
}

test("DSH child controls admit imported ordinary chats, independent of parent run state", async context => {
  const { canReadDSHSubagents, subagentTitle } = await moduleWithAPI(context);
  const chat = { id: "chat", backend: "deepseek-harness", origin_kind: "user", native_session_id: "native-root",
    native_history: { source_id: "6b8fe9d22fce7908a014d5ca73fa216e" }, status: "running" };
  assert.equal(canReadDSHSubagents(chat), true);
  assert.equal(canReadDSHSubagents({ ...chat, can_control: false, can_edit: false }), true, "read-only participants may view the server's read-only directory");
  for (const patch of [{ backend: "codex" }, { archived: true }, { local_session: true }, { automation_chat: true }, { project_plugin: "plugin" },
    { origin_kind: "local" }, { origin_kind: "agent_delegation" }, { native_history: null }, { native_history: { source_id: "" } },
    { native_session_id: undefined }, { native_session_id: "" }, { id: "" }])
    assert.equal(canReadDSHSubagents({ ...chat, ...patch }), false);
  assert.equal(subagentTitle(child), "Worker · Review");
  assert.equal(subagentTitle({ id: "child", name: " ", label: "  Review  " }), "Review");
  assert.equal(subagentTitle({ id: "child" }), "child");
});

test("rendered directory exposes accessible native child controls with read-only and pending guards", async context => {
  const { DSHSubagentsView } = await moduleWithAPI(context);
  const render = patch => renderToStaticMarkup(createElement(DSHSubagentsView, { t, tree: { root_session_id: "native-root", subagents: [child], models },
    open: true, pending: false, writable: true, error: "", notices: {}, onToggle() {}, onRefresh() {}, onInterrupt() {}, onSelect() {}, ...patch }));
  const html = render();
  assert.match(html, /aria-label="Subagents"/);
  assert.match(html, /aria-expanded="true"/);
  assert.match(html, /Worker · Review/);
  assert.match(html, /Running.*Active/);
  assert.match(html, /Parent.*native-root/);
  assert.match(html, /aria-label="Stop subagent: Worker · Review"/);
  assert.match(html, /aria-label="Select model: Worker · Review"/);
  assert.match(html, /aria-label="Reasoning effort: Worker · Review"/);
  assert.doesNotMatch(html, /value="high"/, "default effort is represented by Default, not an explicit wire value");
  for (const patch of [{ writable: false }, { pending: true }]) {
    const locked = render(patch);
    assert.match(locked.match(/<button[^>]*aria-label="Stop subagent:[^>]*>/)[0], /disabled/);
    assert.match(locked.match(/<button[^>]*aria-label="Select model:[^>]*>/)[0], /disabled/);
  }
  const external = render({ tree: { root_session_id: "native-root", subagents: [{ ...child, mode: "external", can_interrupt: false, can_select_model: false, diagnostic: "External child cannot be controlled" }], models } });
  assert.match(external, /External child cannot be controlled/);
  assert.doesNotMatch(external, /aria-label="(?:Stop subagent|Select model):/);
  assert.doesNotMatch(render({ open: false }), /aria-label="Stop subagent:/);
  assert.match(render({ tree: { root_session_id: "native-root", subagents: [] } }), /No subagents/);
  assert.match(render({ notices: { [child.id]: "Stop requested; not yet confirmed" } }), /role="status">Stop requested; not yet confirmed/);
});

test("diagnostic and unknown/external children show unavailable status without changing controls", async context => {
  const { DSHSubagentsView } = await moduleWithAPI(context);
  const render = item => renderToStaticMarkup(createElement(DSHSubagentsView, { t,
    tree: { root_session_id: "native-root", subagents: [item], models }, open: true, pending: false, writable: true,
    error: "", notices: {}, onToggle() {}, onRefresh() {}, onInterrupt() {}, onSelect() {} }));
  for (const patch of [{ diagnostic: "DELEGATED_CALLER: status could not be read" }, { mode: "unknown" }, { mode: "external" }]) {
    for (const running of [false, true]) {
      const html = render({ ...child, ...patch, running, active: running });
      assert.match(html, /Status unavailable/);
      assert.doesNotMatch(html, /\b(?:Idle|Running) · (?:Inactive|Active)\b/);
      if (patch.diagnostic) assert.match(html, /DELEGATED_CALLER: status could not be read/);
      assert.match(html, /aria-label="Stop subagent: Worker · Review"/);
      assert.match(html, /aria-label="Select model: Worker · Review"/);
    }
  }
  assert.match(render({ ...child, running: false, active: false, diagnostic: "" }), /Idle.*Inactive/);
  assert.doesNotMatch(render({ ...child, diagnostic: "" }), /Status unavailable/);
});

test("model selection sends only non-default effort and verifies the returned child identity", async context => {
  const { subagentModelBody, selectDSHSubagentModel } = await moduleWithAPI(context);
  for (const effort of ["", " ", "default", "high", " high "])
    assert.deepEqual(subagentModelBody(models[0], effort), { provider: "deepseek", model: "reasoner" });
  assert.deepEqual(subagentModelBody(models[0], " low "), { provider: "deepseek", model: "reasoner", reasoning_effort: "low" });
  const requests = [];
  globalThis.fetch = async (url, options) => { requests.push({ url, options }); return Response.json({ child_session_id: "child/one", selected: { provider: "deepseek", model: "reasoner" } }); };
  await selectDSHSubagentModel("chat/one", "child/one", models[0], "high");
  assert.match(requests[0].url, /chats\/chat%2Fone\/subagents\/child%2Fone\/model/);
  assert.equal(requests[0].options.method, "POST");
  assert.deepEqual(JSON.parse(requests[0].options.body), { provider: "deepseek", model: "reasoner" });
  await selectDSHSubagentModel("chat/one", "child/one", models[0], "low");
  assert.equal(JSON.parse(requests[1].options.body).reasoning_effort, "low");
  globalThis.fetch = async () => Response.json({ child_session_id: "other", selected: { provider: "deepseek", model: "reasoner" } });
  await assert.rejects(selectDSHSubagentModel("chat/one", "child/one", models[0], ""), /Invalid subagent model response/);
});

test("opaque child IDs are encoded once for both controls and node failures remain request errors", async context => {
  const { interruptDSHSubagent, selectDSHSubagentModel } = await moduleWithAPI(context);
  for (const childID of ["child/one", "child%2Fone", "child%one", "层/worker %"]) {
    const requests = [];
    globalThis.fetch = async (url, options) => {
      requests.push({ url, options });
      return Response.json({ child_session_id: childID, accepted: true, stopped: true, selected: { provider: "deepseek", model: "reasoner" } });
    };
    await interruptDSHSubagent("chat", childID);
    await selectDSHSubagentModel("chat", childID, models[0], "");
    assert.ok(requests[0].url.includes(`/subagents/${encodeURIComponent(childID)}/interrupt`));
    assert.ok(requests[1].url.includes(`/subagents/${encodeURIComponent(childID)}/model`));
    assert.deepEqual(requests.map(request => request.options.method), ["POST", "POST"]);
  }
  for (const status of [404, 405]) {
    globalThis.fetch = async () => Response.json({ error: "Child operation failed" }, { status });
    for (const operation of [() => interruptDSHSubagent("chat", child.id), () => selectDSHSubagentModel("chat", child.id, models[0], "")])
      await assert.rejects(operation(), error => error.status === status && error.message === "Child operation failed");
  }
});

test("504 accepted stop remains unconfirmed; only stopped=true reports completion", async context => {
  const { interruptDSHSubagent, subagentInterruptNotice, subagentsUnsupported } = await moduleWithAPI(context);
  for (const [status, accepted, stopped, expected] of [[504, true, false, "Stop requested; not yet confirmed"],
    [200, true, false, "Stop requested; not yet confirmed"], [200, true, true, "Subagent stopped"], [200, false, false, "Subagent stop was not accepted"]]) {
    globalThis.fetch = async () => Response.json({ child_session_id: child.id, accepted, stopped, ...(status === 504 ? { error: "Timed out", code: "subagent_stop_unconfirmed" } : {}) }, { status });
    assert.equal(subagentInterruptNotice(await interruptDSHSubagent("chat", child.id)), expected);
  }
  for (const status of [404, 405, 403, 409, 502]) {
    globalThis.fetch = async () => Response.json({ error: "Unavailable" }, { status });
    await assert.rejects(interruptDSHSubagent("chat", child.id), error => { assert.equal(subagentsUnsupported(error), status === 404 || status === 405); return true; });
  }
  for (const result of [{ child_session_id: "other", accepted: true, stopped: true }, { child_session_id: child.id, accepted: true }, { child_session_id: child.id, accepted: "true", stopped: false }]) {
    globalThis.fetch = async () => Response.json(result);
    await assert.rejects(interruptDSHSubagent("chat", child.id), /Invalid subagent interrupt response/);
  }
  globalThis.fetch = async () => Response.json({ error: "Unstructured timeout" }, { status: 504 });
  await assert.rejects(interruptDSHSubagent("chat", child.id), /Unstructured timeout/);
});
