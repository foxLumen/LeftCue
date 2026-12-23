package local

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"leftcue/internal/collect"
)

func TestAccountSnapshotRevision(t *testing.T) {
	b := deepSeekFixture(t)
	read := func(query string) string {
		t.Helper()
		var out struct{ Revision string }
		body := b.call("GET", "/api/quotas"+query, grokTestOrigin, "", 200)
		if json.Unmarshal(body, &out) != nil || out.Revision == "" {
			t.Fatal("missing account revision")
		}
		return out.Revision
	}
	old := read("")
	if read("?after="+old) != old {
		t.Fatal("idle reads advanced the revision")
	}
}

func TestAccountSnapshotCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := new(Store)
		q := &QuotaSync{store: s}
		q.status.Running = true
		ctx, cancel := context.WithCancel(t.Context())
		req := httptest.NewRequestWithContext(ctx, "GET", "http://localhost/api/quotas?after=0", nil)
		w := httptest.NewRecorder()
		done := make(chan struct{})
		go func() { s.Handler("localhost", nil, func() bool { return false }, q).ServeHTTP(w, req); close(done) }()
		synctest.Wait()
		cancel()
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("abandoned request still waiting")
		}
		if w.Body.Len() != 0 {
			t.Error("wrote after client left")
		}
		if !q.Status().Running {
			t.Error("client cancellation stopped work")
		}
	})
}

func TestAccountWaitPerResult(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := new(Store)
		q := &QuotaSync{store: s}
		q.status.Running = true
		first, _ := s.accountRevision()
		wait := func(after string) <-chan string {
			result := make(chan string, 1)
			go func() { v, _, _ := s.accountStatus(t.Context(), q, nil, after); result <- v }()
			synctest.Wait()
			return result
		}
		a, b := wait(first), wait(first)
		if len(a)+len(b) != 0 {
			t.Fatal("no change yet")
		}
		s.notifyAccounts()
		synctest.Wait()
		if len(a)+len(b) != 2 {
			t.Fatal("did not wake every observer")
		}
		second := <-a
		if second == first || <-b != second {
			t.Fatal("wrong generation")
		}
		// A result published between HTTP reads cannot be missed.
		s.notifyAccounts()
		stale := wait(second)
		if len(stale) != 1 {
			t.Fatal("waiting on a stale token")
		}
		v := <-stale
		pending := wait(v)
		time.Sleep(1199 * time.Millisecond)
		if len(pending) != 0 {
			t.Fatal("premature timeout")
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if len(pending) != 1 || <-pending != v {
			t.Fatal("missing progress fallback")
		}
		slow := wait(v)
		q.finishReads()
		synctest.Wait()
		if len(slow) != 1 {
			t.Fatal("last result did not wake observer")
		}
	})
}

