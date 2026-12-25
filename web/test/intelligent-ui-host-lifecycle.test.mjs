import assert from "node:assert/strict";
import test from "node:test";
import { getQuickJS } from "quickjs-emscripten";
import { IntelligentUISandboxCore } from "../src/intelligent-ui/sandbox-core.ts";
import {
  IntelligentUIRuntimeHost,
  isSourceAppend,
} from "../src/intelligent-ui/runtime-host.ts";
import { QUOTAS } from "../src/intelligent-ui/protocol.ts";

const counter = `export default function App(){const[n,set]=useValue("n",1);return <Button label={String(n)} onClick={()=>set(v=>v+1)}/>}`;
const quiet = `export default function App(){return <Text>quiet</Text>}`;
const fence = (source) => "```intelligent-ui\n" + source;
const clickHandler = (snapshot) => snapshot.tree.props.onClick.__iui_handler__;

async function runtime(t, options = {}) {
  const QuickJS = await getQuickJS();
  const workers = [];
  const requests = [];
  const responses = [];
  const snapshots = new Map();
  const host = new IntelligentUIRuntimeHost({
    watchdogMs: 5000,
    ...options,
    createWorker() {
      const worker = {
        onmessage: null,
        onerror: null,
        terminated: false,
        pending: [],
        postMessage(request) {
          const copy = structuredClone(request);
          requests.push(copy);
          this.pending.push(copy);
        },
        terminate() {
          this.terminated = true;
          this.core.disposeAll();
        },
        emit(message) {
          responses.push(message);
          this.onmessage?.({ data: message });
        },
      };
      worker.core = new IntelligentUISandboxCore(QuickJS, (message) =>
        worker.emit(message),
      );
      workers.push(worker);
      return worker;
    },
  });
  t.after(() => host.dispose());
  const api = {
    host,
    requests,
    responses,
    workers,
    snapshots,
    subscribe(scopeId = "s", blockId = "a", source = counter, opts = {}) {
      return host.subscribe(
        scopeId,
        blockId,
        source,
        (snapshot) => snapshots.set(`${scopeId}/${blockId}`, snapshot),
        opts,
      );
    },
    ready() {
      workers.at(-1).emit({ type: "ready" });
    },
    step() {
      const worker = workers.at(-1);
      const request = worker.pending.shift();
      assert.ok(request, "应存在已经派发但尚未执行的请求");
      worker.core.handleRequest(request);
      return request;
    },
    flush() {
      let count = 0;
      while (workers.at(-1)?.pending.length) {
        assert.ok(++count < 100, "宿主队列应在有限步骤内排空");
        api.step();
      }
    },
    snapshot(scopeId = "s", blockId = "a") {
      return snapshots.get(`${scopeId}/${blockId}`);
    },
    click(scopeId = "s", blockId = "a") {
      const snapshot = api.snapshot(scopeId, blockId);
      return host.sendEvent(
        scopeId,
        blockId,
        snapshot.instanceId,
        clickHandler(snapshot),
        [],
      );
    },
  };
  return api;
}

test("输入事件普通异常完整回滚并保留控件，修正输入后清除拒绝提示", async (t) => {
  const f = await runtime(t);
  f.subscribe("s", "a", `export default function App(){const[n,set]=useValue("n",1);return <Input label="Number" value={String(n)} onChange={v=>{set(v==="bad"?99:Number(v));if(v==="bad")throw Error("numbers only")}}/>}`);
  f.ready();
  f.flush();
  const before = f.snapshot();
  const send = (value) => {
    const snap = f.snapshot();
    return f.host.sendEvent("s", "a", snap.instanceId, snap.tree.props.onChange.__iui_handler__, [value], {continuous:true});
  };
  const rejected = send("bad");
  f.flush();
  assert.equal(f.snapshot().status, "ready");
  assert.equal(f.snapshot().tree, before.tree);
  assert.equal(f.snapshot().lastAckSeq, rejected);
  assert.deepEqual(f.snapshot().rejectedEventSeqs, [rejected]);
  assert.match(f.snapshot().eventError, /numbers only/);
  assert.equal(f.host.scopeValues.get("s").n, 1);
  assert.equal(f.snapshot().stateVersion, before.stateVersion);
  const accepted = send("7");
  f.flush();
  assert.equal(f.snapshot().tree.props.value, "7");
  assert.equal(f.snapshot().lastAckSeq, accepted);
  assert.equal(f.snapshot().eventError, null);
  assert.equal(f.host.scopeValues.get("s").n, 7);
});

