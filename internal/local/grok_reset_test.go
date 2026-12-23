package local

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"leftcue/internal/collect"
)

// March 1 locally is still February 29 on the UTC reset calendar.
func preciseGrokFixture(t *testing.T) (*bridgeFixture, collect.Quota) {
	t.Helper()
	b := testBridge(t)
	b.now = time.Date(2032, 3, 1, 1, 30, 0, 0, time.FixedZone("E", 8*3600))
	q := grokPremiumFixture("demo", b.now)
	saveMemberFixture(t, b.store, q)
	return b, q
}

const grokObservation = `{"source":"grok","tier":"premium","email":"demo@example.invalid",`
const grokDayObservation = grokObservation + `"used":12.5,"resetDayUTC":"2032-02-29"}`

func resetForm(q collect.Quota, clock string) string {
	return `{"id":"` + q.ID + `","email":"` + q.Email + `","resetDayUTC":"2032-02-29","clock":"` + clock + `"}`
}

func TestGrokBrowserClockAndDateOnlyCarry(t *testing.T) {
	b, q := preciseGrokFixture(t)
	read := func() collect.Quota { return quotaByID(t, b.store, q.ID, b.now) }
	const date = `"date":"2032-03-01","renewal":"auto"`
	reset := b.now.Add(2*time.Hour + 17*time.Second).Unix()
	precise := grokObservation + date + `,"clock":"17:23:04","used":20,"resetAt":` + strconv.FormatInt(reset, 10) + `}`
	b.submit(precise, "ok")
	check := func(left float64) {
		t.Helper()
		got := read()
		if got.Subscription == nil || !got.Subscription.ClockVerified || got.Subscription.Clock != "17:23:04" ||
			!reflect.DeepEqual(got.Limits, []collect.Limit{{Name: "每周共享", Left: left, Reset: reset}}) {
			t.Fatal("verified clock or reset precision lost")
		}
	}
	check(80)
	b.now = b.now.Add(time.Minute)
	b.submit(grokObservation+date+`,"used":30,"resetDayUTC":"2032-02-29"}`, "ok")
	check(70)
	b.submit(grokDayObservation, "ok")
	check(87.5)
	b.call("POST", "/api/grok-reset", grokTestOrigin, resetForm(q, "21:50:59"), 409)
	b.call("POST", "/api/grok-reset", grokTestOrigin, resetForm(q, ""), 409)
	// Pasting the same plan summary again is not a new clock observation.
	b.call("POST", "/api/import/subscription", grokTestOrigin, grokObservation+date+`,"workspaceConfirmed":true,"id":"`+q.ID+`"}`, 200)
	check(87.5)
	b.submit(grokObservation+`"date":"2032-04-01","renewal":"auto","used":4,"resetDayUTC":"2032-03-07"}`, "ok")
	next := read()
	if next.Subscription.Clock != "" || next.Subscription.ClockVerified || next.Limits[0].Reset != 0 || next.Limits[0].ResetManual || next.Limits[0].ResetDayUTC != "2032-03-07" {
		t.Fatal("clock transferred into another subscription or reset cycle")
	}
	b.call("POST", "/api/grok-reset", grokTestOrigin, resetForm(q, "21:30:00"), 409)
}

func TestGrokManualResetRoundTripAndReplacement(t *testing.T) {
	b, q := preciseGrokFixture(t)
	b.submit(grokDayObservation, "ok")
	read := func() collect.Quota { return quotaByID(t, b.store, q.ID, b.now) }
	save := func(clock string) {
		t.Helper()
		body := b.call("POST", "/api/grok-reset", grokTestOrigin, resetForm(q, clock), 200)
		var response struct{ OK bool }
		if json.Unmarshal(body, &response) != nil || !response.OK {
			t.Fatal("missing save confirmation")
		}
	}
	original := read()
	b.now = b.now.Add(time.Minute)
	save("18:15:03")
	want := original
	want.Limits = []collect.Limit{original.Limits[0]}
	want.Limits[0].ResetManual = true
	want.Limits[0].Reset = time.Date(2032, 2, 29, 18, 15, 3, 0, time.UTC).Unix()
	if !reflect.DeepEqual(read(), want) {
		t.Fatal("manual reset changed usage, timestamp or subscription")
	}
	b.restart()
	if !reflect.DeepEqual(read(), want) {
		t.Fatal("local reset lost on restart")
	}
	save("")
	if !reflect.DeepEqual(read(), original) {
		t.Fatal("clear did not restore original date-only snapshot")
	}
	save("18:15:03")
	b.submit(grokDayObservation, "ok")
	want.LimitsAt = b.now.Unix()
	if !reflect.DeepEqual(read(), want) {
		t.Fatal("date-only update erased the supplemental time or changed its source")
	}
	// No local-only field may be lost when a regular client profile replaces its snapshot.
	fresh := q
	fresh.BillingBrand, fresh.Subscription, fresh.At = "", nil, b.now.Unix()
	saveMemberFixture(t, b.store, fresh)
	want.At = fresh.At
	if !reflect.DeepEqual(read(), want) {
		t.Fatal("profile refresh discarded the manual reset")
	}
	official := b.now.Add(90 * time.Minute).Unix()
	b.submit(grokObservation+`"used":10,"resetAt":`+strconv.FormatInt(official, 10)+`}`, "ok")
	if got := read().Limits[0]; got.Reset != official || got.ResetManual || got.ResetDayUTC != "" {
		t.Fatal("official reset did not replace manual supplement")
	}
	b.call("POST", "/api/grok-reset", grokTestOrigin, resetForm(q, ""), 409)
}

