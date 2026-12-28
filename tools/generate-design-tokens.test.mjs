import assert from "node:assert/strict";
import test from "node:test";
import fs from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { createRequire } from "node:module";
import { spawnSync } from "node:child_process";
import { existsSync } from "node:fs";
import {
  generateDesignTokens,
  paletteHex,
  readPaletteModel,
  readThemeModel,
  renderDesignTokens,
  validateDesignTokens,
} from "./generate-design-tokens.mjs";
import { createScratch } from "./test-scratch.mjs";

const root = fileURLToPath(new URL("..", import.meta.url));
const source = JSON.parse(
  await fs.readFile(path.join(root, "ui/design-tokens.json"), "utf8"),
);
const options = { root };
const fresh = () => structuredClone(source);
const themeIds = ["paper", "mist", "forest", "graphite"];
const themeSource = Object.fromEntries(await Promise.all(themeIds.map(async (id) => [
  id, JSON.parse(await fs.readFile(path.join(root, `ui/themes/${id}.json`), "utf8")),
])));
async function sourceFixture(t, { themes = true } = {}) {
  const scratch = await createScratch("design-tokens-test");
  t.after(() => fs.rm(scratch, { recursive: true, force: true }));
  for (const file of [
    "ui/design-tokens.json",
    "ui/design-tokens.schema.json",
    ...(themes ? themeIds.map((id) => `ui/themes/${id}.json`) : []),
  ]) {
    await fs.mkdir(path.dirname(path.join(scratch, file)), { recursive: true });
    await fs.copyFile(path.join(root, file), path.join(scratch, file));
  }
  return scratch;
}

async function runtime(tokens, file = "typography") {
  const code = renderDesignTokens(tokens, options).get(
    `web/src/generated/${file}.ts`,
  );
  const javascript = new Bun.Transpiler({ loader: "ts" }).transformSync(code);
  return import(
    `data:text/javascript;base64,${Buffer.from(javascript).toString("base64")}`
  );
}

// Independent pre-P4 fixtures: never derive expected classic values from the JSON
// or generated outputs. Keep dark as overrides to detect accidental inheritance changes.
const legacyLight = {
  "--text": "#30332e", "--muted": "#858981", "--subtle": "#a0a599",
  "--line": "#e5e6e0", "--green": "#304e3b", "--color-primary": "#b74e2d",
  "--color-primary-hover": "#963e25", "--color-on-primary": "#fff",
  "--color-primary-focus": "color-mix(in srgb, var(--color-primary) 74%, var(--surface))",
  "--surface": "#fff", "--sidebar": "#f5f5f2", "--elevated": "#fff",
  "--soft": "#f0f1eb", "--hover": "#e9eae5", "--control-hover": "#dce0d5",
  "--control-active": "#d0d7c8", "--focus-ring": "var(--color-primary-focus)",
  "--selected": "#e2e3dd", "--input": "#fafbf7", "--header": "#ffffffd9",
  "--atmosphere": "#f8f9f5", "--border-strong": "#daddd3", "--shadow": "#18241616",
  "--error-bg": "#fff6ef", "--error-border": "#ecd6cb", "--error-text": "#a14f32",
  "--notice-bg": "#f6f1df", "--notice-text": "#8b7747",
  "--notification-completed": "#21844a", "--notification-failed": "#d13e3e",
  "--notification-approval": "#bd650d", "--track": "#e5e9e1", "--thumb": "#fff",
};
const legacyDarkOverrides = {
  "--text": "#d0d0ce", "--muted": "#979795", "--subtle": "#777874",
  "--line": "#30302e", "--green": "#46725a", "--color-primary": "#ca7657",
  "--color-primary-hover": "#d78869", "--surface": "#242423", "--sidebar": "#1e1e1e",
  "--elevated": "#2b2b29", "--soft": "#30312e", "--hover": "#2a2a29",
  "--control-hover": "#3c3e37", "--control-active": "#494d41",
  "--focus-ring": "var(--color-primary-focus)", "--selected": "#343433",
  "--input": "#272725", "--header": "#242423e6", "--atmosphere": "#282925",
  "--border-strong": "#41423d", "--shadow": "#00000045", "--error-bg": "#382b25",
  "--error-border": "#614334", "--error-text": "#edac90", "--notice-bg": "#393427",
  "--notice-text": "#d2bd8a", "--notification-completed": "#6ccc8b",
  "--notification-failed": "#ff8787", "--notification-approval": "#ffb45c",
  "--track": "#464a43", "--thumb": "#e6e9e2",
};
const legacyBindings = {
  text: "--text", muted: "--muted", subtle: "--subtle", line: "--line", green: "--green",
  primary: "--color-primary", primaryHover: "--color-primary-hover", onPrimary: "--color-on-primary",
  surface: "--surface", sidebar: "--sidebar", elevated: "--elevated", soft: "--soft", hover: "--hover",
  controlHover: "--control-hover", controlActive: "--control-active", selected: "--selected",
  input: "--input", header: "--header", atmosphere: "--atmosphere", borderStrong: "--border-strong",
  error: "--error-text", errorBg: "--error-bg", errorBorder: "--error-border", noticeBg: "--notice-bg",
  noticeText: "--notice-text", notificationCompleted: "--notification-completed",
  notificationFailed: "--notification-failed", notificationApproval: "--notification-approval",
  shadow: "--shadow", track: "--track", thumb: "--thumb",
};
const legacyRootRules = {
  light: { color: "var(--text)", background: "var(--surface)", "color-scheme": "light" },
  dark: { "color-scheme": "dark" },
  systemDark: { "color-scheme": "dark", background: "#242423", color: "#d0d0ce" },
};
const derivedRuleFixture = {
  backgroundSidebarMix: 0.035, backgroundElevatedMix: 0, backgroundInputMix: 0.015,
  backgroundSoftMix: 0.04, backgroundHoverMix: 0.06, backgroundControlHoverMix: 0.08,
  backgroundControlActiveMix: 0.12, backgroundSelectedMix: 0.08, backgroundAtmosphereMix: 0.02,
  accentSelectedMix: 0.10, accentHoverMix: 0.12, headerAlphaLight: 0.85, headerAlphaDark: 0.90,
};
const ruleFixture = {
  algorithmVersion: 1, minimumTextContrast: 4.5, minimumLargeTextContrast: 3,
  minimumControlContrast: 3, enhancedTextContrast: 7, neutralChromaEpsilon: 1e-7,
  gamutSearchIterations: 20,
  ...derivedRuleFixture,
};
const javaDirectory = "android/app/src/main/java/com/cloudgeek/spool/android/";
function javaAssignments(code) {
  return Object.fromEntries([...code.matchAll(/\b(\w+) = dark \? (0x[\da-f]+) : (0x[\da-f]+);/g)]
    .map(([, name, dark, light]) => [name, { light, dark }]));
}
function expectedARGB(hex) {
  const digits = hex.slice(1);
  const expanded = digits.length <= 4 ? [...digits].map((digit) => digit.repeat(2)).join("") : digits;
  return "0x" + (expanded.length === 8 ? expanded.slice(6) + expanded.slice(0, 6) : "ff" + expanded);
}

