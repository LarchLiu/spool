#!/usr/bin/env bun
// 共享排版、经典色板与主题差异的唯一生成入口；经典基线与主题文件分开保存。
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const repository = path.resolve(
  path.dirname(fileURLToPath(import.meta.url)),
  "..",
);
const sourcePath = "ui/design-tokens.json";
const schemaPath = "ui/design-tokens.schema.json";
// 固定读取内置主题，不扫描目录，避免将临时文件或任意 JSON 带入产物。
const themePaths = [
  "ui/themes/paper.json",
  "ui/themes/mist.json",
  "ui/themes/forest.json",
  "ui/themes/graphite.json",
];
const readJSON = (file) => JSON.parse(fs.readFileSync(file, "utf8"));
const own = (value, key) => Object.hasOwn(value, key);
const fail = (location, message) => {
  throw new Error(`${location}: ${message}`);
};

// 仅实现本仓库 schema 使用的关键字，不作为通用 JSON Schema 引擎。
// 新增未实现的关键字必须失败，不能静默放宽检查。
function validateSchemaDefinition(schema) {
  const supported = new Set([
    "$schema",
    "$defs",
    "$ref",
    "title",
    "description",
    "type",
    "additionalProperties",
    "required",
    "properties",
    "patternProperties",
    "oneOf",
    "const",
    "enum",
    "minimum",
    "exclusiveMinimum",
    "maximum",
    "minLength",
    "pattern",
  ]);
  for (const key of Object.keys(schema))
    if (!supported.has(key)) fail("schema", `未实现的关键字 ${key}`);
  for (const key of ["$defs", "properties", "patternProperties"]) {
    for (const definition of Object.values(schema[key] || {}))
      validateSchemaDefinition(definition);
  }
  for (const definition of schema.oneOf || [])
    validateSchemaDefinition(definition);
  if (
    schema.type &&
    !["object", "number", "integer", "string"].includes(schema.type)
  )
    fail("schema", `未实现的类型 ${schema.type}`);
}
function validateSchema(value, schema, document, location = "tokens") {
  if (schema.$ref) {
    if (!schema.$ref.startsWith("#/$defs/"))
      fail(location, "不支持的 schema 引用");
    const target = document.$defs[schema.$ref.slice(8)];
    if (!target) fail(location, `未知 schema 引用 ${schema.$ref}`);
    return validateSchema(value, target, document, location);
  }
  if (schema.oneOf) {
    let matches = 0;
    const errors = [];
    for (const branch of schema.oneOf) {
      try {
        validateSchema(value, branch, document, location);
        matches++;
      } catch (error) {
        errors.push(error.message);
      }
    }
    if (matches !== 1) fail(location, `必须匹配唯一结构；${errors.join("；")}`);
    return;
  }
  if (own(schema, "const") && value !== schema.const)
    fail(location, `必须为 ${JSON.stringify(schema.const)}`);
  if (schema.enum && !schema.enum.includes(value))
    fail(location, `未知枚举值 ${JSON.stringify(value)}`);
  if (schema.type === "object") {
    if (!value || typeof value !== "object" || Array.isArray(value))
      fail(location, "必须为对象");
    for (const key of schema.required || [])
      if (!own(value, key)) fail(`${location}.${key}`, "缺少必填值");
    for (const [key, item] of Object.entries(value)) {
      const definitions = [];
      if (own(schema.properties || {}, key))
        definitions.push(schema.properties[key]);
      for (const [pattern, definition] of Object.entries(
        schema.patternProperties || {},
      )) {
        if (new RegExp(pattern).test(key)) definitions.push(definition);
      }
      if (!definitions.length && schema.additionalProperties === false)
        fail(`${location}.${key}`, "未知属性");
      for (const definition of definitions)
        validateSchema(item, definition, document, `${location}.${key}`);
    }
  } else if (schema.type === "number" || schema.type === "integer") {
    if (
      typeof value !== "number" ||
      !Number.isFinite(value) ||
      (schema.type === "integer" && !Number.isInteger(value))
    )
      fail(location, "必须为有限数值");
    if (own(schema, "minimum") && value < schema.minimum)
      fail(location, `不能小于 ${schema.minimum}`);
    if (own(schema, "exclusiveMinimum") && value <= schema.exclusiveMinimum)
      fail(location, `必须大于 ${schema.exclusiveMinimum}`);
    if (own(schema, "maximum") && value > schema.maximum)
      fail(location, `不能大于 ${schema.maximum}`);
  } else if (schema.type === "string") {
    if (typeof value !== "string") fail(location, "必须为字符串");
    if (schema.minLength && value.length < schema.minLength)
      fail(location, "字符串过短");
    if (schema.pattern && !new RegExp(schema.pattern).test(value))
      fail(location, "格式不符合 schema");
  }
}

function freeze(value) {
  if (value && typeof value === "object") {
    Object.values(value).forEach(freeze);
    Object.freeze(value);
  }
  return value;
}

