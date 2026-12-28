import assert from "node:assert/strict";
import test from "node:test";
import { mkdir } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { createTestViteServer } from "./vite-fixture.mjs";
import { readDesktopPreload } from "./desktop-preload-fixture.mjs";
import { assertThinScrollbars } from "./scrollbar-assertions.mjs";

const chrome = process.env.CHROME_BIN;
const options = { skip: !chrome, timeout: 90000 };
const artifacts = fileURLToPath(
  new URL("../../build/artifacts/web-p3-domains/", import.meta.url),
);
async function fixture(t, domain, desktop = false, params = {}, launchOptions = {}) {
  const server = await createTestViteServer(t, {
    root: fileURLToPath(new URL("..", import.meta.url)),
    configFile: false,
    appType: "custom",
    logLevel: "error",
    esbuild: { jsx: "automatic" },
    plugins: [
      {
        name: "domain-presentation-fixture",
        // 保留正式录音生命周期，只替换原生导航 transport。
        // 普通浏览器没有宿主的 OnWillNavigate 拦截器。
        transform(code, id) {
          if (id.endsWith("/src/desktop-meetings.ts"))
            return code.replace(
              "location.assign(",
              "window.domainFixture.recording(",
            );
        },
        configureServer(server) {
          server.middlewares.use((req, res, next) => {
            const url = new URL(req.url || "/", "http://127.0.0.1");
            if (url.pathname.includes("/audio/")) {
              const wav = Buffer.alloc(44 + 16000 * 2 * 60);
              wav.write("RIFF", 0);
              wav.writeUInt32LE(wav.length - 8, 4);
              wav.write("WAVEfmt ", 8);
              wav.writeUInt32LE(16, 16);
              wav.writeUInt16LE(1, 20);
              wav.writeUInt16LE(1, 22);
              wav.writeUInt32LE(16000, 24);
              wav.writeUInt32LE(32000, 28);
              wav.writeUInt16LE(2, 32);
              wav.writeUInt16LE(16, 34);
              wav.write("data", 36);
              wav.writeUInt32LE(wav.length - 44, 40);
              res.setHeader("Content-Type", "audio/wav");
              res.end(wav);
              return;
            }
            if (url.pathname !== "/domain-fixture") return next();
            res.setHeader("Content-Type", "text/html");
            res.end(
              '<!doctype html><html><head><meta name="viewport" content="width=device-width,initial-scale=1"></head><body><div id="root"></div><script type="module" src="/test/domain-presentation-fixture.tsx"></script></body></html>',
            );
          });
        },
      },
    ],
    optimizeDeps: {
      include: [
        "react",
        "react-dom",
        "react-dom/client",
        "react/jsx-runtime",
        "@lezer/javascript",
      ],
    },
    server: {
      host: "127.0.0.1",
      port: 0,
      watch: null,
      hmr: false,
      fs: { allow: [fileURLToPath(new URL("../..", import.meta.url))] },
    },
  });
  await server.listen();
  const browser = await chromium.launch({
    executablePath: chrome,
    headless: true,
    ...launchOptions,
  });
  t.after(() => browser.close());
  const context = await browser.newContext({
    viewport: { width: 1280, height: 920 },
    locale: "en-US",
  });
  const page = await context.newPage();
  page.setDefaultTimeout(10000);
  const errors = [],
    external = [];
  page.on("pageerror", (error) => errors.push(error.message));
  page.on("request", (request) => {
    if (!new URL(request.url()).hostname.match(/^(127\.0\.0\.1|localhost)$/))
      external.push(request.url());
  });
  if (desktop)
    await page.addInitScript({
      content: `
    window.domainNativeEvents = new Map();
    window.mygo = {platform: "linux", on: (name, listener) => {
      window.domainNativeEvents.set(name, listener); return () => {};
    }};
    ${await readDesktopPreload()}
  `,
    });
  const url =
    server.resolvedUrls.local[0] +
    "domain-fixture?" +
    new URLSearchParams({
      domain,
      project: "project-fixture",
      account: "account-fixture",
      meeting: "meeting-0000",
      ...params,
    });
  await page.goto(url);
  await page.waitForFunction(() => !!window.domainFixture);
  if (!desktop)
    await page
      .locator(
        {
          kanban: ".tf-board-card",
          meetings: ".meeting-transcript li",
          settings: ".settings-row",
        }[domain],
      )
      .first()
      .waitFor();
  return { page, errors, external, url };
}
const settle = (page) =>
  page.evaluate(
    () =>
      new Promise((resolve) =>
        requestAnimationFrame(() =>
          requestAnimationFrame(() => requestAnimationFrame(resolve)),
        ),
      ),
  );
