import assert from "node:assert/strict";
import { fileURLToPath } from "node:url";
import { basename, dirname, isAbsolute, relative, sep, join } from "node:path";
import { realpath } from "node:fs/promises";
import { build } from "vite";
import production from "../vite.config.ts";
import { personalizationSettingsEnabled } from "../src/personalization-settings.ts";
import { requireRunTemp } from "../../tools/test-scratch.mjs";

// 显式安装测试在自有目录构建完整业务入口，沿用正式门控，不再用虚拟模块开启。
assert.equal(process.env.SPOOL_PWA_INSTALL, "1");
assert.equal(
  personalizationSettingsEnabled,
  true,
  "P5 联验必须使用已开放的正式入口",
);
const temp = requireRunTemp();
const outDir = process.argv[2];
assert.ok(outDir && isAbsolute(outDir));
// macOS 的 /var 与 /private/var 可指向同一目录，按真实父路径核对所有权。
const owned = relative(
  await realpath(temp),
  join(await realpath(dirname(outDir)), basename(outDir)),
);
assert.ok(
  owned &&
    owned !== ".." &&
    !owned.startsWith(".." + sep) &&
    !isAbsolute(owned),
  "测试构建必须位于本轮临时目录，相对路径=" + JSON.stringify(owned),
);
const root = fileURLToPath(new URL("../", import.meta.url));
await build({
  ...production,
  configFile: false,
  root,
  logLevel: "warn",
  build: {
    ...production.build,
    outDir,
    emptyOutDir: true,
    rollupOptions: { input: join(root, "index.html") },
  },
});
console.log("P5 正式入口构建完成，产物仅位于自有临时目录，未覆盖 frontend/。");
