import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { renderToStaticMarkup } from "react-dom/server";
import { getQuickJS } from "quickjs-emscripten";
import { renderVNode } from "../src/intelligent-ui/components.tsx";
import {
  normalizeRadioOptions,
  QUOTAS,
  validateTree,
} from "../src/intelligent-ui/protocol.ts";
import {
  boundedInteger,
  normalizeCheckedValues,
  numberBounds,
  parseNumberDraft,
  stepNumber,
  textareaLimit,
} from "../src/intelligent-ui/form-values.ts";
import { IntelligentUISandboxCore } from "../src/intelligent-ui/sandbox-core.ts";

const handler = { __iui_handler__: "form-handler" };
const node = (type, props = {}, children = []) => ({ type, props, children });
const render = (tree, locale = "en") =>
  renderToStaticMarkup(
    renderVNode(tree, { dispatch: () => 1, lastAckSeq: 0, locale }),
  );
const find = (tree, type) =>
  tree && typeof tree === "object"
    ? tree.type === type
      ? tree
      : tree.children?.map((child) => find(child, type)).find(Boolean)
    : undefined;

test("CheckboxGroup normalizes an ordered unique selection, caps options and preserves removals at its limit", () => {
  const options = normalizeRadioOptions([
    "a",
    { label: "Bee", value: "b" },
    "a",
    null,
    { label: " ", value: "x" },
  ]);
  assert.deepEqual(
    normalizeCheckedValues(["b", "missing", "a", "b", true], options),
    ["a", "b"],
  );
  assert.deepEqual(normalizeCheckedValues("a", options), []);
  const html = render(
    node("CheckboxGroup", {
      label: "Extras",
      options: ["a", "b", "c"],
      value: ["b", "b", "missing"],
      maxSelected: 1,
      onChange: handler,
    }),
  );
  assert.match(html, /role="group"/);
  assert.equal((html.match(/aria-checked="true"/g) ?? []).length, 1);
  assert.equal((html.match(/disabled=""/g) ?? []).length, 2);
  assert.equal(
    (
      render(
        node("CheckboxGroup", {
          options: Array.from({ length: 60 }, (_, i) => `v${i}`),
          onChange: handler,
        }),
      ).match(/role="checkbox"/g) ?? []
    ).length,
    QUOTAS.MAX_CHECKBOX_OPTIONS,
  );
  for (const type of ["CheckboxGroup", "Segmented"])
    assert.match(render(node(type, { options: ["a"] })), /disabled=""/);
});