func TestBrowserPublishesBeforeNextSite(t *testing.T) {
	b := testBridge(t)
	saveMemberFixture(t, b.store, grokPremiumFixture("demo", b.now))
	b.submit(sampleGrok, "ok")
	b.now = b.now.Add(time.Minute)
	first, second := make(chan struct{}), make(chan struct{})
	release, finish := make(chan struct{}), make(chan struct{})
	b.live.SetBrowserReader(func(ctx context.Context, source, mode string) ([]byte, error) {
		if source == "grok" {
			close(first)
			select {
			case <-release:
				return []byte(sampleGrok), nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		close(second)
		select {
		case <-finish:
		case <-ctx.Done():
		}
		return nil, context.Canceled
	})
	b.configure(refreshGrokSite, 200)
	wait := func(signal <-chan struct{}) {
		t.Helper()
		select {
		case <-signal:
		case <-time.After(3 * time.Second):
			t.Fatal("browser step timeout")
		}
	}
	wait(first)
	b.configure(`{"action":"connect","source":"play"}`, 200)
	b.configure(refreshGrokSite, 409)
	rev, changed := b.store.accountRevision()
	b.now = b.now.Add(17 * time.Second)
	close(release)
	wait(second)
	select {
	case <-changed:
	default:
		t.Fatal("next website started without notifying the first result")
	}
	var response struct {
		Revision string
		Browser  browserView
	}
	data := b.call("GET", "/api/quotas?after="+rev, grokTestOrigin, "", 200)
	if err := json.Unmarshal(data, &response); err != nil || response.Revision == rev || !response.Browser.Running ||
		response.Browser.Sources["grok"].State != "ok" || response.Browser.NextRefresh["grok"] != b.now.Unix()+30 {
		t.Fatal("missing intermediate browser result or wrong deadline")
	}
	_, last := b.store.accountRevision()
	close(finish)
	b.live.Wait()
	select {
	case <-last:
	default:
		t.Fatal("missing last website notification")
	}
}

func TestAccountRetryHint(t *testing.T) {
	b := deepSeekFixture(t)
	card := mustPiPrefs(t, b).Accounts[0]
	b.live.SetDeepSeekReader(noPiPrompt, func(context.Context, []byte) ([]WalletBalance, error) { return nil, errBalanceTimeout })
	b.live.direct.grants[card.ID] = directLogin{owner: walletOwner(card), key: []byte("fixture")}
	b.refreshOne(card.ID, "")
	b.live.Wait()
	read := func() map[string]int64 {
		var data struct{ RetryIn map[string]int64 }
		if json.Unmarshal(b.call("GET", "/api/quotas", grokTestOrigin, "", 200), &data) != nil {
			t.Fatal("invalid account snapshot")
		}
		return data.RetryIn
	}
	retry := read()
	if retry["api"] != 60 || retry["subscription"] != 0 {
		t.Fatal("wrong scope or deadline", retry)
	}
	b.now = b.now.Add(59 * time.Second)
	if read()["api"] != 1 {
		t.Fatal("remaining retry time not updated")
	}
}

func TestSubscriptionRetryDoesNotRefreshOtherCards(t *testing.T) {
	b := testBridge(t)
	a, other := testSnapshot("codex"), grokPremiumFixture("cursor", b.now)
	a.At, other.At = b.now.Unix(), b.now.Unix()
	for _, account := range []collect.Quota{a, other} {
		if err := b.store.saveQuota(t.Context(), Poll{Source: account.Source, Checked: account.At}, &account); err != nil {
			t.Fatal(err)
		}
	}
	attempts := 0
	b.attachReaders(QuotaReader{Source: "codex", Read: func(context.Context) (collect.Quota, error) {
		attempts++
		if attempts == 1 {
			return collect.Quota{}, context.DeadlineExceeded
		}
		return a, nil
	}}, QuotaReader{Source: "cursor", Read: func(context.Context) (collect.Quota, error) {
		t.Error("retry touched another account")
		return other, nil
	}})
	b.now = b.now.Add(30 * time.Second)
	b.refreshOne(a.ID, "")
	b.live.Wait()
	var snapshot struct{ RetryIn map[string]int64 }
	if err := json.Unmarshal(b.call("GET", "/api/quotas", grokTestOrigin, "", 200), &snapshot); err != nil || snapshot.RetryIn["subscription"] != 60 || snapshot.RetryIn["api"] != 0 {
		t.Fatal("unexpected retry hint", snapshot.RetryIn, err)
	}
	d := demand{page: "accounts", section: "both"}
	b.now = b.now.Add(59 * time.Second)
	if plan := b.live.schedule(d); plan.Running || plan.Next != 1 {
		t.Fatal("retry too soon", plan)
	}
	b.now = b.now.Add(time.Second)
	b.live.schedule(d)
	b.live.Wait()
	if attempts != 2 || quotaByID(t, b.store, a.ID, b.now).At != b.now.Unix() {
		t.Fatal("missing retry")
	}
}

func TestWebsiteRetryIndependentOfClientCooldown(t *testing.T) {
	b := testBridge(t)
	now := b.now.Unix()
	q := grokPremiumFixture("demo", b.now)
	q.At = now
	q.Limits = nil
	q.Subscription = nil
	status := QuotaStatus{Sources: []Poll{{Source: "cursor", Checked: now}}}
	web := browserView{Available: true,
		Sources:     map[string]browserStatus{"grok": {State: "skipped", At: now}},
		NextRefresh: map[string]int64{"grok": now + 60},
		links:       map[string]browserLink{"grok": {identity: collect.Hash("grok", q.ID, q.Email), synced: now - 360}},
	}
	if err := b.store.accountChecks(t.Context(), &status, web, []collect.Quota{q}, Preferences{}, now); err != nil {
		t.Fatal(err)
	}
	if status.ManualReadyAt[q.ID] != now+30 || status.retryIn["subscription"] != 60 {
		t.Fatal("manual cooldown hid website retry", status.ManualReadyAt[q.ID], status.retryIn)
	}
}
