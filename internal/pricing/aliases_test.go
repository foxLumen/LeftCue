package pricing

import (
	"math"
	"testing"
)

func TestSubscriptionPriceMapping(t *testing.T) {
	for _, c := range []struct {
		provider, model, source, name, tier string
		fast, approx                        bool
	}{
		{"Google 订阅", "models/gemini-4-helium", "gemini", "gemini-helium", "standard", false, true},
		{"Google 订阅", "gemini-4-neon-control", "gemini", "gemini-4-neon", "standard", false, true},
		{"Google 订阅", "gemini-pro-orchestrator-neon", "gemini", "gemini-4-neon", "standard", false, true},
		{"Google 订阅", "gemini-4-hydrogen-tiered-xhigh", "gemini", "gemini-4-hydrogen", "standard", false, true},
		{"Google 订阅", "gemini-4-argon-trial", "build", "gemini-4-argon", "standard", false, true},
		{"Cursor 订阅", "cursor-grok-4.6-xhigh-fast", "build", "grok-4.6", "fast", false, false},
		{"Grok 订阅", "cursor-grok-4.5-low-fast", "build", "grok-4.5", "fast", false, false},
		{"Cursor 订阅", "claude-4.6-sonnet-medium-thinking", "anthropic", "claude-sonnet-4-6", "standard", false, false},
		{"Google 订阅", "claude-opus-5-5-high", "anthropic", "claude-opus-5-5", "standard", false, false},
		{"Google 订阅", "claude-opus-4-6-thinking", "anthropic", "claude-opus-4-6", "standard", false, false},
		{"Cursor 订阅", "claude-fable-5-1-thinking-medium", "anthropic", "claude-fable-5-1", "standard", false, false},
		{"Cursor 订阅", "glm-5p3-flash-high", "zai", "glm-5.3-flash", "standard", false, true},
		{"Cursor 订阅", "glm-5.2-max", "zai", "glm-5.2", "standard", false, false},
		{"Cursor 订阅", "kimi-k3-high", "build", "kimi-k3", "standard", false, false},
		{"Cursor 订阅", "gemini-2.5-flash", "build", "gemini-2.5-flash", "standard", false, false},
		{"Cursor 订阅", "composer-2.5-fast", "build", "composer-2.5", "fast", false, false},
		{"Grok API", "grok-4.6", "grok", "grok-4.6", "priority", true, false},
	} {
		t.Run(c.model, func(t *testing.T) {
			b := NewBook()
			b.Add(c.source, 10, Rule{Model: c.name, Tier: c.tier, Currency: "USD", Base: Rates{Input: 1, Read: .1, Write: 1.25, Output: 3}})
			var e Estimate
			b.Charge(&e, c.provider, c.model, c.fast, Request{20, 1000000, 0, 0, 0})
			if e.CostUSD != 1 || e.PricedUSD != 1 || (e.Inferred != 0) != c.approx {
				t.Errorf("unexpected %+v", e)
			}
		})
	}
}

func TestSubscriptionMeanAndBoundaries(t *testing.T) {
	b := NewBook()
	add := func(at int64, m string, i, read, out float64) {
		source := "grok"
		if m == "composer-2.5" {
			source = "build"
		}
		b.Add(source, at, Rule{Model: m, Currency: "USD", Tier: "standard", Base: Rates{Input: i, Read: read, Output: out}})
	}
	add(10, "composer-2.5", .5, .2, 2.5)
	charge := func(at int64, p, m string, fast bool) Estimate {
		var e Estimate
		b.Charge(&e, p, m, fast, Request{at, 1000000, 500000, 200000, 100000})
		return e
	}
	if e := charge(20, "Cursor 订阅", "auto", false); e != (Estimate{}) {
		t.Fatal("missing component", e)
	}
	add(10, "grok-4.6", 2, .5, 6)
	add(30, "grok-4.6", 4, .5, 6)
	if e := charge(20, "Grok 订阅", "grok-bot-cua", false); e != (Estimate{}) {
		t.Fatal("missing 4.7", e)
	}
	b.Add("grok", 10, Rule{Model: "grok-4.7", Tier: "standard", Currency: "USD", Base: Rates{Input: 2, Read: .5, Output: 6}, LongAt: 1000000, Long: Rates{Input: 4, Read: 1, Output: 12}})
	b.AddFX(0, 7)
	for _, p := range []string{"Cursor 订阅", "Grok 订阅"} {
		for _, m := range []string{"auto", "premium", "grok-bot-automation", "grok-bot-default", "grok-bot-cua", "grok-bot-knowledge-work", "accounts/anysphere/models/example-model#test"} {
			for _, v := range []struct {
				at   int64
				want float64
			}{{1, 1.725}, {29, 1.225}, {30, 1.725}} {
				e := charge(v.at, p, m, false)
				want := v.want
				if p == "Grok 订阅" {
					want = 2.775
					if v.at != 29 {
						want += .5
					}
				}
				if math.Abs(e.CostUSD-want) > 1e-9 || math.Abs(e.CostCNY-want*7) > 1e-9 || e.Inferred != 1 || e.Blended != 1 || e.PricedTokensCNY != 1100000 || e.PricedTokensUSD != 1100000 {
					t.Errorf("%v %s %s %+v", v, p, m, e)
				}
			}
		}
		for _, m := range []string{"grok-4.6", "grok-unknown", "composer-2", "claude-unknown", "gpt-unknown"} {
			if e := charge(20, p, m, false); e != (Estimate{}) {
				t.Errorf("known model with no write price %s: %+v", m, e)
			}
		}
	}
	for _, p := range []string{"DGX 本地", "未识别", "Grok API", "ChatGPT 订阅", "Google 订阅"} {
		if e := charge(20, p, "auto", false); e != (Estimate{}) {
			t.Errorf("wrong provider %s: %+v", p, e)
		}
	}
}