const javaReservedBindings = new Set([
  "abstract", "assert", "boolean", "break", "byte", "case", "catch", "char", "class",
  "const", "continue", "default", "do", "double", "else", "enum", "extends", "final",
  "finally", "float", "for", "goto", "if", "implements", "import", "instanceof", "int",
  "interface", "long", "native", "new", "package", "private", "protected", "public",
  "return", "short", "static", "strictfp", "super", "switch", "synchronized", "this",
  "throw", "throws", "transient", "try", "void", "volatile", "while", "true", "false",
  "null", "dark", // 生成构造函数的参数名。
]);
const hexColor = /^#(?:[a-f\d]{3}|[a-f\d]{4}|[a-f\d]{6}|[a-f\d]{8})(?![\s\S])/i;
const colorReference = /^var\((--[a-z][a-z0-9-]*)\)(?![\s\S])/;
// Deliberately only the existing sRGB focus-mix grammar, never arbitrary CSS.
const colorMix = /^color-mix\(in srgb, var\((--[a-z][a-z0-9-]*)\) (\d+(?:\.\d+)?)%, var\((--[a-z][a-z0-9-]*)\)\)(?![\s\S])/;
function expressionReferences(value, location) {
  if (hexColor.test(value)) return [];
  const reference = value.match(colorReference);
  if (reference) return [reference[1]];
  const mix = value.match(colorMix);
  if (mix && Number(mix[2]) <= 100) return [mix[1], mix[3]];
  fail(location, "非法颜色表达式；仅允许十六进制、var 引用和现有 sRGB color-mix");
}
// 仅在 readPaletteModel/validateDesignTokens 已校验引用图后解析别名。
export function paletteHex(variables, name) {
  const value = variables[name];
  if (hexColor.test(value)) return value;
  const reference = value.match(colorReference);
  if (reference) return paletteHex(variables, reference[1]);
  fail(`palette.${name}`, "Android 兼容字段必须解析为十六进制颜色");
}
function validatePalette(palette, schema) {
  for (const field of Object.keys(palette.bindings))
    if (javaReservedBindings.has(field))
      fail(`palette.bindings.${field}`, "Android 字段不能使用 Java 关键字或生成器保留名称");
  const ordered = (value, required) => Object.fromEntries([
    ...required.filter((name) => own(value, name)),
    ...Object.keys(value).filter((name) => !required.includes(name)).sort(),
  ].map((name) => [name, value[name]]));
  const light = ordered(palette.light, schema.$defs.paletteLight.required);
  for (const name of Object.keys(palette.dark))
    if (!own(light, name)) fail(`palette.dark.${name}`, "暗色覆盖必须引用已有亮色变量");
  const dark = { ...light, ...palette.dark };
  for (const [mode, variables] of Object.entries({ light, dark })) {
    const resolved = new Set(), visiting = new Set();
    function visit(name) {
      const location = `palette.${mode}.${name}`;
      if (!own(variables, name)) fail(location, "未知颜色变量引用");
      if (resolved.has(name)) return;
      if (visiting.has(name)) fail(location, "循环颜色变量引用");
      visiting.add(name);
      for (const reference of expressionReferences(variables[name], location)) visit(reference);
      visiting.delete(name);
      resolved.add(name);
    }
    for (const name of Object.keys(variables)) visit(name);
    for (const [field, name] of Object.entries(palette.bindings)) {
      if (!own(variables, name)) fail(`palette.bindings.${field}`, "未知颜色变量引用");
      paletteHex(variables, name);
    }
  }
  for (const [mode, declarations] of Object.entries(palette.rootRules || {})) {
    for (const [property, value] of Object.entries(declarations)) {
      if (property === "color-scheme") continue;
      for (const name of expressionReferences(value, `palette.rootRules.${mode}.${property}`))
        if (!own(light, name)) fail(`palette.rootRules.${mode}.${property}`, "未知颜色变量引用");
    }
  }
  return freeze({
    version: palette.version,
    bindings: ordered(palette.bindings, schema.$defs.paletteBindings.required),
    light, dark,
    rules: canonical(palette.rules),
    rootRules: canonical(palette.rootRules || {}),
  });
}

// All build-time consumers share validation and the merged dark inheritance model.
export function readPaletteModel({ root = repository } = {}) {
  return validateDesignTokens(readJSON(path.join(root, sourcePath)), { root }).palette;
}

