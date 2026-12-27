#!/usr/bin/env bun
// 用真实离线文档生成浏览器 SVG，再验证 Android 的原生绘制，不能用跳过充作通过。
import assert from "node:assert/strict";
import {
  copyFile,
  mkdir,
  open,
  readFile,
  readdir,
  rm,
  stat,
  writeFile,
} from "node:fs/promises";
import { createRequire } from "node:module";
import { join } from "node:path";
import { cli, command, requireRunTmp, ROOT } from "./common.mjs";

const { values } = cli({ offline: { type: "boolean" } });
const fixtures = join(requireRunTmp(), "mermaid-vectors");
const artifacts = join(ROOT, "build/artifacts/android-mermaid");
const require = createRequire(
  join(
    process.env.SPOOL_NODE_MODULES || join(ROOT, "web/node_modules"),
    "__mermaid__.cjs",
  ),
);
const { chromium, webkit } = require("playwright");
const samples = [
  [
    "flowchart",
    "flowchart LR\n A[Start] --> B{Ready?}\n B -->|Yes| C[Finish]\n B -->|No| A",
  ],
  [
    "sequence",
    "sequenceDiagram\n participant A as Client\n participant B as Server\n A->>B: Request\n B-->>A: Response",
  ],
  [
    "class",
    "classDiagram\n class Client {\n +send()\n }\n class Server {\n +receive()\n }\n Client --> Server",
  ],
  [
    "state",
    "stateDiagram-v2\n [*] --> Idle\n Idle --> Working: start\n Working --> [*]: finish",
  ],
  ["pie", 'pie title Tasks\n "Complete" : 3\n "Pending" : 2'],
  [
    "gantt",
    "gantt\n title Schedule\n dateFormat YYYY-MM-DD\n section Work\n Prepare :a, 2026-01-01, 2d\n Verify :after a, 1d",
  ],
  ["treemap", 'treemap-beta\n "Work"\n  "Complete": 3\n  "Pending": 2'],
  ["flowchart-dark", "flowchart LR\n A[Start] --> B[Finish]"],
];

