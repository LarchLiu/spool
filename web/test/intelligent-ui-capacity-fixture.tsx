import { flushSync } from "react-dom";
import { createRoot } from "react-dom/client";
import { UIBlock } from "../src/intelligent-ui/UIBlock";
import { IntelligentUIContext } from "../src/intelligent-ui/context";
import {
  IntelligentUIRuntimeHost,
  type RuntimeHostOptions,
  type WorkerLike,
} from "../src/intelligent-ui/runtime-host";
import type {
  WorkerRequest,
  WorkerResponse,
} from "../src/intelligent-ui/protocol";
import "../src/style.css";

const root = createRoot(document.getElementById("root")!);
const blockCount = 18;
let host: IntelligentUIRuntimeHost | null = null;
let mode = "";
let serial = 0;

function freshAudit() {
  return {
    nativeIntersectionObserver: /\[native code\]/.test(
      String(IntersectionObserver),
    ),
    workers: 0,
    terminatedWorkers: 0,
    subscriptions: 0,
    maxSubscriptions: 0,
    waiting: 0,
    maxWaiting: 0,
    workerInstances: 0,
    maxWorkerInstances: 0,
    inFlight: 0,
    maxInFlight: 0,
    pendingEvents: 0,
    maxPendingEvents: 0,
    unacknowledgedEvents: 0,
    maxUnacknowledgedEvents: 0,
    trustedInputs: 0,
    untrustedInputs: 0,
    trustedKeys: 0,
    requests: {} as Record<string, number>,
    mounts: {} as Record<string, number>,
    unmounts: {} as Record<string, number>,
    commits: 0,
    linkedRenders: 0,
    eventLatencyMs: [] as number[],
    errors: [] as string[],
  };
}
let audit = freshAudit();

