import assert from "node:assert/strict";
import { createHash, generateKeyPairSync, sign, verify } from "node:crypto";
import { execFileSync, spawnSync } from "node:child_process";
import { mkdir, mkdtemp, readFile, readdir, rm, symlink, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { gzipSync } from "node:zlib";
import { signRelease } from "./sign-release.mjs";
import { installerName, releaseTargets, serverArchiveName } from "./release-assets.mjs";
import { writeZip } from "./archive.mjs";

const node = spawnSync("sh", ["-c", "command -v node"], { encoding: "utf8" }).stdout?.trim();

const key = generateKeyPairSync("ed25519");
const pub = key.publicKey.export({ format: "der", type: "spki" }).subarray(-32);
const seed = key.privateKey.export({ format: "der", type: "pkcs8" }).subarray(-32);

async function fixture(t) {
  const root = await mkdtemp(join(tmpdir(), "spool-secure-release-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const directory = join(root, "assets");
  await mkdir(directory);
  const notes = join(root, "notes.md");
  await writeFile(notes, "## Fixes\n\n- Secure updates\n");
  const env = {
    RELEASE_TAG: "v1.2.3", GITHUB_REPOSITORY: "owner/spool", RELEASE_NOTES_FILE: notes,
    MYGO_UPDATER_PUBLIC_KEY: pub.toString("base64"),
    MYGO_UPDATER_PRIVATE_KEY: Buffer.concat([seed, pub]).toString("base64"),
  };
  for (const target of releaseTargets) {
    await writeFile(join(directory, serverArchiveName("1.2.3", target)), `server-${target}`);
    await writeFile(join(directory, `spool-1.2.3-${target}.tar.gz`), `archive-${target}`);
    await writeFile(join(directory, installerName("1.2.3", target)), "installer");
  }
  return { root, directory, env };
}

test("only the final signing stage needs the key and signs both archive and metadata", async (t) => {
  const { directory, env } = await fixture(t);
  await assert.rejects(signRelease(directory, { ...env, MYGO_UPDATER_PRIVATE_KEY: "" }), /Configure/);
  assert.equal((await readdir(directory)).length, 18);
  await signRelease(directory, env);
  assert.equal((await readdir(directory)).length, 37);
  for (const target of releaseTargets) {
    const data = await readFile(join(directory, `update-${target}.json`));
    const signature = await readFile(join(directory, `update-${target}.json.sig`));
    assert.ok(verify(null, data, key.publicKey, signature));
    assert.equal(JSON.parse(data).target, target);
    const server = join(directory, serverArchiveName("1.2.3", target));
    assert.ok(verify(null, createHash("sha256").update(await readFile(server)).digest(), key.publicKey, await readFile(`${server}.sig`)));
  }
  const installer = await readFile(join(directory, "install.sh"), "utf8");
  assert.ok(!installer.includes("@PUBLIC_KEY_DER@"));
  assert.ok(!installer.includes("@LINUX_DEPENDENCIES@"));
  assert.ok(!installer.includes("@INSTALL_RUNTIME@"));
  assert.ok(!installer.includes("@BUN_VERSION@"));
  assert.doesNotMatch(installer, /rustup (?:default|toolchain)|sh\.rustup\.rs/);
  assert.doesNotMatch(installer, /spool_gpu_available|spool_configure_rendering|--(?:software|hardware)-rendering/);
  assert.doesNotMatch(installer, /LIBGL_ALWAYS_SOFTWARE|WEBKIT_DISABLE_COMPOSITING_MODE|WEBKIT_SKIA_ENABLE_CPU_RENDERING/);
  assert.ok(!installer.includes(env.MYGO_UPDATER_PRIVATE_KEY));
  assert.match(installer, /openssl pkeyutl -verify/);
});

test("signing rejects injected build output before producing signed metadata", async (t) => {
  const { directory, env } = await fixture(t);
  await writeFile(join(directory, "unexpected-secret"), "not a package");
  await assert.rejects(signRelease(directory, env), /asset set/);
  assert.ok(!(await readdir(directory)).some((name) => name.startsWith("update-")));
});

for (const runtime of ["bun", "node"]) {
test(`installer uses ${runtime} to verify signatures, extract safely, and preserve user data`, { skip: runtime === "node" && !node, timeout: 30000 }, async (t) => {
  // macOS provides LibreSSL on some runners. Use Homebrew's OpenSSL 3 when
  // present; the actual Linux installer intentionally fails closed without it.
  const bin = execFileSync("sh", ["-c", 'command -v openssl'], { encoding: "utf8" }).trim();
  let openssl = bin;
  if (!execFileSync(openssl, ["version"], { encoding: "utf8" }).startsWith("OpenSSL 3.")) {
    for (const path of ["/opt/homebrew/opt/openssl@3/bin/openssl", "/usr/local/opt/openssl@3/bin/openssl"]) {
      const result = spawnSync(path, ["version"], { encoding: "utf8" });
      if (result.status === 0 && result.stdout.startsWith("OpenSSL 3.")) { openssl = path; break; }
    }
  }
  assert.match(execFileSync(openssl, ["version"], { encoding: "utf8" }), /^OpenSSL 3\./, "installer tests require OpenSSL 3");
  const { root, directory, env } = await fixture(t);
  const payload = join(root, "payload");
  await mkdir(payload);
  await writeFile(join(payload, "spool"), "#!/bin/sh\necho new-app\n", { mode: 0o755 });
  await writeFile(join(payload, "spool-asr-helper"), "#!/bin/sh\necho spool-asr-helper/1\n", { mode: 0o755 });
  const archive = join(directory, "spool-1.2.3-linux-amd64.tar.gz");
  execFileSync("tar", ["-czf", archive, "-C", payload, "spool", "spool-asr-helper"]);
  await signRelease(directory, env);
  const home = join(root, "home");
  const app = join(home, ".local", "spool.app");
  await mkdir(app, { recursive: true });
  await mkdir(join(home, ".spool"));
  await writeFile(join(home, ".spool", "settings"), "keep-data");
  await writeFile(join(app, "spool"), "old-app");
  const mocks = join(root, "bin");
  await mkdir(mocks);
  for (const [name, script] of Object.entries({
    uname: '#!/bin/sh\nif [ "$1" = -s ]; then echo Linux; else echo x86_64; fi\n',
    id: "#!/bin/sh\necho 1000\n",
    openssl: `#!/bin/sh\nexec '${openssl}' "$@"\n`,
  })) {
    await writeFile(join(mocks, name), script, { mode: 0o755 });
  }
  for (const name of ["sh", "mkdir", "rmdir", "rm", "mktemp", "tr", "dirname", "cp", "cat", "mv", "ln", "chmod", "unzip"]) {
    const path = execFileSync("sh", ["-c", `command -v ${name}`], { encoding: "utf8" }).trim();
    await symlink(path, join(mocks, name));
  }
  // A closed PATH exercises the selected runtime without reaching host tools.
  await symlink(runtime === "bun" ? process.execPath : node, join(mocks, runtime));
  const run = (input = archive, extraEnv = {}, options = ["--skip-dependencies"]) => spawnSync("/bin/sh", [join(directory, "install.sh"), ...options, input], {
    env: { ...process.env, HOME: home, XDG_DATA_HOME: join(home, ".local/share"), PATH: mocks, CARGO_HOME: join(root, "cargo"), BUN_INSTALL: join(root, "bun"), ...extraEnv }, encoding: "utf8",
  });
  const assertClean = async () => {
    const entries = await readdir(join(home, ".local"));
    assert.ok(entries.every(name => !name.startsWith(".spool")), `installer leaked scratch/lock: ${entries}`);
  };
  const manifestPath = join(directory, "update-linux-amd64.json");
  const signaturePath = `${manifestPath}.sig`;
  const original = await readFile(manifestPath);
  const originalSignature = await readFile(signaturePath);
  await rm(signaturePath);
  let result = run();
  assert.notEqual(result.status, 0);
  assert.equal(await readFile(join(app, "spool"), "utf8"), "old-app");
  await assertClean();
  await writeFile(signaturePath, originalSignature);
  await writeFile(manifestPath, original.toString().replaceAll("1.2.3", "99.0.0"));
  result = run();
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /invalid manifest signature/);
  assert.equal(await readFile(join(app, "spool"), "utf8"), "old-app");
  await writeFile(manifestPath, original);
  const content = await readFile(archive);
  const tampered = Buffer.from(content); tampered[0] ^= 1;
  await writeFile(archive, tampered);
  result = run();
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /invalid archive signature/);
  assert.equal(await readFile(join(app, "spool"), "utf8"), "old-app");
  // Even a genuinely signed archive must not escape the staging directory or
  // introduce links. Exercise extraction separately from signature rejection.
  for (const kind of ["traversal", "symlink"]) {
    const header = Buffer.alloc(512);
    header.write(kind === "traversal" ? "../escaped" : "spool");
    const octal = (offset, width, value) => header.write(value.toString(8).padStart(width - 1, "0") + "\0", offset, width, "ascii");
    octal(100, 8, 0o755); octal(124, 12, kind === "symlink" ? 0 : 3); header.fill(32, 148, 156);
    header[156] = kind === "symlink" ? 50 : 48; if (kind === "symlink") header.write("/bin/sh", 157);
    const checksum = [...header].reduce((sum, byte) => sum + byte, 0); header.write(checksum.toString(8).padStart(6, "0") + "\0 ", 148, 8, "ascii");
    const payload = kind === "symlink" ? Buffer.alloc(0) : Buffer.concat([Buffer.from("bad"), Buffer.alloc(509)]);
    await writeFile(archive, gzipSync(Buffer.concat([header, payload, Buffer.alloc(1024)])));
    const unsafe = await readFile(archive);
    const manifest = { ...JSON.parse(original), size: unsafe.length,
      signature: sign(null, createHash("sha256").update(unsafe).digest(), key.privateKey).toString("base64") };
    const data = Buffer.from(JSON.stringify(manifest));
    await writeFile(manifestPath, data);
    await writeFile(signaturePath, sign(null, data, key.privateKey));
    result = run();
    assert.notEqual(result.status, 0, `${kind} was accepted`);
    assert.match(result.stderr, /unsafe entry in archive/);
    assert.equal(await readFile(join(app, "spool"), "utf8"), "old-app");
    await assert.rejects(readFile(join(home, ".local", "escaped")), { code: "ENOENT" });
  }
  await writeFile(manifestPath, original);
  await writeFile(signaturePath, originalSignature);
  await writeFile(archive, content);
  result = run();
  assert.equal(result.status, 0, result.stderr + result.stdout);
  assert.match(await readFile(join(app, "spool"), "utf8"), /new-app/);
  assert.equal(execFileSync(join(app, "spool-asr-helper"), { encoding: "utf8" }).trim(), "spool-asr-helper/1");
  assert.equal(await readFile(join(home, ".spool", "settings"), "utf8"), "keep-data");

  // The generated desktop entry launches the verified application directly.
  const desktopFile = join(home, ".local/share/applications/spool.desktop");
  const desktop = await readFile(desktopFile, "utf8");
  const exec = desktop.split("\n").find((line) => line.startsWith("Exec="));
  assert.equal(exec, `Exec="${app}/spool"`);
  await assertClean();

  if (runtime === "bun") {
    // No existing runtime: download a versioned fixture through the real fetch,
    // checksum, unzip and installer cleanup paths without accessing the network.
    await rm(join(mocks, "bun"));
    await rm(join(home, ".bun"), { recursive: true, force: true });
    const version = (await readFile(new URL("../.bun-version", import.meta.url), "utf8")).trim();
    const bootstrap = writeZip(new Map([["bun-linux-x64-baseline/bun", Buffer.from(`#!/bin/sh
set -eu
# Real Bun creates caches while running installer scripts. Keep that side
# effect visible even when this fixture delegates to a different host version.
mkdir -p "\${BUN_INSTALL_CACHE_DIR:-$HOME/.bun/install/cache}/@t@" "\${BUN_RUNTIME_TRANSPILER_CACHE_PATH:-$HOME/.cache/bun}"
if [ "$1" = --version ]; then echo '${version}'; else exec '${process.execPath}' "$@"; fi
`)]]));
    const zipPath = join(root, "bun.zip");
    const sumsPath = join(root, "checksums");
    const checksum = createHash("sha256").update(bootstrap).digest("hex");
    await writeFile(zipPath, bootstrap);
    await writeFile(sumsPath, `${checksum}  bun-linux-x64-baseline.zip\n`);
    await writeFile(join(mocks, "curl"), `#!/bin/sh
set -eu
for argument do
  case "$argument" in https://*) url="$argument" ;; esac
  output="$argument"
done
case "$url" in
  'https://github.com/oven-sh/bun/releases/download/bun-v${version}/bun-linux-x64-baseline.zip') cp '${zipPath}' "$output" ;;
  'https://github.com/oven-sh/bun/releases/download/bun-v${version}/SHASUMS256.txt') cp '${sumsPath}' "$output" ;;
  *) exit 79 ;;
esac
`, { mode: 0o755 });
    result = run();
    assert.equal(result.status, 0, result.stderr + result.stdout);
    assert.match(result.stdout, /downloading temporary Bun/);
    await assertClean();
    await assert.rejects(readdir(join(home, ".bun")), { code: "ENOENT" });
    await assert.rejects(readdir(join(home, ".cache")), { code: "ENOENT" });
    await assert.rejects(readFile(join(home, ".bun", "bin", "bun")), { code: "ENOENT" });
    await writeFile(sumsPath, `${"0".repeat(64)}  bun-linux-x64-baseline.zip\n`);
    await writeFile(join(app, "spool"), "old-app");
    result = run();
    assert.notEqual(result.status, 0);
    assert.match(result.stderr, /Bun download checksum mismatch/);
    assert.equal(await readFile(join(app, "spool"), "utf8"), "old-app");
    await assertClean();
    await writeFile(sumsPath, `${checksum}  bun-linux-x64-baseline.zip\n`);
    await writeFile(archive, tampered);
    result = run();
    assert.notEqual(result.status, 0);
    assert.match(result.stderr, /invalid archive signature/);
    assert.equal(await readFile(join(app, "spool"), "utf8"), "old-app");
    await assertClean();
    await writeFile(archive, content);
    await symlink(process.execPath, join(mocks, "bun"));
    await rm(join(mocks, "curl"));
  }

  // Exercise the published, inlined dependency flow without touching the host's
  // package manager. A declined system install must not replace the old app.
  await writeFile(join(app, "spool"), "old-app");
  await writeFile(join(mocks, "apt-get"), '#!/bin/sh\nexit 99\n', { mode: 0o755 });
  const denied = join(root, "authorization-denied");
  await writeFile(join(mocks, "sudo"), `#!/bin/sh\nprintf denied > '${denied}'\nexit 1\n`, { mode: 0o755 });
  // Isolate user tool directories too: the dependency helper prepends them.
  const osRelease = join(root, "os-release");
  await writeFile(osRelease, 'ID=ubuntu\nVERSION_ID="24.04"\n');
  result = run(archive, { spool_os_release_file: osRelease }, []);
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /existing Spool app was not replaced/);
  assert.equal(await readFile(denied, "utf8"), "denied");
  assert.equal(await readFile(join(app, "spool"), "utf8"), "old-app");
  assert.equal(await readFile(join(home, ".spool", "settings"), "utf8"), "keep-data");

  const replacement = join(root, "unsigned.tar.gz");
  await writeFile(join(payload, "spool"), "#!/bin/sh\necho unsigned-app\n");
  execFileSync("tar", ["-czf", replacement, "-C", payload, "spool"]);
  // Replace the caller's path only after OpenSSL really verifies the archive
  // digest, making the old verify-then-reopen race deterministic.
  await writeFile(join(mocks, "openssl"), `#!/bin/sh
set -eu
'${openssl}' "$@" || exit $?
input=''; previous=''
for argument do
  if [ "$previous" = -in ]; then input="$argument"; fi
  previous="$argument"
done
case "$input" in
  */digest)
    case "$SPOOL_TEST_SWAP_MODE" in
      file) cp "$SPOOL_TEST_REPLACEMENT" "$SPOOL_TEST_ARCHIVE.swap" ;;
      symlink) ln -s "$SPOOL_TEST_REPLACEMENT" "$SPOOL_TEST_ARCHIVE.swap" ;;
    esac
    mv -f "$SPOOL_TEST_ARCHIVE.swap" "$SPOOL_TEST_ARCHIVE"
    printf swapped > "$SPOOL_TEST_SWAP_MARKER"
    ;;
esac
`, { mode: 0o755 });
  for (const kind of ["file", "symlink"]) {
    await t.test(`offline archive ${kind} replacement cannot alter verified installed bytes`, async () => {
      await writeFile(archive, content);
      const input = kind === "file" ? archive : join(directory, "offline-link.tar.gz");
      if (kind === "symlink") await symlink(archive, input);
      const marker = join(root, `swapped-${kind}`);
      const result = run(input, {
        SPOOL_TEST_SWAP_MODE: kind, SPOOL_TEST_ARCHIVE: input,
        SPOOL_TEST_REPLACEMENT: replacement, SPOOL_TEST_SWAP_MARKER: marker,
      });
      assert.equal(result.status, 0, result.stderr + result.stdout);
      assert.equal(await readFile(marker, "utf8"), "swapped");
      assert.deepEqual(await readFile(input), await readFile(replacement));
      assert.equal(await readFile(join(app, "spool"), "utf8"), "#!/bin/sh\necho new-app\n");
      assert.equal(await readFile(join(home, ".spool", "settings"), "utf8"), "keep-data");
    });
  }
});
}

