import type {
  QuickJSContext,
  QuickJSHandle,
  QuickJSRuntime,
  QuickJSWASMModule,
} from "quickjs-emscripten-core";
import {
  ALLOWED_COMPONENTS,
  HANDLER_MARKER,
  QUOTAS,
  byteLength,
  sanitizeJsonValue,
  validateTree,
  type ExecutionPhase,
  type JsonValue,
  type WorkerRequest,
  type WorkerResponse,
} from "./protocol.js";
import { transpileIntelligentUI } from "./transpiler.js";

const FORBIDDEN_STATE_KEYS = new Set(["__proto__", "constructor", "prototype"]);
const MAX_ERROR_MESSAGE_LENGTH = 512;

type ScopeState = {
  values: Map<string, JsonValue>;
  stateVersion: number;
};

type BlockRecord = {
  scopeId: string;
  blockId: string;
  instanceId: string;
  source: string;
  runtime: QuickJSRuntime;
  ctx: QuickJSContext;
  mountFactoryFn: QuickJSHandle | null;
  renderComponentFn: QuickJSHandle | null;
  dispatchEventFn: QuickJSHandle | null;
  deps: Set<string>;
  renderGeneration: number;
  deadline: number;
};

function blockMapKey(scopeId: string, blockId: string): string {
  return `${scopeId}\0${blockId}`;
}

function truncateErrorText(text: string): string {
  return text.length > MAX_ERROR_MESSAGE_LENGTH
    ? `${text.slice(0, MAX_ERROR_MESSAGE_LENGTH)}…`
    : text;
}

function requireStringHandle(
  ctx: QuickJSContext,
  handle: QuickJSHandle | undefined,
  label: string,
): string {
  if (!handle || ctx.typeof(handle) !== "string") {
    throw new Error(`${label} must be a string`);
  }
  return ctx.getString(handle);
}

function validateStateKey(key: unknown): string {
  if (typeof key !== "string" || key.length === 0 || key.length > 128) {
    throw new Error("useValue key must be a non-empty string (<= 128 chars)");
  }
  if (FORBIDDEN_STATE_KEYS.has(key)) {
    throw new Error(`Forbidden state key: ${key}`);
  }
  return key;
}

function scopeSnapshot(scope: ScopeState): Record<string, JsonValue> {
  const out: Record<string, JsonValue> = {};
  for (const [k, v] of scope.values.entries()) {
    out[k] = v;
  }
  return out;
}

function scopeTotalBytes(values: Map<string, JsonValue>): number {
  let total = 0;
  for (const [k, v] of values.entries()) {
    total += byteLength(k) + byteLength(JSON.stringify(v));
  }
  return total;
}

/**
 * Prelude evaluated inside each block's isolated QuickJS context.
 * Returns an initializer closure that captures trusted host callbacks and keeps
 * all internal runtime state (`__handlers`, `__handlerSeq`, `__component`, etc.)
 * completely hidden from guest global scope.
 */
