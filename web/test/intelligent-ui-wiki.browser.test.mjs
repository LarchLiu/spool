import assert from "node:assert/strict";
import test from "node:test";
import { mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { createTestViteServer } from "./vite-fixture.mjs";
import { requireRunTemp } from "../../tools/test-scratch.mjs";

const chrome = process.env.CHROME_BIN;
const artifacts = fileURLToPath(
  new URL("../../build/artifacts/intelligent-ui-phase2/", import.meta.url),
);
async function fixture(t, anchor = "") {
  const temp = requireRunTemp();
  const server = await createTestViteServer(t, {
    configFile: false,
    root: fileURLToPath(new URL("..", import.meta.url)),
    plugins: [
      {
        name: "intelligent-wiki",
        configureServer(server) {
          server.middlewares.use((req, res, next) => {
            if (!req.url?.startsWith("/iui-wiki")) return next();
            res.setHeader("Content-Type", "text/html");
            res.end(
              '<!doctype html><html><head><meta name="viewport" content="width=device-width,initial-scale=1"></head><body><div id="root"></div><script type="module" src="/test/intelligent-ui-wiki-fixture.tsx"></script></body></html>',
            );
          });
        },
      },
    ],
    esbuild: { jsx: "automatic" },
    optimizeDeps: {
      include: [
        "react",
        "react-dom",
        "react-dom/client",
        "react/jsx-runtime",
        "quickjs-emscripten-core",
        "@jitl/quickjs-wasmfile-release-sync",
        "sucrase",
        "sucrase/dist/esm/parser/index.js",
        "sucrase/dist/esm/parser/tokenizer/types.js",
        "@lezer/javascript",
      ],
    },
    server: {
      host: "127.0.0.1",
      port: 0,
      hmr: false,
      fs: { allow: [fileURLToPath(new URL("../..", import.meta.url))] },
    },
  });
  await server.listen();
  const profile = await mkdtemp(join(temp, "iui-wiki-profile-"));
  let context;
  t.after(async () => {
    try {
      await context?.close();
    } finally {
      await rm(profile, { recursive: true, force: true });
    }
  });
  context = await chromium.launchPersistentContext(profile, {
    executablePath: chrome,
    headless: true,
    viewport: { width: 1440, height: 950 },
    permissions: ["clipboard-read", "clipboard-write"],
  });
  const page = context.pages()[0];
  page.setDefaultTimeout(15000);
  const errors = [];
  const workerURLs = [];
  page.on("pageerror", (error) => errors.push(error.message));
  page.on("worker", (worker) => workerURLs.push(worker.url()));
  await page.goto(server.resolvedUrls.local[0] + "iui-wiki" + anchor);
  await page.waitForFunction(() => Boolean(window.iuiWiki));
  return { page, context, errors, workerURLs };
}
const reading = (page) => page.locator(".wiki-reading-scroll");
const article = (page) => page.locator(".wiki-article");
const mode = (page, name) =>
  page.locator(".wiki-mode").getByRole("button", { name, exact: true }).click();
const count = (page, section, n) =>
  article(page).getByRole("button", {
    name: `Section ${section}: ${n}`,
    exact: true,
  });
async function jump(page, index) {
  await page
    .locator(".wiki-toc")
    .getByRole("link", { name: `Section ${index}`, exact: true })
    .click();
  await article(page)
    .getByRole("button", { name: new RegExp(`^Section ${index}: `) })
    .waitFor();
}
async function saved(page, index, value) {
  await article(page)
    .getByText(`Saved environment ${index}: ${value}`, { exact: true })
    .waitFor();
}
async function readableAction(page) {
  await page.waitForFunction(() => {
    const button = document.querySelector(".wiki-article .iui-button");
    if (!button) return false;
    const style = getComputedStyle(button);
    const luminance = (color) =>
      color
        .match(/[\d.]+/g)
        .slice(0, 3)
        .reduce((sum, value, index) => {
          const channel = Number(value) / 255;
          return (
            sum +
            (channel <= 0.04045
              ? channel / 12.92
              : ((channel + 0.055) / 1.055) ** 2.4) *
              [0.2126, 0.7152, 0.0722][index]
          );
        }, 0);
    const foreground = luminance(style.color);
    const background = luminance(style.backgroundColor);
    return (
      (Math.max(foreground, background) + 0.05) /
        (Math.min(foreground, background) + 0.05) >=
      4.5
    );
  });
}
async function refresh(page, status, revision, suffix = "") {
  await page.evaluate(
    (args) => window.iuiWiki.update(...args),
    [status, revision, suffix],
  );
  await page.getByRole("button", { name: "Refresh", exact: true }).click();
}

test(
  "完整Wiki：目录底部首挂、长文档联动、Read/Raw恢复、版本与证据保真",
  { skip: !chrome, timeout: 120000 },
  async (t) => {
    const { page, errors, workerURLs } = await fixture(t, "#section-15");
    await count(page, 15, 0).waitFor();
    assert.equal(
      await count(page, 0, 0).count(),
      0,
      "底部直达不应先挂载顶部块",
    );
    assert.equal(
      await page.locator(".wiki-toc a").count(),
      17,
      "组件Card标题不能污染目录",
    );
    await count(page, 15, 0).click();
    await count(page, 15, 1).waitFor();
    await article(page)
      .getByRole("button", { name: "Environment 15", exact: true })
      .click();
    await article(page)
      .getByRole("option", { name: "production", exact: true })
      .click();
    await saved(page, 15, "production");
    for (const index of [0, 8, 15, 0, 15]) {
      await jump(page, index);
      await saved(page, index, "production");
    }
    await count(page, 15, 1).waitFor();
    const anchorBefore = await article(page)
      .locator("#section-15")
      .evaluate((e) => e.getBoundingClientRect().top);
    await mode(page, "Source");
    const original = await page.evaluate(() => window.iuiWiki.original);
    assert.equal(
      await page.locator(".wiki-raw-source").textContent(),
      original,
    );
    assert.equal(await article(page).locator(".iui-root").count(), 0);
    await mode(page, "Read");
    await count(page, 15, 1).waitFor();
    const anchorAfter = await article(page)
      .locator("#section-15")
      .evaluate((e) => e.getBoundingClientRect().top);
    assert.ok(
      Math.abs(anchorAfter - anchorBefore) <= 2,
      `Read/Raw恢复阅读锚点 ${anchorBefore} -> ${anchorAfter}`,
    );
    await saved(page, 15, "production");
    // 主动滚动取消目录对齐，组块回收后仍按标题+偏移恢复阅读位置。
    await reading(page).hover();
    await page.mouse.wheel(0, 300);
    await page.waitForFunction(
      () =>
        document.getElementById("section-15").getBoundingClientRect().top <
        -100,
    );
    const manualAnchor = await article(page)
      .locator("#section-15")
      .evaluate((e) => e.getBoundingClientRect().top);
    await mode(page, "Source");
    await mode(page, "Read");
    await count(page, 15, 1).waitFor();
    const restoredManualAnchor = await article(page)
      .locator("#section-15")
      .evaluate((e) => e.getBoundingClientRect().top);
    assert.ok(
      Math.abs(manualAnchor - restoredManualAnchor) <= 2,
      `手动滚动后恢复 ${manualAnchor} -> ${restoredManualAnchor}`,
    );
    await jump(page, 15);
    const header = article(page)
      .locator(".markdown-code-block")
      .filter({
        has: page.getByRole("button", { name: "Section 15: 1", exact: true }),
      });
    await header
      .getByRole("button", { name: "Copy code", exact: true })
      .click();
    assert.equal(
      await page.evaluate(() => navigator.clipboard.readText()),
      await page.evaluate(
        () =>
          window.iuiWiki.sections[15].match(
            /```intelligent-ui\n([\s\S]*)\n```\n$/,
          )[1],
      ),
    );
    await page
      .getByRole("button", { name: "Copy Markdown", exact: true })
      .click();
    await page
      .getByRole("button", { name: "Markdown copied", exact: true })
      .waitFor();
    assert.equal(
      await page.evaluate(() => navigator.clipboard.readText()),
      original,
    );
    await jump(page, 0);
    const external = article(page).getByRole("link", {
      name: "[ref: src/linked.ts:9]",
      exact: true,
    });
    assert.equal(
      await external.getAttribute("href"),
      "https://example.invalid/guide",
    );
    assert.equal(
      await article(page)
        .locator("code")
        .filter({ hasText: "[ref: src/inline.ts:7]" })
        .count(),
      1,
    );
    assert.equal(
      await article(page).locator(".wiki-evidence").count(),
      1,
      "代码和已有链接不能变成证据按钮",
    );
    await article(page)
      .getByRole("button", { name: "src/outside.ts:3", exact: false })
      .click();
    await page.waitForFunction(
      () => window.iuiWiki.sourceRequests.length === 1,
    );
    assert.deepEqual(await page.evaluate(() => window.iuiWiki.sourceRequests), [
      "src/outside.ts",
    ]);
    await page.keyboard.press("Escape");
    await count(page, 0, 0).click();
    await count(page, 0, 1).waitFor();
    await refresh(page, "published", "r1");
    await count(page, 0, 1).waitFor();
    await saved(page, 0, "production");
    await refresh(page, "unverified", "r2");
    await count(page, 0, 0).waitFor();
    await saved(page, 0, "staging");
    await count(page, 0, 0).click();
    await count(page, 0, 1).waitFor();
    await refresh(page, "unversioned", "", "\nUnversioned first content.\n");
    await count(page, 0, 0).waitFor();
    await count(page, 0, 0).click();
    await count(page, 0, 1).waitFor();
    await refresh(page, "unversioned", "", "\nUnversioned changed content.\n");
    await count(page, 0, 0).waitFor();
    await count(page, 0, 0).click();
    await count(page, 0, 1).waitFor();
    await page
      .locator(".wiki-document-list")
      .getByRole("button", { name: "Other", exact: true })
      .click();
    await article(page)
      .getByRole("heading", { name: "Other", exact: true })
      .waitFor();
    await page
      .locator(".wiki-document-list")
      .getByRole("button", { name: "Overview", exact: true })
      .click();
    await count(page, 0, 0).waitFor();
    await count(page, 0, 0).click();
    await count(page, 0, 1).waitFor();
    await page.evaluate(() => window.iuiWiki.leave());
    await page.evaluate(() => window.iuiWiki.show());
    await count(page, 0, 0).waitFor();
    assert.equal(workerURLs.length, 1);
    assert.deepEqual(errors, []);
  },
);

test(
  "完整Wiki：真实默认快照预算耗尽后Read恢复显示重置提示",
  { skip: !chrome, timeout: 120000 },
  async (t) => {
    const { page, errors } = await fixture(t);
    await count(page, 0, 0).click();
    await count(page, 0, 1).waitFor();
    await mode(page, "Source");
    await page.evaluate(() => window.iuiWiki.evictInactiveWiki());
    await mode(page, "Read");
    await count(page, 0, 0).waitFor();
    await article(page)
      .getByText("Interactive state was reset due to memory budget", {
        exact: true,
      })
      .waitFor();
    await count(page, 0, 0).click();
    await count(page, 0, 1).waitFor();
    assert.equal(
      await article(page)
        .getByText("Interactive state was reset due to memory budget", {
          exact: true,
        })
        .count(),
      0,
    );
    assert.deepEqual(errors, []);
  },
);

test(
  "Wiki打印/PDF包含完整原始源码与前后说明，不包含临时交互值",
  { skip: !chrome, timeout: 120000 },
  async (t) => {
    const { page, errors } = await fixture(t);
    await count(page, 0, 0).click();
    await count(page, 0, 1).waitFor();
    await article(page)
      .getByRole("button", { name: "Environment 0", exact: true })
      .click();
    await article(page)
      .getByRole("option", { name: "production", exact: true })
      .click();
    await saved(page, 0, "production");
    // 深色屏幕主题也应导出为清晰的浅色文档，不继承深色代码块背景。
    // 只拦截原生对话框以验证按钮调用；真正导出仍使用Chromium PDF引擎。
    await page.evaluate(() => {
      document.documentElement.dataset.theme = "dark";
      document.documentElement.dataset.appearanceCodeTheme = "dark";
      window.print = () => {
        window.wikiPrinted = true;
      };
    });
    await page
      .getByRole("button", { name: "Print document", exact: true })
      .click();
    assert.equal(await page.evaluate(() => window.wikiPrinted), true);
    await page.emulateMedia({ media: "print" });
    await page.locator(".wiki-print-document").waitFor({ state: "visible" });
    const printable = page.locator(".wiki-print-document");
    const text = await printable.innerText();
    const printCodeColors = await printable
      .locator("pre")
      .first()
      .evaluate((pre) => ({
        color: getComputedStyle(pre).color,
        background: getComputedStyle(pre).backgroundColor,
      }));
    assert.deepEqual(printCodeColors, {
      color: "rgb(0, 0, 0)",
      background: "rgb(255, 255, 255)",
    });
    assert.ok(text.includes("Introduction survives copying and printing."));
    assert.ok(
      text.includes(
        "Final notes survive printing after every interactive block.",
      ),
    );
    assert.ok(
      text.includes('const[env,setEnv]=useValue("environment","staging");'),
    );
    assert.ok(text.includes("[ref: src/inside-15.ts:4]"));
    assert.ok(!text.includes("Saved environment 0: production"));
    assert.equal(await printable.locator("input,.iui-root,button").count(), 0);
    assert.equal(await printable.locator("pre").count(), 16);
    assert.equal(await page.locator(".wiki-layout").isVisible(), false);
    await mkdir(artifacts, { recursive: true });
    await page.pdf({
      path: join(artifacts, "wiki.pdf"),
      format: "A4",
      printBackground: true,
      tagged: true,
    });
    await writeFile(join(artifacts, "print-text.txt"), text);
    await page.emulateMedia({ media: "screen" });
    await count(page, 0, 1).waitFor();
    await saved(page, 0, "production");
    for (const width of [320, 390]) {
      await page.setViewportSize({ width, height: 850 });
      assert.ok(
        await page.evaluate(
          () => document.documentElement.scrollWidth <= innerWidth + 1,
        ),
      );
      const clipped = await page.locator(".wiki-toolbar").evaluate((toolbar) =>
        [...toolbar.querySelectorAll("button")]
          .filter((button) => button.getBoundingClientRect().width > 0)
          .filter((button) => {
            const rect = button.getBoundingClientRect();
            return rect.left < 0 || rect.right > innerWidth;
          })
          .map((button) => button.getAttribute("aria-label")),
      );
      assert.deepEqual(clipped, [], `${width}px 工具栏操作不能被裁切`);
      await readableAction(page);
      await page.screenshot({ path: join(artifacts, `wiki-${width}.png`) });
      await page.evaluate(() => {
        document.documentElement.dataset.theme = "light";
      });
      await readableAction(page);
      await page.screenshot({
        path: join(artifacts, `wiki-${width}-light.png`),
      });
      await page.evaluate(() => {
        document.documentElement.dataset.theme = "dark";
      });
    }
    assert.deepEqual(errors, []);
  },
);