// 审计只包装公开订阅、事件和真实 Worker 消息，不读取私有队列，也不改配额或时序。
function createHost(options: RuntimeHostOptions = {}) {
  const current = audit;
  const active = new Set<string>();
  const waiting = new Set<string>();
  const instances = new Map<string, string>();
  const requests = new Map<number, WorkerRequest>();
  const pending = new Map<string, number>();
  const unacknowledged = new Set<string>();
  const eventKey = (scope: string, instance: string, seq: number) =>
    `${scope}\0${instance}\0${seq}`;
  const acknowledge = (key: string) => {
    unacknowledged.delete(key);
    current.unacknowledgedEvents = unacknowledged.size;
  };
  const nextHost = new IntelligentUIRuntimeHost({
    ...options,
    createWorker() {
      current.workers++;
      const native = new Worker(
        new URL(
          "../src/intelligent-ui/intelligent-ui.worker.ts",
          import.meta.url,
        ),
        { type: "module" },
      );
      const wrapper: WorkerLike = {
        onmessage: null,
        onerror: null,
        postMessage(request) {
          current.requests[request.type] =
            (current.requests[request.type] ?? 0) + 1;
          requests.set(request.requestId, request);
          current.inFlight = requests.size;
          current.maxInFlight = Math.max(current.maxInFlight, requests.size);
          const key = `${request.scopeId}/${"blockId" in request ? request.blockId : ""}`;
          if (request.type === "mount") {
            instances.set(key, request.instanceId);
            current.mounts[key] = (current.mounts[key] ?? 0) + 1;
            current.workerInstances = instances.size;
            current.maxWorkerInstances = Math.max(
              current.maxWorkerInstances,
              instances.size,
            );
          }
          native.postMessage(request);
        },
        terminate() {
          current.terminatedWorkers++;
          native.terminate();
        },
      };
      native.onmessage = (event: MessageEvent<WorkerResponse>) => {
        const response = event.data;
        // The control can send its next value after acknowledgement, before
        // sibling renders and done finish the previous Worker request.
        if (
          (response.type === "render" ||
            response.type === "ack" ||
            response.type === "error") &&
          typeof response.ackSeq === "number"
        ) {
          acknowledge(
            eventKey(response.scopeId, response.instanceId, response.ackSeq),
          );
        }
        if (response.type === "error" || response.type === "boot_error") {
          current.errors.push(response.message);
        } else if (response.type === "commit") {
          current.commits++;
        } else if (response.type === "render") {
          const request = requests.get(response.requestId);
          if (request?.type === "event" && request.blockId !== response.blockId)
            current.linkedRenders++;
        } else if (response.type === "done") {
          const request = requests.get(response.requestId);
          if (!response.ok)
            current.errors.push(response.message ?? "Worker request failed");
          if (request?.type === "event") {
            const key = eventKey(
              request.scopeId,
              request.instanceId,
              request.eventSeq,
            );
            acknowledge(key);
            const started = pending.get(key);
            if (started !== undefined) {
              current.eventLatencyMs.push(performance.now() - started);
              pending.delete(key);
              current.pendingEvents = pending.size;
            }
          } else if (request?.type === "unmount") {
            const key = `${request.scopeId}/${request.blockId}`;
            if (instances.get(key) === request.instanceId)
              instances.delete(key);
            current.unmounts[key] = (current.unmounts[key] ?? 0) + 1;
          } else if (request?.type === "disposeScope") {
            for (const key of instances.keys()) {
              if (key.startsWith(request.scopeId + "/")) instances.delete(key);
            }
          }
          current.workerInstances = instances.size;
          requests.delete(response.requestId);
          current.inFlight = requests.size;
        }
        wrapper.onmessage?.(event);
      };
      native.onerror = (event) => wrapper.onerror?.(event);
      return wrapper;
    },
  });
  const subscribe = nextHost.subscribe.bind(nextHost);
  nextHost.subscribe = (scope, block, source, listener, config) => {
    const token = String(++serial);
    const subscription = subscribe(
      scope,
      block,
      source,
      (snapshot) => {
        if (snapshot.status === "waiting") waiting.add(token);
        else active.add(token);
        current.subscriptions = active.size;
        current.waiting = waiting.size;
        current.maxSubscriptions = Math.max(
          current.maxSubscriptions,
          active.size,
        );
        current.maxWaiting = Math.max(current.maxWaiting, waiting.size);
        listener(snapshot);
      },
      config,
    );
    return {
      instanceId: subscription.instanceId,
      unsubscribe() {
        active.delete(token);
        waiting.delete(token);
        current.subscriptions = active.size;
        current.waiting = waiting.size;
        subscription.unsubscribe();
      },
    };
  };
  const sendEvent = nextHost.sendEvent.bind(nextHost);
  nextHost.sendEvent = (scope, block, instance, handler, args, config) => {
    const seq = sendEvent(scope, block, instance, handler, args, config);
    if (seq !== null) {
      const key = eventKey(scope, instance, seq);
      pending.set(key, performance.now());
      unacknowledged.add(key);
      current.pendingEvents = pending.size;
      current.maxPendingEvents = Math.max(
        current.maxPendingEvents,
        pending.size,
      );
      current.unacknowledgedEvents = unacknowledged.size;
      current.maxUnacknowledgedEvents = Math.max(
        current.maxUnacknowledgedEvents,
        unacknowledged.size,
      );
    }
    return seq;
  };
  return nextHost;
}

// 控件交互由浏览器鼠标和键盘完成；夹具仅旁观可信事件数量。
document.addEventListener(
  "input",
  (event) => {
    if (!(event.target instanceof HTMLInputElement)) return;
    if (event.isTrusted) audit.trustedInputs++;
    else audit.untrustedInputs++;
  },
  true,
);
document.addEventListener(
  "keydown",
  (event) => {
    if (event.target instanceof HTMLInputElement && event.isTrusted)
      audit.trustedKeys++;
  },
  true,
);

function block(scope: string, index: number, source: string) {
  return (
    <IntelligentUIContext.Provider
      value={{
        enabled: true,
        scopeId: scope,
        allowEOFClose: true,
        locale: "en",
      }}
    >
      <UIBlock
        source={source}
        blockIndex={index}
        closedState="newline"
        showSource={false}
        runtimeHost={host!}
      >
        <pre>{source}</pre>
      </UIBlock>
    </IntelligentUIContext.Provider>
  );
}

