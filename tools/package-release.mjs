import { execFileSync } from "node:child_process";
import { readdir, stat } from "node:fs/promises";
import { join } from "node:path";
import { pathToFileURL } from "node:url";
import { releaseVersion } from "./prepare-release.mjs";
import { releaseTargets, installerName, serverArchiveName } from "./release-assets.mjs";
import { asrHelperName } from "./build-asr-helper.mjs";

function verifyMacOSMinimum(directory) {
  const contents = join(directory, "Spool.app", "Contents");
  const minimum = execFileSync("/usr/bin/plutil", ["-extract", "LSMinimumSystemVersion", "raw", "-o", "-", join(contents, "Info.plist")], { encoding: "utf8" }).trim();
  const metadata = execFileSync("xcrun", ["vtool", "-show-build", join(contents, "MacOS", "Spool")], { encoding: "utf8" });
  const versions = [...metadata.matchAll(/^\s*minos\s+(\S+)/gm)].map(([, version]) => version);
  const normalize = (version) => version.replace(/(?:\.0)+$/, "");
  if (!minimum || !versions.length || versions.some((version) => normalize(version) !== normalize(minimum))) {
    throw new Error(`Spool.app Mach-O minos (${versions.join(", ") || "missing"}) does not match Info.plist (${minimum})`);
  }
}

export async function packageRelease(target, env = process.env) {
  if (!releaseTargets.includes(target)) throw new Error(`Unsupported release target: ${target}`);
  const version = releaseVersion(env.RELEASE_TAG);
  const directory = join("build", target);
  const archive = `spool-${version}-${target}.tar.gz`;
  const server = serverArchiveName(version, target);
  const excluded = new Set([archive, installerName(version, target), server, `${server}.sig`, "install.sh", "install.ps1"]);
  const entries = target.startsWith("darwin-") ? ["Spool.app"] :
    (await readdir(directory)).filter((name) => !excluded.has(name) && !name.startsWith("update-") && !name.endsWith(".delta") && !name.endsWith(".rpm") && !name.startsWith("PKGBUILD"));
  if (!entries.includes(target.startsWith("darwin-") ? "Spool.app" : target.startsWith("windows-") ? "Spool.exe" : "spool")) {
    throw new Error(`Missing application payload for ${target}`);
  }
  const platform = target.split("-")[0];
  const helper = join(directory, platform === "darwin" ? "Spool.app/Contents/Resources" : "", asrHelperName(platform));
  const info = await stat(helper).catch(() => null);
  if (!info?.isFile() || (platform !== "windows" && (info.mode & 0o111) === 0)) throw new Error(`Missing executable ASR helper for ${target}`);
  if (platform === "darwin") verifyMacOSMinimum(directory);
  // MyGo omits non-Linux archives without a private key. Package the same
  // installed payload here, leaving all long-lived signing keys out of builds.
  execFileSync("tar", ["-czf", archive, "--", ...entries], {
    cwd: directory, stdio: "inherit",
    env: { ...process.env, COPYFILE_DISABLE: "1", COPY_EXTENDED_ATTRIBUTES_DISABLE: "1" },
  });
  console.log(`Packaged unsigned ${join(directory, archive)}`);
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  await packageRelease(process.argv[2]);
}
