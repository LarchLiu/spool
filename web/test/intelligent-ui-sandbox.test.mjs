import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { getQuickJS } from "quickjs-emscripten";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { IntelligentUISandboxCore } from "../src/intelligent-ui/sandbox-core.ts";
import { IntelligentUIRuntimeHost } from "../src/intelligent-ui/runtime-host.ts";
import {
  remarkIntelligentUI,
  inspectFenceCloseState,
} from "../src/intelligent-ui/remark-intelligent-ui.ts";
import { renderVNode } from "../src/intelligent-ui/components.tsx";
import { validateTree, sanitizeJsonValue } from "../src/intelligent-ui/protocol.ts";
import { transpileIntelligentUI } from "../src/intelligent-ui/transpiler.ts";
import { evidenceMarkdown } from "../src/wiki/model.ts";
import { turnPresentation } from "../src/turn-presentation.ts";
import { translator } from "../src/i18n.ts";
import { MarkdownMessage } from "../src/markdown-message.tsx";
import { TurnResponse } from "../src/tool-activity.tsx";

let quickjsPromise;
function loadQuickJS() {
  if (!quickjsPromise) quickjsPromise = getQuickJS();
  return quickjsPromise;
}

test("QuickJS sandbox executes JSX, links sibling blocks via useValue, and isolates scopes", async () => {
  const QuickJS = await loadQuickJS();
  const events = [];
  const core = new IntelligentUISandboxCore(QuickJS, (msg) => events.push(msg));
  try {
    core.handleRequest({
      type: "mount",
      requestId: 1,
      scopeId: "scope-A",
      blockId: "ui-0",
      instanceId: "inst-a0",
      source: `
        export default function Controls() {
          const [users, setUsers] = useValue("users", 10);
          return (
            <Card title="Control">
              <Button label="Add" onClick={() => setUsers(users + 5)} />
              <Stat label="Users" value={users} />
            </Card>
          );
        }
      `,
    });
    core.handleRequest({
      type: "mount",
      requestId: 2,
      scopeId: "scope-A",
      blockId: "ui-1",
      instanceId: "inst-a1",
      source: `
        export default function ChartBlock() {
          const [users] = useValue("users", 10);
          return <BarChart title="Cost" data={[{ label: "Pro", value: users * 20 }]} unit="USD" />;
        }
      `,
    });
    // Another scope with the same key must stay isolated
    core.handleRequest({
      type: "mount",
      requestId: 3,
      scopeId: "scope-B",
      blockId: "ui-0",
      instanceId: "inst-b0",
      source: `
        export default function OtherScope() {
          const [users] = useValue("users", 99);
          return <Stat label="Other" value={users} />;
        }
      `,
    });

    const firstRenderA0 = events.find((e) => e.type === "render" && e.blockId === "ui-0" && e.scopeId === "scope-A");
    assert.ok(firstRenderA0);
    const handlerId = firstRenderA0.tree.children[0].props.onClick.__iui_handler__;
    assert.ok(handlerId);

    events.length = 0;
    core.handleRequest({
      type: "event",
      requestId: 4,
      scopeId: "scope-A",
      blockId: "ui-0",
      instanceId: "inst-a0",
      handlerId,
      eventSeq: 1,
      args: [],
    });

    const renders = events.filter((e) => e.type === "render");
    assert.equal(renders.length, 2, "both ui-0 and sibling ui-1 should re-render");
    const r0 = renders.find((r) => r.blockId === "ui-0");
    const r1 = renders.find((r) => r.blockId === "ui-1");
    assert.equal(r0.ackSeq, 1);
    assert.equal(r0.stateVersion, 1);
    assert.equal(r0.tree.children[1].props.value, 15);
    assert.equal(r1.stateVersion, 1);
    assert.equal(r1.tree.props.data[0].value, 300);

    // Scope B was untouched
    assert.equal(renders.some((r) => r.scopeId === "scope-B"), false);
  } finally {
    core.disposeAll();
  }
});

test("QuickJS sandbox isolates globals and prototypes between blocks and blocks forbidden components/props", async () => {
  const QuickJS = await loadQuickJS();
  const events = [];
  const core = new IntelligentUISandboxCore(QuickJS, (msg) => events.push(msg));
  try {
    core.handleRequest({
      type: "mount",
      requestId: 1,
      scopeId: "iso",
      blockId: "ui-0",
      instanceId: "inst-0",
      source: `
        export default function Polluter() {
          Object.prototype.leaked = "pwned";
          globalThis.secret = "leak";
          return <Text>ok</Text>;
        }
      `,
    });
    core.handleRequest({
      type: "mount",
      requestId: 2,
      scopeId: "iso",
      blockId: "ui-1",
      instanceId: "inst-1",
      source: `
        export default function Reader() {
          const proto = ({}).leaked || "clean";
          const glob = typeof globalThis.secret === "undefined" ? "clean" : "leaked";
          const noFetch = typeof fetch === "undefined" && typeof window === "undefined" ? "clean" : "leaked";
          return <Text>{proto + ":" + glob + ":" + noFetch}</Text>;
        }
      `,
    });
    const r1 = events.find((e) => e.type === "render" && e.blockId === "ui-1");
    assert.ok(r1);
    assert.equal(r1.tree.children[0], "clean:clean:clean");

    // Disallowed component
    events.length = 0;
    core.handleRequest({
      type: "mount",
      requestId: 3,
      scopeId: "iso",
      blockId: "ui-2",
      instanceId: "inst-2",
      source: `export default function Bad() { return <script>alert(1)</script>; }`,
    });
    const err = events.find((e) => e.type === "error" && e.blockId === "ui-2");
    assert.ok(err);
    assert.match(err.message, /Component not allowed/i);

    // Forbidden props stripped by validateTree
    const stripped = validateTree({
      type: "Card",
      props: {
        title: "Safe",
        className: "evil",
        style: "color:red",
        dangerouslySetInnerHTML: { __html: "<img onerror=alert(1)>" },
        href: "javascript:alert(1)",
      },
      children: [],
    });
    assert.equal(stripped.ok, true);
    assert.deepEqual(Object.keys(stripped.tree.props), ["title"]);

    // Prototype keys rejected in JSON values
    assert.equal(sanitizeJsonValue(JSON.parse('{"__proto__":{"x":1}}')).ok, false);
    // Import statements rejected by transpiler
    assert.equal(transpileIntelligentUI(`import x from "y"; export default function A(){return <Text>a</Text>}`).ok, false);
  } finally {
    core.disposeAll();
  }
});

