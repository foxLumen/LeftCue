package local

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

func millisObservation(at int64) string {
	return grokObservation + `"used":23,"resetAt":` + strconv.FormatInt(at/1000, 10) + `,"resetAtMs":` + strconv.FormatInt(at, 10) + "}"
}

func checkMillisWire(t *testing.T, b *bridgeFixture, at int64, manual bool, left float64) {
	t.Helper()
	var v struct {
		Quotas []struct {
			Limits []struct {
				Reset, ResetAtMs            int64
				ResetPrecision, ResetDayUTC string
				ResetManual                 bool
				Left                        float64
			}
		}
	}
	if json.Unmarshal(b.call("GET", "/api/quotas", grokTestOrigin, "", 200), &v) != nil || len(v.Quotas) != 1 || len(v.Quotas[0].Limits) != 1 {
		t.Fatal("missing Grok limit")
	}
	l := v.Quotas[0].Limits[0]
	day := ""
	if manual {
		day = time.UnixMilli(at).UTC().Format(time.DateOnly)
	}
	if l.ResetAtMs != at || l.Reset != at/1000 || l.ResetPrecision != "" || l.ResetManual != manual || l.ResetDayUTC != day || l.Left != left {
		t.Fatal("wrong weekly reset instant, precision, source or remainder")
	}
}

func TestGrokMillisCalendarAndReplacement(t *testing.T) {
	b, q := preciseGrokFixture(t)
	at := b.now.Add(2*time.Hour + 16*time.Second + 321*time.Millisecond).UnixMilli()
	b.submit(grokDayObservation, "ok")
	b.call("POST", "/api/grok-reset", grokTestOrigin, resetForm(q, "19:30:16.321"), 200)
	checkMillisWire(t, b, at, true, 87.5)
	b.restart()
	for _, manual := range []bool{true, false} {
		if !manual {
			// An authoritative result can correct the supplement even within one second.
			at += 200
			b.submit(millisObservation(at), "ok")
			checkMillisWire(t, b, at, false, 77)
		}
		b.submit(grokObservation+`"used":19}`, "ok")
		checkMillisWire(t, b, at, manual, 81)
		b.submit(grokDayObservation, "ok")
		checkMillisWire(t, b, at, manual, 87.5)
		b.submit(minuteObservation(b.now.Add(2*time.Hour).Unix()), "ok")
		checkMillisWire(t, b, at, manual, 86)
		b.submit(grokObservation+`"used":21,"resetAt":`+strconv.FormatInt(at/1000, 10)+"}", "ok")
		checkMillisWire(t, b, at, manual, 79)
		if !manual {
			b.submit(grokObservation+`"used":21,"resetAt":`+strconv.FormatInt(at/1000+75, 10)+"}", "ok")
			checkMillisWire(t, b, at, false, 79)
		}
	}
	b.call("POST", "/api/grok-reset", grokTestOrigin, resetForm(q, "19:30:16.699"), 409)
	b.restart()
	checkMillisWire(t, b, at, false, 79)
	next := at/1000/60*60 + 7*86400
	b.submit(minuteObservation(next), "ok")
	checkResetWire(t, b, next, "minute", "", 86)
	if strings.Contains(string(b.call("GET", "/api/quotas", grokTestOrigin, "", 200)), `"resetAtMs"`) {
		t.Fatal("old milliseconds retained on new window")
	}
}

func TestGrokConflictingManualTimeYieldsToOfficialWindow(t *testing.T) {
	for _, minute := range []bool{false, true} {
		b, q := preciseGrokFixture(t)
		b.submit(grokDayObservation, "ok")
		b.call("POST", "/api/grok-reset", grokTestOrigin, resetForm(q, "19:30:16.321"), 200)
		at := b.now.Add(2*time.Hour + time.Minute).Unix()
		if minute {
			b.submit(minuteObservation(at), "ok")
			checkResetWire(t, b, at, "minute", "", 86)
		} else {
			at -= 43 // Different second within the same minute.
			b.submit(grokObservation+`"used":21,"resetAt":`+strconv.FormatInt(at, 10)+"}", "ok")
			checkResetWire(t, b, at, "", "", 79)
		}
	}
}

