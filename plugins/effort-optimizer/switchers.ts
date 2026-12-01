import type { ModLoggerAPI, PTYLeaseAPI } from '../../sdk/ts/types.ts'
import { EffortScale } from './effort-scale.ts'
import { ModelPickerParser } from './picker-parser.ts'

const NAV_KEYS = {
  tab: '\t',
  down: '\x1b[B',
  right: '\x1b[C',
  left: '\x1b[D',
  enter: '\r',
  esc: '\x1b',
} as const

export interface SwitchTarget {
  standaloneLevel?: string
  planner?: string
  executor?: string
}

export interface EffortSwitcher {
  apply(lease: PTYLeaseAPI, target: SwitchTarget): Promise<boolean>
}

function sleep(ms: number): Promise<void> {
  return new Promise(resolve => setTimeout(resolve, ms))
}

/**
 * Navigates agy's `/model` Orchestrator picker over generic PTY primitives.
 */
export class OrchestratorEffortSwitcher implements EffortSwitcher {
  private readonly parser: ModelPickerParser
  private readonly logger?: ModLoggerAPI

  constructor(scale: EffortScale, logger?: ModLoggerAPI) {
    this.parser = new ModelPickerParser(scale)
    this.logger = logger
  }

  async apply(lease: PTYLeaseAPI, target: SwitchTarget): Promise<boolean> {
    const planner = target.planner || ''
    const executor = target.executor || ''

    await lease.sendKeys('/model')
    await sleep(180)
    await lease.sendKeys(NAV_KEYS.enter)

    const deadline = Date.now() + 3000
    let steps = 0
    let sawPicker = false
    let lastAttempt = { field: '', value: '', dir: '', repeats: 0 }
    const locked: Record<string, string> = {}

    while (Date.now() < deadline && steps < 28) {
      await sleep(70)
      const snap = await lease.readScreen()
      if (!snap) continue

      const parsed = this.parser.parse(snap.lines)
      if (!parsed.found) continue
      sawPicker = true

      const action = this.parser.nextKey(parsed, { planner, executor }, locked)
      if (action === 'enter') {
        await lease.sendKeys(NAV_KEYS.enter)
        await sleep(220)
        await this.logger?.info(`orchestrator /model switched -> planner=${planner || '?'} executor=${executor || '?'} (steps=${steps})`)
        return true
      }
      if (action === 'wait') continue

      if (
        (action === 'left' || action === 'right') &&
        (parsed.focusedField === 'plannerEffort' || parsed.focusedField === 'executorEffort')
      ) {
        if (lastAttempt.field === parsed.focusedField && lastAttempt.value === parsed.focusedEffort && lastAttempt.dir === action) {
          lastAttempt.repeats += 1
          if (lastAttempt.repeats >= 3) {
            locked[parsed.focusedField] = parsed.focusedEffort
            await this.logger?.debug(`slider ceiling/floor locked ${parsed.focusedField}=${parsed.focusedEffort}`)
            lastAttempt = { field: '', value: '', dir: '', repeats: 0 }
            continue
          }
        } else {
          lastAttempt = { field: parsed.focusedField, value: parsed.focusedEffort, dir: action, repeats: 1 }
        }
      } else {
        lastAttempt = { field: '', value: '', dir: '', repeats: 0 }
      }

      const seq = NAV_KEYS[action]
      if (seq) {
        await lease.sendKeys(seq)
      }
      steps += 1
    }

    if (sawPicker) {
      await lease.sendKeys(NAV_KEYS.esc)
    }
    await this.logger?.warn(`orchestrator /model navigation timed out (steps=${steps}, sawPicker=${sawPicker})`)
    return false
  }
}

/**
 * Runs `/effort <level>` in standalone sessions and automatically falls back to Orchestrator `/model` on "not adjustable".
 */
export class StandaloneEffortSwitcher implements EffortSwitcher {
  private readonly scale: EffortScale
  private readonly orchFallback: OrchestratorEffortSwitcher
  private readonly logger?: ModLoggerAPI

  constructor(scale: EffortScale, orchFallback: OrchestratorEffortSwitcher, logger?: ModLoggerAPI) {
    this.scale = scale
    this.orchFallback = orchFallback
    this.logger = logger
  }

  async apply(lease: PTYLeaseAPI, target: SwitchTarget): Promise<boolean> {
    const level = this.scale.normalize(target.standaloneLevel || '')
    if (!level) return false

    await lease.sendKeys(`/effort ${level}`)
    await sleep(150)
    await lease.sendKeys(NAV_KEYS.enter)

    const deadline = Date.now() + 900
    while (Date.now() < deadline) {
      await sleep(75)
      const snap = await lease.readScreen()
      if (!snap) continue

      const badge = this.scale.normalize(snap.status.variantBadge || '')
      if (!snap.status.stale && badge === level) {
        await this.logger?.info(`standalone /effort switched -> ${level}`)
        return true
      }

      const tailText = (snap.status.rawLines || []).join('\n').toLowerCase()
      if (tailText.includes('not adjustable')) {
        await this.logger?.warn(`/effort ${level} returned "not adjustable"; falling back to Orchestrator /model picker`)
        return this.orchFallback.apply(lease, { planner: level, executor: level })
      }
    }

    await this.logger?.debug(`standalone /effort ${level} completed without confirmation badge`)
    return true
  }
}
