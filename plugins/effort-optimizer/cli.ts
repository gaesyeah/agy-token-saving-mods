#!/usr/bin/env node
import fs from 'node:fs/promises'
import os from 'node:os'
import path from 'node:path'

const MOD = 'effort-optimizer'
const home = (process.env.AGY_MODS_HOME || os.homedir()).replace(/\\/g, '/').replace(/\/+$/, '')
const modsDir = `${home}/.gemini/mods`
const stateDir = `${modsDir}/state`

async function readJson(filePath: string): Promise<Record<string, unknown>> {
  try {
    const parsed = JSON.parse(await fs.readFile(filePath, 'utf8'))
    return parsed && typeof parsed === 'object' && !Array.isArray(parsed) ? (parsed as Record<string, unknown>) : {}
  } catch {
    return {}
  }
}

async function writeAtomicJson(filePath: string, data: Record<string, unknown>) {
  await fs.mkdir(path.dirname(filePath), { recursive: true })
  const tmp = `${filePath}.${process.pid}.${Math.random().toString(36).slice(2)}.tmp`
  await fs.writeFile(tmp, `${JSON.stringify(data, null, 2)}\n`, 'utf8')
  await fs.rename(tmp, filePath)
}

function safeName(s: string): string {
  return String(s || 'session').replace(/[^a-zA-Z0-9._-]/g, '_')
}

const [arg = 'status', convId = process.env.ANTIGRAVITY_CONVERSATION_ID || ''] = process.argv.slice(2)
const cmd = arg.trim().toLowerCase()

const sw = await readJson(`${modsDir}/switches.json`)
if (sw[MOD] === false) {
  console.log('Effort Optimizer is off globally in switches.json. Turn it on with /mods on effort-optimizer.')
  process.exit(0)
}

const storePath = `${stateDir}/${MOD}.json`
if (cmd === 'auto' || cmd === 'suggest') {
  const cur = await readJson(storePath)
  await writeAtomicJson(storePath, { ...cur, mode: cmd, enabled: true })
  console.log(
    cmd === 'auto'
      ? 'Effort Optimizer: auto. Every prompt now switches effort automatically (requires running via agy-mods for live PTY switching).'
      : 'Effort Optimizer: suggest. Prompts needing another effort show a quick confirmation bar.',
  )
} else if (cmd === 'on' || cmd === 'off') {
  const enabled = cmd === 'on'
  const cur = await readJson(storePath)
  await writeAtomicJson(storePath, { ...cur, enabled })
  console.log(enabled ? `Effort Optimizer is on (${String(cur.mode || 'suggest')}).` : 'Effort Optimizer is off.')
} else if (cmd === 'unfreeze') {
  if (!convId) {
    console.log('No conversationId provided to unfreeze.')
  } else {
    const chatPath = `${stateDir}/chats/${MOD}-${safeName(convId)}.json`
    const cur = await readJson(chatPath)
    await writeAtomicJson(chatPath, { ...cur, frozen: false, watchNext: false })
    console.log(`Effort Optimizer unfrozen for conversation ${convId}.`)
  }
} else {
  const cfg = await readJson(storePath)
  const mode = cfg.mode === 'auto' ? 'auto' : 'suggest'
  const enabled = cfg.enabled !== false
  const chatPath = convId ? `${stateDir}/chats/${MOD}-${safeName(convId)}.json` : ''
  const frozen = chatPath ? Boolean((await readJson(chatPath)).frozen) : false

  const spendData = await readJson(`${stateDir}/mods-spend.json`)
  const d = new Date()
  const todayKey = `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
  const todayMod = ((spendData[todayKey] as Record<string, Record<string, { calls?: number; usd?: number }>> | undefined)?.[MOD]) || {}
  const calls = Object.values(todayMod).reduce((a, r) => a + (r.calls || 0), 0)
  const usd = Object.values(todayMod).reduce((a, r) => a + (r.usd || 0), 0)

  console.log([
    `Effort Optimizer: ${enabled ? 'on' : 'off'}, mode: ${mode}${frozen ? ' (FROZEN by Cache Alarm in this chat)' : ''}.`,
    `PTY Supervisor: ${process.env.AGY_MODS_SOCK ? 'active' : 'inactive (running without agy-mods; advisory mode)'}.`,
    `Judge today: ${calls} calls (~$${usd.toFixed(4)} list equiv).`,
    'Commands: /effort-optimizer auto | suggest | on | off | unfreeze | status',
  ].join('\n'))
}
