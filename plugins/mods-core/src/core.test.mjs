import assert from 'node:assert/strict'
import fs from 'node:fs/promises'
import os from 'node:os'
import path from 'node:path'
import test from 'node:test'
import { dispatchEvent } from './dispatcher.mjs'
import { sendIpc, startIpcServer } from './ipc.mjs'
import { log } from './log.mjs'
import { clampEffortFromCatalog, parseAgyModelsOutput } from './models-catalog.mjs'
import { getPaths } from './paths.mjs'
import { createVirtualScreen, nextKeyForOrchestrator, parseModelPicker, parseStatusFromLines } from './screen.mjs'
import { addCall, dayKey, rowsOf, spent, spendSummary } from './spend.mjs'
import { isModOff, readSwitches, writeSwitches } from './switches.mjs'
import { parseTranscriptText } from './transcript.mjs'

async function withTempHome(fn) {
  const dir = await fs.mkdtemp(path.join(os.tmpdir(), 'agy-mods-core-'))
  const prev = process.env.AGY_MODS_HOME
  process.env.AGY_MODS_HOME = dir
  try {
    await fn(getPaths(), dir)
  } finally {
    if (prev === undefined) delete process.env.AGY_MODS_HOME
    else process.env.AGY_MODS_HOME = prev
    await fs.rm(dir, { recursive: true, force: true })
  }
}

test('switches read/write merges atomically and removes null keys', async () => {
  await withTempHome(async paths => {
    assert.deepEqual(await readSwitches(paths), {})
    await writeSwitches(paths, { 'effort-optimizer': false, extra: 1 })
    let sw = await readSwitches(paths)
    assert.equal(isModOff(sw, 'effort-optimizer'), true)
    assert.equal(sw.extra, 1)

    await writeSwitches(paths, { 'effort-optimizer': null })
    sw = await readSwitches(paths)
    assert.equal(isModOff(sw, 'effort-optimizer'), false)
    assert.equal(sw.extra, 1)
  })
})

test('log appends and rotates past 2MB down to ~1MB on line boundaries', async () => {
  await withTempHome(async paths => {
    const bigFile = `${paths.logsDir}/big.log`
    await fs.mkdir(paths.logsDir, { recursive: true })
    const chunk = '2026-11-26T00:00:00Z ' + 'x'.repeat(180) + '\n'
    await fs.writeFile(bigFile, chunk.repeat(10_500), 'utf8') // ~2.1 MB
    await log(paths, { file: 'big.log', line: 'after-rotation' })
    const st = await fs.stat(bigFile)
    assert.ok(st.size < 1_200_000, `expected rotated size < 1.2MB, got ${st.size}`)
    const content = await fs.readFile(bigFile, 'utf8')
    assert.ok(content.includes('after-rotation'))
  })
})

test('spend aggregates calls and USD across days', async () => {
  await withTempHome(async paths => {
    await spent(paths, {
      mod: 'effort-optimizer',
      model: 'gemini-3.8-flash-low',
      usage: { input_tokens: 1000, output_tokens: 50, cache_read_tokens: 500 },
    })
    const summary = await spendSummary(paths)
    assert.equal(summary.today.length, 1)
    assert.equal(summary.today[0].calls, 1)
    assert.equal(summary.today[0].in, 1000)

    const d = addCall({}, 'm', 'gemini-4-hydrogen-low', { input_tokens: 100, output_tokens: 10 })
    const rows = rowsOf([d])
    assert.equal(rows[0].model, 'Gemini 4 Hydrogen')
    assert.match(dayKey(Date.now()), /^\d{4}-\d{2}-\d{2}$/)
  })
})

