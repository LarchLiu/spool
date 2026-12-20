// 固定的内存内核刻意与产品 Host 分离。
export const kernelEntries = Object.freeze([
  ['session-projection', 'dsh-session-projection'],
  ['session', 'dsh-session-store'],
  ['system-prompt', 'dsh-system-prompt', { includeHarnessIdentity: false, includeRuntimeContext: false }],
  ['tools', 'dsh-tools'],
  ['tool-registry-native', 'dsh-tool-registry-native'],
  ['agent', 'dsh-agent'],
  ['agent-loop', 'dsh-agent-loop'],
].map(([id, name, config]) => Object.freeze({ id, name: `@deepseek-ai/${name}`, ...(config ? { config } : {}) })));

export const forbiddenServices = Object.freeze([
  'sessionPersistence', 'sessionProjectionCache', 'sessionTelemetry', 'sessionTitle',
  'credentials', 'authorization', 'deepseekAccount', 'deepseekAuth', 'agentDefaultModel', 'settings', 'mcp', 'jobs', 'subagents',
]);

export function assertMemoryKernel(ctx) {
  for (const name of forbiddenServices) {
    if (ctx.get(name) !== undefined) throw new Error(`DSH ephemeral kernel unexpectedly mounted ${name}`);
  }
  for (const name of ['sessionData', 'sessionProjections', 'sessions', 'llm', 'systemPrompt', 'tools', 'agents', 'agentLoop']) {
    if (ctx.get(name) === undefined) throw new Error(`DSH ephemeral kernel is missing ${name}`);
  }
}

// 保留原生 PreparedLlmCall 的全部属性及 controls；只包装单次 stream 的生命周期。
export function memoryLlmService(Service, owner, lifetime) {
  return class MemoryLlm extends Service {
    constructor(ctx) { super(ctx, 'llm'); }
    listModels(provider) { return lifetime.run(() => owner.ctx.llm.listModels(provider)); }
    resolveModelInfo(provider, model, signal) {
      return lifetime.run(() => owner.ctx.llm.resolveModelInfo(provider, model, signal ? AbortSignal.any([signal, lifetime.signal]) : lifetime.signal));
    }
    async prepareCall(config, signal, configure) {
      if (config.provider !== owner.selection.provider || config.model !== owner.selection.model) throw new Error('Ephemeral route changed');
      const linked = signal ? AbortSignal.any([signal, lifetime.signal]) : lifetime.signal;
      const prepared = await lifetime.run(() => owner.ctx.llm.prepareCall(config, linked, configure));
      let streamed = false;
      const descriptors = Object.getOwnPropertyDescriptors(prepared);
      descriptors.stream = { ...descriptors.stream, value: options => {
        if (streamed) throw new Error('Ephemeral prepared call was already consumed');
        streamed = true;
        const iterator = prepared.stream(options)[Symbol.asyncIterator]();
        return (async function* () {
          try {
            while (true) {
              const next = await lifetime.run(() => iterator.next());
              if (next.done) return;
              yield next.value;
            }
          } finally { if (iterator.return) await iterator.return(); }
        })();
      } };
      return Object.freeze(Object.create(Object.getPrototypeOf(prepared), descriptors));
    }
  };
}

export function installIsolation(agentCtx, text) {
  // schema 视图和执行检查都拒绝所有继承及后续注册的工具。
  // 两层限制的释放器都不离开自有作用域，回合无法解除任一层限制。
  agentCtx.tools.restrict({ allow: [] });
  agentCtx.tools.guard(() => 'Tools are unavailable in this ephemeral session.');
  agentCtx.systemPrompt.section({ name: 'spool:ephemeral', order: 0, text, interpolate: false, complete: true });
}

export function assistantText(event) {
  if (event.type !== 'assistant/message') return undefined;
  const message = event.data?.message;
  if (message?.role !== 'assistant' || !Array.isArray(message.content)) throw new Error('Invalid native assistant message');
  // 不将思考、工具调用或夹具文本重新解释为 assistant 输出。
  return message.content.filter(block => block.type === 'text').map(block => {
    if (typeof block.text !== 'string') throw new Error('Invalid native assistant text');
    return block.text;
  }).join('');
}
