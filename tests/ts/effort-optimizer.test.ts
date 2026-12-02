import assert from 'node:assert/strict'
import fs from 'node:fs/promises'
import os from 'node:os'
import path from 'node:path'
import test from 'node:test'
import type {
  CommandResult,
  ModContextAPI,
  ModStore,
  ModsConfig,
  PTYLeaseAPI,
  ScreenSnapshot,
  TranscriptSummary,
} from '../../sdk/ts/types.ts'
import { PluginHost } from '../../sdk/ts/host.ts'
import { StandaloneEffortSwitcher, OrchestratorEffortSwitcher } from '../../plugins/effort-optimizer/switchers.ts'
import { EffortScale } from '../../plugins/effort-optimizer/effort-scale.ts'
import { EffortOptimizerMod, buildResumePrompt } from '../../plugins/effort-optimizer/mod.ts'

function makeFileStore(filePath: string): ModStore {
  async function readAll(): Promise<Record<string, unknown>> {
    try {
      return JSON.parse(await fs.readFile(filePath, 'utf8')) as Record<string, unknown>
    } catch {
      return {}
    }
  }
  async function writeAll(obj: Record<string, unknown>) {
    await fs.mkdir(path.dirname(filePath), { recursive: true })
    await fs.writeFile(filePath, `${JSON.stringify(obj, null, 2)}\n`, 'utf8')
  }
  return {
    async get<T = unknown>(key: string) {
      return (await readAll())[key] as T | undefined
    },
    async set(key: string, value: unknown) {
      const all = await readAll()
      if (value === undefined || value === null) delete all[key]
      else all[key] = value
      await writeAll(all)
    },
    all: readAll,
    async patch(obj: Record<string, unknown>) {
      const next = { ...(await readAll()), ...obj }
      await writeAll(next)
      return next
    },
  }
}

function summarizeGenericTranscript(raw: string): TranscriptSummary {
  const userInputs: Array<{ stepIndex: number; text: string }> = []
  const modelSteps: TranscriptSummary['modelSteps'] = []
  for (const line of raw.split('\n')) {
    if (!line.trim()) continue
    try {
      const e = JSON.parse(line) as Record<string, unknown>
      const idx = typeof e.step_index === 'number' ? e.step_index : -1
      if (e.type === 'USER_INPUT' || e.source === 'USER_EXPLICIT') {
        userInputs.push({ stepIndex: idx, text: String(e.content || '').trim() })
      } else if (e.type === 'PLANNER_RESPONSE' || e.source === 'MODEL') {
        modelSteps.push({
          stepIndex: idx,
          createdAt: typeof e.created_at === 'string' ? e.created_at : undefined,
          model: String(e.model || ''),
          inputTokens: Number(e.input_tokens || 0),
          cacheReadTokens: Number(e.cache_read_tokens || 0),
          outputTokens: Number(e.output_tokens || 0),
          thinkingTokens: Number(e.thinking_tokens || 0),
          content: String(e.content || ''),
        })
      }
    } catch {
      // ignore
    }
  }
  const distinctModels = Array.from(new Set(modelSteps.map(m => m.model).filter(Boolean)))
  const lastAssistant = [...modelSteps].reverse().find(m => m.content.trim())?.content.trim().slice(0, 1200) || ''
  return {
    userInputs,
    modelSteps,
    lastUser: userInputs.length ? userInputs[userInputs.length - 1] : null,
    lastAssistant,
    lastModel: modelSteps.length ? modelSteps[modelSteps.length - 1] : null,
    previousModel: modelSteps.length >= 2 ? modelSteps[modelSteps.length - 2] : null,
    distinctModels,
  }
}