test("workflow pins actions, keeps private keys out of builds and uploads assets once", async () => {
  const workflow = await readFile(new URL("../.github/workflows/release.yml", import.meta.url), "utf8");
  const android = await readFile(new URL("../.github/workflows/android.yml", import.meta.url), "utf8");
  for (const use of `${workflow}\n${android}`.matchAll(/uses: (\S+)/g)) assert.match(use[1], /^(?:\.\/\.github\/workflows\/android\.yml|(?:actions\/(?:[\w-]+|cache\/(?:restore|save))|oven-sh\/setup-bun|docker\/(?:setup-buildx|login|build-push)-action)@[a-f0-9]{40})$/);
  const [beforePublish, publish] = workflow.split("\n  publish:\n");
  assert.doesNotMatch(`${beforePublish}\n${android}`, /secrets\.MYGO_UPDATER_PRIVATE_KEY/);
  assert.equal((publish.match(/secrets\.MYGO_UPDATER_PRIVATE_KEY/g) ?? []).length, 1);
  assert.match(beforePublish, /bun tools\/go-test\.mjs -race -v -timeout=20m \.\/\.\.\./);
  assert.equal((publish.match(/gh release upload/g) ?? []).length, 1);
  assert.match(publish, /needs: \[prepare, build, android, smoke, relay\]/);
  for (const name of ["ANDROID_KEYSTORE_BASE64", "ANDROID_KEYSTORE_PASSWORD", "ANDROID_KEY_ALIAS", "ANDROID_KEY_PASSWORD"]) {
    assert.doesNotMatch(`${beforePublish}\n${android}`, new RegExp(`secrets\\.${name}`));
    assert.equal((publish.match(new RegExp(`secrets\\.${name}`, "g")) ?? []).length, 1);
  }
  const verifyAPK = publish.indexOf('"$tools/apksigner" verify');
  assert.ok(verifyAPK >= 0 && verifyAPK < publish.indexOf("name: Generate SHA256SUMS"));
  assert.doesNotMatch(workflow, /RELEASE_BUILD_ONLY|inputs\.publish/);
  assert.doesNotMatch(publish, /^    if:/m);
  for (const runner of ["macos-15-intel", "windows-11-arm", "ubuntu-24.04-arm"]) assert.ok(beforePublish.includes(runner));
  assert.match(beforePublish, /bun tools\/smoke-release.mjs smoke-assets/);
  assert.match(beforePublish.split("\n  smoke:\n")[1], /shell: bash\n        run: bun test tools\/test-scratch\.test\.mjs tools\/smoke-archive\.test\.mjs/);
  assert.match(beforePublish, /bun tools\/package-server.mjs/);
  assert.match(beforePublish, /bun tools\/smoke-server.mjs smoke-assets/);
  assert.doesNotMatch(publish, /sha256sum --check/);
});
