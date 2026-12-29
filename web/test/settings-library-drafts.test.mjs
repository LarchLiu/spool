import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  LibraryEditor,
  libraryDraft,
  newLibraryEntry,
} from "../.test-build/components/web/src/settings-library.js";
import { createTestViteServer } from "./vite-fixture.mjs";

const t = (key, values = {}) =>
  key.replace(/\{(\w+)\}/g, (_, name) => String(values[name] ?? `{${name}}`));

const nativeSmoke = await readFile(
  new URL("../../cmd/desktop/smoke_library.go", import.meta.url),
  "utf8",
);
const nativeEditor = nativeSmoke.match(
  /const smokeLibraryEditorScript = `([^`]+)`/,
)?.[1];
const settingsSmoke = await readFile(
  new URL("../../cmd/desktop/smoke.go", import.meta.url),
  "utf8",
);
const nativeReady = settingsSmoke.match(
  /const smokeSettingsReadyScript = `([^`]+)`/,
)?.[1];

function nativeLibraryAction(name) {
  const action = nativeSmoke.match(
    new RegExp(`\\{"${name}", \\x60([^\\x60]+)\\x60`),
  )?.[1];
  assert.ok(action, `native Library smoke action is available: ${name}`);
  return action;
}

test("Library references use current project bindings, not the detail snapshot", () => {
  for (const kind of ["mcp", "skill"]) {
    const draft = libraryDraft({
      ...newLibraryEntry(kind),
      id: "resource",
      references: [{ id: "stale", name: "Stale snapshot" }],
    });
    draft.body = "Unsaved skill body";
    const before = structuredClone(draft);
    const key = kind === "mcp" ? "mcps" : "skills";
    const project = {
      id: "current",
      name: "Current project",
      library_bindings: { mcps: [], skills: [], [key]: [draft.entry.id] },
    };
    const render = (projects) =>
      renderToStaticMarkup(
        createElement(LibraryEditor, { draft, projects, onChange() {}, t }),
      );
    assert.match(render([project]), /Current project/);
    assert.doesNotMatch(render([project]), /Stale snapshot/);
    assert.match(
      render([{ ...project, name: "Renamed project" }]),
      /Renamed project/,
    );
    assert.match(render([]), /No project references/);
    // Explicit removal must not fall back to an older public summary.
    assert.doesNotMatch(
      render([
        {
          ...project,
          library_bindings: { mcps: [], skills: [] },
          library: [{ id: "resource", kind }],
        },
      ]),
      /Current project/,
    );
    assert.match(
      render([
        {
          ...project,
          library_bindings: undefined,
          library: [{ id: "resource", kind }],
        },
      ]),
      /Current project/,
    );
    assert.deepEqual(
      draft,
      before,
      "live references must not change the draft",
    );
  }
});

const fixture = `
import "/src/style.css";
import "/src/settings.css";
import { createElement as h, useState } from "react";
import { createRoot } from "react-dom/client";
import { LibraryPage, newLibraryEntry } from "/src/settings-library.tsx";
import { PendingSettingsProvider } from "/src/settings-pending.tsx";
import { SettingsChanges } from "/src/settings-changes.tsx";
const t = ${t.toString()};
const details = Object.fromEntries(["a", "b"].map(id => [id, {
  ...newLibraryEntry("mcp"), id, name: id.toUpperCase(),
  mcp: { transport: "http", url: "https://example.test/" + id },
  header_keys: ["Authorization"],
  references: [{ id: "stale", name: "Stale snapshot" }],
}]));
window.commands = [];
function App() {
  const [data, setData] = useState({
    settings: {}, status: { PendingChanges: [] },
    library: Object.values(details),
    projects: [{ id: "p", name: "Current project", library_bindings: { mcps: ["a"], skills: [] } }],
  });
  window.updateProjects = projects => setData(old => ({ ...old, projects }));
  const run = async command => {
    window.commands.push(structuredClone(command));
    if (command.kind === "read-library")
      return { library_detail: structuredClone(details[command.target]) };
    if (command.kind === "save-library") {
      const id = command.item.id || "saved-" + command.item.kind;
      const saved = { ...command.item, id, revision: "saved", references: [] };
      details[id] = saved;
      setData(old => ({ ...old, library: [...old.library.filter(item => item.id !== id), saved] }));
      return { saved_id: id };
    }
    if (command.kind === "delete-library") {
      delete details[command.target];
      setData(old => ({ ...old, library: old.library.filter(item => item.id !== command.target) }));
      return {};
    }
    throw new Error("Unexpected command: " + command.kind);
  };
  return h(PendingSettingsProvider, { reveal() {} },
    h("section", { "data-page": "Library" },
      h("fieldset", { className: "settings-page-controls" },
        h(LibraryPage, { data, run, t }))),
    h(SettingsChanges, { data, run, t }));
}
createRoot(document.getElementById("root")).render(h(App));
`;

async function libraryBrowser(context) {
  const id = "virtual:library-draft-regression";
  const server = await createTestViteServer(context, {
    root: fileURLToPath(new URL("..", import.meta.url)),
    configFile: false,
    logLevel: "error",
    server: { host: "127.0.0.1", port: 0 },
    plugins: [
      {
        name: "library-draft-regression",
        resolveId(source) {
          if (source === id) return "\0" + id;
        },
        load(source) {
          if (source === "\0" + id) return fixture;
        },
        configureServer(server) {
          server.middlewares.use((request, response, next) => {
            if (request.url !== "/library-regression") return next();
            response.setHeader("Content-Type", "text/html");
            response.end(
              '<div id="root"></div><script type="module" src="/@id/' +
                id +
                '"></script>',
            );
          });
        },
      },
    ],
  });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({
    executablePath: process.env.CHROME_BIN,
    headless: true,
  });
  context.after(() => browser.close());
  const page = await browser.newPage({ locale: "en-US" });
  page.setDefaultTimeout(10_000);
  await page.goto(
    `http://127.0.0.1:${server.httpServer.address().port}/library-regression`,
  );
  await page.locator('[data-entity-id="a"]').waitFor();
  return page;
}

test(
  "Library tabs expose their panel, support keyboard selection and scroll in narrow layouts",
  {
    timeout: 30_000,
    skip:
      !process.env.CHROME_BIN &&
      "Set CHROME_BIN to run the Library tabs browser regression",
  },
  async (context) => {
    const page = await libraryBrowser(context);
    const tabs = page.getByRole("tablist", { name: "Library" });
    const mcps = tabs.getByRole("tab", { name: "MCPs", exact: true });
    const skills = tabs.getByRole("tab", { name: "Skills", exact: true });
    assert.equal(await mcps.getAttribute("aria-selected"), "true");
    assert.equal(await page.getByRole("tabpanel", { name: "MCPs" }).count(), 1);
    await mcps.focus();
    await mcps.press("ArrowRight");
    await page
      .getByRole("button", { name: "New Skill", exact: true })
      .waitFor();
    assert.equal(await skills.getAttribute("aria-selected"), "true");
    assert.equal(
      await page.getByRole("tabpanel", { name: "Skills" }).count(),
      1,
    );
    await skills.press("Home");
    await page.locator('[data-entity-id="a"]').waitFor();
    assert.equal(await mcps.getAttribute("aria-selected"), "true");
    await mcps.press("End");
    await page
      .getByRole("button", { name: "New Skill", exact: true })
      .waitFor();
    assert.equal(await skills.getAttribute("aria-selected"), "true");
    await page.setViewportSize({ width: 390, height: 800 });
    await tabs.evaluate((element) => {
      element.style.width = "130px";
    });
    await mcps.click();
    await page.locator('[data-entity-id="a"]').waitFor();
    await mcps.press("ArrowRight");
    await page.waitForFunction(() => {
      const viewport = document.querySelector(
        '[role="tablist"] .segmented-tabs-viewport',
      );
      const selected = document.querySelector(
        '[role="tab"][aria-selected="true"]',
      );
      const box = viewport.getBoundingClientRect(),
        tab = selected.getBoundingClientRect();
      return (
        viewport.scrollWidth > viewport.clientWidth &&
        viewport.scrollLeft > 0 &&
        tab.left >= box.left - 1 &&
        tab.right <= box.right + 1
      );
    });
    for (const theme of ["light", "dark"]) {
      await page.evaluate((theme) => {
        document.documentElement.dataset.theme = theme;
      }, theme);
      assert.equal(await skills.isVisible(), true);
      assert.equal(
        await page.evaluate(
          () => document.documentElement.scrollWidth <= innerWidth,
        ),
        true,
      );
    }
  },
);

test(
  "native Library smoke edits and submits the visible Skill while retaining a hidden MCP editor",
  {
    timeout: 30_000,
    skip:
      !process.env.CHROME_BIN &&
      "Set CHROME_BIN to run the native smoke selector regression",
  },
  async (context) => {
    const page = await libraryBrowser(context);
    assert.ok(nativeEditor);
    assert.ok(nativeReady);
    await page.evaluate(nativeReady + nativeEditor);
    assert.equal(await page.evaluate(() => smokeLibraryReady()), false);
    await page.locator('[data-entity-id="a"]').click();
    await page.locator("form:visible").waitFor();
    assert.equal(await page.evaluate(() => smokeLibraryReady()), true);
    await page
      .getByRole("button", { name: "Back to list", exact: true })
      .click();
    await page.getByRole("tab", { name: "Skills", exact: true }).click();
    await page.getByRole("button", { name: "New Skill", exact: true }).click();
    await page.locator("form:visible textarea[required]").waitFor();
    assert.equal(await page.locator("form").count(), 2);
    assert.equal(await page.locator("form:visible").count(), 1);
    await page.evaluate(() => {
      window.smokeSetInput = (input, value) => {
        Object.getOwnPropertyDescriptor(
          HTMLInputElement.prototype,
          "value",
        ).set.call(input, value);
        input.dispatchEvent(new Event("input", { bubbles: true }));
      };
      window.smokeSetTextarea = (input, value) => {
        Object.getOwnPropertyDescriptor(
          HTMLTextAreaElement.prototype,
          "value",
        ).set.call(input, value);
        input.dispatchEvent(new Event("input", { bubbles: true }));
      };
    });
    // Execute the shipped smoke actions against the real React editor.
    await page.evaluate(nativeLibraryAction("填写不同的显示名"));
    await page.evaluate(nativeLibraryAction("保存 Skill"));
    await page.waitForFunction(() =>
      window.commands.some(
        (command) =>
          command.kind === "read-library" && command.target === "saved-skill",
      ),
    );
    const saves = await page.evaluate(() =>
      window.commands.filter((command) => command.kind === "save-library"),
    );
    assert.equal(saves.length, 1);
    assert.equal(saves[0].item.kind, "skill");
    assert.equal(saves[0].item.name, "项目检查");
    assert.equal(saves[0].item.description, "显示描述");
    assert.equal(
      Buffer.from(saves[0].item.skill.files[0].content, "base64").toString(
        "utf8",
      ),
      "---\nname: project-check\ndescription: Native description\n---\nOn-demand instructions\n",
    );
    await page.waitForFunction(() => smokeLibraryReady());
    await page
      .getByRole("button", { name: "Back to list", exact: true })
      .click();
    await page.getByRole("tab", { name: "MCPs", exact: true }).click();
    await page.locator('[data-entity-id="a"]').click();
    await page.waitForFunction(() => smokeLibraryReady());
    assert.equal(
      await page
        .locator("form:visible")
        .getByLabel("Name", { exact: true })
        .inputValue(),
      "A",
    );
    await page.evaluate(() => {
      document.querySelector(".settings-page-controls").disabled = true;
    });
    assert.equal(await page.evaluate(() => smokeLibraryReady()), false);
  },
);

test(
  "Library keeps each resource and creation draft, with independent pending saves and live references",
  {
    // Cold Vite optimization, browser startup and the full flow share this budget.
    timeout: 30_000,
    skip:
      !process.env.CHROME_BIN &&
      "Set CHROME_BIN to run the real-browser draft regression",
  },
  async (context) => {
    const page = await libraryBrowser(context);
    const form = page.locator("form:visible");
    const input = (name) => form.getByLabel(name, { exact: true });
    // 两种 MCP 编辑表单都验证草稿行为，不依赖配置输入控件的具体形态。
    const jsonInput = () => input("MCP configuration (JSON)");
    const setToken = async (value) => {
      if (await input("Bearer Token").count())
        await input("Bearer Token").fill(value);
      else {
        const config = JSON.parse(await jsonInput().inputValue());
        config.headers = { Authorization: `Bearer ${value}` };
        await jsonInput().fill(JSON.stringify(config));
      }
    };
    const token = async () =>
      (await input("Bearer Token").count())
        ? input("Bearer Token").inputValue()
        : JSON.parse(
            await jsonInput().inputValue(),
          ).headers.Authorization.replace(/^Bearer /, "");
    const setCommand = async (value) => {
      if (await input("MCP command").count())
        await input("MCP command").fill(value);
      else
        await jsonInput().fill(
          JSON.stringify({ transport: "stdio", command: value }),
        );
    };
    const command = async () =>
      (await input("MCP command").count())
        ? input("MCP command").inputValue()
        : JSON.parse(await jsonInput().inputValue()).command;
    const back = () =>
      page.getByRole("button", { name: "Back to list", exact: true }).click();
    const select = (id) => page.locator(`[data-entity-id="${id}"]`).click();
    const pending = (key) =>
      page.locator(`[data-settings-save="library:${key}"]`);
    const waitPending = (count) =>
      page.waitForFunction(
        (count) =>
          document.querySelectorAll("[data-settings-save]").length === count,
        count,
      );

    await select("a");
    assert.match(await form.textContent(), /Current project/);
    assert.doesNotMatch(await form.textContent(), /Stale snapshot/);
    await input("Name").fill("A draft");
    await setToken("token-a");
    await page.evaluate(() =>
      window.updateProjects([
        {
          id: "p",
          name: "Renamed project",
          library_bindings: { mcps: ["a"], skills: [] },
        },
      ]),
    );
    await form.getByText("Renamed project", { exact: true }).waitFor();
    await page.evaluate(() => window.updateProjects([]));
    await form.getByText("No project references.", { exact: true }).waitFor();
    assert.equal(await input("Name").inputValue(), "A draft");
    assert.equal(await token(), "token-a");
    await back();
    await select("b");
    await input("Name").fill("B draft");
    await back();
    await select("a");
    assert.equal(await input("Name").inputValue(), "A draft");
    assert.equal(await token(), "token-a");
    assert.equal(
      await page.evaluate(
        () =>
          window.commands.filter(
            (command) =>
              command.kind === "read-library" && command.target === "a",
          ).length,
      ),
      1,
    );
    await waitPending(2);
    await back();

    await page.getByRole("button", { name: "New MCP", exact: true }).click();
    await input("Name").fill("New MCP draft");
    await setCommand("fixture-tool");
    await back();
    await page.getByRole("tab", { name: "Skills", exact: true }).click();
    await page.getByRole("button", { name: "New Skill", exact: true }).click();
    await input("Name").fill("New Skill draft");
    const body =
      "---\nname: draft-skill\ndescription: Fixture\n---\n\nUnsaved body";
    await input("SKILL.md content").fill(body);
    await back();
    await page.getByRole("button", { name: "New Skill", exact: true }).click();
    assert.equal(await input("SKILL.md content").inputValue(), body);
    await back();
    await page.getByRole("tab", { name: "MCPs", exact: true }).click();
    await page.getByRole("button", { name: "New MCP", exact: true }).click();
    assert.equal(await input("Name").inputValue(), "New MCP draft");
    assert.equal(await command(), "fixture-tool");
    await waitPending(4);

    // Saving an inactive draft must submit that draft, not the visible form.
    await pending("item:a").locator("[data-apply-settings-save]").click();
    await waitPending(3);
    assert.equal(await input("Name").inputValue(), "A draft");
    const savedA = await page.evaluate(() =>
      window.commands.find(
        (command) => command.kind === "save-library" && command.item.id === "a",
      ),
    );
    assert.deepEqual(savedA.credentials?.headers ?? savedA.item.mcp?.headers, {
      Authorization: "Bearer token-a",
    });
    await pending("item:b").locator("[data-cancel-settings-save]").click();
    await waitPending(2);
    assert.equal(
      await input("Name").inputValue(),
      "A draft",
      "canceling B must not reset A",
    );
    await back();
    await select("b");
    assert.equal(await input("Name").inputValue(), "B");
    await back();
    await page.getByRole("button", { name: "New MCP", exact: true }).click();
    assert.equal(await input("Name").inputValue(), "New MCP draft");
    await pending("new:skill").locator("[data-apply-settings-save]").click();
    await waitPending(1);
    assert.equal(await input("SKILL.md content").inputValue(), body);
    const savedSkill = await page.evaluate(() =>
      window.commands.find(
        (command) =>
          command.kind === "save-library" && command.item.kind === "skill",
      ),
    );
    assert.equal(
      Buffer.from(savedSkill.item.skill.files[0].content, "base64").toString(
        "utf8",
      ),
      body,
    );

    // A pending save still reveals its form and honors browser validation.
    await back();
    await page.getByRole("tab", { name: "MCPs", exact: true }).click();
    await page.getByRole("button", { name: "New MCP", exact: true }).click();
    await input("Name").fill("");
    await back();
    await pending("new:mcp").locator("[data-apply-settings-save]").click();
    await input("Name").waitFor();
    assert.equal(
      await input("Name").evaluate((element) => element.validity.valueMissing),
      true,
    );
    assert.equal(
      await page.evaluate(
        () =>
          window.commands.filter((command) => command.kind === "save-library")
            .length,
      ),
      2,
    );
    await input("Name").fill("New MCP draft");
    await pending("new:mcp").locator("[data-apply-settings-save]").click();
    await waitPending(0);
    assert.equal(await command(), "fixture-tool");
  },
);
