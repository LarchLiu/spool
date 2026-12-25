(async () => {
  const report = {
    ok: false,
    steps: [],
    pageErrors: [],
    cspViolations: [],
    mainPageWasmBlocked: false,
    streamingBlock1ReadyBeforeComplete: false,
    streamingBlock2PlaceholderVisible: false,
    noNativeSelect: false,
    noLocalOnlyFooter: false,
    customSelectWorked: false,
    imeInputWorked: false,
    chartsCountAfterComplete: 0,
    stateSurvivedTurnCompletion: false,
    sourceToggleWorked: false,
    eventLatenciesMs: [],
  };
  window.smokeReport = report;

  window.addEventListener("error", (ev) => {
    report.pageErrors.push(String(ev.message || ev.error || "error"));
  });
  window.addEventListener("unhandledrejection", (ev) => {
    report.pageErrors.push(String(ev.reason || "unhandledrejection"));
  });
  window.addEventListener("securitypolicyviolation", (ev) => {
    report.cspViolations.push({
      directive: ev.effectiveDirective,
      blockedURI: ev.blockedURI,
    });
  });

  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  async function waitFor(label, predicate, timeoutMs = 15000) {
    const start = performance.now();
    while (performance.now() - start < timeoutMs) {
      const value = predicate();
      if (value) return value;
      await sleep(50);
    }
    throw new Error(`Timed out waiting for: ${label}`);
  }

  try {
    // 1. Verify main page CSP still blocks WebAssembly.compile (Worker-only CSP).
    try {
      const minimalWasm = new Uint8Array([0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00]);
      await WebAssembly.compile(minimalWasm);
      report.mainPageWasmBlocked = false;
    } catch {
      report.mainPageWasmBlocked = true;
    }
    report.steps.push("checked-main-csp");

    // 2. Wait for chat composer to be ready and send a message to trigger the streaming runner.
    const textarea = await waitFor(
      "ready composer #chat-message",
      () => {
        const el = document.querySelector("#chat-message");
        return el && !el.disabled && document.querySelector('.nav-chat-open[aria-current="page"]')
          ? el
          : null;
      },
    );
    const nativeSetter = Object.getOwnPropertyDescriptor(
      HTMLTextAreaElement.prototype,
      "value",
    ).set;
    nativeSetter.call(textarea, "展示交互组件");
    textarea.dispatchEvent(new Event("input", { bubbles: true }));
    const sendBtn = await waitFor(
      "enabled send button",
      () => {
        const btn = document.querySelector('button.send[type="submit"]');
        return btn && !btn.disabled ? btn : null;
      },
    );
    sendBtn.click();
    report.steps.push("sent-message");

    // 3. While turn is STILL STREAMING (runner blocked before chunk 2), verify:
    //    - Block 1 is already compiled and rendered (block-level streaming!).
    //    - Block 2 shows the generating placeholder.
    await waitFor(
      "block 1 rendered during streaming",
      () => {
        const block = document.querySelector(".assistant-text .markdown-code-block");
        block?.scrollIntoView({ block: "center", behavior: "instant" });
        return block?.querySelector(".iui-card.iui-tone-info .iui-card-tone-icon");
      },
    );
    report.streamingBlock1ReadyBeforeComplete = true;

    const streamingPlaceholder = await waitFor(
      "block 2 streaming placeholder",
      () => document.querySelector(".iui-block-streaming"),
    );
    report.streamingBlock2PlaceholderVisible = Boolean(streamingPlaceholder);
    report.noNativeSelect =
      document.querySelectorAll(".iui-root select").length === 0 &&
      document.querySelectorAll(".iui-select-source").length === 0;
    report.noLocalOnlyFooter = document.querySelectorAll(".iui-block-footer, .iui-block-local-only").length === 0;
    report.steps.push("verified-streaming-phase");

    // 4. Interact with Block 1 WHILE STILL STREAMING:
    //    a) CustomSelect: open listbox and choose "pro"
    const selectTrigger = await waitFor(
      "CustomSelect trigger",
      () => document.querySelector('.iui-select-field button[aria-haspopup="listbox"]'),
    );
    selectTrigger.scrollIntoView({ block: "center" });
    await sleep(50);
    selectTrigger.click();
    const proOption = await waitFor(
      "CustomSelect pro option",
      () => [...document.querySelectorAll('.iui-select-menu [role="option"]')].find(option => option.textContent === "专业版"),
    );
    const tSelectStart = performance.now();
    proOption.click();
    await waitFor(
      "CustomSelect updated to Pro",
      () =>
        document
          .querySelector('.iui-select-field button[aria-haspopup="listbox"]')
          ?.textContent?.includes("专业版"),
    );
    report.eventLatenciesMs.push(Math.round((performance.now() - tSelectStart) * 10) / 10);
    report.customSelectWorked = true;

    //    b) Input with Chinese IME compositionstart -> input -> compositionend
    const inputEl = await waitFor(
      "Input element",
      () => document.querySelector(".iui-input"),
    );
    const inputSetter = Object.getOwnPropertyDescriptor(
      HTMLInputElement.prototype,
      "value",
    ).set;
    inputEl.dispatchEvent(new CompositionEvent("compositionstart", { bubbles: true }));
    inputSetter.call(inputEl, "zhong");
    inputEl.dispatchEvent(new Event("input", { bubbles: true }));
    inputSetter.call(inputEl, "中文备注");
    const tImeStart = performance.now();
    inputEl.dispatchEvent(
      new CompositionEvent("compositionend", { data: "中文备注", bubbles: true }),
    );
    await waitFor(
      "IME value committed",
      () => document.body.textContent?.includes("备注: 中文备注"),
    );
    report.eventLatenciesMs.push(Math.round((performance.now() - tImeStart) * 10) / 10);
    report.imeInputWorked = true;

    //    c) Click +1 button twice to bump replicas from 4 -> 6 during streaming
    const bumpBtn = await waitFor(
      "Add replica button",
      () =>
        [...document.querySelectorAll(".iui-button")].find((b) =>
          b.textContent?.includes("+1"),
        ),
    );
    for (let i = 0; i < 2; i++) {
      const expected = 5 + i;
      const t0 = performance.now();
      bumpBtn.click();
      await waitFor(
        `replicas=${expected}`,
        () => document.body.textContent?.includes(`当前实例: ${expected}`),
      );
      report.eventLatenciesMs.push(Math.round((performance.now() - t0) * 10) / 10);
    }
    report.steps.push("interacted-during-streaming");

    // 5. Release chunk 2 and finish the turn.
    const releaseRes = await fetch("/smoke/action?step=stream-continue", { method: "POST" });
    if (!releaseRes.ok) throw new Error(`release failed: ${releaseRes.status}`);
    report.steps.push("released-chunk-2");

    // 必须先观察服务端状态事件已将回合更新为 completed，不能把第二段 delta 当作完成。
    const completedTurn = await waitFor("turn reports completed", () =>
      document.querySelector('article.turn:last-of-type[data-turn-status="completed"]'),
    );
    const finalAnswer = await waitFor("completed final answer subtree", () =>
      completedTurn.querySelector('.assistant[data-response-state="complete"] .assistant-text'),
    );

    // 6. Scroll block 2 into view (exercising IntersectionObserver lazy mount) and verify all 3 charts
    //    render with the live-mutated state (replicas=6, plan=pro, note=中文备注).
    await waitFor("block 2 code container exists", () => {
      const blocks = finalAnswer.querySelectorAll(".markdown-code-block");
      if (blocks.length >= 2) {
        blocks[1].scrollIntoView({ block: "center" });
        return blocks[1];
      }
      return null;
    });
    await waitFor(
      "3 charts rendered in block 2",
      () => {
        const blocks = document.querySelectorAll(".markdown-code-block");
        blocks[1]?.scrollIntoView({ block: "center" });
        return finalAnswer.querySelectorAll(".ui-chart").length === 3;
      },
    );
    report.chartsCountAfterComplete = finalAnswer.querySelectorAll(".ui-chart").length;

    await waitFor(
      "block 2 reflects live-mutated state after completion",
      () =>
        finalAnswer.textContent?.includes("总容量: 12 GB") &&
        finalAnswer.textContent?.includes("方案: pro") &&
        finalAnswer.textContent?.includes("中文备注"),
    );
    report.stateSurvivedTurnCompletion = true;
    report.steps.push("verified-block2-linked-state");

    // 7. Scroll block 1 back into view (verifying IntersectionObserver remount preserves state)
    // and verify Source/Preview toggle works cleanly.
    const block1AfterScroll = finalAnswer.querySelectorAll(".markdown-code-block")[0];
    block1AfterScroll?.scrollIntoView({ block: "center" });
    await waitFor(
      "block 1 remounted in view with preserved state",
      () =>
        document.querySelector(".iui-card.iui-tone-info") &&
        document.body.textContent?.includes("当前实例: 6"),
    );

    // 完成回合的快照可能替换 DOM 节点；每次查询当前容器，不能操作已经脱离文档的旧按钮。
    await waitFor("source pre shown", () => {
      const block = finalAnswer.querySelectorAll(".markdown-code-block")[0];
      const source = block?.querySelector("pre code");
      if (source) return source;
      block?.querySelector('.markdown-code-header button[aria-pressed="false"]')?.click();
      return null;
    });
    await waitFor("preview restored", () => {
      const block = finalAnswer.querySelectorAll(".markdown-code-block")[0];
      block?.scrollIntoView({ block: "center" });
      if (block?.querySelector(".iui-card.iui-tone-info") && block.textContent.includes("当前实例: 6")) return true;
      block?.querySelector('.markdown-code-header button[aria-pressed="true"]')?.click();
      return false;
    });
    report.sourceToggleWorked = true;
    report.steps.push("verified-source-toggle");

    report.ok = true;
  } catch (err) {
    report.error = String(err && err.stack ? err.stack : err);
    report.debugText = (document.body?.innerText || "").slice(0, 800);
  } finally {
    await fetch("/smoke/report", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(report),
    }).catch(() => {});
  }
})();
