#!/usr/bin/env bun
// 仅驱动本轮自有、无联网权限的验证包；拒绝覆盖已有安装或注入系统输入。
import {
  closeSync,
  existsSync,
  mkdirSync,
  openSync,
  unlinkSync,
  writeFileSync,
} from "node:fs";
import { dirname, join } from "node:path";
import {
  ROOT,
  SDK,
  command,
  cli,
  requireRunTmp,
  now,
  writeJson,
} from "./common.mjs";

function expect(condition, message) {
  if (!condition) throw new Error(message);
}
export function checkEditorSnapshot(data, { ime } = {}) {
  expect(
    data.version === 1 &&
      typeof data.token === "string" &&
      data.token.length > 0,
    "验证报告版本或进程令牌无效",
  );
  expect(
    !data.error && data.ready && data.showing,
    data.error || "正式编辑器尚未就绪",
  );
  // 正式入口可以开放，探针只报告其状态；隔离仍由独立无联网权限的包保证。
  expect(typeof data.formalGate === "boolean", "验证必须报告正式 P5 门控状态");
  if (ime !== undefined)
    expect(data.imeVisible === ime, `IME 未达到预期状态：${ime}`);
  for (const name of ["save", "apply", "cancel"]) {
    const box = data.footer?.[name];
    expect(
      box &&
        box.visible &&
        box.visibleHeight + 2 >= box.height &&
        box.visibleWidth + 2 >= box.width,
      `${name} 操作区被裁切`,
    );
    expect(
      box.height + 2 >= 48 * data.density && box.width + 2 >= 48 * data.density,
      `${name} 点击区域小于 48dp`,
    );
    expect(
      box.y + box.height <= data.visibleBottom + 2,
      `${name} 操作区越过窗口可见底部`,
    );
  }
  for (const sample of [data.light, data.darkPreview]) {
    expect(
      sample && sample.maxLines === 6,
      "预览必须复用六行上限的正式输入组件",
    );
    const maximum =
      6 * (sample.oneLineHeight - sample.padding) +
      sample.padding +
      6 * data.density;
    expect(sample.input.height <= maximum, "输入框超过六行行框上限");
    expect(!sample.fallback, "合法默认配色意外触发回退");
    if (data.manual)
      expect(
        !("value" in sample) && /^[a-f0-9]{64}$/.test(sample.textDigest),
        "手动报告必须脱敏且保留内容摘要",
      );
  }
  return data;
}
export function checkContinuousColor(before, after) {
  for (const name of ["light", "darkPreview"]) {
    const a = before[name],
      b = after[name];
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
    ])
      expect(a[key] === b[key], `${name} 改色破坏输入连续性：${key}`);
    expect(b.paletteRevision > a.paletteRevision, `${name} 改色未更新局部配色`);
    expect(
      b.typographyRevision === a.typographyRevision &&
        b.layoutRevision === a.layoutRevision,
      `${name} 纯配色变化触发文字或布局版本`,
    );
  }
  expect(
    after.writes === before.writes &&
      after.libraryWrites === before.libraryWrites,
    "编辑草稿意外写入偏好或主题库",
  );
}

const disconnected = (error) =>
  /(?:error:\s*closed|device offline|device ['"][^'"\r\n]+['"] not found|no devices\/emulators found)/i.test(
    error.message,
  );

// 系统配置变化期间 ADB 可能短暂离线；只等待原设备，不重启 server 或重新连接其他设备。
export function fontScaleDeviceIO({ read, write, waitForDevice }) {
  const readStable = () => {
    try {
      return read();
    } catch (error) {
      if (!disconnected(error)) throw error;
      waitForDevice();
      return read();
    }
  };
  return {
    read: readStable,
    write(value) {
      try {
        write(value);
      } catch (error) {
        if (!disconnected(error)) throw error;
        waitForDevice();
        const actual = readStable().trim();
        // 写入可能已经生效；只核实结果，不因响应丢失重复写系统配置。
        if (
          actual !== value &&
          (actual === "null" ||
            value === "null" ||
            Number(actual) !== Number(value))
        )
          throw error;
      }
    },
  };
}

