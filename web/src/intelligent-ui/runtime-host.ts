import {
  QUOTAS,
  validateTree,
  type ExecutionPhase,
  type JsonValue,
  type VNode,
  type WorkerRequest,
  type WorkerResponse,
} from "./protocol.js";

export type BlockRuntimeStatus =
  | "loading"
  | "pending"
  | "waiting"
  | "ready"
  | "error"
  | "circuit_broken"
  | "unsupported";

export type BlockSnapshot = {
  scopeId: string;
  blockId: string;
  instanceId: string;
  status: BlockRuntimeStatus;
  tree: VNode | null;
  error: string | null;
  stateVersion: number;
  revision?: number;
  lastAckSeq: number;
  lastDroppedSeq?: number;
  droppedEventSeqs?: readonly number[];
  staleEventNotice?: boolean;
  /** 普通事件异常已回滚；与可安全重发的旧处理器 ack 分开。 */
  rejectedEventSeqs?: readonly number[];
  eventError?: string | null;
  restartNotice?: boolean;
  /** Monotonically incremented whenever the runtime restarts or retries and drops unconfirmed events. */
  runtimeEpoch: number;
  /** True when the scope's cached state was previously evicted by the page memory budget. */
  stateResetNotice?: boolean;
  /** Nonfatal declaration diagnostics from the last successful render. */
  defaultConflicts?: readonly string[];
  /** Exact source text that produced the last successful render. */
  renderedSource?: string;
};

export type WorkerLike = {
  postMessage: (msg: WorkerRequest) => void;
  terminate: () => void;
  onmessage: ((ev: MessageEvent<WorkerResponse>) => void) | null;
  onerror: ((ev: ErrorEvent) => void) | null;
};

type BlockEntry = {
  scopeId: string;
  blockId: string;
  instanceId: string;
  source: string;
  sourceIdentity?: string;
  pending: boolean;
  revision: number;
  sources: Map<number, string>;
  snapshot: BlockSnapshot;
  listeners: Set<(snap: BlockSnapshot) => void>;
  circuitBroken: boolean;
  nextEventSeq: number;
};

type ActiveExecution = {
  requestId: number;
  scopeId: string;
  blockId: string;
  instanceId: string;
  phase: ExecutionPhase;
};

type CulpritTarget = {
  scopeId: string;
  blockId: string;
  instanceId: string;
};

type QueuedRequest = {
  req: WorkerRequest;
  generation: number;
  continuous?: boolean;
};

export type RuntimeHostOptions = {
  createWorker?: () => WorkerLike;
  watchdogMs?: number;
  bootTimeoutMs?: number;
  restartWindowMs?: number;
  maxRestartsPerWindow?: number;
  maxTotalSnapshotBytes?: number;
  maxCachedScopes?: number;
};

const MAX_EVICTED_SCOPE_NOTICES = 256;

const utf8Encoder = new TextEncoder();
function estimateSnapshotBytes(values: Record<string, JsonValue>): number {
  try {
    return utf8Encoder.encode(JSON.stringify(values)).byteLength;
  } catch {
    return 0;
  }
}

function entryKey(scopeId: string, blockId: string): string {
  return `${scopeId}\0${blockId}`;
}

/** 原始围栏追加优先于解析源码，兼容闭围栏使 node.value 回收反引号或换行。 */
export function isSourceAppend(
  previousSource: string,
  source: string,
  previousIdentity?: string,
  sourceIdentity?: string,
): boolean {
  if (previousIdentity !== undefined && sourceIdentity !== undefined) {
    return sourceIdentity.startsWith(previousIdentity);
  }
  return (
    source.startsWith(previousSource) ||
    (previousSource.startsWith(source) &&
      !previousSource.slice(source.length).trim())
  );
}

let instanceCounter = 0;
export function createInstanceId(): string {
  instanceCounter += 1;
  return `inst-${instanceCounter}`;
}

function defaultCreateWorker(): WorkerLike {
  if (typeof Worker === "undefined") {
    throw new Error("Web Worker is unavailable in this environment");
  }
  return new Worker(new URL("./intelligent-ui.worker.ts", import.meta.url), {
    type: "module",
  });
}

export class IntelligentUIRuntimeHost {
  private readonly createWorkerFn: () => WorkerLike;
  private readonly watchdogMs: number;
  private readonly bootTimeoutMs: number;
  private readonly restartWindowMs: number;
  private readonly maxRestartsPerWindow: number;
  private readonly maxTotalSnapshotBytes: number;
  private readonly maxCachedScopes: number;

  private worker: WorkerLike | null = null;
  private workerReady = false;
  private unsupportedReason: string | null = null;
  private generation = 0;
  private runtimeEpoch = 0;
  private requestSeq = 0;

