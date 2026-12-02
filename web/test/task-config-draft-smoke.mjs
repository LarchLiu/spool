// Exercise the real Desktop project settings with versioned native bridge replies.
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import { createTestViteServer } from "./vite-fixture.mjs";

const root = fileURLToPath(new URL("../", import.meta.url));
const scratch = requireRunTemp();
const { chromium } = createRequire(
  join(
    process.env.SPOOL_NODE_MODULES || join(root, "node_modules"),
    "__task_config__.cjs",
  ),
)("playwright");
const cleanup = [];
const server = await createTestViteServer(
  { after: (close) => cleanup.push(close) },
  {
    root,
    logLevel: "error",
    optimizeDeps: { entries: ["desktop.html"] },
    server: {
      host: "127.0.0.1",
      port: 0,
      strictPort: false,
      hmr: false,
      watch: null,
    },
  },
);
let context;
try {
  await server.listen();
  context = await chromium.launchPersistentContext(
    join(scratch, "task-settings-chrome"),
    {
      channel: "chrome",
      headless: true,
      locale: "en-US",
    },
  );
  const page = context.pages()[0];
  page.setDefaultTimeout(10_000);
  const errors = [];
  page.on("pageerror", (error) => errors.push(error.message));
  await page.addInitScript(() => {
    const project = {
      id: "project",
      name: "Fixture project",
      path: "/fixture/project",
      members: ["owner", "reviewer"],
      archived: false,
      issues: {
        enabled: false,
        interval_minutes: 60,
        labels: [],
        repository: "",
        user_id: "",
        assignee_ids: [],
        backend: "codex",
      },
    };
    const emptyProject = {
      ...project,
      id: "empty-project",
      name: "Project without members",
      members: null,
    };
    const revokedProject = {
      ...project,
      id: "revoked-project",
      name: "Project after trust revocation",
      members: ["owner"],
      task_config: {
        project_id: "revoked-project",
        version: 1,
        owner_id: "owner",
        admin_ids: ["owner", "revoked"],
        remote: "origin",
        upstream: "refs/heads/main",
        target: "refs/heads/main",
        work_bot: "",
        review_bot: "",
        merge_bot: "",
        review_policy: "human",
        max_review_cycles: 3,
        checks: null,
        grants: [
          { user_id: "owner", edit: true, review: false, branches: null },
          { user_id: "revoked", edit: true, review: false, branches: null },
        ],
      },
    };
    const snapshot = {
      section: "Projects",
      github_path: "",
      github_message: "",
      settings: {
        host: "127.0.0.1",
        port: 8787,
        public_url: "",
        idle_minutes: 15,
      },
      status: { Running: true, Address: "127.0.0.1:8787", Online: [] },
      preferences: { theme: "light", language: "en" },
      update_preferences: {},
      updates: { Enabled: false },
      agents: [],
      bots: [],
      users: [
        { id: "owner", username: "owner", nickname: "Owner", disabled: false },
        {
          id: "reviewer",
          username: "reviewer",
          nickname: "Reviewer",
          disabled: false,
        },
        {
          id: "revoked",
          username: "revoked",
          nickname: "Revoked user",
          disabled: true,
        },
      ],
      projects: [project, emptyProject, revokedProject],
    };
    window.fixture = {
      writes: [],
      projectWrites: [],
      revokedWrites: [],
      initializeOnSave: false,
      rejectNextSnapshot: false,
      previousSnapshot: null,
      readPreviousSnapshot: false,
      update(patch) {
        project.task_config = {
          ...project.task_config,
          ...patch,
          version: project.task_config.version + 1,
        };
      },
    };
    window.mygo = {
      platform: "darwin",
      locale: "en",
      on: () => () => {},
      callWith(method, args, { signal } = {}) {
        signal?.throwIfAborted();
        return this.call(method, ...args);
      },
      async call(method, command) {
        if (method === "DesktopSettings.Snapshot") {
          if (window.fixture.rejectNextSnapshot) {
            window.fixture.rejectNextSnapshot = false;
            throw new Error("Snapshot temporarily unavailable");
          }
          if (window.fixture.readPreviousSnapshot) {
            window.fixture.readPreviousSnapshot = false;
            return window.fixture.previousSnapshot;
          }
          return structuredClone(snapshot);
        }
        if (method === "DesktopSettings.TaskRepository")
          return {
            repository: true,
            remote: "origin",
            remotes: ["origin"],
            branches: ["refs/heads/main"],
            remote_branches: ["refs/heads/main"],
            defaults: {
              remote: "origin",
              upstream: "refs/heads/main",
              target: "refs/heads/main",
            },
          };
        if (
          method === "DesktopSettings.Execute" &&
          command.kind === "save-project"
        ) {
          const input = structuredClone(command.project);
          if (input.id !== emptyProject.id)
            throw new Error(`Unexpected project save: ${input.id}`);
          window.fixture.projectWrites.push(input);
          Object.assign(emptyProject, input);
          return { ...structuredClone(snapshot), saved_id: emptyProject.id };
        }
        if (
          method === "DesktopSettings.Execute" &&
          command.kind === "save-task-config"
        ) {
          const input = structuredClone(command.task_config);
          if (input.project_id === revokedProject.id) {
            window.fixture.revokedWrites.push(input);
            revokedProject.task_config = {
              ...input,
              version: input.version + 1,
            };
            return structuredClone(snapshot);
          }
          window.fixture.writes.push(input);
          if (window.fixture.initializeOnSave) {
            window.fixture.initializeOnSave = false;
            project.task_config = {
              ...input,
              version: 1,
              admin_ids: ["owner"],
              owner_id: "owner",
              review_policy: "human",
              max_review_cycles: 3,
              remote: "origin",
              upstream: "refs/heads/main",
              target: "refs/heads/main",
              work_bot: "builtin-developer",
              review_bot: "builtin-reviewer",
              merge_bot: "builtin-integrator",
              grants: [
                {
                  user_id: "reviewer",
                  edit: true,
                  review: false,
                  branches: [],
                },
              ],
            };
            delete project.task_config.run_timeout_seconds;
            window.fixture.rejectNextSnapshot = true;
          }
          if (input.version !== (project.task_config?.version ?? 0)) {
            throw new Error("The resource changed; refresh before retrying");
          }
          window.fixture.previousSnapshot = structuredClone(snapshot);
          project.task_config = { ...input, version: input.version + 1 };
          return structuredClone(snapshot);
        }
        throw new Error(`Unexpected settings call: ${method}`);
      },
    };
  });
  await page.goto(
    `http://127.0.0.1:${server.httpServer.address().port}/desktop.html`,
  );
  await page.getByRole("button", { name: /Project without members/ }).click();
  const emptyAdmins = page.getByRole("group", { name: "Task administrators" });
  await emptyAdmins.waitFor();
  assert.equal(await emptyAdmins.getByRole("checkbox").count(), 0);
  assert.equal(
    await page.getByRole("button", { name: "Save task settings" }).isDisabled(),
    true,
  );
  await page
    .getByRole("switch", {
      name: /allowed to use this project · Owner$/,
    })
    .click();
  await page.getByRole("button", { name: "Save project", exact: true }).click();
  await emptyAdmins
    .getByRole("checkbox", { name: "Owner", exact: true })
    .waitFor();
  assert.deepEqual(
    await page.evaluate(() =>
      window.fixture.projectWrites.map((p) => p.members),
    ),
    [["owner"]],
    "an empty-member project can be opened and explicitly reauthorized",
  );
  await page.getByRole("button", { name: "Back to list", exact: true }).click();
  await page
    .getByRole("button", { name: /Project after trust revocation/ })
    .click();
  assert.equal(
    await page
      .getByRole("switch", {
        name: /allowed to use this project · Owner$/,
      })
      .getAttribute("aria-checked"),
    "true",
    "revoking one member leaves the other project member authorized",
  );
  const remainingAdmin = page.getByRole("group", {
    name: "Task administrators",
  });
  assert.equal(await remainingAdmin.getByRole("checkbox").count(), 1);
  assert.equal(
    await remainingAdmin
      .getByRole("checkbox", { name: "Owner", exact: true })
      .isChecked(),
    true,
  );
  const grants = page.getByRole("group", {
    name: "Task permissions",
    exact: true,
  });
  const memberGrants = grants.locator(".tf-grant-card");
  await memberGrants
    .last()
    .getByRole("button", { name: "Member", exact: true })
    .getByText("Unavailable")
    .waitFor();
  await memberGrants
    .last()
    .getByRole("button", { name: "Remove", exact: true })
    .click();
  const mergeBranches = memberGrants
    .first()
    .getByRole("button", { name: "Allowed merge branches", exact: true });
  await mergeBranches.click();
  await page.getByRole("option", { name: "main", exact: true }).click();
  await memberGrants
    .first()
    .getByRole("button", { name: "Remove · main", exact: true })
    .click();
  await page
    .getByRole("button", { name: "Save task settings", exact: true })
    .click();
  await page.waitForFunction(() => window.fixture.revokedWrites.length === 1);
  const revokedSave = await page.evaluate(
    () => window.fixture.revokedWrites[0],
  );
  assert.deepEqual(revokedSave.admin_ids, ["owner"]);
  assert.deepEqual(revokedSave.grants, [
    { user_id: "owner", edit: true, review: false, branches: [] },
  ]);
  await page.getByRole("button", { name: "Back to list", exact: true }).click();
  await page.getByRole("button", { name: /Fixture project/ }).click();
  const settings = page
    .locator("section")
    .filter({
      has: page.getByRole("heading", { name: "Task settings", exact: true }),
    })
    .filter({ has: page.getByRole("group", { name: "Task administrators" }) });
  const admin = settings
    .getByRole("group", { name: "Task administrators" })
    .getByRole("checkbox", { name: "Owner" });
  const timeout = settings.getByRole("spinbutton", { name: /Run time limit/ });
  const cycles = settings.getByRole("spinbutton", {
    name: "Review cycle limit",
  });
  const save = settings.getByRole("button", { name: "Save task settings" });
  const conflicts = settings.getByRole("region", {
    name: "Conflicting task settings",
  });
  const viewLatest = conflicts.getByRole("button", {
    name: "View latest values",
  });
  const writes = () => page.evaluate(() => window.fixture.writes);
  await admin.check();
  await timeout.fill("45");
  await page.evaluate(() => {
    window.fixture.initializeOnSave = true;
  });
  await save.click();
  await settings
    .getByRole("alert")
    .getByText("Snapshot temporarily unavailable")
    .waitFor();
  assert.equal(await timeout.inputValue(), "45");
  await settings.getByRole("button", { name: "Refresh", exact: true }).click();
  await settings
    .getByRole("status")
    .getByText("Task settings refreshed. Your edits are still here.")
    .waitFor();
  assert.equal(await timeout.inputValue(), "45");
  assert.deepEqual(
    (await writes()).map((value) => value.version),
    [0],
    "refresh does not write",
  );
  await save.click();
  await page.waitForFunction(() => window.fixture.writes.length === 2);
  const retry = (await writes())[1];
  assert.equal(retry.version, 1);
  assert.equal(retry.run_timeout_seconds, 45);
  assert.equal(retry.work_bot, "builtin-developer");
  assert.equal(retry.upstream, "refs/heads/main");
  assert.deepEqual(retry.grants, [
    { user_id: "reviewer", edit: true, review: false, branches: [] },
  ]);
  await page.evaluate(() => {
    window.fixture.readPreviousSnapshot = true;
  });
  await page.waitForFunction(() => !window.fixture.readPreviousSnapshot);
  assert.equal(
    await timeout.inputValue(),
    "45",
    "an older poll cannot regress a successful save",
  );

  await timeout.fill("60");
  await cycles.fill("5");
  await page.evaluate(() =>
    window.fixture.update({
      run_timeout_seconds: 90,
      target: "refs/heads/another",
      upstream: "",
    }),
  );
  await conflicts.waitFor();
  assert.equal(await timeout.inputValue(), "60");
  assert.equal(await save.isDisabled(), true);
  await viewLatest.click();
  assert.equal(await timeout.inputValue(), "90");
  assert.equal(await timeout.isDisabled(), true);
  await conflicts
    .getByRole("button", { name: "Use latest values for conflicts" })
    .click();
  assert.equal(await timeout.inputValue(), "90");
  assert.equal(
    await cycles.inputValue(),
    "5",
    "keeping latest only drops the conflicting edit",
  );
  await save.click();
  await page.waitForFunction(() => window.fixture.writes.length === 3);
  assert.equal((await writes())[2].version, 3);
  assert.equal((await writes())[2].target, "refs/heads/another");
  assert.equal(
    (await writes())[2].upstream,
    "",
    "inferred Git defaults must not overwrite a concurrent manual change",
  );

  await timeout.fill("120");
  await page.evaluate(() =>
    window.fixture.update({ run_timeout_seconds: 150 }),
  );
  await conflicts.waitFor();
  await viewLatest.click();
  assert.equal(await timeout.inputValue(), "150");
  await conflicts
    .getByRole("button", { name: "Keep draft values for conflicts" })
    .click();
  assert.equal(await timeout.inputValue(), "120");
  await page.evaluate(() =>
    window.fixture.update({ run_timeout_seconds: 180 }),
  );
  await conflicts.waitFor();
  assert.equal(
    await save.isDisabled(),
    true,
    "a newer edit requires new review",
  );
  await viewLatest.click();
  assert.equal(await timeout.inputValue(), "180");
  await conflicts
    .getByRole("button", { name: "Keep draft values for conflicts" })
    .click();
  await save.click();
  await page.waitForFunction(() => window.fixture.writes.length === 4);
  assert.equal((await writes())[3].version, 6);
  assert.equal((await writes())[3].run_timeout_seconds, 120);
  assert.deepEqual(errors, []);
  console.log(
    "Desktop project settings: empty-member authorization, null grant branches after revocation, task initialization and concurrent saves passed",
  );
} catch (error) {
  const page = context?.pages()[0];
  if (page) console.error(await page.locator("body").innerText());
  throw error;
} finally {
  await context?.close();
  for (const close of cleanup.reverse()) await close();
}
