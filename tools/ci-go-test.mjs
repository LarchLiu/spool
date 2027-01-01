#!/usr/bin/env bun
// 按真实包列表拆分 CI 检查，复用现有测试结果与耗时报告。
import { spawn, spawnSync } from "node:child_process";
import { constants } from "node:os";
import { fileURLToPath } from "node:url";

const workspace = "spool/internal/workspace";
const exitStatus = (code, signal) => code ?? (signal ? 128 + constants.signals[signal] : 1);

async function check(mode, group, args) {
  if (!["test", "vet"].includes(mode)) {
    console.error("Usage: bun tools/ci-go-test.mjs <test|vet> <workspace|remaining> [Go flags...]");
    return 2;
  }
  if (!["workspace", "remaining"].includes(group)) {
    console.error(`Unknown Go check group: ${group ?? "(missing)"}`);
    return 2;
  }

  let shard;
  let shardTestArgs;
  if (process.env.GO_TEST_SHARD) {
    if (mode !== "test" || group !== "workspace") {
      console.error("Go test sharding is only supported for workspace tests");
      return 2;
    }
    const sharding = await import("./ci-go-shard.mjs");
    shardTestArgs = sharding.shardTestArgs;
    try { shard = sharding.parseTestShard(process.env.GO_TEST_SHARD, args); } catch (error) {
      console.error(error.message);
      return 2;
    }
  }

  const listed = spawnSync("go", ["list", "./...", "spool/sdk/acp/..."], {
    encoding: "utf8", stdio: ["inherit", "pipe", "inherit"],
  });
  if (listed.error) {
    console.error(listed.error.message);
    return 1;
  }
  if (listed.status !== 0) return exitStatus(listed.status, listed.signal);
  const packages = [...new Set(listed.stdout.trim().split(/\s+/).filter(Boolean))]
    .filter((pkg) => (pkg === workspace || pkg.startsWith(workspace + "/")) === (group === "workspace"));
  if (packages.length === 0) {
    console.error(`No Go packages found for group: ${group}`);
    return 1;
  }

  if (shard) {
    const result = await shardTestArgs(packages, args, shard);
    if (result.status !== 0) return result.status;
    args = result.args;
  }

  // go test 允许包名之后出现标志。保留 argv（包括看起来像 -args 的标志值），
  // 并确保包名始终位于测试可执行文件参数之前。
  const goArgs = mode === "test" ? [...packages, ...args] : [...args, ...packages];
  const command = mode === "test" ? process.execPath : "go";
  const commandArgs = mode === "test"
    ? [fileURLToPath(new URL("./go-test.mjs", import.meta.url)), ...goArgs]
    : ["vet", ...goArgs];
  const child = spawn(command, commandArgs, { stdio: "inherit" });
  const handlers = ["SIGINT", "SIGTERM"].map((signal) => {
    const handler = () => child.kill(signal);
    process.on(signal, handler);
    return [signal, handler];
  });
  try {
    return await new Promise((resolve) => {
      child.once("error", (error) => {
        console.error(error.message);
        resolve(1);
      });
      child.once("close", (code, signal) => resolve(exitStatus(code, signal)));
    });
  } finally {
    for (const [signal, handler] of handlers) process.removeListener(signal, handler);
  }
}

if (import.meta.main) {
  const [mode, group, ...args] = process.argv.slice(2);
  process.exitCode = await check(mode, group, args);
}
