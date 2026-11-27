import { spawn } from 'node:child_process'
import fs from 'node:fs/promises'
import path from 'node:path'
import { extractEffortFromModelId, stripEffortFromModelId } from './transcript.mjs'

export const LEVEL_ORDER = ['low', 'medium', 'high', 'xhigh', 'max']

const ANSI_RE = /\x1b\[[0-9;?]*[a-zA-Z]/g
const MODEL_LINE_RE = /^([a-z0-9][a-z0-9._-]+)\s+(.+)$/i

function normEffort(s) {
  const t = String(s || '').toLowerCase().replace(/[^a-z]/g, '')
  if (t === 'extrahigh' || t === 'xhigh') return 'xhigh'
  return LEVEL_ORDER.includes(t) ? t : ''
}

/**
 * Parses `agy models` stdout into `{ [family]: EffortLevel[] }`, sorted by LEVEL_ORDER.
 */
export function parseAgyModelsOutput(stdout) {
  const sets = new Map()
  const clean = String(stdout || '').replace(ANSI_RE, '')

  for (const rawLine of clean.split('\n')) {
    const line = (rawLine.split('\r').pop() || '').trim()
    if (!line) continue
    const m = MODEL_LINE_RE.exec(line)
    if (!m) continue
    const id = m[1].toLowerCase()
    const effort = extractEffortFromModelId(id)
    if (!effort) continue
    const family = stripEffortFromModelId(id)
    if (!family) continue
    if (!sets.has(family)) sets.set(family, new Set())
    sets.get(family).add(effort)
  }

  const families = {}
  for (const [family, set] of sets.entries()) {
    families[family] = [...set].sort((a, b) => LEVEL_ORDER.indexOf(a) - LEVEL_ORDER.indexOf(b))
  }
  return families
}

export function fetchModelsCatalog({ agyBin = process.env.AGY_BIN || 'agy', timeoutMs = 8000 } = {}) {
  return new Promise(resolve => {
    let stdout = ''
    let settled = false
    const child = spawn(agyBin, ['models'], {
      env: { ...process.env, AGY_MODS_HELPER: '1' },
      stdio: ['ignore', 'pipe', 'ignore'],
    })
    const timer = setTimeout(() => {
      if (settled) return
      settled = true
      child.kill('SIGKILL')
      resolve(parseAgyModelsOutput(stdout))
    }, timeoutMs)

    child.stdout.on('data', d => { stdout += d.toString('utf8') })
    child.on('error', () => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      resolve({})
    })
    child.on('close', () => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      resolve(parseAgyModelsOutput(stdout))
    })
  })
}

async function writeAtomicJson(filePath, data) {
  await fs.mkdir(path.dirname(filePath), { recursive: true })
  const tmp = `${filePath}.${process.pid}.${Math.random().toString(36).slice(2)}.tmp`
  await fs.writeFile(tmp, `${JSON.stringify(data, null, 2)}\n`, 'utf8')
  await fs.rename(tmp, filePath)
}

async function refreshAndSave(cacheFile) {
  const families = await fetchModelsCatalog()
  if (Object.keys(families).length === 0) return null
  const payload = { fetchedAt: Date.now(), families }
  await writeAtomicJson(cacheFile, payload).catch(() => undefined)
  return payload
}

/**
 * Returns cached `{ fetchedAt, families }` from `agy models`.
 * Never throws; returns `{ fetchedAt: 0, families: {} }` if unavailable.
 */
export async function getModelsCatalog(paths, { maxAgeMs = 12 * 3600_000, refresh = false, backgroundRefresh = false } = {}) {
  const cacheFile = `${paths.stateDir}/models-cache.json`
  let cached = null
  try {
    const parsed = JSON.parse(await fs.readFile(cacheFile, 'utf8'))
    if (parsed && typeof parsed === 'object' && parsed.families && typeof parsed.families === 'object') {
      cached = { fetchedAt: Number(parsed.fetchedAt || 0), families: parsed.families }
    }
  } catch {
    cached = null
  }

  const fresh = cached && !refresh && Date.now() - cached.fetchedAt < maxAgeMs && Object.keys(cached.families).length > 0
  if (fresh) return cached

  if (backgroundRefresh) {
    void refreshAndSave(cacheFile)
    return cached || { fetchedAt: 0, families: {} }
  }

  const fetched = await refreshAndSave(cacheFile)
  return fetched || cached || { fetchedAt: 0, families: {} }
}

/**
 * Clamps a target effort level to the closest level supported by `modelId` in `families`.
 * When `families` is empty or the model is unknown, returns the normalized level unchanged.
 */
export function clampEffortFromCatalog(level, modelId = '', families = {}) {
  const lvl = normEffort(level)
  if (!lvl) return ''
  const entries = Object.entries(families || {})
  if (entries.length === 0) return lvl

  const raw = String(modelId || '').toLowerCase().trim()
  const base = stripEffortFromModelId(raw)

  let supported = null
  if (base && Array.isArray(families[base]) && families[base].length > 0) {
    supported = families[base]
  } else if (raw) {
    const sorted = entries
      .filter(([, lvls]) => Array.isArray(lvls) && lvls.length > 0)
      .sort((a, b) => b[0].length - a[0].length)
    for (const [fam, lvls] of sorted) {
      if (raw.includes(fam) || fam.includes(base || raw)) {
        supported = lvls
        break
      }
      // Match short planner labels like "neon", "hydrogen", "carbon", "argon", "flash".
      const tokens = fam.split(/[-_\s]+/).filter(t => t.length >= 4 && !/^(gemini|claude|pro)$/i.test(t))
      if (tokens.some(t => raw.includes(t))) {
        supported = lvls
        break
      }
    }
  }

  if (!supported || supported.length === 0) return lvl
  if (supported.includes(lvl)) return lvl

  const targetIdx = LEVEL_ORDER.indexOf(lvl)
  let best = supported[0]
  let bestDist = Infinity
  for (const cand of supported) {
    const idx = LEVEL_ORDER.indexOf(cand)
    if (idx < 0) continue
    const dist = Math.abs(idx - targetIdx)
    if (dist < bestDist || (dist === bestDist && idx < LEVEL_ORDER.indexOf(best))) {
      best = cand
      bestDist = dist
    }
  }
  return best
}
