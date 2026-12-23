package local

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"leftcue/internal/collect"
)

func minuteObservation(at int64) string {
	return grokObservation + `"used":14,"resetAt":` + strconv.FormatInt(at, 10) + `,"resetPrecision":"minute"}`
}

// Exercise the same projection the countdown receives, including the
// distinction between a whole-minute official second and a minute estimate.
func checkResetWire(t *testing.T, b *bridgeFixture, reset int64, precision, day string, left float64) {
	t.Helper()
	var v struct {
		Quotas []struct {
			Limits []struct {
				Reset                       int64
				ResetPrecision, ResetDayUTC string
				ResetManual                 bool
				Left                        float64
			}
		}
	}
	if json.Unmarshal(b.call("GET", "/api/quotas", grokTestOrigin, "", 200), &v) != nil ||
		len(v.Quotas) != 1 || len(v.Quotas[0].Limits) != 1 {
		t.Fatal("missing weekly limit")
	}
	l := v.Quotas[0].Limits[0]
	if l.Reset != reset || l.ResetPrecision != precision || l.ResetDayUTC != day || l.ResetManual || l.Left != left {
		t.Fatal("wrong reset instant, precision, provenance or remainder")
	}
}

func TestGrokMinuteObservationRoundTrip(t *testing.T) {
	b, q := preciseGrokFixture(t)
	// The settings page uses local March 1, the dashboard still uses UTC February 29.
	reset := b.now.Add(15 * time.Minute).Unix()
	b.submit(grokDayObservation, "ok")
	b.call("POST", "/api/grok-reset", grokTestOrigin, resetForm(q, "17:45:37"), 200)
	// An official minute supersedes a manual time even if it supplied seconds.
	message := strings.Replace(minuteObservation(reset), `"used"`, `"date":"2032-03-11","renewal":"auto","clock":"11:23:43","used"`, 1)
	b.submit(message, "ok")
	checkResetWire(t, b, reset, "minute", "", 86)
	b.restart()
	checkResetWire(t, b, reset, "minute", "", 86)
	got := quotaByID(t, b.store, q.ID, b.now)
	if got.Subscription == nil || got.Subscription.Clock != "11:23:43" || got.Subscription.Date != "2032-03-11" {
		t.Fatal("renewal and quota clock were conflated")
	}
	b.call("POST", "/api/grok-reset", grokTestOrigin, resetForm(q, "17:45:42"), 409)
	b.submit(grokDayObservation, "ok")
	checkResetWire(t, b, reset, "minute", "", 87.5)
	b.now = b.now.Add(15 * time.Minute)
	q.At, q.BillingBrand, q.Subscription = b.now.Unix(), "", nil
	saveMemberFixture(t, b.store, q)
	checkResetWire(t, b, reset, "minute", "", 87.5)
	b.submit(grokObservation+`"used":0}`, "skipped")
	b.submit(grokDayObservation, "skipped")
	b.submit(minuteObservation(reset), "skipped")
	checkResetWire(t, b, reset, "minute", "", 87.5)
	b.submit(grokObservation+`"used":2,"resetDayUTC":"2032-03-07"}`, "ok")
	checkResetWire(t, b, 0, "", "2032-03-07", 98)
}

func TestGrokMinutePrecisionUpgrade(t *testing.T) {
	b, _ := preciseGrokFixture(t)
	at := b.now.Add(20 * time.Minute).Unix()
	b.submit(minuteObservation(at), "ok")
	for _, seconds := range []int64{at + 13, at} {
		b.submit(grokObservation+`"used":17,"resetAt":`+strconv.FormatInt(seconds, 10)+`}`, "ok")
		checkResetWire(t, b, seconds, "", "", 83)
		b.submit(minuteObservation(at), "ok")
		checkResetWire(t, b, seconds, "", "", 86)
	}
	// A distinct verified window cannot borrow the old second.
	next := at + 7*86400
	b.submit(minuteObservation(next), "ok")
	checkResetWire(t, b, next, "minute", "", 86)
}

