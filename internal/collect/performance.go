package collect

import "strconv"

// Optional timing fields must never invalidate a usage record. Accept only
// positive whole milliseconds; malformed or missing timing stays unavailable.
type milliseconds int64

func (m *milliseconds) UnmarshalJSON(b []byte) error {
	n, err := strconv.ParseUint(string(b), 10, 53)
	if err == nil {
		*m = milliseconds(n)
	}
	return nil
}

// Duration is a single request's wall time, not an entire sequence of calls.
// Prefer explicit generation time. Even after removing a known first-token
// delay, the remaining elapsed time can include network/client overhead.
func (e *Event) recordTiming(ttft, duration, generation milliseconds) {
	if e.Output <= 0 {
		return
	}
	if duration == 0 || ttft <= duration {
		e.TTFTms = int64(ttft)
	}
	if generation > 0 {
		e.GenerationMS = int64(generation)
	} else if duration > ttft {
		e.GenerationMS = int64(duration - ttft)
		e.Estimated = true
	}
}