function counterSource(index: number, long = false) {
  const text = `Panel ${index} keeps its own committed value while the document is scrolled. `;
  return `export default function Panel(){
    const [count,setCount]=useValue("count-${index}",0);
    return <Stack>
      <Button label={"Panel ${index}: "+count} onClick={()=>setCount(v=>v+1)}/>
      ${long ? Array.from({ length: 12 }, (_, row) => `<Card title="Section ${row + 1}"><Text>${text.repeat(3)}</Text></Card>`).join("\n") : ""}
    </Stack>;
  }`;
}

function budgetSource(label: string) {
  return `export default function Scope(){
    const [count,setCount]=useValue("count",0);
    const [shared]=useValue("shared",${JSON.stringify(label + ":" + "x".repeat(512))});
    return <Stack><Text>{"Scope "+shared.slice(0,1)}</Text>
      <Button label={"${label}: "+count} onClick={()=>setCount(v=>v+1)}/>
    </Stack>;
  }`;
}

function reset() {
  flushSync(() => root.render(null));
  host?.dispose();
  host = null;
  window.scrollTo(0, 0);
}

function start(next: "long" | "overlap" | "drag" | "budget") {
  reset();
  mode = next;
  audit = freshAudit();
  // 当前值与声明初值均计费：容纳三份快照，第四份触发同一 LRU 场景。
  host = createHost(next === "budget" ? { maxTotalSnapshotBytes: 3600 } : {});
  flushSync(() =>
    root.render(
      <main data-mode={mode}>
        <style>{`
        main { padding: 12px; max-width: 1000px; margin: 0 auto; }
        .capacity-long { margin-bottom: 760px; }
        .capacity-tail { height: 1500px; }
        .capacity-overlap { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 8px; }
        .capacity-overlap > article { min-height: 100px; }
        .capacity-drag { display: grid; grid-template-columns: 1fr 1fr; gap: 20px; }
        .capacity-budget { margin-right: 290px; }
        .capacity-budget > article { margin-bottom: 1000px; }
        .capacity-pinned { position: fixed; right: 12px; top: 12px; width: 260px; }
      `}</style>
        {next === "long" &&
          Array.from({ length: blockCount }, (_, index) => (
            <article className="capacity-long" data-index={index} key={index}>
              {block("long-document", index, counterSource(index, true))}
            </article>
          ))}
        {next === "overlap" && (
          <div className="capacity-overlap">
            {Array.from({ length: 16 }, (_, index) => (
              <article data-index={index} key={index}>
                {block("overlapping-panels", index, counterSource(index))}
              </article>
            ))}
          </div>
        )}
        {next === "drag" && (
          <div className="capacity-drag">
            <article data-index={0}>
              {block(
                "drag",
                0,
                `export default function Control(){
          const[level,setLevel]=useValue("level",10);
          return <Stack><Slider label="Load" min={0} max={100} step={1} value={level} onChange={setLevel}/>
          <Text>{"Committed: "+level}</Text></Stack>;
        }`,
              )}
            </article>
            <article data-index={1}>
              {block(
                "drag",
                1,
                `export default function Reader(){
          const[level]=useValue("level",10);return <Text>{"Linked: "+level}</Text>;
        }`,
              )}
            </article>
          </div>
        )}
        {next === "budget" && (
          <>
            <aside className="capacity-pinned" data-scope="P">
              {block("budget-P", 0, budgetSource("P"))}
            </aside>
            <div className="capacity-budget">
              {["A", "B", "C"].map((label) => (
                <article data-scope={label} key={label}>
                  {block("budget-" + label, 0, budgetSource(label))}
                </article>
              ))}
            </div>
          </>
        )}
        <div className="capacity-tail" data-tail />
      </main>,
    ),
  );
}

Object.assign(window, {
  iuiCapacity: {
    start,
    reset,
    metrics() {
      return structuredClone(audit);
    },
    release(index: number) {
      // 真实布局移出视口，仍由生产 IntersectionObserver 执行回收与空位通知。
      const article = document.querySelector<HTMLElement>(
        `article[data-index="${index}"]`,
      )!;
      article.style.position = "fixed";
      article.style.top = "-2000px";
      article.style.width = "200px";
    },
  },
});
