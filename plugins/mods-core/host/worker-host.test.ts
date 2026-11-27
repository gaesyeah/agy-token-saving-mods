import assert from 'node:assert/strict'
import test from 'node:test'
import { wrapTranscriptSnapshot } from './worker-host.ts'

test('wrapTranscriptSnapshot exposes standalone and orchestrator helpers', () => {
  const snap = wrapTranscriptSnapshot({
    userInputs: [{ stepIndex: 0, text: 'oi' }],
    modelSteps: [
      { stepIndex: 1, model: 'gemini-4-neon-high', inputTokens: 100, cacheReadTokens: 0, outputTokens: 10, thinkingTokens: 0, content: 'a' },
      { stepIndex: 2, model: 'gemini-4-hydrogen-low', inputTokens: 120, cacheReadTokens: 80, outputTokens: 15, thinkingTokens: 0, content: 'b' },
    ],
  })

  assert.equal(snap.lastUserStep()?.text, 'oi')
  assert.equal(snap.lastAssistantText(), 'b')
  const info = snap.detectCurrentEffort('gemini-pro-orchestrator-neon')
  assert.equal(info.isOrchestrator, true)
  assert.equal(info.plannerEffort, 'high')
  assert.equal(info.executorEffort, 'low')
})
