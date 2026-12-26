import { readFile } from "node:fs/promises";

// 测试执行实际 Go preload（含共享片段），不依赖它恰好写成单个原始字符串。
export async function readDesktopPreload(name = "desktopWindowPreload") {
  const source = await readFile(
    new URL("../../cmd/desktop/window_chrome.go", import.meta.url),
    "utf8",
  );
  const definitions = new Map(
    [
      ...source.matchAll(
        /const\s+(desktop\w+Preload)\s*=\s*((?:desktop\w+Preload\s*\+\s*)*)`([\s\S]*?)`/g,
      ),
    ].map(([, key, prefixes, literal]) => [
      key,
      { prefixes: prefixes.match(/desktop\w+Preload/g) ?? [], literal },
    ]),
  );
  const visiting = new Set();
  function resolve(key) {
    const definition = definitions.get(key);
    if (!definition || visiting.has(key))
      throw new Error(`无法读取 Desktop preload：${key}`);
    visiting.add(key);
    const result =
      definition.prefixes.map(resolve).join("") + definition.literal;
    visiting.delete(key);
    return result;
  }
  return resolve(name);
}
