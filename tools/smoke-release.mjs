import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { chmod, mkdir, readFile, rm, writeFile } from "node:fs/promises";
import { resolve, join } from "node:path";
import { pathToFileURL } from "node:url";
import { releaseVersion } from "./prepare-release.mjs";
import { extractSmokeArchive } from "./smoke-archive.mjs";
import { createScratch, removeScratch } from "./test-scratch.mjs";
import { asrHelperName } from "./build-asr-helper.mjs";

export function verifySmokeReport(result, version, target) {
  assert.deepEqual(result, { version, target, native: true, web: true, chat_webview: true, single_window: true, full_window_chat: true, shared_presentation: true, settings_webview: true, management_bridge: true });
}

export async function smokeRelease(directory, target, env = process.env) {
  const native = `${process.platform === "win32" ? "windows" : process.platform}-${process.arch === "x64" ? "amd64" : process.arch}`;
  assert.equal(target, native, "smoke tests must run on the target OS and architecture");
  const version = releaseVersion(env.RELEASE_TAG);
  const results = resolve("smoke-results");
  await mkdir(results, { recursive: true });
  const report = join(results, "report.json");
  await rm(report, { force: true });
  const app = await createScratch("smoke-package");
  let output = "";
  let timer;
  try {
    extractSmokeArchive(directory, `spool-${version}-${target}.tar.gz`, app);
    const executable = join(app, target.startsWith("darwin-") ? "Spool.app/Contents/MacOS/Spool" : target.startsWith("windows-") ? "Spool.exe" : "spool");
    if (!target.startsWith("windows-")) await chmod(executable, 0o755);
    const platform = target.split("-")[0];
    const helper = join(app, platform === "darwin" ? "Spool.app/Contents/Resources" : "", asrHelperName(platform));
    if (platform === "darwin") execFileSync("codesign", ["--verify", "--deep", "--strict", join(app, "Spool.app")]);
    assert.match(execFileSync(helper, ["--version"], { env, encoding: "utf8", timeout: 10_000 }), /^spool-asr-helper\/\d+\s*$/);
    const child = spawn(executable, ["--release-smoke", report], { env, windowsHide: false, stdio: ["ignore", "pipe", "pipe"] });
    child.stdout.on("data", (data) => { output = (output + data).slice(-256 * 1024); });
    child.stderr.on("data", (data) => { output = (output + data).slice(-256 * 1024); });
    let timedOut = false;
    timer = setTimeout(() => { timedOut = true; child.kill("SIGKILL"); }, 90_000);
    const code = await new Promise((done, reject) => {
      child.once("error", reject);
      child.once("close", done);
    });
    assert.ok(!timedOut, "packaged app timed out");
    assert.equal(code, 0, `packaged app failed: ${output}`);
    const result = JSON.parse(await readFile(report, "utf8"));
    verifySmokeReport(result, version, target);
  } catch (error) {
    output = `${output}\n${error.stack ?? error}\n${error.stderr ?? ""}`.slice(-256 * 1024);
    throw error;
  } finally {
    clearTimeout(timer);
    try {
      await writeFile(join(results, "startup.log"), output);
    } finally {
      await removeScratch(app);
    }
  }
  console.log(`PASS ${target}: single native window, SQLite, Web health, full-window chat rendering/authentication/settings navigation, WebView management, isolated native bridge, shared theme/language and clean exit (${version})`);
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  await smokeRelease(process.argv[2], process.argv[3]);
}