const GUEST_PRELUDE = `
(function (__hostReadValue, __hostWriteValue) {
  "use strict";
  const __ObjectCreate = Object.create;
  const __ObjectKeys = Object.keys;
  const __ObjectAssign = Object.assign;
  const __ArrayIsArray = Array.isArray;
  const __JSONStringify = JSON.stringify;
  const __JSONParse = JSON.parse;
  const __NumberIsFinite = Number.isFinite;

  const __Fragment = "__iui_fragment__";
  const __HANDLER_MARKER = ${JSON.stringify(HANDLER_MARKER)};
  const __MAX_HANDLERS = ${QUOTAS.MAX_HANDLERS};
  const __ALLOWED_COMPONENTS = [${ALLOWED_COMPONENTS.map((c) => JSON.stringify(c)).join(", ")}];
  let __handlers = __ObjectCreate(null);
  let __handlerSeq = 0;
  let __renderGeneration = 0;
  let __component = null;

  function __strictStringify(value, label, rejectArrayUndefined) {
    if (typeof value === "number" && !__NumberIsFinite(value)) {
      throw new Error(label + ": non-finite number is not allowed");
    }
    if (typeof value === "function" || typeof value === "symbol" || typeof value === "bigint") {
      throw new Error(label + " must be JSON-serializable");
    }
    const json = __JSONStringify(value, function (_key, val) {
      if (typeof val === "number" && !__NumberIsFinite(val)) {
        throw new Error(label + ": non-finite number is not allowed");
      }
      if (rejectArrayUndefined && __ArrayIsArray(this) && val === undefined) {
        throw new Error(label + ": undefined is not allowed in arrays");
      }
      if (typeof val === "function" || typeof val === "symbol" || typeof val === "bigint") {
        throw new Error(label + " must be JSON-serializable");
      }
      return val;
    });
    if (json === undefined) {
      throw new Error(label + " must be JSON-serializable");
    }
    return json;
  }

  function __flattenChildren(input, out) {
    for (let i = 0; i < input.length; i++) {
      const item = input[i];
      if (item === null || item === undefined || typeof item === "boolean") continue;
      if (__ArrayIsArray(item)) {
        __flattenChildren(item, out);
      } else if (item && typeof item === "object" && item.__isFragment) {
        __flattenChildren(item.children, out);
      } else {
        out.push(item);
      }
    }
  }

  function __h(type, rawProps) {
    const rawChildren = [];
    for (let i = 2; i < arguments.length; i++) {
      rawChildren.push(arguments[i]);
    }
    const children = [];
    __flattenChildren(rawChildren, children);

    if (type === __Fragment) {
      return { __isFragment: true, children };
    }
    if (typeof type === "function") {
      const props = rawProps ? __ObjectAssign({}, rawProps) : {};
      if (children.length === 1) props.children = children[0];
      else if (children.length > 1) props.children = children;
      return type(props);
    }
    const props = {};
    if (rawProps && typeof rawProps === "object") {
      const keys = __ObjectKeys(rawProps);
      for (let i = 0; i < keys.length; i++) {
        const key = keys[i];
        const val = rawProps[key];
        if (val === undefined) continue;
        if (typeof val === "function") {
          if (key === "onClick" || key === "onChange") {
            __handlerSeq++;
            if (__handlerSeq > __MAX_HANDLERS) {
              throw new Error("Handler quota exceeded (" + __MAX_HANDLERS + ")");
            }
            const id = "g" + __renderGeneration + ":h" + __handlerSeq;
            __handlers[id] = val;
            props[key] = { [__HANDLER_MARKER]: id };
          }
        } else {
          props[key] = val;
        }
      }
    }
    return { type, props, children };
  }

  function useValue(key, defaultValue) {
    if (typeof key !== "string" || key.length === 0 || key.length > 128) {
      throw new Error("useValue key must be a non-empty string (<= 128 chars)");
    }
    const defJson =
      defaultValue === undefined
        ? "null"
        : __strictStringify(defaultValue, "useValue defaultValue", true);
    const currentJson = __hostReadValue(key, defJson);
    const currentValue = __JSONParse(currentJson);
    const setter = function (next) {
      let resolved = next;
      if (typeof next === "function") {
        const latestJson = __hostReadValue(key, defJson);
        resolved = next(__JSONParse(latestJson));
      }
      const nextJson =
        resolved === undefined
          ? "null"
          : __strictStringify(resolved, "useValue update", true);
      __hostWriteValue(key, nextJson);
    };
    return [currentValue, setter];
  }

  function mountFactory(factory) {
    if (typeof factory !== "function") {
      throw new Error("intelligent-ui factory is invalid");
    }
    const args = [__h, __Fragment, useValue].concat(__ALLOWED_COMPONENTS);
    __component = factory.apply(null, args);
    if (typeof __component !== "function") {
      throw new Error("intelligent-ui default export must be a function component");
    }
  }

  function renderComponent() {
    __renderGeneration++;
    __handlers = __ObjectCreate(null);
    __handlerSeq = 0;
    if (typeof __component !== "function") {
      throw new Error("Component not mounted");
    }
    let tree = __component();
    if (tree && typeof tree === "object" && tree.__isFragment) {
      tree = { type: "Stack", props: { gap: "md" }, children: tree.children };
    }
    return __strictStringify(
      tree === undefined ? null : tree,
      "Rendered UI tree",
      false,
    );
  }

  function dispatchEvent(handlerId, argsJson) {
    const fn = __handlers[handlerId];
    if (typeof fn !== "function") {
      throw new Error("Handler not found: " + handlerId);
    }
    const args = __JSONParse(argsJson);
    const result = fn.apply(null, __ArrayIsArray(args) ? args : []);
    if (result !== null && (typeof result === "object" || typeof result === "function") &&
        typeof result.then === "function") {
      throw new Error("Async event handlers are not supported");
    }
    return result;
  }

  return { mountFactory, renderComponent, dispatchEvent };
})
`;

