import assert from "node:assert/strict";
import test from "node:test";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import { readStyles } from "../../tools/read-styles.mjs";

const chrome = process.env.CHROME_BIN;
test("human acceptance binds candidate, preserves retries and isolates chat changes", { skip: !chrome, timeout: 60000 }, async context => {
  requireRunTemp();
  const result = await Bun.build({ entrypoints: ["work-fixture"], target: "browser", plugins: [{ name: "work-fixture", setup(build) {
    build.onResolve({ filter: /\?url&no-inline$/ }, args => ({ path: args.path, namespace: "asset" }));
    build.onLoad({ filter: /.*/, namespace: "asset" }, () => ({ loader: "js", contents: 'export default "/unused";' }));
    build.onResolve({ filter: /^work-fixture$/ }, () => ({ path: "fixture", namespace: "fixture" }));
    build.onLoad({ filter: /.*/, namespace: "fixture" }, () => ({ loader: "tsx", resolveDir: new URL("..", import.meta.url).pathname, contents: `
      import React,{useState} from 'react';import {createRoot} from 'react-dom/client';
      import {WorkAcceptanceControl} from './src/work-acceptance.tsx';import {useRemoteAgents} from './src/remote-agents.tsx';import {translator} from './src/i18n.ts';
      function Fixture(){const [parent,setParent]=useState('parent');window.changeParent=setParent;
        const remote=useRemoteAgents({account:'account',originChat:parent,scope:'project',enabled:true,draft:'',focused:false,disabled:false,onDraft(){},onError(){}});
        return <WorkAcceptanceControl key={remote.contextKey} remote={remote} t={translator('en')}/>;
      }createRoot(document.getElementById('root')).render(<Fixture/>);
    ` }));
  } }] });
  assert.equal(result.success, true, result.logs.map(String).join("\n"));
  const bundle = await result.outputs[0].text(), styles = readStyles(new URL("../src/style.css", import.meta.url));
  const server = Bun.serve({ hostname: "127.0.0.1", port: 0, fetch(request) {
    const path = new URL(request.url).pathname;
    if (path === "/fixture.js") return new Response(bundle, { headers: { "content-type": "text/javascript" } });
    if (path === "/style.css") return new Response(styles, { headers: { "content-type": "text/css" } });
    return new Response('<html><head><meta name="viewport" content="width=device-width, initial-scale=1"><link rel="stylesheet" href="/style.css"></head><body><main id="root"></main><script type="module" src="/fixture.js"></script></body></html>', { headers: { "content-type": "text/html" } });
  } });
  context.after(() => server.stop(true));
  const { chromium } = await import("playwright"), browser = await chromium.launch({ executablePath: chrome, headless: true });
  context.after(() => browser.close());
  for (const ordinary of [false, true]) await context.test(ordinary ? "immutable" : "mutable", async check => {
    const page = await browser.newPage({ locale: "en-US", viewport: { width: 390, height: 844 } });check.after(() => page.close());page.setDefaultTimeout(5000);
    const requests = [], errors = [];page.on("pageerror", error => errors.push(error.message));
    let passed = false, fail = true, decided = false;
    await page.route("**/api/federation/agents", route => route.fulfill({ json: [] }));
    await page.route("**/api/work/acceptance", async route => {
      const input = route.request().postDataJSON();requests.push(input);let output;
      assert.equal(input.origin_chat, "parent");
      if (input.operation === "list") { assert.ok(!("after" in input));output = { items: [{ submission_id: "submitted", item_id: "item", item_revision: 1, request: { candidate_id: "candidate" } }] }; }
      else if (input.operation === "review") output = {
        acceptance_state: decided ? ordinary ? "accepted" : "accepted_unverified" : "pending_acceptance", handed_back: !decided,
        submission: { submission_id: "submitted" },candidate: { candidate_id: "candidate", digest: "exact-digest", immutable: ordinary, identity_verified: ordinary },spec: { goal: "Review artifact", acceptance: "Match the exact candidate" },
        review: { review_version: passed ? "confirmed-version" : "initial-version", current: true, human_eligible: passed, ordinary_eligible: passed && ordinary, verification: passed && ordinary ? "human_confirmed" : "unverified", reasons: [], required_checks: [{ check_id: "smoke", description: "Verify artifact", sources: ["human_confirmed"], status: passed ? "passed" : "missing", confirmed_by: passed ? "real-user" : "" }] },
        confirmations: { items: passed ? [{ confirmation_id: "confirmed", source: "human_confirmed", confirmed_by: "real-user", request: { checks: [{ check_id: "smoke", status: "passed", basis: "Checked this exact candidate" }] } }] : [] },
        decisions: { items: decided ? [{ acceptance_id: "accepted", source: "human_confirmed", decided_by: "real-user", current: true, request: { decision: ordinary ? "accept" : "accept_unverified", reason: "Exact candidate reviewed" } }] : [] },
      };
      else if (input.operation === "confirm_checks") {
        assert.equal(input.submission_id, "submitted");assert.equal(input.review_version, "initial-version");assert.deepEqual(input.checks, [{ check_id: "smoke", status: "passed", basis: "Checked this exact candidate" }]);
        assert.ok(!("source" in input));assert.ok(!("accept_unverified_risk" in input));
        if (fail) { fail = false;await route.fulfill({ status: 409, json: { error: "Temporary failure" } });return; }passed = true;output = { confirmation_id: "confirmed" };
      } else if (input.operation === "decide") {
        assert.equal(input.review_version, "confirmed-version");assert.equal(input.decision, ordinary ? "accept" : "accept_unverified");
        assert.equal("accept_unverified_risk" in input, !ordinary);if (!ordinary) assert.equal(input.accept_unverified_risk, true);
        decided = true;output = { acceptance_id: "accepted" };
      } else throw new Error("Unexpected work operation " + input.operation);
      await route.fulfill({ json: output });
    });
    await page.goto(server.url.href);await page.getByRole("button", { name: "Work acceptance", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "Work acceptance" });await dialog.getByRole("button", { name: "item · 1 · candidate" }).click();
    await dialog.getByText("Pending acceptance", { exact: true }).waitFor();
    await dialog.getByText("The turn ended without completing acceptance. You can take over here; no execution was restarted.", { exact: true }).waitFor();
    assert.equal(await dialog.getByRole("button", { name: "Accept candidate" }).isDisabled(), true);
    await dialog.getByLabel("Check result").selectOption("passed");
    const verification = dialog.getByLabel("Verification basis"), record = dialog.getByRole("button", { name: "Record check confirmation" });
    for (const boundary of ["a".repeat(256), "界".repeat(85) + "a", "😀".repeat(64), "e\u0301".repeat(85) + "a"]) {
      await verification.fill(boundary);assert.equal(await record.isEnabled(), true);await dialog.getByText("0 UTF-8 bytes remaining", { exact: true }).waitFor();
      await verification.fill(boundary + "a");assert.equal(await verification.inputValue(), boundary + "a");assert.equal(await record.isDisabled(), true);
      assert.equal(await verification.getAttribute("aria-invalid"), "true");await dialog.getByRole("alert").getByText("Enter up to 256 UTF-8 bytes.", { exact: true }).waitFor();
    }
    await verification.fill("Checked this exact candidate");
    await dialog.getByRole("button", { name: "Record check confirmation" }).click();await dialog.getByRole("alert").getByText("Temporary failure").waitFor();
    assert.equal(await dialog.getByRole("button", { name: "Accept candidate" }).isDisabled(), true);
    await dialog.getByRole("button", { name: "Record check confirmation" }).click();await dialog.getByText("passed real-user", { exact: true }).waitFor();
    const confirmations = requests.filter(input => input.operation === "confirm_checks");assert.equal(confirmations.length, 2);assert.equal(confirmations[0].request_id, confirmations[1].request_id);
    await dialog.getByText("smoke · passed: Checked this exact candidate", { exact: true }).waitFor();
    await dialog.getByLabel("Decision basis").fill("Exact candidate reviewed");
    if (!ordinary) { assert.equal(await dialog.getByRole("button", { name: "Accept candidate" }).isDisabled(), true);await dialog.getByRole("checkbox").check(); }
    const decision = dialog.getByLabel("Decision basis"), accept = dialog.getByRole("button", { name: "Accept candidate" }), reject = dialog.getByRole("button", { name: "Request rework" });
    for (const boundary of ["a".repeat(512), "界".repeat(170) + "ab", "😀".repeat(128), "e\u0301".repeat(170) + "ab"]) {
      await decision.fill(boundary);assert.equal(await accept.isEnabled(), true);assert.equal(await reject.isEnabled(), true);
      await decision.fill(boundary + "a");assert.equal(await decision.inputValue(), boundary + "a");assert.equal(await accept.isDisabled(), true);assert.equal(await reject.isDisabled(), true);
      assert.equal(await decision.getAttribute("aria-invalid"), "true");await dialog.getByRole("alert").getByText("Enter up to 512 UTF-8 bytes.", { exact: true }).waitFor();
    }
    await decision.fill("Exact candidate reviewed");
    const bounds = await dialog.boundingBox();assert.ok(bounds.x >= -1 && bounds.x + bounds.width <= 391, "dialog fits a mobile viewport");
    await dialog.getByRole("button", { name: "Accept candidate" }).click();await dialog.getByText(/^(accept|accept_unverified) · human_confirmed · real-user/).waitFor();
    await page.evaluate(() => window.changeParent("another-parent"));await dialog.waitFor({ state: "detached" });assert.deepEqual(errors, []);
  });
  await context.test("failures remain reportable and only complete started checks are submitted", async check => {
    const page = await browser.newPage({ locale: "en-US" });check.after(() => page.close());page.setDefaultTimeout(5000);
    const checks = [
      { check_id: "smoke", description: "Previously passed", sources: ["human_confirmed"], status: "passed" },
      { check_id: "automated", description: "Automated only", sources: ["host_verified"], status: "passed" },
      { check_id: "partial", description: "Partial check", sources: ["human_confirmed"], status: "missing" },
      { check_id: "untouched", description: "Untouched check", sources: ["human_confirmed"], status: "missing" },
    ];
    const confirmations = [];
    await page.route("**/api/federation/agents", route => route.fulfill({ json: [] }));
    await page.route("**/api/work/acceptance", async route => {
      const input = route.request().postDataJSON();let output;
      if (input.operation === "list") output = { items: [{ submission_id: "submitted", item_id: "item", item_revision: 1, request: { candidate_id: "candidate" } }] };
      else if (input.operation === "review") output = { submission: { submission_id: "submitted" }, candidate: { candidate_id: "candidate" }, spec: { goal: "Check subset", acceptance: "Exact candidate" }, review: { review_version: "version", current: true, human_eligible: false, ordinary_eligible: false, reasons: [], required_checks: checks }, confirmations: { items: [] }, decisions: { items: [] } };
      else if (input.operation === "confirm_checks") { confirmations.push(input);for (const confirmed of input.checks) checks.find(check => check.check_id === confirmed.check_id).status = confirmed.status;output = {}; }
      else throw new Error("Unexpected work operation " + input.operation);
      await route.fulfill({ json: output });
    });
    await page.goto(server.url.href);await page.getByRole("button", { name: "Work acceptance", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "Work acceptance" });await dialog.getByRole("button", { name: "item · 1 · candidate" }).click();
    const fields = dialog.getByRole("group"), record = dialog.getByRole("button", { name: "Record check confirmation" });
    assert.equal(await record.isDisabled(), true);
    assert.deepEqual(await fields.nth(1).getByLabel("Check result").locator("option").evaluateAll(options => options.map(option => option.value)), ["", "failed"]);
    for (const index of [0, 1]) { await fields.nth(index).getByLabel("Check result").selectOption("failed");await fields.nth(index).getByLabel("Verification basis").fill("Failure against exact candidate"); }
    assert.equal(await record.isEnabled(), true);
    const partial = fields.nth(2);
    await partial.getByLabel("Verification basis").fill("Started basis");assert.equal(await record.isDisabled(), true);
    await partial.getByLabel("Verification basis").fill("");await partial.getByLabel("Check result").selectOption("passed");assert.equal(await record.isDisabled(), true);
    await partial.getByLabel("Verification basis").fill("   ");assert.equal(await record.isDisabled(), true);
    await partial.getByLabel("Check result").selectOption("");await partial.getByLabel("Verification basis").fill("");assert.equal(await record.isEnabled(), true);
    await record.click();await fields.nth(0).getByText("failed", { exact: true }).waitFor();
    assert.equal(confirmations.length, 1);assert.deepEqual(confirmations[0].checks, ["smoke", "automated"].map(check_id => ({ check_id, status: "failed", basis: "Failure against exact candidate" })));
    await fields.nth(2).getByText("missing", { exact: true }).waitFor();await fields.nth(3).getByText("missing", { exact: true }).waitFor();
  });
});
