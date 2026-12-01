import assert from 'node:assert/strict'
import test from 'node:test'
import { EffortClassifier } from '../../plugins/effort-optimizer/classifier.ts'
import { EffortScale } from '../../plugins/effort-optimizer/effort-scale.ts'

test('EffortClassifier samples head+tail of long prompts and injects dynamic levels', () => {
  const scale = new EffortScale(['low', 'medium', 'high', 'xhigh', 'max', 'ultra'])
  const classifier = new EffortClassifier(scale)

  const longPrompt =
    'INTRO CONTEXT START ' +
    'x'.repeat(11_000) +
    ' CLOSING CONSTRAINT: execute all changes rigorously and verify invariants.'

  const sampled = EffortClassifier.samplePrompt(longPrompt, 4000)
  assert.match(sampled, /^INTRO CONTEXT START/)
  assert.match(sampled, /chars omitted/)
  assert.match(sampled, /CLOSING CONSTRAINT: execute all changes rigorously/)

  const standalone = classifier.buildStandalonePrompt(longPrompt, 'anterior', 'medium')
  assert.match(standalone, /low\|medium\|high\|xhigh\|max\|ultra/)
  assert.match(standalone, /rigorous multi-part conceptual\/analytical synthesis/)
  assert.match(standalone, /CLOSING CONSTRAINT: execute all changes rigorously/)

  const orch = classifier.buildOrchestratorPrompt('migre a tabela users', '', 'high', 'high')
  assert.match(orch, /"planner":/)
  assert.match(orch, /"executor":/)

  assert.deepEqual(classifier.parseStandalonePick('```json\n{"level":"ultra","why":"heavy — ship it."}\n```'), {
    level: 'ultra',
    why: 'heavy, publish it',
  })
  assert.deepEqual(classifier.parseOrchestratorPick('{"planner":"high","executor":"medium","why":"ok"}'), {
    planner: 'high',
    executor: 'medium',
    why: 'ok',
  })
  assert.equal(EffortClassifier.cleanWhy('a — b ships.'), 'a, b publish')
})