async function setupHarness({
  mode = 'auto',
  picks = [],
  ptyAvailable = false,
  screenSnap = null,
  promptBarKey = 'enter',
  transcriptRows = [],
}: {
  mode?: 'auto' | 'suggest'
  picks?: Array<Record<string, unknown>>
  ptyAvailable?: boolean
  screenSnap?: ScreenSnapshot | null
  promptBarKey?: string
  transcriptRows?: Array<Record<string, unknown>>
} = {}) {
  const dir = await fs.mkdtemp(path.join(os.tmpdir(), 'agy-effort-oo-'))
  const stateDir = path.join(dir, 'state')
  await makeFileStore(path.join(stateDir, 'effort-optimizer.json')).patch({ mode, enabled: true })

  const transcriptPath = path.join(dir, 'transcript.jsonl')
  await fs.writeFile(transcriptPath, transcriptRows.map(r => JSON.stringify(r)).join('\n') + '\n', 'utf8')

  const mod = new EffortOptimizerMod()
  await mod.register()
  const hooks = new Map(mod.getHooks().map(h => [h.eventName, h.fn]))
  const cmds = new Map(mod.getCommands().map(c => [c.name, c.fn]))

  const askedPrompts: string[] = []
  const sentKeys: string[] = []
  const notifications: Array<{ tone: string; text: string; durationMs?: number }> = []
  let activeBypass: { mod: string; conversationId: string; hash: string; didSwitch: boolean } | null = null
  let leaseReleased = false

  const fakeLease: PTYLeaseAPI = {
    leaseId: 'lease-1',
    readScreen: async () => screenSnap,
    setInputBuffering: async () => undefined,
    promptBar: async () => ({ ok: true, key: promptBarKey }),
    sendKeys: async data => {
      sentKeys.push(data)
    },
    waitReady: async () => true,
    waitForScreen: async () => ({ matched: true, snapshot: screenSnap || undefined }),
    release: async () => {
      leaseReleased = true
    },
  }

  const defaultConfig: ModsConfig = {
    effortOrder: ['low', 'medium', 'high', 'xhigh', 'max'],
    roles: {},
    orchestrator: { executorHints: ['hydrogen', 'flash', 'haiku', 'mini', 'sonnet'] },
    cacheAlarm: { bustTokens: 20_000, hotWindowSec: 90 },
    catalog: { cacheHours: 12 },
    helper: { agentName: 'mods-helper', timeoutMs: 20_000 },
    logging: { level: 'debug', maxBytes: 2_000_000, keepBytes: 1_000_000 },
    prices: [],
  }

  const ctx: ModContextAPI = {
    paths: {
      home: dir,
      geminiDir: `${dir}/.gemini`,
      agyDir: `${dir}/.gemini/antigravity-cli`,
      configDir: `${dir}/.gemini/config`,
      modsDir: `${dir}/.gemini/mods`,
      logsDir: `${dir}/.gemini/mods-logs`,
      stateDir,
      repoRoot: dir,
    },
    config: async () => defaultConfig,
    switches: async () => ({}),
    readSwitches: async () => ({}),
    writeSwitches: async () => undefined,
    log: async () => undefined,
    modLogger: () => ({
      log: async () => undefined,
      debug: async () => undefined,
      info: async () => undefined,
      warn: async () => undefined,
      error: async () => undefined,
    }),
    append: async () => undefined,
    ledger: async () => undefined,
    store: m => makeFileStore(path.join(stateDir, `${m}.json`)),
    chatState: (m, id) => makeFileStore(path.join(stateDir, 'chats', `${m}-${id}.json`)),
    spent: async () => undefined,
    spend: async () => ({ today: [], week: [] }),
    parseTranscript: async p => summarizeGenericTranscript(await fs.readFile(p || transcriptPath, 'utf8').catch(() => '')),
    modelsCatalog: async () => ({ fetchedAt: Date.now(), families: {} }),
    clampEffort: async (level, modelId = '') => {
      if (/claude/i.test(modelId) && (level === 'xhigh' || level === 'max')) return 'high'
      return level
    },
    modelComplete: async ({ prompt }) => {
      askedPrompts.push(prompt)
      const next = picks.shift()
      if (!next) return { ok: false, model: 'gemini-4-hydrogen-low', text: '', error: 'no fake' }
      return { ok: true, model: 'gemini-4-hydrogen-low', text: JSON.stringify(next) }
    },
    sys: {
      openUrl: async () => undefined,
      copyClipboard: async () => undefined,
    },
    pty: {
      isAvailable: async () => ptyAvailable,
      readScreen: async () => screenSnap,
      notify: async input => {
        notifications.push(input)
      },
      tryAcquire: async () => (ptyAvailable ? fakeLease : null),
      setBypass: async b => {
        activeBypass = b
      },
      consumeBypass: async ({ mod: m, conversationId, hash }) => {
        if (activeBypass && activeBypass.mod === m && activeBypass.conversationId === conversationId && activeBypass.hash === hash) {
          const out = { matched: true, didSwitch: activeBypass.didSwitch }
          activeBypass = null
          return out
        }
        return { matched: false, didSwitch: false }
      },
    },
    userMarkdown(markdown: string, systemText = '') {
      return { systemMessage: { systemMessage: systemText, metadata: { user_markdown: markdown } } }
    },
  }

  return {
    mod,
    hooks,
    cmds,
    ctx,
    transcriptPath,
    askedPrompts,
    sentKeys,
    notifications,
    getBypass: () => activeBypass,
    isLeaseReleased: () => leaseReleased,
    cleanup: () => fs.rm(dir, { recursive: true, force: true }),
  }
}

