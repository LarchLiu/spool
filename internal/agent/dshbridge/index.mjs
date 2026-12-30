import { createHmac, randomBytes, timingSafeEqual } from 'node:crypto'
import { writeFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { pathToFileURL } from 'node:url'

export const name = 'spool-mcp-bridge'
export const inject = ['agents', 'tools', 'webServer']

const BRIDGE_NAME = '@spool/dsh-mcp-bridge'
const BRIDGE_VERSION = '0.3.0-rc.3-bridge.1'
const PROTOCOL_VERSION = 1
const ROUTE_PATH = '/api/spool/mcp-bridge'
const SECRET_ENV = 'SPOOL_DSH_MCP_BRIDGE_SECRET'
const LIFECYCLE_ENV = 'SPOOL_DSH_MCP_BRIDGE_LIFECYCLE'
const SECRET_HEADER = 'x-spool-bridge-secret'
const MAX_BODY_BYTES = 2 * 1024 * 1024
const SERVER_NAME_PATTERN = /^[A-Za-z0-9_-]{1,32}$/
const HEADER_NAME_PATTERN = /^[!#$%&'*+\-.^_`|~0-9A-Za-z]+$/
const CONTROL_CHAR_PATTERN = /[\x00-\x1f\x7f]/
const TEMPLATE_SUSPECT_PATTERN = /\$\{[^}]*\}/
const CREDENTIAL_TEMPLATE_PATTERN = /\$\{credential:[^}]*\}/
const MAX_TIMER_DELAY_MS = 2_147_483_647
const MAX_CATALOG_DESCRIPTION_LENGTH = 65_536
const SUPPORTED_TRANSPORTS = ['streamable-http', 'stdio']

function captureAndScrubSecret() {
  const raw = process.env[SECRET_ENV]
  delete process.env[SECRET_ENV]
  if (typeof raw !== 'string' || raw.trim().length < 32) {
    throw new Error(`${BRIDGE_NAME}: ${SECRET_ENV} must be set to a non-empty secret (>= 32 chars)`)
  }
  return Buffer.from(raw.trim(), 'utf8')
}

// Capture and immediately remove the one-time secret at module load so Cordis
// service refreshes can re-run apply() while child processes never inherit it.
const BRIDGE_SECRET = captureAndScrubSecret()
const BRIDGE_LIFECYCLE_PATH = process.env[LIFECYCLE_ENV]
delete process.env[LIFECYCLE_ENV]
const BRIDGE_DISPOSAL_EVIDENCE = createHmac('sha256', BRIDGE_SECRET)
  .update('spool-mcp-bridge:disposed').digest('hex')

function recordBridgeDisposal() {
  if (!BRIDGE_LIFECYCLE_PATH) return
  try {
    // 标记属于本 Host 的私有临时目录，只保存签名，不保存凭据或会话历史。
    // 同一 Host 的后续重组不重写标记，避免读取方看到截断中的文件。
    writeFileSync(BRIDGE_LIFECYCLE_PATH, BRIDGE_DISPOSAL_EVIDENCE, { mode: 0o600, flag: 'wx' })
  } catch {
    // 标记失败仍须完成清理；Go 端缺少可验证证据时不会自动恢复。
  }
}

function secretMatches(expectedBuf, candidate) {
  if (typeof candidate !== 'string' || candidate.length === 0) return false
  const actualBuf = Buffer.from(candidate, 'utf8')
  if (actualBuf.length !== expectedBuf.length) return false
  return timingSafeEqual(expectedBuf, actualBuf)
}

function sendJSON(res, status, payload) {
  const body = JSON.stringify(payload)
  res.writeHead(status, {
    'Content-Type': 'application/json; charset=utf-8',
    'Cache-Control': 'no-store',
  })
  res.end(body)
}

async function readJSONBody(req) {
  const chunks = []
  let total = 0
  for await (const chunk of req) {
    const buf = Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk)
    total += buf.length
    if (total > MAX_BODY_BYTES) {
      const err = new Error('request body exceeds limit')
      err.status = 413
      throw err
    }
    chunks.push(buf)
  }
  if (total === 0) return {}
  let parsed
  try {
    parsed = JSON.parse(Buffer.concat(chunks).toString('utf8'))
  } catch {
    const err = new Error('invalid JSON request body')
    err.status = 400
    throw err
  }
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
    const err = new Error('JSON request body must be an object')
    err.status = 400
    throw err
  }
  return parsed
}

