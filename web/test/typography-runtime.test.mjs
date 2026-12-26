import assert from "node:assert/strict";
import test from "node:test";
import {
  desktopTypography,
  subscribeDesktopTypography,
} from "../.test-build/runtime.js";
import { settingsCall } from "../.test-build/settings-client.js";

test("Desktop 字号快照只有明确宿主提示与合法临时序号时可读", () => {
  assert.equal(
    desktopTypography({
      spoolDesktopTypography: { text_size: "large", sequence: 1 },
    }),
    undefined,
  );
  for (const sequence of [-1, NaN, Infinity, "1", 1.5])
    assert.equal(
      desktopTypography({
        spoolDesktop: true,
        spoolDesktopTypography: { text_size: "large", sequence },
      }),
      undefined,
    );
  assert.deepEqual(
    desktopTypography({
      spoolDesktop: true,
      spoolDesktopTypography: { text_size: "large", sequence: 2 },
    }),
    { text_size: "large", sequence: 2 },
  );
  assert.deepEqual(
    desktopTypography({
      spoolDesktop: true,
      spoolDesktopTypography: { text_size: "future", sequence: 3 },
    }),
    { text_size: "normal", sequence: 3 },
  );
});

test("字号事件独立于原 Windows 主题字符串事件，取消订阅后不通知", () => {
  const surface = new EventTarget();
  surface.spoolDesktop = true;
  let changed = 0;
  const stop = subscribeDesktopTypography(() => changed++, surface);
  surface.dispatchEvent(new Event("spool:appearance-changed"));
  assert.equal(changed, 0);
  surface.dispatchEvent(new Event("spool:typography-changed"));
  assert.equal(changed, 1);
  stop();
  surface.dispatchEvent(new Event("spool:typography-changed"));
  assert.equal(changed, 1);
});

test("本地字号读写通过独立设置桥方法，不扩展旧 appearance 请求", async (t) => {
  const previous = globalThis.mygo;
  const calls = [];
  globalThis.mygo = {
    call: async (method, ...args) => {
      calls.push([method, args]);
      return { text_size: "large", sequence: 4 };
    },
    on: () => () => {},
  };
  t.after(() => {
    if (previous === undefined) delete globalThis.mygo;
    else globalThis.mygo = previous;
  });
  assert.deepEqual(await settingsCall("Typography"), {
    text_size: "large",
    sequence: 4,
  });
  await settingsCall("SetTypography", "large");
  assert.deepEqual(calls, [
    ["DesktopSettings.Typography", []],
    ["DesktopSettings.SetTypography", ["large"]],
  ]);
});
