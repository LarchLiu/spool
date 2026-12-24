import assert from "node:assert/strict";
import test from "node:test";
import { getQuickJS } from "quickjs-emscripten";
import { IntelligentUISandboxCore } from "../src/intelligent-ui/sandbox-core.ts";
import { extractStreamingPrefix } from "../src/intelligent-ui/stream-prefix.ts";
import { transpileIntelligentUI } from "../src/intelligent-ui/transpiler.ts";
import {
  QUOTAS,
  sanitizeJsonValue,
  validateTree,
} from "../src/intelligent-ui/protocol.ts";

const head =
  'export default function App(){const[n,set]=useValue("n",1);return <Stack><Button label={"Count "+n} onClick={()=>set(n+1)}/>';
const close = "</Stack>}";
const rendered = (messages) =>
  messages.findLast((message) => message.type === "render");
const failure = (messages) =>
  messages.find((message) => message.type === "error");
function nodes(tree) {
  return tree && typeof tree === "object"
    ? [tree, ...tree.children.flatMap(nodes)]
    : [];
}
async function sandbox(t) {
  const QuickJS = await getQuickJS();
  const messages = [];
  let created = 0;
  const core = new IntelligentUISandboxCore(
    {
      newRuntime(...args) {
        created++;
        return QuickJS.newRuntime(...args);
      },
    },
    (message) => messages.push(message),
  );
  t.after(() => core.disposeAll());
  let requestId = 0;
  const send = (request) => {
    const from = messages.length;
    core.handleRequest({
      requestId: ++requestId,
      scopeId: "s",
      blockId: "a",
      instanceId: "i",
      ...request,
    });
    const result = messages.slice(from);
    assert.equal(result.at(-1).ok, true, JSON.stringify(result));
    return result;
  };
  return {
    core,
    get created() {
      return created;
    },
    send,
    update(source, pending = true, extra = {}) {
      return send({ type: "update", source, pending, ...extra });
    },
    click(tree, extra = {}) {
      const button = nodes(tree).find((node) => node.type === "Button");
      assert.ok(button);
      return send({
        type: "event",
        handlerId: button.props.onClick.__iui_handler__,
        eventSeq: requestId + 1,
        args: [],
        ...extra,
      });
    },
  };
}

for (const expression of [
  "getLimit()",
  "getQuota()",
  "getExceed()",
  '(()=>{throw new Error("quota exceeded / out of memory / timed out / stack overflow")})()',
  '(()=>{throw {name:"InternalError",message:"out of memory"}})()',
  '(()=>{const error=new Error("out of memory");error.name="InternalError";throw error})()',
  '(()=>{const error=new Error("stack overflow");Object.setPrototypeOf(error,{name:"InternalError"});throw error})()',
]) {
  test(`普通候选异常不按文本熔断，保留旧runtime ${expression}`, async (t) => {
    const s = await sandbox(t);
    const first = rendered(s.update(head));
    const result = s.update(head + `<Text>{${expression}}</Text>`);
    assert.equal(failure(result), undefined, JSON.stringify(result));
    assert.ok(result.some((message) => message.type === "pending"));
    assert.equal(s.core.blocks.size, 1);
    const next = rendered(s.click(first.tree));
    assert.equal(next.scopeValues.n, 2);
  });
}

test("相同失败候选及状态版本只执行一次，半截属性每帧增长不重建runtime", async (t) => {
  const s = await sandbox(t);
  const first = rendered(s.update(head));
  const bad = head + '<Text>{useValue("leak",7)[0]}{getTitle()}</Text>';
  assert.equal(failure(s.update(bad + '<Button label="x')), undefined);
  assert.equal(s.created, 2);
  const old = [...s.core.blocks.values()][0];
  const candidate = old.candidateId;
  for (const tail of ["xx", "xxx", "xxxx"]) {
    const result = s.update(bad + `<Button label="${tail}`);
    assert.ok(result.some((message) => message.type === "pending"));
    assert.equal(
      result.some((message) => message.type === "started"),
      false,
    );
    assert.equal(s.created, 2);
    assert.equal([...s.core.blocks.values()][0].candidateId, candidate);
  }
  const next = rendered(s.click(first.tree));
  assert.deepEqual(next.scopeValues, { n: 2 });
  s.update(bad + '<Button label="xxxxx');
  assert.equal(s.created, 3, "状态版本变化后允许重新验证候选");
});

