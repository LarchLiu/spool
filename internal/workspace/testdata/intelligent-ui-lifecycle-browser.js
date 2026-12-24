(async () => {
  const report = { ok: false, steps: [], pageErrors: [] };
  window.smokeReport = report;
  addEventListener("error", (event) => report.pageErrors.push(String(event.message)));
  addEventListener("unhandledrejection", (event) => report.pageErrors.push(String(event.reason)));
  const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
  async function wait(label, check) {
    const start = performance.now();
    while (performance.now() - start < 12000) {
      const value = check();
      if (value) return value;
      await sleep(30);
    }
    throw new Error(`等待超时：${label}`);
  }
  const latest = () => [...document.querySelectorAll("article.turn")].at(-1);
  const cards = () => [...(latest()?.querySelectorAll(".assistant .assistant-text .markdown-code-block") || [])];
  async function readyCount(expected) {
    return wait(`当前控制块计数 ${expected}`, () => {
      const block = cards().at(-2);
      block?.scrollIntoView({ block: "center", behavior: "instant" });
      return block?.querySelector(".iui-card") && block.textContent.includes(`计数: ${expected}`) ? block : null;
    });
  }
  async function bump(expected) {
    const block = await readyCount(expected - 1);
    block.querySelector(".iui-button").click();
    await readyCount(expected);
  }
  const textareaSetter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value").set;
  async function send(text) {
    const input = await wait("输入框可写", () => {
      const element = document.querySelector("#chat-message");
      return element && !element.disabled ? element : null;
    });
    textareaSetter.call(input, text);
    input.dispatchEvent(new Event("input", { bubbles: true }));
    const button = await wait("发送按钮可用", () => {
      const element = document.querySelector('button.send[type="submit"]');
      return element && !element.disabled ? element : null;
    });
    button.click();
    await wait("输入已发送", () => input.value === "");
  }
  const stopButton = () => document.querySelector('button.send[type="button"]:not([data-voice-capture])');
  async function stop() {
    (await wait("停止按钮", () => { const b = stopButton(); return b && !b.disabled ? b : null; })).click();
    await wait("停止已结算", () => !stopButton() && !latest()?.querySelector(".iui-root"));
  }
  async function finish() {
    const response = await fetch("/smoke/action?step=finish", { method: "POST" });
    if (!response.ok) throw new Error(`放行失败 ${response.status}`);
    await wait("回合已完成", () => !stopButton() && latest()?.dataset.turnStatus === "completed");
  }
  try {
    await wait("历史回合已加载", () => document.querySelectorAll("article.turn").length >= 16);
    report.longHistoryLoaded = true;
    await send("流式停止验收");
    await readyCount(4);
    await bump(5);
    await wait("未闭合块提前预览", () => {
      const block = cards().at(-1);
      block?.scrollIntoView({ block: "center", behavior: "instant" });
      return block?.querySelector(".iui-card") && block.textContent.includes("已完成后续块");
    });
    await stop();
    if (!latest().querySelector("pre code") || latest().querySelector(".iui-block-streaming")) throw new Error("停止后必须只保留源码");
    report.stoppedFallsBackToSource = true;
    report.steps.push("stop-falls-back");

    // 重新发送同一问题作为新回合重试，相同源码和 key 不能复用旧回合的 5。
    const stoppedID = latest().dataset.turnId;
    await send("流式停止验收");
    await readyCount(4);
    if (latest().dataset.turnId === stoppedID) throw new Error("重试未创建独立回合");
    report.retryUsesFreshState = true;
    await bump(5);
    await finish();
    await readyCount(5);
    report.completedKeepsState = true;
    report.steps.push("retry-and-complete");

    await send("引导前问题");
    await readyCount(4);
    await bump(5);
    await send("引导切换后的问题");
    const steer = await wait("队列引导按钮", () => document.querySelector(".queued-message-steer:not(:disabled)"));
    steer.click();
    // 已消费引导切换到新 scope。旧正文作为历史过程保留源码，不在新 scope 执行。
    await wait("引导已消费", () => !document.querySelector(".queued-message-steer"));
    await readyCount(4);
    report.steeringUsesFreshState = true;
    const previous = latest().querySelector(".work-label-toggle[aria-expanded=false]");
    previous?.click();
    await wait("历史答复仅源码", () => latest().querySelector(".tool-activity-list pre code"));
    // 展开历史会改变布局，须把当前答复滚回视口再判断执行资格。
    await readyCount(4);
    // 当前控制块及可见的未闭合预览可执行；同一过程列表中的旧答复必须只显示源码。
    const previousRoots = latest().querySelectorAll(".tool-progress-message .iui-root");
    const currentRoots = latest().querySelectorAll(".assistant .assistant-text .iui-root");
    if (previousRoots.length !== 0 || currentRoots.length < 1 || currentRoots.length > 2) throw new Error(`答复执行资格错误：历史 ${previousRoots.length}，当前 ${currentRoots.length}`);
    report.previousResponseNotExecutable = true;
    await bump(5);
    await finish();
    await readyCount(5);
    report.steps.push("steer-isolates-response");

    // 同页导航离开再返回应清空临时状态，但不能影响原生正文或重挂载无关工作区。
    const workspace = document.querySelector(".app");
    const sidebar = document.querySelector(".sidebar");
    const active = document.querySelector('.nav-chat-open[aria-current="page"]');
    const activeLabel = active?.textContent;
    const other = [...document.querySelectorAll('.nav-chat-open:not([aria-current="page"])')].find((button) => button.textContent.includes("另一会话"));
    if (!other) throw new Error("缺少用于切换的另一会话");
    other.click();
    await wait("已离开原会话", () => !document.querySelector(".iui-root"));
    (await wait("返回原会话按钮", () => [...document.querySelectorAll(".nav-chat-open")].find((button) => button.textContent === activeLabel))).click();
    await readyCount(4);
    report.chatSwitchClearsState = true;
    if (!workspace?.isConnected || !sidebar?.isConnected || document.querySelector(".app") !== workspace || document.querySelector(".sidebar") !== sidebar) throw new Error("会话切换重挂载了无关工作区");
    report.workspaceSurvivedChatSwitch = true;
    report.steps.push("chat-navigation-clears-state");
    report.ok = true;
  } catch (error) {
    report.error = String(error.stack || error);
    report.debugText = document.body.innerText.slice(-4500);
  } finally {
    await fetch("/smoke/report", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(report) }).catch(() => {});
  }
})();
