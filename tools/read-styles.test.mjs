import assert from "node:assert/strict";
import {
  mkdirSync,
  mkdtempSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { dirname, join } from "node:path";
import { pathToFileURL } from "node:url";
import test from "node:test";
import { readStyles } from "./read-styles.mjs";
import { requireRunTemp } from "./test-scratch.mjs";

function fixture(t, files) {
  const root = mkdtempSync(join(requireRunTemp(), "read-styles-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  for (const [name, text] of Object.entries(files)) {
    const file = join(root, name);
    mkdirSync(dirname(file), { recursive: true });
    writeFileSync(file, text);
  }
  return root;
}

test("CSS imports expand recursively in source order without changing selectors or repeated imports", (t) => {
  const root = fixture(t, {
    "main.css":
      '@import "./nested/first.css";\n@import \'./last.css\';\n@import "./shared.css";\n.item { color: black; }',
    "nested/first.css": '@import "../shared.css";\n.item { color: red; }',
    "shared.css": ".item { color: blue; }",
    "last.css": "@import url('./nested/url.css');\n.item { color: green; }",
    "nested/url.css":
      '@import url("../shared.css");\n@import url(../shared.css);',
  });
  const styles = readStyles(pathToFileURL(join(root, "main.css")), { root });
  assert.deepEqual(
    styles.split("\n").filter((line) => line.trim()),
    ["blue", "red", "blue", "blue", "green", "blue", "black"].map(
      (color) => `.item { color: ${color}; }`,
    ),
  );
});

test("CSS comments, quoted import-like text and surrounding source stay unchanged", (t) => {
  const before = '/* @import "./missing.css"; */\n';
  const imported =
    "/* shared styles */\n.item::before { content: \"@import './absent.css';\"; }";
  const after =
    '\n/* trailing styles */\n.item { --label: "/* @import url(no.css); */"; }\n';
  const root = fixture(t, {
    "main.css": before + '@import "./shared.css";' + after,
    "shared.css": imported,
  });
  assert.equal(
    readStyles(join(root, "main.css"), { root }),
    before + "\n" + imported + "\n" + after,
  );
  assert.equal(readStyles(join(root, "shared.css"), { root }), imported);
});

test("CSS import cycles fail instead of dropping or endlessly repeating rules", (t) => {
  const root = fixture(t, {
    "main.css": '@import "./nested/child.css";',
    "nested/child.css": '@import "../main.css";',
    "self.css": '@import "./self.css";',
  });
  assert.throws(
    () => readStyles(join(root, "main.css"), { root }),
    /Circular CSS @import.*main\.css.*child\.css.*main\.css/,
  );
  assert.throws(
    () => readStyles(join(root, "self.css"), { root }),
    /Circular CSS @import/,
  );
});

test("CSS imports never fetch remote URLs or silently flatten conditional/layer rules", (t) => {
  const rules = [
    '"https://example.invalid/styles.css"',
    "url(//example.invalid/styles.css)",
    '"data:text/css,.item{}"',
    '"file:///outside.css"',
    '"/absolute.css"',
    '"./shared.css?version=1"',
    '"./shared.css#fragment"',
    '"./shared.css" screen and (min-width: 1px)',
    '"./shared.css" layer(base)',
    '"./shared.css" supports(display: grid)',
    '"./shared.js"',
  ];
  const root = fixture(
    t,
    Object.fromEntries([
      ["shared.css", ".item { color: blue; }"],
      ...rules.map((rule, index) => [`${index}.css`, `@import ${rule};`]),
      ["nested.css", '@media screen { @import "./shared.css"; }'],
    ]),
  );
  for (let index = 0; index < rules.length; index++)
    assert.throws(
      () => readStyles(join(root, `${index}.css`), { root }),
      /CSS @import|CSS file must stay inside/,
      rules[index],
    );
  assert.throws(
    () => readStyles(join(root, "nested.css"), { root }),
    /Unsupported CSS @import/,
  );
});

test("CSS roots reached through symlinks retain valid nested imports and cycle checks", (t) => {
  const root = fixture(t, {
    "actual/main.css": '@import "./nested/child.css";',
    "actual/nested/child.css": ".item { color: blue; }",
    "actual/cycle.css": '@import "../linked/cycle.css";',
  });
  const linked = join(root, "linked");
  symlinkSync(join(root, "actual"), linked, "dir");
  assert.equal(
    readStyles(join(linked, "main.css"), { root: linked }).trim(),
    ".item { color: blue; }",
  );
  assert.throws(
    () => readStyles(join(linked, "cycle.css"), { root: linked }),
    /Circular CSS @import/,
  );
});

test("CSS imports after ordinary rules are rejected rather than applied unlike a browser", (t) => {
  const root = fixture(t, {
    "late.css": '.item { color: red; } @import "./shared.css";',
    "late-media.css": '@media screen {} @import "./shared.css";',
    "late-layer.css": '@layer base {} @import "./shared.css";',
    "allowed.css":
      '@charset "UTF-8"; @layer base; /* before imports */ @import "./shared.css";',
    "shared.css": ".item { color: blue; }",
  });
  for (const file of ["late.css", "late-media.css", "late-layer.css"])
    assert.throws(
      () => readStyles(join(root, file), { root }),
      /Misplaced CSS @import/,
    );
  assert.match(
    readStyles(join(root, "allowed.css"), { root }),
    /\.item \{ color: blue; \}/,
  );
});

test("CSS imports cannot escape the local root through traversal or symlinks", (t) => {
  const root = fixture(t, {
    "outside.css": ".item { color: blue; }",
    "inside/traversal.css": '@import "../outside.css";',
    "inside/link.css": '@import "./escape.css";',
  });
  const inside = join(root, "inside");
  symlinkSync(join(root, "outside.css"), join(inside, "escape.css"));
  for (const file of ["traversal.css", "link.css"])
    assert.throws(
      () => readStyles(join(inside, file), { root: inside }),
      /CSS file must stay inside the local root/,
    );
  assert.throws(
    () => readStyles(join(root, "outside.css"), { root: inside }),
    /CSS file must stay inside the local root/,
  );
});