  private readonly capacityListeners = new Set<() => void>();
  private capacityNotificationPending = false;
  private disposed = false;
  private readonly entries = new Map<string, BlockEntry>();
  // 可见性卸载期间仍归属旧实例的已接受事件，在对应 unmount 完成前保留。
  private readonly retiringEntries = new Map<string, BlockEntry>();
  // 已派发实例与最新逻辑实例可能不同，取消待发重写时仍须卸载 Worker 中的旧实例。
  private readonly workerInstances = new Map<string, CulpritTarget>();
  // 熔断归属逻辑块，不能因离屏释放订阅而自动恢复。
  private readonly circuitBreakers = new Map<
    string,
    { scopeId: string; status: "error" | "circuit_broken"; error: string }
  >();
  private readonly scopeValues = new Map<string, Record<string, JsonValue>>();
  private readonly scopeDefaults = new Map<string, Record<string, JsonValue>>();
  private readonly scopeBytes = new Map<string, number>();
  private readonly evictedScopes = new Set<string>();
  private totalSnapshotBytes = 0;
  private readonly queue: QueuedRequest[] = [];
  private inFlight: QueuedRequest | null = null;
  private revokedRequestId: number | null = null;
  private activeExecution: ActiveExecution | null = null;

  private watchdogTimer: ReturnType<typeof setTimeout> | null = null;
  private bootTimer: ReturnType<typeof setTimeout> | null = null;
  private readonly restartTimestamps: number[] = [];

  constructor(options: RuntimeHostOptions = {}) {
    this.createWorkerFn = options.createWorker ?? defaultCreateWorker;
    this.watchdogMs = options.watchdogMs ?? QUOTAS.HARD_WATCHDOG_MS;
    this.bootTimeoutMs = options.bootTimeoutMs ?? 5000;
    this.restartWindowMs = options.restartWindowMs ?? QUOTAS.RESTART_WINDOW_MS;
    this.maxRestartsPerWindow =
      options.maxRestartsPerWindow ?? QUOTAS.MAX_RESTARTS_PER_MIN;
    this.maxTotalSnapshotBytes =
      options.maxTotalSnapshotBytes ?? QUOTAS.MAX_TOTAL_SNAPSHOT_BYTES;
    this.maxCachedScopes = options.maxCachedScopes ?? QUOTAS.MAX_CACHED_SCOPES;
  }

  public isUnsupported(): boolean {
    return this.unsupportedReason !== null;
  }

  public getGeneration(): number {
    return this.generation;
  }

  public subscribeCapacity(listener: () => void): () => void {
    this.capacityListeners.add(listener);
    return () => {
      this.capacityListeners.delete(listener);
    };
  }

  private notifyCapacity(): void {
    if (this.capacityNotificationPending || this.disposed) return;
    this.capacityNotificationPending = true;
    queueMicrotask(() => {
      this.capacityNotificationPending = false;
      if (this.disposed) return;
      for (const listener of this.capacityListeners) {
        if (this.entries.size >= QUOTAS.MAX_ACTIVE_BLOCKS) break;
        listener();
      }
    });
  }

  public subscribe(
    scopeId: string,
    blockId: string,
    source: string,
    listener: (snap: BlockSnapshot) => void,
    options: { pending?: boolean; sourceIdentity?: string } = {},
  ): { instanceId: string; unsubscribe: () => void } {
    if (this.disposed) {
      const instanceId = createInstanceId();
      listener({
        scopeId,
        blockId,
        instanceId,
        status: "unsupported",
        tree: null,
        error: "Interactive runtime was disposed",
        stateVersion: 0,
        lastAckSeq: 0,
        runtimeEpoch: this.runtimeEpoch,
      });
      return { instanceId, unsubscribe() {} };
    }
    const key = entryKey(scopeId, blockId);
    let entry = this.entries.get(key);
    const isNew = !entry;
    const instanceId = createInstanceId();

    // Enforce active block quota BEFORE inserting into `this.entries`, so rejected
    // blocks never occupy quota slots or get remounted on Worker restart.
    if (
      isNew &&
      !this.unsupportedReason &&
      this.entries.size >= QUOTAS.MAX_ACTIVE_BLOCKS
    ) {
      listener({
        scopeId,
        blockId,
        instanceId,
        status: "waiting",
        tree: null,
        error: `Active interactive block limit exceeded (${QUOTAS.MAX_ACTIVE_BLOCKS})`,
        stateVersion: 0,
        lastAckSeq: 0,
        runtimeEpoch: this.runtimeEpoch,
      });
      return {
        instanceId,
        unsubscribe: () => {},
      };
    }

    if (!entry) {
      const breaker = this.circuitBreakers.get(key);
      const wasEvicted = this.evictedScopes.delete(scopeId);
      entry = {
        scopeId,
        blockId,
        instanceId,
        source,
        sourceIdentity: options.sourceIdentity,
        pending: !!options.pending,
        revision: 1,
        sources: new Map([[1, source]]),
        snapshot: {
          scopeId,
          blockId,
          instanceId,
          status: this.unsupportedReason
            ? "unsupported"
            : (breaker?.status ?? "loading"),
          tree: null,
          error: this.unsupportedReason ?? breaker?.error ?? null,
          stateVersion: 0,
          lastAckSeq: 0,
          runtimeEpoch: this.runtimeEpoch,
          stateResetNotice: wasEvicted,
        },
        listeners: new Set([listener]),
        circuitBroken: !!breaker,
        nextEventSeq: 0,
      };
      this.entries.set(key, entry);
      if (this.scopeValues.has(scopeId)) {
        // Touch LRU order when an existing scope becomes active again.
        const existingValues = this.scopeValues.get(scopeId)!;
        this.scopeValues.delete(scopeId);
        this.scopeValues.set(scopeId, existingValues);
      }
    } else {
      this.updateSource(
        scopeId,
        blockId,
        source,
        !!options.pending,
        options.sourceIdentity,
      );
      entry.listeners.add(listener);
    }

    listener(entry.snapshot);

    if (!this.unsupportedReason && isNew && !entry.circuitBroken) {
      this.ensureWorker();
      if (!this.unsupportedReason) {
        this.enqueue({
          type: "mount",
          requestId: ++this.requestSeq,
          scopeId,
          blockId,
          instanceId: entry.instanceId,
          source: entry.source,
          pending: entry.pending,
          revision: entry.revision,
        });
      }
    }

    const activeInstanceId = entry.instanceId;
    return {
      instanceId: activeInstanceId,
      unsubscribe: () => {
        const current = this.entries.get(key);
        if (current !== entry || !current.listeners.delete(listener)) return;
        if (current.listeners.size === 0) {
          this.entries.delete(key);
          this.notifyCapacity();
          if (this.worker && !this.unsupportedReason) {
            const mounted = this.workerInstances.get(key);
            if (mounted?.instanceId === current.instanceId) {
              this.retiringEntries.set(current.instanceId, current);
            }
            this.enqueue({
              type: "unmount",
              requestId: ++this.requestSeq,
              scopeId,
              blockId,
              instanceId: mounted?.instanceId ?? current.instanceId,
            });
          } else {
            this.releaseInactiveScope(scopeId);
          }
        }
      },
    };
  }