async function change(page, mode, patch = {}) {
  await page.evaluate(
    ([mode, patch]) => window.domainFixture.change(mode, patch),
    [mode, patch],
  );
  await settle(page);
}
const counts = (page) =>
  page.evaluate(() => ({
    requests: window.domainFixture.requests.length,
    bridge: window.domainFixture.bridge.length,
    subscriptions: window.domainFixture.subscriptions.length,
    polls: window.domainFixture.polls,
  }));
async function text(page, selector) {
  return page
    .locator(selector)
    .first()
    .evaluate((el) => {
      const s = getComputedStyle(el),
        r = el.getBoundingClientRect();
      return {
        size: parseFloat(s.fontSize),
        line: parseFloat(s.lineHeight),
        family: s.fontFamily,
        weight: s.fontWeight,
        height: r.height,
        paddingInline: s.paddingLeft,
        paddingBlock: parseFloat(s.paddingTop),
        radius: parseFloat(s.borderTopLeftRadius),
      };
    });
}
async function captureInput(page, selector, value = "Draft 中文 日本語 I/l/1") {
  const input = page.locator(selector).first();
  assert.equal(await input.evaluate(node => {
    const probe = document.createElement("span"); probe.style.color = "var(--border-strong)";
    node.parentElement.append(probe); const frame = getComputedStyle(probe).color; probe.remove();
    const style = getComputedStyle(node);
    return style.borderTopColor === frame && style.borderTopWidth === "1px" && style.borderTopStyle === "solid";
  }), true, "独立页面普通输入框沿用模型、权限弹窗的柔和细边框");
  await input.fill(value);
  await input.evaluate((el) => {
    el.focus({ preventScroll: true });
    el.setSelectionRange(3, 9);
    window.domainOriginalInput = el;
  });
  return input;
}
async function preservedInput(input, value = "Draft 中文 日本語 I/l/1") {
  assert.deepEqual(
    await input.evaluate((el) => [
      el === window.domainOriginalInput,
      el.value,
      document.activeElement === el,
      el.selectionStart,
      el.selectionEnd,
    ]),
    [true, value, true, 3, Math.min(9, value.length)],
  );
}
async function captureModalScroll(page, selector) {
  return page.locator(".tf-modal").evaluate((el, selector) => {
    // 禁用原生 scroll anchoring，避免浏览器自动补偿掩盖正式 hook 的回归。
    el.style.overflowAnchor = "none";
    const anchor = el.querySelector(selector);
    el.scrollTop +=
      anchor.getBoundingClientRect().top - el.getBoundingClientRect().top + 8;
    window.domainOriginalModal = el;
    window.domainModalAnchor = anchor;
    window.domainModalAnchorOffset =
      anchor.getBoundingClientRect().top - el.getBoundingClientRect().top;
    return {
      scrollTop: el.scrollTop,
      remaining: el.scrollHeight - el.clientHeight - el.scrollTop,
      contentOffset: window.domainModalAnchorOffset + el.scrollTop,
    };
  }, selector);
}
async function preservedModalScroll(page, before, label) {
  const after = await page.locator(".tf-modal").evaluate((el) => {
    const anchor = window.domainModalAnchor;
    const offset =
      anchor.getBoundingClientRect().top - el.getBoundingClientRect().top;
    return {
      sameModal: el === window.domainOriginalModal,
      sameAnchor: el.contains(anchor),
      delta: offset - window.domainModalAnchorOffset,
      scrollTop: el.scrollTop,
      remaining: el.scrollHeight - el.clientHeight - el.scrollTop,
      contentOffset: offset + el.scrollTop,
    };
  });
  assert.equal(after.sameModal, true, `${label}: dialog is not remounted`);
  assert.equal(
    after.sameAnchor,
    true,
    `${label}: visible content is not replaced`,
  );
  assert.ok(
    Math.abs(after.delta) < 2,
    `${label}: visible modal anchor moved ${after.delta}px`,
  );
  assert.ok(
    after.scrollTop > 0 && after.remaining > 10,
    `${label}: not clamped`,
  );
  assert.ok(
    Math.abs(after.contentOffset - before.contentOffset) > 2,
    `${label}: content actually reflows rather than staying at a fixed scrollTop`,
  );
  return after;
}
async function noPageOverflow(page) {
  assert.ok(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth + 1,
    ),
    "domain chrome does not overflow the page; the board/table may intentionally scroll inside",
  );
}
async function staticMotion(page, selector) {
  const active = await page.locator(selector).evaluateAll((roots) =>
    roots
      .flatMap((root) => [root, ...root.querySelectorAll("*")])
      .flatMap((el) => {
        const style = getComputedStyle(el);
        return style.animationName
          .split(",")
          .some((name) => name.trim() !== "none") ||
          style.transitionDuration
            .split(",")
            .some((duration) => parseFloat(duration) !== 0) ||
          style.scrollBehavior === "smooth"
          ? [el.className || el.tagName]
          : [];
      }),
  );
  assert.deepEqual(
    active,
    [],
    "reduced motion leaves domain controls and progress static",
  );
}
const modes = [
  ["small", 13, 12, 11, 14],
  ["normal", 14, 13, 12, 15],
  ["large", 16, 15, 13, 18],
];

