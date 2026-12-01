import type { CommandHandler, HookEventName, HookHandler } from './types.ts'

export interface RegisteredHook {
  eventName: HookEventName
  fn: HookHandler
}

export interface RegisteredCommand {
  name: string
  fn: CommandHandler
}

/**
 * Base class every TypeScript mod extends to register lifecycle hooks and local slash commands.
 */
export abstract class BaseMod {
  abstract readonly name: string

  private readonly hooks: RegisteredHook[] = []
  private readonly commands: RegisteredCommand[] = []

  abstract register(): void | Promise<void>

  protected onHook(eventName: HookEventName, handler: HookHandler): void {
    if (typeof handler === 'function') {
      this.hooks.push({ eventName, fn: handler })
    }
  }

  protected onCommand(commandName: string, handler: CommandHandler): void {
    const clean = String(commandName || '').trim().toLowerCase().replace(/^\/+/, '')
    if (clean && typeof handler === 'function') {
      this.commands.push({ name: clean, fn: handler })
    }
  }

  getHooks(): readonly RegisteredHook[] {
    return this.hooks
  }

  getCommands(): readonly RegisteredCommand[] {
    return this.commands
  }
}
