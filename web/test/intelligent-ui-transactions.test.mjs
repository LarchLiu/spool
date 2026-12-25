import assert from "node:assert/strict";
import test from "node:test";
import { getQuickJS } from "quickjs-emscripten";
import { IntelligentUISandboxCore } from "../src/intelligent-ui/sandbox-core.ts";
import { IntelligentUIRuntimeHost, getIntelligentUIRuntimeHost, resetIntelligentUIRuntimeHost } from "../src/intelligent-ui/runtime-host.ts";
import { QUOTAS, validateTree } from "../src/intelligent-ui/protocol.ts";

async function sandbox(t) {
  const messages = [];
  const core = new IntelligentUISandboxCore(await getQuickJS(), message => messages.push(message));
  t.after(() => core.disposeAll());
  let requestId = 0;
  return {
    core, messages,
    mount(source, blockId = "a", extra = {}) {
      const id = ++requestId;
      core.handleRequest({type: "mount", requestId: id, scopeId: "s", blockId, instanceId: blockId, source, ...extra});
      return messages.findLast(m => m.type === "render" && m.requestId === id);
    },
    send(request) {
      const from = messages.length;
      core.handleRequest({requestId: ++requestId, scopeId: "s", blockId: "a", instanceId: "a", ...request});
      return messages.slice(from);
    },
    event(handlerId, eventSeq = 1) {
      core.handleRequest({type: "event", requestId: ++requestId, scopeId: "s", blockId: "a", instanceId: "a", handlerId, eventSeq, args: []});
    },
  };
}

test("旧渲染处理器只确认丢弃，不会调用同编号的新回调", async t => {
  const s = await sandbox(t);
  const first = s.mount(`export default function App(){const [mode,setMode]=useValue('mode',false);const [x,setX]=useValue('x',0);return mode?<Button onClick={()=>setX(-100)}>new</Button>:<Button onClick={()=>setMode(true)}>old</Button>}`);
  const old = first.tree.props.onClick.__iui_handler__;
  s.event(old);
  const second = s.messages.findLast(m => m.type === "render");
  assert.notEqual(second.tree.props.onClick.__iui_handler__, old);
  s.event(old, 2);
  assert.equal(s.messages.findLast(m => m.type === "ack").ackSeq, 2);
  const reader = s.mount(`export default function App(){const[x]=useValue('x',0);return <Text>{x}</Text>}`, "reader");
  assert.equal(reader.tree.children[0], 0);
});

for (const handler of [
  "async()=>{setX(2);throw Error('abort')}",
  "()=>{setX(2);return Promise.resolve(3)}",
  "()=>{setX(2);return {then(){}}}",
  "()=>{Promise.prototype.then=undefined;setX(2);return Promise.reject('abort')}",
]) {
  test(`异步事件完整回滚：${handler}`, async t => {
    const s = await sandbox(t);
    const first = s.mount(`export default function App(){const[x,setX]=useValue('x',1);return <Button onClick={${handler}}>run</Button>}`);
    s.event(first.tree.props.onClick.__iui_handler__);
    assert.match(s.messages.findLast(m => m.type === "error").message, /Async event/);
    assert.equal(s.messages.filter(m => m.type === "commit").length, 0);
    const reader = s.mount(`export default function App(){const[x]=useValue('x',0);return <Text>{x}</Text>}`, "reader");
    assert.equal(reader.scopeValues.x, 1);
  });
}

for (const ending of ["throw Error('render failed')", "return <script/>", "return <Stack>{Array.from({length:4},()=> <Table columns={cols} rows={rows}/>)}</Stack>" ]) {
  test(`失败渲染不会占用共享状态配额：${ending}`, async t => {
    const s = await sandbox(t);
    s.mount(`export default function App(){for(let i=0;i<64;i++)useValue('bad'+i,i);const cols=Array.from({length:12},(_,i)=>({key:String(i)}));const rows=Array.from({length:200},()=>({}));${ending}}`);
    assert.ok(s.messages.some(m => m.type === "error"));
    const good = s.mount(`export default function App(){const[x]=useValue('fresh',7);return <Text>{x}</Text>}`, "good");
    assert.deepEqual(good.scopeValues, {fresh:7});
  });
}

