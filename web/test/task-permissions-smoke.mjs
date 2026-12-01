import assert from "node:assert/strict";
import { mkdir, writeFile } from "node:fs/promises";
import { createRequire } from "node:module";
import path from "node:path";
import { fileURLToPath } from "node:url";
import react from "@vitejs/plugin-react";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import { createTestViteServer } from "./vite-fixture.mjs";

requireRunTemp();
const root = fileURLToPath(new URL("../..", import.meta.url));
const { chromium } = createRequire(path.join(
  process.env.SPOOL_NODE_MODULES || path.join(root, "web/node_modules"),
  "__task_permissions__.cjs",
))("playwright");
const output = path.join(root, "build/artifacts/task-permissions");
const cleanup = [];
const memberID = "aeaf399652a6e7bc49b5b42c5e259760";
const otherID = "bf7349a222fa41be94b773c46a73a152";
const fixture = {
  name: "task-permissions-fixture",
  resolveId(id) {
    return /^\/__permissions-(general|modal)\.tsx$/.test(id) ? id : undefined;
  },
  load(id) {
    if (!/^\/__permissions-(general|modal)\.tsx$/.test(id)) return;
    const modal = id.includes("-modal");
    // General settings must work without importing the task workspace stylesheet.
    return `
import React, {useState} from 'react';
import {createRoot} from 'react-dom/client';
import {GrantSettings} from '/src/taskflow/config-fields.tsx';
import {TaskModal} from '/src/taskflow/modal.tsx';
import {translator} from '/src/i18n.ts';
import '/src/style.css';
import '/src/settings.css';
${modal ? "import '/src/taskflow/workspace.css';" : ""}
const members = [
  {id: '${memberID}', nickname: 'Kevin', username: 'kevin-login'},
  {id: '${otherID}', nickname: '一位名称很长的项目协作成员 Long project member', username: 'other-login'},
];
function Scene() {
  const [grants, setGrants] = useState([{user_id: members[0].id, edit: true, review: false, branches: ['refs/heads/main']}]);
  const body = <form className={${modal} ? undefined : 'tf-settings-config'} onSubmit={event => { event.preventDefault(); window.savedGrants = structuredClone(grants); }}>
    <fieldset className="tf-config-body">
      <GrantSettings value={grants} members={members} branches={['refs/heads/main', 'refs/heads/release']} onChange={setGrants} t={translator('zh-CN')}/>
    </fieldset>
    <div className="tf-config-footer"><button type="submit">保存任务设置</button></div>
  </form>;
  return ${modal ? `<TaskModal onClose={() => {}}><div className="tf-modal tf-task-settings-modal" role="dialog" aria-label="任务设置"><section className="tf-project-settings"><div className="tf-config-header"><h2>任务设置</h2></div>{body}</section></div></TaskModal>` : `<main className="desktop-settings-shell" style={{display:'block',width:'min(820px, calc(100% - 32px))',height:'auto',margin:'24px auto',overflow:'visible'}}><div className="settings-card">{body}</div></main>`};
}
document.documentElement.dataset.theme = new URLSearchParams(location.search).get('theme') || 'light';
createRoot(document.getElementById('root')).render(<Scene/>);
`;
  },
  configureServer(server) {
    server.middlewares.use(async (req, res, next) => {
      const name = req.url?.match(/^\/__permissions-(general|modal)(?:\?|$)/)?.[1];
      if (!name) return next();
      res.setHeader("Content-Type", "text/html");
      res.end(await server.transformIndexHtml(req.url,
        `<!doctype html><meta name="viewport" content="width=device-width,initial-scale=1"><div id="root"></div><script type="module" src="/__permissions-${name}.tsx"></script>`));
    });
  },
};
const server = await createTestViteServer({ after: fn => cleanup.push(fn) }, {
  configFile: false,
  root: path.join(root, "web"),
  plugins: [fixture, react()],
  server: { host: "127.0.0.1", port: 0, hmr: false, watch: null },
});
let browser;
const errors = [];
try {
  await mkdir(output, { recursive: true });
  await server.listen();
  browser = await chromium.launch({ channel: "chrome", headless: true });
  const origin = `http://127.0.0.1:${server.httpServer.address().port}`;
  for (const surface of ["general", "modal"]) {
    for (const width of [1440, 500, 360]) {
      const page = await browser.newPage({ viewport: { width, height: 900 } });
      page.setDefaultTimeout(5000);
      page.on("pageerror", error => errors.push(error.stack || String(error)));
      try {
        await page.goto(`${origin}/__permissions-${surface}`);
        const cards = page.locator(".tf-grant-card");
        const selected = cards.first();
        const member = selected.getByRole("button", { name: "成员", exact: true });
        await member.waitFor();
        assert.equal(await page.locator(".tf-config-section-icon").isVisible(), surface === "modal");
        assert.equal(await member.innerText(), "Kevin");
        assert.equal(await page.getByRole("textbox").count(), 0, "stored IDs must not appear in an editable field");
        assert.equal(await selected.locator("input").evaluateAll(inputs => inputs.some(input => input.getClientRects().length > 0)), false);
        assert.ok(!(await selected.innerText()).includes(memberID));
        const layout = await selected.evaluate(card => {
          const bounds = card.getBoundingClientRect();
          const select = card.querySelector('[aria-label="成员"]').getBoundingClientRect();
          return { card: bounds.width, selector: select.width, overflow: card.scrollWidth > card.clientWidth };
        });
        assert.ok(layout.selector < layout.card * 0.6, JSON.stringify(layout));
        assert.equal(layout.overflow, false);
        assert.equal(await selected.getByRole("switch", { name: "编辑规划", exact: true }).getAttribute("aria-checked"), "true");
        await selected.getByRole("switch", { name: "代码审查", exact: true }).click();
        await selected.getByRole("button", { name: "允许合入的分支", exact: true }).click();
        await page.getByRole("option", { name: "release", exact: true }).click();
        await selected.getByRole("button", { name: "移除 · main", exact: true }).click();
        await page.getByRole("button", { name: "保存任务设置", exact: true }).click();
        await page.waitForFunction(() => window.savedGrants);
        assert.deepEqual(await page.evaluate(() => window.savedGrants), [
          { user_id: memberID, edit: true, review: true, branches: ["refs/heads/release"] },
        ]);
        await selected.scrollIntoViewIfNeeded();
        await page.screenshot({ path: path.join(output, `${surface}-${width}.png`), animations: "disabled" });
        await page.getByRole("button", { name: "添加成员权限", exact: true }).click();
        const added = cards.last();
        const addedMember = added.getByRole("button", { name: "成员", exact: true });
        await addedMember.waitFor();
        await page.evaluate(() => { delete window.savedGrants; });
        await page.getByRole("button", { name: "保存任务设置", exact: true }).click();
        assert.equal(await page.evaluate(() => window.savedGrants), undefined, "an empty member must still block saving");
        assert.equal(await addedMember.evaluate(button => button === document.activeElement), true, "invalid selections focus their visible selector");
        await addedMember.click();
        assert.ok(await page.getByRole("option", { name: "Kevin", exact: true }).isDisabled());
        await page.getByRole("option", { name: "一位名称很长的项目协作成员 Long project member", exact: true }).click();
        assert.equal(await added.evaluate(card => card.scrollWidth > card.clientWidth), false, "long names must fit the compact card");
        await added.scrollIntoViewIfNeeded();
        await page.screenshot({ path: path.join(output, `${surface}-${width}-long-name.png`), animations: "disabled" });
        await page.getByRole("button", { name: "保存任务设置", exact: true }).click();
        await page.waitForFunction(() => window.savedGrants?.length === 2);
        assert.equal(await page.evaluate(() => window.savedGrants[1].user_id), otherID);
        await added.getByRole("button", { name: "移除", exact: true }).click();
        assert.equal(await cards.count(), 1);
        if (width === 500) {
          await page.evaluate(() => { document.documentElement.dataset.theme = "dark"; });
          await page.screenshot({ path: path.join(output, `${surface}-${width}-dark.png`), animations: "disabled" });
        }
      } catch (error) {
        await page.screenshot({ path: path.join(output, "failure.png") });
        await writeFile(path.join(output, "failure.txt"), await page.locator("body").innerText());
        throw error;
      } finally {
        await page.close();
      }
    }
  }
  assert.deepEqual(errors, []);
  console.log("Task permissions passed: general settings without workspace CSS, modal, compact member selectors, hidden IDs, required selection focus, permission payloads, branches, long names, desktop and mobile.");
} finally {
  await browser?.close();
  for (const close of cleanup.reverse()) await close();
}
