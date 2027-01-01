// 从真实测试可执行文件发现顶层用例；分片只选择父用例，保留其全部子用例。
import { spawn, spawnSync } from "node:child_process";
import { constants } from "node:os";
import { createInterface } from "node:readline";

function rejectSelectionFlags(args) {
  // Go 同时接受 -test.* 别名；裸 -- 会使追加的筛选标志变成位置参数。
  if (args.some(arg => arg === "--" || /^-{1,2}(?:test\.)?(?:run|skip|list|bench|fuzz|args)(?:=|$)/.test(arg))) {
    throw new Error("Go test sharding cannot be combined with run, skip, list, bench, fuzz or test-binary args");
  }
}

export function parseTestShard(value, args) {
  const match = /^([1-9]\d*)\/([1-9]\d*)$/.exec(value);
  if (!match || !match.slice(1).every(part => Number.isSafeInteger(Number(part))) || Number(match[1]) > Number(match[2]) || Number(match[2]) > 64) {
    throw new Error("Go test shard must be index/count with 1 <= index <= count <= 64");
  }
  // 这些标志会覆盖分片选择、跳过用例或重复运行非测试工作，不能混入分片命令。
  rejectSelectionFlags(args);
  return { index: Number(match[1]) - 1, count: Number(match[2]) };
}

export async function shardTestArgs(packages, args, shard) {
  // go env 同时读取环境与持久配置，不重写 GOFLAGS 或共享工具缓存。
  const flags = spawnSync("go", ["env", "GOFLAGS"], { encoding: "utf8", stdio: ["inherit", "pipe", "inherit"] });
  if (flags.error) { console.error(flags.error.message); return { status: 1 }; }
  if (flags.status !== 0) return { status: flags.status ?? (flags.signal ? 128 + constants.signals[flags.signal] : 1) };
  const tokens = [...flags.stdout.matchAll(/(?:^|\s)(?:'([^']*)'|"([^"]*)"|(\S+))/g)].map(match => match[1] ?? match[2] ?? match[3]);
  try { rejectSelectionFlags(tokens); } catch (error) {
    console.error(`GOFLAGS: ${error.message}`);
    return { status: 2 };
  }
  const names = new Set();
  const knownPackages = new Set(packages);
  const pending = new Map();
  let output = "";
  let malformed = false;
  const child = spawn("go", ["test", "-json", ...packages, ...args, "-json=true", "-list=^(Test|Example|Fuzz)"], {
    stdio: ["inherit", "pipe", "inherit"],
  });
  const lines = createInterface({ input: child.stdout });
  const completed = new Promise(resolve => {
    child.once("error", error => {
      console.error(error.message);
      lines.close();
      child.stdout.destroy();
      resolve(1);
    });
    child.once("close", (code, signal) => resolve(code ?? (signal ? 128 + constants.signals[signal] : 1)));
  });
  const handlers = ["SIGINT", "SIGTERM"].map(signal => {
    const handler = () => child.kill(signal);
    process.on(signal, handler);
    return [signal, handler];
  });
  try {
    for await (const line of lines) {
      let event;
      try { event = JSON.parse(line); } catch { malformed = true; output = (output + line + "\n").slice(-32768); continue; }
      if (typeof event.Output !== "string") continue;
      output = (output + event.Output).slice(-32768);
      if (!knownPackages.has(event.Package)) continue;
      // test2json 可能拆开长行；按包拼接到换行，不能把首段当成完整名称。
      const parts = ((pending.get(event.Package) ?? "") + event.Output).split("\n");
      pending.set(event.Package, parts.pop());
      for (const line of parts) {
        const name = line.replace(/\r$/, "");
        if (/^(?:Test|Example|Fuzz)\S*$/.test(name)) names.add(name);
      }
    }
    const status = await completed;
    if (status !== 0 || malformed) {
      console.error(output);
      return { status: status || 1 };
    }
  } finally {
    lines.close();
    for (const [signal, handler] of handlers) process.removeListener(signal, handler);
  }
  const selected = [...names].sort().filter((_, index) => index % shard.count === shard.index);
  const escaped = selected.map(name => name.replace(/[.*+?^${}()|[\]\\]/g, "\\$&"));
  console.log(`Go test shard ${shard.index + 1}/${shard.count}: ${selected.length}/${names.size} top-level tests`);
  return { status: 0, args: [...args, `-run=^(${escaped.join("|")})$`] };
}
