import assert from 'node:assert/strict'
import fs from 'node:fs/promises'
import path from 'node:path'
import test from 'node:test'
import { EffortScale } from '../../plugins/effort-optimizer/effort-scale.ts'
import { ModelPickerParser } from '../../plugins/effort-optimizer/picker-parser.ts'

test('ModelPickerParser parses real Orchestrator fixture and handles ceiling locks', async () => {
  const fixturePath = path.resolve(import.meta.dirname, '../fixtures/model-picker-orchestrator.txt')
  const lines = (await fs.readFile(fixturePath, 'utf8')).split('\n')

  const parser = new ModelPickerParser(new EffortScale(['low', 'medium', 'high', 'xhigh', 'max', 'ultra']))
  const parsed = parser.parse(lines)

  assert.equal(parsed.found, true)
  assert.equal(parsed.isSelected, true)
  assert.equal(parsed.focusedField, 'plannerModel')
  assert.equal(parsed.plannerEffort, 'high')
  assert.equal(parsed.executorEffort, 'high')

  assert.equal(parser.nextKey(parsed, { planner: 'xhigh', executor: 'low' }), 'tab')

  const onPlannerEffort = parser.parse([
    'Switch Model',
    '> Orchestrator          (current)',
    '▸ Planner      Claude Opus 5.5       1 of 4    Effort  ◂ ●━━━━━━━◉ ▸ [high]',
    '  Executor     Claude Sonnet 5.5     1 of 2    Effort    ●━━━━━━━◉───○    high',
  ])
  assert.equal(onPlannerEffort.focusedField, 'plannerEffort')
  assert.equal(onPlannerEffort.focusedEffort, 'high')
  assert.equal(parser.nextKey(onPlannerEffort, { planner: 'ultra', executor: 'low' }), 'right')
  assert.equal(
    parser.nextKey(onPlannerEffort, { planner: 'ultra', executor: 'low' }, { plannerEffort: 'high' }),
    'tab',
  )
})
