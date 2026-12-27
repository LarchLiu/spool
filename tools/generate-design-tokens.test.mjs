import assert from "node:assert/strict";
import test from "node:test";
import fs from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { createRequire } from "node:module";
import {
  generateDesignTokens,
  paletteHex,
  readPaletteModel,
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
const ruleFixture = {
  algorithmVersion: 1, minimumTextContrast: 4.5, minimumLargeTextContrast: 3,
  minimumControlContrast: 3, enhancedTextContrast: 7, neutralChromaEpsilon: 1e-7,
  gamutSearchIterations: 20,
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

test("P4 people/source 原生派生色保持独立旧结果", async () => {
  const expected = {
    NativePeoplePalette: {
      selection: { light: "0xfff9efec", dark: "0xff39322d" },
      own: { light: "0xfff7ece8", dark: "0xff3c332e" },
      border: { light: "0x2eb74e2d", dark: "0x2eca7657" },
    },
    NativeSourcePalette: {
      foreground: { light: "0xff0a0a0a", dark: "0xfffafafa" },
      selection: { light: "0xfff7dfd6", dark: "0xff503d34" },
      gutterSelection: { light: "0xfff3d2c7", dark: "0xff68483b" },
      selectedNumber: { light: "0xff20649e", dark: "0xff72b6ff" },
    },
  };
  for (const [name, values] of Object.entries(expected))
    assert.deepEqual(javaAssignments(await fs.readFile(path.join(root, javaDirectory + name + ".java"), "utf8")), values);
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
    cases.push([(tokens) => { tokens.palette.rules[key] *= 2; }, /palette.rules/]);
    cases.push([(tokens) => { delete tokens.palette.rules[key]; }, /缺少必填值/]);
  }
  cases.push([(tokens) => { tokens.palette.rules.custom = 1; }, /未知属性/]);
  for (const [change, pattern] of cases) {
    const tokens = fresh();
    change(tokens);
    assert.throws(() => renderDesignTokens(tokens, options), pattern);
  }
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
  assert.equal(generateDesignTokens({ root, check: true }).length, 7);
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

test("生成稳定可复现，不依赖 JSON 对象的插入顺序", () => {
  function reverse(value) {
    if (!value || typeof value !== "object") return value;
    if (Array.isArray(value)) return value.map(reverse);
    return Object.fromEntries(
      Object.entries(value)
        .reverse()
        .map(([key, item]) => [key, reverse(item)]),
    );
  }
  assert.deepEqual(
    renderDesignTokens(source, options),
    renderDesignTokens(reverse(source), options),
  );
});

test("--check 只比较；缺失和损坏文件不会被创建或改写", async (t) => {
  const scratch = await createScratch("design-tokens-test");
  t.after(() => fs.rm(scratch, { recursive: true, force: true }));
  for (const file of [
    "ui/design-tokens.json",
    "ui/design-tokens.schema.json",
  ]) {
    await fs.mkdir(path.dirname(path.join(scratch, file)), { recursive: true });
    await fs.copyFile(path.join(root, file), path.join(scratch, file));
  }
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
  assert.equal(generateDesignTokens({ root: scratch, check: true }).length, 7);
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
