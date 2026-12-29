import test from "node:test";
import assert from "node:assert/strict";
import { fileURLToPath } from "node:url";
import { mkdir } from "node:fs/promises";
import { chromium } from "playwright";
import { createTestViteServer } from "./vite-fixture.mjs";
import { readDesktopPreload } from "./desktop-preload-fixture.mjs";
import { defaultAppearance } from "../.test-build/appearance-preferences.js";
import { assertThinScrollbars } from "./scrollbar-assertions.mjs";

const chrome = process.env.CHROME_BIN;
const frames = (page) =>
  page.evaluate(
    () =>
      new Promise((resolve) =>
        requestAnimationFrame(() =>
          requestAnimationFrame(() => requestAnimationFrame(resolve)),
        ),
      ),
  );
// Only the read-only module server is shared; every test owns its browser state.
const server = chrome ? await createTestViteServer(test, {
  configFile: fileURLToPath(
    new URL("../typography-preview.config.mjs", import.meta.url),
  ),
  plugins: [
    {
      name: "saved-reading-width-fixture",
      transform(code, id) {
        if (!id.endsWith("/src/dev/typography-bootstrap.ts")) return;
        // 在隔离存储建立后、生产组件挂载前放入合成旧偏好。
        return code.replace(
          'if (location.pathname === "/dev/personalization")',
          `
        const oldWidth = new URLSearchParams(location.search).get("saved-reading-width");
        if (oldWidth) localStorage.setItem("spool.appearance.v1.reading", JSON.stringify({version: 1, reading: {reading_width: oldWidth}}));
        if (location.pathname === "/dev/personalization")`,
        );
      },
    },
  ],
  server: { port: 0, strictPort: false },
}) : null;
if (server) await server.listen();

async function start(t, query = "", launchOptions = {}) {
  const browser = await chromium.launch({
    executablePath: chrome,
    headless: true,
    ...launchOptions,
  });
  t.after(() => browser.close());
  const page = await browser.newPage({
    locale: "en-US",
    viewport: { width: 1280, height: 1000 },
  });
  const errors = [],
    requests = [];
  page.on("pageerror", (error) => errors.push(error.message));
  page.on("request", (request) => {
    if (new URL(request.url()).pathname.startsWith("/api/"))
      requests.push(request.url());
  });
  await page.goto(
    server.resolvedUrls.local[0] + "dev/document-presentation" + query,
  );
  await page.waitForFunction(
    () =>
      window.spoolDocumentPresentation &&
      document.querySelector(".wiki-article p"),
  );
  return { page, errors, requests };
}
async function update(page, mode, group, patch) {
  await page.evaluate(
    async ({ mode, group, patch }) => {
      const fixture = window.spoolDocumentPresentation;
      if (mode) fixture.typography.update(mode);
      if (group) await fixture.appearance.update(group, patch);
    },
    { mode, group, patch },
  );
  await frames(page);
}
async function surface(page, name) {
  await page.evaluate(
    (name) => window.spoolDocumentPresentation.setSurface(name),
    name,
  );
  await frames(page);
}
async function selectShadowSource(page) {
  await page.evaluate(() => {
    const host = document.querySelector("diffs-container"),
      code = host.shadowRoot.querySelector("[data-code]");
    const walker = document.createTreeWalker(
      code.querySelector("[data-content]") ?? code,
      NodeFilter.SHOW_TEXT,
    );
    let text;
    while ((text = walker.nextNode())) {
      if (
        text.textContent.trim().length >= 2 &&
        text.parentElement.closest("[data-line]")
      )
        break;
    }
    if (!text) throw new Error("缺少可选源码文本");
    const anchorOffset = Math.min(8, text.textContent.length);
    getSelection().setBaseAndExtent(text, anchorOffset, text, 1);
    if (!getSelection().toString()) throw new Error("源码选区不能为空");
    window.beforeShadowSelection = {
      host,
      code,
      text,
      anchorOffset,
      selection: getSelection().toString(),
    };
  });
}
async function retainedShadowSource(page) {
  const result = await page.evaluate(() => {
    const b = window.beforeShadowSelection,
      selection = getSelection();
    return {
      same:
        b.host === document.querySelector("diffs-container") &&
        b.code === b.host.shadowRoot.querySelector("[data-code]") &&
        b.text.isConnected,
      hostSame: b.host === document.querySelector("diffs-container"),
      codeSame: b.code === b.host.shadowRoot.querySelector("[data-code]"),
      textConnected: b.text.isConnected,
      text: selection.toString(),
      expected: b.selection,
      anchor:
        selection.anchorNode === b.text &&
        selection.anchorOffset === b.anchorOffset,
      focus: selection.focusNode === b.text && selection.focusOffset === 1,
    };
  });
  assert.equal(result.same, true, JSON.stringify(result));
  assert.equal(result.text, result.expected);
  assert.equal(result.anchor, true);
  assert.equal(result.focus, true);
}