  /** 保持订阅和逻辑实例，源码更新通过候选 runtime 原子提交。 */
  public updateSource(
    scopeId: string,
    blockId: string,
    source: string,
    pending = false,
    sourceIdentity?: string,
  ): void {
    const entry = this.entries.get(entryKey(scopeId, blockId));
    if (!entry || this.disposed || this.unsupportedReason) return;
    if (
      entry.source === source &&
      entry.pending === pending &&
      entry.sourceIdentity === sourceIdentity
    )
      return;
    const append = isSourceAppend(
      entry.source,
      source,
      entry.sourceIdentity,
      sourceIdentity,
    );
    const unchanged = entry.source === source && entry.pending === pending;
    entry.source = source;
    entry.sourceIdentity = sourceIdentity;
    entry.pending = pending;
    entry.revision++;
    if (!append) entry.sources.clear();
    entry.sources.set(entry.revision, source);
    // 熔断后仍记录最新原文与身份；只有 Retry 可以再次执行。
    if (entry.circuitBroken || (append && unchanged)) return;
    if (!append) {
      this.revokeInstance(entry.instanceId);
      entry.instanceId = createInstanceId();
      entry.nextEventSeq = 0;
      this.updateEntry(entry, {
        instanceId: entry.instanceId,
        tree: null,
        status: "loading",
        error: null,
        lastAckSeq: 0,
        lastDroppedSeq: 0,
        droppedEventSeqs: [],
        staleEventNotice: false,
        rejectedEventSeqs: [],
        eventError: null,
        restartNotice: false,
        defaultConflicts: [],
        renderedSource: undefined,
        runtimeEpoch: ++this.runtimeEpoch,
      });
    }
    this.ensureWorker();
    this.enqueue({
      type: "update",
      requestId: ++this.requestSeq,
      scopeId,
      blockId,
      instanceId: entry.instanceId,
      source,
      pending,
      revision: entry.revision,
    });
  }

  public sendEvent(
    scopeId: string,
    blockId: string,
    instanceId: string,
    handlerId: string,
    args: JsonValue[],
    options?: { continuous?: boolean },
  ): number | null {
    if (this.disposed || this.unsupportedReason) return null;
    const entry = this.entries.get(entryKey(scopeId, blockId));
    if (!entry || entry.instanceId !== instanceId || entry.circuitBroken) {
      return null;
    }
    this.ensureWorker();
    if (this.unsupportedReason) return null;

    const eventSeq = ++entry.nextEventSeq;
    this.enqueue(
      {
        type: "event",
        requestId: ++this.requestSeq,
        scopeId,
        blockId,
        instanceId,
        handlerId,
        eventSeq,
        args,
      },
      options?.continuous,
    );
    return eventSeq;
  }

  public retry(scopeId: string, blockId: string): boolean {
    if (this.disposed || this.unsupportedReason) return false;
    const key = entryKey(scopeId, blockId);
    const entry = this.entries.get(key);
    if (!entry) return false;
    this.revokeInstance(entry.instanceId);
    this.circuitBreakers.delete(key);
    const nextInstanceId = createInstanceId();
    entry.instanceId = nextInstanceId;
    entry.circuitBroken = false;
    entry.nextEventSeq = 0;
    this.runtimeEpoch += 1;
    this.updateEntry(entry, {
      instanceId: nextInstanceId,
      status: "loading",
      error: null,
      tree: null,
      lastAckSeq: 0,
      lastDroppedSeq: 0,
      droppedEventSeqs: [],
      staleEventNotice: false,
      rejectedEventSeqs: [],
      eventError: null,
      restartNotice: false,
      defaultConflicts: [],
      renderedSource: undefined,
      runtimeEpoch: this.runtimeEpoch,
    });
    this.ensureWorker();
    if (this.unsupportedReason) return false;
    this.enqueue({
      type: "mount",
      requestId: ++this.requestSeq,
      scopeId,
      blockId,
      instanceId: nextInstanceId,
      source: entry.source,
      pending: entry.pending,
      revision: entry.revision,
    });
    return true;
  }