test("成功source不变跳过正式转译和执行，新候选隔离旧handler身份", async (t) => {
  const s = await sandbox(t);
  const first = rendered(s.update(head));
  const cache = s.core.transpiled.get("s\0a");
  for (const tail of ["x", "xx", "xxx"]) {
    const result = s.update(head + `<Button label="${tail}`);
    assert.equal(
      result.some((message) => message.type === "started"),
      false,
    );
    assert.equal(s.core.transpiled.get("s\0a"), cache);
    assert.equal(s.created, 1);
  }
  const final = rendered(s.update(head + "<Text>{n}</Text>" + close, false));
  assert.ok(final);
  const stale = s.click(first.tree);
  assert.ok(stale.some((message) => message.type === "ack"));
  assert.equal(
    stale.some((message) => message.type === "commit"),
    false,
  );
  assert.equal(rendered(s.click(final.tree)).scopeValues.n, 2);
});

const resourcePrograms = [
  ["软超时", "while(true){}", /timed out/],
  ["真实内存", "new Array(100000000).fill(0);", /out of memory/],
  [
    "真实栈",
    "function recurse(){return recurse()}recurse();",
    /stack overflow/,
  ],
];
for (const [label, program, expected] of resourcePrograms) {
  for (const phase of ["compile", "render", "event"]) {
    test(`${label}在${phase}阶段发hard并立即销毁故障runtime`, async (t) => {
      const s = await sandbox(t);
      const first = rendered(s.update(head));
      let result;
      if (phase === "event") {
        const tree = rendered(
          s.update(
            `export default function App(){const[n,set]=useValue("n",1);return <Button onClick={()=>{set(99);${program}}}/>} `,
            false,
          ),
        );
        assert.ok(tree);
        result = s.click(tree.tree);
      } else {
        const source =
          phase === "compile"
            ? `${program} export default ()=><Text>never</Text>`
            : `export default function App(){${program} return <Text>never</Text>}`;
        result = s.update(source);
      }
      const error = failure(result);
      assert.ok(error, JSON.stringify(result));
      assert.equal(error.hard, true, JSON.stringify(error));
      assert.equal(error.phase, phase);
      assert.match(error.message, expected);
      assert.equal(s.core.blocks.size, 0);
      assert.equal(
        s.click(first.tree).some((message) => message.type === "commit"),
        false,
      );
      const recovered = rendered(s.update(head + close, false));
      assert.equal(
        recovered.scopeValues.n,
        1,
        "未提交事件写入回滚，已提交默认值仍保留",
      );
    });
  }
}

test("事件提交后501节点树校验发hard，故障runtime销毁但scope已提交值保留", async (t) => {
  const s = await sandbox(t);
  const source =
    'export default function App(){const[n,set]=useValue("n",1);return <Stack><Button onClick={()=>set(n+1)}/>{Array(n===1?0:499).fill("x")}';
  const first = rendered(s.update(source));
  const result = s.click(first.tree);
  const error = failure(result);
  assert.equal(error?.hard, true, JSON.stringify(result));
  assert.equal(error.phase, "render");
  assert.match(error.message, /node count/);
  assert.equal(
    result.find((message) => message.type === "commit").scopeValues.n,
    2,
  );
  assert.equal(s.core.blocks.size, 0);
  assert.equal(rendered(s.update(head + close, false)).scopeValues.n, 2);
});

test("同scope联动render资源错误只销毁故障块，保留提交值和其他runtime", async (t) => {
  const s = await sandbox(t);
  const control = rendered(s.update(head));
  const sibling = rendered(
    s.update(
      'export default function Other(){const[n]=useValue("n",1);return <Stack>{Array(n===1?0:500).fill("x")}</Stack>}',
      false,
      { blockId: "b", instanceId: "b" },
    ),
  );
  assert.ok(sibling);
  const result = s.click(control.tree);
  assert.equal(failure(result)?.hard, true);
  assert.equal(failure(result)?.blockId, "b");
  assert.equal(s.core.blocks.size, 1);
  assert.equal(rendered(result).scopeValues.n, 2);
  const next = rendered(s.click(rendered(result).tree));
  assert.equal(next.scopeValues.n, 3);
});

