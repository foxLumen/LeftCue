package pricing

import (
	"strings"
	"testing"
)

const openAITestDoc = `Prices per 1M tokens.
Short up to 272,000 input tokens, including cache.
### Standard pricing data

| Model | Input | Output | Cached input |
| --- | --- | --- | --- |
| gpt-4-test | $2 | $10 | $0.5 |

### Fast pricing data
| Model | Short context input | Short context output | Short context cached input | Short context 30m write | Short context 12h write | Long context input | Long context output | Long context cached input | Long context 30m write | Long context 12h write |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| gpt-6-test | $3 | $10 | $0.1 | $4 | $7 | $6 | $15 | $0.2 | $8 | $14 |
| gpt-5-test (<272K context length) | $5 | $15 | - | - | - | - | - | - | - | - |

### Batch pricing data
| Model | Input | Output | Cached input |
| --- | --- | --- | --- |
| gpt-4-test | $1 | $5 | $0.25 |

Standard
### Grouped Pricing Table data
| Model | Modality | Input | Output | Cached input |
| --- | --- | --- | --- | --- |
| ignored | image | $3 | $9 | $1 |

Standard
### Grouped Pricing Table data
| Category | Model | Input | Output | Cached input | 30m write | 12h write |
| --- | --- | --- | --- | --- | --- | --- |
| Codex | gpt-test-codex | $1.5 | $12 | $0.2 | - | - |
| Embedding | ignored | $1 | - | - | - | - |
`

func TestOpenAIPricing(t *testing.T) {
	r, err := ParseOpenAI([]byte(openAITestDoc))
	if err != nil || len(r) != 4 {
		t.Fatalf("rules %v err %v", r, err)
	}
	if r[0] != (Rule{Model: "gpt-4-test", Tier: "standard", Currency: "USD", Base: Rates{Input: 2, Read: 0.5, Output: 10}}) ||
		r[1] != (Rule{Model: "gpt-6-test", Tier: "fast", Currency: "USD", Base: Rates{3, 0.1, 4, 10}, LongAt: 272001, Long: Rates{6, 0.2, 8, 15}}) ||
		r[2].Model != "gpt-5-test" || r[2].LongAt != 272001 || r[2].Long != (Rates{}) ||
		r[3].Model != "gpt-test-codex" || r[3].Tier != "standard" {
		t.Fatalf("%+v", r)
	}
}

func TestOpenAIInvalid(t *testing.T) {
	for _, bad := range []string{"", strings.ReplaceAll(openAITestDoc, "1M", "1000"),
		strings.Replace(openAITestDoc, "$2 | $10 | $0.5 |", "$2 | $10 | $0.5 ||", 1),
		strings.Replace(openAITestDoc, "Input | Output |", "Output | Input |", 1), strings.Replace(openAITestDoc, "$10", "$NaN", 1),
		strings.Replace(openAITestDoc, "$6 | $15", "$6 | -", 1), strings.Replace(openAITestDoc, "$7 |", "", 1), strings.Replace(openAITestDoc, "272,000", "unknown", 1)} {
		if got, err := ParseOpenAI([]byte(bad)); err == nil || len(got) != 0 {
			t.Fatalf("accepted malformed document %v", got)
		}
	}
}
