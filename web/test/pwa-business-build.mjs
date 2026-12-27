import assert from "node:assert/strict";
import { fileURLToPath } from "node:url";
import { basename, dirname, isAbsolute, relative, sep, join } from "node:path";
import { realpath } from "node:fs/promises";
import { build } from "vite";
import production from "../vite.config.ts";
import { requireRunTemp } from "../../tools/test-scratch.mjs";

// 仅显式安装测试使用：完整业务入口与正式组件，仅测试模块的门控导出为 true。
assert.equal(process.env.SPOOL_PWA_INSTALL, "1");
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
const original = join(root, "src", "personalization-settings.ts");
const virtual = "\0spool-pwa-business-personalization-test";
let replacements = 0;
await build({
  ...production,
  configFile: false,
  root,
  logLevel: "warn",
  plugins: [
    ...production.plugins,
    {
      name: "spool-pwa-business-test-only-gate",
      enforce: "pre",
      async resolveId(source, importer) {
        // 虚拟模块转出真实实现时跳过自己，不复制业务或存储逻辑。
        if (
          importer === virtual ||
          !source.includes("personalization-settings")
        )
          return;
        const resolved = await this.resolve(source, importer, {
          skipSelf: true,
        });
        if (resolved?.id === original) {
          replacements++;
          return virtual;
        }
      },
      load(id) {
        if (id === virtual)
          return `export * from ${JSON.stringify(original)};
export const personalizationSettingsEnabled = true;`;
      },
    },
  ],
  build: {
    ...production.build,
    outDir,
    emptyOutDir: true,
    rollupOptions: { input: join(root, "index.html") },
  },
});
assert.ok(replacements > 0, "测试构建必须实际解析门控模块");
console.log("P5 测试构建完成，生产源码及 frontend/ 未改写。");
