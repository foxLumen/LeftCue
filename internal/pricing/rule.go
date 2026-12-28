// Package pricing interprets public token prices. The raw usage stays on the device.
package pricing

// Rates are in the provider's currency per million tokens.
// A missing (zero) cache rate is not a promise of free cache.
type Rates struct {
	Input  float64
	Read   float64
	Write  float64
	Output float64
}

// A Rule contains only billing terms. Timestamps and download metadata
// stay outside it, so a successful poll cannot itself create a price change.
type Rule struct {
	Model    string
	Tier     string // "standard", "fast" or "priority"
	Currency string // "USD" or "CNY"
	Base     Rates
	LongAt   int64 // inclusive prompt length, 0 when not applicable
	Long     Rates
	Peak     Rates // DeepSeek peak period, zero for a flat rate
}
