import crypto from 'node:crypto'
import { BaseMod } from '../../sdk/ts/base-mod.ts'
import type { HookEvent, HookResult, ModContextAPI, PTYLeaseAPI } from '../../sdk/ts/types.ts'
import { CacheAlarmGuard } from './cache-alarm.ts'
import { EffortClassifier } from './classifier.ts'
import { EffortCommandHandler } from './command.ts'
import { EffortScale } from './effort-scale.ts'
import { EffortStateResolver } from './state-resolver.ts'
import { OrchestratorEffortSwitcher, StandaloneEffortSwitcher } from './switchers.ts'

export const MOD_NAME = 'effort-optimizer'
export const RESUME_PREFIX = 'Continue: answer ONLY my immediately preceding message above'

function sleep(ms: number): Promise<void> {
  return new Promise(resolve => setTimeout(resolve, ms))
}

export function hashPrompt(text: string): string {
  return crypto.createHash('sha256').update(String(text || '').trim()).digest('hex').slice(0, 16)
}

export function buildResumePrompt(originalText: string): string {
  const flat = String(originalText || '')
    .replace(/\s+/g, ' ')
    .replace(/["`]/g, "'")
    .trim()
  if (!flat) {
    return `${RESUME_PREFIX}. Ignore any earlier cancelled or interrupted request.`
  }
  const snippet = flat.length > 80 ? `${flat.slice(0, 80)}...` : flat
  return `${RESUME_PREFIX} ("${snippet}"). Ignore any earlier cancelled or interrupted request.`
}

interface SwitchFlowParams {
  convId: string
  mode: 'orchestrator' | 'standalone'
  standaloneLevel?: string
  planner?: string
  executor?: string
  currentLabel: string
  why: string
  interactive: boolean
  resumePrompt: string
  bypassHash: string
}

/**
 * Picks optimal reasoning effort per prompt (Standalone & Orchestrator) using Ben's calibrated framework.
 */
export class EffortOptimizerMod extends BaseMod {
  public readonly name = MOD_NAME
  private readonly commandHandler = new EffortCommandHandler(MOD_NAME)
  public lastBackgroundTask: Promise<void> | null = null

  async register(): Promise<void> {
    this.onCommand(MOD_NAME, (ctx, input) => this.commandHandler.execute(ctx, input))
    this.onHook('SessionStart', (ctx, event) => this.onSessionStart(ctx, event))
    this.onHook('PreInvocation', (ctx, event) => this.onPreInvocation(ctx, event))
    this.onHook('PostInvocation', (ctx, event) => this.onPostInvocation(ctx, event))
  }

  private async onSessionStart(ctx: ModContextAPI, event: HookEvent): Promise<void> {
    const convId = event.conversationId || 'session'
    await ctx.chatState(MOD_NAME, convId).patch({
      frozen: false,
      freezeNoticePending: false,
      watchNext: false,
      lastClassifiedUserStep: -1,
      lastTurnHash: '',
      lastTerminatedHash: '',
      lastTerminatedAt: 0,
      lastTerminatedStep: -1,
    })
    await ctx.modLogger(MOD_NAME).debug(`session started conv=${convId}`)
    void ctx.modelsCatalog({ backgroundRefresh: true }).catch(() => undefined)
  }

  private async onPreInvocation(ctx: ModContextAPI, event: HookEvent): Promise<HookResult> {
    const logger = ctx.modLogger(MOD_NAME)
    const cfg = await ctx.store(MOD_NAME).all()
    if (cfg.enabled === false) {
      await logger.debug('skip PreInvocation: disabled in mod store')
      return {}
    }

    const text = String(event.lastUserInput || '').trim()
    if (!text || text.startsWith('/')) return {}

    const convId = event.conversationId || 'session'
    const chat = ctx.chatState(MOD_NAME, convId)
    const cState = await chat.all()
    if (cState.frozen) {
      await logger.debug(`skip PreInvocation: chat ${convId} frozen by Cache Alarm`)
      if (cState.freezeNoticePending) {
        await chat.set('freezeNoticePending', false)
        return {
          injectSteps: [
            ctx.userMarkdown('🧊 ❄ **Effort Optimizer**: chat frozen by Cache Alarm — run `/effort-optimizer unfreeze` to re-enable.'),
          ],
        }
      }
      return {}
    }

    const summary = await ctx.parseTranscript(event.transcriptPath)
    const currentUserStep = summary.lastUser ? summary.lastUser.stepIndex : -1
    const promptHash = hashPrompt(text)

    const bp = await ctx.pty.consumeBypass({ mod: MOD_NAME, conversationId: convId, hash: promptHash })
    if (bp.matched) {
      await logger.debug(`bypass matched conv=${convId} didSwitch=${bp.didSwitch}`)
      await chat.patch({
        lastClassifiedUserStep: currentUserStep,
        lastTurnHash: promptHash,
        watchNext: bp.didSwitch,
        lastTerminatedHash: '',
        lastTerminatedAt: 0,
        lastTerminatedStep: -1,
      })
      return {}
    }

    if (text.startsWith(RESUME_PREFIX)) {
      await logger.debug(`skip PreInvocation: anchored resume prefix detected conv=${convId}`)
      await chat.patch({
        lastClassifiedUserStep: currentUserStep,
        lastTurnHash: promptHash,
        lastTerminatedHash: '',
        lastTerminatedAt: 0,
        lastTerminatedStep: -1,
      })
      return {}
    }

    const sameTerminatedStep =
      currentUserStep < 0 ||
      typeof cState.lastTerminatedStep !== 'number' ||
      cState.lastTerminatedStep === currentUserStep
    if (
      sameTerminatedStep &&
      cState.lastTerminatedHash === promptHash &&
      Date.now() - Number(cState.lastTerminatedAt || 0) < 30_000
    ) {
      await logger.warn(`skip PreInvocation: 30s circuit-breaker triggered for repeated prompt hash=${promptHash} step=${currentUserStep}`)
      return {}
    }

    if (currentUserStep >= 0 && typeof cState.lastClassifiedUserStep === 'number' && currentUserStep <= cState.lastClassifiedUserStep) {
      return {}
    }
    if (currentUserStep < 0 && (event.invocationNum ?? 0) > 0 && cState.lastTurnHash === promptHash) {
      return {}
    }

    const [coreCfg, catalog] = await Promise.all([
      ctx.config(),
      ctx.modelsCatalog({ backgroundRefresh: true }).catch(() => undefined),
    ])
    const scale = EffortScale.fromConfigAndCatalog(coreCfg, catalog)
    const resolver = new EffortStateResolver(scale, coreCfg?.orchestrator?.executorHints)
    const classifier = new EffortClassifier(scale)

    const screenSnap = (await ctx.pty.isAvailable()) ? await ctx.pty.readScreen() : null
    const current = resolver.resolve(screenSnap, summary, event.modelName || '')
    const mode = cfg.mode === 'auto' ? 'auto' : 'suggest'
    const lastReply = summary.lastAssistant || ''

    await logger.debug(
      `classify conv=${convId} orch=${current.isOrchestrator} stale=${current.screenStale} cur=${current.isOrchestrator ? `${current.plannerEffort}/${current.executorEffort}` : current.effort}`,
    )

    if (current.isOrchestrator) {
      const prompt = classifier.buildOrchestratorPrompt(text, lastReply, current.plannerEffort, current.executorEffort)
      const res = await ctx.modelComplete({ mod: MOD_NAME, role: 'judge', prompt })
      if (!res.ok) {
        await logger.warn(`judge failed (orchestrator): ${res.error || 'unknown'}`)
        return {}
      }
      const pick = classifier.parseOrchestratorPick(res.text)
      if (!pick) {
        await logger.warn(`judge returned unparseable orchestrator JSON: ${res.text.slice(0, 120)}`)
        return {}
      }

      const [plannerRaw, executorRaw] = await Promise.all([
        ctx.clampEffort(pick.planner, current.plannerModel),
        ctx.clampEffort(pick.executor, current.executorModel),
      ])
      const planner = scale.normalize(plannerRaw) || pick.planner
      const executor = scale.normalize(executorRaw) || pick.executor

      await logger.info(`pick orchestrator target=${planner}/${executor} cur=${current.plannerEffort || '?'}/${current.executorEffort || '?'} why="${pick.why}"`)
      if (planner === current.plannerEffort && executor === current.executorEffort) {
        await chat.patch({ lastClassifiedUserStep: currentUserStep, lastTurnHash: promptHash })
        return {}
      }

      const curLabel = `${scale.label(current.plannerEffort)}/${scale.label(current.executorEffort)}`
      const resumePrompt = buildResumePrompt(text)
      const lease = (await ctx.pty.isAvailable()) ? await ctx.pty.tryAcquire(MOD_NAME) : null
      if (lease) {
        await chat.patch({
          lastTerminatedHash: promptHash,
          lastTerminatedAt: Date.now(),
          lastTerminatedStep: currentUserStep,
        })
        this.lastBackgroundTask = this.runSwitchFlow(ctx, lease, scale, logger, {
          convId,
          mode: 'orchestrator',
          planner,
          executor,
          currentLabel: curLabel,
          why: pick.why,
          interactive: mode === 'suggest',
          resumePrompt,
          bypassHash: hashPrompt(resumePrompt),
        })
        return {
          injectSteps: [
            { errorMessage: { userMessage: `⚡ Effort Optimizer → Planner ${scale.label(planner)} / Executor ${scale.label(executor)}` } },
          ],
          terminationBehavior: 'terminate',
        }
      }

      await chat.patch({ lastClassifiedUserStep: currentUserStep, lastTurnHash: promptHash })
      return {
        injectSteps: [
          ctx.userMarkdown(
            `⚡ **Effort Optimizer**: Planner **${scale.label(planner)}** / Executor **${scale.label(executor)}** (current: ${curLabel})${pick.why ? ` · ${pick.why}` : ''} — adjust in \`/model\``,
          ),
        ],
      }
    }

    const prompt = classifier.buildStandalonePrompt(text, lastReply, current.effort)
    const res = await ctx.modelComplete({ mod: MOD_NAME, role: 'judge', prompt })
    if (!res.ok) {
      await logger.warn(`judge failed (standalone): ${res.error || 'unknown'}`)
      return {}
    }
    const pick = classifier.parseStandalonePick(res.text)
    if (!pick) {
      await logger.warn(`judge returned unparseable standalone JSON: ${res.text.slice(0, 120)}`)
      return {}
    }

    const clamped = await ctx.clampEffort(pick.level, current.modelId || event.modelName || '')
    const level = scale.normalize(clamped) || pick.level
    await logger.info(`pick standalone target=${level} cur=${current.effort || '?'} why="${pick.why}"`)

    if (level === current.effort) {
      await chat.patch({ lastClassifiedUserStep: currentUserStep, lastTurnHash: promptHash })
      return {}
    }

    const curLabel = scale.label(current.effort)
    const resumePrompt = buildResumePrompt(text)
    const lease = (await ctx.pty.isAvailable()) ? await ctx.pty.tryAcquire(MOD_NAME) : null
    if (lease) {
      await chat.patch({
        lastTerminatedHash: promptHash,
        lastTerminatedAt: Date.now(),
        lastTerminatedStep: currentUserStep,
      })
      this.lastBackgroundTask = this.runSwitchFlow(ctx, lease, scale, logger, {
        convId,
        mode: 'standalone',
        standaloneLevel: level,
        currentLabel: curLabel,
        why: pick.why,
        interactive: mode === 'suggest',
        resumePrompt,
        bypassHash: hashPrompt(resumePrompt),
      })
      return {
        injectSteps: [{ errorMessage: { userMessage: `⚡ Effort Optimizer → ${scale.label(level)}` } }],
        terminationBehavior: 'terminate',
      }
    }

    await chat.patch({ lastClassifiedUserStep: currentUserStep, lastTurnHash: promptHash })
    return {
      injectSteps: [
        ctx.userMarkdown(
          `⚡ **Effort Optimizer**: looks like a **${scale.label(level)}** task (current: ${curLabel})${pick.why ? ` · ${pick.why}` : ''} — run \`/effort ${level}\``,
        ),
      ],
    }
  }

  private async runSwitchFlow(
    ctx: ModContextAPI,
    lease: PTYLeaseAPI,
    scale: EffortScale,
    logger: ReturnType<ModContextAPI['modLogger']>,
    params: SwitchFlowParams,
  ): Promise<void> {
    try {
      await lease.waitReady(1200)

      let choice: 'switch' | 'auto' | 'keep' = 'switch'
      if (params.interactive) {
        const targetLabel =
          params.mode === 'orchestrator'
            ? `Planner ${scale.label(params.planner || '')} / Executor ${scale.label(params.executor || '')}`
            : scale.label(params.standaloneLevel || '')
        const whyPart = params.why ? ` · ${params.why}` : ''
        const banner = `⚡ Effort: ${targetLabel} (current: ${params.currentLabel})${whyPart}  [Enter] Switch  [a] Auto  [Esc] Keep`
        const bar = await lease.promptBar(banner, ['enter', 'y', 'a', 'n', 'q', 'esc', 'ctrl-c'])
        if (!bar.ok || bar.key === 'esc' || bar.key === 'n' || bar.key === 'q' || bar.key === 'ctrl-c') {
          choice = 'keep'
        } else if (bar.key === 'a') {
          choice = 'auto'
        }
      }

      if (choice === 'auto') {
        await ctx.store(MOD_NAME).patch({ mode: 'auto', enabled: true })
        await logger.info('mode promoted to auto via suggest bar')
      }

      if (choice === 'keep') {
        await ctx.pty.setBypass({
          mod: MOD_NAME,
          conversationId: params.convId,
          hash: params.bypassHash,
          didSwitch: false,
        })
        await logger.info('user chose keep; resuming without switch')
        await lease.sendKeys(params.resumePrompt)
        await sleep(120)
        await lease.sendKeys('\r')
        return
      }

      await ctx.pty.setBypass({
        mod: MOD_NAME,
        conversationId: params.convId,
        hash: params.bypassHash,
        didSwitch: true,
      })

      await lease.setInputBuffering(true)
      const orchSwitcher = new OrchestratorEffortSwitcher(scale, logger)
      const standaloneSwitcher = new StandaloneEffortSwitcher(scale, orchSwitcher, logger)

      if (params.mode === 'orchestrator') {
        await orchSwitcher.apply(lease, { planner: params.planner, executor: params.executor })
      } else {
        await standaloneSwitcher.apply(lease, { standaloneLevel: params.standaloneLevel })
      }

      await lease.sendKeys(params.resumePrompt)
      await sleep(120)
      await lease.sendKeys('\r')
    } catch (err) {
      await logger.error(`switch flow error: ${err instanceof Error ? err.message : String(err)}`).catch(() => undefined)
    } finally {
      await lease.release().catch(() => undefined)
    }
  }

  private async onPostInvocation(ctx: ModContextAPI, event: HookEvent): Promise<HookResult> {
    const convId = event.conversationId || 'session'
    const chat = ctx.chatState(MOD_NAME, convId)
    const cState = await chat.all()
    if (cState.frozen || !cState.watchNext) return {}

    const summary = await ctx.parseTranscript(event.transcriptPath)
    const last = summary.lastModel
    if (!last || last.inputTokens === 0) return {}

    const coreCfg = await ctx.config()
    const scale = EffortScale.fromConfigAndCatalog(coreCfg)
    const targetFam = scale.stripFromModelId(last.model)

    let prevSameFamily: { createdAt?: string; cacheReadTokens?: number } | null = null
    for (let i = summary.modelSteps.length - 2; i >= 0; i -= 1) {
      const step = summary.modelSteps[i]
      if (targetFam && scale.stripFromModelId(step.model) === targetFam) {
        prevSameFamily = { createdAt: step.createdAt, cacheReadTokens: step.cacheReadTokens }
        break
      }
    }

    const guard = new CacheAlarmGuard(coreCfg?.cacheAlarm?.bustTokens, coreCfg?.cacheAlarm?.hotWindowSec)
    const check = guard.check({
      watched: true,
      inputTokens: last.inputTokens,
      cacheReadTokens: last.cacheReadTokens,
      currentCreatedAt: last.createdAt,
      prevSameFamily,
      bustTokens: coreCfg?.cacheAlarm?.bustTokens,
      hotWindowSec: coreCfg?.cacheAlarm?.hotWindowSec,
    })
    await chat.set('watchNext', false)

    const logger = ctx.modLogger(MOD_NAME)
    if (!check.bust) {
      await logger.debug(`cache alarm pass (${check.reason || 'cache_ok'}): wrote=${check.wrote} read=${check.read}`)
      return {}
    }

    await chat.patch({ frozen: true, freezeNoticePending: true })
    await logger.warn(`cache alarm: ${last.model} rewrote ${check.wrote} tokens (read ${check.read}); freezing chat ${convId}`)

    if (await ctx.pty.isAvailable()) {
      await ctx.pty.notify({
        tone: 'freeze',
        text: `❄ 🧊 Effort Optimizer · Cache rewritten (${check.wrote.toLocaleString('en-US')} tokens) — chat frozen (/effort-optimizer unfreeze)`,
        durationMs: 8000,
      })
    }

    return {
      injectSteps: [
        ctx.userMarkdown(
          `🧊 ❄ **Effort Optimizer**: switching effort rewrote the prompt cache (${check.wrote.toLocaleString('en-US')} tokens); chat frozen (\`/effort-optimizer unfreeze\`).`,
        ),
      ],
    }
  }
}

export default new EffortOptimizerMod()
