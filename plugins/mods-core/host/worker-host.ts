import path from 'node:path'
import readline from 'node:readline'
import { pathToFileURL } from 'node:url'
import type {
  CurrentEffortInfo,
  EffortLevel,
  HookEvent,
  HookHandler,
  HookResult,
  ModelStep,
  ModsContext,
  ModsPaths,
  ModStore,
  TranscriptSnapshot,
} from './types.ts'

// Ensure plugin console.log never corrupts JSON-RPC stdout framing.
console.log = (...args: unknown[]) => console.error(...args)

const EFFORT_SUFFIX_RE = /-(low|medium|high|xhigh|max)$/i

function extractEffort(modelId: string): EffortLevel | '' {
  const m = EFFORT_SUFFIX_RE.exec(String(modelId || '').trim())
  return m ? (m[1].toLowerCase() as EffortLevel) : ''
}

function stripEffort(modelId: string): string {
  return String(modelId || '').trim().replace(EFFORT_SUFFIX_RE, '')
}

export function wrapTranscriptSnapshot(raw: {
  userInputs?: Array<{ stepIndex: number; text: string }>
  modelSteps?: ModelStep[]
}): TranscriptSnapshot {
  const userInputs = raw?.userInputs || []
  const modelSteps = raw?.modelSteps || []
  return {
    userInputs,
    modelSteps,
    lastUserStep() {
      return userInputs.length ? userInputs[userInputs.length - 1] : null
    },
    lastAssistantText(maxChars = 1200) {
      for (let i = modelSteps.length - 1; i >= 0; i -= 1) {
        const t = (modelSteps[i].content || '').trim()
        if (t) return t.slice(0, maxChars)
      }
      return ''
    },
    lastModelStep() {
      return modelSteps.length ? modelSteps[modelSteps.length - 1] : null
    },
    previousModelStep() {
      return modelSteps.length >= 2 ? modelSteps[modelSteps.length - 2] : null
    },
    detectCurrentEffort(modelName = ''): CurrentEffortInfo {
      const mn = String(modelName || '')
      const last = modelSteps.length ? modelSteps[modelSteps.length - 1] : null
      const recentFamilies = new Set(modelSteps.slice(-6).map(s => stripEffort(s.model)).filter(Boolean))
      const isOrchestrator = /orchestrator/i.test(mn) || (recentFamilies.size >= 2 && recentFamilies.has('gemini-4-hydrogen'))

      if (!isOrchestrator) {
        const modelId = last?.model || mn
        return {
          isOrchestrator: false,
          modelId,
          effort: extractEffort(modelId),
          plannerModel: '',
          plannerEffort: '',
          executorModel: '',
          executorEffort: '',
        }
      }

      let executorModel = ''
      let plannerModel = ''
      for (let i = modelSteps.length - 1; i >= 0; i -= 1) {
        const m = modelSteps[i].model
        if (!m) continue
        if (/hydrogen/i.test(m)) {
          if (!executorModel) executorModel = m
        } else if (!plannerModel) {
          plannerModel = m
        }
        if (executorModel && plannerModel) break
      }

      if (!plannerModel && /orchestrator-neon/i.test(mn)) plannerModel = 'gemini-4-neon-high'
      else if (!plannerModel && /orchestrator-argon/i.test(mn)) plannerModel = 'gemini-4-argon-high'
      else if (!plannerModel && /orchestrator/i.test(mn)) plannerModel = 'gemini-4-carbon-high'

      return {
        isOrchestrator: true,
        modelId: mn || plannerModel,
        effort: extractEffort(plannerModel),
        plannerModel,
        plannerEffort: extractEffort(plannerModel),
        executorModel,
        executorEffort: extractEffort(executorModel),
      }
    },
  }
}

type RpcPending = {
  resolve: (value: unknown) => void
  reject: (err: Error) => void
}

let nextRpcId = 1
const pendingRpc = new Map<number | string, RpcPending>()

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

function createCoreContext(paths: ModsPaths): ModsContext {
  return {
    paths,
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
    async parseTranscript(filePath?: string) {
      const raw = await callCore<{ userInputs?: Array<{ stepIndex: number; text: string }>; modelSteps?: ModelStep[] }>(
        'core.parseTranscript',
        { filePath: filePath || '' },
      )
      return wrapTranscriptSnapshot(raw)
    },
    modelsCatalog: opts => callCore('core.modelsCatalog', opts || {}),
    modelComplete: input => callCore('core.modelComplete', input),
    pty: {
      async isAvailable() {
        const r = await callCore<{ available?: boolean }>('core.pty.isAvailable')
        return Boolean(r?.available)
      },
      async screenStatus() {
        const r = await callCore<{ status?: unknown }>('core.pty.screenStatus')
        return (r?.status as ModsContext['pty']['screenStatus'] extends () => Promise<infer R> ? R : never) ?? null
      },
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

async function handleDispatch(params: { event: HookEvent; switches?: Record<string, unknown> }): Promise<HookResult> {
  if (!ctx || !params?.event?.hookEventName) return {}
  const sw = params.switches || {}
  const event = params.event

  const injectSteps: Array<Record<string, unknown>> = []
  let terminationBehavior: HookResult['terminationBehavior'] = ''
  let decision = ''
  let reason = ''

  for (const entry of entries) {
    if (entry.eventName !== event.hookEventName) continue
    if (sw[entry.modName] === false) continue
    try {
      const res = await entry.fn(ctx, event)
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
    } catch (err) {
      await ctx
        .log({ file: `${entry.modName}.log`, line: `hook ${event.hookEventName}: ${err instanceof Error ? err.message : String(err)}` })
        .catch(() => undefined)
    }
  }

  const out: HookResult = {}
  if (injectSteps.length > 0) out.injectSteps = injectSteps
  if (terminationBehavior) out.terminationBehavior = terminationBehavior
  if (decision) out.decision = decision
  if (reason) out.reason = reason
  return out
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

    // Response to our reverse core.* RPC call
    if (!msg.method && msg.id !== undefined) {
      const p = pendingRpc.get(msg.id)
      if (!p) return
      pendingRpc.delete(msg.id)
      if (msg.error) p.reject(new Error(msg.error.message || 'core rpc error'))
      else p.resolve(msg.result)
      return
    }

    // Incoming request from Go Core
    if (msg.method && msg.id !== undefined) {
      try {
        let result: unknown = {}
        if (msg.method === 'worker.init') {
          result = await handleInit(msg.params as unknown as { paths: ModsPaths; modFiles: string[] })
        } else if (msg.method === 'hook.dispatch') {
          result = await handleDispatch(msg.params as unknown as { event: HookEvent; switches?: Record<string, unknown> })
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
