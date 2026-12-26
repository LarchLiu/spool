import assert from "node:assert/strict";
import test from "node:test";
import { mkdir, writeFile } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { createTestViteServer } from "./vite-fixture.mjs";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import fixtures from "../../ui/typography-fixtures.json" with { type: "json" };

const chrome = process.env.CHROME_BIN;
const configFile = fileURLToPath(
  new URL("../typography-preview.config.mjs", import.meta.url),
);
const artifacts = fileURLToPath(
  new URL("../../build/artifacts/typography-p0/", import.meta.url),
);

test(
  "P0：生产组件的三语言、双主题、三宽度基线与本页候选实验",
  { skip: !chrome, timeout: 240000 },
  async (t) => {
    requireRunTemp();
    const server = await createTestViteServer(t, {
      configFile,
      server: { port: 0, strictPort: false },
    });
    await server.listen();
    const url = `${server.resolvedUrls.local[0]}dev/typography`;
    const browser = await chromium.launch({
      executablePath: chrome,
      headless: true,
    });
    await mkdir(artifacts, { recursive: true });
    const page = await browser.newPage({
      viewport: { width: 1280, height: 900 },
    });
    t.after(async () => {
      try {
        await page.screenshot({
          path: `${artifacts}/last-page.png`,
          fullPage: true,
        });
        await writeFile(
          `${artifacts}/browser-diagnostics.json`,
          JSON.stringify(
            {
              errors,
              unexpectedRequests,
              body: (await page.locator("body").innerText()).slice(0, 12000),
            },
            null,
            2,
          ) + "\n",
        );
      } finally {
        await browser.close();
      }
    });
    page.setDefaultTimeout(20000);
    await page.addInitScript(() => {
      // 仅测试的全新 profile：保留底层引用，证明真实存储不被生产子组件触碰。
      window.nativeTypographyStorage = {
        local: localStorage,
        session: sessionStorage,
      };
      localStorage.setItem(
        "spool.ui-preferences.v1",
        "synthetic-preference-sentinel",
      );
    });
    const errors = [];
    const unexpectedRequests = [];
    page.on("pageerror", (error) => errors.push(error.message));
    page.on("request", (request) => {
      const target = new URL(request.url());
      if (
        target.origin !== new URL(url).origin &&
        !["data:", "blob:"].includes(target.protocol)
      )
        unexpectedRequests.push(request.url());
      if (
        target.pathname.startsWith("/api/") &&
        ![
          "/api/profiles",
          "/api/project-plugins/typography-preview/kanban",
        ].includes(target.pathname)
      )
        unexpectedRequests.push(target.pathname);
      if (request.method() !== "GET")
        unexpectedRequests.push(`${request.method()} ${target.pathname}`);
    });
    const reports = [];
    for (const locale of ["zh-CN", "en", "ja"]) {
      for (const theme of ["light", "dark"]) {
        for (const width of [320, 768, 1280]) {
          await page.setViewportSize({ width, height: 900 });
          await page.goto(`${url}?locale=${locale}&theme=${theme}`);
          await page
            .locator('[data-typography="iui"]')
            .scrollIntoViewIfNeeded();
          await page
            .locator('[data-typography="iui"] .iui-card-title')
            .waitFor();
          await page.locator(".wiki-article").waitFor();
          await page.locator(".tf-column").first().waitFor();
          await page
            .locator('[data-typography="diff"]')
            .scrollIntoViewIfNeeded();
          await page.waitForFunction(() =>
            [...document.querySelectorAll('[data-typography="diff"] *')].some(
              (el) => el.shadowRoot?.querySelector("pre"),
            ),
          );
          await page.evaluate(() => document.fonts.ready);
          // IUI 在屏外会按生产策略卸载；截图和测量必须在实际挂载后采集。
          await page
            .locator('[data-typography="iui"]')
            .scrollIntoViewIfNeeded();
          await page
            .locator('[data-typography="iui"] .iui-card-title')
            .waitFor();
          // 等两个真实布局帧，而不是固定时间等待；基线不依赖账号或业务服务。
          await page.evaluate(
            () =>
              new Promise((resolve) =>
                requestAnimationFrame(() => requestAnimationFrame(resolve)),
              ),
          );
          const report = await page.evaluate(() =>
            window.spoolTypographyPreview.measure(),
          );
          assert.equal(report.configuration, "baseline");
          assert.deepEqual(report.fixture, {
            version: 1,
            timestamp: "2026-12-26T08:00:00Z",
          });
          assert.equal(
            report.measurements.find((value) => value.id === "assistant")
              .fontSize,
            "14px",
          );
          assert.equal(
            report.measurements.find((value) => value.id === "assistant")
              .lineHeight,
            "25.9px",
          );
          assert.equal(
            report.measurements.find(
              (value) =>
                value.id.startsWith("composer/") &&
                value.id.endsWith(":textarea"),
            )?.fontSize,
            width === 320 ? "16px" : "14px",
          );
          assert.ok(
            report.measurements.some((value) => value.shadowDOM),
            "测量第三方 Shadow DOM，而非只读取宿主字号",
          );
          assert.ok(
            report.measurements.some(
              (value) =>
                value.id.startsWith("assistant/") && value.textLineTops > 1,
            ),
          );
          assert.equal(report.reading.anchorId, "user-1");
          assert.ok(
            report.measurements.some(
              (value) =>
                value.id.startsWith("iui/") && value.id.endsWith(":input"),
            ),
            "IUI 必须采到真实表单，不能以屏外占位符作为基线",
          );
          reports.push(report);
          await page.screenshot({
            path: `${artifacts}/${locale}-${theme}-${width}-baseline.png`,
            fullPage: true,
          });
        }
      }
    }

    await page.goto(`${url}?locale=zh-CN&theme=light`);
    await page.locator('[data-typography="iui"]').scrollIntoViewIfNeeded();
    await page.locator('[data-typography="iui"] .iui-card-title').waitFor();
    const editor = page.getByRole("textbox", {
      name: "合成多行草稿",
      exact: true,
    });
    await editor.fill("P0 未提交草稿\n保留同一个输入节点与选区");
    await editor.evaluate((el) => {
      window.originalTypographyEditor = el;
      el.setSelectionRange(3, 7);
    });
    const iuiNote = page
      .getByRole("textbox", {
        name: fixtures.samples["zh-CN"].note,
        exact: true,
      })
      .last();
    await iuiNote.fill("P0 本页 IUI 草稿");
    await page.getByLabel("配置", { exact: true }).selectOption("candidate");
    const sizes = [];
    for (const mode of ["small", "normal", "large"]) {
      await page.getByLabel("实验字号", { exact: true }).selectOption(mode);
      sizes.push(
        await page
          .locator('[data-typography="assistant"]')
          .evaluate((el) => getComputedStyle(el).fontSize),
      );
    }
    assert.deepEqual(sizes, ["14px", "15px", "18px"]);
    assert.equal(
      await editor.inputValue(),
      "P0 未提交草稿\n保留同一个输入节点与选区",
    );
    assert.equal(
      await editor.evaluate((el) => el === window.originalTypographyEditor),
      true,
    );
    assert.deepEqual(
      await editor.evaluate((el) => [el.selectionStart, el.selectionEnd]),
      [3, 7],
    );
    assert.equal(await iuiNote.inputValue(), "P0 本页 IUI 草稿");
    assert.deepEqual(
      await page.evaluate(() => ({
        local: { ...window.nativeTypographyStorage.local },
        session: { ...window.nativeTypographyStorage.session },
      })),
      {
        local: { "spool.ui-preferences.v1": "synthetic-preference-sentinel" },
        session: {},
      },
    );
    assert.equal(
      await page.evaluate(() =>
        localStorage.getItem("spool.ui-preferences.v1"),
      ),
      null,
      "预览不读取浏览器的设备偏好",
    );
    await page
      .getByRole("button", { name: "记录布局测量", exact: true })
      .click();
    assert.match(
      await page.locator(".tp-report").textContent(),
      /"configuration": "candidate"/,
    );
    await page.locator('[data-typography="iui"]').scrollIntoViewIfNeeded();
    await page.locator('[data-typography="iui"] .iui-card-title').waitFor();
    await page.screenshot({
      path: `${artifacts}/zh-CN-light-1280-large-candidate.png`,
      fullPage: true,
    });
    reports.push(
      await page.evaluate(() => window.spoolTypographyPreview.measure()),
    );
    // P0 只记录现有裁切/滚动，不把既有低对比度或八行折叠误判成迁移回归。
    await writeFile(
      `${artifacts}/measurements.json`,
      JSON.stringify({ reports, errors, unexpectedRequests }, null, 2) + "\n",
    );
    assert.deepEqual(errors, []);
    assert.deepEqual(unexpectedRequests, []);
    const denied = await fetch(new URL("/api/preferences", url), {
      method: "POST",
      body: "{}",
    });
    assert.equal(denied.status, 403);
    const productionPage = await fetch(new URL("/index.html", url));
    assert.equal(productionPage.status, 404);
  },
);
