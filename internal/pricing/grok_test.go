package pricing

import (
	"slices"
	"strings"
	"testing"
)

const grokTextSample = `### Text API Pricing
| Model | Context | Input / 1M tokens | Cached input / 1M tokens | Output / 1M tokens |
|---|---|---|---|---|
| grok-8.1 (≥ 120k prompt tokens) | 1M | $5 | $1.5 | $8 |
| grok-8.1 (< 120k prompt tokens) | 1M | $3 | $0.5 | $4 |
| grok-7-reasoning | 500k | $1 | $0.1 | $2 |
`
const grokExtraSample = `
### Images
| Model | Cost |
|---|---|
| grok-8.1 | $10 / image |

## Priority processing pricing
| | Standard | Priority |
|---|---|---|
| Token pricing | Standard rates | **2x** standard rates |

The 2x multiplier applies to all token types.

## Grok 8.1 Fast pricing (Grok Build only)
| Prompt tokens | Input | Cached input | Output |
|---|---|---|---|
| \< 120k | $7 / 1M | $1 / 1M | $8 / 1M |
| ≥ 120k | $9 / 1M | $2 / 1M | $11 / 1M |
`

func TestGrokTextTariffs(t *testing.T) {
	want := []Rule{
		{Model: "grok-7-reasoning", Tier: "standard", Currency: "USD", Base: Rates{Input: 1, Read: .1, Output: 2}},
		{Model: "grok-8.1", Tier: "standard", Currency: "USD", Base: Rates{Input: 3, Read: .5, Output: 4}, LongAt: 120000, Long: Rates{Input: 5, Read: 1.5, Output: 8}},
	}
	base, err := ParseGrok([]byte(grokTextSample))
	if err != nil || !slices.Equal(base, want) {
		t.Fatalf("base %v %v", base, err)
	}
	all, err := ParseGrok([]byte(grokTextSample + grokExtraSample))
	want = append(want,
		Rule{Model: "grok-7-reasoning", Tier: "priority", Currency: "USD", Base: Rates{Input: 2, Read: .2, Output: 4}},
		Rule{Model: "grok-8.1", Tier: "priority", Currency: "USD", Base: Rates{Input: 6, Read: 1, Output: 8}, LongAt: 120000, Long: Rates{Input: 10, Read: 3, Output: 16}},
		Rule{Model: "grok-8.1", Tier: "fast", Currency: "USD", Base: Rates{Input: 7, Read: 1, Output: 8}, LongAt: 120000, Long: Rates{Input: 9, Read: 2, Output: 11}},
	)
	if err != nil || len(all) != len(want) {
		t.Fatalf("parsed %v %v", all, err)
	}
	reordered, err := ParseGrok([]byte(grokExtraSample + "\n" + grokTextSample))
	if err != nil || !slices.Equal(reordered, all) {
		t.Fatalf("section order changed results: %v %v", reordered, err)
	}
	for _, rule := range want {
		if !slices.Contains(all, rule) {
			t.Errorf("missing %+v in %+v", rule, all)
		}
	}
}

func TestGrokRejectsInconsistentPrices(t *testing.T) {
	sample := grokTextSample + grokExtraSample
	for _, pair := range [][2]string{
		{"$5", "$NaN"}, {"$0.5", "$-1"}, {"$3", "$0"}, {"$4", "$4 / 1k"},
		{"≥ 120k", "≥ 130k"}, {"≥ 120k", "< 120k"}, {"grok-8.1", "grok-9"},
		{"Input / 1M", "Input / 1k"}, {"$1 / 1M", "$1 / 1k"}, {"2x", "unknown"},
		{"Standard | Priority", "Standard | Batch"}, {"120k prompt tokens", " prompt tokens"},
	} {
		if got, err := ParseGrok([]byte(strings.Replace(sample, pair[0], pair[1], 1))); err == nil || got != nil {
			t.Errorf("accepted %q -> %q", pair[0], pair[1])
		}
	}
	for _, body := range []string{"", "maintenance", grokExtraSample, grokTextSample + grokTextSample} {
		if _, err := ParseGrok([]byte(body)); err == nil {
			t.Error("expected rejected table")
		}
	}
}
