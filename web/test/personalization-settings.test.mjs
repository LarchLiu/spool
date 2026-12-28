import assert from "node:assert/strict";
import test from "node:test";
import { renderToStaticMarkup } from "react-dom/server";
import { createElement } from "react";
import {
  personalizationSchema,
  personalizationTargets,
  resetPersonalization,
  setPersonalizationField,
} from "../.test-build/components/personalization-settings.js";
import {
  appearanceGroups,
  defaultAppearance,
  browserAppearanceChannel,
  createAppearancePreferences,
  scopedAppearanceKey,
} from "../.test-build/components/appearance-preferences.js";
import {
  createTypographyPreferences,
  browserTypographyChannel,
  scopedTypographyKey,
} from "../.test-build/components/typography-preferences.js";
import { AppearanceDialog } from "../.test-build/components/appearance-dialog.js";
import { translator } from "../.test-build/components/i18n.js";
import en from "../../locales/en.json";
import zh from "../../locales/zh-CN.json";
import ja from "../../locales/ja.json";

function fixture(t, pathname = "/") {
  const values = new Map();
  const failures = new Set();
  const writes = [];
  const surface = new EventTarget();
  Object.assign(surface, {
    location: { pathname },
    navigator: { locks: { request: async (_, work) => work() } },
    document: new EventTarget(),
    localStorage: {
      getItem: (key) => values.get(key) ?? null,
      setItem(key, value) {
        writes.push(key);
        if (failures.has(key)) throw new Error("synthetic storage failure");
        values.set(key, value);
      },
    },
  });
  const stores = {
    appearance: createAppearancePreferences(browserAppearanceChannel(surface)),
    typography: createTypographyPreferences(browserTypographyChannel(surface)),
  };
  t.after(() => {
    stores.appearance.destroy();
    stores.typography.destroy();
  });
  return { stores, values, failures, writes, surface };
}

test("统一模型完整覆盖五组及独立字号，每个选项经过正式写入校验", async (t) => {
  const { stores } = fixture(t);
  assert.equal(personalizationSchema.version, 1);
  assert.deepEqual(
    personalizationSchema.groups.map((group) => group.id),
    appearanceGroups,
  );
  for (const group of personalizationSchema.groups) {
    const keys = group.fields.map((field) => field.id);
    assert.deepEqual(
      keys.slice().sort(),
      Object.keys(defaultAppearance[group.id]).sort(),
    );
    assert.equal(new Set(keys).size, keys.length);
    for (const field of group.fields) {
      assert.ok(
        field.options.some(
          (option) => option.value === defaultAppearance[group.id][field.id],
        ),
      );
      if (field.enabled === false) {
        for (const option of field.options)
          await assert.rejects(
            setPersonalizationField(stores, group.id, field.id, option.value),
          );
        continue;
      }
      for (const option of field.options) {
        await setPersonalizationField(stores, group.id, field.id, option.value);
        assert.equal(
          stores.appearance.getSnapshot().preferences[group.id][field.id],
          option.value,
        );
        assert.equal(stores.appearance.getSnapshot().status, "saved");
      }
    }
  }
  for (const option of personalizationSchema.textSize.options) {
    await stores.typography.update(option.value);
    assert.equal(stores.typography.getSnapshot().textSize, option.value);
  }
});

test("共享设置所有展示文案覆盖中英日，占位符一致", () => {
  const keys = new Set([
    ...personalizationSchema.messages,
    personalizationSchema.textSize.label,
    ...personalizationSchema.textSize.options.map((option) => option.label),
  ]);
  for (const group of personalizationSchema.groups) {
    for (const key of [group.label, group.help, group.resetLabel])
      keys.add(key);
    for (const field of group.fields) {
      keys.add(field.label);
      for (const option of field.options) keys.add(option.label);
    }
  }
  for (const key of keys)
    for (const [locale, catalog] of Object.entries({ en, "zh-CN": zh, ja })) {
      assert.equal(typeof catalog[key], "string", `${locale}: ${key}`);
      assert.ok(catalog[key].trim(), `${locale}: ${key}`);
      assert.deepEqual(
        [...catalog[key].matchAll(/\{([^}]+)\}/g)]
          .map((match) => match[1])
          .sort(),
        [...key.matchAll(/\{([^}]+)\}/g)].map((match) => match[1]).sort(),
      );
    }
});

test("内置风格切换保留自定义副本、取消活动引用，不触及其他组或字号", async (t) => {
  const { stores } = fixture(t);
  const custom_colors = { base: "forest", light: { accent: "#397257" } };
  await stores.appearance.update("palette", {
    theme_style: "custom",
    custom_colors,
  });
  await stores.appearance.update("palette", {
    active_theme_id: "synthetic-theme-id",
  });
  await stores.appearance.update("reading", { reading_font: "serif" });
  await stores.typography.update("large");
  await setPersonalizationField(stores, "palette", "theme_style", "mist");
  assert.deepEqual(stores.appearance.getSnapshot().preferences.palette, {
    theme_style: "mist",
    custom_colors,
  });
  assert.equal(
    stores.appearance.getSnapshot().preferences.reading.reading_font,
    "serif",
  );
  assert.equal(stores.typography.getSnapshot().textSize, "large");
  await assert.rejects(
    setPersonalizationField(stores, "palette", "theme_style", "custom"),
  );
  await assert.rejects(
    setPersonalizationField(stores, "reading", "text_size", "small"),
  );
  await assert.rejects(
    setPersonalizationField(stores, "layout", "density", "tiny"),
  );
});

