// 仅在可信编译 runtime 中运行；nativeGuest 从私有初始化参数捕获，不写入全局。
import { IntelligentUISandboxCore, type SandboxEngine, type SandboxContext, type SandboxHandle, type SandboxRuntime, type SandboxResult } from "../../web/src/intelligent-ui/sandbox-core";
import { QUOTAS, byteLength, sanitizeJsonValue, type WorkerRequest } from "../../web/src/intelligent-ui/protocol";

type NativeGuest = (operation: string, args: string, callback?: (...ids: number[]) => number) => string;
const FORBIDDEN = new Set(["__proto__", "constructor", "prototype"]);
const id = (value: unknown) => typeof value === "string" && value.length > 0 && value.length <= 512 && !value.includes("\0");
function state(raw: unknown): void {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) throw Error("Invalid scope snapshot");
  const entries = Object.entries(raw);
  if (entries.length > QUOTAS.MAX_SCOPE_KEYS) throw Error("Scope key limit exceeded");
  for (const [key, value] of entries) {
    if (!key || key.length > 128 || FORBIDDEN.has(key)) throw Error("Invalid state key");
    const clean = sanitizeJsonValue(value, QUOTAS.MAX_SCOPE_VALUE_BYTES);
    if (!clean.ok) throw Error(clean.error);
  }
}
function validateRequest(raw: unknown): asserts raw is WorkerRequest {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) throw Error("Invalid request");
  const r = raw as Record<string, unknown>;
  const allowed: Record<string, string[]> = {
    mount: ["source", "pending", "revision", "initialValues", "initialDefaults"],
    update: ["source", "pending", "revision", "initialValues", "initialDefaults"],
    event: ["handlerId", "eventSeq", "args"], unmount: [],
    restoreScope: ["values", "defaults"], disposeScope: [],
  };
  const extra = typeof r.type === "string" && Object.hasOwn(allowed, r.type) ? allowed[r.type] : undefined;
  if (!extra || !Number.isSafeInteger(r.requestId) || Number(r.requestId) <= 0 || !id(r.scopeId)) throw Error("Invalid request identity");
  const fields = ["type", "requestId", "scopeId", ...(r.type !== "disposeScope" ? ["blockId", "instanceId"] : []), ...extra];
  if (Object.keys(r).some(k => !fields.includes(k))) throw Error("Unknown request field");
  if (r.type !== "disposeScope" && (!id(r.blockId) || !id(r.instanceId))) throw Error("Invalid block identity");
  if (r.type === "mount" || r.type === "update") {
    if (typeof r.source !== "string" || byteLength(r.source) > QUOTAS.MAX_SOURCE_BYTES || typeof r.pending !== "boolean" || !Number.isSafeInteger(r.revision) || Number(r.revision) < 0) throw Error("Invalid source update");
    if (r.initialValues !== undefined) state(r.initialValues);
    if (r.initialDefaults !== undefined) state(r.initialDefaults);
    if (byteLength(JSON.stringify(r.initialValues ?? {})) + byteLength(JSON.stringify(r.initialDefaults ?? {})) > QUOTAS.MAX_SCOPE_TOTAL_BYTES) throw Error("Scope snapshot limit exceeded");
  } else if (r.type === "event") {
    const clean = sanitizeJsonValue(r.args, QUOTAS.MAX_EVENT_ARG_BYTES);
    if (!id(r.handlerId) || !Array.isArray(r.args) || !clean.ok || !Number.isSafeInteger(r.eventSeq) || Number(r.eventSeq) <= 0) throw Error("Invalid event");
  } else if (r.type === "restoreScope") {
    state(r.values); state(r.defaults ?? {});
    if (byteLength(JSON.stringify(r.values)) + byteLength(JSON.stringify(r.defaults ?? {})) > QUOTAS.MAX_SCOPE_TOTAL_BYTES) throw Error("Scope snapshot limit exceeded");
  }
}