func TestGrokMinutePrecisionValidation(t *testing.T) {
	b, q := preciseGrokFixture(t)
	original := quotaByID(t, b.store, q.ID, b.now)
	at := b.now.Add(10 * time.Minute).Unix()
	obs := minuteObservation(at)
	for _, invalid := range []string{
		minuteObservation(at + 1), minuteObservation(0), minuteObservation(at + 8*86400),
		grokObservation + `"used":14,"resetPrecision":"minute"}`,
		grokObservation + `"used":14,"resetDayUTC":"2032-02-29","resetPrecision":"minute"}`,
		strings.Replace(obs, `"used":14,`, "", 1),
		strings.Replace(obs, `"used"`, `"resetDayUTC":"2032-02-29","used"`, 1),
		strings.Replace(obs, `"minute"`, `"seconds"`, 1),
		strings.Replace(obs, `"minute"`, `""`, 1),
		strings.Replace(obs, `"minute"`, `null`, 1),
		strings.Replace(obs, `demo@`, `another@`, 1),
	} {
		b.submit(invalid, "skipped")
	}
	if !reflect.DeepEqual(original, quotaByID(t, b.store, q.ID, b.now)) {
		t.Fatal("invalid precision updated snapshot")
	}
	form := strings.Replace(resetForm(q, "17:45:55"), `"clock"`, `"resetPrecision":"minute","clock"`, 1)
	b.call("POST", "/api/grok-reset", grokTestOrigin, form, 400)
	body := `{"accounts":[{"id":"a","alias":"test","provider":"Cursor","type":"subscription","limits":[{"name":"每周共享","left":55,"reset":` + strconv.FormatInt(at, 10) + `,"resetPrecision":"minute"}]}]}`
	b.call("PUT", "/api/accounts", grokTestOrigin, body, 400)
	var p Preferences
	if json.Unmarshal([]byte(body), &p) != nil {
		t.Fatal("broken fixture")
	}
	for _, source := range []string{"codex", "agy", "cursor"} {
		v := collect.Quota{Source: source, ID: source + "-" + collect.Hash(source), Tier: "premium", Provider: map[string]string{"codex": "ChatGPT", "agy": "Google", "cursor": "Cursor"}[source], Limits: p.Accounts[0].Limits}
		if validQuota(source, v) {
			t.Fatal("client profile accepted a browser-only precision marker")
		}
	}
}

func TestGrokManualMinuteRoundTrip(t *testing.T) {
	b, q := preciseGrokFixture(t)
	b.submit(grokDayObservation, "ok")
	read := func() collect.Quota { return quotaByID(t, b.store, q.ID, b.now) }
	save := func(clock string) {
		t.Helper()
		b.call("POST", "/api/grok-reset", grokTestOrigin, resetForm(q, clock), 200)
	}
	initial := read()
	at := b.now.Add(15 * time.Minute).Unix()
	checkManual := func(reset int64, precision string) {
		t.Helper()
		want := initial
		want.Limits = []collect.Limit{{Name: "每周共享", Left: 87.5, ResetDayUTC: "2032-02-29", Reset: reset, ResetPrecision: precision, ResetManual: true}}
		if !reflect.DeepEqual(read(), want) {
			t.Fatal("wrong manual time, precision, source or observation")
		}
	}
	save("17:45:16")
	checkManual(at+16, "")
	save("17:45")
	checkManual(at, "minute")
	b.restart()
	checkManual(at, "minute")
	save("17:45:00")
	checkManual(at, "")
	save("17:45")
	save("")
	if !reflect.DeepEqual(read(), initial) {
		t.Fatal("clear retained precision or changed original observation")
	}

	save("17:45")
	b.now = b.now.Add(time.Minute)
	b.submit(grokDayObservation, "ok")
	initial.LimitsAt = b.now.Unix()
	checkManual(at, "minute")
	b.submit(minuteObservation(at), "ok")
	checkResetWire(t, b, at, "minute", "", 86)
	b.call("POST", "/api/grok-reset", grokTestOrigin, resetForm(q, "18:15"), 409)
}