export class IntelligentUISandboxCore {
  private readonly QuickJS: QuickJSWASMModule;
  private readonly emit: (response: WorkerResponse) => void;
  private readonly scopes = new Map<string, ScopeState>();
  private readonly blocks = new Map<string, BlockRecord>();

  // Transient execution context active during a single synchronous QuickJS call
  private activeBlock: BlockRecord | null = null;
  private activePhase: ExecutionPhase | null = null;
  private stagedWrites: Map<string, JsonValue> | null = null;

  constructor(
    QuickJS: QuickJSWASMModule,
    emit: (response: WorkerResponse) => void,
  ) {
    this.QuickJS = QuickJS;
    this.emit = emit;
  }

  public disposeAll(): void {
    for (const block of this.blocks.values()) {
      this.disposeBlockRecord(block);
    }
    this.blocks.clear();
    this.scopes.clear();
  }

  public handleRequest(req: WorkerRequest): void {
    try {
      switch (req.type) {
        case "mount":
          this.handleMount(req);
          break;
        case "update":
          this.handleUpdate(req);
          break;
        case "event":
          this.handleEvent(req);
          break;
        case "unmount":
          this.handleUnmount(req);
          break;
        case "disposeScope":
          this.handleDisposeScope(req);
          break;
      }
      this.emit({ type: "done", requestId: req.requestId, ok: true });
    } catch (err) {
      const message = err instanceof Error ? err.message : String(err);
      this.emit({
        type: "done",
        requestId: req.requestId,
        ok: false,
        message,
      });
    }
  }

  private getOrCreateScope(scopeId: string): ScopeState {
    let scope = this.scopes.get(scopeId);
    if (!scope) {
      scope = { values: new Map(), stateVersion: 0 };
      this.scopes.set(scopeId, scope);
    }
    return scope;
  }

  private hasActiveBlocksForScope(scopeId: string): boolean {
    for (const record of this.blocks.values()) {
      if (record.scopeId === scopeId) return true;
    }
    return false;
  }

  private disposeBlockRecord(record: BlockRecord): void {
    for (const handle of [
      record.mountFactoryFn,
      record.renderComponentFn,
      record.dispatchEventFn,
    ]) {
      if (handle) {
        try {
          handle.dispose();
        } catch {
          // Ignore double-dispose
        }
      }
    }
    record.mountFactoryFn = null;
    record.renderComponentFn = null;
    record.dispatchEventFn = null;
    try {
      record.ctx.dispose();
    } catch {
      // Ignore double-dispose
    }
    try {
      record.runtime.dispose();
    } catch {
      // Ignore double-dispose
    }
  }