function normalizedHex(value) {
  if (!hexColor.test(value)) return value;
  let hex = value.slice(1).toLowerCase();
  if (hex.length <= 4) hex = [...hex].map((digit) => digit + digit).join("");
  return hex.length === 6 ? hex + "ff" : hex;
}
function readThemes(root, palette, schema) {
  validateSchemaDefinition(schema);
  const themes = { spool: { light: {}, dark: {} } };
  const ids = new Set(["spool"]);
  for (const file of themePaths) {
    const theme = readJSON(path.join(root, file));
    validateSchema(theme, schema.$defs.theme, schema, file);
    if (ids.has(theme.id)) fail(`${file}.id`, "重复主题 id");
    ids.add(theme.id);
    if (theme.id !== path.basename(file, ".json"))
      fail(`${file}.id`, "主题 id 必须与文件名一致");
    for (const mode of ["light", "dark"]) {
      if (Object.keys(theme[mode]).length >= Object.keys(palette[mode]).length)
        fail(`${file}.${mode}`, "主题只能保存差异，不能全板复制");
      for (const [name, value] of Object.entries(theme[mode])) {
        if (!own(palette[mode], name)) fail(`${file}.${mode}.${name}`, "未知颜色变量");
        if (normalizedHex(value) === normalizedHex(palette[mode][name]))
          fail(`${file}.${mode}.${name}`, "与经典基线相同的值不应保存为主题差异");
      }
    }
    themes[theme.id] = { light: canonical(theme.light), dark: canonical(theme.dark) };
  }
  return freeze(themes);
}

// 主题读取独立于经典色板读取，兼容只提供 palette 的构建期夹具。
export function readThemeModel({ root = repository } = {}) {
  return readThemes(root, readPaletteModel({ root }), readJSON(path.join(root, schemaPath)));
}