test("输入已提交但重绘失败不能作为拒绝回滚，资源超限仍熔断", async (t) => {
  const f = await runtime(t);
  f.subscribe("s", "a", `export default function App(){const[v,set]=useValue("v","ok");if(v==="bad")throw Error("render failed");return <Input value={v} onChange={set}/>}`);
  f.ready();
  f.flush();
  let snap = f.snapshot();
  f.host.sendEvent("s", "a", snap.instanceId, snap.tree.props.onChange.__iui_handler__, ["bad"]);
  f.flush();
  assert.equal(f.snapshot().status, "error");
  assert.equal(f.snapshot().eventError, undefined);
  assert.equal(f.host.scopeValues.get("s").v, "bad");
  f.subscribe("s", "quota", `export default function App(){const[v,set]=useValue("v","ok");return <Input value={v} onChange={()=>set("x".repeat(70000))}/>}`);
  f.flush();
  snap = f.snapshot("s", "quota");
  f.host.sendEvent("s", "quota", snap.instanceId, snap.tree.props.onChange.__iui_handler__, ["anything"]);
  f.flush();
  assert.equal(f.snapshot("s", "quota").status, "error");
  assert.equal(f.snapshot("s", "quota").eventError, undefined);
  assert.equal(f.host.scopeValues.get("s").v, "bad");
});

test("围栏身份追加跨越第三个闭反引号时保留实例、状态和输入代次", async (t) => {
  const f = await runtime(t);
  const source = counter + "\n``";
  f.subscribe("s", "a", source, {
    pending: true,
    sourceIdentity: fence(source),
  });
  f.ready();
  f.flush();
  const before = f.snapshot();
  f.click();
  f.flush();
  assert.equal(f.snapshot().tree.props.label, "2");
  f.host.updateSource("s", "a", counter, true, fence(source + "`"));
  f.flush();
  f.host.updateSource("s", "a", counter, false, fence(source + "`\n"));
  f.flush();
  assert.equal(f.snapshot().instanceId, before.instanceId);
  assert.equal(f.snapshot().runtimeEpoch, before.runtimeEpoch);
  assert.equal(f.snapshot().tree.props.label, "2");
  assert.equal(f.click(), 2);
  f.flush();
  assert.equal(f.snapshot().tree.props.label, "3");
  assert.equal(isSourceAppend(source, counter), false);
  assert.equal(isSourceAppend(counter + "\n", counter), true);
});

test("相同源码也同步最新围栏身份，缩回旧围栏属于重写而不是追加", async (t) => {
  const f = await runtime(t);
  const firstIdentity = fence(counter) + "\n```";
  f.subscribe("s", "a", counter, { sourceIdentity: firstIdentity });
  f.ready();
  f.flush();
  const before = f.snapshot();
  const count = f.requests.length;
  f.host.updateSource("s", "a", counter, false, firstIdentity + " ");
  assert.equal(f.requests.length, count);
  f.host.updateSource("s", "a", counter, false, firstIdentity);
  assert.notEqual(f.snapshot().instanceId, before.instanceId);
  f.flush();
  assert.equal(f.snapshot().status, "ready");
});

test("熔断期间保存最新源码和 pending，只有 Retry 执行最新修订", async (t) => {
  const f = await runtime(t);
  f.subscribe("s", "a", " ".repeat(QUOTAS.MAX_SOURCE_BYTES + 1));
  f.ready();
  f.flush();
  assert.equal(f.snapshot().status, "error");
  const count = f.requests.length;
  const partial = counter.slice(0, -1);
  f.host.updateSource("s", "a", partial, true, fence(partial));
  assert.equal(f.requests.length, count);
  assert.equal(f.host.retry("s", "a"), true);
  const retried = f.requests.at(-1);
  assert.equal(retried.source, partial);
  assert.equal(retried.pending, true);
  assert.equal(retried.revision, 2);
  f.flush();
  assert.equal(f.snapshot().status, "ready");
});

