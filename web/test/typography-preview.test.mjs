import assert from "node:assert/strict";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { build, resolveConfig } from "vite";
import fixtures from "../../ui/typography-fixtures.json" with { type: "json" };

const root = fileURLToPath(new URL("..", import.meta.url));
const previewConfig = fileURLToPath(
  new URL("../typography-preview.config.mjs", import.meta.url),
);

test("P0 合成文本有独立、完整的三语言场景", () => {
  assert.equal(fixtures.version, 1);
  assert.equal(fixtures.timestamp, "2026-12-26T08:00:00Z");
  assert.deepEqual(Object.keys(fixtures.samples).sort(), ["en", "ja", "zh-CN"]);
  const fields = [
    "title",
    "paragraph",
    "heading",
    "secondary",
    "action",
    "input",
    "note",
    "navigation",
    "meeting",
    "speaker",
    "task",
    "quote",
  ];
  for (const sample of Object.values(fixtures.samples)) {
    assert.deepEqual(Object.keys(sample).sort(), fields.toSorted());
    for (const field of fields) assert.ok(sample[field].trim());
    assert.match(sample.paragraph, /I\/l\/1/);
    assert.match(sample.paragraph, /0123456789/);
    assert.match(sample.paragraph, /LongUnbrokenComponentName\.tsx/);
    assert.equal(sample.input.split("\n").length, 3);
  }
});

test("P0 预览配置没有业务代理且拒绝生产构建", async () => {
  const config = await resolveConfig({ configFile: previewConfig }, "serve");
  assert.equal(config.server.host, "127.0.0.1");
  assert.equal(config.server.proxy, undefined);
  assert.equal(config.appType, "custom");
  await assert.rejects(
    resolveConfig({ configFile: previewConfig }, "build"),
    /仅供开发和测试使用/,
  );
});

test(
  "P0 预览和合成文本不进入八个生产入口的任何 chunk",
  { timeout: 180000 },
  async () => {
    // 运行真实生产 Rollup 模块图，但不改写 frontend 或复制发布资源。
    const result = await build({
      root,
      configFile: `${root}/vite.config.ts`,
      logLevel: "warn",
      build: { write: false },
    });
    const outputs = (Array.isArray(result) ? result : [result]).flatMap(
      (item) => item.output,
    );
    const entries = outputs
      .filter(
        (item) => item.type === "asset" && item.fileName.endsWith(".html"),
      )
      .map((item) => item.fileName)
      .sort();
    assert.deepEqual(entries, [
      "desktop.html",
      "index.html",
      "kanban.html",
      "meetings.html",
      "remote-desktop.html",
      "screenshot.html",
      "servers.html",
      "wiki.html",
    ]);
    const modules = outputs
      .filter((item) => item.type === "chunk")
      .flatMap((item) => Object.keys(item.modules));
    assert.ok(modules.length > 0);
    assert.deepEqual(
      modules.filter(
        (id) =>
          id.includes("/src/dev/") ||
          id.includes("/typography-fixtures.json") ||
          id.includes("/typography-preview.config."),
      ),
      [],
    );
    for (const item of outputs) {
      assert.ok(!item.fileName.includes("typography-preview"));
      const source =
        item.type === "chunk"
          ? item.code
          : typeof item.source === "string"
            ? item.source
            : "";
      assert.ok(!source.includes("spoolTypographyPreview"));
    }
  },
);
