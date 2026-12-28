package pricing

import (
	"errors"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var (
	anthropicName     = regexp.MustCompile(`^Claude (Opus|Sonnet|Haiku|Fable|Mythos) ([1-9][0-9]*(?:\.[0-9]+)?)(?: \(for prompts (up to|over) ([1-9][0-9]{0,2}(?:,[0-9]{3})*) tokens\)| \(\[(?:limited availability|retired[^\]]*)\]\(https://[^ ]+\)\))?$`)
	anthropicNote     = regexp.MustCompile(`<sup>[0-9]+</sup>$`)
	errAnthropicRates = errors.New("invalid Claude text pricing")
)

// ParseAnthropic uses the published 5-minute cache-write price. Batch and
// cloud-specific tables in the same document are not standard API pricing.
func ParseAnthropic(data []byte) ([]Rule, error) {
	doc := "\n" + strings.ReplaceAll(string(data), "\r\n", "\n")
	header := []string{"Model", "Base input tokens", "5m cache writes", "1h cache writes", "Cache hits and refreshes", "Output tokens"}
	rows := anthropicTable(doc, "## Model pricing", header)
	if len(rows) == 0 {
		return nil, errAnthropicRates
	}
	base := map[string]Rule{}
	for _, row := range rows {
		id, band, at := anthropicModel(row[0])
		if id == "" {
			return nil, errAnthropicRates
		}
		var price [5]float64
		for i, s := range row[1:] {
			price[i] = quoteAmount(anthropicNote.ReplaceAllString(s, ""), "$", " / MTok")
			if price[i] <= 0 {
				return nil, errAnthropicRates
			}
		}
		r, exist := base[id]
		if exist && at != r.LongAt {
			return nil, errAnthropicRates
		}
		r.Model, r.Tier, r.Currency, r.LongAt = id, "standard", "USD", at
		target := &r.Base
		if band == "over" {
			target = &r.Long
		}
		if target.Input != 0 {
			return nil, errAnthropicRates
		}
		*target = Rates{Input: price[0], Write: price[1], Read: price[3], Output: price[4]}
		base[id] = r
	}
	rules := slices.Collect(maps.Values(base))
	for _, r := range rules {
		if r.Base.Input == 0 || r.LongAt != 0 && r.Long.Input == 0 {
			return nil, errAnthropicRates
		}
	}
	const fastTitle = "### Fast mode pricing"
	if !strings.Contains(doc, "\n"+fastTitle+"\n") {
		return sortedQuotes(rules), nil
	}
	rows = anthropicTable(doc, fastTitle, []string{"Model", "Input", "Output"})
	if len(rows) == 0 {
		return nil, errAnthropicRates
	}
	// Fast quotes list only input and output. The publisher explicitly
	// applies the same per-model cache multipliers to the fast input rate.
	seen := map[string]bool{}
	for _, row := range rows {
		id, _, at := anthropicModel(row[0])
		r, ok := base[id]
		input := quoteAmount(row[1], "$", " USD / MTok")
		output := quoteAmount(row[2], "$", " USD / MTok")
		if !ok || at != 0 || r.LongAt != 0 || seen[id] || input <= 0 || output <= 0 {
			return nil, errAnthropicRates
		}
		seen[id] = true
		scale := input / r.Base.Input
		r.Tier = "fast"
		r.Base = Rates{Input: input, Output: output, Write: r.Base.Write * scale, Read: r.Base.Read * scale}
		rules = append(rules, r)
	}
	return sortedQuotes(rules), nil
}

func anthropicModel(name string) (id, band string, at int64) {
	m := anthropicName.FindStringSubmatch(name)
	if m == nil {
		return "", "", 0
	}
	if m[3] != "" {
		n, err := strconv.ParseInt(strings.ReplaceAll(m[4], ",", ""), 10, 32)
		if err != nil {
			return "", "", 0
		}
		at = n + 1 // The higher rate applies only above the stated prompt length.
	}
	return "claude-" + strings.ToLower(m[1]) + "-" + strings.ReplaceAll(m[2], ".", "-"), m[3], at
}

func anthropicTable(doc, title string, header []string) [][]string {
	key := "\n" + title + "\n"
	if strings.Count(doc, key) != 1 {
		return nil
	}
	_, body, _ := strings.Cut(doc, key)
	body, _, _ = strings.Cut(body, "\n#")
	if title == "### Fast mode pricing" && !(strings.Contains(body, "[Prompt caching multipliers]") && strings.Contains(body, ") apply on top of fast mode prices.")) {
		return nil
	}
	var rows [][]string
	started := false
	for line := range strings.SplitSeq(body, "\n") {
		s := strings.TrimSpace(line)
		if !started && !strings.HasPrefix(s, "|") {
			continue
		}
		if s == "" {
			break
		}
		cells := quoteCells(s)
		if len(cells) != len(header) {
			return nil
		}
		if !started {
			if !slices.Equal(cells, header) {
				return nil
			}
			started = true
			continue
		}
		if len(rows) == 0 && strings.Trim(cells[0], "-:") == "" {
			continue
		}
		rows = append(rows, cells)
	}
	return rows
}
