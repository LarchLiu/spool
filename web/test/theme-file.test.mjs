import assert from "node:assert/strict";
import { Buffer } from "node:buffer";
import { readFileSync } from "node:fs";
import test from "node:test";
// Bun 直接读取当前源码，避免新增解析器落到陈旧的编译夹具。
import { parseThemeFile } from "../src/theme-file.ts";

const fixtures = JSON.parse(
  readFileSync(
    new URL("../../ui/theme-file-fixtures.json", import.meta.url),
    "utf8",
  ),
);
const minimal = { version: 1, name: "主题", base: "spool" };
const roles = [
  "accent",
  "background",
  "sidebar",
  "elevated",
  "input",
  "text",
  "muted",
  "border",
];

for (const fixture of fixtures.valid) {
  test(`共享有效向量：${fixture.id}`, () => {
    const result = parseThemeFile(fixture.text);
    assert.deepEqual(result, fixture.expected);
    assert.ok(Object.isFrozen(result));
    for (const variant of ["light", "dark"])
      if (result[variant] !== undefined)
        assert.ok(Object.isFrozen(result[variant]));
  });
}
for (const fixture of fixtures.invalid) {
  test(`共享拒绝向量：${fixture.id}`, () => {
    assert.throws(() => parseThemeFile(fixture.text));
  });
}

test("返回值深度冻结，遗漏变体与显式空变体不同且不互相共享", () => {
  const absent = parseThemeFile(JSON.stringify(minimal));
  assert.deepEqual(Object.keys(absent).sort(), ["base", "name", "version"]);
  const first = parseThemeFile(
    JSON.stringify({ ...minimal, light: { accent: "#abcdef" }, dark: {} }),
  );
  const second = parseThemeFile(JSON.stringify({ ...minimal, dark: {} }));
  assert.notEqual(first.dark, second.dark);
  assert.throws(() => {
    first.name = "变更";
  }, TypeError);
  assert.throws(() => {
    first.light.accent = "#000000";
  }, TypeError);
  assert.throws(() => {
    first.dark.border = "#000000";
  }, TypeError);
  assert.deepEqual(first.light, { accent: "#ABCDEF" });
  assert.deepEqual(first.dark, {});
  assert.equal(Object.getPrototypeOf(first), Object.prototype);
  assert.equal(Object.getPrototypeOf(first.light), Object.prototype);
});

test("UTF-8 字节上限包含原始空白，且不以 UTF-16 长度替代", () => {
  for (const name of ["A", "🌲".repeat(64), "　".repeat(21_800) + "🌲"]) {
    const body = JSON.stringify({ ...minimal, name });
    const padded = body + " ".repeat(65_536 - Buffer.byteLength(body, "utf8"));
    assert.equal(Buffer.byteLength(padded, "utf8"), 65_536);
    assert.equal(parseThemeFile(padded).name, name.trim());
    assert.throws(() => parseThemeFile(padded + " "));
    if (name !== "A") assert.ok((padded + " ").length < 65_536);
  }
  assert.throws(() => parseThemeFile(" ".repeat(65_537)));
});

test("名称限制按码点而非 UTF-16 或字素簇计数", () => {
  for (const unit of ["A", "中", "🌲", "e\u0301"]) {
    const maximum = unit === "e\u0301" ? 32 : 64;
    const name = unit.repeat(maximum);
    assert.equal(
      parseThemeFile(JSON.stringify({ ...minimal, name })).name,
      name,
    );
    assert.throws(() =>
      parseThemeFile(JSON.stringify({ ...minimal, name: name + "A" })),
    );
  }
});

test("所有 Cc 控制字符在名称内部或原名称两端都被拒绝", () => {
  for (let point = 0; point <= 0x9f; point++) {
    if (point > 0x1f && point < 0x7f) continue;
    const control = String.fromCodePoint(point);
    for (const name of [
      control + "主题",
      "主" + control + "题",
      "主题" + control,
    ]) {
      assert.throws(() => parseThemeFile(JSON.stringify({ ...minimal, name })));
    }
  }
});

test("两端统一完整的非控制字符 trim 空白集合，不额外移除格式字符", () => {
  const spaces = [
    0x20,
    0xa0,
    0x1680,
    ...Array.from({ length: 11 }, (_, i) => 0x2000 + i),
    0x2028,
    0x2029,
    0x202f,
    0x205f,
    0x3000,
    0xfeff,
  ];
  for (const point of spaces) {
    const space = String.fromCodePoint(point);
    assert.equal(
      parseThemeFile(
        JSON.stringify({ ...minimal, name: space.repeat(80) + "主题" + space }),
      ).name,
      "主题",
    );
    assert.throws(() =>
      parseThemeFile(JSON.stringify({ ...minimal, name: space.repeat(80) })),
    );
  }
  for (const point of [0x180e, 0x200b, 0x2060]) {
    const name = String.fromCodePoint(point) + "主题";
    assert.equal(
      parseThemeFile(JSON.stringify({ ...minimal, name })).name,
      name,
    );
  }
});

