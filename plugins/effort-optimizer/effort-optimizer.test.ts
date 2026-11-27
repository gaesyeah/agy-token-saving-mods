import assert from 'node:assert/strict'
import fs from 'node:fs/promises'
import os from 'node:os'
import path from 'node:path'
import test from 'node:test'
import type {
  EffortLevel,
  EffortSwitchRequest,
  HookEvent,
  HookHandler,
  ModelStep,
  ModsContext,
  ModStore,
  TranscriptSnapshot,
} from '../mods-core/host/types.ts'
import { shouldFreezeOnStep } from './cache-alarm.ts'
import {
  buildOrchestratorPrompt,
  buildStandalonePrompt,
  clampLevelForModel,
  cleanWhy,
  parseOrchestratorPick,
  parseStandalonePick,
} from './classifier.ts'
import { RESUME_TRIGGER, register } from './mod.ts'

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

function parseTranscriptLocal(raw: string): TranscriptSnapshot {
  const userInputs: Array<{ stepIndex: number; text: string }> = []
  const modelSteps: ModelStep[] = []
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
  return {
    userInputs,
    modelSteps,
    lastUserStep: () => (userInputs.length ? userInputs[userInputs.length - 1] : null),
    lastAssistantText: (max = 1200) => {
      for (let i = modelSteps.length - 1; i >= 0; i -= 1) {
        if (modelSteps[i].content.trim()) return modelSteps[i].content.trim().slice(0, max)
      }
      return ''
    },
    lastModelStep: () => (modelSteps.length ? modelSteps[modelSteps.length - 1] : null),
    previousModelStep: () => (modelSteps.length >= 2 ? modelSteps[modelSteps.length - 2] : null),
    detectCurrentEffort(modelName = '') {
      const isOrchestrator = /orchestrator/i.test(modelName)
      if (!isOrchestrator) {
        const modelId = modelSteps[modelSteps.length - 1]?.model || modelName
        const m = /-(low|medium|high|xhigh|max)$/i.exec(modelId)
        return {
          isOrchestrator: false,
          modelId,
          effort: (m ? m[1].toLowerCase() : '') as EffortLevel | '',
          plannerModel: '',
          plannerEffort: '',
          executorModel: '',
          executorEffort: '',
        }
      }
      let plannerModel = ''
      let executorModel = ''
      for (let i = modelSteps.length - 1; i >= 0; i -= 1) {
        const mod = modelSteps[i].model
        if (/hydrogen/i.test(mod) && !executorModel) executorModel = mod
        else if (!/hydrogen/i.test(mod) && !plannerModel) plannerModel = mod
      }
      const pm = /-(low|medium|high|xhigh|max)$/i.exec(plannerModel)
      const em = /-(low|medium|high|xhigh|max)$/i.exec(executorModel)
      return {
        isOrchestrator: true,
        modelId: modelName,
        effort: (pm ? pm[1].toLowerCase() : '') as EffortLevel | '',
        plannerModel,
        plannerEffort: (pm ? pm[1].toLowerCase() : '') as EffortLevel | '',
        executorModel,
        executorEffort: (em ? em[1].toLowerCase() : '') as EffortLevel | '',
      }
    },
  }
}