  private createIsolatedBlock(
    scopeId: string,
    blockId: string,
    instanceId: string,
    source: string,
  ): BlockRecord {
    const runtime = this.QuickJS.newRuntime();
    runtime.setMemoryLimit(QUOTAS.QUICKJS_MEMORY_BYTES);
    runtime.setMaxStackSize(QUOTAS.QUICKJS_STACK_BYTES);

    const record: BlockRecord = {
      scopeId,
      blockId,
      instanceId,
      source,
      runtime,
      ctx: runtime.newContext(),
      mountFactoryFn: null,
      renderComponentFn: null,
      dispatchEventFn: null,
      deps: new Set(),
      renderGeneration: 0,
      deadline: Number.POSITIVE_INFINITY,
    };

    runtime.setInterruptHandler(() => Date.now() > record.deadline);

    const ctx = record.ctx;

    // Trusted host callbacks captured only inside the prelude closure (never on globalThis).
    const readFn = ctx.newFunction("__hostReadValue", (keyHandle, defJsonHandle) => {
      if (this.activePhase !== "render" && this.activePhase !== "event") {
        throw new Error(
          "useValue can only be called during component render or event handlers",
        );
      }
      const key = validateStateKey(
        requireStringHandle(ctx, keyHandle, "useValue key"),
      );
      const defJson = requireStringHandle(
        ctx,
        defJsonHandle,
        "useValue defaultValue",
      );
      const scope = this.getOrCreateScope(record.scopeId);
      record.deps.add(key);

      if (this.stagedWrites && this.stagedWrites.has(key)) {
        return ctx.newString(JSON.stringify(this.stagedWrites.get(key)));
      }
      if (scope.values.has(key)) {
        return ctx.newString(JSON.stringify(scope.values.get(key)));
      }

      let parsed: unknown;
      try {
        parsed = JSON.parse(defJson);
      } catch {
        throw new Error("Invalid defaultValue JSON");
      }
      const clean = sanitizeJsonValue(parsed, QUOTAS.MAX_SCOPE_VALUE_BYTES);
      if (!clean.ok) {
        throw new Error(`useValue("${key}") defaultValue invalid: ${clean.error}`);
      }

      if (this.stagedWrites) {
        const preview = new Map<string, JsonValue>(scope.values);
        for (const [sk, sv] of this.stagedWrites.entries()) {
          preview.set(sk, sv);
        }
        if (!preview.has(key) && preview.size >= QUOTAS.MAX_SCOPE_KEYS) {
          throw new Error(`Scope state key limit exceeded (${QUOTAS.MAX_SCOPE_KEYS})`);
        }
        preview.set(key, clean.value);
        if (scopeTotalBytes(preview) > QUOTAS.MAX_SCOPE_TOTAL_BYTES) {
          throw new Error(`Scope state byte limit exceeded (${QUOTAS.MAX_SCOPE_TOTAL_BYTES})`);
        }
        this.stagedWrites.set(key, clean.value);
        return ctx.newString(JSON.stringify(clean.value));
      }

      throw new Error("State initialization requires an active transaction");
    });

    const writeFn = ctx.newFunction("__hostWriteValue", (keyHandle, valJsonHandle) => {
      if (this.activePhase !== "event" || !this.stagedWrites) {
        throw new Error("State updates are only allowed inside event handlers");
      }
      const key = validateStateKey(
        requireStringHandle(ctx, keyHandle, "useValue key"),
      );
      const valJson = requireStringHandle(ctx, valJsonHandle, "useValue value");
      let parsed: unknown;
      try {
        parsed = JSON.parse(valJson);
      } catch {
        throw new Error("Invalid state value JSON");
      }
      const clean = sanitizeJsonValue(parsed, QUOTAS.MAX_SCOPE_VALUE_BYTES);
      if (!clean.ok) {
        throw new Error(`useValue("${key}") value invalid: ${clean.error}`);
      }
      const scope = this.getOrCreateScope(record.scopeId);
      const preview = new Map<string, JsonValue>(scope.values);
      for (const [sk, sv] of this.stagedWrites.entries()) {
        preview.set(sk, sv);
      }
      if (!preview.has(key) && preview.size >= QUOTAS.MAX_SCOPE_KEYS) {
        throw new Error(`Scope state key limit exceeded (${QUOTAS.MAX_SCOPE_KEYS})`);
      }
      preview.set(key, clean.value);
      if (scopeTotalBytes(preview) > QUOTAS.MAX_SCOPE_TOTAL_BYTES) {
        throw new Error(`Scope state byte limit exceeded (${QUOTAS.MAX_SCOPE_TOTAL_BYTES})`);
      }
      this.stagedWrites.set(key, clean.value);
      return ctx.undefined;
    });

    try {
      // Evaluate prelude initializer closure inside fresh context
      record.deadline = Date.now() + QUOTAS.SOFT_INTERRUPT_MS;
      const preludeResult = ctx.evalCode(GUEST_PRELUDE, "prelude.js");
      record.deadline = Number.POSITIVE_INFINITY;
      if (preludeResult.error) {
        let msg: string;
        try {
          msg = this.formatQuickJSError(record, preludeResult.error);
        } finally {
          preludeResult.error.dispose();
        }
        throw new Error(`Sandbox prelude failed: ${msg}`);
      }

      const initFn = preludeResult.value;
      try {
        record.deadline = Date.now() + QUOTAS.SOFT_INTERRUPT_MS;
        const apiRes = ctx.callFunction(initFn, ctx.undefined, [readFn, writeFn]);
        record.deadline = Number.POSITIVE_INFINITY;
        if (apiRes.error) {
          let msg: string;
          try {
            msg = this.formatQuickJSError(record, apiRes.error);
          } finally {
            apiRes.error.dispose();
          }
          throw new Error(`Sandbox prelude init failed: ${msg}`);
        }
        const apiObj = apiRes.value;
        try {
          record.mountFactoryFn = ctx.getProp(apiObj, "mountFactory");
          record.renderComponentFn = ctx.getProp(apiObj, "renderComponent");
          record.dispatchEventFn = ctx.getProp(apiObj, "dispatchEvent");
        } finally {
          apiObj.dispose();
        }
      } finally {
        initFn.dispose();
      }
    } catch (err) {
      readFn.dispose();
      writeFn.dispose();
      this.disposeBlockRecord(record);
      throw err;
    }

    readFn.dispose();
    writeFn.dispose();
    return record;
  }

