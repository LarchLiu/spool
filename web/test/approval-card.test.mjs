import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { fileURLToPath } from "node:url";
import { createTestViteServer } from "./vite-fixture.mjs";
Object.defineProperty(globalThis, "navigator", {
  value: { languages: ["en"] },
  configurable: true,
});
const { ApprovalCard, approvalContent } =
  await import("../src/approval-card.tsx");

const render = (request) =>
  renderToStaticMarkup(
    createElement(ApprovalCard, {
      request: { id: "approval", title: "Computer Use", ...request },
      chatID: "chat",
      turnID: "turn",
      t: (key) => key,
      onError: () => {},
    }),
  );

test("Computer Use approval shows the requested app and both decisions", () => {
  const html = render({
    reason: 'Allow Computer Use to use "Calculator"?',
    detail: "App: Calculator",
  });
  assert.match(html, /Computer Use/);
  assert.match(html, /Calculator/);
  assert.match(html, /type="button"[^>]*>Deny/);
  assert.match(html, /type="submit"[^>]*>Allow once/);
  assert.doesNotMatch(html, /disabled/);
});

test("host administration keeps credentials in password inputs and renders the server preview", () => {
  const html = render({
    title: "Manage host settings",
    detail: "Host: Home\nOperation: tailscale_enroll",
    fields: [{ name: "auth_key", label: "Tailscale Auth Key", type: "string", secret: true, required: true }],
  });
  assert.match(html, /Manage host settings/);
  assert.match(html, /Host: Home/);
  assert.match(html, /Operation: tailscale_enroll/);
  assert.match(html, /type="password"/);
  assert.match(html, /name="auth_key"/);
  assert.match(html, /type="submit"[^>]*>Allow once/);
  assert.doesNotMatch(html, /value="tskey/);
});

test("host administration submits a private credential only after an explicit browser click", {
  timeout: 30_000,
  skip: !process.env.CHROME_BIN && "Set CHROME_BIN for the host approval browser regression",
}, async context => {
  const id = "virtual:host-approval";
  const fixture = `
    import "/src/style.css";
    import { createElement as h } from "react";
    import { createRoot } from "react-dom/client";
    import { ApprovalCard } from "/src/approval-card.tsx";
    import { translator } from "/src/i18n.ts";
    window.decisions = [];
    createRoot(document.getElementById("root")).render(h(ApprovalCard, {
      request: { id: "host-approval", title: "Manage host settings", detail: "Home: tailscale_enroll",
        fields: [{ name: "auth_key", label: "Tailscale Auth Key", type: "string", secret: true, required: true }] },
      chatID: "chat", turnID: "turn", t: translator("zh-CN"), onError: error => { throw error; },
      onDecision: async input => { window.decisions.push(input); },
    }));`;
  const server = await createTestViteServer(context, {
    root: fileURLToPath(new URL("..", import.meta.url)), configFile: false,
    logLevel: "error", appType: "custom", server: { host: "127.0.0.1", port: 0, watch: null, hmr: false },
    esbuild: { jsx: "automatic" },
    plugins: [{ name: "host-approval",
      resolveId(source) { if (source === id) return "\0" + id; },
      load(source) { if (source === "\0" + id) return fixture; },
      configureServer(server) { server.middlewares.use((request, response, next) => {
        if (request.url !== "/host-approval") return next();
        response.setHeader("Content-Type", "text/html");
        response.end('<div id="root"></div><script type="module" src="/@id/' + id + '"></script>');
      }); },
    }],
  });
  await server.listen();
  const { chromium } = await import("playwright");
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
  context.after(() => browser.close());
  const page = await browser.newPage({ locale: "en-US" });
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/host-approval`);
  await page.getByText("管理主机设置", { exact: true }).waitFor();
  const secret = page.locator('input[name="auth_key"]');
  assert.equal(await secret.getAttribute("type"), "password");
  await secret.fill("tskey-private-test");
  await secret.press("Enter");
  assert.deepEqual(await page.evaluate(() => window.decisions), []);
  await page.getByRole("button", { name: "仅允许一次", exact: true }).click();
  await page.waitForFunction(() => window.decisions.length === 1);
  const [decision] = await page.evaluate(() => window.decisions);
  assert.equal(decision.allow, true);
  assert.equal(decision.content.auth_key, "tskey-private-test");
});

test("MCP inputs preserve boolean false, numeric types, multiple choices and optional omission", () => {
  const fields = [
    { name: "confirm", type: "boolean" },
    { name: "name", type: "string", required: true },
    { name: "count", type: "integer" },
    { name: "apps", type: "array" },
    { name: "optional", type: "string" },
  ];
  const data = new FormData();
  data.set("name", "Alex");
  data.set("count", "2");
  data.append("apps", "calc");
  data.append("apps", "notes");
  assert.deepEqual(approvalContent(fields, data), {
    confirm: false,
    name: "Alex",
    count: 2,
    apps: ["calc", "notes"],
  });
  data.set("confirm", "on");
  assert.equal(approvalContent(fields, data).confirm, true);
});

test("string responses distinguish absent fields from explicitly empty values", () => {
  const fields = [
    {
      name: "env",
      type: "string",
      required: true,
      secret: true,
      multiline: true,
    },
    { name: "header", type: "string", required: true, secret: true },
    { name: "optional", type: "string" },
    { name: "absent", type: "string" },
    { name: "count", type: "integer" },
  ];
  const data = new FormData();
  data.set("env", "\nfirst\n\nlast\n");
  data.set("header", "");
  data.set("optional", "");
  data.set("count", "");
  assert.deepEqual(approvalContent(fields, data), {
    env: "\nfirst\n\nlast\n",
    header: "",
    optional: "",
  });
  data.set("env", "");
  assert.equal(approvalContent(fields, data).env, "");
});

test("multiline secrets start concealed and require nonempty values only with min_length", () => {
  const html = render({
    fields: [
      {
        name: "env",
        label: "Env",
        type: "string",
        required: true,
        secret: true,
        multiline: true,
      },
      {
        name: "token",
        label: "Token",
        type: "string",
        required: true,
        secret: true,
        min_length: 1,
      },
    ],
  });
  assert.match(
    html,
    /<textarea[^>]*name="env"[^>]*class="approval-secret-hidden"/,
  );
  assert.doesNotMatch(html, /<textarea[^>]*required/);
  assert.match(html, /Env: Show secret/);
  assert.match(html, /<input(?=[^>]*name="token")(?=[^>]*type="password")(?=[^>]*required)[^>]*>/);
});

test(
  "MCP private forms retain multiline secrets, explicit empties and omission in the browser",
  {
    timeout: 30_000,
    skip:
      !process.env.CHROME_BIN &&
      "Set CHROME_BIN for the MCP private form browser regression",
  },
  async (context) => {
    const id = "virtual:mcp-private-approval";
    const fields = [
      {
        name: "env",
        label: "Env",
        type: "string",
        required: true,
        secret: true,
        multiline: true,
      },
      {
        name: "header",
        label: "Header",
        type: "string",
        required: true,
        secret: true,
      },
      { name: "optional", label: "Optional", type: "string", secret: true },
      {
        name: "cleared",
        label: "Cleared",
        type: "string",
        secret: true,
        multiline: true,
      },
      {
        name: "default_empty",
        label: "Default empty",
        type: "string",
        default: "",
      },
    ];
    const fixture = `
    import "/src/style.css";
    import { createElement as h } from "react";
    import { createRoot } from "react-dom/client";
    import { ApprovalCard } from "/src/approval-card.tsx";
    import { translator } from "/src/i18n.ts";
    window.decisions = []; window.errors = [];
    const root = createRoot(document.getElementById("root"));
    window.renderApproval = request => root.render(h(ApprovalCard, {
      key: request.id, request, chatID: "chat", turnID: "turn", t: translator("en"),
      onError: error => window.errors.push(String(error)),
      onDecision: async input => { window.decisions.push(input); },
    }));
    window.renderApproval({ id: "private-approval", title: "MCP private input", fields: ${JSON.stringify(fields)} });`;
    const server = await createTestViteServer(context, {
      root: fileURLToPath(new URL("..", import.meta.url)),
      configFile: false,
      logLevel: "error",
      appType: "custom",
      server: { host: "127.0.0.1", port: 0, watch: null, hmr: false },
      esbuild: { jsx: "automatic" },
      plugins: [
        {
          name: "mcp-private-approval",
          resolveId(source) {
            if (source === id) return "\0" + id;
          },
          load(source) {
            if (source === "\0" + id) return fixture;
          },
          configureServer(server) {
            server.middlewares.use((request, response, next) => {
              if (request.url !== "/mcp-private-approval") return next();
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
    await page.goto(
      `http://127.0.0.1:${server.httpServer.address().port}/mcp-private-approval`,
    );
    const env = page.getByRole("textbox", { name: "Env", exact: true });
    await env.waitFor();
    assert.equal(await env.evaluate((element) => element.tagName), "TEXTAREA");
    assert.equal(
      await env.evaluate((element) =>
        getComputedStyle(element).getPropertyValue("-webkit-text-security"),
      ),
      "disc",
    );
    const value = "\nfirst\n\nlast\n";
    await env.fill(value);
    await page
      .getByRole("button", { name: "Env: Show secret", exact: true })
      .click();
    assert.equal(await env.inputValue(), value);
    assert.equal(
      await env.evaluate((element) =>
        getComputedStyle(element).getPropertyValue("-webkit-text-security"),
      ),
      "none",
    );
    await page
      .getByRole("button", { name: "Env: Hide secret", exact: true })
      .click();
    assert.equal(await env.inputValue(), value);
    assert.equal(
      await env.evaluate((element) =>
        getComputedStyle(element).getPropertyValue("-webkit-text-security"),
      ),
      "disc",
    );
    await page
      .getByRole("textbox", { name: "Cleared", exact: true })
      .fill("temporary\nvalue");
    await page.getByRole("textbox", { name: "Cleared", exact: true }).fill("");
    assert.deepEqual(await page.evaluate(() => window.decisions), []);
    await page.getByRole("button", { name: "Allow once", exact: true }).click();
    await page.waitForFunction(() => window.decisions.length === 1);
    assert.deepEqual((await page.evaluate(() => window.decisions))[0].content, {
      env: value,
      header: "",
      cleared: "",
      default_empty: "",
    });

    await page.evaluate(
      (fields) =>
        window.renderApproval({
          id: "empty-approval",
          title: "Empty input",
          fields,
        }),
      fields.slice(0, 2),
    );
    await page.getByText("Empty input", { exact: true }).waitFor();
    await page.getByRole("button", { name: "Allow once", exact: true }).click();
    await page.waitForFunction(() => window.decisions.length === 2);
    assert.deepEqual((await page.evaluate(() => window.decisions))[1].content, {
      env: "",
      header: "",
    });

    await page.evaluate(() =>
      window.renderApproval({
        id: "bearer-approval",
        title: "Bearer input",
        fields: [
          {
            name: "token",
            label: "Bearer Token",
            type: "string",
            secret: true,
            required: true,
            min_length: 1,
          },
        ],
      }),
    );
    await page.getByText("Bearer input", { exact: true }).waitFor();
    const token = page.getByLabel("Bearer Token", { exact: true });
    await page.getByRole("button", { name: "Allow once", exact: true }).click();
    assert.equal(
      await token.evaluate((element) => element.validity.valueMissing),
      true,
    );
    assert.equal((await page.evaluate(() => window.decisions)).length, 2);
    await token.fill("private-token");
    await page.getByRole("button", { name: "Allow once", exact: true }).click();
    await page.waitForFunction(() => window.decisions.length === 3);
    assert.deepEqual((await page.evaluate(() => window.decisions))[2].content, {
      token: "private-token",
    });
    assert.deepEqual(await page.evaluate(() => window.errors), []);
  },
);

