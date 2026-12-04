import { expect, test } from "bun:test";
import { mkdtemp, mkdir, readFile, rm, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { setTimeout as sleep } from "node:timers/promises";
import { probeRow } from "./device-notification-smoke.mjs";
import { requireRunTmp } from "./common.mjs";

const row = children => `<node package="com.android.systemui" resource-id="com.android.systemui:id/expandableNotificationRow">${children}</node>`;
const text = value => `<node package="com.android.systemui" text="${value}"/>`;

test("selects controls only from the unique row marked with the probe title", () => {
  const editor = '<node package="com.android.systemui" resource-id="com.android.systemui:id/remote_input_send"/>';
  const probe = row(text("Probe &amp; title") + text("Input") + row(text("Nested private notification") + editor));
  const other = row(text("Unrelated private notification") + text("Input") + editor);
  expect(probeRow(`<hierarchy><node>${other}${row(text("Group summary") + probe + other)}</node></hierarchy>`, "Probe & title")
    .filter(node => node.text).map(node => node.text)).toEqual(["Probe & title", "Input"]);
  expect(probeRow(other, "Probe & title")).toBeNull();
  expect(probeRow(probe + probe, "Probe & title")).toBeNull();
  expect(probeRow(probe.slice(0, -7), "Probe & title")).toBeNull();
});

// Only fake SDK binaries run, and they cannot discover or connect to a device.
for (const { api, stage, signal, exit } of [
  { api: 32, stage: "hold", signal: "SIGINT", exit: 130 },
  { api: 33, stage: "start", signal: "SIGTERM", exit: 143 },
  { api: 33, stage: "install", signal: "SIGTERM", exit: 143 },
]) test(`API ${api}: ${signal} during ${stage} cleans an owned probe exactly once`, async () => {
  requireRunTmp();
  const dir = await mkdtemp(join(process.env.TMPDIR, "fake-notification-"));
  let child, completion;
  try {
    const script = new URL("./device-notification-smoke.mjs", import.meta.url).href;
    const output = join(dir, "report.json"), apkPath = join(dir, "probe.apk");
    const calls = join(dir, "calls");
    await mkdir(join(dir, "platform-tools"));
    await mkdir(join(dir, "build-tools/36.1.0"), { recursive: true });
    await writeFile(apkPath, "");
    await writeFile(join(dir, "build-tools/36.1.0/aapt2"), "#!/bin/sh\nprintf \"package: name='com.cloudgeek.spool.android.nativeverify'\\n\"\n", { mode: 0o700 });
    await writeFile(join(dir, "platform-tools/adb"), `#!/bin/sh
shift 2
printf '%s\\n' "$*" >> "$FAKE_CALLS"
case "$*" in
  get-state) printf 'device\\n' ;;
  'shell pm list packages '*) ;;
  'shell getprop ro.build.version.sdk') printf '%s\\n' "$FAKE_API" ;;
  'install '*)
    if [ "$FAKE_STAGE" = install ]; then sleep 0.4; fi
    printf 'installed\\n' >> "$FAKE_CALLS"
    printf 'Success\\n' ;;
  'shell pm grant '*|'shell am force-stop '*) ;;
  'shell am start '*)
    if [ "$FAKE_API" = 33 ]; then exec "${process.execPath}" -e 'await Bun.sleep(30000)'; fi
    printf 'private device stdout\\n'; printf 'private device stderr\\n' >&2; exit 1 ;;
  'uninstall '*) sleep 0.3; printf 'Success\\n' ;;
  *) exit 90 ;;
esac
`, { mode: 0o700 });
    child = Bun.spawn([process.execPath, "-e", `import { smoke } from ${JSON.stringify(script)};
      process.exitCode = await smoke({ serial: 'fake' }, ${JSON.stringify({ sdk: dir, apkPath, output })});`], {
      stdio: ["pipe", "pipe", "pipe"],
      env: { ...process.env, FAKE_API: String(api), FAKE_CALLS: calls,
        FAKE_STAGE: stage, SPOOL_NOTIFICATION_PROBE_HOLD: stage === "hold" ? "1" : "0" },
    });
    let stdout = "";
    const outputRead = (async () => {
      const decoder = new TextDecoder();
      for await (const chunk of child.stdout) stdout += decoder.decode(chunk, { stream: true });
      return stdout + decoder.decode();
    })();
    completion = Promise.all([child.exited, outputRead, new Response(child.stderr).text()]);
    const waitFor = async predicate => {
      for (let attempt = 0; attempt < 100; attempt++) {
        if (await predicate()) return;
        await sleep(20);
      }
      throw new Error("Fake probe did not reach the expected step");
    };
    const called = async name => (await readFile(calls, "utf8").catch(() => "")).includes(name);
    await waitFor(() => stage === "hold" ? stdout.includes("Press Enter") : called(stage === "start" ? "shell am start " : "install "));
    child.kill(signal);
    await waitFor(() => called("uninstall "));
    child.kill(signal === "SIGINT" ? "SIGTERM" : "SIGINT");
    const [code, log, stderr] = await completion;
    expect(code).toBe(exit);
    const commands = (await readFile(calls, "utf8")).split("\n");
    expect(commands.filter(line => line.includes("pm grant"))).toHaveLength(api >= 33 && stage !== "install" ? 1 : 0);
    expect(commands.filter(line => line.startsWith("uninstall "))).toHaveLength(1);
    expect(commands.indexOf("installed")).toBeGreaterThan(-1);
    expect(commands.indexOf("installed")).toBeLessThan(commands.findIndex(line => line.startsWith("uninstall ")));
    const report = await readFile(output, "utf8");
    expect(JSON.parse(report)).toMatchObject({ api, removed: true, passed: false, error: "Interrupted" });
    expect(report + log + stderr).not.toContain("private device");
  } finally {
    if (child?.exitCode === null) child.kill("SIGTERM");
    await completion;
    await rm(dir, { recursive: true, force: true });
  }
}, 8000);
