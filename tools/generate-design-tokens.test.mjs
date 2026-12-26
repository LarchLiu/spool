import assert from "node:assert/strict";
import test from "node:test";
import fs from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";
import {
  generateDesignTokens,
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

async function runtime(tokens) {
  const code = renderDesignTokens(tokens, options).get(
    "web/src/generated/typography.ts",
  );
  const javascript = new Bun.Transpiler({ loader: "ts" }).transformSync(code);
  return import(
    `data:text/javascript;base64,${Buffer.from(javascript).toString("base64")}`
  );
}

test("设计定义和提交的生成物没有漂移", () => {
  assert.equal(generateDesignTokens({ root, check: true }).length, 3);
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
    "web/src/style.css",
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
  assert.equal(generateDesignTokens({ root: scratch, check: true }).length, 3);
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