test("forms expose labels, required input, constraints and choices", () => {
  const html = render({
    fields: [
      {
        name: "confirm",
        label: "Confirm app",
        type: "boolean",
        required: true,
      },
      {
        name: "count",
        label: "Count",
        type: "integer",
        required: true,
        minimum: 1,
        maximum: 4,
      },
      {
        name: "app",
        label: "App",
        type: "string",
        options: [{ value: "calc", label: "Calculator" }],
      },
    ],
  });
  assert.match(html, /Confirm app/);
  assert.match(html, /name="confirm"/);
  assert.doesNotMatch(html, /type="checkbox"[^>]*required/);
  assert.match(html, /min="1"/);
  assert.match(html, /max="4"/);
  assert.match(html, /step="1"/);
  assert.match(html, /class="custom-select-trigger"/);
  assert.match(html, /aria-label="App"/);
  assert.doesNotMatch(html, /<select|<option/);
});

test("URL authorization is a user-opened link with a separate confirmation", () => {
  const html = render({ url: "https://example.com/authorize" });
  assert.match(html, /href="https:\/\/example.com\/authorize"/);
  assert.match(html, /rel="noopener noreferrer"/);
  assert.match(html, /Confirm authorization/);
  assert.match(html, /Complete authorization on the linked page/);
});

