import test from "node:test";
import assert from "node:assert/strict";
import { codeFontSize } from "../.test-build/code-presentation.js";
import { codeThemePalette } from "../.test-build/code-highlight.js";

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
