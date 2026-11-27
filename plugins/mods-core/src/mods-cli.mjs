#!/usr/bin/env node
import fs from 'node:fs/promises'
import path from 'node:path'
import { getPaths } from './paths.mjs'
import { spendSummary } from './spend.mjs'
import { isModOff, readSwitches, writeSwitches } from './switches.mjs'

const paths = getPaths()
const [cmd = 'status', target = ''] = process.argv.slice(2)

async function listMods() {
  try {
    const dirs = await fs.readdir(`${paths.repoRoot}/plugins`, { withFileTypes: true })
    const out = []
    for (const d of dirs) {
      if (!d.isDirectory()) continue
      try {
        await fs.access(path.join(paths.repoRoot, 'plugins', d.name, 'mod.mjs'))
        out.push(d.name)
      } catch {
        // Not a module.
      }
    }
    return out.sort()
  } catch {
    return []
  }
}

if (cmd === 'on' && target) {
  await writeSwitches(paths, { [target]: null })
  console.log(`Mod "${target}" enabled.`)
} else if (cmd === 'off' && target) {
  await writeSwitches(paths, { [target]: false })
  console.log(`Mod "${target}" disabled.`)
} else if (cmd === 'spend') {
  const s = await spendSummary(paths)
  console.log('Today:')
  if (!s.today.length) console.log('  (none)')
  for (const r of s.today) console.log(`  ${r.mod} | ${r.model}: ${r.calls} calls, ${r.in} in / ${r.out} out (~$${r.usd.toFixed(4)})`)
  console.log('Last 7 days:')
  if (!s.week.length) console.log('  (none)')
  for (const r of s.week) console.log(`  ${r.mod} | ${r.model}: ${r.calls} calls, ${r.in} in / ${r.out} out (~$${r.usd.toFixed(4)})`)
} else {
  const sw = await readSwitches(paths).catch(() => ({}))
  const mods = await listMods()
  console.log(`Mods (${paths.modsDir}/switches.json):`)
  if (!mods.length) console.log('  (no modules found)')
  for (const m of mods) {
    console.log(`  ${m}: ${isModOff(sw, m) ? 'off' : 'on'}`)
  }
}