  /**
   * Safely extract an error string from an arbitrary guest exception handle
   * without ever calling unbounded recursive `ctx.dump()` on guest objects.
   */
  private formatQuickJSError(
    record: BlockRecord,
    errHandle: QuickJSHandle,
  ): string {
    const ctx = record.ctx;
    const prevDeadline = record.deadline;
    record.deadline = Date.now() + 50;
    try {
      const kind = ctx.typeof(errHandle);
      if (kind === "string") {
        return truncateErrorText(ctx.getString(errHandle));
      }
      if (kind === "number") {
        return String(ctx.getNumber(errHandle));
      }
      if (kind === "boolean") {
        return ctx.eq(errHandle, ctx.true) ? "true" : "false";
      }
      if (kind === "undefined") {
        return "undefined";
      }
      if (kind === "object" || kind === "function") {
        // Guard against `null` (`typeof null === "object"`) before reading properties.
        if (ctx.eq(errHandle, ctx.null)) {
          return "null";
        }
        let name = "";
        let message = "";
        let nameHandle: QuickJSHandle | null = null;
        try {
          nameHandle = ctx.getProp(errHandle, "name");
          if (ctx.typeof(nameHandle) === "string") {
            name = truncateErrorText(ctx.getString(nameHandle));
          }
        } catch {
          // Ignore null / hostile getter
        } finally {
          nameHandle?.dispose();
        }
        let msgHandle: QuickJSHandle | null = null;
        try {
          msgHandle = ctx.getProp(errHandle, "message");
          if (ctx.typeof(msgHandle) === "string") {
            message = truncateErrorText(ctx.getString(msgHandle));
          }
        } catch {
          // Ignore null / hostile getter
        } finally {
          msgHandle?.dispose();
        }
        if (name === "InternalError" && message === "interrupted") {
          return "Execution timed out (200ms limit)";
        }
        if (message) return message;
        if (name) return name;
      }
      return "Unknown sandbox error";
    } catch {
      return "Unknown sandbox error";
    } finally {
      record.deadline = prevDeadline;
    }
  }

