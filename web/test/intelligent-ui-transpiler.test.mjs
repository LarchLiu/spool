import assert from "node:assert/strict";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { getQuickJS } from "quickjs-emscripten";
import { build } from "vite";
import { IntelligentUISandboxCore } from "../src/intelligent-ui/sandbox-core.ts";
import { transpileIntelligentUI } from "../src/intelligent-ui/transpiler.ts";

async function mount(source) {
  const events = [];
  const core = new IntelligentUISandboxCore(await getQuickJS(), (event) =>
    events.push(event),
  );
  try {
    core.handleRequest({
      type: "mount",
      requestId: 1,
      scopeId: "transpiler",
      blockId: "ui-0",
      instanceId: "instance-0",
      source,
    });
    return events;
  } finally {
    core.disposeAll();
  }
}

async function render(source) {
  const result = transpileIntelligentUI(source);
  assert.equal(result.ok, true, result.error);
  const events = await mount(source);
  assert.equal(
    events.some((event) => event.type === "error"),
    false,
    JSON.stringify(events),
  );
  const rendered = events.find((event) => event.type === "render");
  assert.ok(rendered, JSON.stringify(events));
  return rendered.tree;
}

test("注释、字符串、模板文本和 JSX 文本中的模块关键字保持原样", async () => {
  const tree = await render(`
    // import "忽略"; export const ignored = 1;
    /* export default function Old() {} */
    export /* 保留关键字间注释的合法语法 */ default function Report() {
      const text: string = \`import x from "模板"; export const x = 1; \${\`嵌套 export\`}\`;
      const quoted = "export default; import('字符串')";
      return <Text>{/* import("注释") */}import 数据 export CSV{text}{quoted}</Text>;
    }
  `);
  assert.equal(tree.type, "Text");
  assert.deepEqual(tree.children, [
    "import 数据 export CSV",
    'import x from "模板"; export const x = 1; 嵌套 export',
    "export default; import('字符串')",
  ]);
});

test("前置注释后的简写 JSX 与片段可执行", async () => {
  const tree = await render(`
    /* export default old; import "注释"; */
    // export const ignored = 1;
    <><Text>import 导入</Text><Text>export 导出</Text></>
  `);
  assert.equal(tree.type, "Stack");
  assert.deepEqual(
    tree.children.map((child) => child.children[0]),
    ["import 导入", "export 导出"],
  );
});

test("正则字面量与除法运算不误报模块语法", async () => {
  const tree = await render(String.raw`
    export default function RegexView() {
      let matched = false;
      if (true) /import\("x"\)|export\s+const/.test('import("x")') && (matched = true);
      const ratio = ({ value: 12 }).value / 3 / 2;
      const afterObject = { valueOf() { return 12; } } / 3 / 2;
      const names = /[i/]mport|export/gi.test("export");
      return <Text>{String(matched) + ":" + ratio + ":" + afterObject + ":" + names}</Text>;
    }
  `);
  assert.deepEqual(tree.children, ["true:2:2:true"]);
});

test("import/export 对象方法、类成员、属性访问及 TS 成员名称均合法", async () => {
  const tree = await render(`
    interface ModuleNames { import(): string; export: string }
    export default function Members() {
      const methods = {
        import() { return "导入"; },
        export() { return "导出"; },
        get meta() { return { import: { meta: "元数据" } }; },
      };
      class Names {
        #import = { meta: "私有" };
        import() { return this.#import.meta; }
        export = "字段";
      }
      const instance = new Names();
      return <Text>{[
        methods.import(), methods?.export(), methods.meta.import.meta,
        instance.import(), instance.export,
      ].join(":")}</Text>;
    }
  `);
  assert.deepEqual(tree.children, ["导入:导出:元数据:私有:字段"]);
});

test("具名 default 函数组件保留声明绑定并支持 TS 泛型", async () => {
  const tree = await render(`
    const title: string = "组件";
    export default function Named<T = string>() {
      return helper(title);
    }
    function helper(value: string) {
      return <Text>{Named.name + ":" + value}</Text>;
    }
  `);
  assert.deepEqual(tree.children, ["Named:组件"]);

  for (const source of [
    "export default function () { return <Text>匿名</Text>; }",
    "export default () => <Text>箭头</Text>;",
    "export default <Text>节点</Text>;",
  ]) {
    assert.equal((await render(source)).type, "Text");
  }
});

const rejectedSources = [
  ['import value from "包"; export default () => <Text />;', /import/i],
  ['import "包"; export default () => <Text />;', /import/i],
  [
    'import type { Value } from "包"; export default () => <Text />;',
    /import/i,
  ],
  [
    'type Value = import("包").Value; export default () => <Text />;',
    /import/i,
  ],
  [
    "export const value = 1; export default () => <Text />;",
    /only export default/i,
  ],
  [
    "export type Value = string; export default () => <Text />;",
    /only export default/i,
  ],
  [
    "const value = 1; export { value }; export default () => <Text />;",
    /only export default/i,
  ],
  [
    'export * from "包"; export default () => <Text />;',
    /only export default/i,
  ],
  ['export { default } from "包";', /only export default/i],
  ["export default 1; export default 2;", /multiple export default/i],
  ['export default () => import("包");', /dynamic import/i],
  [
    'export default () => <Button onClick={() => import /* 间隔 */ ("包")} />;',
    /dynamic import/i,
  ],
  ['<Text>{import("包")}</Text>', /dynamic import/i],
  [
    'export default () => <Text>{`文本 ${import("包")}`}</Text>;',
    /dynamic import/i,
  ],
  [
    'export default () => <Text>{`外层 ${`内层 ${import("包")}`}`}</Text>;',
    /dynamic import/i,
  ],
  [
    "export default () => <Text>{import /* 间隔 */ .meta.url}</Text>;",
    /import\.meta/i,
  ],
  ["<Text>{import.meta.url}</Text>", /import\.meta/i],
];

for (const [source, expectedError] of rejectedSources) {
  test(`拒绝真正模块语法 ${source}`, () => {
    const result = transpileIntelligentUI(source);
    assert.equal(result.ok, false);
    assert.equal(result.code, undefined);
    assert.match(result.error, expectedError);
  });
}

test("只有注释、无默认导出或不完整 JSX 时返回转译错误", () => {
  for (const source of [
    "",
    " /* import x */ // export default\n",
    "const value = 1;",
    "<Text>",
  ]) {
    assert.equal(transpileIntelligentUI(source).ok, false, source);
  }
});

test("沙箱在挂载时拒绝事件中的动态 import，而非等到事件触发", async () => {
  const events = await mount(`
    export default function Unsafe() {
      return <Button label="加载" onClick={() => import("包")} />;
    }
  `);
  assert.equal(
    events.some((event) => event.type === "render"),
    false,
  );
  const error = events.find((event) => event.type === "error");
  assert.ok(error);
  assert.match(error.message, /dynamic import/i);
});

test("转译器及 Sucrase 内部解析器可打包为无外部依赖的浏览器 ESM", async () => {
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
          new URL("../src/intelligent-ui/transpiler.ts", import.meta.url),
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
  assert.equal(
    compiled.transpileIntelligentUI("/* 前置注释 */ <Text>export 文本</Text>")
      .ok,
    true,
  );
  assert.equal(
    compiled.transpileIntelligentUI('export default () => import("包");').ok,
    false,
  );
});
