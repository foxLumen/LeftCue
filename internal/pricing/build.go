package pricing

import (
	"errors"
	"regexp"
	"strings"
)

var (
	errBuildRates = errors.New("invalid Grok Build price list")
	buildRates    = regexp.MustCompile(`^input ([^,]+), cache write ([^,]+), cache read ([^,]+), output ([^,]+)$`)
	// Only flat text tariffs. In particular Grok 4.7 and GPT long-context
	// rates need the thresholds supplied by their own API pricing pages.
	buildFlat = regexp.MustCompile(`^(?:(?:Composer 2(?:\.5)?|Grok 4\.[56])(?: \(Fast\))? \(SpaceXSI\)|` +
		`Gemini (?:Helium|4 (?:Argon|Hydrogen|Neon|Carbon)|[23](?:\.[0-9]+)? Flash(?: Lite)?) \(Google\)|` +
		`Kimi K[0-9]+(?:\.[0-9]+)?(?: Code)? \(Moonshot\)|GLM 5\.[0-9]+(?: Flash)? \(Z\.ai\)|` +
		`Claude (?:4\.[567] (?:Sonnet|Haiku|Opus)|(?:Opus|Sonnet|Fable) [45](?:\.[0-9]+)?)(?: \(fast mode\))? \(Anthropic\))$`)
)

// ParseBuild reads the per-million prices in the published Markdown lists.
// A dash in the write column leaves the rate unknown. Build Fast and Grok
// API Priority remain separate even when some individual rates coincide.
func ParseBuild(data []byte) ([]Rule, error) {
	var rules []Rule
	seen := map[[2]string]bool{}
	var active bool
	for raw := range strings.SplitSeq(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "#") {
			active = line == "### Included models" || line == "### Model pricing" || line == "### Older models"
			continue
		}
		if !active || !strings.HasPrefix(line, "* ") {
			continue
		}
		label, terms, _ := strings.Cut(line[2:], ":")
		if !buildFlat.MatchString(label) {
			continue
		}
		model, tier := buildModel(label)
		key := [2]string{model, tier}
		m := buildRates.FindStringSubmatch(strings.TrimSpace(terms))
		if m == nil || seen[key] {
			return nil, errBuildRates
		}
		usd := func(s string) float64 { return quoteAmount(s, "$", "/M") }
		r := Rates{Input: usd(m[1]), Write: usd(m[2]), Read: usd(m[3]), Output: usd(m[4])}
		if r.Input == 0 || r.Output == 0 || r.Read == 0 || m[2] != "-" && r.Write == 0 {
			return nil, errBuildRates
		}
		seen[key] = true
		rules = append(rules, Rule{Model: model, Tier: tier, Currency: "USD", Base: r})
	}
	if len(rules) == 0 {
		return nil, errBuildRates
	}
	return sortedQuotes(rules), nil
}

func buildModel(label string) (model, tier string) {
	name, mode, _ := strings.Cut(label, " (")
	tier = "standard"
	if strings.HasPrefix(mode, "Fast)") || strings.HasPrefix(mode, "fast mode)") {
		tier = "fast"
	}
	words := strings.Fields(strings.ToLower(name))
	if words[0] == "claude" {
		// Old rows put the version before the family, e.g. 4.5 Sonnet.
		if strings.HasPrefix(words[1], "4.") {
			words[1], words[2] = words[2], words[1]
		}
		words[2] = strings.ReplaceAll(words[2], ".", "-")
	}
	return strings.Join(words, "-"), tier
}