test("P4 经典源、CSS、TS、Android 逐项等同独立旧色板", async () => {
  assert.deepEqual(source.palette.light, legacyLight);
  assert.deepEqual(source.palette.dark, legacyDarkOverrides);
  assert.deepEqual(source.palette.bindings, legacyBindings);
  assert.deepEqual(source.palette.rootRules, legacyRootRules);
  const expected = { light: legacyLight, dark: { ...legacyLight, ...legacyDarkOverrides } };
  const outputs = renderDesignTokens(source, options);
  const api = await runtime(source, "palette");
  assert.deepEqual(api.classicPalette, expected);
  assert.deepEqual(api.paletteBindings, legacyBindings);
  assert.deepEqual(api.classicPaletteRules, legacyRootRules);
  for (const value of [api.classicPalette, api.classicPalette.light, api.classicPalette.dark,
    api.paletteBindings, api.classicPaletteRules, api.classicPaletteRules.systemDark])
    assert.ok(Object.isFrozen(value));
  assert.throws(() => { api.classicPalette.dark["--text"] = "#000"; }, TypeError);
  const postcss = createRequire(path.join(root, "web/package.json"))("postcss");
  const css = postcss.parse(outputs.get("web/src/generated/palette.css"));
  const rules = css.nodes.filter((node) => node.type === "rule");
  const declarations = (rule) => Object.fromEntries(rule.nodes.filter((node) => node.type === "decl")
    .map((node) => [node.prop, node.value]));
  assert.deepEqual(rules.map((rule) => rule.selector), [":root", ':root[data-theme="dark"]']);
  assert.deepEqual(declarations(rules[0]), { ...legacyRootRules.light, ...legacyLight });
  assert.deepEqual(declarations(rules[1]), { ...legacyRootRules.dark, ...legacyDarkOverrides });
  const media = css.nodes.filter((node) => node.type === "atrule");
  assert.equal(media.length, 1);
  assert.equal(media[0].name, "media");
  assert.equal(media[0].params, "(prefers-color-scheme: dark)");
  assert.equal(media[0].nodes[0].selector, ":root:not([data-theme])");
  assert.deepEqual(declarations(media[0].nodes[0]), legacyRootRules.systemDark);
  const android = javaAssignments(outputs.get(javaDirectory + "WebPalette.java"));
  assert.deepEqual(android, Object.fromEntries(Object.entries(legacyBindings).map(([field, variable]) => [field, {
    light: expectedARGB(expected.light[variable]), dark: expectedARGB(expected.dark[variable]),
  }])));
  assert.deepEqual(android.header, { light: "0xd9ffffff", dark: "0xe6242423" });
  assert.deepEqual(android.shadow, { light: "0x16182416", dark: "0x45000000" });
  assert.deepEqual(android.onPrimary, { light: "0xffffffff", dark: "0xffffffff" });
  const model = readPaletteModel({ root });
  const { webPaletteBindings } = await import("../android/tools/web-palette-bindings.mjs");
  assert.deepEqual(model.light, expected.light);
  assert.deepEqual(model.dark, expected.dark);
  assert.deepEqual(webPaletteBindings, legacyBindings);
  assert.ok(Object.isFrozen(webPaletteBindings));
});

