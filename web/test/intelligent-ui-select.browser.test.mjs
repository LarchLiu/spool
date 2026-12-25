import assert from "node:assert/strict";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { createTestViteServer } from "./vite-fixture.mjs";
import { requireRunTemp } from "../../tools/test-scratch.mjs";

const chrome = process.env.CHROME_BIN;
const prefix =
  "Same deployment destination with a deliberately long shared prefix / ".repeat(
    3,
  );
const alpha = `${prefix}ALPHA`;
const beta = `${prefix}BETA`;
const unbroken = `${"unbroken".repeat(35)}-GAMMA`;

async function focused(locator, requireVisible = true) {
  assert.deepEqual(
    await locator.evaluate((el, requireVisible) => {
      const style = getComputedStyle(el);
      return {
        active: document.activeElement === el,
        visible:
          !requireVisible ||
          (el.matches(":focus-visible") &&
            parseFloat(style.outlineWidth) >= 2 &&
            style.outlineStyle !== "none"),
      };
    }, requireVisible),
    { active: true, visible: true },
  );
}

async function fullLabel(locator, label) {
  assert.equal(await locator.textContent(), label);
  const layout = await locator.evaluate((el) => {
    const target = el.querySelector("span") ?? el;
    const range = document.createRange();
    range.selectNodeContents(target);
    const box = target.getBoundingClientRect();
    const rects = [...range.getClientRects()];
    return {
      lines: new Set(rects.map((rect) => Math.round(rect.top))).size,
      fits:
        target.scrollWidth <= target.clientWidth + 1 &&
        target.scrollHeight <= target.clientHeight + 1 &&
        rects.every(
          (rect) =>
            rect.left >= box.left &&
            rect.right <= box.right &&
            rect.top >= box.top &&
            rect.bottom <= box.bottom,
        ),
    };
  });
  assert.ok(
    layout.lines > 1 && layout.fits,
    `Complete wrapped label: ${JSON.stringify(layout)}`,
  );
}

async function constrained(page, headerBefore) {
  const geometry = await page.evaluate(() => {
    const header = document.querySelector(".iui-block-header");
    const field = document.querySelector(".iui-select-field");
    const menu = document.querySelector(".iui-select-menu");
    const list = menu.querySelector('[role="listbox"]');
    const rect = (el) => {
      const { top, bottom, left, right } = el.getBoundingClientRect();
      return { top, bottom, left, right };
    };
    const headerBox = rect(header);
    const target = document.elementFromPoint(
      (headerBox.left + headerBox.right) / 2,
      (headerBox.top + headerBox.bottom) / 2,
    );
    return {
      header: headerBox,
      headerUncovered: header.contains(target),
      menu: rect(menu),
      trigger: rect(field.querySelector(".iui-select-trigger")),
      card: rect(menu.closest(".iui-card")),
      local: field.contains(menu) && !!menu.closest(".iui-root"),
      topLayer: document.querySelectorAll("[popover], .custom-select-menu")
        .length,
      sourceHints: menu.querySelectorAll(".iui-select-source").length,
      height: list.clientHeight,
      scrolls: list.scrollHeight > list.clientHeight,
      fits:
        menu.scrollWidth <= menu.clientWidth + 1 &&
        list.scrollWidth <= list.clientWidth + 1,
      listSpacing: (() => {
        const listStyle = getComputedStyle(list);
        const itemStyle = getComputedStyle(list.querySelector("li"));
        return {
          paddingLeft: listStyle.paddingLeft,
          marginTop: listStyle.marginTop,
          marginBottom: listStyle.marginBottom,
          itemMarginTop: itemStyle.marginTop,
          itemMarginBottom: itemStyle.marginBottom,
        };
      })(),
      pageOverflow:
        document.documentElement.scrollWidth -
        document.documentElement.clientWidth,
    };
  });
  assert.deepEqual(
    geometry.header,
    headerBefore,
    "Opening the menu must not move the trusted header",
  );
  assert.equal(
    geometry.headerUncovered,
    true,
    "Host provenance stays hit-testable above untrusted options",
  );
  assert.equal(geometry.local, true);
  assert.equal(
    geometry.topLayer,
    0,
    "Sandbox selects must not use portal/popover/native menus",
  );
  assert.equal(
    geometry.sourceHints,
    0,
    "Select dropdown must not repeat host provenance hint",
  );
  assert.ok(
    geometry.menu.top >= geometry.trigger.bottom &&
      geometry.menu.top >= geometry.header.bottom,
  );
  assert.ok(
    geometry.menu.left >= geometry.card.left &&
      geometry.menu.right <= geometry.card.right &&
      geometry.menu.bottom <= geometry.card.bottom,
  );
  assert.ok(geometry.scrolls && geometry.height <= 256 && geometry.fits);
  assert.deepEqual(geometry.listSpacing, {
    paddingLeft: "4px",
    marginTop: "0px",
    marginBottom: "0px",
    itemMarginTop: "0px",
    itemMarginBottom: "0px",
  });
  assert.equal(geometry.pageOverflow, 0);
  const list = page.getByRole("listbox", { name: "Destination", exact: true });
  assert.equal(
    await list.getAttribute("aria-describedby"),
    await page.locator(".iui-block-header .markdown-code-language").getAttribute("id"),
  );
}