test("源码重写仍排队就取消订阅，卸载 Worker 实际旧实例而不遗留运行时", async (t) => {
  const f = await runtime(t);
  const sub = f.subscribe();
  f.ready();
  f.flush();
  f.subscribe("other", "hold", quiet);
  f.host.updateSource("s", "a", quiet);
  assert.notEqual(f.snapshot().instanceId, sub.instanceId);
  sub.unsubscribe();
  f.flush();
  const unmount = f.requests.find(
    (request) => request.type === "unmount" && request.scopeId === "s",
  );
  assert.equal(unmount.instanceId, sub.instanceId);
  assert.equal(
    f.requests.some((request) => request.type === "update"),
    false,
  );
  // 实际再向旧实例发送事件，不能再找到回调或提交状态。
  const before = f.responses.length;
  f.workers[0].core.handleRequest({
    type: "event",
    requestId: 10000,
    scopeId: "s",
    blockId: "a",
    instanceId: sub.instanceId,
    handlerId: "g1:r1:h1",
    eventSeq: 1,
    args: [],
  });
  assert.deepEqual(
    f.responses.slice(before).map((message) => message.type),
    ["done"],
  );
});

test("取消尚未派发的 mount 不执行默认值，后续 update 仍恢复 scope 快照", async (t) => {
  const f = await runtime(t);
  const first = f.subscribe();
  f.ready();
  f.flush();
  f.click();
  f.flush();
  first.unsubscribe();
  f.flush();
  // 清空 Worker 的真实 scope，只保留宿主快照，避免恢复测试误用仍存活的共享表。
  f.workers[0].onerror({});
  f.host.subscribe("other", "hold", quiet, () => {});
  const canceled = f.host.subscribe(
    "s",
    "a",
    `export default function App(){useValue("leak",99);return <Text>stale</Text>}`,
    () => {},
  );
  f.host.updateSource("s", "a", counter);
  f.ready();
  f.flush();
  const restored = f.requests.findLast(
    (request) => request.type === "update" && request.scopeId === "s",
  );
  assert.deepEqual(restored.initialValues, { n: 2 });
  const reader = f.subscribe("s", "reader", `export default function App(){const[n]=useValue("n",1);const[x]=useValue("leak",0);return <Text>{n+":"+x}</Text>}`);
  f.flush();
  assert.equal(f.snapshot("s", "reader").tree.children[0], "2:0");
  canceled.unsubscribe();
  reader.unsubscribe();
});

test("离屏或源码模式取消的排队 mount 不得初始化同 scope 共享键", async (t) => {
  const f = await runtime(t);
  f.subscribe("hold", "hold", quiet);
  f.ready();
  const canceled = f.subscribe(
    "s",
    "offscreen",
    `export default function App(){const[n]=useValue("n",99);return <Text>{n}</Text>}`,
  );
  canceled.unsubscribe();
  f.subscribe("s", "reader", counter);
  f.flush();
  assert.equal(
    f.requests.some((request) => request.type === "mount" && request.blockId === "offscreen"),
    false,
  );
  assert.equal(f.snapshot("s", "reader").tree.props.label, "1");
});

test("离屏保留已接受的排队事件到 unmount 前，重新订阅和 Worker 恢复都保留提交", async (t) => {
  const f = await runtime(t);
  const sub = f.subscribe();
  f.ready();
  f.flush();
  f.subscribe("other", "hold", quiet);
  assert.equal(f.click(), 1);
  sub.unsubscribe();
  f.subscribe();
  f.flush();
  assert.equal(f.snapshot().tree.props.label, "2");
  const event = f.requests.findIndex((request) => request.type === "event");
  const unmount = f.requests.findIndex((request) => request.type === "unmount");
  assert.ok(event >= 0 && event < unmount);
  f.workers[0].onerror({});
  f.ready();
  f.flush();
  assert.equal(f.snapshot().tree.props.label, "2");
});

test("首次事件的提交可晚于最后 unsubscribe，空缓存不能提前销毁 scope", async (t) => {
  const f = await runtime(t);
  const sub = f.subscribe("s", "a", `export default function App(){return <Button onClick={()=>useValue("first",0)[1](7)}>save</Button>}`);
  f.ready();
  f.flush();
  f.subscribe("other", "hold", quiet);
  f.click();
  sub.unsubscribe();
  f.flush();
  assert.equal(
    f.requests.some((request) => request.type === "disposeScope" && request.scopeId === "s"),
    false,
  );
  f.subscribe("s", "reader", `export default function App(){return <Text>{useValue("first",0)[0]}</Text>}`);
  f.flush();
  assert.equal(f.snapshot("s", "reader").tree.children[0], 7);
});