func TestGrokManualMinuteValidation(t *testing.T) {
	b, q := preciseGrokFixture(t)
	const path = "/api/grok-reset"
	form := resetForm(q, "17:31")
	b.call("POST", path, grokTestOrigin, form, 409)
	b.submit(grokDayObservation, "ok")
	for _, clock := range []string{"17:3", "7:31", " 17:31", "17:31Z", "17:31 ", "24:00", "17:60", "17:31.0"} {
		b.call("POST", path, grokTestOrigin, resetForm(q, clock), 400)
	}
	for _, body := range []string{
		resetForm(q, "17:30"), resetForm(q, "17:29"),
		strings.Replace(form, q.Email, "other@example.invalid", 1),
		strings.Replace(form, "2032-02-29", "2032-03-01", 1),
	} {
		b.call("POST", path, grokTestOrigin, body, 409)
	}
	b.call("POST", path, grokTestOrigin, form, 200)
	prior := quotaByID(t, b.store, q.ID, b.now)
	if _, ok := storedGrokWindow(prior); !ok {
		t.Fatal("manual minute rejected by storage")
	}
	b.now = b.now.Add(time.Minute)
	b.call("POST", path, grokTestOrigin, resetForm(q, ""), 409)
	b.submit(grokDayObservation, "skipped")
	if !reflect.DeepEqual(prior, quotaByID(t, b.store, q.ID, b.now)) {
		t.Fatal("less precise reading revived a past manual reset")
	}
	prior.Limits[0].ResetPrecision = "other"
	if _, ok := storedGrokWindow(prior); ok {
		t.Fatal("invalid manual precision")
	}
	prior.Limits[0].ResetPrecision = "minute"
	prior.Limits[0].Reset++
	if _, ok := storedGrokWindow(prior); ok {
		t.Fatal("non-aligned manual minute")
	}
}

func TestGrokUsedOnlyKeepsKnownWindow(t *testing.T) {
	const future = "2032-03-03"
	at := time.Date(2032, 3, 3, 18, 15, 0, 0, time.UTC).Unix()
	day := strings.Replace(grokDayObservation, "2032-02-29", future, 1)
	for _, tc := range []struct{ name, observation, clock string }{
		{"utc-today", grokDayObservation, ""},
		{"future-date", day, ""},
		{"future-minute", minuteObservation(at), ""},
		{"future-second", grokObservation + `"used":14,"resetAt":` + strconv.FormatInt(at+31, 10) + "}", ""},
		{"manual-minute", day, "18:15"},
		{"manual-second", day, "18:15:31"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, q := preciseGrokFixture(t)
			b.submit(tc.observation, "ok")
			if tc.clock != "" {
				form := strings.Replace(resetForm(q, tc.clock), "2032-02-29", future, 1)
				b.call("POST", "/api/grok-reset", grokTestOrigin, form, 200)
			}
			read := func() collect.Quota { return quotaByID(t, b.store, q.ID, b.now) }
			want := read()
			b.now = b.now.Add(time.Minute)
			b.submit(grokObservation+`"used":23}`, "ok")
			want.LimitsAt, want.Limits[0].Left = b.now.Unix(), 77
			if !reflect.DeepEqual(read(), want) {
				t.Fatal("percentage-only reading changed reset date, time, precision or source")
			}
			b.submit(grokObservation+`"used":2,"resetDayUTC":"2032-03-07"}`, "ok")
			checkResetWire(t, b, 0, "", "2032-03-07", 98)
		})
	}
}

func TestGrokUsedOnlyAfterReset(t *testing.T) {
	b, q := preciseGrokFixture(t)
	b.submit(grokDayObservation, "ok")
	b.call("POST", "/api/grok-reset", grokTestOrigin, resetForm(q, "17:31"), 200)
	prior := quotaByID(t, b.store, q.ID, b.now)
	b.now = b.now.Add(2 * time.Minute)
	b.submit(grokObservation+`"used":0}`, "skipped")
	if !reflect.DeepEqual(prior, quotaByID(t, b.store, q.ID, b.now)) {
		t.Fatal("expired manual window revived on reset day")
	}
	// Once its UTC day has passed, a fresh percentage must not pick up the old reset.
	err := updateGrokLimits(&prior, []collect.Limit{{Name: "每周共享", Left: 100}}, b.now.Add(7*time.Hour))
	if err != nil || prior.Limits[0] != (collect.Limit{Name: "每周共享", Left: 100}) {
		t.Fatal("old window leaked across the UTC reset day")
	}
}
