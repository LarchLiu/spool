// 固定的内存内核刻意与产品 Host 分离。
export const kernelEntries = Object.freeze([
  ['session-projection', 'dsh-session-projection'],
  ['session', 'dsh-session-store'],
  ['llm', 'dsh-llm'],
  ['system-prompt', 'dsh-system-prompt', { includeHarnessIdentity: false, includeRuntimeContext: false }],
  ['tools', 'dsh-tools'],
  ['tool-registry-native', 'dsh-tool-registry-native'],
  ['agent', 'dsh-agent'],
  ['agent-loop', 'dsh-agent-loop'],
  ['deepseek-auth', 'dsh-deepseek-auth'],
  ['llm-deepseek', 'dsh-llm-deepseek-api-key', { apiKeyEnv: 'DEEPSEEK_API_KEY' }],
].map(([id, name, config]) => Object.freeze({ id, name: `@deepseek-ai/${name}`, ...(config ? { config } : {}) })));

export const forbiddenServices = Object.freeze([
  'sessionPersistence', 'sessionProjectionCache', 'sessionTelemetry', 'sessionTitle',
  'credentials', 'deepseekAccount', 'settings', 'mcp', 'jobs', 'subagents',
]);

export function assertMemoryKernel(ctx) {
  for (const name of forbiddenServices) {
    if (ctx.get(name) !== undefined) throw new Error(`DSH ephemeral kernel unexpectedly mounted ${name}`);
  }
  for (const name of ['sessionData', 'sessionProjections', 'sessions', 'llm', 'systemPrompt', 'tools', 'agents', 'agentLoop']) {
    if (ctx.get(name) === undefined) throw new Error(`DSH ephemeral kernel is missing ${name}`);
  }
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
