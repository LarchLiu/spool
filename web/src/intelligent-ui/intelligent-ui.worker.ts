import {
  newQuickJSWASMModuleFromVariant,
  newVariant,
  type QuickJSHandle,
} from "quickjs-emscripten-core";
import releaseSyncVariant from "@jitl/quickjs-wasmfile-release-sync";
import wasmLocation from "@jitl/quickjs-wasmfile-release-sync/wasm?url&no-inline";
import { IntelligentUISandboxCore } from "./sandbox-core.js";
import type { WorkerRequest, WorkerResponse } from "./protocol.js";

const workerScope = self as unknown as {
  postMessage: (msg: WorkerResponse) => void;
  addEventListener: (
    type: "message",
    listener: (ev: MessageEvent<WorkerRequest>) => void,
  ) => void;
};

let core: IntelligentUISandboxCore<QuickJSHandle> | null = null;
const pendingQueue: WorkerRequest[] = [];
let initFailed: string | null = null;

function post(msg: WorkerResponse): void {
  workerScope.postMessage(msg);
}

function drainQueue(): void {
  if (!core) return;
  while (pendingQueue.length > 0) {
    const req = pendingQueue.shift()!;
    core.handleRequest(req);
  }
}

workerScope.addEventListener("message", (event: MessageEvent<WorkerRequest>) => {
  const req = event.data;
  if (!req || typeof req !== "object") return;
  if (initFailed) {
    post({
      type: "done",
      requestId: req.requestId,
      ok: false,
      message: initFailed,
    });
    return;
  }
  if (!core) {
    pendingQueue.push(req);
    return;
  }
  core.handleRequest(req);
});

async function boot(): Promise<void> {
  try {
    const resolvedWasmUrl = new URL(wasmLocation, self.location.href).href;
    const variant = newVariant(releaseSyncVariant, {
      wasmLocation: resolvedWasmUrl,
    });
    const QuickJS = await newQuickJSWASMModuleFromVariant(variant);
    core = new IntelligentUISandboxCore<QuickJSHandle>(QuickJS, post);
    post({ type: "ready" });
    drainQueue();
  } catch (err) {
    initFailed =
      err instanceof Error
        ? err.message
        : "Failed to initialize QuickJS WASM sandbox";
    post({
      type: "boot_error",
      message: initFailed,
    });
    while (pendingQueue.length > 0) {
      const req = pendingQueue.shift()!;
      post({
        type: "done",
        requestId: req.requestId,
        ok: false,
        message: initFailed,
      });
    }
  }
}

void boot();
