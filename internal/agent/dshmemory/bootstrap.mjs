import { createRequire } from 'node:module';
import { pathToFileURL } from 'node:url';
import { createInterface } from 'node:readline';
import { randomUUID } from 'node:crypto';
import { writeFile } from 'node:fs/promises';
import { kernelEntries, assertMemoryKernel, installIsolation, assistantText } from './kernel.mjs';

// 仅从此可执行文件的安装位置解析有公开契约的包导出。
// 不支持未公开依赖图的打包安装。
const [anchor, configPath] = process.argv.slice(2);
const nativeRequire = createRequire(pathToFileURL(anchor));
const load = async name => import(pathToFileURL(nativeRequire.resolve(name)).href);
const output = value => process.stdout.write(`${JSON.stringify(value)}\n`);
const input = createInterface({ input: process.stdin, crlfDelay: Infinity });
const lines = input[Symbol.asyncIterator]();
let ctx, handle;
let canceled = false;
const cancel = () => {
  canceled = true;
  handle?.agent.cancel({ kind: 'user' });
};
process.on('SIGINT', cancel);
process.on('SIGTERM', cancel);

async function main() {
  const first = await lines.next();
  if (first.done) throw new Error('Missing ephemeral initialization');
  const init = JSON.parse(first.value);
  if (init.provider !== 'deepseek-official') throw new Error('Unsupported ephemeral provider route');
  const [{ boot }, { SessionDataService, ArraySessionData }, session, llm] = await Promise.all([
    load('@deepseek-ai/dsh-app-boot'), load('@deepseek-ai/dsh-session-data'),
    load('@deepseek-ai/dsh-session'), load('@deepseek-ai/dsh-llm'),
  ]);
  if (typeof boot !== 'function' || typeof ArraySessionData !== 'function' || typeof session.checkSessionLog !== 'function') {
    throw new Error('Unsupported DSH public memory interfaces');
  }
  // 公开包导出的元数据用于确认安装版本，不猜测
  // 上游打包产物内部的路径。
  const dshManifest = nativeRequire('@deepseek-ai/dsh/package.json');
  if (dshManifest.version !== '0.3.0-rc.3') throw new Error('Unverified DSH memory-kernel version');
  class MemorySessionData extends SessionDataService {
    async createData(header, options) {
      if (options.seed?.length || options.inheritedEventCount || options.parentSource) throw new Error('Ephemeral data must be fresh');
      const log = session.checkSessionLog(header.id, header, [], undefined, 'snapshot');
      return new ArraySessionData(log, this);
    }
    async open() { throw new Error('Ephemeral sessions cannot resume'); }
  }
  await writeFile(configPath, JSON.stringify(kernelEntries), { mode: 0o600, flag: 'wx' });
  ctx = await boot('spool-dsh-ephemeral', configPath, [], async root => {
    await root.plugin(MemorySessionData);
  }, pathToFileURL(anchor).href);
  assertMemoryKernel(ctx);
  const models = await ctx.llm.listModels(init.provider);
  const selected = init.model ? models.find(model => model.id === init.model) : models[0];
  if (!selected) throw new Error('DSH ephemeral model is absent from the native catalog');
  const selection = { provider: init.provider, model: selected.id, ...(init.reasoningEffort ? { reasoningEffort: init.reasoningEffort } : {}) };
  if (init.reasoningEffort) {
    const info = await ctx.llm.resolveModelInfo(selection.provider, selection.model);
    if (!info.reasoning?.efforts?.some(effort => effort.id === init.reasoningEffort)) throw new Error('DSH ephemeral reasoning effort is unavailable');
  }
  const data = await ctx.sessionData.create(session.SessionId(randomUUID()));
  handle = await ctx.agents.createFromData(data, {
    mode: 'create', agentOptions: selection,
    setup: agentCtx => installIsolation(agentCtx, init.systemPrompt || 'Produce only the requested summary. Do not use tools.'),
  });
  if (handle.agent.session.readonlyView().inheritedEventCount !== 0) throw new Error('Ephemeral session inherited history');
  const assembly = await handle.agent.ctx.systemPrompt.assemble({ agent: handle.agent, session: handle.agent.session, scope: handle.agent });
  if (assembly.tools.length !== 0) throw new Error('Ephemeral tools were not denied');
  output({ type: 'ready', model: JSON.stringify([selection.provider, selection.model]), reasoningEffort: selection.reasoningEffort || '' });
  const next = await lines.next();
  if (next.done) throw new Error('Ephemeral input closed before authorization');
  const request = JSON.parse(next.value);
  if (request.type === 'preflight') return { type: 'result', text: '', preflight: true };
  if (request.type !== 'prompt' || typeof request.prompt !== 'string' || canceled) throw new Error('Invalid or canceled ephemeral input');
  handle.agent.followup(llm.createUserMessage({ content: [{ type: 'text', text: request.prompt }], source: { kind: 'user' } }));
  await handle.agent.whenIdle();
  if (canceled) throw new Error('Ephemeral session canceled');
  const events = await data.readEvents();
  const ends = events.filter(event => event.type === 'turn/end');
  if (ends.length !== 1 || ends[0].data.reason.kind !== 'completed') throw new Error('Native ephemeral turn did not complete');
  const texts = events.map(assistantText).filter(text => text !== undefined && text !== '');
  const text = texts.join('\n\n');
  if (!text) throw new Error('Native ephemeral turn returned no assistant text');
  // 只转发最终已提交的原生 assistant 输出；已放弃的流式尝试
  // 和工具调用参数块绝不转成摘要。
  for (let index = 0; index < texts.length; index++) output({ type: 'assistant', text: `${index ? '\n\n' : ''}${texts[index]}` });
  return { type: 'result', text };
}

let result;
try {
  result = await main();
} catch {
  // 不公开上游异常，避免泄露输入内容或凭据。
  result = { type: 'error', message: 'DSH ephemeral initialization or native execution failed' };
} finally {
  try { await handle?.dispose(); await ctx?.fiber.dispose(); }
  catch { result = { type: 'error', message: 'DSH ephemeral native cleanup failed' }; }
  input.close();
}
output(result);
