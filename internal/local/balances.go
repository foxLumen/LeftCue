package local

import (
	"errors"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Wallet is a single billing account snapshot. Projects label the snapshot;
// they are not additional balances. The original manual amounts stay on Account.
type Wallet struct {
	Source        string          `json:"source"`
	Owner         string          `json:"owner"`
	EmailState    string          `json:"emailState,omitempty"`
	BrowserKey    string          `json:"browserKey,omitempty"`
	Synced        bool            `json:"synced,omitempty"`
	Direct        bool            `json:"direct,omitempty"`
	At            int64           `json:"at"`
	Projects      []string        `json:"projects,omitempty"`
	Balances      []WalletBalance `json:"balances"`
	ConfirmedZero bool            `json:"confirmedZero,omitempty"`
}

// Missing amounts must survive a round trip independently of an explicit zero.
type WalletBalance struct {
	Currency      string   `json:"currency"`
	Total         *float64 `json:"total,omitempty"`
	Paid          *float64 `json:"paid,omitempty"`
	Grant         *float64 `json:"grant,omitempty"`
	Available     *float64 `json:"available,omitempty"`
	Frozen        *float64 `json:"frozen,omitempty"`
	RechargeTotal *float64 `json:"rechargeTotal,omitempty"`
	GiftTotal     *float64 `json:"giftTotal,omitempty"`
	SpendTotal    *float64 `json:"spendTotal,omitempty"`
	PaidUntil     string   `json:"paidUntil,omitempty"`
	GrantUntil    string   `json:"grantUntil,omitempty"`
	NoGrants      bool     `json:"noGrants,omitempty"`
	DetailGrant   *float64 `json:"detailGrant,omitempty"`
}

var errWalletMismatch = errors.New("余额快照与原账号不匹配，请先清除原快照再重新导入")

// Check both directions against the previous revision as well as this PUT.
// Reordering or renaming a record is safe. Reassigning a wallet requires a
// separate removal first, even when both records are in the same request.
type walletLinks struct {
	byAccount map[string]string
	byOwner   map[string]walletAccountRef
	byBrowser map[string]string
}

type walletAccountRef struct {
	id, email string
}

func newWalletLinks() walletLinks {
	return walletLinks{byAccount: map[string]string{}, byOwner: map[string]walletAccountRef{}, byBrowser: map[string]string{}}
}

func (links walletLinks) link(a Account) bool {
	if a.Wallet == nil {
		return true
	}
	key := a.Wallet.Source + "/" + strings.ToLower(a.Wallet.Owner)
	if old, ok := links.byAccount[a.ID]; ok && old != key {
		return false
	}
	if old, ok := links.byOwner[key]; ok && (old.id != a.ID || old.email != "" && !strings.EqualFold(old.email, a.Email)) {
		return false
	}
	if a.Wallet.BrowserKey != "" {
		browser := a.Wallet.Source + "/" + a.Wallet.BrowserKey
		if old, ok := links.byBrowser[browser]; ok && old != a.ID {
			return false
		}
		links.byBrowser[browser] = a.ID
	}
	links.byAccount[a.ID], links.byOwner[key] = key, walletAccountRef{a.ID, a.Email}
	return true
}

// These fields are short local labels, not credentials or billing IDs.
var walletIdentifier = regexp.MustCompile(`(?i)^(sk-|AIza|bearer\s|[a-f0-9]{32,}|[0-9]{10,}$|[a-f0-9]{6}-[a-f0-9]{6}-[a-f0-9]{6}$)`)
var walletBrowserKey = regexp.MustCompile(`^[a-f0-9]{64}$`)

func walletLabel(label string) bool {
	return label != "" && strings.TrimSpace(label) == label && utf8.RuneCountInString(label) <= 64 &&
		strings.IndexFunc(label, unicode.IsControl) < 0 && !walletIdentifier.MatchString(label)
}

func (w Wallet) valid(provider string) bool {
	if w.Direct && ((w.Source != "deepseek" && w.Source != "bigmodel") || w.Synced) {
		return false
	}
	if w.EmailState != "" && (w.Source != "bigmodel" || w.EmailState != "unbound") {
		return false
	}
	if w.Synced && (w.BrowserKey == "" || w.ConfirmedZero) || w.BrowserKey != "" && !walletBrowserKey.MatchString(w.BrowserKey) {
		return false
	}
	if !walletLabel(w.Owner) || w.At <= 0 || w.At > 253402300799 || len(w.Balances) == 0 || len(w.Balances) > 2 {
		return false
	}
	switch w.Source {
	case "gemini":
		if provider != "Gemini" || len(w.Projects) > 100 {
			return false
		}
		seen := map[string]bool{}
		for _, project := range w.Projects {
			key := strings.ToLower(project)
			if !walletLabel(project) || seen[key] {
				return false
			}
			seen[key] = true
		}
	case "bigmodel":
		if provider != "智谱" || w.Projects != nil {
			return false
		}
	case "deepseek":
		if provider != "DeepSeek" || w.Projects != nil {
			return false
		}
	default:
		return false
	}
	// Existing records may expire between imports. A tag edit should not
	// invalidate the snapshot, so compare with its local observation day.
	day := time.Unix(w.At, 0).Format(time.DateOnly)
	currencies := map[string]bool{}
	allZero := true
	for _, b := range w.Balances {
		if (b.Available != nil || b.RechargeTotal != nil || b.GiftTotal != nil || b.SpendTotal != nil) && (!w.Direct || w.Source != "bigmodel") {
			return false
		}
		if w.Source == "bigmodel" && w.Direct && (b.Available == nil || b.Frozen == nil || b.Paid != nil || b.Grant != nil) {
			return false
		}
		if w.Source == "deepseek" && (w.Direct != (b.Total != nil) || w.Direct && b.Grant == nil) {
			return false
		}
		if currencies[b.Currency] || !b.valid(w.Source, day) {
			return false
		}
		currencies[b.Currency] = true
		for _, n := range []*float64{b.Total, b.Paid, b.Grant, b.Frozen, b.Available, b.DetailGrant, b.RechargeTotal, b.GiftTotal, b.SpendTotal} {
			if n == nil {
				continue
			}
			if *n < 0 || *n >= 1e9 || math.Round(*n*1e6)/1e6 != *n {
				return false
			}
			if *n != 0 {
				allZero = false
			}
		}
	}
	return w.ConfirmedZero == (w.Source == "bigmodel" && !w.Direct && allZero)
}

func validBalanceDate(date string, amount *float64, observedDay string) bool {
	if date == "" {
		return true
	}
	_, err := time.Parse(time.DateOnly, date)
	return amount != nil && err == nil && date >= observedDay
}

func (b WalletBalance) valid(source, day string) bool {
	if !validBalanceDate(b.PaidUntil, b.Paid, day) || !validBalanceDate(b.GrantUntil, b.Grant, day) {
		return false
	}
	switch source {
	case "deepseek":
		return (b.Currency == "CNY" || b.Currency == "USD") && b.Paid != nil && b.PaidUntil == "" &&
			b.Frozen == nil && b.DetailGrant == nil && (!b.NoGrants || b.Grant == nil)
	case "gemini":
		// The detail-page grant is a separate observation, never another
		// credit to add to the prepaid or available grant balance.
		return b.Currency == "USD" && b.Paid != nil && b.Total == nil && b.Frozen == nil && !b.NoGrants &&
			(b.DetailGrant == nil || b.Grant != nil)
	case "bigmodel":
		return b.Currency == "CNY" && b.Total != nil && b.PaidUntil == "" && b.DetailGrant == nil && !b.NoGrants
	}
	return false
}
