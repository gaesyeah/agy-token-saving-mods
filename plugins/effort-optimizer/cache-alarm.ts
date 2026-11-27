export const BUST_TOKENS = 20_000

export function shouldFreezeOnStep({
  watched,
  inputTokens = 0,
  cacheReadTokens = 0,
}: {
  watched: boolean
  inputTokens?: number
  cacheReadTokens?: number
}): { bust: boolean; wrote: number; read: number } {
  const inp = Math.max(0, Number(inputTokens) || 0)
  const read = Math.max(0, Number(cacheReadTokens) || 0)
  const wrote = Math.max(0, inp - read)
  const bust = Boolean(watched) && wrote >= BUST_TOKENS && wrote > read
  return { bust, wrote, read }
}
