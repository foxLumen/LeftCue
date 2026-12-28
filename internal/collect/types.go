// Package collect normalizes read-only, local usage records.
package collect

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

// CallerLink contains only a hashed target session and a verified invocation window.
// It never carries a command line, response body, or raw thread identifier.
type CallerLink struct {
	Agent, SourceAgent, Session, Caller string
	StartedAt, EndedAt                  int64
}

type Source struct {
	CallerLinks []CallerLink
	// Retain completed receipts when a bounded caller history rotates.
	ReceiptsOnly bool
	// Agent is the stable collector key used to identify files.
	Agent string
	Files []string
	// Resolver fingerprints external caller evidence, never the file key.
	Resolver func(path string) string
	// Workspace maps a local journal's execution directory to the original
	// user directory, independently of the client and billing attribution.
	Workspace func(Event) string
	// External chat metadata can arrive after the journal stops growing.
	WorkspaceStamp func(path string) string
	Incremental    Incremental
	Parse          func(path string, r io.Reader, emit func(Event), report func(Quota)) error
}

// Input includes the cached part. Times are Unix seconds.
type Event struct {
	ID                                           string
	At                                           int64
	Agent, Provider, Model, Dir, Effort, Session string
	// SourceAgent preserves the original client when Agent groups clients by product.
	SourceAgent string `json:",omitempty"`
	// Caller and Bridge are independent of the executing Agent and billing Provider.
	Caller, Bridge                                 string
	Fast                                           *bool
	Input, Cached, Output, Unsplit, Users, Replies int64
	// Read and write counters are subsets of Input. An absent counter is
	// distinct from an explicit zero. ToolInput is outside the cacheable
	// prompt but included in Input. Reasoning is already included in Output.
	ReadKnown, WriteKnown                      bool
	CacheWrite, ToolInput, Reasoning, RawTotal int64
	// Some agents report ordinary input even when a cache field is absent.
	PlainKnown bool
	PlainInput int64
	// A zero duration is unavailable. GenerationMS only accompanies the
	// output of the timed request, never multi-request wall-clock time.
	TTFTms, GenerationMS int64
	Estimated            bool
	// GeminiBillingMarked also covers explicit but unsupported authentication modes.
	GeminiBillingMarked bool
	// The timestamp of the matched CLI invocation, only on fallback receipts.
	InvocationStart int64 `json:",omitempty"`
	// A native Pi journal has its own event identity. An independent digest
	// lets it supersede a no-session CLI receipt for the same response.
	PiResponseKey string `json:",omitempty"`
	// Only unknown Gemini prompts carry the hash of their first usage receipt.
	GeminiReceipt string `json:",omitempty"`
	// An explicit but unsupported service tier cannot use the standard price.
	UnpricedTier bool `json:",omitempty"`
	// A re-read Codex turn can correct older archived copies of the same
	// meter. Never infer a missing prompt from an unmarked receipt.
	CodexTurnMarked bool `json:",omitempty"`
}

// ProductAgent returns the product used for usage reporting.
func ProductAgent(name string) string {
	switch name {
	case "Antigravity CLI":
		return "Antigravity"
	case "Gemini CLI":
		return "Gemini"
	}
	return name
}

// NormalizeAgent also accepts legacy events whose Agent still names the client.
func (e *Event) NormalizeAgent() {
	product := ProductAgent(e.Agent)
	if e.SourceAgent == "" && (product != e.Agent || e.Agent == "Antigravity") {
		e.SourceAgent = e.Agent
	}
	e.Agent = product
}

type Quota struct {
	ProviderAccountID  string            `json:"providerAccountId,omitempty"`
	Suffix             string            `json:"suffix,omitempty"`
	ID                 string            `json:"id"`
	Email              string            `json:"email,omitempty"`
	DisplayName        string            `json:"displayName,omitempty"`
	ProfileSource      string            `json:"profileSource,omitempty"`
	ProfileAt          int64             `json:"profileAt,omitempty"`
	SubscriptionStatus string            `json:"subscriptionStatus,omitempty"`
	Provider           string            `json:"provider"`
	Tier               string            `json:"tier,omitempty"`
	TierAt             int64             `json:"tierAt,omitempty"`
	At                 int64             `json:"at"`
	Limits             []Limit           `json:"limits"`
	LimitsAt           int64             `json:"limitsAt,omitempty"`
	LimitsSource       string            `json:"limitsSource,omitempty"`
	Source             string            `json:"source,omitempty"`
	Credits            *float64          `json:"credits,omitempty"`
	CardCount          *int              `json:"cardCount,omitempty"`
	Cards              []ResetBatch      `json:"cards,omitempty"`
	Until              int64             `json:"until,omitempty"`
	Renewal            string            `json:"renewal,omitempty"`
	Subscription       *SubscriptionDate `json:"subscription,omitempty"`
	BillingBrand       string            `json:"billingBrand,omitempty"`
	Partial            bool              `json:"partial,omitempty"`
	Unidentified       bool              `json:"unidentified,omitempty"`
	Stale              bool              `json:"stale,omitempty"`
	Inactive           bool              `json:"inactive,omitempty"`
	Failed             bool              `json:"failed,omitempty"`
	Previous           []string          `json:"previous,omitempty"`
}

// Clock is a local wall time. A calendar date alone never implies midnight.
type SubscriptionDate struct {
	Cycle         string `json:"cycle,omitempty"`
	Manual        bool   `json:"manual,omitempty"`
	Clock         string `json:"clock,omitempty"`
	ClockVerified bool   `json:"clockVerified,omitempty"`
	Synced        bool   `json:"synced,omitempty"`
	Source        string `json:"source"`
	Tier          string `json:"tier"`
	Renewal       string `json:"renewal"`
	Date          string `json:"date"`
	At            int64  `json:"at"`
}

type ResetBatch struct {
	Count   int   `json:"count"`
	Expires int64 `json:"expires"`
}

type Limit struct {
	Name  string  `json:"name"`
	Left  float64 `json:"left"`
	Reset int64   `json:"reset"`
	// Absolute Unix milliseconds when reported, including an explicit .000.
	ResetAtMs int64 `json:"resetAtMs,omitempty"`
	// "minute" marks the start of the reported minute, not an observed second.
	ResetPrecision string `json:"resetPrecision,omitempty"`
	ResetDayUTC    string `json:"resetDayUTC,omitempty"`
	ResetManual    bool   `json:"resetManual,omitempty"`
}

func Hash(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		io.WriteString(h, p)
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

func FilesUnder(root string, match func(string) bool) []string {
	var paths []string
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if d.Type().IsRegular() && match(path) {
			paths = append(paths, path)
		}
		return nil
	})
	return paths
}

// Optional profile fields are projected only from explicit account metadata.
func ValidEmail(address string) bool {
	if address == "" {
		return true
	}
	if len(address) > 254 || strings.IndexFunc(address, unicode.IsControl) >= 0 {
		return false
	}
	a, err := mail.ParseAddress(address)
	return err == nil && a.Address == address && a.Name == ""
}
func ValidUsername(name string) bool {
	return utf8.RuneCountInString(name) <= 128 && strings.IndexFunc(name, unicode.IsControl) < 0
}
