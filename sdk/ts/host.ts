import path from 'node:path'
import { pathToFileURL } from 'node:url'
import { BaseMod } from './base-mod.ts'
import { ModContext } from './context.ts'
import { JsonRpcTransport, type RpcCaller } from './transport.ts'
import type {
  CommandHandler,
  CommandInput,
  CommandResult,
  DispatchMeta,
  HookEvent,
  HookEventName,
  HookHandler,
  HookResult,
  ModsPaths,
} from './types.ts'

interface HookEntry {
  modName: string
  eventName: HookEventName
  fn: HookHandler
}

interface CommandEntry {
  modName: string
  commandName: string
  fn: CommandHandler
}

export function mergeHookResults(results: Array<HookResult | void>): HookResult {
  const injectSteps: Array<Record<string, unknown>> = []
  let terminationBehavior: HookResult['terminationBehavior'] = ''
  let decision = ''
  let reason = ''
  const permissionOverrides: string[] = []
  let overwrite: Record<string, unknown> | undefined
  let overwriteResult: string | undefined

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
    if (Array.isArray(res.permissionOverrides) && res.permissionOverrides.length > 0) {
      permissionOverrides.push(...res.permissionOverrides)
    }
    if (res.overwrite && typeof res.overwrite === 'object') {
      overwrite = { ...(overwrite || {}), ...res.overwrite }
    }
    if (typeof res.overwriteResult === 'string') {
      overwriteResult = res.overwriteResult
    }
  }

  const out: HookResult = {}
  if (injectSteps.length > 0) out.injectSteps = injectSteps
  if (terminationBehavior) out.terminationBehavior = terminationBehavior
  if (decision) out.decision = decision
  if (reason) out.reason = reason
  if (permissionOverrides.length > 0) out.permissionOverrides = permissionOverrides
  if (overwrite) out.overwrite = overwrite
  if (overwriteResult !== undefined) out.overwriteResult = overwriteResult
  return out
}

/**
 * Loads TypeScript BaseMod plugins into a persistent host and routes hooks + local commands.
 */
export class PluginHost {
  private readonly rpc: RpcCaller
  private paths: ModsPaths | null = null
  private hooks: HookEntry[] = []
  private commands = new Map<string, CommandEntry>()

  constructor(rpc: RpcCaller) {
    this.rpc = rpc
  }

  private contextFor(meta: DispatchMeta = {}): ModContext {
    if (!this.paths) {
      throw new Error('PluginHost not initialized')
    }
    return new ModContext(this.paths, this.rpc, meta)
  }

  async init(params: { paths: ModsPaths; modFiles: string[] }): Promise<{ ok: boolean; mods: string[]; commands: string[] }> {
    this.paths = params.paths
    this.hooks = []
    this.commands.clear()

    const loadedMods: string[] = []
    const bootCtx = this.contextFor()

    for (const file of params.modFiles || []) {
      try {
        const imported = (await import(pathToFileURL(file).href)) as {
          default?: unknown
          register?: (api: unknown) => Promise<void> | void
        }
        const modName = path.basename(path.dirname(file))

        let instance: BaseMod | null = null
        if (imported.default instanceof BaseMod) {
          instance = imported.default
        } else if (typeof imported.default === 'function') {
          const cand = new (imported.default as new () => unknown)()
          if (cand instanceof BaseMod) {
            instance = cand
          }
        }

        if (instance) {
          await instance.register()
          const resolvedName = instance.name || modName
          loadedMods.push(resolvedName)
          for (const h of instance.getHooks()) {
            this.hooks.push({ modName: resolvedName, eventName: h.eventName, fn: h.fn })
          }
          for (const c of instance.getCommands()) {
            this.commands.set(c.name, { modName: resolvedName, commandName: c.name, fn: c.fn })
          }
          continue
        }

        if (typeof imported.register === 'function') {
          loadedMods.push(modName)
          await imported.register({
            name: modName,
            on: (eventName: HookEventName, fn: HookHandler) => {
              if (typeof fn === 'function') {
                this.hooks.push({ modName, eventName, fn })
              }
            },
            command: (cmdName: string, fn: CommandHandler) => {
              const clean = String(cmdName || '').trim().toLowerCase().replace(/^\/+/, '')
              if (clean && typeof fn === 'function') {
                this.commands.set(clean, { modName, commandName: clean, fn })
              }
            },
          })
        }
      } catch (err) {
        await bootCtx
          .log({
            file: 'mods-core.log',
            level: 'error',
            line: `load ${file}: ${err instanceof Error ? err.message : String(err)}`,
          })
          .catch(() => undefined)
      }
    }

    return {
      ok: true,
      mods: loadedMods,
      commands: Array.from(this.commands.keys()).sort(),
    }
  }

