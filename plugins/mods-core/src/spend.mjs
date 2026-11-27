import { createStore } from './state.mjs'

// Reference list-price cards per 1M tokens (used for spend estimation; subscription users still track token counts).
const PRICES = [
  { pattern: 'gemini-3\\.8-flash|flash', name: 'Gemini Flash', input: 0.1, output: 0.4, cacheRead: 0.01 },
  { pattern: 'hydrogen', name: 'Gemini 4 Hydrogen', input: 0.15, output: 0.6, cacheRead: 0.015 },
  { pattern: 'argon', name: 'Gemini 4 Argon', input: 1.0, output: 5.0, cacheRead: 0.1 },
  { pattern: 'carbon', name: 'Gemini 4 Carbon', input: 2.0, output: 10.0, cacheRead: 0.2 },
  { pattern: 'neon', name: 'Gemini 4 Neon', input: 3.0, output: 15.0, cacheRead: 0.3 },
  { pattern: 'opus', name: 'Claude Opus', input: 4.0, output: 20.0, cacheRead: 0.2 },
  { pattern: 'sonnet', name: 'Claude Sonnet', input: 2.0, output: 10.0, cacheRead: 0.2 },
  { pattern: 'haiku', name: 'Claude Haiku', input: 1.0, output: 5.0, cacheRead: 0.1 },
]

function entryOf(model) {
  return PRICES.find(p => new RegExp(p.pattern, 'i').test(model))
}

export const familyOf = model => entryOf(model)?.name ?? model

export function usdOf(model, u = {}) {
  const e = entryOf(model)
  if (!e) return 0
  const cacheRead = u.cache_read_tokens ?? u.cache_read_input_tokens ?? 0
  const rawInput = u.input_tokens ?? 0
  const uncachedInput = Math.max(0, rawInput - cacheRead)
  const output = (u.output_tokens ?? 0) + (u.thinking_tokens ?? 0)
  return (uncachedInput * e.input + output * e.output + cacheRead * e.cacheRead) / 1e6
}

export function dayKey(ms = Date.now()) {
  const d = new Date(ms)
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}

export function addCall(day, mod, model, u = {}) {
  const fam = familyOf(model)
  const was = day[mod]?.[fam] ?? { calls: 0, in: 0, out: 0, usd: 0 }
  const totalIn = u.input_tokens ?? 0
  const totalOut = (u.output_tokens ?? 0) + (u.thinking_tokens ?? 0)
  return {
    ...day,
    [mod]: {
      ...(day[mod] ?? {}),
      [fam]: {
        calls: was.calls + 1,
        in: was.in + totalIn,
        out: was.out + totalOut,
        usd: was.usd + usdOf(model, u),
      },
    },
  }
}

export function rowsOf(days) {
  const sum = new Map()
  for (const day of days) {
    if (!day || typeof day !== 'object') continue
    for (const [mod, models] of Object.entries(day)) {
      for (const [model, t] of Object.entries(models || {})) {
        const k = `${mod}|${model}`
        const r = sum.get(k) ?? { mod, model, calls: 0, in: 0, out: 0, usd: 0 }
        sum.set(k, {
          ...r,
          calls: r.calls + (t.calls ?? 0),
          in: r.in + (t.in ?? 0),
          out: r.out + (t.out ?? 0),
          usd: r.usd + (t.usd ?? 0),
        })
      }
    }
  }
  return [...sum.values()].sort((a, b) => b.usd - a.usd || b.calls - a.calls)
}

export async function spent(paths, { mod, model, usage }) {
  try {
    const store = createStore(paths, 'mods-spend')
    const now = Date.now()
    const all = await store.all()
    const cutoff = dayKey(now - 13 * 86_400_000)
    const kept = Object.fromEntries(Object.entries(all).filter(([d]) => d >= cutoff))
    const key = dayKey(now)
    const next = { ...kept, [key]: addCall(kept[key] ?? {}, mod, model, usage) }
    await store.set(key, next[key])
    for (const oldKey of Object.keys(all)) {
      if (oldKey < cutoff) await store.set(oldKey, undefined)
    }
  } catch {
    // Non-fatal.
  }
}

export async function spendSummary(paths) {
  const store = createStore(paths, 'mods-spend')
  const now = Date.now()
  const all = await store.all()
  const todayKey = dayKey(now)
  const weekCutoff = dayKey(now - 6 * 86_400_000)
  const weekDays = Object.entries(all)
    .filter(([d]) => d >= weekCutoff)
    .map(([, day]) => day)
  return {
    today: rowsOf([all[todayKey] ?? {}]),
    week: rowsOf(weekDays),
  }
}