test("QuickJS soft interrupt stops infinite loops within 200ms without breaking healthy blocks", async () => {
  const QuickJS = await loadQuickJS();
  const events = [];
  const core = new IntelligentUISandboxCore(QuickJS, (msg) => events.push(msg));
  try {
    core.handleRequest({
      type: "mount",
      requestId: 1,
      scopeId: "loop",
      blockId: "ui-0",
      instanceId: "inst-0",
      source: `export default function Loop() { while (true) {} return <Text>never</Text>; }`,
    });
    const err = events.find((e) => e.type === "error" && e.blockId === "ui-0");
    assert.ok(err);
    assert.match(err.message, /timed out|interrupted/i);

    // Subsequent healthy block still works cleanly
    events.length = 0;
    core.handleRequest({
      type: "mount",
      requestId: 2,
      scopeId: "loop",
      blockId: "ui-1",
      instanceId: "inst-1",
      source: `export default function Good() { return <Badge tone="success">Alive</Badge>; }`,
    });
    const okRender = events.find((e) => e.type === "render" && e.blockId === "ui-1");
    assert.ok(okRender);
    assert.equal(okRender.tree.type, "Badge");
  } finally {
    core.disposeAll();
  }
});

test("RuntimeHost 800ms watchdog attributes hang strictly to C when A triggers B and C, keeps A/B snapshots, and never replays unconfirmed events", async () => {
  const createdWorkers = [];
  const postedRequests = [];

  function createFakeWorker() {
    const idx = createdWorkers.length;
    const worker = {
      terminated: false,
      onmessage: null,
      onerror: null,
      postMessage(req) {
        postedRequests.push({ workerIdx: idx, req });
        if (req.type === "mount") {
          worker.onmessage?.({ data: { type: "started", requestId: req.requestId, scopeId: req.scopeId, blockId: req.blockId, instanceId: req.instanceId, phase: "render" } });
          worker.onmessage?.({ data: { type: "finished", requestId: req.requestId, scopeId: req.scopeId, blockId: req.blockId, instanceId: req.instanceId, phase: "render" } });
          worker.onmessage?.({
            data: {
              type: "render",
              requestId: req.requestId,
              scopeId: req.scopeId,
              blockId: req.blockId,
              instanceId: req.instanceId,
              stateVersion: 1,
              tree: { type: "Text", props: {}, children: [`rendered:${req.blockId}`] },
              scopeValues: req.initialValues ?? { x: 1 },
            },
          });
          worker.onmessage?.({ data: { type: "done", requestId: req.requestId, ok: true } });
        } else if (req.type === "event") {
          // A runs and renders, B renders, then C starts and hangs (no finished/done!)
          worker.onmessage?.({ data: { type: "started", requestId: req.requestId, scopeId: req.scopeId, blockId: "ui-0", instanceId: req.instanceId, phase: "event" } });
          worker.onmessage?.({ data: { type: "finished", requestId: req.requestId, scopeId: req.scopeId, blockId: "ui-0", instanceId: req.instanceId, phase: "event" } });
          worker.onmessage?.({
            data: {
              type: "render",
              requestId: req.requestId,
              scopeId: req.scopeId,
              blockId: "ui-0",
              instanceId: req.instanceId,
              stateVersion: 2,
              ackSeq: req.eventSeq,
              tree: { type: "Text", props: {}, children: ["committed:A"] },
              scopeValues: { x: 2 },
            },
          });
          const snapB = snapshots.get("ui-1");
          worker.onmessage?.({
            data: {
              type: "render",
              requestId: req.requestId,
              scopeId: req.scopeId,
              blockId: "ui-1",
              instanceId: snapB.instanceId,
              stateVersion: 2,
              tree: { type: "Text", props: {}, children: ["committed:B"] },
              scopeValues: { x: 2 },
            },
          });
          const snapC = snapshots.get("ui-2");
          // C hangs after started!
          worker.onmessage?.({ data: { type: "started", requestId: req.requestId, scopeId: req.scopeId, blockId: "ui-2", instanceId: snapC.instanceId, phase: "render" } });
        }
      },
      terminate() {
        worker.terminated = true;
      },
    };
    createdWorkers.push(worker);
    queueMicrotask(() => {
      if (!worker.terminated) worker.onmessage?.({ data: { type: "ready" } });
    });
    return worker;
  }

  const host = new IntelligentUIRuntimeHost({
    createWorker: createFakeWorker,
    watchdogMs: 40,
    bootTimeoutMs: 500,
  });
  const snapshots = new Map();
  try {
    const subA = host.subscribe("s1", "ui-0", "srcA", (s) => snapshots.set("ui-0", s));
    const subB = host.subscribe("s1", "ui-1", "srcB", (s) => snapshots.set("ui-1", s));
    const subC = host.subscribe("s1", "ui-2", "srcC", (s) => snapshots.set("ui-2", s));
    await new Promise((r) => setTimeout(r, 20));

    host.sendEvent("s1", "ui-0", subA.instanceId, "h1", []);
    await new Promise((r) => setTimeout(r, 120));

    assert.equal(createdWorkers[0].terminated, true, "hung worker must be terminated");
    assert.equal(createdWorkers.length, 2, "worker should restart for healthy blocks");
    assert.equal(snapshots.get("ui-2").status, "circuit_broken", "only C is circuit broken");
    assert.equal(snapshots.get("ui-0").status, "ready", "A recovers cleanly");
    assert.equal(snapshots.get("ui-1").status, "ready", "B recovers cleanly");

    // Verify the unconfirmed event was NEVER replayed on the restarted worker (workerIdx === 1)
    const replayedEvents = postedRequests.filter(
      (entry) => entry.workerIdx === 1 && entry.req.type === "event",
    );
    assert.equal(replayedEvents.length, 0, "unconfirmed events must never be replayed");
    // Verify C was NOT re-mounted on the restarted worker
    const remountedC = postedRequests.filter(
      (entry) => entry.workerIdx === 1 && entry.req.blockId === "ui-2",
    );
    assert.equal(remountedC.length, 0, "circuit-broken block must not be re-mounted");

    subA.unsubscribe();
    subB.unsubscribe();
    subC.unsubscribe();
  } finally {
    host.dispose();
  }
});

test("remarkIntelligentUI marks only top-level closed fences and distinguishes newline vs eof vs open", () => {
  const md = [
    "```intelligent-ui",
    "export default function A() { return <Text>1</Text>; }",
    "```",
    "",
    "> ```intelligent-ui",
    "> export default function Quoted() { return <Text>quoted</Text>; }",
    "> ```",
    "",
    "- ```intelligent-ui",
    "  export default function Listed() { return <Text>listed</Text>; }",
    "  ```",
    "",
    "```intelligent-ui",
    "export default function B() { return <Text>2</Text>; }",
    "```",
  ].join("\n");

  const html = renderToStaticMarkup(
    createElement(ReactMarkdown, { remarkPlugins: [remarkGfm, remarkIntelligentUI] }, md),
  );
  // Top-level A (newline) and B (eof) are marked; quoted and listed are NOT marked.
  assert.match(html, /data-intelligent-ui-index="0"[^>]*data-intelligent-ui-closed="newline"/);
  assert.match(html, /data-intelligent-ui-index="1"[^>]*data-intelligent-ui-closed="eof"/);
  assert.equal((html.match(/data-intelligent-ui-index=/g) ?? []).length, 2);

  // Open unclosed fence during streaming
  const unclosed = "```intelligent-ui\nexport default function X() {\n";
  assert.equal(inspectFenceCloseState(unclosed, 0, unclosed.length), "open");
});

