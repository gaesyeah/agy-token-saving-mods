import assert from 'node:assert/strict'
import test from 'node:test'
import { mergeHookResults } from '../../plugins/mods-core/host/worker-host.ts'

test('mergeHookResults combines injectSteps and prioritizes terminate over force_continue', () => {
  const merged = mergeHookResults([
    undefined,
    { injectSteps: [{ a: 1 }], terminationBehavior: 'force_continue', reason: 'r1' },
    { injectSteps: [{ b: 2 }], terminationBehavior: 'terminate', decision: 'deny' },
  ])

  assert.deepEqual(merged, {
    injectSteps: [{ a: 1 }, { b: 2 }],
    terminationBehavior: 'terminate',
    decision: 'deny',
    reason: 'r1',
  })
})