  private runWithPhase<T>(
    requestId: number,
    record: BlockRecord,
    phase: ExecutionPhase,
    fn: () => T,
  ): T {
    this.emit({
      type: "started",
      requestId,
      scopeId: record.scopeId,
      blockId: record.blockId,
      instanceId: record.instanceId,
      phase,
    });
    const prevBlock = this.activeBlock;
    const prevPhase = this.activePhase;
    this.activeBlock = record;
    this.activePhase = phase;
    record.deadline = Date.now() + QUOTAS.SOFT_INTERRUPT_MS;
    try {
      return fn();
    } finally {
      record.deadline = Number.POSITIVE_INFINITY;
      this.activeBlock = prevBlock;
      this.activePhase = prevPhase;
      this.emit({
        type: "finished",
        requestId,
        scopeId: record.scopeId,
        blockId: record.blockId,
        instanceId: record.instanceId,
        phase,
      });
    }
  }

  private compileAndMount(
    requestId: number,
    scopeId: string,
    blockId: string,
    instanceId: string,
    source: string,
    initialValues?: Record<string, JsonValue>,
  ): void {
    const key = blockMapKey(scopeId, blockId);
    const existing = this.blocks.get(key);
    if (existing) {
      this.disposeBlockRecord(existing);
      this.blocks.delete(key);
    }

    if (this.blocks.size >= QUOTAS.MAX_ACTIVE_BLOCKS) {
      this.emit({
        type: "error",
        requestId,
        scopeId,
        blockId,
        instanceId,
        phase: "compile",
        message: `Active interactive block limit exceeded (${QUOTAS.MAX_ACTIVE_BLOCKS})`,
      });
      return;
    }

    const scope = this.getOrCreateScope(scopeId);
    if (initialValues && typeof initialValues === "object") {
      for (const [k, v] of Object.entries(initialValues)) {
        if (FORBIDDEN_STATE_KEYS.has(k) || scope.values.has(k)) continue;
        const clean = sanitizeJsonValue(v, QUOTAS.MAX_SCOPE_VALUE_BYTES);
        if (clean.ok && scope.values.size < QUOTAS.MAX_SCOPE_KEYS) {
          scope.values.set(k, clean.value);
        }
      }
    }

    // Emit compile started/finished around transpilation + QuickJS factory evaluation
    this.emit({
      type: "started",
      requestId,
      scopeId,
      blockId,
      instanceId,
      phase: "compile",
    });

    let record: BlockRecord | null = null;
    let compileError: string | null = null;

    try {
      const transpiled = transpileIntelligentUI(source);
      if (!transpiled.ok) {
        compileError = transpiled.error;
      } else {
        record = this.createIsolatedBlock(scopeId, blockId, instanceId, source);
        const ctx = record.ctx;
        this.activeBlock = record;
        this.activePhase = "compile";
        record.deadline = Date.now() + QUOTAS.SOFT_INTERRUPT_MS;
        try {
          const factoryRes = ctx.evalCode(
            transpiled.code,
            `block-${blockId}.js`,
          );
          if (factoryRes.error) {
            try {
              compileError = this.formatQuickJSError(record, factoryRes.error);
            } finally {
              factoryRes.error.dispose();
            }
          } else {
            const factoryHandle = factoryRes.value;
            try {
              const mountRes = ctx.callFunction(
                record.mountFactoryFn!,
                ctx.undefined,
                [factoryHandle],
              );
              if (mountRes.error) {
                try {
                  compileError = this.formatQuickJSError(record, mountRes.error);
                } finally {
                  mountRes.error.dispose();
                }
              } else {
                mountRes.value.dispose();
              }
            } finally {
              factoryHandle.dispose();
            }
          }
        } finally {
          record.deadline = Number.POSITIVE_INFINITY;
          this.activeBlock = null;
          this.activePhase = null;
        }
      }
    } catch (err) {
      compileError = err instanceof Error ? err.message : String(err);
    } finally {
      this.emit({
        type: "finished",
        requestId,
        scopeId,
        blockId,
        instanceId,
        phase: "compile",
      });
    }

    if (compileError || !record) {
      if (record) this.disposeBlockRecord(record);
      this.emit({
        type: "error",
        requestId,
        scopeId,
        blockId,
        instanceId,
        phase: "compile",
        message: compileError ?? "Compile failed",
      });
      return;
    }

    this.blocks.set(key, record);
    this.renderBlock(requestId, record);
  }

