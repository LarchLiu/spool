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
import { IntelligentUISandboxCore } from "../src/intelligent-ui/sandbox-core.ts";

const handler = { __iui_handler__: "choice-handler" };
const node = (type, props = {}, children = []) => ({ type, props, children });
const render = (tree, locale = "en") =>
  renderToStaticMarkup(
    renderVNode(tree, {
      dispatch: () => 1,
      lastAckSeq: 0,
      locale,
    }),
  );

test("RadioGroup normalizes unique string values, caps valid options and does not invent a selected value", () => {
  assert.deepEqual(
    normalizeRadioOptions([
      null,
      1,
      {},
      "A",
      { value: "b", label: "Bee" },
      { value: "b", label: "Duplicate" },
      { value: "x", label: " " },
      { value: false },
      ["no"],
      "A",
    ]),
    [
      { value: "A", label: "A" },
      { value: "b", label: "Bee" },
    ],
  );
  assert.equal(
    normalizeRadioOptions(Array.from({ length: 60 }, (_, i) => `v${i}`)).length,
    QUOTAS.MAX_RADIO_OPTIONS,
  );
  const html = render(
    node("RadioGroup", {
      label: "Plan",
      value: "missing",
      options: ["a", "b"],
      onChange: handler,
    }),
  );
  assert.match(html, /role="radiogroup"/);
  assert.equal((html.match(/role="radio"/g) ?? []).length, 2);
  assert.doesNotMatch(html, /aria-checked="true"/);
  assert.equal((html.match(/tabindex="0"/g) ?? []).length, 1);
  assert.match(html, /Plan/);
});

test("Checkbox and Switch use boolean checked values, accessible labels and disabled read-only behavior", () => {
  for (const [type, role] of [
    ["Checkbox", "checkbox"],
    ["Switch", "switch"],
  ]) {
    const html = render(
      node(type, { label: "Local option", checked: true, onChange: handler }),
    );
    assert.match(html, new RegExp(`role="${role}"`));
    assert.match(html, /aria-checked="true"/);
    assert.match(html, /Local option/);
    assert.doesNotMatch(html, / disabled/);
    assert.match(
      render(node(type, { checked: "true", onChange: handler })),
      /aria-checked="false"/,
    );
    assert.match(render(node(type, { checked: true })), /disabled=""/);
    assert.match(
      render(node(type, { checked: true, onChange: handler, disabled: true })),
      /disabled=""/,
    );
  }
  assert.match(render(node("RadioGroup", { options: ["a"] })), /disabled=""/);
});

test("choice default names are localized and props never become arbitrary host attributes", () => {
  for (const [locale, names] of [
    [
      "en",
      ["Interactive radio group", "Interactive checkbox", "Interactive switch"],
    ],
    ["zh-CN", ["交互单选组", "交互复选框", "交互开关"]],
  ]) {
    for (const [index, type] of [
      "RadioGroup",
      "Checkbox",
      "Switch",
    ].entries()) {
      const result = validateTree(
        node(type, {
          style: "position:fixed",
          href: "javascript:alert(1)",
          onChange: handler,
          options: ["a"],
        }),
      );
      assert.equal(result.ok, true);
      const html = render(result.tree, locale);
      assert.ok(html.includes(names[index]));
      assert.doesNotMatch(html, /position:fixed|javascript:|onChange=/);
    }
  }
});

test("RadioGroup expanded host controls count toward the whole-block rendering budget", () => {
  const groups = Array.from({ length: 30 }, () =>
    node("RadioGroup", {
      label: "Group",
      options: Array.from({ length: 50 }, (_, i) => `Choice ${i}`),
    }),
  );
  const result = validateTree(node("Stack", {}, groups));
  assert.equal(result.ok, false);
  assert.equal(result.resource, true);
  assert.match(result.error, /render cost/);
});