test("unsupported verification remains visible with a working deny action", () => {
  const html = render({
    unavailable: "This request requires device verification in the Codex app.",
  });
  assert.match(html, /requires device verification/);
  assert.match(html, /type="submit"[^>]*disabled/);
  assert.match(html, /type="button" class="quiet">Deny/);
});

test("a lone confirm option has no dropdown, with denial kept separate", () => {
  const html = render({decisions: [
    {id: "deny", label: "Deny", kind: "deny"},
    {id: "allow", label: "Allow once", kind: "approve"},
  ]});
  assert.match(html, /type="button" class="quiet">Deny/);
  assert.match(html, /type="submit" class="primary">Allow once/);
  assert.doesNotMatch(html, /aria-haspopup="listbox"/);
});

test("multiple confirm options use one main action and an adjacent dropdown", () => {
  const html = render({decisions: [
    {id: "deny", label: "Deny", kind: "deny"},
    {id: "session", label: "Allow for this session", kind: "approve", description: "Session scope"},
    {id: "allow", label: "Allow once", kind: "approve"},
    {id: "cancel", label: "Cancel turn", kind: "cancel"},
  ]});
  assert.equal((html.match(/class="primary"/g) ?? []).length, 1);
  assert.match(html, /class="approval-split"/);
  assert.match(html, /custom-select-icon-only/);
  assert.match(html, /aria-label="Choose an approval option"/);
  assert.match(html, /type="button" class="quiet">Deny/);
  assert.doesNotMatch(html, /No permanent rules are saved/);
});

