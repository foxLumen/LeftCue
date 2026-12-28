package pricing

import (
	"errors"
	"regexp"
	"strings"
)

var openAIModel = regexp.MustCompile(`^(?:gpt-[a-z0-9.-]+|o[0-9][a-z0-9.-]*|chat-latest)(?: \(<272K context length\))?$`)

// ParseOpenAI reads the text tables and the ordinary Codex/ChatGPT rows in
// the specialized section. Different speeds have independently published rates.
func ParseOpenAI(data []byte) ([]Rule, error) {
	invalid := errors.New("unrecognized OpenAI text pricing")
	doc := string(data)
	if !strings.Contains(doc, "Prices per 1M tokens.") {
		return nil, invalid
	}
	seen := make(map[[2]string]bool)
	var rules []Rule
	var previous, tier string
	var cols int
	var grouped, hasStandard bool
	for line := range strings.SplitSeq(doc, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			cols = 0
			continue
		}
		if strings.HasPrefix(line, "#") || strings.HasPrefix(line, "<a id=") {
			tier, cols, grouped = "", 0, false
			switch line {
			case "### Standard pricing data":
				tier = "standard"
			case "### Fast pricing data":
				tier = "fast"
			case "### Grouped Pricing Table data":
				if previous == "Standard" || previous == "Fast" {
					tier, grouped = strings.ToLower(previous), true
				}
			}
		}
		previous = line
		if tier == "" || !strings.HasPrefix(line, "|") {
			continue
		}
		cells := quoteCells(line)
		if len(cells) == 0 {
			return nil, invalid
		}
		if cols == 0 {
			// The image section also has a grouped Standard table.
			if grouped && cells[0] != "Category" {
				tier = ""
				continue
			}
			switch strings.Join(cells, "|") {
			case "Model|Input|Output|Cached input":
				if grouped {
					return nil, invalid
				}
			case "Model|Short context input|Short context output|Short context cached input|Short context 30m write|Short context 12h write|Long context input|Long context output|Long context cached input|Long context 30m write|Long context 12h write":
				if grouped || !strings.Contains(doc, "up to 272,000 input tokens") {
					return nil, invalid
				}
			case "Category|Model|Input|Output|Cached input", "Category|Model|Input|Output|Cached input|30m write|12h write":
				if !grouped {
					return nil, invalid
				}
			default:
				return nil, invalid
			}
			cols = len(cells)
			continue
		}
		if len(cells) != cols {
			return nil, invalid
		}
		if cells[0] == "---" {
			continue
		}
		if grouped {
			if cells[0] != "Codex" && cells[0] != "ChatGPT" && cells[0] != "Search" {
				continue
			}
			cells = cells[1:]
		}
		if !openAIModel.MatchString(cells[0]) {
			return nil, invalid
		}
		r := Rule{Model: strings.TrimSuffix(cells[0], " (<272K context length)"), Tier: tier, Currency: "USD"}
		fields := cells[1:]
		if len(fields) == 10 {
			// A dash-only long block means the tier has no published long price.
			r.LongAt = 272001
			var ok bool
			if r.Long, ok = openAIRates(fields[5:]); !ok {
				return nil, invalid
			}
			fields = fields[:5]
		}
		var ok bool
		r.Base, ok = openAIRates(fields)
		key := [2]string{r.Model, tier}
		if !ok || r.Base.Input == 0 || seen[key] {
			return nil, invalid
		}
		seen[key] = true
		hasStandard = hasStandard || tier == "standard"
		rules = append(rules, r)
	}
	if !hasStandard {
		return nil, invalid
	}
	return rules, nil
}

func openAIRates(cells []string) (Rates, bool) {
	var p [5]float64
	for i, s := range cells {
		if s == "-" {
			continue
		}
		p[i] = quoteAmount(s, "$", "")
		if p[i] <= 0 {
			return Rates{}, false
		}
	}
	// Where the log omits cache TTL, prefer the short (30-minute) write.
	r := Rates{Input: p[0], Output: p[1], Read: p[2], Write: p[3]}
	return r, p == [5]float64{} || r.Input > 0 && r.Output > 0
}