// 仅在已确认本轮安装后调用；断连只等待一次，再核实包是否仍在，避免重复卸载。
export function removeOwnedDevicePackage({
  present,
  stop,
  remove,
  waitForDevice,
}) {
  let waited = false;
  for (;;) {
    try {
      if (!present()) return true;
      stop();
      remove();
      expect(!present(), "本轮自有验证包未确认清理，请检查");
      return true;
    } catch (error) {
      if (waited || !disconnected(error)) throw error;
      waited = true;
      waitForDevice();
    }
  }
}

// 系统缩放仅在显式授权的测试中临时调整；外部变更不能被清理逻辑覆盖。
export function fontScaleLease(read, write, requested) {
  expect(
    /^(?:1(?:\.\d+)?|2(?:\.0+)?)$/.test(requested),
    "测试字体缩放必须在 1.0–2.0 之间",
  );
  const original = read().trim();
  expect(
    original === "null" ||
      (Number.isFinite(Number(original)) && Number(original) > 0),
    "无法读取原系统字体缩放",
  );
  const same = (a, b) =>
    a === b || (a !== "null" && b !== "null" && Number(a) === Number(b));
  const state = { original, requested, restored: false };
  let attempted = false;
  return {
    state,
    apply() {
      expect(!attempted, "系统字体缩放不能重复接管");
      expect(same(read().trim(), original), "系统字体缩放已被外部修改，未接管");
      attempted = true;
      write(requested);
      expect(same(read().trim(), requested), "系统字体缩放未达到请求值");
    },
    restore() {
      if (!attempted) {
        state.restored = true;
        return;
      }
      const current = read().trim();
      if (!same(current, original)) {
        expect(
          same(current, requested),
          "系统字体缩放在测试期间被外部修改，未覆盖；请人工核对",
        );
        write(original);
      }
      expect(same(read().trim(), original), "原系统字体缩放尚未恢复");
      state.restored = true;
    },
  };
}

export function stableEditorLayout(predicate = (data) => data.ready) {
  let previous,
    frames = 0;
  return (data) => {
    if (!predicate(data)) {
      frames = 0;
      return false;
    }
    try {
      if (data.showing) checkEditorSnapshot(data);
    } catch (error) {
      frames = 0;
      throw error;
    }
    // OEM 的 imeVisible 会早于最后一次窗口重排；连续三个报告须同时满足原几何断言。
    const signature = JSON.stringify([
      data.window,
      data.visibleBottom,
      data.imeVisible,
      data.footer,
      data.light?.input,
      data.darkPreview?.input,
    ]);
    frames = signature === previous ? frames + 1 : 1;
    previous = signature;
    return frames >= 3;
  };
}

export function acquireDeviceRun(lockPath) {
  mkdirSync(dirname(lockPath), { recursive: true });
  let descriptor;
  try {
    descriptor = openSync(lockPath, "wx", 0o600);
  } catch (error) {
    if (error.code === "EEXIST")
      throw new Error(
        "另一个 P5 真机验证占用此 checkout；拒绝共享设备或报告目录：" +
          lockPath,
      );
    throw error;
  }
  try {
    writeFileSync(
      descriptor,
      JSON.stringify({ pid: process.pid, run: process.env.SPOOL_RUN_ROOT }),
    );
  } catch (error) {
    closeSync(descriptor);
    unlinkSync(lockPath);
    throw error;
  }
  let released = false;
  return () => {
    if (released) return;
    released = true;
    closeSync(descriptor);
    unlinkSync(lockPath);
  };
}

export async function waitForEditor(
  read,
  predicate,
  { timeout = 12, alive = () => true } = {},
) {
  const deadline = now() + timeout;
  let last;
  while (now() < deadline) {
    try {
      const data = read();
      if (predicate(data)) return data;
      last = undefined;
    } catch (error) {
      last = error;
      if (!alive()) throw new Error("独立验证包进程意外退出：" + error.message);
    }
    // 让出事件循环，确保 SIGINT/SIGTERM 能进入自有安装的清理路径。
    await Bun.sleep(120);
  }
  throw new Error(last?.message || "P5 合成场景未达到预期状态");
}