const metrics = (page) =>
  page.evaluate(() => {
    const root = document.querySelector(
      ".wiki-article > .markdown, .file-preview-scroll > .markdown",
    );
    const style = (selector) => {
      const element = root.querySelector(selector),
        s = getComputedStyle(element);
      return {
        tag: element.tagName,
        size: parseFloat(s.fontSize),
        line: parseFloat(s.lineHeight),
        weight: s.fontWeight,
        fontStyle: s.fontStyle,
        family: s.fontFamily,
        width: element.getBoundingClientRect().width,
        color: s.color,
      };
    };
    return {
      root: getComputedStyle(document.documentElement).fontSize,
      available:
        root.clientWidth -
        parseFloat(getComputedStyle(root).paddingLeft) -
        parseFloat(getComputedStyle(root).paddingRight),
      paragraph: style("p"),
      list: style("li li"),
      quote: style("blockquote p"),
      headings: Array.from({ length: 6 }, (_, i) => style(`h${i + 1}`)),
      code: style("pre code"),
      inline: style("p > code"),
      boldInline: style("p > strong > code"),
      strong: style("p > strong"),
      italicInline: style("p > em > code"),
      table: style("table"),
      overflow: document.documentElement.scrollWidth > innerWidth + 1,
    };
  });

test(
  "统一滚动条：文件源码与 Wiki 差异 Shadow DOM 保持细条、实际滚动和文本选区",
  { skip: !chrome, timeout: 90000 },
  async (t) => {
    const { page, errors, requests } = await start(t, "", {
      ignoreDefaultArgs: ["--hide-scrollbars"],
    });
    await page.setViewportSize({ width: 640, height: 420 });
    const screenshots = fileURLToPath(
      new URL("../../build/artifacts/unified-scrollbars/", import.meta.url),
    );
    await mkdir(screenshots, { recursive: true });
    for (const name of ["source", "wiki"]) {
      await surface(page, name);
      if (name === "wiki") {
        await page.getByRole("button", { name: "History", exact: true }).click();
        await page.getByRole("button", { name: "Compare", exact: true }).click();
      }
      await page.waitForFunction(() => {
        const host = document.querySelector("diffs-container");
        return host && !host.closest("[hidden]") &&
          host.shadowRoot?.querySelector("[data-code]")?.textContent.trim();
      });
      await frames(page);
      await selectShadowSource(page);
      for (const mode of ["light", "dark"]) {
        await page.evaluate(theme => {
          window.spoolDocumentPresentation.setUI({ theme, language: "en" });
        }, mode);
        await frames(page);
        const scrollers = await assertThinScrollbars(page, mode);
        if (name === "wiki") {
          assert.ok(scrollers.some(entry => entry.shadow && entry.horizontal), "Wiki 差异必须覆盖真实 Shadow DOM 横向溢出");
        }
        await retainedShadowSource(page);
        const scroller = page.locator(name === "source" ? ".file-preview-scroll" : "diffs-container [data-code]").first();
        await scroller.evaluate(node => { node.scrollLeft = 100; });
        assert.ok(await scroller.evaluate(node => node.scrollLeft > 0), `${name} 横向滚动仍可用`);
        await scroller.hover();
        await page.screenshot({ path: screenshots + `${name}-code-${mode}.png` });
      }
    }
    assert.deepEqual(errors, []);
    assert.deepEqual(requests, []);
  },
);

test(
  "屏蔽正文宽度：Wiki 与文件预览加载三档旧值后均恢复原容器布局且不改存储",
  { skip: !chrome, timeout: 120000 },
  async (t) => {
    const { page, errors, requests } = await start(
      t,
      "?saved-reading-width=narrow",
    );
    const base = new URL(page.url());
    for (const viewport of [320, 1280]) {
      await page.setViewportSize({ width: viewport, height: 1000 });
      for (const name of ["wiki", "markdown"]) {
        let original;
        for (const width of ["narrow", "normal", "wide"]) {
          base.searchParams.set("saved-reading-width", width);
          await page.goto(base.href);
          await page.waitForFunction(() => !!window.spoolDocumentPresentation);
          await surface(page, name);
          if (name === "markdown")
            await page
              .getByRole("button", { name: "Preview", exact: true })
              .click();
          await frames(page);
          const m = await metrics(page);
          assert.ok(
            Math.abs(m.paragraph.width - m.available) < 1,
            `${name}/${viewport}/${width}`,
          );
          const geometry = [
            m.available,
            m.paragraph.width,
            m.list.width,
            m.quote.width,
          ];
          if (original) assert.deepEqual(geometry, original);
          else original = geometry;
          const saved = await page.evaluate(() => ({
            storage: JSON.parse(
              localStorage.getItem("spool.appearance.v1.reading"),
            ).reading.reading_width,
            snapshot:
              window.spoolDocumentPresentation.appearance.getSnapshot()
                .preferences.reading.reading_width,
          }));
          assert.deepEqual(saved, { storage: width, snapshot: width });
          assert.equal(m.overflow, false);
        }
      }
    }
    assert.deepEqual(errors, []);
    assert.deepEqual(requests, []);
  },
);

