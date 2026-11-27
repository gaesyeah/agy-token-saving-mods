import path from 'node:path'
import readline from 'node:readline'
import { pathToFileURL } from 'node:url'
import type {
  CacheAlarmCheckResult,
  EffortLevel,
  HookEvent,
  HookHandler,
  HookResult,
  ModsConfig,
  ModsContext,
  ModsPaths,
  ModStore,
  ScreenStatus,
  TranscriptSummary,
} from './types.ts'

// Ensure plugin console.log never corrupts JSON-RPC stdout framing.
console.log = (...args: unknown[]) => console.error(...args)

type RpcPending = {
  resolve: (value: unknown) => void
  reject: (err: Error) => void
}

type DispatchMeta = {
  lsAddress?: string
  csrfToken?: string
}

let nextRpcId = 1
const pendingRpc = new Map<number | string, RpcPending>()
let activeMeta: DispatchMeta = {}

function sendEnvelope(obj: Record<string, unknown>) {
  process.stdout.write(`${JSON.stringify(obj)}\n`)
}

function callCore<T = unknown>(method: string, params: Record<string, unknown> = {}): Promise<T> {
  const id = nextRpcId++
  return new Promise<T>((resolve, reject) => {
    pendingRpc.set(id, {
      resolve: v => resolve(v as T),
      reject,
    })
    sendEnvelope({ jsonrpc: '2.0', id, method, params })
  })
}

function makeStoreProxy(modName: string, conversationId?: string): ModStore {
  const prefix = conversationId !== undefined ? 'core.chatState' : 'core.store'
  const base = conversationId !== undefined ? { mod: modName, conversationId } : { mod: modName }
  return {
    async get<T = unknown>(key: string) {
      const res = await callCore<{ value?: T; found?: boolean }>(`${prefix}.get`, { ...base, key })
      return res?.found ? res.value : undefined
    },
    async set(key: string, value: unknown) {
      await callCore(`${prefix}.set`, { ...base, key, value: value === undefined ? null : value })
    },
    async all() {
      const res = await callCore<{ data?: Record<string, unknown> }>(`${prefix}.all`, base)
      return res?.data || {}
    },
    async patch(obj: Record<string, unknown>) {
      const clean: Record<string, unknown> = {}
      for (const [k, v] of Object.entries(obj)) {
        clean[k] = v === undefined ? null : v
      }
      const res = await callCore<{ data?: Record<string, unknown> }>(`${prefix}.patch`, { ...base, patch: clean })
      return res?.data || {}
    },
  }
}

export function createCoreContext(paths: ModsPaths): ModsContext {
  return {
    paths,
    config: () => callCore<ModsConfig>('core.config'),
    switches: () => callCore('core.switches'),
    readSwitches: () => callCore('core.readSwitches'),
    writeSwitches: set => callCore('core.writeSwitches', { set }),
    log: input => callCore('core.log', input),
    append: input => callCore('core.append', input),
    ledger: row => callCore('core.ledger', { row }),
    store: modName => makeStoreProxy(modName),
    chatState: (modName, conversationId) => makeStoreProxy(modName, conversationId || 'session'),
    spent: input => callCore('core.spent', input),
    spend: () => callCore('core.spend'),
    parseTranscript: (filePath = '', modelName = '') =>
      callCore<TranscriptSummary>('core.parseTranscript', { filePath, modelName }),
    modelsCatalog: opts => callCore('core.modelsCatalog', opts || {}),
    async clampEffort(level: string, modelId = ''): Promise<EffortLevel | ''> {
      const r = await callCore<{ level?: EffortLevel | '' }>('core.catalog.clamp', { level, modelId })
      return r?.level || ''
    },
    cacheAlarm: {
      check: input => callCore<CacheAlarmCheckResult>('core.cacheAlarm.check', input),
    },
    modelComplete: input =>
      callCore('core.modelComplete', {
        ...input,
        lsAddress: activeMeta.lsAddress || '',
        csrfToken: activeMeta.csrfToken || '',
      }),
    pty: {
      async isAvailable() {
        const r = await callCore<{ available?: boolean }>('core.pty.isAvailable')
        return Boolean(r?.available)
      },
      async screenStatus() {
        const r = await callCore<{ status?: ScreenStatus | null }>('core.pty.screenStatus')
        return r?.status ?? null
      },
      consumeBypass: input => callCore<{ matched: boolean; didSwitch: boolean }>('core.pty.consumeBypass', input),
      requestEffortSwitch: req => callCore('core.pty.requestEffortSwitch', req as unknown as Record<string, unknown>),
    },
    userMarkdown(markdown: string, systemText = '') {
      return {
        systemMessage: {
          systemMessage: systemText,
          metadata: { user_markdown: markdown },
        },
      }
    },
  }
}