test("P4 people/source 原生派生色执行真实 JVM，保留经典色与对比度回退", { timeout: 60_000 }, async (t) => {
  const javaHome = [process.env.JAVA_HOME, "/Applications/Android Studio.app/Contents/jbr/Contents/Home"]
    .find((home) => home && existsSync(path.join(home, "bin/javac")) && existsSync(path.join(home, "bin/java")));
  const javac = javaHome ? path.join(javaHome, "bin/javac") : Bun.which("javac");
  const java = javaHome ? path.join(javaHome, "bin/java") : Bun.which("java");
  const processOptions = { encoding: "utf8", timeout: 15_000 };
  const version = javac && spawnSync(javac, ["-version"], processOptions);
  assert.ifError(version?.error);
  const major = version && /javac (\d+)/.exec(version.stdout + version.stderr);
  if (!java || !major || version.status !== 0 || Number(major[1]) < 17) {
    t.skip("Native palette integration requires an installed JDK 17 or later");
    return;
  }
  const scratch = await createScratch("native-palette-test");
  t.after(() => fs.rm(scratch, { recursive: true, force: true }));
  const probe = path.join(scratch, "NativeDerivedPaletteProbe.java");
  // Snapshot is only an input holder; all palette and contrast logic comes from production.
  await fs.writeFile(probe, `package com.cloudgeek.spool.android;
public final class NativeDerivedPaletteProbe {
    private static void dump(String name, String mode, Object palette) throws Exception {
        for (java.lang.reflect.Field field : palette.getClass().getDeclaredFields())
            System.out.printf("%s %s %s 0x%08x%n", name, mode, field.getName(), field.getInt(palette));
    }
    public static void main(String[] args) throws Exception {
        for (boolean dark : new boolean[] {false, true}) {
            String mode = dark ? "dark" : "light";
            dump("NativePeoplePalette", mode, new NativePeoplePalette(dark));
            dump("NativeSourcePalette", mode, new NativeSourcePalette(dark));
        }
        WebPalette custom = new WebPalette(false, java.util.Map.of(
            "--elevated", "#FFFFFF", "--color-primary", "#000000", "--text", "#000000"));
        dump("custom", "light", new NativePeoplePalette(custom));
        dump("enhanced", "light", new NativePeoplePalette(new NativeAppearanceSnapshot(new WebPalette(false), true)));
    }
}
final class NativeAppearanceSnapshot {
    final WebPalette palette;
    final boolean moreContrast;
    NativeAppearanceSnapshot(WebPalette palette, boolean moreContrast) {
        this.palette = palette; this.moreContrast = moreContrast;
    }
}
`);
  const compile = spawnSync(javac, ["-encoding", "UTF-8", "-d", scratch, probe,
    ...["WebPalette", "NativePaletteRules", "NativePaletteColor", "NativePeoplePalette", "NativeSourcePalette"]
      .map((name) => path.join(root, javaDirectory + name + ".java")),
  ], processOptions);
  assert.ifError(compile.error);
  assert.equal(compile.status, 0, compile.stderr);
  const result = spawnSync(java, ["-cp", scratch, "com.cloudgeek.spool.android.NativeDerivedPaletteProbe"], processOptions);
  assert.ifError(result.error);
  assert.equal(result.status, 0, result.stderr);
  const actual = {};
  for (const line of result.stdout.trim().split("\n")) {
    const [name, mode, field, value] = line.trim().split(/\s+/);
    ((actual[name] ??= {})[field] ??= {})[mode] = value;
  }
  const expected = {
    NativePeoplePalette: {
      // Half the mix reaches 4.5:1 in light mode; both dark mixes fail and use elevated.
      selection: { light: "0xfffcf7f6", dark: "0xff2b2b29" },
      own: { light: "0xfff7ece8", dark: "0xff3c332e" },
      border: { light: "0x2eb74e2d", dark: "0x2eca7657" },
    },
    NativeSourcePalette: {
      foreground: { light: "0xff0a0a0a", dark: "0xfffafafa" },
      selection: { light: "0xfff7dfd6", dark: "0xff503d34" },
      gutterSelection: { light: "0xfff3d2c7", dark: "0xff68483b" },
      selectedNumber: { light: "0xff20649e", dark: "0xff72b6ff" },
    },
    custom: {
      selection: { light: "0xffe8e8e8" },
      own: { light: "0xffe3e3e3" },
      border: { light: "0x2e000000" },
    },
    enhanced: {
      selection: { light: "0xffffffff" },
      own: { light: "0xfff7ece8" },
      border: { light: "0x2eb74e2d" },
    },
  };
  assert.deepEqual(actual, expected);
});

test("P4 规则在 JSON、只读 TS 与普通 JVM 常量中只有一个源", async () => {
  const api = await runtime(source, "palette");
  assert.deepEqual(source.palette.rules, ruleFixture);
  assert.deepEqual(api.paletteRules, ruleFixture);
  assert.ok(Object.isFrozen(api.paletteRules));
  const java = renderDesignTokens(source, options).get(javaDirectory + "NativePaletteRules.java");
  const constants = Object.fromEntries([...java.matchAll(/static final (int|double) (\w+) = ([\deE.+-]+);/g)]
    .map(([, type, name, value]) => [name, { type, value: Number(value) }]));
  assert.deepEqual(constants, Object.fromEntries(Object.entries(ruleFixture).map(([name, value]) => [name, {
    type: ["algorithmVersion", "gamutSearchIterations"].includes(name) ? "int" : "double", value,
  }])));
  assert.equal(Object.hasOwn((await runtime(source)).typographyTokens, "palette"), false);
});

test("P4 原生派生读取解析后的别名，保留亮暗继承", () => {
  const tokens = fresh();
  tokens.palette.light["--primary-base"] = "var(--green)";
  tokens.palette.light["--color-primary"] = "var(--primary-base)";
  tokens.palette.dark["--color-primary"] = "var(--primary-base)";
  tokens.palette.light["--elevated"] = "var(--surface)";
  tokens.palette.dark["--elevated"] = "var(--surface)";
  const { palette } = validateDesignTokens(tokens, options);
  assert.equal(paletteHex(palette.light, "--color-primary"), "#304e3b");
  assert.equal(paletteHex(palette.dark, "--color-primary"), "#46725a");
  assert.equal(paletteHex(palette.light, "--elevated"), "#fff");
  assert.equal(paletteHex(palette.dark, "--elevated"), "#242423");
});