for (const name of ["kanban", "meetings"]) test(
  `统一滚动条：${name} 正式页面的列表、正文和表格共用细条`,
  options,
  async (t) => {
    const { page, errors, external } = await fixture(t, name, false, {}, { ignoreDefaultArgs: ["--hide-scrollbars"] });
    await page.setViewportSize({ width: 900, height: 520 });
    await settle(page);
    const scroller = page.locator(name === "kanban" ? ".tf-column-items" : ".meeting-detail").first();
    const saved = await scroller.evaluate(node => {
      node.scrollTop = 100;
      window.unifiedScroller = node;
      return node.scrollTop;
    });
    assert.ok(saved > 0, `${name} 必须有真实纵向溢出`);
    const before = await counts(page);
    const screenshots = fileURLToPath(new URL("../../build/artifacts/unified-scrollbars/", import.meta.url));
    await mkdir(screenshots, { recursive: true });
    for (const mode of ["light", "dark"]) {
      await page.evaluate(theme => {
        const key = "spool.ui-preferences.v1", value = JSON.stringify({ theme, language: "en" });
        localStorage.setItem(key, value);
        window.dispatchEvent(new StorageEvent("storage", { key, newValue: value }));
      }, mode);
      await settle(page);
      assert.equal(await page.evaluate(() => document.documentElement.dataset.theme), mode);
      for (const style of ["spool", "paper", "mist", "forest", "graphite"]) {
        await change(page, "normal", { palette: { theme_style: style } });
        await assertThinScrollbars(page, mode);
        assert.equal(await scroller.evaluate(node => node === window.unifiedScroller && node.scrollTop > 0), true, "配色不重建或复位滚动区域");
      }
      await scroller.hover();
      await page.screenshot({ path: screenshots + `${name}-${mode}.png` });
    }
    assert.deepEqual(await counts(page), before, "主题变化不产生业务请求或写入");
    if (name === "kanban") {
      await page.getByRole("tab", { name: "Table", exact: true }).click();
      await assertThinScrollbars(page, "dark");
      const table = page.locator(".tf-table-scroll");
      await table.evaluate(node => { node.scrollLeft = 150; });
      assert.ok(await table.evaluate(node => node.scrollLeft > 0), "表格横向滚动仍可用");
      await page.screenshot({ path: screenshots + "kanban-table-dark.png" });
    }
    await page.emulateMedia({ forcedColors: "active" });
    assert.equal(await page.locator(name === "kanban" ? ".tf-table-scroll" : ".meeting-detail").evaluate(node => getComputedStyle(node).scrollbarColor), "auto");
    assert.deepEqual(errors, []);
    assert.deepEqual(external, []);
  },
);

// 每组矩阵均使用正式独立页面，不另造一套控件预览。
test(
  "P3 domains: complete Kanban chrome, cards, table, detail, modal and drag retain state across modes",
  options,
  async (t) => {
    const { page, errors, external } = await fixture(t, "kanban");
    const card = page.locator(".tf-board-card").first();
    await card.evaluate((el) => {
      window.domainOriginalCard = el;
    });
    await page.locator(".tf-card-open").first().click();
    const input = await captureInput(page, ".tf-item-detail input");
    const before = await counts(page);
    for (const width of [320, 1280]) {
      await page.setViewportSize({ width, height: 920 });
      await settle(page);
      for (const [mode, ui, label, meta, body] of modes)
        for (const density of ["normal", "compact"]) {
          await change(page, mode, {
            layout: { density, corner_style: "rounded" },
            reading: { reading_font: "serif", reading_spacing: "relaxed" },
          });
          const title = await text(page, ".tf-card-open strong");
          assert.equal(title.size, ui);
          assert.equal(title.line, ui * 1.5);
          assert.equal(title.weight, "500");
          assert.equal((await text(page, ".tf-card-meta")).size, meta);
          const cardGeometry = await text(page, ".tf-card-open");
          assert.equal(
            cardGeometry.paddingBlock,
            density === "compact" ? 9.75 : 13,
          );
          assert.equal(cardGeometry.paddingInline, "13px");
          assert.equal((await text(page, ".tf-board-card")).radius, 10.5);
          assert.equal((await text(page, ".tf-item-detail label")).size, label);
          assert.equal(
            (await text(page, ".tf-item-detail input")).size,
            width === 320 ? Math.max(16, body) : body,
          );
          assert.ok(!/(?:^|,)\s*(?:ui-serif|serif)(?:,|$)/.test(title.family));
          await preservedInput(input);
          await noPageOverflow(page);
          assert.equal(
            await card.evaluate(
              (el) => el === window.domainOriginalCard && el.draggable,
            ),
            true,
          );
        }
    }
    assert.deepEqual(
      await counts(page),
      before,
      "appearance updates do not re-read boards/chats or write planning data",
    );
    const drag = await card.evaluate((el) => {
      const data = new DataTransfer();
      el.dispatchEvent(
        new DragEvent("dragstart", { bubbles: true, dataTransfer: data }),
      );
      return data.getData("application/spool-item");
    });
    assert.equal(drag, "thread-0");
    await page.getByRole("tab", { name: "Table", exact: true }).click();
    await page.locator(".tf-table-scroll tr").first().waitFor();
    assert.equal((await text(page, ".tf-table-scroll td")).size, 16);
    assert.ok(
      await page
        .locator(".tf-table-scroll")
        .evaluate((el) => el.scrollWidth > 650),
    );
    await page.locator(".tf-item-detail button[aria-label='Close']").click();
    await page
      .getByRole("button", { name: "New collection", exact: true })
      .click();
    const modal = page.getByRole("dialog");
    await modal.waitFor();
    const modalInput = await captureInput(page, ".tf-modal input");
    const modalCounts = await counts(page);
    await change(page, "small", {
      layout: { density: "compact" },
      accessibility: { motion: "reduce" },
    });
    await staticMotion(page, ".tf-board, .tf-modal");
    await page.emulateMedia({ reducedMotion: "reduce" });
    await change(page, "small", { accessibility: { motion: "system" } });
    await staticMotion(page, ".tf-board, .tf-modal");
    await preservedInput(modalInput);
    assert.equal(await modal.count(), 1);
    assert.deepEqual(await counts(page), modalCounts);
    await mkdir(artifacts, { recursive: true });
    await page.screenshot({ path: artifacts + "kanban-modal.png" });
    assert.deepEqual(errors, []);
    assert.deepEqual(external, []);
  },
);