type RegisteredEntry = {
  modName: string
  eventName: HookEvent['hookEventName']
  fn: HookHandler
}

export function mergeHookResults(results: Array<HookResult | void>): HookResult {
  const injectSteps: Array<Record<string, unknown>> = []
  let terminationBehavior: HookResult['terminationBehavior'] = ''
  let decision = ''
  let reason = ''

  for (const res of results) {
    if (!res || typeof res !== 'object') continue
    if (Array.isArray(res.injectSteps) && res.injectSteps.length > 0) {
      injectSteps.push(...res.injectSteps)
    }
    if (res.terminationBehavior === 'terminate') {
      terminationBehavior = 'terminate'
    } else if (res.terminationBehavior === 'force_continue' && terminationBehavior !== 'terminate') {
      terminationBehavior = 'force_continue'
    }
    if (res.decision) decision = res.decision
    if (res.reason) reason = res.reason
  }

  const out: HookResult = {}
  if (injectSteps.length > 0) out.injectSteps = injectSteps
  if (terminationBehavior) out.terminationBehavior = terminationBehavior
  if (decision) out.decision = decision
  if (reason) out.reason = reason
  return out
}

let ctx: ModsContext | null = null
let entries: RegisteredEntry[] = []

async function handleInit(params: { paths: ModsPaths; modFiles: string[] }) {
  ctx = createCoreContext(params.paths)
  entries = []
  const loadedMods: string[] = []

  for (const file of params.modFiles || []) {
    try {
      const mod = (await import(pathToFileURL(file).href)) as { register?: (api: unknown) => Promise<void> | void }
      if (typeof mod.register !== 'function') continue
      const modName = path.basename(path.dirname(file))
      loadedMods.push(modName)
      await mod.register({
        name: modName,
        on(eventName: HookEvent['hookEventName'], fn: HookHandler) {
          if (typeof fn === 'function') {
            entries.push({ modName, eventName, fn })
          }
        },
      })
    } catch (err) {
      await ctx.log({ file: 'mods-core.log', line: `load ${file}: ${err instanceof Error ? err.message : String(err)}` }).catch(() => undefined)
    }
  }

  return { ok: true, mods: loadedMods }
}

async function handleDispatch(params: {
  event: HookEvent
  switches?: Record<string, unknown>
  meta?: DispatchMeta
}): Promise<HookResult> {
  if (!ctx || !params?.event?.hookEventName) return {}
  const sw = params.switches || {}
  const event = params.event
  activeMeta = params.meta || {}

  try {
    const collected: Array<HookResult | void> = []
    for (const entry of entries) {
      if (entry.eventName !== event.hookEventName) continue
      if (sw[entry.modName] === false) continue
      try {
        collected.push(await entry.fn(ctx, event))
      } catch (err) {
        await ctx
          .log({ file: `${entry.modName}.log`, line: `hook ${event.hookEventName}: ${err instanceof Error ? err.message : String(err)}` })
          .catch(() => undefined)
      }
    }
    return mergeHookResults(collected)
  } finally {
    activeMeta = {}
  }
}

const isMain = process.argv[1] && path.resolve(process.argv[1]).endsWith('worker-host.ts')
if (isMain) {
  const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity })
  rl.on('line', async line => {
    const trimmed = line.trim()
    if (!trimmed) return
    let msg: {
      id?: number | string
      method?: string
      params?: Record<string, unknown>
      result?: unknown
      error?: { code?: number; message?: string }
    }
    try {
      msg = JSON.parse(trimmed)
    } catch {
      return
    }

    if (!msg.method && msg.id !== undefined) {
      const p = pendingRpc.get(msg.id)
      if (!p) return
      pendingRpc.delete(msg.id)
      if (msg.error) p.reject(new Error(msg.error.message || 'core rpc error'))
      else p.resolve(msg.result)
      return
    }

    if (msg.method && msg.id !== undefined) {
      try {
        let result: unknown = {}
        if (msg.method === 'worker.init') {
          result = await handleInit(msg.params as unknown as { paths: ModsPaths; modFiles: string[] })
        } else if (msg.method === 'hook.dispatch') {
          result = await handleDispatch(
            msg.params as unknown as { event: HookEvent; switches?: Record<string, unknown>; meta?: DispatchMeta },
          )
        } else {
          throw new Error(`Unknown worker method ${msg.method}`)
        }
        sendEnvelope({ jsonrpc: '2.0', id: msg.id, result })
      } catch (err) {
        sendEnvelope({
          jsonrpc: '2.0',
          id: msg.id,
          error: { code: -32000, message: err instanceof Error ? err.message : String(err) },
        })
      }
    }
  })

  rl.on('close', () => {
    process.exit(0)
  })
}
