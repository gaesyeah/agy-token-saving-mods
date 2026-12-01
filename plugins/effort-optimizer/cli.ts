#!/usr/bin/env node
import { execFileSync } from 'node:child_process'
import os from 'node:os'
import path from 'node:path'

function runAgyModsCmd(args: string[]): string {
  const bins = [
    'agy-mods',
    `${os.homedir()}/.local/bin/agy-mods`,
    path.resolve(import.meta.dirname, '../../bin/agy-mods'),
  ]
  let lastErr: unknown
  for (const bin of bins) {
    try {
      return execFileSync(bin, ['cmd', 'effort-optimizer', ...args], {
        encoding: 'utf8',
        stdio: ['ignore', 'pipe', 'pipe'],
      }).trim()
    } catch (err) {
      lastErr = err
    }
  }
  throw lastErr instanceof Error ? lastErr : new Error('agy-mods binary not found')
}

console.log(runAgyModsCmd(process.argv.slice(2)))
