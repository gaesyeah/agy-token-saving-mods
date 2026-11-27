import xtermPkg from '@xterm/headless'

const { Terminal } = xtermPkg

const EFFORT_WORD_RE = /\b(low|medium|high|xhigh|max)\b/i
const BRACKET_EFFORT_RE = /\[(low|medium|high|xhigh|max)\]/i
const LEVEL_ORDER = ['low', 'medium', 'high', 'xhigh', 'max']

export function createVirtualScreen(cols = 120, rows = 40) {
  const term = new Terminal({ cols, rows, allowProposedApi: true, scrollback: 200 })

  return {
    feed(chunk) {
      if (!chunk) return
      const data = typeof chunk === 'string' ? chunk : chunk.toString('utf8')
      term.write(data)
    },
    flush() {
      return new Promise(resolve => term.write('', resolve))
    },
    resize(newCols, newRows) {
      if (newCols > 0 && newRows > 0) {
        term.resize(newCols, newRows)
      }
    },
    getLines() {
      const buf = term.buffer.active
      const lines = []
      for (let i = 0; i < term.rows; i += 1) {
        const line = buf.getLine(buf.baseY + i)
        lines.push(line ? line.translateToString(true) : '')
      }
      return lines
    },
    async readStatusLine() {
      await new Promise(resolve => term.write('', resolve))
      return parseStatusFromLines(this.getLines())
    },
  }
}

export function parseStatusFromLines(lines) {
  const clean = lines.map(l => l.trimEnd()).filter(Boolean)
  const tail = clean.slice(-8)
  const joined = tail.join('\n')

  let isOrchestrator = false
  let modelLabel = ''
  let plannerLabel = ''
  let effortBadge = ''

  for (let i = tail.length - 1; i >= 0; i -= 1) {
    const line = tail[i]
    // Status line format in agy v1.5.18: "auto · Orchestrator · Gemini 4 Neon · high"
    const orchMatch = /\bOrchestrator\s*·\s*([^·\n]+?)(?:\s*·\s*(low|medium|high|xhigh|max))?\s*$/i.exec(line)
    if (orchMatch) {
      isOrchestrator = true
      modelLabel = line.trim()
      plannerLabel = orchMatch[1].trim()
      if (orchMatch[2]) effortBadge = orchMatch[2].toLowerCase()
      break
    }
    if (/\bOrchestrator\b/i.test(line)) {
      isOrchestrator = true
      modelLabel = line.trim()
      const pm = /Orchestrator\s*\(([^)]+)\)/i.exec(line)
      if (pm) plannerLabel = pm[1].trim()
      break
    }
    const mm = /(Gemini\s+[\d.]+\s+\w+|Claude\s+\w+\s+[\d.]+|GPT-OSS\s+\S+)(?:\s*(?:\(|·\s*)(Low|Medium|High|XHigh|Max)\)?)?/i.exec(line)
    if (mm) {
      modelLabel = mm[0].trim()
      if (mm[2]) effortBadge = mm[2].toLowerCase()
      break
    }
  }

  if (!effortBadge) {
    const em = /Effort[:\s]+(Low|Medium|High|XHigh|Max)/i.exec(joined)
    if (em) effortBadge = em[1].toLowerCase()
  }

  return {
    rawLines: tail,
    modelLabel,
    isOrchestrator,
    plannerLabel: plannerLabel || undefined,
    effortBadge: effortBadge || undefined,
  }
}

function extractRoleEffort(line) {
  if (!line) return ''
  const afterEffort = /\bEffort\b(.*)$/i.exec(line)?.[1] || line
  const bracketed = BRACKET_EFFORT_RE.exec(afterEffort)
  if (bracketed) return bracketed[1].toLowerCase()
  const trailing = EFFORT_WORD_RE.exec(afterEffort)
  return trailing ? trailing[1].toLowerCase() : ''
}

/**
 * Pure parser for the /model picker modal lines, calibrated against agy v1.5.18:
 *   > Orchestrator          (current)
 *   ▸ Planner   ◂ [Gemini 4 Neon] ▸      1 of 4    Effort    ●━━━━━━━●━━━━━━━◉───────○    high
 *     Executor     Gemini 4 Hydrogen     1 of 2    Effort    ●━━━━━━━●━━━━━━━◉───────○    high
 */
