import { Suspense, startTransition } from "react";
import { flushSync } from "react-dom";
import { createRoot } from "react-dom/client";
import { MarkdownMessage } from "../src/markdown-message";
import { translator } from "../src/i18n";
import { UIBlock } from "../src/intelligent-ui/UIBlock";
import { IntelligentUIContext } from "../src/intelligent-ui/context";
import {
  IntelligentUIRuntimeHost,
  type BlockSnapshot,
  type WorkerLike,
} from "../src/intelligent-ui/runtime-host";
import type {
  VNode,
  WorkerRequest,
  WorkerResponse,
} from "../src/intelligent-ui/protocol";
import type { Locale } from "../src/preferences";
import "../src/style.css";

const root = createRoot(document.getElementById("root")!);
const attempts: string[] = [];
const events: unknown[][] = [];
const observers = new Set<VisibilityObserver>();
let host: IntelligentUIRuntimeHost | null = null;
let snapshotHost: SnapshotHost | null = null;
const sourceUpdates: Array<{ scopeId: string; source: string }> = [];
let speculativeRendered = false;
const never = new Promise<never>(() => {});
function UncommittedTail(): never {
  speculativeRendered = true;
  throw never;
}
function concurrentPanel(next: boolean, suspend = false) {
  return (
    <Suspense fallback={<span>等待</span>}>
      <IntelligentUIContext.Provider
        value={{
          enabled: true,
          scopeId: next ? "new-scope" : "old-scope",
          streaming: true,
          allowEOFClose: false,
          locale: "en",
        }}
      >
        <div data-index={0}>
          <UIBlock
            source={next ? "new source" : "old source"}
            blockIndex={0}
            closedState="open"
            showSource={false}
            runtimeHost={host!}
          >
            <pre>source</pre>
          </UIBlock>
        </div>
      </IntelligentUIContext.Provider>
      {suspend && <UncommittedTail />}
    </Suspense>
  );
}

// 可控观察器只驱动宿主的可见性生命周期，不依赖窗口大小或滚动时序。
class VisibilityObserver {
  target: Element | null = null;
  constructor(private callback: IntersectionObserverCallback) {
    observers.add(this);
  }
  observe(target: Element) {
    this.target = target;
  }
  disconnect() {
    observers.delete(this);
  }
  emit(isIntersecting: boolean) {
    this.callback(
      [{ target: this.target!, isIntersecting } as IntersectionObserverEntry],
      this as unknown as IntersectionObserver,
    );
  }
}
Object.assign(window, { IntersectionObserver: VisibilityObserver });

const tree: VNode = {
  type: "Stack",
  props: {},
  children: [
    {
      type: "Input",
      props: {
        label: "Local note",
        value: "",
        onChange: { __iui_handler__: "input" },
      },
      children: [],
    },
    {
      type: "Button",
      props: { label: "Local action", onClick: { __iui_handler__: "action" } },
      children: [],
    },
  ],
};

// Worker 仅返回固定树；配额、订阅和空位通知仍走生产 RuntimeHost。
class FixedWorker implements WorkerLike {
  onmessage: WorkerLike["onmessage"] = null;
  onerror: WorkerLike["onerror"] = null;
  stopped = false;
  constructor() {
    queueMicrotask(() => this.emit({ type: "ready" }));
  }
  emit(data: WorkerResponse) {
    if (!this.stopped)
      this.onmessage?.({ data } as MessageEvent<WorkerResponse>);
  }
  postMessage(req: WorkerRequest) {
    queueMicrotask(() => {
      if (req.type === "mount" || req.type === "update") {
        this.emit({
          type: "render",
          requestId: req.requestId,
          scopeId: req.scopeId,
          blockId: req.blockId,
          instanceId: req.instanceId,
          stateVersion: 0,
          tree,
        });
      }
      this.emit({ type: "done", requestId: req.requestId, ok: true });
    });
  }
  terminate() {
    this.stopped = true;
  }
}

// 状态测试只替换运行结果，不复制 RuntimeHost 的配额或恢复逻辑。
class SnapshotHost extends IntelligentUIRuntimeHost {
  listener: ((snapshot: BlockSnapshot) => void) | null = null;
  snapshot: BlockSnapshot | null = null;
  retryCalls = 0;
  retryAccepted = true;
  capacity = new Set<() => void>();
  subscribe(
    scopeId: string,
    blockId: string,
    _source: string,
    listener: (snapshot: BlockSnapshot) => void,
  ) {
    attempts.push(blockId);
    this.listener = listener;
    this.snapshot = {
      scopeId,
      blockId,
      instanceId: `snapshot-${attempts.length}`,
      status: "ready",
      tree,
      error: null,
      stateVersion: 0,
      lastAckSeq: 0,
      lastDroppedSeq: 0,
      runtimeEpoch: 0,
    };
    listener(this.snapshot);
    return {
      instanceId: this.snapshot.instanceId,
      unsubscribe: () => {
        this.listener = null;
      },
    };
  }
  subscribeCapacity(listener: () => void) {
    this.capacity.add(listener);
    return () => {
      this.capacity.delete(listener);
    };
  }
  publish(patch: Partial<BlockSnapshot>) {
    this.snapshot = { ...this.snapshot!, ...patch };
    this.listener?.(this.snapshot);
  }
  retry() {
    this.retryCalls++;
    if (this.retryAccepted)
      this.publish({
        status: "ready",
        error: null,
        runtimeEpoch: this.retryCalls,
      });
    return this.retryAccepted;
  }
  sendEvent(...args: Parameters<IntelligentUIRuntimeHost["sendEvent"]>) {
    events.push(args);
    return events.length;
  }
}

