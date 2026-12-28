package pricing

import (
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"
)

var (
	glmModelID  = regexp.MustCompile(`^glm-(?:[0-9]+(?:\.[0-9]+)?|z[0-9]+)(?:-[a-z0-9]+)*$`)
	glmWindow   = regexp.MustCompile(`^[1-9][0-9]*[KM]$`)
	errGLMTable = errors.New("no supported GLM text price table")
)

// ParseBigModel reads the domestic CNY price tables.
func ParseBigModel(data []byte) ([]Rule, error) { return parseGLM(string(data), "CNY") }

// ParseZai reads the international USD price tables. A model ID alone
// does not determine which of the two endpoints' rates applies.
func ParseZai(data []byte) ([]Rule, error) {
	doc := string(data)
	if !strings.Contains(doc, "All prices are in USD.") {
		return nil, errGLMTable
	}
	return parseGLM(doc, "USD")
}

const (
	glmDomesticHeader = "模型名称|上下文|输入单价（元/百万 Tokens）|输出单价（元/百万 Tokens）|缓存存储（元/百万 Tokens/小时）|缓存命中（元/百万 Tokens）"
	glmGlobalHeader   = "Model|Input|Cached Input|Cached Input Storage|Output"
)

func parseGLM(doc, currency string) ([]Rule, error) {
	domestic := currency == "CNY"
	rules := map[string]Rule{}
	seen := map[string]bool{}
	var eligible, perMillion bool
	columns := 0
	for raw := range strings.SplitSeq(doc, "\n") {
		// Older models are in Markdown blockquotes under an accordion.
		line := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), ">"))
		if strings.HasPrefix(line, "#") {
			eligible = line == "### Latest Models" || line == "### Text Models"
			if domestic {
				eligible = line == "## 最新模型" || line == "### 文本模型"
			}
			columns, perMillion = 0, false
			continue
		}
		if !eligible {
			continue
		}
		if !strings.HasPrefix(line, "|") {
			columns = 0
			if strings.HasPrefix(line, "Prices per ") {
				perMillion = line == "Prices per 1M tokens."
			}
			continue
		}
		cells := quoteCells(line)
		if len(cells) == 0 {
			continue
		}
		if cells[0] == "模型名称" || cells[0] == "Model" {
			columns = 0
			header := strings.Join(cells, "|")
			if domestic && (header == glmDomesticHeader || header == glmDomesticHeader+"|输入模态") || !domestic && perMillion && header == glmGlobalHeader {
				columns = len(cells)
			}
			continue
		}
		model := strings.ToLower(cells[0])
		if columns == 0 || !glmModelID.MatchString(model) {
			continue
		}
		// Never select one row of an unsupported multi-band tariff, even if
		// another row for that same model looks like a flat rate.
		if seen[model] {
			delete(rules, model)
			continue
		}
		seen[model] = true
		if len(cells) != columns {
			continue
		}
		rates, ok := glmRates(cells, domestic)
		if ok {
			rules[model] = Rule{Model: model, Tier: "standard", Currency: currency, Base: rates}
		}
	}
	if len(rules) == 0 {
		return nil, errGLMTable
	}
	return sortedQuotes(slices.Collect(maps.Values(rules))), nil
}

// Storage is priced per hour, not per cache write. Accept only free or
// unavailable storage and leave the write rate unknown.
func glmRates(c []string, domestic bool) (Rates, bool) {
	var r Rates
	if domestic {
		// A bare context window describes capacity. Ranges such as "≥32K"
		// and joint input/output bands have no unambiguous flat rate.
		if !glmWindow.MatchString(c[1]) || len(c) == 7 && !strings.Contains(c[6], "文本") ||
			(c[4] != "限时免费" && c[4] != "免费") {
			return Rates{}, false
		}
		r.Input, r.Output = quoteAmount(c[2], "", ""), quoteAmount(c[3], "", "")
		if c[5] != "不支持" {
			r.Read = quoteAmount(c[5], "", "")
			if r.Read == 0 {
				return Rates{}, false
			}
		}
	} else {
		if c[3] != "Limited-time Free" && c[3] != "Free" && !(c[3] == "-" && c[2] == "-") {
			return Rates{}, false
		}
		usd := func(s string) float64 { return quoteAmount(strings.TrimPrefix(s, "\\"), "$", "") }
		r.Input, r.Output = usd(c[1]), usd(c[4])
		if c[2] != "-" {
			r.Read = usd(c[2])
			if r.Read == 0 {
				return Rates{}, false
			}
		}
	}
	return r, r.Input > 0 && r.Output > 0
}
