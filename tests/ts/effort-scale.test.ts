import assert from 'node:assert/strict'
import test from 'node:test'
import { EffortScale } from '../../plugins/effort-optimizer/effort-scale.ts'

test('EffortScale merges config order with discovered catalog levels without hardcoding limits', () => {
  const scale = EffortScale.fromConfigAndCatalog(
    { effortOrder: ['low', 'medium', 'high', 'xhigh', 'max'] },
    { fetchedAt: Date.now(), families: { 'gemini-5-pro': ['high', 'ultra'] }, discoveredLevels: ['ultra'] },
  )

  assert.deepEqual(scale.allLevels(), ['low', 'medium', 'high', 'xhigh', 'max', 'ultra'])
  assert.equal(scale.normalize('Extra high'), 'xhigh')
  assert.equal(scale.normalize('ULTRA'), 'ultra')
  assert.equal(scale.label('ultra'), 'Ultra')
  assert.equal(scale.extractFromModelId('gemini-5-pro-ultra'), 'ultra')
  assert.equal(scale.stripFromModelId('gemini-5-pro-ultra'), 'gemini-5-pro')
})
