import assert from 'node:assert/strict'
import crypto from 'node:crypto'
import fs from 'node:fs/promises'
import os from 'node:os'
import path from 'node:path'
import test from 'node:test'
import { getPaths } from '../mods-core/src/paths.mjs'
import { createChatState, createStore } from '../mods-core/src/state.mjs'
import { parseTranscriptText } from '../mods-core/src/transcript.mjs'
import { shouldFreezeOnStep } from './cache-alarm.mjs'
import {
  buildOrchestratorPrompt,
  buildStandalonePrompt,
  clampLevelForModel,
  cleanWhy,
  parseOrchestratorPick,
  parseStandalonePick,
} from './classifier.mjs'
import { RESUME_TRIGGER, register } from './mod.mjs'

async function setupHarness({ mode = 'auto', picks = [], sockAvailable = false, transcriptRows = [] } = {}) {
  const dir = await fs.mkdtemp(path.join(os.tmpdir(), 'agy-effort-test-'))
  process.env.AGY_MODS_HOME = dir
  const paths = getPaths()
  const store = createStore(paths, 'effort-optimizer')
  await store.patch({ mode, enabled: true })

  const transcriptPath = path.join(dir, 'transcript.jsonl')
  await fs.writeFile(transcriptPath, transcriptRows.map(r => JSON.stringify(r)).join('\n') + '\n', 'utf8')

  const handlers = {}
  await register({
    name: 'effort-optimizer',
    on(evt, fn) {
      handlers[evt] = fn
    },
  })

  const askedPrompts = []
  const switchCalls = []
  const logs = []

  const ctx = {
    paths,
    store: mod => createStore(paths, mod),
    chatState: (mod, id) => createChatState(paths, mod, id),
    log: async input => logs.push(input),
    parseTranscript: async p => parseTranscriptText(await fs.readFile(p || transcriptPath, 'utf8').catch(() => '')),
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
      isAvailable: () => sockAvailable,
      screenStatus: async () => null,
      requestEffortSwitch: async req => {
        switchCalls.push(req)
        return { ok: true, accepted: true }
      },
    },
    userMarkdown(markdown, systemText = '') {
      return { systemMessage: { systemMessage: systemText, metadata: { user_markdown: markdown } } }
    },
  }

  return {
    dir,
    paths,
    transcriptPath,
    handlers,
    ctx,
    askedPrompts,
    switchCalls,
    logs,
    cleanup: async () => {
      delete process.env.AGY_MODS_HOME
      await fs.rm(dir, { recursive: true, force: true })
    },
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
  const families = {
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

      // First turn triggers switch via PTY supervisor
      const pre1 = await h.handlers.PreInvocation(h.ctx, {
        hookEventName: 'PreInvocation',
        conversationId: 'c1',
        lastUserInput: 'migre o banco',
        modelName: 'gemini-4-neon-medium',
        transcriptPath: h.transcriptPath,
        invocationNum: 0,
      })
      assert.equal(pre1.terminationBehavior, 'terminate')
      assert.equal(h.switchCalls.length, 1)
      assert.equal(h.switchCalls[0].resumePrompt, RESUME_TRIGGER)

      // Supervisor writes bypass file after switching
      const bpFile = h.switchCalls[0].bypassFile
      await fs.mkdir(path.dirname(bpFile), { recursive: true })
      await fs.writeFile(bpFile, JSON.stringify({ hash: h.switchCalls[0].bypassHash, didSwitch: true, at: Date.now() }))

      // Re-entry with short resume trigger passes cleanly without duplicating or re-classifying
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

      // PostInvocation sees model response token counts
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
        assert.equal(post.injectSteps.length, 1)
        assert.match(post.injectSteps[0].systemMessage.metadata.user_markdown, /reescreveu o cache/)
      } else {
        assert.deepEqual(post, {})
      }

      // Next user prompt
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
    assert.equal(res.terminationBehavior, 'terminate')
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
    transcriptRows: [
      { step_index: 0, source: 'USER_EXPLICIT', type: 'USER_INPUT', content: 'oi' },
    ],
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
    assert.equal(res.terminationBehavior, undefined)
    assert.equal(res.injectSteps.length, 1)
    assert.match(res.injectSteps[0].systemMessage.metadata.user_markdown, /\/effort low/)
  } finally {
    await h.cleanup()
  }
})

test('Fail-open when modelComplete fails', async () => {
  const h = await setupHarness({
    mode: 'auto',
    picks: [], // causes modelComplete to return ok: false
    sockAvailable: true,
    transcriptRows: [
      { step_index: 0, source: 'USER_EXPLICIT', type: 'USER_INPUT', content: 'oi' },
    ],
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
