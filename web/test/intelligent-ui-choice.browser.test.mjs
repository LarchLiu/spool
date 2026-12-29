import assert from "node:assert/strict";
import test from "node:test";
import { mkdirSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { createTestViteServer } from "./vite-fixture.mjs";
import { requireRunTemp } from "../../tools/test-scratch.mjs";

const chrome = process.env.CHROME_BIN;
const feedback = "This input was not applied. The last saved value is shown.";

async function checked(locator, value, settled = true) {
  await locator.page().waitForFunction(
    ({ role, name, value, settled }) => {
      return [...document.querySelectorAll(`[role="${role}"]`)].some(
        (el) =>
          el.textContent.trim() === name &&
          el.getAttribute("aria-checked") === String(value) &&
          (!settled || !el.closest('[aria-busy="true"]')),
      );
    },
    {
      role: await locator.getAttribute("role"),
      name: (await locator.textContent()).trim(),
      value,
      settled,
    },
  );
}
async function focused(locator) {
  assert.equal(
    await locator.evaluate(
      (el) =>
        document.activeElement === el &&
        el.matches(":focus-visible") &&
        (document.documentElement.dataset.appearanceContrast === "more" || matchMedia("(forced-colors: active)").matches
          ? parseFloat(getComputedStyle(el).outlineWidth) >= 2
          : getComputedStyle(el).outlineStyle === "none"),
    ),
    true,
  );
}

test(
  "choice controls: keyboard semantics, shared Worker state, streaming identity, rejected events and narrow light/dark layouts",
  { skip: !chrome, timeout: 120000 },
  async (t) => {
    requireRunTemp();
    const server = await createTestViteServer(t, {
      configFile: false,
      root: fileURLToPath(new URL("..", import.meta.url)),
      plugins: [
        {
          name: "iui-choice-fixture",
          configureServer(server) {
            server.middlewares.use((req, res, next) => {
              if (!req.url?.startsWith("/iui-choice")) return next();
              res.setHeader("Content-Type", "text/html");
              res.end(
                '<!doctype html><html><head><meta name="viewport" content="width=device-width,initial-scale=1"></head><body><div id="root"></div><script type="module" src="/test/intelligent-ui-choice-fixture.tsx"></script></body></html>',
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
      locale: "en-US",
      viewport: { width: 390, height: 1100 },
    });
    page.setDefaultTimeout(10000);
    const errors = [];
    page.on("pageerror", (error) => errors.push(error.message));
    const url = server.resolvedUrls.local[0] + "iui-choice";
    const artifacts = fileURLToPath(
      new URL("../../build/artifacts/intelligent-ui-choices/", import.meta.url),
    );
    mkdirSync(artifacts, { recursive: true });

    for (const theme of ["light", "dark"]) {
      for (const width of [320, 390]) {
        await page.setViewportSize({ width, height: 1100 });
        await page.goto(`${url}?theme=${theme}`);
        const basic = page.getByRole("radio", { name: "Basic", exact: true });
        const pro = page.getByRole("radio", { name: "Pro", exact: true });
        const backup = page.getByRole("checkbox", {
          name: "Backups",
          exact: true,
        });
        const mirror = page.getByRole("switch", {
          name: "Mirror backups",
          exact: true,
        });
        await basic.waitFor();
        const identity = await backup.elementHandle();
        await checked(basic, true);
        // 外框只包住整组；单个选项和独立布尔控件不绘制整行外框或底色。
        const appearance = await page.evaluate(() => {
          const noRowFrame = [
            ...document.querySelectorAll(".iui-choice"),
          ].every((el) => {
            const style = getComputedStyle(el);
            return (
              [
                style.borderTopWidth,
                style.borderRightWidth,
                style.borderBottomWidth,
                style.borderLeftWidth,
              ].every((width) => parseFloat(width) === 0) &&
              style.backgroundColor === "rgba(0, 0, 0, 0)"
            );
          });
          const group = document.querySelector('[role="radiogroup"]');
          const bounds = group.getBoundingClientRect();
          const groupedFrame =
            parseFloat(getComputedStyle(group).borderTopWidth) > 0 &&
            [...group.querySelectorAll('[role="radio"]')].every((el) => {
              const option = el.getBoundingClientRect();
              return (
                option.left > bounds.left &&
                option.right < bounds.right &&
                option.top > bounds.top &&
                option.bottom < bounds.bottom
              );
            });
          return { noRowFrame, groupedFrame };
        });
        assert.deepEqual(appearance, { noRowFrame: true, groupedFrame: true });
        await basic.focus();
        const last = page.getByRole("radio").nth(2);
        await page.keyboard.press("End");
        await checked(last, true);
        await focused(last);
        await page.keyboard.press("ArrowRight");
        await checked(basic, true);
        await page.keyboard.press("ArrowLeft");
        await checked(last, true);
        await page.keyboard.press("Home");
        await checked(basic, true);
        await page.keyboard.press("ArrowDown");
        await checked(pro, true);
        await focused(pro);
        await page.keyboard.press("ArrowUp");
        await checked(basic, true);
        await page.keyboard.press("Tab");
        await focused(backup);
        await page.keyboard.press("Space");
        await checked(backup, true);
        await checked(mirror, true);
        await page.getByText("basic:true", { exact: true }).waitFor();
        await page.keyboard.press("Tab");
        await focused(mirror);
        await page.keyboard.press("Enter");
        await checked(backup, false);
        await checked(mirror, false);
        await page.evaluate(() => window.iuiChoices.complete());
        await page
          .getByRole("checkbox", { name: "Disabled checkbox", exact: true })
          .waitFor();
        assert.equal(
          await identity.evaluate(
            (el) => el === document.querySelector('[role="checkbox"]'),
          ),
          true,
        );
        assert.equal(
          await page
            .getByRole("checkbox", { name: "Disabled checkbox", exact: true })
            .isDisabled(),
          true,
        );
        assert.equal(
          await page
            .getByRole("switch", { name: "Read-only switch", exact: true })
            .isDisabled(),
          true,
        );
        await pro.click();
        await checked(pro, true);
        await backup.click();
        await checked(backup, false);
        await page
          .getByText("The action was rejected. No changes were saved.", {
            exact: false,
          })
          .waitFor();
        const description = await backup.getAttribute("aria-describedby");
        assert.ok(description);
        assert.equal(
          await page.locator(`[id="${description}"]`).innerText(),
          feedback,
        );
        await basic.click();
        await checked(basic, true);
        await backup.click();
        await checked(backup, true);
        await page.waitForFunction(
          () =>
            !document
              .querySelector('[role="checkbox"]')
              .hasAttribute("aria-describedby"),
        );
        const layout = await page.evaluate(() => ({
          overflow:
            document.documentElement.scrollWidth -
            document.documentElement.clientWidth,
          labelsFit: [...document.querySelectorAll(".iui-choice-label")].every(
            (el) => el.scrollWidth <= el.clientWidth + 1,
          ),
          untrustedOverlays: document.querySelectorAll(
            ".iui-root [popover], .iui-root dialog",
          ).length,
        }));
        assert.deepEqual(layout, {
          overflow: 0,
          labelsFit: true,
          untrustedOverlays: 0,
        });
        if (width === 390)
          await page.screenshot({
            path: artifacts + theme + ".png",
            fullPage: true,
          });
      }
    }

    // 直接驱动确认协议：在途不派发重复操作，拒绝/过期/重启不自动重放。
    await page.goto(`${url}?mode=direct`);
    const backup = page.getByRole("checkbox", { name: "Backups", exact: true });
    await backup.waitFor();
    await backup.click();
    await checked(backup, true, false);
    await backup.evaluate((el) => {
      el.click();
      el.click();
    });
    assert.equal(await page.evaluate(() => window.iuiChoices.calls.length), 1);
    await page.evaluate(() =>
      window.iuiChoices.update({ ack: 1, rejected: [1] }),
    );
    await checked(backup, false);
    assert.equal(await page.evaluate(() => window.iuiChoices.calls.length), 1);
    await page.evaluate(() => window.iuiChoices.update({ handler: "h2" }));
    await backup.click();
    assert.deepEqual(
      await page.evaluate(() => window.iuiChoices.calls.at(-1)),
      { handler: "h2", args: [true] },
    );
    await page.evaluate(() =>
      window.iuiChoices.update({ ack: 2, dropped: [2] }),
    );
    await checked(backup, false);
    assert.equal(await page.evaluate(() => window.iuiChoices.calls.length), 2);
    await backup.click();
    await page.evaluate(() => window.iuiChoices.update({ epoch: 1, ack: 0 }));
    await checked(backup, false);
    assert.equal(await page.evaluate(() => window.iuiChoices.calls.length), 3);
    await page.evaluate(() =>
      window.iuiChoices.update({ rejectDispatch: true }),
    );
    await backup.click();
    await checked(backup, false);
    assert.ok(await backup.getAttribute("aria-describedby"));

    for (const [locale, names] of [
      ["zh-CN", ["交互单选组", "交互复选框", "交互开关"]],
      [
        "ja",
        [
          "インタラクティブなラジオグループ",
          "インタラクティブなチェックボックス",
          "インタラクティブなスイッチ",
        ],
      ],
    ]) {
      await page.goto(`${url}?locale=${locale}`);
      await page.getByRole("radio", { name: "Basic", exact: true }).waitFor();
      await page.evaluate(() => window.iuiChoices.complete());
      for (const [index, role] of [
        "radiogroup",
        "checkbox",
        "switch",
      ].entries())
        await page
          .getByRole(role, { name: names[index], exact: true })
          .waitFor();
    }
    assert.deepEqual(errors, []);
  },
);