test('Anexo 1: local /effort-optimizer command updates mode with zero LLM calls', async () => {
  const h = await setupHarness({ mode: 'auto' })
  try {
    const cmdFn = h.cmds.get('effort-optimizer')!
    const res = (await cmdFn(h.ctx, { command: 'effort-optimizer', args: ['suggest'], rawArgs: 'suggest' })) as CommandResult
    assert.equal(res.handled, true)
    assert.match(res.markdown, /suggest/)
    assert.equal(await h.ctx.store('effort-optimizer').get('mode'), 'suggest')
    assert.equal(h.askedPrompts.length, 0)
  } finally {
    await h.cleanup()
  }
})

test('Anexo 6: resume prompt is anchored to the latest user prompt instead of bare Continue', () => {
  const r = buildResumePrompt('oi')
  assert.notEqual(r, 'Continue.')
  assert.match(r, /\("oi"\)/)
  assert.match(r, /Ignore any earlier cancelled or interrupted request/)
})

test('Anexo 7: Claude Opus + Sonnet Orchestrator with stale screenStatus resolves as Orchestrator, not Standalone', async () => {
  const h = await setupHarness({
    mode: 'auto',
    picks: [{ planner: 'high', executor: 'high', why: 'critical multi-service architecture' }],
    ptyAvailable: true,
    screenSnap: {
      lines: [
        'Switch Model',
        '> Orchestrator (current)',
        '▸ Planner      Claude Opus 5.5       1 of 4    Effort  ◂ ●━━━━━━━◉ ▸ [low]',
        '  Executor     Claude Sonnet 5.5     1 of 2    Effort    ●━━━━━━━◉───○    high',
      ],
      cols: 100,
      rows: 30,
      status: {
        rawLines: [],
        modelLabel: 'auto · Orchestrator · Claude Opus 5.5 · low',
        isOrchestrator: true,
        plannerLabel: 'Claude Opus 5.5',
        variantBadge: 'low',
        stale: true,
      },
    },
    transcriptRows: [
      { step_index: 0, source: 'USER_EXPLICIT', type: 'USER_INPUT', content: 'implemente arquitetura distribuida' },
      { step_index: 1, source: 'MODEL', type: 'PLANNER_RESPONSE', model: 'claude-opus-5-5-low', content: 'a' },
      { step_index: 2, source: 'MODEL', type: 'PLANNER_RESPONSE', model: 'claude-sonnet-5-5-low', content: 'b' },
    ],
  })

  try {
    await h.hooks.get('SessionStart')!(h.ctx, { hookEventName: 'SessionStart', conversationId: 'orch7' })
    const res = await h.hooks.get('PreInvocation')!(h.ctx, {
      hookEventName: 'PreInvocation',
      conversationId: 'orch7',
      lastUserInput: 'implemente arquitetura distribuida',
      modelName: 'claude-opus-5-5-low',
      transcriptPath: h.transcriptPath,
    })
    assert.equal(res?.terminationBehavior, 'terminate')
    const msg = (res?.injectSteps?.[0]?.errorMessage as { userMessage: string }).userMessage
    assert.match(msg, /Planner High \/ Executor High/)
    await h.mod.lastBackgroundTask
    assert.equal(h.isLeaseReleased(), true)
    assert.ok(h.sentKeys.includes('/model'))
    assert.ok(h.sentKeys.some(k => k.includes('Ignore any earlier cancelled')))
  } finally {
    await h.cleanup()
  }
})

