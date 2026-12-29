import assert from "node:assert/strict";
import test from "node:test";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import { readStyles } from "../../tools/read-styles.mjs";

const chrome = process.env.CHROME_BIN;

test("remote Antigravity negotiates its own capability, directory and configuration", { skip: !chrome, timeout: 60000 }, async (context) => {
  requireRunTemp();
  const result = await Bun.build({
    entrypoints: ["spool-acp-remote-fixture"],
    target: "browser",
    plugins: [{
      name: "acp-remote-fixture",
      setup(build) {
        build.onResolve({ filter: /\?url&no-inline$/ }, (args) => ({ path: args.path, namespace: "asset" }));
        build.onLoad({ filter: /.*/, namespace: "asset" }, () => ({ loader: "js", contents: 'export default "/unused";' }));
        build.onResolve({ filter: /^spool-acp-remote-fixture$/ }, () => ({ path: "fixture", namespace: "fixture" }));
        build.onLoad({ filter: /.*/, namespace: "fixture" }, () => ({
          loader: "tsx",
          resolveDir: new URL("..", import.meta.url).pathname,
          contents: `
            import React, { useState } from 'react';
            import { createRoot } from 'react-dom/client';
            import { useRemoteAgents, RemoteTargetMenu } from './src/remote-agents.tsx';
            import { AgentModelMenu } from './src/agent-model-menu.tsx';
            import { translator } from './src/i18n.ts';
            const t = translator('en');
            window.errors = [];
            function Fixture() {
              const [draft, setDraft] = useState('@');
              const remote = useRemoteAgents({ account: 'account', originChat: 'parent', scope: 'scope', enabled: true,
                draft, focused: true, disabled: false, onDraft: setDraft, onError: error => window.errors.push(String(error)) });
              window.remote = remote;
              return <>
                <textarea id="chat-message" value={draft} onChange={event => setDraft(event.target.value)} />
                {remote.open && <RemoteTargetMenu remote={remote} t={t} />}
                {remote.target && <>
                  <AgentModelMenu inline agents={remote.agents} selection={remote.selection} agentConfig={remote.config}
                    agentConfigPreview={remote.target.conversation ? undefined : remote.configPreview} t={t} onChange={remote.setSelection} />
                  <button disabled={!remote.ready || remote.busy}
                    onClick={() => remote.send('Analyze ACP').catch(error => window.errors.push(String(error)))}>Send ACP</button>
                  <output data-testid="selection">{remote.selection.backend}</output>
                </>}
              </>;
            }
            createRoot(document.getElementById('root')).render(<Fixture />);
          `,
        }));
      },
    }],
  });
  assert.equal(result.success, true, result.logs.map(String).join("\n"));
  const bundle = await result.outputs[0].text();
  const styles = readStyles(new URL("../src/style.css", import.meta.url));
  const server = Bun.serve({
    hostname: "127.0.0.1",
    port: 0,
    fetch(request) {
      const path = new URL(request.url).pathname;
      if (path === "/fixture.js") return new Response(bundle, { headers: { "content-type": "text/javascript" } });
      if (path === "/style.css") return new Response(styles + '\n#root{display:block;position:relative;margin:40px 16px 0;width:calc(100% - 32px)}.model-popover{position:static;transform:none;width:100%;max-width:none}.remote-target-menu{position:fixed;inset:24px 16px auto;max-height:240px}', { headers: { "content-type": "text/css" } });
      return new Response('<!doctype html><html lang="en"><head><meta name="viewport" content="width=device-width, initial-scale=1"><link rel="stylesheet" href="/style.css"></head><body><main id="root"></main><textarea id="chat-message"></textarea><script type="module" src="/fixture.js"></script></body></html>', { headers: { "content-type": "text/html" } });
    },
  });
  context.after(() => server.stop(true));
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: chrome, headless: true });
  context.after(() => browser.close());
  const capabilities = { dynamic_config: true, delegation: true, config_dependencies: true };
  const option = (id, category, values) => ({
    id, name: id, category, type: "select", current_value: null,
    options: values.map((value) => ({ value, name: value })),
  });
  const codex = { backend: "codex", enabled: true, installed: true, catalog: { defaultModel: "codex-one", models: [{ model: "codex-one", displayName: "Codex One" }] } };
  const dsh = { backend: "deepseek-harness", enabled: true, installed: true, capabilities: { config_catalog: true }, catalog: { models: [] } };
  const acp = { backend: "acp:antigravity", enabled: true, installed: true, capabilities: { config_catalog: true }, catalog: { models: [] } };

  for (const scenario of ["both", "dsh-old", "empty"]) {
    await context.test(scenario, async (check) => {
      const page = await browser.newPage({ locale: "en-US", viewport: { width: 1000, height: 800 } });
      check.after(() => page.close());
      page.setDefaultTimeout(5000);
      const requests = [], pageErrors = [];
      page.on("pageerror", (error) => pageErrors.push(error.message));
      await page.route("**/api/federation/agents", async (route) => {
        const input = route.request().postDataJSON();
        requests.push(input);
        let output;
        if (input.operation === "servers") output = [{ id: "peer", name: "Trusted Peer" }];
        else if (input.operation === "projects") output = [{ id: "target", name: "Target Project", can_create: true }];
        else if (input.operation === "calls") output = [];
        else if (input.operation === "agents") output = [codex];
        else if (input.operation === "dsh-delegation") {
          if (scenario === "dsh-old") { await route.fulfill({ status: 404, json: { error: "Unsupported operation" } }); return; }
          output = { backend: "deepseek-harness", schema_version: 1, peer_generation: "dsh-one", capabilities };
        } else if (input.operation === "agents-dynamic") output = [codex, dsh];
        else if (input.operation === "acp-delegation") output = { backend: "acp:antigravity", schema_version: 1, peer_generation: "acp-one", capabilities };
        else if (input.operation === "agents-acp") output = [acp];
        else if (input.operation === "config") {
          assert.equal(input.agent, "acp:antigravity");
          const values = input.config_options || {};
          output = {
            source: "candidate", scope: "acp-catalog", capabilities, peer_generation: "acp-one", dependencies: values,
            config_options: scenario === "empty" ? [] : [
              option("model", "model", ["model-one", "model-two"]),
              option("thought_level", "thought_level", values.model === "model-two" ? ["high"] : ["low"]),
            ],
          };
        } else if (input.operation === "delegate") {
          output = { task_id: input.request_id, request_id: input.request_id, conversation_id: "child", project_id: "target", agent: input.agent, status: "completed" };
        } else throw new Error("Unexpected operation " + input.operation);
        await route.fulfill({ json: output });
      });
      await page.goto(server.url.href);
      await page.getByRole("option", { name: /Trusted Peer/ }).click();
      await page.getByRole("option", { name: /Target Project/ }).click();
      await page.getByRole("tab", { name: "Antigravity" }).waitFor();
      assert.ok(requests.some((input) => input.operation === "acp-delegation"));
      assert.ok(requests.some((input) => input.operation === "agents-acp"));
      if (scenario === "dsh-old") assert.equal(await page.getByRole("tab", { name: "DeepSeek Harness" }).count(), 0);

      await page.getByRole("tab", { name: "Antigravity" }).click();
      if (scenario === "empty") {
        await page.getByRole("button", { name: "Agent default", exact: true }).click();
        await page.waitForFunction(() => window.remote.selection.backend === "acp:antigravity" && window.remote.ready);
      } else {
        await page.getByRole("radio", { name: "model-two", exact: true }).click();
        await page.waitForFunction(() => window.remote.selection.backend === "acp:antigravity" && window.remote.ready);
      }
      await page.getByRole("button", { name: "Send ACP" }).click();
      await page.waitForFunction(() => window.remote.target && window.remote.target.conversation === "child");
      const sent = requests.find((input) => input.operation === "delegate");
      assert.ok(sent, "delegation was not sent");
      assert.equal(sent.agent, "acp:antigravity");
      assert.ok(!("model" in sent));
      assert.ok(!("reasoning_effort" in sent));
      if (scenario === "empty") assert.ok(!("config_options" in sent));
      else assert.equal(sent.config_options.model, "model-two");
      const configRequests = requests.filter((input) => input.operation === "config");
      assert.ok(configRequests.length > 0 && configRequests.every((input) => input.agent === "acp:antigravity"));
      assert.deepEqual(pageErrors, []);
    });
  }

  await context.test("unavailable resume and selection switch clear resumeConfig without deadlocking", async (check) => {
    const page = await browser.newPage({ locale: "en-US", viewport: { width: 1000, height: 800 } });
    check.after(() => page.close());
    page.setDefaultTimeout(5000);
    const pageErrors = [];
    page.on("pageerror", (error) => pageErrors.push(error.message));
    const priorCall = {
      server: "peer",
      request_id: "prior-acp",
      message: "Prior work",
      task: {
        task_id: "prior-acp",
        request_id: "prior-acp",
        conversation_id: "prior-conv",
        project_id: "target",
        project_name: "Target Project",
        agent: "acp:antigravity",
        config_options: { model: "model-two" },
        status: "completed",
      },
    };
    await page.route("**/api/federation/agents", async (route) => {
      const input = route.request().postDataJSON();
      let output;
      if (input.operation === "servers") output = [{ id: "peer", name: "Trusted Peer" }];
      else if (input.operation === "projects") output = [{ id: "target", name: "Target Project", can_create: true }];
      else if (input.operation === "calls") output = [priorCall];
      else if (input.operation === "agents") output = [codex];
      else if (input.operation === "dsh-delegation") output = { backend: "deepseek-harness", schema_version: 1, peer_generation: "dsh-one", capabilities };
      else if (input.operation === "agents-dynamic") output = [codex, dsh];
      else if (input.operation === "acp-delegation") output = { backend: "acp:antigravity", schema_version: 1, peer_generation: "acp-one", capabilities };
      else if (input.operation === "agents-acp") output = [acp];
      else if (input.operation === "config") {
        output = {
          source: "unavailable", scope: "acp-unavailable", capabilities,
          peer_generation: input.agent === "acp:antigravity" ? "acp-one" : "dsh-one",
          dependencies: input.config_options || {}, config_options: [],
        };
      } else throw new Error("Unexpected operation " + input.operation);
      await route.fulfill({ json: output });
    });
    await page.goto(server.url.href);
    await page.waitForFunction(() => window.remote.calls.length === 1);
    await page.evaluate(() => window.remote.resume(window.remote.calls[0]));
    await page.waitForFunction(() => window.remote.selection.backend === "acp:antigravity" && window.remote.ready === true);
    assert.ok(await page.evaluate(() => window.errors.some((message) => message.includes("could not be restored"))));
    assert.deepEqual(pageErrors, []);
  });
});