test(
  "P3 domains: Kanban logical column anchor and open actions survive typography; real scrolling/resize dismiss",
  options,
  async (t) => {
    const { page, errors } = await fixture(t, "kanban");
    const scroller = page.locator(".tf-column-items").first();
    await scroller.evaluate((el) => {
      const anchor = el.querySelectorAll(".tf-board-card")[9];
      el.scrollTop +=
        anchor.getBoundingClientRect().top - el.getBoundingClientRect().top;
      window.domainAnchor = anchor;
      window.domainAnchorOffset =
        anchor.getBoundingClientRect().top - el.getBoundingClientRect().top;
    });
    await change(page, "large", { layout: { density: "compact" } });
    const offset = await scroller.evaluate(
      (el) =>
        window.domainAnchor.getBoundingClientRect().top -
        el.getBoundingClientRect().top -
        window.domainAnchorOffset,
    );
    assert.ok(Math.abs(offset) < 2, `logical anchor moved ${offset}px`);
    await page
      .locator(".tf-board-content-header button[aria-label='More']")
      .click();
    const menu = page.locator("#tf-board-actions-menu");
    await menu.waitFor();
    await menu.evaluate((el) => {
      window.domainOriginalMenu = el;
      window.domainOriginalAction = document.activeElement;
    });
    await change(page, "small", {
      layout: { density: "comfortable", corner_style: "rounded" },
    });
    assert.deepEqual(
      await menu.evaluate((el) => {
        const r = el.getBoundingClientRect();
        return [
          el === window.domainOriginalMenu,
          document.activeElement === window.domainOriginalAction,
          r.left >= 0 &&
            r.top >= 0 &&
            r.right <= innerWidth &&
            r.bottom <= innerHeight,
        ];
      }),
      [true, true, true],
    );
    assert.equal(
      (await text(page, "#tf-board-actions-menu [role='menuitem']")).size,
      13,
    );
    await page.mouse.move(1200, 800);
    await page.mouse.wheel(0, 200);
    // 遮罩自身不会滚动。保留原来由真实 scroll 关闭的规则，
    // 不将每次 wheel 意图变成关闭；此处让域内面板产生真实 DOM 滚动。
    await scroller.evaluate((el) => {
      el.scrollTop += 100;
    });
    await menu.waitFor({ state: "detached" });
    await page
      .locator(".tf-board-content-header button[aria-label='More']")
      .click();
    await menu.waitFor();
    await settle(page);
    await page.evaluate(() => {
      window.domainResizes = [];
      window.addEventListener("resize", () =>
        window.domainResizes.push(innerWidth),
      );
    });
    await page.setViewportSize({ width: 1100, height: 920 });
    await settle(page);
    assert.deepEqual(
      await page.evaluate(() => window.domainResizes),
      [1100],
      "actual viewport resize is delivered",
    );
    await menu.waitFor({ state: "detached" });
    assert.deepEqual(errors, []);
  },
);