  async dispatchHook(params: {
    event: HookEvent
    switches?: Record<string, unknown>
    meta?: DispatchMeta
  }): Promise<HookResult> {
    if (!this.paths || !params?.event?.hookEventName) return {}
    const sw = params.switches || {}
    const ctx = this.contextFor(params.meta)
    const collected: Array<HookResult | void> = []

    for (const entry of this.hooks) {
      if (entry.eventName !== params.event.hookEventName) continue
      if (sw[entry.modName] === false) continue
      try {
        collected.push(await entry.fn(ctx, params.event))
      } catch (err) {
        await ctx
          .modLogger(entry.modName)
          .error(`hook ${params.event.hookEventName}: ${err instanceof Error ? err.message : String(err)}`)
          .catch(() => undefined)
      }
    }
    return mergeHookResults(collected)
  }

  async dispatchCommand(params: {
    command: string
    args?: string[]
    rawArgs?: string
    event?: HookEvent
    switches?: Record<string, unknown>
    meta?: DispatchMeta
  }): Promise<CommandResult> {
    const cmdKey = String(params?.command || '').trim().toLowerCase().replace(/^\/+/, '')
    const entry = this.commands.get(cmdKey)
    if (!this.paths || !entry) {
      return { handled: false, markdown: '' }
    }
    const ctx = this.contextFor(params.meta)
    const input: CommandInput = {
      command: cmdKey,
      args: Array.isArray(params.args) ? params.args : [],
      rawArgs: String(params.rawArgs || ''),
      event: params.event,
    }
    try {
      const out = await entry.fn(ctx, input)
      if (typeof out === 'string') {
        return { handled: true, markdown: out, title: `⚡ /${cmdKey} (local)` }
      }
      return {
        handled: Boolean(out?.handled ?? true),
        markdown: String(out?.markdown || ''),
        title: out?.title || `⚡ /${cmdKey} (local)`,
      }
    } catch (err) {
      await ctx
        .modLogger(entry.modName)
        .error(`command /${cmdKey}: ${err instanceof Error ? err.message : String(err)}`)
        .catch(() => undefined)
      return {
        handled: true,
        title: `⚡ /${cmdKey} error`,
        markdown: err instanceof Error ? err.message : String(err),
      }
    }
  }
}

const isMain = process.argv[1] && path.resolve(process.argv[1]).endsWith('host.ts')
if (isMain) {
  const transport = new JsonRpcTransport()
  const host = new PluginHost(transport.call)
  transport.onRequest(async (method, params) => {
    if (method === 'worker.init') {
      return host.init(params as unknown as { paths: ModsPaths; modFiles: string[] })
    }
    if (method === 'hook.dispatch') {
      return host.dispatchHook(params as unknown as { event: HookEvent; switches?: Record<string, unknown>; meta?: DispatchMeta })
    }
    if (method === 'command.dispatch') {
      return host.dispatchCommand(
        params as unknown as {
          command: string
          args?: string[]
          rawArgs?: string
          event?: HookEvent
          switches?: Record<string, unknown>
          meta?: DispatchMeta
        },
      )
    }
    throw new Error(`Unknown worker method ${method}`)
  })
  transport.start()
}
