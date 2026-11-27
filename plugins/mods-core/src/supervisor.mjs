import { spawn } from 'node:child_process'
import crypto from 'node:crypto'
import fs from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { startIpcServer } from './ipc.mjs'
import { log } from './log.mjs'
import { getPaths } from './paths.mjs'
import { createVirtualScreen, nextKeyForOrchestrator, parseModelPicker } from './screen.mjs'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const sleep = ms => new Promise(resolve => setTimeout(resolve, ms))

const KEYS = {
  tab: '\t',
  down: '\x1b[B',
  up: '\x1b[A',
  right: '\x1b[C',
  left: '\x1b[D',
  enter: '\r',
  esc: '\x1b',
}

async function writeAtomicJson(filePath, obj) {
  await fs.mkdir(path.dirname(filePath), { recursive: true })
  const tmp = `${filePath}.${process.pid}.${Math.random().toString(36).slice(2)}.tmp`
  await fs.writeFile(tmp, `${JSON.stringify(obj, null, 2)}\n`, 'utf8')
  await fs.rename(tmp, filePath)
}

async function updateJsonField(filePath, patch) {
  let current = {}
  try {
    current = JSON.parse(await fs.readFile(filePath, 'utf8'))
  } catch {
    current = {}
  }
  await writeAtomicJson(filePath, { ...current, ...patch })
}

