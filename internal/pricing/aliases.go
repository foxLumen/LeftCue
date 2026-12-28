package pricing

import (
	"regexp"
	"sort"
	"strings"
	"time"
)

var (
	effortSuffix       = regexp.MustCompile(`-(?:none|minimal|low|medium|high|xhigh|max|ultra|persistent)(?:-thinking)?$`)
	datedSnapshot      = regexp.MustCompile(`-\d{4}-\d{2}-\d{2}$`)
	claudeVersionFirst = regexp.MustCompile(`^claude-([0-9]+(?:\.[0-9]+)?)-(opus|sonnet|haiku|fable|mythos)$`)
)

func buildSubscription(provider string) bool {
	return provider == "Cursor 订阅" || provider == "Grok 订阅"
}

// Only these subscription labels describe a route rather than a priced model.
// An unsupported model, explicit service tier or API must remain unpriced.
func opaqueRoute(model string) bool {
	return model == "auto" || model == "premium" || model == "unknown" || model == "未识别" ||
		strings.HasPrefix(model, "grok-bot-") || strings.HasPrefix(model, "accounts/anysphere/models/")
}

func lookupKey(provider, model string, fast bool, at int64) key {
	model = strings.TrimPrefix(strings.ToLower(model), "models/")
	source := ""
	switch provider {
	case "OpenAI API", "ChatGPT 订阅":
		source = "openai"
	case "Gemini API", "Google 订阅":
		source = "gemini"
		if provider == "Google 订阅" && strings.HasPrefix(model, "claude-") {
			source = "anthropic"
		}
	case "Grok API":
		source = "grok"
	case "DeepSeek API", "DeepSeek 订阅", "DeepSeek 账号":
		source = "deepseek"
	case "Z.ai":
		source = "zai"
	case "智谱 API":
		source = "bigmodel"
	case "DGX 本地":
		// Preserve exact parameter and active-expert suffixes. No family-wide
		// rate can stand in for a different local checkpoint.
		source = "bailian/" + model
	case "Anthropic API", "Claude 订阅":
		source = "anthropic"
	case "Cursor 订阅", "Grok 订阅":
		model = strings.TrimPrefix(model, "cursor-")
		if strings.HasSuffix(model, "-fast") {
			model = strings.TrimSuffix(model, "-fast")
			fast = true
		}
		switch {
		case strings.HasPrefix(model, "gpt-"):
			source = "openai"
		case strings.HasPrefix(model, "gemini-"):
			source = "gemini"
		case strings.HasPrefix(model, "grok-"):
			source = "grok"
		case strings.HasPrefix(model, "deepseek-"):
			source = "deepseek"
		case strings.HasPrefix(model, "claude-"):
			source = "anthropic"
		case strings.HasPrefix(model, "glm-"):
			source = "zai"
		default:
			source = "build"
		}
	}
	if source == "grok" && provider == "Grok API" && at >= time.Date(2026, 5, 15, 19, 0, 0, 0, time.UTC).Unix() {
		// https://docs.grok.com/developers/migration/may-15-retirement
		switch model {
		case "grok-4-1-fast-reasoning", "grok-4-1-fast-non-reasoning", "grok-4-fast-reasoning", "grok-4-fast-non-reasoning", "grok-4-0709", "grok-code-fast-1", "grok-3":
			model = "grok-4.3"
		}
	}
	tier := "standard"
	if fast {
		tier = "fast"
		if provider == "Grok API" {
			tier = "priority"
		}
	}
	return key{source, model, tier}
}

