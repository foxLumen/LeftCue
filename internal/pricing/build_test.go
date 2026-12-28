package pricing

import (
	"slices"
	"strings"
	"testing"
)

const buildSample = `### Included models

* Composer 2.5 (SpaceXSI): input $0.5/M, cache write -, cache read $0.2/M, output $2.5/M
* Composer 2.5 (Fast) (SpaceXSI): input $3/M, cache write -, cache read $0.5/M, output $15/M
* Grok 4.5 (Fast) (SpaceXSI): input $4/M, cache write -, cache read $1/M, output $18/M
* Grok 4.6 (SpaceXSI): input $2/M, cache write -, cache read $0.5/M, output $6/M
* Grok 4.6 (Fast) (SpaceXSI): input $4/M, cache write -, cache read $1/M, output $12/M
* Grok 4.7 500k (SpaceXSI): input $4/M, cache write -, cache read $1/M, output $12/M

### Model pricing

* Claude Opus 5.5 (Anthropic): input $4/M, cache write $5/M, cache read $0.2/M, output $20/M
* Gemini 4 Argon (Google): input $4/M, cache write -, cache read $0.2/M, output $20/M
* Muse Ember 1.1 (Meta): input free, cache write -, cache read free, output free

### Older models

* Claude 4.5 Sonnet (Anthropic): input $3/M, cache write $3.75/M, cache read $0.3/M, output $15/M
* Claude Opus 4.7 (fast mode) (Anthropic): input $30/M, cache write $37.5/M, cache read $3/M, output $150/M
* Claude Fable 5.1 (Anthropic): input $10/M, cache write $12.5/M, cache read $0.25/M, output $50/M
* Gemini 2.5 Flash (Google): input $0.3/M, cache write -, cache read $0.03/M, output $2.5/M
* Gemini 3 Flash (Google): input $0.5/M, cache write -, cache read $0.05/M, output $3/M
* Gemini 3 Pro Image Preview (Google): input $2/M, cache write -, cache read $0.2/M, output $12/M
* Kimi K3 (Moonshot): input $3/M, cache write -, cache read $0.3/M, output $15/M
## Other plans
* Grok 4.6 (SpaceXSI): input $0.2/M, cache write -, cache read $0.05/M, output $0.6/M
`

func TestBuildTariffs(t *testing.T) {
	want := []Rule{
		{Model: "claude-fable-5-1", Tier: "standard", Currency: "USD", Base: Rates{Input: 10, Write: 12.5, Read: .25, Output: 50}},
		{Model: "claude-opus-4-7", Tier: "fast", Currency: "USD", Base: Rates{Input: 30, Write: 37.5, Read: 3, Output: 150}},
		{Model: "claude-opus-5-5", Tier: "standard", Currency: "USD", Base: Rates{Input: 4, Write: 5, Read: .2, Output: 20}},
		{Model: "claude-sonnet-4-5", Tier: "standard", Currency: "USD", Base: Rates{Input: 3, Write: 3.75, Read: .3, Output: 15}},
		{Model: "composer-2.5", Tier: "fast", Currency: "USD", Base: Rates{Input: 3, Read: .5, Output: 15}},
		{Model: "composer-2.5", Tier: "standard", Currency: "USD", Base: Rates{Input: .5, Read: .2, Output: 2.5}},
		{Model: "gemini-2.5-flash", Tier: "standard", Currency: "USD", Base: Rates{Input: .3, Read: .03, Output: 2.5}},
		{Model: "gemini-3-flash", Tier: "standard", Currency: "USD", Base: Rates{Input: .5, Read: .05, Output: 3}},
		{Model: "gemini-4-argon", Tier: "standard", Currency: "USD", Base: Rates{Input: 4, Read: .2, Output: 20}},
		{Model: "grok-4.5", Tier: "fast", Currency: "USD", Base: Rates{Input: 4, Read: 1, Output: 18}},
		{Model: "grok-4.6", Tier: "fast", Currency: "USD", Base: Rates{Input: 4, Read: 1, Output: 12}},
		{Model: "grok-4.6", Tier: "standard", Currency: "USD", Base: Rates{Input: 2, Read: .5, Output: 6}},
		{Model: "kimi-k3", Tier: "standard", Currency: "USD", Base: Rates{Input: 3, Read: .3, Output: 15}},
	}
	got, err := ParseBuild([]byte(strings.ReplaceAll(buildSample, "\n", "\r\n")))
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %#v, %v", got, err)
	}
}

func TestBuildRejectsUnsafeRates(t *testing.T) {
	for _, pair := range [][2]string{
		{"$3.75/M", "$0/M"}, {"$12/M", "$12/K"}, {"$3/M", "€3/M"},
		{"cache read $1/M", "cache read -"}, {"$0.5/M", "$NaN/M"}, {"$6/M", "$6/M or $8/M"},
		{"Grok 4.5 (Fast)", "Grok 4.6 (Fast)"}, {"cache write -", "cache read -"},
	} {
		if got, err := ParseBuild([]byte(strings.Replace(buildSample, pair[0], pair[1], 1))); err == nil || got != nil {
			t.Errorf("accepted %q -> %q", pair[0], pair[1])
		}
	}
	for _, body := range []string{"", "unavailable", "## Unrelated\n* Grok 4.6 (SpaceXSI): input $2/M, cache write -, cache read $0.5/M, output $6/M"} {
		if _, err := ParseBuild([]byte(body)); err == nil {
			t.Error("missing Build pricing section")
		}
	}
}
