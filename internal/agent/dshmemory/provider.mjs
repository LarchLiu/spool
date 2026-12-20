import { readFile, stat } from 'node:fs/promises';
import { existsSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { pathToFileURL } from 'node:url';
import { createHash } from 'node:crypto';
import { parseEnv } from 'node:util';

const prefix = '@deepseek-ai/';
const nativeNames = new Set(['dsh-llm', 'dsh-agent-default-model', 'dsh-authorization', 'dsh-deepseek-auth', 'dsh-deepseek-account', 'dsh-llm-deepseek-api-key', 'dsh-llm-deepseek-account', 'dsh-llm-pi-ai', 'dsh-llm-pi-ai/provider']);
export const fixedReasons = Object.freeze({ missing: 'selected_provider_not_authorized', unavailable: 'selected_model_unavailable', failed: 'native_provider_initialization_failed', changed: 'workflow_configuration_changed', invalid: 'invalid_workflow_configuration', cleanup: 'ephemeral_cleanup_unverified' });
export function failure(reason) { return Object.assign(new Error(reason), { workflowReason: reason }); }
export function credentialEnvironmentName(name) {
  return typeof name === 'string' && /^[A-Za-z_][A-Za-z0-9_]*$/.test(name)
    && !/^(DSH_|XDG_|NODE_|DYLD_|LD_|BASH_|GIT_|PYTHON|PERL|RUBY|JAVA|SPOOL_)/i.test(name)
    && !/^(HOME|USERPROFILE|PATH|SYSTEMROOT|TMPDIR|TMP|TEMP|ENV|SHELL|SHELLOPTS|BASHOPTS|BROWSER|EDITOR|VISUAL|PAGER|HTTP_PROXY|HTTPS_PROXY|ALL_PROXY|NO_PROXY|SSL_CERT_FILE|SSL_CERT_DIR|DEEPSEEK_BASE_URL|DEEPSEEK_SEARCH_BASE_URL)$/i.test(name);
}

// 取消只撤销等待；已经开始的原生锁内刷新必须继续完成并由 cleanup 等待。
export class Lifetime {
  controller = new AbortController();
  pending = new Set();
  get signal() { return this.controller.signal; }
  cancel() { this.controller.abort(); }
  async run(operation) {
    this.signal.throwIfAborted();
    const task = Promise.resolve().then(operation);
    this.pending.add(task);
    task.then(() => this.pending.delete(task), () => this.pending.delete(task));
    let abort;
    try {
      return await Promise.race([task, new Promise((_, reject) => {
        abort = () => reject(this.signal.reason);
        this.signal.addEventListener('abort', abort, { once: true });
        if (this.signal.aborted) abort();
      })]);
    } finally { this.signal.removeEventListener('abort', abort); }
  }
  async drain() { while (this.pending.size) await Promise.allSettled([...this.pending]); }
}
export async function cleanupStep(operation, timeoutMs = 3500) {
  let timer;
  try {
    await Promise.race([Promise.resolve().then(operation), new Promise((_, reject) => {
      timer = setTimeout(() => reject(failure(fixedReasons.cleanup)), timeoutMs);
    })]);
  } finally { clearTimeout(timer); }
}

// 代际只包含配置语义，绝不包含凭据值、账号 token 或随机 loader id。
function semantic(value) {
  if (Array.isArray(value)) return value.map(semantic);
  if (!value || typeof value !== 'object') return value;
  return Object.fromEntries(Object.keys(value).sort().filter(key => !/^(headers|requestHeaders|accountRequestHeaders|token|access|refresh|apiKey|key)$/i.test(key)).map(key => [key, semantic(value[key])]));
}
export function fingerprint(scope, entries, resolved) {
  return createHash('sha256').update(JSON.stringify([scope, semantic(entries), semantic(resolved)])).digest('hex');
}
export function resolveSettings(settings, defaults) {
  if (!settings || typeof settings !== 'object' || Array.isArray(settings)) throw failure(fixedReasons.invalid);
  for (const [key, value] of Object.entries(settings)) {
    if (!['model', 'reasoning_effort'].includes(key) || typeof value !== 'string') throw failure(fixedReasons.invalid);
  }
  const selection = { ...defaults };
  if (Object.hasOwn(settings, 'model')) {
    let pair;
    try { pair = JSON.parse(settings.model); } catch { throw failure(fixedReasons.invalid); }
    if (!Array.isArray(pair) || pair.length !== 2 || pair.some(value => typeof value !== 'string' || !value)) throw failure(fixedReasons.invalid);
    selection.provider = pair[0]; selection.model = pair[1];
    if (selection.provider !== defaults.provider || selection.model !== defaults.model) delete selection.reasoningEffort;
  }
  if (Object.hasOwn(settings, 'reasoning_effort')) {
    delete selection.reasoningEffort;
    if (settings.reasoning_effort) selection.reasoningEffort = settings.reasoning_effort;
  }
  if (!selection.provider || !selection.model) throw failure(fixedReasons.unavailable);
  return selection;
}
export function configOptions(groups, selection, info) {
  const result = [{ id: 'model', name: 'Model', category: 'model', type: 'select', current_value: JSON.stringify([selection.provider, selection.model]), options: groups.flatMap(group => group.models.map(model => ({ value: JSON.stringify([group.id, model.id]), name: model.name, group: group.name }))) }];
  if (info?.reasoning) result.push({ id: 'reasoning_effort', name: 'Reasoning', category: 'thought_level', type: 'select', current_value: selection.reasoningEffort || '', options: [{ value: '', name: 'Default' }, ...info.reasoning.efforts.map(effort => ({ value: effort.id, name: effort.name }))] });
  return result;
}

async function optionalText(path) {
  try { return await readFile(path, 'utf8'); }
  catch (error) { if (error.code === 'ENOENT') return undefined; throw error; }
}
// 只做公开纯读组合。不存在的 web profile 使用同版本模板，不初始化真实目录。
export async function composeProfile(load, init, anchor) {
  const api = await load(`${prefix}dsh-app-boot`);
  const templates = await load(`${prefix}dsh-official-bundles`);
  const dir = api.resolveProfileDir('web', init.home);
  const manifest = existsSync(join(dir, 'package.json')) ? api.readProfileManifest('spool', dir) : { dsh: { profile: templates.PROFILE_TEMPLATES.web } };
  const bundles = manifest.dsh?.profile?.bundles;
  if (!Array.isArray(bundles) || bundles.some(name => typeof name !== 'string')) throw failure(fixedReasons.failed);
  const layers = [];
  for (const name of bundles) {
    const packageDir = api.resolveBundleDir('spool', name, anchor, dir);
    const bundle = api.readProfileManifest('spool', packageDir).dsh?.bundle;
    if (!bundle) throw failure(fixedReasons.failed);
    for (const path of api.bundlePatchPaths(packageDir, bundle)) layers.push(api.loadOverlayPatches('spool', path));
  }
  const patch = join(dir, api.PROFILE_PATCH_FILENAME);
  if (existsSync(patch)) layers.push(api.loadOverlayPatches('spool', patch));
  // 与原生 readProfilePatches 同序：bundle → profile → Harness-home 全局层。
  const globalPatch = join(init.home, api.PROFILE_PATCH_FILENAME);
  if (existsSync(globalPatch)) layers.push(api.loadOverlayPatches('spool', globalPatch));
  const rows = api.composeEntries(layers);
  const selected = [];
  const visit = entries => {
    for (const entry of entries) {
      if (entry.group || entry.name === 'cordis:group') {
        // 隔离组不允许被扁平化后扩大服务可见范围。
        if (entry.disabled || entry.isolate || !Array.isArray(entry.config)) continue;
        visit(entry.config); continue;
      }
      if (nativeNames.has(entry.name?.slice(prefix.length)) && entry.name.startsWith(prefix)) selected.push(entry);
      else if (entry.name === `${prefix}dsh-credentials-local`) selected.push(entry);
    }
  };
  visit(rows);
  return { api, entries: selected, dir };
}

async function strictDocument(local, filename) {
  let info;
  try { info = await stat(filename); }
  catch (error) { if (error.code === 'ENOENT') return undefined; throw error; }
  if (!info.isFile() || process.platform !== 'win32' && (info.mode & 0o077)) throw failure(fixedReasons.failed);
  const text = await readFile(filename, 'utf8');
  // 原生 parse 拒绝 flat layout，必须在原生插件初始化／迁移前执行。
  return local.parseCredentialsDocument(text, filename);
}

export class ProviderOwner {
  constructor(load, init, anchor, lifetime, askEnvironment) {
    Object.assign(this, { load, init, anchor, lifetime, askEnvironment });
    this.cleanupError = false;
    this.disposing = false;
  }
  async initialize() {
    const { load, init, anchor, lifetime } = this;
    const [{ Context, Service }, loader, launch, composition] = await lifetime.run(() => Promise.all([load(`${prefix}cordis`), load(`${prefix}cordis-plugin-loader`), load(`${prefix}dsh-launch-environment`), composeProfile(load, init, anchor)]));
    this.Service = Service;
    this.ctx = new Context();
    this.ctx.logger.exporter({ levels: { default: 0 }, export: record => { if (this.disposing && record.type === 'error') this.cleanupError = true; } });
    this.ctx.baseUrl = pathToFileURL(init.cwd).href + '/';
    this.ctx.provide('dshHomePath', (...parts) => join(init.home, ...parts));
    const values = {};
    this.ctx.provide(launch.DSH_LAUNCH_ENVIRONMENT_KEY, {
      get: name => this.environment?.get(name), getFrom: (name, sources) => this.environment?.getFrom(name, sources),
    });
    await lifetime.run(() => this.ctx.plugin(loader.default, { baseUrl: pathToFileURL(dirname(anchor)).href + '/' }));
    const rows = composition.entries;
    this.entries = rows;
    const mount = async names => {
      for (const row of rows.filter(row => names.includes(row.name))) {
        await lifetime.run(() => this.ctx.loader.create(row));
      }
      await lifetime.run(() => this.ctx.loader.await());
    };
    await mount([`${prefix}dsh-llm`, `${prefix}dsh-agent-default-model`]);
    if (!this.ctx.get('llm') || !this.ctx.get('agentDefaultModel')) throw failure(fixedReasons.failed);
    this.defaults = this.ctx.agentDefaultModel.currentSelection();
    this.selection = resolveSettings(init.settings, this.defaults);
    const actual = row => loader.interpolate(this.ctx, row.config || {});
    this.routes = new Map();
    for (const row of rows) {
      if (row.disabled === true) continue;
      if (row.name === `${prefix}dsh-llm-deepseek-api-key`) this.routes.set('deepseek-official', { config: actual(row), row });
      if (row.name === `${prefix}dsh-llm-deepseek-account`) this.routes.set('deepseek-account', { config: actual(row), row });
      if (row.name === `${prefix}dsh-llm-pi-ai`) for (const [provider, config] of Object.entries(actual(row).providers || {})) this.routes.set(provider, { config, row });
      if (row.name === `${prefix}dsh-llm-pi-ai/provider`) {
        const { provider, ...config } = actual(row); this.routes.set(provider, { config, row });
      }
    }
    // 先注册纯配置目录，授权在环境与凭据服务就绪后才执行。
    await mount([`${prefix}dsh-llm-pi-ai`, `${prefix}dsh-llm-pi-ai/provider`]);
    const { builtinModels } = await lifetime.run(() => load('@earendil-works/pi-ai/providers/all'));
    this.builtin = builtinModels();
    this.providerDefaults = new Map(this.ctx.llm.listConfigurableProviders().filter(metadata => this.routes.has(metadata.provider)).map(metadata => [metadata.provider, metadata]));
    const route = this.routes.get(this.selection.provider);
    const ref = route?.config.apiKeyEnv ?? (this.selection.provider === 'deepseek-official' ? 'DEEPSEEK_API_KEY' : undefined);
    // 复用原生静态授权元信息，不执行凭据探测，也不复制 builtin 变量表。
    const references = ref === undefined ? this.providerDefaults.get(this.selection.provider)?.nativeAuth?.env || [] : [ref];
    const endpointNames = new Set(['DEEPSEEK_BASE_URL', ...[...this.providerDefaults.values()].flatMap(metadata => metadata.baseURLEnv || [])]);
    const names = [...new Set([...references, ...[...endpointNames].filter(name => name !== 'DEEPSEEK_BASE_URL')])];
    if (names.length > 64 || names.some(name => !credentialEnvironmentName(name))) throw failure(fixedReasons.invalid);
    const received = await this.askEnvironment(names);
    if (!received || Array.isArray(received) || Object.keys(received).some(name => !names.includes(name)) || Object.values(received).some(value => typeof value !== 'string')) throw failure(fixedReasons.invalid);
    Object.assign(values, received);
    // endpoint 仅来自宿主启动环境、可信 Harness-home .env 或纯读 profile。
    if (process.env.DEEPSEEK_BASE_URL !== undefined) values.DEEPSEEK_BASE_URL = process.env.DEEPSEEK_BASE_URL;
    const layers = [{ source: 'process', values }];
    for (const [source, dir] of [['project-env', init.cwd], ['user-env', init.home]]) {
      const text = await lifetime.run(() => optionalText(join(dir, '.env')));
      if (text !== undefined) {
        const parsed = parseEnv(text);
        const allowed = source === 'user-env' ? [...names, ...endpointNames] : names.filter(name => !endpointNames.has(name));
        layers.push({ source, path: join(dir, '.env'), values: Object.fromEntries(allowed.filter(name => Object.hasOwn(parsed, name)).map(name => [name, parsed[name]])) });
      }
    }
    this.environment = launch.createLaunchEnvironmentSnapshot(layers);
    // 来源代际与选择独立；保留实际生效的非敏感路由和静态 schema，绝不包含凭据值。
    const protocol = await load(`${prefix}dsh-llm-deepseek`);
    this.sourceConfiguration = {
      entries: rows.map(({ name, config, disabled, inject, isolate }) => ({ name, config, disabled, inject, isolate })),
      routes: [...this.routes].map(([provider, { config }]) => provider.startsWith('deepseek-')
        ? { provider, config: protocol.resolveAdapterOptions(config, this.environment) }
        : { provider, config, models: this.builtin.getModels(provider), defaultBaseURL: this.providerDefaults.get(provider)?.defaultBaseURL, endpointEnvironment: Object.fromEntries((this.providerDefaults.get(provider)?.baseURLEnv || []).map(name => [name, this.environment.getFrom(name, ['process', 'user-env'])?.value])) }),
    };
    this.sourceFingerprint = fingerprint(init.scope, this.sourceConfiguration, {});
    const [local, atomic] = await Promise.all([load(`${prefix}dsh-credentials-local`), load(`${prefix}dsh-atomic-write`)]);
    const credentialRow = rows.find(row => row.name === `${prefix}dsh-credentials-local` && row.disabled !== true);
    const config = credentialRow ? actual(credentialRow) : {};
    const filename = local.resolveSpec({ ...config, dshHome: init.home }).filename;
    this.credentialFilename = filename;
    const document = await lifetime.run(() => strictDocument(local, filename));
    // account 初始化会清理 issuer 不符的 grant；内存工作流必须在此之前拒绝，而非迁移或注销。
    if (this.selection.provider === 'deepseek-account') {
      const account = rows.find(row => row.name === `${prefix}dsh-deepseek-account` && row.disabled !== true);
      const issuer = actual(account || {}).platformOrigin || 'https://platform.deepseek.com';
      const grant = document?.records.get('deepseek-account-platform/default');
      if (grant && (grant.kind !== 'grant' || grant.payload?.issuer !== issuer)) throw failure(fixedReasons.missing);
    }
    const owner = this;
    class WorkflowCredentials extends local.LocalCredentialProvider {
      async *[Service.init]() {
        const initializing = super[Service.init]();
        const first = await initializing.next();
        if (!first.done) yield first.value;
        if (!await strictDocument(local, filename)) return;
        // 版本校验和原生读取共享 writer lock，封住初始化前的 flat-layout 迁移竞态。
        // 缺失文件不获取锁，也不创建真实存储。
        await atomic.withFileLock(filename, async () => {
          if (!await strictDocument(local, filename)) throw failure(fixedReasons.missing);
          const next = await initializing.next();
          if (!next.done) throw failure(fixedReasons.failed);
        }, { waitMs: 30000 });
      }
      async set() { throw failure(fixedReasons.invalid); }
      async unset() { throw failure(fixedReasons.invalid); }
      async deleteRecord() { throw failure(fixedReasons.missing); }
      async modifyRecord(key, mutate) {
        await strictDocument(local, filename);
        if (!await this.readRecord(key)) throw failure(fixedReasons.missing);
        // 原生锁与原生 writeFileAtomic 保留；缺失的 record 不因工作流创建。
        return owner.lifetime.run(() => super.modifyRecord(key, current => {
          if (!current) throw failure(fixedReasons.missing);
          return mutate(current);
        }));
      }
    }
    await lifetime.run(() => this.ctx.plugin(WorkflowCredentials, { path: filename, watch: false }));
    await mount([`${prefix}dsh-authorization`, `${prefix}dsh-deepseek-auth`]);
    if (this.selection.provider === 'deepseek-account') await mount([`${prefix}dsh-deepseek-account`]);
    await mount([`${prefix}dsh-llm-deepseek-api-key`, `${prefix}dsh-llm-deepseek-account`]);
    // audit 的普通 optional 语义不能替代本 owner 的必要服务检查。
    for (const entry of this.ctx.loader.entries()) if (!entry.disabled) {
      if (!entry.fiber || entry.fiber.state !== 2) throw failure(fixedReasons.failed);
      await lifetime.run(() => entry.fiber.await());
    }
    for (const name of ['sessions', 'sessionData', 'sessionPersistence', 'settings', 'mcp', 'jobs', 'agents']) if (this.ctx.get(name) !== undefined) throw failure(fixedReasons.failed);
  }
  async modelCandidates(provider, route) {
    const { lifetime, ctx } = this;
    let models = [];
    if (provider.startsWith('deepseek-')) {
      const protocol = await this.load(`${prefix}dsh-llm-deepseek`);
      const config = provider === 'deepseek-account' ? {} : route.config;
      models = protocol.resolveAdapterOptions(config, this.environment).models.map(model => protocol.catalogModelInfo(provider, model));
    } else {
      if (route.config.models) models = route.config.models.map(model => ({ id: model.id, name: model.name || model.id }));
      else {
        const { builtinModels } = await this.load('@earendil-works/pi-ai/providers/all');
        models = builtinModels().getModels(provider).map(model => ({ id: model.id, name: model.name }));
      }
    }
    // 只查询选中路由的授权 listing；其他候选不触发各自的刷新或网络访问。
    if (provider === this.selection.provider) {
      const listed = await lifetime.run(() => ctx.llm.listModels(provider));
      if (listed.length) models = listed;
    }
    return models;
  }
  async authorize() {
    const { selection, routes, ctx, lifetime } = this;
    const route = routes.get(selection.provider);
    if (!route) throw failure(fixedReasons.unavailable);
    if (selection.provider === 'deepseek-official' || selection.provider === 'deepseek-account') {
      const protocol = await this.load(`${prefix}dsh-llm-deepseek`);
      const baseURL = protocol.resolveAdapterOptions(route.config, this.environment).baseURL;
      const account = selection.provider === 'deepseek-account';
      const reference = route.config.apiKeyEnv || 'DEEPSEEK_API_KEY';
      const auth = await lifetime.run(() => ctx.deepseekAuth.authorize({ consumer: 'spool-workflow', accepts: [account ? 'account' : 'api-key'], billing: account ? 'account' : 'api-key', destination: { url: baseURL }, connections: account ? { account: { baseURL } } : { 'api-key': { baseURL, reference } }, apiKeyHeaders: ['x-api-key'] }, lifetime.signal));
      if (!auth || auth.revoked?.aborted) throw failure(fixedReasons.missing);
      return;
    }
    const { normalizeApiKey } = await this.load(`${prefix}dsh-credentials`);
    if (route.config.apiKeyEnv !== undefined) {
      const hit = await lifetime.run(() => ctx.credentials.resolve(route.config.apiKeyEnv));
      if (!hit || !normalizeApiKey(hit.value).ok) throw failure(fixedReasons.missing);
      return;
    }
    // 原生 pi-ai getAuth 负责 record、环境、OAuth 及锁内刷新；本层不实现授权或刷新算法。
    const { builtinModels } = await this.load('@earendil-works/pi-ai/providers/all');
    const store = {
      read: async id => {
        const record = await ctx.credentials.readRecord(`llm-pi-ai/${id}`);
        return record?.kind === 'grant' ? record.payload : record ? { type: 'api_key', ...(record.key === undefined ? {} : { key: record.key }), ...(record.env === undefined ? {} : { env: record.env }) } : undefined;
      },
      modify: async (id, mutate) => {
        const record = await ctx.credentials.modifyRecord(`llm-pi-ai/${id}`, async current => {
          const old = current.kind === 'grant' ? current.payload : { type: 'api_key', key: current.key, env: current.env };
          const next = await mutate(old);
          return next === undefined ? undefined : next.type === 'api_key' ? { kind: 'api-key', ...(next.key === undefined ? {} : { key: next.key }), ...(next.env === undefined ? {} : { env: next.env }) } : { kind: 'grant', payload: JSON.parse(JSON.stringify(next)) };
        });
        return record?.kind === 'grant' ? record.payload : record ? { type: 'api_key', key: record.key, env: record.env } : undefined;
      },
      list: async () => [], delete: async () => { throw failure(fixedReasons.missing); },
    };
    const models = builtinModels({ credentials: store, authContext: { env: async name => (await ctx.credentials.resolve(name))?.value, fileExists: async () => false } });
    const auth = await lifetime.run(() => models.getAuth(selection.provider, { signal: lifetime.signal }));
    if (!auth) throw failure(fixedReasons.missing);
  }
  async catalog() {
    const groups = [];
    let reason = '';
    for (const [provider, route] of this.routes) {
      try { groups.push({ id: provider, name: this.ctx.llm.listProviders().find(item => item.id === provider)?.name || provider, models: await this.modelCandidates(provider, route) }); }
      catch { if (this.lifetime.signal.aborted) throw this.lifetime.signal.reason; if (provider === this.selection.provider) reason = fixedReasons.unavailable; }
    }
    const available = groups.find(group => group.id === this.selection.provider)?.models.some(model => model.id === this.selection.model);
    let info;
    if (!available) reason ||= fixedReasons.unavailable;
    else info = await this.lifetime.run(() => this.ctx.llm.resolveModelInfo(this.selection.provider, this.selection.model, this.lifetime.signal));
    if (this.selection.reasoningEffort && !info?.reasoning?.efforts.some(effort => effort.id === this.selection.reasoningEffort)) throw failure(fixedReasons.invalid);
    if (Object.hasOwn(this.init.settings, 'reasoning_effort') && !info?.reasoning) throw failure(fixedReasons.invalid);
    if (Object.hasOwn(this.init.settings, 'model') && !available) throw failure(fixedReasons.unavailable);
    let resolvedSelection = { ...this.selection };
    if (!reason) {
      try {
        await this.authorize();
        const prepared = await this.lifetime.run(() => this.ctx.llm.prepareCall(this.selection, this.lifetime.signal));
        resolvedSelection = prepared.config;
      } catch (error) { if (this.lifetime.signal.aborted) throw this.lifetime.signal.reason; reason = error.workflowReason || fixedReasons.missing; }
    }
    // 未授权时仍能解析真实模型默认 effort，不把所有候选抹为空。
    const effort = resolvedSelection.reasoningEffort ?? info?.reasoning?.defaultEffort ?? '';
    this.selection = { provider: this.selection.provider, model: this.selection.model, ...(effort ? { reasoningEffort: effort } : {}) };
    const resolved = { model: JSON.stringify([this.selection.provider, this.selection.model]), ...(info?.reasoning ? { reasoning_effort: effort } : {}) };
    const result = { source: this.init.source, scope: this.init.scope, source_fingerprint: this.sourceFingerprint, config_options: configOptions(groups, this.selection, info), resolved, fingerprint: fingerprint(this.init.scope, this.sourceConfiguration, resolved), ready: !reason, reason };
    if (this.init.expected && this.init.expected !== result.fingerprint) throw failure(fixedReasons.changed);
    return result;
  }
  async dispose() {
    this.disposing = true;
    await this.ctx?.fiber.dispose();
    if (this.cleanupError) throw failure(fixedReasons.cleanup);
  }
}
