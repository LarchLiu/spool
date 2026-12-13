#!/usr/bin/env bun
// 在 run.sh 所有的临时目录中验证真实 agy；不登录、不复制真实配置、不发送模型 prompt。
import { execFileSync } from "node:child_process";
import { mkdir, realpath } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";

const repository = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");

export function probeEnvironment(source, root) {
  if (!root || !path.isAbsolute(root)) throw new Error("请通过 sh tools/run.sh acp-probe bun tools/acp-probe.mjs 运行");
  const base = path.join(root, "acp-probe");
  const env = {};
  // 只继承进程查找、系统运行库和已由 wrapper 管理的临时路径，不继承凭据或代理。
  for (const key of ["PATH", "SystemRoot", "WINDIR", "COMSPEC", "TMPDIR", "TMP", "TEMP", "GOTMPDIR", "LANG", "LC_ALL"]) {
    if (source[key] !== undefined) env[key] = source[key];
  }
  return Object.assign(env, {
    SPOOL_RUN_ROOT: root,
    HOME: path.join(base, "home"), USERPROFILE: path.join(base, "home"),
    XDG_CONFIG_HOME: path.join(base, "config"), XDG_CACHE_HOME: path.join(base, "cache"),
    XDG_DATA_HOME: path.join(base, "data"), XDG_STATE_HOME: path.join(base, "state"),
    APPDATA: path.join(base, "config"), LOCALAPPDATA: path.join(base, "data"),
    SPOOL_HOME: path.join(base, "spool-home"),
  });
}

export function parseProbeReport(text) {
  const result = JSON.parse(text);
  const accepted = new Set(["authentication_required", "prepared_without_prompt"]);
  if (!result || typeof result !== "object" || !accepted.has(result.status)) {
    throw new Error("ACP 探测未完成或进程清理未确认；未输出私密 stderr");
  }
  return result;
}

export async function main(args = process.argv.slice(2)) {
  if (args[0] === "--help" || args[0] === "-h") {
    console.log("用法：sh tools/run.sh acp-probe bun tools/acp-probe.mjs [agy 可执行文件]");
    return;
  }
  if (args.length > 1) throw new Error("只接受一个 agy 可执行文件参数");
  const root = process.env.SPOOL_RUN_ROOT;
  const env = probeEnvironment(process.env, root);
  const requested = args[0] || process.env.SPOOL_AGY_BIN || "agy";
  const located = path.isAbsolute(requested) ? requested : Bun.which(requested);
  if (!located) throw new Error("找不到 agy 可执行文件；本工具不安装 Agent");
  const binary = await realpath(located);
  await Promise.all([...new Set([env.HOME, env.XDG_CONFIG_HOME, env.XDG_CACHE_HOME, env.XDG_DATA_HOME, env.XDG_STATE_HOME, env.SPOOL_HOME])].map(directory => mkdir(directory, { recursive: true, mode: 0o700 })));
  const cli = cliArgs => execFileSync(binary, cliArgs, { cwd: root, env, encoding: "utf8", timeout: 10_000, maxBuffer: 1024 * 1024, stdio: ["ignore", "pipe", "pipe"] });
  const version = cli(["--version"]).trim();
  const help = cli(["acp", "--help"]);
  // 某些版本的 acp --help 没有输出；仍通过生产 profile 握手验证该命令可启动。
  const flagsAdvertised = ["--disable-telemetry", "--process-per-session"].every(flag => help.includes(flag));
  const executable = path.join(root, process.platform === "win32" ? "acpprobe.exe" : "acpprobe");
  execFileSync("go", ["build", "-o", executable, "./tools/acpprobe"], { cwd: repository, env: process.env, timeout: 120_000, stdio: ["ignore", "pipe", "pipe"] });
  const report = parseProbeReport(execFileSync(executable, ["--binary", binary], { cwd: root, env, timeout: 60_000, encoding: "utf8", maxBuffer: 1024 * 1024, stdio: ["ignore", "pipe", "pipe"] }));
  console.log(JSON.stringify({ cli_version: version, flags_advertised: flagsAdvertised, ...report }, null, 2));
}

if (import.meta.main) main().catch(() => {
  console.error("ACP 探测失败：检查 CLI／协议／隔离条件；未输出可能含私密信息的错误消息或 stderr。");
  process.exitCode = 1;
});
