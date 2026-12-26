// WASM 与 Android JNI 只实现这些引擎操作；可信状态和事务不进入 guest。
export interface SandboxHandle { dispose(): void }
export type SandboxResult<H extends SandboxHandle = SandboxHandle> = { value: H; error?: undefined } | { error: H; value?: undefined };
export interface SandboxContext<H extends SandboxHandle = SandboxHandle> {
  undefined: H;
  true: H;
  null: H;
  newString(value: string): H;
  newNumber(value: number): H;
  newFunction(name: string, fn: (...args: H[]) => H): H;
  evalCode(code: string, filename?: string): SandboxResult<H>;
  callFunction(fn: H, self: H, args: H[]): SandboxResult<H>;
  getProp(value: H, key: string): H;
  typeof(value: H): string;
  getString(value: H): string;
  getNumber(value: H): number;
  eq(left: H, right: H): boolean;
  getPromiseState(value: H):
    | { type: "fulfilled"; notAPromise: true }
    | { type: "fulfilled"; notAPromise?: false; value: H }
    | { type: "rejected"; error: H }
    | { type: "pending" };
  dispose(): void;
}
export interface SandboxRuntime<H extends SandboxHandle = SandboxHandle> {
  setMemoryLimit(bytes: number): void;
  setMaxStackSize(bytes: number): void;
  setInterruptHandler(handler: () => boolean): void;
  /** 原生引擎使用单调时钟执行同一个阶段截止时间。 */
  setDeadline?(deadline: number): void;
  newContext(): SandboxContext<H>;
  dispose(): void;
}
export interface SandboxEngine<H extends SandboxHandle = SandboxHandle> { newRuntime(): SandboxRuntime<H> }
function resultValue<H extends SandboxHandle>(result: SandboxResult<H>): H {
  if (result.value === undefined) throw new Error("Sandbox result has no value");
  return result.value;
}
import {
  ALLOWED_COMPONENTS,
  HANDLER_MARKER,
  QUOTAS,
  ResourceLimitError,
  byteLength,
  sanitizeJsonValue,
  validateTree,
  type ExecutionPhase,
  type JsonValue,
  type WorkerRequest,
  type WorkerResponse,
} from "./protocol.js";
import { transpileIntelligentUI } from "./transpiler.js";
import { extractStreamingPrefix } from "./stream-prefix.js";

const FORBIDDEN_STATE_KEYS = new Set(["__proto__", "constructor", "prototype"]);
const MAX_ERROR_MESSAGE_LENGTH = 512;

type ScopeState = {
  values: Map<string, JsonValue>;
  defaults: Map<string, JsonValue>;
  stateVersion: number;
  valuesRevision: number;
};