test('Anexo 7 fallback: StandaloneEffortSwitcher falls back to Orchestrator /model picker when "not adjustable"', async () => {
  const scale = new EffortScale()
  let readCount = 0
  let fellBackToModel = false
  const sent: string[] = []

  const lease: PTYLeaseAPI = {
    leaseId: 'l2',
    readScreen: async () => {
      readCount += 1
      if (readCount <= 2) {
        return {
          lines: ['/effort high', 'Effort level is not adjustable for Orchestrator'],
          cols: 80,
          rows: 24,
          status: {
            rawLines: ['/effort high', 'Effort level is not adjustable for Orchestrator'],
            modelLabel: 'Orchestrator',
            isOrchestrator: true,
          },
        }
      }
      return {
        lines: [
          'Switch Model',
          '> Orchestrator (current)',
          '▸ Planner   Claude Opus 5.5   Effort [high]',
          '  Executor  Claude Sonnet 5.5 Effort high',
        ],
        cols: 80,
        rows: 24,
        status: { rawLines: [], modelLabel: 'Orchestrator', isOrchestrator: true },
      }
    },
    setInputBuffering: async () => undefined,
    promptBar: async () => ({ ok: false, key: '' }),
    sendKeys: async d => {
      sent.push(d)
      if (d === '/model') fellBackToModel = true
    },
    waitReady: async () => true,
    waitForScreen: async () => ({ matched: true }),
    release: async () => undefined,
  }

  const switcher = new StandaloneEffortSwitcher(scale, new OrchestratorEffortSwitcher(scale))
  const ok = await switcher.apply(lease, { standaloneLevel: 'high' })
  assert.equal(ok, true)
  assert.equal(fellBackToModel, true)
  assert.ok(sent.includes('/effort high'))
  assert.ok(sent.includes('/model'))
})