  private renderBlock(
    requestId: number,
    record: BlockRecord,
    ackSeq?: number,
  ): void {
    const scope = this.getOrCreateScope(record.scopeId);
    record.deps.clear();
    record.renderGeneration++;
    const staged = new Map<string, JsonValue>();
    this.stagedWrites = staged;
    try {
      const rawJson = this.runWithPhase(requestId, record, "render", () => {
        const ctx = record.ctx;
        const res = ctx.callFunction(record.renderComponentFn!, ctx.undefined, []);
        if (res.error) {
          try {
            throw new Error(this.formatQuickJSError(record, res.error));
          } finally {
            res.error.dispose();
          }
        }
        try {
          return requireStringHandle(ctx, res.value, "Rendered UI tree");
        } finally {
          res.value.dispose();
        }
      });
      const validated = validateTree(JSON.parse(rawJson));
      if (!validated.ok) throw new Error(validated.error);
      // 默认值与渲染同属事务，执行、序列化和树校验全部成功后才占用配额。
      for (const [key, value] of staged) scope.values.set(key, value);
      this.emit({
        type: "render",
        requestId,
        scopeId: record.scopeId,
        blockId: record.blockId,
        instanceId: record.instanceId,
        stateVersion: scope.stateVersion,
        ackSeq,
        tree: validated.tree,
        scopeValues: scopeSnapshot(scope),
      });
    } catch (err) {
      this.emit({
        type: "error",
        requestId,
        scopeId: record.scopeId,
        blockId: record.blockId,
        instanceId: record.instanceId,
        phase: "render",
        message: err instanceof Error ? err.message : String(err),
        ackSeq,
      });
    } finally {
      this.stagedWrites = null;
    }
  }

  private handleMount(req: Extract<WorkerRequest, { type: "mount" }>): void {
    this.compileAndMount(
      req.requestId,
      req.scopeId,
      req.blockId,
      req.instanceId,
      req.source,
      req.initialValues,
    );
  }

  private handleUpdate(req: Extract<WorkerRequest, { type: "update" }>): void {
    this.compileAndMount(
      req.requestId,
      req.scopeId,
      req.blockId,
      req.instanceId,
      req.source,
    );
  }

