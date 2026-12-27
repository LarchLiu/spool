import assert from "node:assert/strict";
import { EventEmitter } from "node:events";
import { setTimeout as delay } from "node:timers/promises";
import test from "node:test";
import { createPWASmokeLifecycle } from "./pwa-business-lifecycle.mjs";

function deferred() {
  let resolve, reject;
  const promise = new Promise((yes, no) => {
    resolve = yes;
    reject = no;
  });
  return { promise, resolve, reject };
}

function fixture(t) {
  const signals = new EventEmitter();
  const closeErrors = [];
  let closed = 0;
  const lifecycle = createPWASmokeLifecycle({
    signals,
    onClosed: () => closed++,
    onCloseError: (error) => closeErrors.push(error),
  });
  t.after(() => lifecycle.dispose());
  return { signals, lifecycle, closeErrors, closed: () => closed };
}

function observe(promise) {
  const state = { settled: false };
  state.done = promise.then(
    (value) => {
      state.settled = true;
      return { value };
    },
    (error) => {
      state.settled = true;
      return { error };
    },
  );
  return state;
}

for (const signal of ["SIGINT", "SIGTERM"]) {
  for (const phase of ["首次启动", "冷启动"]) {
    test(`${signal} 在${phase}期间等待迟到浏览器关闭，不继续安装或提前清理`, async (t) => {
      const f = fixture(t);
      const started = deferred(),
        created = deferred(),
        closing = deferred(),
        stopped = deferred();
      const events = [];
      let continued = false;
      const context = {
        async close() {
          events.push("close-start");
          closing.resolve();
          await stopped.promise;
          events.push("close-finish");
        },
      };
      const work = observe(
        f.lifecycle.run(async () => {
          if (phase === "冷启动") {
            const first = await f.lifecycle.launch(async () => ({
              close: async () => {},
            }));
            await f.lifecycle.close(first);
          }
          await f.lifecycle.launch(() => {
            started.resolve();
            return created.promise;
          });
          continued = true;
        }),
      );
      await started.promise;
      f.signals.emit(signal);
      await delay(0);
      assert.equal(work.settled, false, "启动返回前不能进入外层清理");
      created.resolve(context);
      await closing.promise;
      assert.equal(work.settled, false, "浏览器退出前不能删除 profile");
      assert.equal(f.lifecycle.contexts.has(context), true);
      stopped.resolve();
      const result = await work.done;
      events.push("run-stopped", "profile-removed");
      assert.equal(result.error, f.lifecycle.signal.reason);
      assert.equal(continued, false);
      assert.equal(f.lifecycle.contexts.size, 0);
      assert.equal(f.closed(), phase === "冷启动" ? 2 : 1);
      assert.deepEqual(events, [
        "close-start",
        "close-finish",
        "run-stopped",
        "profile-removed",
      ]);
      assert.deepEqual(f.closeErrors, []);
    });
  }
}

test("中断关闭当前浏览器以解除 RPC 等待，并等待实际退出后才卸载", async (t) => {
  const f = fixture(t);
  const request = deferred(),
    installed = deferred(),
    closing = deferred(),
    stopped = deferred();
  const context = {
    async close() {
      closing.resolve();
      request.reject(new Error("浏览器已关闭"));
      await stopped.promise;
    },
  };
  const work = observe(
    f.lifecycle.run(async () => {
      await f.lifecycle.launch(async () => context);
      installed.resolve();
      await request.promise;
      assert.fail("中断后的安装流程不能继续");
    }),
  );
  await installed.promise;
  f.signals.emit("SIGINT");
  await closing.promise;
  await delay(0);
  assert.equal(work.settled, false);
  stopped.resolve();
  assert.equal((await work.done).error, f.lifecycle.signal.reason);
  assert.equal(f.closed(), 1);
  assert.equal(f.lifecycle.contexts.size, 0);
});

