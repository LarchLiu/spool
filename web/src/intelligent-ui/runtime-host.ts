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
  lastAckSeq: number;
  lastDroppedSeq?: number;
  droppedEventSeqs?: readonly number[];
  staleEventNotice?: boolean;
  /** Monotonically incremented whenever the runtime restarts or retries and drops unconfirmed events. */
  runtimeEpoch: number;
  /** True when the scope's cached state was previously evicted by the page memory budget. */
  stateResetNotice?: boolean;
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

let instanceCounter = 0;
export function createInstanceId(): string {
  instanceCounter += 1;
  return `inst-${instanceCounter}`;
}

function defaultCreateWorker(): WorkerLike {
  if (typeof Worker === "undefined") {
    throw new Error("Web Worker is unavailable in this environment");
  }
  return new Worker(
    new URL("./intelligent-ui.worker.ts", import.meta.url),
    { type: "module" },
  );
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
  private readonly scopeValues = new Map<string, Record<string, JsonValue>>();
  private readonly scopeBytes = new Map<string, number>();
  private readonly evictedScopes = new Set<string>();
  private totalSnapshotBytes = 0;
  private readonly queue: QueuedRequest[] = [];
  private inFlight: QueuedRequest | null = null;
  private disposedScopeRequestId: number | null = null;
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
    this.maxCachedScopes =
      options.maxCachedScopes ?? QUOTAS.MAX_CACHED_SCOPES;
  }

  public isUnsupported(): boolean {
    return this.unsupportedReason !== null;
  }

  public getGeneration(): number {
    return this.generation;
  }

  public subscribeCapacity(listener: () => void): () => void {
    this.capacityListeners.add(listener);
    return () => { this.capacityListeners.delete(listener); };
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
  ): { instanceId: string; unsubscribe: () => void } {
    if (this.disposed) {
      const instanceId = createInstanceId();
      listener({ scopeId, blockId, instanceId, status: "unsupported", tree: null,
        error: "Interactive runtime was disposed", stateVersion: 0, lastAckSeq: 0,
        runtimeEpoch: this.runtimeEpoch });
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
      const wasEvicted = this.evictedScopes.delete(scopeId);
      entry = {
        scopeId,
        blockId,
        instanceId,
        source,
        snapshot: {
          scopeId,
          blockId,
          instanceId,
          status: this.unsupportedReason ? "unsupported" : "loading",
          tree: null,
          error: this.unsupportedReason,
          stateVersion: 0,
          lastAckSeq: 0,
          runtimeEpoch: this.runtimeEpoch,
          stateResetNotice: wasEvicted,
        },
        listeners: new Set([listener]),
        circuitBroken: false,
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
      entry.listeners.add(listener);
      if (entry.source !== source) {
        entry.source = source;
        entry.instanceId = instanceId;
        entry.circuitBroken = false;
        entry.nextEventSeq = 0;
        entry.snapshot = {
          ...entry.snapshot,
          instanceId,
          status: this.unsupportedReason ? "unsupported" : "loading",
          error: this.unsupportedReason,
          lastAckSeq: 0,
          lastDroppedSeq: 0,
          droppedEventSeqs: [],
          staleEventNotice: false,
          runtimeEpoch: ++this.runtimeEpoch,
        };
      }
    }

    listener(entry.snapshot);

    if (!this.unsupportedReason && (isNew || entry.instanceId === instanceId)) {
      this.ensureWorker();
      if (!this.unsupportedReason) {
        this.enqueue({
          type: isNew ? "mount" : "update",
          requestId: ++this.requestSeq,
          scopeId,
          blockId,
          instanceId: entry.instanceId,
          source: entry.source,
          ...(isNew ? { initialValues: this.scopeValues.get(scopeId) } : {}),
        });
      }
    }

    const activeInstanceId = entry.instanceId;
    return {
      instanceId: activeInstanceId,
      unsubscribe: () => {
        const current = this.entries.get(key);
        if (!current) return;
        current.listeners.delete(listener);
        if (current.listeners.size === 0) {
          this.entries.delete(key);
          this.notifyCapacity();
          if (this.worker && !this.unsupportedReason) {
            this.enqueue({
              type: "unmount",
              requestId: ++this.requestSeq,
              scopeId,
              blockId,
              instanceId: current.instanceId,
            });
          }
          if (!this.hasActiveEntriesForScope(scopeId)) {
            const cached = this.scopeValues.get(scopeId);
            if (!cached || Object.keys(cached).length === 0) {
              // 无快照的失败块和空 scope 都不含可恢复状态，最后一个订阅离开时立即回收。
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
        }
      },
    };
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
    this.enqueue({
      type: "event",
      requestId: ++this.requestSeq,
      scopeId,
      blockId,
      instanceId,
      handlerId,
      eventSeq,
      args,
    }, options?.continuous);
    return eventSeq;
  }

  public retry(scopeId: string, blockId: string): boolean {
    if (this.unsupportedReason) return false;
    const entry = this.entries.get(entryKey(scopeId, blockId));
    if (!entry) return false;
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
      initialValues: this.scopeValues.get(scopeId),
    });
    return true;
  }

  public disposeScope(scopeId: string): void {
    if (this.disposed) return;
    // 离开答复后不再执行排队动作；已发出的动作仍需等 done 释放调度器，
    // 但其迟到的提交不能重新创建已清理的快照。
    for (let index = this.queue.length - 1; index >= 0; index--) {
      if (this.queue[index].req.scopeId === scopeId) this.queue.splice(index, 1);
    }
    if (this.inFlight?.req.scopeId === scopeId) {
      this.disposedScopeRequestId = this.inFlight.req.requestId;
    }
    this.deleteScopeSnapshot(scopeId);
    this.evictedScopes.delete(scopeId);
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
    this.scopeValues.clear();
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
        this.markUnsupported("Sandbox Worker failed to load (CSP or WASM error)");
      } else {
        this.handleCrashOrTimeout("Sandbox Worker crashed unexpectedly");
      }
    };
  }

  private enqueue(req: WorkerRequest, continuous = false): void {
    if (continuous && req.type === "event") {
      for (let i = this.queue.length - 1; i >= 0; i--) {
        const item = this.queue[i];
        const queued = item.req;
        // 不跨过离散事件重排，也不能把另一个控件的待发值覆盖掉。
        if (queued.type === "event" && !item.continuous) break;
        if (queued.type === "event" && queued.scopeId === req.scopeId &&
            queued.blockId === req.blockId && queued.instanceId === req.instanceId &&
            queued.handlerId === req.handlerId) {
          this.queue.splice(i, 1);
          break;
        }
      }
    }
    this.queue.push({ req, generation: this.generation, continuous });
    this.pumpQueue();
  }

  private pumpQueue(): void {
    if (!this.worker || !this.workerReady || this.inFlight || this.unsupportedReason) {
      return;
    }
    while (this.queue.length > 0) {
      const next = this.queue.shift()!;
      if (next.generation !== this.generation) continue;
      this.inFlight = next;
      // Arm request-level watchdog immediately so hangs before `started` cannot stall the queue.
      this.startWatchdog();
      try {
        this.worker.postMessage(next.req);
      } catch (err) {
        this.clearWatchdog();
        this.inFlight = null;
        this.markUnsupported(
          err instanceof Error ? err.message : "Failed to communicate with Worker",
        );
      }
      return;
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
        if (
          this.activeExecution &&
          this.activeExecution.requestId === msg.requestId &&
          this.activeExecution.blockId === msg.blockId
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
      case "render": {
        const entry = this.entries.get(entryKey(msg.scopeId, msg.blockId));
        if (!entry || entry.instanceId !== msg.instanceId || entry.circuitBroken) {
          return;
        }
        const validated = validateTree(msg.tree);
        if (!validated.ok) {
          this.updateEntry(entry, { status: "error", error: validated.error });
          return;
        }
        if (msg.scopeValues) {
          this.recordScopeSnapshot(msg.scopeId, msg.scopeValues);
        }
        this.updateEntry(entry, {
          status: "ready",
          tree: validated.tree,
          error: null,
          stateVersion: msg.stateVersion,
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
        if (!req || req.type !== "event" || req.requestId !== msg.requestId ||
            this.disposedScopeRequestId === req.requestId ||
            req.scopeId !== msg.scopeId || req.blockId !== msg.blockId ||
            req.instanceId !== msg.instanceId) return;
        this.recordScopeSnapshot(msg.scopeId, msg.scopeValues);
        return;
      }
      case "ack": {
        const entry = this.entries.get(entryKey(msg.scopeId, msg.blockId));
        if (!entry || entry.instanceId !== msg.instanceId || entry.circuitBroken) return;
        this.updateEntry(entry, {
          lastAckSeq: Math.max(entry.snapshot.lastAckSeq, msg.ackSeq),
          lastDroppedSeq: msg.ackSeq,
          staleEventNotice: !this.inFlight?.continuous || entry.snapshot.staleEventNotice,
          droppedEventSeqs: this.inFlight?.continuous
            ? [...(entry.snapshot.droppedEventSeqs ?? []), msg.ackSeq].slice(-QUOTAS.MAX_HANDLERS * 2)
            : entry.snapshot.droppedEventSeqs,
          stateResetNotice: false,
        });
        return;
      }
      case "error": {
        const entry = this.entries.get(entryKey(msg.scopeId, msg.blockId));
        if (!entry || entry.instanceId !== msg.instanceId || entry.circuitBroken) {
          return;
        }
        this.updateEntry(entry, {
          status: "error",
          error: msg.message,
          lastAckSeq:
            typeof msg.ackSeq === "number"
              ? Math.max(entry.snapshot.lastAckSeq, msg.ackSeq)
              : entry.snapshot.lastAckSeq,
        });
        return;
      }
      case "done": {
        this.clearWatchdog();
        this.activeExecution = null;
        if (this.inFlight && this.inFlight.req.requestId === msg.requestId) {
          if (!msg.ok && msg.message && !this.workerReady) {
            this.markUnsupported(msg.message);
            return;
          }
          this.inFlight = null;
          this.disposedScopeRequestId = null;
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
      this.handleCrashOrTimeout("Execution exceeded hard watchdog timeout (800ms)");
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

    if (culprit) {
      const entry = this.entries.get(entryKey(culprit.scopeId, culprit.blockId));
      if (entry && entry.instanceId === culprit.instanceId) {
        entry.circuitBroken = true;
        this.updateEntry(entry, {
          status: "circuit_broken",
          error: reason,
        });
      }
    }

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
        runtimeEpoch: this.runtimeEpoch,
      });
      this.enqueue({
        type: "mount",
        requestId: ++this.requestSeq,
        scopeId: entry.scopeId,
        blockId: entry.blockId,
        instanceId: entry.instanceId,
        source: entry.source,
        initialValues: this.scopeValues.get(entry.scopeId),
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

    for (const entry of this.entries.values()) {
      this.updateEntry(entry, {
        status: "unsupported",
        error: reason,
      });
    }
  }

  private hasActiveEntriesForScope(scopeId: string): boolean {
    for (const entry of this.entries.values()) {
      if (entry.scopeId === scopeId) return true;
    }
    return false;
  }

  private deleteScopeSnapshot(scopeId: string): void {
    const prevBytes = this.scopeBytes.get(scopeId) ?? 0;
    if (prevBytes > 0) {
      this.totalSnapshotBytes = Math.max(0, this.totalSnapshotBytes - prevBytes);
      this.scopeBytes.delete(scopeId);
    }
    this.scopeValues.delete(scopeId);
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
  ): void {
    const prevBytes = this.scopeBytes.get(scopeId) ?? 0;
    const nextBytes = estimateSnapshotBytes(values);
    this.scopeValues.delete(scopeId);
    this.scopeValues.set(scopeId, values);
    this.scopeBytes.set(scopeId, nextBytes);
    this.totalSnapshotBytes = Math.max(0, this.totalSnapshotBytes - prevBytes) + nextBytes;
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
