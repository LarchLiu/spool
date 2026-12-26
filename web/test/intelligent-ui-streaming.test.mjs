import assert from "node:assert/strict";
import test from "node:test";
import { getQuickJS } from "quickjs-emscripten";
import { IntelligentUISandboxCore } from "../src/intelligent-ui/sandbox-core.ts";
import { IntelligentUIRuntimeHost } from "../src/intelligent-ui/runtime-host.ts";
import { QUOTAS } from "../src/intelligent-ui/protocol.ts";

const head = `export default function App(){const[n,set]=useValue("n",1);return <Stack><Card><Button label={"Count "+n} onClick={()=>set(n+1)}/>`;
const end = "</Card></Stack>}";
function nodes(tree) {
  return !tree || typeof tree !== "object"
    ? []
    : [tree, ...tree.children.flatMap(nodes)];
}
async function sandbox(t) {
  const messages = [];
  const core = new IntelligentUISandboxCore(await getQuickJS(), (m) =>
    messages.push(m),
  );
  t.after(() => core.disposeAll());
  let requestId = 0,
    revision = 0;
  const send = (data) => {
    const before = messages.length;
    core.handleRequest({
      requestId: ++requestId,
      scopeId: "s",
      blockId: "a",
      instanceId: "a",
      ...data,
    });
    return messages.slice(before);
  };
  return {
    messages,
    update(code, pending = true, extra = {}) {
      return send({
        type: revision ? "update" : "mount",
        source: code,
        pending,
        revision: ++revision,
        ...extra,
      });
    },
    click(tree, seq = 1) {
      return send({
        type: "event",
        handlerId: nodes(tree).find((n) => n.type === "Button").props.onClick
          .__iui_handler__,
        eventSeq: seq,
        args: [],
      });
    },
    send,
  };
}
const render = (results) => results.findLast((m) => m.type === "render");

test("未闭合嵌套块可交互，候选失败不污染状态或撤销旧处理器，闭围栏后状态连续", async (t) => {
  const s = await sandbox(t);
  assert.ok(
    s
      .update("export default function App(){return <Stack>")
      .some((m) => m.type === "pending"),
  );
  const first = render(s.update(head));
  assert.equal(first.scopeValues.n, 1);
  const clicked = render(s.click(first.tree));
  assert.equal(clicked.scopeValues.n, 2);
  // 候选引入新 key 后抛错，旧候选的闭包和默认值事务均不受影响。
  const failed = s.update(head + '{useValue("leak",7)[0]}{missingValue}');
  assert.ok(failed.some((m) => m.type === "pending"));
  assert.equal(
    failed.some((m) => m.type === "error"),
    false,
  );
  const again = render(s.click(clicked.tree, 2));
  assert.deepEqual(again.scopeValues, { n: 3 });
  const final = render(s.update(head + "<Text>{n*10}</Text>" + end, false));
  assert.equal(final.scopeValues.n, 3);
  assert.equal(
    nodes(final.tree).find((n) => n.type === "Text").children[0],
    30,
  );
  // 新 runtime 首次 render 也为 g1，但候选身份防止旧 g1 handler 误触发。
  const stale = s.click(first.tree, 3);
  assert.ok(stale.some((m) => m.type === "ack" && m.ackSeq === 3));
  assert.equal(
    stale.some((m) => m.type === "commit"),
    false,
  );
  assert.equal(render(s.click(final.tree, 4)).scopeValues.n, 4);
});

test("无有效前缀的第一帧先恢复快照，后续有效追加不丢失恢复状态", async (t) => {
  const s = await sandbox(t);
  s.update("export default function App(){", true, {
    initialValues: { n: 42 },
  });
  const first = render(s.update(head));
  assert.equal(first.scopeValues.n, 42);
  assert.equal(
    nodes(first.tree).find((n) => n.type === "Button").props.label,
    "Count 42",
  );
});

test("相同有效前缀跳过重复编译，成功扩展和最终版本仍校验原文", async (t) => {
  const s = await sandbox(t);
  const first = render(s.update(head));
  const unchanged = s.update(head + '<Input label="half');
  assert.equal(
    unchanged.some((m) => m.type === "started"),
    false,
  );
  assert.equal(
    unchanged.some((m) => m.type === "render"),
    false,
  );
  const brokenFinal = s.update(head + '<Input label="half', false);
  assert.ok(brokenFinal.some((m) => m.type === "error"));
  assert.equal(
    s.click(first.tree).some((m) => m.type === "commit"),
    false,
  );
});

test("仅闭合围栏会确认同源码的新修订并保留已提交状态", async (t) => {
  const s = await sandbox(t);
  const source = head + end;
  const first = render(s.update(source));
  assert.equal(first.revision, 1);
  const clicked = render(s.click(first.tree));
  assert.equal(clicked.scopeValues.n, 2);
  const results = s.update(source, false);
  const final = render(results);
  assert.ok(final);
  assert.equal(final.revision, 2);
  assert.equal(final.scopeValues.n, 2);
  assert.equal(results.some((m) => m.phase === "compile"), false);
  assert.equal(results.some((m) => m.type === "pending"), false);
  assert.equal(s.click(clicked.tree, 2).some((m) => m.type === "commit"), false);
  const next = render(s.click(final.tree, 3));
  assert.equal(next.revision, 2);
  assert.equal(next.scopeValues.n, 3);
});