const modalChanges = [
  ["large", "normal"],
  ["large", "compact"],
  ["small", "compact"],
  ["small", "comfortable"],
  ["normal", "normal"],
];
test(
  "P3 domains: Kanban collection modal retains real scroll anchors across typography and density",
  options,
  async (t) => {
    const { page, errors, external } = await fixture(t, "kanban");
    await page
      .getByRole("button", { name: "New collection", exact: true })
      .click();
    await page
      .getByRole("dialog", { name: "Collection", exact: true })
      .waitFor();
    const input = await captureInput(page, ".tf-modal textarea");
    // 描述框支持原生纵向拉伸。用真实拖动制造长表单，不替换弹窗或滚动 hook。
    const box = await input.boundingBox();
    await page.mouse.move(box.x + box.width - 3, box.y + box.height - 3);
    await page.mouse.down();
    await page.mouse.move(box.x + box.width - 3, box.y + box.height + 300, {
      steps: 5,
    });
    await page.mouse.up();
    assert.ok((await input.boundingBox()).height > 300, "textarea was resized");
    await input.evaluate((el) => {
      el.focus({ preventScroll: true });
      el.setSelectionRange(3, 9);
    });
    await page.setViewportSize({ width: 1280, height: 320 });
    await settle(page);
    let scroll = await captureModalScroll(page, "label:has(textarea)");
    assert.ok(
      scroll.scrollTop > 0 && scroll.remaining > 10,
      "form really scrolls",
    );
    await assertThinScrollbars(page, "light");
    const before = await counts(page);
    for (const [mode, density] of modalChanges) {
      await change(page, mode, { layout: { density } });
      scroll = await preservedModalScroll(
        page,
        scroll,
        `collection ${mode}/${density}`,
      );
      await preservedInput(input);
    }
    assert.deepEqual(
      await counts(page),
      before,
      "presentation does not save or reload collections",
    );
    assert.deepEqual(errors, []);
    assert.deepEqual(external, []);
  },
);

test(
  "P3 domains: Kanban extraction modal retains real preview scroll anchors across typography and density",
  options,
  async (t) => {
    const { page, errors, external } = await fixture(t, "kanban");
    await page
      .locator(".tf-board-content-header button[aria-label='More']")
      .click();
    await page
      .getByRole("menuitem", { name: "Extract as threads", exact: true })
      .click();
    await page
      .getByRole("dialog", { name: "Extract as threads", exact: true })
      .waitFor();
    const checklist = await page.evaluate(() => window.domainFixture.checklist);
    const input = await captureInput(page, ".tf-modal textarea", checklist);
    const preview = page.locator(".tf-modal li");
    assert.equal(await preview.count(), 24);
    assert.equal(
      await preview.nth(8).textContent(),
      await preview.nth(9).textContent(),
    );
    const before = await counts(page);
    for (const width of [320, 1280]) {
      await page.setViewportSize({ width, height: 520 });
      await change(page, "normal", { layout: { density: "normal" } });
      let scroll = await captureModalScroll(page, "li:nth-child(10)");
      assert.ok(
        scroll.scrollTop > 100 && scroll.remaining > 100,
        "preview really scrolls",
      );
      await assertThinScrollbars(page, "light");
      for (const [mode, density] of modalChanges) {
        await change(page, mode, { layout: { density } });
        scroll = await preservedModalScroll(
          page,
          scroll,
          `extraction ${width}px ${mode}/${density}`,
        );
        await preservedInput(input, checklist);
      }
    }
    const ids = await preview.evaluateAll((rows) =>
      rows.map((row) => row.dataset.anchorId),
    );
    assert.ok(ids.every(Boolean), "every preview has an anchor");
    assert.equal(
      new Set(ids).size,
      ids.length,
      "duplicate titles have distinct anchors",
    );
    assert.deepEqual(
      await counts(page),
      before,
      "presentation does not extract, save or reload threads",
    );
    assert.deepEqual(errors, []);
    assert.deepEqual(external, []);
  },
);

test(
  "屏蔽正文宽度：会议加载旧偏好后保持原段落宽度、换行与存储",
  options,
  async (t) => {
    const { page, errors, external, url } = await fixture(
      t,
      "meetings",
      false,
      { "saved-reading-width": "narrow" },
    );
    let original;
    for (const width of ["narrow", "normal", "wide"]) {
      const target = new URL(url);
      target.searchParams.set("saved-reading-width", width);
      await page.goto(target.href);
      await page.locator(".meeting-transcript p").first().waitFor();
      await settle(page);
      const geometry = await page
        .locator(".meeting-transcript p")
        .evaluateAll((nodes) =>
          nodes
            .slice(0, 8)
            .map((node) => ({
              width: node.getBoundingClientRect().width,
              height: node.getBoundingClientRect().height,
            })),
        );
      if (original) assert.deepEqual(geometry, original);
      else original = geometry;
      assert.equal(
        await page.evaluate(
          () =>
            JSON.parse(localStorage.getItem("spool.appearance.v1.reading"))
              .reading.reading_width,
        ),
        width,
      );
    }
    assert.deepEqual(errors, []);
    assert.deepEqual(external, []);
  },
);

