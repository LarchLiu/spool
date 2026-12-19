import assert from "node:assert/strict";
import test from "node:test";
import { requireRunTemp } from "../../tools/test-scratch.mjs";

const chrome = process.env.CHROME_BIN;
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
    const styles = await Bun.file(
      new URL("../src/style.css", import.meta.url),
    ).text();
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
            viewport: { width, height: 800 },
          });
          check.after(() => page.close());
          const errors = [],
            requests = [];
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
          const calls = [
            old,
            receipt("other-server", "shared", "failed", 200, {
              server: "server-c",
              title: "Another server",
            }),
            receipt("empty-one", "", "stopped", 200),
            receipt("empty-two", "", "interrupted", 200),
            receipt("done", "done-conversation", "completed", 200),
            receipt("live", "live-conversation", "running", 200),
            latest,
          ];
          await page.route("**/api/federation/agents", async (route) => {
            const input = route.request().postDataJSON();
            requests.push(input);
            let output;
            const call = calls.find(
              (item) =>
                item.server === input.server &&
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
              output = call.task;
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
            } else throw new Error("Unexpected operation " + input.operation);
            await route.fulfill({ json: output });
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
          // A historical round stays read-only even beside a live, authorized round.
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
