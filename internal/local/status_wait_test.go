package local

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"testing/fstest"
	"testing/synctest"
	"time"
)

func TestStatusWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := new(Store)
		h := s.Handler("localhost", fstest.MapFS{}, nil)
		get := func(ctx context.Context, suffix string) <-chan string {
			body := make(chan string, 1)
			go func() {
				w := httptest.NewRecorder()
				h.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", "http://localhost/api/status"+suffix, nil))
				body <- w.Body.String()
			}()
			synctest.Wait()
			return body
		}
		ctx := t.Context()
		check := func(body string, running bool) {
			t.Helper()
			var out struct{ Running, WaitForScan bool }
			if json.Unmarshal([]byte(body), &out) != nil || out.Running != running || out.WaitForScan != running {
				t.Errorf("unexpected status %s", body)
			}
		}
		const wait = "?wait=1"
		check(<-get(ctx, wait), false)
		if !s.begin() {
			t.Fatal("scan did not start")
		}
		check(<-get(ctx, ""), true)
		pending := get(ctx, wait)
		canceled, cancel := context.WithCancel(ctx)
		abandoned := get(canceled, wait)
		cancel()
		synctest.Wait()
		if len(abandoned) != 1 || <-abandoned != "" {
			t.Error("client cancellation did not release status wait")
		}
		time.Sleep(1249 * time.Millisecond)
		if len(pending) != 0 {
			t.Error("returned before progress timeout")
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if len(pending) != 1 {
			t.Fatal("no progress response")
		}
		check(<-pending, true)
		a, b := get(ctx, wait), get(ctx, wait)
		// New history requested during a scan must keep existing listeners until the final pass.
		if !s.finishScan(ctx, historyRanges{{First: 1, Last: 2}}) {
			t.Fatal("missing rescan")
		}
		synctest.Wait()
		if len(a)+len(b) != 0 {
			t.Error("listeners woke on intermediate pass")
		}
		s.finishScan(ctx, nil)
		synctest.Wait()
		if len(a)+len(b) != 2 {
			t.Fatal("listeners missed scan completion")
		}
		check(<-a, false)
		check(<-b, false)
		if !s.begin() {
			t.Fatal("next scan did not start")
		}
		next := get(ctx, wait)
		if len(next) != 0 {
			t.Error("reused previous notification")
		}
		s.finishScan(canceled, nil)
		synctest.Wait()
		if len(next) != 1 {
			t.Fatal("canceled scan left listener hanging")
		}
		check(<-next, false)
	})
}