test("复用相同流式前缀时事件仍使用已确认修订", async (t) => {
  const s = await sandbox(t);
  const first = render(s.update(head));
  const results = s.update(head + '<Input label="half');
  assert.equal(render(results), undefined);
  const clicked = render(s.click(first.tree));
  assert.equal(clicked.revision, first.revision);
  assert.equal(clicked.scopeValues.n, 2);
});

test("硬配额与无关重写不能复用旧成功版本，scope 隔离不因流式更新改变", async (t) => {
  const s = await sandbox(t);
  const first = render(s.update(head));
  const tooLarge = s.update(head + " ".repeat(QUOTAS.MAX_SOURCE_BYTES));
  assert.ok(tooLarge.some((m) => m.type === "error"));
  assert.equal(
    s.click(first.tree).some((m) => m.type === "commit"),
    false,
  );
  const other = render(s.update(head, true, { scopeId: "other" }));
  assert.equal(other.scopeValues.n, 1);
  const rewritten = s.update(
    "export default function App(){return <Missing/>",
    true,
    { scopeId: "other" },
  );
  assert.ok(rewritten.some((m) => m.type === "pending"));
  assert.equal(
    s
      .send({
        type: "event",
        scopeId: "other",
        handlerId: nodes(other.tree).find((n) => n.type === "Button").props
          .onClick.__iui_handler__,
        eventSeq: 1,
        args: [],
      })
      .some((m) => m.type === "commit"),
    false,
  );
});

function fakeHost(t) {
  const requests = [];
  const worker = {
    onmessage: null,
    onerror: null,
    postMessage: (r) => requests.push(r),
    terminate() {},
  };
  const host = new IntelligentUIRuntimeHost({
    createWorker: () => worker,
    watchdogMs: 5000,
  });
  t.after(() => host.dispose());
  const emit = (data) => worker.onmessage({ data });
  return {
    host,
    requests,
    emit,
    done() {
      emit({ type: "done", requestId: requests.at(-1).requestId, ok: true });
    },
  };
}

test("源码订阅稳定，相邻快照合并不跨点击，重写更换实例且拒绝旧事件", (t) => {
  const f = fakeHost(t);
  let latest;
  const sub = f.host.subscribe("s", "a", head, (s) => (latest = s), {
    pending: true,
  });
  f.emit({ type: "ready" });
  f.emit({
    type: "render",
    requestId: f.requests[0].requestId,
    scopeId: "s",
    blockId: "a",
    instanceId: sub.instanceId,
    stateVersion: 0,
    tree: { type: "Text", props: {}, children: ["ok"] },
    revision: 1,
  });
  f.host.updateSource("s", "a", head + "<Text>A", true);
  f.host.updateSource("s", "a", head + "<Text>AB", true);
  f.host.sendEvent("s", "a", sub.instanceId, "g1:r1:h1", []);
  f.host.updateSource("s", "a", head + "<Text>ABC", true);
  f.host.updateSource("s", "a", head + "<Text>ABCD", true);
  assert.deepEqual(
    f.host.queue.map((x) => x.req.type),
    ["update", "event", "update"],
  );
  assert.equal(latest.status, "ready");
  assert.equal(latest.instanceId, sub.instanceId);
  f.host.updateSource(
    "s",
    "a",
    "export default () => <Text>rewrite</Text>",
    false,
  );
  assert.notEqual(latest.instanceId, sub.instanceId);
  assert.equal(latest.tree, null);
  assert.equal(
    f.host.sendEvent("s", "a", sub.instanceId, "g1:r1:h1", []),
    null,
  );
});

test("硬限制错误停止自动源码重试和已排队更新，但允许手动重试", (t) => {
  const f = fakeHost(t);
  let latest;
  const sub = f.host.subscribe("s", "a", head, (s) => (latest = s), {
    pending: true,
  });
  f.emit({ type: "ready" });
  const first = f.requests[0];
  f.host.updateSource("s", "a", head + "<Text>next", true);
  f.emit({
    type: "error",
    requestId: first.requestId,
    scopeId: "s",
    blockId: "a",
    instanceId: sub.instanceId,
    phase: "render",
    message: "UI tree node count exceeds limit",
    hard: true,
  });
  f.done();
  assert.equal(latest.status, "error");
  assert.equal(f.requests.length, 1);
  f.host.updateSource("s", "a", head + "<Text>next again", true);
  assert.equal(f.requests.length, 1);
  assert.equal(f.host.retry("s", "a"), true);
  assert.equal(f.requests.at(-1).type, "mount");
});

test("围栏去掉末尾换行不重置输入代次，旧修订回包不能覆盖新树", (t) => {
  const f = fakeHost(t);
  let latest;
  const sub = f.host.subscribe(
    "s",
    "a",
    head + end + "\n",
    (s) => (latest = s),
    { pending: true },
  );
  f.emit({ type: "ready" });
  const requestId = f.requests[0].requestId;
  const frame = {
    type: "render",
    requestId,
    scopeId: "s",
    blockId: "a",
    instanceId: sub.instanceId,
    stateVersion: 0,
    tree: { type: "Text", props: {}, children: ["new"] },
    revision: 2,
  };
  f.emit(frame);
  f.host.updateSource("s", "a", head + end, false);
  assert.equal(latest.instanceId, sub.instanceId);
  assert.equal(latest.runtimeEpoch, 0);
  f.emit({
    ...frame,
    revision: 1,
    tree: { type: "Text", props: {}, children: ["old"] },
  });
  assert.equal(latest.tree.children[0], "new");
});
