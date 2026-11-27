import fs from 'node:fs/promises'
import path from 'node:path'

function switchesPath(paths) {
  return `${paths.modsDir}/switches.json`
}

async function writeAtomic(filePath, content) {
  await fs.mkdir(path.dirname(filePath), { recursive: true })
  const tmp = `${filePath}.${process.pid}.${Math.random().toString(36).slice(2)}.tmp`
  await fs.writeFile(tmp, content, 'utf8')
  await fs.rename(tmp, filePath)
}

/** Reads switches.json; returns {} when absent, throws if unreadable or invalid JSON. */
export async function readSwitches(paths) {
  const p = switchesPath(paths)
  let raw
  try {
    raw = await fs.readFile(p, 'utf8')
  } catch (err) {
    if (err && err.code === 'ENOENT') return {}
    throw err
  }
  const parsed = JSON.parse(raw)
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
    throw new Error('switches.json must be a JSON object')
  }
  return parsed
}

/** Fail-safe switch read returning {} on any error. */
export async function safeSwitches(paths) {
  try {
    return await readSwitches(paths)
  } catch {
    return {}
  }
}

/** Atomically merges keys into switches.json; null removes a key. */
export async function writeSwitches(paths, set) {
  const p = switchesPath(paths)
  let current = {}
  try {
    current = await readSwitches(paths)
  } catch (err) {
    if (!(err && err.code === 'ENOENT')) throw err
  }
  const next = { ...current }
  for (const [k, v] of Object.entries(set)) {
    if (v === null) delete next[k]
    else next[k] = v
  }
  await writeAtomic(p, `${JSON.stringify(next, null, 2)}\n`)
}

export const isModOff = (sw, name) => sw[name] === false
export const isModHidden = (sw, name) => sw[`${name}:hidden`] === true