test("a human review defaults to a non-approving action", () => {
  const html = render({
    default_to_no: true,
    detail: '{"query":"admin.settings.get"}',
    decisions: [
      { id: "deny", label: "Deny", kind: "deny" },
      { id: "cancel", label: "Deny and stop", kind: "cancel" },
      { id: "allow", label: "Allow once", kind: "approve" },
    ],
  });
  assert.match(html, /settings\.get/);
  assert.match(html, /type="button" class="primary">Deny and stop/);
  assert.match(html, /aria-label="Choose an approval option"/);
  assert.doesNotMatch(html, /type="submit"|name="input"/);
});

test("interactive forms expose secret input, other answers and schema fallback", () => {
  const html = render({kind: "input", json_form: true, schema: {type:"object", properties:{nested:{type:"object"}}}, fields: [
    {name:"token",label:"Token",type:"string",secret:true},
    {name:"region",label:"Region",type:"string",allow_other:true,options:[{value:"EU",label:"Europe",description:"European region"}]},
  ]});
  assert.match(html, /Your input is needed/);
  assert.match(html, /type="password"/);
  assert.match(html, /Other answer/);
  assert.match(html, /Requested form schema/);
  assert.match(html, /name="spool-json-form"/);
  const data = new FormData(); data.set("input", '{"command":"echo edited"}');
  assert.deepEqual(approvalContent([{name:"input",type:"json"}], data), {input: {command:"echo edited"}});
});