test(
  "P3 文档：正式 Wiki 和文件 Markdown 共用正文/六级标题，阅读选项不侵入代码或宽内容",
  { skip: !chrome, timeout: 180000 },
  async (t) => {
    const { page, errors, requests } = await start(t);
    for (const name of ["wiki", "markdown"]) {
      await surface(page, name);
      if (name === "markdown")
        await page
          .getByRole("button", { name: "Preview", exact: true })
          .click();
      for (const [widthIndex, width] of [320, 1280].entries()) {
        await page.setViewportSize({ width, height: 1000 });
        for (const [modeIndex, [mode, body, code, heading]] of [
          ["small", 14, 12, [20, 16, 14, 14, 14, 14]],
          ["normal", 15, 13, [22, 18, 15, 15, 15, 15]],
          ["large", 18, 15, [25, 21, 18, 18, 18, 18]],
        ].entries()) {
          // Every size/spacing pair sees both fonts across the two widths.
          for (const [spacingIndex, [spacing, line]] of [
            ["compact", 1.5],
            ["normal", 1.75],
            ["relaxed", 1.9],
          ].entries()) {
            const font = (widthIndex + modeIndex + spacingIndex) % 2 ? "serif" : "system";
            await update(page, mode, "reading", {
              reading_font: font,
              reading_spacing: spacing,
              reading_width: "narrow",
            });
            const m = await metrics(page);
            assert.equal(m.root, "16px");
            for (const role of [m.paragraph, m.list, m.quote]) {
              assert.equal(
                role.size,
                body,
                `${name}/${width}/${mode}/${font}/${spacing}`,
              );
              assert.ok(Math.abs(role.line - body * line) < 0.5);
              assert.equal(
                role.family.includes("ui-serif"),
                font === "serif",
              );
            }
            m.headings.forEach((h, i) => {
              assert.equal(h.tag, `H${i + 1}`);
              assert.equal(h.size, heading[i]);
              assert.equal(h.weight, "600");
              assert.equal(h.family.includes("ui-serif"), false);
            });
            assert.equal(m.code.size, code);
            assert.ok(Math.abs(m.code.line - code * 1.65) < 0.5);
            assert.equal(m.inline.size, code);
            assert.equal(m.inline.weight, "400");
            assert.equal(m.boldInline.size, code);
            assert.equal(m.boldInline.weight, m.strong.weight);
            assert.ok(Number(m.boldInline.weight) > Number(m.inline.weight));
            assert.equal(m.italicInline.size, code);
            assert.equal(m.italicInline.fontStyle, "italic");
            assert.equal(m.table.family.includes("ui-serif"), false);
            assert.equal(m.overflow, false);
            assert.ok(Math.abs(m.paragraph.width - m.available) < 1);
          }
        }
      }
    }
    assert.deepEqual(errors, []);
    assert.deepEqual(requests, []);
  },
);

test(
  "P3 文档：阅读重排保留 Wiki 原段落、选区和锚点，主动导航取消旧恢复且不重读",
  { skip: !chrome, timeout: 90000 },
  async (t) => {
    const { page, errors } = await start(t);
    await page.evaluate(() => {
      const scroller = document.querySelector(".wiki-reading-scroll"),
        p = document.querySelectorAll(".wiki-article p")[10];
      scroller.scrollTop +=
        p.getBoundingClientRect().top -
        scroller.getBoundingClientRect().top +
        8;
      const selection = getSelection();
      selection.setBaseAndExtent(p.firstChild, 2, p.firstChild, 8);
      window.beforeDoc = {
        root: document.querySelector(".wiki-article"),
        p,
        offset:
          p.getBoundingClientRect().top - scroller.getBoundingClientRect().top,
        selection: selection.toString(),
        reads: window.spoolDocumentPresentation.requests.length,
      };
    });
    await update(page, "large", "reading", {
      reading_font: "serif",
      reading_spacing: "relaxed",
      reading_width: "narrow",
    });
    const result = await page.evaluate(() => {
      const b = window.beforeDoc,
        s = document.querySelector(".wiki-reading-scroll");
      return {
        same:
          b.root === document.querySelector(".wiki-article") && b.p.isConnected,
        selection: getSelection().toString() === b.selection,
        delta:
          b.p.getBoundingClientRect().top -
          s.getBoundingClientRect().top -
          b.offset,
        reads: window.spoolDocumentPresentation.requests.length - b.reads,
      };
    });
    assert.equal(result.same, true);
    assert.equal(result.selection, true);
    assert.ok(Math.abs(result.delta) < 2, JSON.stringify(result));
    assert.equal(result.reads, 0);
    await page.evaluate(() => {
      window.spoolDocumentPresentation.typography.update("small");
      const s = document.querySelector(".wiki-reading-scroll");
      s.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true }));
      s.scrollTop = 500;
    });
    await frames(page);
    assert.equal(
      await page.locator(".wiki-reading-scroll").evaluate((s) => s.scrollTop),
      500,
    );
    assert.deepEqual(errors, []);
  },
);