async function setupHarness({
  mode = 'auto',
  picks = [],
  sockAvailable = false,
  transcriptRows = [],
}: {
  mode?: 'auto' | 'suggest'
  picks?: Array<Record<string, unknown>>
  sockAvailable?: boolean
  transcriptRows?: Array<Record<string, unknown>>
} = {}) {
  const dir = await fs.mkdtemp(path.join(os.tmpdir(), 'agy-effort-ts-'))
  const stateDir = path.join(dir, 'state')
  await makeFileStore(path.join(stateDir, 'effort-optimizer.json')).patch({ mode, enabled: true })

  const transcriptPath = path.join(dir, 'transcript.jsonl')
  await fs.writeFile(transcriptPath, transcriptRows.map(r => JSON.stringify(r)).join('\n') + '\n', 'utf8')

  const handlers: Record<string, HookHandler> = {}
  await register({
    name: 'effort-optimizer',
    on(evt, fn) {
      handlers[evt] = fn
    },
  })

  const askedPrompts: string[] = []
  const switchCalls: EffortSwitchRequest[] = []

  const ctx: ModsContext = {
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
    switches: async () => ({}),
    readSwitches: async () => ({}),
    writeSwitches: async () => undefined,
    log: async () => undefined,
    append: async () => undefined,
    ledger: async () => undefined,
    store: mod => makeFileStore(path.join(stateDir, `${mod}.json`)),
    chatState: (mod, id) => makeFileStore(path.join(stateDir, 'chats', `${mod}-${id}.json`)),
    spent: async () => undefined,
    spend: async () => ({ today: [], week: [] }),
    parseTranscript: async p => parseTranscriptLocal(await fs.readFile(p || transcriptPath, 'utf8').catch(() => '')),
    modelsCatalog: async () => ({
      fetchedAt: Date.now(),
      families: {
        'gemini-4-neon': ['low', 'medium', 'high', 'xhigh'],
        'gemini-4-hydrogen': ['low', 'medium', 'high', 'xhigh'],
        'gemini-4-carbon': ['low', 'medium', 'high'],
        'claude-sonnet-5-5': ['low', 'medium', 'high'],
        'gpt-oss-120b': ['medium'],
      },
    }),
    modelComplete: async ({ prompt }) => {
      askedPrompts.push(prompt)
      const next = picks.shift()
      if (!next) return { ok: false, model: 'gemini-3.8-flash-low', text: '', error: 'no fake' }
      return { ok: true, model: 'gemini-3.8-flash-low', text: JSON.stringify(next) }
    },
    pty: {
      isAvailable: async () => sockAvailable,
      screenStatus: async () => null,
      requestEffortSwitch: async req => {
        switchCalls.push(req)
        return { ok: true }
      },
    },
    userMarkdown(markdown: string, systemText = '') {
      return { systemMessage: { systemMessage: systemText, metadata: { user_markdown: markdown } } }
    },
  }

  return {
    transcriptPath,
    handlers,
    ctx,
    askedPrompts,
    switchCalls,
    cleanup: () => fs.rm(dir, { recursive: true, force: true }),
  }
}

test('classifier preserves Ben four-question framework and coding rules', () => {
  const prompt = buildStandalonePrompt('por que esse teste falha?', 'anterior', 'high')
  assert.match(prompt, /diagnosing a bug, explaining how code behaves, or reviewing a diff is at least medium/)
  assert.match(prompt, /data or database migration is high/)

  const orchPrompt = buildOrchestratorPrompt('migre a tabela users', '', 'high', 'high')
  assert.match(orchPrompt, /"planner":/)
  assert.match(orchPrompt, /"executor":/)

  assert.deepEqual(parseStandalonePick('```json\n{"level":"xhigh","why":"heavy — ship it."}\n```'), {
    level: 'xhigh',
    why: 'heavy, publish it',
  })
  assert.deepEqual(parseOrchestratorPick('{"planner":"high","executor":"medium","why":"ok"}'), {
    planner: 'high',
    executor: 'medium',
    why: 'ok',
  })
  assert.equal(cleanWhy('a — b ships.'), 'a, b publish')
})

test('clampLevelForModel respects dynamic catalog model family limits', () => {
  const families: Record<string, readonly EffortLevel[]> = {
    'gemini-4-neon': ['low', 'medium', 'high', 'xhigh'],
    'gemini-4-hydrogen': ['low', 'medium', 'high', 'xhigh'],
    'gemini-4-carbon': ['low', 'medium', 'high'],
    'claude-sonnet-5-5': ['low', 'medium', 'high'],
    'gpt-oss-120b': ['medium'],
  }
  assert.equal(clampLevelForModel('xhigh', 'gemini-4-neon-high', families), 'xhigh')
  assert.equal(clampLevelForModel('max', 'gemini-4-hydrogen-low', families), 'xhigh')
  assert.equal(clampLevelForModel('xhigh', 'gemini-4-carbon-high', families), 'high')
  assert.equal(clampLevelForModel('xhigh', 'claude-sonnet-5-5-high', families), 'high')
  assert.equal(clampLevelForModel('low', 'gpt-oss-120b-medium', families), 'medium')
})