test(
  "P3 domains: meeting archive, transcript/dialogue, notes, tasks, player and edit modal use isolated roles",
  options,
  async (t) => {
    const { page, errors, external } = await fixture(t, "meetings");
    const input = await captureInput(page, ".meeting-filters input", "Mixed");
    const before = await counts(page);
    await page.locator(".meeting-player audio").evaluate((el) => {
      window.domainAudio = el;
    });
    for (const width of [320, 1280]) {
      await page.setViewportSize({ width, height: 920 });
      await settle(page);
      for (const [mode, ui, label, meta, body] of modes)
        for (const density of ["normal", "compact"]) {
          await change(page, mode, {
            layout: { density },
            reading: { reading_font: "serif", reading_spacing: "relaxed" },
          });
          assert.equal((await text(page, ".meeting-tabs button")).size, ui);
          assert.equal(
            (await text(page, ".meeting-transcript strong")).size,
            label,
          );
          assert.equal((await text(page, ".meeting-timestamp")).size, meta);
          const segmentGeometry = await text(page, ".meeting-transcript li");
          assert.equal(
            segmentGeometry.paddingBlock,
            density === "compact" ? 7.5 : 10,
          );
          assert.equal(segmentGeometry.paddingInline, "10px");
          const prose = await text(page, ".meeting-transcript p");
          assert.equal(prose.size, body);
          assert.ok(Math.abs(prose.line - body * 1.9) < 0.01);
          assert.ok(/(?:^|,)\s*(?:ui-serif|serif)(?:,|$)/.test(prose.family));
          assert.ok(
            !/(?:^|,)\s*(?:ui-serif|serif)(?:,|$)/.test(
              (await text(page, ".meeting-filters input")).family,
            ),
          );
          await preservedInput(input, "Mixed");
          await noPageOverflow(page);
        }
    }
    assert.equal(
      await page.locator("audio").evaluate((el) => el === window.domainAudio),
      true,
    );
    assert.deepEqual(await counts(page), before);
    await page.locator(".meeting-play").click();
    await page.waitForFunction(
      () =>
        document.querySelector("audio").readyState >= 1 &&
        !document.querySelector("audio").paused,
    );
    const playback = await page
      .locator("audio")
      .evaluate((el) => [el.src, el.currentTime]);
    await change(page, "normal", { accessibility: { motion: "reduce" } });
    assert.equal(
      await page
        .locator("audio")
        .evaluate((el) => el === window.domainAudio && !el.paused),
      true,
    );
    assert.equal(
      await page.locator("audio").evaluate((el) => el.src),
      playback[0],
    );
    assert.ok(
      (await page.locator("audio").evaluate((el) => el.currentTime)) >=
        playback[1],
    );
    await page.locator(".meeting-play").click();
    const pane = page.locator(".meeting-detail");
    await pane.evaluate((el) => {
      const anchor = el.querySelectorAll(".meeting-transcript li p")[8];
      el.scrollTop +=
        anchor.getBoundingClientRect().top - el.getBoundingClientRect().top;
      window.domainAnchor = anchor;
      window.domainAnchorOffset =
        anchor.getBoundingClientRect().top - el.getBoundingClientRect().top;
    });
    await change(page, "small", { layout: { density: "comfortable" } });
    assert.ok(
      Math.abs(
        await pane.evaluate(
          (el) =>
            window.domainAnchor.getBoundingClientRect().top -
            el.getBoundingClientRect().top -
            window.domainAnchorOffset,
        ),
      ) < 2,
    );
    await page
      .getByRole("button", { name: "Dialogue draft", exact: true })
      .click();
    await page
      .locator(".meeting-dialogue .meeting-transcript li")
      .first()
      .waitFor();
    assert.equal(
      (await text(page, ".meeting-dialogue .meeting-transcript p")).size,
      14,
    );
    await page
      .getByRole("button", { name: "Edit dialogue speaker names", exact: true })
      .click();
    const speakerDraft = await captureInput(
      page,
      ".meeting-dialogue-names textarea",
    );
    const dialogueCounts = await counts(page);
    await change(page, "normal", { layout: { density: "compact" } });
    await preservedInput(speakerDraft);
    assert.deepEqual(await counts(page), dialogueCounts);
    await page
      .locator(".meeting-editor")
      .getByRole("button", { name: "Cancel", exact: true })
      .click();
    await change(page, "small");
    await page.getByRole("button", { name: "Notes", exact: true }).click();
    assert.equal((await text(page, ".meeting-generated-notes")).size, 14);
    await page
      .getByRole("button", { name: "Suggested tasks", exact: true })
      .click();
    await page
      .getByRole("button", { name: "Review Kanban draft", exact: true })
      .click();
    const draft = await captureInput(page, ".meeting-editor input");
    const saved = await counts(page);
    await change(page, "large", {
      layout: { density: "compact", corner_style: "rounded" },
      accessibility: {
        motion: "reduce",
        contrast: "more",
        transparency: "reduce",
      },
    });
    await staticMotion(page, ".meeting-room, .meeting-editor");
    await page.emulateMedia({ reducedMotion: "reduce" });
    await change(page, "large", { accessibility: { motion: "system" } });
    await staticMotion(page, ".meeting-room, .meeting-editor");
    await preservedInput(draft);
    assert.equal(
      await page.locator(".meeting-editor").evaluate((el) => el.open),
      true,
    );
    assert.deepEqual(await counts(page), saved);
    await mkdir(artifacts, { recursive: true });
    await page.screenshot({ path: artifacts + "meeting-draft.png" });
    assert.deepEqual(errors, []);
    assert.deepEqual(external, []);
  },
);