test(
  "P3 文档：文件 Preview 和代码选区原地保留，固定代码色不改变阅读度量或重建源码",
  { skip: !chrome, timeout: 90000 },
  async (t) => {
    const { page, errors, requests } = await start(t);
    await surface(page, "markdown");
    await page.getByRole("button", { name: "Preview", exact: true }).click();
    await page.waitForFunction(() =>
      document.querySelector(".file-preview-scroll .markdown-code-token"),
    );
    await page.evaluate(() => {
      const root = document.querySelector(".file-preview-scroll > .markdown"),
        code = root.querySelector("pre code"),
        pre = code.parentElement;
      getSelection().selectAllChildren(code);
      pre.scrollLeft = 50;
      window.beforeFile = {
        root,
        code,
        text: getSelection().toString(),
        left: pre.scrollLeft,
        snapshot: window.spoolDocumentPresentation.snapshot(),
      };
    });
    const palettes = [];
    for (const theme of ["light", "dark"]) {
      await update(page, null, "code", { code_theme: theme });
      palettes.push(
        await page.evaluate(() => {
          const b = window.beforeFile,
            p = b.code.parentElement,
            s = getComputedStyle(p),
            snap = window.spoolDocumentPresentation.snapshot();
          return {
            same:
              b.root ===
                document.querySelector(".file-preview-scroll > .markdown") &&
              b.code === b.root.querySelector("pre code"),
            selection: getSelection().toString() === b.text,
            left: p.scrollLeft === b.left,
            bg: s.backgroundColor,
            color: getComputedStyle(
              b.code.querySelector(".markdown-code-token"),
            ).color,
            revision: snap.typographyRevision,
            layout: snap.layoutRevision,
          };
        }),
      );
    }
    assert.notEqual(palettes[0].bg, palettes[1].bg);
    assert.notEqual(palettes[0].color, palettes[1].color);
    for (const p of palettes) {
      assert.equal(p.same, true);
      assert.equal(p.selection, true);
      assert.equal(p.left, true);
    }
    assert.equal(palettes[0].revision, palettes[1].revision);
    assert.equal(palettes[0].layout, palettes[1].layout);
    await update(page, null, "code", { code_theme: "theme" });
    for (const input of ["#9D9D9D", "#18A46C", "#FFFFFF"]) {
      await update(page, null, "palette", { theme_style: "custom", custom_colors: { base: "spool", light: { input } } });
      const comment = await page.evaluate(() => {
        const b = window.beforeFile, token = [...b.code.querySelectorAll(".markdown-code-token")].find(token => token.textContent.includes("// syntax"));
        const plain = [...b.root.querySelectorAll("pre code")].find(code => code.textContent.includes("long-unbroken-path"));
        const probe = document.createElement("span"); probe.style.backgroundColor = "var(--input)"; b.root.append(probe);
        const result = { color: getComputedStyle(token).color, background: getComputedStyle(b.code.parentElement).backgroundColor,
          plainBackground: getComputedStyle(plain.parentElement).backgroundColor, expectedBackground: getComputedStyle(probe).backgroundColor,
          same: b.code === document.querySelector(".file-preview-scroll pre code"),
          selection: getSelection().toString() === b.text, left: b.code.parentElement.scrollLeft === b.left };
        probe.remove(); return result;
      });
      assert.equal(comment.color, "rgb(115, 115, 115)");
      assert.equal(comment.background, comment.expectedBackground);
      assert.equal(comment.plainBackground, comment.expectedBackground);
      assert.equal(comment.same, true); assert.equal(comment.selection, true); assert.equal(comment.left, true);
    }
    await update(page, "large", "reading", {
      reading_font: "serif",
      reading_spacing: "relaxed",
      reading_width: "narrow",
    });
    assert.equal(
      await page
        .getByRole("button", { name: "Preview", exact: true })
        .getAttribute("aria-pressed"),
      "true",
    );
    assert.equal(
      await page.evaluate(
        () =>
          window.beforeFile.code ===
            document.querySelector(".file-preview-scroll pre code") &&
          getSelection().toString() === window.beforeFile.text,
      ),
      true,
    );
    assert.deepEqual(errors, []);
    assert.deepEqual(requests, []);
  },
);