test("重写在途真实事件会恢复 Worker 权威快照并刷新兄弟处理器", async (t) => {
  const f = await runtime(t);
  f.subscribe();
  f.subscribe("s", "reader", counter);
  f.ready();
  f.flush();
  f.click();
  // Keep the real event in flight: it executes after the host revokes ownership.
  f.host.updateSource("s", "a", `export default function App(){return <Text>{useValue("n",1)[0]}</Text>}`);
  f.flush();
  assert.equal(f.snapshot().tree.children[0], 1);
  assert.equal(f.snapshot("s", "reader").tree.props.label, "1");
  assert.equal(f.host.scopeValues.get("s").n, 1);
  f.click("s", "reader");
  f.flush();
  assert.equal(f.snapshot().tree.children[0], 2);
  assert.equal(f.snapshot("s", "reader").tree.props.label, "2");
});

test("成功重试旧代次动作会清除丢弃提示", async (t) => {
  const f = await runtime(t);
  f.subscribe();
  f.ready();
  f.flush();
  f.click();
  f.click(); // Same old handler queues behind the first event's re-render.
  f.flush();
  assert.equal(f.snapshot().staleEventNotice, true);
  f.click();
  f.flush();
  assert.equal(f.snapshot().tree.props.label, "3");
  assert.equal(f.snapshot().staleEventNotice, false);
});

for (const action of ["rewrite", "disposeScope"]) {
  test(`${action} 撤销旧实例排队事件和在途迟到提交`, async (t) => {
    const f = await runtime(t);
    f.subscribe();
    f.ready();
    f.flush();
    f.click();
    const event = f.requests.at(-1);
    assert.equal(f.click(), 2);
    if (action === "rewrite") f.host.updateSource("s", "a", quiet);
    else f.host.disposeScope("s");
    // 模拟已开始的旧事件迟到提交；宿主不可把它恢复到后续 Worker。
    f.workers[0].emit({
      type: "commit",
      requestId: event.requestId,
      scopeId: event.scopeId,
      blockId: event.blockId,
      instanceId: event.instanceId,
      stateVersion: 1,
      scopeValues: { n: 99 },
    });
    f.workers[0].pending.shift();
    f.workers[0].emit({ type: "done", requestId: event.requestId, ok: true });
    f.flush();
    assert.equal(f.requests.filter((request) => request.type === "event").length, 1);
    if (action === "disposeScope") f.subscribe();
    f.flush();
    f.workers[0].onerror({});
    f.ready();
    f.flush();
    f.subscribe("s", "reader", `export default function App(){return <Text>{useValue("n",1)[0]}</Text>}`);
    f.flush();
    assert.equal(f.snapshot("s", "reader").tree.children[0], 1);
  });
}

for (const source of [
  " ".repeat(QUOTAS.MAX_SOURCE_BYTES + 1),
  `export default function App(){while(true){} return <Text>never</Text>}`,
]) {
  test(`无共享状态的熔断块重新可见不会自动执行，最新源码仅 Retry 恢复（${source.length}字节）`, async (t) => {
    const f = await runtime(t);
    const first = f.subscribe("s", "a", source);
    f.ready();
    f.flush();
    assert.equal(f.snapshot().status, "error");
    first.unsubscribe();
    f.flush();
    const count = f.requests.filter((request) => request.type === "mount").length;
    const second = f.subscribe("s", "a", source);
    f.flush();
    assert.equal(f.snapshot().status, "error");
    assert.equal(f.requests.filter((request) => request.type === "mount").length, count);
    second.unsubscribe();
    f.flush();
    f.subscribe("s", "a", quiet);
    f.flush();
    assert.equal(f.snapshot().status, "error");
    assert.equal(f.host.retry("s", "a"), true);
    f.flush();
    assert.equal(f.snapshot().status, "ready");
    f.host.disposeScope("s");
    f.subscribe("s", "a", quiet);
    f.flush();
    assert.equal(f.snapshot().status, "ready");
  });
}