  public disposeScope(scopeId: string): void {
    if (this.disposed) return;
    // 离开答复后不再执行排队动作；已发出的动作仍需等 done 释放调度器，
    // 但其迟到的提交不能重新创建已清理的快照。
    for (let index = this.queue.length - 1; index >= 0; index--) {
      if (this.queue[index].req.scopeId === scopeId)
        this.queue.splice(index, 1);
    }
    if (this.inFlight?.req.scopeId === scopeId) {
      this.revokedRequestId = this.inFlight.req.requestId;
    }
    this.deleteScopeSnapshot(scopeId);
    this.evictedScopes.delete(scopeId);
    for (const [key, breaker] of this.circuitBreakers) {
      if (breaker.scopeId === scopeId) this.circuitBreakers.delete(key);
    }
    for (const [instanceId, entry] of this.retiringEntries) {
      if (entry.scopeId === scopeId) this.retiringEntries.delete(instanceId);
    }
    for (const [key, entry] of this.entries.entries()) {
      if (entry.scopeId === scopeId) {
        this.entries.delete(key);
      }
    }
    this.notifyCapacity();
    if (this.worker && !this.unsupportedReason) {
      this.enqueue({
        type: "disposeScope",
        requestId: ++this.requestSeq,
        scopeId,
      });
    }
  }

  public dispose(): void {
    this.disposed = true;
    this.generation++;
    this.capacityListeners.clear();
    this.clearWatchdog();
    this.clearBootTimer();
    if (this.worker) {
      try {
        this.worker.terminate();
      } catch {
        // Ignore
      }
      this.worker = null;
    }
    this.workerReady = false;
    this.queue.length = 0;
    this.inFlight = null;
    this.activeExecution = null;
    this.entries.clear();
    this.retiringEntries.clear();
    this.workerInstances.clear();
    this.circuitBreakers.clear();
    this.scopeValues.clear();
    this.scopeDefaults.clear();
    this.scopeBytes.clear();
    this.evictedScopes.clear();
    this.totalSnapshotBytes = 0;
  }

  private ensureWorker(): void {
    if (this.disposed || this.worker || this.unsupportedReason) return;
    this.generation += 1;
    const gen = this.generation;
    this.workerReady = false;

    let worker: WorkerLike;
    try {
      worker = this.createWorkerFn();
    } catch (err) {
      this.markUnsupported(
        err instanceof Error ? err.message : "Unable to start sandbox Worker",
      );
      return;
    }

    this.worker = worker;
    this.clearBootTimer();
    this.bootTimer = setTimeout(() => {
      if (gen !== this.generation || this.workerReady) return;
      this.markUnsupported("Sandbox Worker initialization timed out");
    }, this.bootTimeoutMs);

    worker.onmessage = (event: MessageEvent<WorkerResponse>) => {
      if (gen !== this.generation) return;
      this.handleWorkerMessage(event.data);
    };

    worker.onerror = () => {
      if (gen !== this.generation) return;
      if (!this.workerReady) {
        this.markUnsupported(
          "Sandbox Worker failed to load (CSP or WASM error)",
        );
      } else {
        this.handleCrashOrTimeout("Sandbox Worker crashed unexpectedly");
      }
    };
  }

  private enqueue(req: WorkerRequest, continuous = false): void {
    // 只合并相邻源码快照，不跨过输入事件，避免改变点击与源码的先后关系。
    const last = this.queue.at(-1)?.req;
    if (
      req.type === "update" &&
      last?.type === "update" &&
      last.scopeId === req.scopeId &&
      last.blockId === req.blockId &&
      last.instanceId === req.instanceId
    )
      this.queue.pop();
    if (continuous && req.type === "event") {
      for (let i = this.queue.length - 1; i >= 0; i--) {
        const item = this.queue[i];
        const queued = item.req;
        // 不跨过离散事件重排，也不能把另一个控件的待发值覆盖掉。
        if (queued.type === "event" && !item.continuous) break;
        if (
          queued.type === "event" &&
          queued.scopeId === req.scopeId &&
          queued.blockId === req.blockId &&
          queued.instanceId === req.instanceId &&
          queued.handlerId === req.handlerId
        ) {
          this.queue.splice(i, 1);
          break;
        }
      }
    }
    this.queue.push({ req, generation: this.generation, continuous });
    this.pumpQueue();
  }

  private pumpQueue(): void {
    if (
      !this.worker ||
      !this.workerReady ||
      this.inFlight ||
      this.unsupportedReason
    ) {
      return;
    }
    while (this.queue.length > 0) {
      const next = this.queue.shift()!;
      if (next.generation !== this.generation) continue;
      const req = next.req;
      if (
        req.type === "mount" ||
        req.type === "update" ||
        req.type === "event"
      ) {
        const current = this.entries.get(entryKey(req.scopeId, req.blockId));
        const entry =
          current?.instanceId === req.instanceId
            ? current
            : req.type === "event"
              ? this.retiringEntries.get(req.instanceId)
              : undefined;
        // 离屏只保留已经接受的事件；未开始的源码不得再执行或初始化共享状态。
        if (!entry || entry.circuitBroken) continue;
        if (req.type === "mount" || req.type === "update") {
          const values = this.scopeValues.get(req.scopeId);
          if (values && Object.keys(values).length > 0) {
            req.initialValues = values;
          }
          const defaults = this.scopeDefaults.get(req.scopeId);
          if (defaults && Object.keys(defaults).length > 0) {
            req.initialDefaults = defaults;
          }
          this.workerInstances.set(entryKey(req.scopeId, req.blockId), {
            scopeId: req.scopeId,
            blockId: req.blockId,
            instanceId: req.instanceId,
          });
        }
      }
      this.inFlight = next;
      // Arm request-level watchdog immediately so hangs before `started` cannot stall the queue.
      this.startWatchdog();
      try {
        this.worker.postMessage(next.req);
      } catch (err) {
        this.clearWatchdog();
        this.inFlight = null;
        this.markUnsupported(
          err instanceof Error
            ? err.message
            : "Failed to communicate with Worker",
        );
      }
      return;
    }
  }

