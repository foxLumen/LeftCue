package pricing

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	// Limit the parser to text families. Image, audio and live tables can
	// quote individual modality or per-minute prices in the same column.
	geminiName  = regexp.MustCompile(`\[\x60(gemini-(?:[0-9.]+-)?(?:argon|carbon|neon|helium|hydrogen|pro|flash)(?:-lite)?(?:-preview)?(?:-customtools)?)\x60\]`)
	geminiTier  = regexp.MustCompile(`(?m)^(Standard|Priority)\s*<table>`)
	geminiRow   = regexp.MustCompile(`(?s)<tr>(.*?)</tr>`)
	geminiCell  = regexp.MustCompile(`(?s)<t[hd]>\s*(.*?)\s*</t[hd]>`)
	geminiPrice = regexp.MustCompile(`^\$([0-9]+(?:\.[0-9]+)?)(?: \(text(?: / [a-z]+)*\))?(?:, prompts (<=|>) ([1-9][0-9]{0,4})k(?: tokens)?| (through|starting) ([A-Za-z]+ [0-9]+, [0-9]{4})\.)?$`)
	errGemini   = errors.New("unrecognized Gemini text pricing")
)

// ParseGemini reads the public Developer API rate tables. Priority prices
// are only applicable when the request is known to have used that tier.
func ParseGemini(data []byte) ([]Rule, error) {
	return parseGeminiAt(data, time.Now())
}

func parseGeminiAt(data []byte, now time.Time) ([]Rule, error) {
	doc := strings.ReplaceAll(string(data), "\r\n", "\n")
	seen := map[[2]string]bool{}
	var rules []Rule
	for _, section := range strings.Split("\n"+doc, "\n## ")[1:] {
		// The model links above the table list all variants sharing this price.
		_, intro, _ := strings.Cut(strings.TrimSpace(section), "\n")
		links, _, _ := strings.Cut(strings.TrimSpace(intro), "\n\n")
		names := geminiName.FindAllStringSubmatch(links, -1)
		if len(names) == 0 {
			continue
		}
		standard := false
		for _, ix := range geminiTier.FindAllStringSubmatchIndex(section, -1) {
			tier := "standard"
			if section[ix[2]:ix[3]] == "Priority" {
				tier = "fast"
			} else {
				standard = true
			}
			table, _, ok := strings.Cut(section[ix[1]:], "</table>")
			if !ok || strings.Contains(table, "<table>") {
				return nil, errGemini
			}
			r, err := geminiTable(table, now)
			if err != nil {
				return nil, err
			}
			r.Tier = tier
			for _, link := range names {
				r.Model = link[1]
				k := [2]string{r.Model, tier}
				if seen[k] {
					return nil, errGemini
				}
				seen[k] = true
				rules = append(rules, r)
			}
		}
		if !standard {
			return nil, errGemini
		}
	}
	if len(rules) == 0 {
		return nil, errGemini
	}
	return rules, nil
}

func geminiTable(table string, now time.Time) (Rule, error) {
	r := Rule{Currency: "USD"}
	flat := false
	for i, row := range geminiRow.FindAllStringSubmatch(table, -1) {
		cells := geminiCell.FindAllStringSubmatch(row[1], -1)
		if len(cells) != 3 {
			return Rule{}, errGemini
		}
		if i == 0 {
			if cells[0][1] != "Feature" || cells[2][1] != "Paid Tier, per 1M tokens in USD" {
				return Rule{}, errGemini
			}
			continue
		}
		var short, long *float64
		switch cells[0][1] {
		case "Input price", "Input price (text, image, video)":
			short, long = &r.Base.Input, &r.Long.Input
		case "Output price", "Output price (including thinking tokens)":
			short, long = &r.Base.Output, &r.Long.Output
		case "Context caching price":
			short, long = &r.Base.Read, &r.Long.Read
		default:
			continue
		}
		// An extra dollar amount in the same cell can describe audio,
		// storage, a higher context bracket or a future price change.
		for line := range strings.SplitSeq(cells[2][1], "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasSuffix(line, " (audio)") || strings.Contains(line, "(storage price)") || strings.HasPrefix(line, "Implicit caching only") {
				continue
			}
			m := geminiPrice.FindStringSubmatch(line)
			if m == nil {
				return Rule{}, errGemini
			}
			if m[4] != "" {
				date, err := time.Parse("January 2, 2006", m[5])
				if err != nil {
					return Rule{}, errGemini
				}
				if (now.Format(time.DateOnly) > date.Format(time.DateOnly) && m[4] == "through") ||
					(now.Format(time.DateOnly) < date.Format(time.DateOnly) && m[4] == "starting") {
					continue
				}
			}
			dst := short
			if m[2] == "" {
				flat = true
			} else {
				limit, _ := strconv.ParseInt(m[3], 10, 64)
				threshold := 1000*limit + 1
				if r.LongAt != 0 && r.LongAt != threshold {
					return Rule{}, errGemini
				}
				r.LongAt = threshold
				if m[2] == ">" {
					dst = long
				}
			}
			n, err := strconv.ParseFloat(m[1], 64)
			if err != nil || n <= 0 || *dst != 0 {
				return Rule{}, errGemini
			}
			*dst = n
		}
	}
	complete := func(r Rates) bool { return r.Input > 0 && r.Output > 0 && r.Read > 0 }
	if !complete(r.Base) || r.LongAt != 0 && (flat || !complete(r.Long)) {
		return Rule{}, errGemini
	}
	return r, nil
}