test("成功和失败回包必须匹配在途请求与实例，联动 sibling 仍能更新和归因", async (t) => {
  const f = await runtime(t);
  f.subscribe();
  f.subscribe("s", "reader", `export default function App(){return <Text>{useValue("n",1)[0]}</Text>}`);
  f.ready();
  f.flush();
  f.click();
  const request = f.requests.at(-1);
  const before = f.snapshot();
  const stale = {
    requestId: request.requestId - 1,
    scopeId: "s",
    blockId: "a",
    instanceId: before.instanceId,
  };
  const worker = f.workers[0];
  for (const wrong of [stale, { ...stale, requestId: request.requestId, instanceId: "old" }, { ...stale, requestId: request.requestId, scopeId: "other" }]) {
    worker.emit({ ...wrong, type: "render", stateVersion: 99, tree: null, scopeValues: { n: 99 } });
    worker.emit({ ...wrong, type: "error", phase: "render", message: "stale", hard: true });
    worker.emit({ ...wrong, type: "commit", stateVersion: 99, scopeValues: { n: 99 } });
    worker.emit({ ...wrong, type: "ack", ackSeq: 99 });
    worker.emit({ ...wrong, type: "pending" });
  }
  worker.emit({ type: "done", requestId: request.requestId - 1, ok: false });
  assert.equal(f.snapshot(), before);
  f.flush();
  assert.equal(f.snapshot().tree.props.label, "2");
  assert.equal(f.snapshot("s", "reader").tree.children[0], 2);
  f.host.updateSource("s", "reader", `export default function App(){const[n]=useValue("n",1);if(n===3)while(true){}return <Text>{n}</Text>}`);
  f.flush();
  f.click();
  f.flush();
  assert.equal(f.snapshot().status, "ready");
  assert.equal(f.snapshot().tree.props.label, "3");
  assert.equal(f.snapshot("s", "reader").status, "error");
});

test("过期 started、finished、done 不改变真实在途联动块的看门狗归因", async (t) => {
  const f = await runtime(t, { watchdogMs: 20 });
  f.subscribe();
  f.subscribe("s", "reader", quiet);
  f.ready();
  f.flush();
  f.click();
  const request = f.requests.at(-1);
  const reader = f.snapshot("s", "reader");
  const valid = {
    requestId: request.requestId,
    scopeId: "s",
    blockId: "reader",
    instanceId: reader.instanceId,
    phase: "render",
  };
  const worker = f.workers[0];
  worker.emit({ ...valid, type: "started" });
  worker.emit({ ...valid, type: "started", requestId: request.requestId - 1, blockId: "a", instanceId: request.instanceId });
  worker.emit({ ...valid, type: "finished", instanceId: "old" });
  worker.emit({ type: "done", requestId: request.requestId - 1, ok: false });
  await new Promise((resolve) => setTimeout(resolve, 50));
  assert.equal(f.snapshot("s", "reader").status, "circuit_broken");
  assert.equal(f.snapshot().status, "loading");
  f.ready();
  f.flush();
  assert.equal(f.snapshot().status, "ready");
  assert.equal(f.snapshot().restartNotice, true);
  f.click();
  f.flush();
  assert.equal(f.snapshot().restartNotice, false);
});

test("声明初值随离屏重挂、Worker重建和恢复快照保留而非采用当前值", async t => {
  const f = await runtime(t);
  const sub = f.subscribe();
  f.ready(); f.flush();
  f.click(); f.flush();
  assert.deepEqual(f.host.scopeDefaults.get("s"),{n:1});
  sub.unsubscribe(); f.flush();
  f.subscribe("s","reader",`export default function App(){return <Text>{useValue("n",2)[0]}</Text>}`);
  f.flush();
  assert.equal(f.snapshot("s","reader").tree.children[0],2);
  assert.deepEqual(f.snapshot("s","reader").defaultConflicts,["n"]);
  f.subscribe("other","hold",quiet); f.flush();
  f.workers[0].onerror({}); f.ready(); f.flush();
  assert.deepEqual(f.snapshot("s","reader").defaultConflicts,["n"]);
  const mount = f.requests.findLast(req=>req.type==="mount" && req.scopeId==="s");
  assert.deepEqual(mount.initialValues,{n:2});
  assert.deepEqual(mount.initialDefaults,{n:1});
  f.subscribe("s","same",counter); f.flush();
  assert.deepEqual(f.snapshot("s","same").defaultConflicts,[]);
});