  private revokeInstance(instanceId: string): void {
    this.retiringEntries.delete(instanceId);
    for (let index = this.queue.length - 1; index >= 0; index--) {
      const req = this.queue[index].req;
      if (
        (req.type === "mount" ||
          req.type === "update" ||
          req.type === "event") &&
        req.instanceId === instanceId
      )
        this.queue.splice(index, 1);
    }
    const req = this.inFlight?.req;
    if (req && "instanceId" in req && req.instanceId === instanceId) {
      if (req.type === "event" && this.revokedRequestId !== req.requestId) {
        // The Worker may finish this synchronous event before it can receive
        // cancellation. Restore the last accepted snapshot ahead of all queued
        // work, not merely suppress the event's late commit message.
        this.queue.unshift({
          req: {
            type: "restoreScope",
            requestId: ++this.requestSeq,
            scopeId: req.scopeId,
            blockId: req.blockId,
            instanceId,
            values: this.scopeValues.get(req.scopeId) ?? {},
            defaults: this.scopeDefaults.get(req.scopeId) ?? {},
          },
          generation: this.generation,
        });
      }
      this.revokedRequestId = req.requestId;
    }
  }

  private matchingEntry(target: CulpritTarget): BlockEntry | undefined {
    const current = this.entries.get(entryKey(target.scopeId, target.blockId));
    const entry =
      current?.instanceId === target.instanceId
        ? current
        : this.retiringEntries.get(target.instanceId);
    return entry?.scopeId === target.scopeId && entry.blockId === target.blockId
      ? entry
      : undefined;
  }

  private matchesInFlight(msg: CulpritTarget & { requestId: number }): boolean {
    const req = this.inFlight?.req;
    if (
      !req ||
      req.requestId !== msg.requestId ||
      req.scopeId !== msg.scopeId ||
      this.revokedRequestId === req.requestId
    )
      return false;
    if (
      req.type === "mount" ||
      req.type === "update" ||
      req.type === "event" ||
      req.type === "restoreScope"
    ) {
      if (req.blockId === msg.blockId) return req.instanceId === msg.instanceId;
      // 事件的联动重绘沿用原请求号，但必须对应同 scope 中实际派发过的实例。
      return (
        (req.type === "event" || req.type === "restoreScope") &&
        this.workerInstances.get(entryKey(msg.scopeId, msg.blockId))
          ?.instanceId === msg.instanceId
      );
    }
    return false;
  }

  private breakCircuit(
    target: CulpritTarget,
    error: string,
    status: "error" | "circuit_broken",
  ): void {
    const entry = this.matchingEntry(target);
    if (!entry) return;
    this.circuitBreakers.set(entryKey(target.scopeId, target.blockId), {
      scopeId: target.scopeId,
      status,
      error,
    });
    entry.circuitBroken = true;
    this.revokeInstance(target.instanceId);
    this.updateEntry(entry, {
      status,
      error,
      defaultConflicts: [],
      renderedSource: undefined,
    });
    const current = this.entries.get(entryKey(target.scopeId, target.blockId));
    if (current && current !== entry) {
      current.circuitBroken = true;
      this.revokeInstance(current.instanceId);
      this.updateEntry(current, {
        status,
        error,
        defaultConflicts: [],
        renderedSource: undefined,
      });
    }
  }

