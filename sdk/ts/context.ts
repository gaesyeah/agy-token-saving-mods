import type { RpcCaller } from './transport.ts'
import type {
  DispatchMeta,
  LogLevel,
  ModContextAPI,
  ModLoggerAPI,
  ModelsCatalog,
  ModStore,
  ModsConfig,
  ModsPaths,
  ModsUsage,
  PTYLeaseAPI,
  ScreenSnapshot,
  SpendRow,
  TranscriptSummary,
} from './types.ts'

class RpcStore implements ModStore {
  private readonly rpc: RpcCaller
  private readonly prefix: string
  private readonly base: Record<string, unknown>

  constructor(rpc: RpcCaller, modName: string, conversationId?: string) {
    this.rpc = rpc
    this.prefix = conversationId !== undefined ? 'core.chatState' : 'core.store'
    this.base = conversationId !== undefined ? { mod: modName, conversationId } : { mod: modName }
  }

  async get<T = unknown>(key: string): Promise<T | undefined> {
    const res = await this.rpc<{ value?: T; found?: boolean }>(`${this.prefix}.get`, { ...this.base, key })
    return res?.found ? res.value : undefined
  }

  async set(key: string, value: unknown): Promise<void> {
    await this.rpc(`${this.prefix}.set`, { ...this.base, key, value: value === undefined ? null : value })
  }

  async all(): Promise<Record<string, unknown>> {
    const res = await this.rpc<{ data?: Record<string, unknown> }>(`${this.prefix}.all`, this.base)
    return res?.data || {}
  }

  async patch(obj: Record<string, unknown>): Promise<Record<string, unknown>> {
    const clean: Record<string, unknown> = {}
    for (const [k, v] of Object.entries(obj)) {
      clean[k] = v === undefined ? null : v
    }
    const res = await this.rpc<{ data?: Record<string, unknown> }>(`${this.prefix}.patch`, { ...this.base, patch: clean })
    return res?.data || {}
  }
}

export class PTYLease implements PTYLeaseAPI {
  public readonly leaseId: string
  private readonly rpc: RpcCaller
  private released = false

  constructor(rpc: RpcCaller, leaseId: string) {
    this.rpc = rpc
    this.leaseId = leaseId
  }

  async readScreen(): Promise<ScreenSnapshot | null> {
    const r = await this.rpc<{ snapshot?: ScreenSnapshot | null }>('core.pty.readScreen')
    return r?.snapshot ?? null
  }

  async setInputBuffering(enabled: boolean): Promise<void> {
    await this.rpc('core.pty.setInputBuffering', { leaseId: this.leaseId, enabled })
  }

  async promptBar(text: string, acceptKeys: string[], timeoutMs = 0): Promise<{ ok: boolean; key: string }> {
    const r = await this.rpc<{ ok?: boolean; key?: string }>('core.pty.promptBar', {
      leaseId: this.leaseId,
      text,
      acceptKeys,
      timeoutMs,
    })
    return { ok: Boolean(r?.ok), key: String(r?.key || '') }
  }

  async sendKeys(data: string): Promise<void> {
    await this.rpc('core.pty.sendKeys', { leaseId: this.leaseId, data })
  }

  async waitReady(timeoutMs = 1200): Promise<boolean> {
    const r = await this.rpc<{ ready?: boolean }>('core.pty.waitReady', { leaseId: this.leaseId, timeoutMs })
    return Boolean(r?.ready)
  }

  async waitForScreen(contains: string[], timeoutMs = 1500): Promise<{ matched: boolean; snapshot?: ScreenSnapshot }> {
    const r = await this.rpc<{ matched?: boolean; snapshot?: ScreenSnapshot }>('core.pty.waitForScreen', {
      leaseId: this.leaseId,
      contains,
      timeoutMs,
    })
    return { matched: Boolean(r?.matched), snapshot: r?.snapshot }
  }

  async release(): Promise<void> {
    if (this.released) return
    this.released = true
    await this.rpc('core.pty.release', { leaseId: this.leaseId })
  }
}

/**
 * Per-dispatch OO facade wrapping all generic Go Core RPC capabilities.
 */
export class ModContext implements ModContextAPI {
  public readonly paths: ModsPaths
  public readonly sys: ModContextAPI['sys']
  public readonly pty: ModContextAPI['pty']
  private readonly rpc: RpcCaller
  private readonly meta: DispatchMeta