func TestGrokExpiredResetCannotReviveBeforeTheDayChanges(t *testing.T) {
	for _, manual := range []bool{false, true} {
		b, q := preciseGrokFixture(t)
		if manual {
			b.submit(grokDayObservation, "ok")
			b.call("POST", "/api/grok-reset", grokTestOrigin, resetForm(q, "17:30:10"), 200)
		} else {
			b.submit(grokObservation+`"used":20,"resetAt":`+strconv.FormatInt(b.now.Unix()+10, 10)+`}`, "ok")
		}
		b.now = b.now.Add(10 * time.Second)
		fresh := q
		fresh.At, fresh.BillingBrand, fresh.Subscription = b.now.Unix(), "", nil
		saveMemberFixture(t, b.store, fresh)
		prior := quotaByID(t, b.store, q.ID, b.now)
		if len(prior.Limits) != 1 || prior.Limits[0].Reset != b.now.Unix() || prior.Limits[0].ResetManual != manual {
			t.Fatal("expired exact time missing while still on reset day")
		}
		b.call("POST", "/api/grok-reset", grokTestOrigin, resetForm(q, ""), 409)
		b.call("POST", "/api/grok-reset", grokTestOrigin, resetForm(q, "21:00:00"), 409)
		b.submit(grokDayObservation, "skipped")
		b.submit(grokObservation+`"used":0}`, "skipped")
		if !reflect.DeepEqual(prior, quotaByID(t, b.store, q.ID, b.now)) {
			t.Fatal("expired reset revived by less precise data")
		}
		b.now = b.now.Add(7 * time.Hour)
		fresh.At = b.now.Unix()
		saveMemberFixture(t, b.store, fresh)
		if next := quotaByID(t, b.store, q.ID, b.now); len(next.Limits) != 0 || next.LimitsAt != 0 {
			t.Fatal("old UTC reset retained into tomorrow")
		}
	}
}

func TestGrokExactSubscriptionEndAndClockProvenance(t *testing.T) {
	b, q := preciseGrokFixture(t)
	const event = grokObservation + `"date":"2032-03-01","renewal":"end"`
	manual := event + `,"manual":true,"clock":"22:16:47","id":"` + q.ID + `"}`
	b.call("POST", "/api/import/subscription", grokTestOrigin, manual, 200)
	b.submit(event+`}`, "ok")
	if sub := quotaByID(t, b.store, q.ID, b.now).Subscription; sub.Clock != "22:16:47" || sub.ClockVerified || !sub.Synced {
		t.Fatal("date sync incorrectly verified a manual clock")
	}
	b.submit(event+`,"clock":"01:30:03"}`, "ok")
	b.submit(grokDayObservation, "ok")
	got := quotaByID(t, b.store, q.ID, b.now)
	if got.Subscription.Clock != "01:30:03" || !got.Subscription.ClockVerified {
		t.Fatal("browser clock did not override old manual clock")
	}
	b.now = b.now.Add(3 * time.Second)
	b.submit(grokDayObservation, "skipped")
	b.call("POST", "/api/grok-reset", grokTestOrigin, resetForm(q, "19:30:00"), 409)
	if grokPremium(got, b.now) {
		t.Fatal("membership active past precise local expiry")
	}
	got.Subscription.Clock = ""
	if !grokPremium(got, b.now) {
		t.Fatal("a date alone should not expire before the end of its day")
	}
}