for (const bust of [true, false]) {
  test(`Cache Alarm ${bust ? 'freezes' : 'does not freeze'} chat when cache rewrite is ${bust ? 'large' : 'small'} within hot window`, async () => {
    const uncachedIn = bust ? 70_000 : 9_589
    const cacheRead = bust ? 1_000 : 351_257
    const h = await setupHarness({
      mode: 'auto',
      picks: [{ level: 'high', why: 'migração de banco' }, { level: 'high', why: 'nao deve rodar se frozen' }],
      ptyAvailable: true,
      screenSnap: {
        lines: ['auto · Gemini 4 Neon · medium'],
        cols: 80,
        rows: 24,
        status: { rawLines: ['auto · Gemini 4 Neon · medium'], modelLabel: 'Gemini 4 Neon', isOrchestrator: false, variantBadge: 'medium' },
      },
      transcriptRows: [
        { step_index: 0, source: 'USER_EXPLICIT', type: 'USER_INPUT', content: 'migre o banco' },
        { step_index: 1, created_at: '2026-12-01T23:10:00Z', source: 'MODEL', type: 'PLANNER_RESPONSE', model: 'gemini-4-neon-medium', input_tokens: 2_192, cache_read_tokens: 358_419, content: 'ok' },
      ],
    })

    try {
      await h.hooks.get('SessionStart')!(h.ctx, { hookEventName: 'SessionStart', conversationId: 'c1' })
      const pre1 = await h.hooks.get('PreInvocation')!(h.ctx, {
        hookEventName: 'PreInvocation',
        conversationId: 'c1',
        lastUserInput: 'migre o banco',
        modelName: 'gemini-4-neon-medium',
        transcriptPath: h.transcriptPath,
      })
      assert.equal(pre1?.terminationBehavior, 'terminate')
      await h.mod.lastBackgroundTask

      const bypass = h.getBypass()
      assert.ok(bypass)
      const resumeMsg = buildResumePrompt('migre o banco')
      const preReentry = await h.hooks.get('PreInvocation')!(h.ctx, {
        hookEventName: 'PreInvocation',
        conversationId: 'c1',
        lastUserInput: resumeMsg,
        modelName: 'gemini-4-neon-high',
        transcriptPath: h.transcriptPath,
      })
      assert.deepEqual(preReentry, {})
      assert.equal(h.askedPrompts.length, 1)

      await fs.appendFile(
        h.transcriptPath,
        JSON.stringify({
          step_index: 2,
          created_at: '2026-12-01T23:10:15Z',
          source: 'MODEL',
          type: 'PLANNER_RESPONSE',
          model: 'gemini-4-neon-high',
          input_tokens: uncachedIn,
          cache_read_tokens: cacheRead,
          content: 'done',
        }) + '\n',
      )

      const post = await h.hooks.get('PostInvocation')!(h.ctx, {
        hookEventName: 'PostInvocation',
        conversationId: 'c1',
        transcriptPath: h.transcriptPath,
      })

      if (bust) {
        assert.equal(h.notifications.length, 1)
        assert.equal(h.notifications[0].tone, 'freeze')
        assert.match(h.notifications[0].text, /Cache rewritten/)
        assert.equal(post?.injectSteps?.length, 1)
        const md = (post?.injectSteps?.[0]?.systemMessage as { metadata: { user_markdown: string } }).metadata.user_markdown
        assert.match(md, /rewrote the prompt cache/)
      } else {
        assert.equal(h.notifications.length, 0)
        assert.deepEqual(post, {})
      }

      await fs.appendFile(
        h.transcriptPath,
        JSON.stringify({ step_index: 3, source: 'USER_EXPLICIT', type: 'USER_INPUT', content: 'e agora?' }) + '\n',
      )
      const nextPre = await h.hooks.get('PreInvocation')!(h.ctx, {
        hookEventName: 'PreInvocation',
        conversationId: 'c1',
        lastUserInput: 'e agora?',
        modelName: 'gemini-4-neon-high',
        transcriptPath: h.transcriptPath,
      })
      assert.equal(h.askedPrompts.length, bust ? 1 : 2)
      if (bust) {
        const freezeMd = (nextPre?.injectSteps?.[0]?.systemMessage as { metadata: { user_markdown: string } }).metadata.user_markdown
        assert.match(freezeMd, /chat frozen/)
      }
    } finally {
      await h.cleanup()
    }
  })
}

