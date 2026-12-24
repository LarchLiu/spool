import assert from "node:assert/strict";
import test from "node:test";
import { performance } from "node:perf_hooks";
import { fileURLToPath } from "node:url";
import { build } from "vite";
import { parser } from "@lezer/javascript";
import { getQuickJS } from "quickjs-emscripten";
import { extractStreamingPrefix } from "../src/intelligent-ui/stream-prefix.ts";
import { transpileIntelligentUI } from "../src/intelligent-ui/transpiler.ts";
import { IntelligentUISandboxCore } from "../src/intelligent-ui/sandbox-core.ts";
import { QUOTAS } from "../src/intelligent-ui/protocol.ts";

const tsxParser = parser.configure({ dialect: "ts jsx" });

function preview(input, expectedHead, expectedSource) {
  const before = input;
  const result = extractStreamingPrefix(input);
  assert.ok(result, JSON.stringify(input));
  assert.equal(input, before);
  assert.ok(
    input.startsWith(result.head),
    "head must be a real original prefix",
  );
  assert.ok(result.source.startsWith(result.head));
  assert.equal(transpileIntelligentUI(result.source).ok, true, result.source);
  if (expectedHead !== undefined) assert.equal(result.head, expectedHead);
  if (expectedSource !== undefined) assert.equal(result.source, expectedSource);
  return result;
}

async function mount(source) {
  const events = [];
  const core = new IntelligentUISandboxCore(await getQuickJS(), (event) =>
    events.push(event),
  );
  try {
    core.handleRequest({
      type: "mount",
      requestId: 1,
      scopeId: "stream-prefix",
      blockId: "preview",
      instanceId: "instance",
      source,
    });
    const error = events.find((event) => event.type === "error");
    assert.equal(error, undefined, JSON.stringify(error));
    const rendered = events.find((event) => event.type === "render");
    assert.ok(rendered, JSON.stringify(events));
    return { core, events, rendered };
  } catch (error) {
    core.disposeAll();
    throw error;
  }
}

const declaration = "export default function Panel() { return (";
test("逐级保留完整子节点、文本、表达式并仅补外层 JSX 和 return 结构", () => {
  const steps = [
    ["<Stack>", null],
    ["<Stack><Row>", null],
    ["<Stack><Row><Text>", null],
    ["<Stack><Row><Text>正在", "</Text></Row></Stack>)\n}"],
    ["<Stack><Row><Text>正在</Text>", "</Row></Stack>)\n}"],
    ["<Stack><Row><Text>正在</Text><Badge />", "</Row></Stack>)\n}"],
    ["<Stack><Row><Text>正在</Text><Badge /></Row>", "</Stack>)\n}"],
    ["<Stack><Row><Text>正在</Text><Badge /></Row>{2 + 3}", "</Stack>)\n}"],
  ];
  let previousHead = "";
  for (const [body, suffix] of steps) {
    const source = declaration + body;
    if (suffix === null) {
      assert.equal(extractStreamingPrefix(source), null, source);
    } else {
      const result = preview(source, source, source + suffix);
      assert.ok(result.head.startsWith(previousHead));
      previousHead = result.head;
    }
  }
});

test("支持裸 JSX、Fragment、具名/匿名默认函数及两类默认箭头", () => {
  const cases = [
    ["<Stack><Text>hi", "</Text></Stack>"],
    ["<><Text>hi</Text>", "</>"],
    ["export default function Named() { return <Text>hi", "</Text>\n}"],
    ["export default function () { return <Text>hi", "</Text>\n}"],
    ["export default () => <Text>hi", "</Text>"],
    ["export default () => (<Text>hi", "</Text>)"],
    ["export default () => { return (<Text>hi", "</Text>)\n}"],
    [
      "export default function T<V extends string>() { return (((<>hi",
      "</>)))\n}",
    ],
  ];
  for (const [source, suffix] of cases)
    preview(source, source, source + suffix);
});

