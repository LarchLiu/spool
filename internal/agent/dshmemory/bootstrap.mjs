import { createRequire } from 'node:module';
import { pathToFileURL } from 'node:url';
import { createInterface } from 'node:readline';
import { randomUUID } from 'node:crypto';
import { writeFile } from 'node:fs/promises';
import { kernelEntries, assertMemoryKernel, installIsolation, assistantText, memoryLlmService } from './kernel.mjs';
import { ProviderOwner, Lifetime, cleanupStep, failure, fixedReasons } from './provider.mjs';

// 独占进程只从固定安装的公开导出解析 native 包；不加载普通 Host。
const [anchor, configPath] = process.argv.slice(2);
const nativeRequire = createRequire(pathToFileURL(anchor));
const load = async name => {
  let url;
  try { url = pathToFileURL(nativeRequire.resolve(name)).href; }
  catch (error) {
    if (error.code !== 'ERR_PACKAGE_PATH_NOT_EXPORTED') throw error;
    // 仅 import 条件的公开 ESM export 仍以固定安装为锚，不绕过 package exports。
    url = import.meta.resolve(name, pathToFileURL(anchor).href);
  }
  return import(url);
};
const output = value => process.stdout.write(`${JSON.stringify(value)}\n`);
const input = createInterface({ input: process.stdin, crlfDelay: Infinity });
const lines = input[Symbol.asyncIterator]();
const lifetime = new Lifetime();
let ctx, owner, handle;
let disposing = false, memoryCleanupError = false;
const cancel = () => {
  lifetime.cancel();
  handle?.agent.cancel({ kind: 'user' });
  input.close();
};
process.on('SIGINT', cancel);
process.on('SIGTERM', cancel);
input.on('line', line => {
  // 独立监听控制帧，初始化／listing／refresh／stream 阶段都可取消。
  try { if (JSON.parse(line).type === 'cancel') cancel(); } catch { /* 正式输入路径负责拒绝。 */ }
});

async function nextInput() {
  const line = await lifetime.run(() => lines.next());
  if (line.done) throw failure(fixedReasons.failed);
  return JSON.parse(line.value);
}
async function main() {
  const init = await nextInput();
  if (!['run', 'preflight', 'catalog'].includes(init.mode)) throw failure(fixedReasons.invalid);
  if (nativeRequire('@deepseek-ai/dsh/package.json').version !== '0.3.0-rc.3') throw failure(fixedReasons.failed);
  owner = new ProviderOwner(load, init, anchor, lifetime, async names => {
    output({ type: 'environment', names });
    const reply = await nextInput();
    if (reply.type !== 'environment') throw failure(fixedReasons.invalid);
    return reply.values;
  });
  await owner.initialize();
  const catalog = await owner.catalog();
  if (init.mode === 'catalog') return { type: 'catalog', catalog };
  if (!catalog.ready) throw failure(catalog.reason);
  const [{ boot }, { SessionDataService, ArraySessionData }, session, llm] = await lifetime.run(() => Promise.all([
    load('@deepseek-ai/dsh-app-boot'), load('@deepseek-ai/dsh-session-data'),
    load('@deepseek-ai/dsh-session'), load('@deepseek-ai/dsh-llm'),
  ]));
  if (typeof boot !== 'function' || typeof ArraySessionData !== 'function' || typeof session.checkSessionLog !== 'function') throw failure(fixedReasons.failed);
  class MemorySessionData extends SessionDataService {
    async createData(header, options) {
      if (options.seed?.length || options.inheritedEventCount || options.parentSource) throw failure(fixedReasons.invalid);
      const log = session.checkSessionLog(header.id, header, [], undefined, 'snapshot');
      return new ArraySessionData(log, this);
    }
    async open() { throw failure(fixedReasons.invalid); }
  }
  await writeFile(configPath, JSON.stringify(kernelEntries), { mode: 0o600, flag: 'wx' });
  // prepare 在任何插件初始化前捕获根 context，部分初始化失败仍独立清理。
  await lifetime.run(() => boot('spool-dsh-ephemeral', configPath, [], async root => {
    ctx = root;
    root.logger.exporter({ levels: { default: 0 }, export: record => { if (disposing && record.type === 'error') memoryCleanupError = true; } });
    await root.plugin(MemorySessionData);
    await root.plugin(memoryLlmService(owner.Service, owner, lifetime));
  }, pathToFileURL(anchor).href));
  assertMemoryKernel(ctx);
  const data = await lifetime.run(() => ctx.sessionData.create(session.SessionId(randomUUID())));
  handle = await lifetime.run(() => ctx.agents.createFromData(data, {
    mode: 'create', agentOptions: owner.selection,
    setup: agentCtx => installIsolation(agentCtx, init.systemPrompt || 'Produce only the requested summary. Do not use tools.'),
  }));
  if (handle.agent.session.readonlyView().inheritedEventCount !== 0) throw failure(fixedReasons.invalid);
  const assembly = await lifetime.run(() => handle.agent.ctx.systemPrompt.assemble({ agent: handle.agent, session: handle.agent.session, scope: handle.agent }));
  if (assembly.tools.length !== 0) throw failure(fixedReasons.invalid);
  output({ type: 'ready', model: catalog.resolved.model, reasoningEffort: catalog.resolved.reasoning_effort || '' });
  const request = await nextInput();
  if (request.type === 'preflight' && init.mode === 'preflight') return { type: 'result', text: '', preflight: true };
  if (request.type !== 'prompt' || init.mode !== 'run' || typeof request.prompt !== 'string') throw failure(fixedReasons.invalid);
  lifetime.signal.throwIfAborted();
  handle.agent.followup(llm.createUserMessage({ content: [{ type: 'text', text: request.prompt }], source: { kind: 'user' } }));
  await lifetime.run(() => handle.agent.whenIdle());
  const events = await lifetime.run(() => data.readEvents());
  const ends = events.filter(event => event.type === 'turn/end');
  if (ends.length !== 1 || ends[0].data.reason.kind !== 'completed') throw failure(fixedReasons.failed);
  const texts = events.map(assistantText).filter(text => text !== undefined && text !== '');
  const text = texts.join('\n\n');
  if (!text) throw failure(fixedReasons.failed);
  // 只转发已提交的原生 assistant 输出，放弃的尝试与工具块不是正文。
  for (let index = 0; index < texts.length; index++) output({ type: 'assistant', text: `${index ? '\n\n' : ''}${texts[index]}` });
  return { type: 'result', text };
}

let result;
try { result = await main(); }
catch (error) { result = { type: 'error', message: error.workflowReason || fixedReasons.failed }; }
finally {
  lifetime.cancel();
  disposing = true;
  // 先终止并等待消费者，再释放两个独立根；任一步失败不跳过其余释放。
  let unverified = false;
  for (const operation of [
    async () => { if (handle) { handle.agent.cancel({ kind: 'user' }); await handle.agent.whenIdle(); await handle.dispose(); } },
    async () => { await ctx?.fiber.dispose(); },
    async () => { await owner?.dispose(); },
    async () => { await lifetime.drain(); },
  ]) {
    try { await cleanupStep(operation, 35000); }
    catch { unverified = true; }
  }
  if (unverified || memoryCleanupError || owner?.cleanupError) result = { type: 'error', message: fixedReasons.cleanup, cleanupUnverified: true };
  input.close();
  // line 分发期间 close 可能被异步迭代器再次 resume；显式关闭自有协议流。
  process.stdin.destroy();
}
output(result);