async function badgeContrast(page) {
  const results = await page.evaluate(() => {
    const canvas = document.createElement("canvas");
    canvas.width = canvas.height = 1;
    const ctx = canvas.getContext("2d", { willReadFrequently: true });
    const rgba = (color) => {
      ctx.clearRect(0, 0, 1, 1);
      ctx.fillStyle = color;
      ctx.fillRect(0, 0, 1, 1);
      const values = [...ctx.getImageData(0, 0, 1, 1).data];
      return [...values.slice(0, 3), values[3] / 255];
    };
    const blend = (front, back) =>
      front
        .slice(0, 3)
        .map((v, i) => v * front[3] + back[i] * (1 - front[3]))
        .concat(1);
    const backgrounds = (el) => {
      if (!el) return [[255, 255, 255, 1]];
      const style = getComputedStyle(el);
      const bases = backgrounds(el.parentElement).map((back) =>
        blend(rgba(style.backgroundColor), back),
      );
      const stops = style.backgroundImage.match(/(?:rgba?|color)\([^)]*\)/g);
      return stops
        ? stops.flatMap((stop) => bases.map((back) => blend(rgba(stop), back)))
        : bases;
    };
    const luminance = (rgb) =>
      rgb.slice(0, 3).reduce((sum, v, i) => {
        v /= 255;
        return (
          sum +
          (v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4) *
            [0.2126, 0.7152, 0.0722][i]
        );
      }, 0);
    return [...document.querySelectorAll(".iui-badge")].map((el) => {
      const style = getComputedStyle(el);
      const tone = el.classList.contains("iui-tone-warning")
        ? "warning"
        : "success";
      return {
        label: el.textContent,
        separate:
          style.color !== style.getPropertyValue(`--iui-${tone}`).trim() &&
          JSON.stringify(rgba(style.color)) !==
            JSON.stringify(rgba(style.getPropertyValue(`--iui-${tone}`))),
        ratio: Math.min(
          ...backgrounds(el).map((bg) => {
            const a = luminance(blend(rgba(style.color), bg));
            const b = luminance(bg);
            return (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05);
          }),
        ),
      };
    });
  });
  assert.equal(results.length, 4);
  for (const result of results) {
    assert.ok(
      result.separate,
      `Badge text must be separate from its decorative color: ${result.label}`,
    );
    assert.ok(
      result.ratio >= 4.5,
      `Badge needs 4.5:1 text contrast: ${JSON.stringify(result)}`,
    );
  }
}

