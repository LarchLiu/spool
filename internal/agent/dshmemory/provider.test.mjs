import { test } from 'bun:test';
import assert from 'node:assert/strict';
import { mkdtemp, mkdir, writeFile, readFile, rm } from 'node:fs/promises';
import { join, dirname } from 'node:path';
import { fileURLToPath } from 'node:url';
import { spawn } from 'node:child_process';
import { createServer } from 'node:http';
import { createInterface } from 'node:readline';
import { Lifetime, cleanupStep, fixedReasons, resolveSettings, credentialEnvironmentName, fingerprint, configOptions } from './provider.mjs';

const defaults = { provider: 'route', model: 'second', reasoningEffort: 'high' };
test('native default selection is complete and every supplied setting is checked', () => {
  assert.deepEqual(resolveSettings({}, defaults), defaults);
  assert.deepEqual(resolveSettings({ model: '["other","first"]' }, defaults), { provider: 'other', model: 'first' });
  assert.deepEqual(resolveSettings({ reasoning_effort: '' }, defaults), { provider: 'route', model: 'second' });
  for (const settings of [{ permission: 'read-only' }, { unknown: '' }, { model: null }, { model: '[]' }, { model: '[null,"id"]' }, { reasoning_effort: false }]) assert.throws(() => resolveSettings(settings, defaults));
});
test('private environment channel cannot override runtime or storage fences', () => {
  for (const name of ['HOME', 'DSH_HOME', 'NODE_OPTIONS', 'PATH', 'SPOOL_HOME', 'TMPDIR', 'https_proxy', 'GIT_SSH_COMMAND', 'PYTHONPATH', 'DEEPSEEK_BASE_URL', 'INVALID-NAME']) assert.equal(credentialEnvironmentName(name), false, name);
  assert.equal(credentialEnvironmentName('SELECTED_API_KEY'), true);
});
test('fingerprint binds full resolved selection and endpoint without token material', () => {
  const entries = [{ name: 'provider', config: { baseURL: 'https://example.invalid', headers: { Authorization: 'token-one' } } }];
  const selection = { model: '["route","second"]', reasoning_effort: 'high' };
  const first = fingerprint('stable-scope', entries, selection);
  entries[0].config.headers.Authorization = 'token-two';
  assert.equal(fingerprint('stable-scope', entries, selection), first);
  assert.notEqual(fingerprint('stable-scope', entries, { ...selection, reasoning_effort: 'low' }), first);
  entries[0].config.baseURL = 'https://changed.invalid';
  assert.notEqual(fingerprint('stable-scope', entries, selection), first);
});
test('candidate choices remain available when selected route has no credentials', () => {
  const options = configOptions([{ id: 'route', name: 'Route', models: [{ id: 'first', name: 'First' }, { id: 'second', name: 'Second' }] }], defaults, { reasoning: { efforts: [{ id: 'high', name: 'High' }] } });
  assert.equal(options[0].options.length, 2);
  assert.equal(options.some(option => option.category === 'permission'), false);
});
test('cancellation stops waiting but cleanup still waits for native in-flight work', async () => {
  const lifetime = new Lifetime();
  let release;
  const work = new Promise(resolve => { release = resolve; });
  const running = lifetime.run(() => work);
  lifetime.cancel();
  await assert.rejects(running);
  let drained = false;
  const draining = lifetime.drain().then(() => { drained = true; });
  await Promise.resolve();
  assert.equal(drained, false);
  release();
  await draining;
  assert.equal(lifetime.pending.size, 0);
});
test('hung cleanup remains an identifiable fixed reason', async () => {
  await assert.rejects(cleanupStep(() => new Promise(() => {}), 5), error => error.workflowReason === fixedReasons.cleanup);
});

