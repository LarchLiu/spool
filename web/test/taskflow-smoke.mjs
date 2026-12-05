import assert from "node:assert/strict";
import { mkdir, writeFile, rm } from "node:fs/promises";
import { createRequire } from "node:module";
import path from "node:path";
import { fileURLToPath } from "node:url";
import react from "@vitejs/plugin-react";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import { createTestViteServer } from "./vite-fixture.mjs";
requireRunTemp();
const root = path.resolve(
  path.dirname(fileURLToPath(import.meta.url)),
  "../..",
);
async function expectColumn(page, index) {
  await page.waitForFunction((index) => {
    const viewport = document.querySelector(".tf-columns");
    const columns = [...viewport.querySelectorAll(".tf-column")];
    const bounds = viewport.getBoundingClientRect();
    const column = columns[index]?.getBoundingClientRect();
    return column && Math.abs(column.left - bounds.left - 16) < 2 &&
      Math.abs(column.width - (viewport.clientWidth - 32)) < 2 &&
      columns.filter((element) => {
        const rect = element.getBoundingClientRect();
        return rect.left >= bounds.left && rect.right <= bounds.right;
      }).length === 1;
  }, index);
}

async function swipe(page, from, to) {
  const cdp = await page.context().newCDPSession(page);
  try {
    await cdp.send("Input.dispatchTouchEvent", {
      type: "touchStart",
      touchPoints: [from],
    });
    for (let step = 1; step <= 8; step++) {
      await cdp.send("Input.dispatchTouchEvent", {
        type: "touchMove",
        touchPoints: [{
          x: from.x + (to.x - from.x) * step / 8,
          y: from.y + (to.y - from.y) * step / 8,
        }],
      });
    }
    await cdp.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
  } finally {
    await cdp.detach();
  }
}

async function swipeColumn(page, forward, index) {
  const bounds = await page.locator(".tf-columns").boundingBox();
  const y = bounds.y + 12; // Start in the board gutter, not on a column.
  await swipe(
    page,
    { x: bounds.x + bounds.width * (forward ? 0.85 : 0.15), y },
    { x: bounds.x + bounds.width * (forward ? 0.15 : 0.85), y },
  );
  await expectColumn(page, index);
}

async function expectTaskNavigation(page, width) {
  const address = page.url();
  const toolbar = page.locator(".tf-board-toolbar");
  assert.equal(await toolbar.getByRole("button", { name: "Project tasks", exact: true }).count(), 0);
  await toolbar.getByRole("tab", { name: "Kanban", exact: true }).waitFor();
  await toolbar.getByRole("tab", { name: "Table", exact: true }).waitFor();
  await page.locator(".tf-card-open").filter({ hasText: "Review the task output" }).click();
  const detail = page.locator(".tf-item-detail");
  const viewTask = detail.getByRole("button", { name: "View task", exact: true });
  const workspaceLink = page.getByRole("link", {
    name: "Open workspace",
    exact: true,
  });
  await page.evaluate(() => {
    window.taskNavigation = [];
    window.originalOpen = window.open;
    window.open = (href, target) => {
      window.taskNavigation.push({ href, target });
      return null;
    };
  });
  try {
    // A real browser popup block retains a manual link inside the board.
    await viewTask.click();
    await workspaceLink.waitFor();
    const taskSearch = "?view=tasks&project=project&task=task-one";
    assert.equal(new URL(await workspaceLink.getAttribute("href"), address).search, taskSearch);
    assert.equal(await workspaceLink.getAttribute("target"), "spool-workspace-owner");
    assert.equal(await workspaceLink.evaluate((element) => {
      const board = element.closest(".tf-board");
      const toolbar = board.querySelector(".tf-board-toolbar");
      const layout = board.querySelector(".tf-board-layout");
      const link = element.getBoundingClientRect();
      return board.getBoundingClientRect().top === 0 &&
        toolbar.getBoundingClientRect().bottom <= link.top &&
        link.bottom <= layout.getBoundingClientRect().top &&
        board.getBoundingClientRect().bottom === innerHeight &&
        document.documentElement.scrollHeight === innerHeight;
    }), true);

    // A successful browser popup is detached, focused, and clears the link.
    await page.evaluate(() => {
      window.open = (href, target) => {
        const opened = {
          href, target, opener: window,
          focus() { window.taskNavigation.push({ href, target, detached: this.opener === null }); },
        };
        return opened;
      };
    });
    await viewTask.click();
    await workspaceLink.waitFor({ state: "hidden" });
    assert.equal(await page.evaluate(() => window.taskNavigation.at(-1).detached), true);

    // Native routing also returns null, after delivering to the main window.
    await page.evaluate(() => {
      window.spoolDesktop = true;
      document.documentElement.dataset.desktopPlatform = "darwin";
      window.open = (href, target) => {
        window.taskNavigation.push({ href, target });
        return null;
      };
    });
    await viewTask.click();
    assert.equal(await workspaceLink.count(), 0);
    assert.equal(await toolbar.getByRole("button", { name: "Project tasks", exact: true }).count(), 0);
    assert.equal(await toolbar.evaluate((element) => element.getBoundingClientRect().top), 0);
    const { href, target } = await page.evaluate(() => window.taskNavigation.at(-1));
    assert.equal(new URL(href, address).search, taskSearch);
    assert.equal(target, "spool-workspace-owner");
    await detail.getByRole("button", { name: "Close", exact: true }).click();
    await page.screenshot({ animations: "disabled", path: path.join(output, `kanban-navigation-desktop-${width}.png`) });
    assert.equal(page.url(), address);
  } finally {
    await page.evaluate(() => {
      window.open = window.originalOpen;
      delete window.originalOpen;
      delete window.taskNavigation;
      delete window.spoolDesktop;
      delete document.documentElement.dataset.desktopPlatform;
    });
  }
}
const { chromium } = createRequire(
  path.join(
    process.env.SPOOL_NODE_MODULES || path.join(root, "web/node_modules"),
    "__taskflow.cjs",
  ),
)("playwright");
const output = path.join(root, "build/artifacts/taskflow");
const cleanup = [],
  errors = [],
  consoleErrors = [],
  writes = [];
const project = { id: "project", name: "Spool project", can_create: true };
const repository = {
  repository: true,
  remotes: ["origin", "backup"],
  branches: ["refs/heads/dev", "refs/heads/release"],
  remote: "origin",
  remote_branches: ["refs/heads/dev", "refs/heads/release"],
  defaults: { remote: "origin", upstream: "refs/heads/dev", target: "refs/heads/dev" },
};
const bot = {
  id: "developer",
  owner_id: "owner",
  version: 1,
  name: "Developer",
  description: "Develop and validate",
  avatar_config: { style: "bottts", seed: "" },
  system_prompt: "Follow the task requirements.",
  backend: "codex",
  model: "fixture-model",
  reasoning_effort: "high",
  permission_mode: "ask",
  roles: ["work", "review", "merge"],
  all_projects: false,
  projects: ["project"],
  disabled: false,
  archived: false,
  deleted: false,
};
const sharedBot = {
  ...bot,
  id: "shared-developer",
  name: "Globally shared developer",
  owner_id: "server",
  version: 3,
  all_projects: true,
  projects: [],
  grants: [],
  roles: ["work"],
};
const config = {
  project_id: "project",
  version: 1,
  owner_id: "owner",
  remote: "origin",
  upstream: "refs/heads/dev",
  target: "refs/heads/dev",
  work_bot: bot.id,
  review_bot: bot.id,
  merge_bot: bot.id,
  review_policy: "human",
  max_review_cycles: 3,
  checks: [],
  grants: [],
  bot_bindings: null,
};
let task = {
  id: "task-one",
  project_id: "project",
  owner_id: "owner",
  version: 5,
  status: "review",
  execution_kind: "work",
  phase: "",
  spec: {
    version: 1,
    title: "Add task review loop",
    description:
      "Develop in a **dedicated worktree**.\n\n- Keep the task identity\n- Respond to review feedback",
    acceptance: "Human approval is required before merge.",
    delivery: "merge_branch",
    completion: "manual",
    remote: "origin",
    upstream: "refs/heads/dev",
    target: "refs/heads/dev",
    review_policy: "human",
    max_review_cycles: 3,
    stage_bots: { work: bot, merge: bot },
    checks: [],
  },
  review: {
    id: "review-one",
    output_run_id: "run-one",
    spec_version: 1,
    commit: "1234567890abcdef1234567890abcdef12345678",
    base_sha: "0000000000000000000000000000000000000000",
    target_sha: "0000000000000000000000000000000000000000",
    summary: "Implemented the loop",
    checks: [],
  },
  result: "Review loops now preserve task identity.",
  available_actions: [
    "request_changes",
    "approve_and_merge",
    "revise",
    "change_bot",
  ],
  review_cycles: 0,
  created_at: 1,
  updated_at: 2,
};
const sessions = [
  {
    id: "human-session",
    title: "Human conversation",
    project_id: "project",
    user_id: "owner",
    backend: "codex",
    origin_kind: "user",
    status: "completed",
    updated_at: 1,
    turns: [],
    transcript: { parts: [] },
  },
  {
    id: "work-session",
    title: "Task development",
    project_id: "project",
    user_id: "owner",
    backend: "codex",
    origin_kind: "project_task",
    task_id: task.id,
    session_role: "work",
    status: "completed",
    updated_at: 2,
    turns: [],
    transcript: { parts: [] },
  },
];
const item = {
  id: "item-one",
  project_id: "project",
  version: 1,
  content_version: 1,
  title: "Review the task output",
  description: "Review the fixed candidate",
  acceptance: "Host verification passes",
  status: "review",
  priority: "P1",
  assignee: "owner",
  labels: ["delivery"],
  collections: ["collection-one"],
  task_id: task.id,
  archived: false,
  deleted: false,
};
const collections = [
    {
      id: "collection-one",
      project_id: "project",
      version: 1,
      name: "Delivery",
      description: "",
      deleted: false,
    },
  ],
  items = [item],
  views = [];
