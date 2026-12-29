import { timingSafeEqual } from 'node:crypto'
import { createRequire } from 'node:module'
import { pathToFileURL } from 'node:url'

export const name = 'spool-execution-policy'
export const inject = ['agents', 'tools', 'systemPrompt', 'webServer', 'agentDefaultModel', 'agentPresets']
const rawSecret = process.env.SPOOL_DSH_POLICY_SECRET
// 秘密必须在任何模型工具／子进程有机会继承环境之前清除。
delete process.env.SPOOL_DSH_POLICY_SECRET
if (typeof rawSecret !== 'string' || rawSecret.length !== 64) throw new Error('Spool policy secret is unavailable')
const secret = Buffer.from(rawSecret)
const route = '/api/spool/execution-policy'
const version = '0.3.0-rc.3'
const idPattern = /^[A-Za-z0-9][A-Za-z0-9._-]{0,199}$/

class PolicyError extends Error {
  constructor(reason) { super(reason); this.reason = reason }
}
async function nativeOperation(reason, operation) {
  try { return await operation() }
  catch (error) { throw error instanceof PolicyError ? error : new PolicyError(reason) }
}
const nativeErrorKinds = new Set(['Error', 'TypeError', 'RangeError', 'SyntaxError', 'AbortError'])
function publicReason(error) {
  if (error instanceof PolicyError) return error.reason
  return nativeErrorKinds.has(error?.name) ? error.name : 'UnknownError'
}

function reply(res, status, data) {
  res.writeHead(status, { 'Content-Type': 'application/json', 'Cache-Control': 'no-store' })
  res.end(JSON.stringify(data))
}
async function readBody(req) {
  const chunks = []; let bytes = 0
  for await (const chunk of req) {
    bytes += chunk.length
    if (bytes > 512 * 1024) throw new PolicyError('RequestTooLarge')
    chunks.push(chunk)
  }
  const value = JSON.parse(Buffer.concat(chunks).toString('utf8'))
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw new PolicyError('InvalidRequest')
  return value
}
function idle(agent) {
  return agent.status === 'idle' && agent.inbox.nextTurn.length === 0 && agent.inbox.nextStep.length === 0
}
function checkPolicy(body) {
  const keys = new Set(['action', 'sessionId', 'create', 'cwd', 'lease', 'systemPrompt', 'noTools', 'reap'])
  if (Object.keys(body).some(key => !keys.has(key))) throw new PolicyError('InvalidRequest')
  if (typeof body.lease !== 'string' || !idPattern.test(body.lease)) throw new PolicyError('InvalidLease')
  if (typeof body.sessionId !== 'string' || !idPattern.test(body.sessionId)) throw new PolicyError('InvalidSessionIdentity')
  if (body.create !== undefined && body.create !== true) throw new PolicyError('InvalidPolicy')
  if (typeof body.cwd !== 'string' || !body.cwd || body.cwd.includes('\0')) throw new PolicyError('InvalidDirectory')
  if (typeof body.systemPrompt !== 'string' || typeof body.noTools !== 'boolean' || typeof body.reap !== 'boolean') throw new PolicyError('InvalidPolicy')
}

