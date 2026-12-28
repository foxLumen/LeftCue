package local

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"leftcue/internal/collect"
)

const manualAll = `{"page":"accounts","section":"both","mode":"manual"}`

func googleAll(id string) string {
	return strings.TrimSuffix(manualAll, "}") + `,"googleId":"` + id + `"}`
}

func TestRefreshAllGoogleTarget(t *testing.T) {
	b := googleBillingFixture(t)
	bindGemini(t, b)
	q := memberFixture("demo", b.now)
	visits, reads := 0, 0
	b.attachReaders(QuotaReader{Source: "agy", ManualOnly: true,
		Read: func(context.Context) (collect.Quota, error) {
			t.Error("unexpected discovery")
			return collect.Quota{}, nil
		},
		ReadGoogle: func(ctx context.Context, email string) (collect.Quota, error) {
			if email != q.Email {
				t.Error("wrong login")
			}
			reads++
			return q, nil
		}})
	b.live.SetBrowserReader(func(ctx context.Context, site, mode string) ([]byte, error) {
		if site == "play" {
			return []byte(playBill), nil
		}
		if site != "gemini" || mode != "refresh-play" {
			t.Error("wrong site or session")
		}
		visits++
		return geminiBill("a"), nil
	})
	post := func(body string, code int) {
		t.Helper()
		b.call("POST", "/api/check-accounts", grokTestOrigin, body, code)
		b.live.Wait()
	}
	all := googleAll(q.ID)
	b.now = b.now.Add(30 * time.Second)
	post(all, 200)
	post(all, 200)
	if reads != 1 || visits != 1 || quotaByID(t, b.store, q.ID, b.now).At != b.now.Unix() || readWalletPrefs(t, b.store, 3).Accounts[0].Wallet.At != b.now.Unix() {
		t.Fatalf("expected fresh subscription and wallet once, got %d and %d", reads, visits)
	}
	b.now = b.now.Add(time.Minute)
	for _, body := range []string{strings.Replace(all, "manual", "auto", 1), strings.Replace(all, "both", "api", 1), strings.Replace(all, "accounts", "usage", 1), googleAll(""), googleAll("cursor-" + strings.Repeat("b", 32))} {
		post(body, 400)
	}
	post(googleAll("agy-"+strings.Repeat("f", 32)), 200)
	post(manualAll, 200)
	if reads != 1 {
		t.Fatal("launched CLI without explicit current Google card")
	}
}

func TestRefreshAllOverlappingAutoBatch(t *testing.T) {
	b := googleBillingFixture(t)
	bindGemini(t, b)
	gate := make(chan struct{})
	visits, reads, googleReads := 0, 0, 0
	google := memberFixture("demo", b.now)
	b.attachReaders(QuotaReader{Source: "agy", ManualOnly: true, Read: func(context.Context) (collect.Quota, error) {
		googleReads++
		return google, nil
	}}, QuotaReader{Source: "cursor", Read: func(ctx context.Context) (collect.Quota, error) {
		select {
		case <-gate:
		case <-ctx.Done():
			return collect.Quota{}, ctx.Err()
		}
		reads++
		return grokPremiumFixture("demo", b.now), nil
	}})
	b.live.SetBrowserReader(func(ctx context.Context, site, mode string) ([]byte, error) {
		if site == "play" {
			return []byte(playBill), nil
		}
		if site != "gemini" || mode != "refresh-play" {
			t.Error("wrong site")
		}
		visits++
		return geminiBill("a"), nil
	})
	b.now = b.now.Add(time.Minute)
	if !b.live.schedule(demand{section: "both", page: "accounts"}).Running {
		t.Fatal("expected automatic batch")
	}
	// Old and current tabs can disagree. Neither click order may discard
	// the current target or initiate discovery for a stale tab.
	old := googleAll("agy-" + strings.Repeat("f", 32))
	for _, body := range []string{old, googleAll(google.ID), old, manualAll} {
		b.call("POST", "/api/check-accounts", grokTestOrigin, body, 200)
	}
	close(gate)
	b.live.Wait()
	if reads != 1 || visits != 1 || googleReads != 1 {
		t.Fatalf("merged auto/manual batches read client %d times, Google %d and wallet %d", reads, googleReads, visits)
	}
}

func TestRefreshAllAfterGoogleFailure(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "recovered", true: "still failed"}[fail], func(t *testing.T) {
			b := googleBillingFixture(t)
			bindGemini(t, b)
			q := memberFixture("demo", b.now)
			b.now = b.now.Add(time.Minute)
			if err := b.store.saveQuota(t.Context(), Poll{Source: "agy", Checked: b.now.Unix(), Failures: 1, Next: b.now.Unix() + 60}, nil); err != nil {
				t.Fatal(err)
			}
			b.now = b.now.Add(time.Minute)
			visits := 0
			b.attachReaders(QuotaReader{Source: "agy", ManualOnly: true, Read: func(context.Context) (collect.Quota, error) {
				if fail {
					return collect.Quota{}, errors.New("unavailable")
				}
				return q, nil
			}})
			b.live.SetBrowserReader(func(ctx context.Context, site, mode string) ([]byte, error) {
				if site == "play" {
					return []byte(playBill), nil
				}
				rows, err := b.store.quotasAt(ctx, b.now.Unix())
				if site != "gemini" || mode != "refresh-play" || err != nil || len(rows) != 1 || rows[0].ID != q.ID || rows[0].Failed {
					t.Error("visited wallet before verifying owner")
				}
				visits++
				return geminiBill("a"), nil
			})
			b.call("POST", "/api/check-accounts", grokTestOrigin, googleAll(q.ID), 200)
			b.live.Wait()
			if visits != map[bool]int{false: 1, true: 0}[fail] || b.status().Sources["gemini"].State != "ok" {
				t.Fatalf("unexpected wallet visit count %d or link state", visits)
			}
		})
	}
}

