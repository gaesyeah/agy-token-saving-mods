export interface CacheAlarmCheckResult {
  bust: boolean
  wrote: number
  read: number
  reason?: string
}

export interface CacheAlarmCheckInput {
  watched: boolean
  inputTokens?: number
  cacheReadTokens?: number
  currentCreatedAt?: string
  prevSameFamily?: {
    createdAt?: string
    cacheReadTokens?: number
  } | null
  bustTokens?: number
  hotWindowSec?: number
}

/**
 * Detects when switching effort within a hot cache window forces a full prompt-cache rewrite.
 */
export class CacheAlarmGuard {
  public readonly defaultBustTokens: number
  public readonly defaultHotWindowSec: number

  constructor(defaultBustTokens = 20_000, defaultHotWindowSec = 90) {
    this.defaultBustTokens = defaultBustTokens > 0 ? defaultBustTokens : 20_000
    this.defaultHotWindowSec = defaultHotWindowSec > 0 ? defaultHotWindowSec : 90
  }

  check(input: CacheAlarmCheckInput): CacheAlarmCheckResult {
    const threshold = input.bustTokens && input.bustTokens > 0 ? input.bustTokens : this.defaultBustTokens
    const hotWindowMs = (input.hotWindowSec && input.hotWindowSec > 0 ? input.hotWindowSec : this.defaultHotWindowSec) * 1000
    const uncachedIn = Math.max(0, Number(input.inputTokens || 0))
    const readToks = Math.max(0, Number(input.cacheReadTokens || 0))

    if (!input.watched) {
      return { bust: false, wrote: uncachedIn, read: readToks }
    }

    if (!input.prevSameFamily) {
      return { bust: false, wrote: uncachedIn, read: readToks, reason: 'no_previous_same_family_turn' }
    }

    if (input.currentCreatedAt && input.prevSameFamily.createdAt) {
      const curMs = Date.parse(input.currentCreatedAt)
      const prevMs = Date.parse(input.prevSameFamily.createdAt)
      if (!Number.isNaN(curMs) && !Number.isNaN(prevMs) && curMs - prevMs > hotWindowMs) {
        return { bust: false, wrote: uncachedIn, read: readToks, reason: 'outside_hot_window' }
      }
    }

    // Antigravity transcript reports uncached input_tokens separately from cache_read_tokens.
    const bust = uncachedIn >= threshold && uncachedIn > readToks
    return { bust, wrote: uncachedIn, read: readToks }
  }
}
