import type { ModelsCatalog, ModsConfig } from '../../sdk/ts/types.ts'

export const DEFAULT_EFFORT_ORDER = ['low', 'medium', 'high', 'xhigh', 'max'] as const

const HUMAN_LABELS: Record<string, string> = {
  low: 'Low',
  medium: 'Medium',
  high: 'High',
  xhigh: 'Extra high',
  max: 'Max',
}

/**
 * Dynamic effort/variant scale built from config.json and the live agy models catalog.
 */
export class EffortScale {
  private readonly order: string[]

  constructor(order: readonly string[] = DEFAULT_EFFORT_ORDER) {
    const seen = new Set<string>()
    const list: string[] = []
    for (const raw of order) {
      const n = EffortScale.normalizeToken(raw)
      if (n && !seen.has(n)) {
        seen.add(n)
        list.push(n)
      }
    }
    this.order = list.length > 0 ? list : [...DEFAULT_EFFORT_ORDER]
  }

  static fromConfigAndCatalog(cfg?: Partial<ModsConfig>, cat?: Partial<ModelsCatalog>): EffortScale {
    const base = Array.isArray(cfg?.effortOrder) && cfg.effortOrder.length > 0 ? cfg.effortOrder : [...DEFAULT_EFFORT_ORDER]
    const extra: string[] = []
    if (Array.isArray(cat?.discoveredLevels)) {
      extra.push(...cat.discoveredLevels)
    }
    if (cat?.families) {
      for (const lvls of Object.values(cat.families)) {
        if (Array.isArray(lvls)) extra.push(...lvls)
      }
    }
    return new EffortScale([...base, ...extra])
  }

  static normalizeToken(raw: string): string {
    const t = String(raw || '').toLowerCase().replace(/[^a-z]/g, '')
    if (!t) return ''
    if (t === 'extrahigh' || t === 'xhigh') return 'xhigh'
    return t
  }

  allLevels(): readonly string[] {
    return this.order
  }

  normalize(raw: unknown): string {
    if (typeof raw !== 'string') return ''
    const t = EffortScale.normalizeToken(raw)
    return this.order.includes(t) ? t : ''
  }

  indexOf(level: string): number {
    const n = this.normalize(level)
    return n ? this.order.indexOf(n) : -1
  }

  label(level: string): string {
    const n = this.normalize(level) || EffortScale.normalizeToken(level)
    if (!n) return '?'
    if (HUMAN_LABELS[n]) return HUMAN_LABELS[n]
    return n.charAt(0).toUpperCase() + n.slice(1)
  }

  extractFromModelId(modelId: string): string {
    const clean = String(modelId || '').trim().toLowerCase()
    const dash = clean.lastIndexOf('-')
    if (dash <= 0 || dash >= clean.length - 1) return ''
    return this.normalize(clean.slice(dash + 1))
  }

  stripFromModelId(modelId: string): string {
    const clean = String(modelId || '').trim().toLowerCase()
    const dash = clean.lastIndexOf('-')
    if (dash <= 0 || dash >= clean.length - 1) return clean
    const suf = this.normalize(clean.slice(dash + 1))
    return suf ? clean.slice(0, dash) : clean
  }
}