test(
  "P3 代码：真实源文件 Shadow DOM 消费字号偏移与完整代码主题，原行/双轴阅读位置保留",
  { skip: !chrome, timeout: 120000 },
  async (t) => {
    const { page, errors } = await start(t);
    await surface(page, "source");
    await page.waitForFunction(() =>
      document
        .querySelector("diffs-container")
        ?.shadowRoot?.querySelector("code")
        ?.textContent.includes("item20"),
    );
    for (const [mode, sizes] of [
      ["small", [11, 12, 13]],
      ["normal", [12, 13, 14]],
      ["large", [13, 15, 16]],
    ])
      for (const [i, choice] of ["smaller", "inherit", "larger"].entries()) {
        await update(page, mode, "code", { code_size: choice });
        const m = await page.evaluate(() => {
          const host = document.querySelector("diffs-container"),
            code = host.shadowRoot.querySelector("code"),
            s = getComputedStyle(code);
          return {
            size: parseFloat(s.fontSize),
            line: parseFloat(s.lineHeight),
            text: code.textContent,
          };
        });
        assert.equal(m.size, sizes[i]);
        assert.ok(Math.abs(m.line - sizes[i] * 1.65) < 0.5);
        assert.ok(m.text.includes("\tconst item20"));
      }
    await page.evaluate(() => {
      const s = document.querySelector(".file-preview-scroll"),
        h = document.querySelector("diffs-container");
      s.scrollTop = 400;
      s.scrollLeft = 80;
      window.beforeSource = {
        h,
        left: s.scrollLeft,
        anchors: [...h.shadowRoot.querySelectorAll("[data-line]")].find(
          (row) =>
            row.getBoundingClientRect().bottom >
            s.getBoundingClientRect().top + 2,
        ),
        snapshot: window.spoolDocumentPresentation.snapshot(),
      };
      window.beforeSource.offset =
        window.beforeSource.anchors.getBoundingClientRect().top -
        s.getBoundingClientRect().top;
    });
    await update(page, "small", "code", { code_size: "smaller" });
    const reading = await page.evaluate(() => {
      const b = window.beforeSource,
        s = document.querySelector(".file-preview-scroll");
      return {
        same: b.h === document.querySelector("diffs-container"),
        left: s.scrollLeft - b.left,
        delta:
          b.anchors.getBoundingClientRect().top -
          s.getBoundingClientRect().top -
          b.offset,
      };
    });
    assert.equal(reading.same, true);
    assert.equal(reading.left, 0);
    assert.ok(Math.abs(reading.delta) < 2, JSON.stringify(reading));
    await page.evaluate(() => {
      const s = document.querySelector(".file-preview-scroll");
      const code = document
        .querySelector("diffs-container")
        .shadowRoot.querySelector("code");
      window.spoolDocumentPresentation.typography.update("large");
      code.addEventListener("pointerdown", (event) => event.stopPropagation(), {
        once: true,
      });
      code.dispatchEvent(
        new PointerEvent("pointerdown", { bubbles: true, composed: true }),
      );
      s.scrollTop = 700;
    });
    await frames(page);
    assert.equal(
      await page.locator(".file-preview-scroll").evaluate((s) => s.scrollTop),
      700,
      "Shadow DOM 子控件停止冒泡后，旧校正也不能覆盖新阅读位置",
    );
    const palette = [];
    for (const theme of ["light", "dark"]) {
      await update(page, null, "code", { code_theme: theme });
      palette.push(
        await page.evaluate(() => {
          const h = document.querySelector("diffs-container"),
            code = h.shadowRoot.querySelector("code"),
            s = getComputedStyle(code);
          return {
            bg: s.backgroundColor,
            color: s.color,
            revision:
              window.spoolDocumentPresentation.snapshot().typographyRevision,
            layout: window.spoolDocumentPresentation.snapshot().layoutRevision,
          };
        }),
      );
    }
    assert.notEqual(palette[0].color, palette[1].color);
    assert.equal(palette[0].revision, palette[1].revision);
    assert.equal(palette[0].layout, palette[1].layout);
    assert.deepEqual(errors, []);
  },
);

test(
  "P3 代码：工具 Diff 和 Wiki 比较的真实 Shadow DOM 跟随代码字号与固定亮暗模式",
  { skip: !chrome, timeout: 120000 },
  async (t) => {
    const { page, errors } = await start(t);
    await surface(page, "tool");
    await page.waitForFunction(() =>
      document
        .querySelector("diffs-container")
        ?.shadowRoot?.querySelector("code"),
    );
    await update(page, "large", "code", {
      code_size: "larger",
      code_theme: "dark",
    });
    const tool = await page.evaluate(() => {
      const h = document.querySelector("diffs-container"),
        code = h.shadowRoot.querySelector("code");
      return {
        size: parseFloat(getComputedStyle(code).fontSize),
        text: code.textContent,
      };
    });
    assert.equal(tool.size, 16);
    assert.ok(tool.text.includes("const value"));
    await surface(page, "wiki");
    await page.getByRole("button", { name: "History", exact: true }).click();
    await page.getByRole("button", { name: "Compare", exact: true }).click();
    await page.waitForFunction(() =>
      document
        .querySelector(".wiki-history-page diffs-container")
        ?.shadowRoot?.querySelector("code"),
    );
    const wiki = await page.evaluate(() => {
      const h = document.querySelector(".wiki-history-page diffs-container"),
        code = h.shadowRoot.querySelector("code");
      return {
        size: parseFloat(getComputedStyle(code).fontSize),
        text: code.textContent,
      };
    });
    assert.equal(wiki.size, 16);
    assert.ok(wiki.text.includes("Before"));
    assert.deepEqual(errors, []);
  },
);

test(
  "P3 文档：Desktop 实际 preload 首次挂载直接消费代码与阅读快照，迟到代码主题不覆盖",
  { skip: !chrome, timeout: 90000 },
  async (t) => {
    const { page, errors } = await start(t);
    await page.addInitScript({
      content: `window.documentNativeDefaults=${JSON.stringify(defaultAppearance)};window.documentNativeEvents=new Map();window.mygo={platform:"linux",on:(name,listener)=>window.documentNativeEvents.set(name,listener)};${await readDesktopPreload()}`,
    });
    await page.reload();
    await frames(page);
    assert.equal(await page.locator(".wiki-article").count(), 0);
    await page.evaluate(() => {
      window.documentNativeEvents.get("spool:appearance-preferences-changed")({
        preferences: {
          ...window.documentNativeDefaults,
          reading: {
            reading_font: "serif",
            reading_spacing: "relaxed",
            reading_width: "narrow",
          },
          code: { code_size: "larger", code_theme: "dark" },
        },
        sequence: 7,
      });
      window.documentNativeEvents.get("spool:typography-changed")({
        text_size: "large",
        sequence: 4,
      });
    });
    await page.waitForFunction(
      () =>
        window.spoolDocumentPresentation &&
        document.querySelector(".wiki-article h6"),
    );
    await frames(page);
    const first = await metrics(page);
    assert.equal(first.paragraph.size, 18);
    assert.equal(first.paragraph.family.includes("ui-serif"), true);
    assert.equal(first.code.size, 16);
    assert.equal(
      await page.evaluate(
        () => document.documentElement.dataset.appearanceCodeTheme,
      ),
      "dark",
    );
    await page.evaluate(() =>
      window.documentNativeEvents.get("spool:appearance-preferences-changed")({
        preferences: window.documentNativeDefaults,
        sequence: 6,
      }),
    );
    await frames(page);
    assert.equal((await metrics(page)).code.size, 16);
    assert.equal(
      await page.evaluate(
        () => document.documentElement.dataset.appearanceCodeTheme,
      ),
      "dark",
    );
    assert.deepEqual(errors, []);
  },
);

