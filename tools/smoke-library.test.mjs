import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import vm from "node:vm";

const smoke = await readFile(
  new URL("../cmd/desktop/smoke_library.go", import.meta.url),
  "utf8",
);
const checks = new Map(
  Array.from(
    smoke.matchAll(
      /\{"(保存导入|保存并保留其他资源)", `[^`]+`, fmt\.Sprintf\(`([^`]+)`, executable\)\}/g,
    ),
    ([, name, script]) => [name, script],
  ),
);
assert.equal(checks.size, 2, "load the actual native Skill import checks");

async function check(name, expected, marker) {
  const detail = {
    skill: {
      name: "imported-check",
      files: [
        {
          path: "scripts/check.sh",
          ...(marker === undefined ? {} : { executable: marker }),
        },
        { path: "SKILL.md", content: btoa("Updated instructions") },
      ],
    },
  };
  return vm.runInNewContext(
    `(async () => {${checks.get(name).replace("%t", String(expected))}})()`,
    {
      atob,
      mygo: {
        async call(method, command) {
          if (method === "DesktopSettings.Snapshot")
            return { library: [{ kind: "skill", id: "fixture" }] };
          assert.equal(method, "DesktopSettings.Execute");
          assert.equal(command.kind, "read-library");
          assert.equal(command.target, "fixture");
          return { library_detail: detail };
        },
      },
      smokeLibraryEditor: () => ({
        querySelector: () => ({ disabled: false }),
      }),
      smokeLibraryReady: () => true,
    },
  );
}

test("native Skill import and edit accept the filesystem executable marker, including an omitted Windows false value", async () => {
  for (const name of checks.keys()) {
    assert.equal(await check(name, false, undefined), true);
    assert.equal(await check(name, false, false), true);
    assert.equal(await check(name, true, true), true);
  }
});

test("native Skill import and edit reject changed executable markers", async () => {
  for (const name of checks.keys()) {
    assert.equal(await check(name, false, true), false);
    assert.equal(await check(name, true, undefined), false);
    assert.equal(await check(name, true, false), false);
  }
});
