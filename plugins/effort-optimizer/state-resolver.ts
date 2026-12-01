import type { ScreenSnapshot, TranscriptSummary } from '../../sdk/ts/types.ts'
import { EffortScale } from './effort-scale.ts'

export interface CurrentEffortInfo {
  isOrchestrator: boolean
  modelId: string
  effort: string
  plannerModel: string
  plannerEffort: string
  executorModel: string
  executorEffort: string
  screenStale: boolean
}

const DEFAULT_EXECUTOR_HINTS = ['hydrogen', 'flash', 'haiku', 'mini', 'sonnet']

/**
 * Resolves Standalone vs Orchestrator state and active effort levels from ScreenSnapshot + TranscriptSummary.
 */
export class EffortStateResolver {
  private readonly scale: EffortScale
  private readonly executorHints: string[]

  constructor(scale: EffortScale, executorHints: readonly string[] = DEFAULT_EXECUTOR_HINTS) {
    this.scale = scale
    const cleaned = executorHints.map(h => h.toLowerCase().trim()).filter(Boolean)
    this.executorHints = cleaned.length > 0 ? cleaned : [...DEFAULT_EXECUTOR_HINTS]
  }

  private isExecutorModel(modelId: string): boolean {
    const low = modelId.toLowerCase()
    return this.executorHints.some(hint => low.includes(hint))
  }

  resolve(screenSnap: ScreenSnapshot | null, summary: TranscriptSummary, modelName = ''): CurrentEffortInfo {
    const mn = String(modelName || '').trim()
    const steps = summary.modelSteps || []
    const lastModel = steps.length > 0 ? steps[steps.length - 1].model : ''

    const recentFamilies: string[] = []
    const seenFams = new Set<string>()
    for (const step of steps.slice(-6)) {
      const fam = this.scale.stripFromModelId(step.model)
      if (fam && !seenFams.has(fam)) {
        seenFams.add(fam)
        recentFamilies.push(fam)
      }
    }

    const screenOrch = Boolean(screenSnap?.status?.isOrchestrator)
    const eventOrch = /orchestrator/i.test(mn)
    const multiFamilyOrch = recentFamilies.length >= 2
    const isOrchestrator = screenOrch || eventOrch || multiFamilyOrch

    const screenBadge = screenSnap?.status?.variantBadge ? this.scale.normalize(screenSnap.status.variantBadge) : ''
    const screenStale = Boolean(screenSnap?.status?.stale)

    if (!isOrchestrator) {
      const modelId = lastModel || screenSnap?.status?.modelLabel || mn
      const effort = this.scale.extractFromModelId(lastModel) || screenBadge || this.scale.extractFromModelId(mn)
      return {
        isOrchestrator: false,
        modelId,
        effort,
        plannerModel: '',
        plannerEffort: '',
        executorModel: '',
        executorEffort: '',
        screenStale,
      }
    }

    let plannerModel = ''
    let executorModel = ''
    for (let i = steps.length - 1; i >= 0; i -= 1) {
      const m = String(steps[i].model || '').trim()
      if (!m) continue
      if (this.isExecutorModel(m)) {
        if (!executorModel) executorModel = m
      } else if (!plannerModel) {
        plannerModel = m
      }
      if (plannerModel && executorModel) break
    }

    if (!plannerModel && screenSnap?.status?.plannerLabel) {
      plannerModel = screenSnap.status.plannerLabel
    }

    const plannerEffort = this.scale.extractFromModelId(plannerModel) || screenBadge
    const executorEffort = this.scale.extractFromModelId(executorModel)

    return {
      isOrchestrator: true,
      modelId: mn || plannerModel,
      effort: plannerEffort,
      plannerModel,
      plannerEffort,
      executorModel,
      executorEffort,
      screenStale,
    }
  }
}