test(
  "P3 回归：Pierre File/FileDiff/MultiFileDiff 切换主题和后续重渲染保留反向文本选区",
  { skip: !chrome, timeout: 120000 },
  async (t) => {
    const { page, errors, requests } = await start(t);
    for (const name of ["source", "tool", "wiki"]) {
      await surface(page, name);
      if (name === "wiki") {
        await page
          .getByRole("button", { name: "History", exact: true })
          .click();
        await page
          .getByRole("button", { name: "Compare", exact: true })
          .click();
      }
      await page.waitForFunction(() => {
        const host = document.querySelector("diffs-container");
        return (
          host &&
          !host.closest("[hidden]") &&
          host.shadowRoot?.querySelector("[data-code]")?.textContent.trim()
        );
      });
      await frames(page);
      await selectShadowSource(page);
      for (const code_theme of ["dark", "light", "theme", "dark"]) {
        await update(page, null, "code", { code_theme });
        await retainedShadowSource(page);
      }
      // 同 mode 的 UI seed 不应污染独立代码域或重建 Shadow DOM 文本节点。
      for (const background of ["#000000", "#FFFFFF"])
        await update(page, null, "palette", {
          theme_style: "custom",
          custom_colors: {
            base: "spool",
            light: { background, accent: "#FFFF00" },
          },
        }).then(() => retainedShadowSource(page));
      await update(page, null, "code", { code_theme: "theme" });
      for (const theme of ["light", "dark"]) for (const style of ["mist", "forest"]) {
        await page.evaluate(theme => window.spoolDocumentPresentation.setUI({ theme, language: "en" }), theme);
        await update(page, null, "palette", { theme_style: style });
        await retainedShadowSource(page);
        const colors = await page.evaluate(() => {
          const host = document.querySelector("diffs-container"), pre = host.shadowRoot.querySelector("pre");
          const probe = document.createElement("span"); probe.style.color = "var(--text)"; probe.style.backgroundColor = "var(--input)";
          host.parentElement.append(probe);
          const actual = getComputedStyle(pre), expected = getComputedStyle(probe);
          const result = [actual.backgroundColor, expected.backgroundColor, actual.color, expected.color,
            JSON.stringify({ follow: host.getAttribute("data-code-theme"), bg: actual.getPropertyValue("--diffs-bg"), input: actual.getPropertyValue("--input") })];
          probe.remove(); return result;
        });
        assert.equal(colors[0], colors[1], `${name}/${theme}/${style} 代码背景跟随主题 ${colors[4]}`);
        assert.equal(colors[2], colors[3], `${name}/${theme}/${style} 基础文字跟随主题`);
      }
      await page.evaluate(() => window.spoolDocumentPresentation.setUI({ theme: "light", language: "en" }));
      for (const input of ["#9D9D9D", "#18A46C", "#FFFFFF"]) {
        await update(page, null, "palette", { theme_style: "custom", custom_colors: { base: "spool", light: { input } } });
        await retainedShadowSource(page);
        const colors = await page.evaluate(() => {
          const host = document.querySelector("diffs-container"), pre = host.shadowRoot.querySelector("pre");
          const probe = document.createElement("span"); probe.style.cssText = "background:var(--input);color:var(--diffs-addition-base)"; pre.append(probe);
          const expected = getComputedStyle(probe), tokens = [...pre.querySelectorAll("span[style]")].filter(token => token.style.getPropertyValue("--diffs-token-light"));
          const result = { bg: getComputedStyle(pre).backgroundColor, expectedBg: expected.backgroundColor,
            added: expected.color, tokens: tokens.length, tone: document.documentElement.dataset.appearanceCodeTone };
          probe.remove(); return result;
        });
        assert.equal(colors.bg, colors.expectedBg, `${name}/${input}`);
        assert.equal(colors.tone, "light");
        assert.ok(colors.tokens > 0, `${name}/${input}`);
        if (name !== "source") assert.equal(colors.added, "rgb(24, 164, 108)");
      }
      // setThemeType 也修改 instance.options；下一次 adapter render 不能重建。
      await update(page, "small", "code", { code_size: "larger" });
      await retainedShadowSource(page);
      await update(page, "large", "code", { code_size: "smaller" });
      await retainedShadowSource(page);
    }
    assert.deepEqual(errors, []);
    assert.deepEqual(requests, []);
  },
);

