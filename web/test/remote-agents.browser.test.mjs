import assert from "node:assert/strict";
import test from "node:test";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import { readStyles } from "../../tools/read-styles.mjs";

const chrome = process.env.CHROME_BIN;

// Real production hooks and model/permission controls, with loopback HTTP only.
test("remote DSH negotiates dynamic options and fences defaults, errors and parent changes", { skip: !chrome, timeout: 60000 }, async context => {
  requireRunTemp();
  const result = await Bun.build({
    entrypoints: ["spool-remote-config-fixture"], target: "browser",
    plugins: [{ name: "remote-config-fixture", setup(build) {
      build.onResolve({ filter: /\?url&no-inline$/ }, args => ({ path: args.path, namespace: "asset" }));
      build.onLoad({ filter: /.*/, namespace: "asset" }, () => ({ loader: "js", contents: 'export default "/unused";' }));
      build.onResolve({ filter: /^spool-remote-config-fixture$/ }, () => ({ path: "fixture", namespace: "fixture" }));
      build.onLoad({ filter: /.*/, namespace: "fixture" }, () => ({ loader: "tsx", resolveDir: new URL("..", import.meta.url).pathname, contents: `
        import React, {useState} from 'react'; import {createRoot} from 'react-dom/client';
        import {useRemoteAgents, RemoteTargetMenu, RemoteTargetChip} from './src/remote-agents.tsx';
        import {AgentModelMenu} from './src/agent-model-menu.tsx';
        import {AgentConfigOptions} from './src/agent-config-controls.tsx';
        import {translator} from './src/i18n.ts'; const t=translator('en'); window.errors=[];
        function Fixture(){
          const [draft,setDraft]=useState('@'),[parent,setParent]=useState('parent'),[account,setAccount]=useState('account'),[scope,setScope]=useState('source-server/project');
          const remote=useRemoteAgents({account,originChat:parent,scope,enabled:true,draft,focused:true,disabled:false,
            onDraft:setDraft,onError:error=>window.errors.push(String(error))});
          window.remote=remote; window.changeParent=setParent; window.changeAccount=setAccount; window.changeScope=setScope;
          return <><textarea id="chat-message" value={draft} onChange={event=>setDraft(event.target.value)}/>
            {remote.open&&<RemoteTargetMenu remote={remote} t={t}/>}<RemoteTargetChip remote={remote} t={t}/>
            {remote.target&&<><AgentModelMenu inline agents={remote.agents} selection={remote.selection} agentConfig={remote.config}
              agentConfigPreview={remote.target.conversation?undefined:remote.configPreview} t={t} onChange={remote.setSelection}/>
              {remote.selection.backend==='deepseek-harness'&&<AgentConfigOptions config={remote.config} options={remote.config.options.filter(option=>option.category==='permission')}
                backend="deepseek-harness" t={t} onError={error=>window.errors.push(String(error))}/>}
              <button disabled={!remote.ready||remote.busy} onClick={()=>remote.send('Short remote request').catch(error=>window.errors.push(String(error)))}>Send remote</button>
              <output>{remote.selection.backend}</output></>}
          </>;
        }createRoot(document.getElementById('root')).render(<Fixture/>);
      ` }));
    } }],
  });
  assert.equal(result.success, true, result.logs.map(String).join("\n"));
  const bundle = await result.outputs[0].text();
  const styles = readStyles(new URL("../src/style.css", import.meta.url));
  const server = Bun.serve({ hostname: "127.0.0.1", port: 0, fetch(request) {
    const path = new URL(request.url).pathname;
    if (path === "/fixture.js") return new Response(bundle, { headers: { "content-type": "text/javascript" } });
    if (path === "/style.css") return new Response(styles + '\n#root{display:block;position:relative;margin:40px 16px 0;width:calc(100% - 32px)}.model-popover{position:static;transform:none;width:100%;max-width:none}.remote-target-menu{position:fixed;inset:24px 16px auto;max-height:240px}', { headers: { "content-type": "text/css" } });
    return new Response('<html><head><meta name="viewport" content="width=device-width, initial-scale=1"><link rel="stylesheet" href="/style.css"></head><body><main id="root"></main><script type="module" src="/fixture.js"></script></body></html>', { headers: { "content-type": "text/html" } });
  } });
  context.after(() => server.stop(true));
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: chrome, headless: true });
  context.after(() => browser.close());
  const capabilities = { dynamic_config: true, delegation: true, config_dependencies: true };
  const legacy = { backend: "codex", enabled: true, installed: true, catalog: { defaultModel: "codex-one", models: [{ model: "codex-one", displayName: "Codex One" }] } };
  const dsh = { backend: "deepseek-harness", enabled: true, installed: true, capabilities: { config_catalog: true }, catalog: { models: [] } };
  const option = (id, category, values) => ({ id, name: id, category, type: "select", current_value: null, options: values.map(value => ({ value, name: value })) });
  for (const scenario of ["selected", "default", "old", "404", "generation", "isolation", "account", "server", "backend", "late"]) await context.test(scenario, async check => {
    const page = await browser.newPage({ locale: "en-US", viewport: { width: scenario === "selected" ? 390 : 1000, height: 800 } });
    check.after(() => page.close());
    page.setDefaultTimeout(5000);
    const requests = [], pageErrors = [];
    let releaseCatalog, blockedCall;
    if (scenario === "old") await page.addInitScript(() => Object.defineProperty(crypto, "randomUUID", { value: undefined }));
    check.after(() => releaseCatalog?.());
    page.on("pageerror", error => pageErrors.push(error.message));
    await page.route("**/api/federation/agents", async route => {
      const input = route.request().postDataJSON(); requests.push(input); let output;
      if (input.operation === "servers") output = [{ id: "peer", name: "Trusted Peer" }];
      else if (input.operation === "projects") output = [{ id: "target", name: "Target Project", can_create: true }];
      else if (input.operation === "calls") output = blockedCall ? [blockedCall] : [];
      else if (input.operation === "agents") { assert.ok(!("config_options" in input)); output = [legacy]; }
      else if (input.operation === "dsh-delegation") {
        if (scenario === "old") { await route.fulfill({ status: 404, json: { error: "Unsupported operation" } }); return; }
        output = { backend: "deepseek-harness", schema_version: 1, peer_generation: "one", capabilities };
      } else if (input.operation === "agents-dynamic") output = [legacy, dsh];
      else if (input.operation === "acp-delegation") {
        // This suite covers a pre-ACP peer: the optional ACP probe is rejected
        // and must not affect DSH negotiation or delegation.
        await route.fulfill({ status: 404, json: { error: "Unsupported operation" } });
        return;
      }
      else if (input.operation === "config") {
        assert.equal(input.agent, "deepseek-harness");
        if (scenario === "404") { await route.fulfill({ status: 404, json: { error: "Catalog unavailable" } }); return; }
        const values = input.config_options || {};
        if (scenario === "late") await new Promise(resolve => { releaseCatalog = resolve; });
        output = { source: "candidate", scope: "catalog", capabilities, peer_generation: scenario === "generation" ? "two" : "one", dependencies: values,
          config_options: [option("model", "model", ["model-one", "model-two"]), option("provider", "other", ["provider-one"]),
            option("effort", "thought_level", values.model === "model-two" ? ["high"] : ["low"]), option("permission", "permission", ["ask", "auto"])] };
      } else if (input.operation === "delegate") {
        if (scenario === "old" && requests.filter(item => item.operation === "delegate").length === 1)
          return route.fulfill({ status: 503, json: { error: "Temporary failure" } });
        output = { task_id: input.request_id, request_id: input.request_id, conversation_id: "child", project_id: "target", agent: input.agent, status: "completed" };
        if (scenario === "old") blockedCall = { server: input.server, request_id: input.request_id, task: output, continuation_blocked: true };
      } else throw new Error("Unexpected operation " + input.operation);
      if (scenario === "late") await route.fulfill({ json: output }).catch(() => {});
      else await route.fulfill({ json: output });
    });
    await page.goto(server.url.href);
    await page.getByRole("option", { name: /Trusted Peer/ }).click();
    await page.getByRole("option", { name: /Target Project/ }).click();
    if (scenario === "old") {
      await page.waitForFunction(() => window.errors.length > 0);
      assert.equal(await page.getByRole("tab", { name: "DeepSeek Harness" }).count(), 0);
      const send = page.getByRole("button", { name: "Send remote" });
      await send.click();
      await page.waitForFunction(() => window.errors.some(message => message.includes("Temporary failure")));
      await send.click();
      await page.waitForFunction(() => window.remote.target.conversation === 'child' && window.remote.calls[0]?.continuation_blocked && !window.remote.busy);
      const [sent, retry] = requests.filter(input => input.operation === "delegate");
      assert.match(sent.request_id, /^[a-zA-Z0-9_][a-zA-Z0-9_-]{7,127}$/);
      assert.equal(retry.request_id, sent.request_id);
      assert.equal(sent.agent, "codex"); assert.equal(sent.model, "codex-one"); assert.ok(!("config_options" in sent));
      assert.equal(await send.isDisabled(), true);
      assert.equal(await page.evaluate(() => window.remote.resume(window.remote.calls[0])), false);
      await page.getByRole("button", { name: "New remote conversation" }).click();
      await page.waitForFunction(() => window.remote.ready);
    } else {
      await page.getByRole("tab", { name: "DeepSeek Harness" }).click();
      if (scenario === "late") {
        await page.getByText("Loading agent settings…", { exact: true }).waitFor();
        await page.evaluate(() => window.changeParent('different-parent'));
        releaseCatalog?.();
        await page.waitForFunction(() => !window.remote.target && !window.remote.config.catalog && Object.keys(window.remote.config.choices).length===0);
        assert.ok(!requests.some(input => input.operation === "delegate"));
      } else if (["404", "generation"].includes(scenario)) {
        await page.getByRole("alert").waitFor();
        // Choose the backend default, then fail closed on the unconfirmed catalog.
        await page.getByRole("button", { name: "Default", exact: true }).click();
        await page.waitForFunction(() => window.remote.selection.backend === 'deepseek-harness');
        assert.equal(await page.getByRole("button", { name: "Send remote" }).isDisabled(), true);
        assert.ok(!requests.some(input => input.operation === "delegate"));
      } else {
        await page.getByRole("radio", { name: "model-two", exact: true }).click();
        await page.waitForFunction(() => window.remote.selection.backend === 'deepseek-harness' && window.remote.config.options.some(option=>option.id==='effort'&&option.options[0].value==='high') && window.remote.ready);
        if (scenario === "selected") {
          await page.getByRole("radio", { name: "provider-one", exact: true }).click();
          await page.waitForFunction(() => window.remote.ready && window.remote.config.choices.provider==='provider-one');
          await page.getByRole("radio", { name: "ask", exact: true }).click();
          await page.waitForFunction(() => window.remote.ready && window.remote.config.choices.permission==='ask');
        }
        if (scenario === "default") {
          await page.getByRole("radiogroup", { name: "model", exact: true }).getByRole("radio", { name: "Default", exact: true }).click();
          await page.waitForFunction(() => window.remote.ready && !window.remote.config.choices.model);
        }
        if (["isolation", "account", "server"].includes(scenario)) {
          await page.evaluate(scenario => {
            if (scenario === "account") window.changeAccount('different-account');
            else if (scenario === "server") window.changeScope('different-source-server/project');
            else window.changeParent('different-parent');
          }, scenario);
          await page.waitForFunction(() => !window.remote.target && Object.keys(window.remote.config.choices).length===0);
          assert.ok(!requests.some(input => input.operation === "delegate"));
        } else {
          if (scenario === "backend") {
            await page.getByRole("tab", { name: "Codex", exact: true }).click();
            await page.getByRole("button", { name: "Codex One", exact: true }).click();
          }
          await page.getByRole("button", { name: "Send remote" }).click();
          await page.waitForFunction(() => window.remote.target.conversation==='child');
          const sent = requests.find(input => input.operation === "delegate");
          if (scenario === "backend") {
            assert.equal(sent.agent, "codex"); assert.equal(sent.model, "codex-one"); assert.ok(!("config_options" in sent));
          } else {
            assert.equal(sent.agent, "deepseek-harness"); assert.ok(!("model" in sent)); assert.ok(!("reasoning_effort" in sent));
            assert.deepEqual(sent.config_options, scenario === "default" ? undefined : { model: "model-two", provider: "provider-one", permission: "ask" });
          }
        }
      }
    }
    assert.deepEqual(pageErrors, []);
  });
});
const receipt = (id, conversation, status, updated, fields = {}) => ({
  server: "server-b",
  request_id: id,
  ...fields,
  task: {
    task_id: id,
    request_id: id,
    conversation_id: conversation,
    turn_id: id + "-turn",
    project_id: "project",
    project_name: "Build project",
    agent: "codex",
    status,
    updated_at: updated,
    ...fields.task,
  },
});