export async function runSupervisor(agyArgs = []) {
  const paths = getPaths()
  const rand = crypto.randomBytes(4).toString('hex')
  const sockPath = `/tmp/agy-mods-${process.pid}-${rand}.sock`
  const cols = process.stdout.columns || 120
  const rows = process.stdout.rows || 40
  const screen = createVirtualScreen(cols, rows)

  const agyBin = process.env.AGY_BIN || 'agy'
  const ptyBridge = path.join(__dirname, 'pty-bridge.py')
  const env = {
    ...process.env,
    AGY_MODS_SOCK: sockPath,
    AGY_MODS_REPO: paths.repoRoot,
  }

  let suppressOutput = false
  let pendingInteractive = null
  let switching = false
  let bridge = null

  const writePty = data => {
    if (bridge && !bridge.killed) bridge.stdin.write(data)
  }

  const drawFooterBanner = text => {
    const r = process.stdout.rows || rows
    process.stdout.write(`\x1b7\x1b[${r};1H\x1b[2K\x1b[48;5;236m\x1b[38;5;214m ${text} \x1b[0m\x1b8`)
  }

  const clearFooterBanner = () => {
    const r = process.stdout.rows || rows
    process.stdout.write(`\x1b7\x1b[${r};1H\x1b[2K\x1b8`)
  }

  const submitResumePrompt = async resumeText => {
    const text = (resumeText || 'Continue.').trim()
    writePty(text)
    await sleep(40)
    writePty('\r')
  }

  const waitUntilPromptReady = async (timeoutMs = 1500) => {
    const deadline = Date.now() + timeoutMs
    let lastSnapshot = ''
    let stableCount = 0
    while (Date.now() < deadline) {
      await screen.flush()
      const snap = screen.getLines().slice(-6).join('\n')
      if (snap === lastSnapshot && !/esc to interrupt/i.test(snap)) {
        stableCount += 1
        if (stableCount >= 2) return
      } else {
        lastSnapshot = snap
        stableCount = 0
      }
      await sleep(75)
    }
  }

  const applyStandaloneSwitch = async level => {
    writePty(`/effort ${level}`)
    await sleep(150)
    writePty('\r')
    await sleep(350)
    await screen.flush()
  }

  const applyOrchestratorSwitch = async ({ planner, executor }) => {
    writePty('/model')
    await sleep(200)
    writePty('\r')
    const deadline = Date.now() + 3000
    let steps = 0
    let sawPicker = false
    let lastAttempt = { field: '', value: '', dir: '', repeats: 0 }
    const lockedFields = {}

    while (Date.now() < deadline && steps < 28) {
      await sleep(70)
      await screen.flush()
      const parsed = parseModelPicker(screen.getLines())
      if (!parsed.found) continue
      sawPicker = true

      const action = nextKeyForOrchestrator(parsed, { planner, executor }, lockedFields)
      if (action === 'enter') {
        writePty(KEYS.enter)
        await sleep(220)
        return true
      }
      if (action === 'wait') continue

      if (
        (action === 'left' || action === 'right') &&
        (parsed.focusedField === 'plannerEffort' || parsed.focusedField === 'executorEffort')
      ) {
        if (
          lastAttempt.field === parsed.focusedField &&
          lastAttempt.value === parsed.focusedEffort &&
          lastAttempt.dir === action
        ) {
          lastAttempt.repeats += 1
          if (lastAttempt.repeats >= 3) {
            lockedFields[parsed.focusedField] = parsed.focusedEffort
            lastAttempt = { field: '', value: '', dir: '', repeats: 0 }
            continue
          }
        } else {
          lastAttempt = { field: parsed.focusedField, value: parsed.focusedEffort, dir: action, repeats: 1 }
        }
      } else {
        lastAttempt = { field: '', value: '', dir: '', repeats: 0 }
      }

      writePty(KEYS[action])
      steps += 1
    }

    if (sawPicker) writePty(KEYS.esc)
    return false
  }

  const askInteractiveChoice = req => new Promise(resolve => {
    const targetLabel = req.mode === 'orchestrator'
      ? `Planner ${req.planner} / Executor ${req.executor}`
      : req.standaloneLevel
    const whyPart = req.why ? ` · ${req.why}` : ''
    drawFooterBanner(`⚡ Effort: ${targetLabel} (atual: ${req.currentLabel})${whyPart}  [Enter] Trocar  [a] Auto  [Esc] Manter`)

    pendingInteractive = keyBuf => {
      const s = keyBuf.toString('utf8')
      if (s === '\r' || s === '\n' || s === 'y' || s === 'Y') {
        pendingInteractive = null
        clearFooterBanner()
        resolve('switch')
      } else if (s === 'a' || s === 'A') {
        pendingInteractive = null
        clearFooterBanner()
        resolve('auto')
      } else if (s === '\x1b' || s === 'n' || s === 'N' || s === 'q' || s === '\x03') {
        pendingInteractive = null
        clearFooterBanner()
        resolve('keep')
      }
    }
  })

  const handleEffortSwitch = async req => {
    if (switching) return { ok: false, reason: 'busy' }
    switching = true
    try {
      await waitUntilPromptReady(1200)

      let choice = 'switch'
      if (req.interactive) {
        choice = await askInteractiveChoice(req)
      }

      if (choice === 'auto' && req.autoStoreFile) {
        await updateJsonField(req.autoStoreFile, { mode: 'auto', enabled: true })
      }

      if (choice === 'keep') {
        await writeAtomicJson(req.bypassFile, {
          hash: req.bypassHash,
          didSwitch: false,
          at: Date.now(),
        })
        await submitResumePrompt(req.resumePrompt)
        return { ok: true, action: 'keep' }
      }

      await writeAtomicJson(req.bypassFile, {
        hash: req.bypassHash,
        didSwitch: true,
        at: Date.now(),
      })

      suppressOutput = true
      drawFooterBanner('⚡ Ajustando effort...')
      let switched = true
      try {
        if (req.mode === 'orchestrator') {
          switched = await applyOrchestratorSwitch({ planner: req.planner, executor: req.executor })
          if (!switched) {
            await log(paths, { file: 'effort-optimizer.log', line: 'orchestrator /model navigation timed out; falling back cleanly' })
          }
        } else if (req.standaloneLevel) {
          await applyStandaloneSwitch(req.standaloneLevel)
        }
      } finally {
        suppressOutput = false
        clearFooterBanner()
      }

      await submitResumePrompt(req.resumePrompt)
      return { ok: switched, action: choice }
    } finally {
      switching = false
    }
  }

  const ipcServer = await startIpcServer(sockPath, async msg => {
    if (msg?.type === 'get_status') {
      return { ok: true, status: await screen.readStatusLine() }
    }
    if (msg?.type === 'effort_switch') {
      // Run asynchronously after acknowledging so the PreInvocation hook exits fast.
      void handleEffortSwitch(msg).catch(err =>
        log(paths, { file: 'mods-core.log', line: `effort_switch error: ${err instanceof Error ? err.message : String(err)}` }),
      )
      return { ok: true, accepted: true }
    }
    return { ok: false, error: 'unknown IPC type' }
  })

  bridge = spawn('python3', [ptyBridge, String(cols), String(rows), '--', agyBin, ...agyArgs], {
    env,
    stdio: ['pipe', 'pipe', 'inherit', 'pipe'],
  })

  const wasRaw = process.stdin.isTTY ? process.stdin.isRaw : false
  if (process.stdin.isTTY) {
    process.stdin.setRawMode(true)
    process.stdin.resume()
  }

  const onStdinData = chunk => {
    if (pendingInteractive) {
      pendingInteractive(chunk)
      return
    }
    if (suppressOutput && (chunk.includes(0x1b) || chunk.includes(0x03))) {
      suppressOutput = false
      clearFooterBanner()
    }
    writePty(chunk)
  }
  process.stdin.on('data', onStdinData)

  bridge.stdout.on('data', chunk => {
    screen.feed(chunk)
    if (!suppressOutput) {
      process.stdout.write(chunk)
    }
  })

  const onResize = () => {
    const nc = process.stdout.columns || 120
    const nr = process.stdout.rows || 40
    screen.resize(nc, nr)
    try {
      bridge.stdio[3]?.write(`${JSON.stringify({ resize: [nc, nr] })}\n`)
    } catch {
      // Ignore if closing.
    }
  }
  process.on('SIGWINCH', onResize)

  let cleaned = false
  const cleanup = async () => {
    if (cleaned) return
    cleaned = true
    process.off('SIGWINCH', onResize)
    process.stdin.off('data', onStdinData)
    if (process.stdin.isTTY) {
      try {
        process.stdin.setRawMode(Boolean(wasRaw))
      } catch {
        // Ignore.
      }
      process.stdin.pause()
    }
    await ipcServer.close().catch(() => undefined)
  }

  const forwardSignal = sig => {
    if (bridge && !bridge.killed) bridge.kill(sig)
  }
  process.on('SIGINT', () => forwardSignal('SIGINT'))
  process.on('SIGTERM', () => forwardSignal('SIGTERM'))

  const exitCode = await new Promise(resolve => {
    bridge.on('close', code => resolve(code ?? 0))
    bridge.on('error', err => {
      process.stderr.write(`agy-mods failed to launch ${agyBin}: ${err.message}\n`)
      resolve(1)
    })
  })

  await cleanup()
  return exitCode
}
