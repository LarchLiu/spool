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

function reply(res, status, data) {
  res.writeHead(status, { 'Content-Type': 'application/json', 'Cache-Control': 'no-store' })
  res.end(JSON.stringify(data))
}
async function readBody(req) {
  const chunks = []; let bytes = 0
  for await (const chunk of req) {
    bytes += chunk.length
    if (bytes > 512 * 1024) throw new Error('request exceeds limit')
    chunks.push(chunk)
  }
  const value = JSON.parse(Buffer.concat(chunks).toString('utf8'))
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw new Error('invalid request')
  return value
}
function idle(agent) {
  return agent.status === 'idle' && agent.inbox.nextTurn.length === 0 && agent.inbox.nextStep.length === 0
}
function checkPolicy(body) {
  const keys = new Set(['action', 'sessionId', 'create', 'cwd', 'lease', 'systemPrompt', 'noTools', 'reap'])
  if (Object.keys(body).some(key => !keys.has(key))) throw new Error('unknown policy field')
  if (typeof body.lease !== 'string' || !idPattern.test(body.lease)) throw new Error('invalid policy lease')
  if (typeof body.sessionId !== 'string' || !idPattern.test(body.sessionId)) throw new Error('invalid session identity')
  if (body.create !== undefined && body.create !== true) throw new Error('invalid create policy')
  if (typeof body.cwd !== 'string' || !body.cwd || body.cwd.includes('\0')) throw new Error('invalid directory')
  if (typeof body.systemPrompt !== 'string' || typeof body.noTools !== 'boolean' || typeof body.reap !== 'boolean') throw new Error('invalid execution policy')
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
        if (body.create) throw new Error('session identity is already owned')
        if (agents.get(id) !== slot.handle.agent || !idle(slot.handle.agent)) throw new Error('owned session is not idle')
        if (slot.lease && slot.lease !== body.lease) throw new Error('session policy is still owned')
        if (slot.handle.agent.session.header.cwd !== body.cwd) throw new Error('directory does not match')
        if (slot.noTools !== body.noTools) throw new Error('session execution mode cannot change')
        clear(slot)
        install(slot, slot.handle.agent.ctx, body)
      } else {
        // 不接管其他组件持有的 handle，即使其当前看上去空闲。
        if (agents.get(id)) throw new Error('session handle is not owned by Spool policy')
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
            const selected = await presets.resolve(undefined)
            await presets.mount(agentCtx, selected.id)
          }
          if (body.noTools && agentCtx.tools.getAll(scopeOf(agentCtx)).length !== 0) throw new Error('no-tools schema is unconfirmed')
        }
        ctx.fiber.assertActive()
        if (body.create) {
          slot.handle = await ctx.agents.create({ sessionId: id, meta: { cwd: body.cwd }, agentOptions, setup })
        } else {
          slot.handle = await ctx.agents.resume({ resumeSessionId: id, agentOptions, setup })
        }
        const agent = slot.handle.agent
        if (agent.id !== id || agent.session.header.cwd !== body.cwd || agent.session.header.origin || agent.session.header.parentSession || !idle(agent)) {
          await slot.handle.dispose()
          throw new Error('created session ownership or directory is unconfirmed')
        }
        slots.set(id, slot)
      }
      slot.lease = body.lease
      return { ok: true, sessionId: id, lease: body.lease, noTools: body.noTools, reap: body.reap, systemPrompt: Boolean(body.systemPrompt) }
    })
  }
  const release = async body => serial(body.sessionId, async () => {
    if (Object.keys(body).some(key => !['action', 'sessionId', 'lease', 'reap'].includes(key))) throw new Error('unknown release field')
    if (typeof body.sessionId !== 'string' || !idPattern.test(body.sessionId) || typeof body.lease !== 'string' ||
      !idPattern.test(body.lease) || typeof body.reap !== 'boolean') throw new Error('invalid release identity')
    const slot = slots.get(body.sessionId)
    if (!slot || slot.lease !== body.lease || agents.get(body.sessionId) !== slot.handle.agent) throw new Error('policy ownership is unavailable')
    if (!idle(slot.handle.agent)) throw new Error('session cleanup is not confirmed')
    if (body.reap === true) {
      await slot.handle.dispose()
      if (agents.get(body.sessionId)) throw new Error('session disposal is not confirmed')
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
      if (disposed) throw new Error('Spool policy owner is disposed')
      if (body.action === 'handshake' && Object.keys(body).length === 1) {
        reply(res, 200, { ok: true, runtimeVersion: version, protocol: 1, noTools: true, trustedPrompt: true, reap: true }); return
      }
      if (body.action === 'inspect') {
        if (Object.keys(body).some(key => !['action', 'sessionId', 'cwd', 'noTools'].includes(key)) ||
          typeof body.sessionId !== 'string' || !idPattern.test(body.sessionId) || typeof body.cwd !== 'string' || typeof body.noTools !== 'boolean') throw new Error('invalid inspection')
        const agent = agents.get(body.sessionId)
        const slot = slots.get(body.sessionId)
        if (agent && (!slot || slot.handle.agent !== agent || slot.lease || slot.noTools !== body.noTools || !idle(agent) ||
          agent.session.header.cwd !== body.cwd || agent.session.header.origin || agent.session.header.parentSession)) throw new Error('session policy owner is unavailable')
        reply(res, 200, { ok: true, sessionId: body.sessionId, eligible: true }); return
      }
      if (body.action === 'prepare') { reply(res, 200, await prepare(body)); return }
      if (body.action === 'release') { reply(res, 200, await release(body)); return }
      throw new Error('unsupported policy operation')
    } catch (error) {
      // 诊断只保留异常类别，不返回系统提示、来源路径、provider 或秘密。
      const reason = /^[A-Z][A-Za-z0-9_]{0,63}$/.test(error?.code ?? error?.name ?? '') ? (error.code ?? error.name) : 'UnknownError'
      reply(res, 409, { ok: false, reason, error: 'Spool execution policy could not be confirmed' })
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