test(
  "P3 domains: all settings pages, draft/autosave focus, list anchor and selected portal remain live",
  options,
  async (t) => {
    const { page, errors, external } = await fixture(t, "settings");
    const input = await captureInput(page, 'input[aria-label="Server name"]');
    const before = await counts(page);
    for (const width of [320, 1280]) {
      await page.setViewportSize({ width, height: 920 });
      await settle(page);
      for (const [mode, ui, label, meta, body] of modes)
        for (const density of ["normal", "compact"]) {
          await change(page, mode, {
            layout: { density },
            reading: { reading_font: "serif", reading_spacing: "relaxed" },
          });
          assert.equal(
            (await text(page, ".settings-nav-group button")).size,
            ui,
          );
          assert.equal(
            (await text(page, ".settings-row-label > span")).size,
            label,
          );
          assert.equal((await text(page, ".settings-row-label p")).size, label);
          const rowGeometry = await text(page, ".settings-row");
          assert.equal(
            rowGeometry.paddingBlock,
            (width === 320 ? 15 : 17) * (density === "compact" ? 0.75 : 1),
          );
          assert.ok(rowGeometry.height >= 66);
          assert.equal(
            (await text(page, "input[aria-label='Server name']")).size,
            width === 320 ? Math.max(16, body) : body,
          );
          assert.ok(
            !/(?:^|,)\s*(?:ui-serif|serif)(?:,|$)/.test(
              (await text(page, ".settings-row-label > span")).family,
            ),
          );
          await preservedInput(input);
          await noPageOverflow(page);
        }
    }
    assert.deepEqual(
      await counts(page),
      before,
      "typography does not commit drafts, autosave or reread the settings snapshot",
    );
    for (const section of [
      "Server trust",
      "People",
      "Projects",
      "Library",
      "Agents",
      "Online",
      "Network",
      "Appearance",
      "About",
    ]) {
      await page
        .locator(`.settings-nav-group [data-section='${section}']`)
        .click();
      assert.equal(
        await page
          .locator(`.settings-content [data-page='${section}']`)
          .isVisible(),
        true,
      );
      await noPageOverflow(page);
    }
    await page.locator("[data-section='People']").click();
    const pane = page.locator(".settings-main");
    await pane.evaluate((el) => {
      const anchor = el.querySelectorAll(
        "[data-page='People'] .settings-items > li",
      )[8];
      el.scrollTop +=
        anchor.getBoundingClientRect().top - el.getBoundingClientRect().top;
      window.domainAnchor = anchor;
      window.domainAnchorOffset =
        anchor.getBoundingClientRect().top - el.getBoundingClientRect().top;
    });
    await change(page, "small", { layout: { density: "comfortable" } });
    assert.ok(
      Math.abs(
        await pane.evaluate(
          (el) =>
            window.domainAnchor.getBoundingClientRect().top -
            el.getBoundingClientRect().top -
            window.domainAnchorOffset,
        ),
      ) < 2,
    );
    await page.locator("[data-section='Appearance']").click();
    await page.getByRole("button", { name: "Language", exact: true }).click();
    const menu = page.locator(".settings-select-menu");
    await menu.waitFor();
    await menu.evaluate((el) => {
      window.domainOriginalMenu = el;
      window.domainOriginalAction = document.activeElement;
    });
    const original = await counts(page);
    await change(page, "large", {
      layout: { density: "compact", corner_style: "rounded" },
      accessibility: {
        motion: "reduce",
        contrast: "more",
        transparency: "reduce",
      },
    });
    assert.deepEqual(
      await menu.evaluate((el) => [
        el === window.domainOriginalMenu,
        document.activeElement === window.domainOriginalAction,
        el.querySelector('[aria-selected="true"]')?.textContent,
      ]),
      [true, true, "English"],
    );
    assert.equal(
      (await text(page, ".settings-select-menu [role='option']")).size,
      16,
    );
    await staticMotion(page, ".desktop-settings-shell, .settings-select-menu");
    await page.emulateMedia({ reducedMotion: "reduce" });
    await change(page, "large", { accessibility: { motion: "system" } });
    await staticMotion(page, ".desktop-settings-shell, .settings-select-menu");
    assert.deepEqual(await counts(page), original);
    await mkdir(artifacts, { recursive: true });
    await page.screenshot({ path: artifacts + "settings-menu.png" });
    assert.deepEqual(errors, []);
    assert.deepEqual(external, []);
  },
);