  private handleWorkerMessage(msg: WorkerResponse): void {
    if (!msg || typeof msg !== "object") return;
    switch (msg.type) {
      case "ready": {
        this.workerReady = true;
        this.clearBootTimer();
        this.pumpQueue();
        return;
      }
      case "boot_error": {
        this.markUnsupported(
          msg.message || "Sandbox Worker failed to initialize",
        );
        return;
      }
      case "started": {
        if (!this.matchesInFlight(msg)) return;
        this.activeExecution = {
          requestId: msg.requestId,
          scopeId: msg.scopeId,
          blockId: msg.blockId,
          instanceId: msg.instanceId,
          phase: msg.phase,
        };
        this.startWatchdog();
        return;
      }
      case "finished": {
        if (!this.matchesInFlight(msg)) return;
        if (
          this.activeExecution &&
          this.activeExecution.requestId === msg.requestId &&
          this.activeExecution.scopeId === msg.scopeId &&
          this.activeExecution.blockId === msg.blockId &&
          this.activeExecution.instanceId === msg.instanceId &&
          this.activeExecution.phase === msg.phase
        ) {
          this.activeExecution = null;
        }
        // Keep watchdog armed until `done` arrives (covers post-execution validateTree/render).
        if (this.inFlight) {
          this.startWatchdog();
        } else {
          this.clearWatchdog();
        }
        return;
      }
      case "pending": {
        if (!this.matchesInFlight(msg)) return;
        const entry = this.entries.get(entryKey(msg.scopeId, msg.blockId));
        if (
          !entry ||
          entry.instanceId !== msg.instanceId ||
          entry.circuitBroken
        )
          return;
        if (entry.snapshot.status === "loading")
          this.updateEntry(entry, { status: "pending" });
        return;
      }
      case "render": {
        if (!this.matchesInFlight(msg)) return;
        const entry = this.entries.get(entryKey(msg.scopeId, msg.blockId));
        if (
          !entry ||
          entry.instanceId !== msg.instanceId ||
          entry.circuitBroken
        ) {
          return;
        }
        if (
          msg.revision !== undefined &&
          msg.revision < (entry.snapshot.revision ?? 0)
        )
          return;
        const validated = validateTree(msg.tree);
        if (!validated.ok) {
          this.updateEntry(entry, {
            status: "error",
            error: validated.error,
            defaultConflicts: [],
            renderedSource: undefined,
          });
          return;
        }
        if (msg.scopeValues) {
          this.recordScopeSnapshot(
            msg.scopeId,
            msg.scopeValues,
            msg.scopeDefaults,
          );
        }
        const renderedSource =
          msg.revision !== undefined
            ? (entry.sources.get(msg.revision) ?? entry.source)
            : entry.source;
        if (msg.revision !== undefined) {
          for (const rev of entry.sources.keys()) {
            if (rev < msg.revision) entry.sources.delete(rev);
          }
        }
        this.updateEntry(entry, {
          status: "ready",
          tree: validated.tree,
          error: null,
          stateVersion: msg.stateVersion,
          revision: msg.revision,
          renderedSource,
          defaultConflicts: [
            ...new Set(
              (msg.defaultConflicts ?? [])
                .slice(0, QUOTAS.MAX_SCOPE_KEYS)
                .filter(
                  (key) =>
                    typeof key === "string" &&
                    key.length > 0 &&
                    key.length <= 128,
                ),
            ),
          ],
          eventError: msg.ackSeq ? null : entry.snapshot.eventError,
          staleEventNotice: msg.ackSeq
            ? false
            : entry.snapshot.staleEventNotice,
          restartNotice: msg.ackSeq ? false : entry.snapshot.restartNotice,
          lastAckSeq:
            typeof msg.ackSeq === "number"
              ? Math.max(entry.snapshot.lastAckSeq, msg.ackSeq)
              : entry.snapshot.lastAckSeq,
          stateResetNotice:
            typeof msg.ackSeq === "number" && msg.ackSeq > 0
              ? false
              : entry.snapshot.stateResetNotice,
        });
        return;
      }
      case "commit": {
        const req = this.inFlight?.req;
        // 提交属于在途事件而非仍可见的展示块，滚出视口不应丢失已提交输入。
        if (
          !req ||
          req.type !== "event" ||
          req.requestId !== msg.requestId ||
          this.revokedRequestId === req.requestId ||
          req.scopeId !== msg.scopeId ||
          req.blockId !== msg.blockId ||
          req.instanceId !== msg.instanceId ||
          !this.matchingEntry(msg) ||
          this.matchingEntry(msg)?.circuitBroken
        )
          return;
        this.recordScopeSnapshot(
          msg.scopeId,
          msg.scopeValues,
          msg.scopeDefaults,
        );
        return;
      }
      case "ack": {
        const req = this.inFlight?.req;
        if (
          !this.matchesInFlight(msg) ||
          req?.type !== "event" ||
          req.blockId !== msg.blockId ||
          req.instanceId !== msg.instanceId ||
          req.eventSeq !== msg.ackSeq
        )
          return;
        const entry = this.entries.get(entryKey(msg.scopeId, msg.blockId));
        if (
          !entry ||
          entry.instanceId !== msg.instanceId ||
          entry.circuitBroken
        )
          return;
        this.updateEntry(entry, {
          lastAckSeq: Math.max(entry.snapshot.lastAckSeq, msg.ackSeq),
          lastDroppedSeq: msg.ackSeq,
          staleEventNotice:
            !this.inFlight?.continuous || entry.snapshot.staleEventNotice,
          droppedEventSeqs: this.inFlight?.continuous
            ? [...(entry.snapshot.droppedEventSeqs ?? []), msg.ackSeq].slice(
                -QUOTAS.MAX_HANDLERS * 2,
              )
            : entry.snapshot.droppedEventSeqs,
          stateResetNotice: false,
        });
        return;
      }
      case "error": {
        if (!this.matchesInFlight(msg)) return;
        const entry = this.matchingEntry(msg);
        if (!entry || entry.circuitBroken) return;
        const req = this.inFlight?.req;
        // 只有尚未提交的普通事件异常可恢复；后续渲染失败不能冒充输入回滚。
        if (
          !msg.hard &&
          msg.phase === "event" &&
          req?.type === "event" &&
          req.blockId === msg.blockId &&
          req.instanceId === msg.instanceId &&
          req.eventSeq === msg.ackSeq &&
          entry.snapshot.tree !== null
        ) {
          this.updateEntry(entry, {
            lastAckSeq: Math.max(entry.snapshot.lastAckSeq, req.eventSeq),
            rejectedEventSeqs: [
              ...(entry.snapshot.rejectedEventSeqs ?? []),
              req.eventSeq,
            ].slice(-QUOTAS.MAX_HANDLERS * 2),
            eventError: msg.message,
          });
          return;
        }
        if (msg.hard) this.breakCircuit(msg, msg.message, "error");
        this.updateEntry(entry, {
          status: "error",
          error: msg.message,
          defaultConflicts: [],
          renderedSource: undefined,
          lastAckSeq:
            typeof msg.ackSeq === "number"
              ? Math.max(entry.snapshot.lastAckSeq, msg.ackSeq)
              : entry.snapshot.lastAckSeq,
        });
        return;
      }
      case "done": {
        const req = this.inFlight?.req;
        if (!req || req.requestId !== msg.requestId) return;
        this.clearWatchdog();
        this.activeExecution = null;
        if (!msg.ok && msg.message && !this.workerReady) {
          this.markUnsupported(msg.message);
          return;
        }
        this.inFlight = null;
        this.revokedRequestId = null;
        if (req.type === "unmount" || req.type === "restoreScope") {
          const key = entryKey(req.scopeId, req.blockId);
          if (this.workerInstances.get(key)?.instanceId === req.instanceId) {
            this.workerInstances.delete(key);
          }
          this.retiringEntries.delete(req.instanceId);
          this.releaseInactiveScope(req.scopeId);
        } else if (req.type === "disposeScope") {
          for (const [key, target] of this.workerInstances) {
            if (target.scopeId === req.scopeId)
              this.workerInstances.delete(key);
          }
        }
        this.pumpQueue();
        return;
      }
    }
  }