test("没有完成节点、只有注释或空容器时不预览", () => {
  for (const source of [
    "",
    " \r\n ",
    "/* <Text>fake</Text> */",
    "export default function View() {",
    "export default function View() { const title = 'done';",
    "export default function View() { return (",
    "export default () => <Stack>",
    "export default () => <Stack>\r\n  <Row>",
    "<>",
    "<Stack>{/* complete comment */}",
    "<Stack>{}",
    '<Stack><Button label="not complete',
    "<Stack>{value +",
    "<Stack>{(() => <Text>hidden</Text>)()",
    "<Stack><Text value={<Text>attribute only</Text>}",
  ]) {
    assert.equal(extractStreamingPrefix(source), null, source);
  }
});

test("尾部半截标签、属性、字符串、handler 和表达式整体舍弃", () => {
  const head = "export default () => <Stack><Text>ready</Text>";
  for (const tail of [
    "<",
    "<Button",
    "<Button ",
    "<Button label=",
    '<Button label="partial',
    "<Button label={'partial",
    "<Button onClick={",
    "<Button onClick={() => {",
    "<Button onClick={() => { const x = '<Text>fake</Text>';",
    "<Button onClick={() => { return <Text>not a child</Text>",
    "<Button {...props",
    "<Button value={items.map((x) => <Text>{x}</Text>)",
    "{",
    "{items.map((x) => <Text>{x}</Text>)",
    "{ready && <Text>not yet complete</Text>",
    '{"unfinished',
    "{`template ${1 + 2}",
    "{/* incomplete",
    "</Sta",
  ]) {
    preview(head + tail, head, head + "</Stack>");
  }
});

test("完整表达式和交互 handler 原样保留且沙箱事件可执行", async () => {
  const head = `export default function Counter() {
    const [value, setValue] = useValue("stream-count", 0);
    return <Stack><Text>{value}</Text><Button label="increment" onClick={() => { setValue(value + 1); }} />`;
  const result = preview(
    head + '<Input label="partial',
    head,
    head + "</Stack>\n}",
  );
  const { core, events, rendered } = await mount(result.source);
  try {
    assert.deepEqual(rendered.tree.children[0].children, [0]);
    const handler = rendered.tree.children[1].props.onClick.__iui_handler__;
    assert.equal(typeof handler, "string");
    core.handleRequest({
      type: "event",
      requestId: 2,
      scopeId: "stream-prefix",
      blockId: "preview",
      instanceId: "instance",
      handlerId: handler,
      eventSeq: 1,
      args: [],
    });
    assert.equal(
      events.some((event) => event.type === "error"),
      false,
    );
    const updated = events.filter((event) => event.type === "render").at(-1);
    assert.deepEqual(updated.tree.children[0].children, [1]);
  } finally {
    core.disposeAll();
  }
});

test("默认组件内完整声明、前置声明和 helper 均保留", async () => {
  const head = `const base: number = 2;
function helper(value: number) { return value * base; }
export default function View<T = string>() {
  function nested() { return <Text>helper child</Text>; }
  const identity = <V,>(value: V): V => value;
  const value = identity(helper(3));
  return (<Stack><Text>{value}</Text>`;
  const result = preview(head, head, head + "</Stack>)\n}");
  const mounted = await mount(result.source);
  try {
    assert.deepEqual(mounted.rendered.tree.children[0].children, [6]);
  } finally {
    mounted.core.disposeAll();
  }
  const tailDeclarations =
    "export default function A() { return (<Text>ok</Text>); const x: number = 1; function helper() { return x; }";
  preview(tailDeclarations, tailDeclarations, tailDeclarations + "\n}");
});

test("只选择默认组件直接返回，不选择 helper、分支、回调或调用表达式", () => {
  for (const source of [
    "function Helper() { return <Text>helper</Text>",
    "const Helper = () => <Stack><Text>helper</Text>",
    "function Helper() { return <Text>helper</Text>; } export default function Main() {",
    "export default function Main() { function Helper() { return <Text>helper</Text>; }",
    "export default function Main() { const helper = () => <Text>helper</Text>;",
    "export default function Main() { if (flag) return <Stack><Text>branch</Text>",
    "export default function Main() { { return <Stack><Text>nested block</Text>",
    "export default function Main() { return items.map(() => <Stack><Text>callback</Text>",
    "export default () => flag && <Stack><Text>conditional</Text>",
    "export default () => flag ? <Stack><Text>conditional</Text>",
    "export default function Main() { return Helper(); } function Helper() { return <Text>helper</Text>",
    "export default Helper; function Helper() { return <Text>helper</Text>",
    "export default <Stack><Text>not a component return</Text>",
    "export default function Main() { return\n<Text>not returned</Text>",
    "export default function Main() { return /* newline\n */ <Text>not returned</Text>",
    "export default class View { render() { return <Text>method</Text>",
  ]) {
    assert.equal(extractStreamingPrefix(source), null, source);
  }
});

