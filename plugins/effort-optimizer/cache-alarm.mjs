export const BUST_TOKENS = 20_000

/**
 * Cache Alarm: if changing effort caused >= 20k tokens to be rewritten
 * and more tokens were rewritten than read from cache, freeze further changes in this chat.
 */
export function shouldFreezeOnStep({ watched, inputTokens = 0, cacheReadTokens = 0 }) {
  const inp = Math.max(0, Number(inputTokens) || 0)
  const read = Math.max(0, Number(cacheReadTokens) || 0)
  const wrote = Math.max(0, inp - read)
  const bust = Boolean(watched) && wrote >= BUST_TOKENS && wrote > read
  return { bust, wrote, read }
}
