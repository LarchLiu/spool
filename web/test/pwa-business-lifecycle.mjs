export function createPWASmokeLifecycle({
  signals = process,
  onClosed = () => {},
  onCloseError = () => {},
} = {}) {
  const controller = new AbortController();
  const contexts = new Set();
  const closing = new Map();
  let running = false;
  const check = () => controller.signal.throwIfAborted();

  const close = (context) => {
    if (!contexts.has(context)) return Promise.resolve();
    if (!closing.has(context)) {
      const pending = (async () => {
        await context.close();
        if (contexts.delete(context)) onClosed();
      })().finally(() => closing.delete(context));
      closing.set(context, pending);
    }
    return closing.get(context);
  };
  const closeAll = async () => {
    for (const context of contexts) {
      try {
        await close(context);
      } catch (error) {
        // 未确认停止的浏览器继续保留所有权，调用者不能删除其 profile。
        onCloseError(error);
      }
    }
  };
  const onInterrupt = () => {
    if (controller.signal.aborted) return;
    controller.abort(
      new Error("PWA smoke 已中断；等待主流程停止后清理自有应用和浏览器。"),
    );
    if (running) {
      // 关闭已启动的浏览器，使进行中的 Playwright 等待及时结束。
      for (const context of contexts) void close(context).catch(() => {});
    }
  };

  return {
    signal: controller.signal,
    contexts,
    check,
    close,
    closeAll,
    async launch(create, { cleanup = false } = {}) {
      if (!cleanup) check();
      const context = await create();
      // 中断时尚未返回的启动也必须先接管，不能让清理遗漏迟到的浏览器。
      contexts.add(context);
      if (!cleanup) check();
      return context;
    },
    async run(work) {
      signals.once("SIGINT", onInterrupt);
      signals.once("SIGTERM", onInterrupt);
      running = true;
      try {
        check();
        const result = await work();
        check();
        return result;
      } catch (error) {
        throw controller.signal.aborted ? controller.signal.reason : error;
      } finally {
        running = false;
        // 不用 Promise.race：主流程及迟到的启动停止前，绝不开始卸载或删除。
        if (controller.signal.aborted) await closeAll();
      }
    },
    dispose() {
      signals.removeListener("SIGINT", onInterrupt);
      signals.removeListener("SIGTERM", onInterrupt);
    },
  };
}