test("前面存在语法错误时拒绝，不越过错误去选后续 JSX", () => {
  for (const source of [
    "const broken = ; export default () => <Stack><Text>later</Text>",
    "export default function A( { return <Text>later</Text>",
    "export default function A() { const broken = ; return <Text>later</Text>",
    "export default function A() { const f = () => { broken + ; }; return <Text>later</Text>",
    "export default function A() { const quote = 'unterminated\n; return <Text>later</Text>",
    "export default () => <Stack>{value + }<Text>later</Text>",
    "export default () => <Stack><Button value={value + } /><Text>later</Text>",
    "<Stack><Text>broken</Row><Text>later</Text>",
    "<Stack><Text>broken</Text></Wrong>",
    "<><Text>broken</Text></Stack>",
  ]) {
    assert.equal(extractStreamingPrefix(source), null, source);
  }
  // An earlier safe child may be used, but the damaged expression and every
  // later recovered sibling must be excluded together.
  const head = "<Stack><Text>before</Text>";
  preview(head + "{value + }<Text>later</Text>", head, head + "</Stack>");
});

test("候选沿用现有转译器的 import/export 禁令", () => {
  for (const prefix of [
    'import "package"; ',
    'import value from "package"; ',
    'import type { Value } from "package"; ',
    'type Value = import("package").Value; ',
    "const meta = import.meta; ",
    "export const value = 1; ",
    "export type Value = number; ",
    'export * from "package"; ',
    "export default function Old() {} ",
  ]) {
    const source = prefix + "export default () => <Stack><Text>later</Text>";
    assert.equal(extractStreamingPrefix(source), null, source);
  }
  for (const content of [
    'import("package")',
    "import.meta.url",
    '`outer ${import("package")}`',
    '(() => import("package"))()',
  ]) {
    assert.equal(
      extractStreamingPrefix(`<Stack><Text>{${content}}</Text>`),
      null,
    );
  }
  assert.equal(
    extractStreamingPrefix(
      '<Stack><Button onClick={() => import("package")} />',
    ),
    null,
  );
  for (const tail of [' import "package";', " export const x = 1;"]) {
    assert.equal(
      extractStreamingPrefix("export default () => <Text>hi</Text>;" + tail),
      null,
    );
  }
});

test("注释、字符串、正则、模板、泛型中的伪结构不参与补全", async () => {
  const head = `/* import "ignore"; export default () => <Fake> */
// return <NotAComponent> {
export /* comment */ default function Typed<T extends { label: string }>() {
  const text = "</Stack> } ) return import('not a module')";
  const template = \`<Fake> \${\`inner \${1 + 2}\`} </Fake>\`;
  const pattern = /<\\/Stack>|[{}]/.source;
  return /* preserve */ (<Stack>{/* JSX comment with <Tags> and } */}<Text>{template}</Text>{text}{pattern}`;
  const result = preview(
    head + '<Text title="partial',
    head,
    head + "</Stack>)\n}",
  );
  const mounted = await mount(result.source);
  try {
    assert.deepEqual(mounted.rendered.tree.children[0].children, [
      "<Fake> inner 3 </Fake>",
    ]);
  } finally {
    mounted.core.disposeAll();
  }
  const withEmpty = "<Stack>{ /* empty */ }{}<Text>visible</Text>";
  preview(withEmpty, withEmpty, withEmpty + "</Stack>");
  const withLineComment = "<Stack>{// comment\r\n}<Text>visible</Text>";
  preview(withLineComment, withLineComment, withLineComment + "</Stack>");
});