  constructor(paths: ModsPaths, rpc: RpcCaller, meta: DispatchMeta = {}) {
    this.paths = paths
    this.rpc = rpc
    this.meta = meta
    this.sys = {
      openUrl: async (target: string) => {
        await this.rpc('core.sys.openUrl', { target })
      },
      copyClipboard: async (text: string) => {
        await this.rpc('core.sys.copyClipboard', { text })
      },
    }

    this.pty = {
      isAvailable: async () => {
        const r = await this.rpc<{ available?: boolean }>('core.pty.isAvailable')
        return Boolean(r?.available)
      },
      readScreen: async () => {
        const r = await this.rpc<{ snapshot?: ScreenSnapshot | null }>('core.pty.readScreen')
        return r?.snapshot ?? null
      },
      notify: async input => {
        await this.rpc('core.pty.notify', input)
      },
      tryAcquire: async (owner: string) => {
        const r = await this.rpc<{ ok?: boolean; leaseId?: string }>('core.pty.acquire', { owner })
        if (!r?.ok || !r.leaseId) return null
        return new PTYLease(this.rpc, r.leaseId)
      },
      setBypass: async input => {
        await this.rpc('core.pty.setBypass', input)
      },
      consumeBypass: async input => {
        return this.rpc<{ matched: boolean; didSwitch: boolean }>('core.pty.consumeBypass', input)
      },
    }
  }

  config(): Promise<ModsConfig> {
    return this.rpc<ModsConfig>('core.config')
  }

  switches(): Promise<Record<string, unknown>> {
    return this.rpc<Record<string, unknown>>('core.switches')
  }

  readSwitches(): Promise<Record<string, unknown>> {
    return this.rpc<Record<string, unknown>>('core.readSwitches')
  }

  async writeSwitches(set: Record<string, unknown>): Promise<void> {
    await this.rpc('core.writeSwitches', { set })
  }

  async log(input: { file: string; level?: LogLevel; line: string }): Promise<void> {
    await this.rpc('core.log', input)
  }

  modLogger(modName: string): ModLoggerAPI {
    const file = `${modName}.log`
    return {
      log: (level, msg) => this.log({ file, level, line: msg }),
      debug: msg => this.log({ file, level: 'debug', line: msg }),
      info: msg => this.log({ file, level: 'info', line: msg }),
      warn: msg => this.log({ file, level: 'warn', line: msg }),
      error: msg => this.log({ file, level: 'error', line: msg }),
    }
  }

  async append(input: { path: string; text: string }): Promise<void> {
    await this.rpc('core.append', input)
  }

  async ledger(row: Record<string, unknown>): Promise<void> {
    await this.rpc('core.ledger', { row })
  }

  store(modName: string): ModStore {
    return new RpcStore(this.rpc, modName)
  }

  chatState(modName: string, conversationId: string): ModStore {
    return new RpcStore(this.rpc, modName, conversationId || 'session')
  }

  async spent(input: { mod: string; model: string; usage: ModsUsage }): Promise<void> {
    await this.rpc('core.spent', input)
  }

  spend(): Promise<{ today: SpendRow[]; week: SpendRow[] }> {
    return this.rpc<{ today: SpendRow[]; week: SpendRow[] }>('core.spend')
  }

  parseTranscript(filePath = ''): Promise<TranscriptSummary> {
    return this.rpc<TranscriptSummary>('core.parseTranscript', { filePath })
  }

  modelsCatalog(opts?: { refresh?: boolean; backgroundRefresh?: boolean }): Promise<ModelsCatalog> {
    return this.rpc<ModelsCatalog>('core.modelsCatalog', opts || {})
  }

  async clampEffort(level: string, modelId = ''): Promise<string> {
    const r = await this.rpc<{ level?: string }>('core.catalog.clamp', { level, modelId })
    return r?.level || ''
  }

  modelComplete(input: {
    mod: string
    role?: string
    fallback?: string
    candidates?: string[]
    prompt: string
    timeoutMs?: number
  }): Promise<{ ok: boolean; model: string; text: string; usage?: ModsUsage; error?: string }> {
    return this.rpc('core.modelComplete', {
      ...input,
      lsAddress: this.meta.lsAddress || '',
      csrfToken: this.meta.csrfToken || '',
    })
  }

  userMarkdown(markdown: string, systemText = ''): Record<string, unknown> {
    return {
      systemMessage: {
        systemMessage: systemText,
        metadata: { user_markdown: markdown },
      },
    }
  }
}