test('Cache Alarm skips false positive after idle/restart (>90s since previous same-family step)', async () => {
  const h = await setupHarness({
    mode: 'auto',
    picks: [{ level: 'low', why: 'greeting' }],
    ptyAvailable: true,
    screenSnap: {
      lines: ['auto · Gemini 4 Neon · high'],
      cols: 80,
      rows: 24,
      status: { rawLines: ['auto · Gemini 4 Neon · high'], modelLabel: 'Gemini 4 Neon', isOrchestrator: false, variantBadge: 'high' },
    },
    transcriptRows: [
      { step_index: 719, created_at: '2026-12-01T23:05:58Z', source: 'MODEL', type: 'PLANNER_RESPONSE', model: 'gemini-4-neon-high', input_tokens: 2_148, cache_read_tokens: 349_108, content: 'old' },
      { step_index: 740, source: 'USER_EXPLICIT', type: 'USER_INPUT', content: 'oi' },
    ],
  })

  try {
    await h.hooks.get('SessionStart')!(h.ctx, { hookEventName: 'SessionStart', conversationId: 'idle1' })
    await h.hooks.get('PreInvocation')!(h.ctx, {
      hookEventName: 'PreInvocation',
      conversationId: 'idle1',
      lastUserInput: 'oi',
      modelName: 'gemini-4-neon-high',
      transcriptPath: h.transcriptPath,
    })
    await h.mod.lastBackgroundTask
    await h.hooks.get('PreInvocation')!(h.ctx, {
      hookEventName: 'PreInvocation',
      conversationId: 'idle1',
      lastUserInput: buildResumePrompt('oi'),
      modelName: 'gemini-4-neon-low',
      transcriptPath: h.transcriptPath,
    })

    // 3m58s later after idle/restart -> must NOT falsely freeze!
    await fs.appendFile(
      h.transcriptPath,
      JSON.stringify({
        step_index: 744,
        created_at: '2026-12-01T23:09:56Z',
        source: 'MODEL',
        type: 'PLANNER_RESPONSE',
        model: 'gemini-4-neon-low',
        input_tokens: 360_468,
        cache_read_tokens: 0,
        content: 'oi!',
      }) + '\n',
    )

    const post = await h.hooks.get('PostInvocation')!(h.ctx, {
      hookEventName: 'PostInvocation',
      conversationId: 'idle1',
      transcriptPath: h.transcriptPath,
    })
    assert.deepEqual(post, {})
    assert.equal(h.notifications.length, 0)
    assert.equal(await h.ctx.chatState('effort-optimizer', 'idle1').get('frozen'), false)
  } finally {
    await h.cleanup()
  }
})

test('Advisory fallback without PTY supervisor and fail-open on judge error', async () => {
  const h = await setupHarness({
    mode: 'suggest',
    picks: [{ level: 'low', why: 'simple greeting' }],
    ptyAvailable: false,
    transcriptRows: [{ step_index: 0, source: 'USER_EXPLICIT', type: 'USER_INPUT', content: 'oi' }],
  })
  try {
    const res = await h.hooks.get('PreInvocation')!(h.ctx, {
      hookEventName: 'PreInvocation',
      conversationId: 'adv1',
      lastUserInput: 'oi',
      modelName: 'gemini-4-neon-high',
      transcriptPath: h.transcriptPath,
    })
    assert.equal(res?.terminationBehavior, undefined)
    const md = (res?.injectSteps?.[0]?.systemMessage as { metadata: { user_markdown: string } }).metadata.user_markdown
    assert.match(md, /\/effort low/)

    // Next prompt fails open when picks queue is empty.
    const failRes = await h.hooks.get('PreInvocation')!(h.ctx, {
      hookEventName: 'PreInvocation',
      conversationId: 'adv2',
      lastUserInput: 'outro oi',
      modelName: 'gemini-4-neon-high',
      transcriptPath: h.transcriptPath,
    })
    assert.deepEqual(failRes, {})
  } finally {
    await h.cleanup()
  }
})

test('Resume prefix immunity prevents re-classifying anchored resume prompt even without bypass', async () => {
  const h = await setupHarness({
    mode: 'auto',
    picks: [{ level: 'low', why: 'should never be asked' }],
    ptyAvailable: true,
    transcriptRows: [{ step_index: 0, source: 'USER_EXPLICIT', type: 'USER_INPUT', content: 'oi' }],
  })
  try {
    const res = await h.hooks.get('PreInvocation')!(h.ctx, {
      hookEventName: 'PreInvocation',
      conversationId: 'loop1',
      lastUserInput: buildResumePrompt('oi') + '/model',
      modelName: 'gemini-4-neon-high',
      transcriptPath: h.transcriptPath,
    })
    assert.deepEqual(res, {})
    assert.equal(h.askedPrompts.length, 0)
  } finally {
    await h.cleanup()
  }
})

