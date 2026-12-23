package collect

// cursorPiUsage handles Cursor Agent calls recorded by the Pi bridge. The
// entry's Pi identity remains stable across forks. A cursor-agent provider
// identifies the execution path, not the billing plan.
func cursorPiUsage(e *Event, entry piEntry) bool {
	e.Bridge, e.Provider = "cursor-agent", "未识别"
	u := entry.Message.Usage
	if min(u.Input, u.Output, u.CacheRead, u.CacheWrite, u.TotalTokens) < 0 ||
		max(u.Input, u.Output, u.CacheRead, u.CacheWrite, u.TotalTokens) > 100_000_000_000 {
		return false
	}
	e.Input, e.Cached, e.Output, e.Unsplit = 0, 0, 0, 0
	e.RawTotal = u.TotalTokens
	// Current bridge logs include cached tokens in input. Other adapters
	// may split them out. Only add those buckets if the total confirms it.
	switch {
	case u.TotalTokens > 0 && u.Input+u.Output != u.TotalTokens:
		if u.Input+u.Output+u.CacheRead+u.CacheWrite == u.TotalTokens {
			addTokenBuckets(e, u.Input, u.CacheRead, u.CacheWrite, u.Output, u.TotalTokens)
			e.PlainInput, e.PlainKnown = u.Input, u.InputKnown
		} else {
			e.Unsplit = u.TotalTokens
		}
	case u.CacheRead+u.CacheWrite <= u.Input:
		e.Input, e.Cached, e.Output = u.Input, u.CacheRead, u.Output
	default:
		e.Unsplit = u.TotalTokens
	}
	if e.Input+e.Output > 0 {
		e.ReadKnown, e.WriteKnown = u.ReadKnown, u.WriteKnown
		e.CacheWrite = u.CacheWrite
		if u.Reasoning > 0 && u.Reasoning <= e.Output {
			e.Reasoning = u.Reasoning
		}
	}
	return e.Input+e.Output+e.Unsplit > 0
}