test("evidenceMarkdown uses AST offsets so refs inside quoted or listed code fences stay untouched", () => {
  const doc = [
    "Rule [ref: internal/a.go:10].",
    "",
    "> ```intelligent-ui",
    "> // keep [ref: internal/b.go:20] verbatim",
    "> ```",
    "",
    "- ```ts",
    "  const s = '[ref: internal/c.go:30]';",
    "  ```",
    "",
    "Inline `[ref: internal/d.go:40]` and real [ref: internal/e.go:50].",
  ].join("\n");

  const out = evidenceMarkdown(doc);
  assert.match(out, /\[internal\/a\.go:10\]\(#wiki-source=internal%2Fa\.go%3A10\)/);
  assert.match(out, /\[internal\/e\.go:50\]\(#wiki-source=internal%2Fe\.go%3A50\)/);
  assert.match(out, /\/\/ keep \[ref: internal\/b\.go:20\] verbatim/);
  assert.match(out, /const s = '\[ref: internal\/c\.go:30\]';/);
  assert.match(out, /Inline `\[ref: internal\/d\.go:40\]`/);
});

test("turnPresentation requires all final answer parts to carry text_origin === model", () => {
  const modelOnly = turnPresentation(
    [{ role: "assistant", kind: "text", phase: "final_answer", text_origin: "model", text: "hi" }],
    false,
  );
  assert.equal(modelOnly.allModelAnswer, true);

  const localCmd = turnPresentation(
    [{ role: "assistant", kind: "text", phase: "final_answer", text_origin: "local_command", text: "report" }],
    false,
  );
  assert.equal(localCmd.allModelAnswer, false);

  const missingOrigin = turnPresentation(
    [{ role: "assistant", kind: "text", phase: "final_answer", text: "legacy" }],
    false,
  );
  assert.equal(missingOrigin.allModelAnswer, false);
});

test("Host component renderer renders the original primitives and enforces Table/Select quotas", () => {
  const tree = {
    type: "Stack",
    props: { gap: "md" },
    children: [
      {
        type: "Card",
        props: { title: "Demo", subtitle: "Sub", tone: "info" },
        children: [
          {
            type: "Row",
            props: { gap: "sm" },
            children: [
              { type: "Stat", props: { label: "MRR", value: "$10k", delta: "+5%", tone: "success" }, children: [] },
              { type: "Badge", props: { tone: "warning" }, children: ["Beta"] },
              { type: "Text", props: { variant: "code" }, children: ["v1"] },
            ],
          },
          { type: "Button", props: { label: "Run", variant: "primary", onClick: { __iui_handler__: "h1" } }, children: [] },
          { type: "Slider", props: { label: "Users", value: 20, min: 0, max: 100, step: 5, unit: "u", onChange: { __iui_handler__: "h2" } }, children: [] },
          {
            type: "Select",
            props: {
              label: "Plan",
              value: "p0",
              options: Array.from({ length: 60 }, (_, i) => ({ label: `Plan ${i}`, value: `p${i}` })),
              onChange: { __iui_handler__: "h3" },
            },
            children: [],
          },
          { type: "Input", props: { label: "Note", value: "hello", placeholder: "type", onChange: { __iui_handler__: "h4" } }, children: [] },
          {
            type: "Table",
            props: {
              columns: Array.from({ length: 15 }, (_, i) => ({ key: `c${i}`, label: `C${i}` })),
              rows: Array.from({ length: 210 }, (_, i) => ({ c0: `row-${i}` })),
            },
            children: [],
          },
          { type: "BarChart", props: { title: "Bars", data: [{ label: "A", value: 10 }], unit: "u" }, children: [] },
          { type: "LineChart", props: { title: "Lines", data: [{ label: "A", value: 10 }] }, children: [] },
          { type: "PieChart", props: { title: "Pie", data: [{ label: "A", value: 10 }] }, children: [] },
        ],
      },
    ],
  };
  const html = renderToStaticMarkup(
    renderVNode(tree, { dispatch: () => 1, lastAckSeq: 1, locale: "zh-CN" }),
  );
  assert.match(html, /Demo/);
  assert.match(html, /\$10k/);
  assert.match(html, /Beta/);
  assert.doesNotMatch(html, /<select\b/, "Select uses CustomSelect instead of native <select>");
  assert.match(html, /aria-haspopup="listbox"/, "CustomSelect trigger renders listbox popup trigger");
  assert.doesNotMatch(html, /iui-select-source/, "CustomSelect does not render inline source header");
  assert.match(html, /data-option-count="50"/, "Select capped at 50 options");
  assert.match(html, />Plan 0</, "CustomSelect displays active option label");
  assert.equal((html.match(/<th[\s>]/g) ?? []).length, 12, "Table capped at 12 columns");
  assert.equal((html.match(/<tr/g) ?? []).length, 201, "Table capped at 1 header + 200 rows");
  assert.equal((html.match(/class="ui-chart"/g) ?? []).length, 3, "All 3 chart types rendered");
});

test("QuickJS sandbox rolls back all staged writes when an event handler throws", async () => {
  const QuickJS = await loadQuickJS();
  const events = [];
  const core = new IntelligentUISandboxCore(QuickJS, (msg) => events.push(msg));
  try {
    core.handleRequest({
      type: "mount",
      requestId: 1,
      scopeId: "tx-scope",
      blockId: "ui-0",
      instanceId: "inst-1",
      source: `
        export default function App() {
          const [a, setA] = useValue("a", 1);
          const [b, setB] = useValue("b", "clean");
          return (
            <Stack>
              <Text>{a + ":" + b}</Text>
              <Button label="Fail" onClick={() => {
                setA(99);
                setB("dirty");
                throw new Error("handler boom");
              }} />
            </Stack>
          );
        }
      `,
    });

    const firstRender = events.find((e) => e.type === "render" && e.blockId === "ui-0");
    assert.ok(firstRender);
    const handlerId = firstRender.tree.children[1].props.onClick.__iui_handler__;
    const initialVersion = firstRender.stateVersion;

    events.length = 0;
    core.handleRequest({
      type: "event",
      requestId: 2,
      scopeId: "tx-scope",
      blockId: "ui-0",
      instanceId: "inst-1",
      handlerId,
      eventSeq: 1,
      args: [],
    });

    const errEvt = events.find((e) => e.type === "error" && e.phase === "event");
    assert.ok(errEvt);
    assert.match(errEvt.message, /handler boom/);

    // Mount a sibling block in the same scope to verify state was rolled back completely.
    events.length = 0;
    core.handleRequest({
      type: "mount",
      requestId: 3,
      scopeId: "tx-scope",
      blockId: "ui-1",
      instanceId: "inst-2",
      source: `
        export default function Reader() {
          const [a] = useValue("a", 1);
          const [b] = useValue("b", "clean");
          return <Text>{a + ":" + b}</Text>;
        }
      `,
    });

    const readerRender = events.find((e) => e.type === "render" && e.blockId === "ui-1");
    assert.ok(readerRender);
    assert.equal(readerRender.stateVersion, initialVersion);
    assert.equal(readerRender.tree.children[0], "1:clean");
    assert.deepEqual(readerRender.scopeValues, { a: 1, b: "clean" });
  } finally {
    core.disposeAll();
  }
});

test("RuntimeHost evicts LRU inactive scope snapshots over budget and surfaces stateResetNotice", () => {
  const workers = [];
  const host = new IntelligentUIRuntimeHost({
    maxTotalSnapshotBytes: 40,
    createWorker: () => {
      const w = {
        onmessage: null,
        onerror: null,
        sent: [],
        terminated: false,
        postMessage(msg) {
          this.sent.push(msg);
          if (msg.type === "mount") {
            queueMicrotask(() => {
              this.onmessage?.({
                data: {
                  type: "started",
                  requestId: msg.requestId,
                  scopeId: msg.scopeId,
                  blockId: msg.blockId,
                  instanceId: msg.instanceId,
                  phase: "render",
                },
              });
              this.onmessage?.({
                data: {
                  type: "render",
                  requestId: msg.requestId,
                  scopeId: msg.scopeId,
                  blockId: msg.blockId,
                  instanceId: msg.instanceId,
                  stateVersion: 1,
                  tree: { type: "Text", props: {}, children: [msg.scopeId] },
                  scopeValues: { payload: `val-${msg.scopeId}-1234567890` },
                },
              });
              this.onmessage?.({
                data: {
                  type: "finished",
                  requestId: msg.requestId,
                  scopeId: msg.scopeId,
                  blockId: msg.blockId,
                  instanceId: msg.instanceId,
                  phase: "render",
                },
              });
              this.onmessage?.({ data: { type: "done", requestId: msg.requestId, ok: true } });
            });
          } else {
            queueMicrotask(() => {
              this.onmessage?.({ data: { type: "done", requestId: msg.requestId, ok: true } });
            });
          }
        },
        terminate() {
          this.terminated = true;
        },
      };
      workers.push(w);
      queueMicrotask(() => w.onmessage?.({ data: { type: "ready" } }));
      return w;
    },
  });

  return (async () => {
    try {
      const snaps1 = [];
      const sub1 = host.subscribe("scope-1", "ui-0", "src1", (s) => snaps1.push(s));
      await new Promise((r) => setTimeout(r, 15));
      assert.equal(snaps1.at(-1)?.status, "ready");
      // Unsubscribe scope-1 so it becomes inactive and eligible for LRU eviction.
      sub1.unsubscribe();
      await new Promise((r) => setTimeout(r, 15));

      const snaps2 = [];
      const sub2 = host.subscribe("scope-2", "ui-0", "src2", (s) => snaps2.push(s));
      await new Promise((r) => setTimeout(r, 15));
      assert.equal(snaps2.at(-1)?.status, "ready");
      assert.ok(
        workers[0].sent.some((m) => m.type === "disposeScope" && m.scopeId === "scope-1"),
        "Evicted inactive scope-1 should be disposed in Worker",
      );

      // Re-subscribe scope-1: should carry stateResetNotice and no stale initialValues.
      const reSnaps1 = [];
      const reSub1 = host.subscribe("scope-1", "ui-0", "src1", (s) => reSnaps1.push(s));
      await new Promise((r) => setTimeout(r, 15));
      assert.equal(reSnaps1.at(-1)?.stateResetNotice, true);
      const remount = workers[0].sent.filter((m) => m.type === "mount" && m.scopeId === "scope-1").at(-1);
      assert.equal(remount?.initialValues, undefined);

      reSub1.unsubscribe();
      sub2.unsubscribe();
    } finally {
      host.dispose();
    }
  })();
});

test("RuntimeHost retry clears circuit_broken and remounts the block cleanly", async () => {
  let mountCount = 0;
  const host = new IntelligentUIRuntimeHost({
    watchdogMs: 25,
    createWorker: () => {
      const w = {
        onmessage: null,
        onerror: null,
        terminated: false,
        postMessage(msg) {
          if (msg.type === "mount") {
            mountCount += 1;
            const currentAttempt = mountCount;
            queueMicrotask(() => {
              this.onmessage?.({
                data: {
                  type: "started",
                  requestId: msg.requestId,
                  scopeId: msg.scopeId,
                  blockId: msg.blockId,
                  instanceId: msg.instanceId,
                  phase: "render",
                },
              });
              if (currentAttempt === 1) {
                // First attempt hangs to trigger watchdog circuit breaker.
                return;
              }
              this.onmessage?.({
                data: {
                  type: "render",
                  requestId: msg.requestId,
                  scopeId: msg.scopeId,
                  blockId: msg.blockId,
                  instanceId: msg.instanceId,
                  stateVersion: 1,
                  tree: { type: "Text", props: {}, children: ["recovered"] },
                },
              });
              this.onmessage?.({
                data: {
                  type: "finished",
                  requestId: msg.requestId,
                  scopeId: msg.scopeId,
                  blockId: msg.blockId,
                  instanceId: msg.instanceId,
                  phase: "render",
                },
              });
              this.onmessage?.({ data: { type: "done", requestId: msg.requestId, ok: true } });
            });
          }
        },
        terminate() {
          this.terminated = true;
        },
      };
      queueMicrotask(() => w.onmessage?.({ data: { type: "ready" } }));
      return w;
    },
  });

  try {
    const snaps = [];
    const sub = host.subscribe("retry-scope", "ui-0", "src", (s) => snaps.push(s));
    await new Promise((r) => setTimeout(r, 60));
    assert.equal(snaps.at(-1)?.status, "circuit_broken");

    assert.equal(host.retry("retry-scope", "ui-0"), true);
    await new Promise((r) => setTimeout(r, 40));
    assert.equal(snaps.at(-1)?.status, "ready");
    assert.equal(snaps.at(-1)?.tree?.children?.[0], "recovered");
    sub.unsubscribe();
  } finally {
    host.dispose();
  }
});

test("Streaming chat renders closed blocks immediately while open blocks show generating placeholder", () => {
  const t = translator("zh-CN");
  const streamingConfig = {
    enabled: true,
    scopeId: JSON.stringify(["chat", "c1", "t1"]),
    allowEOFClose: false,
    locale: "zh-CN",
    streaming: true,
    sourceKind: "ai",
  };

  // Frame 1: first block is still streaming (open fence)
  const frame1 = renderToStaticMarkup(
    createElement(
      MarkdownMessage,
      { t, intelligentUI: streamingConfig },
      "```intelligent-ui\nexport default function A() { return <Text>hi",
    ),
  );
  assert.match(frame1, /交互组件 · AI 生成/);
  assert.match(frame1, /正在生成交互组件…/);

  // Frame 2: first block closed with newline while second block is still streaming
  const frame2 = renderToStaticMarkup(
    createElement(
      MarkdownMessage,
      { t, intelligentUI: streamingConfig },
      [
        "```intelligent-ui",
        "export default function A() { return <Text>ok</Text>; }",
        "```",
        "",
        "第二个组件：",
        "```intelligent-ui",
        "export default function B() { return <Card title=",
      ].join("\n"),
    ),
  );
  assert.match(frame2, /正在加载交互组件…/, "Closed block 1 enters runtime immediately while streaming");
  assert.match(frame2, /正在生成交互组件…/, "Open block 2 shows streaming placeholder");

  // Frame 3: stopped/non-streaming with an unclosed fence degrades to plain source
  const frame3 = renderToStaticMarkup(
    createElement(
      MarkdownMessage,
      { t, intelligentUI: { ...streamingConfig, streaming: false } },
      "```intelligent-ui\nexport default function Broken() {",
    ),
  );
  assert.doesNotMatch(frame3, /正在生成交互组件…/);
  assert.match(frame3, /export default function Broken/);

  // Unphased streaming model reply inside TurnResponse (Claude/ACP/DSH live delta)
  // also executes closed blocks before the turn completes.
  const liveUnphased = renderToStaticMarkup(
    createElement(TurnResponse, {
      parts: [
        {
          id: "m1",
          role: "assistant",
          kind: "text",
          text_origin: "model",
          text: [
            "```intelligent-ui",
            "export default function Live() { return <Text>live</Text>; }",
            "```",
            "",
            "继续输出中…",
          ].join("\n"),
        },
      ],
      t,
      running: true,
      summary: null,
      locale: "zh-CN",
      intelligentUI: {
        scopeId: JSON.stringify(["chat", "c1", "t1"]),
        allowEOFClose: false,
        streaming: true,
        sourceKind: "ai",
      },
    }),
  );
  assert.match(liveUnphased, /交互组件 · AI 生成/);
  assert.match(liveUnphased, /正在加载交互组件…/);
});

test("QuickJS sandbox safely handles cyclic, DAG, null, and hostile-getter thrown errors without crashing or leaking handles", async () => {
  const QuickJS = await loadQuickJS();
  const events = [];
  const core = new IntelligentUISandboxCore(QuickJS, (msg) => events.push(msg));
  try {
    const hostileSources = [
      `export default function Cyclic() { const a = {}; a.self = a; throw a; }`,
      `export default function Dag() { let o = { x: 1 }; for (let i = 0; i < 24; i++) o = { l: o, r: o }; throw o; }`,
      `export default function NullThrow() { throw null; }`,
      `export default function HostileGetter() { throw { get message() { while (true) {} } }; }`,
      `export default function LongMsg() { throw new Error("x".repeat(2000)); }`,
    ];

    hostileSources.forEach((source, idx) => {
      events.length = 0;
      core.handleRequest({
        type: "mount",
        requestId: idx + 1,
        scopeId: "hostile-err",
        blockId: `ui-${idx}`,
        instanceId: `inst-${idx}`,
        source,
      });
      const errEvt = events.find((e) => e.type === "error" && e.blockId === `ui-${idx}`);
      assert.ok(errEvt, `expected error event for hostile case ${idx}`);
      assert.ok(errEvt.message.length <= 520, "error message should be bounded");
    });
  } finally {
    // Must dispose cleanly without throwing handle leak errors
    core.disposeAll();
  }
});

test("QuickJS sandbox hides prelude internals, rejects non-string/compile-time useValue, and enforces MAX_HANDLERS in validateTree", async () => {
  const QuickJS = await loadQuickJS();
  const events = [];
  const core = new IntelligentUISandboxCore(QuickJS, (msg) => events.push(msg));
  try {
    // 1. Prelude internals and host callbacks must not be exposed on globalThis
    core.handleRequest({
      type: "mount",
      requestId: 1,
      scopeId: "sec-scope",
      blockId: "ui-0",
      instanceId: "inst-0",
      source: `
        export default function CheckGlobals() {
          const exposed = [
            typeof globalThis.__hostReadValue,
            typeof globalThis.__hostWriteValue,
            typeof globalThis.__handlers,
            typeof globalThis.__handlerSeq,
            typeof globalThis.__mountFactory,
            typeof globalThis.__renderComponent,
            typeof globalThis.__dispatchEvent,
          ].join(",");
          return <Text>{exposed}</Text>;
        }
      `,
    });
    const r0 = events.find((e) => e.type === "render" && e.blockId === "ui-0");
    assert.ok(r0);
    assert.equal(r0.tree.children[0], "undefined,undefined,undefined,undefined,undefined,undefined,undefined");

    // 2. Non-string key in useValue must throw rather than coercing null -> "null"
    events.length = 0;
    core.handleRequest({
      type: "mount",
      requestId: 2,
      scopeId: "sec-scope",
      blockId: "ui-1",
      instanceId: "inst-1",
      source: `export default function BadKey() { const [v] = useValue(null, 1); return <Text>{String(v)}</Text>; }`,
    });
    const errKey = events.find((e) => e.type === "error" && e.blockId === "ui-1");
    assert.ok(errKey);
    assert.match(errKey.message, /string/i);

    // 3. Compile-phase useValue call must fail and NOT pollute shared scope state
    events.length = 0;
    core.handleRequest({
      type: "mount",
      requestId: 3,
      scopeId: "sec-scope",
      blockId: "ui-2",
      instanceId: "inst-2",
      source: `
        useValue("polluted", 123);
        export default function CompileLeak() { return <Text>never</Text>; }
      `,
    });
    const errCompile = events.find((e) => e.type === "error" && e.blockId === "ui-2");
    assert.ok(errCompile);
    assert.match(errCompile.message, /render or event/i);

    // Verify "polluted" was NOT written to sec-scope
    events.length = 0;
    core.handleRequest({
      type: "mount",
      requestId: 4,
      scopeId: "sec-scope",
      blockId: "ui-3",
      instanceId: "inst-3",
      source: `export default function VerifyClean() { const [v] = useValue("polluted", "clean"); return <Text>{v}</Text>; }`,
    });
    const r3 = events.find((e) => e.type === "render" && e.blockId === "ui-3");
    assert.ok(r3);
    assert.equal(r3.tree.children[0], "clean");

    // 4. validateTree enforces QUOTAS.MAX_HANDLERS even if a tree carries > 64 handler refs
    const tooManyHandlersTree = {
      type: "Stack",
      props: {},
      children: Array.from({ length: 65 }, (_, i) => ({
        type: "Button",
        props: { label: `B${i}`, onClick: { __iui_handler__: `h${i + 1}` } },
        children: [],
      })),
    };
    const treeCheck = validateTree(tooManyHandlersTree);
    assert.equal(treeCheck.ok, false);
    assert.match(treeCheck.error, /handler count exceeds limit/i);
  } finally {
    core.disposeAll();
  }
});

test("QuickJS sandbox rejects NaN, Infinity, and array undefined in useValue and rendered trees; charts do not silently drop invalid items", async () => {
  const QuickJS = await loadQuickJS();
  const events = [];
  const core = new IntelligentUISandboxCore(QuickJS, (msg) => events.push(msg));
  try {
    // 1. useValue default with Infinity / NaN / array undefined
    for (const [idx, expr] of ["1 / 0", "0 / 0", "[1, undefined, 2]"].entries()) {
      events.length = 0;
      core.handleRequest({
        type: "mount",
        requestId: idx + 1,
        scopeId: `nan-scope-${idx}`,
        blockId: "ui-0",
        instanceId: `inst-${idx}`,
        source: `export default function App() { const [v] = useValue("k", ${expr}); return <Text>{String(v)}</Text>; }`,
      });
      const err = events.find((e) => e.type === "error");
      assert.ok(err, `expected error for defaultValue ${expr}`);
    }

    // 2. Setter update with NaN must throw and keep previous state intact
    events.length = 0;
    core.handleRequest({
      type: "mount",
      requestId: 10,
      scopeId: "nan-setter",
      blockId: "ui-0",
      instanceId: "inst-10",
      source: `
        export default function App() {
          const [rate, setRate] = useValue("rate", 10);
          return <Button label={String(rate)} onClick={() => setRate(0 / 0)} />;
        }
      `,
    });
    const first = events.find((e) => e.type === "render");
    const hid = first.tree.props.onClick.__iui_handler__;
    events.length = 0;
    core.handleRequest({
      type: "event",
      requestId: 11,
      scopeId: "nan-setter",
      blockId: "ui-0",
      instanceId: "inst-10",
      handlerId: hid,
      eventSeq: 1,
      args: [],
    });
    const setErr = events.find((e) => e.type === "error" && e.phase === "event");
    assert.ok(setErr);
    assert.match(setErr.message, /non-finite/i);

    // 3. Chart containing Infinity in guest render must be rejected instead of coerced to null
    events.length = 0;
    core.handleRequest({
      type: "mount",
      requestId: 12,
      scopeId: "nan-chart",
      blockId: "ui-0",
      instanceId: "inst-12",
      source: `
        export default function App() {
          return <PieChart title="Cost" data={[{ label: "A", value: 50 }, { label: "B", value: 1 / 0 }]} />;
        }
      `,
    });
    const chartErr = events.find((e) => e.type === "error" && e.phase === "render");
    assert.ok(chartErr);
    assert.match(chartErr.message, /non-finite/i);
  } finally {
    core.disposeAll();
  }

  // 4. Host renderer passes raw chart data directly to charts.tsx without silently filtering bad entries
  const badCharts = [
    { type: "PieChart", props: { title: "Cost", data: [{ label: "A", value: 50 }, { label: "B", value: null }] }, children: [] },
    { type: "BarChart", props: { title: "Cost", data: [{ label: "A", value: 50 }, { label: "B", value: "50" }] }, children: [] },
    { type: "LineChart", props: { title: "Cost", data: "not-an-array" }, children: [] },
    {
      type: "BarChart",
      props: {
        title: "OverLimit",
        data: [
          ...Array.from({ length: 48 }, (_, i) => ({ label: `P${i}`, value: 1 })),
          { label: "Bad", value: null },
        ],
      },
      children: [],
    },
  ];
  for (const tree of badCharts) {
    const html = renderToStaticMarkup(
      renderVNode(tree, { dispatch: () => 1, lastAckSeq: 0, locale: "en" }),
    );
    assert.match(html, /Invalid chart data/);
  }
});

test("Card title renders as non-heading div so Wiki outline never captures Card titles", () => {
  const html = renderToStaticMarkup(
    renderVNode(
      { type: "Card", props: { title: "参数配置" }, children: [{ type: "Text", props: {}, children: ["ok"] }] },
      { dispatch: () => 1, lastAckSeq: 0, locale: "zh-CN" },
    ),
  );
  assert.match(html, /<div class="iui-card-title">参数配置<\/div>/);
  assert.doesNotMatch(html, /<h[1-6][^>]*>参数配置<\/h[1-6]>/);
});

test("Transpiler handles export/import text in JSX, comments, and template strings while rejecting real module syntax", async () => {
  // Valid: JSX text and comments/template strings mentioning export/import
  const jsxText = transpileIntelligentUI(`
    export default function Report() {
      return (
        <Text>
          export CSV 报表
          import 数据 from "本地"
        </Text>
      );
    }
  `);
  assert.equal(jsxText.ok, true, jsxText.error);

  const commentBeforeExport = transpileIntelligentUI(`
    /*
    export default old
    */
    export default function App() {
      const note = \`
export const fake = 1;
import x from "y";
\`;
      const cfg = { export: true, import: false };
      return <Text>{note + String(cfg.export)}</Text>;
    }
  `);
  assert.equal(commentBeforeExport.ok, true, commentBeforeExport.error);

  // Execute transpiled code in QuickJS to verify it renders accurately
  const QuickJS = await loadQuickJS();
  const events = [];
  const core = new IntelligentUISandboxCore(QuickJS, (msg) => events.push(msg));
  try {
    core.handleRequest({
      type: "mount",
      requestId: 1,
      scopeId: "transpile-ok",
      blockId: "ui-0",
      instanceId: "inst-0",
      source: `
        /*
        export default old
        */
        export default function App() {
          return (
            <Text>
              export CSV 报表
            </Text>
          );
        }
      `,
    });
    const render = events.find((e) => e.type === "render");
    assert.ok(render);
    assert.match(render.tree.children[0], /export CSV 报表/);
  } finally {
    core.disposeAll();
  }

  // Disallowed module syntax must still be rejected
  assert.equal(transpileIntelligentUI(`import x from "y"; export default function A(){return <Text>a</Text>}`).ok, false);
  assert.equal(transpileIntelligentUI(`import "side-effect"; export default function A(){return <Text>a</Text>}`).ok, false);
  assert.equal(transpileIntelligentUI(`export const a = 1; export default function A(){return <Text>a</Text>}`).ok, false);
  assert.equal(transpileIntelligentUI(`export default function A(){ const f = () => import("x"); return <Text>a</Text>; }`).ok, false);
  assert.equal(transpileIntelligentUI(`export default function A(){ return <Text>{String(import.meta)}</Text>; }`).ok, false);
});

test("RuntimeHost handles boot_error immediately without waiting for bootTimeoutMs", async () => {
  const host = new IntelligentUIRuntimeHost({
    bootTimeoutMs: 5000,
    createWorker: () => {
      const w = {
        onmessage: null,
        onerror: null,
        terminated: false,
        postMessage() {},
        terminate() {
          this.terminated = true;
        },
      };
      queueMicrotask(() => {
        w.onmessage?.({ data: { type: "boot_error", message: "WASM blocked by CSP" } });
      });
      return w;
    },
  });

  try {
    const start = Date.now();
    const snaps = [];
    const sub = host.subscribe("boot-fail", "ui-0", "src", (s) => snaps.push(s));
    await new Promise((r) => setTimeout(r, 30));
    const elapsed = Date.now() - start;
    assert.ok(elapsed < 1000, "should fail fast instead of waiting 5000ms");
    assert.equal(host.isUnsupported(), true);
    assert.equal(snaps.at(-1)?.status, "unsupported");
    assert.equal(snaps.at(-1)?.error, "WASM blocked by CSP");
    sub.unsubscribe();
  } finally {
    host.dispose();
  }
});

test("RuntimeHost does not keep quota-rejected blocks in active entries or remount them on restart", async () => {
  const posted = [];
  const workers = [];
  const host = new IntelligentUIRuntimeHost({
    watchdogMs: 30,
    createWorker: () => {
      const workerIdx = workers.length;
      const w = {
        onmessage: null,
        onerror: null,
        terminated: false,
        postMessage(req) {
          posted.push({ workerIdx, req });
          if (req.type === "mount") {
            queueMicrotask(() => {
              if (this.terminated) return;
              this.onmessage?.({
                data: {
                  type: "started",
                  requestId: req.requestId,
                  scopeId: req.scopeId,
                  blockId: req.blockId,
                  instanceId: req.instanceId,
                  phase: "render",
                },
              });
              this.onmessage?.({
                data: {
                  type: "render",
                  requestId: req.requestId,
                  scopeId: req.scopeId,
                  blockId: req.blockId,
                  instanceId: req.instanceId,
                  stateVersion: 1,
                  tree: { type: "Text", props: {}, children: [req.blockId] },
                  scopeValues: { v: 1 },
                },
              });
              this.onmessage?.({
                data: {
                  type: "finished",
                  requestId: req.requestId,
                  scopeId: req.scopeId,
                  blockId: req.blockId,
                  instanceId: req.instanceId,
                  phase: "render",
                },
              });
              this.onmessage?.({ data: { type: "done", requestId: req.requestId, ok: true } });
            });
          } else {
            queueMicrotask(() => {
              if (this.terminated) return;
              this.onmessage?.({ data: { type: "done", requestId: req.requestId, ok: true } });
            });
          }
        },
        terminate() {
          this.terminated = true;
        },
      };
      workers.push(w);
      queueMicrotask(() => w.onmessage?.({ data: { type: "ready" } }));
      return w;
    },
  });

  try {
    const subs = [];
    for (let i = 0; i < 12; i++) {
      subs.push(host.subscribe("quota", `ui-${i}`, `src-${i}`, () => {}));
    }
    await new Promise((r) => setTimeout(r, 30));

    // 13th block is rejected and must NOT occupy a slot
    let rejectedSnap = null;
    const sub13 = host.subscribe("quota", "ui-12", "src-12", (s) => {
      rejectedSnap = s;
    });
    assert.equal(rejectedSnap?.status, "waiting");
    assert.match(rejectedSnap?.error ?? "", /limit exceeded/i);

    // Unmount 1st block -> 14th block should succeed (only 11 active before it)
    subs[0].unsubscribe();
    await new Promise((r) => setTimeout(r, 20));

    let snap14 = null;
    const sub14 = host.subscribe("quota", "ui-13", "src-13", (s) => {
      snap14 = s;
    });
    await new Promise((r) => setTimeout(r, 30));
    assert.equal(snap14?.status, "ready");

    // Trigger Worker crash and verify rejected ui-12 is NEVER mounted on restarted Worker
    workers[0].onerror?.({ message: "boom" });
    await new Promise((r) => setTimeout(r, 40));
    const remounted12 = posted.filter((p) => p.workerIdx === 1 && p.req.blockId === "ui-12");
    assert.equal(remounted12.length, 0, "quota-rejected block must not be remounted on restart");

    sub13.unsubscribe();
    sub14.unsubscribe();
    for (let i = 1; i < subs.length; i++) subs[i].unsubscribe();
  } finally {
    host.dispose();
  }
});

test("RuntimeHost watchdog covers pre-started hangs and post-finished crashes by falling back to inFlight attribution, and advances runtimeEpoch on restart", async () => {
  const workers = [];
  const snapshots = new Map();
  const host = new IntelligentUIRuntimeHost({
    watchdogMs: 35,
    maxRestartsPerWindow: 2,
    createWorker: () => {
      const w = {
        onmessage: null,
        onerror: null,
        terminated: false,
        postMessage(req) {
          if (req.blockId === "ui-hang-before-started") {
            // Hang without ever emitting `started`!
            return;
          }
          if (req.blockId === "ui-crash-after-finished") {
            queueMicrotask(() => {
              this.onmessage?.({ data: { type: "started", requestId: req.requestId, scopeId: req.scopeId, blockId: req.blockId, instanceId: req.instanceId, phase: "render" } });
              this.onmessage?.({ data: { type: "finished", requestId: req.requestId, scopeId: req.scopeId, blockId: req.blockId, instanceId: req.instanceId, phase: "render" } });
              // Crash after `finished` before `done`
              this.onerror?.({ message: "validateTree crash" });
            });
            return;
          }
          queueMicrotask(() => {
            if (this.terminated) return;
            if (req.type === "mount") {
              this.onmessage?.({ data: { type: "started", requestId: req.requestId, scopeId: req.scopeId, blockId: req.blockId, instanceId: req.instanceId, phase: "render" } });
              this.onmessage?.({
                data: {
                  type: "render",
                  requestId: req.requestId,
                  scopeId: req.scopeId,
                  blockId: req.blockId,
                  instanceId: req.instanceId,
                  stateVersion: 1,
                  tree: { type: "Text", props: {}, children: ["healthy"] },
                  scopeValues: { ok: true },
                },
              });
              this.onmessage?.({ data: { type: "finished", requestId: req.requestId, scopeId: req.scopeId, blockId: req.blockId, instanceId: req.instanceId, phase: "render" } });
            }
            this.onmessage?.({ data: { type: "done", requestId: req.requestId, ok: true } });
          });
        },
        terminate() {
          this.terminated = true;
        },
      };
      workers.push(w);
      queueMicrotask(() => w.onmessage?.({ data: { type: "ready" } }));
      return w;
    },
  });

  try {
    const subGood = host.subscribe("s", "ui-good", "src", (s) => snapshots.set("ui-good", s));
    await new Promise((r) => setTimeout(r, 20));
    const initialEpoch = snapshots.get("ui-good").runtimeEpoch;
    assert.equal(snapshots.get("ui-good").status, "ready");

    // 1. Pre-started hang should trip watchdog, circuit-break ONLY the bad block, and advance runtimeEpoch on healthy block
    const subHang = host.subscribe("s", "ui-hang-before-started", "bad1", (s) => snapshots.set("ui-hang", s));
    await new Promise((r) => setTimeout(r, 80));
    assert.equal(snapshots.get("ui-hang")?.status, "circuit_broken");
    assert.equal(snapshots.get("ui-good")?.status, "ready");
    assert.ok(snapshots.get("ui-good").runtimeEpoch > initialEpoch, "runtimeEpoch must advance after restart");
    assert.equal(host.isUnsupported(), false);

    // 2. Post-finished crash should attribute to inFlight and circuit-break ONLY the bad block
    const epochAfterHang = snapshots.get("ui-good").runtimeEpoch;
    const subCrash = host.subscribe("s", "ui-crash-after-finished", "bad2", (s) => snapshots.set("ui-crash", s));
    await new Promise((r) => setTimeout(r, 80));
    assert.equal(snapshots.get("ui-crash")?.status, "circuit_broken");
    assert.equal(snapshots.get("ui-good")?.status, "ready");
    assert.ok(snapshots.get("ui-good").runtimeEpoch > epochAfterHang);
    assert.equal(host.isUnsupported(), false, "single bad blocks must not disable runtime globally");

    subGood.unsubscribe();
    subHang.unsubscribe();
    subCrash.unsubscribe();
  } finally {
    host.dispose();
  }
});

test("RuntimeHost reclaims empty scopes immediately on unmount and bounds inactive scope count via maxCachedScopes", async () => {
  const sent = [];
  const host = new IntelligentUIRuntimeHost({
    maxCachedScopes: 2,
    createWorker: () => {
      const w = {
        onmessage: null,
        onerror: null,
        terminated: false,
        postMessage(req) {
          sent.push(req);
          queueMicrotask(() => {
            if (this.terminated) return;
            if (req.type === "mount") {
              const scopeValues = req.scopeId === "empty-scope" ? {} : { k: req.scopeId };
              this.onmessage?.({
                data: {
                  type: "render",
                  requestId: req.requestId,
                  scopeId: req.scopeId,
                  blockId: req.blockId,
                  instanceId: req.instanceId,
                  stateVersion: 1,
                  tree: { type: "Text", props: {}, children: ["ok"] },
                  scopeValues,
                },
              });
            }
            this.onmessage?.({ data: { type: "done", requestId: req.requestId, ok: true } });
          });
        },
        terminate() {
          this.terminated = true;
        },
      };
      queueMicrotask(() => w.onmessage?.({ data: { type: "ready" } }));
      return w;
    },
  });

  try {
    // Empty scope should be disposed immediately on last block unmount without stateResetNotice
    const subEmpty = host.subscribe("empty-scope", "ui-0", "src", () => {});
    await new Promise((r) => setTimeout(r, 20));
    subEmpty.unsubscribe();
    await new Promise((r) => setTimeout(r, 20));
    assert.ok(
      sent.some((m) => m.type === "disposeScope" && m.scopeId === "empty-scope"),
      "empty scope should be disposed immediately on unmount",
    );

    // Three stateful scopes with maxCachedScopes=2 should evict the oldest inactive scope
    const s1 = host.subscribe("state-1", "ui-0", "src", () => {});
    await new Promise((r) => setTimeout(r, 15));
    s1.unsubscribe();
    const s2 = host.subscribe("state-2", "ui-0", "src", () => {});
    await new Promise((r) => setTimeout(r, 15));
    s2.unsubscribe();
    const s3 = host.subscribe("state-3", "ui-0", "src", () => {});
    await new Promise((r) => setTimeout(r, 20));
    assert.ok(
      sent.some((m) => m.type === "disposeScope" && m.scopeId === "state-1"),
      "oldest inactive scope should be evicted when exceeding maxCachedScopes",
    );
    s3.unsubscribe();
  } finally {
    host.dispose();
  }
});

test("事件抛错或软超时时，setter 写入不影响同 scope 兄弟块", async () => {
  const QuickJS = await loadQuickJS();
  for (const failure of ['throw new Error("abort")', 'while (true) {}']) {
    const events = [];
    const core = new IntelligentUISandboxCore(QuickJS, (msg) => events.push(msg));
    try {
      core.handleRequest({
        type: "mount", requestId: 1, scopeId: "rollback", blockId: "writer", instanceId: "writer",
        source: `export default function App() {
          const [value, setValue] = useValue("value", 10);
          return <Button label={String(value)} onClick={() => { setValue(999); ${failure}; }} />;
        }`,
      });
      const first = events.find((event) => event.type === "render");
      core.handleRequest({
        type: "event", requestId: 2, scopeId: "rollback", blockId: "writer", instanceId: "writer",
        handlerId: first.tree.props.onClick.__iui_handler__, eventSeq: 1, args: [],
      });
      const error = events.find((event) => event.type === "error" && event.phase === "event");
      assert.ok(error);
      assert.match(error.message, /abort|timed out/i);
      core.handleRequest({
        type: "mount", requestId: 3, scopeId: "rollback", blockId: "reader", instanceId: "reader",
        source: 'export default function App() { const [value] = useValue("value", 0); return <Text>{value}</Text>; }',
      });
      const reader = events.find((event) => event.type === "render" && event.blockId === "reader");
      assert.deepEqual(reader.scopeValues, { value: 10 });
      assert.equal(reader.stateVersion, first.stateVersion);
      assert.deepEqual(reader.tree.children, [10]);
    } finally {
      core.disposeAll();
    }
  }
});

test("QuickJS sandbox rolls back defaultValue read via functional setter during a failed event", async () => {
  const QuickJS = await loadQuickJS();
  const events = [];
  const core = new IntelligentUISandboxCore(QuickJS, (msg) => events.push(msg));
  try {
    core.handleRequest({
      type: "mount",
      requestId: 1,
      scopeId: "tx-fn-scope",
      blockId: "ui-0",
      instanceId: "inst-1",
      source: `
        export default function App() {
          const [a, setA] = useValue("a", 1);
          return (
            <Button label={String(a)} onClick={() => {
              const [, setFresh] = useValue("freshKey", 42);
              setFresh((prev) => prev + 1);
              throw new Error("abort");
            }} />
          );
        }
      `,
    });
    const first = events.find((e) => e.type === "render");
    const hid = first.tree.props.onClick.__iui_handler__;
    events.length = 0;
    core.handleRequest({
      type: "event",
      requestId: 2,
      scopeId: "tx-fn-scope",
      blockId: "ui-0",
      instanceId: "inst-1",
      handlerId: hid,
      eventSeq: 1,
      args: [],
    });
    assert.ok(events.find((e) => e.type === "error" && e.phase === "event"));

    // Verify "freshKey" was NOT leaked into scope state
    events.length = 0;
    core.handleRequest({
      type: "mount",
      requestId: 3,
      scopeId: "tx-fn-scope",
      blockId: "ui-1",
      instanceId: "inst-2",
      source: `export default function Check() { const [v] = useValue("freshKey", "default"); return <Text>{v}</Text>; }`,
    });
    const checkRender = events.find((e) => e.type === "render" && e.blockId === "ui-1");
    assert.equal(checkRender.tree.children[0], "default");
  } finally {
    core.disposeAll();
  }
});
