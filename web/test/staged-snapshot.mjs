import { execFileSync } from "node:child_process";
import { existsSync } from "node:fs";
import { dirname, extname, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(fileURLToPath(new URL("../..", import.meta.url)));
let snapshot;

// 使用索引覆盖有未暂存差异的文件，不复制源树，也不改写正在工作的文件。
function stagedFiles() {
  if (snapshot) return snapshot;
  snapshot = new Map();
  const paths = execFileSync("git", ["diff", "--name-only", "-z"], {
    cwd: root,
    encoding: "utf8",
  }).split("\0").filter(Boolean);
  for (const path of paths) {
    snapshot.set(resolve(root, path), execFileSync("git", ["show", `:${path}`], {
      cwd: root,
      encoding: "utf8",
    }));
  }
  return snapshot;
}

export function stagedSnapshotPlugin() {
  return {
    name: "test-staged-snapshot",
    enforce: "pre",
    load(id) {
      return stagedFiles().get(id.split("?")[0]) ?? null;
    },
  };
}

if (process.env.SPOOL_TEST_STAGED === "1" && typeof Bun !== "undefined") {
  Bun.plugin({
    name: "test-staged-snapshot",
    setup(build) {
      // test:prepare 的产物仍由正常命令刷新；索引验证把导入指向原文件的索引版本。
      build.onResolve({ filter: /\.js$/ }, ({ path, importer }) => {
        if (!importer) return;
        const absolute = resolve(dirname(importer), path);
        const prefix = `${root}/web/.test-build/`;
        if (!absolute.startsWith(prefix)) return;
        const relative = absolute.slice(prefix.length)
          .replace(/^(?:components\/)?(?:web\/src\/)?/, "");
        for (const extension of [".ts", ".tsx", ".js"]) {
          const source = resolve(root, "web/src", relative.replace(/\.js$/, extension));
          if (existsSync(source)) return { path: source };
        }
      });
      for (const [path, contents] of stagedFiles()) {
        const extension = extname(path).slice(1);
        if (!["ts", "tsx", "js", "mjs", "json", "css"].includes(extension)) continue;
        const filter = new RegExp(`^${path.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}$`);
        build.onLoad({ filter }, () => ({
          contents: extension === "json" ? `export default ${contents};` : contents,
          loader: extension === "mjs" || extension === "json" ? "js" : extension,
          resolveDir: dirname(path),
        }));
      }
    },
  });
}