test('transcript parses standalone and Orchestrator steps cleanly', () => {
  const raw = [
    JSON.stringify({ step_index: 0, source: 'USER_EXPLICIT', type: 'USER_INPUT', content: '<USER_REQUEST>\noi\n</USER_REQUEST>' }),
    JSON.stringify({ step_index: 1, source: 'MODEL', type: 'PLANNER_RESPONSE', model: 'gemini-4-neon-high', input_tokens: 2000, cache_read_tokens: 1000, output_tokens: 40, content: 'Olá! Como posso ajudar?' }),
    JSON.stringify({ step_index: 2, source: 'MODEL', type: 'PLANNER_RESPONSE', model: 'gemini-4-hydrogen-medium', input_tokens: 2500, cache_read_tokens: 2000, output_tokens: 80, content: 'Feito.' }),
    '{broken json line',
  ].join('\n')

  const t = parseTranscriptText(raw)
  assert.equal(t.lastUserStep()?.text, 'oi')
  assert.equal(t.lastAssistantText(), 'Feito.')
  const orch = t.detectCurrentEffort('gemini-pro-orchestrator-neon')
  assert.equal(orch.isOrchestrator, true)
  assert.equal(orch.plannerEffort, 'high')
  assert.equal(orch.executorEffort, 'medium')

  const single = parseTranscriptText(JSON.stringify({ step_index: 0, source: 'MODEL', type: 'PLANNER_RESPONSE', model: 'gemini-3.8-flash-low', content: 'ok' }))
  const sInfo = single.detectCurrentEffort('gemini-3.8-flash-low')
  assert.equal(sInfo.isOrchestrator, false)
  assert.equal(sInfo.effort, 'low')
})

test('screen parser handles real agy v1.5.18 /model Orchestrator snapshot and status line', async () => {
  const realModalLines = [
    'Switch Model',
    '  Search:',
    '  Gemini 4 Neon',
    '> Orchestrator          (current)',
    '  Gemini 3.8 Flash',
    '▸ Planner   ◂ [Gemini 4 Neon] ▸      1 of 4    Effort    ●━━━━━━━●━━━━━━━◉───────○    high',
    '  Executor     Gemini 4 Hydrogen     1 of 2    Effort    ●━━━━━━━●━━━━━━━◉───────○    high',
    'Keyboard: ↑/↓ Navigate  ←/→ Planner  tab Next Field  enter Select  esc Go Back',
    '                                                                              auto · Orchestrator · Gemini 4 Neon · high',
  ]

  const status = parseStatusFromLines(realModalLines)
  assert.equal(status.isOrchestrator, true)
  assert.equal(status.plannerLabel, 'Gemini 4 Neon')
  assert.equal(status.effortBadge, 'high')

  const p0 = parseModelPicker(realModalLines)
  assert.equal(p0.found, true)
  assert.equal(p0.isSelected, true)
  assert.equal(p0.focusedField, 'plannerModel')
  assert.equal(p0.plannerEffort, 'high')
  assert.equal(p0.executorEffort, 'high')
  assert.equal(nextKeyForOrchestrator(p0, { planner: 'low', executor: 'medium' }), 'tab')

  const tab1 = [...realModalLines]
  tab1[5] = '▸ Planner      Gemini 4 Neon         1 of 4    Effort  ◂ ●━━━━━━━●━━━━━━━◉───────○ ▸ [high]'
  const p1 = parseModelPicker(tab1)
  assert.equal(p1.focusedField, 'plannerEffort')
  assert.equal(p1.focusedEffort, 'high')
  assert.equal(nextKeyForOrchestrator(p1, { planner: 'low', executor: 'medium' }), 'left')

  const tab3 = [...realModalLines]
  tab3[5] = '  Planner      Gemini 4 Neon         1 of 4    Effort    ●━━━━━━━●━━━━━━━◉───────○    low'
  tab3[6] = '▸ Executor     Gemini 4 Hydrogen     1 of 2    Effort  ◂ ●━━━━━━━●━━━━━━━◉───────○ ▸ [high]'
  const p3 = parseModelPicker(tab3)
  assert.equal(p3.focusedField, 'executorEffort')
  assert.equal(nextKeyForOrchestrator(p3, { planner: 'low', executor: 'medium' }), 'left')

  const done = [...tab3]
  done[6] = '▸ Executor     Gemini 4 Hydrogen     1 of 2    Effort  ◂ ●━━━━━━━◉───────○───────○ ▸ [medium]'
  assert.equal(nextKeyForOrchestrator(parseModelPicker(done), { planner: 'low', executor: 'medium' }), 'enter')

  const vs = createVirtualScreen(80, 10)
  vs.feed('auto · Orchestrator · Gemini 4 Neon · medium\r\n')
  const st = await vs.readStatusLine()
  assert.equal(st.isOrchestrator, true)
  assert.equal(st.effortBadge, 'medium')
})

test('IPC server/client exchanges JSON messages over Unix domain socket', async () => {
  const sock = `/tmp/agy-mods-test-${process.pid}.sock`
  const srv = await startIpcServer(sock, async msg => ({ ok: true, echo: msg.ping }))
  try {
    const res = await sendIpc(sock, { ping: 'pong' }, 2000)
    assert.deepEqual(res, { ok: true, echo: 'pong' })
  } finally {
    await srv.close()
  }
})