func TestGrokManualResetStrictJSONAndIdentity(t *testing.T) {
	b, q := preciseGrokFixture(t)
	const path = "/api/grok-reset"
	body := resetForm(q, "18:30:01")
	b.call("POST", path, grokTestOrigin, body, 409)
	b.submit(grokDayObservation, "ok")
	before := quotaByID(t, b.store, q.ID, b.now)
	for _, invalid := range []string{
		body + `{}`, body + strings.Repeat(" ", 2048),
		strings.Replace(body, `"clock":`, `"clock":"","clock":`, 1),
		strings.Replace(body, `"clock":"18:30:01"`, `"clock":null`, 1),
		strings.Replace(body, `,"clock":"18:30:01"`, "", 1),
		strings.Replace(body, `"clock"`, `"Clock"`, 1),
		strings.Replace(body, `"clock":`, `"resetAt":0,"clock":`, 1),
		strings.Replace(body, "2032-02-29", "2032-02-30", 1),
		strings.Replace(body, q.ID, "cursor-current", 1),
		resetForm(q, "1:50:56"), resetForm(q, "24:00:00"), resetForm(q, "20:59:59.0000"), resetForm(q, "20:30:00Z"),
	} {
		b.call("POST", path, grokTestOrigin, invalid, 400)
	}
	b.call("POST", path, grokTestOrigin, body, 415, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") })
	b.call("POST", path, testChromeOrigin, body, 403)
	for _, conflict := range []string{
		resetForm(q, "17:30:00"), resetForm(q, "00:00:00"),
		strings.Replace(body, "2032-02-29", "2032-03-01", 1),
		strings.Replace(body, q.Email, "other@example.invalid", 1),
		strings.Replace(body, q.ID, "cursor-"+collect.Hash("other"), 1),
	} {
		b.call("POST", path, grokTestOrigin, conflict, 409)
	}
	if !reflect.DeepEqual(before, quotaByID(t, b.store, q.ID, b.now)) {
		t.Fatal("failed changes modified quota")
	}
	other := grokPremiumFixture("other", b.now)
	other.Email = strings.ToUpper(q.Email)
	saveMemberFixture(t, b.store, other)
	saveMemberFixture(t, b.store, q)
	b.call("POST", path, grokTestOrigin, body, 409)
	b.store.UseCacheOnly()
	b.call("POST", path, grokTestOrigin, body, 409)
}

func TestGrokPrecisionCannotBeSpoofed(t *testing.T) {
	b, q := preciseGrokFixture(t)
	b.submit(grokDayObservation, "ok")
	prior := quotaByID(t, b.store, q.ID, b.now)
	const date = `"date":"2032-03-01","renewal":"end"`
	at := strconv.FormatInt(b.now.Add(time.Hour).Unix(), 10)
	b.call("POST", "/api/browser-sync", grokTestOrigin, grokObservation+date+`,"clock":"12:45:39"}`, 405)
	b.call("POST", "/api/browser-sync", grokTestOrigin, grokObservation+`"used":0,"resetAt":`+at+`}`, 405)
	for _, src := range []string{"gemini", "bigmodel", "deepseek", "check"} {
		b.submit(`{"source":"`+src+`","clock":"12:34:56"}`, "skipped")
		b.submit(`{"source":"`+src+`","resetAt":`+at+`}`, "skipped")
	}
	for _, invalid := range []string{
		date + `,"clock":"12:30:11.123"`, date + `,"clock":"1:45:00"`, date + `,"clock":"00:00:00"`,
		date + `,"resetAt":` + at, `"used":11,"clock":"15:00:00"`, `"used":50,"resetAt":0`,
		`"used":50,"resetAt":` + at + `,"resetDayUTC":"2032-02-29"`,
	} {
		b.submit(grokObservation+invalid+`}`, "skipped")
	}
	if !reflect.DeepEqual(prior, quotaByID(t, b.store, q.ID, b.now)) {
		t.Fatal("failed precision checks changed the snapshot")
	}
	a := Account{ID: "manual", Type: "subscription", Provider: "Cursor", Alias: "demo", Limits: []collect.Limit{{Name: "test", Left: 50, ResetManual: true}}}
	if (Preferences{Accounts: []Account{a}}).valid() {
		t.Fatal("manual preference can forge web reset metadata")
	}
}

func TestBrowserPreciseSubscriptionSources(t *testing.T) {
	b := testBridge(t)
	for _, source := range []string{"play", "chatgpt"} {
		q := memberFixture("demo", b.now)
		q.Tier, q.TierAt = "ultra", b.now.Unix()
		if source == "chatgpt" {
			q.ID, q.Provider, q.Source, q.Tier = "codex-"+collect.Hash("demo"), "ChatGPT", "codex", "proLite"
		}
		saveMemberFixture(t, b.store, q)
		base := `{"source":"` + source + `","email":"` + q.Email + `","tier":"` + q.Tier + `",`
		date := base + `"date":"2027-02-02","renewal":"auto"`
		b.submit(date+`,"clock":"13:14:15"}`, "ok")
		b.submit(date+`}`, "ok")
		b.submit(base+`"clock":"12:30:00"}`, "skipped")
		b.submit(base+`"date":"2027-02-02","clock":"12:30:00"}`, "skipped")
		b.submit(date+`,"resetAt":`+strconv.FormatInt(b.now.Add(time.Hour).Unix(), 10)+`}`, "skipped")
		sub := quotaByID(t, b.store, q.ID, b.now).Subscription
		if sub == nil || !sub.ClockVerified || sub.Clock != "13:14:15" || sub.Source != source {
			t.Fatal("precise browser subscription time lost")
		}
	}
}
