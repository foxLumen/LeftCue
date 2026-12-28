package pricing

import (
	"math"
	"sort"
	"time"
)

// Book is a read-only projection of the same SQLite snapshot as the token rows.
// Load each series in ascending order. No per-event price is persisted.
type Book struct {
	FallbackFX float64
	rules      map[key][]version
	fx         []exchange
}
type key struct{ source, model, tier string }
type version struct {
	at   int64
	rule Rule
}
type exchange struct {
	day   int
	value float64
}

func NewBook() *Book { return &Book{rules: make(map[key][]version)} }
func (b *Book) Add(source string, at int64, r Rule) {
	k := key{source, r.Model, r.Tier}
	b.rules[k] = append(b.rules[k], version{at, r})
}
func (b *Book) AddFX(day int, cnyPerUSD float64) { b.fx = append(b.fx, exchange{day, cnyPerUSD}) }

type Estimate struct {
	LocalReference    int64   `json:"localReference,omitempty"`
	ReviewReference   int64   `json:"reviewReference,omitempty"`
	ComposerReference int64   `json:"composerReference,omitempty"`
	CostCNY           float64 `json:"costCny,omitempty"`
	CostUSD           float64 `json:"costUsd,omitempty"`
	PricedCNY         int64   `json:"pricedCny,omitempty"`
	PricedUSD         int64   `json:"pricedUsd,omitempty"`
	PricedTokensCNY   int64   `json:"pricedTokensCny,omitempty"`
	PricedTokensUSD   int64   `json:"pricedTokensUsd,omitempty"`
	Blended           int64   `json:"blended,omitempty"`
	Inferred          int64   `json:"inferred,omitempty"`
	FXCNY             int64   `json:"fxCny,omitempty"`
	FXUSD             int64   `json:"fxUsd,omitempty"`
}

// Request is the transient projection [unix seconds, input, cache read,
// cache write, output]. Input includes both cache counters. -1 means no read meter.
type Request [5]int64

var beijing = time.FixedZone("CST", 8*3600)

func peakTime(at int64) (peak, approx bool) {
	t := time.Unix(at, 0).In(beijing)
	if t.Weekday() == time.Sunday || t.Weekday() == time.Saturday || !(t.Hour() >= 9 && t.Hour() < 12 || t.Hour() >= 14 && t.Hour() < 18) {
		return false, false
	}
	// DeepSeek introduced these rates in August 2026. Until a holiday
	// calendar is verified, identify the weekday approximation in the UI.
	if t.Year() != 2026 {
		return true, true
	}
	d := int(t.Month())*100 + t.Day()
	return !(d <= 103 || d >= 215 && d <= 223 || d >= 404 && d <= 406 || d >= 501 && d <= 505 || d >= 619 && d <= 621 || d >= 925 && d <= 927 || d >= 1001 && d <= 1007), false
}

func (r Rule) ratesFor(input int64) Rates {
	if r.LongAt > 0 && input >= r.LongAt {
		return r.Long
	}
	return r.Base
}

// Charge applies thresholds to a single request, before across-request sums.
// Use the latest available price only before the first known version.
func (b *Book) Charge(sum *Estimate, provider, model string, fast bool, q Request) {
	at, input, read, write, output := q[0], q[1], q[2], q[3], q[4]
	if input < 0 || write < 0 || output < 0 || read < -1 || write > input || read > input-write || input+output <= 0 {
		return
	}
	k := lookupKey(provider, model, fast, at)
	ref := b.referenceKey(provider, k, at)
	r, approx, blended := b.resolve(provider, ref, at, input)
	rates := r.ratesFor(input)
	if r.Peak.Input > 0 {
		peak, guess := peakTime(at)
		if peak {
			rates = r.Peak
		}
		approx = approx || guess
	}
	if rates.Input <= 0 || rates.Output <= 0 || read > 0 && rates.Read <= 0 || write > 0 && rates.Write <= 0 {
		return
	}
	if read < 0 {
		read = 0
		approx = approx || input > 0
	}
	// Published cache-write prices use the short retention tier when
	// the client didn't include a retention period.
	approx = approx || write > 0
	cost := (float64(input-read-write)*rates.Input + float64(read)*rates.Read + float64(write)*rates.Write + float64(output)*rates.Output) / 1e6
	if cost <= 0 || math.IsNaN(cost) || math.IsInf(cost, 0) {
		return
	}
	day := int(at / 86400)
	f := sort.Search(len(b.fx), func(i int) bool { return b.fx[i].day > day })
	rate := 0.
	approxFX := false
	if f > 0 {
		rate = b.fx[f-1].value
		if day-b.fx[f-1].day > 7 {
			approxFX = true
		}
	}
	if rate == 0 && b.FallbackFX > 0 {
		rate = b.FallbackFX
		approxFX = true
	}
	if r.Currency == "USD" {
		sum.CostUSD += cost
		sum.PricedUSD++
		sum.PricedTokensUSD += input + output
		if rate > 0 {
			if approxFX {
				sum.FXCNY++
			}
			sum.CostCNY += cost * rate
			sum.PricedCNY++
			sum.PricedTokensCNY += input + output
		}
	} else if r.Currency == "CNY" {
		sum.CostCNY += cost
		sum.PricedCNY++
		sum.PricedTokensCNY += input + output
		if rate > 0 {
			if approxFX {
				sum.FXUSD++
			}
			sum.CostUSD += cost / rate
			sum.PricedUSD++
			sum.PricedTokensUSD += input + output
		}
	}
	switch {
	case provider == "DGX 本地":
		sum.LocalReference++
		approx = true
	case ref.source == "composer-history":
		sum.ComposerReference++
		approx = true
	case ref.model != k.model:
		sum.ReviewReference++
		approx = true
	}
	if blended {
		sum.Blended++
	}
	if approx {
		sum.Inferred++
	}
}