test("原始及转义的未配对代理项在名称、基础、颜色及任意键位置都被拒绝", () => {
  for (const value of [
    "\ud800",
    "\udfff",
    "\ud800X",
    "X\udfff",
    "\udfff\ud800",
    "🌲\ud800",
  ]) {
    const documents = [
      { ...minimal, name: value },
      { ...minimal, base: value },
      { ...minimal, [value]: {} },
      { ...minimal, light: { [value]: "#123456" } },
      { ...minimal, dark: { accent: value } },
    ];
    for (const document of documents)
      assert.throws(() => parseThemeFile(JSON.stringify(document)));
    for (const text of [
      `{"version":1,"name":"${value}","base":"spool"}`,
      `{"version":1,"name":"主题","base":"${value}"}`,
      `{"version":1,"name":"主题","base":"spool","${value}":{}}`,
      `{"version":1,"name":"主题","base":"spool","light":{"${value}":"#123456"}}`,
      `{"version":1,"name":"主题","base":"spool","dark":{"accent":"${value}"}}`,
    ])
      assert.throws(() => parseThemeFile(text));
  }
});

test("亮暗两端的全部角色均严格拒绝非不透明六位十六进制颜色", () => {
  for (const variant of ["light", "dark"])
    for (const role of roles) {
      assert.deepEqual(
        parseThemeFile(
          JSON.stringify({ ...minimal, [variant]: { [role]: "#aBc123" } }),
        )[variant],
        { [role]: "#ABC123" },
      );
      for (const color of [
        "#123",
        "#1234",
        "#123456ff",
        "#123456\n",
        "#123456\r",
        "#123456\u2028",
        " #123456",
        "#123456 ",
        "red",
        "url(a)",
        "var(--a)",
        "rgb(1,2,3)",
        "#12345g",
        null,
        123,
        [],
        {},
      ]) {
        assert.throws(() =>
          parseThemeFile(
            JSON.stringify({ ...minimal, [variant]: { [role]: color } }),
          ),
        );
      }
    }
});

test("所有允许键的重复项均在 Unicode 转义解码后比较", () => {
  for (const key of ["version", "name", "base", "light", "dark"]) {
    const value =
      key === "version"
        ? "1"
        : key === "name"
          ? '"主题"'
          : key === "base"
            ? '"spool"'
            : "{}";
    const escaped = [...key]
      .map((unit) => "\\u" + unit.charCodeAt(0).toString(16).padStart(4, "0"))
      .join("");
    const original = {
      ...minimal,
      ...(key === "light" || key === "dark" ? { [key]: {} } : {}),
    };
    const text =
      JSON.stringify(original).slice(0, -1) + `,"${escaped}":${value}}`;
    assert.throws(() => parseThemeFile(text));
  }
  for (const variant of ["light", "dark"])
    for (const role of roles) {
      const escaped =
        "\\u" +
        role.charCodeAt(0).toString(16).padStart(4, "0") +
        role.slice(1);
      const text =
        JSON.stringify(minimal).slice(0, -1) +
        `,"${variant}":{"${role}":"#123456","${escaped}":"#654321"}}`;
      assert.throws(() => parseThemeFile(text));
    }
});

test("64 KiB 内的深层对象或数组被稳定拒绝，不触发递归爆栈", () => {
  for (const value of [
    "{".repeat(30_000),
    "[".repeat(30_000) + "0" + "]".repeat(30_000),
    '{"x":'.repeat(8_000) + "1" + "}".repeat(8_000),
  ]) {
    for (const text of [
      value,
      JSON.stringify(minimal).slice(0, -1) + `,"light":{"accent":${value}}}`,
    ]) {
      assert.ok(Buffer.byteLength(text, "utf8") <= 65_536);
      assert.throws(
        () => parseThemeFile(text),
        (error) => error instanceof Error && !(error instanceof RangeError),
      );
    }
  }
});

test("长版本数字不靠浮点舍入，长零指数仍保持等值语义", () => {
  const document = (version) =>
    `{"version":${version},"name":"主题","base":"spool"}`;
  assert.equal(parseThemeFile(document("1." + "0".repeat(60_000))).version, 1);
  assert.equal(parseThemeFile(document("1e+" + "0".repeat(60_000))).version, 1);
  assert.throws(() =>
    parseThemeFile(document("1." + "0".repeat(60_000) + "1")),
  );
  assert.throws(() => parseThemeFile(document("0." + "9".repeat(60_000))));
});

test("运行时不接受被隐式转换为字符串的输入", () => {
  for (const value of [
    null,
    undefined,
    1,
    true,
    [],
    {},
    new String(JSON.stringify(minimal)),
  ])
    assert.throws(() => parseThemeFile(value));
});