function statusPanel(
  showSource = false,
  locale: Locale = "en",
  scopeId = "status",
  source = "fixed",
) {
  return (
    <IntelligentUIContext.Provider
      value={{
        enabled: true,
        scopeId,
        allowEOFClose: true,
        locale,
        blockIdPrefix: "message-2",
      }}
    >
      <div data-index={0}>
        <UIBlock
          source={source}
          blockIndex={0}
          closedState="eof"
          showSource={showSource}
          runtimeHost={host!}
        >
          <pre>trusted fallback source</pre>
        </UIBlock>
      </div>
    </IntelligentUIContext.Provider>
  );
}

function reset() {
  flushSync(() => root.render(null));
  host?.dispose();
  host = null;
  snapshotHost = null;
  attempts.length = 0;
  events.length = 0;
}

Object.assign(window, {
  iuiHostFixture: {
    attempts,
    events,
    concurrentSetup() {
      reset();
      sourceUpdates.length = 0;
      speculativeRendered = false;
      host = snapshotHost = new SnapshotHost();
      host.updateSource = (scopeId, _blockId, source) => {
        sourceUpdates.push({ scopeId, source });
      };
      flushSync(() => root.render(concurrentPanel(false)));
    },
    concurrentSuspend() {
      startTransition(() => root.render(concurrentPanel(true, true)));
    },
    concurrentResult() {
      return { speculativeRendered, sourceUpdates };
    },
    blocks(count: number) {
      reset();
      host = new IntelligentUIRuntimeHost({
        createWorker: () => new FixedWorker(),
      });
      const subscribe = host.subscribe.bind(host);
      host.subscribe = (...args) => {
        attempts.push(args[1]);
        return subscribe(...args);
      };
      flushSync(() =>
        root.render(
          <IntelligentUIContext.Provider
            value={{
              enabled: true,
              scopeId: "quota",
              allowEOFClose: true,
              locale: "en",
            }}
          >
            {Array.from({ length: count }, (_, index) => (
              <div data-index={index} key={index}>
                <UIBlock
                  source="fixed"
                  blockIndex={index}
                  closedState="eof"
                  showSource={false}
                  runtimeHost={host!}
                >
                  <pre>source {index}</pre>
                </UIBlock>
              </div>
            ))}
          </IntelligentUIContext.Provider>,
        ),
      );
    },
    visibility(indices: number[], visible: boolean) {
      flushSync(() => {
        for (const observer of observers) {
          const index =
            observer.target?.closest<HTMLElement>("[data-index]")?.dataset
              .index;
          if (index !== undefined && indices.includes(Number(index)))
            observer.emit(visible);
        }
      });
    },
    statuses() {
      reset();
      host = snapshotHost = new SnapshotHost();
      flushSync(() => root.render(statusPanel()));
    },
    sourceMode(locale: Locale = "en", scopeId = "status", source = "fixed") {
      flushSync(() => root.render(statusPanel(true, locale, scopeId, source)));
    },
    status(patch: Partial<BlockSnapshot>, retryAccepted = true) {
      snapshotHost!.retryAccepted = retryAccepted;
      flushSync(() => snapshotHost!.publish(patch));
    },
    capacity() {
      snapshotHost!.capacity.forEach((listener) => listener());
    },
    retryCalls() {
      return snapshotHost!.retryCalls;
    },
    markdown(locale: Locale, sourceKind: "ai" | "doc", streaming = false) {
      reset();
      const source = `\`\`\`intelligent-ui\nexport default function App() { return <Text>Guest title</Text>; }${streaming ? "" : "\n```"}`;
      flushSync(() =>
        root.render(
          <MarkdownMessage
            t={translator(locale)}
            intelligentUI={{
              enabled: true,
              scopeId: "provenance",
              allowEOFClose: !streaming,
              locale,
              sourceKind,
              streaming,
            }}
          >
            {source}
          </MarkdownMessage>,
        ),
      );
    },
    reset,
  },
});
