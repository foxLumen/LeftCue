package collect

import (
	"testing"
	"time"
)

func TestProviderIDsMatchOnlyVerifiedProfiles(t *testing.T) {
	account := []byte(`{"user_id":"user1","account_id":"org1","plan_type":"plus"}`)
	if q, err := parseCodexHTTP(account, nil, "org1", "other", time.Now()); err == nil || q.ProviderAccountID != "" {
		t.Fatal("unverified account exposed")
	}
	if q, err := parseCodexHTTP(account, nil, "org1", "user1", time.Now()); err != nil || q.ProviderAccountID != "org1" {
		t.Fatal("verified ChatGPT account ID missing")
	}
	c, ok := (cursorProfile{id: "auth0|abc", tier: "premium"}).quota("desktop", 123)
	if !ok || c.ProviderAccountID != "auth0|abc" {
		t.Fatal("Cursor account ID missing")
	}
	for _, bad := range []string{"x@example.invalid", "xxx\n", "sk-secret", "AIzaExample", "sk_test", "https://example.invalid"} {
		if ValidProviderAccountID(bad) {
			t.Fatal("accepted an untrusted ID")
		}
	}
}
