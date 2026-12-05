import { execFileSync } from "node:child_process";
import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { pathToFileURL } from "node:url";
import { releaseTargets } from "./release-assets.mjs";

export function asrHelperName(platform) {
  return platform === "windows" ? "spool-asr-helper.exe" : "spool-asr-helper";
}

export function buildASRHelper(target, directory, env = process.env) {
  const [GOOS, GOARCH] = target.split(/[-/]/);
  if (!releaseTargets.includes(`${GOOS}-${GOARCH}`)) throw new Error(`Unsupported ASR helper target: ${target}`);
  const output = join(directory, asrHelperName(GOOS));
  mkdirSync(directory, { recursive: true });
  execFileSync("go", ["build", "-trimpath", "-ldflags", "-s -w", "-o", output, "./cmd/asr-helper"], {
    env: { ...env, GOOS, GOARCH, CGO_ENABLED: "0" }, stdio: "inherit",
  });
  return output;
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  let [target, destination] = process.argv.slice(2);
  if (!target || process.argv.length > 4) throw new Error("Usage: bun tools/build-asr-helper.mjs <native|os/arch> [directory]");
  if (target === "native") {
    target = execFileSync("go", ["env", "GOOS", "GOARCH"], { encoding: "utf8" }).trim().split(/\s+/).join("/");
  }
  if (releaseTargets.includes(target.replace("/", "-"))) {
    buildASRHelper(target, destination ?? join("resources", target.replace("/", "-")));
  } else if (destination) {
    // The short CLI remains usable for non-release Go platforms.
    console.log(`Skipping optional ASR helper on ${target}`);
  } else {
    throw new Error(`Unsupported ASR helper target: ${target}`);
  }
}