for (const [label, statement] of [
  ["单值字节", 'useValue("big","x".repeat(65536))'],
  ["键数", 'Array.from({length:65},(_,i)=>useValue("k"+i,0))'],
  ["总字节", 'Array.from({length:5},(_,i)=>useValue("k"+i,"x".repeat(60000)))'],
  ["handler", "Array.from({length:65},()=> <Button onClick={()=>{}}/>)"],
]) {
  test(`候选真实${label}配额发hard且默认值不泄露`, async (t) => {
    const s = await sandbox(t);
    s.update(head);
    const result = s.update(
      `export default function App(){return <Stack>{${statement}}</Stack>}`,
    );
    assert.equal(failure(result)?.hard, true, JSON.stringify(result));
    assert.equal(s.core.blocks.size, 0);
    assert.deepEqual(rendered(s.update(head + close, false)).scopeValues, {
      n: 1,
    });
  });
}

test("可被guest捕获的宿主配额异常仍为hard，事件业务quota异常只回滚", async (t) => {
  const s = await sandbox(t);
  const source =
    'export default function App(){const[n,set]=useValue("n",1);return <Button onClick={()=>{set(n+1);try{set("x".repeat(65536))}catch{} }}/>}';
  const first = rendered(s.update(source, false));
  const result = s.click(first.tree);
  assert.equal(failure(result)?.hard, true);
  assert.equal(s.core.blocks.size, 0);
  const business = rendered(
    s.update(
      'export default function App(){const[n,set]=useValue("n",1);return <Button onClick={()=>{set(7);throw new Error("quota exceeded")}}/>}',
      false,
    ),
  );
  const error = failure(s.click(business.tree));
  assert.equal(error.hard, false);
  assert.equal(s.core.blocks.size, 1);
  assert.equal(s.core.scopes.get("s").values.get("n"), 1);
});

test("update携带initialValues恢复快照，只补缺键且不覆盖后续已提交状态", async (t) => {
  const s = await sandbox(t);
  s.update("export default function App(){", true, {
    initialValues: { n: 40 },
  });
  const first = rendered(s.update(head, true, { initialValues: { n: 3 } }));
  assert.equal(first.scopeValues.n, 40);
  const clicked = rendered(s.click(first.tree));
  assert.equal(clicked.scopeValues.n, 41);
  const next = rendered(
    s.update(head + "<Text>{n}</Text>" + close, false, {
      initialValues: { n: 0 },
    }),
  );
  assert.equal(next.scopeValues.n, 41);
});

test("最终源码完整语法校验包含JSX闭合名称，不接受Sucrase宽松错配", async (t) => {
  const s = await sandbox(t);
  for (const source of [
    "<Stack><Text>bad</Text></Card>",
    "<><Text>bad</Text></Stack>",
    "export default ()=><Stack><Text>bad</Card></Stack>",
  ]) {
    assert.equal(transpileIntelligentUI(source).ok, false, source);
    const result = s.update(source, false);
    assert.ok(failure(result), JSON.stringify(result));
    assert.equal(rendered(result), undefined);
  }
});

test("结构提取保持模块禁令和合成后64KiB限制，损坏尾巴不能绕过", () => {
  for (const prefix of [
    'type V=import("x").V;',
    "const x=import.meta;",
    "export type V=number;",
  ]) {
    assert.equal(
      extractStreamingPrefix(prefix + head + '<Button label="x'),
      null,
    );
  }
  for (const expression of ['import("x")', "import.meta.url"]) {
    assert.equal(
      extractStreamingPrefix(
        `<Stack><Text>{${expression}}</Text><Button label="x`,
      ),
      null,
    );
  }
  const exact = "<Text>" + "a".repeat(QUOTAS.MAX_SOURCE_BYTES - 13);
  assert.ok(extractStreamingPrefix(exact));
  assert.equal(extractStreamingPrefix(exact + "a"), null);
});

