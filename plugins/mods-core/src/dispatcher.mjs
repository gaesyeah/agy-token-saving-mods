import fs from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'
import { sendIpc } from './ipc.mjs'
import { log, appendFile, ledger } from './log.mjs'
import { modelComplete } from './model-complete.mjs'
import { getModelsCatalog } from './models-catalog.mjs'
import { getPaths } from './paths.mjs'
import { spendSummary, spent } from './spend.mjs'
import { createChatState, createStore } from './state.mjs'
import { isModOff, readSwitches, safeSwitches, writeSwitches } from './switches.mjs'
import { parseTranscript } from './transcript.mjs'

function readStdin() {
  return new Promise(resolve => {
    let data = ''
    process.stdin.setEncoding('utf8')
    process.stdin.on('data', chunk => { data += chunk })
    process.stdin.on('end', () => resolve(data))
    process.stdin.on('error', () => resolve(data))
  })
}

async function discoverModFiles(paths) {
  const candidates = new Set()

  // Optional registry file (~/.gemini/mods/registry.json) listing plugin roots or repo roots.
  try {
    const reg = JSON.parse(await fs.readFile(`${paths.modsDir}/registry.json`, 'utf8'))
    for (const dir of reg?.plugins || []) {
      candidates.add(path.resolve(dir, 'mod.mjs'))
    }
  } catch {
    // No registry yet; fall back to repoRoot scan.
  }

  try {
    const pluginsDir = `${paths.repoRoot}/plugins`
    const entries = await fs.readdir(pluginsDir, { withFileTypes: true })
    for (const ent of entries) {
      if (!ent.isDirectory()) continue
      candidates.add(path.join(pluginsDir, ent.name, 'mod.mjs'))
    }
  } catch {
    // Ignore scan failure.
  }

  const found = []
  for (const modFile of candidates) {
    try {
      await fs.access(modFile)
      found.push(modFile)
    } catch {
      // Not a mod-core module (e.g. mods-core itself).
    }
  }
  return found.sort()
}

export function createContext(paths, sockPath = process.env.AGY_MODS_SOCK || '') {
  return {
    paths,
    switches: () => safeSwitches(paths),
    readSwitches: () => readSwitches(paths),
    writeSwitches: set => writeSwitches(paths, set),
    log: input => log(paths, input),
    append: input => appendFile(input.path, input.text),
    ledger: row => ledger(paths, row),
    store: modName => createStore(paths, modName),
    chatState: (modName, conversationId) => createChatState(paths, modName, conversationId),
    spent: input => spent(paths, input),
    spend: () => spendSummary(paths),
    parseTranscript: filePath => parseTranscript(filePath),
    modelsCatalog: opts => getModelsCatalog(paths, opts),
    modelComplete: input => modelComplete(paths, input),
    pty: {
      isAvailable: () => Boolean(sockPath),
      async screenStatus() {
        if (!sockPath) return null
        try {
          const res = await sendIpc(sockPath, { type: 'get_status' }, 1000)
          return res?.ok ? res.status : null
        } catch {
          return null
        }
      },
      async requestEffortSwitch(req) {
        if (!sockPath) return { ok: false, reason: 'no supervisor socket' }
        try {
          return await sendIpc(sockPath, { type: 'effort_switch', ...req }, 2500)
        } catch (err) {
          return { ok: false, reason: err instanceof Error ? err.message : String(err) }
        }
      },
    },
    userMarkdown(markdown, systemText = '') {
      return {
        systemMessage: {
          systemMessage: systemText,
          metadata: { user_markdown: markdown },
        },
      }
    },
  }
}

export async function dispatchEvent(event, { paths = getPaths(), sockPath = process.env.AGY_MODS_SOCK || '', modFiles } = {}) {
  if (process.env.AGY_MODS_HELPER === '1') return {}
  if (!event || typeof event !== 'object' || !event.hookEventName) return {}

  const switches = await safeSwitches(paths)
  const ctx = createContext(paths, sockPath)
  const files = modFiles || (await discoverModFiles(paths))

  const handlers = []
  for (const file of files) {
    try {
      const mod = await import(pathToFileURL(file).href)
      if (typeof mod.register !== 'function') continue
      const modName = path.basename(path.dirname(file))
      if (isModOff(switches, modName)) continue
      await mod.register({
        name: modName,
        on(eventName, fn) {
          if (eventName === event.hookEventName && typeof fn === 'function') {
            handlers.push({ modName, fn })
          }
        },
      })
    } catch (err) {
      await log(paths, { file: 'mods-core.log', line: `load ${file}: ${err instanceof Error ? err.message : String(err)}` })
    }
  }

  const injectSteps = []
  let terminationBehavior = ''
  let decision = ''
  let reason = ''

  for (const { modName, fn } of handlers) {
    try {
      const res = await fn(ctx, event)
      if (!res || typeof res !== 'object') continue
      if (Array.isArray(res.injectSteps) && res.injectSteps.length > 0) {
        injectSteps.push(...res.injectSteps)
      }
      if (res.terminationBehavior === 'terminate') {
        terminationBehavior = 'terminate'
      } else if (res.terminationBehavior === 'force_continue' && terminationBehavior !== 'terminate') {
        terminationBehavior = 'force_continue'
      }
      if (res.decision) decision = res.decision
      if (res.reason) reason = res.reason
    } catch (err) {
      await log(paths, { file: `${modName}.log`, line: `hook ${event.hookEventName}: ${err instanceof Error ? err.message : String(err)}` })
    }
  }

  const out = {}
  if (injectSteps.length > 0) out.injectSteps = injectSteps
  if (terminationBehavior) out.terminationBehavior = terminationBehavior
  if (decision) out.decision = decision
  if (reason) out.reason = reason
  return out
}

const isMain = process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)
if (isMain) {
  if (process.env.AGY_MODS_HELPER === '1') {
    process.stdout.write('{}')
  } else {
    try {
      const raw = await readStdin()
      const event = raw.trim() ? JSON.parse(raw) : {}
      const out = await dispatchEvent(event)
      process.stdout.write(JSON.stringify(out))
    } catch (err) {
      const paths = getPaths()
      await log(paths, { file: 'mods-core.log', line: `dispatcher fatal: ${err instanceof Error ? err.message : String(err)}` })
      process.stdout.write('{}')
    }
  }
}