test("渲染失败清空冲突诊断，且 renderedSource 记录实际成功渲染的源码版本", async t => {
  const f = await runtime(t);
  f.subscribe("s", "base", counter);
  const head = `export default function App(){const[n]=useValue("n",2);return <Stack><Text>{n}</Text>`;
  f.subscribe("s", "stream", head, { pending: true });
  f.ready(); f.flush();
  assert.deepEqual(f.snapshot("s", "stream").defaultConflicts, ["n"]);
  assert.equal(f.snapshot("s", "stream").renderedSource, head);
  const broken = head + `<Text>{missing()}</Text></Stack>}`;
  f.host.updateSource("s", "stream", broken, false);
  f.flush();
  assert.equal(f.snapshot("s", "stream").status, "error");
  assert.deepEqual(f.snapshot("s", "stream").defaultConflicts, []);
  assert.equal(f.snapshot("s", "stream").renderedSource, undefined);
});

test("撤销在途事件连同成功重绘声明回滚，其他scope声明不被恢复覆盖", async t => {
  const f = await runtime(t);
  f.subscribe("s","a",`export default function App(){const[n,set]=useValue("n",1);if(n===2)useValue("revoked",99);return <Button onClick={()=>set(2)}/>}`);
  f.subscribe("other","other",counter);
  f.ready(); f.flush(); f.click();
  f.host.updateSource("s","a",quiet); f.flush();
  assert.deepEqual(f.host.scopeDefaults.get("s"),{n:1});
  assert.deepEqual(f.workers[0].core.scopes.get("s").defaults,new Map([["n",1]]));
  assert.deepEqual(f.host.scopeDefaults.get("other"),{n:1});
  const restore = f.requests.find(req=>req.type==="restoreScope");
  assert.deepEqual(restore.defaults,{n:1});
  f.subscribe("s","reader",`export default function App(){return <Text>{useValue("revoked",7)[0]}</Text>}`);
  f.flush();
  assert.equal(f.snapshot("s","reader").tree.children[0],7);
  assert.deepEqual(f.snapshot("s","reader").defaultConflicts,[]);
});

test("声明字节触发页面快照淘汰，dispose和淘汰清理host与Worker元数据", async t => {
  const f = await runtime(t,{maxTotalSnapshotBytes:180});
  const source = `export default function App(){useValue("n","x".repeat(100));return <Text>ok</Text>}`;
  const sub = f.subscribe("s","a",source); f.ready(); f.flush();
  assert.ok(f.host.totalSnapshotBytes > 180);
  assert.ok(JSON.stringify(f.host.scopeValues.get("s")).length < 180);
  sub.unsubscribe(); f.flush();
  assert.equal(f.host.scopeDefaults.has("s"),false);
  assert.equal(f.workers[0].core.scopes.has("s"),false);
  f.subscribe(); f.flush();
  assert.equal(f.snapshot().stateResetNotice,true);
  assert.deepEqual(f.host.scopeDefaults.get("s"),{n:1});
  f.host.disposeScope("s"); f.flush();
  assert.equal(f.host.scopeDefaults.has("s"),false);
  assert.equal(f.host.totalSnapshotBytes,0);
  assert.equal(f.workers[0].core.scopes.has("s"),false);
  f.subscribe(); f.flush();
  f.host.dispose();
  assert.equal(f.host.scopeDefaults.size,0);
});

test("scope 快照 LRU 淘汰同时释放熔断记录", async (t) => {
  const f = await runtime(t, { maxCachedScopes: 1 });
  const sub = f.subscribe();
  f.ready();
  f.flush();
  f.host.updateSource("s", "a", " ".repeat(QUOTAS.MAX_SOURCE_BYTES + 1));
  f.flush();
  assert.equal(f.snapshot().status, "error");
  sub.unsubscribe();
  f.flush();
  f.subscribe("other", "other", counter);
  f.flush();
  f.subscribe("s", "a", quiet);
  f.flush();
  assert.equal(f.snapshot().status, "ready");
  assert.equal(f.snapshot().stateResetNotice, true);
});
