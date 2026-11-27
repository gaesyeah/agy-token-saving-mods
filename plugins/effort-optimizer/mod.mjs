import crypto from 'node:crypto'
import fs from 'node:fs/promises'
import path from 'node:path'
import { shouldFreezeOnStep } from './cache-alarm.mjs'
import {
  NAMES,
  buildOrchestratorPrompt,
  buildStandalonePrompt,
  clampLevelForModel,
  parseOrchestratorPick,
  parseStandalonePick,
} from './classifier.mjs'

const MOD = 'effort-optimizer'
export const RESUME_TRIGGER = 'Continue.'

function hashPrompt(text) {
  return crypto.createHash('sha256').update(String(text || '').trim()).digest('hex').slice(0, 16)
}

function bypassPath(ctx, conversationId) {
  const safe = String(conversationId || 'session').replace(/[^a-zA-Z0-9._-]/g, '_')
  return `${ctx.paths.stateDir}/chats/${MOD}-${safe}.bypass.json`
}

async function consumeBypass(filePath, promptHash) {
  try {
    const raw = await fs.readFile(filePath, 'utf8')
    const data = JSON.parse(raw)
    await fs.unlink(filePath).catch(() => undefined)
    if (data && data.hash === promptHash && Date.now() - (data.at || 0) < 120_000) {
      return { matched: true, didSwitch: Boolean(data.didSwitch) }
    }
  } catch {
    // No bypass file.
  }
  return { matched: false, didSwitch: false }
}

async function resolveCurrentState(ctx, event, transcript) {
  const info = transcript.detectCurrentEffort(event.modelName || '')
  if (ctx.pty.isAvailable()) {
    const status = await ctx.pty.screenStatus()
    if (status?.isOrchestrator) {
      info.isOrchestrator = true
      if (status.plannerLabel && !info.plannerModel) {
        info.plannerModel = `gemini-4-${status.plannerLabel.toLowerCase()}-${info.plannerEffort || 'high'}`
      }
    } else if (status?.effortBadge && !info.effort) {
      info.effort = status.effortBadge
    }
  }
  return info
}

export async function register(api) {
  api.on('SessionStart', async (ctx, event) => {
    const chat = ctx.chatState(MOD, event.conversationId)
    await chat.patch({
      frozen: false,
      watchNext: false,
      lastClassifiedUserStep: -1,
      lastTurnHash: '',
    })
    void ctx.modelsCatalog?.({ backgroundRefresh: true }).catch(() => undefined)
  })

  api.on('PreInvocation', async (ctx, event) => {
    const store = ctx.store(MOD)
    const cfg = await store.all()
    if (cfg.enabled === false) return {}

    const text = String(event.lastUserInput || '').trim()
    if (!text || text.startsWith('/')) return {}

    const chat = ctx.chatState(MOD, event.conversationId)
    const cState = await chat.all()
    if (cState.frozen) return {}

    const transcript = await ctx.parseTranscript(event.transcriptPath)
    const lastUser = transcript.lastUserStep()
    const currentUserStep = lastUser ? lastUser.stepIndex : -1
    const promptHash = hashPrompt(text)

    // Check bypass written by PTY supervisor (or Keep choice).
    const bpFile = bypassPath(ctx, event.conversationId)
    const bp = await consumeBypass(bpFile, promptHash)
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
    const current = await resolveCurrentState(ctx, event, transcript)
    const catalog = (await ctx.modelsCatalog?.({ backgroundRefresh: true }).catch(() => null)) || { families: {} }
    const families = catalog.families || {}
    const lastReply = transcript.lastAssistantText(1200)

    if (current.isOrchestrator) {
      const prompt = buildOrchestratorPrompt(text, lastReply, current.plannerEffort, current.executorEffort)
      const res = await ctx.modelComplete({ mod: MOD, role: 'judge', prompt })
      if (!res.ok) return {}
      const pick = parseOrchestratorPick(res.text)
      if (!pick) return {}

      const planner = clampLevelForModel(pick.planner, current.plannerModel || 'neon', families)
      const executor = clampLevelForModel(pick.executor, current.executorModel || 'hydrogen', families)
      const same = planner === current.plannerEffort && executor === current.executorEffort
      if (same) {
        await chat.patch({ lastClassifiedUserStep: currentUserStep, lastTurnHash: promptHash })
        return {}
      }

      const curLabel = `${NAMES[current.plannerEffort] || current.plannerEffort || '?'}/${NAMES[current.executorEffort] || current.executorEffort || '?'}`
      if (ctx.pty.isAvailable()) {
        const resumeHash = hashPrompt(RESUME_TRIGGER)
        const ipcRes = await ctx.pty.requestEffortSwitch({
          mode: 'orchestrator',
          planner,
          executor,
          prompt: text,
          resumePrompt: RESUME_TRIGGER,
          why: pick.why,
          interactive: mode === 'suggest',
          currentLabel: curLabel,
          conversationId: String(event.conversationId || ''),
          bypassFile: bpFile,
          bypassHash: resumeHash,
          autoStoreFile: path.join(ctx.paths.stateDir, `${MOD}.json`),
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

    // Standalone model mode
    const prompt = buildStandalonePrompt(text, lastReply, current.effort)
    const res = await ctx.modelComplete({ mod: MOD, role: 'judge', prompt })
    if (!res.ok) return {}
    const pick = parseStandalonePick(res.text)
    if (!pick) return {}

    const level = clampLevelForModel(pick.level, current.modelId || event.modelName || '', families)
    if (!level || level === current.effort) {
      await chat.patch({ lastClassifiedUserStep: currentUserStep, lastTurnHash: promptHash })
      return {}
    }

    const curLabel = NAMES[current.effort] || current.effort || '?'
    if (ctx.pty.isAvailable()) {
      const resumeHash = hashPrompt(RESUME_TRIGGER)
      const ipcRes = await ctx.pty.requestEffortSwitch({
        mode: 'standalone',
        standaloneLevel: level,
        prompt: text,
        resumePrompt: RESUME_TRIGGER,
        why: pick.why,
        interactive: mode === 'suggest',
        currentLabel: curLabel,
        conversationId: String(event.conversationId || ''),
        bypassFile: bpFile,
        bypassHash: resumeHash,
        autoStoreFile: path.join(ctx.paths.stateDir, `${MOD}.json`),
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
    const chat = ctx.chatState(MOD, event.conversationId)
    const cState = await chat.all()
    if (cState.frozen || !cState.watchNext) return {}

    const transcript = await ctx.parseTranscript(event.transcriptPath)
    const last = transcript.lastModelStep()
    if (!last || last.inputTokens === 0) return {}

    const check = shouldFreezeOnStep({
      watched: true,
      inputTokens: last.inputTokens,
      cacheReadTokens: last.cacheReadTokens,
    })
    await chat.set('watchNext', false)

    if (!check.bust) return {}

    await chat.set('frozen', true)
    await ctx.log({
      file: `${MOD}.log`,
      line: `cache alarm: ${last.model} rewrote ${check.wrote} tokens (read ${check.read}); freezing chat ${event.conversationId || ''}`,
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
