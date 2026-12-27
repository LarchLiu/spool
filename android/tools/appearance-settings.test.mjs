import assert from "node:assert/strict";
import test from "node:test";
import { readFile, writeFile, mkdir } from "node:fs/promises";
import { join } from "node:path";
import {
  appearanceSettingsJava,
  generateAppearanceSettings,
  readAppearanceSettings,
} from "./appearance-settings.mjs";
import { createScratch } from "../../tools/test-scratch.mjs";
import { rm } from "node:fs/promises";

async function fixture(t, change = () => {}) {
  const root = await createScratch("appearance-settings-generator");
  t.after(() => rm(root, { recursive: true, force: true }));
  const schema = structuredClone(readAppearanceSettings());
  change(schema);
  await mkdir(join(root, "ui"));
  await writeFile(
    join(root, "ui/appearance-settings.json"),
    JSON.stringify(schema),
  );
  return root;
}

test("共享设置模型生成确定且检查可检测产物漂移", async (t) => {
  const root = await fixture(t);
  const schema = readAppearanceSettings({ root });
  generateAppearanceSettings({ root });
  generateAppearanceSettings({ root, check: true });
  const target = join(
    root,
    "android/app/src/main/java/com/cloudgeek/spool/android/NativeAppearanceSettings.java",
  );
  assert.equal(await readFile(target, "utf8"), appearanceSettingsJava(schema));
  await writeFile(target, "synthetic drift");
  assert.throws(
    () => generateAppearanceSettings({ root, check: true }),
    /drift/,
  );
});

test("模型拒绝未知版本、重复组、重复字段和重复选项，避免跨端不一致", async (t) => {
  for (const change of [
    (schema) => {
      schema.version = 2;
    },
    (schema) => {
      schema.groups.push(structuredClone(schema.groups[0]));
    },
    (schema) => {
      schema.groups[1].fields.push(structuredClone(schema.groups[1].fields[0]));
    },
    (schema) => {
      schema.textSize.options.push(structuredClone(schema.textSize.options[0]));
    },
    (schema) => {
      schema.groups[0].fields[0].options[0].label = "";
    },
  ]) {
    const root = await fixture(t, change);
    assert.throws(
      () => readAppearanceSettings({ root }),
      /Invalid appearance settings/,
    );
  }
});