test("Segmented has bounded radio semantics without panels or a fabricated selection", () => {
  const html = render(
    node("Segmented", {
      label: "Mode",
      value: "missing",
      options: Array.from({ length: 20 }, (_, i) => `v${i}`),
      onChange: handler,
    }),
  );
  assert.equal(
    (html.match(/role="radio"/g) ?? []).length,
    QUOTAS.MAX_SEGMENTED_OPTIONS,
  );
  assert.equal((html.match(/tabindex="0"/g) ?? []).length, 1);
  assert.doesNotMatch(html, /aria-checked="true"|role="tab|tabpanel/);
  assert.match(html, /role="radiogroup"/);
});

test("NumberInput accepts finite decimal/exponent submissions and explicit null, never JavaScript coercion", () => {
  for (const [text, value] of [
    ["", null],
    ["  ", null],
    ["-.5", -0.5],
    ["-0", 0],
    ["+2.", 2],
    ["1.25e2", 125],
    ["1e-2", 0.01],
  ])
    assert.deepEqual(parseNumberDraft(text, {}), { ok: true, value });
  assert.equal(Object.is(parseNumberDraft("-0", {}).value, 0), true);
  assert.equal(stepNumber(0.2, 0.1), 0.3);
  assert.equal(stepNumber(12.345, 0.01), 12.355);
  assert.equal(Object.is(stepNumber(0.1, -0.1), 0), true);
  assert.equal(Number.isFinite(stepNumber(1e308, 1e308)), false);
  for (const text of [
    "-",
    ".",
    "1e",
    "1e-",
    "Infinity",
    "NaN",
    "0xff",
    "1,2",
    "1e400",
    "x".repeat(200),
  ])
    assert.deepEqual(parseNumberDraft(text, {}), { ok: false });
  assert.deepEqual(parseNumberDraft("12.7", { min: 0, max: 10 }), {
    ok: true,
    value: 10,
  });
  assert.deepEqual(parseNumberDraft("-2", { min: 0 }), { ok: true, value: 0 });
  assert.deepEqual(numberBounds(10, 0), {});
  assert.deepEqual(numberBounds(NaN, Infinity), {
    min: undefined,
    max: undefined,
  });
  const html = render(
    node("NumberInput", {
      label: "Price",
      value: 1.25,
      min: 0,
      max: 10,
      step: 0.5,
      onChange: handler,
    }),
  );
  assert.match(html, /role="spinbutton"/);
  assert.match(html, /value="1.25"/);
  assert.match(html, /aria-valuemin="0"/);
  assert.doesNotMatch(html, /type="number"/);
  for (const value of [null, "1", NaN])
    assert.match(
      render(node("NumberInput", { value, onChange: handler })),
      /value=""/,
    );
});

test("Textarea bounds rows and editable text length with names and disabled semantics", () => {
  assert.equal(textareaLimit(Infinity), 8192);
  assert.equal(textareaLimit(99999), 8192);
  assert.equal(textareaLimit(-4), 1);
  assert.equal(boundedInteger(100, 4, 2, 12), 12);
  const html = render(
    node("Textarea", {
      label: "Notes",
      value: "line1\nline2",
      rows: 99,
      maxLength: 20,
      onChange: handler,
    }),
  );
  assert.match(html, /<textarea/);
  assert.match(html, /rows="12"/);
  assert.match(html, /maxLength="20"/);
  assert.match(html, /line1\nline2/);
  assert.match(render(node("Textarea", { value: "readonly" })), /disabled=""/);
  for (const type of ["NumberInput", "Textarea"])
    assert.match(
      render(node(type, { disabled: true, onChange: handler })),
      /disabled=""/,
    );
});

test("all four form primitives have localized names and cannot forward host attributes", () => {
  for (const [locale, names] of [
    [
      "en",
      [
        "Interactive checkbox group",
        "Interactive number input",
        "Interactive text area",
        "Interactive segmented control",
      ],
    ],
    ["zh-CN", ["交互复选组", "交互数字输入", "交互多行输入", "交互分段选择"]],
  ]) {
    for (const [index, type] of [
      "CheckboxGroup",
      "NumberInput",
      "Textarea",
      "Segmented",
    ].entries()) {
      const result = validateTree(
        node(type, {
          options: ["a"],
          style: "position:fixed",
          className: "unsafe",
          href: "javascript:alert(1)",
          onChange: handler,
        }),
      );
      assert.equal(result.ok, true);
      const html = render(result.tree, locale);
      assert.ok(html.includes(names[index]));
      assert.doesNotMatch(html, /position:fixed|unsafe|javascript:/);
    }
  }
});

test("expanded CheckboxGroup and Segmented options share the whole-block budget", () => {
  for (const [type, count] of [
    ["CheckboxGroup", 50],
    ["Segmented", 8],
  ]) {
    const tree = node(
      "Stack",
      {},
      Array.from({ length: 160 }, () =>
        node(type, {
          options: Array.from({ length: count }, (_, i) => `v${i}`),
        }),
      ),
    );
    const result = validateTree(tree);
    assert.equal(result.ok, false);
    assert.equal(result.resource, true);
    assert.match(result.error, /render cost/);
  }
});

test("four production QuickJS form controls share state across blocks, preserve append and reject stale callbacks/errors", async () => {
  const events = [];
  const core = new IntelligentUISandboxCore(await getQuickJS(), (event) =>
    events.push(event),
  );
  const identity = { scopeId: "forms", blockId: "controls", instanceId: "one" };
  let requestId = 0;
  const prefix = `export default function Forms(){const[items,setItems]=useValue('items',[]);const[n,setN]=useValue('n',null);const[text,setText]=useValue('text','');const[mode,setMode]=useValue('mode','a');return <Stack><CheckboxGroup label="Extras" value={items} options={['a','b']} onChange={setItems}/><NumberInput label="Number" value={n} onChange={setN}/><Textarea label="Notes" value={text} onChange={next=>{setText(next);if(next==='bad')throw Error('Rejected notes')}}/><Segmented label="Mode" value={mode} options={['a','b']} onChange={setMode}/>`;
  const send = (type, fields = {}) => {
    events.length = 0;
    core.handleRequest({
      ...identity,
      type,
      requestId: ++requestId,
      ...fields,
    });
  };
  const latest = () =>
    events.findLast(
      (event) => event.type === "render" && event.blockId === "controls",
    );
  try {
    send("mount", { source: prefix, pending: true, revision: 1 });
    let tree = latest().tree;
    const stale = find(tree, "Segmented").props.onChange.__iui_handler__;
    for (const [type, prop, value, seq] of [
      ["CheckboxGroup", "value", ["b"], 1],
      ["NumberInput", "value", 2.5, 2],
      ["Textarea", "value", "first\nsecond", 3],
      ["Segmented", "value", "b", 4],
    ]) {
      send("event", {
        handlerId: find(tree, type).props.onChange.__iui_handler__,
        args: [value],
        eventSeq: seq,
      });
      tree = latest().tree;
      assert.deepEqual(find(tree, type).props[prop], value);
    }
    send("update", {
      source: prefix + "<Text>Done</Text></Stack>}",
      pending: false,
      revision: 2,
    });
    tree = latest().tree;
    assert.equal(find(tree, "Textarea").props.value, "first\nsecond");
    send("event", { handlerId: stale, args: ["a"], eventSeq: 5 });
    assert.equal(
      events.some((event) => event.type === "commit"),
      false,
    );
    send("event", {
      handlerId: find(tree, "Textarea").props.onChange.__iui_handler__,
      args: ["bad"],
      eventSeq: 6,
    });
    assert.ok(events.some((event) => event.type === "error"));
    assert.equal(
      events.some((event) => event.type === "commit"),
      false,
    );
    send("mount", {
      blockId: "reader",
      instanceId: "reader",
      source: `export default function Reader(){const[items]=useValue('items',[]);const[n]=useValue('n',null);const[text]=useValue('text','');return <Text>{JSON.stringify([items,n,text])}</Text>}`,
    });
    assert.equal(
      events.find((event) => event.type === "render").tree.children[0],
      JSON.stringify([["b"], 2.5, "first\nsecond"]),
    );
  } finally {
    core.disposeAll();
  }
});

test("bundled four form examples execute and respond through production QuickJS", async () => {
  const skill = readFileSync(
    new URL("../../skills/intelligent-ui/SKILL.md", import.meta.url),
    "utf8",
  );
  const sources = [
    ...skill.matchAll(/```intelligent-ui\n([\s\S]*?)\n```/g),
  ].map((match) => match[1]);
  const events = [];
  const core = new IntelligentUISandboxCore(await getQuickJS(), (event) =>
    events.push(event),
  );
  let requestId = 0;
  try {
    for (const [name, type, prop, next] of [
      ["MultiChoice", "CheckboxGroup", "value", ["backup"]],
      ["PreciseNumber", "NumberInput", "value", 12.5],
      ["MultilineNote", "Textarea", "value", "first\nsecond"],
      ["ViewMode", "Segmented", "value", "details"],
    ]) {
      const source = sources.find((source) =>
        source.includes(`function ${name}(`),
      );
      assert.ok(source, `${name} example required`);
      const identity = { scopeId: name, blockId: name, instanceId: name };
      events.length = 0;
      core.handleRequest({
        ...identity,
        type: "mount",
        source,
        requestId: ++requestId,
      });
      const tree = events.findLast((event) => event.type === "render")?.tree;
      assert.ok(tree, JSON.stringify(events));
      events.length = 0;
      core.handleRequest({
        ...identity,
        type: "event",
        handlerId: find(tree, type).props.onChange.__iui_handler__,
        args: [next],
        eventSeq: 1,
        requestId: ++requestId,
      });
      assert.equal(
        events.some((event) => event.type === "error"),
        false,
        JSON.stringify(events),
      );
      assert.deepEqual(
        find(events.findLast((event) => event.type === "render").tree, type)
          .props[prop],
        next,
      );
    }
  } finally {
    core.disposeAll();
  }
});
