package collect

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

var errAgyQuota = errors.New("未能读取 Antigravity 额度")

// Do not forward the command's diagnostic text, account details or output
// through errors. Bound the output of help and login status commands.
type agyOutput []byte

func (out *agyOutput) Write(data []byte) (int, error) {
	if len(*out)+len(data) > 256<<10 {
		return 0, errAgyQuota
	}
	*out = append(*out, data...)
	return len(data), nil
}

// AntigravityQuota discovers the current login only on an explicit request.
func AntigravityQuota(ctx context.Context, command string) (Quota, error) {
	return AntigravityQuotaFor(ctx, command, "")
}

// AntigravityQuotaFor also checks an existing card before opening a private
// interactive session. Both the tier and the limits come from statusLine.
func AntigravityQuotaFor(ctx context.Context, command, expectedEmail string) (Quota, error) {
	if !filepath.IsAbs(command) || !ValidEmail(expectedEmail) {
		return Quota{}, errAgyQuota
	}
	ctx, cancel := context.WithTimeout(ctx, 34*time.Second)
	defer cancel()
	help, err := agyQuery(ctx, command, "--help")
	if err != nil {
		return Quota{}, err
	}
	if !strings.Contains(string(help), "--no-server") || !strings.Contains(string(help), "--settings") {
		return Quota{}, errAgyQuota
	}
	// Older versions must never be asked to log in. Only use the exact
	// read-only status flag advertised by the installed CLI's own help.
	status, err := agyQuery(ctx, command, "help", "login")
	if err != nil {
		return Quota{}, err
	}
	if !strings.Contains(strings.Join(strings.Fields(string(status)), " "),
		"--status Check current authentication status and exit (0 if signed in, 1 otherwise)") {
		return Quota{}, errAgyQuota
	}
	before := agyStatusEmail(ctx, command)
	if ctx.Err() != nil {
		return Quota{}, ctx.Err()
	}
	if before == "" || expectedEmail != "" && !strings.EqualFold(before, expectedEmail) {
		return Quota{}, errAgyLogin
	}
	helper, err := os.Executable()
	if err != nil || !filepath.IsAbs(helper) {
		return Quota{}, errAgyQuota
	}
	statusLine, err := isolatedAgyStatus(ctx, command, helper, before)
	if err != nil {
		return Quota{}, err
	}
	after := agyStatusEmail(ctx, command)
	if ctx.Err() != nil {
		return Quota{}, ctx.Err()
	}
	if !strings.EqualFold(before, after) {
		return Quota{}, errAgyLogin
	}
	return statusLine.quota(after, time.Now())
}

func agyStatusEmail(ctx context.Context, command string) string {
	output, err := agyQuery(ctx, command, "login", "--status")
	if err != nil {
		return ""
	}
	email, signedIn := strings.CutPrefix(strings.TrimSpace(string(output)), "Signed in as ")
	email, oauth := strings.CutSuffix(email, " (Google OAuth).")
	if !signedIn || !oauth || !ValidEmail(email) {
		return ""
	}
	return email
}

func agyQuery(ctx context.Context, command string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, command, args...)
	// Run in subscription mode. Never inherit parent API keys or a
	// project-specific command search path from an agent shell.
	cmd.Env = agyEnv()
	cmd.Dir = "/"
	cmd.WaitDelay = time.Second
	var output agyOutput
	cmd.Stdout = &output
	if args[0] == "help" || args[0] == "--help" {
		// v1.6.1 prints its usage text to stderr.
		cmd.Stderr = &output
	}
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errAgyQuota
	}
	return output, nil
}

func agyEnv() []string {
	return []string{"HOME=" + os.Getenv("HOME"), "LANG=en_US.UTF-8",
		"PATH=/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"}
}

func agyTier(s string) string {
	tier := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(s)), "google ai ")
	switch tier {
	case "free", "plus", "pro", "ultra":
		return tier
	}
	return ""
}

// Stable pool IDs, in presentation order. Unknown buckets or absolute counts
// without denominators cannot be represented as a remaining percentage.
var agyPools = [...]struct{ id, name string }{
	{"gemini-5h", "Gemini · 5 小时"},
	{"gemini-weekly", "Gemini · 每周"},
	{"gemini-argon-wtu-weekly", "Gemini Argon · 每周"},
	{"3p-5h", "Claude / GPT · 5 小时"},
	{"3p-weekly", "Claude / GPT · 每周"},
}

// ParseAgyStatus projects the documented stdin fields of an interactive CLI.
// https://antigravity.google/docs/cli/statusline/
func ParseAgyStatus(input io.Reader, now time.Time) (Quota, error) {
	email, observation, err := readAgyStatus(input, now)
	if err != nil {
		return Quota{}, err
	}
	return observation.quota(email, now)
}

