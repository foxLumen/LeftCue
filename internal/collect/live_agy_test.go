package collect

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseAgyStatus(t *testing.T) {
	const body = `{"email":"Demo@Example.invalid","product":"antigravity","plan_tier":"Google AI Ultra",
		"quota":{"gemini-5h":{"remaining_fraction":0.875},"3p-weekly":{"remaining_fraction":0}},
		"account_id":"private-account","conversation_id":"private-conversation","transcript_path":"private-path",
		"display_name":"private-display","username":"private-handle","remaining_credits":55,
		"next_renewal_at":"2032-08-05T12:00:00Z","subscription_expires_at":"2032-08-05T12:00:00Z"}`
	now := time.Now()
	q, err := ParseAgyStatus(strings.NewReader(body), now)
	want := Quota{
		Source: "agy", Provider: "Google", Email: "Demo@Example.invalid", ID: "agy-" + Hash("email", "demo@example.invalid"),
		Tier: "ultra", At: now.Unix(), TierAt: now.Unix(), LimitsAt: now.Unix(), LimitsSource: "agy-session",
		Limits: []Limit{{Name: "Gemini · 5 小时", Left: 87.5}, {Name: "Claude / GPT · 每周"}},
	}
	if err != nil || !reflect.DeepEqual(q, want) {
		t.Fatalf("status line %+v, err %v", q, err)
	}
	if b, err := json.Marshal(q); err != nil || strings.Contains(string(b), "private") {
		t.Fatal("report leaked unrelated fields")
	}
	for _, tier := range []string{"Free", "Plus", "Pro", "Ultra"} {
		partial, err := ParseAgyStatus(strings.NewReader(`{"email":"demo@example.invalid","plan_tier":"`+tier+`","quota":null}`), now)
		if err != nil || !partial.Partial || partial.ID != q.ID || partial.Tier != strings.ToLower(tier) || partial.TierAt != q.At ||
			partial.LimitsAt != 0 || partial.LimitsSource != "" || partial.Limits != nil {
			t.Fatalf("tier-only frame %+v, error %v", partial, err)
		}
	}
	other, err := ParseAgyStatus(strings.NewReader(strings.Replace(body, "Demo@", "Other@", 1)), now)
	if err != nil || other.ID == q.ID {
		t.Fatal("collided two distinct accounts")
	}
}

func TestAgyStatusNoFreshData(t *testing.T) {
	const email = `"email":"demo@example.invalid"`
	const good = `{` + email + `,"plan_tier":"pro"}`
	for _, body := range []string{
		`{}`, `{` + email + `}`, `{` + email + `,"plan_tier":"","quota":{}}`, `{` + email + `,"quota":null}`,
		`{` + email + `,"quota":{"3p-5h":{"disabled":true,"remaining_fraction":1}}}`,
		`{` + email + `,"quota":{"3p-weekly":{"remaining_amount":0}}}`,
		`{` + email + `,"quota":{"gemini-weekly":{"remaining_fraction":null}}}`,
		`{` + email + `,"quota":{"new-pool":{"remaining_fraction":0}}}`,
		`{"plan_tier":"pro"}`, `{"email":"","plan_tier":"pro"}`, `{"email":"Name <demo@example.invalid>","plan_tier":"pro"}`,
		`{` + email + `,"product":"other","plan_tier":"pro"}`, `{` + email + `,"plan_tier":"Upgrade to Ultra"}`,
		`{` + email + `,"email":"other@example.invalid","plan_tier":"pro"}`, `{` + email + `,"plan_tier":"pro","plan_tier":"ultra"}`,
		`{` + email + `,"quota":[],"plan_tier":"pro"}`, good + "{}", good + strings.Repeat(" ", 256<<10),
	} {
		if q, err := ParseAgyStatus(strings.NewReader(body), time.Now()); err != errAgyQuota || !reflect.DeepEqual(q, Quota{}) {
			t.Fatalf("invalid status line advanced the snapshot %+v %v", q, err)
		}
	}
}

func fakeAgy(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agy")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAgyCommandFailuresArePrivate(t *testing.T) {
	for _, path := range []string{
		"agy", filepath.Join(t.TempDir(), "private-file"),
		fakeAgy(t, "echo private-output; echo private-diagnostic >&2; exit 1"),
		fakeAgy(t, "echo private-incomplete-help"),
		fakeAgy(t, "cat <<'END'\n--no-server --settings"+strings.Repeat(" ", 256<<10)+"\nEND"),
	} {
		if _, err := AntigravityQuota(context.Background(), path); err != errAgyQuota {
			t.Fatal("expected a fixed, redacted error")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, err := AntigravityQuota(ctx, fakeAgy(t, "exec sleep 10")); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline, got %v", err)
	}
}

func TestAgyReadOnlyStatus(t *testing.T) {
	const help = "--status     Check current authentication status and exit (0 if signed in, 1 otherwise)"
	const before = "Signed in as demo@example.invalid (Google OAuth)."
	t.Setenv("LEFTCUE_TEST_PRIVATE", "never-forward")
	for _, tc := range []struct {
		name, loginHelp, before, expected string
	}{
		{"signed-out", help, "Not signed in.", ""},
		{"no-status-flag", "Login to your account", before, ""},
		{"unsupported-message", help, "Visit demo@example.invalid", ""},
		{"wrong auth mode", help, "Signed in as demo@example.invalid (API key).", ""},
		{"missing email", help, "Signed in as  (Google OAuth).", ""},
		{"different login", help, before, "other@example.invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := fakeAgy(t, `
[ -z "$LEFTCUE_TEST_PRIVATE" ] || exit 7
echo "$1" >> "$0.checks"
case "$*" in
  "--help") echo '--no-server --settings' >&2 ;;
  "help login") echo '`+tc.loginHelp+`' >&2 ;;
  "login --status") echo '`+tc.before+`' ;;
  *) exit 8 ;;
esac
`)
			q, err := AntigravityQuotaFor(context.Background(), path, tc.expected)
			checks, _ := os.ReadFile(path + ".checks")
			want := "--help\nhelp\n"
			if tc.loginHelp == help {
				want += "login\n"
			}
			if string(checks) != want || err == nil || !reflect.DeepEqual(q, Quota{}) {
				t.Fatalf("unsafe invocation or identity: %q %+v %v", checks, q, err)
			}
		})
	}
}
