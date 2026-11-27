package cachealarm

const DefaultBustTokens int64 = 20_000

type Result struct {
	Bust  bool  `json:"bust"`
	Wrote int64 `json:"wrote"`
	Read  int64 `json:"read"`
}

func Check(watched bool, inputTokens, cacheReadTokens, bustTokens int64) Result {
	if bustTokens <= 0 {
		bustTokens = DefaultBustTokens
	}
	if inputTokens < 0 {
		inputTokens = 0
	}
	if cacheReadTokens < 0 {
		cacheReadTokens = 0
	}
	wrote := inputTokens - cacheReadTokens
	if wrote < 0 {
		wrote = 0
	}
	bust := watched && wrote >= bustTokens && wrote > cacheReadTokens
	return Result{
		Bust:  bust,
		Wrote: wrote,
		Read:  cacheReadTokens,
	}
}
