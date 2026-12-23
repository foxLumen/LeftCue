package local

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"leftcue/internal/collect"
)

func TestScanDeadlineFromCompletion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const interval = 30 * time.Minute
		s := new(Store)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		scans := 0
		discover := func() []collect.Source {
			scans++
			cancel()
			return []collect.Source{{Files: []string{"unused"}}}
		}
		if !s.begin() {
			t.Fatal("no initial scan")
		}
		time.Sleep(15 * time.Second)
		s.finishScan(ctx, nil)
		time.Sleep(interval - 15*time.Second)
		if d := s.RefreshIfDue(ctx, discover); d != 15*time.Second {
			t.Fatalf("startup duration ignored: %s", d)
		}
		time.Sleep(12 * time.Second)
		if !s.begin() || s.Refresh(ctx, discover) {
			t.Fatal("manual scan not coalesced")
		}
		time.Sleep(3 * time.Second)
		if d := s.RefreshIfDue(ctx, discover); d != interval {
			t.Fatalf("busy delay %s", d)
		}
		time.Sleep(4 * time.Second)
		s.finishScan(ctx, nil)
		if d := s.RefreshIfDue(ctx, discover); d != interval {
			t.Fatalf("stale timer queued a scan: %s", d)
		}
		time.Sleep(interval - 4*time.Second)
		if d := s.RefreshIfDue(ctx, discover); d != 4*time.Second {
			t.Fatalf("early timer delay %s", d)
		}
		synctest.Wait()
		if scans != 0 {
			t.Fatal("unexpected scheduled discovery")
		}
		time.Sleep(4 * time.Second)
		s.RefreshIfDue(ctx, discover)
		synctest.Wait()
		if scans != 1 {
			t.Fatalf("discoveries %d", scans)
		}
	})
}
