import { EffortScale } from './effort-scale.ts'

export interface ModelPickerState {
  found: boolean
  orchIdx: number
  isSelected: boolean
  focusedField: 'plannerModel' | 'plannerEffort' | 'executorModel' | 'executorEffort' | 'unknown'
  focusedEffort: string
  plannerEffort: string
  executorEffort: string
  block: string
}

export interface OrchestratorTarget {
  planner: string
  executor: string
}

const SWITCH_MODAL_RE = /^\s*Switch Model\b/i
const ORCH_ROW_RE = /\bOrchestrator\b/i
const ORCH_DOT_PREFIX_RE = /·\s*Orchestrator\b/i
const PLANNER_LINE_RE = /^\s*[▸>]?\s*Planner\b/i
const EXECUTOR_LINE_RE = /^\s*[▸>]?\s*Executor\b/i
const PLANNER_FOCUS_RE = /^\s*▸\s*Planner\b/i
const EXECUTOR_FOCUS_RE = /^\s*▸\s*Executor\b/i
const SELECTED_ROW_RE = /^\s*[>▸►›❯*]/
const AFTER_EFFORT_RE = /\bEffort\b(.*)$/i
const BRACKET_WORD_RE = /\[([a-zA-Z0-9_-]+)\]/
const TAIL_WORDS_RE = /([a-zA-Z]+)\s*$/

/**
 * Parses agy's /model Orchestrator UI dynamically against the active EffortScale and picks next navigation keys.
 */
export class ModelPickerParser {
  private readonly scale: EffortScale

  constructor(scale: EffortScale = new EffortScale()) {
    this.scale = scale
  }

  private extractRoleEffort(line: string): string {
    if (!line) return ''
    const afterMatch = AFTER_EFFORT_RE.exec(line)
    const seg = afterMatch ? afterMatch[1] : line

    const br = BRACKET_WORD_RE.exec(seg)
    if (br) {
      const n = this.scale.normalize(br[1])
      if (n) return n
    }

    const tail = TAIL_WORDS_RE.exec(seg.trim())
    if (tail) {
      const n = this.scale.normalize(tail[1])
      if (n) return n
    }

    for (const token of seg.split(/\s+/)) {
      const n = this.scale.normalize(token)
      if (n) return n
    }
    return ''
  }

  parse(lines: readonly string[]): ModelPickerState {
    const empty: ModelPickerState = {
      found: false,
      orchIdx: -1,
      isSelected: false,
      focusedField: 'unknown',
      focusedEffort: '',
      plannerEffort: '',
      executorEffort: '',
      block: '',
    }

    const rows = lines.map(l => String(l || '').replace(/[ \t\r]+$/, ''))
    const modalStart = rows.findIndex(r => SWITCH_MODAL_RE.test(r))
    if (modalStart < 0) return empty

    let orchIdx = -1
    for (let i = modalStart; i < rows.length; i += 1) {
      if (ORCH_ROW_RE.test(rows[i]) && !ORCH_DOT_PREFIX_RE.test(rows[i])) {
        orchIdx = i
        break
      }
    }
    if (orchIdx < 0) return empty

    const windowRows = rows.slice(orchIdx, orchIdx + 10)
    const orchLine = rows[orchIdx]
    const plannerLine = windowRows.find(r => PLANNER_LINE_RE.test(r)) || ''
    const executorLine = windowRows.find(r => EXECUTOR_LINE_RE.test(r)) || ''

    const isSelected = SELECTED_ROW_RE.test(orchLine) || Boolean(plannerLine && executorLine)
    let focusedField: ModelPickerState['focusedField'] = 'unknown'
    let focusedEffort = ''

    if (PLANNER_FOCUS_RE.test(plannerLine)) {
      const br = BRACKET_WORD_RE.exec(plannerLine)
      const norm = br ? this.scale.normalize(br[1]) : ''
      if (norm) {
        focusedField = 'plannerEffort'
        focusedEffort = norm
      } else {
        focusedField = 'plannerModel'
      }
    } else if (EXECUTOR_FOCUS_RE.test(executorLine)) {
      const br = BRACKET_WORD_RE.exec(executorLine)
      const norm = br ? this.scale.normalize(br[1]) : ''
      if (norm) {
        focusedField = 'executorEffort'
        focusedEffort = norm
      } else {
        focusedField = 'executorModel'
      }
    }

    return {
      found: true,
      orchIdx,
      isSelected,
      focusedField,
      focusedEffort,
      plannerEffort: this.extractRoleEffort(plannerLine),
      executorEffort: this.extractRoleEffort(executorLine),
      block: windowRows.join('\n'),
    }
  }

  nextKey(
    parsed: ModelPickerState,
    target: OrchestratorTarget,
    lockedFields: Record<string, string> = {},
  ): 'wait' | 'down' | 'tab' | 'left' | 'right' | 'enter' {
    if (!parsed.found) return 'wait'
    if (!parsed.isSelected) return 'down'

    const plannerOK =
      !target.planner ||
      parsed.plannerEffort === target.planner ||
      Boolean(lockedFields.plannerEffort && lockedFields.plannerEffort === parsed.plannerEffort)

    const executorOK =
      !target.executor ||
      parsed.executorEffort === target.executor ||
      Boolean(lockedFields.executorEffort && lockedFields.executorEffort === parsed.executorEffort)

    if (plannerOK && executorOK) return 'enter'

    if (parsed.focusedField === 'plannerEffort' && target.planner && !plannerOK) {
      const curIdx = this.scale.indexOf(parsed.focusedEffort)
      const dstIdx = this.scale.indexOf(target.planner)
      if (curIdx >= 0 && dstIdx >= 0 && curIdx !== dstIdx) {
        return dstIdx > curIdx ? 'right' : 'left'
      }
      return 'tab'
    }

    if (parsed.focusedField === 'executorEffort' && target.executor && !executorOK) {
      const curIdx = this.scale.indexOf(parsed.focusedEffort)
      const dstIdx = this.scale.indexOf(target.executor)
      if (curIdx >= 0 && dstIdx >= 0 && curIdx !== dstIdx) {
        return dstIdx > curIdx ? 'right' : 'left'
      }
      return 'tab'
    }

    return 'tab'
  }
}
