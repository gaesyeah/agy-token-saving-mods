import assert from 'node:assert/strict'
import fs from 'node:fs/promises'
import os from 'node:os'
import path from 'node:path'
import test from 'node:test'
import { PluginHost, mergeHookResults } from '../../sdk/ts/host.ts'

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

test('PluginHost loads BaseMod classes, registers commands, and isolates dispatch metadata', async () => {
  const dir = await fs.mkdtemp(path.join(os.tmpdir(), 'agy-host-test-'))
  try {
    const modDir = path.join(dir, 'sample-mod')
    await fs.mkdir(modDir, { recursive: true })
    const modFile = path.join(modDir, 'mod.ts')
    const baseModPath = path.resolve(import.meta.dirname, '../../sdk/ts/base-mod.ts')
    await fs.writeFile(
      modFile,
      `
import { BaseMod } from ${JSON.stringify(baseModPath)}
export default class SampleMod extends BaseMod {
  public readonly name = 'sample-mod'
  register() {
    this.onCommand('sample', (_ctx, input) => 'cmd:' + input.args.join(','))
    this.onHook('PreInvocation', async (ctx) => {
      await ctx.modelComplete({ mod: 'sample-mod', prompt: 'hi' })
      return {}
    })
  }
}
`,
      'utf8',
    )

    const seenMeta: Array<{ lsAddress: string; csrfToken: string }> = []
    const host = new PluginHost(async (method, params) => {
      if (method === 'core.modelComplete') {
        seenMeta.push({
          lsAddress: String(params?.lsAddress || ''),
          csrfToken: String(params?.csrfToken || ''),
        })
        return { ok: true, model: 'test', text: 'ok' }
      }
      return {}
    })

    const init = await host.init({
      paths: {
        home: dir,
        geminiDir: dir,
        agyDir: dir,
        configDir: dir,
        modsDir: dir,
        logsDir: dir,
        stateDir: dir,
        repoRoot: dir,
      },
      modFiles: [modFile],
    })
    assert.deepEqual(init.mods, ['sample-mod'])
    assert.deepEqual(init.commands, ['sample'])

    const cmd = await host.dispatchCommand({ command: 'sample', args: ['a', 'b'], rawArgs: 'a b' })
    assert.equal(cmd.handled, true)
    assert.equal(cmd.markdown, 'cmd:a,b')

    await host.dispatchHook({
      event: { hookEventName: 'PreInvocation' },
      meta: { lsAddress: '127.0.0.1:1111', csrfToken: 't1' },
    })
    await host.dispatchHook({
      event: { hookEventName: 'PreInvocation' },
      meta: { lsAddress: '127.0.0.1:2222', csrfToken: 't2' },
    })
    assert.deepEqual(seenMeta, [
      { lsAddress: '127.0.0.1:1111', csrfToken: 't1' },
      { lsAddress: '127.0.0.1:2222', csrfToken: 't2' },
    ])
  } finally {
    await fs.rm(dir, { recursive: true, force: true })
  }
})