test('dispatcher respects AGY_MODS_HELPER=1, switches off, and merges hook outputs', async () => {
  await withTempHome(async (paths, tmp) => {
    const modDir = path.join(tmp, 'sample-mod')
    await fs.mkdir(modDir, { recursive: true })
    const modFile = path.join(modDir, 'mod.mjs')
    await fs.writeFile(
      modFile,
      `export function register(api) {
        api.on('PreInvocation', ctx => ({
          injectSteps: [ctx.userMarkdown('hi')],
          terminationBehavior: 'terminate',
        }))
      }`,
      'utf8',
    )

    const prevHelper = process.env.AGY_MODS_HELPER
    process.env.AGY_MODS_HELPER = '1'
    try {
      assert.deepEqual(await dispatchEvent({ hookEventName: 'PreInvocation' }, { paths, modFiles: [modFile] }), {})
    } finally {
      if (prevHelper === undefined) delete process.env.AGY_MODS_HELPER
      else process.env.AGY_MODS_HELPER = prevHelper
    }

    const active = await dispatchEvent({ hookEventName: 'PreInvocation' }, { paths, modFiles: [modFile] })
    assert.equal(active.terminationBehavior, 'terminate')
    assert.equal(active.injectSteps.length, 1)

    await writeSwitches(paths, { 'sample-mod': false })
    const disabled = await dispatchEvent({ hookEventName: 'PreInvocation' }, { paths, modFiles: [modFile] })
    assert.deepEqual(disabled, {})
  })
})

test('parseAgyModelsOutput and clampEffortFromCatalog work dynamically without hardcoded limits', () => {
  const sample = [
    '\r⠋ Fetching available models...\r⠙ Fetching available models...\rgemini-4-neon-high             Gemini 4 Neon (High)',
    'gemini-4-neon-xhigh            Gemini 4 Neon (XHigh)',
    'gemini-4-neon-low              Gemini 4 Neon (Low)',
    'gemini-4-neon-medium           Gemini 4 Neon (Medium)',
    'gemini-4-carbon-low            Gemini 4 Carbon (Low)',
    'gemini-4-carbon-high           Gemini 4 Carbon (High)',
    'gemini-pro-orchestrator-neon   Orchestrator (Neon)',
    'gpt-oss-120b-medium            GPT-OSS 120B (Medium)',
  ].join('\n')

  const families = parseAgyModelsOutput(sample)
  assert.deepEqual(families['gemini-4-neon'], ['low', 'medium', 'high', 'xhigh'])
  assert.deepEqual(families['gemini-4-carbon'], ['low', 'high'])
  assert.deepEqual(families['gpt-oss-120b'], ['medium'])
  assert.equal(families['gemini-pro-orchestrator-neon'], undefined)

  assert.equal(clampEffortFromCatalog('max', 'gemini-4-neon-high', families), 'xhigh')
  assert.equal(clampEffortFromCatalog('medium', 'gemini-4-carbon-high', families), 'low')
  assert.equal(clampEffortFromCatalog('xhigh', 'gpt-oss-120b-medium', families), 'medium')
  assert.equal(clampEffortFromCatalog('xhigh', 'brand-new-model-9', families), 'xhigh')
})

test('nextKeyForOrchestrator respects lockedFields when slider hits ceiling or floor', () => {
  const atCeiling = parseModelPicker([
    'Switch Model',
    '> Orchestrator          (current)',
    '▸ Planner      Gemini 4 Carbon       1 of 4    Effort  ◂ ●━━━━━━━●━━━━━━━◉ ▸ [high]',
    '  Executor     Gemini 4 Hydrogen     1 of 2    Effort    ●━━━━━━━●━━━━━━━◉───────○    high',
  ])
  assert.equal(nextKeyForOrchestrator(atCeiling, { planner: 'xhigh', executor: 'low' }), 'right')
  assert.equal(
    nextKeyForOrchestrator(atCeiling, { planner: 'xhigh', executor: 'low' }, { plannerEffort: 'high' }),
    'tab',
  )
  assert.equal(
    nextKeyForOrchestrator(atCeiling, { planner: 'xhigh', executor: 'high' }, { plannerEffort: 'high' }),
    'enter',
  )
})
