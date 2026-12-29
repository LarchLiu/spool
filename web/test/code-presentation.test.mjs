import test from "node:test";
import assert from "node:assert/strict";
import { codeFontSize, resolveCodeTheme } from "../.test-build/code-presentation.js";
import { codeThemePalette, codeTokenColor } from "../.test-build/code-highlight.js";

test("代码偏移共享档位而非累乘字号，全局模式变化仍按表解析", () => {
  for (const [mode, values] of [
    ["small", [11, 12, 13]],
    ["normal", [12, 13, 14]],
    ["large", [13, 15, 16]],
  ])
    for (const [index, choice] of ["smaller", "inherit", "larger"].entries())
      assert.equal(
        codeFontSize(mode, choice),
        values[index],
        `${mode}/${choice}`,
      );
});
test("跟随主题使用当前显示模式的语法色，显式亮暗仍独立", () => {
  for (const mode of ["light", "dark"]) {
    assert.equal(resolveCodeTheme("auto", mode), mode);
    assert.equal(resolveCodeTheme("theme", mode), mode);
    assert.equal(resolveCodeTheme("light", mode), "light");
    assert.equal(resolveCodeTheme("dark", mode), "dark");
  }
});
test("语法色保持原值，仅默认前景跟随代码正文色", async () => {
  const palette = await codeThemePalette();
  for (const mode of ["light", "dark"]) {
    const foreground = palette[`--code-block-${mode}-fg`];
    assert.equal(codeTokenColor("#737373", foreground, mode), "#737373");
    assert.equal(codeTokenColor("#18A46C", foreground, mode), "#18A46C");
    assert.equal(codeTokenColor(foreground, foreground, mode),
      `var(--spool-code-default-${mode}, ${foreground})`);
  }
});

test("代码原生宿主与 Pierre renderer 消费同一既有亮暗主题", async () => {
  const palette = await codeThemePalette();
  for (const theme of ["light", "dark"]) {
    assert.ok(palette[`--code-block-${theme}-bg`]);
    assert.ok(palette[`--code-block-${theme}-fg`]);
    assert.notEqual(
      palette[`--code-block-${theme}-bg`],
      palette[`--code-block-${theme}-fg`],
    );
  }
  assert.notEqual(
    palette["--code-block-light-bg"],
    palette["--code-block-dark-bg"],
  );
  assert.equal(
    await codeThemePalette(),
    palette,
    "只解析一次不可变主题，不按偏好重建高亮器",
  );
});