// 轻量 installed 路径不编译 Go，仍执行生产 bootstrap 和公开 rc.3 包。
async function nativeCatalog(node, anchor, root, init, values) {
  const fence = join(root, 'no-storage');
  const child = spawn(node, ['--experimental-import-meta-resolve', join(dirname(fileURLToPath(import.meta.url)), 'bootstrap.mjs'), anchor, join(root, 'kernel.yml')], {
    cwd: root, detached: true, stdio: ['pipe', 'pipe', 'ignore'],
    env: { HOME: join(fence, 'home'), DSH_HOME: join(fence, 'dsh'), XDG_CONFIG_HOME: join(fence, 'xdg'), XDG_CACHE_HOME: join(fence, 'cache'), XDG_DATA_HOME: join(fence, 'data'), TMPDIR: root, PATH: process.env.PATH, NARB_DISABLE_NATIVE_CACHE: '1', NARB_DISABLE_LOCAL_BUILD: '1', DEEPSEEK_BASE_URL: init.baseURL },
  });
  const exited = new Promise(resolve => child.once('close', code => resolve(code)));
  const lines = createInterface({ input: child.stdout });
  let timer;
  const environmentNames = [];
  try {
    child.stdin.write(JSON.stringify({ ...init, mode: 'catalog', source: 'private-fixture', scope: 'stable-fixture-scope', cwd: root, settings: init.settings || {} }) + '\n');
    const result = await Promise.race([(async () => {
      for await (const line of lines) {
        const frame = JSON.parse(line);
        if (frame.type === 'environment') {
          environmentNames.push(...frame.names);
          child.stdin.write(JSON.stringify({ type: 'environment', values: Object.fromEntries(frame.names.filter(name => Object.hasOwn(values, name)).map(name => [name, values[name]])) }) + '\n');
        } else if (frame.type === 'catalog' || frame.type === 'error') return frame;
      }
      throw new Error('Native bootstrap ended without a final frame');
    })(), new Promise((_, reject) => { timer = setTimeout(() => reject(new Error('Native fixture timeout')), 12000); })]);
    await exited;
    return { ...result, environmentNames };
  } finally {
    clearTimeout(timer); lines.close();
    if (child.exitCode === null) { try { process.kill(-child.pid, 'SIGKILL'); } catch (error) { if (error.code !== 'ESRCH') throw error; } }
    await exited;
  }
}

test.skipIf(!process.env.SPOOL_DSH_TEST_BIN)('installed provider owner supports private environment/ref/account catalogs and stable generations', async () => {
  const launcher = await readFile(process.env.SPOOL_DSH_TEST_BIN, 'utf8');
  const match = launcher.match(/^exec "([^"\n]+)" "([^"\n]+)" "\$@"$/m);
  assert.ok(match);
  const root = await mkdtemp(join(process.env.TMPDIR, 'dsh-provider-fixture-'));
  let server;
  try {
    await writeFile(join(root, 'no-storage'), '', { mode: 0o400 });
    const home = join(root, 'private-home');
    const profile = join(home, 'profiles', 'web');
    await mkdir(profile, { recursive: true, mode: 0o700 });
    await writeFile(join(profile, 'package.json'), JSON.stringify({ private: true, dsh: { profile: { bundles: ['@deepseek-ai/dsh-base'] } } }), { mode: 0o600 });
    let listings = 0;
    server = createServer((request, response) => {
      listings++;
      assert.ok(request.url.endsWith('/models'));
      response.setHeader('Content-Type', 'application/json');
      response.end(JSON.stringify({ data: [{ id: 'deepseek-flash', object: 'model', api_capabilities: { anthropic_messages: {} } }] }));
    });
    await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
    const baseURL = `http://127.0.0.1:${server.address().port}`;
    const patchPath = join(profile, 'cordis.patch.yml');
    const patches = [
      { id: 'agent-default-model', config: { provider: 'fixture-route', model: 'second' } },
      { id: 'llm-pi-ai', config: { providers: { 'fixture-route': { apiKeyEnv: 'SELECTED_API_KEY', api: 'anthropic-messages', baseURL, models: [{ id: 'first' }, { id: 'second' }] } } } },
    ];
    await writeFile(patchPath, JSON.stringify(patches), { mode: 0o600 });
    const init = { home, baseURL };
    const missing = await nativeCatalog(match[1], match[2], root, init, {});
    assert.equal(missing.type, 'catalog');
    assert.equal(missing.catalog.ready, false);
    assert.equal(missing.catalog.config_options[0].options.filter(choice => JSON.parse(choice.value)[0] === 'fixture-route').length, 2);
    const ready = await nativeCatalog(match[1], match[2], root, init, { SELECTED_API_KEY: 'fixture-key' });
    assert.equal(ready.type, 'catalog');
    assert.equal(ready.catalog.ready, true);
    assert.equal(ready.catalog.resolved.model, '["fixture-route","second"]');
    const changed = await nativeCatalog(match[1], match[2], root, { ...init, settings: { model: '["fixture-route","first"]' } }, { SELECTED_API_KEY: 'fixture-key' });
    assert.equal(changed.type, 'catalog');
    assert.equal(changed.catalog.scope, ready.catalog.scope);
    assert.equal(changed.catalog.source_fingerprint, ready.catalog.source_fingerprint);
    assert.notEqual(changed.catalog.fingerprint, ready.catalog.fingerprint);
    const credentialsPath = join(home, '.credentials.yaml');
    const credential = JSON.stringify({ version: 1, refs: { SELECTED_API_KEY: 'fixture-key' } });
    await writeFile(credentialsPath, credential, { mode: 0o600 });
    const stored = await nativeCatalog(match[1], match[2], root, init, {});
    assert.equal(stored.type, 'catalog');
    assert.equal(stored.catalog.ready, true);
    assert.equal(stored.catalog.fingerprint, ready.catalog.fingerprint);
    assert.equal(stored.catalog.source_fingerprint, ready.catalog.source_fingerprint);
    assert.equal(await readFile(credentialsPath, 'utf8'), credential);
    const legacy = 'SELECTED_API_KEY: do-not-migrate\n';
    await writeFile(credentialsPath, legacy, { mode: 0o600 });
    assert.equal((await nativeCatalog(match[1], match[2], root, init, {})).type, 'error');
    assert.equal(await readFile(credentialsPath, 'utf8'), legacy);
    assert.equal(listings, 0);
    // account 原生 issuer／destination 检查只访问同一个私有回环服务。
    await writeFile(credentialsPath, JSON.stringify({ version: 1, records: { 'deepseek-account-platform/default': { kind: 'grant', payload: { version: 1, token: 'fixture-account-token', issuer: baseURL } } } }), { mode: 0o600 });
    await writeFile(patchPath, JSON.stringify([
      { id: 'agent-default-model', config: { provider: 'deepseek-account', model: 'deepseek-flash' } },
      { id: 'deepseek-account', config: { platformOrigin: baseURL, harnessOrigin: baseURL, inferenceOrigin: baseURL, allowLoopbackHttp: true } },
      { id: 'llm-deepseek-account', config: { baseURL } },
    ]), { mode: 0o600 });
    const account = await nativeCatalog(match[1], match[2], root, init, {});
    assert.equal(account.type, 'catalog');
    assert.equal(account.catalog.ready, true, JSON.stringify(account.catalog));
    assert.ok(listings > 0);
  } finally {
    if (server) await new Promise(resolve => server.close(resolve));
    await rm(root, { recursive: true, force: true });
  }
}, 30000);

