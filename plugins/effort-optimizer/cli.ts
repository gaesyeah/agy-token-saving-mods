#!/usr/bin/env node
import { execFileSync } from 'node:child_process'
import os from 'node:os'
import path from 'node:path'

const MOD = 'effort-optimizer'

function agyMods(args: string[]): string {
  const bins = ['agy-mods', `${os.homedir()}/.local/bin/agy-mods`, path.resolve(import.meta.dirname, '../../bin/agy-mods')]
  let lastErr: unknown
  for (const bin of bins) {
    try {
      return execFileSync(bin, args, { encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] }).trim()
    } catch (err) {
      lastErr = err
    }
  }
  throw lastErr instanceof Error ? lastErr : new Error('agy-mods binary not found')
}

const [arg = 'status', convId = process.env.ANTIGRAVITY_CONVERSATION_ID || ''] = process.argv.slice(2)
const cmd = arg.trim().toLowerCase()

const sw = JSON.parse(agyMods(['mods', 'switches']) || '{}') as Record<string, unknown>
if (sw[MOD] === false) {
  console.log('Effort Optimizer is off globally in switches.json. Turn it on with /mods on effort-optimizer.')
  process.exit(0)
}

if (cmd === 'auto' || cmd === 'suggest') {
  agyMods(['state', MOD, 'patch', JSON.stringify({ mode: cmd, enabled: true })])
  console.log(
    cmd === 'auto'
      ? 'Effort Optimizer: auto. Every prompt now switches effort automatically (requires running via agy-mods for live PTY switching).'
      : 'Effort Optimizer: suggest. Prompts needing another effort show a quick confirmation bar.',
  )
} else if (cmd === 'on' || cmd === 'off') {
  const enabled = cmd === 'on'
  const next = JSON.parse(agyMods(['state', MOD, 'patch', JSON.stringify({ enabled })]) || '{}') as Record<string, unknown>
  console.log(enabled ? `Effort Optimizer is on (${String(next.mode || 'suggest')}).` : 'Effort Optimizer is off.')
} else if (cmd === 'unfreeze') {
  if (!convId) {
    console.log('No conversationId provided to unfreeze.')
  } else {
    agyMods(['chat-state', MOD, convId, 'patch', JSON.stringify({ frozen: false, watchNext: false })])
    console.log(`Effort Optimizer unfrozen for conversation ${convId}.`)
  }
} else {
  const cfg = JSON.parse(agyMods(['state', MOD, 'all']) || '{}') as Record<string, unknown>
  const mode = cfg.mode === 'auto' ? 'auto' : 'suggest'
  const enabled = cfg.enabled !== false
  const chat = convId ? (JSON.parse(agyMods(['chat-state', MOD, convId, 'all']) || '{}') as Record<string, unknown>) : {}
  const frozen = Boolean(chat.frozen)
  const spend = JSON.parse(agyMods(['mods', 'spend', '--json']) || '{"today":[]}') as {
    today?: Array<{ mod: string; calls: number; usd: number }>
  }
  const myToday = (spend.today || []).filter(r => r.mod === MOD)
  const calls = myToday.reduce((a, r) => a + r.calls, 0)
  const usd = myToday.reduce((a, r) => a + r.usd, 0)

  console.log([
    `Effort Optimizer: ${enabled ? 'on' : 'off'}, mode: ${mode}${frozen ? ' (FROZEN by Cache Alarm in this chat)' : ''}.`,
    `PTY Supervisor: ${process.env.AGY_MODS_SOCK ? 'active' : 'inactive (running without agy-mods; advisory mode)'}.`,
    `Judge today: ${calls} calls (~$${usd.toFixed(4)} list equiv).`,
    'Commands: /effort-optimizer auto | suggest | on | off | unfreeze | status',
  ].join('\n'))
}