  private startWatchdog(): void {
    this.clearWatchdog();
    const expectedGen = this.generation;
    this.watchdogTimer = setTimeout(() => {
      if (
        expectedGen !== this.generation ||
        (!this.activeExecution && !this.inFlight)
      ) {
        return;
      }
      this.handleCrashOrTimeout(
        "Execution exceeded hard watchdog timeout (800ms)",
      );
    }, this.watchdogMs);
  }

  private clearWatchdog(): void {
    if (this.watchdogTimer !== null) {
      clearTimeout(this.watchdogTimer);
      this.watchdogTimer = null;
    }
  }

  private clearBootTimer(): void {
    if (this.bootTimer !== null) {
      clearTimeout(this.bootTimer);
      this.bootTimer = null;
    }
  }

  private resolveCulprit(): CulpritTarget | null {
    if (this.activeExecution) {
      return {
        scopeId: this.activeExecution.scopeId,
        blockId: this.activeExecution.blockId,
        instanceId: this.activeExecution.instanceId,
      };
    }
    const req = this.inFlight?.req;
    if (
      req &&
      (req.type === "mount" || req.type === "update" || req.type === "event")
    ) {
      return {
        scopeId: req.scopeId,
        blockId: req.blockId,
        instanceId: req.instanceId,
      };
    }
    return null;
  }

  private handleCrashOrTimeout(reason: string): void {
    this.clearWatchdog();
    this.clearBootTimer();

    // Attribute to `activeExecution` first, falling back to `inFlight` for crashes/hangs
    // occurring before `started` or after `finished` (e.g. transpiler / validateTree).
    const culprit = this.resolveCulprit();
    this.activeExecution = null;

    if (this.worker) {
      try {
        this.worker.terminate();
      } catch {
        // Ignore
      }
      this.worker = null;
    }
    this.workerReady = false;

    // Never replay in-flight or queued unconfirmed events from the dead generation.
    this.inFlight = null;
    this.queue.length = 0;

    if (culprit) this.breakCircuit(culprit, reason, "circuit_broken");
    this.workerInstances.clear();
    this.retiringEntries.clear();
    this.revokedRequestId = null;

    const now = Date.now();
    while (
      this.restartTimestamps.length > 0 &&
      now - this.restartTimestamps[0] > this.restartWindowMs
    ) {
      this.restartTimestamps.shift();
    }
    this.restartTimestamps.push(now);

    if (this.restartTimestamps.length > this.maxRestartsPerWindow) {
      this.markUnsupported(
        "Interactive runtime disabled after repeated timeouts; refresh the page to retry",
      );
      return;
    }

    // Restart Worker for remaining healthy blocks (preserving already-committed snapshots).
    const healthyEntries = [...this.entries.values()].filter(
      (entry) => !entry.circuitBroken,
    );
    if (healthyEntries.length === 0) return;

    this.ensureWorker();
    if (this.unsupportedReason) return;

    // Advance runtimeEpoch and reset ack sequence for surviving blocks so controlled
    // inputs (Slider/Input) discard unconfirmed local drafts from the dead generation.
    this.runtimeEpoch += 1;
    for (const entry of healthyEntries) {
      entry.nextEventSeq = 0;
      entry.instanceId = createInstanceId();
      this.updateEntry(entry, {
        instanceId: entry.instanceId,
        status: "loading",
        tree: null,
        lastAckSeq: 0,
        lastDroppedSeq: 0,
        droppedEventSeqs: [],
        staleEventNotice: false,
        rejectedEventSeqs: [],
        eventError: null,
        restartNotice: true,
        defaultConflicts: [],
        renderedSource: undefined,
        runtimeEpoch: this.runtimeEpoch,
      });
      this.enqueue({
        type: "mount",
        requestId: ++this.requestSeq,
        scopeId: entry.scopeId,
        blockId: entry.blockId,
        instanceId: entry.instanceId,
        source: entry.source,
        pending: entry.pending,
        revision: entry.revision,
      });
    }
  }

