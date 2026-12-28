package pricing

import (
	"math"
	"testing"
	"time"
)

func TestBookPriceBoundaryAndReversal(t *testing.T) {
	r := Rule{Model: "demo", Tier: "standard", Currency: "USD", Base: Rates{Input: 10, Read: 1, Write: 15, Output: 30}}
	b := NewBook()
	b.Add("openai", 100, r)
	r.Base.Input = 5
	b.Add("openai", 200, r)
	r.Base.Input = 10
	b.Add("openai", 300, r)
	b.AddFX(0, 7)
	for _, test := range []struct {
		ts       int64
		usd      float64
		inferred int64
	}{{1, .63, 1}, {100, .63, 1}, {199, .63, 1}, {200, .58, 1}, {299, .58, 1}, {300, .63, 1}} {
		var amount Estimate
		b.Charge(&amount, "ChatGPT 订阅", "demo", false, Request{test.ts, 100000, 80000, 10000, 10000})
		if math.Abs(amount.CostUSD-test.usd) > 1e-9 || math.Abs(amount.CostCNY-test.usd*7) > 1e-9 || amount.Inferred != test.inferred || amount.PricedUSD != 1 || amount.PricedCNY != 1 {
			t.Fatalf("ts=%d: %+v", test.ts, amount)
		}
	}
}
func TestPerRequestPricing(t *testing.T) {
	b := NewBook()
	r := Rule{Model: "grok-4.7", Tier: "standard", Currency: "USD", Base: Rates{Input: 2, Read: .5, Output: 6}, LongAt: 200000, Long: Rates{Input: 4, Read: 1, Output: 12}}
	b.Add("grok", 1, r)
	var cost Estimate
	for _, n := range []int64{120000, 120000, 200000} {
		b.Charge(&cost, "Grok API", r.Model, false, Request{10, n, 0, 0, 0})
	}
	if cost.CostUSD != 1.28 || cost.PricedUSD != 3 || cost.PricedCNY != 0 {
		t.Fatal(cost)
	}
	// Never use the ordinary tier for an unknown speed or route.
	for _, p := range []string{"未识别", "DGX 本地", "OpenAI API", "Grok API"} {
		var unknown Estimate
		b.Charge(&unknown, p, r.Model, p == "Grok API", Request{10, 50, 0, 0, 1})
		if unknown != (Estimate{}) {
			t.Fatal(unknown)
		}
	}
}
func TestPeakAndFX(t *testing.T) {
	b := NewBook()
	b.Add("deepseek", 1, Rule{Model: "deepseek-flash", Tier: "standard", Currency: "CNY", Base: Rates{Input: 1, Output: 4}, Peak: Rates{Input: 2, Output: 8}})
	b.AddFX(1, 5)
	b.AddFX(20999, 10)
	for _, x := range []struct {
		at  string
		cny float64
	}{{"2026-12-21T01:00:00Z", 2}, {"2026-12-21T04:00:00Z", 1}, {"2026-12-20T02:00:00Z", 1}} {
		at, err := time.Parse(time.RFC3339, x.at)
		if err != nil {
			t.Fatal(err)
		}
		var cost Estimate
		b.Charge(&cost, "DeepSeek API", "deepseek-flash", false, Request{at.Unix(), 1000000, 0, 0, 0})
		if cost.CostCNY != x.cny || cost.CostUSD != x.cny/5 {
			t.Fatal(cost)
		}
	}
}

func TestLatestOnlyBeforeFirstQuote(t *testing.T) {
	b := NewBook()
	b.AddFX(0, 7)
	for _, v := range []struct {
		at    int64
		price float64
	}{{100, 1}, {200, 2}, {300, 3}} {
		b.Add("openai", v.at, Rule{Model: "abc", Tier: "standard", Currency: "USD", Base: Rates{Input: v.price, Output: 1}})
	}
	for _, v := range []struct {
		at    int64
		cost  float64
		guess int64
	}{{1, 3, 1}, {100, 1, 0}, {199, 1, 0}, {200, 2, 0}, {300, 3, 0}} {
		var cost Estimate
		b.Charge(&cost, "OpenAI API", "abc", false, Request{v.at, 1000000, 0, 0, 0})
		if cost.CostUSD != v.cost || cost.Inferred != v.guess {
			t.Fatal(v, cost)
		}
	}
}