test('30s circuit-breaker blocks terminating the same prompt twice in a row', async () => {
  const h = await setupHarness({
    mode: 'auto',
    picks: [
      { level: 'low', why: 'simple greeting' },
      { level: 'low', why: 'should not terminate twice' },
    ],
    ptyAvailable: true,
    screenSnap: {
      lines: ['auto · Gemini 4 Neon · high'],
      cols: 80,
      rows: 24,
      status: { rawLines: ['auto · Gemini 4 Neon · high'], modelLabel: 'Gemini 4 Neon', isOrchestrator: false, variantBadge: 'high' },
    },
    transcriptRows: [{ step_index: 0, source: 'USER_EXPLICIT', type: 'USER_INPUT', content: 'oi' }],
  })
  try {
    const first = await h.hooks.get('PreInvocation')!(h.ctx, {
      hookEventName: 'PreInvocation',
      conversationId: 'cb1',
      lastUserInput: 'oi',
      modelName: 'gemini-4-neon-high',
      transcriptPath: h.transcriptPath,
    })
    assert.equal(first?.terminationBehavior, 'terminate')
    await h.mod.lastBackgroundTask

    const second = await h.hooks.get('PreInvocation')!(h.ctx, {
      hookEventName: 'PreInvocation',
      conversationId: 'cb1',
      lastUserInput: 'oi',
      modelName: 'gemini-4-neon-high',
      transcriptPath: h.transcriptPath,
    })
    assert.deepEqual(second, {})
    assert.equal(h.askedPrompts.length, 1)
  } finally {
    await h.cleanup()
  }
})

test('Same short prompt sent again as a new turn (<30s later) after bypass is still classified', async () => {
  const h = await setupHarness({
    mode: 'auto',
    picks: [
      { level: 'low', why: 'first greeting' },
      { level: 'low', why: 'second greeting after manual switch' },
    ],
    ptyAvailable: true,
    screenSnap: {
      lines: ['auto · Gemini 4 Neon · high'],
      cols: 80,
      rows: 24,
      status: { rawLines: ['auto · Gemini 4 Neon · high'], modelLabel: 'Gemini 4 Neon', isOrchestrator: false, variantBadge: 'high' },
    },
    transcriptRows: [{ step_index: 0, source: 'USER_EXPLICIT', type: 'USER_INPUT', content: 'oi' }],
  })
  try {
    const first = await h.hooks.get('PreInvocation')!(h.ctx, {
      hookEventName: 'PreInvocation',
      conversationId: 'cb2',
      lastUserInput: 'oi',
      modelName: 'gemini-4-neon-high',
      transcriptPath: h.transcriptPath,
    })
    assert.equal(first?.terminationBehavior, 'terminate')
    await h.mod.lastBackgroundTask

    // Resume passes through bypass (clears circuit-breaker).
    const resumeMsg = buildResumePrompt('oi')
    const reentry = await h.hooks.get('PreInvocation')!(h.ctx, {
      hookEventName: 'PreInvocation',
      conversationId: 'cb2',
      lastUserInput: resumeMsg,
      modelName: 'gemini-4-neon-low',
      transcriptPath: h.transcriptPath,
    })
    assert.deepEqual(reentry, {})

    // User manually switches back to high and sends another "oi" within 30s as a new step.
    await fs.appendFile(
      h.transcriptPath,
      JSON.stringify({ step_index: 2, source: 'USER_EXPLICIT', type: 'USER_INPUT', content: 'oi' }) + '\n',
    )
    const secondTurn = await h.hooks.get('PreInvocation')!(h.ctx, {
      hookEventName: 'PreInvocation',
      conversationId: 'cb2',
      lastUserInput: 'oi',
      modelName: 'gemini-4-neon-high',
      transcriptPath: h.transcriptPath,
    })
    assert.equal(secondTurn?.terminationBehavior, 'terminate')
    assert.equal(h.askedPrompts.length, 2)
    await h.mod.lastBackgroundTask
  } finally {
    await h.cleanup()
  }
})