test("失败缓存随其他块默认值提交失效，显式新实例重试，final不降级pending", async (t) => {
  const s = await sandbox(t);
  const source =
    'export default function App(){const[n]=useValue("n",1);return <Text>{n===1?getTitle():n}</Text>}';
  s.update(source);
  const firstCount = s.created;
  s.update(source);
  assert.equal(s.created, firstCount);
  s.update('export default ()=><Text>{useValue("other",8)[0]}</Text>', false, {
    blockId: "b",
    instanceId: "b",
  });
  s.update(source);
  assert.equal(s.created, firstCount + 2, "兄弟默认值提交改变可见scope值版本");
  const final = s.update(source, false);
  assert.ok(failure(final));
  assert.equal(
    final.some((message) => message.type === "pending"),
    false,
  );
  const beforeRetry = s.created;
  s.update(source, true, { instanceId: "retry" });
  assert.equal(s.created, beforeRetry + 1);
});

for (const [label, program, expected] of resourcePrograms) {
  test(`追加候选${label}错误销毁候选和旧runtime`, async (t) => {
    const s = await sandbox(t);
    const first = rendered(s.update(head));
    const old = [...s.core.blocks.values()][0];
    const result = s.update(
      head + `<Text>{(()=>{${program}return 0})()}</Text>`,
    );
    assert.equal(failure(result)?.hard, true, JSON.stringify(result));
    assert.match(failure(result).message, expected);
    assert.equal(old.runtime.alive, false);
    assert.equal(s.core.blocks.size, 0);
    assert.equal(s.core.attempts.size, 0);
    assert.equal(s.core.transpiled.size, 0);
    assert.equal(
      s.click(first.tree).some((message) => message.type === "commit"),
      false,
    );
  });
  test(`联动render${label}错误保留事件已提交值和健康块`, async (t) => {
    const s = await sandbox(t);
    const control = rendered(s.update(head));
    assert.ok(
      rendered(
        s.update(
          `export default function Other(){const[n]=useValue("n",1);if(n>1){${program}}return <Text>{n}</Text>}`,
          false,
          { blockId: "b", instanceId: "b" },
        ),
      ),
    );
    const result = s.click(control.tree);
    assert.equal(failure(result)?.hard, true, JSON.stringify(result));
    assert.equal(failure(result).blockId, "b");
    assert.match(failure(result).message, expected);
    assert.equal(rendered(result).scopeValues.n, 2);
    assert.equal(s.core.blocks.size, 1);
  });
}

for (const program of [
  "new Array(100000000).fill(0)",
  "function recurse(){return recurse()}recurse()",
]) {
  test(`捕获真实引擎资源错误后修改消息再抛出仍hard ${program}`, async (t) => {
    const s = await sandbox(t);
    const result = s.update(
      `export default function App(){try{${program}}catch(error){error.message="business";throw error}return <Text/>}`,
    );
    assert.equal(failure(result)?.hard, true, JSON.stringify(result));
  });
}

test("尾空白缩短保持候选接受连续性，普通重写仍不能复用旧runtime", async (t) => {
  const s = await sandbox(t);
  const first = rendered(s.update(head + close + "\n"));
  const old = [...s.core.blocks.values()][0];
  const failed = s.update(head + close);
  assert.equal(failure(failed), undefined);
  assert.equal(old.runtime.alive, false, "完整合法最终源码可原子换成新runtime");
  assert.equal(s.core.blocks.size, 1);
  assert.ok(rendered(s.click(rendered(failed).tree)));
  const rewrite = s.update("export default ()=><Text>{missing}</Text>");
  assert.equal(failure(rewrite), undefined);
  assert.equal(
    s.click(first.tree).some((message) => message.type === "commit"),
    false,
  );
});

test("宿主校验结果携带可信resource类别，业务错误没有该类别", () => {
  assert.equal(sanitizeJsonValue("x".repeat(20), 10).resource, true);
  assert.equal(sanitizeJsonValue(() => {}).resource, undefined);
  assert.equal(
    validateTree({ type: "Stack", props: {}, children: Array(500).fill("x") })
      .resource,
    true,
  );
  assert.equal(
    validateTree({ type: "quota exceeded", props: {}, children: [] }).resource,
    undefined,
  );
});