export function validateDesignTokens(
  tokens,
  { root = repository, schema = readJSON(path.join(root, schemaPath)) } = {},
) {
  validateSchemaDefinition(schema);
  validateSchema(tokens, schema, schema);
  const modes = schema.properties.defaultTextSize.enum;
  const tiers = schema.properties.fontSizes.required;
  for (const tier of tiers) {
    for (let index = 1; index < modes.length; index++) {
      if (
        tokens.fontSizes[tier][modes[index]] <
        tokens.fontSizes[tier][modes[index - 1]]
      )
        fail(`fontSizes.${tier}`, "从小字到大字不能反向变化");
    }
  }
  for (const mode of modes) {
    for (let index = 1; index < tiers.length; index++) {
      if (
        tokens.fontSizes[tiers[index]][mode] <
        tokens.fontSizes[tiers[index - 1]][mode]
      )
        fail(`fontSizes.${tiers[index]}.${mode}`, "同模式的字阶不能倒置");
    }
  }
  if (
    tokens.fonts.system.android !== "sans-serif" ||
    tokens.fonts.mono.android !== "monospace"
  )
    fail("fonts", "Android 必须保留系统 sans-serif 和 monospace 映射");
  if (
    !/\b(?:system-ui|sans-serif)\b/.test(tokens.fonts.system.web) ||
    !/\b(?:ui-monospace|monospace)\b/.test(tokens.fonts.mono.web)
  )
    fail("fonts", "Web 必须保留系统及等宽字体回退");
  // 按字体族分段，保留引号内的逗号；带引号的 "serif" 也不是 generic family。
  const serifFamilies = tokens.fonts.serif.web.match(
    /(?:[^,"']|"[^"]*"|'[^']*')+/g,
  );
  if (
    tokens.fonts.serif.android !== "serif" ||
    !serifFamilies?.some((family) => family.trim().toLowerCase() === "serif")
  )
    fail("fonts.serif", "阅读字体必须保留平台 serif 回退");
  if (tokens.widths.readingMaxWidth.unit !== "em")
    fail("widths.readingMaxWidth", "阅读宽度必须按正文字号使用 em");
  const width = tokens.widths.readingMaxWidth.value;
  const widths = tokens.presentation.readingWidth;
  if (widths.narrow > width || widths.wide < width)
    fail("presentation.readingWidth", "较窄、标准、较宽阅读宽度不能倒置");
  const palette = validatePalette(tokens.palette, schema);
  for (const [name, color] of Object.entries(tokens.colors)) {
    if (!own(palette.light, color.web))
      fail(`colors.${name}`, `未知 Web 色名 ${color.web}`);
    if (palette.bindings[color.android] !== color.web)
      fail(`colors.${name}`, "Web/Android 颜色引用不一致");
    if (color.web === "--subtle")
      fail(`colors.${name}`, "未校准的 --subtle 不能承载必要信息");
  }
  const roles = {};
  const visiting = new Set();
  function resolve(name) {
    if (own(roles, name)) return roles[name];
    if (!own(tokens.roles, name)) fail(`roles.${name}`, "未知角色引用");
    if (visiting.has(name)) fail(`roles.${name}`, "循环角色引用");
    visiting.add(name);
    const role = tokens.roles[name];
    const resolved = role.alias ? resolve(role.alias) : role;
    for (const [property, table] of Object.entries({
      size: tokens.fontSizes,
      weight: tokens.fontWeights,
      font: tokens.fonts,
      lineHeight: tokens.lineHeights,
      letterSpacing: tokens.letterSpacing,
      color: tokens.colors,
    })) {
      if (!own(table, resolved[property]))
        fail(`roles.${name}.${property}`, "未知基础值引用");
    }
    visiting.delete(name);
    roles[name] = { ...resolved };
    return roles[name];
  }
  const names = [
    ...schema.properties.roles.required,
    ...Object.keys(tokens.roles)
      .filter((name) => !schema.properties.roles.required.includes(name))
      .sort(),
  ];
  for (const name of names) resolve(name);
  const reading = tokens.lineHeights[roles["text.body"].lineHeight];
  const spacing = tokens.presentation.readingSpacing;
  if (spacing.compact > reading || spacing.relaxed < reading)
    fail("presentation.readingSpacing", "紧凑、标准、宽松行距不能倒置");
  return {
    modes,
    tiers,
    palette,
    roles: Object.fromEntries(names.map((name) => [name, roles[name]])),
  };
}

function canonical(value) {
  if (Array.isArray(value)) return value.map(canonical);
  if (value && typeof value === "object")
    return Object.fromEntries(
      Object.keys(value)
        .sort()
        .map((key) => [key, canonical(value[key])]),
    );
  return value;
}
const cssName = (name) =>
  name
    .replaceAll(".", "-")
    .replace(/[A-Z]/g, (letter) => `-${letter.toLowerCase()}`);
const rem = (value) => `${value / 16}rem`;
const generatedNotice =
  "由 tools/generate-design-tokens.mjs 生成，请修改 ui/design-tokens.json，不要手工编辑。";

function renderCSS(tokens, model) {
  const common = [];
  const add = (name, value) => common.push(`  --${name}: ${value};`);
  for (const tier of model.tiers)
    add(
      `typography-size-${tier}`,
      rem(tokens.fontSizes[tier][tokens.defaultTextSize]),
    );
  for (const [name, font] of Object.entries(tokens.fonts))
    add(`typography-font-${name}`, font.web);
  for (const [name, value] of Object.entries(tokens.fontWeights))
    add(`typography-weight-${name}`, value);
  for (const [name, value] of Object.entries(tokens.lineHeights))
    add(`typography-line-height-${name}`, value);
  for (const [name, value] of Object.entries(tokens.letterSpacing))
    add(`typography-letter-spacing-${name}`, `${value}em`);
  for (const [name, value] of Object.entries(tokens.spacing))
    add(`typography-spacing-${cssName(name)}`, `${value}em`);
  for (const [name, width] of Object.entries(tokens.widths))
    add(`typography-${cssName(name)}`, `${width.value}${width.unit}`);
  for (const [name, color] of Object.entries(tokens.colors))
    add(`typography-color-${cssName(name)}`, `var(${color.web})`);
  for (const [name, role] of Object.entries(model.roles)) {
    const prefix = cssName(name);
    add(`${prefix}-font-size`, `var(--typography-size-${role.size})`);
    add(`${prefix}-font-family`, `var(--typography-font-${role.font})`);
    add(`${prefix}-font-weight`, `var(--typography-weight-${role.weight})`);
    add(
      `${prefix}-line-height`,
      `var(--typography-line-height-${role.lineHeight})`,
    );
    add(
      `${prefix}-letter-spacing`,
      `var(--typography-letter-spacing-${role.letterSpacing})`,
    );
    add(`${prefix}-color`, `var(--typography-color-${cssName(role.color)})`);
  }
  for (const [heading, role] of Object.entries(tokens.markdownHeadings))
    for (const property of [
      "font-size",
      "font-family",
      "font-weight",
      "line-height",
      "letter-spacing",
      "color",
    ])
      add(
        `markdown-${heading}-${property}`,
        `var(--${cssName(role)}-${property})`,
      );
  add("text-input-editor-font-size", "var(--text-input-font-size)");
  for (const [name, values] of Object.entries(tokens.presentation))
    for (const [option, value] of Object.entries(values))
      add(`presentation-${cssName(name)}-${option}`, value);
  const modes = model.modes
    .map(
      (mode) =>
        `:where([data-text-size="${mode}"]) {\n${model.tiers.map((tier) => `  --typography-size-${tier}: ${rem(tokens.fontSizes[tier][mode])};`).join("\n")}\n}`,
    )
    .join("\n\n");
  return `/* ${generatedNotice} */\n/* 只定义变量，不改变根字号、zoom、字体或任何生产组件样式。 */\n:where([data-text-size]) {\n${common.join("\n")}\n}\n\n${modes}\n\n@media (max-width: ${tokens.editor.narrowMaxWidth}px) {\n  :where([data-text-size]) {\n    --text-input-editor-font-size: max(var(--text-input-font-size), ${rem(tokens.editor.minFontSize)});\n  }\n}\n`;
}

function renderTypeScript(tokens, model) {
  const data = canonical({ ...tokens, roles: model.roles });
  delete data.$schema;
  delete data.palette;
  return `// ${generatedNotice}
export const textSizes = ${JSON.stringify(model.modes)} as const;
export const fontSizeTiers = ${JSON.stringify(model.tiers)} as const;
export const typographyRoles = ${JSON.stringify(Object.keys(model.roles))} as const;
export type TextSize = (typeof textSizes)[number];
export type FontSizeTier = (typeof fontSizeTiers)[number];
export type TypographyRole = (typeof typographyRoles)[number];
function freeze<T>(value: T): T {
  if (value && typeof value === "object") {
    Object.values(value).forEach(freeze);
    Object.freeze(value);
  }
  return value;
}
export const typographyTokens = freeze(${JSON.stringify(data, null, 2)} as const);
export type TextColorRole = keyof typeof typographyTokens.colors;
export const defaultTextSize: TextSize = typographyTokens.defaultTextSize;
export function isTextSize(value: unknown): value is TextSize {
  return typeof value === "string" && (textSizes as readonly string[]).includes(value);
}
// 读取旧数据或未知模式只回退该字段；主动写入的校验由 P2 偏好入口负责。
export function parseTextSize(value: unknown): TextSize {
  return isTextSize(value) ? value : defaultTextSize;
}
export function resolveTypography(role: TypographyRole, mode: TextSize = defaultTextSize, options: { narrowEditor?: boolean; color?: TextColorRole } = {}) {
  if (!isTextSize(mode)) throw new Error("非法文字大小模式");
  if (!Object.hasOwn(typographyTokens.roles, role)) throw new Error("未知排版角色");
  const definition = typographyTokens.roles[role];
  const colorRole = options.color ?? definition.color;
  if (!Object.hasOwn(typographyTokens.colors, colorRole)) throw new Error("未知文字颜色角色");
  const baseSize = typographyTokens.fontSizes[definition.size][mode];
  const fontSize = options.narrowEditor && role === "text.input" ? Math.max(baseSize, typographyTokens.editor.minFontSize) : baseSize;
  return Object.freeze({
    role, sizeTier: definition.size, mode, fontSize, fontSizeRem: String(fontSize / 16) + "rem",
    fontFamily: typographyTokens.fonts[definition.font].web,
    fontWeight: typographyTokens.fontWeights[definition.weight],
    lineHeight: typographyTokens.lineHeights[definition.lineHeight],
    letterSpacingEm: typographyTokens.letterSpacing[definition.letterSpacing],
    colorRole, color: "var(" + typographyTokens.colors[colorRole].web + ")",
  });
}
`;
}

function renderJava(tokens, model) {
  const quote = (value) => JSON.stringify(value);
  const float = (value) => `${Number.isInteger(value) ? `${value}.0` : value}f`;
  const indexSwitch = (name, values) =>
    `    private static int ${name}Index(String value) {\n        if (value == null) throw new IllegalArgumentException("未知${name}");\n        switch (value) {\n${values.map((value, index) => `            case ${quote(value)}: return ${index};`).join("\n")}\n            default: throw new IllegalArgumentException("未知${name}: " + value);\n        }\n    }`;
  const roleNames = Object.keys(model.roles);
  const rows = Object.values(model.roles)
    .map(
      (role) =>
        `        new Role(${quote(role.size)}, ${tokens.fontWeights[role.weight]}, ${quote(tokens.fonts[role.font].android)}, ${float(tokens.lineHeights[role.lineHeight])}, ${float(tokens.letterSpacing[role.letterSpacing])}, ${quote(role.color)})`,
    )
    .join(",\n");
  return `package com.cloudgeek.spool.android;

/** ${generatedNotice} 仅解析浮点 sp 与相对度量，不执行 View 绑定或系统缩放。 */
final class NativeTypography {
    static final String DEFAULT_TEXT_SIZE = ${quote(tokens.defaultTextSize)};
    static final int NARROW_EDITOR_MAX_WIDTH = ${tokens.editor.narrowMaxWidth};
    static final float EDITOR_MIN_FONT_SIZE_SP = ${float(tokens.editor.minFontSize)};
    private static final String[] MODES = { ${model.modes.map(quote).join(", ")} };
    private static final String[] TIERS = { ${model.tiers.map(quote).join(", ")} };
    private static final String[] ROLE_NAMES = { ${roleNames.map(quote).join(", ")} };
    private static final float[][] FONT_SIZES = {
${model.tiers.map((tier) => `        { ${model.modes.map((mode) => float(tokens.fontSizes[tier][mode])).join(", ")} }`).join(",\n")}
    };
    private static final Role[] ROLES = {
${rows}
    };
    static String[] modes() { return MODES.clone(); }
    static String[] tiers() { return TIERS.clone(); }
    static String[] roles() { return ROLE_NAMES.clone(); }
    static String parseTextSize(String value) {
        for (String mode : MODES) if (mode.equals(value)) return mode;
        return DEFAULT_TEXT_SIZE;
    }
    static String fontFamily(String name) {
        if (name == null) throw new IllegalArgumentException("未知字体族");
        switch (name) {
${Object.entries(tokens.fonts)
  .map(
    ([name, font]) =>
      `            case ${quote(name)}: return ${quote(font.android)};`,
  )
  .join("\n")}
            default: throw new IllegalArgumentException("未知字体族: " + name);
        }
    }
    static String headingRole(int level) {
        switch (level) {
${Object.entries(tokens.markdownHeadings)
  .map(
    ([heading, role]) =>
      `            case ${heading.slice(1)}: return ${quote(role)};`,
  )
  .join("\n")}
            default: throw new IllegalArgumentException("未知标题级别: " + level);
        }
    }
    static float fontSize(String tier, String mode) { return FONT_SIZES[tierIndex(tier)][modeIndex(mode)]; }
    static TextStyle resolve(String role, String mode) { return resolve(role, mode, false, null); }
    static TextStyle resolve(String role, String mode, boolean narrowEditor, String color) {
        Role definition = ROLES[roleIndex(role)];
        float size = fontSize(definition.sizeTier, mode);
        if (narrowEditor && role.equals("text.input")) size = Math.max(size, EDITOR_MIN_FONT_SIZE_SP);
        String colorRole = color == null ? definition.colorRole : color;
        String colorName = colorName(colorRole);
        return new TextStyle(size, definition, colorRole, colorName);
    }
    static String colorName(String role) {
        if (role == null) throw new IllegalArgumentException("未知文字颜色角色");
        switch (role) {
${Object.entries(tokens.colors)
  .map(
    ([name, color]) =>
      `            case ${quote(name)}: return ${quote(color.android)};`,
  )
  .join("\n")}
            default: throw new IllegalArgumentException("未知文字颜色角色: " + role);
        }
    }
    static int color(WebPalette palette, String role) {
        switch (colorName(role)) {
${Object.values(tokens.colors)
  .map((color) => color.android)
  .filter((name, index, values) => values.indexOf(name) === index)
  .map((name) => `            case ${quote(name)}: return palette.${name};`)
  .join("\n")}
            default: throw new IllegalArgumentException("未知 WebPalette 字段");
        }
    }
    static float spacing(String name) {
        switch (name) {
${Object.entries(tokens.spacing)
  .map(
    ([name, value]) =>
      `            case ${quote(name)}: return ${float(value)};`,
  )
  .join("\n")}
            default: throw new IllegalArgumentException("未知排版间距");
        }
    }
${Object.entries(tokens.presentation)
  .map(
    ([name, values]) => `    static float ${name}(String option) {
        if (option == null) throw new IllegalArgumentException("未知呈现选项");
        switch (option) {
${Object.entries(values)
  .map(
    ([option, value]) =>
      `            case ${quote(option)}: return ${float(value)};`,
  )
  .join("\n")}
            default: throw new IllegalArgumentException("未知呈现选项: " + option);
        }
    }`,
  )
  .join("\n")}
    static float width(String name) {
        switch (name) {
${Object.entries(tokens.widths)
  .map(
    ([name, width]) =>
      `            case ${quote(name)}: return ${float(width.value)};`,
  )
  .join("\n")}
            default: throw new IllegalArgumentException("未知阅读宽度");
        }
    }
    static String widthUnit(String name) {
        switch (name) {
${Object.entries(tokens.widths)
  .map(
    ([name, width]) =>
      `            case ${quote(name)}: return ${quote(width.unit)};`,
  )
  .join("\n")}
            default: throw new IllegalArgumentException("未知阅读宽度");
        }
    }
${indexSwitch("mode", model.modes)}
${indexSwitch("tier", model.tiers)}
${indexSwitch("role", roleNames)}
    private static final class Role {
        final String sizeTier, fontFamily, colorRole;
        final int fontWeight;
        final float lineHeight, letterSpacingEm;
        Role(String tier, int weight, String family, float height, float spacing, String color) {
            sizeTier = tier; fontWeight = weight; fontFamily = family; lineHeight = height; letterSpacingEm = spacing; colorRole = color;
        }
    }
    static final class TextStyle {
        final float fontSizeSp, lineHeight, letterSpacingEm;
        final int fontWeight;
        final String sizeTier, fontFamily, colorRole, colorName;
        TextStyle(float size, Role role, String color, String name) {
            fontSizeSp = size; sizeTier = role.sizeTier; fontWeight = role.fontWeight; fontFamily = role.fontFamily;
            lineHeight = role.lineHeight; letterSpacingEm = role.letterSpacingEm; colorRole = color; colorName = name;
        }
    }
}
`;
}

function renderPaletteCSS(tokens, palette) {
  const declarations = (values, indent = "  ") => Object.entries(values)
    .map(([name, value]) => `${indent}${name}: ${value};`).join("\n");
  const light = { ...palette.rootRules.light, ...palette.light };
  const dark = { ...palette.rootRules.dark, ...Object.fromEntries(
    Object.keys(palette.light).filter((name) => own(tokens.palette.dark, name))
      .map((name) => [name, tokens.palette.dark[name]]),
  ) };
  const systemDark = palette.rootRules.systemDark;
  return `/* ${generatedNotice} */
/* Keep the classic :root specificity and the original system-theme fallback. */
:root {
${declarations(light)}
}
:root[data-theme="dark"] {
${declarations(dark)}
}
${systemDark ? `@media (prefers-color-scheme: dark) {
  :root:not([data-theme]) {
${declarations(systemDark, "    ")}
  }
}
` : ""}`;
}

function renderPaletteTypeScript(palette) {
  return `// ${generatedNotice}
function freeze<T>(value: T): T {
  if (value && typeof value === "object") {
    Object.values(value).forEach(freeze);
    Object.freeze(value);
  }
  return value;
}
// Values remain CSS expressions: inherited aliases/mixes resolve in their active theme.
export const classicPalette = freeze(${JSON.stringify({ light: palette.light, dark: palette.dark }, null, 2)} as const);
export const paletteBindings = freeze(${JSON.stringify(palette.bindings, null, 2)} as const);
export const paletteRules = freeze(${JSON.stringify(palette.rules, null, 2)} as const);
// System dark intentionally changes only these root properties, not all dark tokens.
export const classicPaletteRules = freeze(${JSON.stringify(palette.rootRules, null, 2)} as const);
export type PaletteVariable = keyof typeof classicPalette.light;
export type PaletteMode = keyof typeof classicPalette;
export type PaletteBinding = keyof typeof paletteBindings;
export type ClassicPalette = Readonly<Record<PaletteMode, Readonly<Record<PaletteVariable, string>>>>;
`;
}

function renderThemeTypeScript(themes) {
  return `// 由 tools/generate-design-tokens.mjs 生成，请修改 ui/themes/*.json，不要手工编辑。
function freeze<T>(value: T): T {
  if (value && typeof value === "object") {
    Object.values(value).forEach(freeze);
    Object.freeze(value);
  }
  return value;
}
// 经典主题没有覆盖；其余主题仅保存相对经典 CSS 变量的差异。
export const builtInThemes = freeze(${JSON.stringify(themes, null, 2)} as const);
export type BuiltInTheme = keyof typeof builtInThemes;
`;
}

function renderThemeJava(palette, themes) {
  const quote = (value) => JSON.stringify(value);
  const map = (values) => `map(\n${Object.entries(values).map(([name, value]) => `        ${quote(name)}, ${quote(value)}`).join(",\n")}\n    )`;
  const styles = Object.keys(themes).filter((style) => style !== "spool");
  return `package com.cloudgeek.spool.android;

import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.Map;

/** 由 tools/generate-design-tokens.mjs 生成；经典基线来自 ui/design-tokens.json，主题差异来自 ui/themes。 */
final class NativeThemeData {
    private static final Map<String, String> CLASSIC_LIGHT = ${map(palette.light)};
    private static final Map<String, String> CLASSIC_DARK = ${map(palette.dark)};
    private static final Map<String, String> BINDINGS = ${map(palette.bindings)};
${styles.map((style) => ["light", "dark"].map((mode) => `    private static final Map<String, String> ${style.toUpperCase()}_${mode.toUpperCase()} = ${map(themes[style][mode])};`).join("\n")).join("\n")}
    static Map<String, String> classic(boolean dark) {
        return dark ? CLASSIC_DARK : CLASSIC_LIGHT;
    }
    static Map<String, String> overrides(String style, boolean dark) {
        if (style == null) throw new IllegalArgumentException("未知主题");
        switch (style) {
            case "spool": return Collections.emptyMap();
${styles.map((style) => `            case ${quote(style)}: return dark ? ${style.toUpperCase()}_DARK : ${style.toUpperCase()}_LIGHT;`).join("\n")}
            default: throw new IllegalArgumentException("未知主题: " + style);
        }
    }
    static Map<String, String> bindings() { return BINDINGS; }
    private static Map<String, String> map(String... entries) {
        Map<String, String> values = new LinkedHashMap<>();
        for (int index = 0; index < entries.length; index += 2)
            values.put(entries[index], entries[index + 1]);
        return Collections.unmodifiableMap(values);
    }
    private NativeThemeData() {}
}
`;
}

function argb(value) {
  let hex = value.slice(1);
  if (hex.length === 3 || hex.length === 4) hex = [...hex].map((digit) => digit + digit).join("");
  return `0x${hex.length === 8 ? hex.slice(6) + hex.slice(0, 6) : "ff" + hex}`;
}
function renderWebPalette(palette) {
  return `package com.cloudgeek.spool.android;

/** ${generatedNotice} */
class WebPalette {
${Object.keys(palette.bindings).map((name) => `    final int ${name};`).join("\n")}
    WebPalette(boolean dark) {
${Object.entries(palette.bindings).map(([field, name]) => `        ${field} = dark ? ${argb(paletteHex(palette.dark, name))} : ${argb(paletteHex(palette.light, name))};`).join("\n")}
    }
    WebPalette(boolean dark, java.util.Map<String, String> colors) {
        WebPalette classic = new WebPalette(dark);
${Object.entries(palette.bindings).map(([field, name]) => `        ${field} = color(colors, ${JSON.stringify(name)}, classic.${field});`).join("\n")}
    }
    // 输入是已解析的 CSS 十六进制色；缺项保留对应明暗模式的经典精确值。
    private static int color(java.util.Map<String, String> colors, String name, int fallback) {
        String value = colors == null ? null : colors.get(name);
        if (value == null) return fallback;
        if (!value.matches("#(?:[a-fA-F0-9]{3}|[a-fA-F0-9]{4}|[a-fA-F0-9]{6}|[a-fA-F0-9]{8})"))
            throw new IllegalArgumentException("非法已解析颜色: " + name);
        String hex = value.substring(1);
        if (hex.length() <= 4) {
            StringBuilder expanded = new StringBuilder();
            for (int index = 0; index < hex.length(); index++)
                expanded.append(hex.charAt(index)).append(hex.charAt(index));
            hex = expanded.toString();
        }
        long bits = Long.parseLong(hex, 16);
        // CSS 的透明通道在末尾，Android 的透明通道在开头。
        return hex.length() == 8 ? (int) ((bits >>> 8) | ((bits & 0xffL) << 24))
                : (int) (0xff000000L | bits);
    }
}
`;
}
function renderPaletteRules(palette) {
  const integers = new Set(["algorithmVersion", "gamutSearchIterations"]);
  return `package com.cloudgeek.spool.android;

/** ${generatedNotice} No Android runtime dependencies. */
final class NativePaletteRules {
${Object.entries(palette.rules).map(([name, value]) => `    static final ${integers.has(name) ? "int" : "double"} ${name} = ${integers.has(name) || !Number.isInteger(value) ? value : `${value}.0`};`).join("\n")}
    private NativePaletteRules() {}
}
`;
}

export function renderDesignTokens(tokens, options = {}) {
  const model = validateDesignTokens(tokens, options);
  const root = options.root ?? repository;
  const themes = readThemes(root, model.palette, options.schema ?? readJSON(path.join(root, schemaPath)));
  // 标准阅读值复用已有角色/宽度定义，人工源不保存第二份数字。
  const normalized = canonical({
    ...tokens,
    presentation: {
      ...tokens.presentation,
      readingSpacing: {
        ...tokens.presentation.readingSpacing,
        normal: tokens.lineHeights[model.roles["text.body"].lineHeight],
      },
      readingWidth: {
        ...tokens.presentation.readingWidth,
        normal: tokens.widths.readingMaxWidth.value,
      },
    },
  });
  return new Map([
    ["web/src/generated/typography.css", renderCSS(normalized, model)],
    ["web/src/generated/typography.ts", renderTypeScript(normalized, model)],
    [
      "android/app/src/main/java/com/cloudgeek/spool/android/NativeTypography.java",
      renderJava(normalized, model),
    ],
    ["web/src/generated/palette.css", renderPaletteCSS(tokens, model.palette)],
    ["web/src/generated/palette.ts", renderPaletteTypeScript(model.palette)],
    [
      "android/app/src/main/java/com/cloudgeek/spool/android/WebPalette.java",
      renderWebPalette(model.palette),
    ],
    [
      "android/app/src/main/java/com/cloudgeek/spool/android/NativePaletteRules.java",
      renderPaletteRules(model.palette),
    ],
    ["web/src/generated/themes.ts", renderThemeTypeScript(themes)],
    [
      "android/app/src/main/java/com/cloudgeek/spool/android/NativeThemeData.java",
      renderThemeJava(model.palette, themes),
    ],
  ]);
}

export function generateDesignTokens({
  root = repository,
  check = false,
} = {}) {
  const outputs = renderDesignTokens(readJSON(path.join(root, sourcePath)), {
    root,
  });
  const drift = [...outputs].filter(
    ([file, content]) =>
      !fs.existsSync(path.join(root, file)) ||
      fs.readFileSync(path.join(root, file), "utf8") !== content,
  );
  if (check && drift.length)
    throw new Error(
      `设计 token 生成产物漂移：${drift.map(([file]) => file).join("、")}。运行 bun tools/generate-design-tokens.mjs`,
    );
  if (!check)
    for (const [file, content] of drift) {
      fs.mkdirSync(path.dirname(path.join(root, file)), { recursive: true });
      fs.writeFileSync(path.join(root, file), content);
    }
  return [...outputs.keys()];
}

if (import.meta.main) {
  if (process.argv.slice(2).some((argument) => argument !== "--check"))
    throw new Error("用法：bun tools/generate-design-tokens.mjs [--check]");
  const files = generateDesignTokens({
    check: process.argv.includes("--check"),
  });
  console.log(
    `设计 token 生成${process.argv.includes("--check") ? "检查通过" : "完成"}：${files.length} 个产物`,
  );
}
