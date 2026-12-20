import { test } from 'bun:test';
import assert from 'node:assert/strict';
import { assistantText, assertMemoryKernel, forbiddenServices, installIsolation, kernelEntries, memoryLlmService } from './kernel.mjs';
import { Lifetime } from './provider.mjs';

test('ephemeral setup denies inherited and later tools and installs a literal complete prompt', () => {
  let allow, guard, prompt;
  installIsolation({ tools: { restrict(value) { allow = value.allow; }, guard(value) { guard = value; } }, systemPrompt: { section(value) { prompt = value; } } }, 'literal {{do_not_interpolate}}');
  assert.deepEqual(allow, []);
  assert.equal(typeof guard({ name: 'later_registered_tool' }), 'string');
  assert.deepEqual(prompt, { name: 'spool:ephemeral', order: 0, text: 'literal {{do_not_interpolate}}', interpolate: false, complete: true });
});

test('only committed native assistant text becomes output', () => {
  assert.equal(assistantText({ type: 'assistant/attempt', data: { message: { role: 'assistant', content: [{ type: 'text', text: 'abandoned' }] } } }), undefined);
  assert.equal(assistantText({ type: 'assistant/message', data: { message: { role: 'assistant', content: [{ type: 'thinking', text: 'private' }, { type: 'tool-call', arguments: 'not output' }, { type: 'text', text: 'actual ' }, { type: 'text', text: 'assistant' }] } } }), 'actual assistant');
  assert.throws(() => assistantText({ type: 'assistant/message', data: { message: { role: 'user', content: [] } } }));
});

test('unexpected persistence and optional services fail closed', () => {
  const required = ['sessionData', 'sessionProjections', 'sessions', 'llm', 'systemPrompt', 'tools', 'agents', 'agentLoop'];
  const ctx = { get(name) { return required.includes(name) ? {} : undefined; } };
  assertMemoryKernel(ctx);
  for (const forbidden of forbiddenServices) {
    assert.throws(() => assertMemoryKernel({ get(name) { return name === forbidden ? {} : ctx.get(name); } }));
  }
  assert.equal(kernelEntries.some(entry => /persistence|cache|telemetry|auto-resume|title|credentials|mcp|subagent/.test(entry.name)), false);
});

test('memory facade forwards prepare controls and consumes the exact native call once', async () => {
  class Service { constructor(ctx, name) { this.ctx = ctx; this.name = name; } }
  const lifetime = new Lifetime();
  let prepares = 0, streams = 0, configured;
  const config = { provider: 'route', model: 'model', reasoningEffort: 'high', temperature: 0.2, maxTokens: 1234, stop: ['end'] };
  const controls = controls => ({ ...controls, maxTokens: 1234 });
  const native = Object.freeze({ config, retryPolicy: { maxRetries: 0 }, context: { contextWindow: 4096 }, inputModalities: ['text'], adapterDefaults: {}, systemPromptUpdate: 'in-history', toolUpdate: 'addition-only', stream(options) {
    streams++;
    assert.equal(options, config);
    return (async function* () { yield { type: 'text', text: 'native' }; })();
  } });
  const owner = { selection: config, ctx: { llm: { async prepareCall(value, signal, configure) { prepares++; assert.equal(value, config); assert.equal(signal.aborted, false); configured = configure; return native; } } } };
  const Facade = memoryLlmService(Service, owner, lifetime);
  const facade = new Facade({});
  const prepared = await facade.prepareCall(config, undefined, controls);
  assert.equal(configured, controls);
  for (const field of ['config', 'retryPolicy', 'context', 'inputModalities', 'adapterDefaults', 'systemPromptUpdate', 'toolUpdate']) assert.equal(prepared[field], native[field]);
  const output = [];
  for await (const chunk of prepared.stream(config)) output.push(chunk);
  assert.deepEqual(output, [{ type: 'text', text: 'native' }]);
  assert.throws(() => prepared.stream(config));
  assert.equal(prepares, 1);
  assert.equal(streams, 1);
  await lifetime.drain();
});