for (const bust of [true, false]) {
  test(`Cache Alarm ${bust ? 'freezes' : 'does not freeze'} chat when cache rewrite is ${bust ? 'large' : 'small'}`, async () => {
    const wrote = bust ? 70_000 : 800
    const check = shouldFreezeOnStep({ watched: true, inputTokens: 1000 + wrote, cacheReadTokens: 1000 })
    assert.equal(check.bust, bust)

    const h = await setupHarness({
      mode: 'auto',
      picks: [{ level: 'high', why: 'migração de banco' }, { level: 'high', why: 'nao deve rodar se frozen' }],
      sockAvailable: true,
      transcriptRows: [
        { step_index: 0, source: 'USER_EXPLICIT', type: 'USER_INPUT', content: 'migre o banco' },
        { step_index: 1, source: 'MODEL', type: 'PLANNER_RESPONSE', model: 'gemini-4-neon-medium', input_tokens: 60_500, cache_read_tokens: 60_000, content: 'ok' },
      ],
    })

    try {
      await h.handlers.SessionStart(h.ctx, { hookEventName: 'SessionStart', conversationId: 'c1' })

      const pre1 = await h.handlers.PreInvocation(h.ctx, {
        hookEventName: 'PreInvocation',
        conversationId: 'c1',
        lastUserInput: 'migre o banco',
        modelName: 'gemini-4-neon-medium',
        transcriptPath: h.transcriptPath,
        invocationNum: 0,
      })
      assert.equal(pre1?.terminationBehavior, 'terminate')
      assert.equal(h.switchCalls.length, 1)
      assert.equal(h.switchCalls[0].resumePrompt, RESUME_TRIGGER)

      const bpFile = h.switchCalls[0].bypassFile
      await fs.mkdir(path.dirname(bpFile), { recursive: true })
      await fs.writeFile(bpFile, JSON.stringify({ hash: h.switchCalls[0].bypassHash, didSwitch: true, at: Date.now() }))

      const preReentry = await h.handlers.PreInvocation(h.ctx, {
        hookEventName: 'PreInvocation',
        conversationId: 'c1',
        lastUserInput: RESUME_TRIGGER,
        modelName: 'gemini-4-neon-high',
        transcriptPath: h.transcriptPath,
        invocationNum: 0,
      })
      assert.deepEqual(preReentry, {})
      assert.equal(h.askedPrompts.length, 1)

      await fs.appendFile(
        h.transcriptPath,
        JSON.stringify({
          step_index: 2,
          source: 'MODEL',
          type: 'PLANNER_RESPONSE',
          model: 'gemini-4-neon-high',
          input_tokens: 1000 + wrote,
          cache_read_tokens: 1000,
          content: 'done',
        }) + '\n',
      )

      const post = await h.handlers.PostInvocation(h.ctx, {
        hookEventName: 'PostInvocation',
        conversationId: 'c1',
        transcriptPath: h.transcriptPath,
      })

      if (bust) {
        assert.equal(post?.injectSteps?.length, 1)
        const md = (post?.injectSteps?.[0]?.systemMessage as { metadata: { user_markdown: string } }).metadata.user_markdown
        assert.match(md, /reescreveu o cache/)
      } else {
        assert.deepEqual(post, {})
      }

      await fs.appendFile(
        h.transcriptPath,
        JSON.stringify({ step_index: 3, source: 'USER_EXPLICIT', type: 'USER_INPUT', content: 'e agora?' }) + '\n',
      )
      await h.handlers.PreInvocation(h.ctx, {
        hookEventName: 'PreInvocation',
        conversationId: 'c1',
        lastUserInput: 'e agora?',
        modelName: 'gemini-4-neon-high',
        transcriptPath: h.transcriptPath,
        invocationNum: 0,
      })
      assert.equal(h.askedPrompts.length, bust ? 1 : 2)
    } finally {
      await h.cleanup()
    }
  })
}