(globalThis as unknown as { __spoolIUIInitialize: unknown }).__spoolIUIInitialize = function initialize(nativeGuest: NativeGuest, emit: (json: string) => void) {
  const call = (op: string, args: unknown[], callback?: (...ids: number[]) => number): any => JSON.parse(nativeGuest(op, JSON.stringify(args), callback));
  class Handle implements SandboxHandle {
    private released = false;
    constructor(readonly runtime: Runtime, readonly token: number, readonly borrowed = false) {}
    dispose() { if (!this.released && !this.borrowed) { call("releaseValue", [this.runtime.token, this.token]); this.released = true; } }
  }
  class Runtime implements SandboxRuntime {
    readonly token = call("create", []);
    private interrupt = () => false;
    private disposed = false;
    context: Context | null = null;
    setMemoryLimit(bytes: number) { call("memory", [this.token, bytes]); }
    setMaxStackSize(bytes: number) { call("stack", [this.token, bytes]); }
    setInterruptHandler(fn: () => boolean) { this.interrupt = fn; }
    setDeadline(deadline: number) { call("deadline", [this.token, Number.isFinite(deadline) ? Math.max(0, deadline - Date.now()) : -1]); }
    result(raw: { value?: number; error?: number; interrupted?: boolean }): SandboxResult {
      if (raw.interrupted) this.interrupt();
      return raw.error ? { error: new Handle(this, raw.error) } : { value: new Handle(this, raw.value!) };
    }
    newContext() { return this.context ??= new Context(this); }
    dispose() { if (!this.disposed) { call("close", [this.token]); this.disposed = true; } }
  }
  class Context implements SandboxContext {
    readonly undefined: Handle; readonly true: Handle; readonly null: Handle;
    constructor(readonly runtime: Runtime) {
      this.undefined = new Handle(runtime, call("constant", [runtime.token, "undefined"]), true);
      this.true = new Handle(runtime, call("constant", [runtime.token, "true"]), true);
      this.null = new Handle(runtime, call("constant", [runtime.token, "null"]), true);
    }
    private token(handle: SandboxHandle) {
      if (!(handle instanceof Handle) || handle.runtime !== this.runtime) throw Error("Cross-runtime handle");
      return handle.token;
    }
    newString(value: string) { return new Handle(this.runtime, call("string", [this.runtime.token, value])); }
    newNumber(value: number) { return new Handle(this.runtime, call("number", [this.runtime.token, value])); }
    newFunction(name: string, fn: (...args: SandboxHandle[]) => SandboxHandle) {
      const token = call("function", [this.runtime.token, name], (...tokens) => this.token(fn(...tokens.map(t => new Handle(this.runtime, t, true)))));
      return new Handle(this.runtime, token);
    }
    evalCode(code: string, filename = "<iui>") { return this.runtime.result(call("eval", [this.runtime.token, code, filename])); }
    callFunction(fn: SandboxHandle, self: SandboxHandle, args: SandboxHandle[]) { return this.runtime.result(call("call", [this.runtime.token, this.token(fn), this.token(self), args.map(v => this.token(v))])); }
    getProp(value: SandboxHandle, key: string) { return new Handle(this.runtime, call("prop", [this.runtime.token, this.token(value), key])); }
    typeof(value: SandboxHandle) { return call("typeof", [this.runtime.token, this.token(value)]); }
    getString(value: SandboxHandle) { return call("getString", [this.runtime.token, this.token(value)]); }
    getNumber(value: SandboxHandle) { return call("getNumber", [this.runtime.token, this.token(value)]); }
    eq(left: SandboxHandle, right: SandboxHandle) { return call("eq", [this.runtime.token, this.token(left), this.token(right)]); }
    getPromiseState(value: SandboxHandle): ReturnType<SandboxContext["getPromiseState"]> { return call("promise", [this.runtime.token, this.token(value)]) ? { type: "pending" } : { type: "fulfilled", notAPromise: true }; }
    dispose() { /* context 随独立 runtime 一起释放。 */ }
  }
  const engine: SandboxEngine = { newRuntime: () => new Runtime() };
  const core = new IntelligentUISandboxCore(engine, response => emit(JSON.stringify(response)));
  let lastRequestId = 0;
  const versions = new Map<string, { instance: string; revision: number; event: number }>();
  return function request(json: string) {
    const req = JSON.parse(json);
    validateRequest(req);
    if (req.requestId <= lastRequestId) throw Error("Stale request sequence");
    lastRequestId = req.requestId;
    const key = `${req.scopeId}\0${"blockId" in req ? req.blockId : ""}`;
    const previous = versions.get(key);
    if (req.type === "mount" || req.type === "update") {
      if (previous?.instance === req.instanceId && req.revision! <= previous.revision) throw Error("Stale source revision");
      versions.set(key, { instance: req.instanceId, revision: req.revision!, event: previous?.instance === req.instanceId ? previous.event : 0 });
    } else if (req.type === "event") {
      if (previous?.instance !== req.instanceId || req.eventSeq <= previous.event) throw Error("Stale event identity");
      previous.event = req.eventSeq;
    } else if (req.type === "disposeScope") {
      for (const k of versions.keys()) if (k.startsWith(`${req.scopeId}\0`)) versions.delete(k);
    } else if ((req.type === "unmount" || req.type === "restoreScope") && previous?.instance === req.instanceId) versions.delete(key);
    core.handleRequest(req);
    return "ok";
  };
};
