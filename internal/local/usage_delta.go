package local

// Usage rows have a stable order. Replace one contiguous range after
// removing the common prefix and suffix, even across hour deletions or
// global display-name changes. A delta holds no reference to the old rows.
type rowDelta struct {
	Base      string `json:"base"`
	BaseCount int    `json:"baseCount"`
	Start     int    `json:"start"`
	Remove    int    `json:"remove"`
	Rows      []Row  `json:"rows"`
}

func diffRows(previous *usageRollup, rows []Row) *rowDelta {
	old := previous.rows
	start := 0
	for start < len(old) && start < len(rows) && old[start] == rows[start] {
		start++
	}
	end, oldEnd := len(rows), len(old)
	for end > start && oldEnd > start && old[oldEnd-1] == rows[end-1] {
		end--
		oldEnd--
	}
	// Pointer identity on Fast is conservative: a re-decoded equal value
	// may be resent, but a changed value can never be skipped.
	if end-start == len(rows) {
		return nil
	}
	return &rowDelta{Base: previous.version, BaseCount: len(old), Start: start, Remove: oldEnd - start, Rows: rows[start:end]}
}

func (u *usageRollup) deltaSince(version string) *rowDelta {
	if version == "" {
		return nil
	}
	if version == u.version {
		return &rowDelta{Base: version, BaseCount: len(u.rows), Rows: []Row{}}
	}
	if u.delta != nil && u.delta.Base == version {
		return u.delta
	}
	return nil
}