// Only used after an exact price lookup fails. Never rewrite the receipt,
// the user's model filter, or the original Provider.
func normalizeModel(k key) (string, bool) {
	m := effortSuffix.ReplaceAllString(k.model, "")
	switch k.source {
	case "openai":
		id := datedSnapshot.ReplaceAllString(m, "")
		return id, id != m
	case "anthropic":
		m = strings.TrimSuffix(m, "-thinking")
		m = claudeVersionFirst.ReplaceAllString(m, "claude-$2-$1")
		m = strings.ReplaceAll(m, ".", "-")
	case "gemini":
		switch m {
		case "gemini-4-helium":
			return "gemini-helium", true
		case "gemini-4-hydrogen-tiered":
			return "gemini-4-hydrogen", true
		case "gemini-4-neon-control", "gemini-pro-orchestrator-neon":
			return "gemini-4-neon", true
		case "gemini-4-argon-trial":
			return "gemini-4-argon", true
		}
	case "zai":
		if m == "glm-5p3-flash" {
			return "glm-5.3-flash", true
		}
	}
	return m, false
}

// Use the latest available quote only before the first known version.
func (b *Book) versionAt(k key, at int64) (Rule, bool) {
	series := b.rules[k]
	if len(series) == 0 {
		return Rule{}, false
	}
	i := sort.Search(len(series), func(i int) bool { return series[i].at > at })
	if i == 0 {
		return series[len(series)-1].rule, true
	}
	return series[i-1].rule, false
}

// Prefer an applicable quote over any later backcast. If none applied
// yet, the first available source in priority order supplies its latest rate.
func (b *Book) resolve(provider string, k key, at, input int64) (Rule, bool, bool) {
	if k.source == "" {
		return Rule{}, false, false
	}
	best, backcast := b.versionAt(k, at)
	if best.Currency != "" && !backcast {
		return best, false, false
	}
	if buildSubscription(provider) && k.tier == "standard" && opaqueRoute(k.model) && best.Currency == "" {
		return b.routeMean(provider, at, input), true, true
	}
	model, alias := normalizeModel(k)
	if model != k.model {
		k.model = model
		r, future := b.versionAt(k, at)
		if r.Currency != "" && !future {
			return r, alias, false
		}
		if best.Currency == "" {
			best = r
		}
	}
	if k.source != "build" && (buildSubscription(provider) || provider == "Google 订阅" && model == "gemini-4-argon") {
		// Build publishes legacy text models and distinct Grok Fast tariffs.
		k.source = "build"
		r, future := b.versionAt(k, at)
		if r.Currency != "" && (!future || best.Currency == "") {
			return r, alias || future, false
		}
	}
	return best, true, false
}

// Resolve each leg at the request date and input length. Never store a
// synthetic price series. Both published standard prices are required.
func (b *Book) routeMean(provider string, at, input int64) Rule {
	partner := key{"build", "composer-2.5", "standard"}
	if provider == "Grok 订阅" {
		partner = key{"grok", "grok-4.7", "standard"}
	}
	left, _ := b.versionAt(key{"grok", "grok-4.6", "standard"}, at)
	right, _ := b.versionAt(partner, at)
	a, c := left.ratesFor(input), right.ratesFor(input)
	if left.Currency != "USD" || right.Currency != "USD" || a.Input <= 0 || c.Input <= 0 || a.Output <= 0 || c.Output <= 0 || a.Read <= 0 || c.Read <= 0 {
		return Rule{}
	}
	// Neither reference model quotes separate writes. Charge them once
	// at the mean input price, and expose this proxy separately in the UI.
	in := (a.Input + c.Input) / 2
	return Rule{Currency: "USD", Base: Rates{Input: in, Write: in, Read: (a.Read + c.Read) / 2, Output: (a.Output + c.Output) / 2}}
}

// Historic proxies are scoped to the corresponding subscription. An
// applicable direct model quote takes precedence over either reference.
func (b *Book) referenceKey(provider string, k key, at int64) key {
	if k.model != "codex-auto-review" && k.model != "composer-2" {
		return k
	}
	if v := b.rules[k]; len(v) > 0 && v[0].at <= at {
		return k
	}
	if provider == "ChatGPT 订阅" && k.model == "codex-auto-review" {
		// https://openai.com/safety-alignment/auto-review/ (2026-04-30)
		// The ChatGPT safety check is free. Only estimate equivalent API value.
		return key{"openai", "gpt-5.4", "standard"}
	}
	if buildSubscription(provider) && k.model == "composer-2" {
		k.source = "composer-history"
	}
	return k
}
