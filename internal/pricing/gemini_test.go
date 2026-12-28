package pricing

import (
	"strings"
	"testing"
	"time"
)

const geminiTestDoc = "## Gemini Test {#gemini-3.1-pro-preview}\n" +
	"*[`gemini-3.1-pro-preview`](/docs/models/model) and\n" +
	"[`gemini-3.1-pro-preview-customtools`](/docs/models/model)*\n" + `
Standard
<table>
<tr><th>Feature</th><th>Free Tier</th><th>Paid Tier, per 1M tokens in USD</th></tr>
<tr><th>Input price</th><th>n/a</th><th>$2, prompts <= 200k tokens
$4, prompts > 200k tokens</th></tr>
<tr><td>Output price (including thinking tokens)</td><td>n/a</td><td>$7, prompts <= 200k tokens
$15, prompts > 200k</td></tr>
<tr><td>Context caching price</td><td>n/a</td><td>$0.1, prompts <= 200k tokens
$0.2, prompts > 200k
$3 / 1,000,000 tokens per hour (storage price)</td></tr>
</table>
Batch
<table><tr><td>ignored</td></tr></table>
`

func TestGeminiPricing(t *testing.T) {
	doc := geminiTestDoc
	r, err := ParseGemini([]byte(doc))
	if err != nil || len(r) != 2 || r[0] != (Rule{Model: "gemini-3.1-pro-preview", Tier: "standard", Currency: "USD", Base: Rates{Input: 2, Read: 0.1, Output: 7}, LongAt: 200001, Long: Rates{Input: 4, Read: 0.2, Output: 15}}) ||
		r[1].Model != "gemini-3.1-pro-preview-customtools" {
		t.Fatalf("got %+v %v", r, err)
	}
	for _, bad := range []string{"", doc + doc, strings.Replace(doc, "$0.1, prompts <= 200k tokens", "$0.1", 1), strings.Replace(doc, "$4,", "broken,", 1), strings.Replace(doc, "200k", "100k", 1),
		strings.Replace(doc, "USD", "EUR", 1), strings.Replace(doc, "</table>", "", 1)} {
		if got, err := ParseGemini([]byte(bad)); err == nil || len(got) != 0 {
			t.Fatalf("accepted malformed document %v", got)
		}
	}
}

func TestGeminiTextAndPromotions(t *testing.T) {
	doc := "## Gemini Test {#gemini-3-flash-preview}\n*[`gemini-3-flash-preview`](/docs/models/example)*\n" + `
Standard
<table>
<tr><th>Feature</th><th>Free Tier</th><th>Paid Tier, per 1M tokens in USD</th></tr>
<tr><td>Output price</td><td>-</td><td>$2 through December 31, 2026.
$5 starting January 1, 2027.</td></tr>
<tr><td>Input price</td><td>-</td><td>$8 (audio)
$0.5 (text / image / video)</td></tr>
<tr><td>Context caching price</td><td>-</td><td>$0.05
Implicit caching only (explicit caching is not supported).</td></tr>
</table>`
	_, table, _ := strings.Cut(doc, "\nStandard\n")
	doc += "\nPriority\n" + strings.Replace(table, "$0.5 ", "$1.5 ", 1)
	for _, test := range []struct {
		date string
		out  float64
	}{{"2026-12-31", 2}, {"2027-01-01", 5}} {
		now, _ := time.Parse(time.DateOnly, test.date)
		r, err := parseGeminiAt([]byte(doc), now)
		if err != nil || len(r) != 2 || r[1].Tier != "fast" || r[1].Base.Input != 1.5 || r[0].Base != (Rates{Input: 0.5, Read: 0.05, Output: test.out}) {
			t.Fatalf("date %v got %+v err %v", test.date, r, err)
		}
	}
}