  private handleEvent(req: Extract<WorkerRequest, { type: "event" }>): void {
    const key = blockMapKey(req.scopeId, req.blockId);
    const record = this.blocks.get(key);
    if (!record || record.instanceId !== req.instanceId) {
      // Stale event for an unmounted or replaced instance: ignore safely.
      return;
    }

    // 渲染代次编码在宿主持有的 handler ID 中，旧队列项只确认丢弃，不调用新回调。
    if (!req.handlerId.startsWith(`g${record.renderGeneration}:`)) {
      this.emit({
        type: "ack", requestId: req.requestId, scopeId: req.scopeId,
        blockId: req.blockId, instanceId: req.instanceId, ackSeq: req.eventSeq,
      });
      return;
    }

    const cleanArgs = sanitizeJsonValue(req.args, QUOTAS.MAX_EVENT_ARG_BYTES);
    if (!cleanArgs.ok) {
      this.emit({
        type: "error",
        requestId: req.requestId,
        scopeId: req.scopeId,
        blockId: req.blockId,
        instanceId: req.instanceId,
        phase: "event",
        message: `Event arguments invalid: ${cleanArgs.error}`,
        ackSeq: req.eventSeq,
      });
      return;
    }

    const staged = new Map<string, JsonValue>();
    this.stagedWrites = staged;
    try {
      this.runWithPhase(req.requestId, record, "event", () => {
        const ctx = record.ctx;
        const handlerIdHandle = ctx.newString(req.handlerId);
        const argsJsonHandle = ctx.newString(JSON.stringify(cleanArgs.value));
        let res;
        try {
          res = ctx.callFunction(record.dispatchEventFn!, ctx.undefined, [
            handlerIdHandle,
            argsJsonHandle,
          ]);
        } finally {
          handlerIdHandle.dispose();
          argsJsonHandle.dispose();
        }
        if (res.error) {
          let msg: string;
          try {
            msg = this.formatQuickJSError(record, res.error);
          } finally {
            res.error.dispose();
          }
          throw new Error(msg);
        }
        try {
          // 不信任可被 guest 修改的 Promise.prototype.then；直接检查 QuickJS 内部品牌。
          const promise = ctx.getPromiseState(res.value);
          if (promise.type === "rejected") promise.error.dispose();
          if (promise.type === "fulfilled" && !promise.notAPromise) promise.value.dispose();
          if (promise.type !== "fulfilled" || !promise.notAPromise) {
            throw new Error("Async event handlers are not supported");
          }
        } finally {
          res.value.dispose();
        }
      });
    } catch (err) {
      // Transactional rollback: discard all staged writes on handler error/timeout.
      this.stagedWrites = null;
      this.emit({
        type: "error",
        requestId: req.requestId,
        scopeId: req.scopeId,
        blockId: req.blockId,
        instanceId: req.instanceId,
        phase: "event",
        message: err instanceof Error ? err.message : String(err),
        ackSeq: req.eventSeq,
      });
      return;
    } finally {
      this.stagedWrites = null;
    }

    const scope = this.getOrCreateScope(req.scopeId);
    const changed = new Set<string>();
    for (const [k, v] of staged.entries()) {
      const had = scope.values.has(k);
      const prevJson = had ? JSON.stringify(scope.values.get(k)) : undefined;
      const nextJson = JSON.stringify(v);
      if (!had || prevJson !== nextJson) {
        scope.values.set(k, v);
        changed.add(k);
      }
    }
    if (changed.size > 0) {
      scope.stateVersion++;
    }

    // 先发布已提交状态；即使随后重渲染失败或超时，恢复快照也不能退回旧值。
    this.emit({
      type: "commit", requestId: req.requestId, scopeId: req.scopeId,
      blockId: req.blockId, instanceId: req.instanceId,
      stateVersion: scope.stateVersion, scopeValues: scopeSnapshot(scope),
    });

    // Re-render the triggering block first (carrying ackSeq), then any sibling
    // blocks in the same scope whose dependencies intersect changedKeys.
    this.renderBlock(req.requestId, record, req.eventSeq);

    if (changed.size > 0) {
      for (const sibling of this.blocks.values()) {
        if (sibling === record || sibling.scopeId !== req.scopeId) continue;
        let affected = false;
        for (const dep of sibling.deps) {
          if (changed.has(dep)) {
            affected = true;
            break;
          }
        }
        if (affected) {
          this.renderBlock(req.requestId, sibling);
        }
      }
    }
  }

  private handleUnmount(req: Extract<WorkerRequest, { type: "unmount" }>): void {
    const key = blockMapKey(req.scopeId, req.blockId);
    const existing = this.blocks.get(key);
    if (existing && existing.instanceId === req.instanceId) {
      this.disposeBlockRecord(existing);
      this.blocks.delete(key);
    }
    if (!this.hasActiveBlocksForScope(req.scopeId)) {
      const scope = this.scopes.get(req.scopeId);
      if (scope && scope.values.size === 0) {
        this.scopes.delete(req.scopeId);
      }
    }
  }

  private handleDisposeScope(
    req: Extract<WorkerRequest, { type: "disposeScope" }>,
  ): void {
    for (const [key, record] of this.blocks.entries()) {
      if (record.scopeId === req.scopeId) {
        this.disposeBlockRecord(record);
        this.blocks.delete(key);
      }
    }
    this.scopes.delete(req.scopeId);
  }
}
