package collect

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestAgyBucketIDs(t *testing.T) {
	const body = `{"email":"demo@example.invalid","quota":{
		"gemini-weekly":{"remaining_fraction":0},
		"gemini-5h":{"remaining_fraction":1,"reset_time":"1970-01-01T00:00:00Z"},
		"3p-5h":{"remaining_fraction":0.125,"reset_time":"2028-02-29T09:02:03.182+08:00","reset_in_seconds":2},
		"3p-weekly":{"remaining_fraction":0.5,"reset_in_seconds":1234},
		"future":{"remaining_fraction":0.625},
		"gemini-argon-wtu-weekly":{"remaining_fraction":0.75}
	}}`
	now := time.Date(2028, 2, 29, 1, 0, 0, 0, time.UTC)
	q, err := ParseAgyStatus(strings.NewReader(body), now)
	want := []Limit{
		{Name: "Gemini · 5 小时", Left: 100},
		{Name: "Gemini · 每周", Left: 0},
		{Name: "Gemini Argon · 每周", Left: 75},
		{Name: "Claude / GPT · 5 小时", Left: 12.5, Reset: now.Unix() + 123},
		{Name: "Claude / GPT · 每周", Left: 50, Reset: now.Unix() + 1234},
	}
	if err != nil || !reflect.DeepEqual(q.Limits, want) || q.Credits != nil || q.LimitsAt != now.Unix() ||
		q.LimitsSource != "agy-session" || q.TierAt != 0 || !q.Partial {
		t.Fatalf("quota buckets %+v, err %v", q, err)
	}
}

func TestAgyBucketRejectsUnreliableSnapshot(t *testing.T) {
	const valid = `"gemini-5h":{"remaining_fraction":0.25}`
	for _, tc := range []struct {
		name, extra string
	}{
		{"conflict", `"gemini-5h":{"remaining_fraction":0.75}`},
		{"duplicate measurement", `"3p-5h":{"remaining_fraction":0.125,"remaining_fraction":0.75}`},
		{"bad fraction", `"3p-5h":{"remaining_fraction":1.1}`},
		{"negative fraction", `"3p-5h":{"remaining_fraction":-1}`},
		{"invalid type", `"3p-5h":{"remaining_fraction":"1"}`},
		{"bad date", `"3p-5h":{"remaining_fraction":1,"reset_time":"invalid"}`},
		{"expired", `"3p-5h":{"remaining_fraction":1,"reset_time":"2021-01-01T00:00:00Z"}`},
		{"bad seconds", `"3p-5h":{"remaining_fraction":1,"reset_in_seconds":99999999999999}`},
		{"bad disabled", `"3p-5h":{"remaining_fraction":1,"disabled":"false"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"email":"demo@example.invalid","quota":{` + valid + `,` + tc.extra + `}}`
			q, err := ParseAgyStatus(strings.NewReader(body), time.Date(2028, 2, 29, 0, 0, 0, 0, time.UTC))
			if err != errAgyQuota || !reflect.DeepEqual(q, Quota{}) {
				t.Fatalf("unreliable snapshot accepted %+v, err %v", q, err)
			}
		})
	}
}

func TestAgyBucketIgnoresUnsupportedAndDisabledFields(t *testing.T) {
	const body = `{"email":"demo@example.invalid","quota":{
		"3p-5h":{"disabled":true,"remaining_fraction":1},
		"3p-weekly":{"disabled":true,"remaining_fraction":"unavailable"},
		"unrecognized":{"window":{},"disabled":"unsupported"},
		"gemini-5h":{"remaining_amount":10},
		"gemini-argon-wtu-weekly":{"remaining_fraction":null},
		"gemini-weekly":{"remaining_fraction":1}
	}}`
	q, err := ParseAgyStatus(strings.NewReader(body), time.Now())
	if err != nil || q.Credits != nil || !reflect.DeepEqual(q.Limits, []Limit{{Name: "Gemini · 每周", Left: 100}}) {
		t.Fatalf("unknown or disabled values affected quota %+v, err %v", q, err)
	}
}
