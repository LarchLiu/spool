import assert from "node:assert/strict";
import test from "node:test";
import { saveServerDelegationPreferences, waitForServerDelegationWrites } from "../src/server-dialog-delegation-writes.ts";

function deferred(context) {
  let resolve;
  const promise = new Promise(done => { resolve = done; });
  context.after(() => resolve());
  return { promise, resolve };
}

test("同服写入跨控件串行，读取等待所有写入，其他服务器不受阻塞", async context => {
  const gate = deferred(context), started = deferred(context), calls = [];
  const first = saveServerDelegationPreferences("serial", async () => {
    calls.push("first"); started.resolve(); await gate.promise; return true;
  });
  const second = saveServerDelegationPreferences("serial", async () => { calls.push("second"); return false; });
  await started.promise;
  let loaded = false;
  const load = waitForServerDelegationWrites("serial").then(() => { loaded = true; });
  assert.deepEqual(calls, ["first"]);
  assert.equal(await saveServerDelegationPreferences("other", async () => "other"), "other");
  assert.equal(loaded, false);
  gate.resolve();
  assert.equal(await first, true);
  assert.equal(await second, false);
  await load;
  assert.deepEqual(calls, ["first", "second"]);
  assert.equal(loaded, true);
});

test("旧写失败不会卡住重开的读取或后续关闭操作", async context => {
  const gate = deferred(context), started = deferred(context);
  const first = saveServerDelegationPreferences("failed", async () => {
    started.resolve(); await gate.promise; throw new Error("write failed");
  });
  const failed = assert.rejects(first, /write failed/);
  await started.promise;
  const second = saveServerDelegationPreferences("failed", async () => false);
  const load = waitForServerDelegationWrites("failed");
  gate.resolve();
  await failed;
  assert.equal(await second, false);
  await load;
});

test("关闭控件可以撤销等待读取，但不取消已提交的写入", async context => {
  const gate = deferred(context), started = deferred(context);
  let committed = false;
  const save = saveServerDelegationPreferences("cancel-read", async () => {
    started.resolve(); await gate.promise; committed = true;
  });
  await started.promise;
  const controller = new AbortController();
  const load = waitForServerDelegationWrites("cancel-read", controller.signal);
  const rejected = assert.rejects(load, error => error.name === "AbortError");
  controller.abort();
  await rejected;
  assert.equal(committed, false);
  gate.resolve();
  await save;
  await waitForServerDelegationWrites("cancel-read");
  assert.equal(committed, true);
});

test("排队的旧控件失效后不发起写入，也不阻塞下一次保存", async context => {
  const gate = deferred(context), started = deferred(context);
  const first = saveServerDelegationPreferences("cancel-queued", async () => { started.resolve(); await gate.promise; });
  await started.promise;
  const controller = new AbortController();
  let submitted = false;
  const stale = saveServerDelegationPreferences("cancel-queued", async () => {
    controller.signal.throwIfAborted(); submitted = true;
  });
  const rejected = assert.rejects(stale, error => error.name === "AbortError");
  controller.abort();
  const last = saveServerDelegationPreferences("cancel-queued", async () => false);
  gate.resolve();
  await first; await rejected;
  assert.equal(await last, false);
  await waitForServerDelegationWrites("cancel-queued");
  assert.equal(submitted, false);
});