test(
  "delegation list groups conversations while per-round controls retain task authority",
  { skip: !chrome, timeout: 60000 },
  async (context) => {
    requireRunTemp();
    const result = await Bun.build({
      entrypoints: ["spool-remote-agents-fixture"],
      target: "browser",
      plugins: [
        {
          name: "remote-agents-fixture",
          setup(build) {
            // Bun does not implement Vite's URL imports. These diagram-only assets are
            // not requested by this text/approval flow; keep their module contract.
            build.onResolve({ filter: /\?url&no-inline$/ }, (args) => ({
              path: args.path,
              namespace: "vite-asset-url",
            }));
            build.onLoad(
              { filter: /.*/, namespace: "vite-asset-url" },
              (args) => ({
                loader: "js",
                contents: `export default ${JSON.stringify("/assets/" + args.path.split("/").at(-1).split("?")[0])};`,
              }),
            );
            build.onResolve(
              { filter: /^spool-remote-agents-fixture$/ },
              () => ({ path: "fixture", namespace: "remote-agents-fixture" }),
            );
            build.onLoad(
              { filter: /.*/, namespace: "remote-agents-fixture" },
              () => ({
                loader: "tsx",
                resolveDir: new URL("..", import.meta.url).pathname,
                contents: `
          import React from 'react';
          import { createRoot } from 'react-dom/client';
          import { useRemoteAgents, RemoteCalls } from './src/remote-agents.tsx';
          import { translator } from './src/i18n.ts';
          window.contexts = []; window.errors = [];
          function Fixture() {
            const remote = useRemoteAgents({ account:'account', originChat:'origin', scope:'project', enabled:true,
              draft:'', focused:false, disabled:false, onDraft(){}, onError(error){window.errors.push(String(error));} });
            return <RemoteCalls remote={remote} t={translator('en')}
              onContext={value => window.contexts.push(JSON.parse(value))}
              onError={error => window.errors.push(String(error))} onOpenChat={() => {}} />;
          }
          createRoot(document.getElementById('root')).render(<Fixture />);
        `,
              }),
            );
          },
        },
      ],
    });
    assert.equal(result.success, true, result.logs.map(String).join("\n"));
    const bundle = await result.outputs[0].text();
    const styles = readStyles(new URL("../src/style.css", import.meta.url));
    const server = Bun.serve({
      hostname: "127.0.0.1",
      port: 0,
      fetch(request) {
        const path = new URL(request.url).pathname;
        if (path === "/fixture.js")
          return new Response(bundle, {
            headers: { "content-type": "text/javascript" },
          });
        if (path === "/style.css")
          return new Response(styles, {
            headers: { "content-type": "text/css" },
          });
        return new Response(
          '<!doctype html><html lang="en"><head><meta name="viewport" content="width=device-width, initial-scale=1"><link rel="stylesheet" href="/style.css"></head><body><main id="root"></main><textarea id="chat-message"></textarea><script type="module" src="/fixture.js"></script></body></html>',
          { headers: { "content-type": "text/html" } },
        );
      },
    });
    context.after(() => server.stop(true));
    const { chromium } = await import("playwright");
    const browser = await chromium.launch({
      executablePath: chrome,
      headless: true,
    });
    context.after(() => browser.close());
    for (const width of [1000, 390])
      await context.test(
        `rendered controls and layout at ${width}px`,
        async (check) => {
          const page = await browser.newPage({
            locale: "en-US",
            viewport: { width, height: 800 },
          });
          check.after(() => page.close());
          page.setDefaultTimeout(5000);
          const errors = [],
            requests = [],
            attentionRequests = [];
          page.on("pageerror", (error) => errors.push(error.message));
          const old = receipt("old", "shared", "completed", 100, {
            title: "Original delegation",
            message: "First round instructions",
            task: { text: "First round result" },
          });
          const latest = receipt("latest", "shared", "awaiting_approval", 300, {
            title: "Renamed continuation",
            message: "Latest round instructions",
            task: {
              agent: "claude",
              progress: "Live progress",
              pending_approval: {
                id: "review",
                title: "Review command",
                review_state: "parent",
                review_reason: "Checking command boundaries",
                fields: [
                  { name: "confirm", label: "Confirm action", type: "boolean" },
                ],
              },
            },
          });
          const localReport = receipt("done", "done-conversation", "completed", 200, {
            server: "local",
            title: "Local review",
          });
          localReport.attentions = [
            {
              attention_id: "answer-text",
              task_id: "done",
              turn_id: "done-turn",
              question: "Should the worker update the configuration?",
              recipient: "user_required",
              state: "awaiting_answer",
            },
            {
              attention_id: "answer-option",
              task_id: "done",
              turn_id: "done-turn",
              question: "Which configuration should the worker use?",
              recipient: "user_required",
              options: ["Use defaults", "Keep current"],
              state: "awaiting_answer",
            },
            {
              attention_id: "return-answer",
              task_id: "done",
              turn_id: "done-turn",
              question: "Should the worker continue?",
              recipient: "user_required",
              state: "awaiting_answer",
            },
            {
              attention_id: "return-worker",
              task_id: "done",
              turn_id: "done-turn",
              question: "The worker is waiting for direction.",
              recipient: "user_required",
              state: "awaiting_worker",
              answer: { revision: 7, text: "Please review this choice." },
            },
          ];
          const calls = [
            old,
            receipt("other-server", "shared", "failed", 200, {
              server: "server-c",
              title: "Another server",
            }),
            receipt("empty-one", "", "stopped", 200),
            receipt("empty-two", "", "interrupted", 200),
            localReport,
            receipt("live", "live-conversation", "running", 200),
            latest,
          ];
          const remoteAttentionCall = calls.find((call) => call.task.task_id === "other-server");
          remoteAttentionCall.attentions = [{
            attention_id: "remote-answer", server: "server-c", task_id: "other-server", turn_id: "other-server-turn",
            question: "Which remote result should remain?", recipient: "user_required", state: "awaiting_answer",
          }];
          let taskResponse;
          await page.route("**/api/federation/agents", async (route) => {
            const input = route.request().postDataJSON();
            requests.push(input);
            let output;
            const call = calls.find(
              (item) =>
                !item.history_only && item.server === input.server &&
                item.task.task_id === input.task_id,
            );
            if (input.operation === "servers")
              output = [
                { id: "server-b", name: "Trusted B" },
                { id: "server-c", name: "Trusted C" },
              ];
            else if (input.operation === "calls") output = calls;
            else if (input.operation === "task") {
              assert.ok(
                call,
                "Every task query must address a real task receipt",
              );
              output = taskResponse ?? call.task;
            } else if (input.operation === "approve") {
              assert.equal(input.task_id, "latest");
              assert.equal(input.approval.turn_id, "latest-turn");
              assert.equal(input.approval.id, "review");
              if (input.approval.decision === "human") {
                assert.equal(input.approval.allow, false);
                latest.task.pending_approval.review_state = "human";
              } else {
                assert.equal(input.approval.content.confirm, true);
                latest.task.status = "completed";
                latest.task.text = "Latest completed result";
                delete latest.task.pending_approval;
              }
              output = { ok: true };
            } else if (input.operation === "cancel") {
              assert.equal(input.task_id, "live");
              call.task.status = "stopped";
              output = call.task;
            } else if (input.operation === "history") {
              output = {
                turns: [
                  {
                    id: "history",
                    messages: [
                      {
                        role: "assistant",
                        text: "Selected conversation history",
                      },
                    ],
                  },
                ],
                next: "",
              };
            } else if (input.operation === "acp-delegation") {
              await route.fulfill({ status: 404, json: { error: "Unsupported operation" } });
              return;
            } else throw new Error("Unexpected operation " + input.operation);
            await route.fulfill({ json: output });
          });
          await page.route("**/api/federation/attention", async (route) => {
            const input = route.request().postDataJSON();
            attentionRequests.push(input);
            const call = calls.find((call) => call.attentions?.some((item) => item.attention_id === input.attention_id));
            const attention = call?.attentions.find((item) => item.attention_id === input.attention_id);
            assert.ok(attention, "Attention submits must address a current item");
            assert.equal(input.server, call.server);
            assert.equal(input.task_id, attention.task_id);
            assert.equal(input.turn_id, attention.turn_id);
            if (input.return === true) {
              attention.state = "returned";
              if (attention.attention_id === "return-worker")
                assert.equal(input.answer_revision, 7);
              else assert.ok(!("answer_revision" in input));
            } else {
              attention.state = "processed";
              attention.answer = {
                revision: 8,
                text: input.text ?? attention.options[input.option - 1],
                by: "user",
              };
            }
            await route.fulfill({ json: { ok: true } });
          });
          await page.goto(server.url.href);
          const trigger = page.getByRole("button", {
            name: /^Agent calls · 6 conversations · 7 executions/,
          });
          await trigger.waitFor();
          const summary = await trigger.textContent();
          for (const state of [
            "Approval required",
            "Running",
            "Failed",
            "Stopped",
            "Interrupted",
            "Completed",
          ])
            assert.ok(summary.includes(state + " 1"), summary);
          await trigger.click();
          const dialog = page.getByRole("dialog");
          const list = dialog.locator(".remote-calls-list");
          assert.equal(await list.getByRole("button").count(), 6);
          await list.getByRole("button", { name: /^Another server/ }).click();
          const legacyQuestion = dialog.getByRole("region", { name: "Attention" });
          await legacyQuestion.getByText("Read-only: Attention is unsupported or the execution has changed.", { exact: true }).waitFor();
          assert.equal(await legacyQuestion.getByRole("button").count(), 0, "Old remote protocols cannot accept Attention answers");
          remoteAttentionCall.task.attention_bridge = true;
          await legacyQuestion.getByRole("textbox", { name: "Your answer" }).waitFor();
          await dialog.getByRole("button", { name: "Back", exact: true }).click();
          const row = list.getByRole("button", {
            name: "Original delegation @Trusted B/Build project · Approval required · 2 visible rounds",
            exact: true,
          });
          await row.waitFor();
          assert.equal(
            await row.locator('svg[aria-hidden="true"]').count(),
            2,
            "Agent icon and chevron are decorative, not extra accessible labels",
          );
          const bounds = await row.boundingBox();
          assert.ok(
            bounds.x >= 0 && bounds.x + bounds.width <= width,
            "List row fits the actual viewport",
          );
          await row.click();
          assert.equal(
            await dialog
              .getByRole("heading", {
                name: "Original delegation",
                exact: true,
              })
              .count(),
            1,
          );
          assert.equal(
            await dialog
              .getByText("Main Agent is reviewing", { exact: true })
              .count(),
            1,
          );
          assert.equal(await dialog.getByRole("form").count(), 0);
          await dialog
            .getByText(
              "Round numbers and title are based on visible calls only (older server or imported history).",
              { exact: true },
            )
            .waitFor();
          assert.equal(
            await dialog
              .getByText("Checking command boundaries", { exact: true })
              .count(),
            1,
          );
          await dialog
            .getByRole("button", {
              name: "Visible round 1 · Completed",
              exact: true,
            })
            .click();
          assert.equal(
            await dialog
              .getByText("First round instructions", { exact: true })
              .count(),
            1,
          );
          assert.equal(
            await dialog
              .getByText("First round result", { exact: true })
              .count(),
            1,
          );
          await dialog
            .getByRole("button", { name: "Use result as context", exact: true })
            .click();
          assert.deepEqual(
            await page.evaluate(() =>
              window.contexts.map(({ remote_task, reference_output }) => ({
                remote_task,
                reference_output,
              })),
            ),
            [{ remote_task: "old", reference_output: "First round result" }],
          );
          await trigger.click();
          await row.click();
          await dialog
            .getByRole("button", { name: "Take over review", exact: true })
            .click();
          await dialog.getByRole("checkbox").waitFor();
          await dialog.getByRole("checkbox").check();
          await dialog
            .getByRole("button", { name: "Allow once", exact: true })
            .click();
          await dialog
            .getByRole("button", { name: "Use result as context", exact: true })
            .waitFor();
          assert.deepEqual(
            requests
              .filter((input) => input.operation === "approve")
              .map((input) => input.approval.decision),
            ["human", "allow"],
          );
          const resume = dialog.getByRole("button", { name: "Continue conversation", exact: true });
          await resume.waitFor(); // 兼容未返回 continuation_blocked 的旧宿主。
          latest.continuation_blocked = true;
          await dialog.getByText("This work conversation cannot be continued.", { exact: true }).waitFor();
          assert.equal(await resume.count(), 0);
          assert.equal(await dialog.getByRole("button", { name: "Use result as context" }).count(), 1);
          await dialog.getByRole("button", { name: "Visible round 1 · Completed" }).click();
          assert.equal(await resume.count(), 0, "An older round cannot continue the same work conversation");
          await dialog
            .getByRole("button", { name: "Remote history", exact: true })
            .click();
          await dialog
            .getByText("Selected conversation history", { exact: true })
            .waitFor();
          assert.equal(
            requests.find((input) => input.operation === "history")
              .conversation_id,
            "shared",
          );
          await dialog
            .getByRole("button", { name: "Back", exact: true })
            .click();
          await dialog
            .getByRole("button", { name: "Back", exact: true })
            .click();
          assert.equal(
            await list
              .getByRole("button", { name: /^Original delegation/ })
              .count(),
            1,
            "A later round's changed title never replaces the original title",
          );
          await list
            .getByRole("button", {
              name: /@Trusted B\/Build project · Running · 1 visible rounds/,
            })
            .click();
          await dialog
            .getByRole("button", { name: "Stop response", exact: true })
            .click();
          await page.waitForFunction(() =>
            document
              .querySelector(".remote-agent-heading")
              ?.textContent.includes("Stopped"),
          );
          await dialog
            .getByRole("button", { name: "Back", exact: true })
            .click();
          await list.getByRole("button", { name: /^Local review/ }).click();
          const report = dialog.getByRole("region", { name: "Worker report (not verified)" });
          assert.equal(await report.count(), 0);
          localReport.latest_work_report = {
            source: "worker_report", status: "blocked", task_id: "done", turn_id: "done-turn",
            reason: "Missing validation input",
          };
          await report.getByText("Missing validation input", { exact: false }).waitFor();
          assert.match(await dialog.getByRole("status").textContent(), /Completed/);
          localReport.latest_work_report.source = "parent_summary";
          localReport.latest_work_report.status = "waiting";
          localReport.context_incomplete = true;
          await dialog.getByRole("region", { name: "Main Agent summary (not verified)" }).waitFor();
          await dialog.getByText("A waiting report does not pause execution.", { exact: true }).waitFor();
          await dialog.getByText("Work context incomplete. Independent verification is unavailable.", { exact: true }).waitFor();
          assert.equal(await report.count(), 0);
          const attentions = dialog.getByRole("region", { name: "Attention" });
          assert.equal(await attentions.count(), 4);
          const freeText = attentions.filter({ hasText: "Should the worker update the configuration?" });
          const freeTextBox = freeText.getByRole("textbox", { name: "Your answer" });
          await freeTextBox.fill("Use the updated configuration.");
          const callsBeforeDraftRefresh = requests.filter((input) => input.operation === "calls").length;
          await new Promise((resolve) => setTimeout(resolve, 1650));
          assert.ok(
            requests.filter((input) => input.operation === "calls").length > callsBeforeDraftRefresh,
            "A calls refresh must occur while the answer draft is present",
          );
          assert.equal(await freeTextBox.inputValue(), "Use the updated configuration.");
          await freeText.getByRole("button", { name: "Submit answer", exact: true }).click();
          await freeText.getByText("Attention · Processed", { exact: true }).waitFor();
          assert.equal(attentionRequests.length, 1);
          assert.equal(await freeText.getByRole("textbox").count(), 0);
          const optionAnswer = attentions.filter({ hasText: "Which configuration should the worker use?" });
          await optionAnswer.getByRole("radio", { name: "Keep current", exact: true }).check();
          await optionAnswer.getByRole("button", { name: "Submit answer", exact: true }).click();
          await optionAnswer.getByText("Keep current", { exact: true }).waitFor();
          const returnAnswer = attentions.filter({ hasText: "Should the worker continue?" });
          await returnAnswer.getByRole("button", { name: "Return to worker", exact: true }).click();
          const returnWorker = attentions.filter({ hasText: "The worker is waiting for direction." });
          await returnWorker.getByRole("button", { name: "Return to worker", exact: true }).click();
          assert.deepEqual(attentionRequests, [
            {
              server: "local", attention_id: "answer-text", task_id: "done", turn_id: "done-turn",
              text: "Use the updated configuration.",
            },
            {
              server: "local", attention_id: "answer-option", task_id: "done", turn_id: "done-turn",
              option: 2,
            },
            {
              server: "local", attention_id: "return-answer", task_id: "done", turn_id: "done-turn",
              return: true,
            },
            {
              server: "local", attention_id: "return-worker", task_id: "done", turn_id: "done-turn",
              return: true, answer_revision: 7,
            },
          ]);
          await dialog.getByRole("button", { name: "Back", exact: true }).click();
          await list.getByRole("button", { name: /^Another server/ }).click();
          assert.equal(await resume.count(), 1, "Another server's conversation ID is independent");
          const remoteQuestion = dialog.getByRole("region", { name: "Attention" });
          await remoteQuestion.getByRole("textbox", { name: "Your answer" }).fill("Keep the remote result");
          await remoteQuestion.getByRole("button", { name: "Submit answer", exact: true }).click();
          await remoteQuestion.getByText("Attention · Processed", { exact: true }).waitFor();
          assert.deepEqual(attentionRequests.at(-1), {server: "server-c", attention_id: "remote-answer", task_id: "other-server", turn_id: "other-server-turn", text: "Keep the remote result"});
          await dialog.getByRole("button", { name: "Back", exact: true }).click();
          // A historical round stays read-only even beside a live, authorized round.
          delete latest.continuation_blocked;
          old.history_only = true;
          old.group_title = "";
          old.task.pending_approval = {
            id: "obsolete",
            review_state: "parent",
            title: "Obsolete",
          };
          latest.task.status = "awaiting_approval";
          latest.task.pending_approval = {
            id: "unsupported",
            review_state: "parent",
            title: "Unsupported",
            unavailable: "Original client only",
          };
          latest.task.updated_at = 400;
          latest.task.turn_id = "renewed-turn";
          latest.latest_work_report = {
            source: "worker_report", status: "progress", task_id: "latest", turn_id: "renewed-turn",
            completed: "Remote scoped review",
          };
          old.latest_work_report = { ...latest.latest_work_report, task_id: "old", turn_id: "old-turn" };
          await list
            .getByRole("button", {
              name: /Original delegation.*Approval required/,
            })
            .waitFor();
          await list
            .getByRole("button", { name: /^Original delegation/ })
            .click();
          assert.equal(
            await dialog
              .getByRole("button", { name: "Take over review", exact: true })
              .count(),
            0,
          );
          assert.equal(await dialog.getByRole("form").count(), 0);
          await dialog.getByRole("region", { name: "Worker report (not verified)" }).getByText("Remote scoped review", { exact: false }).waitFor();
          latest.latest_work_report.server = "server-c";
          await page.waitForFunction(() => !document.querySelector('[aria-label="Worker report (not verified)"]'));
          latest.latest_work_report.server = "server-b";
          await dialog.getByRole("region", { name: "Worker report (not verified)" }).waitFor();
          latest.latest_work_report.turn_id = "obsolete-turn";
          await page.waitForFunction(() => !document.querySelector('[aria-label="Worker report (not verified)"]'));
          await dialog
            .getByRole("button", {
              name: "Visible round 1 · Completed",
              exact: true,
            })
            .click();
          await dialog
            .getByText(
              "Historical remote call. Open the original server to refresh or continue.",
              { exact: true },
            )
            .waitFor();
          assert.equal(await dialog.getByRole("region", { name: "Worker report (not verified)" }).count(), 0);
          for (const name of [
            "Stop response",
            "Continue conversation",
            "Remote history",
            "Take over review",
            "Allow once",
          ])
            assert.equal(
              await dialog.getByRole("button", { name, exact: true }).count(),
              0,
              name,
            );
          assert.equal(
            await dialog
              .getByRole("button", {
                name: "Use result as context",
                exact: true,
              })
              .count(),
            1,
          );
          assert.equal(
            requests.filter(
              (input) => input.operation === "task" && input.task_id === "old",
            ).length,
            0,
          );
          const overflow = await dialog.evaluate(
            (element) => element.scrollWidth > element.clientWidth,
          );
          assert.equal(
            overflow,
            false,
            "The dialog has no horizontal overflow on either client viewport",
          );
          // 仅供展示的账本轮次必须与同一任务的新回执同时保留。
          const unresolved = receipt("reused-task", "", "running", 100, {
            title: "Unresolved execution", history_only: true, execution_issue: "cleanup_unconfirmed",
            task: { turn_id: "turn-x", error: "Original turn cleanup is unconfirmed" },
          });
          delete unresolved.task.conversation_id;
          const currentTurn = receipt("reused-task", "current-conversation", "running", 500, {
            title: "Current execution", execution_issue: "unreachable",
            task: { turn_id: "turn-y", progress: "Current turn progress" },
          });
          const earlierUnresolved = { ...unresolved, task: { ...unresolved.task, turn_id: "turn-w", updated_at: 50 } };
          calls.splice(0, calls.length, earlierUnresolved, unresolved, currentTurn);
          await dialog.getByRole("button", { name: "Back", exact: true }).click();
          const unresolvedRow = list.getByRole("button", { name: /^Unresolved execution.*Stop unconfirmed/ });
          await unresolvedRow.waitFor();
          assert.equal(await list.getByRole("button").count(), 2);
          await page.getByRole("button", { name: /^Agent calls · 2 conversations · 3 executions/ }).waitFor();
          await unresolvedRow.click();
          const unresolvedRounds = dialog.getByRole("navigation", { name: "Delegation rounds" });
          assert.equal(await unresolvedRounds.getByRole("button").count(), 2);
          assert.equal(await unresolvedRounds.locator('[aria-current="true"]').count(), 1);
          await dialog.getByText("Original turn cleanup is unconfirmed", { exact: true }).waitFor();
          for (const name of ["Check execution status", "Stop response", "Take over review", "Allow once", "Continue conversation", "Remote history", "Use result as context"])
            assert.equal(await dialog.getByRole("button", { name, exact: true }).count(), 0, name);
          assert.equal(await dialog.getByRole("form").count(), 0);
          assert.equal(requests.filter((input) => input.operation === "task" && input.task_id === "reused-task").length, 0);
          // 刷新顺序不能将选中的未解决轮次替换为当前轮次。
          calls.reverse();
          unresolved.task.error = "Original turn is still unresolved after refresh";
          await dialog.getByText(unresolved.task.error, { exact: true }).waitFor();
          assert.equal(await dialog.getByText("Current turn progress", { exact: true }).count(), 0);
          await dialog.getByRole("button", { name: "Back", exact: true }).click();
          await list.getByRole("button", { name: /^Current execution/ }).click();
          for (const turn of ["turn-z", undefined]) {
            taskResponse = { ...currentTurn.task, turn_id: turn, progress: "Wrong turn progress" };
            await dialog.getByRole("button", { name: "Check execution status", exact: true }).click();
            await page.waitForFunction(() => {
              const button = [...document.querySelectorAll(".remote-agent-actions button")].find((item) => item.textContent === "Check execution status");
              return button && !button.disabled;
            });
            assert.equal(await dialog.getByText("Current turn progress", { exact: true }).count(), 1);
            assert.equal(await dialog.getByText("Wrong turn progress", { exact: true }).count(), 0);
          }
          assert.equal(requests.filter((input) => input.operation === "task" && input.task_id === "reused-task").length, 2);
          taskResponse = undefined;
          // 已选回执进入新轮次时退回列表，不能将操作权限转移给替代执行。
          currentTurn.task.turn_id = "turn-z";
          currentTurn.task.updated_at = 600;
          currentTurn.task.progress = "Replacement turn progress";
          await list.getByRole("button", { name: /^Current execution/ }).waitFor();
          await unresolvedRow.waitFor();
          assert.equal(await dialog.getByRole("button", { name: "Stop response", exact: true }).count(), 0);
          assert.equal(await dialog.getByText("Replacement turn progress", { exact: true }).count(), 0);
          // 用真实渲染验证超过二十轮后的窗口、缺失轮次与重新加载。
          const longCalls = Array.from({ length: 20 }, (_, index) => {
            const number = index + 6;
            return receipt(
              `round-${number}`,
              "long-conversation",
              "completed",
              number,
              {
                title: `Changed follow-up ${number}`,
                group_title: "Stable long delegation",
                round_number: number,
                total_rounds: 25,
                history_truncated: true,
                task: { text: `Result for round ${number}` },
              },
            );
          });
          calls.splice(0, calls.length, ...longCalls);
          const longRow = list.getByRole("button", {
            name: "Stable long delegation @Trusted B/Build project · Completed · 25 rounds",
            exact: true,
          });
          await longRow.waitFor();
          await list
            .getByText("Showing recent calls; older calls may be omitted.", {
              exact: true,
            })
            .waitFor();
          await longRow.click();
          await dialog
            .getByText(
              "Some rounds are not shown in this recent-call window.",
              { exact: true },
            )
            .waitFor();
          const rounds = dialog.getByRole("navigation", {
            name: "Delegation rounds",
          });
          assert.equal(await rounds.getByRole("button").count(), 20);
          assert.equal(
            await rounds
              .getByRole("button", { name: "Round 1 · Completed", exact: true })
              .count(),
            0,
          );
          await rounds
            .getByRole("button", { name: "Round 6 · Completed", exact: true })
            .click();
          await dialog
            .getByText("Result for round 6", { exact: true })
            .waitFor();
          await dialog
            .getByRole("button", { name: "Use result as context", exact: true })
            .click();
          assert.equal(
            await page.evaluate(() => window.contexts.at(-1).remote_task),
            "round-6",
          );
          await page
            .getByRole("button", {
              name: /^Agent calls · 1 conversations · 20 executions/,
            })
            .click();
          await longRow.click();
          // 中间轮次缺失时仍用服务器序号，不压缩成第一、第二轮。
          calls.splice(0, calls.length, longCalls[0], longCalls.at(-1));
          await rounds
            .getByRole("button", { name: "Round 7 · Completed", exact: true })
            .waitFor({ state: "detached" });
          assert.equal(await rounds.getByRole("button").count(), 2);
          await rounds
            .getByRole("button", { name: "Round 25 · Completed", exact: true })
            .waitFor();
          assert.equal(
            await rounds
              .getByRole("button", { name: "Round 2 · Completed", exact: true })
              .count(),
            0,
          );
          calls.splice(
            0,
            calls.length,
            ...longCalls
              .slice(1)
              .map((item) => ({ ...item, total_rounds: 26 })),
            receipt("round-26", "long-conversation", "completed", 26, {
              title: "Renamed latest continuation",
              group_title: "Stable long delegation",
              round_number: 26,
              total_rounds: 26,
              history_truncated: true,
            }),
          );
          await rounds
            .getByRole("button", { name: "Round 26 · Completed", exact: true })
            .waitFor();
          assert.equal(
            await dialog
              .getByRole("heading", {
                name: "Stable long delegation",
                exact: true,
              })
              .count(),
            1,
          );
          await page.reload();
          await page
            .getByRole("button", {
              name: /^Agent calls · 1 conversations · 20 executions/,
            })
            .click();
          await list
            .getByRole("button", {
              name: "Stable long delegation @Trusted B/Build project · Completed · 26 rounds",
              exact: true,
            })
            .click();
          await rounds
            .getByRole("button", { name: "Round 7 · Completed", exact: true })
            .waitFor();
          await rounds
            .getByRole("button", { name: "Round 26 · Completed", exact: true })
            .waitFor();
          assert.equal(
            await rounds
              .getByRole("button", { name: "Round 6 · Completed", exact: true })
              .count(),
            0,
          );
          assert.equal(
            await dialog.evaluate(
              (element) => element.scrollWidth > element.clientWidth,
            ),
            false,
          );
          assert.deepEqual(errors, []);
          assert.deepEqual(await page.evaluate(() => window.errors), []);
        },
      );
  },
);
