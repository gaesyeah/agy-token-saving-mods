import os from 'node:os'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))

/**
 * Resolves standard directories used by Antigravity CLI and mods-core.
 * `AGY_MODS_HOME` overrides the home directory for isolated testing.
 */
export function getPaths() {
  const home = (process.env.AGY_MODS_HOME || os.homedir()).replace(/\\/g, '/').replace(/\/+$/, '')
  const geminiDir = `${home}/.gemini`
  const repoRoot = (process.env.AGY_MODS_REPO || path.resolve(__dirname, '../../..')).replace(/\\/g, '/').replace(/\/+$/, '')
  return {
    home,
    geminiDir,
    agyDir: `${geminiDir}/antigravity-cli`,
    configDir: `${geminiDir}/config`,
    modsDir: `${geminiDir}/mods`,
    logsDir: `${geminiDir}/mods-logs`,
    stateDir: `${geminiDir}/mods/state`,
    repoRoot,
  }
}