test("P4 原生绑定拒绝 Java 关键字和构造参数同名字段", () => {
  for (const name of ["class", "dark", "true", "null", "switch"]) {
    const tokens = fresh();
    tokens.palette.bindings[name] = "--text";
    assert.throws(() => renderDesignTokens(tokens, options), /Java 关键字或生成器保留名称/);
  }
});

test("P4 颜色、变量名和绑定名的末尾换行不属于合法格式", () => {
  for (const suffix of ["\n", "\r", "\u2028", "\u2029"]) {
    for (const change of [
      tokens => { tokens.palette.light["--header"] = "#abc" + suffix; },
      tokens => { tokens.palette.light["--focus-ring"] = "var(--text)" + suffix; },
      tokens => { tokens.palette.light["--focus-ring"] += suffix; },
      tokens => { tokens.palette.light["--extra" + suffix] = "#fff"; },
      tokens => { tokens.palette.bindings["extra" + suffix] = "--text"; },
      tokens => { tokens.palette.bindings.onPrimary = "--text" + suffix; },
      tokens => { tokens.palette.rootRules.systemDark.color = "#fff" + suffix; },
    ]) {
      const tokens = fresh();
      change(tokens);
      assert.throws(() => renderDesignTokens(tokens, options), /格式不符合|未知属性/);
    }
  }
});

test("P4 颜色表达式、引用、兼容字段及算法常量严格校验", () => {
  const cases = [
    [(tokens) => { delete tokens.palette; }, /palette/],
    [(tokens) => { tokens.palette.version = 2; }, /palette.version/],
    [(tokens) => { delete tokens.palette.light["--focus-ring"]; }, /focus-ring/],
    [(tokens) => { delete tokens.palette.bindings.onPrimary; }, /onPrimary/],
    [(tokens) => { tokens.palette.bindings.onPrimary = "--missing"; }, /未知颜色变量/],
    [(tokens) => { tokens.palette.light["--text"] = "red"; }, /格式不符合/],
    [(tokens) => { tokens.palette.light["--text"] = "#12345"; }, /格式不符合/],
    [(tokens) => { tokens.palette.light["--text"] = "#1234567"; }, /格式不符合/],
    [(tokens) => { tokens.palette.light["--text"] = "#fff; color: red"; }, /格式不符合/],
    [(tokens) => { tokens.palette.light["--text"] = "url(https://example.invalid)"; }, /格式不符合/],
    [(tokens) => { tokens.palette.light["--focus-ring"] = "var(--missing)"; }, /未知颜色变量/],
    [(tokens) => { tokens.palette.dark["--extra"] = "#fff"; }, /已有亮色变量/],
    [(tokens) => { tokens.palette.dark["--surface"] = "var(--surface)"; }, /循环颜色变量/],
    [(tokens) => { tokens.palette.dark["--surface"] = "var(--text)"; tokens.palette.dark["--text"] = "var(--surface)"; }, /循环颜色变量/],
    [(tokens) => { tokens.palette.light["--color-primary-focus"] = "color-mix(in srgb, var(--color-primary) 101%, var(--surface))"; }, /非法颜色表达式/],
    [(tokens) => { tokens.palette.light["--color-primary-focus"] = "color-mix(in lab, var(--color-primary) 74%, var(--surface))"; }, /格式不符合/],
    [(tokens) => { tokens.palette.bindings.onPrimary = "--color-primary-focus"; }, /必须解析为十六进制/],
    [(tokens) => { tokens.palette.rootRules.systemDark.color = "var(--missing)"; }, /未知颜色变量/],
    [(tokens) => { tokens.palette.rootRules.systemDark.position = "fixed"; }, /未知属性/],
    [(tokens) => { tokens.palette.themes = {}; }, /未知属性/],
  ];
  for (const key of Object.keys(ruleFixture)) {
    if (Object.hasOwn(derivedRuleFixture, key)) {
      for (const value of [-0.01, 1.01, NaN, Infinity, "0.5", null])
        cases.push([(tokens) => { tokens.palette.rules[key] = value; }, /palette.rules/]);
    } else {
      cases.push([(tokens) => { tokens.palette.rules[key] *= 2; }, /palette.rules/]);
    }
    cases.push([(tokens) => { delete tokens.palette.rules[key]; }, /缺少必填值/]);
  }
  cases.push([(tokens) => { tokens.palette.rules.custom = 1; }, /未知属性/]);
  for (const [change, pattern] of cases) {
    const tokens = fresh();
    change(tokens);
    assert.throws(() => renderDesignTokens(tokens, options), pattern);
  }
});

test("P4 共享派生系数允许有限的闭区间端点，不锁死为默认值", () => {
  for (const key of Object.keys(derivedRuleFixture)) {
    for (const value of [0, 0.5, 1]) {
      const tokens = fresh();
      tokens.palette.rules[key] = value;
      assert.equal(validateDesignTokens(tokens, options).palette.rules[key], value);
    }
  }
});