func TestPriorPublishedQuoteWinsOverBackcast(t *testing.T) {
	b := NewBook()
	add := func(src string, at int64, m string, price float64) {
		b.Add(src, at, Rule{Model: m, Tier: "standard", Currency: "USD", Base: Rates{Input: price, Output: 1}})
	}
	add("build", 10, "gemini-4-argon", 2)
	add("build", 20, "gemini-4-argon", 3)
	add("gemini", 30, "gemini-4-argon", 4)
	add("gemini", 40, "gemini-4-argon", 5)
	add("gemini", 50, "gemini-4-argon-trial", 6)
	for _, trial := range []struct {
		at    int64
		model string
		want  float64
	}{
		{1, "gemini-4-argon", 5}, {10, "gemini-4-argon", 2}, {29, "gemini-4-argon", 3}, {30, "gemini-4-argon", 4},
		{40, "gemini-4-argon-trial", 5}, {50, "gemini-4-argon-trial", 6},
	} {
		var e Estimate
		b.Charge(&e, "Google 订阅", trial.model, false, Request{trial.at, 1000000, 0, 0, 0})
		if e.CostUSD != trial.want || e.PricedTokensCNY != 0 || e.PricedTokensUSD != 1000000 {
			t.Errorf("trial %+v got %+v", trial, e)
		}
	}
}

func TestRequestedReferencesAreScoped(t *testing.T) {
	b := NewBook()
	add := func(source, model, tier string, at int64, price float64) {
		b.Add(source, at, Rule{Model: model, Tier: tier, Currency: "USD", Base: Rates{Input: price, Read: .1, Output: 4}})
	}
	add("openai", "gpt-5.4", "standard", 1, 2.5)
	add("openai", "gpt-5.4", "fast", 1, 5)
	add("composer-history", "composer-2", "standard", 1, .5)
	add("composer-history", "composer-2", "fast", 1, 1.5)
	add("build", "composer-2", "standard", 50, 3)
	for _, v := range []struct {
		p, m               string
		fast               bool
		at                 int64
		usd                float64
		reviewer, composer int64
	}{
		{"ChatGPT 订阅", "codex-auto-review", false, 10, 2.5, 1, 0},
		{"ChatGPT 订阅", "codex-auto-review", true, 10, 2.5, 1, 0},
		{"OpenAI API", "codex-auto-review", false, 10, 0, 0, 0},
		{"Cursor 订阅", "composer-2", false, 10, .5, 0, 1},
		{"Cursor 订阅", "composer-2-fast", false, 10, 1.5, 0, 1},
		{"Cursor 订阅", "composer-2", false, 50, 3, 0, 0},
		{"Google 订阅", "composer-2-fast", false, 10, 0, 0, 0},
	} {
		var e Estimate
		b.Charge(&e, v.p, v.m, v.fast, Request{v.at, 1000000, 0, 0, 0})
		if e.CostUSD != v.usd || e.ReviewReference != v.reviewer || e.ComposerReference != v.composer || e.Blended != 0 || e.Inferred != v.composer+v.reviewer {
			t.Errorf("%+v: %+v", v, e)
		}
	}
}
