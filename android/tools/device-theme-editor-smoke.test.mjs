import { test, expect } from "bun:test";
import { existsSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { join } from "node:path";
import { requireRunTmp } from "./common.mjs";
import {
  checkEditorSnapshot,
  checkContinuousColor,
  stableEditorLayout,
  fontScaleLease,
  fontScaleDeviceIO,
  removeOwnedDevicePackage,
  acquireDeviceRun,
  waitForEditor,
} from "./device-theme-editor-smoke.mjs";

function snapshot() {
  const box = {
    x: 0,
    y: 700,
    width: 160,
    height: 48,
    visible: true,
    visibleWidth: 160,
    visibleHeight: 48,
  };
  const sample = {
    maxLines: 6,
    oneLineHeight: 48,
    padding: 12,
    input: { ...box },
    fallback: false,
    inputId: 1,
    bufferId: 2,
    value: "Synthetic draft",
    textLength: 15,
    textDigest: "a".repeat(64),
    composingStart: 0,
    composingEnd: 15,
    selectionStart: 2,
    selectionEnd: 8,
    focused: true,
    paletteRevision: 1,
    typographyRevision: 1,
    layoutRevision: 1,
  };
  return {
    version: 1,
    token: "owned-process-token",
    ready: true,
    showing: true,
    formalGate: false,
    density: 1,
    visibleBottom: 800,
    imeVisible: true,
    writes: 0,
    libraryWrites: 0,
    footer: { save: { ...box }, apply: { ...box }, cancel: { ...box } },
    light: structuredClone(sample),
    darkPreview: { ...structuredClone(sample), focused: false },
  };
}
test("同一 checkout 的并行验证不能抢占安装或覆盖报告，释放后可重新接管", () => {
  const directory = mkdtempSync(join(requireRunTmp(), "p5-run-lease-"));
  let release;
  try {
    const lock = join(directory, "device.lock");
    release = acquireDeviceRun(lock);
    const owner = readFileSync(lock, "utf8");
    expect(JSON.parse(owner).pid).toBe(process.pid);
    expect(() => acquireDeviceRun(lock)).toThrow("另一个 P5 真机验证");
    expect(readFileSync(lock, "utf8")).toBe(owner);
    release();
    release();
    expect(existsSync(lock)).toBe(false);
    release = acquireDeviceRun(lock);
    expect(existsSync(lock)).toBe(true);
  } finally {
    release?.();
    rmSync(directory, { recursive: true, force: true });
  }
});

test("轮询让出事件循环，终止信号可进入清理路径", async () => {
  let interrupted = false;
  const handleSignal = () => {
    interrupted = true;
  };
  process.once("SIGTERM", handleSignal);
  const timer = setTimeout(() => process.kill(process.pid, "SIGTERM"), 10);
  try {
    const data = snapshot();
    expect(
      await waitForEditor(
        () => data,
        () => interrupted,
        { timeout: 1 },
      ),
    ).toBe(data);
    expect(interrupted).toBe(true);
  } finally {
    clearTimeout(timer);
    process.removeListener("SIGTERM", handleSignal);
  }
});

test("恢复后的临时错误不会冒充最终超时原因，持续错误与进程退出仍会报告", async () => {
  let reads = 0;
  await expect(
    waitForEditor(
      () => {
        if (reads++ === 0) throw new Error("已经恢复的动画越界");
        return snapshot();
      },
      () => false,
      { timeout: 0.25 },
    ),
  ).rejects.toThrow("P5 合成场景未达到预期状态");
  await expect(
    waitForEditor(
      () => {
        throw new Error("持续故障");
      },
      () => false,
      { timeout: 0.01 },
    ),
  ).rejects.toThrow("持续故障");
  await expect(
    waitForEditor(
      () => {
        throw new Error("没有报告");
      },
      () => false,
      { alive: () => false },
    ),
  ).rejects.toThrow("独立验证包进程意外退出：没有报告");
});

test("本轮包清理遇到断连时只等待原设备一次，并确认真实移除", () => {
  let connected = false,
    installed = true,
    waits = 0,
    stops = 0,
    removes = 0;
  expect(
    removeOwnedDevicePackage({
      present() {
        if (!connected) throw new Error("adb: device offline");
        return installed;
      },
      stop() {
        stops++;
      },
      remove() {
        removes++;
        installed = false;
      },
      waitForDevice() {
        waits++;
        connected = true;
      },
    }),
  ).toBe(true);
  expect(waits).toBe(1);
  expect(stops).toBe(1);
  expect(removes).toBe(1);
});

test("卸载成功但响应断开时通过包状态确认，不重复卸载", () => {
  let installed = true,
    waits = 0,
    removes = 0;
  expect(
    removeOwnedDevicePackage({
      present: () => installed,
      stop() {},
      remove() {
        removes++;
        installed = false;
        throw new Error("error: closed");
      },
      waitForDevice() {
        waits++;
      },
    }),
  ).toBe(true);
  expect(waits).toBe(1);
  expect(removes).toBe(1);
});

test("清理不掩盖系统拒绝、残留包或等待后的再次断连", () => {
  expect(() =>
    removeOwnedDevicePackage({
      present: () => true,
      stop() {},
      remove() {
        throw new Error("DELETE_FAILED_USER_RESTRICTED");
      },
      waitForDevice() {
        throw new Error("不得重试系统拒绝");
      },
    }),
  ).toThrow("DELETE_FAILED_USER_RESTRICTED");
  expect(() =>
    removeOwnedDevicePackage({
      present: () => true,
      stop() {},
      remove() {},
      waitForDevice() {
        throw new Error("不应等待");
      },
    }),
  ).toThrow("未确认清理");
  let waits = 0;
  expect(() =>
    removeOwnedDevicePackage({
      present() {
        throw new Error("adb: device offline");
      },
      stop() {},
      remove() {},
      waitForDevice() {
        waits++;
      },
    }),
  ).toThrow("device offline");
  expect(waits).toBe(1);
});

test("字体配置生效后短暂离线，等待原设备再核实并恢复，不重复写入", () => {
  for (const lostWriteResponse of [false, true]) {
    let value = "1.0",
      connected = true,
      waits = 0;
    const writes = [];
    const io = fontScaleDeviceIO({
      read() {
        if (!connected) throw new Error("error: closed");
        return value;
      },
      write(next) {
        writes.push(next);
        value = next;
        connected = false;
        if (lostWriteResponse) throw new Error("adb: device offline");
      },
      waitForDevice() {
        waits++;
        connected = true;
      },
    });
    const lease = fontScaleLease(io.read, io.write, "2.0");
    lease.apply();
    expect(value).toBe("2.0");
    lease.restore();
    expect(value).toBe("1.0");
    expect(writes).toEqual(["2.0", "1.0"]);
    expect(waits).toBe(2);
    expect(lease.state.restored).toBe(true);
  }
});

test("字体状态连接恢复不能掩盖未生效写入或系统拒绝", () => {
  let waits = 0;
  const io = fontScaleDeviceIO({
    read: () => "1.0",
    write: () => {
      throw new Error("error: closed");
    },
    waitForDevice: () => {
      waits++;
    },
  });
  expect(() => io.write("2.0")).toThrow("error: closed");
  expect(waits).toBe(1);
  const denied = fontScaleDeviceIO({
    read: () => {
      throw new Error("Permission denial");
    },
    write: () => {
      throw new Error("Permission denial");
    },
    waitForDevice: () => {
      throw new Error("不得等待或重试系统拒绝");
    },
  });
  expect(() => denied.read()).toThrow("Permission denial");
  expect(() => denied.write("2.0")).toThrow("Permission denial");
});

test("原设备恢复等待超时或再次离线时仍失败，不无限重试", () => {
  let reads = 0,
    waits = 0;
  const io = fontScaleDeviceIO({
    read: () => {
      reads++;
      throw new Error("adb: device 'owned' not found");
    },
    write: () => {},
    waitForDevice: () => {
      waits++;
    },
  });
  expect(() => io.read()).toThrow("not found");
  expect(reads).toBe(2);
  expect(waits).toBe(1);
  const timeout = fontScaleDeviceIO({
    read: () => {
      throw new Error("adb: device offline");
    },
    write: () => {},
    waitForDevice: () => {
      throw new Error("原设备等待超时");
    },
  });
  expect(() => timeout.read()).toThrow("原设备等待超时");
});

test("显式系统大字测试完成或失败后恢复原值，包含未显式设置的状态", () => {
  for (const original of ["1.0", "1.25", "null"]) {
    let value = original;
    const writes = [];
    const lease = fontScaleLease(
      () => value,
      (next) => {
        writes.push(next);
        value = next;
      },
      "2.0",
    );
    expect(writes).toEqual([]);
    lease.apply();
    expect(value).toBe("2.0");
    try {
      throw new Error("合成测试失败");
    } catch (error) {
      expect(error.message).toBe("合成测试失败");
    } finally {
      lease.restore();
    }
    expect(value).toBe(original);
    expect(writes).toEqual(["2.0", original]);
    expect(lease.state.restored).toBe(true);
  }
});
test("系统缩放接管前后均拒绝覆盖外部修改", () => {
  let value = "1.0";
  const lease = fontScaleLease(
    () => value,
    (next) => {
      value = next;
    },
    "2.0",
  );
  value = "1.5";
  expect(() => lease.apply()).toThrow("外部修改");
  lease.restore();
  expect(value).toBe("1.5");
  const active = fontScaleLease(
    () => value,
    (next) => {
      value = next;
    },
    "2.0",
  );
  active.apply();
  value = "1.75";
  expect(() => active.restore()).toThrow("未覆盖");
  expect(value).toBe("1.75");
  expect(active.state.restored).toBe(false);
});
test("写入后命令异常仍恢复，不把恢复失败算成功", () => {
  let value = "1.0",
    fail = true;
  const lease = fontScaleLease(
    () => value,
    (next) => {
      value = next;
      if (fail) {
        fail = false;
        throw new Error("合成命令中断");
      }
    },
    "2.0",
  );
  expect(() => lease.apply()).toThrow("命令中断");
  lease.restore();
  expect(value).toBe("1.0");
  expect(lease.state.restored).toBe(true);
  const stuck = fontScaleLease(
    () => value,
    (next) => {
      if (next === "2.0") value = next;
    },
    "2.0",
  );
  stuck.apply();
  expect(() => stuck.restore()).toThrow("尚未恢复");
  expect(stuck.state.restored).toBe(false);
});
test("无效或过大的系统缩放在接管前拒绝", () => {
  for (const value of ["0", "3.0", "2.1", "NaN", "", "1;id"])
    expect(() =>
      fontScaleLease(
        () => "1.0",
        () => {
          throw new Error("不应写入");
        },
        value,
      ),
    ).toThrow("1.0–2.0");
});

test("真实窗口报告验证操作区、六行上限和正式门控状态", () => {
  const data = snapshot();
  expect(checkEditorSnapshot(data, { ime: true })).toBe(data);
  const clipped = snapshot();
  clipped.footer.apply.visibleHeight = 20;
  expect(() => checkEditorSnapshot(clipped)).toThrow("apply 操作区被裁切");
  const horizontallyClipped = snapshot();
  horizontallyClipped.footer.save.visibleWidth = 20;
  expect(() => checkEditorSnapshot(horizontallyClipped)).toThrow(
    "save 操作区被裁切",
  );
  const narrow = snapshot();
  narrow.footer.cancel.width = narrow.footer.cancel.visibleWidth = 20;
  expect(() => checkEditorSnapshot(narrow)).toThrow("cancel 点击区域小于 48dp");
  const overlap = snapshot();
  overlap.visibleBottom = 720;
  expect(() => checkEditorSnapshot(overlap)).toThrow("越过窗口可见底部");
  const oversized = snapshot();
  oversized.light.input.height = 400;
  expect(() => checkEditorSnapshot(oversized)).toThrow("超过六行");
  const open = snapshot();
  open.formalGate = true;
  expect(checkEditorSnapshot(open)).toBe(open);
  for (const value of [undefined, "true", null]) {
    const invalid = snapshot();
    invalid.formalGate = value;
    expect(() => checkEditorSnapshot(invalid)).toThrow("正式 P5 门控状态");
  }
});
test("手动报告不保留输入原文，颜色检查仍能发现 composing 或内容摘要变化", () => {
  const before = snapshot();
  before.manual = true;
  delete before.light.value;
  delete before.darkPreview.value;
  checkEditorSnapshot(before);
  const after = structuredClone(before);
  after.light.paletteRevision++;
  after.darkPreview.paletteRevision++;
  checkContinuousColor(before, after);
  const leaked = structuredClone(before);
  leaked.light.value = "Synthetic private draft";
  expect(() => checkEditorSnapshot(leaked)).toThrow("手动报告必须脱敏");
  const changed = structuredClone(after);
  changed.light.textDigest = "b".repeat(64);
  expect(() => checkContinuousColor(before, changed)).toThrow("textDigest");
  const ended = structuredClone(after);
  ended.light.composingEnd = -1;
  expect(() => checkContinuousColor(before, ended)).toThrow("composingEnd");
});

test("IME 不就绪、未知报告或错误不能被当作通过", () => {
  const data = snapshot();
  expect(() => checkEditorSnapshot(data, { ime: false })).toThrow(
    "IME 未达到预期状态",
  );
  data.error = "synthetic failure";
  expect(() => checkEditorSnapshot(data)).toThrow("synthetic failure");
  const future = snapshot();
  future.version = 2;
  expect(() => checkEditorSnapshot(future)).toThrow("版本或进程令牌");
});
test("IME 动画必须等连续稳定报告，不能移除越界断言", () => {
  const stable = stableEditorLayout((data) => data.imeVisible);
  const data = snapshot();
  expect(stable(data)).toBe(false);
  expect(stable(data)).toBe(false);
  const resizing = snapshot();
  resizing.visibleBottom = 720;
  expect(() => stable(resizing)).toThrow("越过窗口可见底部");
  expect(stable(data)).toBe(false);
  expect(stable(data)).toBe(false);
  expect(stable(data)).toBe(true);
});

test("颜色变化必须保留同一输入、草稿、选区、焦点且只推进配色版本", () => {
  const before = snapshot(),
    after = structuredClone(before);
  after.light.paletteRevision++;
  after.darkPreview.paletteRevision++;
  checkContinuousColor(before, after);
  for (const key of [
    "inputId",
    "bufferId",
    "value",
    "textLength",
    "textDigest",
    "composingStart",
    "composingEnd",
    "selectionStart",
    "selectionEnd",
    "focused",
    "typographyRevision",
    "layoutRevision",
  ]) {
    const changed = structuredClone(after);
    changed.light[key] =
      typeof changed.light[key] === "number"
        ? changed.light[key] + 1
        : !changed.light[key];
    expect(() => checkContinuousColor(before, changed)).toThrow();
  }
  const persisted = structuredClone(after);
  persisted.writes = 1;
  expect(() => checkContinuousColor(before, persisted)).toThrow("意外写入");
});