export function parseModelPicker(lines) {
  const rows = lines.map(l => l.replace(/\s+$/, ''))
  const modalStart = rows.findIndex(l => /^\s*Switch Model\b/i.test(l))
  if (modalStart < 0) return { found: false, rows }

  const modalRows = rows.slice(modalStart)
  const relOrchIdx = modalRows.findIndex(l => /\bOrchestrator\b/i.test(l) && !/·\s*Orchestrator\b/i.test(l))
  if (relOrchIdx < 0) return { found: false, rows }
  const orchIdx = modalStart + relOrchIdx

  const windowRows = rows.slice(Math.max(0, orchIdx), Math.min(rows.length, orchIdx + 10))
  const orchLine = rows[orchIdx]
  const plannerLine = windowRows.find(l => /^\s*[▸>]?\s*Planner\b/i.test(l)) || ''
  const executorLine = windowRows.find(l => /^\s*[▸>]?\s*Executor\b/i.test(l)) || ''

  const isSelected = /^\s*[>▸►›❯*]/.test(orchLine) || Boolean(plannerLine && executorLine)

  let focusedField = 'unknown'
  let focusedEffort = ''

  if (/^\s*▸\s*Planner\b/i.test(plannerLine)) {
    const br = BRACKET_EFFORT_RE.exec(plannerLine)
    if (br) {
      focusedField = 'plannerEffort'
      focusedEffort = br[1].toLowerCase()
    } else {
      focusedField = 'plannerModel'
    }
  } else if (/^\s*▸\s*Executor\b/i.test(executorLine)) {
    const br = BRACKET_EFFORT_RE.exec(executorLine)
    if (br) {
      focusedField = 'executorEffort'
      focusedEffort = br[1].toLowerCase()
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
    plannerEffort: extractRoleEffort(plannerLine),
    executorEffort: extractRoleEffort(executorLine),
    block: windowRows.join('\n'),
  }
}

/**
 * Pure step planner for navigating the /model Orchestrator sliders.
 * `lockedFields` records sliders that hit their ceiling/floor so navigation advances without timing out.
 * Returns: 'down' | 'tab' | 'left' | 'right' | 'enter' | 'wait'.
 */
export function nextKeyForOrchestrator(parsed, target, lockedFields = {}) {
  if (!parsed?.found) return 'wait'
  if (!parsed.isSelected) return 'down'

  const wantPlanner = target.planner
  const wantExecutor = target.executor

  const plannerOk =
    !wantPlanner ||
    parsed.plannerEffort === wantPlanner ||
    (lockedFields.plannerEffort && lockedFields.plannerEffort === parsed.plannerEffort)
  const executorOk =
    !wantExecutor ||
    parsed.executorEffort === wantExecutor ||
    (lockedFields.executorEffort && lockedFields.executorEffort === parsed.executorEffort)

  if (plannerOk && executorOk) {
    return 'enter'
  }

  if (parsed.focusedField === 'plannerEffort' && wantPlanner && !plannerOk) {
    const curIdx = LEVEL_ORDER.indexOf(parsed.focusedEffort)
    const dstIdx = LEVEL_ORDER.indexOf(wantPlanner)
    if (curIdx >= 0 && dstIdx >= 0 && curIdx !== dstIdx) {
      return dstIdx > curIdx ? 'right' : 'left'
    }
    return 'tab'
  }

  if (parsed.focusedField === 'executorEffort' && wantExecutor && !executorOk) {
    const curIdx = LEVEL_ORDER.indexOf(parsed.focusedEffort)
    const dstIdx = LEVEL_ORDER.indexOf(wantExecutor)
    if (curIdx >= 0 && dstIdx >= 0 && curIdx !== dstIdx) {
      return dstIdx > curIdx ? 'right' : 'left'
    }
    return 'tab'
  }

  // On plannerModel / executorModel / unknown: advance to the next field with Tab.
  return 'tab'
}