async function withNativeFixture(operation) {
  const launcher = await readFile(process.env.SPOOL_DSH_TEST_BIN, 'utf8');
  const match = launcher.match(/^exec "([^"\n]+)" "([^"\n]+)" "\$@"$/m);
  assert.ok(match);
  const root = await mkdtemp(join(process.env.TMPDIR, 'dsh-provider-fixture-'));
  try {
    await writeFile(join(root, 'no-storage'), '', { mode: 0o400 });
    const home = join(root, 'private-home'), profile = join(home, 'profiles', 'web');
    await mkdir(profile, { recursive: true, mode: 0o700 });
    await writeFile(join(profile, 'package.json'), JSON.stringify({ private: true, dsh: { profile: { bundles: ['@deepseek-ai/dsh-base'] } } }), { mode: 0o600 });
    await operation({ root, home, profile, catalog: (init = {}, values = {}) => nativeCatalog(match[1], match[2], root, { home, ...init }, values) });
  } finally { await rm(root, { recursive: true, force: true }); }
}

test.skipIf(!process.env.SPOOL_DSH_TEST_BIN)('installed global profile patch overrides the profile without mutating either layer', async () => {
  await withNativeFixture(async ({ home, profile, catalog }) => {
    const patchPath = join(profile, 'cordis.patch.yml'), globalPath = join(home, 'cordis.patch.yml');
    const patch = JSON.stringify([
      { id: 'agent-default-model', config: { provider: 'global-route', model: 'first' } },
      { id: 'llm-pi-ai', config: { providers: { 'global-route': { apiKeyEnv: 'PROFILE_API_KEY', api: 'anthropic-messages', baseURL: 'http://127.0.0.1:1', models: [{ id: 'first' }, { id: 'second' }] } } } },
    ]);
    const global = JSON.stringify([
      { id: 'agent-default-model', config: { provider: 'global-route', model: 'second' } },
      { id: 'llm-pi-ai', config: { providers: { 'global-route': { apiKeyEnv: 'GLOBAL_API_KEY', api: 'anthropic-messages', baseURL: 'http://127.0.0.1:1', models: [{ id: 'first' }, { id: 'second' }] } } } },
    ]);
    await writeFile(patchPath, patch, { mode: 0o600 });
    await writeFile(globalPath, global, { mode: 0o600 });
    const ready = await catalog({}, { GLOBAL_API_KEY: 'global-secret', PROFILE_API_KEY: 'wrong-secret' });
    assert.equal(ready.type, 'catalog', JSON.stringify(ready));
    assert.equal(ready.catalog.ready, true);
    assert.equal(ready.catalog.resolved.model, '["global-route","second"]');
    assert.ok(ready.environmentNames.includes('GLOBAL_API_KEY'));
    assert.equal(ready.environmentNames.includes('PROFILE_API_KEY'), false);
    assert.equal(await readFile(patchPath, 'utf8'), patch);
    assert.equal(await readFile(globalPath, 'utf8'), global);
    assert.equal(JSON.stringify(ready.catalog).includes('global-secret'), false);
    const selected = await catalog({ settings: { model: '["global-route","first"]' } }, { GLOBAL_API_KEY: 'global-secret' });
    assert.equal(selected.catalog.source_fingerprint, ready.catalog.source_fingerprint);
    assert.notEqual(selected.catalog.fingerprint, ready.catalog.fingerprint);
    await writeFile(globalPath, JSON.stringify([
      { id: 'agent-default-model', config: { provider: 'global-route', model: 'second' } },
      { id: 'llm-pi-ai', config: { providers: { 'global-route': { apiKeyEnv: 'GLOBAL_API_KEY', api: 'anthropic-messages', baseURL: 'http://127.0.0.1:1', models: [{ id: 'first' }, { id: 'second' }, { id: 'third' }] } } } },
    ]), { mode: 0o600 });
    const schemaChanged = await catalog({}, { GLOBAL_API_KEY: 'global-secret' });
    assert.equal(schemaChanged.catalog.resolved.model, ready.catalog.resolved.model);
    assert.notEqual(schemaChanged.catalog.source_fingerprint, ready.catalog.source_fingerprint);
    const obsolete = await catalog({ expected: ready.catalog.fingerprint }, { GLOBAL_API_KEY: 'global-secret' });
    assert.equal(obsolete.type, 'error');
    assert.equal(obsolete.message, fixedReasons.changed);
  });
}, 30000);