function redactText(text, secrets) {
  let out = String(text ?? '')
  if (!out || secrets.size === 0) return out
  const ordered = [...secrets.values()]
    .filter((v) => typeof v === 'string' && v.length > 0)
    .sort((a, b) => b.length - a.length)
  for (const secret of ordered) {
    if (out.includes(secret)) out = out.split(secret).join('[redacted]')
    const encoded = encodeURIComponent(secret)
    if (encoded !== secret && encoded.length > 0 && out.includes(encoded)) {
      out = out.split(encoded).join('[redacted]')
    }
  }
  return out
}

function describeSafeError(err, secrets) {
  const parts = []
  let cur = err
  let depth = 0
  while (cur && depth < 4) {
    const msg = cur instanceof Error ? cur.message : String(cur)
    if (msg && !parts.includes(msg)) parts.push(msg)
    cur = cur instanceof Error ? cur.cause : undefined
    depth += 1
  }
  const joined = parts.join(': ') || 'unknown error'
  return redactText(joined, secrets)
}

function createEphemeralCredentials(secrets) {
  return {
    async resolve(ref) {
      const value = secrets.get(String(ref))
      if (typeof value !== 'string' || value.length === 0) return undefined
      return { value, source: 'spool-ephemeral' }
    },
    async describe(ref) {
      const value = secrets.get(String(ref))
      return {
        configured: typeof value === 'string' && value.length > 0,
        writable: false,
      }
    },
  }
}

function parseOptionalIntRange(serverName, fieldName, value, min, max) {
  if (value === undefined || value === 0) return undefined
  if (typeof value !== 'number' || !Number.isInteger(value) || value < min || value > max) {
    throw new Error(`server "${serverName}": ${fieldName} must be an integer between ${min} and ${max}`)
  }
  return value
}

function setOwnString(obj, key, value) {
  Object.defineProperty(obj, key, {
    value,
    enumerable: true,
    writable: true,
    configurable: true,
  })
}

function assertNoTemplateInjection(serverName, fieldName, value, expandTemplates) {
  if (CREDENTIAL_TEMPLATE_PATTERN.test(value)) {
    throw new Error(`server "${serverName}": ${fieldName} must not contain credential template tokens`)
  }
  if (expandTemplates && TEMPLATE_SUSPECT_PATTERN.test(value)) {
    throw new Error(`server "${serverName}": ${fieldName} cannot contain "\${...}" literals when headers or env credentials are configured`)
  }
}

