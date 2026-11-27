import crypto from 'node:crypto'
import type {
  CurrentEffortInfo,
  HookEvent,
  HookResult,
  ModRegistrar,
  ModsContext,
  TranscriptSummary,
} from '../mods-core/host/types.ts'
import {
  NAMES,
  buildOrchestratorPrompt,
  buildStandalonePrompt,
  parseOrchestratorPick,
  parseStandalonePick,
} from './classifier.ts'

const MOD = 'effort-optimizer'
export const RESUME_TRIGGER = 'Continue.'

function hashPrompt(text: string): string {
  return crypto.createHash('sha256').update(String(text || '').trim()).digest('hex').slice(0, 16)
}

async function resolveCurrentState(
  ctx: ModsContext,
  summary: TranscriptSummary,
): Promise<CurrentEffortInfo> {
  const info: CurrentEffortInfo = { ...summary.currentEffort }
  if (await ctx.pty.isAvailable()) {
    const status = await ctx.pty.screenStatus()
    if (status?.isOrchestrator) {
      info.isOrchestrator = true
      if (status.plannerLabel && !info.plannerModel) {
        info.plannerModel = status.plannerLabel
      }
      if (status.effortBadge && !info.plannerEffort) {
        info.plannerEffort = status.effortBadge as CurrentEffortInfo['plannerEffort']
      }
    } else if (status?.effortBadge && !info.effort) {
      info.effort = status.effortBadge as CurrentEffortInfo['effort']
      if (!info.modelId && status.modelLabel) {
        info.modelId = status.modelLabel
      }
    }
  }
  return info
}

