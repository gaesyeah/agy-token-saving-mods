#!/usr/bin/env node
import { getPaths } from '../mods-core/src/paths.mjs'
import { spendSummary } from '../mods-core/src/spend.mjs'
import { createChatState, createStore } from '../mods-core/src/state.mjs'
import { isModOff, safeSwitches } from '../mods-core/src/switches.mjs'

const MOD = 'effort-optimizer'
const paths = getPaths()
const store = createStore(paths, MOD)
const [arg = 'status', convId = process.env.ANTIGRAVITY_CONVERSATION_ID || ''] = process.argv.slice(2)
const cmd = arg.trim().toLowerCase()

const sw = await safeSwitches(paths)
if (isModOff(sw, MOD)) {
  console.log('Effort Optimizer is off globally in switches.json. Turn it on with /mods on effort-optimizer.')
  process.exit(0)
}

if (cmd === 'auto' || cmd === 'suggest') {
  await store.patch({ mode: cmd, enabled: true })
  console.log(
    cmd === 'auto'
      ? 'Effort Optimizer: auto. Every prompt now switches effort automatically (requires running via agy-mods for live PTY switching).'
      : 'Effort Optimizer: suggest. Prompts needing another effort show a quick confirmation bar.',
  )
} else if (cmd === 'on' || cmd === 'off') {
  const enabled = cmd === 'on'
  await store.set('enabled', enabled)
  console.log(enabled ? `Effort Optimizer is on (${(await store.get('mode')) || 'suggest'}).` : 'Effort Optimizer is off.')
} else if (cmd === 'unfreeze') {
  if (!convId) {
    console.log('No conversationId provided to unfreeze.')
  } else {
    const chat = createChatState(paths, MOD, convId)
    await chat.patch({ frozen: false, watchNext: false })
    console.log(`Effort Optimizer unfrozen for conversation ${convId}.`)
  }
} else {
  const cfg = await store.all()
  const mode = cfg.mode === 'auto' ? 'auto' : 'suggest'
  const enabled = cfg.enabled !== false
  const frozen = convId ? Boolean(await createChatState(paths, MOD, convId).get('frozen')) : false
  const spend = await spendSummary(paths)
  const myToday = spend.today.filter(r => r.mod === MOD)
  const calls = myToday.reduce((a, r) => a + r.calls, 0)
  const usd = myToday.reduce((a, r) => a + r.usd, 0)
  console.log([
    `Effort Optimizer: ${enabled ? 'on' : 'off'}, mode: ${mode}${frozen ? ' (FROZEN by Cache Alarm in this chat)' : ''}.`,
    `PTY Supervisor: ${process.env.AGY_MODS_SOCK ? 'active' : 'inactive (running without agy-mods; advisory mode)'}.`,
    `Judge today: ${calls} calls (~$${usd.toFixed(4)} list equiv).`,
    'Commands: /effort-optimizer auto | suggest | on | off | unfreeze | status',
  ].join('\n'))
}
