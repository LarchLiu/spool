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
    mount(source, blockId = "a") {
      core.handleRequest({type: "mount", requestId: ++requestId, scopeId: "s", blockId, instanceId: blockId, source});
      return messages.findLast(m => m.type === "render" && m.blockId === blockId);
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
