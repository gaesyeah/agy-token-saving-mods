import fs from 'node:fs/promises'

const EFFORT_SUFFIX_RE = /-(low|medium|high|xhigh|max)$/i

export function extractEffortFromModelId(modelId) {
  if (!modelId || typeof modelId !== 'string') return ''
  const m = EFFORT_SUFFIX_RE.exec(modelId.trim())
  return m ? m[1].toLowerCase() : ''
}

export function stripEffortFromModelId(modelId) {
  if (!modelId || typeof modelId !== 'string') return ''
  return modelId.trim().replace(EFFORT_SUFFIX_RE, '')
}

export function parseTranscriptText(raw) {
  const userInputs = []
  const modelSteps = []

  for (const line of String(raw || '').split('\n')) {
    const trimmed = line.trim()
    if (!trimmed) continue
    let entry
    try {
      entry = JSON.parse(trimmed)
    } catch {
      continue
    }
    if (!entry || typeof entry !== 'object') continue

    const stepIndex = typeof entry.step_index === 'number' ? entry.step_index : -1
    if (entry.type === 'USER_INPUT' || entry.source === 'USER_EXPLICIT') {
      const content = typeof entry.content === 'string' ? entry.content : ''
      const clean = content.replace(/^<USER_REQUEST>\s*|\s*<\/USER_REQUEST>$/g, '').trim()
      userInputs.push({ stepIndex, text: clean })
      continue
    }

    if (entry.type === 'PLANNER_RESPONSE' || (entry.source === 'MODEL' && typeof entry.model === 'string' && entry.model)) {
      modelSteps.push({
        stepIndex,
        model: String(entry.model || ''),
        inputTokens: Number(entry.input_tokens ?? 0),
        cacheReadTokens: Number(entry.cache_read_tokens ?? 0),
        outputTokens: Number(entry.output_tokens ?? 0),
        thinkingTokens: Number(entry.thinking_tokens ?? 0),
        content: typeof entry.content === 'string' ? entry.content : '',
      })
    }
  }

  return {
    userInputs,
    modelSteps,
    lastUserStep() {
      return userInputs.length ? userInputs[userInputs.length - 1] : null
    },
    lastAssistantText(maxChars = 1200) {
      for (let i = modelSteps.length - 1; i >= 0; i -= 1) {
        const t = modelSteps[i].content.trim()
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
    detectCurrentEffort(modelName = '') {
      const mn = String(modelName || '')
      const last = modelSteps.length ? modelSteps[modelSteps.length - 1] : null
      const recentFamilies = new Set(modelSteps.slice(-6).map(s => stripEffortFromModelId(s.model)).filter(Boolean))
      const isOrchestrator =
        /orchestrator/i.test(mn) ||
        (recentFamilies.size >= 2 && recentFamilies.has('gemini-4-hydrogen'))

      if (!isOrchestrator) {
        const modelId = last?.model || mn
        return {
          isOrchestrator: false,
          modelId,
          effort: extractEffortFromModelId(modelId),
          plannerModel: '',
          plannerEffort: '',
          executorModel: '',
          executorEffort: '',
        }
      }

      // In Orchestrator, Hydrogen acts as executor and Neon/Carbon/Argon acts as planner.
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
        effort: extractEffortFromModelId(plannerModel),
        plannerModel,
        plannerEffort: extractEffortFromModelId(plannerModel),
        executorModel,
        executorEffort: extractEffortFromModelId(executorModel),
      }
    },
  }
}

export async function parseTranscript(filePath) {
  if (!filePath) return parseTranscriptText('')
  try {
    const raw = await fs.readFile(filePath, 'utf8')
    return parseTranscriptText(raw)
  } catch {
    return parseTranscriptText('')
  }
}
