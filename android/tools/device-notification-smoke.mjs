// Exercises production inline reply in an owned, network-free install.
import { spawn } from "node:child_process";
import { randomBytes } from "node:crypto";
import { existsSync } from "node:fs";
import { join } from "node:path";
import { setTimeout as sleep } from "node:timers/promises";
import { ROOT, SDK, serialArgs, requireRunTmp, writeJson } from "./common.mjs";

const pkg = "com.cloudgeek.spool.android.nativeverify";
const systemUI = "com.android.systemui";
const probe = "com.cloudgeek.spool.android.NativeAdbNotificationProbeActivity";
const apk = join(ROOT, "build/android/gradle/app/outputs/apk/nativeVerify/app-nativeVerify.apk");
const resultPath = join(ROOT, "build/artifacts/adb-notification/device-report.json");
const check = (value, message) => { if (!value) throw new Error(message); };
const entities = { quot: '"', apos: "'", amp: "&", lt: "<", gt: ">" };
const decode = value => value.replace(/&(quot|apos|amp|lt|gt);/g, (_, entity) => entities[entity]);
const isRow = node => node.package === systemUI && (
  /:id\/(?:expandableNotificationRow|expandable_notification_row)$/.test(node["resource-id"]) ||
  /\.ExpandableNotificationRow$/.test(node.class)
);

