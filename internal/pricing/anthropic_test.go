package pricing

import (
	"slices"
	"strings"
	"testing"
)

const anthropicSample = `## Model pricing

| Model | Base input tokens | 5m cache writes | 1h cache writes | Cache hits and refreshes | Output tokens |
| :---- | :---- | :---- | :---- | :---- | :---- |
| Claude Fable 5.1 | $10 / MTok | $12.50 / MTok | $20 / MTok | $0.25 / MTok<sup>1</sup> | $50 / MTok |
| Claude Sonnet 4.5 ([retired, except on Bedrock](https://example.org)) | $3 / MTok | $3.75 / MTok | $6 / MTok | $0.30 / MTok | $15 / MTok |
| Claude Opus 5.5 | $4 / MTok | $5 / MTok | $8 / MTok | $0.20 / MTok<sup>2</sup> | $20 / MTok |
| Claude Haiku 5.5 (for prompts up to 100,000 tokens) | $0.10 / MTok | $0.125 / MTok | $0.20 / MTok | $0.01 / MTok | $0.50 / MTok |
| Claude Haiku 5.5 (for prompts over 100,000 tokens) | $0.50 / MTok | $0.625 / MTok | $1 / MTok | $0.05 / MTok | $2.50 / MTok |

### Fast mode pricing

| Model | Input | Output |
| ----- | ----- | ----- |
| Claude Opus 5.5 | $8 USD / MTok | $40 USD / MTok |

[Prompt caching multipliers](https://example.org) apply on top of fast mode prices.

### Batch processing
| Model | Input | Output |
| ----- | ----- | ----- |
| Claude Opus 5.5 | $2 USD / MTok | $10 USD / MTok |
`

func TestAnthropicTextTariffs(t *testing.T) {
	want := []Rule{
		{Model: "claude-fable-5-1", Tier: "standard", Currency: "USD", Base: Rates{Input: 10, Read: .25, Write: 12.5, Output: 50}},
		{Model: "claude-haiku-5-5", Tier: "standard", Currency: "USD", Base: Rates{Input: .1, Read: .01, Write: .125, Output: .5}, LongAt: 100001, Long: Rates{Input: .5, Read: .05, Write: .625, Output: 2.5}},
		{Model: "claude-opus-5-5", Tier: "fast", Currency: "USD", Base: Rates{Input: 8, Read: .4, Write: 10, Output: 40}},
		{Model: "claude-opus-5-5", Tier: "standard", Currency: "USD", Base: Rates{Input: 4, Read: .2, Write: 5, Output: 20}},
		{Model: "claude-sonnet-4-5", Tier: "standard", Currency: "USD", Base: Rates{Input: 3, Read: .3, Write: 3.75, Output: 15}},
	}
	rules, err := ParseAnthropic([]byte(strings.ReplaceAll(anthropicSample, "\n", "\r\n")))
	if err != nil || !slices.Equal(rules, want) {
		t.Fatalf("%+v %v", rules, err)
	}
	base, _, _ := strings.Cut(anthropicSample, "### Fast")
	rules, err = ParseAnthropic([]byte(base))
	if err != nil || len(rules) != 4 {
		t.Fatalf("%+v %v", rules, err)
	}
}

func TestAnthropicRejectsInconsistentPrices(t *testing.T) {
	for _, pair := range [][2]string{
		{"5m cache writes", "1h cache writes"}, {"$10 / MTok", "$10 / kTok"}, {"$12.50", "$NaN"}, {"$0.25", "$0"},
		{"100,000", "100,001"}, {"up to", "over"}, {"over 100,000", "over 10,000"}, {"Opus 5.5", "Sonnet 4.5"},
		{"USD / MTok", "EUR / MTok"}, {"apply on top", "do not apply on top"}, {"$0.01 / MTok |", ""},
		{"Claude Fable 5.1", "Claude Fable 5.1 (batch)"}, {"$3 / MTok", "$3 / MTok + fee"},
	} {
		if got, err := ParseAnthropic([]byte(strings.Replace(anthropicSample, pair[0], pair[1], 1))); err == nil || got != nil {
			t.Errorf("accepted %q -> %q", pair[0], pair[1])
		}
	}
	for _, body := range []string{"", "maintenance", anthropicSample + anthropicSample} {
		if got, err := ParseAnthropic([]byte(body)); err == nil || got != nil {
			t.Error("accepted invalid document")
		}
	}
}