type BlockRecord<H extends SandboxHandle> = {
  scopeId: string;
  blockId: string;
  instanceId: string;
  source: string;
  acceptedHead: string;
  candidateId: number;
  revision?: number;
  runtime: SandboxRuntime<H>;
  ctx: SandboxContext<H>;
  mountFactoryFn: H | null;
  renderComponentFn: H | null;
  dispatchEventFn: H | null;
  classifyErrorFn: H | null;
  resourceError: ResourceLimitError | null;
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

function requireStringHandle<H extends SandboxHandle>(
  ctx: SandboxContext<H>,
  handle: H | undefined,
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

function scopeSnapshot(
  values: Map<string, JsonValue>,
): Record<string, JsonValue> {
  return Object.fromEntries(values);
}

/** JSON objects are unordered; arrays retain their declared order. */
function equalJson(left: JsonValue, right: JsonValue): boolean {
  if (left === right) return true;
  if (!left || !right || typeof left !== "object" || typeof right !== "object")
    return false;
  if (Array.isArray(left)) {
    return (
      Array.isArray(right) &&
      left.length === right.length &&
      left.every((value, index) => equalJson(value, right[index]))
    );
  }
  if (Array.isArray(right)) return false;
  const keys = Object.keys(left);
  return (
    keys.length === Object.keys(right).length &&
    keys.every(
      (key) => Object.hasOwn(right, key) && equalJson(left[key], right[key]),
    )
  );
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
export const GUEST_PRELUDE = `
(function (__hostReadValue, __hostWriteValue, __hostResourceLimit, __candidateId) {
  "use strict";
  const __ObjectCreate = Object.create;
  const __ObjectKeys = Object.keys;
  const __ObjectAssign = Object.assign;
  const __ArrayIsArray = Array.isArray;
  const __JSONStringify = JSON.stringify;
  const __JSONParse = JSON.parse;
  const __NumberIsFinite = Number.isFinite;
  const __GetPrototypeOf = Object.getPrototypeOf;
  const __IsError = Error.isError;
  const __InternalErrorPrototype = InternalError.prototype;
  // 引擎资源错误拥有独立内部品牌；隐藏构造入口，不能通过自报名称或原型伪造。
  Object.defineProperty(__InternalErrorPrototype, "constructor", { value: undefined });
  Object.defineProperty(globalThis, "InternalError", { value: undefined });
  function classifyError(error) {
    return __IsError(error) && __GetPrototypeOf(error) === __InternalErrorPrototype;
  }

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
              __hostResourceLimit();
            }
            const id = "g" + __renderGeneration + ":r" + __candidateId + ":h" + __handlerSeq;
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

  return { mountFactory, renderComponent, dispatchEvent, classifyError };
})
`;

export class IntelligentUISandboxCore<H extends SandboxHandle = SandboxHandle> {
  private readonly QuickJS: SandboxEngine<H>;
  private readonly emit: (response: WorkerResponse) => void;
  private readonly scopes = new Map<string, ScopeState>();
  private readonly blocks = new Map<string, BlockRecord<H>>();
  private candidateSeq = 0;
  // 每块仅保留最近候选的失败及转译结果，避免流式半截尾巴重复创建 runtime。
  private readonly attempts = new Map<
    string,
    {
      instanceId: string;
      source: string;
      stateVersion: number;
      phase: ExecutionPhase;
      error: Error;
    }
  >();
  private readonly transpiled = new Map<
    string,
    {
      source: string;
      result: ReturnType<typeof transpileIntelligentUI>;
    }
  >();

  // Transient execution context active during a single synchronous QuickJS call
  private activeBlock: BlockRecord<H> | null = null;
  private activePhase: ExecutionPhase | null = null;
  private stagedWrites: Map<string, JsonValue> | null = null;
  private stagedDefaults: Map<string, JsonValue> | null = null;
  private defaultConflicts: Set<string> | null = null;

  constructor(
    QuickJS: SandboxEngine<H>,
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
    this.attempts.clear();
    this.transpiled.clear();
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
        case "restoreScope":
          this.handleRestoreScope(req);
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
      scope = {
        values: new Map(),
        defaults: new Map(),
        stateVersion: 0,
        valuesRevision: 0,
      };
      this.scopes.set(scopeId, scope);
    }
    return scope;
  }

  private checkScopeBudget(
    record: BlockRecord<H>,
    values: Map<string, JsonValue>,
    defaults: Map<string, JsonValue>,
  ): void {
    if (
      new Set([...values.keys(), ...defaults.keys()]).size >
      QUOTAS.MAX_SCOPE_KEYS
    ) {
      this.failResource(
        record,
        `Scope state key limit exceeded (${QUOTAS.MAX_SCOPE_KEYS})`,
      );
    }
    if (
      scopeTotalBytes(values) + scopeTotalBytes(defaults) >
      QUOTAS.MAX_SCOPE_TOTAL_BYTES
    ) {
      this.failResource(
        record,
        `Scope state byte limit exceeded (${QUOTAS.MAX_SCOPE_TOTAL_BYTES})`,
      );
    }
  }

  private restoreScopeSnapshot(
    scope: ScopeState,
    values?: Record<string, JsonValue>,
    defaults?: Record<string, JsonValue>,
  ): void {
    for (const [target, snapshot] of [
      [scope.values, values],
      [scope.defaults, defaults],
    ] as const) {
      for (const [key, value] of Object.entries(snapshot ?? {})) {
        if (target.has(key)) continue;
        try {
          validateStateKey(key);
        } catch {
          continue;
        }
        if (target === scope.defaults && !scope.values.has(key)) continue;
        const clean = sanitizeJsonValue(value, QUOTAS.MAX_SCOPE_VALUE_BYTES);
        if (!clean.ok) continue;
        const preview = new Map(target).set(key, clean.value);
        const nextValues = target === scope.values ? preview : scope.values;
        const nextDefaults =
          target === scope.defaults ? preview : scope.defaults;
        if (
          new Set([...nextValues.keys(), ...nextDefaults.keys()]).size >
            QUOTAS.MAX_SCOPE_KEYS ||
          scopeTotalBytes(nextValues) + scopeTotalBytes(nextDefaults) >
            QUOTAS.MAX_SCOPE_TOTAL_BYTES
        )
          continue;
        target.set(key, clean.value);
        scope.valuesRevision++;
      }
    }
  }

  private hasActiveBlocksForScope(scopeId: string): boolean {
    for (const record of this.blocks.values()) {
      if (record.scopeId === scopeId) return true;
    }
    return false;
  }

  private disposeBlockRecord(record: BlockRecord<H>): void {
    for (const handle of [
      record.mountFactoryFn,
      record.renderComponentFn,
      record.dispatchEventFn,
      record.classifyErrorFn,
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
    record.classifyErrorFn = null;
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

  private failResource(record: BlockRecord<H>, message: string): never {
    record.resourceError ??= new ResourceLimitError(message);
    throw record.resourceError;
  }

  private removeFaultedBlock(record: BlockRecord<H>): void {
    const key = blockMapKey(record.scopeId, record.blockId);
    if (this.blocks.get(key) === record) this.blocks.delete(key);
    this.attempts.delete(key);
    this.transpiled.delete(key);
    this.disposeBlockRecord(record);
  }

  private quickJSError(record: BlockRecord<H>, handle: H): Error {
    if (record.resourceError) return record.resourceError;
    // 仅给受信错误检查预留少量内存，不把额外预算交给组件执行。
    record.runtime.setMemoryLimit(QUOTAS.QUICKJS_MEMORY_BYTES + 64 * 1024);
    try {
      if (record.classifyErrorFn) {
        const result = record.ctx.callFunction(
          record.classifyErrorFn,
          record.ctx.undefined,
          [handle],
        );
        try {
          if (result.error === undefined && record.ctx.eq(resultValue(result), record.ctx.true)) {
            record.resourceError = new ResourceLimitError(
              this.formatQuickJSError(record, handle),
            );
            return record.resourceError;
          }
        } finally {
          (result.error ?? resultValue(result))?.dispose();
        }
      }
      const message = this.formatQuickJSError(record, handle);
      return record.resourceError ?? new Error(message);
    } finally {
      record.runtime.setMemoryLimit(QUOTAS.QUICKJS_MEMORY_BYTES);
    }
  }

  private createIsolatedBlock(
    scopeId: string,
    blockId: string,
    instanceId: string,
    source: string,
  ): BlockRecord<H> {
    const runtime = this.QuickJS.newRuntime();
    runtime.setMemoryLimit(QUOTAS.QUICKJS_MEMORY_BYTES);
    runtime.setMaxStackSize(QUOTAS.QUICKJS_STACK_BYTES);

    const record: BlockRecord<H> = {
      scopeId,
      blockId,
      instanceId,
      source,
      acceptedHead: source,
      candidateId: ++this.candidateSeq,
      runtime,
      ctx: runtime.newContext(),
      mountFactoryFn: null,
      renderComponentFn: null,
      dispatchEventFn: null,
      classifyErrorFn: null,
      resourceError: null,
      deps: new Set(),
      renderGeneration: 0,
      deadline: Number.POSITIVE_INFINITY,
    };

    // 同步原生阶段截止时间；WASM 继续使用现有中断回调。
    let deadline = record.deadline;
    Object.defineProperty(record, "deadline", {
      get: () => deadline,
      set: (value: number) => { deadline = value; runtime.setDeadline?.(value); },
    });
    runtime.setInterruptHandler(() => {
      if (Date.now() <= record.deadline) return false;
      record.resourceError ??= new ResourceLimitError(
        "Execution timed out (200ms limit)",
      );
      return true;
    });

    const ctx = record.ctx;

    // Trusted host callbacks captured only inside the prelude closure (never on globalThis).
    const readFn = ctx.newFunction(
      "__hostReadValue",
      (keyHandle, defJsonHandle) => {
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

        const values = new Map([...scope.values, ...(this.stagedWrites ?? [])]);
        // Existing event reads/setter updaters do not redeclare defaults.
        // First initialization in an event stages its declaration atomically;
        // diagnostics are only published by fully validated successful renders.
        if (this.activePhase === "render" || !values.has(key)) {
          let parsed: unknown;
          try {
            parsed = JSON.parse(defJson);
          } catch {
            throw new Error("Invalid defaultValue JSON");
          }
          const clean = sanitizeJsonValue(parsed, QUOTAS.MAX_SCOPE_VALUE_BYTES);
          if (!clean.ok) {
            const message = `useValue("${key}") defaultValue invalid: ${clean.error}`;
            if (clean.resource) this.failResource(record, message);
            throw new Error(message);
          }
          if (!this.stagedWrites)
            throw new Error(
              "State initialization requires an active transaction",
            );
          const defaults = new Map([
            ...scope.defaults,
            ...(this.stagedDefaults ?? []),
          ]);
          const newValue = !values.has(key);
          const newDefault = this.stagedDefaults && !defaults.has(key);
          if (newDefault) defaults.set(key, clean.value);
          if (newValue) values.set(key, clean.value);
          this.checkScopeBudget(record, values, defaults);
          if (newDefault) this.stagedDefaults!.set(key, clean.value);
          if (
            this.activePhase === "render" &&
            !equalJson(defaults.get(key)!, clean.value)
          )
            this.defaultConflicts!.add(key);
          if (newValue) this.stagedWrites.set(key, clean.value);
        }
        return ctx.newString(JSON.stringify(values.get(key)));
      },
    );

    const writeFn = ctx.newFunction(
      "__hostWriteValue",
      (keyHandle, valJsonHandle) => {
        if (this.activePhase !== "event" || !this.stagedWrites) {
          throw new Error(
            "State updates are only allowed inside event handlers",
          );
        }
        const key = validateStateKey(
          requireStringHandle(ctx, keyHandle, "useValue key"),
        );
        const valJson = requireStringHandle(
          ctx,
          valJsonHandle,
          "useValue value",
        );
        let parsed: unknown;
        try {
          parsed = JSON.parse(valJson);
        } catch {
          throw new Error("Invalid state value JSON");
        }
        const clean = sanitizeJsonValue(parsed, QUOTAS.MAX_SCOPE_VALUE_BYTES);
        if (!clean.ok) {
          const message = `useValue("${key}") value invalid: ${clean.error}`;
          if (clean.resource) this.failResource(record, message);
          throw new Error(message);
        }
        const scope = this.getOrCreateScope(record.scopeId);
        const preview = new Map<string, JsonValue>(scope.values);
        for (const [sk, sv] of this.stagedWrites.entries()) {
          preview.set(sk, sv);
        }
        preview.set(key, clean.value);
        this.checkScopeBudget(
          record,
          preview,
          new Map([...scope.defaults, ...(this.stagedDefaults ?? [])]),
        );
        this.stagedWrites.set(key, clean.value);
        return ctx.undefined;
      },
    );

    const resourceFn = ctx.newFunction("__hostResourceLimit", () =>
      this.failResource(
        record,
        `Handler quota exceeded (${QUOTAS.MAX_HANDLERS})`,
      ),
    );
    try {
      // Evaluate prelude initializer closure inside fresh context
      record.deadline = Date.now() + QUOTAS.SOFT_INTERRUPT_MS;
      const preludeResult = ctx.evalCode(GUEST_PRELUDE, "prelude.js");
      record.deadline = Number.POSITIVE_INFINITY;
      if (preludeResult.error !== undefined) {
        let msg: string;
        try {
          msg = this.formatQuickJSError(record, preludeResult.error);
        } finally {
          preludeResult.error.dispose();
        }
        throw new Error(`Sandbox prelude failed: ${msg}`);
      }

      const initFn = resultValue(preludeResult);
      try {
        record.deadline = Date.now() + QUOTAS.SOFT_INTERRUPT_MS;
        const candidateHandle = ctx.newNumber(record.candidateId);
        let apiRes;
        try {
          apiRes = ctx.callFunction(initFn, ctx.undefined, [
            readFn,
            writeFn,
            resourceFn,
            candidateHandle,
          ]);
        } finally {
          candidateHandle.dispose();
        }
        record.deadline = Number.POSITIVE_INFINITY;
        if (apiRes.error !== undefined) {
          let msg: string;
          try {
            msg = this.formatQuickJSError(record, apiRes.error);
          } finally {
            apiRes.error.dispose();
          }
          throw new Error(`Sandbox prelude init failed: ${msg}`);
        }
        const apiObj = resultValue(apiRes);
        try {
          record.mountFactoryFn = ctx.getProp(apiObj, "mountFactory");
          record.renderComponentFn = ctx.getProp(apiObj, "renderComponent");
          record.dispatchEventFn = ctx.getProp(apiObj, "dispatchEvent");
          record.classifyErrorFn = ctx.getProp(apiObj, "classifyError");
        } finally {
          apiObj.dispose();
        }
      } finally {
        initFn.dispose();
      }
    } catch (err) {
      readFn.dispose();
      writeFn.dispose();
      resourceFn.dispose();
      this.disposeBlockRecord(record);
      throw err;
    }

    readFn.dispose();
    writeFn.dispose();
    resourceFn.dispose();
    return record;
  }

  /**
   * Safely extract an error string from an arbitrary guest exception handle
   * without ever calling unbounded recursive `ctx.dump()` on guest objects.
   */
  private formatQuickJSError(
    record: BlockRecord<H>,
    errHandle: H,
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
        let nameHandle: H | null = null;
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
        let msgHandle: H | null = null;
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
    record: BlockRecord<H>,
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
      const result = fn();
      if (record.resourceError) throw record.resourceError;
      return result;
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
    pending = false,
    revision?: number,
    initialDefaults?: Record<string, JsonValue>,
  ): void {
    const key = blockMapKey(scopeId, blockId);
    let existing = this.blocks.get(key);
    // 只有同一实例的真实原文追加允许保留旧画面；重写不能借用旧成功版本。
    if (
      existing &&
      (existing.instanceId !== instanceId ||
        (!source.startsWith(existing.acceptedHead) &&
          source.trimEnd() !== existing.acceptedHead.trimEnd()))
    ) {
      this.disposeBlockRecord(existing);
      this.blocks.delete(key);
      existing = undefined;
    }
    const waiting = () =>
      this.emit({
        type: "pending",
        requestId,
        scopeId,
        blockId,
        instanceId,
        revision,
      });
    const reject = (phase: ExecutionPhase, error: Error) => {
      const hardFailure = error instanceof ResourceLimitError;
      if (hardFailure) {
        this.attempts.delete(key);
        this.transpiled.delete(key);
      }
      if (pending && !hardFailure) {
        waiting();
        return;
      }
      if (existing) {
        this.disposeBlockRecord(existing);
        this.blocks.delete(key);
      }
      this.emit({
        type: "error",
        requestId,
        scopeId,
        blockId,
        instanceId,
        phase,
        message: error.message,
        hard: hardFailure,
      });
    };
    if (byteLength(source) > QUOTAS.MAX_SOURCE_BYTES) {
      reject("compile", new ResourceLimitError("Source exceeds limit"));
      return;
    }
    // 未有有效 JSX 的帧也恢复快照；mount/update 均只补缺键，绝不覆盖已提交值。
    const scope = this.getOrCreateScope(scopeId);
    this.restoreScopeSnapshot(scope, initialValues, initialDefaults);
    let prefix;
    try {
      prefix = pending
        ? extractStreamingPrefix(source)
        : { source, head: source };
    } catch (err) {
      reject("compile", err instanceof Error ? err : new Error(String(err)));
      return;
    }
    if (
      !prefix ||
      (pending &&
        existing &&
        prefix.head.length < existing.acceptedHead.length &&
        prefix.head.trimEnd() !== existing.acceptedHead.trimEnd())
    ) {
      waiting();
      return;
    }
    if (existing?.source === prefix.source) {
      existing.acceptedHead = prefix.head;
      if (pending) {
        // 未确认的新修订只复用旧候选，事件仍归属于最近已渲染的修订。
        waiting();
      } else {
        // 仅关闭围栏也要确认最终修订；无需重复编译，但必须刷新树和处理器。
        existing.revision = revision;
        this.renderBlock(requestId, existing);
      }
      return;
    }

    const previousAttempt = this.attempts.get(key);
    if (
      previousAttempt?.instanceId === instanceId &&
      previousAttempt.source === prefix.source &&
      previousAttempt.stateVersion === scope.valuesRevision
    ) {
      reject(previousAttempt.phase, previousAttempt.error);
      return;
    }
    const rememberFailure = (phase: ExecutionPhase, error: Error) => {
      this.attempts.set(key, {
        instanceId,
        source: prefix.source,
        stateVersion: scope.valuesRevision,
        phase,
        error,
      });
      reject(phase, error);
    };

    // 全 Worker 串行执行，更新时最多临时增加一个候选 runtime。
    if (!existing && this.blocks.size >= QUOTAS.MAX_ACTIVE_BLOCKS) {
      this.emit({
        type: "error",
        requestId,
        scopeId,
        blockId,
        instanceId,
        phase: "compile",
        message: `Active interactive block limit exceeded (${QUOTAS.MAX_ACTIVE_BLOCKS})`,
        hard: true,
      });
      return;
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

    let record: BlockRecord<H> | null = null;
    let compileError: Error | null = null;

    try {
      let cached = this.transpiled.get(key);
      if (cached?.source !== prefix.source) {
        cached = {
          source: prefix.source,
          result: transpileIntelligentUI(prefix.source),
        };
        this.transpiled.set(key, cached);
      }
      const transpiled = cached.result;
      if (!transpiled.ok) {
        compileError = new Error(transpiled.error);
      } else {
        record = this.createIsolatedBlock(
          scopeId,
          blockId,
          instanceId,
          prefix.source,
        );
        record.acceptedHead = prefix.head;
        record.revision = revision;
        const ctx = record.ctx;
        this.activeBlock = record;
        this.activePhase = "compile";
        record.deadline = Date.now() + QUOTAS.SOFT_INTERRUPT_MS;
        try {
          const factoryRes = ctx.evalCode(
            transpiled.code,
            `block-${blockId}.js`,
          );
          if (factoryRes.error !== undefined) {
            try {
              compileError = this.quickJSError(record, factoryRes.error);
            } finally {
              factoryRes.error.dispose();
            }
          } else {
            const factoryHandle = resultValue(factoryRes);
            try {
              const mountRes = ctx.callFunction(
                record.mountFactoryFn!,
                ctx.undefined,
                [factoryHandle],
              );
              if (mountRes.error !== undefined) {
                try {
                  compileError = this.quickJSError(record, mountRes.error);
                } finally {
                  mountRes.error.dispose();
                }
              } else {
                resultValue(mountRes).dispose();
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
      compileError = err instanceof Error ? err : new Error(String(err));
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
      rememberFailure("compile", compileError ?? new Error("Compile failed"));
      return;
    }

    // 候选树和默认值完整验证后才交换运行实例；失败不触碰旧回调或共享状态。
    try {
      const prepared = this.prepareRender(requestId, record);
      for (const [stateKey, value] of prepared.staged)
        scope.values.set(stateKey, value);
      for (const [stateKey, value] of prepared.defaults)
        scope.defaults.set(stateKey, value);
      if (prepared.staged.size || prepared.defaults.size)
        scope.valuesRevision++;
      this.attempts.delete(key);
      this.blocks.set(key, record);
      if (existing) this.disposeBlockRecord(existing);
      this.emit({
        type: "render",
        requestId,
        scopeId,
        blockId,
        instanceId,
        revision,
        stateVersion: scope.stateVersion,
        tree: prepared.tree,
        defaultConflicts: [...prepared.conflicts],
        scopeValues: scopeSnapshot(scope.values),
        scopeDefaults: scopeSnapshot(scope.defaults),
      });
    } catch (err) {
      this.disposeBlockRecord(record);
      rememberFailure(
        "render",
        err instanceof Error ? err : new Error(String(err)),
      );
    }
  }

  private prepareRender(requestId: number, record: BlockRecord<H>) {
    record.deps.clear();
    record.renderGeneration++;
    const staged = new Map<string, JsonValue>();
    const defaults = new Map<string, JsonValue>();
    const conflicts = new Set<string>();
    this.stagedWrites = staged;
    this.stagedDefaults = defaults;
    this.defaultConflicts = conflicts;
    try {
      const rawJson = this.runWithPhase(requestId, record, "render", () => {
        const ctx = record.ctx;
        const res = ctx.callFunction(
          record.renderComponentFn!,
          ctx.undefined,
          [],
        );
        if (res.error !== undefined) {
          try {
            throw this.quickJSError(record, res.error);
          } finally {
            res.error.dispose();
          }
        }
        try {
          return requireStringHandle(ctx, resultValue(res), "Rendered UI tree");
        } finally {
          resultValue(res).dispose();
        }
      });
      const validated = validateTree(JSON.parse(rawJson));
      if (!validated.ok)
        throw new (validated.resource ? ResourceLimitError : Error)(
          validated.error,
        );
      return { tree: validated.tree, staged, defaults, conflicts };
    } finally {
      this.stagedWrites = null;
      this.stagedDefaults = null;
      this.defaultConflicts = null;
    }
  }

  private renderBlock(
    requestId: number,
    record: BlockRecord<H>,
    ackSeq?: number,
  ): void {
    const scope = this.getOrCreateScope(record.scopeId);
    try {
      const prepared = this.prepareRender(requestId, record);
      // 默认值与渲染同属事务，执行、序列化和树校验全部成功后才占用配额。
      for (const [key, value] of prepared.staged) scope.values.set(key, value);
      for (const [key, value] of prepared.defaults)
        scope.defaults.set(key, value);
      if (prepared.staged.size || prepared.defaults.size)
        scope.valuesRevision++;
      this.emit({
        type: "render",
        requestId,
        scopeId: record.scopeId,
        blockId: record.blockId,
        instanceId: record.instanceId,
        stateVersion: scope.stateVersion,
        ackSeq,
        tree: prepared.tree,
        defaultConflicts: [...prepared.conflicts],
        revision: record.revision,
        scopeValues: scopeSnapshot(scope.values),
        scopeDefaults: scopeSnapshot(scope.defaults),
      });
    } catch (err) {
      const hard = err instanceof ResourceLimitError;
      if (hard) this.removeFaultedBlock(record);
      this.emit({
        type: "error",
        requestId,
        scopeId: record.scopeId,
        blockId: record.blockId,
        instanceId: record.instanceId,
        phase: "render",
        message: err instanceof Error ? err.message : String(err),
        hard,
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
      req.pending,
      req.revision,
      req.initialDefaults,
    );
  }

  private handleUpdate(req: Extract<WorkerRequest, { type: "update" }>): void {
    this.compileAndMount(
      req.requestId,
      req.scopeId,
      req.blockId,
      req.instanceId,
      req.source,
      req.initialValues,
      req.pending,
      req.revision,
      req.initialDefaults,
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
    if (
      !req.handlerId.startsWith(
        `g${record.renderGeneration}:r${record.candidateId}:`,
      )
    ) {
      this.emit({
        type: "ack",
        requestId: req.requestId,
        scopeId: req.scopeId,
        blockId: req.blockId,
        instanceId: req.instanceId,
        ackSeq: req.eventSeq,
      });
      return;
    }

    const cleanArgs = sanitizeJsonValue(req.args, QUOTAS.MAX_EVENT_ARG_BYTES);
    if (!cleanArgs.ok) {
      if (cleanArgs.resource) this.removeFaultedBlock(record);
      this.emit({
        type: "error",
        requestId: req.requestId,
        scopeId: req.scopeId,
        blockId: req.blockId,
        instanceId: req.instanceId,
        phase: "event",
        message: `Event arguments invalid: ${cleanArgs.error}`,
        hard: cleanArgs.resource === true,
        ackSeq: req.eventSeq,
      });
      return;
    }

    const staged = new Map<string, JsonValue>();
    const defaults = new Map<string, JsonValue>();
    this.stagedWrites = staged;
    this.stagedDefaults = defaults;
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
        if (res.error !== undefined) {
          try {
            throw this.quickJSError(record, res.error);
          } finally {
            res.error.dispose();
          }
        }
        try {
          // 不信任可被 guest 修改的 Promise.prototype.then；直接检查 QuickJS 内部品牌。
          const promise = ctx.getPromiseState(resultValue(res));
          if (promise.type === "rejected") promise.error.dispose();
          if (promise.type === "fulfilled" && !promise.notAPromise)
            promise.value.dispose();
          if (promise.type !== "fulfilled" || !promise.notAPromise) {
            throw new Error("Async event handlers are not supported");
          }
        } finally {
          resultValue(res).dispose();
        }
      });
    } catch (err) {
      // 事件异常丢弃未提交写入；真实资源故障同时销毁当前 runtime。
      this.stagedWrites = null;
      const hard = err instanceof ResourceLimitError;
      if (hard) this.removeFaultedBlock(record);
      this.emit({
        type: "error",
        requestId: req.requestId,
        scopeId: req.scopeId,
        blockId: req.blockId,
        instanceId: req.instanceId,
        phase: "event",
        message: err instanceof Error ? err.message : String(err),
        hard,
        ackSeq: req.eventSeq,
      });
      return;
    } finally {
      this.stagedWrites = null;
      this.stagedDefaults = null;
    }

    const scope = this.getOrCreateScope(req.scopeId);
    for (const [key, value] of defaults) scope.defaults.set(key, value);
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
      scope.valuesRevision++;
    }

    // 先发布已提交状态；即使随后重渲染失败或超时，恢复快照也不能退回旧值。
    this.emit({
      type: "commit",
      requestId: req.requestId,
      scopeId: req.scopeId,
      blockId: req.blockId,
      instanceId: req.instanceId,
      stateVersion: scope.stateVersion,
      scopeValues: scopeSnapshot(scope.values),
      scopeDefaults: scopeSnapshot(scope.defaults),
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

  private handleUnmount(
    req: Extract<WorkerRequest, { type: "unmount" }>,
  ): void {
    const key = blockMapKey(req.scopeId, req.blockId);
    const existing = this.blocks.get(key);
    if (existing && existing.instanceId === req.instanceId) {
      this.disposeBlockRecord(existing);
      this.blocks.delete(key);
    }
    if (!existing || existing.instanceId === req.instanceId) {
      if (this.attempts.get(key)?.instanceId === req.instanceId)
        this.attempts.delete(key);
      this.transpiled.delete(key);
    }
    if (!this.hasActiveBlocksForScope(req.scopeId)) {
      const scope = this.scopes.get(req.scopeId);
      if (scope && scope.values.size === 0) {
        this.scopes.delete(req.scopeId);
      }
    }
  }

  private handleRestoreScope(
    req: Extract<WorkerRequest, { type: "restoreScope" }>,
  ): void {
    this.handleUnmount({ ...req, type: "unmount" });
    const scope = this.getOrCreateScope(req.scopeId);
    scope.values.clear();
    scope.defaults.clear();
    this.restoreScopeSnapshot(scope, req.values, req.defaults);
    scope.stateVersion++;
    scope.valuesRevision++;
    // The revoked event may already have regenerated sibling handlers. Publish
    // fresh authoritative trees so those controls do not retain stale IDs.
    for (const record of this.blocks.values()) {
      if (record.scopeId === req.scopeId)
        this.renderBlock(req.requestId, record);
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
    for (const key of this.attempts.keys()) {
      if (key.startsWith(`${req.scopeId}\0`)) this.attempts.delete(key);
    }
    for (const key of this.transpiled.keys()) {
      if (key.startsWith(`${req.scopeId}\0`)) this.transpiled.delete(key);
    }
    this.scopes.delete(req.scopeId);
  }
}