const columnItems = Array.from({length: 20}, (_, index) => ({
  ...item,
  id: `ready-${index + 1}`,
  title: `Ready item ${index + 1}`,
  status: "ready",
  task_id: "",
}));
const bots = [bot],
  tasks = [task];
const server = await createTestViteServer(
  { after: (fn) => cleanup.push(fn) },
  {
    configFile: false,
    root: path.join(root, "web"),
    plugins: [react()],
    server: { host: "127.0.0.1", port: 0 },
  },
);
let browser,
  currentPage,
  passed = false;
try {
  await mkdir(output, { recursive: true });
  await server.listen();
  browser = await chromium.launch({ channel: "chrome", headless: true });
  for (const width of [1440, 500]) {
    const context = await browser.newContext({
        viewport: { width, height: 1000 },
        hasTouch: width <= 720,
        serviceWorkers: "block",
      }),
      page = await context.newPage();
    currentPage = page;
    let filteredTasks;
    let executionSession;
    let canEditBoard = true;
    let boardReadStatus = 200;
    let delayBoardFilter;
    let nextItemResponse;
    let projectConfigured = true;
    let resolutionRequests = 0;
    const setupHint = "Ask a server administrator to configure task settings for this project first.";
    page.setDefaultTimeout(15000);
    page.on("pageerror", (error) => errors.push(String(error)));
    page.on("console", (message) => {
      if (message.type() === "error") consoleErrors.push(message.text());
    });
    await page.addInitScript(() => {
      localStorage.setItem(
        "spool.ui-preferences.v1",
        JSON.stringify({ language: "en", theme: "light" }),
      );
      window.WebSocket = class extends EventTarget {
        readyState = 0;
        send() {}
        close() {
          this.readyState = 3;
        }
      };
    });
    await page.route("**/api/**", async (route) => {
      const request = route.request(),
        url = new URL(request.url()),
        p = url.pathname,
        input = request.method() === "POST" ? request.postDataJSON() : null;
      const json = (value, status = 200) =>
        route.fulfill({
          status,
          contentType: "application/json",
          body: JSON.stringify(value),
        });
      if (input) writes.push({ path: p, input });
      if (p === "/api/me")
        return json({
          user: { id: "owner", nickname: "Owner" },
          csrf: "fixture",
        });
      if (p === "/api/version") return json({ version: "fixture" });
      if (p === "/api/profiles")
        return json({
          revision: 1,
          people: [{ id: "owner", nickname: "Owner" }],
        });
      if (p === "/api/projects/project/task-members")
        return json([
          { id: "owner", nickname: "Owner", username: "owner" },
          { id: "opaque-reviewer", nickname: "Reviewer", username: "alice" },
          { id: "opaque-editor", nickname: "Reviewer", username: "bob" },
        ]);
      if (p === "/api/navigation")
        return json({ projects: [project], chats: sessions });
      if (p === "/api/projects/project/task-repository")
        return json(url.searchParams.get("remote") === "backup"
          ? { ...repository, remote: "backup", remote_branches: ["refs/heads/backup-release"], defaults: { ...repository.defaults, remote: "backup", upstream: "" } }
          : repository);
      if (p === "/api/projects") return json([project]);
      if (p === "/api/agents")
        return json([
          {
            backend: "codex",
            enabled: true,
            installed: true,
            catalog: {
              defaultModel: "fixture-model",
              models: [
                {
                  model: "fixture-model",
                  displayName: "Fixture model",
                  supportedReasoningEfforts: [{ reasoningEffort: "high" }],
                },
              ],
            },
          },
        ]);
      if (p.endsWith("/bots/resolve")) {
        resolutionRequests++;
        if (!projectConfigured) return json({ error: setupHint }, 422);
        return json({
          config_version: config.version,
          target: config.target,
          stage_bots: {
            work: url.searchParams.get("work") === sharedBot.id ? sharedBot : bot,
            ...(url.searchParams.get("delivery") === "merge_branch"
              ? { merge: bot }
              : {}),
            ...(url.searchParams.get("review_policy") === "agent"
              ? { review: bot }
              : {}),
          },
          effective_permissions: {
            work: "ask",
            merge: "ask",
            review: "readOnly",
          },
        });
      }
      if (p.endsWith("/capabilities"))
        return json({
          use: true,
          inspect_config: true,
          maintain: true,
          share: true,
        });
      if (p === "/api/permissions")
        return json({
          backend: "codex",
          default: "ask",
          modes: [{ id: "ask", available: true }],
        });
      if (
        p === "/api/tasks" ||
        p === "/api/projects/project/tasks" ||
        p === "/api/projects/project/task-sessions"
      ) {
        if (input) {
          const created = {
            ...task,
            id: "created-task",
            spec: { ...task.spec, ...input },
            version: 1,
            status: "queued",
            available_actions: ["cancel"],
          };
          tasks.push(created);
          return json(created);
        }
        if (p === "/api/tasks" && filteredTasks && url.searchParams.get("status") === "unfinished") {
          const visible = filteredTasks.filter(({ status }) => status !== "done");
          const after = url.searchParams.get("after");
          const start = after ? visible.findIndex(({ id }) => id === after) + 1 : 0;
          const items = after && !start ? [] : visible.slice(start, start + 2);
          return json({ items, next_cursor: items.length && start + 2 < visible.length ? items.at(-1).id : "" });
        }
        return json({ items: tasks, next_cursor: "" });
      }
      if (p === "/api/bots") {
        if (input) return json({error: "Manage assistants in the server settings."}, 403);
        return json({ items: [...bots, { ...sharedBot, roles: ["work", "review"] }], next_cursor: "" });
      }
      if (p === "/api/projects/project/bots")
        return url.searchParams.get("after") === bot.id
          ? json({ items: [sharedBot], next_cursor: "" })
          : json({ items: bots, next_cursor: bot.id });
      if (p === "/api/projects/project/task-config") {
        if (!projectConfigured) return json({ error: setupHint }, 422);
        if (input)
          Object.assign(config, input, { version: config.version + 1 });
        return json(config);
      }
      if (p === "/api/projects/project/tasks/task-one/actions" && input) {
        assert.equal(input.version, task.version);
        if (input.action === "request_changes") {
          assert.ok(input.feedback);
          task = {
            ...task,
            version: task.version + 1,
            status: input.pause ? "todo" : "queued",
            feedback: input.feedback,
            available_actions: input.pause
              ? ["continue", "revise", "change_bot"]
              : ["cancel"],
          };
          tasks[0] = task;
        }
        return json(task);
      }
      if (p.endsWith("/history"))
        return json({
          specs: [task.spec],
          reviews: [task.review],
          decisions: [],
        });
      if (p.endsWith("/runs") || p.endsWith("/sessions"))
        return json({
          items: [
            {
              id: "run-one",
              kind: "work",
              status: "completed",
              bot,
              session_id: "work-session",
              created_at: 1,
            },
          ],
          next_cursor: "",
        });
      if (p.endsWith("/execution")) return json({ session: executionSession });
      if (p === "/api/chats/work-session/approvals") return json({});
      if (p.endsWith("/actions/action-parent"))
        return json({
          id: "action-parent",
          sequence: 0,
          task_id: task.id,
          kind: "task.created",
          actor_id: "owner",
          spec_version: 1,
          created_at: 0,
          input_action_ids: [],
        });
      if (p.endsWith("/actions"))
        return json({
          items: [
            {
              id: "action-one",
              sequence: 1,
              task_id: task.id,
              kind: "work.completed",
              actor_id: "owner",
              run_id: "run-one",
              spec_version: 1,
              created_at: 1,
              input_action_ids: [],
              caused_by_action_id: "action-parent",
              links: [{ kind: "triggered_by", action_id: "action-parent" }],
            },
          ],
          next_cursor: "",
        });
      if (p.endsWith("/diff"))
        return json({ diff: "diff --git a/task.go b/task.go\n+reviewLoop()" });
      if (p === "/api/projects/project/tasks/task-one") return json(task);
      if (
        p.startsWith("/api/projects/project/tasks/") &&
        !p.slice("/api/projects/project/tasks/".length).includes("/")
      )
        return json(tasks.find((t) => t.id === p.split("/").at(-1)) || {});
      if (p === "/api/project-plugins/project/kanban") {
        const priority = url.searchParams.get("priority");
        if (priority) await delayBoardFilter;
        if (boardReadStatus !== 200)
          return json({ error: "Planning is unavailable." }, boardReadStatus);
        return json({
          items: [...items, ...columnItems].filter((item) => !priority || item.priority === priority),
          collections,
          views,
          tasks,
          can_edit: canEditBoard,
          next_cursor: "",
        });
      }
      if (p === "/api/project-plugins/project/kanban/items") {
        const pending = nextItemResponse;
        nextItemResponse = undefined;
        if (pending && await pending === 409)
          return json({ error: "Could not save the item. Try again." }, 409);
        items.push({
          ...input,
          id: input.id || `new-item-${items.length}`,
          version: 1,
          content_version: 1,
        });
        return json(items.at(-1));
      }
      if (p === "/api/project-plugins/project/kanban/views") {
        views.push({ ...input, id: "view-one", version: 1 });
        return json(views.at(-1));
      }
      if (p.startsWith("/api/chats/")) {
        const session = sessions.find((s) => p.includes(s.id));
        if (p.endsWith("/events"))
          return route.fulfill({
            status: 200,
            contentType: "text/event-stream",
            body: "",
          });
        if (p.endsWith("/workspace"))
          return json({
            path: "/repo/task",
            kind: "worktree",
            available: true,
            workspaces: [],
            pending: false,
          });
        if (p.endsWith("/files")) return json({ path: ".", entries: [] });
        if (p.endsWith("/git"))
          return json({ branch: "dev", clean: true, changes: [] });
        return json(session);
      }
      if (p === "/api/projects/project/files")
        return json({ path: ".", entries: [], truncated: false });
      return json({});
    });
    const address = server.resolvedUrls.local[0];
    await page.goto(address + "?view=tasks&project=project&task=task-one");
    await page.getByRole("heading", { name: "Result", exact: true }).waitFor();
    await page.getByRole("tab", { name: "Requirements", exact: true }).click();
    assert.equal(
      await page
        .locator(".tf-detail strong")
        .filter({ hasText: "dedicated worktree" })
        .count(),
      1,
    );
    await page.getByRole("tab", { name: "Result", exact: true }).click();
    await page
      .getByText("diff --git a/task.go b/task.go", { exact: false })
      .waitFor();
    await page.waitForTimeout(200);
    await page.screenshot({ animations: "disabled", path: path.join(output, `tasks-${width}.png`) });
    await page.evaluate(() => document.documentElement.dataset.theme = "dark");
    await page.screenshot({ animations: "disabled", path: path.join(output, `tasks-dark-${width}.png`) });
    await page.evaluate(() => document.documentElement.dataset.theme = "light");
    if (width === 1440) {
      await page.setViewportSize({ width: 850, height: 1000 });
      assert.equal(await page.locator(".tf-task-row").first().isVisible(), true);
      for (const narrow of [500, 360]) {
        await page.setViewportSize({ width: narrow, height: 800 });
        await page.getByRole("textbox", { name: "Review feedback", exact: true }).waitFor();
        assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true);
        assert.equal(await page.locator(".tf-detail-footer button").evaluateAll((buttons) => buttons.every((button) => {
          const rect = button.getBoundingClientRect();
          return rect.left >= 0 && rect.right <= innerWidth && rect.bottom <= innerHeight;
        })), true);
        await page.screenshot({ animations: "disabled", path: path.join(output, `tasks-review-${narrow}.png`) });
      }
      await page.setViewportSize({ width, height: 1000 });
    }
    await page.locator(".tf-detail-footer").getByRole("button", { name: "More", exact: true }).click();
    await page.getByRole("menuitem", { name: "Revise requirements", exact: true }).click();
    const revision = page.getByRole("dialog", { name: "Revise requirements", exact: true });
    await revision.waitFor();
    await page.keyboard.press("Escape");
    await revision.waitFor({ state: "hidden" });
    if (width === 500) {
      await page.setViewportSize({ width: 360, height: 800 });
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true);
      await page.screenshot({ animations: "disabled", path: path.join(output, "tasks-360.png") });
      await page.setViewportSize({ width, height: 1000 });
      await page.getByRole("region", { name: "Task details", exact: true }).getByRole("button", { name: "Close", exact: true }).click();
      await page.getByRole("textbox", { name: "Search tasks", exact: true }).waitFor();
      await page.locator(".tf-task-row").filter({ hasText: "Add task review loop" }).click();
      await page.getByRole("heading", { name: "Result", exact: true }).waitFor();
    }
    if (width === 1440) {
      await page
        .getByRole("tab", { name: "Action history", exact: true })
        .click();
      await page.locator("#action-one summary").click();
      await page
        .locator("#action-one")
        .getByRole("button", { name: "action-parent", exact: true })
        .first()
        .click();
      await page.locator("#action-parent[open]").waitFor();
      assert.equal(
        new URL(page.url()).searchParams.get("action"),
        "action-parent",
      );
      executionSession = {
        ...sessions[1],
        can_control: false,
        turns: [{
          id: "question-turn",
          status: "running",
          pending_approval: {
            id: "question-request",
            kind: "input",
            title: "Which target should the task use?",
            fields: [{ name: "answer", label: "Target", type: "string", required: true }],
            decisions: [{ id: "submit", kind: "submit", label: "Submit" }],
          },
        }],
      };
      await page.getByRole("tab", { name: "Execution", exact: true }).click();
      const execution = page.getByRole("region", { name: "Task details", exact: true });
      await execution.getByRole("status").filter({ hasText: "Read-only" }).waitFor();
      const question = execution.getByRole("form", { name: "Your input is needed" });
      assert.equal(await question.count(), 0);
      assert.ok(await execution.getByRole("button", { name: "Open session" }).first().isVisible());
      executionSession.can_control = true;
      await question.getByRole("textbox", { name: "Target" }).fill("development");
      await question.getByRole("button", { name: "Submit", exact: true }).click();
      await question.getByRole("button", { name: "Decision sent", exact: true }).waitFor();
      assert.ok(writes.some((w) => w.path === "/api/chats/work-session/approvals" &&
        w.input.id === "question-request" && w.input.turn_id === "question-turn" &&
        w.input.content.answer === "development"));
      executionSession = undefined;
      await page.getByRole("tab", { name: "Result", exact: true }).click();
      await page
        .getByRole("textbox", { name: "Review feedback", exact: true })
        .fill("Add cancellation coverage");
      await page
        .getByRole("checkbox", { name: "Pause after requesting changes" })
        .check();
      await page
        .getByRole("button", {
          name: "Request changes and continue",
          exact: true,
        })
        .click();
      await page
        .getByRole("button", { name: "Continue", exact: true })
        .waitFor();
      assert.equal(
        writes.filter((w) => w.input.action === "request_changes").length,
        1,
      );
    }
    if (width === 1440)
      await page
        .getByRole("textbox", { name: "Search tasks", exact: true })
        .fill("Add task review");
    await page
      .getByRole("button", { name: "Back to chats", exact: true })
      .click();
    assert.equal(new URL(page.url()).searchParams.has("view"), false);
    if (width === 1440) {
      await page.getByRole("button", { name: "Tasks", exact: true }).click();
      assert.equal(
        await page
          .getByRole("textbox", { name: "Search tasks", exact: true })
          .inputValue(),
        "Add task review",
      );
      await page
        .getByRole("button", { name: "Continue", exact: true })
        .waitFor();
    }
    if (width === 1440) {
      filteredTasks = [task, ...["A", "B", "C", "D", "E"].map((label) => ({
        ...task,
        id: `paged-${label}`,
        spec: { ...task.spec, title: `Paged task ${label}` },
      }))];
    }
    await page.goto(address + "?view=tasks&project=project");
    await page.locator(".tf-task-row").first().waitFor();
    if (filteredTasks) {
      const list = page.getByRole("navigation", { name: "Tasks", exact: true });
      const row = (label) => list.getByRole("button", { name: new RegExp(`Paged task ${label}`) });
      await list.getByRole("button", { name: "Show more", exact: true }).click();
      await row("C").waitFor();
      filteredTasks[1] = { ...filteredTasks[1], status: "done" };
      await row("D").waitFor(); // The interval must follow a new page-one anchor.
      assert.equal(await row("A").count(), 0);
      assert.equal(await row("C").count(), 1);
      assert.equal(await row("E").count(), 0); // Do not pull pages the user didn't request.
      assert.equal(await list.locator(".tf-task-row").count(), 4);
      filteredTasks = undefined;
      await page.locator("[data-task-workspace]").getByRole("button", { name: "Refresh", exact: true }).click();
      await row("D").waitFor({ state: "hidden" });
    }
    await page.screenshot({ animations: "disabled", path: path.join(output, `task-list-${width}.png`) });
    // One viewport exercises the legacy owner; the other signs in as a secondary admin.
    const openTaskSettings = page.getByRole("button", { name: "Task settings", exact: true });
    if (width === 500) {
      config.owner_id = "primary-admin";
      config.admin_ids = ["primary-admin"];
      await openTaskSettings.click();
      const readOnly = page.getByRole("dialog", { name: "Task settings", exact: true });
      await readOnly.getByText("Read-only", { exact: true }).waitFor();
      assert.ok(await readOnly.getByRole("button", { name: "Save task settings", exact: true }).isDisabled());
      await page.keyboard.press("Escape");
      await readOnly.waitFor({ state: "hidden" });
      config.admin_ids.push("owner");
    }
    await openTaskSettings.click();
    const taskSettings = page.getByRole("dialog", { name: "Task settings", exact: true });
    const timeoutLabel = "Run time limit (seconds; 0 = unlimited)";
    const projectTimeout = taskSettings.getByRole("spinbutton", { name: timeoutLabel, exact: true });
    await projectTimeout.waitFor();
    const configSections = ["Repository branches", "Assistants", "Review and execution", "Validation checks", "Task permissions"];
    assert.deepEqual(await taskSettings.locator(".tf-config-section h3").allTextContents(), configSections);
    assert.equal(await projectTimeout.inputValue(), String(config.run_timeout_seconds ?? 0));
    const permissionRows = taskSettings.getByRole("group", { name: "Task permissions", exact: true });
    const addPermission = permissionRows.getByRole("button", { name: "Add member permission", exact: true });
    await addPermission.and(taskSettings.locator(":enabled")).waitFor();
    assert.equal(await taskSettings.getByRole("textbox", { name: "Member ID", exact: true }).count(), 0);
    const projectAssistants = taskSettings.getByRole("group", { name: "Project assistants", exact: true });
    const restrictAssistants = projectAssistants.getByRole("checkbox", { name: "Limit to selected assistants", exact: true });
    assert.equal(await restrictAssistants.isChecked(), config.bot_bindings != null);
    if (width === 1440) {
      config.bot_bindings = [{ bot_id: bot.id, roles: ["work"] }];
      config.version++;
      await restrictAssistants.and(projectAssistants.locator(":checked")).waitFor();
      const stages = projectAssistants.locator(".tf-binding-row").getByRole("checkbox");
      assert.deepEqual(await stages.evaluateAll((inputs) => inputs.map((input) => input.checked)), [true, false, false]);
      assert.equal(await taskSettings.getByRole("textbox", { name: "Remote", exact: true }).count(), 0);
      await taskSettings.getByRole("button", { name: "Remote", exact: true }).click();
      await page.getByRole("option", { name: "backup", exact: true }).click();
      await taskSettings.getByRole("button", { name: "Upstream branch", exact: true }).click();
      assert.equal(await page.getByRole("option", { name: "dev", exact: true }).count(), 0);
      await page.getByRole("option", { name: "backup-release", exact: true }).click();
      await taskSettings.getByRole("button", { name: "Remote", exact: true }).click();
      await page.getByRole("option", { name: "origin", exact: true }).click();
      await taskSettings.getByRole("button", { name: "Upstream branch", exact: true }).click();
      await page.getByRole("option", { name: "dev", exact: true }).click();
      await addPermission.click();
      await permissionRows.getByRole("button", { name: "Member", exact: true }).click();
      await page.getByRole("option", { name: "Reviewer (alice)", exact: true }).click();
      await permissionRows.getByRole("switch", { name: "Planning edit", exact: true }).focus();
      await page.keyboard.press("Space");
      assert.equal(await permissionRows.getByRole("switch", { name: "Planning edit", exact: true }).getAttribute("aria-checked"), "true");
      await page.keyboard.press("Space");
      await permissionRows.getByRole("switch", { name: "Review", exact: true }).click();
      await permissionRows.getByRole("button", { name: "Allowed merge branches", exact: true }).click();
      await page.getByRole("option", { name: "dev", exact: true }).click();
      await permissionRows.getByRole("button", { name: "Allowed merge branches", exact: true }).click();
      await page.getByRole("option", { name: "release", exact: true }).click();
      await permissionRows.getByRole("button", { name: "Remove · release", exact: true }).click();
      await addPermission.click();
      await permissionRows.getByRole("button", { name: "Member", exact: true }).last().click();
      assert.ok(await page.getByRole("option", { name: "Reviewer (alice)", exact: true }).isDisabled());
      await page.getByRole("option", { name: "Reviewer (bob)", exact: true }).click();
      await permissionRows.getByRole("button", { name: "Remove", exact: true }).last().click();
    } else {
      assert.equal(await permissionRows.getByRole("button", { name: "Member", exact: true }).innerText(), "Reviewer (alice)");
    }
    const validation = taskSettings.getByRole("group", { name: "Validation checks", exact: true });
    await validation.getByRole("button", { name: "Add check", exact: true }).click();
    await validation.getByRole("textbox", { name: "Name", exact: true }).fill("Type check");
    await validation.getByRole("textbox", { name: "Command arguments, one per line", exact: true }).fill("bun\nrun\ncheck");
    for (const viewport of width === 500 ? [500, 360] : [1440]) {
      await page.setViewportSize({ width: viewport, height: viewport === 360 ? 760 : 1000 });
      await taskSettings.locator(".tf-config-body").evaluate((element) => { element.scrollTop = 0; });
      const fixed = await taskSettings.evaluate((element) => ({
        header: element.querySelector(".tf-config-header").getBoundingClientRect().top,
        footer: element.querySelector(".tf-config-footer").getBoundingClientRect().top,
      }));
      await page.screenshot({ animations: "disabled", path: path.join(output, `task-settings-${viewport}.png`) });
      await permissionRows.getByRole("button", { name: "Member", exact: true }).scrollIntoViewIfNeeded();
      const layout = await taskSettings.evaluate((element) => {
        const bounds = element.getBoundingClientRect();
        const add = element.querySelector(".tf-config-section:last-child .tf-config-section-header > button").getBoundingClientRect();
        const header = element.querySelector(".tf-config-header").getBoundingClientRect();
        const footer = element.querySelector(".tf-config-footer").getBoundingClientRect();
        return {
          header: header.top,
          footer: footer.top,
          footerVisible: footer.bottom <= innerHeight && footer.top > header.bottom,
          addHeight: add.height,
          fits: bounds.left >= 0 && bounds.right <= innerWidth && element.scrollWidth <= element.clientWidth,
          executionInputs: [...element.querySelectorAll(".tf-config-execution .custom-select-trigger, .tf-config-execution input")].map((input) => input.getBoundingClientRect().bottom),
        };
      });
      assert.equal(layout.header, fixed.header, "settings header stays visible while scrolling");
      assert.equal(layout.footer, fixed.footer, "save controls stay visible while scrolling");
      assert.ok(layout.footerVisible && layout.fits);
      assert.ok(layout.addHeight <= 40, "add permission must keep a normal button height");
      if (viewport > 600) assert.equal(new Set(layout.executionInputs).size, 1, "execution settings share one row");
      await page.screenshot({ animations: "disabled", path: path.join(output, `task-settings-permissions-${viewport}.png`) });
      await page.evaluate(() => document.documentElement.dataset.theme = "dark");
      await page.screenshot({ animations: "disabled", path: path.join(output, `task-settings-permissions-dark-${viewport}.png`) });
      await page.evaluate(() => document.documentElement.dataset.theme = "light");
    }
    await page.setViewportSize({ width, height: 1000 });
    await validation.getByRole("button", { name: "Remove", exact: true }).click();
    for (const seconds of [120, 0]) {
      await projectTimeout.fill(String(seconds));
      const saved = page.waitForResponse((response) =>
        response.request().method() === "POST" && new URL(response.url()).pathname === "/api/projects/project/task-config");
      await taskSettings.getByRole("button", { name: "Save task settings", exact: true }).click();
      const input = (await saved).request().postDataJSON();
      assert.equal(input.run_timeout_seconds, seconds);
      assert.equal(Object.hasOwn(input, "admin_ids"), false);
      assert.equal(Object.hasOwn(input, "owner_id"), false);
      assert.deepEqual(input.grants, [{
        user_id: "opaque-reviewer", edit: false, review: true, branches: ["refs/heads/dev"],
      }]);
    }
    if (width === 1440) {
      config.bot_bindings = [];
      config.version++;
      await projectAssistants.locator(".tf-binding-row").waitFor({ state: "hidden" });
      assert.ok(await restrictAssistants.isChecked(), "an empty explicit selection stays enabled");
      config.bot_bindings = null;
      config.version++;
      await restrictAssistants.and(projectAssistants.locator(":not(:checked)")).waitFor();
    }
    await page.keyboard.press("Escape");
    await taskSettings.waitFor({ state: "hidden" });
    const newTask = page.getByRole("button", { name: "New task", exact: true });
    const form = page.getByRole("dialog", { name: "New task", exact: true });
    projectConfigured = false;
    await newTask.click();
    const setupAlert = form.getByRole("alert");
    await setupAlert.filter({ hasText: setupHint }).waitFor();
    assert.equal(await setupAlert.count(), 1);
    assert.equal(resolutionRequests, 0);
    assert.ok(await form.getByRole("button", { name: "Create", exact: true }).isDisabled());
    assert.ok(await form.getByRole("button", { name: "Create and execute", exact: true }).isDisabled());
    await form.getByRole("textbox", { name: "Title", exact: true }).fill("Draft while waiting for setup");
    projectConfigured = true;
    await setupAlert.waitFor({ state: "hidden" });
    await form.getByRole("button", { name: "Create", exact: true }).and(form.locator(":enabled")).waitFor();
    assert.equal(await form.getByRole("textbox", { name: "Title", exact: true }).inputValue(), "Draft while waiting for setup");
    const reviewPolicy = form.getByRole("button", {
      name: "Review policy",
      exact: true,
    });
    await reviewPolicy.focus();
    await reviewPolicy.press("ArrowDown");
    await page.getByRole("option", { name: "Human", exact: true }).waitFor();
    assert.equal(
      await page
        .getByRole("option", { name: "Human", exact: true })
        .evaluate((el) => el === document.activeElement),
      true,
    );
    await page.keyboard.press("Escape");
    assert.equal(await form.isVisible(), true);
    assert.equal(await reviewPolicy.getAttribute("aria-expanded"), "false");
    await form.getByRole("button", { name: "Show more", exact: true }).click();
    await form.getByRole("button", { name: "Show more", exact: true }).waitFor({ state: "hidden" });
    await reviewPolicy.click();
    await page.getByRole("option", { name: "Assistant", exact: true }).click();
    await form.getByRole("button", { name: "Review assistant", exact: true }).click();
    await page.getByRole("option", { name: /^Developer v1/ }).waitFor();
    assert.equal(await page.getByRole("option", { name: /^Globally shared developer/ }).count(), 0);
    await page.keyboard.press("Escape");
    await reviewPolicy.click();
    await page.getByRole("option", { name: "Human", exact: true }).click();
    await form.getByRole("button", { name: "Development assistant", exact: true }).click();
    await page.getByRole("option", { name: /^Globally shared developer v3/ }).click();
    await form.getByText("work · Globally shared developer v3", { exact: false }).waitFor();
    await form
      .getByRole("textbox", { name: "Title", exact: true })
      .fill("Standalone task " + width);
    await form
      .getByRole("button", { name: "Create and execute", exact: true })
      .click();
    await form.waitFor({ state: "hidden" });
    assert.ok(
      writes.some(
        (w) =>
          w.input.title === "Standalone task " + width &&
          w.input.stage_bots.work.id === sharedBot.id &&
          w.input.stage_bots.work.version === sharedBot.version &&
          w.input.config_version === config.version,
      ),
    );
    await page.goto(address + "kanban.html?project=project&account=owner");
    await page.locator(".tf-card-open").filter({ hasText: "Review the task output" }).waitFor();
    for (const name of ["Draft", "Ready", "Working", "Awaiting review", "Completed"]) {
      assert.equal(await page.locator(`.tf-column[aria-label="${name}"]`).getByRole("button",{name:"Add item",exact:true}).count(),
        ["Draft", "Ready"].includes(name) ? 1 : 0);
    }
    await page.locator('.tf-column[aria-label="Draft"]').getByRole("button",{name:"Add item",exact:true}).click();
    const columnForm = page.locator(".tf-item-detail");
    assert.equal(await columnForm.getByRole("button",{name:"Status",exact:true}).innerText(),"Draft");
    await columnForm.getByRole("button",{name:"Close",exact:true}).click();
    await page.locator('.tf-column[aria-label="Ready"]').getByRole("button",{name:"Add item",exact:true}).click();
    const state = columnForm.getByRole("button",{name:"Status",exact:true});
    assert.equal(await state.innerText(),"Ready");
    await state.click();
    assert.deepEqual(await page.getByRole("option").allTextContents(),["Draft","Ready"]);
    await page.keyboard.press("Escape");
    await columnForm.getByRole("textbox",{name:"Title",exact:true}).fill(`Ready from column ${width}`);
    await columnForm.getByRole("button",{name:"Save",exact:true}).click();
    await columnForm.waitFor({state:"hidden"});
    assert.ok(writes.some(w=>w.input.title === `Ready from column ${width}` && w.input.status === "ready"));
    const viewport = page.getByRole("region", { name: "Kanban", exact: true });
    const readOnly = page.getByRole("status").filter({ hasText: "Read-only" });
    const headerAdd = page.locator(".tf-board-content-header").getByRole("button", { name: "Add item", exact: true });
    const priorityFilter = page.locator(".tf-board-filters").getByRole("button", { name: "Priority", exact: true });
    const selectPriority = async (name) => {
      await priorityFilter.click();
      await page.getByRole("option", { name, exact: true }).click();
    };
    const assertWhileFiltering = async (check) => {
      const filterReady = Promise.withResolvers();
      delayBoardFilter = filterReady.promise;
      try {
        const request = page.waitForRequest((request) =>
          new URL(request.url()).searchParams.get("priority") === "P1");
        await selectPriority("P1");
        await request;
        await check();
      } finally {
        filterReady.resolve();
        delayBoardFilter = undefined;
      }
      await selectPriority("All priorities");
      await viewport.getByText("Ready item 1", { exact: true }).waitFor({ state: "attached" });
    };
    const title = columnForm.getByRole("textbox", { name: "Title", exact: true });
    const saveItem = columnForm.getByRole("button", { name: "Save", exact: true });
    const closeItem = columnForm.getByRole("button", { name: "Close", exact: true });
    const convert = columnForm.getByRole("button", { name: "Convert to task", exact: true });
    const openReadyItem = () => viewport.getByText("Ready item 1", { exact: true }).click();
    const refreshBoard = page.locator(".tf-board-toolbar").getByRole("button", { name: "Refresh", exact: true });
    if (width === 1440) await openReadyItem();
    await assertWhileFiltering(async () => {
      assert.equal(await readOnly.count(), 0);
      assert.ok(await headerAdd.isEnabled());
      if (width === 1440) {
        assert.ok(await title.isEnabled());
        assert.ok(await saveItem.isEnabled());
        assert.ok(await convert.isEnabled());
      }
      await headerAdd.click();
      assert.ok(await title.isEnabled());
      assert.equal(await columnForm.getByRole("button", { name: "Priority", exact: true }).innerText(), "P1");
      await closeItem.click();
    });
    await viewport.evaluate((el) => el.scrollTo({ left: 0, behavior: "instant" }));
    const scrollLeft = () => viewport.evaluate((el) => el.scrollLeft);
    const boardBounds = await viewport.boundingBox();
    await page.mouse.move(boardBounds.x + boardBounds.width / 2, boardBounds.y + 12);
    if (width === 500) {
      await expectColumn(page, 0);
      const wheelBurst = (count, deltaY) => viewport.evaluate((el, { count, deltaY }) => {
        for (let i = 0; i < count; i++)
          el.dispatchEvent(new WheelEvent("wheel", { deltaY, bubbles: true, cancelable: true }));
        return el.scrollLeft;
      }, { count, deltaY });
      const smallDelta = await wheelBurst(4, 8);
      assert.ok(smallDelta > 0 && smallDelta < 64, `small wheel deltas moved ${smallDelta}px`);
      await expectColumn(page, 0);
      const nextDelta = await wheelBurst(12, 23);
      assert.ok(nextDelta > 240 && nextDelta < 320, `wheel burst moved ${nextDelta}px before snapping`);
      await expectColumn(page, 1);
    } else {
      await page.mouse.wheel(0, 220);
      await page.waitForFunction(() => document.querySelector(".tf-columns").scrollLeft > 100);
      const left = await scrollLeft();
      await page.mouse.wheel(100, 0);
      await page.waitForFunction((left) => document.querySelector(".tf-columns").scrollLeft > left, left);
    }
    const ready = viewport.getByRole("region", { name: "Ready", exact: true });
    const cards = ready.locator(".tf-column-items");
    const header = ready.getByRole("heading");
    const headerTop = await header.evaluate((el) => el.getBoundingClientRect().top);
    const bounds = await cards.boundingBox();
    const centerX = bounds.x + bounds.width / 2;
    const left = await scrollLeft();
    const readyScroll = () => cards.evaluate((el) => el.scrollTop);
    const waitForReadyScroll = (previous) => page.waitForFunction((previous) =>
      document.querySelector('.tf-column[aria-label="Ready"] .tf-column-items').scrollTop > previous, previous);
    await page.mouse.move(centerX, bounds.y + 80);
    await page.mouse.wheel(0, 350);
    await waitForReadyScroll(0);
    await page.mouse.wheel(170, 0);
    assert.equal(await header.evaluate((el) => el.getBoundingClientRect().top), headerTop);
    assert.equal(await scrollLeft(), left);
    if (width === 500) {
      const before = await readyScroll();
      await swipe(page, { x: centerX, y: bounds.y + 340 }, { x: centerX, y: bounds.y + 100 });
      await waitForReadyScroll(before);
      await swipe(page, { x: bounds.x + bounds.width * 0.8, y: bounds.y + 100 }, { x: bounds.x + bounds.width * 0.2, y: bounds.y + 100 });
      await expectColumn(page, 2);
      assert.equal(await columnForm.isVisible(), false, "swiping a card must not open its editor");
      await swipeColumn(page, false, 1);
      await swipeColumn(page, false, 0);
      await swipeColumn(page, true, 1);
      assert.ok(await readyScroll() > before);
      for (const index of [2, 3]) await swipeColumn(page, true, index);
      await page.locator(".tf-card-open").filter({ hasText: "Review the task output" }).tap();
      await columnForm.getByRole("button", { name: "Close", exact: true }).click();
      await expectColumn(page, 3);
    }
    if (width === 500) {
      assert.equal(await page.locator(".tf-collections").isVisible(), false);
      await page.getByRole("button", { name: "Open sidebar", exact: true }).click();
      await page.getByRole("dialog", { name: "Collections", exact: true }).waitFor();
      await page.keyboard.press("Escape");
      assert.equal(await page.getByRole("button", { name: "Open sidebar", exact: true }).evaluate((element) => element === document.activeElement), true);
      await page.getByRole("button", { name: "Open sidebar", exact: true }).click();
      await page.getByRole("button", { name: "Delivery", exact: true }).click();
      assert.equal(await page.locator(".tf-collections").isVisible(), false);
      await page.getByRole("button", { name: "Open sidebar", exact: true }).click();
      await page.getByRole("button", { name: "New collection", exact: true }).click();
      const collectionDialog = page.getByRole("dialog", { name: "Collection", exact: true });
      await collectionDialog.getByRole("textbox", { name: "Name", exact: true }).fill("Planning");
      await page.keyboard.press("Tab");
      assert.equal(await collectionDialog.evaluate((element) => element.contains(document.activeElement)), true);
      await page.keyboard.press("Escape");
      await collectionDialog.waitFor({ state: "hidden" });
      await page.setViewportSize({ width: 360, height: 800 });
      await expectColumn(page, 3);
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true);
      await page.screenshot({ animations: "disabled", path: path.join(output, "kanban-board-360.png") });
      await page.setViewportSize({ width, height: 1000 });
    }
    await page.screenshot({ animations: "disabled", path: path.join(output, `kanban-board-${width}.png`) });
    await page.evaluate(() => document.documentElement.dataset.theme = "dark");
    await page.screenshot({ animations: "disabled", path: path.join(output, `kanban-board-dark-${width}.png`) });
    await page.evaluate(() => document.documentElement.dataset.theme = "light");
    await expectTaskNavigation(page, width);
    await page.getByRole("button", { name: "More", exact: true }).click();
    await page.getByRole("menuitem", { name: "Export Markdown", exact: true }).waitFor();
    await page.keyboard.press("Escape");
    assert.equal(await page.getByRole("menu", { name: "More", exact: true }).count(), 0);
    await page.getByRole("tab", { name: "Table", exact: true }).click();
    await page
      .getByRole("row")
      .filter({ hasText: "Review the task output" })
      .waitFor();
    if (width === 500)
      await page.getByRole("button", { name: "Open sidebar", exact: true }).click();
    await page
      .getByRole("button", { name: "Save current view", exact: true })
      .click();
    await page
      .getByRole("textbox", { name: "View name", exact: true })
      .fill("My delivery");
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await page
      .getByRole("button", { name: "My delivery", exact: true })
      .first()
      .waitFor();
    if (width === 500)
      await page.getByRole("dialog", { name: "Collections", exact: true }).getByRole("button", { name: "Close sidebar", exact: true }).click();
    const itemPost = (request) => request.method() === "POST" &&
      new URL(request.url()).pathname === "/api/project-plugins/project/kanban/items";
    const pendingItem = async (label, status, check) => {
      const held = Promise.withResolvers();
      nextItemResponse = held.promise;
      try {
        await headerAdd.click();
        await title.fill(label);
        const sent = page.waitForRequest(itemPost);
        await saveItem.click();
        await sent;
        await check(held);
      } finally {
        held.resolve(status);
        nextItemResponse = undefined;
      }
    };
    for (const status of [200, 409]) {
      await pendingItem(`Old draft ${width} (${status})`, status, async (held) => {
        assert.ok(await saveItem.isDisabled());
        await closeItem.click();
        await headerAdd.click();
        const otherTitle = `Other draft ${width} (${status})`;
        await title.fill(otherTitle);
        assert.ok(await saveItem.isEnabled());
        const response = page.waitForResponse((response) => itemPost(response.request()));
        const refreshed = status === 200 ? page.waitForResponse((response) =>
          new URL(response.url()).pathname === "/api/project-plugins/project/kanban") : null;
        held.resolve(status);
        assert.equal((await response).status(), status);
        if (refreshed) {
          await refreshed;
          await page.getByRole("row").filter({ hasText: `Old draft ${width} (${status})` }).waitFor();
        } else {
          // Let the client read the failed response and render before inspecting the new editor.
          await page.evaluate(() => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))));
        }
        assert.equal(await title.inputValue(), otherTitle);
        assert.equal(await columnForm.getByRole("alert").count(), 0);
        assert.ok(await saveItem.isEnabled());
        await closeItem.click();
      });
    }
    await headerAdd.click();
    await title.fill(`A native planning item ${width}`);
    nextItemResponse = Promise.resolve(409);
    await saveItem.click();
    await columnForm.getByRole("alert").filter({ hasText: "Could not save the item. Try again." }).waitFor();
    assert.equal(await title.inputValue(), `A native planning item ${width}`);
    await saveItem.click();
    await page.locator(".tf-item-detail").waitFor({ state: "hidden" });
    await page
      .getByRole("row")
      .filter({ hasText: `A native planning item ${width}` })
      .waitFor();
    await page.screenshot({ animations: "disabled", path: path.join(output, `kanban-${width}.png`) });
    await page.getByRole("tab", { name: "Kanban", exact: true }).click();
    await openReadyItem();
    boardReadStatus = 404;
    await refreshBoard.click();
    await page.getByRole("alert").filter({ hasText: "Planning is unavailable." }).waitFor();
    assert.ok(await headerAdd.isDisabled());
    assert.ok(await title.isDisabled());
    assert.ok(await saveItem.isDisabled());
    assert.ok(await convert.isDisabled());
    assert.equal(await readOnly.count(), 0, "a request error does not confirm read-only access");
    if (width === 500) await closeItem.click();
    await assertWhileFiltering(async () => {
      assert.ok(await headerAdd.isDisabled(), "changing filters must not restore stale edit access");
      if (width === 1440) assert.ok(await convert.isDisabled());
      boardReadStatus = 200;
    });
    assert.ok(await headerAdd.isEnabled());
    if (width === 1440) assert.ok(await convert.isEnabled());
    canEditBoard = false;
    await refreshBoard.click();
    await readOnly.waitFor();
    const draftAdd = viewport.getByRole("region", { name: "Draft", exact: true })
      .getByRole("button", { name: "Add item", exact: true });
    const assertReadOnly = async () => {
      assert.ok(await readOnly.isVisible());
      assert.ok(await headerAdd.isDisabled());
      assert.ok(await draftAdd.isDisabled());
      if (width === 1440) {
        assert.ok(await title.isDisabled());
        assert.ok(await saveItem.isDisabled());
        assert.ok(await convert.isDisabled());
      }
    };
    await assertReadOnly();
    await assertWhileFiltering(assertReadOnly);
    await page.goto(address);
    if (width === 500)
      await page
        .getByRole("button", { name: "Open sidebar", exact: true })
        .click();
    assert.equal(
      await page
        .locator(".sidebar")
        .getByRole("button", { name: "Assistants", exact: true })
        .count(),
      0,
    );
    await page
      .getByRole("button", { name: "Appearance and language", exact: true })
      .click();
    assert.equal(await page.getByRole("tab", { name: "Assistants", exact: true }).count(), 0);
    assert.equal(await page.getByRole("button", { name: "New assistant", exact: true }).count(), 0);
    await page.getByRole("button", { name: "Close settings", exact: true }).click();
    await page.addInitScript(({bot, project, repository}) => {
      const data = {
        section: "Assistants", message: "", version: "fixture",
        settings: {host:"127.0.0.1",port:8787,public_url:"",idle_minutes:15},
        status: {Running:true,Online:[]}, updates:{Enabled:false},
        preferences:{theme:"light",language:"en"}, update_preferences:{},
        users:[
          {id:"owner",username:"owner",nickname:"Owner",disabled:false},
          {id:"other",username:"other",nickname:"Other admin",disabled:false},
          {id:"disabled",username:"disabled",nickname:"Disabled member",disabled:true},
          {id:"outsider",username:"outsider",nickname:"Non-member",disabled:false},
        ],
        bots:[{...bot,id:"builtin-developer",owner_id:"server",all_projects:true,projects:[],roles:["work"]},{...bot,id:"builtin-reviewer",name:"Reviewer",owner_id:"server",all_projects:true,projects:[],roles:["review"]},{...bot,id:"builtin-integrator",name:"Integrator",owner_id:"server",all_projects:true,projects:[],roles:["merge"]}],
        projects:[{...project,path:"/fixture/spool",members:["owner","other","disabled"],member_access:{},member_own_access:{},member_upload:{},archived:false,task_config:{project_id:project.id,version:1,admin_ids:["owner"],owner_id:"owner",remote:"",upstream:"",target:"",checks:[],grants:[],bot_bindings:null},issues:{enabled:false,interval_minutes:60,labels:[],repository:"",user_id:"",assignee_ids:[],backend:"codex"}}],
        agents:[{backend:"codex",enabled:true,installed:true,catalog:{defaultModel:"fixture-model",models:[{model:"fixture-model",displayName:"Fixture model",supportedReasoningEfforts:[{reasoningEffort:"high"}]}]}}],
      };
      const history = new Map(data.bots.map(bot=>[bot.id,[structuredClone(bot)]]));
      window.botWrites=[];
      window.taskConfigWrites=[];
      window.patchTaskConfig=(patch)=>Object.assign(data.projects[0].task_config, patch, {version:data.projects[0].task_config.version+1});
      window.mygo = {
        callWith(method,args,{signal}={}) { signal?.throwIfAborted(); return this.call(method,...args); },
        on:()=>()=>{},
        async call(method, command) {
          if(method === "DesktopSettings.Snapshot") return structuredClone(data);
          if(method === "DesktopSettings.Action" && command.kind === "navigate") return true;
          if(method === "DesktopSettings.BotVersions") return structuredClone(history.get(command) || []);
          if(method === "DesktopSettings.TaskRepository") return structuredClone({ ...repository, remote: "upstream-repo", remotes: ["upstream-repo"], defaults: { ...repository.defaults, remote: "upstream-repo" } });
          if(method !== "DesktopSettings.Execute") throw new Error(`Unexpected bridge method: ${method}`);
          if(command.kind === "save-appearance") { data.preferences={...data.preferences,...command.preferences_patch}; return structuredClone(data); }
          if(command.kind === "save-task-config") {
            const input=command.task_config;
            window.taskConfigWrites.push(structuredClone(input));
            data.projects[0].task_config={...input, version:input.version+1, owner_id:input.admin_ids[0]};
            return structuredClone(data);
          }
          if(!["save-bot","import-bot"].includes(command.kind)) throw new Error(`Unexpected command: ${command.kind}`);
          window.botWrites.push(structuredClone(command));
          const imported=command.kind === "import-bot";
          const input=command.bot;
          const saved={...input,id:imported || !input.id ? `bot-${data.bots.length+1}` : input.id,owner_id:"server",version:imported?1:(input.version||0)+1,updated_by:"server",updated_at:Date.now()};
          if(imported) Object.assign(saved,{all_projects:false,projects:[],grants:[],disabled:true,deleted:false});
          data.bots=data.bots.filter(bot=>bot.id!==saved.id);
          if(!saved.deleted)data.bots.push(saved);
          history.set(saved.id,[...(history.get(saved.id)||[]),saved]);
          return structuredClone({...data,saved_id:saved.id});
        },
      };
    }, {bot,project,repository});
    await page.goto(new URL("/desktop.html", address).href);
    await page.getByRole("heading",{name:"Assistants",exact:true}).waitFor();
    assert.equal(await page.getByRole("dialog").count(),0);
    for(const name of ["Developer","Reviewer","Integrator"]) await page.getByRole("button",{name:new RegExp(`^${name}`)}).waitFor();
    const pending = page.getByRole("region", { name: "Pending changes", exact: true });
    const saveAssistant = pending.getByRole("button", { name: "Save assistant", exact: true });
    const cancelAssistant = pending.getByRole("button", { name: "Cancel", exact: true });
    await page.getByRole("button",{name:/^Developer/}).click();
    assert.equal(await page.getByRole("spinbutton", { name: timeoutLabel, exact: true }).inputValue(), "0");
    await saveAssistant.waitFor({ state: "hidden" });
    assert.equal(await page.getByRole("switch",{name:"All projects",exact:true}).getAttribute("aria-checked"),"true");
    assert.equal(await page.getByRole("switch",{name:"Spool project",exact:true}).count(),0);
    const prompt = page.getByRole("textbox", { name: "System prompt", exact: true });
    const originalPrompt = await prompt.inputValue();
    await prompt.fill("Temporary prompt");
    await saveAssistant.waitFor();
    await prompt.fill(originalPrompt);
    await saveAssistant.waitFor({ state: "hidden" });
    await prompt.fill("Discarded prompt");
    await cancelAssistant.click();
    assert.equal(await prompt.inputValue(), originalPrompt);
    await saveAssistant.waitFor({ state: "hidden" });
    assert.equal(await page.evaluate(() => window.botWrites.length), 0);
    await prompt.fill("Updated default development instructions.");
    await page.locator('nav button[data-section="Appearance"]').click();
    await saveAssistant.click();
    await page.waitForFunction(()=>document.querySelector(".settings-bot-heading p")?.textContent==="v2");
    await saveAssistant.waitFor({ state: "hidden" });
    assert.ok(await page.evaluate(()=>window.botWrites.some(w=>w.bot.id==="builtin-developer" && w.bot.all_projects && w.bot.version===1)));
    await page.getByRole("button",{name:"Back to assistants",exact:true}).click();
    assert.ok((await page.locator(".settings-list").filter({hasText:"Choose or create an assistant"}).innerText()).includes("v2"));
    await page.screenshot({animations:"disabled",path:path.join(output,`bot-list-${width}.png`)});
    const newAssistant = page.getByRole("button", { name: "New assistant", exact: true });
    await newAssistant.click();
    assert.equal(await page.getByRole("spinbutton", { name: timeoutLabel, exact: true }).inputValue(), "0");
    await saveAssistant.click();
    await page.waitForFunction(() => document.activeElement?.getAttribute("aria-label") === "Nickname" && document.activeElement.validity.valueMissing);
    assert.equal(await page.evaluate(() => window.botWrites.length), 1);
    await cancelAssistant.click();
    await newAssistant.waitFor();
    await saveAssistant.waitFor({ state: "hidden" });
    await newAssistant.click();
    await page
      .getByRole("textbox", { name: "Nickname", exact: true })
      .fill("Release helper");
    await page
      .getByRole("textbox", { name: /System prompt/i })
      .fill("Validate release requirements.");
    await page
      .getByRole("button", { name: "Choose your avatar", exact: true })
      .click();
    const picker = page.getByRole("dialog", {
      name: "Choose your avatar",
      exact: true,
    });
    assert.equal(await picker.locator(".avatar-styles button").count(), 4);
    for (const preset of [
      "Bottts",
      "Bottts Neutral",
      "Pixelbot",
      "Voxel Bot",
    ]) {
      await picker.getByRole("button", { name: preset, exact: true }).click();
      assert.equal(
        await picker
          .getByRole("button", { name: preset, exact: true })
          .getAttribute("aria-pressed"),
        "true",
      );
    }
    await picker.getByRole("button", { name: "Avatar 2", exact: true }).click();
    await page.screenshot({ animations: "disabled",
      path: path.join(output, `bot-avatar-${width}.png`),
    });
    await picker
      .getByRole("button", { name: "Save avatar", exact: true })
      .click();
    await picker.waitFor({ state: "hidden" });
    const assistant = page.locator(".settings-bot-editor");
    await assistant.getByRole("button", { name: "Agent", exact: true }).click();
    await page.getByRole("option", { name: "Codex", exact: true }).click();
    await assistant.getByRole("button", {name:"Model",exact:true}).click();
    await page.getByRole("option",{name:"Fixture model",exact:true}).click();
    await assistant.getByRole("button", {name:"Reasoning effort",exact:true}).click();
    await page.getByRole("option",{name:"High",exact:true}).click();
    await assistant.getByRole("switch",{name:"Review assistant",exact:true}).click();
    assert.equal(await assistant.getByRole("switch",{name:"All projects",exact:true}).getAttribute("aria-checked"),"true");
    await assistant.getByRole("switch",{name:"All projects",exact:true}).click();
    await assistant.getByRole("switch",{name:"Spool project",exact:true}).click();
    await assistant.getByRole("button",{name:"Add member permission",exact:true}).click();
    await saveAssistant.click();
    await page.getByRole("alert").filter({ hasText: "Select a person" }).waitFor();
    assert.equal(await page.evaluate(() => window.botWrites.length), 1);
    await assistant.getByRole("button",{name:"Member",exact:true}).click();
    await page.getByRole("option",{name:"Owner",exact:true}).click();
    await assistant.getByRole("switch",{name:"View configuration",exact:true}).click();
    await saveAssistant.click();
    await page.waitForFunction(
      () =>
        document.querySelector(".settings-bot-heading p")?.textContent === "v1",
    );
    assert.ok(
      await page.evaluate(() => window.botWrites.some(
        (w) =>
          w.kind === "save-bot" &&
          w.bot.avatar_config?.style === "voxel-bot" &&
          w.bot.avatar_config?.seed.endsWith(":2") &&
          w.bot.model === "fixture-model" && w.bot.reasoning_effort === "high" &&
          w.bot.roles.includes("review") && !w.bot.all_projects && w.bot.projects.includes("project") && w.bot.grants[0].inspect_config,
      )),
    );
    const nickname = assistant.getByRole("textbox", {
      name: "Nickname",
      exact: true,
    });
    await saveAssistant.waitFor({ state: "hidden" });
    await nickname.focus();
    await page.locator(".settings-main").evaluate(el => {el.scrollTop=0;});
    assert.equal(
      await nickname.evaluate((el) => getComputedStyle(el).outlineStyle),
      "none",
    );
    await page.screenshot({ animations: "disabled", path: path.join(output, `bots-${width}.png`) });
    await page
      .locator('nav button[data-section="Appearance"]')
      .click();
    await page.getByRole("button", { name: "Dark", exact: true }).click();
    await page.locator('nav button[data-section="Assistants"]').click();
    assert.equal(
      await page
        .locator(".settings-bot-editor")
        .getByRole("textbox", { name: "Nickname", exact: true })
        .inputValue(),
      "Release helper",
    );
    await page.evaluate(()=>{document.documentElement.dataset.theme="dark";});
    await page.locator(".settings-main").evaluate(el => {el.scrollTop=0;});
    await page.screenshot({ animations: "disabled",
      path: path.join(output, `bots-dark-${width}.png`),
    });
    assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth <= innerWidth),true);
    await assistant.getByRole("button",{name:"Show",exact:true}).click();
    await assistant.locator(".settings-bot-history details summary").click();
    assert.ok((await assistant.locator(".settings-bot-history").innerText()).includes("server"));
    const download=page.waitForEvent("download");
    await assistant.getByRole("button",{name:"Export configuration",exact:true}).click();
    assert.equal((await download).suggestedFilename(),"spool-bot.json");
    const copyAssistant = assistant.getByRole("button", { name: "Copy", exact: true });
    await copyAssistant.click();
    await saveAssistant.waitFor();
    assert.equal(await nickname.inputValue(), "Release helper (copy)");
    await cancelAssistant.click();
    await newAssistant.waitFor();
    await saveAssistant.waitFor({ state: "hidden" });
    await page.getByRole("button", { name: /^Release helper/ }).click();
    await copyAssistant.click();
    assert.equal(await assistant.getByRole("switch",{name:"All projects",exact:true}).getAttribute("aria-checked"),"false");
    await nickname.fill("Disposable helper");
    await saveAssistant.click();
    await page.waitForFunction(()=>document.querySelector(".settings-bot-heading p")?.textContent==="v1");
    await saveAssistant.waitFor({ state: "hidden" });
    await nickname.fill("Unsaved name");
    await saveAssistant.waitFor();
    await assistant.getByRole("button",{name:"Delete",exact:true}).click();
    await assistant.getByRole("button",{name:"Delete",exact:true}).last().click();
    await page.locator(".settings-list").filter({hasText:"Choose or create an assistant"}).waitFor();
    await saveAssistant.waitFor({ state: "hidden" });
    await page.locator('.settings-bot-upload').setInputFiles({name:"assistant.json",mimeType:"application/json",buffer:Buffer.from(JSON.stringify(bot))});
    await assistant.getByRole("switch",{name:"Disabled",exact:true}).waitFor();
    assert.equal(await assistant.getByRole("switch",{name:"Disabled",exact:true}).getAttribute("aria-checked"),"true");
    assert.equal(await assistant.getByRole("switch",{name:"All projects",exact:true}).getAttribute("aria-checked"),"false");
    await saveAssistant.waitFor({ state: "hidden" });
    await nickname.fill("Unsaved import edit");
    await saveAssistant.waitFor();
    await assistant.getByRole("button", { name: "Back to assistants", exact: true }).click();
    await saveAssistant.waitFor({ state: "hidden" });
    assert.equal(writes.some(w=>w.path==="/api/bots"),false);

    const projectsTab = page.locator('nav button[data-section="Projects"]');
    const openProject = () => page.getByRole("button", { name: /^Spool project/ }).click();
    await projectsTab.click();
    await openProject();
    const projectMembers = page.locator(".settings-group").filter({
      has: page.getByRole("heading", { name: "Users allowed to use this project", exact: true }),
    });
    await projectMembers.waitFor();
    assert.deepEqual(await projectMembers.locator(".settings-row-label").allTextContents(), ["Owner", "Other admin", "Non-member"]);
    await projectMembers.scrollIntoViewIfNeeded();
    await page.screenshot({ animations: "disabled", path: path.join(output, `project-members-${width}.png`) });
    const admins = page.getByRole("group", { name: "Task administrators" });
    const localAdmin = admins.getByRole("checkbox", { name: /^Owner/ });
    const otherAdmin = admins.getByRole("checkbox", { name: /^Other admin/ });
    const saveConfig = page.getByRole("button", { name: "Save task settings" });
    await localAdmin.and(admins.locator(":checked")).waitFor();
    assert.deepEqual(await admins.locator("label").allTextContents(), ["Owner", "Other admin"]);
    const settingsConfig = page.locator(".tf-settings-config");
    assert.deepEqual(await settingsConfig.locator(".tf-config-section h3").allTextContents(), ["Task administrators", ...configSections]);
    await page.getByRole("button", { name: "Remote", exact: true }).filter({ hasText: "upstream-repo" }).waitFor();
    const generalAssistants = settingsConfig.getByRole("group", { name: "Project assistants", exact: true });
    const generalRestriction = generalAssistants.getByRole("checkbox", { name: "Limit to selected assistants", exact: true });
    assert.equal(await generalRestriction.isChecked(), false, "the desktop bridge preserves an unrestricted configuration");
    if (width === 1440) {
      await page.evaluate(() => window.patchTaskConfig({bot_bindings:[{bot_id:"builtin-developer",roles:["work"]}]}));
      await generalRestriction.and(generalAssistants.locator(":checked")).waitFor();
      assert.deepEqual(await generalAssistants.locator(".tf-binding-row").getByRole("checkbox").evaluateAll((inputs) => inputs.map((input) => input.checked)), [true, false, false]);
      await generalRestriction.uncheck();
    }
    for (const [label, name] of [["Development assistant", "Developer"], ["Review assistant", "Reviewer"], ["Merge assistant", "Integrator"]]) {
      await settingsConfig.getByRole("button", { name: label, exact: true }).click();
      await page.getByRole("option", { name: new RegExp(`^${name} ·`) }).click();
    }
    await settingsConfig.getByRole("checkbox", { name: "Limit to selected assistants", exact: true }).check();
    await settingsConfig.getByRole("button", { name: "Review policy", exact: true }).click();
    await page.getByRole("option", { name: "Assistant", exact: true }).click();
    await settingsConfig.getByRole("spinbutton", { name: "Review cycle limit", exact: true }).fill("5");
    await settingsConfig.scrollIntoViewIfNeeded();
    await page.screenshot({ animations: "disabled", path: path.join(output, `task-settings-general-${width}.png`) });
    const settingsPermissions = settingsConfig.getByRole("group", { name: "Task permissions", exact: true });
    await settingsPermissions.getByRole("button", { name: "Add member permission", exact: true }).click();
    await settingsPermissions.getByRole("button", { name: "Member", exact: true }).click();
    await page.getByRole("option", { name: "Other admin", exact: true }).click();
    await settingsPermissions.getByRole("switch", { name: "Planning edit", exact: true }).click();
    await settingsPermissions.getByRole("switch", { name: "Review", exact: true }).click();
    await settingsPermissions.getByRole("button", { name: "Allowed merge branches", exact: true }).click();
    await page.getByRole("option", { name: "release", exact: true }).click();
    assert.equal(await admins.getByRole("checkbox").count(), 2);
    assert.equal(await page.evaluate(() => window.taskConfigWrites.length), 0);
    await localAdmin.uncheck();
    assert.ok(await saveConfig.isDisabled());
    await localAdmin.press("Space");
    assert.ok(await localAdmin.isChecked());
    await otherAdmin.check();
    await admins.scrollIntoViewIfNeeded();
    await page.screenshot({ animations: "disabled", path: path.join(output, `task-admins-${width}.png`) });
    await saveConfig.click();
    await page.waitForFunction(() => window.taskConfigWrites.length === 1);
    assert.deepEqual(await page.evaluate(() => window.taskConfigWrites[0].admin_ids), ["owner", "other"]);
    assert.equal(await page.evaluate(() => window.taskConfigWrites[0].remote), "upstream-repo");
    assert.equal(await page.evaluate(() => window.taskConfigWrites[0].target), "refs/heads/dev");
    assert.equal(await page.evaluate(() => window.taskConfigWrites[0].work_bot), "builtin-developer");
    assert.equal(await page.evaluate(() => window.taskConfigWrites[0].review_bot), "builtin-reviewer");
    assert.equal(await page.evaluate(() => window.taskConfigWrites[0].merge_bot), "builtin-integrator");
    assert.equal(await page.evaluate(() => window.taskConfigWrites[0].review_policy), "agent");
    assert.equal(await page.evaluate(() => window.taskConfigWrites[0].max_review_cycles), 5);
    assert.ok(await page.evaluate(() => window.taskConfigWrites[0].bot_bindings.some((binding) => binding.bot_id === "builtin-reviewer" && binding.roles.includes("review"))));
    assert.equal(await page.evaluate(() => window.taskConfigWrites[0].grants[0].edit && window.taskConfigWrites[0].grants[0].review), true);
    assert.deepEqual(await page.evaluate(() => window.taskConfigWrites[0].grants[0].branches), ["refs/heads/release"]);
    if (width === 1440) {
      await page.evaluate(() => window.patchTaskConfig({bot_bindings:null}));
      await generalRestriction.and(generalAssistants.locator(":not(:checked)")).waitFor();
      await page.evaluate(() => window.patchTaskConfig({bot_bindings:[]}));
      await generalRestriction.and(generalAssistants.locator(":checked")).waitFor();
      assert.equal(await generalAssistants.locator(".tf-binding-row").count(), 0);
      assert.equal(await page.evaluate(() => window.taskConfigWrites.length), 1, "refreshing selections must not save them");
    }
    await page.getByRole("button", { name: "Back to list", exact: true }).click();
    await openProject();
    assert.ok(await localAdmin.isChecked());
    assert.ok(await otherAdmin.isChecked());
    assert.match(await settingsConfig.getByRole("button", { name: "Development assistant", exact: true }).innerText(), /^Developer ·/);
    assert.ok(await settingsConfig.getByRole("checkbox", { name: "Limit to selected assistants", exact: true }).isChecked());
    assert.equal(await settingsPermissions.getByRole("switch", { name: "Review", exact: true }).getAttribute("aria-checked"), "true");
    await page.getByRole("switch", { name: "Enable issue automation", exact: true }).click();
    const taskAssignees = page.locator(".settings-row").filter({
      has: page.getByText("Task assignees (all can control task chats)", { exact: true }),
    });
    await taskAssignees.waitFor();
    assert.deepEqual(await taskAssignees.locator("label").allTextContents(), ["Owner", "Other admin"]);
    await taskAssignees.getByRole("checkbox", { name: "Other admin", exact: true }).check();
    await taskAssignees.scrollIntoViewIfNeeded();
    await page.screenshot({ animations: "disabled", path: path.join(output, `task-assignees-${width}.png`) });
    await context.close();
  }
  assert.deepEqual(errors, []);
  assert.equal(
    consoleErrors.filter((message) =>
      message.includes("Spool rendering failed"),
    ).length,
    0,
    JSON.stringify(consoleErrors),
  );
  passed = true;
  console.log(
    "Taskflow browser passed: fixed review, Markdown, rejection loop action, navigation, native task routing and browser popup fallback, board/table, full-column swiping and horizontal scrolling, saved view, item creation, Bot configuration, standalone Task resolution, desktop/mobile.",
  );
} finally {
  if (passed)
    await Promise.all(
      ["failure.png", "failure.txt"].map((name) =>
        rm(path.join(output, name), { force: true }),
      ),
    );
  if (!passed && currentPage && !currentPage.isClosed()) {
    await currentPage.screenshot({ path: path.join(output, "failure.png") });
    await writeFile(
      path.join(output, "failure.txt"),
      await currentPage.locator("body").innerText(),
    );
  }
  await browser?.close();
  for (const close of cleanup.reverse()) await close();
  await writeFile(
    path.join(output, "console-errors.json"),
    JSON.stringify(consoleErrors, null, 2),
  );
  await writeFile(
    path.join(output, "browser-report.json"),
    JSON.stringify(
      {
        passed,
        errors,
        writes: writes.map((w) => ({ path: w.path, action: w.input.action })),
      },
      null,
      2,
    ),
  );
}