func TestRefreshAllUsesGoogleCallbackQueuedDuringBatch(t *testing.T) {
	b := testBridge(t)
	q := verifiedGoogle(b.now, "demo")
	saveMemberFixture(t, b.store, q)
	gate := make(chan struct{})
	b.attachReaders(QuotaReader{Source: "agy", ManualOnly: true, Read: bTestNoSession(t)}, QuotaReader{Source: "cursor", Read: func(ctx context.Context) (collect.Quota, error) {
		select {
		case <-gate:
		case <-ctx.Done():
			return collect.Quota{}, ctx.Err()
		}
		return grokPremiumFixture("demo", b.now), nil
	}})
	b.now = b.now.Add(time.Minute)
	b.live.schedule(demand{section: "both", page: "accounts"})
	b.live.ApplyAgyStatus(observedGoogle(b.now, "demo"))
	b.call("POST", "/api/check-accounts", grokTestOrigin, googleAll(q.ID), 200)
	close(gate)
	b.live.Wait()
	if v := quotaByID(t, b.store, q.ID, b.now); v.LimitsSource != "agy-passive" || v.At != b.now.Unix() {
		t.Fatal("missed callback")
	}
}

func TestPlayCheckDoesNotReplaceGoogleQuotaTime(t *testing.T) {
	b := googleBillingFixture(t)
	q := memberFixture("demo", b.now)
	b.now = b.now.Add(time.Minute)
	b.live.SetBrowserReader(func(context.Context, string, string) ([]byte, error) { return []byte(playBill), nil })
	b.call("POST", "/api/check-accounts", grokTestOrigin, manualAll, 200)
	b.live.Wait()
	var d struct{ Sync QuotaStatus }
	if err := json.Unmarshal(b.call("GET", "/api/quotas", grokTestOrigin, "", 200), &d); err != nil {
		t.Fatal(err)
	}
	if b.status().Sources["play"].At != b.now.Unix() || d.Sync.Sites["play"] != q.ID || d.Sync.Checks[q.ID] != q.At {
		t.Fatal("a renewal-only check replaced the Google quota check")
	}
}

func TestRefreshAllOverlappingGoogleCard(t *testing.T) {
	b := googleBillingFixture(t)
	bindGemini(t, b)
	q := memberFixture("demo", b.now)
	b.now = b.now.Add(time.Minute)
	if err := b.store.saveQuota(t.Context(), Poll{Source: "agy", Checked: b.now.Unix(), Failures: 1, Next: b.now.Unix() + 60}, nil); err != nil {
		t.Fatal(err)
	}
	b.now = b.now.Add(time.Minute)
	gate := make(chan struct{})
	visits, reads := 0, 0
	b.attachReaders(QuotaReader{Source: "agy", ManualOnly: true, Read: func(ctx context.Context) (collect.Quota, error) {
		select {
		case <-gate:
		case <-ctx.Done():
			return collect.Quota{}, ctx.Err()
		}
		reads++
		return q, nil
	}})
	b.live.SetBrowserReader(func(ctx context.Context, site, mode string) ([]byte, error) {
		if site == "play" {
			return []byte(playBill), nil
		}
		if site != "gemini" || mode != "refresh-play" {
			t.Error("wrong site or session")
		}
		visits++
		return geminiBill("a"), nil
	})
	b.refreshOne(q.ID, "")
	b.call("POST", "/api/check-accounts", grokTestOrigin, googleAll(q.ID), 200)
	close(gate)
	b.live.Wait()
	if reads != 1 || visits != 1 {
		t.Fatalf("overlapping card and refresh all read subscription %d, wallet %d", reads, visits)
	}
}

func TestRefreshAllGoogleRequiresEmail(t *testing.T) {
	b := testBridge(t)
	q := verifiedGoogle(b.now, "missing")
	q.Email = ""
	saveMemberFixture(t, b.store, q)
	b.attachReaders(QuotaReader{Source: "agy", ManualOnly: true, Read: bTestNoSession(t)})
	b.now = b.now.Add(time.Hour)
	b.call("POST", "/api/check-accounts", grokTestOrigin, googleAll(q.ID), 200)
	b.live.Wait()
	if b.live.Status().Sources[0].Checked != q.At {
		t.Fatal("used an unverifiable login")
	}
}