async function runDevice() {
  const { values: args } = cli(
    {
      serial: { type: "string" },
      manual: { type: "boolean", default: false },
      lifecycle: { type: "boolean", default: false },
      "font-scale": { type: "string" },
    },
    { required: ["serial"] },
  );
  expect(/^[A-Za-z0-9_.:-]+$/.test(args.serial), "ADB serial 无效");
  requireRunTmp();
  const release = acquireDeviceRun(
    join(ROOT, "build/artifacts/p5-device.lock"),
  );
  try {
    await runDeviceOwned(args, release);
  } finally {
    release();
  }
}

async function runDeviceOwned(args, release) {
  const pkg = "com.cloudgeek.spool.android.nativeverify";
  const activity =
    pkg + "/com.cloudgeek.spool.android.NativeThemeEditorProbeActivity";
  const requestedFontScale = args["font-scale"];
  expect(
    !args.lifecycle || (!args.manual && !requestedFontScale),
    "生命周期测试不与手动输入或系统缩放组合",
  );
  const output = join(
    ROOT,
    "build/artifacts",
    args.lifecycle
      ? "p5-device-lifecycle"
      : requestedFontScale
        ? "p5-device-system-font"
        : "p5-device-preview",
  );
  const summaryPath = join(
    output,
    args.manual ? "manual-summary.json" : "summary.json",
  );
  const apk = join(
    ROOT,
    "build/android/gradle/app/outputs/apk/nativeVerify/app-nativeVerify.apk",
  );
  const adb = (values, options = {}) =>
    command(
      join(SDK, "platform-tools/adb"),
      ["-s", args.serial, ...values],
      options,
    );
  const shell = (...values) => adb(["shell", ...values]).stdout.trim();
  const port = process.env.ANDROID_ADB_SERVER_PORT || "5037";
  expect(
    command(
      "lsof",
      ["-a", "-c", "adb", "-iTCP:" + port, "-sTCP:LISTEN", "-t"],
      { check: false },
    ).status === 0,
    "没有现有 ADB server；不会启动或重置它",
  );
  expect(adb(["get-state"]).stdout.trim() === "device", "设备未就绪");
  expect(
    !shell("pm", "list", "packages", pkg),
    "验证包已经安装；拒绝覆盖或清理非本轮安装",
  );
  expect(existsSync(apk), "请先构建 :app:assembleNativeVerify");
  const badging = command(join(SDK, "build-tools/36.1.0/aapt2"), [
    "dump",
    "badging",
    apk,
  ]).stdout;
  expect(
    badging.includes("name='" + pkg + "'") &&
      !/^uses-permission: name='android\.permission\.INTERNET'$/m.test(badging),
    "验证 APK 身份或无联网权限边界不符",
  );
  mkdirSync(output, { recursive: true });
  const summary = {
    version: 1,
    api: shell("getprop", "ro.build.version.sdk"),
    package: pkg,
    scenes: [],
    removed: false,
  };
  let installed = false,
    failure,
    lastStep = "install",
    ownedPid = "",
    lastData;
  const scaleIO = requestedFontScale
    ? fontScaleDeviceIO({
        read: () => shell("settings", "get", "system", "font_scale"),
        write: (value) =>
          value === "null"
            ? shell("settings", "delete", "system", "font_scale")
            : shell("settings", "put", "system", "font_scale", value),
        waitForDevice: () => {
          console.log(
            "字体配置期间 ADB 暂时断开；最多等待原设备 45 秒，不重启 ADB server。",
          );
          adb(["wait-for-device"], { timeout: 45000 });
        },
      })
    : undefined;
  const scale = scaleIO
    ? fontScaleLease(scaleIO.read, scaleIO.write, requestedFontScale)
    : undefined;
  if (scale) summary.fontScale = scale.state;
  function cleanup() {
    try {
      scale?.restore();
    } catch (error) {
      summary.restoreError = error.message;
      failure ||= error;
    } finally {
      if (installed) {
        try {
          summary.removed = removeOwnedDevicePackage({
            present: () =>
              shell("pm", "list", "packages", pkg)
                .split(/\s+/)
                .includes("package:" + pkg),
            stop: () => adb(["shell", "am", "force-stop", pkg]),
            remove: () => adb(["uninstall", pkg]),
            waitForDevice: () => {
              console.log(
                "清理期间 ADB 暂时断开；最多等待原设备 45 秒后核实本轮独立包。",
              );
              adb(["wait-for-device"], { timeout: 45000 });
            },
          });
        } catch (error) {
          summary.cleanupError = error.message;
          failure ||= error;
        } finally {
          installed = !summary.removed;
        }
      }
    }
  }
  for (const [signal, code] of [
    ["SIGINT", 130],
    ["SIGTERM", 143],
  ]) {
    process.once(signal, () => {
      summary.error = `验证被 ${signal} 中断`;
      summary.step = lastStep;
      try {
        cleanup();
      } finally {
        try {
          writeJson(summaryPath, summary);
        } finally {
          release();
          process.exit(code);
        }
      }
    });
  }
  function read(action = "snapshot", token) {
    const values = ["dumpsys", "activity", activity, "spool-p5", action];
    if (token) values.push(token);
    const raw = shell(...values);
    const line = raw
      .split("\n")
      .find((value) => value.includes("SPOOL_P5_PROBE:"));
    if (!line) throw new Error("独立 P5 Activity 没有返回报告");
    const data = JSON.parse(
      line.slice(line.indexOf("SPOOL_P5_PROBE:") + "SPOOL_P5_PROBE:".length),
    );
    if (data.error) throw new Error(data.error);
    if (requestedFontScale)
      expect(
        Math.abs(data.fontScale - Number(requestedFontScale)) < 0.01,
        "独立 Activity 尚未收到真实系统字体缩放",
      );
    lastData = data;
    return data;
  }
  function until(predicate, timeout = 12) {
    return waitForEditor(read, predicate, {
      timeout,
      alive: () =>
        !ownedPid ||
        adb(["shell", "pidof", pkg], { check: false })
          .stdout.trim()
          .split(/\s+/)
          .includes(ownedPid),
    });
  }
  function step(action, token, predicate = (data) => data.ready) {
    lastStep = action;
    read(action, token);
    return until(stableEditorLayout(predicate));
  }
  function capture(name, data) {
    expect(
      shell("dumpsys window | grep mCurrentFocus").includes(pkg),
      "验证包不在前台；拒绝截图其他应用",
    );
    read("capture", data.token);
    const image = adb(
      ["exec-out", "run-as", pkg, "cat", "cache/p5-editor.png"],
      { text: false },
    ).stdout;
    expect(
      image
        .subarray(0, 8)
        .equals(Buffer.from([137, 80, 78, 71, 13, 10, 26, 10])),
      "真机截图不是 PNG",
    );
    writeFileSync(join(output, name + ".png"), image);
    writeJson(join(output, name + ".json"), data);
  }
  try {
    expect(
      adb(["install", "--no-incremental", apk], {
        timeout: 120000,
      }).stdout.includes("Success"),
      "独立验证包安装未确认",
    );
    installed = true;
    lastStep = "system-font-scale";
    scale?.apply();
    if (args.lifecycle) {
      const launchPersistent = async () => {
        shell(
          "am",
          "start",
          "-W",
          "-n",
          activity,
          "--es",
          "locale",
          "zh-CN",
          "--ez",
          "persistent",
          "true",
        );
        ownedPid = shell("pidof", pkg).split(/\s+/)[0];
        expect(/^\d+$/.test(ownedPid), "未确认生命周期验证进程");
        return step(
          "snapshot",
          undefined,
          (data) => data.showing && data.storageMode === "package-private",
        );
      };
      const initial = await launchPersistent();
      expect(
        initial.themeStyle === "spool" && initial.themes === 0,
        "独立安装的私有存储不是空状态",
      );
      await step("color", initial.token);
      await step("save", initial.token, (data) => data.themes === 1);
      const applied = await step(
        "apply",
        initial.token,
        (data) => !data.showing,
      );
      expect(applied.themeStyle === "custom", "正式私有配色未提交");
      shell("am", "force-stop", pkg);
      ownedPid = "";
      const restarted = await launchPersistent();
      expect(restarted.token !== initial.token, "没有真正重启验证进程");
      expect(
        JSON.stringify(restarted.palette) === JSON.stringify(applied.palette),
        "进程重启后配色未恢复",
      );
      expect(
        JSON.stringify(restarted.themeIds) ===
          JSON.stringify(applied.themeIds) && restarted.themes === 1,
        "进程重启后主题库身份未恢复",
      );
      capture("restarted", restarted);
      writeJson(join(output, "restart.json"), { initial, applied, restarted });
      summary.scenes.push("package-private-saved-state-process-restart");
      console.log(
        "真机 P5 通过：正式私有配色与主题库在独立进程重启后恢复；不包含未提交草稿恢复。",
      );
    } else if (args.manual) {
      summary.manual = true;
      shell(
        "am",
        "start",
        "-W",
        "-n",
        activity,
        "--es",
        "locale",
        "zh-CN",
        "--es",
        "text_size",
        "normal",
        "--ez",
        "manual",
        "true",
      );
      ownedPid = shell("pidof", pkg).split(/\s+/)[0];
      expect(/^\d+$/.test(ownedPid), "没有确认独立验证包进程");
      let initial = await step(
        "snapshot",
        undefined,
        (data) => data.ready && data.showing && data.manual,
      );
      initial = await step(
        "ime-show",
        initial.token,
        (data) => data.imeVisible && data.light.focused,
      );
      writeJson(join(output, "manual-initial.json"), initial);
      const finish = join(process.env.SPOOL_RUN_ROOT, "p5-manual.complete");
      console.log(
        "P5_MANUAL_READY " +
          JSON.stringify({
            finish,
            token: initial.token,
            pid: ownedPid,
            serial: args.serial,
          }),
      );
      console.log(
        "手动会话已就绪：不自动输入或应用，只记录脱敏指标；20 分钟后自动停止并卸载独立包。",
      );
      const deadline = now() + 20 * 60;
      while (!existsSync(finish) && now() < deadline) {
        await Bun.sleep(1000);
        expect(
          adb(["shell", "pidof", pkg], { check: false })
            .stdout.trim()
            .split(/\s+/)
            .includes(ownedPid),
          "手动验证包进程已退出",
        );
      }
      expect(existsSync(finish), "手动测试到达 20 分钟上限，已结束会话");
      writeJson(join(output, "manual-final.json"), read());
      summary.reason = "用户结束手动会话；具体观察另记，不计作自动验收通过";
    } else
      for (const size of ["normal", "large"])
        for (const locale of ["en", "zh-CN", "ja"]) {
          shell("am", "force-stop", pkg);
          shell(
            "am",
            "start",
            "-W",
            "-n",
            activity,
            "--es",
            "locale",
            locale,
            "--es",
            "text_size",
            size,
          );
          ownedPid = shell("pidof", pkg).split(/\s+/)[0];
          expect(/^\d+$/.test(ownedPid), "没有确认独立验证包进程");
          lastData = undefined;
          let initial = await step(
            "snapshot",
            undefined,
            (data) => data.ready && data.showing,
          );
          const token = initial.token,
            name = `${locale}-${size}`;
          if (initial.imeVisible)
            initial = await step(
              "ime-hide",
              token,
              (data) => data.imeVisible === false,
            );
          checkEditorSnapshot(initial, { ime: false });
          expect(
            initial.writes === 0 && initial.libraryWrites === 0,
            "打开编辑器意外落盘",
          );
          const long = await step(
            "hint-long",
            token,
            (data) => data.light.input.height > initial.light.input.height,
          );
          checkEditorSnapshot(long);
          const short = await step(
            "hint-short",
            token,
            (data) => data.light.input.height < long.light.input.height,
          );
          checkEditorSnapshot(short);
          const light = await step("preview-light", token);
          capture(`${name}-light`, light);
          const dark = await step("preview-dark", token);
          capture(`${name}-dark`, dark);
          const visible = await step(
            "ime-show",
            token,
            (data) => data.imeVisible === true && data.light.focused,
          );
          checkEditorSnapshot(visible, { ime: true });
          const draft = await step(
            "draft",
            token,
            (data) => data.light.value === "Synthetic draft\nSecond line",
          );
          checkEditorSnapshot(draft, { ime: true });
          const colored = await step(
            "color",
            token,
            (data) => data.light.paletteRevision > draft.light.paletteRevision,
          );
          checkEditorSnapshot(colored, { ime: true });
          checkContinuousColor(draft, colored);
          const grown = await step(
            "grow",
            token,
            (data) =>
              data.light.value.endsWith("Eighth") &&
              data.light.input.height > colored.light.input.height,
          );
          checkEditorSnapshot(grown, { ime: true });
          expect(
            grown.light.input.y + grown.light.input.height <=
              grown.visibleBottom + 2,
            "预览输入越过真实 IME",
          );
          capture(`${name}-ime`, grown);
          const hidden = await step(
            "ime-hide",
            token,
            (data) => data.imeVisible === false,
          );
          checkEditorSnapshot(hidden, { ime: false });
          const saved = await step("save", token, (data) => data.themes === 1);
          expect(
            saved.writes === 0 && saved.libraryWrites === 1 && saved.showing,
            "另存错误应用了配色或关闭编辑器",
          );
          const applied = await step(
            "apply",
            token,
            (data) => data.showing === false,
          );
          expect(
            applied.writes === 1 &&
              applied.themes === 1 &&
              applied.themeStyle === "custom",
            "应用配色没有独立完成",
          );
          writeJson(join(output, name + "-flow.json"), {
            initial,
            long,
            short,
            visible,
            draft,
            colored,
            grown,
            hidden,
            saved,
            applied,
          });
          summary.scenes.push(name);
          console.log(
            `真机 P5 通过：${name}，长短提示、双预览、真实 IME、输入连续性、另存与应用`,
          );
        }
  } catch (error) {
    failure = error;
    summary.error = error.message;
    summary.step = lastStep;
    if (installed) {
      if (lastData)
        writeJson(
          join(
            output,
            args.manual ? "manual-failure-last.json" : "failure-last.json",
          ),
          lastData,
        );
      if (ownedPid) {
        const crash = adb(
          [
            "logcat",
            "-d",
            "-v",
            "brief",
            "--pid=" + ownedPid,
            "-s",
            "AndroidRuntime:E",
          ],
          { check: false },
        ).stdout;
        if (crash.includes("Process: " + pkg + ","))
          writeFileSync(join(output, "failure-crash.txt"), crash, {
            mode: 0o600,
          });
      }
      try {
        const data = read();
        writeJson(
          join(output, args.manual ? "manual-failure.json" : "failure.json"),
          data,
        );
        if (!args.manual) capture("failure", data);
      } catch {
        /* 失去验证包焦点时不截图其他应用，也不掩盖原始失败。 */
      }
    }
  } finally {
    try {
      cleanup();
    } finally {
      writeJson(summaryPath, summary);
    }
  }
  if (failure) throw failure;
  expect(summary.removed, "本轮自有验证包未确认清理，请检查");
  console.log(
    args.manual
      ? "手动会话已结束；本轮独立验证包已停止并卸载。"
      : `完成 ${summary.scenes.length} 个真机场景；本轮独立验证包已停止并卸载。`,
  );
}
if (import.meta.main) await runDevice();