for (const [firstId, nextId, initial, conflicting] of [
  ["bottom", "top", 7, 1], ["top", "bottom", 1, 7],
]) {
  test(`声明初值冲突非致命且首个成功初始化优先：${firstId}先挂载`, async t => {
    const s = await sandbox(t);
    const source = value => `export default function App(){const[n]=useValue("n",${value});return <Text>{n}</Text>}`;
    assert.deepEqual(s.mount(source(initial), firstId).defaultConflicts, []);
    const next = s.mount(source(conflicting), nextId);
    assert.equal(next.tree.children[0], initial);
    assert.deepEqual(next.scopeDefaults, {n:initial});
    assert.deepEqual(next.defaultConflicts, ["n"]);
    assert.equal(s.messages.some(m => m.type === "error"), false);
    const other = s.mount(source(conflicting), "other", {scopeId:"other"});
    assert.deepEqual(other.defaultConflicts, []);
    assert.equal(other.tree.children[0], conflicting);
  });
}

test("声明按JSON结构比较，不把事件修改的当前值当成初值", async t => {
  const s = await sandbox(t);
  const first = s.mount(`export default function App(){const[v,set]=useValue("config",{a:1,nested:{b:[2,3],c:true}});return <Button onClick={()=>set({user:"private-current"})}/>}`);
  s.event(first.tree.props.onClick.__iui_handler__);
  const same = s.mount(`export default function App(){const[v]=useValue("config",{nested:{c:true,b:[2,3]},a:1});return <Text>{v.user}</Text>}`, "same");
  assert.deepEqual(same.defaultConflicts, []);
  assert.equal(same.tree.children[0], "private-current");
  const conflict = s.mount(`export default function App(){useValue("config",{nested:{c:true,b:[3,2]},a:1});return <Text>ok</Text>}`, "conflict");
  assert.deepEqual(conflict.defaultConflicts, ["config"]);
  assert.equal(JSON.stringify(conflict.defaultConflicts).includes("private-current"), false);
});

test("失败流式候选和失败事件不提交声明，成功候选继续比较原始初值", async t => {
  const s = await sandbox(t);
  const head = `export default function App(){const[n,set]=useValue("n",1);return <Stack><Button onClick={()=>{useValue("eventOnly",99);set(3);throw Error("abort")}}/>`;
  const first = s.mount(head, "a", {pending:true});
  s.event(first.tree.children[0].props.onClick.__iui_handler__);
  assert.deepEqual(s.core.scopes.get("s").defaults, new Map([["n",1]]));
  const failed = s.send({type:"update",source:head + `<Text>{useValue("candidateOnly",99)[0]}{missing()}</Text>`,pending:true});
  assert.equal(failed.some(m => m.type === "render"),false);
  assert.deepEqual(s.core.scopes.get("s").defaults, new Map([["n",1]]));
  const success = s.mount(`export default function App(){useValue("candidateOnly",7);useValue("eventOnly",8);const[n]=useValue("n",2);return <Text>{n}</Text>}`,"good");
  assert.deepEqual(success.defaultConflicts,["n"]);
  assert.deepEqual(success.scopeValues,{n:1,candidateOnly:7,eventOnly:8});
});

test("成功事件首次初始化连同独立声明提交，后续render不把已修改当前值当初值", async t => {
  const s = await sandbox(t);
  const first = s.mount(`export default function App(){return <Button onClick={()=>useValue("later",99)[1](12)}/>}`);
  s.event(first.tree.props.onClick.__iui_handler__);
  assert.deepEqual(s.messages.findLast(m=>m.type==="commit").scopeDefaults,{later:99});
  const next = s.mount(`export default function App(){return <Text>{useValue("later",99)[0]}</Text>}`,"reader");
  assert.deepEqual(next.scopeDefaults,{later:99});
  assert.deepEqual(next.scopeValues,{later:12});
  assert.deepEqual(next.defaultConflicts,[]);
  const conflict = s.mount(`export default function App(){return <Text>{useValue("later",7)[0]}</Text>}`,"conflict");
  assert.equal(conflict.tree.children[0],12);
  assert.deepEqual(conflict.defaultConflicts,["later"]);
});

test("事件初始化元数据受同一预算且超限完整回滚", async t => {
  const s = await sandbox(t);
  const first = s.mount(`export default function App(){return <Button onClick={()=>{useValue("a","x".repeat(60000));useValue("b","x".repeat(60000));useValue("c","x".repeat(12000));}}/>}`);
  s.event(first.tree.props.onClick.__iui_handler__);
  assert.match(s.messages.findLast(m=>m.type==="error").message,/Scope state byte limit/);
  assert.deepEqual(s.core.scopes.get("s").defaults,new Map());
  assert.deepEqual(s.core.scopes.get("s").values,new Map());
  assert.equal(s.messages.some(m=>m.type==="commit"),false);
});