function normalizeServerSpec(raw) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) {
    throw new Error('server spec must be an object')
  }
  const serverName = typeof raw.serverName === 'string' ? raw.serverName.trim() : ''
  if (!SERVER_NAME_PATTERN.test(serverName)) {
    throw new Error(`invalid serverName "${serverName}"`)
  }
  const transport = typeof raw.transport === 'string' ? raw.transport.trim() : ''
  if (!SUPPORTED_TRANSPORTS.includes(transport)) {
    throw new Error(`server "${serverName}": unsupported transport "${transport}"`)
  }
  const reuseKey = typeof raw.reuseKey === 'string' ? raw.reuseKey.trim() : ''
  if (!reuseKey) {
    throw new Error(`server "${serverName}": reuseKey is required`)
  }
  const toolLoading = raw.toolLoading === undefined || raw.toolLoading === '' ? 'eager' : raw.toolLoading
  if (toolLoading !== 'eager' && toolLoading !== 'on-demand') {
    throw new Error(`server "${serverName}": invalid toolLoading "${String(toolLoading)}"`)
  }

  const secrets = new Map()
  const bindSecret = (value) => {
    const str = String(value ?? '')
    if (str.length === 0) return ''
    const ref = `SPOOL_SECRET_${randomBytes(8).toString('hex')}`
    secrets.set(ref, str)
    return `\${credential:${ref}}`
  }

  const base = {
    serverName,
    transport,
    toolLoading,
    failOnStartupError: true,
    reconnect: {
      enabled: false,
    },
  }
  const startupTimeoutMs = parseOptionalIntRange(serverName, 'startupTimeoutMs', raw.startupTimeoutMs, 1, MAX_TIMER_DELAY_MS)
  base.startupTimeoutMs = startupTimeoutMs ?? 15_000
  const toolCallTimeoutMs = parseOptionalIntRange(serverName, 'toolCallTimeoutMs', raw.toolCallTimeoutMs, 1, MAX_TIMER_DELAY_MS)
  if (toolCallTimeoutMs !== undefined) {
    base.toolCallTimeoutMs = toolCallTimeoutMs
  }
  const closeTimeoutMs = parseOptionalIntRange(serverName, 'closeTimeoutMs', raw.closeTimeoutMs, 1, MAX_TIMER_DELAY_MS)
  if (closeTimeoutMs !== undefined) {
    base.closeTimeoutMs = closeTimeoutMs
  }
  const catalogDescriptionMaxLength = parseOptionalIntRange(
    serverName,
    'catalogDescriptionMaxLength',
    raw.catalogDescriptionMaxLength,
    4,
    MAX_CATALOG_DESCRIPTION_LENGTH,
  )
  if (catalogDescriptionMaxLength !== undefined) {
    base.catalogDescriptionMaxLength = catalogDescriptionMaxLength
  }

  if (transport === 'streamable-http') {
    const url = typeof raw.url === 'string' ? raw.url.trim() : ''
    if (!url || CONTROL_CHAR_PATTERN.test(url)) {
      throw new Error(`server "${serverName}": valid http(s) url is required`)
    }
    let parsedURL
    try {
      parsedURL = new URL(url)
    } catch {
      throw new Error(`server "${serverName}": invalid url`)
    }
    if (parsedURL.protocol !== 'http:' && parsedURL.protocol !== 'https:') {
      throw new Error(`server "${serverName}": url scheme must be http or https`)
    }
    const headers = {}
    if (raw.headers !== undefined) {
      if (!raw.headers || typeof raw.headers !== 'object' || Array.isArray(raw.headers)) {
        throw new Error(`server "${serverName}": headers must be an object`)
      }
      const seenHeaderKeys = new Set()
      for (const [rawKey, rawVal] of Object.entries(raw.headers)) {
        const key = rawKey.trim()
        if (!HEADER_NAME_PATTERN.test(key)) {
          throw new Error(`server "${serverName}": invalid header name "${rawKey}"`)
        }
        const lower = key.toLowerCase()
        if (seenHeaderKeys.has(lower)) {
          throw new Error(`server "${serverName}": duplicate header name "${key}"`)
        }
        seenHeaderKeys.add(lower)
        const val = String(rawVal ?? '')
        if (/[\r\n\x00]/.test(val)) {
          throw new Error(`server "${serverName}": header "${key}" contains invalid control characters`)
        }
        setOwnString(headers, key, bindSecret(val))
      }
    }
    const expandTemplates = secrets.size > 0
    assertNoTemplateInjection(serverName, 'url', url, expandTemplates)
    return {
      serverName,
      transport,
      toolLoading,
      reuseKey,
      secrets,
      configInput: {
        ...base,
        url,
        headers,
        expandTemplates,
      },
    }
  }

  const command = typeof raw.command === 'string' ? raw.command.trim() : ''
  if (!command || /[\r\n\x00]/.test(command)) {
    throw new Error(`server "${serverName}": valid command is required`)
  }
  const args = []
  if (raw.args !== undefined) {
    if (!Array.isArray(raw.args)) throw new Error(`server "${serverName}": args must be an array`)
    for (const item of raw.args) {
      const arg = String(item)
      if (arg.includes('\x00')) {
        throw new Error(`server "${serverName}": args must not contain NUL bytes`)
      }
      args.push(arg)
    }
  }
  const env = {}
  if (raw.env !== undefined) {
    if (!raw.env || typeof raw.env !== 'object' || Array.isArray(raw.env)) {
      throw new Error(`server "${serverName}": env must be an object`)
    }
    for (const [k, rawVal] of Object.entries(raw.env)) {
      if (!k || /[=\r\n\x00]/.test(k)) {
        throw new Error(`server "${serverName}": invalid env key "${k}"`)
      }
      const val = String(rawVal ?? '')
      if (val.includes('\x00')) {
        throw new Error(`server "${serverName}": env "${k}" must not contain NUL bytes`)
      }
      setOwnString(env, k, bindSecret(val))
    }
  }
  const cwd = typeof raw.cwd === 'string' ? raw.cwd : ''
  if (cwd.includes('\x00')) {
    throw new Error(`server "${serverName}": cwd must not contain NUL bytes`)
  }
  const expandTemplates = secrets.size > 0
  assertNoTemplateInjection(serverName, 'command', command, expandTemplates)
  for (let i = 0; i < args.length; i += 1) {
    assertNoTemplateInjection(serverName, `args[${i}]`, args[i], expandTemplates)
  }
  if (cwd) {
    assertNoTemplateInjection(serverName, 'cwd', cwd, expandTemplates)
  }
  return {
    serverName,
    transport,
    toolLoading,
    reuseKey,
    secrets,
    configInput: {
      ...base,
      command,
      args,
      env,
      cwd,
      expandTemplates,
    },
  }
}

