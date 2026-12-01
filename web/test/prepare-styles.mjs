import { copyFile } from "node:fs/promises";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

// TypeScript preserves CSS imports without copying their files. Keep emitted
// component fixtures usable by Bun's renderer tests as well as the browser.
const output = fileURLToPath(new URL("../.test-build/", import.meta.url));
const source = fileURLToPath(new URL("../src/", import.meta.url));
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
