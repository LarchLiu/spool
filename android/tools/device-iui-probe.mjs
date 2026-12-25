#!/usr/bin/env bun
// 只安装本次拥有的无网络验证包；不截图其他应用，不操作正式 App 或真实会话。
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import {
  ROOT,
  SDK,
  command,
  serialArgs,
  requireRunTmp,
  sleep,
  now,
  writeJson,
} from "./common.mjs";
const { serial } = serialArgs();
requireRunTmp();
const pkg = "com.cloudgeek.spool.android.nativeverify";
const activity = pkg + "/com.cloudgeek.spool.android.NativeIUIProbeActivity";
const apk = join(
  ROOT,
  "build/android/gradle/app/outputs/apk/nativeVerify/app-nativeVerify.apk",
);
const output = join(ROOT, "build/artifacts/android-iui-probe");
const adb = (args, options) =>
  command(join(SDK, "platform-tools/adb"), ["-s", serial, ...args], options);
const shell = (...args) => adb(["shell", ...args]).stdout.trim();
const port = process.env.ANDROID_ADB_SERVER_PORT || "5037";
if (
  command("lsof", ["-a", "-c", "adb", "-iTCP:" + port, "-sTCP:LISTEN", "-t"], {
    check: false,
  }).status
)
  throw new Error("Run probe-devices.sh first; no existing adb server");
if (adb(["get-state"]).stdout.trim() !== "device")
  throw new Error("Device not ready");
if (shell("pm", "list", "packages", pkg))
  throw new Error("Refusing to overwrite preexisting verification package");
if (!existsSync(apk))
  throw new Error(
    "Build :app:assembleNativeVerify with -PspoolIUIProbe=true first",
  );
const badging = command(join(SDK, "build-tools/36.1.0/aapt2"), [
  "dump",
  "badging",
  apk,
]).stdout;
if (
  !badging.includes("name='" + pkg + "'") ||
  /uses-permission[^\n]*android\.permission\.INTERNET/.test(badging)
)
  throw new Error("Verification APK identity/network permission mismatch");
const manifest = command(join(SDK, "build-tools/36.1.0/aapt2"), [
  "dump",
  "xmltree",
  apk,
  "--file",
  "AndroidManifest.xml",
]).stdout;
if (
  !manifest.includes("com.cloudgeek.spool.android.NativeIUIProbeActivity") ||
  !manifest.includes("com.cloudgeek.spool.android.NativeIUIProbeService")
)
  throw new Error(
    "Build :app:assembleNativeVerify with -PspoolIUIProbe=true first",
  );
mkdirSync(output, { recursive: true });
const summary = {
  api: shell("getprop", "ro.build.version.sdk"),
  model: shell("getprop", "ro.product.model"),
  package: pkg,
  apkSha256: new Bun.CryptoHasher("sha256")
    .update(readFileSync(apk))
    .digest("hex"),
  scenes: [],
  removed: false,
};
let installed = false;
try {
  const result = adb(["install", "--no-incremental", apk]);
  if (!result.stdout.includes("Success"))
    throw new Error("Installation was not confirmed");
  installed = true;
  for (const dark of [false, true]) {
    shell("am", "force-stop", pkg);
    shell("run-as", pkg, "rm", "-f", "files/iui-probe.json");
    shell("am", "start", "-W", "-n", activity, "--ez", "dark", String(dark));
    let report;
    const deadline = now() + 75;
    while (now() < deadline) {
      const response = adb(
        ["exec-out", "run-as", pkg, "cat", "files/iui-probe.json"],
        { check: false },
      );
      if (response.status === 0) {
        try {
          report = JSON.parse(response.stdout);
        } catch {}
        if (report?.complete || report?.error) break;
      }
      sleep(0.2);
    }
    if (!report) throw new Error("Native IUI device probe produced no report");
    const name = dark ? "dark" : "light";
    writeJson(join(output, name + ".json"), report);
    if (report.error || !report.complete)
      throw new Error(report.error || "Incomplete native probe");
    if (!shell("dumpsys window | grep mCurrentFocus").includes(pkg))
      throw new Error(
        "Verification app is not foreground; refusing screenshot",
      );
    const image = adb(["exec-out", "screencap", "-p"], { text: false }).stdout;
    if (
      !image
        .subarray(0, 8)
        .equals(Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]))
    )
      throw new Error("Invalid screenshot");
    writeFileSync(join(output, name + ".png"), image);
    summary.scenes.push({
      name,
      checks: report.checks.length,
      processDeaths: report.processDeaths,
    });
    console.log(
      "Native IUI device scene passed:",
      name,
      report.checks.length,
      "checks",
    );
  }
} catch (error) {
  summary.error = error.message;
  throw error;
} finally {
  if (installed) {
    adb(["shell", "am", "force-stop", pkg], { check: false });
    const cleanup = adb(["uninstall", pkg], { check: false });
    summary.removed =
      cleanup.status === 0 && cleanup.stdout.includes("Success");
  }
  writeJson(join(output, "summary.json"), summary);
}
if (!summary.removed)
  throw new Error("Owned verification package cleanup failed");
console.log("Native IUI device probe completed; owned package removed");