test(
  "P3 domains: settings detail and open description generator preserve system-font forms, draft and selected model",
  options,
  async (t) => {
    const { page, errors } = await fixture(t, "settings");
    await page.locator("[data-section='Projects']").click();
    await page.locator("[data-entity-id='project-fixture']").click();
    await page
      .getByRole("button", { name: "Summarize descriptions", exact: true })
      .click();
    const dialog = page.locator(".settings-description-dialog");
    await dialog.waitFor();
    const input = await captureInput(
      page,
      ".settings-description-prompt textarea",
    );
    const original = await counts(page);
    await dialog.evaluate((el) => {
      window.domainDescription = el;
    });
    for (const width of [320, 1280]) {
      await page.setViewportSize({ width, height: 920 });
      await settle(page);
      for (const [mode, ui, label, meta, body] of modes) {
        await change(page, mode, {
          reading: { reading_font: "serif", reading_spacing: "relaxed" },
          layout: { density: "compact", corner_style: "rounded" },
          accessibility: { motion: "reduce" },
        });
        await preservedInput(input);
        assert.equal(
          await dialog.evaluate(
            (el) => el === window.domainDescription && el.open,
          ),
          true,
        );
        const prose = await text(page, ".settings-description-prompt textarea");
        assert.equal(prose.size, width === 320 ? Math.max(16, body) : body);
        assert.ok(!/(?:^|,)\s*(?:ui-serif|serif)(?:,|$)/.test(prose.family));
        assert.equal(
          await dialog
            .getByRole("button", { name: "Model", exact: true })
            .textContent(),
          "Synthetic model",
        );
        assert.ok(
          await dialog.evaluate((el) => {
            const r = el.getBoundingClientRect();
            return r.width <= innerWidth && r.height <= innerHeight;
          }),
        );
      }
    }
    assert.deepEqual(
      await counts(page),
      original,
      "presentation does not generate, save descriptions, or reset the chosen model",
    );
    assert.deepEqual(errors, []);
  },
);

test(
  "P3 domains: every Desktop entry waits for host initial typography, accepts live snapshots without business replay",
  options,
  async (t) => {
    for (const domain of ["kanban", "meetings", "settings"]) {
      const { page, errors } = await fixture(t, domain, true);
      const surface = {
        kanban: ".tf-board",
        meetings: ".meeting-room",
        settings: ".desktop-settings-shell",
      }[domain];
      await settle(page);
      assert.equal(await page.locator(surface).count(), 0);
      assert.equal((await counts(page)).requests, 0);
      await page.evaluate(() => {
        window.domainNativeEvents.get("spool:appearance-preferences-changed")({
          sequence: 8,
          preferences: {
            reading: { reading_font: "serif", reading_spacing: "relaxed" },
            layout: { density: "compact" },
            accessibility: { motion: "reduce" },
          },
        });
        window.domainNativeEvents.get("spool:typography-changed")({
          text_size: "large",
          sequence: 8,
        });
      });
      await page.locator(surface).waitFor();
      await page
        .locator(
          {
            kanban: ".tf-board-card",
            meetings: ".meeting-capture",
            settings: ".settings-row",
          }[domain],
        )
        .first()
        .waitFor();
      await settle(page);
      assert.equal(
        await page.evaluate(() => document.documentElement.dataset.textSize),
        "large",
      );
      const before = await counts(page);
      await page.locator(surface).evaluate((el) => {
        window.domainOriginalSurface = el;
      });
      await page.evaluate(() => {
        window.domainNativeEvents.get("spool:typography-changed")({
          text_size: "small",
          sequence: 9,
        });
        window.domainNativeEvents.get("spool:typography-changed")({
          text_size: "large",
          sequence: 8,
        });
      });
      await settle(page);
      assert.equal(
        await page.evaluate(() => document.documentElement.dataset.textSize),
        "small",
      );
      assert.equal(
        await page
          .locator(surface)
          .evaluate((el) => el === window.domainOriginalSurface),
        true,
      );
      assert.deepEqual(await counts(page), before);
      if (domain === "meetings") {
        assert.equal(
          await page.locator(".meeting-capture-progress").isVisible(),
          true,
        );
        assert.equal(
          await page.locator(".meeting-capture-clock time").textContent(),
          "00:12",
        );
        assert.equal(
          await page.locator(".meeting-capture").getAttribute("aria-label"),
          "Recording",
        );
      }
      assert.deepEqual(errors, []);
      await page.close();
    }
  },
);