test("声明元数据与当前值共用scope字节配额，失败后不占用预算", async t => {
  const s = await sandbox(t);
  const ok = s.mount(`export default function App(){useValue("a","x".repeat(60000));useValue("b","x".repeat(60000));return <Text>ok</Text>}`);
  assert.ok(ok);
  const rejected = s.mount(`export default function App(){useValue("c","x".repeat(12000));return <Text>never</Text>}`,"over");
  assert.equal(rejected,undefined);
  assert.match(s.messages.findLast(m=>m.type==="error").message,/Scope state byte limit/);
  assert.deepEqual([...s.core.scopes.get("s").defaults.keys()],["a","b"]);
  const small = s.mount(`export default function App(){return <Text>{useValue("c",1)[0]}</Text>}`,"small");
  assert.equal(small.tree.children[0],1);
});

test("恢复值优先且声明快照独立恢复；冲突数量有界、dispose释放元数据", async t => {
  const s = await sandbox(t);
  const restored = s.mount(`export default function App(){const[n]=useValue("n",1);return <Text>{n}</Text>}`,"a",{initialValues:{n:42},initialDefaults:{n:1}});
  assert.equal(restored.tree.children[0],42);
  assert.deepEqual(restored.defaultConflicts,[]);
  const conflict = s.mount(`export default function App(){const[n]=useValue("n",2);return <Text>{n}</Text>}`,"conflict");
  assert.deepEqual(conflict.defaultConflicts,["n"]);
  s.send({type:"disposeScope"});
  assert.equal(s.core.scopes.has("s"),false);
  const source = value => `export default function App(){for(let i=0;i<${QUOTAS.MAX_SCOPE_KEYS};i++){useValue("k"+i,${value});useValue("k"+i,${value});}return <Text>ok</Text>}`;
  s.mount(source(0));
  const many = s.mount(source(1),"many");
  assert.equal(many.defaultConflicts.length,QUOTAS.MAX_SCOPE_KEYS);
  s.send({type:"disposeScope"});
  s.send({type:"restoreScope",values:{n:5},defaults:{n:3}});
  assert.deepEqual(s.core.scopes.get("s").defaults,new Map([["n",3]]));
  const next = s.mount(`export default function App(){return <Text>{useValue("n",3)[0]}</Text>}`);
  assert.equal(next.tree.children[0],5);
  assert.deepEqual(next.defaultConflicts,[]);
});

function fakeHost(options = {}) {
  const requests = [];
  const workers = [];
  const host = new IntelligentUIRuntimeHost({
    watchdogMs: 5000,
    ...options,
    createWorker() {
      const worker = {onmessage:null,onerror:null,terminated:false,postMessage(req){requests.push(req)},terminate(){this.terminated=true}};
      workers.push(worker);
      return worker;
    },
  });
  return {host, requests, workers, emit(message){workers.at(-1).onmessage?.({data:message})}};
}

test("事件提交独立于失败渲染发布，Worker 恢复使用已提交快照", async t => {
  const s = await sandbox(t);
  const first = s.mount(`export default function App(){const[x,setX]=useValue('x',1);if(x===2)throw Error('render failed');return <Button onClick={()=>setX(2)}>run</Button>}`);
  s.event(first.tree.props.onClick.__iui_handler__);
  const commit = s.messages.findLast(m => m.type === "commit");
  const error = s.messages.findLast(m => m.type === "error");
  assert.equal(commit.scopeValues.x, 2);
  assert.equal(error.ackSeq, 1);
  assert.ok(s.messages.indexOf(commit) < s.messages.indexOf(error));
  const f = fakeHost(); t.after(() => f.host.dispose());
  const sub = f.host.subscribe("s", "a", "source", () => {});
  f.emit({type:"ready"});
  const mount = f.requests.at(-1);
  f.emit({...first, requestId:mount.requestId, instanceId:sub.instanceId});
  f.emit({type:"done",requestId:mount.requestId,ok:true});
  f.host.sendEvent("s","a",sub.instanceId,"handler",[]);
  const event = f.requests.at(-1);
  f.emit({...commit, requestId:event.requestId, instanceId:sub.instanceId});
  f.emit({...error, requestId:event.requestId, instanceId:sub.instanceId});
  f.emit({type:"done",requestId:event.requestId,ok:true});
  assert.equal(f.host.retry("s","a"),true);
  assert.equal(f.requests.at(-1).initialValues.x,2);
});

test("在途事件滚出视口后仍发布提交快照，过期请求不能覆盖它", t => {
  const f = fakeHost(); t.after(() => f.host.dispose());
  const sub = f.host.subscribe("s","a","source",()=>{});
  f.emit({type:"ready"});
  f.emit({type:"render",requestId:f.requests.at(-1).requestId,scopeId:"s",blockId:"a",instanceId:sub.instanceId,stateVersion:0,tree:null,scopeValues:{x:1}});
  f.emit({type:"done",requestId:f.requests.at(-1).requestId,ok:true});
  f.host.sendEvent("s","a",sub.instanceId,"handler",[]);
  const requestId = f.requests.at(-1).requestId;
  sub.unsubscribe();
  const commit = {type:"commit",requestId,scopeId:"s",blockId:"a",instanceId:sub.instanceId,stateVersion:1,scopeValues:{x:2}};
  f.emit(commit);
  assert.equal(f.host.scopeValues.get("s").x,2);
  f.emit({...commit,requestId:requestId-1,scopeValues:{x:-1}});
  assert.equal(f.host.scopeValues.get("s").x,2);
});