test("恢复全部只写本地新增组与字号，不碰主题语言、通知、侧栏或主题库", async (t) => {
  const { stores, values } = fixture(t, `/web/${"a".repeat(52)}/`);
  const sentinels = new Map([
    ["synthetic-ui-preferences", '{"theme":"dark","language":"ja"}'],
    ["synthetic-notifications", "enabled"],
    ["synthetic-sidebar", "pinned"],
    ["synthetic-saved-theme-library", '[{"id":"retained"}]'],
  ]);
  for (const entry of sentinels) values.set(...entry);
  await stores.typography.update("large");
  await setPersonalizationField(stores, "reading", "reading_font", "serif");
  await setPersonalizationField(stores, "palette", "theme_style", "graphite");
  const result = await resetPersonalization(stores);
  assert.deepEqual(result.failed, []);
  assert.deepEqual(result.restored, personalizationTargets);
  assert.ok(Object.isFrozen(result.failed));
  assert.deepEqual(
    stores.appearance.getSnapshot().preferences,
    defaultAppearance,
  );
  assert.equal(stores.typography.getSnapshot().textSize, "normal");
  for (const [key, value] of sentinels) assert.equal(values.get(key), value);
  assert.equal(values.has("spool.typography.v1"), false);
  assert.equal(values.has("spool.appearance.v1.reading"), false);
});

test("本组恢复不重置字号或其他组，字号恢复不清阅读设置", async (t) => {
  const { stores } = fixture(t);
  await setPersonalizationField(stores, "reading", "reading_font", "serif");
  await setPersonalizationField(stores, "layout", "density", "compact");
  await stores.typography.update("large");
  await resetPersonalization(stores, ["layout"]);
  assert.equal(
    stores.appearance.getSnapshot().preferences.layout.density,
    "normal",
  );
  assert.equal(
    stores.appearance.getSnapshot().preferences.reading.reading_font,
    "serif",
  );
  assert.equal(stores.typography.getSnapshot().textSize, "large");
  await resetPersonalization(stores, ["textSize"]);
  assert.equal(
    stores.appearance.getSnapshot().preferences.reading.reading_font,
    "serif",
  );
  assert.equal(stores.typography.getSnapshot().textSize, "normal");
});

test("分组失败继续恢复其他项，只重试失败项而不覆盖之后的新选择", async (t) => {
  const { stores, failures, writes } = fixture(t);
  await setPersonalizationField(stores, "code", "code_size", "larger");
  await setPersonalizationField(stores, "reading", "reading_font", "serif");
  await stores.typography.update("large");
  failures.add(scopedAppearanceKey("code", "/"));
  failures.add(scopedTypographyKey("/"));
  const result = await resetPersonalization(stores);
  assert.deepEqual(result.failed, ["textSize", "code"]);
  assert.equal(
    stores.appearance.getSnapshot().preferences.code.code_size,
    "larger",
  );
  assert.equal(
    stores.appearance.getSnapshot().preferences.reading.reading_font,
    "system",
  );
  assert.equal(stores.typography.getSnapshot().textSize, "large");
  failures.clear();
  await setPersonalizationField(stores, "reading", "reading_font", "serif");
  writes.length = 0;
  assert.deepEqual(
    (await resetPersonalization(stores, result.failed)).failed,
    [],
  );
  assert.deepEqual(
    writes.sort(),
    [scopedAppearanceKey("code", "/"), scopedTypographyKey("/")].sort(),
  );
  assert.equal(
    stores.appearance.getSnapshot().preferences.reading.reading_font,
    "serif",
  );
});

test("未来版本组只读，恢复不覆盖原数据，其他组正常恢复", async (t) => {
  const { stores, values, writes } = fixture(t);
  const future = '{"version":9,"reading":{"future":"keep"}}';
  values.set(scopedAppearanceKey("reading", "/"), future);
  stores.appearance.refresh();
  await setPersonalizationField(stores, "code", "code_size", "larger");
  writes.length = 0;
  const result = await resetPersonalization(stores);
  assert.deepEqual(result.failed, ["reading"]);
  assert.equal(values.get(scopedAppearanceKey("reading", "/")), future);
  assert.equal(writes.includes(scopedAppearanceKey("reading", "/")), false);
  assert.equal(
    stores.appearance.getSnapshot().preferences.code.code_size,
    "inherit",
  );
});

test("仅本页有效的恢复不标为持久保存成功", async (t) => {
  const unavailable = () => {
    throw new Error("synthetic unavailable storage");
  };
  const stores = {
    appearance: createAppearancePreferences({
      allowPageOnly: true,
      read: unavailable,
      write: unavailable,
      subscribe: () => () => {},
    }),
    typography: createTypographyPreferences({
      allowPageOnly: true,
      read: unavailable,
      write: unavailable,
      subscribe: () => () => {},
    }),
  };
  t.after(() => {
    stores.appearance.destroy();
    stores.typography.destroy();
  });
  const result = await resetPersonalization(stores);
  assert.deepEqual(result.failed, personalizationTargets);
  assert.deepEqual(result.restored, []);
});

test("正式外观弹窗保留模式语言入口并默认开放 P5", () => {
  const html = renderToStaticMarkup(
    createElement(AppearanceDialog, {
      preferences: { theme: "dark", language: "ja" },
      saving: false,
      version: "synthetic",
      t: translator("en"),
      onChange() {},
      onClose() {},
    }),
  );
  assert.match(html, /aria-pressed="true"[^>]*>/);
  assert.match(html, /aria-label="Language"/);
  assert.match(html, /aria-label="Text size"/);
  assert.match(html, /data-personalization-field="theme_style"/);
  assert.ok(html.includes('class="theme-library-panel"'));
  assert.doesNotMatch(
    html,
    /data-personalization-field="reading_width"|Reading width/,
  );
});
