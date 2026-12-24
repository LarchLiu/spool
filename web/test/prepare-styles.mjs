import { copyFile, mkdir, writeFile } from "node:fs/promises";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

// TypeScript preserves CSS imports without copying their files. Keep emitted
// component fixtures usable by Bun's renderer tests as well as the browser.
const output = fileURLToPath(new URL("../.test-build/", import.meta.url));
const source = fileURLToPath(new URL("../src/", import.meta.url));

// locale JSON 位于 web/ 外时，tsc 会提升共同源目录。给现有测试入口生成转发模块，
// 始终加载本次编译的结果，避免旧 .test-build 文件让检查误用陈旧代码。
for (const prefix of ["", "components/"]) {
  const emitted = join(output, prefix, "web/src");
  for await (const file of new Bun.Glob("**/*.js").scan({ cwd: emitted })) {
    const entry = join(output, prefix, file);
    const depth = file.split("/").length - 1;
    const target = `${"../".repeat(depth)}${depth ? "" : "./"}web/src/${file}`;
    await mkdir(dirname(entry), { recursive: true });
    const compiled = await Bun.file(join(emitted, file)).text();
    await writeFile(
      entry,
      `export * from ${JSON.stringify(target)};\n` +
        (/\bexport\s+default\b/.test(compiled)
          ? `export { default } from ${JSON.stringify(target)};\n`
          : ""),
    );
  }
}

for await (const file of new Bun.Glob("**/*.js").scan(output)) {
  const compiled = join(output, file);
  const original = join(source, file.split("web/src/").at(-1));
  const text = await Bun.file(compiled).text();
  for (const match of text.matchAll(/\bimport\s*["'](\.[^"']+\.css)["']/g)) {
    await copyFile(
      join(dirname(original), match[1]),
      join(dirname(compiled), match[1]),
    );
  }
}
