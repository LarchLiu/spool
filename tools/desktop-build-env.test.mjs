import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { chmod, mkdir, mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { dirname, join, resolve } from "node:path";
import test from "node:test";
import { requireRunTemp } from "./test-scratch.mjs";

const script = resolve("tools/desktop-build-env.sh");

test("desktop build uses the bundle's macOS minimum without overriding explicit flags or non-Darwin builds", async (t) => {
  const root = await mkdtemp(join(requireRunTemp(), "desktop-build-env-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  await mkdir(join(root, "bin"));
  const fakeGo = join(root, "bin", "go");
  await writeFile(fakeGo, `#!/bin/sh
case "$1:$2" in
  env:CGO_CFLAGS) printf '%s\\n' "\${CGO_CFLAGS:--O2 -g}" ;;
  env:CGO_LDFLAGS) printf '%s\\n' "\${CGO_LDFLAGS:--O2 -g}" ;;
  *) exit 99 ;;
esac
`);
  await chmod(fakeGo, 0o755);
  await writeFile(join(root, "mygo.json"), JSON.stringify({ macos: { minimumSystemVersion: "13.0" } }));
  function build(target, overrides = {}) {
    const { CGO_ENABLED, CGO_CFLAGS, CGO_LDFLAGS, MACOSX_DEPLOYMENT_TARGET, ...env } = process.env;
    const result = spawnSync("sh", [script, target, process.execPath, "-e", `console.log(JSON.stringify([process.env.CGO_ENABLED, process.env.MACOSX_DEPLOYMENT_TARGET, process.env.CGO_CFLAGS, process.env.CGO_LDFLAGS]))`], {
      cwd: root,
      encoding: "utf8",
      env: { ...env, PATH: [join(root, "bin"), dirname(process.execPath), env.PATH].join(":"), ...overrides },
    });
    assert.equal(result.status, 0, result.stderr);
    return JSON.parse(result.stdout);
  }
  const flags = "-O2 -g -mmacosx-version-min=13.0";
  assert.deepEqual(build("darwin/amd64"), ["1", "13.0", flags, flags]);
  assert.deepEqual(build("linux/amd64"), [null, null, null, null]);
  assert.deepEqual(build("darwin/arm64", { CGO_ENABLED: "0" }), ["0", null, null, null]);
  assert.deepEqual(build("darwin/arm64", { MACOSX_DEPLOYMENT_TARGET: "14.0", CGO_CFLAGS: "-O0", CGO_LDFLAGS: "-mmacos-version-min=14.0 -g" }), [
    "1", "14.0", "-O0 -mmacosx-version-min=14.0", "-mmacos-version-min=14.0 -g",
  ]);
});

test("CI runs tooling tests through the shared isolated test target", async () => {
  for (const name of ["build", "release"]) {
    const config = Bun.YAML.parse(await readFile(`.github/workflows/${name}.yml`, "utf8"));
    const testCommands = config.jobs.prepare.steps
      .map((step) => step.run)
      .filter((run) => /^(?:make test-tools|.*bun test tools\/)/m.test(run ?? ""));
    assert.deepEqual(testCommands, ["make test-tools"], name);
  }
});

test("CI packages desktop source with or without the environment helper", async (t) => {
  const root = await mkdtemp(join(requireRunTemp(), "desktop-packaging-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const bin = join(root, "bin");
  await mkdir(bin);
  await writeFile(join(bin, "go"), '#!/bin/sh\nprintf "%s\\n" "$@"\n', { mode: 0o755 });
  const args = ["run", "github.com/egoist/mygo/cmd/mygo@v0.10.0", "build", "-platform", "darwin/arm64", "-skip-build-command", "-sign", "-", "-skip-notarize"];

  for (const hasHelper of [false, true]) {
    const checkout = await mkdtemp(join(root, "source-"));
    if (hasHelper) {
      await mkdir(join(checkout, "tools"));
      await writeFile(join(checkout, "tools", "desktop-build-env.sh"), '#!/bin/sh\nprintf "setup %s\\n" "$1"\nshift\nexec "$@"\n');
    }
    for (const name of ["build", "release"]) {
      const config = Bun.YAML.parse(await readFile(`.github/workflows/${name}.yml`, "utf8"));
      const step = config.jobs.build.steps.find((step) => step.run?.includes("mygo@v0.10.0 build"));
      assert.equal(step?.env?.TARGET_PLATFORM, "${{ matrix.platform }}");
      const result = spawnSync("sh", ["-ec", step.run], {
        cwd: checkout,
        encoding: "utf8",
        env: { ...process.env, PATH: `${bin}:${process.env.PATH}`, TARGET_PLATFORM: "darwin/arm64" },
      });
      assert.equal(result.status, 0, `${name}: ${result.stderr}`);
      const expected = hasHelper ? ["setup darwin/arm64", ...args] : args;
      assert.deepEqual(result.stdout.trimEnd().split("\n"), expected, name);
    }
  }
});
