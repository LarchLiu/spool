import assert from "node:assert/strict";
import test from "node:test";
import { mkdir } from "node:fs/promises";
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
      import {WorkAcceptanceControl} from './src/work-acceptance.tsx';import {RemoteCalls,useRemoteAgents} from './src/remote-agents.tsx';import {translator} from './src/i18n.ts';
      function Fixture(){const [parent,setParent]=useState('parent'),[scope,setScope]=useState('project'),[readOnly,setReadOnly]=useState(false);window.changeParent=setParent;window.changeServer=setScope;window.setReadOnly=setReadOnly;
        const remote=useRemoteAgents({account:'account',originChat:parent,scope,enabled:true,draft:'',focused:false,disabled:readOnly,onDraft(){},onError(){}});
        return <><RemoteCalls remote={remote} readOnly={readOnly} t={translator(new URLSearchParams(location.search).get('locale')||'en')} onError={error=>window.navigationError=String(error)} onContext={value=>window.usedContext=value} onOpenChat={chat=>window.openedChat=chat.id}/><WorkAcceptanceControl key={remote.contextKey} remote={remote} readOnly={readOnly} t={translator(new URLSearchParams(location.search).get('locale')||'en')} onError={error=>window.navigationError=String(error)} onContext={value=>window.usedContext=value} onOpenChat={chat=>window.openedChat=chat.id}/></>;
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
  for (const mode of ["mutable", "immutable", "remote"]) await context.test(mode, async check => {
    const ordinary = mode === "immutable", remote = mode === "remote", immutable = ordinary || remote;
    const page = await browser.newPage({ locale: "en-US", viewport: { width: 390, height: 844 } });check.after(() => page.close());page.setDefaultTimeout(5000);
    const requests = [], errors = [];page.on("pageerror", error => errors.push(error.message));
    let passed = false, fail = true, decided = false;
    const candidate = { candidate_id: "candidate", immutable, identity_verified: ordinary, head: "a".repeat(40), file_count: 0,
      request: { kind: immutable ? "git_commit" : "git_worktree", ...(remote ? { execution: { server: "remote-server" } } : {}) }, [immutable ? "tree" : "digest"]: "b".repeat(64),
      ...(remote ? { remote: { share_id: "remote-share", share_revision: 1, snapshot_digest: "c".repeat(64) } } : {}) };
    if (!ordinary) await page.addInitScript(() => Object.defineProperty(crypto, "randomUUID", { value: undefined }));
    await page.route("**/api/federation/agents", route => route.fulfill({ json: [] }));
    await page.route("**/api/work/acceptance", async route => {
      const input = route.request().postDataJSON();requests.push(input);let output;
      assert.equal(input.origin_chat, "parent");
      if (input.operation === "list") { assert.ok(!("after" in input));output = { items: [{ submission_id: "submitted", item_id: "item", item_revision: 1, request: { candidate_id: "candidate" } }] }; }
      else if (input.operation === "review") output = {
        acceptance_state: decided ? ordinary ? "accepted" : "accepted_unverified" : "pending_acceptance", handed_back: !decided,
        submission: { submission_id: "submitted" }, candidate, spec: { goal: "Review artifact", acceptance: "Match the exact candidate" },
        review: { review_version: passed ? "confirmed-version" : "initial-version", current: true, human_eligible: passed, ordinary_eligible: passed && ordinary, verification: passed && ordinary ? "human_confirmed" : "unverified", reasons: [], required_checks: [{ check_id: "smoke", description: "Verify artifact", sources: ["human_confirmed"], status: passed ? "passed" : "missing", confirmed_by: passed ? "real-user" : "" }] },
        confirmations: { items: passed ? [{ confirmation_id: "confirmed", source: "human_confirmed", confirmed_by: "real-user", request: { checks: [{ check_id: "smoke", status: "passed", basis: "Checked this exact candidate" }] } }] : [] },
        ...(remote ? { check_reads: { items: [{ check_read_id: "first-read", tool_id: "remote-check", source: "agent_observed", verification: "unverified", reported_status: "completed", reported_exit_code: 0, fingerprint: "d".repeat(64), read_by: "actual-reader", read_agent: "codex", read_turn: "parent-turn", execution: { server: "remote-server", task_id: "remote-task", turn_id: "remote-turn" }, source_agent: "codex", source_chat: "remote-chat", source_session: "native-session", source_turn: "native-turn", remote: candidate.remote }], next: 4 } } : {}),
        ...(remote ? { reworks: { items: [{ rework_id: "remote-rework", state: decided ? "accepted_unverified" : "pending_acceptance", resolved: decided, replacement_recorded: true,
          target: { server: "remote-server", task_id: "new-task", turn_id: "new-turn" }, cause: { acceptance_id: "rejection", candidate_id: "old-candidate", execution: { server: "remote-server", task_id: "old-task", turn_id: "old-turn" }, reason: "Correct original rejection", source: "human_confirmed", decided_by: "real-user", required_checks: [] } }] } } : {}),
        decisions: { items: decided ? [{ acceptance_id: "accepted", source: "human_confirmed", decided_by: "real-user", current: true, request: { decision: ordinary ? "accept" : "accept_unverified", reason: "Exact candidate reviewed" } }] : [] },
      };
      else if (input.operation === "check_reads") {
        assert.equal(input.after, 4);assert.equal(input.submission_id, "submitted");assert.ok(!("request_id" in input));
        output = { items: [{ check_read_id: "second-read", tool_id: "remote-check", source: "agent_observed", verification: "unverified", reported_status: "completed", fingerprint: "e".repeat(64), read_by: "actual-reader", read_agent: "codex", read_turn: "parent-turn", execution: { server: "remote-server", task_id: "remote-task", turn_id: "remote-turn" }, source_agent: "codex", source_chat: "remote-chat" }] };
      }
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
    for (const line of [`Candidate: candidate · ${immutable ? "Git commit" : "Git worktree"}`, `HEAD: ${candidate.head}`,
      immutable ? `Git tree: ${candidate.tree}` : `Digest: ${candidate.digest}`]) await dialog.getByText(line, { exact: true }).waitFor();
    if (remote) for (const line of ["Server: remote-server", "Work share: remote-share · 1", `Snapshot digest: ${candidate.remote.snapshot_digest}`,
      "Remote identity alone does not verify checks. Source-host checks must verify the exact immutable inputs."]) await dialog.getByText(line, { exact: true }).first().waitFor();
    if (remote) {
      for (const line of ["Native check read receipts", "Native output reads do not verify this candidate or satisfy required checks.", "remote-check · completed · agent_observed · Unverified · first-read", "Observed by actual-reader · codex · parent-turn", "Server: remote-server · remote-task · remote-turn", "codex · remote-chat · native-session · native-turn", "Exit code: 0"]) await dialog.getByText(line, { exact: true }).waitFor();
      await dialog.getByRole("button", { name: "Load more · Native check read receipts", exact: true }).click();
      await dialog.getByText("remote-check · completed · agent_observed · Unverified · second-read", { exact: true }).waitFor();
    }
    if (remote) for (const line of ["Rework remains unresolved · remote-rework", "Rejected execution: remote-server · old-task · old-turn", "Replacement execution · Server: remote-server", "Replacement execution: new-task · new-turn"]) await dialog.getByText(line, { exact: true }).waitFor();
    assert.equal(await dialog.getByText("File count: 0", { exact: true }).count(), immutable ? 0 : 1);
    assert.ok(await dialog.locator(".remote-calls-body").evaluate(el => el.scrollWidth <= el.clientWidth + 1));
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
    if (remote) await dialog.getByText("Rework accepted · remote-rework", { exact: true }).waitFor();
    const decisionID = requests.find(input => input.operation === "decide").request_id;
    for (const id of [confirmations[0].request_id, decisionID]) assert.match(id, /^[a-zA-Z0-9_][a-zA-Z0-9_-]{7,127}$/);
    assert.notEqual(decisionID, confirmations[0].request_id);
    await page.evaluate(() => window.changeParent("another-parent"));await dialog.waitFor({ state: "detached" });assert.deepEqual(errors, []);
  });
  await context.test("server overview preserves all stages, concurrent actions, risk and incomplete facts without duplicate pages", async check => {
    const page = await browser.newPage({ locale: "en-US", viewport: { width: 390, height: 844 } }); check.after(() => page.close()); page.setDefaultTimeout(5000);
    const stages = ["cleanup_unconfirmed", "delivery_failed", "awaiting_approval", "awaiting_answer", "parent_reviewing", "awaiting_review", "rework_required", "failed", "blocked", "unreachable", "stopped", "working", "queued", "waiting", "unassigned", "done", "no_work", "unknown"];
    const labels = ["Stop unconfirmed", "Delivery failed", "Awaiting approval", "Awaiting answer", "Parent agent reviewing", "Awaiting acceptance review", "Rework required", "Failed", "Blocked", "Execution status unverified", "Stopped", "Working", "Queued", "Waiting for a confirmed condition", "Unassigned", "Done", "No work confirmed", "Unknown"];
    const calls = []; let failRefresh = false;
    const parallel = { work_id: "work-0", spec_revision: 3, goal: "Parallel work", primary_stage: stages[0], facts_version: "facts-one", complete: true,
      counters: { total_items: 3, required_items: 3, awaiting_approval: 1, failed: 1, unverified: 1, required_actions: 5 },
      required_actions: [{ kind: "awaiting_approval", owner: "user", item_id: "approval-item", server: "missing-server", task_id: "approval-task", turn_id: "approval-turn", attention_id: "precise-attention" },
        { kind: "awaiting_review", owner: "parent_agent", item_id: "review-item", submission_id: "submitted" }, { kind: "failed", owner: "worker", item_id: "failed-item" }, { kind: "replan", owner: "parent_agent" }, { kind: "take_over", owner: "user" }],
      items: [{ item_id: "review-item", item_revision: 2, deliverable: "Current candidate", required: true, stage: "awaiting_review", submission_id: "submitted", candidate_id: "candidate" }, { item_id: "optional-item", item_revision: 1, deliverable: "Optional appendix", required: false, stage: "working" }] };
    await page.route("**/api/federation/agents", route => route.fulfill({ json: [] }));
    await page.route("**/api/work/acceptance", route => {
      const input = route.request().postDataJSON(); calls.push(input); assert.equal(input.origin_chat, "parent"); assert.ok(!("request_id" in input));
      if (input.operation === "list") return route.fulfill({ json: input.after ? { items: [{ submission_id: "submitted", item_id: "item", item_revision: 1, request: { candidate_id: "candidate" } }] } : { work_overview: true, items: [{ submission_id: "submitted", item_id: "item", item_revision: 1, request: { candidate_id: "candidate" } }], next: 40 } });
      if (input.operation === "review") return route.fulfill({ json: { submission: { submission_id: "submitted" }, candidate: { candidate_id: "candidate" }, spec: { goal: "Candidate evidence", acceptance: "Exact candidate" }, review: { review_version: "version", current: true, verification: "unverified", required_checks: [], reasons: [] }, decisions: { items: [] } } });
      assert.equal(input.operation, "overview"); assert.deepEqual(Object.keys(input).sort(), input.after ? ["after", "operation", "origin_chat"] : ["operation", "origin_chat"]);
      if (failRefresh && !input.after) { failRefresh = false; return route.fulfill({ status: 503, json: { error: "Facts unavailable" } }); }
      const cursor = input.after ?? 0, index = Math.max(0, cursor - 1);
      const work = index === 0 ? parallel : { ...parallel, work_id: "work-" + index, goal: "Work " + index, primary_stage: stages[index], complete: index !== 15, required_actions: [], counters: { total_items: 1, required_items: 1, unverified: index === 15 ? 1 : 0 }, items: [{ item_id: "item-" + index, item_revision: 1, deliverable: "Server item", required: true, stage: "working" }] };
      return route.fulfill({ json: { items: [work], ...(cursor < stages.length ? { next: cursor + 1 } : {}) } });
    });
    await page.goto(server.url.href); await page.getByRole("button", { name: "Work acceptance", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "Work acceptance" }), overview = dialog.getByRole("region", { name: "Work overview" });
    const first = overview.getByRole("article", { name: "Parallel work" });
    await first.getByText("Primary stage: Stop unconfirmed", { exact: true }).waitFor();
    for (const line of ["Facts version: facts-one", "Awaiting approval: 1", "Failed: 1", "Unverified: 1", "Awaiting approval · Responsible party: User", "Awaiting acceptance review · Responsible party: Parent agent", "Failed · Responsible party: Worker", "Replan required · Responsible party: Parent agent", "User takeover required · Responsible party: User", "Unverified candidates remain marked, including those accepted with an explicit risk exception."]) await first.getByText(line, { exact: true }).waitFor();
    assert.ok((await first.innerText()).includes("attention_id=precise-attention")); assert.equal(await first.getByRole("button", { name: "Open execution details" }).count(), 0);
    await first.getByRole("button", { name: "Review candidate" }).first().click(); await dialog.getByRole("heading", { name: "Candidate evidence" }).waitFor();
    await dialog.getByRole("button", { name: "Back", exact: true }).click();
    await dialog.getByRole("button", { name: "Load more", exact: true }).click();
    assert.equal(await dialog.getByRole("button", { name: "item · 1 · candidate", exact: true }).count(), 1);
    assert.equal(calls.filter(input => input.operation === "overview").length, 1, "candidate pagination does not re-fetch overview");
    for (let cursor = 1; cursor <= stages.length; cursor++) {
      await overview.getByRole("button", { name: "Load more · Work overview", exact: true }).click();
      await overview.getByText("Primary stage: " + labels[Math.max(0, cursor - 1)], { exact: true }).waitFor();
      assert.equal(await first.count(), 1, "repeated work page is not rendered twice");
    }
    assert.equal(await overview.getByRole("article").count(), 18);
    const incomplete = overview.getByRole("article", { name: "Work 15", exact: true });
    await incomplete.getByText("Primary stage: Done", { exact: true }).waitFor();
    await incomplete.getByText("Incomplete work overview. Some facts could not be read; completion is not verified.", { exact: true }).waitFor();
    assert.ok(await dialog.locator(".remote-calls-body").evaluate(el => el.scrollWidth <= el.clientWidth + 1));
    failRefresh = true; await overview.getByRole("button", { name: "Refresh" }).click(); await dialog.getByRole("alert").getByText("Facts unavailable").waitFor();
    await overview.getByText("Work overview unavailable. Refresh to retry; completion is not verified.").waitFor(); assert.equal(await overview.getByRole("article").count(), 0);
    await overview.getByRole("button", { name: "Refresh" }).click(); await first.waitFor(); assert.equal(await overview.getByRole("article").count(), 1);
    assert.ok(calls.every(input => ["list", "overview", "review"].includes(input.operation)), "references never fabricate delegation or completion writes");
  });
  await context.test("overview localizes three languages and opens only the referenced execution", async check => {
    for (const [locale, acceptance, overviewTitle, stage, owner, open] of [["en", "Work acceptance", "Work overview", "Awaiting answer", "Worker", "Open execution details"], ["zh-CN", "工作验收", "工作总览", "待答复", "Worker", "打开执行详情"], ["ja", "作業の検収", "作業の概要", "回答待ち", "Worker", "実行の詳細を開く"]]) {
      const page = await browser.newPage({ locale: locale === "en" ? "en-US" : locale === "ja" ? "ja-JP" : locale }); page.setDefaultTimeout(5000);
      try {
        const task = { task_id: "linked-task", turn_id: "exact-turn", conversation_id: "child", project_id: "target", project_name: "Project", agent: "codex", status: "completed", text: "Exact execution evidence" };
        await page.route("**/api/federation/agents", route => { const input = route.request().postDataJSON(); assert.ok(["servers", "calls"].includes(input.operation)); return route.fulfill({ json: input.operation === "calls" ? [{ server: "local", task }, { server: "local", history_only: true, task: { ...task, turn_id: "other-turn", text: "Other execution evidence" } }] : [] }); });
        await page.route("**/api/work/acceptance", route => {
          const input = route.request().postDataJSON(); assert.equal(input.origin_chat, "parent");
          if (input.operation === "list") return route.fulfill({ json: { items: [], work_overview: true } });
          assert.equal(input.operation, "overview");
          return route.fulfill({ json: { items: [{ work_id: "linked-work", spec_revision: 1, goal: "Linked work", primary_stage: "awaiting_answer", facts_version: "facts", complete: true, counters: { awaiting_answer: 1 }, required_actions: [{ kind: "awaiting_answer", owner: "worker", server: "local", task_id: "linked-task", turn_id: "exact-turn", attention_id: "question" }], items: [] }] } });
        });
        await page.goto(server.url.href + "?locale=" + locale); await page.getByRole("button", { name: acceptance, exact: true }).click();
        const overview = page.getByRole("region", { name: overviewTitle }); await overview.getByText(new RegExp(stage)).first().waitFor();
        assert.ok((await overview.innerText()).includes(owner)); await overview.getByRole("button", { name: open, exact: true }).click();
        const details = page.getByRole("dialog").filter({ hasText: "Exact execution evidence" }); await details.getByText("Exact execution evidence", { exact: true }).waitFor();
        assert.equal(await details.getByText("Other execution evidence", { exact: true }).count(), 0);
        await page.keyboard.press("Escape");
        await page.getByText("Exact execution evidence", { exact: true }).waitFor({ state: "detached" });
        assert.equal(await page.getByRole("dialog", { name: acceptance, exact: true }).isVisible(), true);
        assert.equal(await overview.isVisible(), true);
      } finally { await page.close(); }
    }
  });
  // 复用同一浏览器和服务；所有恢复只走冻结 HTTP 契约，不调用真实模型。
  const recoveryDetails = () => ({
    overview: { work_id: "recover-work", spec_revision: 3, goal: "Interrupted work", primary_stage: "cleanup_unconfirmed", facts_version: "facts", complete: true, counters: { done: 1, unassigned: 1, cleanup_unconfirmed: 1 }, required_actions: [], items: [] },
    spec: { goal: "Interrupted work", scope: "Only the current target", acceptance: "Exact candidate checks", constraints: "Keep task-specific review constraints", required_checks: [{ check_id: "quality", description: "Check exact candidate", sources: ["human_confirmed"] }] },
    lifecycle: { state: "active", version: 1 }, recovery_version: "recovery-one", complete: true, can_continue: false, can_pause: true, can_end: true, can_check: true, can_save_answer: true, read_only_reason: "execution_unverified",
    remaining: [{ item_id: "remaining", item_revision: 2, deliverable: "Remaining artifact", server: "local", project_id: "target", agent: "codex", workspace_id: "isolated" }],
    retained: [{ item_id: "accepted-item", submission_id: "submitted", candidate_id: "candidate", state: "accepted", verification: "human_confirmed" }],
    blockers: [{ kind: "cleanup_unconfirmed", owner: "user", item_id: "remaining", server: "local", task_id: "original-task", turn_id: "exact-turn" }, { kind: "unknown", owner: "user", server: "missing-host", task_id: "unrelated-task", turn_id: "other-turn" }],
    questions: [{ attention_id: "question", item_id: "remaining", item_revision: 2, server: "local", task_id: "original-task", turn_id: "exact-turn", question: "Clarify the target", state: "awaiting_parent" }, { attention_id: "choice", item_id: "remaining", item_revision: 2, question: "Choose an input", options: ["Keep original", "Use updated"], state: "awaiting_parent" }],
  });
  await context.test("recovery negotiation requires a real Boolean true on the first list page", async check => {
    for (const feature of [undefined, false, "true", 1]) {
      const page = await browser.newPage({ locale: "en-US" }); page.setDefaultTimeout(5000);
      try {
        const requests = []; await page.route("**/api/federation/agents", route => route.fulfill({ json: [] }));
        await page.route("**/api/work/acceptance", route => {
          const input = route.request().postDataJSON(); requests.push(input);
          assert.ok(["list", "overview"].includes(input.operation));
          return route.fulfill({ json: input.operation === "list" ? { items: [], work_overview: true, ...(feature === undefined ? {} : { work_recovery: feature }) } : { items: [recoveryDetails().overview] } });
        });
        await page.goto(server.url.href); await page.getByRole("button", { name: "Work acceptance", exact: true }).click();
        const dialog = page.getByRole("dialog", { name: "Work acceptance" }); await dialog.getByRole("heading", { name: "Interrupted work" }).waitFor();
        assert.equal(await dialog.getByRole("button", { name: "Work details", exact: true }).count(), 0);
        assert.deepEqual(requests.map(input => input.operation), ["list", "overview"]);
      } finally { await page.close(); }
    }
  });
  await context.test("details refresh resolves the current revision across overview pages without replaying mutations", async check => {
    const page = await browser.newPage({ locale: "en-US" }); check.after(() => page.close()); page.setDefaultTimeout(5000);
    const requests = [], details = recoveryDetails(); let revised = false;
    await page.route("**/api/federation/agents", route => route.fulfill({ json: [] }));
    await page.route("**/api/work/acceptance", route => {
      const input = route.request().postDataJSON(); requests.push(input); assert.equal(input.origin_chat, "parent"); assert.ok(!("request_id" in input));
      if (input.operation === "list") return route.fulfill({ json: { items: [], work_overview: true, work_recovery: true } });
      if (input.operation === "overview") return route.fulfill({ json: revised && !input.after ? { items: [{ ...details.overview, work_id: "unrelated-work" }], next: 40 } : { items: [details.overview] } });
      assert.equal(input.operation, "details"); assert.equal(input.spec_revision, details.overview.spec_revision); return route.fulfill({ json: details });
    });
    await page.goto(server.url.href); await page.getByRole("button", { name: "Work acceptance", exact: true }).click(); await page.getByRole("button", { name: "Work details", exact: true }).click();
    const view = page.getByRole("region", { name: "Work details" }); await view.getByText("Remaining artifact", { exact: true }).waitFor();
    revised = true; details.overview.spec_revision = 4; details.spec.scope = "Revised current scope"; details.recovery_version = "revised-facts";
    await view.getByRole("button", { name: "Refresh", exact: true }).click(); await view.getByText("Work scope: Revised current scope", { exact: true }).waitFor();
    assert.deepEqual(requests.filter(input => input.operation === "details").map(input => input.spec_revision), [3, 4]);
    assert.ok(requests.some(input => input.operation === "overview" && input.after === 40)); assert.ok(requests.every(input => ["list", "overview", "details"].includes(input.operation)));
  });
  await context.test("details, check, saved answers and explicitly confirmed recovery preserve server facts and request retries", async check => {
    const page = await browser.newPage({ locale: "en-US", viewport: { width: 390, height: 844 } }); check.after(() => page.close()); page.setDefaultTimeout(5000);
    const requests = [], federation = [], errors = []; page.on("pageerror", error => errors.push(error.message)); let details = recoveryDetails(), fail = true;
    const original = { task_id: "original-task", turn_id: "exact-turn", conversation_id: "child", project_id: "target", project_name: "Project", agent: "codex", status: "completed", text: "Original exact execution" };
    await page.route("**/api/federation/agents", route => { const input = route.request().postDataJSON(); federation.push(input); assert.ok(["servers", "calls", "task"].includes(input.operation)); return route.fulfill({ json: input.operation === "calls" ? [{ server: "local", task: original }, { server: "local", history_only: true, task: { ...original, turn_id: "other-turn", text: "Unrelated execution" } }] : input.operation === "task" ? original : [] }); });
    await page.route("**/api/work/acceptance", async route => {
      const input = route.request().postDataJSON(); requests.push(input); assert.equal(input.origin_chat, "parent");
      if (input.operation === "list") return route.fulfill({ json: { items: [], work_overview: true, work_recovery: true } });
      if (input.operation === "overview") return route.fulfill({ json: { items: [details.overview] } });
      if (input.operation === "details") { assert.deepEqual(input, { operation: "details", work_id: "recover-work", spec_revision: 3, origin_chat: "parent" }); return route.fulfill({ json: details }); }
      if (input.operation === "review") return route.fulfill({ json: { submission: { submission_id: "submitted" }, candidate: { candidate_id: "candidate" }, spec: { goal: "Exact retained submission", acceptance: "Exact candidate" }, review: { review_version: "version", current: true, verification: "human_confirmed", required_checks: [], reasons: [] }, decisions: { items: [] } } });
      assert.equal(input.work_id, "recover-work"); assert.equal(input.spec_revision, 3); assert.equal(input.recovery_version, details.recovery_version); assert.ok(input.request_id);
      if (input.operation === "save_answer") {
        assert.ok(!("reason" in input)); const question = details.questions.find(question => question.attention_id === input.attention_id);
        assert.equal("answer_text" in input, input.attention_id === "question"); assert.equal("answer_option" in input, input.attention_id === "choice");
        question.saved_answer = { revision: 3, text: input.answer_text ?? question.options[input.answer_option - 1], ...(input.answer_option ? { option: input.answer_option } : {}) };
      } else if (input.operation === "check") { assert.ok(!("reason" in input)); details.can_continue = true; delete details.read_only_reason; }
      else if (input.operation === "continue") {
        assert.ok(!("reason" in input)); if (fail) { fail = false; return route.fulfill({ status: 503, json: { error: "Recovery transport failure" } }); }
        const reserved = requests.filter(request => request.operation === "continue").length === 3;
        details.lifecycle = { state: "active", version: details.lifecycle.version + 1, ...(reserved ? {} : { turn_id: "new-legal-turn" }) }; details.can_continue = false; details.read_only_reason = "admission_pending";
      } else if (input.operation === "pause" || input.operation === "end") {
        assert.equal(input.reason, "A real user decision"); details.lifecycle = { state: input.operation === "pause" ? "paused" : "ended", version: details.lifecycle.version + 1 }; details.can_continue = false;
        if (input.operation === "end") { details.can_pause = details.can_end = details.can_save_answer = false; details.read_only_reason = "work_ended"; }
      } else throw new Error("Unexpected recovery operation " + input.operation);
      details.recovery_version += "-next";
      const reserved = input.operation === "continue" && requests.filter(request => request.operation === "continue").length === 3;
      return route.fulfill({ json: { state: input.operation === "continue" ? reserved ? "reserved" : "admitted" : input.operation === "save_answer" ? "saved" : input.operation === "check" ? "checked" : details.lifecycle.state, ...(input.operation === "continue" ? { recovery_id: "admission", ...(reserved ? {} : { turn_id: "new-legal-turn" }) } : {}), details } });
    });
    await page.goto(server.url.href); await page.getByRole("button", { name: "Work acceptance", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "Work acceptance" }); await dialog.getByRole("button", { name: "Work details", exact: true }).click();
    const view = dialog.getByRole("region", { name: "Work details" }); await view.getByText("Remaining artifact", { exact: true }).waitFor();
    assert.ok((await view.innerText()).includes("workspace_id=isolated")); assert.ok((await view.innerText()).includes("Keep task-specific review constraints"));
    await view.getByText("Candidate accepted · Human confirmed", { exact: true }).waitFor(); await view.getByText("Primary stage: Stop unconfirmed", { exact: true }).waitFor();
    assert.equal(await view.getByRole("button", { name: "Continue work", exact: true }).isDisabled(), true);
    await view.getByRole("button", { name: "Review candidate", exact: true }).click(); await dialog.getByRole("heading", { name: "Exact retained submission", exact: true }).waitFor(); await dialog.getByRole("button", { name: "Back", exact: true }).click();
    await view.getByRole("button", { name: "Open execution details", exact: true }).first().click();
    const callDialog = page.getByRole("dialog").last(); await callDialog.getByText("Original exact execution", { exact: true }).waitFor(); assert.equal(await callDialog.getByText("Unrelated execution", { exact: true }).count(), 0); await callDialog.getByRole("button", { name: "Close", exact: true }).click();
    const question = view.getByRole("group", { name: "Clarify the target", exact: true }), answer = question.getByLabel("Your answer"), save = question.getByRole("button", { name: "Save answer only" });
    await answer.fill("😀".repeat(256)); assert.equal(await save.isEnabled(), true); await answer.fill("😀".repeat(256) + "a"); assert.equal(await save.isDisabled(), true);
    await answer.fill("New explicitly authorized context"); await save.click(); await question.getByText("Saved answer · revision 3: New explicitly authorized context", { exact: true }).waitFor();
    await question.getByText("Original question state: awaiting_parent", { exact: true }).waitFor();
    assert.equal(requests.filter(input => ["continue", "pause", "end", "check"].includes(input.operation)).length, 0, "saving never starts or delivers to an execution");
    const choice = view.getByRole("group", { name: "Choose an input", exact: true }); await choice.getByLabel("Your answer").selectOption("2"); await choice.getByRole("button", { name: "Save answer only" }).click(); await choice.getByText("Saved answer · revision 3: Use updated · 2", { exact: true }).waitFor();
    await view.getByRole("button", { name: "Check execution status", exact: true }).click(); await view.getByText("Server operation state: Status checked only — no execution started", { exact: true }).waitFor(); assert.equal(await view.getByRole("button", { name: "Continue work", exact: true }).isEnabled(), true);
    await view.getByRole("button", { name: "Continue work", exact: true }).click(); assert.equal(requests.filter(input => input.operation === "continue").length, 0);
    await view.getByRole("button", { name: "Confirm", exact: true }).click(); await dialog.getByRole("alert").getByText("Recovery transport failure", { exact: true }).waitFor();
    await view.getByRole("button", { name: "Confirm", exact: true }).click(); await view.getByText("Server operation state: Admitted — not completed · admission · new-legal-turn", { exact: true }).waitFor();
    const continuing = requests.filter(input => input.operation === "continue"); assert.equal(continuing.length, 2); assert.equal(continuing[0].request_id, continuing[1].request_id);
    await view.getByRole("button", { name: "Check execution status", exact: true }).click(); await view.getByRole("button", { name: "Continue work", exact: true }).click(); await view.getByRole("button", { name: "Confirm", exact: true }).click();
    await view.getByRole("button", { name: "Confirm", exact: true }).waitFor({ state: "detached" }); assert.notEqual(requests.filter(input => input.operation === "continue")[2].request_id, continuing[0].request_id);
    await view.getByText("Server operation state: Reserved — no execution started; check admission · admission", { exact: true }).waitFor();
    assert.equal(await view.getByRole("button", { name: "Pause work manually", exact: true }).isDisabled(), true);
    const reason = view.getByLabel("Reason for manual pause or end"); await reason.fill("界".repeat(170) + "ab"); assert.equal(await view.getByRole("button", { name: "End work manually", exact: true }).isEnabled(), true); await reason.fill("界".repeat(171)); assert.equal(await view.getByRole("button", { name: "End work manually", exact: true }).isDisabled(), true);
    for (const title of ["Pause work manually", "End work manually"]) { await reason.fill("A real user decision"); await view.getByRole("button", { name: title, exact: true }).click(); await view.getByRole("button", { name: "Confirm", exact: true }).click(); await view.getByRole("button", { name: "Confirm", exact: true }).waitFor({ state: "detached" }); }
    await view.getByRole("button", { name: "Refresh", exact: true }).click(); await view.getByText("Work was manually ended. This does not confirm acceptance or execution stop.", { exact: true }).waitFor(); await view.getByText("Primary stage: Stop unconfirmed", { exact: true }).waitFor();
    assert.equal(await view.getByRole("button", { name: "Continue work", exact: true }).isDisabled(), true); assert.equal(await view.getByRole("button", { name: "Open execution details", exact: true }).count(), 2);
    await page.evaluate(() => window.setReadOnly(true)); assert.equal(await view.getByRole("button", { name: "Check execution status", exact: true }).isDisabled(), true); await view.getByText("Read-only access. Details and exact execution references remain available.", { exact: true }).waitFor();
    await view.getByRole("button", { name: "Open execution details", exact: true }).first().click();
    const readOnlyCall = page.getByRole("dialog").last(); await readOnlyCall.getByText("Original exact execution", { exact: true }).waitFor();
    for (const name of ["Stop response", "Continue conversation", "Use result as context", "Submit answer", "Return to worker"]) assert.equal(await readOnlyCall.getByRole("button", { name, exact: true }).count(), 0);
    assert.equal(await page.evaluate(() => window.usedContext), undefined);
    await readOnlyCall.getByRole("button", { name: "Close", exact: true }).click();
    assert.ok(await dialog.locator(".remote-calls-body").evaluate(element => element.scrollWidth <= element.clientWidth + 1)); assert.ok(federation.every(input => ["servers", "calls", "task"].includes(input.operation))); assert.deepEqual(errors, []);
    await dialog.getByRole("button", { name: "Close", exact: true }).click(); await page.getByRole("button", { name: /^Agent calls/ }).click();
    const generalCalls = page.getByRole("dialog").last(); await generalCalls.locator(".remote-calls-list > button").first().click(); await generalCalls.getByText("Original exact execution", { exact: true }).waitFor();
    for (const name of ["Stop response", "Continue conversation", "Use result as context", "Submit answer", "Return to worker"]) assert.equal(await generalCalls.getByRole("button", { name, exact: true }).count(), 0);
    await page.evaluate(() => window.changeServer("another-server")); await generalCalls.waitFor({ state: "detached" }); await dialog.waitFor({ state: "detached" });
  });
  await context.test("stale checks retry with fresh facts while uncertain delivery keeps the request", async check => {
    const page = await browser.newPage({ locale: "en-US" });
    check.after(() => page.close());
    page.setDefaultTimeout(5000);
    const details = recoveryDetails(), checks = [];
    await page.route("**/api/federation/agents", route => route.fulfill({ json: [] }));
    await page.route("**/api/work/acceptance", route => {
      const input = route.request().postDataJSON();
      if (input.operation === "list") return route.fulfill({ json: { items: [], work_overview: true, work_recovery: true } });
      if (input.operation === "overview") return route.fulfill({ json: { items: [details.overview] } });
      if (input.operation === "details") return route.fulfill({ json: details });
      assert.equal(input.operation, "check");
      checks.push(input);
      if (checks.length === 1) {
        details.recovery_version = "updated-by-another-device";
        return route.fulfill({ status: 409, json: { code: "stale_work_check", error: "Refresh work details" } });
      }
      if (checks.length === 2) {
        details.recovery_version = "possibly-admitted";
        return route.fulfill({ status: 503, json: { error: "Request timed out" } });
      }
      return route.fulfill({ json: { state: "checked", details } });
    });
    await page.goto(server.url.href);
    await page.getByRole("button", { name: "Work acceptance", exact: true }).click();
    await page.getByRole("button", { name: "Work details", exact: true }).click();
    const view = page.getByRole("region", { name: "Work details" });
    const button = view.getByRole("button", { name: "Check execution status", exact: true });
    for (const [message, version] of [["Refresh work details", "updated-by-another-device"], ["Request timed out", "possibly-admitted"]]) {
      await button.click();
      await page.getByText(message, { exact: true }).waitFor();
      await view.getByRole("button", { name: "Refresh", exact: true }).click();
      await view.getByText("Recovery version: " + version, { exact: true }).waitFor();
    }
    await button.click();
    await view.getByText(/Status checked only/).waitFor();
    assert.equal(checks[1].recovery_version, "updated-by-another-device");
    assert.notEqual(checks[0].request_id, checks[1].request_id);
    assert.deepEqual(checks[1], checks[2]);
  });
  await context.test("incomplete facts allow only server-authorized protective actions and exact-question saves", async check => {
    const page = await browser.newPage({ locale: "en-US" }); check.after(() => page.close()); page.setDefaultTimeout(5000);
    const requests = [], details = { ...recoveryDetails(), complete: false, can_continue: true, read_only_reason: "facts_incomplete" }; let checks = 0;
    await page.route("**/api/federation/agents", route => route.fulfill({ json: [] }));
    await page.route("**/api/work/acceptance", route => {
      const input = route.request().postDataJSON(); requests.push(input);
      if (input.operation === "list") return route.fulfill({ json: { items: [], work_overview: true, work_recovery: true } });
      if (input.operation === "overview") return route.fulfill({ json: { items: [details.overview] } });
      if (input.operation === "details") return route.fulfill({ json: details });
      assert.ok(["check", "save_answer", "pause", "end"].includes(input.operation));
      if (input.operation === "check") checks++;
      assert.deepEqual({ ...input, request_id: "stable" }, { operation: input.operation, origin_chat: "parent", work_id: "recover-work", spec_revision: 3, recovery_version: input.operation === "check" && checks <= 3 ? "recovery-one" : details.recovery_version, request_id: "stable", ...(input.operation === "save_answer" ? { attention_id: "question", answer_text: "Clarify this exact question" } : ["pause", "end"].includes(input.operation) ? { reason: "A real user decision" } : {}) });
      details.recovery_version += "-next";
      return route.fulfill({ json: { state: input.operation === "check" ? checks === 1 ? "partial" : checks === 2 ? "checking" : "checked" : ({ save_answer: "saved", pause: "paused", end: "ended" })[input.operation], details } });
    });
    await page.goto(server.url.href); await page.getByRole("button", { name: "Work acceptance", exact: true }).click(); await page.getByRole("button", { name: "Work details", exact: true }).click();
    const view = page.getByRole("region", { name: "Work details" });
    assert.equal(await view.getByRole("button", { name: "Continue work", exact: true }).isDisabled(), true);
    for (const state of ["Status check incomplete — retry to finish; no execution started", "Status check in progress — retry to finish; no execution started", "Status checked only — no execution started"]) {
      await view.getByRole("button", { name: "Check execution status", exact: true }).click(); await view.getByText("Server operation state: " + state, { exact: true }).waitFor();
      assert.equal(await view.getByRole("button", { name: "Continue work", exact: true }).isDisabled(), true);
      if (checks < 3) { await view.getByRole("button", { name: "Refresh", exact: true }).click(); await view.getByText("Recovery version: " + details.recovery_version, { exact: true }).waitFor(); }
    }
    const checking = requests.filter(input => input.operation === "check"); assert.deepEqual(checking[1], checking[0]); assert.deepEqual(checking[2], checking[0]);
    await view.getByRole("button", { name: "Check execution status", exact: true }).click(); await view.getByText("Recovery version: recovery-one-next-next-next-next", { exact: true }).waitFor();
    assert.notEqual(requests.filter(input => input.operation === "check")[3].request_id, checking[0].request_id);
    const question = view.getByRole("group", { name: "Clarify the target", exact: true }); await question.getByLabel("Your answer").fill("Clarify this exact question"); await question.getByRole("button", { name: "Save answer only", exact: true }).click(); await view.getByText("Server operation state: Answer saved only — no execution started", { exact: true }).waitFor();
    for (const title of ["Pause work manually", "End work manually"]) {
      await view.getByLabel("Reason for manual pause or end").fill("A real user decision"); await view.getByRole("button", { name: title, exact: true }).click();
      assert.equal(requests.filter(input => ["pause", "end"].includes(input.operation)).length, title === "Pause work manually" ? 0 : 1);
      await view.getByRole("button", { name: "Confirm", exact: true }).click(); await view.getByRole("button", { name: "Confirm", exact: true }).waitFor({ state: "detached" });
    }
    assert.deepEqual(requests.filter(input => !["list", "overview", "details"].includes(input.operation)).map(input => input.operation), ["check", "check", "check", "check", "save_answer", "pause", "end"]);
  });
  await context.test("incomplete server-denied and unknown recovery stay read-only in all three languages", async check => {
    for (const [locale, acceptance, title, continuing, saving, checking] of [["en", "Work acceptance", "Work details", "Continue work", "Save answer only", "Check execution status"], ["zh-CN", "工作验收", "工作详情", "继续工作", "仅保存补答", "核查执行状态"], ["ja", "作業の検収", "作業の詳細", "作業を続行", "回答の保存のみ", "実行状態を確認"]]) {
      const page = await browser.newPage({ locale: locale === "en" ? "en-US" : locale === "ja" ? "ja-JP" : locale }); page.setDefaultTimeout(5000);
      try {
        let details = recoveryDetails(); const requests = []; await page.route("**/api/federation/agents", route => route.fulfill({ json: [] }));
        await page.route("**/api/work/acceptance", route => { const input = route.request().postDataJSON(); requests.push(input); assert.ok(["list", "overview", "details"].includes(input.operation)); return route.fulfill({ json: input.operation === "list" ? { items: [], work_overview: true, work_recovery: true } : input.operation === "overview" ? { items: [details.overview] } : details }); });
        await page.goto(server.url.href + "?locale=" + locale); await page.getByRole("button", { name: acceptance, exact: true }).click(); await page.getByRole("button", { name: title, exact: true }).click();
        const view = page.getByRole("region", { name: title });
        for (const [index, patch] of [{ complete: false, can_continue: true, can_check: false, can_save_answer: false, can_pause: false, can_end: false }, { lifecycle: { state: "unknown", version: 1 } }, { can_continue: false, can_check: "true", can_save_answer: undefined, can_pause: false, can_end: false, read_only_reason: "permission_denied" }, { lifecycle: { state: "ended", version: 4 }, can_continue: false, can_check: false, can_save_answer: false, can_pause: false, can_end: false, read_only_reason: "work_ended" }].entries()) {
          details = { ...recoveryDetails(), recovery_version: "patch-" + index, ...patch }; await view.getByRole("button", { name: ({ en: "Refresh", "zh-CN": "刷新", ja: "更新" })[locale], exact: true }).click(); await view.getByText(new RegExp("patch-" + index + "$"), { exact: true }).waitFor();
          assert.equal(await view.getByRole("button", { name: continuing, exact: true }).isDisabled(), true); assert.equal(await view.getByRole("button", { name: checking, exact: true }).isDisabled(), true); assert.ok((await view.getByRole("button", { name: saving, exact: true }).all()).length > 0); for (const button of await view.getByRole("button", { name: saving, exact: true }).all()) assert.equal(await button.isDisabled(), true);
          assert.ok((await view.innerText()).includes("missing-host"));
        }
        assert.ok(!/work\.(?:details|continue|reason\.)/.test(await view.innerText()), "recovery UI has translated text"); await page.evaluate(() => window.changeParent("another-parent")); await view.waitFor({ state: "detached" });
      } finally { await page.close(); }
    }
  });
  const autoRecovery = () => ({ can_authorize: true, can_revoke: false, complete: true, attempts: [], limits: { min_attempts: 1, max_attempts: 10, min_active_seconds: 300, max_active_seconds: 21600, min_expires_seconds: 3600, max_expires_seconds: 604800 } });
  await context.test("automatic recovery negotiates only a strict first-page Boolean and never adds fields to old operations", async check => {
    for (const feature of [undefined, false, "true", 1, true]) {
      const page = await browser.newPage({ locale: "en-US" }); page.setDefaultTimeout(5000);
      try {
        const requests = [], details = { ...recoveryDetails(), auto_recovery: autoRecovery() };
        await page.route("**/api/federation/agents", route => route.fulfill({ json: [] }));
        await page.route("**/api/work/acceptance", route => {
          const input = route.request().postDataJSON(); requests.push(input); assert.ok(["list", "overview", "details"].includes(input.operation));
          if (input.operation === "list") return route.fulfill({ json: input.after ? { items: [], work_auto_recovery: true } : { items: [], next: 4, work_overview: true, work_recovery: true, ...(feature === undefined ? {} : { work_auto_recovery: feature }) } });
          return route.fulfill({ json: input.operation === "overview" ? { items: [details.overview] } : details });
        });
        await page.goto(server.url.href); await page.getByRole("button", { name: "Work acceptance", exact: true }).click();
        const dialog = page.getByRole("dialog", { name: "Work acceptance" }); await dialog.getByRole("button", { name: "Load more", exact: true }).click();
        await dialog.getByRole("button", { name: "Work details", exact: true }).click();
        await dialog.getByRole("region", { name: "Work details" }).waitFor();
        assert.equal(await dialog.getByRole("button", { name: "Authorize automatic recovery", exact: true }).count(), feature === true ? 1 : 0);
        for (const input of requests) assert.deepEqual(Object.keys(input).sort(), input.operation === "details" ? ["operation", "origin_chat", "spec_revision", "work_id"] : input.after ? ["after", "operation", "origin_chat"] : ["operation", "origin_chat"]);
      } finally { await page.close(); }
    }
  });
  await context.test("explicit automatic authorization has bounded budgets and stable retries; exact self-revocation drops inaccessible details", async check => {
    const page = await browser.newPage({ locale: "en-US", viewport: { width: 390, height: 844 } }); check.after(() => page.close()); page.setDefaultTimeout(5000);
    const requests = [], errors = []; page.on("pageerror", error => errors.push(error.message));
    let details = { ...recoveryDetails(), auto_recovery: autoRecovery() }, failAuthorize = true, failRevoke = true;
    await page.route("**/api/federation/agents", route => route.fulfill({ json: [] }));
    await page.route("**/api/work/acceptance", route => {
      const input = route.request().postDataJSON(); requests.push(input);
      if (input.operation === "list") return route.fulfill({ json: { items: [], work_overview: true, work_recovery: true, work_auto_recovery: true } });
      if (input.operation === "overview") return route.fulfill({ json: { items: [details.overview] } });
      if (input.operation === "details") return route.fulfill({ json: details });
      assert.equal(input.work_id, "recover-work"); assert.equal(input.origin_chat, "parent"); assert.ok(input.request_id);
      if (input.operation === "authorize_auto_recovery") {
        assert.deepEqual({ ...input, request_id: "stable" }, { operation: "authorize_auto_recovery", origin_chat: "parent", work_id: "recover-work", spec_revision: 3, recovery_version: "recovery-one", request_id: "stable", max_attempts: 1, max_active_seconds: 1800, expires_in_seconds: 86400 });
        if (failAuthorize) { failAuthorize = false; return route.fulfill({ status: 503, json: { error: "Authorization transport failure" } }); }
        details.auto_recovery = { ...autoRecovery(), can_authorize: false, can_revoke: true, mandate: { mandate_id: "mandate-one", version: 2, state: "active", expires_at: 86400000, max_attempts: 1, attempts_used: 0, max_active_seconds: 1800, spent_active_seconds: 0 }, attempts: [] };
        return route.fulfill({ json: { state: "authorized", mandate: details.auto_recovery.mandate, details } });
      }
      assert.equal(input.operation, "revoke_auto_recovery");
      assert.deepEqual({ ...input, request_id: "stable" }, { operation: "revoke_auto_recovery", origin_chat: "parent", work_id: "recover-work", mandate_id: "mandate-one", mandate_version: 2, request_id: "stable" });
      if (failRevoke) { failRevoke = false; return route.fulfill({ status: 503, json: { error: "Revocation transport failure" } }); }
      return route.fulfill({ json: { state: "revoked", mandate: { ...details.auto_recovery.mandate, version: 3, state: "revoked" } } });
    });
    await page.goto(server.url.href); await page.getByRole("button", { name: "Work acceptance", exact: true }).click(); const dialog = page.getByRole("dialog", { name: "Work acceptance" });
    await dialog.getByRole("button", { name: "Work details", exact: true }).click(); const view = dialog.getByRole("region", { name: "Work details" }), auto = view.getByRole("region", { name: "Authorized automatic recovery" });
    assert.equal(await view.getByRole("button", { name: "Continue work", exact: true }).isDisabled(), true);
    await auto.getByRole("button", { name: "Authorize automatic recovery", exact: true }).click(); assert.equal(requests.filter(input => input.operation === "authorize_auto_recovery").length, 0);
    const confirm = auto.getByRole("button", { name: "Confirm", exact: true });
    for (const [label, initial, min, max] of [["Maximum automatic new turns", "1", 1, 10], ["Maximum active execution time (seconds)", "1800", 300, 21600], ["Authorization validity (seconds)", "86400", 3600, 604800]]) {
      const input = auto.getByLabel(label, { exact: true }); assert.equal(await input.inputValue(), initial);
      for (const invalid of ["", String(min - 1), String(max + 1), String(min + .5)]) { await input.fill(invalid); assert.equal(await confirm.isDisabled(), true); }
      for (const valid of [String(min), String(max)]) { await input.fill(valid); assert.equal(await confirm.isEnabled(), true); }
      await input.fill(initial);
    }
    if (process.env.SPOOL_C1_UI_SCREENSHOTS) { await mkdir(process.env.SPOOL_C1_UI_SCREENSHOTS, { recursive: true }); await auto.getByRole("group", { name: "Authorize automatic recovery", exact: true }).screenshot({ path: process.env.SPOOL_C1_UI_SCREENSHOTS + "/mobile-authorization.png" }); }
    await confirm.click(); await dialog.getByRole("alert").getByText("Authorization transport failure").waitFor(); await confirm.click();
    await auto.getByText("Authorization operation state: Authorization recorded — no execution started by this action", { exact: true }).waitFor();
    const authorized = requests.filter(input => input.operation === "authorize_auto_recovery"); assert.equal(authorized.length, 2); assert.equal(authorized[0].request_id, authorized[1].request_id);
    details = { ...details, recovery_version: "model-progress-changed", complete: false, auto_recovery: { ...details.auto_recovery, complete: false, mandate: { ...details.auto_recovery.mandate, state: "exhausted", attempts_used: 1, spent_active_seconds: 1800, turn_id: "automatic-turn" }, attempts: [{ attempt_id: "attempt-one", source_turn: "original-turn", state: "running", turn_id: "automatic-turn", reason: "budget_reached" }] } };
    await view.getByRole("button", { name: "Refresh", exact: true }).click(); await auto.getByText("Authorization budget exhausted — stop not confirmed", { exact: true }).waitFor();
    await auto.getByText("Automatic turns used / limit: 1 / 1", { exact: true }).waitFor(); await auto.getByText("Active seconds spent / limit: 1800 / 1800", { exact: true }).waitFor();
    assert.ok((await auto.innerText()).includes("attempt_id=attempt-one · source_turn=original-turn · turn_id=automatic-turn"));
    await page.evaluate(() => window.setReadOnly(true)); assert.equal(await auto.getByRole("button", { name: "Revoke automatic recovery", exact: true }).isEnabled(), true);
    assert.equal(await auto.getByRole("button", { name: "Authorize automatic recovery", exact: true }).isDisabled(), true);
    await auto.getByRole("button", { name: "Revoke automatic recovery", exact: true }).click(); await auto.getByRole("button", { name: "Confirm", exact: true }).click(); await dialog.getByRole("alert").getByText("Revocation transport failure").waitFor();
    details.recovery_version = "facts-changed-again"; await auto.getByRole("button", { name: "Confirm", exact: true }).click();
    await dialog.getByText("Authorization operation state: Authorization revoked — stop not confirmed", { exact: true }).waitFor();
    assert.equal(await dialog.getByRole("region", { name: "Work details" }).count(), 0); assert.equal(await dialog.getByText("Remaining artifact", { exact: true }).count(), 0); assert.equal(await dialog.getByRole("button", { name: "Refresh", exact: true }).count(), 0);
    const revoked = requests.filter(input => input.operation === "revoke_auto_recovery"); assert.equal(revoked.length, 2); assert.equal(revoked[0].request_id, revoked[1].request_id); assert.notEqual(revoked[0].request_id, authorized[0].request_id);
    assert.ok(await dialog.locator(".remote-calls-body").evaluate(element => element.scrollWidth <= element.clientWidth + 1)); assert.deepEqual(errors, []);
  });
  await context.test("automatic recovery labels localize and server denial, paused work and incomplete facts cannot be authorized", async check => {
    for (const [locale, acceptance, title, autoTitle, authorize, refresh] of [["en", "Work acceptance", "Work details", "Authorized automatic recovery", "Authorize automatic recovery", "Refresh"], ["zh-CN", "工作验收", "工作详情", "工作授权自动恢复", "授权自动恢复", "刷新"], ["ja", "作業の検収", "作業の詳細", "作業の許可に基づく自動復旧", "自動復旧を許可", "更新"]]) {
      const page = await browser.newPage({ locale: locale === "en" ? "en-US" : locale === "ja" ? "ja-JP" : locale, viewport: { width: 390, height: 844 } }); page.setDefaultTimeout(5000);
      try {
        let details = { ...recoveryDetails(), auto_recovery: autoRecovery() }; const writes = [];
        await page.route("**/api/federation/agents", route => route.fulfill({ json: [] }));
        await page.route("**/api/work/acceptance", route => { const input = route.request().postDataJSON();
          if (!["list", "overview", "details"].includes(input.operation)) { writes.push(input); return route.fulfill({ status: 409, json: { error: "Server rejected changed eligibility" } }); }
          return route.fulfill({ json: input.operation === "list" ? { items: [], work_overview: true, work_auto_recovery: true } : input.operation === "overview" ? { items: [details.overview] } : details });
        });
        await page.goto(server.url.href + "?locale=" + locale); await page.getByRole("button", { name: acceptance, exact: true }).click(); await page.getByRole("button", { name: title, exact: true }).click();
        const view = page.getByRole("region", { name: title }), auto = view.getByRole("region", { name: autoTitle });
        for (const patch of [{ complete: false }, { lifecycle: { state: "paused", version: 2 } }, { lifecycle: { state: "ended", version: 2 } }, { auto_recovery: { ...autoRecovery(), can_authorize: "true", can_revoke: "true" } }, { auto_recovery: { ...autoRecovery(), can_authorize: false, read_only_reason: "configuration_changed" } }, { auto_recovery: undefined }]) {
          details = { ...recoveryDetails(), auto_recovery: autoRecovery(), ...patch }; await view.getByRole("button", { name: refresh, exact: true }).click(); await auto.waitFor();
          assert.equal(await auto.getByRole("button", { name: authorize, exact: true }).isDisabled(), true);
        }
        assert.equal(writes.length, 0); details = { ...recoveryDetails(), auto_recovery: autoRecovery() }; await view.getByRole("button", { name: refresh, exact: true }).click(); await auto.getByRole("button", { name: authorize, exact: true }).click();
        await auto.getByRole("button", { name: ({ en: "Confirm", "zh-CN": "确认", ja: "確認" })[locale], exact: true }).click(); await page.getByRole("alert").getByText("Server rejected changed eligibility").waitFor();
        assert.equal(writes.length, 1); assert.ok(!/work\.autoRecovery/.test(await auto.innerText())); assert.ok(await dialogWidth(page));
      } finally { await page.close(); }
    }
    async function dialogWidth(page) { return page.getByRole("dialog").locator(".remote-calls-body").evaluate(element => element.scrollWidth <= element.clientWidth + 1); }
  });
  await context.test("host evidence is distinct from human confirmation and remains paged read-only", async check => {
    const page = await browser.newPage({ locale: "en-US", viewport: { width: 390, height: 844 } });check.after(() => page.close());page.setDefaultTimeout(5000);
    const calls = [];
    const receipt = id => ({ host_check_id: id, request: { check_id: "objects" }, verifier: "git_tree_integrity", source: "host_verified", status: "passed", checked_by: "real-user", remote_inputs: { candidate_id: "candidate", input_digest: "f".repeat(64), object_count: 5, bytes: 180 }, result_ref: (id === "one" ? "a" : "b").repeat(64) });
    const testCheck = { check_id: "prices", description: "Test prices", verifier: "isolated_js_test", test: { path: "prices.js", files: ["rates.json"], cases: [{ input: "5", expected: "15" }] }, sources: ["host_verified"], status: "passed", source: "host_verified", evidence_id: "prices-result" };
    const testReceipt = { ...receipt("prices-result"), verifier: testCheck.verifier, request: { check_id: "prices" }, state: "finished", environment: "quickjs_wasm_v1", test: { approval_id: "allow-once", engine_digest: "c".repeat(64), artifacts: [{ path: "prices.js", content_digest: "d".repeat(64) }], cases: [{ index: 1, exit_status: "returned", status: "passed", output_digest: "e".repeat(64) }] } };
    const commandSpec = { image: "sha256:" + "a".repeat(64), argv: ["/bin/sh", "/source/test.sh"] };
    const commandReceipt = { ...receipt("project-result"), verifier: "isolated_project_command", state: "finished", request: { check_id: "build" }, command: { spec: commandSpec, approval_id: "command-approval", runtime_digest: "b".repeat(64), snapshot_digest: "c".repeat(64), file_count: 2, bytes: 30, exit_code: 0, output_digest: "d".repeat(64), output_bytes: 10, cleanup_confirmed: true } };
    const commandCheck = { check_id: "build", description: "Test committed project", verifier: "isolated_project_command", command: commandSpec, status: "passed", sources: ["host_verified"] };
    const handoff = id => ({ rework_id: id, state: "pending_acceptance", resolved: false, replacement_recorded: false, target: { task_id: "new-task", turn_id: "new-turn" }, cause: { acceptance_id: "rejection", candidate_id: "old-candidate", head: "f".repeat(40), reason: "Fix missed edge case", source: "parent_agent", decided_by: "real-user", required_checks: [{ check_id: "smoke", status: "failed", source: "host_verified", evidence_id: "failed-evidence" }] } });
    await page.route("**/api/federation/agents", route => route.fulfill({ json: [] }));
    await page.route("**/api/work/acceptance", async route => {
      const input = route.request().postDataJSON();calls.push(input);let output;
      if (input.operation === "list") output = { items: [{ submission_id: "submitted", item_id: "item", item_revision: 1, request: { candidate_id: "candidate" } }] };
      else if (input.operation === "review") output = { submission: { submission_id: "submitted" }, candidate: { candidate_id: "candidate", identity_verified: false, immutable: true, request: { kind: "git_commit", execution: { server: "remote-server" } }, remote: { share_id: "remote-share", share_revision: 1, snapshot_digest: "a".repeat(64) } }, spec: { goal: "Git object integrity", acceptance: "Verify fixed objects" }, review: { review_version: "version", current: true, verification: "host_verified", human_eligible: true, ordinary_eligible: true, reasons: [], required_checks: [{ check_id: "objects", description: "Verify objects", verifier: "git_tree_integrity", sources: ["host_verified"], status: "passed", source: "host_verified", evidence_id: "one" }, testCheck, commandCheck] }, host_checks: { items: [receipt("one"), testReceipt, commandReceipt], next: 1 }, reworks: { items: [handoff("rework-one")], next: 9 }, decisions: { items: [] } };
      else if (input.operation === "host_checks") { assert.equal(input.after, 1);assert.ok(!("request_id" in input));output = { items: [receipt("two")] }; }
      else if (input.operation === "reworks") { assert.equal(input.after, 9); assert.ok(!("request_id" in input)); output = { items: [{ ...handoff("rework-two"), state: "accepted", resolved: true, replacement_recorded: true }] }; }
      else throw new Error("Unexpected write " + input.operation);
      await route.fulfill({ json: output });
    });
    await page.goto(server.url.href);await page.getByRole("button", { name: "Work acceptance", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "Work acceptance" });await dialog.getByRole("button", { name: "item · 1 · candidate" }).click();
    await dialog.getByText("Current submission · Host verified", { exact: true }).waitFor();
    await dialog.getByText("Source-host input verification: candidate · " + "f".repeat(64) + " · Object count: 5 · 180", { exact: true }).first().waitFor();
    assert.equal(await dialog.getByRole("checkbox").count(), 0, "source-verified remote candidates do not require risk acceptance");
    await dialog.getByLabel("Decision basis").fill("Reviewed source-host verification");
    assert.equal(await dialog.getByRole("button", { name: "Accept candidate", exact: true }).isEnabled(), true);
    await dialog.getByRole("group").getByText("Git tree integrity (not tests)", { exact: true }).waitFor();
    assert.equal(await dialog.getByText("Human confirmed", { exact: true }).count(), 0);
    await dialog.getByText("Isolated JavaScript tests · prices.js", { exact: true }).waitFor();
    await dialog.getByText('Case 1: "5" → "15"', { exact: true }).waitFor();
    await dialog.getByText("Run approved by real-user · allow-once", { exact: true }).waitFor();
    await dialog.getByText("Case 1 · returned · passed · " + "e".repeat(64), { exact: true }).waitFor();
    await dialog.getByText("prices.js · Host artifact identity · " + "d".repeat(64), { exact: true }).waitFor();
    for (const line of ["Isolated project command · finished · project-result", "Run approved by real-user · command-approval", "Read-only candidate · File count: 2 · 30", "Exit code: 0", "Check stop confirmed: On", "Output digest: " + "d".repeat(64) + " · 10"]) await dialog.getByText(line, { exact: true }).waitFor();
    assert.deepEqual(await dialog.getByLabel("Check result").evaluateAll(selects => selects.map(select => Array.from(select.options, option => option.value))), [["", "failed"], ["", "failed"], ["", "failed"]]);
    await dialog.getByRole("button", { name: "Load more · Host check evidence", exact: true }).click();
    await dialog.getByText("Git tree integrity (not tests) · " + "b".repeat(64), { exact: true }).waitFor();
    assert.equal(await dialog.evaluate(element => element.scrollWidth <= element.clientWidth + 1), true, "long result references fit a mobile dialog");
    assert.equal(await dialog.getByRole("button", { name: "Load more · Host check evidence", exact: true }).count(), 0);
    await dialog.getByRole("heading", { name: "Rework handoffs", exact: true }).waitFor();
    await dialog.getByText("Rework remains unresolved · rework-one", { exact: true }).waitFor();
    await dialog.getByText("Explicit replacement recorded: Off", { exact: true }).waitFor();
    await dialog.getByText("parent_agent · real-user", { exact: true }).waitFor();
    await dialog.getByText("HEAD: " + "f".repeat(40), { exact: true }).waitFor();
    await dialog.getByText("Rejected candidate: old-candidate · rejection", { exact: true }).waitFor();
    await dialog.getByText("Fix missed edge case", { exact: true }).waitFor();
    await dialog.getByText("smoke · failed · host_verified · failed-evidence", { exact: true }).waitFor();
    await dialog.getByText("Replacement execution: new-task · new-turn", { exact: true }).waitFor();
    await dialog.getByRole("button", { name: "Load more · Rework handoffs", exact: true }).click();
    await dialog.getByText("Rework accepted · rework-two", { exact: true }).waitFor();
    await dialog.getByText("Explicit replacement recorded: On", { exact: true }).waitFor();
    assert.equal(await dialog.getByRole("button", { name: "Load more · Rework handoffs", exact: true }).count(), 0);
    assert.ok(await dialog.evaluate(element => element.scrollWidth <= element.clientWidth + 1));
    assert.deepEqual(calls.map(call => call.operation), ["list", "review", "host_checks", "reworks"]);
  });
  await context.test("independent review shows its own basis and underlying artifact identity without another execution", async check => {
    const page = await browser.newPage({ locale: "en-US", viewport: { width: 390, height: 844 } }); check.after(() => page.close()); page.setDefaultTimeout(5000);
    const calls = [];
    const receipt = id => ({ review_id: id, request: { check_id: "content" }, reviewer: "codex", model: "test-model", receiver: "https://api.openai.com/v1", native_session: "review-thread", native_turn: "review-turn", state: "finished", status: "passed", source: "independent_review", basis: "Reviewed both files: " + id, input_digest: "a".repeat(64), result_digest: "b".repeat(64), artifacts: [{ path: "docs/a.txt", source: "host_artifact_identity", content_digest: "c".repeat(64) }] });
    await page.route("**/api/federation/agents", route => route.fulfill({ json: [] }));
    await page.route("**/api/work/acceptance", async route => {
      const input = route.request().postDataJSON(); calls.push(input.operation); assert.ok(!("request_id" in input));
      if (input.operation === "list") return route.fulfill({ json: { items: [{ submission_id: "submitted", item_id: "item", item_revision: 1, request: { candidate_id: "candidate" } }] } });
      if (input.operation === "review") return route.fulfill({ json: {
        submission: { submission_id: "submitted" }, candidate: { candidate_id: "candidate" }, spec: { goal: "Review contents", acceptance: "Match exact files" },
        review: { review_version: "version", current: true, verification: "independent_review", human_eligible: true, ordinary_eligible: true, reasons: [], required_checks: [{ check_id: "content", description: "Review contents", verifier: "independent_content_review", review_paths: ["docs/a.txt", "docs/b.txt"], sources: ["independent_review"], status: "passed", source: "independent_review", evidence_id: "one" }] },
        independent_reviews: { items: [receipt("one")], next: 7 }, decisions: { items: [] },
      } });
      assert.equal(input.operation, "independent_reviews"); assert.equal(input.after, 7); assert.equal(input.submission_id, "submitted");
      return route.fulfill({ json: { items: [receipt("two")] } });
    });
    await page.goto(server.url.href); await page.getByRole("button", { name: "Work acceptance", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "Work acceptance" }); await dialog.getByRole("button", { name: "item · 1 · candidate" }).click();
    for (const line of ["Current submission · Independent review", "Content review (not tests)", "docs/b.txt", "Reviewed both files: one", "docs/a.txt · Host artifact identity · " + "c".repeat(64)]) await dialog.getByText(line, { exact: true }).waitFor();
    assert.doesNotMatch(await dialog.innerText(), /Host verified|Human confirmed/);
    assert.deepEqual(await dialog.getByLabel("Check result").locator("option").evaluateAll(options => options.map(option => option.value)), ["", "failed"]);
    await dialog.getByRole("button", { name: "Load more · Independent review evidence" }).click();
    await dialog.getByText("Reviewed both files: two", { exact: true }).waitFor();
    assert.ok(await dialog.evaluate(element => element.scrollWidth <= element.clientWidth + 1));
    assert.deepEqual(calls, ["list", "review", "independent_reviews"]);
  });
  await context.test("work authorization is revocable before submission and separate from the account setting", async check => {
    const page = await browser.newPage({ locale: "en-US", viewport: { width: 390, height: 844 } }); check.after(() => page.close()); page.setDefaultTimeout(5000);
    const calls = [], entry = { approval_id: "original", origin_turn: "parent-turn", active: true, deliverable: "Check sources", agent: "codex", project_name: "Remote project", project_id: "target", server: "remote-server", server_name: "Remote host", configuration_digest: "b".repeat(64), input_digest: "a".repeat(64), uses: 2 };
    await page.route("**/api/federation/agents", route => route.fulfill({ json: [] }));
    await page.route("**/api/work/acceptance", route => {
      const input = route.request().postDataJSON(); calls.push(input);
      if (input.operation === "list") return route.fulfill({ json: { items: [], work_delegations: true } });
      if (input.operation === "revoke_delegation") { entry.active = false; entry.revoked_at = 123; }
      return route.fulfill({ json: { origin_turn: "parent-turn", mode: input.decision, auto_delegate: true, items: [entry] } });
    });
    await page.goto(server.url.href); await page.getByRole("button", { name: "Work acceptance" }).click();
    const dialog = page.getByRole("dialog");
    await dialog.getByText("No submitted candidates").waitFor(); await dialog.getByRole("button", { name: "Work authorizations" }).click();
    await dialog.getByText("Active · Assignments authorized: 2").waitFor();
    await dialog.getByText("Remote host (remote-server) · Remote project (target) · Project directory", { exact: true }).waitFor();
    await dialog.getByText("Configuration digest: " + "b".repeat(64), { exact: true }).waitFor();
    await dialog.getByText("Remote authorization applies only on the source host. Target permissions and configuration are rechecked before each delegation.", { exact: true }).waitFor();
    assert.ok(await dialog.locator(".remote-calls-body").evaluate(element => element.scrollWidth <= element.clientWidth + 1));
    await dialog.getByRole("button", { name: "Revoke work authorization" }).click();
    await dialog.getByText("Authorization revoked · Assignments authorized: 2").waitFor();
    await dialog.getByText("Account setting for ordinary delegation: On").waitFor();
    await dialog.getByRole("button", { name: "Confirm each delegation" }).click();
    await dialog.getByText("Each delegation requires confirmation").waitFor();
    await dialog.getByRole("button", { name: "Pause new delegations" }).click(); await dialog.getByText("New delegations paused").waitFor();
    assert.deepEqual(calls, [{ operation: "list" }, { operation: "delegations" }, { operation: "revoke_delegation", approval_id: "original" },
      ...["confirm_each", "paused"].map(decision => ({ operation: "limit_delegation", origin_turn: "parent-turn", decision }))].map(fields => ({ ...fields, origin_chat: "parent" })));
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
    const paths = ["reports/a  b.txt", "reports/" + "x".repeat(160) + ".txt"];
    const candidate = { candidate_id: "candidate", request: { kind: "files", paths }, file_count: 2, digest: "c".repeat(64) };
    let failList = true;
    await page.route("**/api/federation/agents", route => route.fulfill({ json: [] }));
    await page.route("**/api/work/acceptance", async route => {
      const input = route.request().postDataJSON();let output;
      if (input.operation === "list" && failList) { failList = false; return route.fulfill({ status: 503, json: { error: "List unavailable" } }); }
      if (input.operation === "list") output = { items: [{ submission_id: "submitted", item_id: "item", item_revision: 1, request: { candidate_id: "candidate" } }] };
      else if (input.operation === "review") output = { submission: { submission_id: "submitted" }, candidate, spec: { goal: "Check subset", acceptance: "Exact candidate" }, review: { review_version: "version", current: true, human_eligible: false, ordinary_eligible: false, reasons: [], required_checks: checks }, confirmations: { items: [] }, decisions: { items: [] } };
      else if (input.operation === "confirm_checks") { confirmations.push(input);for (const confirmed of input.checks) checks.find(check => check.check_id === confirmed.check_id).status = confirmed.status;output = {}; }
      else throw new Error("Unexpected work operation " + input.operation);
      await route.fulfill({ json: output });
    });
    await page.goto(server.url.href);await page.getByRole("button", { name: "Work acceptance", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "Work acceptance" });
    await dialog.getByRole("alert").getByText("List unavailable").waitFor();
    assert.equal(await dialog.getByText("No submitted candidates").count(), 0);
    await dialog.getByRole("button", { name: "Retry" }).click();
    await dialog.getByRole("button", { name: "item · 1 · candidate" }).click();
    await dialog.getByText("Candidate: candidate · Files", { exact: true }).waitFor();
    assert.equal(await dialog.getByRole("alert").count(), 0);
    const body = await dialog.innerText();
    for (const line of [`Digest: ${candidate.digest}`, "File count: 2", ...paths]) assert.ok(body.includes(line), line);
    assert.ok(await dialog.locator(".remote-calls-body").evaluate(el => el.scrollWidth <= el.clientWidth + 1));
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
