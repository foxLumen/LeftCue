package pricing

import (
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"
)

var (
	deepSeekID       = regexp.MustCompile(`^deepseek-[a-z0-9][a-z0-9.-]*$`)
	deepSeekNote     = regexp.MustCompile(`\([0-9]+\)$`)
	errDeepSeekRates = errors.New("invalid DeepSeek text price table")
)

// ParseDeepSeek accepts the official CNY per-million text matrix. Each
// column must supply both periods and all three token rates.
func ParseDeepSeek(data []byte) ([]Rule, error) {
	// Model versioning also depends on the time windows. Reject schedule
	// changes until a new rule is implemented, keeping old estimates intact.
	if !strings.Contains(string(data), "北京时间周一至周五（不含中国法定节假日）9:00 - 12:00、14:00 - 18:00 为高峰时段") {
		return nil, errDeepSeekRates
	}
	rules := map[string]Rule{}
	var models []string
	var aliases, inTable bool
	for raw := range strings.SplitSeq(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if strings.Contains(line, "`deepseek-flash`") &&
			strings.Contains(line, "旧模型名 `deepseek-v4-flash`、`deepseek-v4-flash-vision-exp` 仍可调用") &&
			strings.Contains(line, "按 Flash 价格计费") {
			aliases = true
		}
		c := quoteCells(line)
		if len(c) < 3 {
			inTable = false
			continue
		}
		if c[0] == "模型" && c[1] == "模型" && c[2] == "模型" {
			if len(rules) > 0 || len(c) == 3 {
				return nil, errDeepSeekRates
			}
			inTable = true
			for _, id := range c[3:] {
				id = deepSeekNote.ReplaceAllString(id, "")
				if !deepSeekID.MatchString(id) || rules[id].Model != "" {
					return nil, errDeepSeekRates
				}
				models = append(models, id)
				rules[id] = Rule{Model: id, Currency: "CNY", Tier: "standard"}
			}
			continue
		}
		if !inTable || deepSeekNote.ReplaceAllString(c[0], "") != "价格" {
			continue
		}
		if len(c) != 3+len(models) || (c[2] != "高峰时段" && c[2] != "空闲时段") {
			return nil, errDeepSeekRates
		}
		kind := strings.ReplaceAll(c[1], " ", "")
		for i, id := range models {
			r := rules[id]
			rates := &r.Base
			if c[2] == "高峰时段" {
				rates = &r.Peak
			}
			var target *float64
			switch kind {
			case "百万tokens输入/（缓存命中）":
				target = &rates.Read
			case "百万tokens输入/（缓存未命中）":
				target = &rates.Input
			case "百万tokens输出":
				target = &rates.Output
			default:
				return nil, errDeepSeekRates
			}
			if *target != 0 {
				return nil, errDeepSeekRates
			}
			*target = quoteAmount(c[i+3], "", "元")
			if *target == 0 {
				return nil, errDeepSeekRates
			}
			rules[id] = r
		}
	}
	if len(rules) == 0 {
		return nil, errDeepSeekRates
	}
	for _, r := range rules {
		for _, rates := range []Rates{r.Base, r.Peak} {
			if rates.Input == 0 || rates.Read == 0 || rates.Output == 0 {
				return nil, errDeepSeekRates
			}
		}
	}
	// Only expand the legacy IDs while explicitly confirmed in the footnote.
	if r, ok := rules["deepseek-flash"]; ok && aliases {
		for _, id := range []string{"deepseek-v4-flash", "deepseek-v4-flash-vision-exp"} {
			if _, present := rules[id]; present {
				continue
			}
			r.Model = id
			rules[id] = r
		}
	}
	return sortedQuotes(slices.Collect(maps.Values(rules))), nil
}