test(
  "P3 回归：纯正文 Wiki 首次 Source 和 fallback 目标行使用独立代码色板",
  { skip: !chrome, timeout: 90000 },
  async (t) => {
    const { page, errors } = await start(t, "?plain-wiki");
    assert.equal(await page.locator("pre, .markdown-code-block").count(), 0);
    await page.waitForFunction(() =>
      getComputedStyle(document.documentElement).getPropertyValue(
        "--code-block-dark-bg",
      ),
    );
    await page.getByRole("button", { name: "Source", exact: true }).click();
    const palettes = [];
    for (const code_theme of ["dark", "light"]) {
      await update(page, null, "code", { code_theme });
      palettes.push(
        await page.locator(".wiki-raw-source").evaluate((source) => {
          const style = getComputedStyle(source);
          return { bg: style.backgroundColor, fg: style.color };
        }),
      );
    }
    assert.notEqual(palettes[0].bg, palettes[1].bg);
    assert.notEqual(palettes[0].fg, palettes[1].fg);
    for (const theme of ["light", "dark"]) {
      await page.evaluate(
        (theme) =>
          window.spoolDocumentPresentation.setUI({ theme, language: "en" }),
        theme,
      );
      await frames(page);
      for (const code_theme of ["light", "dark", "theme"]) {
        await update(page, null, "code", { code_theme });
        const colors = await page.evaluate(async () => {
          const { mountPlainSource } =
            await import("/test/plain-file-source-fixture.tsx");
          const { mount, close } = mountPlainSource();
          try {
            await new Promise(requestAnimationFrame);
            const row = mount.querySelector(".highlighted"),
              style = getComputedStyle(row);
            // color-mix 的最终计算值通过 canvas 归一化，再计算实际对比度。
            const canvas = document.createElement("canvas");
            canvas.width = canvas.height = 1;
            const context = canvas.getContext("2d");
            const rgb = (color) => {
              context.clearRect(0, 0, 1, 1);
              context.fillStyle = color;
              context.fillRect(0, 0, 1, 1);
              return [...context.getImageData(0, 0, 1, 1).data].slice(0, 3);
            };
            const values = {
              bg: rgb(style.backgroundColor),
              fg: rgb(style.color),
              number: rgb(
                getComputedStyle(row.querySelector(".file-line-number")).color,
              ),
            };
            const probe = document.createElement("span");
            probe.style.cssText = "background:var(--selected);color:var(--color-primary)";
            mount.append(probe);
            const expected = getComputedStyle(probe);
            values.expectedSelection = rgb(expected.backgroundColor);
            values.expectedNumber = rgb(expected.color);
            probe.style.color = "var(--muted)";
            values.expectedMuted = rgb(getComputedStyle(probe).color);
            values.muted = rgb(getComputedStyle(mount.querySelector(".file-source-line:not(.highlighted) .file-line-number")).color);
            return values;
          } finally {
            close();
          }
        });
        if (code_theme === "theme") {
          assert.deepEqual(colors.bg, colors.expectedSelection);
          assert.deepEqual(colors.number, colors.expectedNumber);
          assert.deepEqual(colors.muted, colors.expectedMuted);
        }
        const luminance = (rgb) =>
          rgb
            .map((v) => {
              const n = v / 255;
              return n <= 0.04045 ? n / 12.92 : ((n + 0.055) / 1.055) ** 2.4;
            })
            .reduce((sum, n, i) => sum + n * [0.2126, 0.7152, 0.0722][i], 0);
        for (const fg of [colors.fg, colors.number]) {
          const a = luminance(fg),
            b = luminance(colors.bg);
          assert.ok(
            (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05) >= 4.5,
            `${theme}/${code_theme}: ${JSON.stringify(colors)}`,
          );
        }
      }
    }
    assert.deepEqual(errors, []);
  },
);