test('OrchestratorEffortSwitcher navigates statefully and closes Switch Model deterministically', async () => {
  const scale = new EffortScale()
  const order = ['low', 'medium', 'high', 'xhigh']
  let modalOpen = false
  let focusIdx = 0 // 0=plannerModel, 1=plannerEffort, 2=executorModel, 3=executorEffort
  let plannerEff = 'high'
  let executorEff = 'high'

  const renderLines = (): string[] => {
    if (!modalOpen) return ['auto · Orchestrator · Gemini 4 Neon · ' + plannerEff]
    const pPrefix = focusIdx <= 1 ? '▸' : ' '
    const ePrefix = focusIdx >= 2 ? '▸' : ' '
    const pModel = focusIdx === 0 ? '[Gemini 4 Neon]' : ' Gemini 4 Neon '
    const pEff = focusIdx === 1 ? `[${plannerEff}]` : ` ${plannerEff}`
    const eModel = focusIdx === 2 ? '[Gemini 4 Hydrogen]' : ' Gemini 4 Hydrogen '
    const eEff = focusIdx === 3 ? `[${executorEff}]` : ` ${executorEff}`
    return [
      'Switch Model',
      '> Orchestrator          (current)',
      `${pPrefix} Planner   ${pModel}   Effort  ${pEff}`,
      `${ePrefix} Executor  ${eModel}   Effort  ${eEff}`,
    ]
  }

  const lease: PTYLeaseAPI = {
    leaseId: 'l-stateful',
    readScreen: async () => ({
      lines: renderLines(),
      cols: 100,
      rows: 24,
      status: { rawLines: renderLines(), modelLabel: 'Orchestrator', isOrchestrator: true, variantBadge: plannerEff },
    }),
    setInputBuffering: async () => undefined,
    promptBar: async () => ({ ok: false, key: '' }),
    sendKeys: async data => {
      if (data === '\r') {
        modalOpen = !modalOpen
      } else if (data === '\t') {
        focusIdx = (focusIdx + 1) % 4
      } else if (data === '\x1b[D') {
        if (focusIdx === 1) {
          const i = order.indexOf(plannerEff)
          if (i > 0) plannerEff = order[i - 1]
        } else if (focusIdx === 3) {
          const i = order.indexOf(executorEff)
          if (i > 0) executorEff = order[i - 1]
        }
      } else if (data === '\x1b[C') {
        if (focusIdx === 1) {
          const i = order.indexOf(plannerEff)
          if (i < order.length - 1) plannerEff = order[i + 1]
        } else if (focusIdx === 3) {
          const i = order.indexOf(executorEff)
          if (i < order.length - 1) executorEff = order[i + 1]
        }
      }
    },
    waitReady: async () => true,
    waitForScreen: async () => ({
      matched: modalOpen,
      snapshot: { rawLines: renderLines(), lines: renderLines(), cols: 100, rows: 24, status: { rawLines: [], modelLabel: 'Orchestrator', isOrchestrator: true } },
    }),
    release: async () => undefined,
  }

  const switcher = new OrchestratorEffortSwitcher(scale, undefined, {
    enterDelayMs: 0,
    pollIntervalMs: 1,
    modalTimeoutMs: 100,
    stepWaitMs: 5,
    closeTimeoutMs: 50,
  })
  const ok = await switcher.apply(lease, { planner: 'low', executor: 'low' })
  assert.equal(ok, true)
  assert.equal(plannerEff, 'low')
  assert.equal(executorEff, 'low')
  assert.equal(modalOpen, false)
})