function hasPendingInboxWork(agent) {
  const nextTurn = agent?.inbox?.nextTurn
  const nextStep = agent?.inbox?.nextStep
  return (Array.isArray(nextTurn) && nextTurn.length > 0) || (Array.isArray(nextStep) && nextStep.length > 0)
}

export async function apply(ctx) {
  const bridgeSecret = BRIDGE_SECRET
  const profileContext = ctx.get('profileContext')
  const installAnchor = profileContext?.installAnchor
  if (typeof installAnchor !== 'string' || installAnchor.length === 0) {
    throw new Error(`${BRIDGE_NAME}: profileContext.installAnchor is unavailable`)
  }
  const hostRequire = createRequire(installAnchor)
  const dshPkg = hostRequire(installAnchor)
  const dshPkgVersion = typeof dshPkg?.version === 'string' ? dshPkg.version.trim() : ''
  const mcpClientPkg = hostRequire('@deepseek-ai/dsh-mcp-client/package.json')
  const mcpClientVersion = typeof mcpClientPkg?.version === 'string' ? mcpClientPkg.version.trim() : ''
  if (!dshPkgVersion || !mcpClientVersion || dshPkgVersion !== mcpClientVersion) {
    throw new Error(
      `${BRIDGE_NAME}: DSH runtime version mismatch (installAnchor="${dshPkgVersion}", dsh-mcp-client="${mcpClientVersion}")`,
    )
  }
  const dshRuntimeVersion = dshPkgVersion
  const mcpClientEntry = hostRequire.resolve('@deepseek-ai/dsh-mcp-client')
  const mcpClientMod = await import(pathToFileURL(mcpClientEntry).href)
  const McpClientHost = mcpClientMod?.McpClientHost
  if (typeof McpClientHost !== 'function') {
    throw new Error(`${BRIDGE_NAME}: McpClientHost export not found in @deepseek-ai/dsh-mcp-client`)
  }

  /**
   * Per-session serialized slot. `cleanupUnverified` persists across agent
   * disposal/recreation for the lifetime of this Host process so the fail-closed
   * "restart host before remounting" gate can never be bypassed.
   *
   * sessionId -> {
   *   agentRef: Agent | null,
   *   entries: Map<serverName, MountedEntry>,
   *   cleanupUnverified: Map<serverName, string>,
   *   queue: Promise<void>,
   *   activeTasks: number,
   * }
   */
  const sessions = new Map()
  let pluginDisposed = false

  function getOrCreateSlot(sessionId) {
    let slot = sessions.get(sessionId)
    if (!slot) {
      slot = {
        agentRef: null,
        entries: new Map(),
        cleanupUnverified: new Map(),
        queue: Promise.resolve(),
        activeTasks: 0,
      }
      sessions.set(sessionId, slot)
    }
    return slot
  }

  function enqueueSession(sessionId, task) {
    const slot = getOrCreateSlot(sessionId)
    slot.activeTasks += 1
    const run = slot.queue.then(async () => {
      try {
        return await task(slot)
      } finally {
        slot.activeTasks -= 1
        if (slot.activeTasks === 0 && slot.entries.size === 0 && slot.cleanupUnverified.size === 0) {
          if (sessions.get(sessionId) === slot) {
            sessions.delete(sessionId)
          }
        }
      }
    })
    slot.queue = run.then(() => undefined, () => undefined)
    return run
  }

  function serializeSessionState(sessionId, agent, slot) {
    const servers = []
    if (slot && (!agent || !slot.agentRef || slot.agentRef === agent)) {
      for (const entry of slot.entries.values()) {
        const current = entry.statusHandle?.current?.()
        servers.push({
          serverName: entry.serverName,
          transport: entry.transport,
          toolLoading: entry.toolLoading,
          reuseKey: entry.reuseKey,
          state: typeof current?.state === 'string' ? current.state : 'unknown',
          toolCount: typeof current?.toolCount === 'number' ? current.toolCount : 0,
        })
      }
    }
    const unverified = {}
    if (slot) {
      for (const [k, v] of slot.cleanupUnverified.entries()) unverified[k] = v
    }
    return {
      ok: true,
      sessionId,
      agentPresent: Boolean(agent),
      agentStatus: agent?.status ?? 'absent',
      servers,
      cleanupUnverified: unverified,
    }
  }

  async function disposeMountedHandles(instance, hostFiber, credFiber, secrets) {
    let closeResult
    let disposeErr
    try {
      if (instance) {
        closeResult = await instance.dispose()
      }
    } catch (err) {
      disposeErr = err
    } finally {
      if (hostFiber) {
        try {
          await hostFiber.dispose()
        } catch (err) {
          if (!disposeErr) disposeErr = err
        }
      }
      if (credFiber) {
        try {
          await credFiber.dispose()
        } catch (err) {
          if (!disposeErr) disposeErr = err
        }
      }
    }
    const closeConfirmed = Boolean(
      !disposeErr
      && closeResult
      && closeResult.closeConfirmed === true
      && closeResult.cleanupError === undefined,
    )
    let reason = ''
    if (!closeConfirmed) {
      if (disposeErr) {
        reason = describeSafeError(disposeErr, secrets)
      } else if (closeResult?.cleanupError !== undefined) {
        reason = describeSafeError(closeResult.cleanupError, secrets)
      } else {
        reason = 'transport closure was not confirmed'
      }
    }
    secrets.clear()
    return { closeConfirmed, reason }
  }

  async function disposeEntry(entry) {
    return disposeMountedHandles(entry.instance, entry.hostFiber, entry.credFiber, entry.secrets)
  }

  async function disposeSlotEntries(slot) {
    const entries = [...slot.entries.values()]
    slot.entries.clear()
    const unmounted = []
    let allConfirmed = true
    for (const entry of entries) {
      const outcome = await disposeEntry(entry)
      unmounted.push(entry.serverName)
      if (!outcome.closeConfirmed) {
        allConfirmed = false
        slot.cleanupUnverified.set(entry.serverName, outcome.reason)
      } else {
        slot.cleanupUnverified.delete(entry.serverName)
      }
    }
    return { unmounted, allConfirmed }
  }

  async function mountEntry(agent, spec) {
    const isolatedCtx = agent.ctx.isolate('credentials').isolate('mcpClientHost')
    const credProvider = createEphemeralCredentials(spec.secrets)
    const credFiber = isolatedCtx.plugin((holderCtx) => {
      holderCtx.provide('credentials', credProvider)
    })
    let hostFiber
    let instance
    try {
      await credFiber.await()
      hostFiber = credFiber.ctx.plugin(McpClientHost)
      await hostFiber.await()
      const host = credFiber.ctx.get('mcpClientHost')
      if (!host) throw new Error(`mcpClientHost unavailable for "${spec.serverName}"`)
      const validated = host.validate(spec.configInput, ['spool', spec.serverName])
      instance = host.mount(validated)
      const statusHandle = await instance.ready
      return {
        serverName: spec.serverName,
        transport: spec.transport,
        toolLoading: spec.toolLoading,
        reuseKey: spec.reuseKey,
        secrets: spec.secrets,
        credFiber,
        hostFiber,
        instance,
        statusHandle,
      }
    } catch (err) {
      const safeMsg = describeSafeError(err, spec.secrets)
      const wrapped = new Error(safeMsg)
      if (instance) {
        const outcome = await disposeMountedHandles(instance, hostFiber, credFiber, spec.secrets)
        if (!outcome.closeConfirmed) {
          wrapped.cleanupUnverifiedReason = outcome.reason
          wrapped.serverName = spec.serverName
        }
      } else {
        if (hostFiber) {
          try { await hostFiber.dispose() } catch {}
        }
        try { await credFiber.dispose() } catch {}
        spec.secrets.clear()
      }
      throw wrapped
    }
  }

  function validateTargetAgent(sessionId) {
    if (typeof sessionId !== 'string' || sessionId.trim().length === 0) {
      return { status: 400, code: 'invalid_session_id', error: 'sessionId is required' }
    }
    const agent = ctx.agents.get(sessionId)
    if (!agent) {
      return { status: 404, code: 'session_not_found', error: `live agent not found for session "${sessionId}"` }
    }
    const header = agent.session?.header
    const origin = typeof header?.origin === 'string' ? header.origin : ''
    if (origin === 'subagent') {
      return { status: 403, code: 'subagent_forbidden', error: 'session-scoped MCP bridge refuses subagent sessions' }
    }
    const parentSession = typeof header?.parentSession === 'string' ? header.parentSession : ''
    if (origin !== '' || parentSession !== '') {
      return {
        status: 403,
        code: 'non_root_session_forbidden',
        error: `session-scoped MCP bridge refuses non-root session origin "${origin || 'child'}"`,
      }
    }
    return { agent }
  }

  ctx.on('agent/disposed', ({ agent }) => {
    if (!agent?.id || !sessions.has(agent.id)) return
    const disposedAgent = agent
    void enqueueSession(disposedAgent.id, async (slot) => {
      if (slot.agentRef !== disposedAgent) return
      await disposeSlotEntries(slot)
      slot.agentRef = null
    })
  })

  const route = {
    kind: 'exact',
    path: ROUTE_PATH,
    auth: 'required',
    handler: async (req, res, peer) => {
      if (req.method !== 'POST') {
        sendJSON(res, 405, { ok: false, code: 'method_not_allowed', error: 'POST required' })
        return
      }
      if (peer?.principal?.kind !== 'owner') {
        sendJSON(res, 403, { ok: false, code: 'owner_required', error: 'owner principal required' })
        return
      }
      const headerSecret = Array.isArray(req.headers[SECRET_HEADER])
        ? req.headers[SECRET_HEADER][0]
        : req.headers[SECRET_HEADER]
      if (!secretMatches(bridgeSecret, headerSecret)) {
        sendJSON(res, 403, { ok: false, code: 'invalid_bridge_secret', error: 'bridge secret mismatch' })
        return
      }

      let body
      try {
        body = await readJSONBody(req)
      } catch (err) {
        sendJSON(res, err?.status || 400, { ok: false, code: 'bad_request', error: err?.message || 'invalid request' })
        return
      }

      const action = typeof body.action === 'string' ? body.action : ''
      if (action === 'handshake') {
        sendJSON(res, 200, {
          ok: true,
          bridgeName: BRIDGE_NAME,
          bridgeVersion: BRIDGE_VERSION,
          protocolVersion: PROTOCOL_VERSION,
          dshRuntimeVersion,
          supportedTransports: SUPPORTED_TRANSPORTS,
        })
        return
      }

      if (action === 'status') {
        const sessionId = typeof body.sessionId === 'string' ? body.sessionId.trim() : ''
        if (!sessionId) {
          sendJSON(res, 400, { ok: false, code: 'invalid_session_id', error: 'sessionId is required' })
          return
        }
        const payload = await enqueueSession(sessionId, async (slot) => {
          const liveAgent = ctx.agents.get(sessionId)
          return serializeSessionState(sessionId, liveAgent, slot)
        })
        sendJSON(res, 200, payload)
        return
      }

      if (action === 'unmount') {
        const sessionId = typeof body.sessionId === 'string' ? body.sessionId.trim() : ''
        if (!sessionId) {
          sendJSON(res, 400, { ok: false, code: 'invalid_session_id', error: 'sessionId is required' })
          return
        }
        const force = body.force === true
        const result = await enqueueSession(sessionId, async (slot) => {
          const liveAgent = ctx.agents.get(sessionId)
          if (
            !force
            && liveAgent
            && slot.entries.size > 0
            && liveAgent === slot.agentRef
            && (liveAgent.status !== 'idle' || hasPendingInboxWork(liveAgent))
          ) {
            return {
              status: 409,
              payload: {
                ok: false,
                code: 'session_busy',
                error: `session "${sessionId}" is currently ${liveAgent.status !== 'idle' ? liveAgent.status : 'queued'}`,
              },
            }
          }
          const { unmounted, allConfirmed: entriesConfirmed } = await disposeSlotEntries(slot)
          if (slot.entries.size === 0 && (!liveAgent || liveAgent !== slot.agentRef)) {
            slot.agentRef = null
          }
          const allConfirmed = entriesConfirmed && slot.cleanupUnverified.size === 0
          const unverified = Object.fromEntries(slot.cleanupUnverified.entries())
          return {
            status: allConfirmed ? 200 : 500,
            payload: {
              ok: allConfirmed,
              code: allConfirmed ? undefined : 'cleanup_unverified',
              error: allConfirmed ? undefined : 'one or more MCP servers did not confirm closure',
              sessionId,
              unmounted,
              closeConfirmed: allConfirmed,
              cleanupUnverified: unverified,
            },
          }
        })
        sendJSON(res, result.status, result.payload)
        return
      }

      if (action === 'sync') {
        const sessionId = typeof body.sessionId === 'string' ? body.sessionId.trim() : ''
        const target = validateTargetAgent(sessionId)
        if (!target.agent) {
          sendJSON(res, target.status, { ok: false, code: target.code, error: target.error })
          return
        }
        const rawServers = Array.isArray(body.servers) ? body.servers : null
        if (!rawServers) {
          sendJSON(res, 400, { ok: false, code: 'invalid_servers', error: 'servers array is required' })
          return
        }
        const specs = []
        const seenNames = new Set()
        try {
          for (const raw of rawServers) {
            const normalized = normalizeServerSpec(raw)
            if (seenNames.has(normalized.serverName)) {
              throw new Error(`duplicate serverName "${normalized.serverName}"`)
            }
            seenNames.add(normalized.serverName)
            specs.push(normalized)
          }
        } catch (err) {
          for (const s of specs) s.secrets.clear()
          sendJSON(res, 400, { ok: false, code: 'invalid_spec', error: err?.message || 'invalid server spec' })
          return
        }

        const result = await enqueueSession(sessionId, async (slot) => {
          if (pluginDisposed) {
            for (const s of specs) s.secrets.clear()
            return {
              status: 503,
              payload: { ok: false, code: 'bridge_disposed', error: 'DSH MCP bridge is shutting down' },
            }
          }
          const liveTarget = validateTargetAgent(sessionId)
          if (!liveTarget.agent) {
            for (const s of specs) s.secrets.clear()
            return {
              status: liveTarget.status,
              payload: { ok: false, code: liveTarget.code, error: liveTarget.error },
            }
          }
          const liveAgent = liveTarget.agent
          if (slot.agentRef && slot.agentRef !== liveAgent) {
            await disposeSlotEntries(slot)
          }
          slot.agentRef = liveAgent

          if (liveAgent.status !== 'idle' || hasPendingInboxWork(liveAgent)) {
            for (const s of specs) s.secrets.clear()
            return {
              status: 409,
              payload: {
                ok: false,
                code: 'session_busy',
                error: `session "${sessionId}" is currently ${liveAgent.status !== 'idle' ? liveAgent.status : 'queued'}`,
              },
            }
          }
          if (slot.cleanupUnverified.size > 0) {
            for (const s of specs) s.secrets.clear()
            return {
              status: 409,
              payload: {
                ok: false,
                code: 'cleanup_unverified',
                error: 'previous MCP cleanup was not confirmed; restart host before remounting',
                cleanupUnverified: Object.fromEntries(slot.cleanupUnverified.entries()),
              },
            }
          }

          const desiredByName = new Map(specs.map((s) => [s.serverName, s]))
          const toRemove = []
          const reused = []
          for (const [serverName, entry] of slot.entries.entries()) {
            const next = desiredByName.get(serverName)
            if (!next || next.reuseKey !== entry.reuseKey) {
              toRemove.push(entry)
            } else {
              reused.push(serverName)
              next.secrets.clear()
            }
          }
          const toAdd = specs.filter((s) => {
            const existing = slot.entries.get(s.serverName)
            return !existing || existing.reuseKey !== s.reuseKey
          })

          // Dispose removed or changed servers first and verify closure before remounting.
          for (const entry of toRemove) {
            slot.entries.delete(entry.serverName)
            const outcome = await disposeEntry(entry)
            if (!outcome.closeConfirmed) {
              slot.cleanupUnverified.set(entry.serverName, outcome.reason)
              for (const s of toAdd) s.secrets.clear()
              return {
                status: 500,
                payload: {
                  ok: false,
                  code: 'cleanup_unverified',
                  error: `MCP server "${entry.serverName}" did not confirm closure: ${outcome.reason}`,
                  cleanupUnverified: Object.fromEntries(slot.cleanupUnverified.entries()),
                },
              }
            }
          }

          const newlyMounted = []
          try {
            for (const spec of toAdd) {
              if (pluginDisposed) {
                const shutdownErr = new Error('DSH MCP bridge is shutting down')
                shutdownErr.bridgeDisposed = true
                throw shutdownErr
              }
              const mounted = await mountEntry(liveAgent, spec)
              if (pluginDisposed) {
                newlyMounted.push(mounted)
                const shutdownErr = new Error('DSH MCP bridge is shutting down')
                shutdownErr.bridgeDisposed = true
                throw shutdownErr
              }
              slot.entries.set(mounted.serverName, mounted)
              newlyMounted.push(mounted)
            }
          } catch (err) {
            // Roll back all newly mounted servers in this sync so failed sync leaves zero partial additions.
            for (const spec of toAdd) spec.secrets.clear()
            if (err?.cleanupUnverifiedReason && err?.serverName) {
              slot.cleanupUnverified.set(err.serverName, err.cleanupUnverifiedReason)
            }
            for (const entry of newlyMounted.reverse()) {
              slot.entries.delete(entry.serverName)
              const outcome = await disposeEntry(entry)
              if (!outcome.closeConfirmed) {
                slot.cleanupUnverified.set(entry.serverName, outcome.reason)
              }
            }
            const hasUnverified = slot.cleanupUnverified.size > 0
            const disposed = Boolean(err?.bridgeDisposed)
            return {
              status: hasUnverified ? 500 : disposed ? 503 : 502,
              payload: {
                ok: false,
                code: hasUnverified ? 'cleanup_unverified' : disposed ? 'bridge_disposed' : 'mount_failed',
                error: err instanceof Error ? err.message : String(err),
                cleanupUnverified: Object.fromEntries(slot.cleanupUnverified.entries()),
              },
            }
          }

          return {
            status: 200,
            payload: {
              ...serializeSessionState(sessionId, liveAgent, slot),
              reused,
              mounted: newlyMounted.map((e) => e.serverName),
              removed: toRemove.map((e) => e.serverName),
            },
          }
        })
        sendJSON(res, result.status, result.payload)
        return
      }

      sendJSON(res, 400, { ok: false, code: 'unknown_action', error: `unknown action "${action}"` })
    },
  }

  ctx.effect(() => {
    // 路由与挂载共用一个生命周期，重组时先停止接收新请求，再等待在途同步。
    const disposeRoute = ctx.webServer.register(route)
    return async () => {
      pluginDisposed = true
      recordBridgeDisposal()
      disposeRoute()
      while (true) {
        const pending = []
        for (const slot of sessions.values()) {
          if (slot.activeTasks > 0) pending.push(slot.queue)
        }
        if (pending.length === 0) break
        await Promise.allSettled(pending)
      }
      const allEntries = []
      for (const slot of sessions.values()) {
        for (const entry of slot.entries.values()) {
          allEntries.push(entry)
        }
        slot.entries.clear()
        slot.cleanupUnverified.clear()
      }
      sessions.clear()
      await Promise.allSettled(allEntries.map((entry) => disposeEntry(entry)))
    }
  }, 'spool-mcp-bridge.lifecycle')
}