test("bundled Skill choice examples mount and react to primitive events in production QuickJS", async () => {
  const skill = readFileSync(
    new URL("../../skills/intelligent-ui/SKILL.md", import.meta.url),
    "utf8",
  );
  const examples = [
    ...skill.matchAll(/```intelligent-ui\n([\s\S]*?)\n```/g),
  ].map((match) => match[1]);
  const cases = [
    {
      name: "PlanChoice",
      type: "RadioGroup",
      prop: "value",
      before: "basic",
      next: "pro",
    },
    {
      name: "OptionalService",
      type: "Checkbox",
      prop: "checked",
      before: false,
      next: true,
    },
    {
      name: "DetailToggle",
      type: "Switch",
      prop: "checked",
      before: false,
      next: true,
    },
  ];
  const find = (tree, type) => {
    if (!tree || typeof tree !== "object") return undefined;
    if (tree.type === type) return tree;
    return tree.children?.map((child) => find(child, type)).find(Boolean);
  };
  const events = [];
  const core = new IntelligentUISandboxCore(await getQuickJS(), (event) =>
    events.push(event),
  );
  let requestId = 0;
  try {
    for (const item of cases) {
      const source = examples.find((source) =>
        source.includes(`function ${item.name}(`),
      );
      assert.ok(source, `${item.name} must remain in the bundled Skill`);
      const identity = {
        scopeId: item.name,
        blockId: "example",
        instanceId: "example",
      };
      events.length = 0;
      core.handleRequest({
        ...identity,
        requestId: ++requestId,
        type: "mount",
        source,
      });
      const initial = events.findLast((event) => event.type === "render");
      assert.ok(initial, JSON.stringify(events));
      const control = find(initial.tree, item.type);
      assert.equal(control.props[item.prop], item.before);
      events.length = 0;
      core.handleRequest({
        ...identity,
        requestId: ++requestId,
        type: "event",
        eventSeq: 1,
        handlerId: control.props.onChange.__iui_handler__,
        args: [item.next],
      });
      assert.equal(
        events.some((event) => event.type === "error"),
        false,
        JSON.stringify(events),
      );
      const updated = events.findLast((event) => event.type === "render");
      assert.ok(updated, JSON.stringify(events));
      assert.equal(find(updated.tree, item.type).props[item.prop], item.next);
      assert.notDeepEqual(
        find(initial.tree, "Text"),
        find(updated.tree, "Text"),
      );
    }
  } finally {
    core.disposeAll();
  }
});

test("real QuickJS choices share JSON state, preserve it across streaming append, reject stale callbacks and roll back errors", async () => {
  const events = [];
  const core = new IntelligentUISandboxCore(await getQuickJS(), (event) =>
    events.push(event),
  );
  const identity = {
    scopeId: "choices",
    blockId: "controls",
    instanceId: "instance",
  };
  let requestId = 0;
  const source = `export default function Choices(){
    const [plan,setPlan]=useValue('plan','basic');
    const [checked,setChecked]=useValue('checked',false);
    return <Stack>
      <RadioGroup label="Plan" value={plan} options={['basic','pro']} onChange={setPlan}/>
      <Checkbox label="Backups" checked={checked} onChange={next=>{setChecked(next);if(next && plan==='pro')throw Error('choice rejected');}}/>
      <Switch label="Mirror backups" checked={checked} onChange={setChecked}/>`;
  const send = (type, fields) => {
    events.length = 0;
    core.handleRequest({
      ...identity,
      requestId: ++requestId,
      type,
      ...fields,
    });
  };
  const latest = () =>
    events.findLast(
      (event) => event.type === "render" && event.blockId === "controls",
    );
  try {
    send("mount", { source, pending: true, revision: 1 });
    let tree = latest().tree;
    assert.deepEqual(
      tree.children.map((n) => n.type),
      ["RadioGroup", "Checkbox", "Switch"],
    );
    const firstRadio = tree.children[0].props.onChange.__iui_handler__;
    send("event", {
      handlerId: tree.children[2].props.onChange.__iui_handler__,
      eventSeq: 1,
      args: [true],
    });
    assert.equal(latest().tree.children[1].props.checked, true);
    send("update", {
      source: source + "<Text>Done</Text></Stack>;}",
      pending: false,
      revision: 2,
    });
    tree = latest().tree;
    assert.equal(tree.children[1].props.checked, true);
    send("event", { handlerId: firstRadio, eventSeq: 2, args: ["pro"] });
    assert.ok(
      events.some((event) => event.type === "ack" && event.ackSeq === 2),
    );
    assert.equal(
      events.some((event) => event.type === "commit"),
      false,
    );
    send("event", {
      handlerId: tree.children[0].props.onChange.__iui_handler__,
      eventSeq: 3,
      args: ["pro"],
    });
    tree = latest().tree;
    assert.equal(tree.children[0].props.value, "pro");
    send("event", {
      handlerId: tree.children[2].props.onChange.__iui_handler__,
      eventSeq: 4,
      args: [false],
    });
    tree = latest().tree;
    send("event", {
      handlerId: tree.children[1].props.onChange.__iui_handler__,
      eventSeq: 5,
      args: [true],
    });
    assert.ok(
      events.some(
        (event) =>
          event.type === "error" && /choice rejected/.test(event.message),
      ),
    );
    assert.equal(
      events.some((event) => event.type === "commit"),
      false,
    );
    send("mount", {
      blockId: "reader",
      instanceId: "reader",
      source: `export default function Reader(){const[v]=useValue('checked',false);return <Text>{String(v)}</Text>;}`,
    });
    assert.equal(
      events.find((event) => event.type === "render").tree.children[0],
      "false",
    );
  } finally {
    core.disposeAll();
  }
});
