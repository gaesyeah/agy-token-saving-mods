import type { CommandInput, CommandResult, ModContextAPI } from '../../sdk/ts/types.ts'

export class EffortCommandHandler {
  public readonly modName: string

  constructor(modName = 'effort-optimizer') {
    this.modName = modName
  }

  async execute(ctx: ModContextAPI, input: CommandInput): Promise<CommandResult> {
    const sub = String(input.args[0] || 'status').trim().toLowerCase()
    const convId = String(input.event?.conversationId || process.env.ANTIGRAVITY_CONVERSATION_ID || '').trim()

    const sw = await ctx.switches()
    if (sw[this.modName] === false) {
      return {
        handled: true,
        title: '⚡ /effort-optimizer',
        markdown: 'Effort Optimizer is off globally in `switches.json`. Run `/mods on effort-optimizer` to enable it.',
      }
    }

    const store = ctx.store(this.modName)
    if (sub === 'auto' || sub === 'suggest') {
      await store.patch({ mode: sub, enabled: true })
      const md =
        sub === 'auto'
          ? 'Effort Optimizer: **auto**. Every prompt switches effort automatically (requires `agy-mods` for live PTY switching).'
          : 'Effort Optimizer: **suggest**. Prompts needing another effort show a quick confirmation bar.'
      return { handled: true, title: `⚡ /effort-optimizer ${sub}`, markdown: md }
    }

    if (sub === 'on' || sub === 'off') {
      const enabled = sub === 'on'
      const next = await store.patch({ enabled })
      const mode = next.mode === 'auto' ? 'auto' : 'suggest'
      return {
        handled: true,
        title: `⚡ /effort-optimizer ${sub}`,
        markdown: enabled ? `Effort Optimizer is **on** (${mode}).` : 'Effort Optimizer is **off**.',
      }
    }

    if (sub === 'unfreeze') {
      if (!convId) {
        return { handled: true, title: '⚡ /effort-optimizer unfreeze', markdown: 'No active conversation ID found to unfreeze.' }
      }
      await ctx.chatState(this.modName, convId).patch({ frozen: false, watchNext: false })
      return {
        handled: true,
        title: '⚡ /effort-optimizer unfreeze',
        markdown: `Effort Optimizer unfrozen for conversation \`${convId}\`.`,
      }
    }

    const cfg = await store.all()
    const mode = cfg.mode === 'auto' ? 'auto' : 'suggest'
    const enabled = cfg.enabled !== false
    const chat = convId ? await ctx.chatState(this.modName, convId).all() : {}
    const frozen = Boolean(chat.frozen)
    const ptyUp = await ctx.pty.isAvailable()
    const spend = await ctx.spend()
    const myToday = (spend.today || []).filter(r => r.mod === this.modName)
    const calls = myToday.reduce((a, r) => a + r.calls, 0)
    const usd = myToday.reduce((a, r) => a + r.usd, 0)

    return {
      handled: true,
      title: '⚡ /effort-optimizer status',
      markdown: [
        `- **State**: ${enabled ? 'on' : 'off'} | **Mode**: \`${mode}\`${frozen ? ' (**FROZEN** by Cache Alarm)' : ''}`,
        `- **PTY Supervisor**: ${ptyUp ? 'active' : 'inactive (running outside `agy-mods`; advisory mode)'}`,
        `- **Judge today**: ${calls} calls (~$${usd.toFixed(4)} list equiv)`,
        '- **Commands**: `/effort-optimizer auto | suggest | on | off | unfreeze | status`',
      ].join('\n'),
    }
  }
}