test.skipIf(!process.env.SPOOL_DSH_TEST_BIN)('installed builtin authorization requests only native selected-provider references and supports env files', async () => {
  await withNativeFixture(async ({ root, home, profile, catalog }) => {
    await writeFile(join(profile, 'cordis.patch.yml'), JSON.stringify([
      { id: 'agent-default-model', config: { provider: 'openai', model: 'second', reasoningEffort: 'high' } },
      { id: 'llm-pi-ai', config: { providers: {
        openai: { api: 'anthropic-messages', baseURL: 'http://127.0.0.1:1', models: [{ id: 'first', reasoningEfforts: { high: 'high', off: 'off' } }, { id: 'second', reasoningEfforts: { high: 'high', off: 'off' } }] },
        anthropic: { api: 'anthropic-messages', baseURL: 'http://127.0.0.1:1', models: [{ id: 'unselected' }] },
      } } },
    ]), { mode: 0o600 });
    const missing = await catalog();
    assert.equal(missing.type, 'catalog', JSON.stringify(missing));
    assert.equal(missing.catalog.ready, false);
    assert.equal(missing.catalog.reason, fixedReasons.missing);
    assert.deepEqual(missing.environmentNames, ['OPENAI_API_KEY']);
    const ready = await catalog({}, { OPENAI_API_KEY: 'builtin-secret', ANTHROPIC_API_KEY: 'unselected-secret' });
    assert.equal(ready.type, 'catalog', JSON.stringify(ready));
    assert.equal(ready.catalog.ready, true, JSON.stringify(ready.catalog));
    assert.equal(ready.catalog.source_fingerprint, missing.catalog.source_fingerprint);
    assert.equal(ready.catalog.fingerprint, missing.catalog.fingerprint);
    assert.equal(JSON.stringify(ready.catalog).includes('builtin-secret'), false);
    assert.equal(JSON.stringify(ready.catalog).includes('unselected-secret'), false);
    const effort = await catalog({ settings: { reasoning_effort: 'off' } }, { OPENAI_API_KEY: 'builtin-secret' });
    assert.equal(effort.catalog.source_fingerprint, ready.catalog.source_fingerprint);
    assert.notEqual(effort.catalog.fingerprint, ready.catalog.fingerprint);
    await writeFile(join(home, '.env'), 'OPENAI_API_KEY=home-secret\n', { mode: 0o600 });
    const userEnv = await catalog();
    assert.equal(userEnv.catalog.ready, true);
    assert.equal(userEnv.catalog.source_fingerprint, ready.catalog.source_fingerprint);
    assert.equal(userEnv.catalog.fingerprint, ready.catalog.fingerprint);
    await writeFile(join(root, '.env'), 'OPENAI_API_KEY=project-secret\n', { mode: 0o600 });
    const projectEnv = await catalog();
    assert.equal(projectEnv.catalog.ready, true);
    assert.equal(projectEnv.catalog.source_fingerprint, ready.catalog.source_fingerprint);
    assert.equal(projectEnv.catalog.fingerprint, ready.catalog.fingerprint);
  });
}, 30000);

