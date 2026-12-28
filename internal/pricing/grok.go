package pricing

import (
	"cmp"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var (
	grokTextID    = regexp.MustCompile(`^grok-[a-z0-9][a-z0-9.-]*$`)
	grokFastTitle = regexp.MustCompile(`^## Grok ([0-9]+(?:\.[0-9]+)?) Fast pricing \(Grok Build only\)$`)
	grokPrompt    = regexp.MustCompile(`^(<|≥)\s*([1-9][0-9]{0,8})([kKM]?)$`)
	grokPriority  = regexp.MustCompile(`^\*\*([0-9]+(?:\.[0-9]+)?)x\*\* standard rates$`)
	errGrokRates  = errors.New("invalid Grok text price table")
	quoteDecimal  = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+)?$`)
)

// These price tables have simple pipe-delimited cells. Fail closed if a
// price gains a different currency, unit, annotation or numeric format.
func quoteCells(line string) []string {
	if len(line) < 2 || line[0] != '|' || line[len(line)-1] != '|' {
		return nil
	}
	cells := strings.Split(line[1:len(line)-1], "|")
	for i := range cells {
		cells[i] = strings.Join(strings.Fields(cells[i]), " ")
	}
	return cells
}

func quoteAmount(s, prefix, suffix string) float64 {
	s, ok := strings.CutPrefix(s, prefix)
	if !ok {
		return 0
	}
	s, ok = strings.CutSuffix(s, suffix)
	if !ok || !quoteDecimal.MatchString(s) {
		return 0
	}
	n, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return n
}

func sortedQuotes(rules []Rule) []Rule {
	slices.SortFunc(rules, func(a, b Rule) int { return cmp.Or(strings.Compare(a.Model, b.Model), strings.Compare(a.Tier, b.Tier)) })
	return rules
}

// ParseGrok reads the text table and the two distinct acceleration terms.
// Build Fast has its own price table. API Priority scales standard rates
// only when the serving tier is confirmed by the response.
func ParseGrok(data []byte) ([]Rule, error) {
	lines := strings.Split(string(data), "\n")
	var rules []Rule
	var priority float64
	seen := map[string]bool{}
	for i, raw := range lines {
		title := strings.TrimSpace(raw)
		if title == "## Priority processing pricing" {
			if priority != 0 {
				return nil, errGrokRates
			}
			priority = grokPriorityMultiplier(lines[i+1:])
			if priority <= 1 {
				return nil, errGrokRates
			}
			continue
		}
		model := ""
		if match := grokFastTitle.FindStringSubmatch(title); match != nil {
			model = "grok-" + match[1]
		} else if title != "### Text API Pricing" {
			continue
		}
		if seen[title] {
			return nil, errGrokRates
		}
		seen[title] = true
		batch, err := grokRateTable(lines[i+1:], model)
		if err != nil {
			return nil, err
		}
		rules = append(rules, batch...)
	}
	if !seen["### Text API Pricing"] {
		return nil, errGrokRates
	}
	if priority > 1 {
		scale := func(r Rates) Rates {
			return Rates{Input: r.Input * priority, Read: r.Read * priority, Output: r.Output * priority}
		}
		for _, r := range rules {
			if r.Tier == "standard" {
				r.Tier = "priority"
				r.Base, r.Long = scale(r.Base), scale(r.Long)
				rules = append(rules, r)
			}
		}
	}
	return sortedQuotes(rules), nil
}

func grokPriorityMultiplier(lines []string) float64 {
	var factor string
	header := false
	for _, raw := range lines {
		s := strings.TrimSpace(raw)
		if strings.HasPrefix(s, "#") {
			break
		}
		c := quoteCells(s)
		if slices.Equal(c, []string{"", "Standard", "Priority"}) {
			header = true
		}
		if header && len(c) == 3 && c[0] == "Token pricing" && c[1] == "Standard rates" {
			m := grokPriority.FindStringSubmatch(c[2])
			if m == nil || factor != "" {
				return 0
			}
			factor = m[1]
		}
		if factor != "" && strings.Contains(s, "The "+factor+"x multiplier applies to all token types") {
			return quoteAmount(factor, "", "")
		}
	}
	return 0
}

func grokRateTable(lines []string, fastModel string) ([]Rule, error) {
	tier, unit := "standard", ""
	header := []string{"Model", "Context", "Input / 1M tokens", "Cached input / 1M tokens", "Output / 1M tokens"}
	if fastModel != "" {
		tier, unit = "fast", " / 1M"
		header = []string{"Prompt tokens", "Input", "Cached input", "Output"}
	}
	byModel := map[string]Rule{}
	started := false
	for _, raw := range lines {
		s := strings.TrimSpace(raw)
		if strings.HasPrefix(s, "#") || (started && s == "") {
			break
		}
		if !started && !strings.HasPrefix(s, "|") {
			continue
		}
		c := quoteCells(s)
		if len(c) != len(header) {
			return nil, errGrokRates
		}
		if !started {
			if !slices.Equal(header, c) {
				return nil, errGrokRates
			}
			started = true
			continue
		}
		if strings.Trim(c[0], "-:") == "" && strings.HasPrefix(c[0], "-") {
			continue
		}
		model, prompt := fastModel, strings.TrimPrefix(c[0], "\\")
		if model == "" {
			var split bool
			model, prompt, split = strings.Cut(c[0], " (")
			if split {
				var ok bool
				prompt, ok = strings.CutSuffix(prompt, " prompt tokens)")
				if !ok {
					return nil, errGrokRates
				}
			}
			if !grokTextID.MatchString(model) {
				return nil, errGrokRates
			}
		}
		r := byModel[model]
		r.Model, r.Tier, r.Currency = model, tier, "USD"
		to := grokPriceBand(&r, prompt)
		if to == nil || to.Input != 0 {
			return nil, errGrokRates
		}
		c = c[len(c)-3:]
		to.Input = quoteAmount(c[0], "$", unit)
		to.Read = quoteAmount(c[1], "$", unit)
		to.Output = quoteAmount(c[2], "$", unit)
		if to.Input == 0 || to.Read == 0 || to.Output == 0 {
			return nil, errGrokRates
		}
		byModel[model] = r
	}
	if len(byModel) == 0 {
		return nil, errGrokRates
	}
	for _, r := range byModel {
		if r.Base.Input == 0 || (r.LongAt != 0 && r.Long.Input == 0) {
			return nil, errGrokRates
		}
	}
	return slices.Collect(maps.Values(byModel)), nil
}

// The two rows at the same prompt threshold may be in either order.
// An unsplit price must stand alone.
func grokPriceBand(r *Rule, prompt string) *Rates {
	if prompt == "" {
		if r.LongAt != 0 || r.Tier == "fast" {
			return nil
		}
		return &r.Base
	}
	m := grokPrompt.FindStringSubmatch(prompt)
	if m == nil {
		return nil
	}
	at, _ := strconv.ParseInt(m[2], 10, 64)
	switch m[3] {
	case "k", "K":
		at *= 1000
	case "M":
		at *= 1000000
	}
	if (r.LongAt != 0 && r.LongAt != at) || (r.LongAt == 0 && r.Base.Input > 0) {
		return nil
	}
	r.LongAt = at
	if m[1] == "≥" {
		return &r.Long
	}
	return &r.Base
}
