import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { mkdir, writeFile } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { requireRunTemp } from "../../../tools/test-scratch.mjs";

requireRunTemp();
const root = fileURLToPath(new URL("../../../", import.meta.url));
const { chromium, webkit } = createRequire(
  path.join(
    process.env.SPOOL_NODE_MODULES || path.join(root, "web/node_modules"),
    "__web_panel__.cjs",
  ),
)("playwright");
const [origin, externalOrigin, username] = process.argv.slice(2);
assert.notEqual(new URL(origin).origin, new URL(externalOrigin).origin);
const output = path.join(root, "build/artifacts/web-panel-production");
const reports = [];
await mkdir(output, { recursive: true });
for (const [engine, type, options] of [
  ["chromium", chromium, { channel: "chrome" }],
  [
    "webkit",
    webkit,
    process.env.WEBKIT_BIN ? { executablePath: process.env.WEBKIT_BIN } : {},
  ],
]) {
  const browser = await type.launch({ headless: true, ...options });
  let page;
  try {
    console.log(`${engine}: opening production workspace`);
    const context = await browser.newContext({
      viewport: { width: 1440, height: 900 },
      serviceWorkers: "block",
    });
    page = await context.newPage();
    const errors = [],
      frameViolations = [];
    page.on("pageerror", (error) => errors.push(String(error)));
    await context.addInitScript(() => {
      if (window !== window.top) return;
      localStorage.setItem(
        "spool.ui-preferences.v1",
        JSON.stringify({ theme: "light", language: "en" }),
      );
      window.webPanelPolicyViolations = [];
      window.addEventListener("securitypolicyviolation", (event) => {
        if (event.effectiveDirective === "frame-src")
          window.webPanelPolicyViolations.push(event.blockedURI);
      });
    });
    const response = await page.goto(origin);
    const policy = response.headers()["content-security-policy"];
    assert.ok(policy, "Exercise the actual workspace Content-Security-Policy");
    await page.locator('input[name="username"]').fill(username);
    await page.locator('input[name="password"]').fill("test-password-2026");
    await page
      .getByRole("button", { name: "Enter workspace", exact: true })
      .click();
    const web = page.getByRole("button", { name: "Web", exact: true });
    await page
      .getByRole("complementary", { name: "Project files", exact: true })
      .waitFor();
    await web.click();
    const address = page.getByRole("textbox", {
      name: "Web address",
      exact: true,
    });
    await address.fill(externalOrigin);
    await address.press("Enter");
    let frame = page.frameLocator(".web-panel-frame");
    await frame
      .getByRole("heading", { name: "External Web panel", exact: true })
      .waitFor();
    await frame.getByText("Workspace isolated", { exact: true }).waitFor();
    await frame
      .getByRole("button", { name: "Change page state", exact: true })
      .click();
    await page
      .getByRole("button", { name: "Project panel", exact: true })
      .click();
    await web.click();
    await frame
      .getByRole("button", { name: "Page state retained", exact: true })
      .waitFor();
    assert.equal(
      await page.getByRole("button", { name: "Refresh page", exact: true }).count(),
      0,
      "The browser panel reopens the submitted address through Go",
    );
    await page
      .getByRole("button", { name: "Go to address", exact: true })
      .click();
    frame = page.frameLocator(".web-panel-frame");
    await frame
      .getByRole("button", { name: "Change page state", exact: true })
      .waitFor();
    if (process.env.SPOOL_WEB_PANEL_EXTERNAL_URL) {
      const externalURL = new URL(process.env.SPOOL_WEB_PANEL_EXTERNAL_URL)
        .href;
      const responsePromise = page.waitForResponse(
        (response) =>
          response.request().isNavigationRequest() &&
          response.url() === externalURL,
      );
      await address.fill(externalURL);
      await address.press("Enter");
      const externalResponse = await responsePromise;
      assert.equal(
        externalResponse.ok(),
        true,
        `Public site returned ${externalResponse.status()}`,
      );
      const publicBody = page
        .frameLocator(".web-panel-frame")
        .locator("body")
        .filter({ hasText: /\S/ });
      await publicBody.waitFor();
      const text = await publicBody.innerText();
      assert.ok(text.trim(), "The public page rendered its content");
      reports.push({
        engine,
        publicURL: externalURL,
        loaded: true,
        text: text.slice(0, 300),
      });
    }
    frameViolations.push(
      ...(await page.evaluate(() => window.webPanelPolicyViolations)),
    );
    assert.deepEqual(
      frameViolations,
      [],
      "Spool's policy must allow external pages",
    );
    await page
      .locator(".file-sidebar")
      .screenshot({ path: path.join(output, `${engine}.png`) });
    await address.fill(`${externalOrigin}/blocked`);
    await address.press("Enter");
    const popupPromise = context.waitForEvent("page");
    await page
      .getByRole("link", { name: "Open in Browser", exact: true })
      .click();
    const popup = await popupPromise;
    await popup
      .getByRole("heading", { name: "External only", exact: true })
      .waitFor();
    await popup.close();
    assert.deepEqual(errors, []);
    reports.push({
      engine,
      policy,
      crossOriginLoaded: true,
      workspaceIsolated: true,
      switchingRetainedState: true,
      addressResubmissionResetState: true,
      externalFallback: true,
    });
    await context.close();
  } catch (error) {
    console.error(
      `${engine}: ${JSON.stringify(await page?.evaluate(() => ({ url: location.href, text: document.body?.innerText.slice(0, 2000) })))}`,
    );
    await page?.screenshot({
      path: path.join(output, `${engine}-failure.png`),
    });
    throw error;
  } finally {
    await browser.close();
  }
}
await writeFile(
  path.join(output, "browser-report.json"),
  JSON.stringify(reports, null, 2) + "\n",
);
console.log(
  "Production workspace loaded cross-origin Web pages in Chromium and WebKit; sandbox, switching, address resubmission and blocked-site fallback passed.",
);