test.skipIf(!process.env.SPOOL_DSH_TEST_BIN)('installed source and execution generations bind effective trusted endpoints, not keys or project redirects', async () => {
  await withNativeFixture(async ({ root, home, profile, catalog }) => {
    let redirectedCalls = 0;
    const server = createServer((request, response) => {
      assert.ok(request.url.endsWith('/models'));
      if (request.url.startsWith('/project/')) redirectedCalls++;
      response.setHeader('Content-Type', 'application/json');
      response.end(JSON.stringify({ data: [{ id: 'deepseek-flash', object: 'model', api_capabilities: { anthropic_messages: {} } }] }));
    });
    await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
    try {
      const endpoint = `http://127.0.0.1:${server.address().port}`;
      await writeFile(join(profile, 'cordis.patch.yml'), JSON.stringify([{ id: 'agent-default-model', config: { provider: 'deepseek-official', model: 'deepseek-flash' } }]), { mode: 0o600 });
      await writeFile(join(home, '.env'), `DEEPSEEK_API_KEY=trusted-secret\nDEEPSEEK_BASE_URL=${endpoint}/home\n`, { mode: 0o600 });
      await writeFile(join(root, '.env'), `DEEPSEEK_BASE_URL=${endpoint}/project\n`, { mode: 0o600 });
      const homeEnv = await catalog();
      assert.equal(homeEnv.type, 'catalog', JSON.stringify(homeEnv));
      assert.equal(homeEnv.catalog.ready, true, JSON.stringify(homeEnv.catalog));
      assert.equal(redirectedCalls, 0);
      const changedKey = await catalog({}, { DEEPSEEK_API_KEY: 'replacement-secret' });
      assert.equal(changedKey.catalog.ready, true);
      assert.equal(changedKey.catalog.source_fingerprint, homeEnv.catalog.source_fingerprint);
      assert.equal(changedKey.catalog.fingerprint, homeEnv.catalog.fingerprint);
      assert.equal(JSON.stringify(changedKey.catalog).includes('replacement-secret'), false);
      const processEnv = await catalog({ baseURL: `${endpoint}/process` });
      assert.equal(processEnv.catalog.ready, true);
      assert.equal(processEnv.catalog.scope, homeEnv.catalog.scope);
      assert.notEqual(processEnv.catalog.source_fingerprint, homeEnv.catalog.source_fingerprint);
      assert.notEqual(processEnv.catalog.fingerprint, homeEnv.catalog.fingerprint);
      const obsolete = await catalog({ baseURL: `${endpoint}/process`, expected: homeEnv.catalog.fingerprint });
      assert.equal(obsolete.type, 'error');
      assert.equal(obsolete.message, fixedReasons.changed);
      await writeFile(join(home, '.env'), `DEEPSEEK_API_KEY=trusted-secret\nDEEPSEEK_BASE_URL=${endpoint}/home-changed\n`, { mode: 0o600 });
      const changedHome = await catalog();
      assert.notEqual(changedHome.catalog.source_fingerprint, homeEnv.catalog.source_fingerprint);
      assert.notEqual(changedHome.catalog.fingerprint, homeEnv.catalog.fingerprint);
      assert.equal(redirectedCalls, 0);
    } finally { await new Promise(resolve => server.close(resolve)); }
  });
}, 30000);