test("离开 scope 丢弃待发动作及迟到提交，不影响其他 scope", t => {
  const f = fakeHost(); t.after(() => f.host.dispose());
  const sub = f.host.subscribe("s", "a", "source", () => {});
  f.emit({type:"ready"});
  f.emit({type:"render",requestId:f.requests.at(-1).requestId,scopeId:"s",blockId:"a",instanceId:sub.instanceId,stateVersion:0,tree:null,scopeValues:{x:1}});
  f.emit({type:"done",requestId:f.requests.at(-1).requestId,ok:true});
  f.host.sendEvent("s", "a", sub.instanceId, "handler", []);
  const requestId = f.requests.at(-1).requestId;
  f.host.sendEvent("s", "a", sub.instanceId, "handler", []);
  f.host.subscribe("other", "b", "other source", () => {});
  f.host.disposeScope("s");
  assert.ok(f.host.queue.every(({req}) => req.scopeId !== "s" || req.type === "disposeScope"));
  f.emit({type:"commit",requestId,scopeId:"s",blockId:"a",instanceId:sub.instanceId,stateVersion:1,scopeValues:{x:2}});
  assert.equal(f.host.scopeValues.has("s"), false);
  f.emit({type:"done",requestId,ok:true});
  assert.equal(f.requests.at(-1).scopeId, "other");
  assert.equal(f.requests.at(-1).type, "mount");
  sub.unsubscribe();
});

test("Table 展开成本按块累计，宿主也拒绝超预算 Worker 树", t => {
  const table = {type:"Table",props:{columns:Array.from({length:12},(_,i)=>({key:String(i)})),rows:Array.from({length:200},()=>({}))},children:[]};
  assert.equal(validateTree(table).ok,true);
  const tree = {type:"Stack",props:{},children:Array.from({length:200},()=>table)};
  assert.ok(JSON.stringify(tree).length < QUOTAS.MAX_TREE_BYTES);
  assert.match(validateTree(tree).error,/render cost/);
  const f = fakeHost(); t.after(() => f.host.dispose());
  let latest;
  const sub = f.host.subscribe("s","a","source",s => latest=s);
  f.emit({type:"ready"});
  f.emit({type:"render",requestId:f.requests.at(-1).requestId,scopeId:"s",blockId:"a",instanceId:sub.instanceId,stateVersion:0,tree});
  assert.equal(latest.status,"error");
  assert.equal(latest.tree,null);
});

test("连续事件仅保留各控件最新待发值，离散点击不合并也不重排", t => {
  const f = fakeHost(); t.after(() => f.host.dispose());
  const sub = f.host.subscribe("s","a","source",()=>{});
  f.emit({type:"ready"});
  f.emit({type:"done",requestId:f.requests.at(-1).requestId,ok:true});
  const send = (id,value,continuous=true) => f.host.sendEvent("s","a",sub.instanceId,id,[value],{continuous});
  send("slider",0);
  for(let i=1;i<=100;i++)send("slider",i);
  send("input","note");
  assert.equal(f.host.queue.length,2);
  send("button",1,false);send("button",2,false);
  send("slider",101);send("slider",102);
  assert.deepEqual(f.host.queue.map(x=>[x.req.handlerId,x.req.args[0]]),[
    ["slider",100],["input","note"],["button",1],["button",2],["slider",102],
  ]);
});

test("销毁认证运行时清除快照与队列，旧 Worker 消息不能复活状态", t => {
  const f = fakeHost(); t.after(() => f.host.dispose());
  f.host.subscribe("s","a","source",()=>{});
  f.emit({type:"ready"});
  const stale = f.workers[0].onmessage;
  f.host.dispose();
  stale({data:{type:"ready"}});
  assert.equal(f.workers[0].terminated,true);
  assert.equal(f.host.entries.size,0);
  assert.equal(f.host.scopeValues.size,0);
  assert.equal(f.host.queue.length,0);
  resetIntelligentUIRuntimeHost();
  const a = getIntelligentUIRuntimeHost();
  resetIntelligentUIRuntimeHost();
  const b = getIntelligentUIRuntimeHost();
  assert.notEqual(a,b);
  resetIntelligentUIRuntimeHost();
});
