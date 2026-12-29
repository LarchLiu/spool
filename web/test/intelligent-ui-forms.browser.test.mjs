import assert from "node:assert/strict";
import test from "node:test";
import { mkdirSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { createTestViteServer } from "./vite-fixture.mjs";
import { requireRunTemp } from "../../tools/test-scratch.mjs";

const chrome = process.env.CHROME_BIN;
async function checked(locator, value) {
  await locator
    .page()
    .waitForFunction(
      ({ name, value }) =>
        [...document.querySelectorAll('[role="checkbox"],[role="radio"]')].some(
          (el) =>
            el.textContent.trim() === name &&
            el.getAttribute("aria-checked") === String(value) &&
            !el.closest('[aria-busy="true"]'),
        ),
      { name: (await locator.textContent()).trim(), value },
    );
}
async function inputValue(locator, value) {
  await locator
    .page()
    .waitForFunction(
      ({ label, value }) =>
        [...document.querySelectorAll("input,textarea")].some(
          (el) =>
            document
              .querySelector(`label[for="${el.id}"]`)
              ?.textContent.trim() === label &&
            el.value === value &&
            el.getAttribute("aria-busy") !== "true",
        ),
      {
        label: await locator.evaluate((el) =>
          document.querySelector(`label[for="${el.id}"]`).textContent.trim(),
        ),
        value,
      },
    );
}
async function focusVisible(locator) {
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
  "four form controls work through streaming QuickJS and reconcile bounded drafts, IME, rejects and group semantics",
  { skip: !chrome, timeout: 120000 },
  async (t) => {
    requireRunTemp();
    const server = await createTestViteServer(t, {
      configFile: false,
      root: fileURLToPath(new URL("..", import.meta.url)),
      plugins: [
        {
          name: "iui-forms-fixture",
          configureServer(server) {
            server.middlewares.use((req, res, next) => {
              if (!req.url?.startsWith("/iui-forms")) return next();
              res.setHeader("Content-Type", "text/html");
              res.end(
                '<!doctype html><html><head><meta name="viewport" content="width=device-width,initial-scale=1"></head><body><div id="root"></div><script type="module" src="/test/intelligent-ui-forms-fixture.tsx"></script></body></html>',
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
    const url = server.resolvedUrls.local[0] + "iui-forms";
    const artifacts = fileURLToPath(
      new URL("../../build/artifacts/intelligent-ui-forms/", import.meta.url),
    );
    mkdirSync(artifacts, { recursive: true });
    for (const theme of ["light", "dark"])
      for (const width of [320, 390]) {
        await page.setViewportSize({ width, height: 1100 });
        await page.goto(`${url}?theme=${theme}`);
        const backup = page.getByRole("checkbox", {
          name: "Backup",
          exact: true,
        });
        const audit = page.getByRole("checkbox", {
          name: "Audit",
          exact: true,
        });
        const amount = page.getByRole("spinbutton", {
          name: "Amount",
          exact: true,
        });
        const notes = page.getByRole("textbox", { name: "Notes", exact: true });
        const summary = page.getByRole("radio", {
          name: "Summary",
          exact: true,
        });
        const details = page.getByRole("radio", {
          name: "Details",
          exact: true,
        });
        await backup.waitFor();
        for (const field of [amount, notes]) {
          assert.equal(await field.evaluate(node => {
            const probe = document.createElement("span");
            probe.style.color = "var(--border-strong)"; node.parentElement.append(probe);
            const expected = getComputedStyle(probe).color; probe.remove();
            const style = getComputedStyle(node);
            return style.borderTopColor === expected && style.borderTopWidth === "1px" && style.borderTopStyle === "solid";
          }), true, "IUI 单行、多行输入框使用宿主弹窗的柔和细边框");
        }
        await checked(summary, true);
        const identity = await notes.elementHandle();
        await backup.focus();
        await page.keyboard.press("Space");
        await checked(backup, true);
        await page.keyboard.press("Tab");
        await focusVisible(audit);
        await page.keyboard.press("Space");
        await checked(audit, true);
        assert.equal(
          await page
            .getByRole("group", { name: "Extras", exact: true })
            .getByRole("checkbox")
            .nth(2)
            .isDisabled(),
          true,
        );
        await backup.click();
        await checked(backup, false);
        assert.equal(
          await page
            .getByRole("group", { name: "Extras", exact: true })
            .getByRole("checkbox")
            .nth(2)
            .isDisabled(),
          false,
        );
        await amount.fill("-");
        assert.equal(await amount.inputValue(), "-");
        await amount.press("Enter");
        await inputValue(amount, "5");
        assert.equal(await amount.getAttribute("aria-invalid"), "true");
        await amount.fill("12.75");
        await amount.press("Enter");
        await inputValue(amount, "12.75");
        await amount.press("ArrowUp");
        await inputValue(amount, "13.25");
        await amount.fill("999");
        await amount.press("Tab");
        await inputValue(amount, "100");
        await amount.fill("");
        await amount.press("Enter");
        await inputValue(amount, "");
        await amount.fill("13");
        await amount.press("Enter");
        await inputValue(amount, "");
        assert.ok(await amount.getAttribute("aria-describedby"));
        await amount.fill("1.25e1");
        await amount.press("Enter");
        await inputValue(amount, "12.5");
        await notes.fill("first");
        await notes.press("End");
        await notes.press("Enter");
        await notes.press("a");
        await inputValue(notes, "first\na");
        await page.waitForFunction(() =>
          [...document.querySelectorAll(".iui-root *")].some(
            (el) =>
              el.childElementCount === 0 &&
              el.textContent.startsWith("State:") &&
              JSON.parse(el.textContent.slice(6))[2] === "first\na",
          ),
        );
        await notes.fill("bad");
        await inputValue(notes, "first\na");
        assert.ok(await notes.getAttribute("aria-describedby"));
        await notes.fill("recovered\nnotes");
        await inputValue(notes, "recovered\nnotes");
        await summary.focus();
        await page.keyboard.press("ArrowRight");
        await checked(details, true);
        await focusVisible(details);
        await page.keyboard.press("Home");
        await checked(summary, true);
        await page.keyboard.press("End");
        await checked(details, true);
        await page.keyboard.press("Shift+Tab");
        assert.equal(await notes.evaluate(el => document.activeElement === el && el.matches(":focus-visible")), true);
        assert.equal(await notes.evaluate(el => getComputedStyle(el).outlineStyle), "none", "文本输入保留真实键盘焦点，但不显示额外外框");
        await page.evaluate(() => window.iuiForms.complete());
        await page.getByLabel("Read-only number", { exact: true }).waitFor();
        assert.equal(
          await identity.evaluate(
            (el) => el === document.querySelector("textarea"),
          ),
          true,
        );
        for (const label of ["Read-only number", "Read-only notes"])
          assert.equal(
            await page.getByLabel(label, { exact: true }).isDisabled(),
            true,
          );
        assert.equal(
          await page
            .getByRole("group", { name: "Disabled extras", exact: true })
            .getByRole("checkbox")
            .isDisabled(),
          true,
        );
        assert.equal(
          await page
            .getByRole("radiogroup", { name: "Disabled view", exact: true })
            .getByRole("radio")
            .isDisabled(),
          true,
        );
        const layout = await page.evaluate(() => ({
          overflow:
            document.documentElement.scrollWidth -
            document.documentElement.clientWidth,
          groupFrames: [
            ...document.querySelectorAll(".iui-checkbox-group,.iui-segmented"),
          ].every((el) => parseFloat(getComputedStyle(el).borderTopWidth) > 0),
          optionFrames: [...document.querySelectorAll(".iui-choice")].some(
            (el) => parseFloat(getComputedStyle(el).borderTopWidth) > 0,
          ),
          textHeight: document.querySelector("textarea").getBoundingClientRect()
            .height,
          segmentsInline:
            document
              .querySelector(".iui-segmented")
              ?.firstElementChild.getBoundingClientRect().top ===
            document
              .querySelector(".iui-segmented")
              ?.lastElementChild.getBoundingClientRect().top,
        }));
        assert.equal(layout.overflow, 0);
        assert.equal(layout.groupFrames, true);
        assert.equal(layout.optionFrames, false);
        assert.equal(layout.segmentsInline, true);
        assert.ok(layout.textHeight >= 64 && layout.textHeight <= 320);
        if (width === 390)
          await page.screenshot({
            path: artifacts + theme + ".png",
            fullPage: true,
          });
      }

    // 直接驱动确认协议，观察空值、数组、最新草稿及恢复，避免依赖 Worker 的偶然速度。
    await page.goto(`${url}?mode=direct`);
    const amount = page.getByRole("spinbutton", { name: "Amount" });
    const notes = page.getByRole("textbox", { name: "Notes", exact: true });
    await amount.waitFor();
    await amount.fill("");
    await amount.press("Enter");
    assert.deepEqual(
      await page.evaluate(() => window.iuiForms.calls.at(-1).args),
      [null],
    );
    assert.equal(await amount.inputValue(), "");
    await amount.press("Enter");
    await amount.press("ArrowUp");
    assert.equal(await page.evaluate(() => window.iuiForms.calls.length), 1);
    await page.evaluate(() =>
      window.iuiForms.update({ ack: 1, rejected: [1] }),
    );
    await inputValue(amount, "5");
    assert.ok(await amount.getAttribute("aria-describedby"));
    await amount.fill("9");
    assert.equal(await amount.getAttribute("aria-describedby"), null);
    await amount.press("Escape");
    await inputValue(amount, "5");
    assert.equal(await amount.getAttribute("aria-describedby"), null);
    assert.equal(await page.evaluate(() => window.iuiForms.calls.length), 1);
    const backup = page.getByRole("checkbox", { name: "Backup", exact: true });
    await backup.click();
    await backup.evaluate((el) => {
      el.click();
      el.click();
    });
    assert.equal(await page.evaluate(() => window.iuiForms.calls.length), 2);
    assert.deepEqual(
      await page.evaluate(() => window.iuiForms.calls.at(-1).args),
      [["backup"]],
    );
    await page.evaluate(() => window.iuiForms.update({ ack: 2, dropped: [2] }));
    await checked(backup, false);
    const details = page.getByRole("radio", { name: "Details", exact: true });
    await details.click();
    await details.evaluate((el) => el.click());
    assert.equal(await page.evaluate(() => window.iuiForms.calls.length), 3);
    await page.evaluate(() => window.iuiForms.update({ epoch: 1, ack: 0 }));
    await checked(
      page.getByRole("radio", { name: "Summary", exact: true }),
      true,
    );
    await notes.fill("first");
    await notes.fill("latest\nunsent");
    assert.equal(await page.evaluate(() => window.iuiForms.calls.length), 4);
    await page.evaluate(() =>
      window.iuiForms.update({ ack: 4, notes: "first" }),
    );
    await page.waitForFunction(() => window.iuiForms.calls.length === 5);
    assert.deepEqual(
      await page.evaluate(() => window.iuiForms.calls.at(-1).args),
      ["latest\nunsent"],
    );
    await page.evaluate(() =>
      window.iuiForms.update({ ack: 5, notes: "latest\nunsent" }),
    );
    await inputValue(notes, "latest\nunsent");
    const cdp = await page.context().newCDPSession(page);
    await notes.focus();
    await notes.evaluate((el) => el.select());
    await cdp.send("Input.imeSetComposition", {
      text: "zhongwen",
      selectionStart: 8,
      selectionEnd: 8,
    });
    await page.evaluate(() => window.iuiForms.update({ notes: "sibling" }));
    assert.equal(await notes.inputValue(), "zhongwen");
    assert.equal(await page.evaluate(() => window.iuiForms.calls.length), 5);
    await cdp.send("Input.insertText", { text: "中文" });
    await page.waitForFunction(() => window.iuiForms.calls.length === 6);
    assert.deepEqual(
      await page.evaluate(() => window.iuiForms.calls.at(-1).args),
      ["中文"],
    );
    await page.evaluate(() =>
      window.iuiForms.update({ ack: 6, notes: "中文" }),
    );
    await inputValue(notes, "中文");
    await notes.fill("refused");
    await page.evaluate(() =>
      window.iuiForms.update({ ack: 7, rejected: [1, 7] }),
    );
    await inputValue(notes, "中文");
    assert.ok(await notes.getAttribute("aria-describedby"));
    await page.evaluate(() => window.iuiForms.update({ rejectDispatch: true }));
    await amount.fill("8");
    await amount.press("Enter");
    await inputValue(amount, "5");
    assert.equal(await page.evaluate(() => window.iuiForms.calls.length), 8);

    // 用户编辑长度有界，受控超长值保持原样；数字组字不提前提交。
    await page.goto(`${url}?mode=direct`);
    const boundedNotes = page.getByRole("textbox", {
      name: "Notes",
      exact: true,
    });
    const numeric = page.getByRole("spinbutton", { name: "Amount" });
    await boundedNotes.waitFor();
    await boundedNotes.fill("x".repeat(120));
    assert.equal((await boundedNotes.inputValue()).length, 100);
    assert.deepEqual(
      await page.evaluate(() => window.iuiForms.calls.at(-1).args),
      ["x".repeat(100)],
    );
    await page.evaluate(() =>
      window.iuiForms.update({ ack: 1, notes: "server".repeat(30) }),
    );
    await inputValue(boundedNotes, "server".repeat(30));
    const beforeNumber = await page.evaluate(
      () => window.iuiForms.calls.length,
    );
    await numeric.dispatchEvent("compositionstart", { data: "" });
    await numeric.fill("7.5");
    await numeric.press("Enter");
    assert.equal(
      await page.evaluate(() => window.iuiForms.calls.length),
      beforeNumber,
    );
    await numeric.dispatchEvent("compositionend", { data: "7.5" });
    await numeric.press("Enter");
    await page.waitForFunction(() => window.iuiForms.calls.length === 2);
    assert.deepEqual(
      await page.evaluate(() => window.iuiForms.calls.at(-1).args),
      [7.5],
    );
    await page.evaluate(() => window.iuiForms.update({ epoch: 1, ack: 0 }));
    await inputValue(numeric, "5");
    assert.ok(await numeric.getAttribute("aria-describedby"));
    await boundedNotes.fill("awaiting");
    await page.evaluate(() => window.iuiForms.update({ epoch: 2, ack: 0 }));
    await inputValue(boundedNotes, "server".repeat(30));
    assert.equal(await page.evaluate(() => window.iuiForms.calls.length), 3);

    for (const [locale, names] of [
      ["zh-CN", ["交互复选组", "交互数字输入", "交互多行输入", "交互分段选择"]],
      [
        "ja",
        [
          "インタラクティブなチェックボックスグループ",
          "インタラクティブな数値入力",
          "インタラクティブなテキストエリア",
          "インタラクティブなセグメント選択",
        ],
      ],
    ]) {
      await page.goto(`${url}?locale=${locale}`);
      await page.getByRole("spinbutton", { name: "Amount" }).waitFor();
      await page.evaluate(() => window.iuiForms.complete());
      for (const [index, role] of [
        "group",
        "spinbutton",
        "textbox",
        "radiogroup",
      ].entries())
        await page
          .getByRole(role, { name: names[index], exact: true })
          .waitFor();
      const invalidNumber = page.getByRole("spinbutton", {
        name: "Amount",
        exact: true,
      });
      await invalidNumber.fill("-");
      await invalidNumber.press("Enter");
      const description = await invalidNumber.getAttribute("aria-describedby");
      assert.ok(description);
      assert.equal(
        await page.locator(`[id="${description}"]`).innerText(),
        locale === "zh-CN"
          ? "请输入有限数值，或将此字段留空。"
          : "有限の数値を入力するか、このフィールドを空欄にしてください。",
      );
    }
    assert.deepEqual(errors, []);
  },
);