export async function apply(ctx) {
  const anchor = ctx.get('profileContext')?.installAnchor
  if (typeof anchor !== 'string') throw new Error('Spool policy runtime anchor is unavailable')
  const require = createRequire(anchor)
  if (require(anchor)?.version !== version) throw new Error('Spool policy runtime is unsupported')
  const { installModelSelection } = await import(pathToFileURL(require.resolve('@deepseek-ai/dsh-agent')).href)
  const { scopeOf } = await import(pathToFileURL(require.resolve('@deepseek-ai/dsh-scope')).href)
  const { NativeToolRegistry } = await import(pathToFileURL(require.resolve('@deepseek-ai/dsh-tool-registry-native')).href)
  const agents = ctx.agents
  const defaults = ctx.agentDefaultModel
  const presets = ctx.agentPresets
  const slots = new Map()
  const chains = new Map()
  let disposed = false
  const serial = (id, fn) => {
    const next = (chains.get(id) ?? Promise.resolve()).then(fn)
    const tail = next.catch(() => {})
    chains.set(id, tail)
    void tail.finally(() => { if (chains.get(id) === tail) chains.delete(id) })
    return next
  }
  const clear = slot => {
    for (const dispose of slot.disposers.splice(0).reverse()) dispose()
  }
  const install = (slot, agentCtx, body) => {
    if (body.systemPrompt) slot.disposers.push(agentCtx.systemPrompt.section({
      name: 'spool:workflow', order: 0, complete: true, interpolate: false, text: body.systemPrompt,
    }))
    if (body.noTools) {
      slot.disposers.push(agentCtx.tools.restrict({ allow: [] }))
      // restrict 不影响当前 scope 自己的工具；guard 对所有工具执行作单调拒绝。
      slot.disposers.push(agentCtx.tools.guard(() => 'This Spool workflow does not allow tools.'))
      // 根 registry 的直接贡献不经过 inherited mask；固定空 native root 同时阻断它们。
      const root = new NativeToolRegistry()
      slot.disposers.push(agentCtx.tools.setRoot({
        register: root.register.bind(root), include: root.include.bind(root),
        get: () => undefined, getAll: () => [],
      }))
    }
  }
  const prepare = async body => {
    checkPolicy(body)
    const id = body.sessionId
    return serial(id, async () => {
      let slot = slots.get(id)
      if (slot) {
        if (body.create) throw new PolicyError('SessionAlreadyOwned')
        if (agents.get(id) !== slot.handle.agent) throw new PolicyError('OwnershipUnavailable')
        if (!idle(slot.handle.agent)) throw new PolicyError('SessionNotIdle')
        if (slot.lease && slot.lease !== body.lease) throw new PolicyError('LeaseConflict')
        if (slot.handle.agent.session.header.cwd !== body.cwd) throw new PolicyError('DirectoryMismatch')
        if (slot.noTools !== body.noTools) throw new PolicyError('ExecutionModeMismatch')
        clear(slot)
        install(slot, slot.handle.agent.ctx, body)
      } else {
        // 不接管其他组件持有的 handle，即使其当前看上去空闲。
        if (agents.get(id)) throw new PolicyError('ForeignSession')
        slot = { handle: undefined, lease: '', noTools: body.noTools, disposers: [] }
        const agentOptions = {
          get provider() { return defaults.currentSelection().provider },
          get model() { return defaults.currentSelection().model },
          get reasoningEffort() { return defaults.currentSelection().reasoningEffort },
        }
        const setup = async agentCtx => {
          installModelSelection(agentCtx)
          // 先安装单调限制；preset 自己贡献的工具也不能绕过 guard。
          install(slot, agentCtx, body)
          // 无工具工作流不挂载会向当前 scope 贡献工具的 coding preset。
          if (!body.noTools) {
            const selected = await nativeOperation('PresetResolutionFailed', () => presets.resolve(undefined))
            await nativeOperation('PresetMountFailed', () => presets.mount(agentCtx, selected.id))
          }
          if (body.noTools && agentCtx.tools.getAll(scopeOf(agentCtx)).length !== 0) throw new PolicyError('NoToolsUnconfirmed')
        }
        try { ctx.fiber.assertActive() }
        catch { throw new PolicyError('OwnerCheckFailed') }
        if (body.create) {
          slot.handle = await nativeOperation('SessionCreateFailed', () => ctx.agents.create({ sessionId: id, meta: { cwd: body.cwd }, agentOptions, setup }))
        } else {
          slot.handle = await nativeOperation('SessionResumeFailed', () => ctx.agents.resume({ resumeSessionId: id, agentOptions, setup }))
        }
        const agent = slot.handle.agent
        if (agent.id !== id || agent.session.header.cwd !== body.cwd || agent.session.header.origin || agent.session.header.parentSession || !idle(agent)) {
          await nativeOperation('SessionDisposeFailed', () => slot.handle.dispose())
          throw new PolicyError('OwnershipUnconfirmed')
        }
        slots.set(id, slot)
      }
      slot.lease = body.lease
      return { ok: true, sessionId: id, lease: body.lease, noTools: body.noTools, reap: body.reap, systemPrompt: Boolean(body.systemPrompt) }
    })
  }
  const release = async body => serial(body.sessionId, async () => {
    if (Object.keys(body).some(key => !['action', 'sessionId', 'lease', 'reap'].includes(key))) throw new PolicyError('InvalidRequest')
    if (typeof body.sessionId !== 'string' || !idPattern.test(body.sessionId) || typeof body.lease !== 'string' ||
      !idPattern.test(body.lease) || typeof body.reap !== 'boolean') throw new PolicyError('InvalidSessionIdentity')
    const slot = slots.get(body.sessionId)
    if (!slot || slot.lease !== body.lease || agents.get(body.sessionId) !== slot.handle.agent) throw new PolicyError('OwnershipUnavailable')
    if (!idle(slot.handle.agent)) throw new PolicyError('CleanupUnconfirmed')
    if (body.reap === true) {
      await nativeOperation('SessionDisposeFailed', () => slot.handle.dispose())
      if (agents.get(body.sessionId)) throw new PolicyError('DisposalUnconfirmed')
      slots.delete(body.sessionId)
    } else {
      clear(slot)
      slot.lease = ''
    }
    return { ok: true, sessionId: body.sessionId, lease: body.lease, released: true }
  })
  // 原生 register 返回 disposer；必须归属当前 fiber，重组后不能留下失效 owner 的路由。
  ctx.effect(() => ctx.webServer.register({ kind: 'exact', path: route, auth: 'required', handler: async (req, res, peer) => {
    if (req.method !== 'POST') { reply(res, 405, { ok: false }); return }
    const given = Buffer.from(String(req.headers['x-spool-policy-secret'] ?? ''))
    if (peer?.principal?.kind !== 'owner' || given.length !== secret.length || !timingSafeEqual(given, secret)) {
      reply(res, 403, { ok: false }); return
    }
    try {
      const body = await readBody(req)
      if (disposed) throw new PolicyError('OwnerDisposed')
      if (body.action === 'handshake' && Object.keys(body).length === 1) {
        reply(res, 200, { ok: true, runtimeVersion: version, protocol: 1, noTools: true, trustedPrompt: true, reap: true }); return
      }
      if (body.action === 'inspect') {
        if (Object.keys(body).some(key => !['action', 'sessionId', 'cwd', 'noTools'].includes(key)) ||
          typeof body.sessionId !== 'string' || !idPattern.test(body.sessionId) || typeof body.cwd !== 'string' || typeof body.noTools !== 'boolean') throw new PolicyError('InvalidRequest')
        const agent = agents.get(body.sessionId)
        const slot = slots.get(body.sessionId)
        if (agent && (!slot || slot.handle.agent !== agent || slot.lease || slot.noTools !== body.noTools || !idle(agent) ||
          agent.session.header.cwd !== body.cwd || agent.session.header.origin || agent.session.header.parentSession)) throw new PolicyError('OwnershipUnavailable')
        reply(res, 200, { ok: true, sessionId: body.sessionId, eligible: true }); return
      }
      if (body.action === 'prepare') { reply(res, 200, await prepare(body)); return }
      if (body.action === 'release') { reply(res, 200, await release(body)); return }
      throw new PolicyError('UnsupportedOperation')
    } catch (error) {
      // 只返回固定拒绝/操作错误码或标准异常类别，不回显原生 message、code、路径或秘密。
      reply(res, 409, { ok: false, reason: publicReason(error), error: 'Spool execution policy could not be confirmed' })
    }
  } }))
  ctx.effect(() => async () => {
    disposed = true
    await Promise.all([...chains.values()])
    const outcomes = await Promise.allSettled([...slots.values()].map(slot => slot.handle.dispose()))
    if (outcomes.some(outcome => outcome.status === 'rejected')) throw new Error('Spool policy disposal is unconfirmed')
    slots.clear()
  })
}
