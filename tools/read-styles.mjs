import { readFileSync, realpathSync } from "node:fs";
import { createRequire } from "node:module";
import {
  dirname,
  extname,
  isAbsolute,
  relative,
  resolve,
  sep,
} from "node:path";
import { fileURLToPath } from "node:url";

const repository = fileURLToPath(new URL("../", import.meta.url));
const require = createRequire(new URL("../web/package.json", import.meta.url));
const { parse } = require("postcss");

// 只读夹具加载器，不替代打包器：就地展开无条件的本地 CSS 导入，
// 保留重复导入和源文本，不访问任何外部资源。
export function readStyles(
  entry = new URL("../web/src/style.css", import.meta.url),
  { root = repository } = {},
) {
  root = realpathSync(root);
  const inside = (file) => {
    const child = relative(root, file);
    return (
      child !== ".." && !child.startsWith(".." + sep) && !isAbsolute(child)
    );
  };
  function expand(input, ancestors) {
    const file = resolve(input instanceof URL ? fileURLToPath(input) : input);
    if (extname(file).toLowerCase() !== ".css")
      throw new Error("CSS file must stay inside the local root: " + file);
    const canonical = realpathSync(file);
    if (!inside(canonical))
      throw new Error("CSS file must stay inside the local root: " + file);
    if (ancestors.includes(canonical))
      throw new Error(
        "Circular CSS @import: " + [...ancestors, canonical].join(" -> "),
      );
    const source = readFileSync(file, "utf8");
    const sheet = parse(source, { from: file });
    let output = "",
      offset = 0;
    let importsClosed = false;
    const lateImports = new Set();
    for (const node of sheet.nodes) {
      if (node.type === "comment") continue;
      if (node.type === "atrule") {
        const name = node.name.toLowerCase();
        if (name === "import") {
          if (importsClosed) lateImports.add(node);
          continue;
        }
        if (name === "charset" || (name === "layer" && !node.nodes)) continue;
      }
      importsClosed = true;
    }
    sheet.walkAtRules(/^import$/i, (rule) => {
      if (lateImports.has(rule))
        throw rule.error("Misplaced CSS @import after an ordinary rule");
      // 条件与 layer 导入需要打包器语义；拒绝处理，避免悄悄改变层叠关系。
      // 先解析 CSS，避免把注释或字符串误当成导入。
      const match =
        /^(?:"([^"\\]+)"|'([^'\\]+)'|url\(\s*(?:"([^"\\]+)"|'([^'\\]+)'|([^\s'"()\\]+))\s*\))\s*$/i.exec(
          rule.params,
        );
      if (rule.parent !== sheet || !match)
        throw rule.error(
          "Unsupported CSS @import; expected an unconditional local CSS path",
        );
      const imported = match.slice(1).find((value) => value !== undefined);
      if (/^(?:[a-z][a-z\d+.-]*:|[/\\])|[?#\\]/i.test(imported))
        throw rule.error("External or unsupported CSS @import: " + imported);
      output +=
        source.slice(offset, rule.source.start.offset) +
        "\n" +
        expand(resolve(dirname(file), imported), [...ancestors, canonical]) +
        "\n";
      offset = rule.source.end.offset;
    });
    return output + source.slice(offset);
  }
  return expand(entry, []);
}