test("中断后不新建业务浏览器，但允许主流程停止后的卸载恢复浏览器", async (t) => {
  const f = fixture(t);
  let businessLaunches = 0,
    cleanupLaunches = 0;
  const work = observe(
    f.lifecycle.run(async () => {
      f.signals.emit("SIGINT");
      await f.lifecycle.launch(async () => {
        businessLaunches++;
        return { close: async () => {} };
      });
    }),
  );
  assert.equal((await work.done).error, f.lifecycle.signal.reason);
  assert.equal(businessLaunches, 0);
  const cleanup = await f.lifecycle.launch(
    async () => {
      cleanupLaunches++;
      return { close: async () => {} };
    },
    { cleanup: true },
  );
  // 第二种信号不能打断已经开始的卸载清理。
  f.signals.emit("SIGTERM");
  assert.equal(f.lifecycle.contexts.has(cleanup), true);
  await f.lifecycle.closeAll();
  assert.equal(cleanupLaunches, 1);
  assert.equal(f.closed(), 1);
  assert.equal(f.lifecycle.contexts.size, 0);
});

test("安装 RPC 即使在中断后成功返回也不继续下一步", async (t) => {
  const f = fixture(t);
  const started = deferred(),
    completed = deferred();
  let continued = false;
  const work = observe(
    f.lifecycle.run(async () => {
      await f.lifecycle.launch(async () => ({ close: async () => {} }));
      started.resolve();
      await completed.promise;
      f.lifecycle.check();
      continued = true;
    }),
  );
  await started.promise;
  f.signals.emit("SIGTERM");
  await delay(0);
  assert.equal(work.settled, false, "必须等进行中的安装结束再开始卸载");
  completed.resolve();
  assert.equal((await work.done).error, f.lifecycle.signal.reason);
  assert.equal(continued, false);
  assert.equal(f.lifecycle.contexts.size, 0);
});

test("中断、普通关闭和清理共用一次浏览器关闭及一次计数", async (t) => {
  const f = fixture(t);
  const ready = deferred(),
    stopped = deferred();
  let calls = 0,
    ordinaryClose;
  const context = {
    async close() {
      calls++;
      await stopped.promise;
    },
  };
  const work = observe(
    f.lifecycle.run(async () => {
      await f.lifecycle.launch(async () => context);
      ordinaryClose = f.lifecycle.close(context);
      ready.resolve();
      await ordinaryClose;
    }),
  );
  await ready.promise;
  f.signals.emit("SIGINT");
  f.signals.emit("SIGTERM");
  assert.equal(calls, 1);
  stopped.resolve();
  assert.equal((await work.done).error, f.lifecycle.signal.reason);
  await f.lifecycle.closeAll();
  assert.equal(calls, 1);
  assert.equal(f.closed(), 1);
});

test("关闭失败保留浏览器所有权并报告错误，不允许删除 profile", async (t) => {
  const f = fixture(t);
  const error = new Error("合成关闭失败");
  const context = {
    close: async () => {
      throw error;
    },
  };
  const result = await observe(
    f.lifecycle.run(async () => {
      await f.lifecycle.launch(async () => context);
      f.signals.emit("SIGINT");
    }),
  ).done;
  assert.equal(result.error, f.lifecycle.signal.reason);
  assert.equal(f.lifecycle.contexts.has(context), true);
  assert.equal(f.closed(), 0);
  assert.ok(f.closeErrors.includes(error));
});

test("正常流程保留结果，普通失败保留原异常，最终释放信号监听器", async (t) => {
  const f = fixture(t);
  const context = { close: async () => {} };
  assert.equal(
    await f.lifecycle.run(async () => {
      await f.lifecycle.launch(async () => context);
      return "completed";
    }),
    "completed",
  );
  await f.lifecycle.closeAll();
  f.lifecycle.dispose();
  assert.equal(f.closed(), 1);
  assert.equal(f.signals.listenerCount("SIGINT"), 0);
  assert.equal(f.signals.listenerCount("SIGTERM"), 0);
  const failed = fixture(t);
  const error = new Error("合成业务失败");
  assert.equal(
    (
      await observe(
        failed.lifecycle.run(async () => {
          throw error;
        }),
      ).done
    ).error,
    error,
  );
});