test(
  "UISelect confines custom options without inline provenance hint, wraps full labels and supports keyboard selection; Badge text stays readable",
  { skip: !chrome, timeout: 120000 },
  async (t) => {
    requireRunTemp();
    const server = await createTestViteServer(t, {
      configFile: false,
      root: fileURLToPath(new URL("..", import.meta.url)),
      plugins: [
        {
          name: "intelligent-ui-select-regression",
          configureServer(server) {
            server.middlewares.use((req, res, next) => {
              if (!req.url?.startsWith("/iui-select")) return next();
              res.setHeader("Content-Type", "text/html");
              res.end(
                '<!doctype html><html><head><meta name="viewport" content="width=device-width, initial-scale=1"></head><body><div id="root"></div><script type="module" src="/test/intelligent-ui-select-fixture.tsx"></script></body></html>',
              );
            });
          },
        },
      ],
      esbuild: { jsx: "automatic" },
      optimizeDeps: {
        include: [
          "react",
          "react-dom/client",
          "react-dom",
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
        fs: { allow: [fileURLToPath(new URL("../..", import.meta.url))] },
      },
    });
    await server.listen();
    const browser = await chromium.launch({
      executablePath: chrome,
      headless: true,
    });
    t.after(() => browser.close());
    const page = await browser.newPage({
      viewport: { width: 320, height: 1000 },
    });
    page.setDefaultTimeout(15000);
    const errors = [];
    page.on("pageerror", (error) => errors.push(error.message));
    const url = server.resolvedUrls.local[0] + "iui-select";

    for (const theme of ["light", "dark"]) {
      for (const width of [320, 390, 1024]) {
        await page.setViewportSize({ width, height: 1000 });
        await page.goto(`${url}?theme=${theme}`);
        const trigger = page.getByRole("button", {
          name: "Destination",
          exact: true,
        });
        await trigger.waitFor();
        await badgeContrast(page);
        await fullLabel(trigger.locator("span"), alpha);
        for (const name of [
          "Disabled selection",
          "Read-only selection",
          "Empty selection",
        ])
          assert.equal(
            await page.getByRole("button", { name, exact: true }).isDisabled(),
            true,
          );

        await page
          .getByRole("button", { name: "Before component", exact: true })
          .focus();
        await page.keyboard.press("Tab");
        await focused(
          page.getByRole("button", { name: "Source", exact: true }),
          false,
        );
        await page.keyboard.press("Tab");
        await focused(
          page.getByRole("button", { name: "Copy code", exact: true }),
          false,
        );
        await page.keyboard.press("Tab");
        await focused(trigger);
        const header = await page
          .locator(".iui-block-header")
          .evaluate((el) => {
            const { top, bottom, left, right } = el.getBoundingClientRect();
            return { top, bottom, left, right };
          });
        await page.keyboard.press("ArrowDown");
        const first = page.getByRole("option", { name: alpha, exact: true });
        const second = page.getByRole("option", { name: beta, exact: true });
        await focused(first);
        await constrained(page, header);
        await fullLabel(first, alpha);
        await fullLabel(second, beta);
        await fullLabel(
          page.getByRole("option", { name: unbroken, exact: true }),
          unbroken,
        );
        assert.equal(await first.getAttribute("aria-selected"), "true");
        await page.keyboard.press("ArrowDown");
        await focused(second);
        await page.keyboard.press("Enter");
        await focused(trigger);
        await page
          .getByText("Selected: beta · Changes: 1", { exact: true })
          .waitFor();
        await fullLabel(trigger.locator("span"), beta);
        assert.equal(await trigger.getAttribute("aria-expanded"), "false");
        assert.equal(await page.getByRole("listbox").count(), 0);

        await page.keyboard.press("Space");
        await focused(page.getByRole("option", { name: beta, exact: true }));
        const scrollBefore = await page.evaluate(() => window.scrollY);
        await page.keyboard.press("End");
        await focused(
          page.getByRole("option", { name: "Zulu destination", exact: true }),
        );
        assert.ok(
          await page.getByRole("listbox").evaluate((el) => el.scrollTop > 0),
        );
        assert.equal(
          await page.evaluate(() => window.scrollY),
          scrollBefore,
          "Keyboard navigation only scrolls the option list",
        );
        await page.keyboard.press("Home");
        await focused(page.getByRole("option", { name: alpha, exact: true }));
        await page.keyboard.press("z");
        await focused(
          page.getByRole("option", { name: "Zulu destination", exact: true }),
        );
        await page.keyboard.press("Escape");
        await focused(trigger);
        await page
          .getByText("Selected: beta · Changes: 1", { exact: true })
          .waitFor();
        await page.keyboard.press("ArrowUp");
        await focused(page.getByRole("option", { name: beta, exact: true }));
        await page.keyboard.press("ArrowUp");
        await page.keyboard.press("Space");
        await focused(trigger);
        await page
          .getByText("Selected: alpha · Changes: 2", { exact: true })
          .waitFor();

        await page.keyboard.press("Enter");
        await page.keyboard.press("Shift+Tab");
        await focused(
          page.getByRole("button", { name: "Copy code", exact: true }),
          false,
        );
        assert.equal(await trigger.getAttribute("aria-expanded"), "false");
        await page.keyboard.press("Tab");
        await page.keyboard.press("Enter");
        await page.keyboard.press("Tab");
        assert.equal(
          await page
            .getByRole("button", { name: "After component", exact: true })
            .evaluate((el) => document.activeElement === el),
          true,
        );
        assert.equal(await trigger.getAttribute("aria-expanded"), "false");

        // 指针选择同样展示完整标签，并派发选项值而非标签。
        await trigger.click();
        await page.getByRole("option", { name: beta, exact: true }).click();
        await page
          .getByText("Selected: beta · Changes: 3", { exact: true })
          .waitFor();
        await trigger.click();
        await page
          .getByRole("button", { name: "Before component", exact: true })
          .click();
        assert.equal(await trigger.getAttribute("aria-expanded"), "false");
      }
    }

    // 宿主标题栏继续区分来源并本地化，但下拉菜单内不重复展示来源提示。
    for (const [locale, source, expected] of [
      ["en", "doc", "Interactive component · Document"],
      ["zh-CN", "ai", "交互组件 · AI 生成"],
      ["zh-CN", "doc", "交互组件 · 文档内容"],
      ["ja", "ai", "インタラクティブコンポーネント・AI生成"],
      ["ja", "doc", "インタラクティブコンポーネント・ドキュメント"],
    ]) {
      await page.goto(`${url}?locale=${locale}&source=${source}`);
      await page
        .getByRole("button", { name: "Destination", exact: true })
        .click();
      assert.equal(await page.locator(".iui-select-source").count(), 0);
      const sourceLabel = page.locator(".iui-block-header .markdown-code-language");
      const sourceId = await sourceLabel.getAttribute("id");
      assert.ok(sourceId);
      assert.equal(
        await page.getByRole("listbox").getAttribute("aria-describedby"),
        sourceId,
      );
      assert.equal(await sourceLabel.innerText(), expected);
      const description = await page
        .getByRole("button", { name: "Destination", exact: true })
        .getAttribute("aria-describedby");
      assert.ok(description.split(/\s+/).includes(sourceId));
      assert.ok(
        (await page.locator(".iui-block-header").innerText()).includes(expected),
      );
      await page.keyboard.press("Escape");
    }
    // 超高选项先展示标签开头，不能为了露出底部把开头滚走。
    await page.setViewportSize({ width: 320, height: 1000 });
    await page.goto(`${url}?case=oversized`);
    const longTrigger = page.getByRole("button", { name: "Destination", exact: true });
    await longTrigger.waitFor();
    await longTrigger.focus();
    await page.keyboard.press("ArrowDown");
    assert.equal(await page.getByRole("listbox").evaluate((list) => {
      const option = list.querySelector('[role="option"][aria-selected="true"]');
      const label = option.querySelector("span");
      const listBox = list.getBoundingClientRect();
      const labelBox = label.getBoundingClientRect();
      return option.getBoundingClientRect().height > list.clientHeight &&
        labelBox.top >= listBox.top && labelBox.top < listBox.bottom;
    }), true);
    await page.keyboard.press("Escape");

    // 真实共享状态替换掉聚焦项后，键盘仍能继续操作；无关重绘不抢焦点。
    await page.goto(`${url}?case=replacement`);
    const replacementTrigger = page.getByRole("button", { name: "Destination", exact: true });
    await replacementTrigger.waitFor();
    await replacementTrigger.focus();
    await page.keyboard.press("ArrowDown");
    await page.keyboard.press("ArrowDown");
    await focused(page.getByRole("option", { name: "Second", exact: true }));
    await page.getByRole("button", { name: "Unrelated update 0", exact: true })
      .evaluate((button) => button.click());
    await page.getByRole("button", { name: "Unrelated update 1", exact: true }).waitFor();
    await focused(page.getByRole("option", { name: "Second", exact: true }));
    await page.getByRole("button", { name: "Replace options", exact: true })
      .evaluate((button) => button.click());
    const replacement = page.getByRole("option", { name: "Replacement one", exact: true });
    await replacement.waitFor();
    await focused(replacement);
    await page.keyboard.press("ArrowDown");
    await focused(page.getByRole("option", { name: "Replacement two", exact: true }));
    await page.keyboard.press("Enter");
    await page.getByText("Selected: Replacement two", { exact: true }).waitFor();
    assert.deepEqual(errors, []);
  },
);