test("P4 五套主题为冻结的经典差异，背景与强调色完整且语义状态色继承", async () => {
  const { builtInThemes } = await runtime(source, "themes");
  assert.deepEqual(builtInThemes, readThemeModel({ root }));
  assert.deepEqual(Object.keys(builtInThemes), ["spool", ...themeIds]);
  assert.deepEqual(builtInThemes.spool, { light: {}, dark: {} });
  assert.ok(Object.isFrozen(builtInThemes));
  const backgrounds = [
    "--surface", "--sidebar", "--elevated", "--input", "--soft", "--hover",
    "--control-hover", "--control-active", "--selected", "--header", "--atmosphere",
    "--color-primary", "--color-primary-hover",
  ];
  const semantic = [
    "--error-bg", "--error-border", "--error-text", "--notice-bg", "--notice-text",
    "--notification-completed", "--notification-failed", "--notification-approval",
  ];
  for (const [id, theme] of Object.entries(builtInThemes)) {
    assert.ok(Object.isFrozen(theme));
    for (const mode of ["light", "dark"]) {
      assert.ok(Object.isFrozen(theme[mode]));
      assert.throws(() => { theme[mode]["--surface"] = "#123456"; }, TypeError);
      if (id === "spool") continue;
      assert.deepEqual(theme[mode], themeSource[id][mode]);
      assert.ok(Object.keys(theme[mode]).length < Object.keys(legacyLight).length);
      for (const name of backgrounds) assert.ok(Object.hasOwn(theme[mode], name), `${id}.${mode}.${name}`);
      for (const value of Object.values(theme[mode])) assert.match(value, /^#[a-fA-F0-9]{6}$/);
      for (const name of semantic) assert.equal(Object.hasOwn(theme[mode], name), false);
    }
  }
  assert.equal(await fs.stat(path.join(root, "ui/themes/spool.json")).then(() => true, () => false), false);
});

test("P4 forest 暗色十类文字背景为增强 7:1 保留可达空间与交互层次", () => {
  const backgrounds = [
    "--surface", "--sidebar", "--elevated", "--input", "--soft", "--hover",
    "--control-hover", "--control-active", "--selected", "--atmosphere",
  ];
  // 独立使用 WCAG sRGB 相对亮度公式，不调用运行时 solver 或颜色转换实现。
  const luminance = (hex) => [0.2126, 0.7152, 0.0722].reduce((sum, weight, index) => {
    const channel = parseInt(hex.slice(1 + index * 2, 3 + index * 2), 16) / 255;
    return sum + weight * (channel <= 0.04045 ? channel / 12.92 : ((channel + 0.055) / 1.055) ** 2.4);
  }, 0);
  const dark = themeSource.forest.dark;
  for (const name of backgrounds) {
    const whiteContrast = 1.05 / (luminance(dark[name]) + 0.05);
    assert.ok(whiteContrast >= 7, `${name} ${dark[name]} 白字对比度 ${whiteContrast}`);
  }
  assert.ok(luminance(dark["--control-active"]) > luminance(dark["--control-hover"]));
  assert.ok(luminance(dark["--control-active"]) > luminance(dark["--selected"]));
});

test("P4 NativeThemeData 与 Web 的经典、主题差异和字段绑定逐项一致", async () => {
  const outputs = renderDesignTokens(source, options);
  const java = outputs.get(javaDirectory + "NativeThemeData.java");
  const maps = Object.fromEntries([...java.matchAll(/private static final Map<String, String> (\w+) = map\(\n([\s\S]*?)\n    \);/g)]
    .map(([, name, body]) => {
      const entries = JSON.parse(`[${body}]`);
      return [name, Object.fromEntries(Array.from({ length: entries.length / 2 }, (_, index) => entries.slice(index * 2, index * 2 + 2)))];
    }));
  const expected = {
    CLASSIC_LIGHT: legacyLight,
    CLASSIC_DARK: { ...legacyLight, ...legacyDarkOverrides },
    BINDINGS: legacyBindings,
  };
  for (const id of themeIds)
    for (const mode of ["light", "dark"])
      expected[`${id.toUpperCase()}_${mode.toUpperCase()}`] = themeSource[id][mode];
  assert.deepEqual(maps, expected);
});

test("P4 主题拒绝未知字段或角色、缺失变体、不透明长 hex 之外的值及全板复制", async (t) => {
  const scratch = await sourceFixture(t);
  const file = path.join(scratch, "ui/themes/paper.json");
  const cases = [
    [(theme) => { theme.version = 2; }, /version/],
    [(theme) => { theme.label = "Paper"; }, /未知属性/],
    [(theme) => { theme.id = "unknown"; }, /未知枚举/],
    [(theme) => { theme.id = "spool"; }, /未知枚举/],
    [(theme) => { theme.id = "mist"; }, /文件名一致/],
    [(theme) => { delete theme.light; }, /缺少必填值/],
    [(theme) => { delete theme.dark; }, /缺少必填值/],
    [(theme) => { theme.dark = null; }, /必须为对象/],
    [(theme) => { theme.light = []; }, /必须为对象/],
    [(theme) => { theme.light["--unknown-role"] = "#123456"; }, /未知颜色变量/],
    [(theme) => { theme.light.surface = "#123456"; }, /未知属性/],
    [(theme) => { theme.light["--color-on-primary"] = "#FFFFFF"; }, /经典基线相同/],
    [(theme) => { theme.dark["--color-on-primary"] = "#ffffff"; }, /经典基线相同/],
    [(theme) => { theme.light = Object.fromEntries(Object.keys(legacyLight).map((name) => [name, "#123456"])); }, /全板复制/],
  ];
  for (const value of ["#abc", "#abcd", "#123456ff", "#12345G", "red", "var(--surface)",
    "color-mix(in srgb, var(--color-primary) 50%, var(--surface))", "#123456;", "#123456\n", 123, null, {}])
    cases.push([(theme) => { theme.light["--surface"] = value; }, /格式不符合|必须为字符串/]);
  for (const [change, pattern] of cases) {
    const theme = structuredClone(themeSource.paper);
    change(theme);
    await fs.writeFile(file, JSON.stringify(theme));
    assert.throws(() => readThemeModel({ root: scratch }), pattern);
    assert.throws(() => generateDesignTokens({ root: scratch }), pattern);
  }
  await fs.writeFile(file, JSON.stringify(themeSource.paper));
  const duplicate = { ...themeSource.mist, id: "paper" };
  await fs.writeFile(path.join(scratch, "ui/themes/mist.json"), JSON.stringify(duplicate));
  assert.throws(() => readThemeModel({ root: scratch }), /重复主题 id/);
});

test("P4 主题只读取明确四条路径；经典模型不依赖主题夹具", async (t) => {
  const scratch = await sourceFixture(t, { themes: false });
  assert.deepEqual(readPaletteModel({ root: scratch }), readPaletteModel({ root }));
  assert.throws(() => readThemeModel({ root: scratch }), /paper\.json/);
  await fs.mkdir(path.join(scratch, "ui/themes"));
  for (const id of themeIds)
    await fs.writeFile(path.join(scratch, `ui/themes/${id}.json`), JSON.stringify(themeSource[id]));
  await fs.writeFile(path.join(scratch, "ui/themes/unrelated.json"), "不是 JSON");
  assert.deepEqual(readThemeModel({ root: scratch }), readThemeModel({ root }));
  assert.deepEqual(renderDesignTokens(source, { root: scratch }), renderDesignTokens(source, options));
});

test("P4 var 继承、短透明 hex 和颜色变更同源生成，不污染排版产物", async () => {
  const tokens = fresh();
  tokens.palette.light["--color-on-primary"] = "var(--surface)";
  tokens.palette.light["--header"] = "#abcd";
  tokens.palette.dark["--surface"] = "#123456";
  const api = await runtime(tokens, "palette");
  assert.equal(api.classicPalette.dark["--color-on-primary"], "var(--surface)");
  const outputs = renderDesignTokens(tokens, options);
  const java = javaAssignments(outputs.get(javaDirectory + "WebPalette.java"));
  assert.deepEqual(java.onPrimary, { light: "0xffffffff", dark: "0xff123456" });
  assert.equal(java.header.light, "0xddaabbcc");
  const baseline = renderDesignTokens(source, options);
  for (const file of ["web/src/generated/typography.css", "web/src/generated/typography.ts", javaDirectory + "NativeTypography.java"])
    assert.equal(outputs.get(file), baseline.get(file));
});

test("设计定义和提交的生成物没有漂移", () => {
  assert.equal(generateDesignTokens({ root, check: true }).length, 9);
});

test("schema 与语义校验拒绝缺失、非法值、未知引用及字阶倒置", () => {
  const cases = [
    [
      (tokens) => {
        delete tokens.fontSizes.sm;
      },
      /fontSizes.sm/,
    ],
    [
      (tokens) => {
        delete tokens.fontSizes.lg.large;
      },
      /fontSizes.lg.large/,
    ],
    [
      (tokens) => {
        tokens.defaultTextSize = "huge";
      },
      /defaultTextSize/,
    ],
    [
      (tokens) => {
        tokens.fontSizes.lg.normal = 0;
      },
      /必须大于 0/,
    ],
    [
      (tokens) => {
        tokens.fontSizes.lg.normal = -1;
      },
      /必须大于 0/,
    ],
    [
      (tokens) => {
        tokens.fontSizes.lg.normal = NaN;
      },
      /有限数值/,
    ],
    [
      (tokens) => {
        tokens.fontSizes.lg.normal = Infinity;
      },
      /有限数值/,
    ],
    [
      (tokens) => {
        tokens.lineHeights.reading = 0;
      },
      /lineHeights.reading/,
    ],
    [
      (tokens) => {
        tokens.fontSizes.lg.small = 16;
      },
      /反向变化/,
    ],
    [
      (tokens) => {
        tokens.fontSizes.md.large = 19;
      },
      /倒置/,
    ],
    [
      (tokens) => {
        tokens.roles["text.body"].size = "missing";
      },
      /未知枚举/,
    ],
    [
      (tokens) => {
        tokens.roles["text.body"].weight = "bold";
      },
      /未知枚举/,
    ],
    [
      (tokens) => {
        tokens.roles["text.body"].font = "downloaded";
      },
      /未知枚举/,
    ],
    [
      (tokens) => {
        tokens.roles["text.body"].lineHeight = "wide";
      },
      /未知枚举/,
    ],
    [
      (tokens) => {
        tokens.roles["text.body"].color = "brand";
      },
      /未知枚举/,
    ],
    [
      (tokens) => {
        tokens.roles["text.body"].sizeNumber = 17;
      },
      /未知属性/,
    ],
    [
      (tokens) => {
        tokens.roles["text.body"] = { alias: "text.missing" };
      },
      /未知角色引用/,
    ],
    [
      (tokens) => {
        tokens.roles["text.body"] = { alias: "text.body" };
      },
      /循环角色引用/,
    ],
    [
      (tokens) => {
        tokens.roles["text.body"] = { alias: "text.input" };
        tokens.roles["text.input"] = { alias: "text.body" };
      },
      /循环角色引用/,
    ],
    [
      (tokens) => {
        tokens.roles["private-role"] = tokens.roles["text.ui"];
      },
      /未知属性/,
    ],
    [
      (tokens) => {
        tokens.colors.secondary.web = "--missing";
      },
      /未知 Web 色名/,
    ],
    [
      (tokens) => {
        tokens.colors.secondary.android = "text";
      },
      /颜色引用不一致/,
    ],
    [
      (tokens) => {
        tokens.colors.tertiary = { web: "--subtle", android: "subtle" };
      },
      /不能承载必要信息/,
    ],
    [
      (tokens) => {
        tokens.fonts.system.android = "monospace";
      },
      /保留系统/,
    ],
    [
      (tokens) => {
        tokens.fonts.system.web = "monospace";
      },
      /保留系统及等宽/,
    ],
    [
      (tokens) => {
        tokens.fonts.system.web += "; color: red";
      },
      /格式不符合/,
    ],
    [
      (tokens) => {
        tokens.editor.minFontSize = 15;
      },
      /minFontSize/,
    ],
    [
      (tokens) => {
        tokens.widths.readingMaxWidth.value = 0;
      },
      /readingMaxWidth.value/,
    ],
    [
      (tokens) => {
        tokens.widths.readingMaxWidth.unit = "ch";
      },
      /未知枚举/,
    ],
    [
      (tokens) => {
        delete tokens.presentation.densitySpacing;
      },
      /densitySpacing/,
    ],
    [
      (tokens) => {
        tokens.presentation.densitySpacing.compact = 0;
      },
      /必须大于 0/,
    ],
    [
      (tokens) => {
        tokens.presentation.densitySpacing.normal = 2;
      },
      /必须为 1/,
    ],
    [
      (tokens) => {
        tokens.presentation.cornerScale.rounded = 3;
      },
      /不能大于 2/,
    ],
    [
      (tokens) => {
        tokens.presentation.cornerScale.private = 1;
      },
      /未知属性/,
    ],
    [
      (tokens) => {
        delete tokens.markdownHeadings.h6;
      },
      /markdownHeadings.h6/,
    ],
    [
      (tokens) => {
        tokens.markdownHeadings.h1 = "text.body";
      },
      /未知枚举/,
    ],
    [
      (tokens) => {
        tokens.markdownHeadings.h7 = "text.heading.sm";
      },
      /未知属性/,
    ],
    [
      (tokens) => {
        tokens.fonts.serif.android = "sans-serif";
      },
      /serif 回退/,
    ],
    [
      (tokens) => {
        tokens.presentation.readingSpacing.compact = 2;
      },
      /行距不能倒置/,
    ],
    [
      (tokens) => {
        tokens.presentation.readingSpacing.normal = 1.75;
      },
      /未知属性/,
    ],
    [
      (tokens) => {
        tokens.presentation.readingWidth.narrow = 60;
      },
      /宽度不能倒置/,
    ],
  ];
  for (const [change, expected] of cases) {
    const tokens = fresh();
    change(tokens);
    assert.throws(() => validateDesignTokens(tokens, options), expected);
  }
});

test("阅读行距顺序以解析后的正文角色为标准，拒绝合法引用造成的倒置", () => {
  for (const change of [
    (tokens) => {
      tokens.roles["text.body"].lineHeight = "tight";
    },
    (tokens) => {
      tokens.roles["text.body"] = { alias: "text.heading.lg" };
    },
    (tokens) => {
      tokens.roles["text.body"].lineHeight = "relaxed";
      tokens.lineHeights.relaxed = 2;
    },
  ]) {
    const tokens = fresh();
    change(tokens);
    assert.throws(
      () => validateDesignTokens(tokens, options),
      /presentation.readingSpacing.*行距不能倒置/,
    );
    assert.throws(
      () => renderDesignTokens(tokens, options),
      /presentation.readingSpacing.*行距不能倒置/,
    );
  }
});

test("合法正文引用和别名决定标准行距，不受未使用的 reading 值影响", async () => {
  for (const body of [
    { ...source.roles["text.body"], lineHeight: "normal" },
    { alias: "text.secondary" },
  ]) {
    const tokens = fresh();
    tokens.roles["text.body"] = body;
    tokens.presentation.readingSpacing = { compact: 1.4, relaxed: 1.65 };
    const api = await runtime(tokens);
    assert.equal(api.typographyTokens.presentation.readingSpacing.normal, 1.5);
    assert.equal(api.resolveTypography("text.body").lineHeight, 1.5);
  }
});

test("Web 阅读字体必须包含真正的 serif generic family", () => {
  for (const web of [
    "sans-serif",
    "system-ui, sans-serif",
    '"Example Serif", sans-serif',
    "ui-serif, Georgia",
    '"serif", sans-serif',
    '"Custom, serif, Family", sans-serif',
    "'Custom, serif, Family', sans-serif",
  ]) {
    const tokens = fresh();
    tokens.fonts.serif.web = web;
    assert.throws(
      () => validateDesignTokens(tokens, options),
      /fonts.serif.*serif 回退/,
      web,
    );
  }
  for (const web of ["serif", '"Times New Roman", serif', "Georgia, SeRiF"]) {
    const tokens = fresh();
    tokens.fonts.serif.web = web;
    assert.doesNotThrow(() => validateDesignTokens(tokens, options), web);
  }
});

test("新增未实现的 schema 关键字不能静默忽略", async () => {
  const schema = JSON.parse(
    await fs.readFile(path.join(root, "ui/design-tokens.schema.json"), "utf8"),
  );
  schema.properties.fontSizes.minProperties = 7;
  assert.throws(
    () => validateDesignTokens(source, { root, schema }),
    /未实现的关键字 minProperties/,
  );
});

test("改变共享档位只影响对应模式和角色，阅读行距不覆盖输入", async () => {
  const tokens = fresh();
  tokens.fontSizes.lg.normal = 16;
  const api = await runtime(tokens);
  for (const role of ["text.body", "text.input", "text.heading.sm"])
    assert.equal(api.resolveTypography(role, "normal").fontSize, 16);
  assert.equal(api.resolveTypography("text.ui", "normal").fontSize, 14);
  assert.equal(api.resolveTypography("text.body", "small").fontSize, 14);
  assert.equal(api.resolveTypography("text.body", "large").fontSize, 18);
  tokens.lineHeights.reading = 1.8;
  const spacing = await runtime(tokens);
  assert.equal(spacing.resolveTypography("text.body").lineHeight, 1.8);
  assert.equal(spacing.resolveTypography("text.input").lineHeight, 1.65);
});

test("P3 密度和圆角共享定义有独立预期，不改字号角色", async () => {
  const api = await runtime(fresh());
  assert.deepEqual(api.typographyTokens.presentation.densitySpacing, {
    compact: 0.75,
    normal: 1,
    comfortable: 1.25,
  });
  assert.deepEqual(api.typographyTokens.presentation.cornerScale, {
    subtle: 0.5,
    normal: 1,
    rounded: 1.5,
  });
  assert.ok(Object.isFrozen(api.typographyTokens.presentation.densitySpacing));
  assert.equal(api.resolveTypography("text.body").fontSize, 15);
});

test("P3 六级标题与阅读选项有独立预期，标准值从单一基础定义派生", async () => {
  const tokens = fresh();
  const api = await runtime(tokens);
  assert.deepEqual(api.typographyTokens.markdownHeadings, {
    h1: "text.heading.lg",
    h2: "text.heading.md",
    h3: "text.heading.sm",
    h4: "text.heading.sm",
    h5: "text.heading.sm",
    h6: "text.heading.sm",
  });
  assert.deepEqual(api.typographyTokens.presentation.readingSpacing, {
    compact: 1.5,
    normal: 1.75,
    relaxed: 1.9,
  });
  assert.deepEqual(api.typographyTokens.presentation.readingWidth, {
    narrow: 40,
    normal: 48,
    wide: 56,
  });
  assert.equal(api.typographyTokens.fonts.serif.android, "serif");
  assert.ok(Object.isFrozen(api.typographyTokens.markdownHeadings));
  tokens.lineHeights.reading = 1.8;
  tokens.widths.readingMaxWidth.value = 50;
  const changed = await runtime(tokens);
  assert.equal(
    changed.typographyTokens.presentation.readingSpacing.normal,
    1.8,
  );
  assert.equal(changed.typographyTokens.presentation.readingWidth.normal, 50);
  assert.equal(changed.resolveTypography("text.input").lineHeight, 1.65);
});

test("有效角色别名解析到同一基础引用，新增角色不另建字阶", async () => {
  const tokens = fresh();
  tokens.roles["text.note"] = { alias: "text.secondary" };
  const api = await runtime(tokens);
  const note = api.resolveTypography("text.note", "large");
  assert.equal(note.fontSize, 15);
  assert.equal(note.colorRole, "secondary");
  assert.equal(note.fontWeight, 400);
  assert.equal(note.lineHeight, 1.5);
});

test("生成稳定可复现，不依赖 token 或主题 JSON 对象的插入顺序", async (t) => {
  function reverse(value) {
    if (!value || typeof value !== "object") return value;
    if (Array.isArray(value)) return value.map(reverse);
    return Object.fromEntries(
      Object.entries(value)
        .reverse()
        .map(([key, item]) => [key, reverse(item)]),
    );
  }
  const scratch = await sourceFixture(t);
  for (const id of themeIds)
    await fs.writeFile(path.join(scratch, `ui/themes/${id}.json`), JSON.stringify(reverse(themeSource[id])));
  assert.deepEqual(
    renderDesignTokens(source, options),
    renderDesignTokens(reverse(source), { root: scratch }),
  );
  generateDesignTokens({ root: scratch });
  assert.equal(generateDesignTokens({ root: scratch, check: true }).length, 9);
});

test("--check 只比较；缺失和损坏文件不会被创建或改写", async (t) => {
  const scratch = await sourceFixture(t);
  assert.throws(
    () => generateDesignTokens({ root: scratch, check: true }),
    /生成产物漂移/,
  );
  assert.equal(
    await fs.stat(path.join(scratch, "web/src/generated")).then(
      () => true,
      () => false,
    ),
    false,
  );
  const files = generateDesignTokens({ root: scratch });
  assert.equal(generateDesignTokens({ root: scratch, check: true }).length, 9);
  const damaged = path.join(scratch, files[0]);
  await fs.writeFile(damaged, "合成损坏产物\n");
  assert.throws(
    () => generateDesignTokens({ root: scratch, check: true }),
    /生成产物漂移/,
  );
  assert.equal(await fs.readFile(damaged, "utf8"), "合成损坏产物\n");
  const before = await fs.readFile(path.join(scratch, files[1]), "utf8");
  const invalid = fresh();
  invalid.fontSizes.lg.normal = 0;
  await fs.writeFile(
    path.join(scratch, "ui/design-tokens.json"),
    JSON.stringify(invalid),
  );
  assert.throws(() => generateDesignTokens({ root: scratch }), /必须大于 0/);
  assert.equal(await fs.readFile(path.join(scratch, files[1]), "utf8"), before);
});