// Retain the identity of an initializing callback only for checking the
// isolated session. An empty frame cannot become a successful observation.
func readAgyStatus(input io.Reader, now time.Time) (string, agyObservation, error) {
	const limit = 256 << 10
	raw, err := io.ReadAll(io.LimitReader(input, limit+1))
	defer clear(raw)
	var email, product, tier string
	var pools *json.RawMessage
	if err != nil || len(raw) > limit || !quotaFields(raw, map[string]any{
		"email": &email, "product": &product, "plan_tier": &tier, "quota": &pools,
	}) || product != "" && product != "antigravity" || email == "" || !ValidEmail(email) {
		return "", agyObservation{}, errAgyQuota
	}
	reading := agyObservation{Tier: agyTier(tier)}
	if reading.Tier == "" && strings.TrimSpace(tier) != "" {
		return "", agyObservation{}, errAgyQuota
	}
	if pools == nil {
		return email, reading, nil
	}
	var buckets [len(agyPools)]json.RawMessage
	fields := make(map[string]any, len(buckets))
	for i, pool := range agyPools {
		fields[pool.id] = &buckets[i]
	}
	if !quotaFields(*pools, fields) {
		return "", agyObservation{}, errAgyQuota
	}
	for i, bucket := range buckets {
		if bucket == nil {
			continue
		}
		if reading.Limits == nil {
			// Distinguish a report disabling every known pool (empty)
			// from an initializing callback with no pool data yet (nil).
			reading.Limits = make([]Limit, 0, len(buckets))
		}
		item, err := agyBucket(bucket, agyPools[i].name, now)
		if err != nil {
			return "", agyObservation{}, err
		}
		if item.Name != "" {
			reading.Limits = append(reading.Limits, item)
		}
	}
	return email, reading, nil
}

func agyBucket(raw json.RawMessage, name string, now time.Time) (Limit, error) {
	var disabled bool
	if !quotaFields(raw, map[string]any{"disabled": &disabled}) {
		return Limit{}, errAgyQuota
	}
	// Disabled pools may contain placeholders of any type.
	if disabled {
		return Limit{}, nil
	}
	var fraction *float64
	var absolute string
	var relative json.RawMessage
	if !quotaFields(raw, map[string]any{
		"remaining_fraction": &fraction, "reset_time": &absolute, "reset_in_seconds": &relative,
	}) {
		return Limit{}, errAgyQuota
	}
	if fraction == nil {
		return Limit{}, nil
	}
	if *fraction < 0 || *fraction > 1 {
		return Limit{}, errAgyQuota
	}
	window := Limit{Name: name, Left: *fraction * 100}
	if absolute != "" {
		reset, err := time.Parse(time.RFC3339, absolute)
		if err != nil {
			return Limit{}, errAgyQuota
		}
		// The epoch is the CLI's placeholder for an unused window.
		window.Reset = reset.Unix()
	} else if relative != nil {
		var seconds int64
		if json.Unmarshal(relative, &seconds) != nil || seconds < 0 || seconds > agyResetHorizon {
			return Limit{}, errAgyQuota
		}
		if seconds > 0 {
			window.Reset = now.Unix() + seconds
		}
	}
	if !validAgyReset(window.Reset, now.Unix()) {
		return Limit{}, errAgyQuota
	}
	return window, nil
}

// The longest supported window is weekly, with a day of clock tolerance.
const agyResetHorizon = 8 * 86400

func validAgyReset(reset, at int64) bool {
	return reset == 0 || reset > at && reset <= at+agyResetHorizon
}

type agyObservation struct {
	Digest string  `json:"digest,omitempty"`
	Tier   string  `json:"tier,omitempty"`
	Limits []Limit `json:"limits"`
}

func (o agyObservation) quota(email string, now time.Time) (Quota, error) {
	if now.Unix() <= 0 || o.Tier == "" && len(o.Limits) == 0 {
		return Quota{}, errAgyQuota
	}
	q := Quota{
		Source: "agy", Provider: "Google", At: now.Unix(), Email: email,
		ID:   "agy-" + Hash("email", strings.ToLower(email)),
		Tier: o.Tier, Limits: o.Limits, Partial: o.Tier == "" || len(o.Limits) == 0,
	}
	if q.Tier != "" {
		q.TierAt = q.At
	}
	if len(q.Limits) > 0 {
		for _, l := range q.Limits {
			if !validAgyReset(l.Reset, q.At) {
				return Quota{}, errAgyQuota
			}
		}
		q.LimitsAt, q.LimitsSource = q.At, "agy-session"
	}
	return q, nil
}