export async function register(api: ModRegistrar): Promise<void> {
  api.on('SessionStart', async (ctx, event) => {
    const chat = ctx.chatState(MOD, event.conversationId || 'session')
    await chat.patch({
      frozen: false,
      watchNext: false,
      lastClassifiedUserStep: -1,
      lastTurnHash: '',
    })
    void ctx.modelsCatalog({ backgroundRefresh: true }).catch(() => undefined)
  })

  api.on('PreInvocation', async (ctx, event: HookEvent): Promise<HookResult> => {
    const store = ctx.store(MOD)
    const cfg = await store.all()
    if (cfg.enabled === false) return {}

    const text = String(event.lastUserInput || '').trim()
    if (!text || text.startsWith('/')) return {}

    const convId = event.conversationId || 'session'
    const chat = ctx.chatState(MOD, convId)
    const cState = await chat.all()
    if (cState.frozen) return {}

    const summary = await ctx.parseTranscript(event.transcriptPath, event.modelName)
    const currentUserStep = summary.lastUser ? summary.lastUser.stepIndex : -1
    const promptHash = hashPrompt(text)

    // Consume bypass token written by PTY supervisor for clean resume.
    const bp = await ctx.pty.consumeBypass({ mod: MOD, conversationId: convId, hash: promptHash })
    if (bp.matched) {
      await chat.patch({
        lastClassifiedUserStep: currentUserStep,
        lastTurnHash: promptHash,
        watchNext: bp.didSwitch,
      })
      return {}
    }

    // Do not re-classify during internal tool-loop invocations of the same user turn.
    if (currentUserStep >= 0 && typeof cState.lastClassifiedUserStep === 'number' && currentUserStep <= cState.lastClassifiedUserStep) {
      return {}
    }
    if (currentUserStep < 0 && (event.invocationNum ?? 0) > 0 && cState.lastTurnHash === promptHash) {
      return {}
    }

    const mode = cfg.mode === 'auto' ? 'auto' : 'suggest'
    const current = await resolveCurrentState(ctx, summary)
    const lastReply = summary.lastAssistant || ''

    if (current.isOrchestrator) {
      const prompt = buildOrchestratorPrompt(text, lastReply, current.plannerEffort, current.executorEffort)
      const res = await ctx.modelComplete({ mod: MOD, role: 'judge', prompt })
      if (!res.ok) return {}
      const pick = parseOrchestratorPick(res.text)
      if (!pick) return {}

      const planner = await ctx.clampEffort(pick.planner, current.plannerModel)
      const executor = await ctx.clampEffort(pick.executor, current.executorModel)
      if (!planner || !executor) return {}
      if (planner === current.plannerEffort && executor === current.executorEffort) {
        await chat.patch({ lastClassifiedUserStep: currentUserStep, lastTurnHash: promptHash })
        return {}
      }

      const curLabel = `${NAMES[current.plannerEffort as keyof typeof NAMES] || current.plannerEffort || '?'}/${NAMES[current.executorEffort as keyof typeof NAMES] || current.executorEffort || '?'}`
      if (await ctx.pty.isAvailable()) {
        const ipcRes = await ctx.pty.requestEffortSwitch({
          mod: MOD,
          mode: 'orchestrator',
          planner,
          executor,
          prompt: text,
          resumePrompt: RESUME_TRIGGER,
          why: pick.why,
          interactive: mode === 'suggest',
          currentLabel: curLabel,
          conversationId: String(convId),
          bypassHash: hashPrompt(RESUME_TRIGGER),
          autoPatch: { mode: 'auto', enabled: true },
        })
        if (ipcRes?.ok) {
          return {
            injectSteps: [{ errorMessage: { userMessage: `⚡ Effort Optimizer → Planner ${NAMES[planner]} / Executor ${NAMES[executor]}` } }],
            terminationBehavior: 'terminate',
          }
        }
      }

      await chat.patch({ lastClassifiedUserStep: currentUserStep, lastTurnHash: promptHash })
      return {
        injectSteps: [
          ctx.userMarkdown(
            `⚡ **Effort Optimizer**: Planner **${NAMES[planner]}** / Executor **${NAMES[executor]}** (atual: ${curLabel})${pick.why ? ` · ${pick.why}` : ''} — ajuste em \`/model\``,
          ),
        ],
      }
    }

    const prompt = buildStandalonePrompt(text, lastReply, current.effort)
    const res = await ctx.modelComplete({ mod: MOD, role: 'judge', prompt })
    if (!res.ok) return {}
    const pick = parseStandalonePick(res.text)
    if (!pick) return {}

    const level = await ctx.clampEffort(pick.level, current.modelId || event.modelName || '')
    if (!level || level === current.effort) {
      await chat.patch({ lastClassifiedUserStep: currentUserStep, lastTurnHash: promptHash })
      return {}
    }

    const curLabel = NAMES[current.effort as keyof typeof NAMES] || current.effort || '?'
    if (await ctx.pty.isAvailable()) {
      const ipcRes = await ctx.pty.requestEffortSwitch({
        mod: MOD,
        mode: 'standalone',
        standaloneLevel: level,
        prompt: text,
        resumePrompt: RESUME_TRIGGER,
        why: pick.why,
        interactive: mode === 'suggest',
        currentLabel: curLabel,
        conversationId: String(convId),
        bypassHash: hashPrompt(RESUME_TRIGGER),
        autoPatch: { mode: 'auto', enabled: true },
      })
      if (ipcRes?.ok) {
        return {
          injectSteps: [{ errorMessage: { userMessage: `⚡ Effort Optimizer → ${NAMES[level]}` } }],
          terminationBehavior: 'terminate',
        }
      }
    }

    await chat.patch({ lastClassifiedUserStep: currentUserStep, lastTurnHash: promptHash })
    return {
      injectSteps: [
        ctx.userMarkdown(
          `⚡ **Effort Optimizer**: parece tarefa **${NAMES[level]}** (atual: ${curLabel})${pick.why ? ` · ${pick.why}` : ''} — rode \`/effort ${level}\``,
        ),
      ],
    }
  })

  api.on('PostInvocation', async (ctx, event) => {
    const convId = event.conversationId || 'session'
    const chat = ctx.chatState(MOD, convId)
    const cState = await chat.all()
    if (cState.frozen || !cState.watchNext) return {}

    const summary = await ctx.parseTranscript(event.transcriptPath, event.modelName)
    const last = summary.lastModel
    if (!last || last.inputTokens === 0) return {}

    const check = await ctx.cacheAlarm.check({
      watched: true,
      inputTokens: last.inputTokens,
      cacheReadTokens: last.cacheReadTokens,
    })
    await chat.set('watchNext', false)

    if (!check.bust) return {}

    await chat.set('frozen', true)
    await ctx.log({
      file: `${MOD}.log`,
      line: `cache alarm: ${last.model} rewrote ${check.wrote} tokens (read ${check.read}); freezing chat ${convId}`,
    })
    return {
      injectSteps: [
        ctx.userMarkdown(
          `⚠ **Effort Optimizer**: trocar o nível reescreveu o cache (${check.wrote.toLocaleString('en-US')} tokens); não troco mais o nível neste chat.`,
        ),
      ],
    }
  })
}