test(
  "P3 导航：正式侧栏角色、密度与阅读锚点局部更新保留折叠和选择",
  { skip: !chrome, timeout: 90000 },
  async (t) => {
    const { page, errors } = await start(t);
    await surface(page, "sidebar");
    const project = page.locator(
      '[data-anchor-id="project:project-0"] .project-toggle',
    );
    await project.click();
    assert.equal(await project.getAttribute("aria-expanded"), "false");
    for (const width of [320, 1280]) {
      await page.setViewportSize({ width, height: 600 });
      for (const [mode, ui, label, meta] of [
        ["small", 13, 12, 11],
        ["normal", 14, 13, 12],
        ["large", 16, 15, 13],
      ]) {
        await update(page, mode, "reading", {
          reading_font: "serif",
          reading_spacing: "relaxed",
        });
        const m = await page.evaluate(() => {
          const read = (selector) => {
            const element = document.querySelector(selector),
              style = getComputedStyle(element);
            return {
              size: parseFloat(style.fontSize),
              line: parseFloat(style.lineHeight),
              weight: style.fontWeight,
              family: style.fontFamily,
              height: element.getBoundingClientRect().height,
            };
          };
          const ids = [
            ...document.querySelectorAll(".sidebar [data-anchor-id]"),
          ].map((node) => node.dataset.anchorId);
          return {
            root: getComputedStyle(document.documentElement).fontSize,
            project: read(".sidebar .project-toggle"),
            section: read(".sidebar .nav-section h2"),
            name: read(".sidebar .side-foot > div"),
            meta: read(".sidebar .side-foot small"),
            unique: new Set(ids).size === ids.length,
            overflow: document.documentElement.scrollWidth > innerWidth + 1,
          };
        });
        assert.equal(m.root, "16px");
        for (const field of [m.project, m.name]) {
          assert.equal(field.size, ui);
          assert.equal(field.line, ui * 1.5);
          assert.equal(field.family.includes("ui-serif"), false);
        }
        assert.equal(m.section.size, label);
        assert.equal(m.section.weight, "500");
        assert.equal(m.meta.size, meta);
        assert.ok(m.project.height >= 31);
        assert.equal(m.unique, true);
        assert.equal(m.overflow, false);
        assert.equal(await project.getAttribute("aria-expanded"), "false");
        assert.equal(
          await page
            .locator('.sidebar .nav-chat-open[aria-current="page"]')
            .count(),
          2,
        );
      }
    }
    await page.setViewportSize({ width: 1280, height: 400 });
    await update(page, "normal", "layout", { density: "normal" });
    await page.evaluate(() => {
      const scroller = document.querySelector(".sidebar-scroll"),
        row = document.querySelector('[data-anchor-id="project:project-0"]');
      scroller.scrollTop +=
        row.getBoundingClientRect().top -
        scroller.getBoundingClientRect().top +
        8;
      window.navigationBefore = {
        scroller,
        row,
        offset:
          row.getBoundingClientRect().top -
          scroller.getBoundingClientRect().top,
        root: document.querySelector(".sidebar"),
      };
    });
    await update(page, "large", "layout", { density: "comfortable" });
    const retained = await page.evaluate(() => {
      const b = window.navigationBefore;
      return {
        root: b.root === document.querySelector(".sidebar"),
        row:
          b.row ===
          document.querySelector('[data-anchor-id="project:project-0"]'),
        delta:
          b.row.getBoundingClientRect().top -
          b.scroller.getBoundingClientRect().top -
          b.offset,
      };
    });
    assert.equal(retained.root, true);
    assert.equal(retained.row, true);
    assert.ok(Math.abs(retained.delta) < 2, JSON.stringify(retained));
    await update(page, "small", "layout", { density: "compact" });
    await page.evaluate(() => {
      const scroller = document.querySelector(".sidebar-scroll");
      scroller.scrollTop = scroller.scrollHeight;
    });
    await update(page, "large", "layout", { density: "comfortable" });
    const bottom = await page
      .locator(".sidebar-scroll")
      .evaluate(
        (node) => node.scrollHeight - node.clientHeight - node.scrollTop,
      );
    assert.ok(bottom < 2, `Sidebar lost bottom following by ${bottom}px`);
    await page.evaluate(async () => {
      const f = window.spoolDocumentPresentation;
      await f.appearance.update("accessibility", { motion: "reduce" });
      f.setUI({ theme: "dark", language: "ja" });
    });
    await frames(page);
    assert.equal(
      await page
        .locator('[data-anchor-id="project:project-0"] .project-toggle')
        .getAttribute("aria-expanded"),
      "false",
    );
    assert.deepEqual(errors, []);
  },
);

test(
  "P3 导航：Wiki 搜索和目录外壳消费界面角色，原输入及折叠状态不重置",
  { skip: !chrome, timeout: 90000 },
  async (t) => {
    const { page, errors } = await start(t);
    const search = page.getByRole("textbox", { name: "Search documents" });
    await search.fill("index");
    await page.locator(".wiki-document-list summary").first().click();
    await search.focus();
    await page.evaluate(() => {
      const input = document.querySelector(".wiki-search input");
      input.setSelectionRange(1, 4);
      window.navigationBefore = {
        input,
        root: document.querySelector(".wiki-shell"),
        reads: window.spoolDocumentPresentation.requests.length,
      };
    });
    for (const [mode, ui, label, meta, heading] of [
      ["small", 13, 12, 11, 16],
      ["normal", 14, 13, 12, 18],
      ["large", 16, 15, 13, 21],
    ]) {
      await update(page, mode, "layout", { density: "comfortable" });
      const m = await page.evaluate(() => {
        const size = (selector) =>
            parseFloat(
              getComputedStyle(document.querySelector(selector)).fontSize,
            ),
          b = window.navigationBefore,
          input = document.querySelector(".wiki-search input");
        return {
          input: input === b.input,
          root: b.root === document.querySelector(".wiki-shell"),
          focused: document.activeElement === input,
          value: input.value,
          start: input.selectionStart,
          end: input.selectionEnd,
          search: size(".wiki-search input"),
          mode: size(".wiki-mode button"),
          section: size(".wiki-document-list h2"),
          meta: size(".wiki-navigation-footer"),
          heading: size(".wiki-context h1"),
          collapsed: !document.querySelector(".wiki-document-list details")
            .open,
          reads: window.spoolDocumentPresentation.requests.length - b.reads,
        };
      });
      assert.equal(m.input, true);
      assert.equal(m.root, true);
      assert.equal(m.focused, true);
      assert.equal(m.value, "index");
      assert.equal(m.start, 1);
      assert.equal(m.end, 4);
      assert.equal(m.search, ui);
      assert.equal(m.mode, ui);
      assert.equal(m.section, label);
      assert.equal(m.meta, meta);
      assert.equal(m.heading, heading);
      assert.equal(m.collapsed, true);
      assert.equal(m.reads, 0);
    }
    assert.deepEqual(errors, []);
  },
);