  private markUnsupported(reason: string): void {
    this.unsupportedReason = reason;
    this.clearWatchdog();
    this.clearBootTimer();
    if (this.worker) {
      try {
        this.worker.terminate();
      } catch {
        // Ignore
      }
      this.worker = null;
    }
    this.workerReady = false;
    this.inFlight = null;
    this.activeExecution = null;
    this.queue.length = 0;
    this.workerInstances.clear();
    this.retiringEntries.clear();
    this.revokedRequestId = null;

    for (const entry of this.entries.values()) {
      this.updateEntry(entry, {
        status: "unsupported",
        error: reason,
        defaultConflicts: [],
        renderedSource: undefined,
      });
    }
  }

  private releaseInactiveScope(scopeId: string): void {
    if (this.hasActiveEntriesForScope(scopeId)) return;
    // 排队事件可能直到 unmount 前才首次提交，必须在回收完成后检查快照。
    const values = this.scopeValues.get(scopeId);
    if (!values || Object.keys(values).length === 0) {
      this.deleteScopeSnapshot(scopeId);
      if (this.worker && !this.unsupportedReason) {
        this.enqueue({
          type: "disposeScope",
          requestId: ++this.requestSeq,
          scopeId,
        });
      }
    } else {
      this.evictInactiveScopes();
    }
  }

  private hasActiveEntriesForScope(scopeId: string): boolean {
    for (const entry of this.entries.values()) {
      if (entry.scopeId === scopeId) return true;
    }
    for (const entry of this.retiringEntries.values()) {
      if (entry.scopeId === scopeId) return true;
    }
    return false;
  }

  private deleteScopeSnapshot(scopeId: string): void {
    const prevBytes = this.scopeBytes.get(scopeId) ?? 0;
    if (prevBytes > 0) {
      this.totalSnapshotBytes = Math.max(
        0,
        this.totalSnapshotBytes - prevBytes,
      );
      this.scopeBytes.delete(scopeId);
    }
    this.scopeValues.delete(scopeId);
    this.scopeDefaults.delete(scopeId);
  }

  private markScopeEvicted(scopeId: string): void {
    this.evictedScopes.delete(scopeId);
    this.evictedScopes.add(scopeId);
    if (this.evictedScopes.size > MAX_EVICTED_SCOPE_NOTICES) {
      const oldest = this.evictedScopes.values().next().value;
      if (oldest !== undefined) {
        this.evictedScopes.delete(oldest);
      }
    }
  }

  private evictInactiveScopes(excludeScopeId?: string): void {
    if (
      this.totalSnapshotBytes <= this.maxTotalSnapshotBytes &&
      this.scopeValues.size <= this.maxCachedScopes
    ) {
      return;
    }
    for (const candidateScope of [...this.scopeValues.keys()]) {
      if (
        this.totalSnapshotBytes <= this.maxTotalSnapshotBytes &&
        this.scopeValues.size <= this.maxCachedScopes
      ) {
        break;
      }
      if (candidateScope === excludeScopeId) continue;
      if (this.hasActiveEntriesForScope(candidateScope)) continue;
      const hadState =
        Object.keys(this.scopeValues.get(candidateScope) ?? {}).length > 0;
      this.deleteScopeSnapshot(candidateScope);
      for (const [key, breaker] of this.circuitBreakers) {
        if (breaker.scopeId === candidateScope)
          this.circuitBreakers.delete(key);
      }
      if (hadState) {
        this.markScopeEvicted(candidateScope);
      }
      if (this.worker && !this.unsupportedReason) {
        this.enqueue({
          type: "disposeScope",
          requestId: ++this.requestSeq,
          scopeId: candidateScope,
        });
      }
    }
  }

  private recordScopeSnapshot(
    scopeId: string,
    values: Record<string, JsonValue>,
    defaults = this.scopeDefaults.get(scopeId) ?? {},
  ): void {
    const prevBytes = this.scopeBytes.get(scopeId) ?? 0;
    const nextBytes =
      estimateSnapshotBytes(values) + estimateSnapshotBytes(defaults);
    this.scopeDefaults.set(scopeId, defaults);
    this.scopeValues.delete(scopeId);
    this.scopeValues.set(scopeId, values);
    this.scopeBytes.set(scopeId, nextBytes);
    this.totalSnapshotBytes =
      Math.max(0, this.totalSnapshotBytes - prevBytes) + nextBytes;
    this.evictedScopes.delete(scopeId);

    this.evictInactiveScopes(scopeId);
  }

  private updateEntry(entry: BlockEntry, patch: Partial<BlockSnapshot>): void {
    entry.snapshot = { ...entry.snapshot, ...patch };
    for (const listener of entry.listeners) {
      listener(entry.snapshot);
    }
  }
}

let singletonHost: IntelligentUIRuntimeHost | null = null;

export function resetIntelligentUIRuntimeHost(): void {
  singletonHost?.dispose();
  singletonHost = null;
}

export function getIntelligentUIRuntimeHost(): IntelligentUIRuntimeHost {
  if (!singletonHost) {
    singletonHost = new IntelligentUIRuntimeHost();
  }
  return singletonHost;
}
