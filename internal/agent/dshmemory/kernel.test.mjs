import { test } from 'bun:test';
import assert from 'node:assert/strict';
import { assistantText, assertMemoryKernel, forbiddenServices, installIsolation, kernelEntries } from './kernel.mjs';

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
