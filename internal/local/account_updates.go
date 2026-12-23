package local

import (
	"context"
	"strconv"
	"sync"
	"time"
)

// Readers share a generation. Capture it before reading the snapshot so
// a change racing the HTTP response will wake the very next request.
type accountUpdates struct {
	mu       sync.Mutex
	revision uint64
	changed  chan struct{}
}

func (s *Store) accountRevision() (string, <-chan struct{}) {
	u := &s.updates
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.changed == nil {
		u.changed = make(chan struct{})
	}
	return strconv.FormatUint(u.revision, 10), u.changed
}

func (s *Store) notifyAccounts() {
	u := &s.updates
	u.mu.Lock()
	defer u.mu.Unlock()
	u.revision++
	if u.changed != nil {
		close(u.changed)
		u.changed = nil
	}
}

func (s *Store) accountStatus(ctx context.Context, q *QuotaSync, b *browserBridge, after string) (string, QuotaStatus, browserView) {
	revision, changed := s.accountRevision()
	status, browser := q.Status(), b.status()
	if after == revision && (status.Running || browser.Running) {
		select {
		case <-changed:
		case <-time.After(1200 * time.Millisecond):
		case <-ctx.Done():
			return revision, status, browser
		}
		revision, _ = s.accountRevision()
		status, browser = q.Status(), b.status()
	}
	return revision, status, browser
}