test("完整源码及 unicode/CRLF 的连续原文 head 完全不改写", () => {
  const head =
    "\ufeff  /* 中文 😀 */\r\nexport default function 视图() {\r\n  const 标题 = '你好🧵';\r\n  return (\r\n    <Stack><Text>{标题}</Text>";
  const input = head + '<Button label="尚未';
  const result = preview(input, head, head + "</Stack>)\n}");
  assert.ok(input.startsWith(result.head));
  assert.equal(result.head.charCodeAt(0), 0xfeff);
  for (const source of [
    "  <Text>完整</Text>\r\n",
    "/* comment */ <> <Text>完整</Text> </>\n",
    "export default function A() { return (<Text>完整</Text>); }\n",
    "export default () => <Text>完整</Text>;\n",
    "export default () => { return <Text>完整</Text>; };\n",
    "<Stack>{/* JSX comment */}<Text>完整</Text></Stack>",
  ]) {
    preview(source, source, source);
  }
});

test("64 KiB 按 UTF-8 字节限制，并校验合成闭合后的配额", () => {
  const start = "<Text>";
  const close = "</Text>";
  const exact =
    start + "a".repeat(QUOTAS.MAX_SOURCE_BYTES - start.length - close.length);
  preview(exact, exact, exact + close);
  assert.equal(extractStreamingPrefix(exact + "a"), null);
  assert.equal(
    extractStreamingPrefix("<Text>" + "a".repeat(QUOTAS.MAX_SOURCE_BYTES)),
    null,
  );
  assert.equal(
    extractStreamingPrefix("<Text>" + "中".repeat(QUOTAS.MAX_SOURCE_BYTES / 2)),
    null,
  );
});

test("大量完整兄弟节点和尾部截断保持有界工作量", { timeout: 10_000 }, () => {
  const head = "export default () => <Stack>" + "<Text>x</Text>".repeat(3_000);
  assert.ok(Buffer.byteLength(head) < QUOTAS.MAX_SOURCE_BYTES);
  const started = performance.now();
  preview(head + "<Button onClick={() => {", head, head + "</Stack>");
  assert.ok(
    performance.now() - started < 8_000,
    "one bounded parse pass, not one parse per character",
  );
});

test("所有截断点只产生可完整解析且可转译的候选", () => {
  const original = `export default function View() {
    const label: string = "中文 😀";
    return (<Stack><Text>{label}</Text><Row><Button label="go" onClick={() => { const text = "} </Stack>"; return text; }} /><Text>{[1, 2].map(n => String(n)).join(",")}</Text></Row></Stack>);
  }`;
  for (let i = 0; i <= original.length; i++) {
    const partial = original.slice(0, i);
    const result = extractStreamingPrefix(partial);
    if (!result) continue;
    assert.ok(partial.startsWith(result.head));
    assert.ok(result.source.startsWith(result.head));
    assert.equal(
      transpileIntelligentUI(result.source).ok,
      true,
      `${i}: ${result.source}`,
    );
    let errors = 0;
    tsxParser.parse(result.source).iterate({
      enter(node) {
        if (node.type.isError) errors++;
      },
    });
    assert.equal(errors, 0, `${i}: ${result.source}`);
  }
});

test("提取器可打包为无外部依赖浏览器 ESM", async () => {
  const bundle = await build({
    configFile: false,
    root: fileURLToPath(new URL("../", import.meta.url)),
    logLevel: "silent",
    build: {
      write: false,
      minify: false,
      target: "es2022",
      rollupOptions: {
        input: fileURLToPath(
          new URL("../src/intelligent-ui/stream-prefix.ts", import.meta.url),
        ),
        preserveEntrySignatures: "strict",
      },
    },
  });
  const entry = bundle.output.find(
    (output) => output.type === "chunk" && output.isEntry,
  );
  assert.ok(entry);
  assert.deepEqual(entry.imports, []);
  assert.deepEqual(entry.dynamicImports, []);
  const compiled = await import(
    `data:text/javascript;base64,${Buffer.from(entry.code).toString("base64")}`
  );
  const source = "export default () => <Stack><Text>browser</Text>";
  assert.equal(
    compiled.extractStreamingPrefix(source).source,
    source + "</Stack>",
  );
});