await mkdir(artifacts, { recursive: true });
const lockPath = join(artifacts, ".lock");
const lock = await open(lockPath, "wx");
let server;
const summaryPath = join(artifacts, "summary.json");
try {
  await writeFile(summaryPath, JSON.stringify({ status: "running" }) + "\n");
  await mkdir(fixtures);
  command(process.execPath, ["android/tools/build-mermaid.mjs"], { cwd: ROOT });
  const document = await readFile(
    join(ROOT, "build/android/mermaid/assets/mermaid/index.html"),
  );
  server = Bun.serve({
    hostname: "127.0.0.1",
    port: 0,
    fetch(request) {
      return new URL(request.url).pathname === "/"
        ? new Response(document, {
            headers: { "Content-Type": "text/html; charset=utf-8" },
          })
        : new Response(null, { status: 404 });
    },
  });
  const rendered = [];
  for (const [engine, type, options] of [
    [
      "chromium",
      chromium,
      process.env.CHROME_BIN
        ? { executablePath: process.env.CHROME_BIN }
        : { channel: "chrome" },
    ],
    ["webkit", webkit, {}],
  ]) {
    const browser = await type.launch({ headless: true, ...options });
    try {
      const page = await browser.newPage({
        viewport: { width: 800, height: 800 },
      });
      const failures = [],
        remote = [];
      page.on("pageerror", (error) => failures.push(String(error)));
      await page.route("**/*", (route) => {
        if (new URL(route.request().url()).origin !== server.url.origin) {
          remote.push(route.request().url());
          return route.abort();
        }
        return route.continue();
      });
      await page.addInitScript(() => {
        window.mermaidResults = {};
        window.SpoolMermaid = {
          rendered(generation, ready, height) {
            Object.assign((window.mermaidResults[generation] ||= {}), {
              ready,
              height,
            });
          },
          snapshot(generation, svg) {
            window.mermaidResults[generation].svg = svg;
          },
        };
        document.addEventListener("securitypolicyviolation", (event) => {
          throw new Error("Mermaid CSP violation: " + event.violatedDirective);
        });
      });
      await page.goto(server.url.href);
      for (const [index, [name, source]] of samples.entries()) {
        const generation = index + 1;
        await page.evaluate(
          ({ source, dark, generation }) => {
            window.spoolRenderMermaid(source, dark, generation);
          },
          { source, dark: name.endsWith("-dark"), generation },
        );
        await page.waitForFunction((generation) => {
          const result = window.mermaidResults[generation];
          return result?.svg || result?.ready === false;
        }, generation);
        const result = await page.evaluate(
          (generation) => window.mermaidResults[generation],
          generation,
        );
        assert.equal(
          result.ready,
          true,
          `${engine}/${name}: renderer rejected the sample`,
        );
        assert.match(
          result.svg,
          /^<svg\b/,
          `${engine}/${name}: missing native snapshot`,
        );
        assert.ok(result.height > 0, `${engine}/${name}: empty diagram`);
        await writeFile(join(fixtures, `${engine}-${name}.svg`), result.svg, {
          flag: "wx",
        });
        await page.locator("#diagram svg").screenshot({
          path: join(artifacts, `${engine}-${name}-browser.png`),
        });
        rendered.push({ engine, name, bytes: Buffer.byteLength(result.svg) });
      }
      assert.deepEqual(failures, [], `${engine}: browser errors`);
      assert.deepEqual(remote, [], `${engine}: unexpected external requests`);
      console.log(
        `${engine}: generated ${samples.length} native SVG snapshots with the production offline renderer`,
      );
    } finally {
      await browser.close();
    }
  }
  server.stop(true);
  server = undefined;

  // 只强制当前测试任务重跑，避免 Gradle 复用之前未提供夹具时的 skipped 结果。
  const started = Date.now();
  const task = "testNativeVerifyUnitTest";
  const classes = ["NativeMermaidTest", "NativeCodeBlockTest"];
  const result = command(
    "sh",
    [
      "android/tools/gradle.sh",
      "--no-daemon",
      "--max-workers=2",
      ...(values.offline ? ["--offline"] : []),
      `:app:${task}`,
      "--rerun",
      ...classes.flatMap((name) => [
        "--tests",
        `com.cloudgeek.spool.android.${name}`,
      ]),
    ],
    {
      cwd: ROOT,
      env: { ...process.env, SPOOL_MERMAID_VECTOR_DIR: fixtures },
      check: false,
      timeout: 300000,
    },
  );
  await writeFile(join(artifacts, "gradle.log"), result.stdout + result.stderr);
  // 失败时也保留本轮已生成的矢量和原生图片，不拿上一次的诊断充作本次结果。
  const nativeImages = [];
  for (const file of await readdir(fixtures)) {
    if (file.endsWith(".svg") || file.endsWith("-native.png"))
      await copyFile(join(fixtures, file), join(artifacts, file));
    if (file.endsWith("-native.png")) nativeImages.push(file);
  }
  const suites = [];
  for (const name of classes) {
    const file = `TEST-com.cloudgeek.spool.android.${name}.xml`;
    const source = join(
      ROOT,
      `build/android/gradle/app/test-results/${task}`,
      file,
    );
    assert.ok(
      (await stat(source)).mtimeMs >= started,
      `${name}: no fresh JUnit result`,
    );
    await copyFile(source, join(artifacts, file));
    const xml = await readFile(source, "utf8");
    const suite = xml.match(/<testsuite\b([^>]+)>/);
    assert.ok(suite, `${name}: missing test suite`);
    const attributes = Object.fromEntries(
      [...suite[1].matchAll(/(\w+)="([^"]*)"/g)].map((match) => [
        match[1],
        match[2],
      ]),
    );
    const cases = [...xml.matchAll(/<testcase\b[^>]*\bname="([^"]+)"/g)].map(
      (match) => match[1],
    );
    assert.equal(
      cases.length,
      Number(attributes.tests),
      `${name}: incomplete result`,
    );
    assert.ok(cases.length > 0, `${name}: no executed tests`);
    assert.equal(
      new Set(cases).size,
      cases.length,
      `${name}: duplicate test cases`,
    );
    for (const field of ["failures", "errors", "skipped"])
      assert.equal(
        Number(attributes[field]),
        0,
        `${name}: ${field}; see ${artifacts}/${file}`,
      );
    if (name === "NativeMermaidTest") {
      const method =
        "browserGeneratedDiagramTypesPaintWithTheNativeVectorEngine";
      assert.ok(
        cases.includes(method),
        "API 35 vector integration did not execute",
      );
      assert.ok(
        cases.includes(method + "[26]"),
        "API 26 vector integration did not execute",
      );
    }
    suites.push({
      name,
      tests: cases.length,
      failures: 0,
      errors: 0,
      skipped: 0,
    });
  }
  assert.equal(result.status, 0, `Gradle failed; see ${artifacts}/gradle.log`);
  assert.equal(
    nativeImages.length,
    rendered.length,
    "Missing native render evidence",
  );
  const summary = {
    status: "passed",
    browsers: rendered,
    suites,
    tests: suites.reduce((sum, suite) => sum + suite.tests, 0),
    failures: 0,
    errors: 0,
    skipped: 0,
  };
  await writeFile(summaryPath, JSON.stringify(summary, null, 2) + "\n");
  console.log(
    `Mermaid integration: ${summary.tests} tests passed, no failures or skips. Evidence: ${artifacts}`,
  );
} catch (error) {
  await writeFile(
    summaryPath,
    JSON.stringify({ status: "failed", error: String(error) }) + "\n",
  );
  throw error;
} finally {
  server?.stop(true);
  await lock.close();
  await rm(lockPath);
}