test('Orchestrator mode classifies Planner and Executor separately and requests PTY switch', async () => {
  const h = await setupHarness({
    mode: 'auto',
    picks: [{ planner: 'high', executor: 'low', why: 'complex plan, simple edit' }],
    sockAvailable: true,
    transcriptRows: [
      { step_index: 0, source: 'USER_EXPLICIT', type: 'USER_INPUT', content: 'planeje e renomeie o campo' },
      { step_index: 1, source: 'MODEL', type: 'PLANNER_RESPONSE', model: 'gemini-4-neon-medium', content: 'a' },
      { step_index: 2, source: 'MODEL', type: 'PLANNER_RESPONSE', model: 'gemini-4-hydrogen-high', content: 'b' },
    ],
  })
  try {
    await h.handlers.SessionStart(h.ctx, { hookEventName: 'SessionStart', conversationId: 'orch1' })
    const res = await h.handlers.PreInvocation(h.ctx, {
      hookEventName: 'PreInvocation',
      conversationId: 'orch1',
      lastUserInput: 'planeje e renomeie o campo',
      modelName: 'gemini-pro-orchestrator-neon',
      transcriptPath: h.transcriptPath,
      invocationNum: 0,
    })
    assert.equal(res?.terminationBehavior, 'terminate')
    assert.equal(h.switchCalls.length, 1)
    assert.equal(h.switchCalls[0].mode, 'orchestrator')
    assert.equal(h.switchCalls[0].planner, 'high')
    assert.equal(h.switchCalls[0].executor, 'low')
    assert.equal(h.switchCalls[0].interactive, false)
  } finally {
    await h.cleanup()
  }
})

test('Advisory fallback without PTY supervisor emits userMarkdown and never blocks', async () => {
  const h = await setupHarness({
    mode: 'suggest',
    picks: [{ level: 'low', why: 'simple greeting' }],
    sockAvailable: false,
    transcriptRows: [{ step_index: 0, source: 'USER_EXPLICIT', type: 'USER_INPUT', content: 'oi' }],
  })
  try {
    await h.handlers.SessionStart(h.ctx, { hookEventName: 'SessionStart', conversationId: 'adv1' })
    const res = await h.handlers.PreInvocation(h.ctx, {
      hookEventName: 'PreInvocation',
      conversationId: 'adv1',
      lastUserInput: 'oi',
      modelName: 'gemini-4-neon-high',
      transcriptPath: h.transcriptPath,
      invocationNum: 0,
    })
    assert.equal(res?.terminationBehavior, undefined)
    assert.equal(res?.injectSteps?.length, 1)
    const md = (res?.injectSteps?.[0]?.systemMessage as { metadata: { user_markdown: string } }).metadata.user_markdown
    assert.match(md, /\/effort low/)
  } finally {
    await h.cleanup()
  }
})

test('Fail-open when modelComplete fails', async () => {
  const h = await setupHarness({
    mode: 'auto',
    picks: [],
    sockAvailable: true,
    transcriptRows: [{ step_index: 0, source: 'USER_EXPLICIT', type: 'USER_INPUT', content: 'oi' }],
  })
  try {
    const res = await h.handlers.PreInvocation(h.ctx, {
      hookEventName: 'PreInvocation',
      conversationId: 'fail1',
      lastUserInput: 'oi',
      modelName: 'gemini-4-neon-high',
      transcriptPath: h.transcriptPath,
      invocationNum: 0,
    })
    assert.deepEqual(res, {})
    assert.equal(h.switchCalls.length, 0)
  } finally {
    await h.cleanup()
  }
})