// A title identifies a row, not a search scope for the whole notification shade.
// Treat nested notification rows (e.g. in a group) as independent scopes.
export function probeRow(xml, title) {
  const stack = [], matches = new Set();
  for (const match of xml.matchAll(/<node\b([^>]*?)(\/?)>|<\/node>/g)) {
    if (match[0] === "</node>") {
      if (!stack.length) return null;
      stack.pop();
      continue;
    }
    const node = Object.fromEntries([...match[1].matchAll(/([\w-]+)="([^"]*)"/g)].map(attr => [attr[1], decode(attr[2])]));
    const row = isRow(node) ? [] : stack.at(-1);
    if (row && [systemUI, pkg].includes(node.package)) {
      row.push(node);
      if (node.text === title) matches.add(row);
    }
    if (!match[2]) stack.push(row);
  }
  return stack.length === 0 && matches.size === 1 ? [...matches][0] : null;
}

// Drain stdout in memory only. Never surface device output in error messages.
function invoke(executable, args, { detached = false, signal, onInterrupt, timeout = 60000 } = {}) {
  return new Promise((resolve, reject) => {
    const child = spawn(executable, args.map(String), {
      stdio: ["ignore", "pipe", "ignore"], detached,
    });
    let stdout = "";
    child.stdout.setEncoding("utf8");
    child.stdout.on("data", chunk => { stdout += chunk; });
    const stop = () => child.kill("SIGKILL");
    let timer = setTimeout(stop, timeout);
    const waitBeforeStop = () => {
      clearTimeout(timer);
      timer = setTimeout(stop, 2000);
    };
    const finish = () => {
      clearTimeout(timer);
      signal?.removeEventListener("abort", stop);
      onInterrupt?.removeEventListener("abort", waitBeforeStop);
    };
    signal?.addEventListener("abort", stop, { once: true });
    onInterrupt?.addEventListener("abort", waitBeforeStop, { once: true });
    child.once("error", () => {
      finish();
      reject(new Error("Could not start the tool"));
    });
    child.once("close", code => {
      finish();
      resolve({ ok: code === 0, stdout });
    });
  });
}

export async function smoke({ serial }, { sdk = SDK, apkPath = apk, output = resultPath } = {}) {
  const token = randomBytes(8).toString("hex");
  const title = "正在共享这部手机 · 通知输入测试 " + token;
  const summary = { removed: false };
  let step = "preflight", interrupted, releaseHold, ownsInstall = false, shadeOpened = false, cleaning;
  const abort = new AbortController();
  const handlers = Object.fromEntries(["SIGINT", "SIGTERM"].map(signal => [signal, () => {
    interrupted ??= signal;
    abort.abort();
    releaseHold?.();
  }]));
  for (const [signal, handler] of Object.entries(handlers)) process.on(signal, handler);
  const guard = () => check(!interrupted, "Interrupted");
  const adb = (args, options) => invoke(join(sdk, "platform-tools/adb"), ["-s", serial, ...args], options);
  async function device(args) {
    guard();
    const result = await adb(args, { signal: abort.signal });
    guard();
    check(result.ok, "ADB command failed");
    return result.stdout.trim();
  }
  const shell = (...args) => device(["shell", ...args]);
  const report = async () => {
    const stdout = await device(["exec-out", "run-as", pkg, "cat", "files/adb-notification.json"]);
    let data;
    try { data = JSON.parse(stdout); } catch { throw new Error("Invalid probe report"); }
    check(data?.token === token, "Report does not belong to this probe run");
    return data;
  };
  const focused = async () => {
    const line = (await shell("dumpsys", "window")).split("\n").find(line => line.includes("mCurrentFocus=")) || "";
    return /\b(?:NotificationShade|ModalWindow)\b|\bcom\.android\.systemui\//.test(line);
  };
  const resumed = async () => (await shell("dumpsys", "activity", "activities")).split("\n")
    .some(line => /ResumedActivity/.test(line) && line.includes(pkg + "/"));
  const row = async () => {
    check(await focused(), "The notification UI does not have focus");
    // FileWriter can reopen this pipe; no XML dump is left on the device or host.
    const xml = await shell("uiautomator dump /proc/self/fd/1 | cat");
    const result = probeRow(xml, title);
    check(result, "Could not identify a unique accessible probe notification row");
    return result;
  };
  const label = (nodes, text) => nodes.find(node => node.text === text);
  const input = nodes => label(nodes, "输入配对码");
  const editor = nodes => nodes.find(node => node.class === "android.widget.EditText" && /remote_input/.test(node["resource-id"]));
  const control = (nodes, id) => nodes.find(node => id.test(node["resource-id"]));
  async function tap(node, duration = 0) {
    check(node, "Expected control was not rendered in the probe notification");
    check(await focused(), "Only touch controls while the notification UI has focus");
    const bounds = /^\[(\d+),(\d+)\]\[(\d+),(\d+)\]$/.exec(node.bounds);
    check(bounds, "Probe control bounds were not available");
    const [left, top, right, bottom] = bounds.slice(1).map(Number);
    check(right > left && bottom > top, "Probe control must be visible");
    const x = Math.round((left + right) / 2), y = Math.round((top + bottom) / 2);
    if (duration) await shell("input", "swipe", x, y, x, y, duration);
    else await shell("input", "tap", x, y);
  }
  async function tapProtectedBody(nodes) {
    await tap(label(nodes, title));
    await sleep(250);
    check(await focused() && !await resumed() && !(await report()).bodyOpens,
      "Tapping the pairing notification body must not leave the notification UI");
  }
  async function openShade() {
    await shell("input", "keyevent", 3);
    shadeOpened = true;
    await shell("cmd", "statusbar", "expand-notifications");
    await sleep(500);
  }
  const cleanup = () => cleaning ??= (async () => {
    if (!ownsInstall) return;
    // A second signal must not interrupt the ownership cleanup. Also attempt
    // uninstall even if the shade cannot be collapsed or installation failed.
    const options = { detached: true, timeout: 1250 };
    const collapse = shadeOpened ? adb(["shell", "cmd", "statusbar", "collapse"], options).catch(() => {}) : null;
    const uninstall = await adb(["uninstall", pkg], options).catch(() => null);
    summary.removed = Boolean(uninstall?.ok && uninstall.stdout.trim() === "Success");
    if (!summary.removed) {
      const packages = await adb(["shell", "pm", "list", "packages", pkg], options).catch(() => null);
      summary.removed = Boolean(packages?.ok && !packages.stdout.split(/\r?\n/).includes("package:" + pkg));
    }
    await collapse;
  })();

  try {
    check(existsSync(apkPath), "Build :app:assembleNativeVerify first");
    const badging = await invoke(join(sdk, "build-tools/36.1.0/aapt2"), ["dump", "badging", apkPath], { signal: abort.signal });
    check(badging.ok && badging.stdout.includes("name='" + pkg + "'") &&
      !/^uses-permission: name='android\.permission\.(INTERNET|ACCESS_NETWORK_STATE)'/m.test(badging.stdout),
    "Probe must have its own identity and no network permission");
    check(await device(["get-state"]) === "device", "Device is not ready");
    const reuse = process.env.SPOOL_REUSE_OWNED_NOTIFICATION_PROBE === "1";
    const packages = await shell("pm", "list", "packages", pkg);
    check(reuse || !packages.split(/\r?\n/).includes("package:" + pkg),
      "Refusing to overwrite an existing verification install; reuse only an install owned by this task");
    const api = await shell("getprop", "ro.build.version.sdk");
    check(/^\d+$/.test(api), "Could not determine Android API level");
    summary.api = Number(api);

    step = "install";
    guard();
    // 不要让普通中断在 Package Manager 提交安装时杀掉 ADB，然后过早卸载。
    // 外层运行器的中断宽限为 5 秒；中断后仍等待安装命令（最多 2 秒），再进入清理。
    ownsInstall = true;
    const install = await adb(["install", ...(reuse ? ["-r"] : []), "--no-incremental", apkPath],
      { detached: true, onInterrupt: abort.signal });
    check(install.ok && install.stdout.includes("Success"), "Probe install failed");
    guard();
    const grant = async () => {
      if (summary.api >= 33) await shell("pm", "grant", pkg, "android.permission.POST_NOTIFICATIONS");
    };
    const startProbe = phase => shell("am", "start", "-W", "-n", pkg + "/" + probe,
      "--es", "probe-token", token, "--es", "probe-phase", phase);

    step = "post probe";
    await grant();
    await shell("am", "force-stop", pkg);
    await startProbe("waiting");
    let initial = await report();
    // Some installers reset the permission after the first launch.
    if (!initial.notificationsEnabled && summary.api >= 33) {
      await grant();
      await shell("am", "force-stop", pkg);
      await startProbe("waiting");
      initial = await report();
    }
    check(initial.status === "shown" && initial.notificationsEnabled, "Probe cannot post notifications");
    await openShade();
    let ui = await row();
    await tapProtectedBody(ui);
    summary.waitingBodyStayed = true;

    step = "inline reply";
    ui = await row();
    if (!input(ui)) {
      const expand = control(ui, /:id\/expand_button$/);
      // Some OEMs expose actions in a notification-specific modal.
      await tap(expand || label(ui, title), expand ? 0 : 1100);
      ui = await row();
    }
    check(input(ui) && label(ui, "停止共享"), "The probe row must offer pairing and stop actions when expanded");
    await tap(input(ui));
    check(editor(await row()), "Pairing action must open the probe's inline editor");
    summary.editorOpened = true;
    for (const digit of "012345") await shell("input", "text", digit);
    ui = await row();
    check(editor(ui)?.text === "012345", "Inline editor must accept consecutive digits and preserve the leading zero");
    check(!(await report()).received, "Code must not be delivered before Send");
    await tap(control(ui, /:id\/remote_input_send$/));
    await sleep(300);
    const received = await report();
    check(received.status === "received" && received.received === 1 && received.length === 6 && received.matches === true,
      "Probe did not receive the exact test code once");
    check(!await resumed() && !received.bodyOpens, "Entering the code must not launch an Activity");
    summary.inlinePayloadMatched = true;

    step = "pairing in progress";
    ui = await row();
    check(label(ui, "正在配对…") && !input(ui), "The probe row must show pairing progress without another reply action");
    await tapProtectedBody(ui);
    summary.pairingBodyStayed = true;

    step = "online navigation";
    await shell("cmd", "statusbar", "collapse");
    await startProbe("online");
    check((await report()).status === "online", "Probe did not advance to the online notification");
    await openShade();
    await tap(label(await row(), title));
    await sleep(300);
    check(await resumed() && (await report()).bodyOpens === 1, "The online notification body must open the app");
    summary.onlineBodyOpenedApp = true;
    summary.passed = true;
  } catch (error) {
    summary.error = interrupted ? "Interrupted" : error.message;
    summary.step = step;
    if (ownsInstall && !interrupted && process.env.SPOOL_NOTIFICATION_PROBE_HOLD === "1") {
      console.log("Notification probe failed:", summary.error, "\nPress Enter to remove the owned probe.");
      await new Promise(resolve => {
        const resume = () => {
          process.stdin.removeListener("data", resume);
          process.stdin.removeListener("end", resume);
          process.stdin.pause();
          releaseHold = null;
          resolve();
        };
        releaseHold = resume;
        process.stdin.once("data", resume);
        process.stdin.once("end", resume);
        process.stdin.resume();
      });
    }
  } finally {
    await cleanup();
    for (const [signal, handler] of Object.entries(handlers)) process.removeListener(signal, handler);
    if (interrupted) {
      summary.error = "Interrupted";
      summary.step = step;
      summary.passed = false;
    }
    if (ownsInstall) writeJson(output, summary);
  }
  if (ownsInstall && !summary.removed) console.error("Owned probe installation needs cleanup");
  if (summary.error) console.error(`Notification probe failed (${step}): ${summary.error}`);
  else if (summary.removed) console.log("Verified real-device notification input without Wi-Fi pairing; probe removed.");
  return interrupted ? (interrupted === "SIGINT" ? 130 : 143) : (summary.passed && summary.removed ? 0 : 1);
}

if (import.meta.main) {
  const args = serialArgs();
  requireRunTmp();
  process.exitCode = await smoke(args);
}
