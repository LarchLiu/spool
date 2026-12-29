import assert from "node:assert/strict";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { createTestViteServer } from "./vite-fixture.mjs";

const navigatorDescriptor = Object.getOwnPropertyDescriptor(
  globalThis,
  "navigator",
);
Object.defineProperty(globalThis, "navigator", {
  configurable: true,
  value: { languages: ["en"] },
});
test.after(() => {
  if (navigatorDescriptor)
    Object.defineProperty(globalThis, "navigator", navigatorDescriptor);
  else delete globalThis.navigator;
});

const fixture = `
import "/src/style.css";
import "/src/settings.css";
import { createElement as h, useState } from "react";
import { createRoot } from "react-dom/client";
import { PeoplePage } from "/src/settings-pages.tsx";
import { PendingSettingsProvider } from "/src/settings-pending.tsx";
import { SettingsChanges } from "/src/settings-changes.tsx";
import { translator } from "/src/i18n.ts";
const t = translator("en");
window.commands = [];
function App() {
  const [data, setData] = useState({
    users: [], new_person_admin: true, settings: {}, status: { PendingChanges: [] },
  });
  window.removePeople = () => setData(old => ({ ...old, users: [], new_person_admin: false }));
  const run = async command => {
    window.commands.push(structuredClone(command));
    if (command.kind !== "save-person") throw new Error("Unexpected command");
    const person = { ...command.person, id: command.person.id || "person-" + data.users.length };
    const next = { ...data, new_person_admin: false, saved_id: person.id, users: [...data.users.filter(user => user.id !== person.id), person] };
    setData(next);
    return next;
  };
  return h(PendingSettingsProvider, { reveal() {} },
    h("section", { "data-page": "People" }, h(PeoplePage, { data, run, t })),
    h(SettingsChanges, { data, run, t }));
}
createRoot(document.getElementById("root")).render(h(App));
`;

const id = "virtual:people-administrators";
const server = await createTestViteServer(test, {
  root: fileURLToPath(new URL("..", import.meta.url)),
  configFile: false,
  logLevel: "error",
  appType: "custom",
  server: { host: "127.0.0.1", port: 0, watch: null, hmr: false },
  esbuild: { jsx: "automatic" },
  plugins: [
    {
      name: "people-administrators",
      resolveId(source) {
        if (source === id) return "\0" + id;
      },
      load(source) {
        if (source === "\0" + id) return fixture;
      },
      configureServer(server) {
        server.middlewares.use((request, response, next) => {
          if (request.url !== "/people-regression") return next();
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
const { PeoplePage } = await server.ssrLoadModule("/src/settings-pages.tsx");
const { translator } = await server.ssrLoadModule("/src/i18n.ts");

test("administrator markers are accessible icons on active and disabled member rows", () => {
  for (const language of ["en", "zh-CN", "ja"]) {
    const t = translator(language);
    const html = renderToStaticMarkup(
      createElement(PeoplePage, {
        data: {
          users: [
            { id: "admin", username: "admin", nickname: "Admin", admin: true },
            {
              id: "ordinary",
              username: "ordinary",
              nickname: "Ordinary",
              admin: false,
            },
            {
              id: "disabled",
              username: "disabled",
              nickname: "Disabled",
              admin: true,
              disabled: true,
            },
            {
              id: "external",
              username: "external",
              nickname: "External",
              source_server_id: "source",
            },
          ],
          status: {},
        },
        run() {},
        t,
      }),
    );
    const rows = html.match(/<li\b[^>]*>.*?<\/li>/g);
    assert.equal(rows.length, 4);
    const label = t("Administrator");
    const icon = `role="img" aria-label="${label}" title="${label}"`;
    assert.ok(rows[0].includes(icon));
    assert.ok(rows[3].includes(icon));
    assert.ok(!rows[1].includes(icon));
    assert.ok(!rows[2].includes(icon));
    assert.ok(
      !html.includes(`>${label}<`),
      "the list uses an icon rather than a text badge",
    );
  }
});

test(
  "members can create, grant and revoke administrator roles through the editor",
  {
    timeout: 30_000,
    skip:
      !process.env.CHROME_BIN &&
      "Set CHROME_BIN for the member editor browser regression",
  },
  async (context) => {
    const t = translator("en");
    const { chromium } = await import("playwright");
    const browser = await chromium.launch({
      executablePath: process.env.CHROME_BIN,
      headless: true,
    });
    context.after(() => browser.close());
    const page = await browser.newPage({ locale: "en-US" });
    page.setDefaultTimeout(10_000);
    await page.goto(
      `http://127.0.0.1:${server.httpServer.address().port}/people-regression`,
    );
    const role = page.getByRole("switch", {
      name: t("Administrator"),
      exact: true,
    });
    const create = async (name) => {
      await page
        .getByRole("button", { name: t("New person"), exact: true })
        .click();
      await page
        .getByRole("textbox", { name: "Username", exact: true })
        .fill(name);
      await page
        .getByRole("textbox", { name: "Display name", exact: true })
        .fill(name);
      await page
        .getByLabel("Password", { exact: true })
        .fill("test-password-2026");
    };
    const save = async (count) => {
      await page
        .getByRole("button", { name: t("Save person"), exact: true })
        .click();
      await page.waitForFunction(
        (count) => window.commands.length === count,
        count,
      );
      await page
        .locator('[data-apply-settings-save="person"]')
        .waitFor({ state: "hidden" });
    };
    const back = () =>
      page.getByRole("button", { name: "Back to list", exact: true }).click();
    const lastPerson = () => page.evaluate(() => window.commands.at(-1).person);
    await create("first");
    assert.equal(await role.getAttribute("aria-checked"), "true");
    await save(1);
    assert.equal((await lastPerson()).admin, true);
    await back();
    assert.equal(
      await page
        .getByRole("img", { name: "Administrator", exact: true })
        .count(),
      1,
    );

    await page.locator('[data-entity-id="person-0"]').click();
    await role.click();
    await save(2);
    assert.equal((await lastPerson()).admin, false);
    await back();
    assert.equal(
      await page
        .getByRole("img", { name: "Administrator", exact: true })
        .count(),
      0,
    );

    await create("second");
    assert.equal(await role.getAttribute("aria-checked"), "false");
    await save(3);
    assert.equal("admin" in (await lastPerson()), false);
    await role.click();
    await save(4);
    assert.equal((await lastPerson()).admin, true);
    await back();
    assert.equal(
      await page
        .locator('[data-entity-id="person-1"]')
        .locator("..")
        .getByRole("img", { name: "Administrator", exact: true })
        .count(),
      1,
    );
    assert.equal(
      await page
        .locator('[data-entity-id="person-0"]')
        .locator("..")
        .getByRole("img", { name: "Administrator", exact: true })
        .count(),
      0,
    );
    await page.evaluate(() => window.removePeople());
    await page.waitForFunction(() => !document.querySelector("[data-entity-id]"));
    await create("after-removal");
    assert.equal(await role.getAttribute("aria-checked"), "false");
    await save(5);
    assert.equal("admin" in (await lastPerson()), false);
  },
);