func TestGrokMillisBoundary(t *testing.T) {
	b, q := preciseGrokFixture(t)
	b.now = b.now.Add(351 * time.Millisecond)
	at := b.now.UnixMilli() + 1
	b.submit(millisObservation(at), "ok")
	checkMillisWire(t, b, at, false, 77)
	b.submit(grokDayObservation, "ok")
	checkMillisWire(t, b, at, false, 87.5)
	b.now = b.now.Add(time.Millisecond)
	for _, msg := range []string{millisObservation(at), grokDayObservation, grokObservation + `"used":0}`, minuteObservation(b.now.Add(time.Minute).Unix())} {
		b.submit(msg, "skipped")
	}
	checkMillisWire(t, b, at, false, 87.5)
	cutoff := b.now.Add(8 * 24 * time.Hour).UnixMilli()
	b.submit(millisObservation(cutoff+1), "skipped")
	b.submit(millisObservation(cutoff), "ok")
	checkMillisWire(t, b, cutoff, false, 77)
	b.restart()
	b.submit(grokObservation+`"used":12}`, "ok")
	checkMillisWire(t, b, cutoff, false, 88)
	if _, ok := storedGrokWindow(quotaByID(t, b.store, q.ID, b.now)); !ok {
		t.Fatal("valid eight-day boundary lost")
	}
}

func TestGrokMillisStrictValidation(t *testing.T) {
	b, q := preciseGrokFixture(t)
	old := quotaByID(t, b.store, q.ID, b.now)
	at := b.now.Add(time.Hour).UnixMilli()
	obs := millisObservation(at)
	value := strconv.FormatInt(at, 10)
	for _, bad := range []string{
		strings.Replace(obs, `"resetAt":`+strconv.FormatInt(at/1000, 10)+",", "", 1),
		strings.Replace(obs, `"used":23,`, "", 1),
		strings.Replace(obs, `"used"`, `"resetPrecision":"minute","used"`, 1),
		strings.Replace(obs, `"used"`, `"resetDayUTC":"2032-02-29","used"`, 1),
		strings.Replace(obs, "demo@", "other@", 1),
		strings.Replace(obs, "grok", "chatgpt", 1),
		millisObservation(b.now.UnixMilli() - 1),
	} {
		b.submit(bad, "skipped")
	}
	for _, bad := range []string{"null", "0", "-1", value + ".1", `"` + value + `"`, strconv.FormatInt(at+1000, 10), "9223372036854775807"} {
		b.submit(strings.Replace(obs, value, bad, 1), "skipped")
	}
	if !reflect.DeepEqual(old, quotaByID(t, b.store, q.ID, b.now)) {
		t.Fatal("malformed timestamp changed quota")
	}
	form := strings.Replace(resetForm(q, "17:45:13.300"), `"clock"`, `"resetAtMs":`+value+`,"clock"`, 1)
	b.call("POST", "/api/grok-reset", grokTestOrigin, form, 400)
	body := `{"accounts":[{"id":"a","alias":"test","provider":"Cursor","type":"subscription","limits":[{"name":"每周共享","left":55,"reset":` + strconv.FormatInt(at/1000, 10) + `,"resetAtMs":` + value + `}]}]}`
	b.call("PUT", "/api/accounts", grokTestOrigin, body, 400)
	var prefs Preferences
	if json.Unmarshal([]byte(body), &prefs) != nil {
		t.Fatal("broken fixture")
	}
	q.Limits = prefs.Accounts[0].Limits
	if validQuota("cursor", q) {
		t.Fatal("desktop profile forged official milliseconds")
	}
}

func TestGrokMillisManualPrecisionSwitch(t *testing.T) {
	b, q := preciseGrokFixture(t)
	b.submit(grokDayObservation, "ok")
	before := quotaByID(t, b.store, q.ID, b.now)
	save := func(clock string, status int) {
		t.Helper()
		b.call("POST", "/api/grok-reset", grokTestOrigin, resetForm(q, clock), status)
	}
	for _, bad := range []string{"18:10:19.0", "18:10:19.02", "18:10:19.1023", "18:10:19,222", "18:10.221", "18:10:19.111Z"} {
		save(bad, 400)
	}
	save("18:10:19.000", 200)
	checkMillisWire(t, b, b.now.Add(40*time.Minute+19*time.Second).UnixMilli(), true, 87.5)
	for _, clock := range []string{"18:11", "18:11:00", ""} {
		save("18:10:19.871", 200)
		save(clock, 200)
		if strings.Contains(string(b.call("GET", "/api/quotas", grokTestOrigin, "", 200)), `"resetAtMs"`) {
			t.Fatal("clearing or reducing precision left stale milliseconds")
		}
	}
	if !reflect.DeepEqual(before, quotaByID(t, b.store, q.ID, b.now)) {
		t.Fatal("clear changed date-only snapshot")
	}
	b.now = b.now.Add(123 * time.Millisecond)
	save("17:30:00.123", 409)
	save("17:30:00.124", 200)
	b.submit(grokObservation+`"used":77}`, "ok")
	checkMillisWire(t, b, b.now.UnixMilli()+1, true, 23)
	b.now = b.now.Add(time.Millisecond)
	save("", 409)
	b.submit(grokDayObservation, "skipped")
}
