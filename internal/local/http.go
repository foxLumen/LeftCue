package local

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"

	"regexp"
	"strings"
	"time"

	"unicode/utf8"

	"leftcue/internal/collect"
)

type Batch struct {
	Count   int   `json:"count"`
	Expires int64 `json:"expires"`
}
type Account struct {
	ProviderAccountID string          `json:"providerAccountId,omitempty"`
	Cycle             string          `json:"cycle,omitempty"`
	ID                string          `json:"id"`
	Email             string          `json:"email,omitempty"`
	LinkedID          string          `json:"linkedId,omitempty"`
	Credits           *float64        `json:"credits,omitempty"`
	CardCount         *int            `json:"cardCount,omitempty"`
	Provider          string          `json:"provider"`
	Alias             string          `json:"alias"`
	Tag               string          `json:"tag"`
	Type              string          `json:"type"`
	Tier              string          `json:"tier"`
	Renewal           string          `json:"renewal"`
	Until             int64           `json:"until"`
	UntilDay          string          `json:"untilDay,omitempty"`
	Limits            []collect.Limit `json:"limits"`
	Cards             []Batch         `json:"cards"`
	Currency          string          `json:"currency"`
	Balance           *float64        `json:"balance"`
	Spent             *float64        `json:"spent"`
	Wallet            *Wallet         `json:"wallet,omitempty"`
	Updated           int64           `json:"updated"`
}
type Preferences struct {
	Revision int64     `json:"revision"`
	Accounts []Account `json:"accounts"`
}

var errDeepSeekSubscription = errors.New("DeepSeek 目前仅支持 API 账号")

func deepSeekSubscription(a Account) bool {
	return a.Type == "subscription" && strings.EqualFold(strings.TrimSpace(a.Provider), "DeepSeek")
}

var accountID = regexp.MustCompile("^[a-zA-Z0-9_.:-]{1,96}$")
var detectedID = regexp.MustCompile("^(codex|agy|cursor)-[a-f0-9]{32}$")

func (p Preferences) valid() bool {
	if p.Accounts == nil || len(p.Accounts) > 300 {
		return false
	}
	ids := map[string]bool{}
	links := map[string]bool{}
	wallets := newWalletLinks()
	for _, a := range p.Accounts {
		if !accountID.MatchString(a.ID) || ids[a.ID] || strings.TrimSpace(a.Provider) == "" || len(a.Cards) > 100 || len(a.Limits) > 24 {
			return false
		}
		ids[a.ID] = true
		if a.Wallet != nil && (a.Type != "api" || !a.Wallet.valid(a.Provider) || !wallets.link(a)) {
			return false
		}
		if !collect.ValidEmail(a.Email) || !collect.ValidProviderAccountID(a.ProviderAccountID) {
			return false
		}
		if a.Cycle != "" && (a.Type != "subscription" || a.Renewal != "auto" || (a.Cycle != "monthly" && a.Cycle != "yearly")) {
			return false
		}
		if a.LinkedID != "" {
			if !detectedID.MatchString(a.LinkedID) || links[a.LinkedID] || a.Type != "subscription" ||
				(strings.HasPrefix(a.LinkedID, "codex-") && a.Provider != "ChatGPT") ||
				(strings.HasPrefix(a.LinkedID, "cursor-") && a.Provider != "Cursor") ||
				(strings.HasPrefix(a.LinkedID, "agy-") && a.Provider != "Google") {
				return false
			}
			links[a.LinkedID] = true
		}
		if a.Credits != nil && (*a.Credits < 0 || *a.Credits > 1e12 || a.Provider != "Google" || a.Type != "subscription") ||
			a.CardCount != nil && (*a.CardCount < 0 || *a.CardCount > 100000 || a.Type != "subscription") {
			return false
		}
		for _, name := range []string{a.Tag, a.Provider, a.Tier, a.Alias} {
			if utf8.RuneCountInString(name) > 64 || strings.ContainsAny(name, "\n\r\x00") {
				return false
			}
		}
		if a.Type == "api" {
			if len(a.Cards)+len(a.Limits) > 0 || a.Currency != "CNY" && a.Currency != "USD" && a.Currency != "EUR" {
				return false
			}
		} else if a.Type != "subscription" || a.Renewal != "" && a.Renewal != "auto" && a.Renewal != "end" {
			return false
		}
		// A calendar day alone says nothing about the time or time zone.
		if a.UntilDay != "" {
			_, err := time.Parse(time.DateOnly, a.UntilDay)
			if err != nil || !strings.HasPrefix(a.UntilDay, "20") || a.Type != "subscription" || a.Until != 0 {
				return false
			}
		}
		for _, b := range a.Cards {
			if b.Count <= 0 || b.Count > 100000 || b.Expires <= 0 {
				return false
			}
		}
		for _, l := range a.Limits {
			if l.Left < 0 || l.Left > 100 || strings.TrimSpace(l.Name) == "" || len(l.Name) > 90 || l.Reset < 0 ||
				l.ResetDayUTC != "" || l.ResetManual || l.ResetPrecision != "" || l.ResetAtMs != 0 {
				return false
			}
		}
	}
	for link := range links {
		if ids[link] {
			return false
		}
	}
	return true
}
func (s *Store) preferences(ctx context.Context) (Preferences, error) {
	var p Preferences
	var raw string
	if err := s.accountReader.QueryRowContext(ctx, "SELECT revision,payload FROM preferences WHERE id=1").Scan(&p.Revision, &raw); err != nil {
		return p, err
	}
	if err := json.Unmarshal([]byte(raw), &p.Accounts); err != nil {
		return Preferences{}, err
	}
	for i := range p.Accounts {
		a := &p.Accounts[i]
		if err := s.openIdentity("preference", a.ID, &a.Email, &a.ProviderAccountID); err != nil {
			return Preferences{}, err
		}
	}
	return p, nil
}

// The retired manual username belongs only to the original local record.
// Keep it off the wire in both directions, including after sorting or editing.
// The revision check on UPDATE prevents a concurrent edit from being overwritten.
func (s *Store) preferencePayload(ctx context.Context, p Preferences) ([]byte, error) {
	if err := s.accountCipher.checkKey(); err != nil {
		return nil, err
	}
	type storedAccount struct {
		Account
		LegacyName json.RawMessage `json:"username,omitempty"`
	}
	var raw []byte
	if err := s.db.QueryRowContext(ctx, "SELECT payload FROM preferences WHERE id=1 AND revision=?", p.Revision).Scan(&raw); err != nil {
		return nil, err
	}
	var old []storedAccount
	if err := json.Unmarshal(raw, &old); err != nil {
		return nil, err
	}
	names := make(map[string]json.RawMessage)
	legacyDeepSeek := make(map[string]bool)
	wallets := newWalletLinks()
	for _, a := range old {
		if err := s.openIdentity("preference", a.ID, &a.Email, &a.ProviderAccountID); err != nil {
			return nil, err
		}
		if !wallets.link(a.Account) {
			return nil, errWalletMismatch
		}
		if deepSeekSubscription(a.Account) {
			legacyDeepSeek[a.ID] = true
		}
		if a.LegacyName != nil {
			names[a.ID] = a.LegacyName
		}
	}
	next := make([]storedAccount, len(p.Accounts))
	for i, a := range p.Accounts {
		// Let users keep or remove an older manual record while editing other accounts.
		if deepSeekSubscription(a) && !legacyDeepSeek[a.ID] {
			return nil, errDeepSeekSubscription
		}
		if !wallets.link(a) {
			return nil, errWalletMismatch
		}
		s.sealIdentity("preference", a.ID, &a.Email, &a.ProviderAccountID)
		next[i] = storedAccount{Account: a, LegacyName: names[a.ID]}
	}
	return json.Marshal(next)
}

// Reject unexpected, repeated, null or non-string fields in control messages.
func decodeStringFields(r io.Reader, fields map[string]*string) int {
	count := len(fields)
	d := json.NewDecoder(r)
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return -1
	}
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		if err != nil || !ok || fields[name] == nil {
			return -1
		}
		value, err := d.Token()
		text, ok := value.(string)
		if err != nil || !ok {
			return -1
		}
		*fields[name] = text
		delete(fields, name)
	}
	if token, err := d.Token(); err != nil || token != json.Delim('}') || d.Decode(&struct{}{}) != io.EOF {
		return -1
	}
	return count - len(fields)
}

func reply(w http.ResponseWriter, v any, err error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if err != nil {
		http.Error(w, "读取本地统计失败", 500)
		return
	}
	json.NewEncoder(w).Encode(v)
}
func (s *Store) writeAccounts(w http.ResponseWriter, r *http.Request) {
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media != "application/json" {
		http.Error(w, "需要 JSON", 415)
		return
	}
	var p Preferences
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10))
	d.DisallowUnknownFields()
	if d.Decode(&p) != nil || !errors.Is(d.Decode(&struct{}{}), io.EOF) || !p.valid() {
		http.Error(w, "请检查账号、额度和有效期", 400)
		return
	}
	const conflict = "账号已在其他页面更新，请刷新后再编辑"
	if err := s.validWalletEdits(r.Context(), p); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, conflict, http.StatusConflict)
		} else {
			http.Error(w, "请检查浏览器账号关联", http.StatusBadRequest)
		}
		return
	}
	body, err := s.preferencePayload(r.Context(), p)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, conflict, http.StatusConflict)
		return
	}
	if errors.Is(err, errWalletMismatch) || errors.Is(err, errDeepSeekSubscription) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err != nil {
		http.Error(w, "保存失败", 500)
		return
	}
	res, err := s.db.ExecContext(r.Context(), "UPDATE preferences SET revision=revision+1,payload=? WHERE id=1 AND revision=?", string(body), p.Revision)
	if err != nil {
		http.Error(w, "保存失败", 500)
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		http.Error(w, conflict, http.StatusConflict)
		return
	}
	p.Revision++
	reply(w, p, nil)
}
func (s *Store) snapshot(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	status := s.Status()
	usage, err := s.usage(ctx)
	if err != nil {
		reply(w, nil, err)
		return
	}
	quotas, err := s.Quotas(ctx)
	if err != nil {
		reply(w, nil, err)
		return
	}
	switches := usage.key.switches
	p, err := s.preferences(ctx)
	s.mu.Lock()
	catalog := append([]collect.ModelSpec{}, s.catalog...)
	s.mu.Unlock()
	now := time.Now().Unix()
	// The client catalog describes current capabilities. Historical routes
	// retain their observed configurations independently through rows.
	if switchAt, ok := cursorCutoff(switches.At); ok && switchAt.Valid {
		provider := "Cursor 订阅"
		if now >= switchAt.Int64 {
			provider = "Grok 订阅"
		}
		for i := range catalog {
			if (catalog[i].Agent == "Cursor" || catalog[i].Agent == "Grok Bot") && catalog[i].Provider == "未识别" {
				catalog[i].Provider = provider
			}
		}
	}
	snapshot := map[string]any{
		"usageVersion": usage.version, "catalog": catalog, "quotas": quotas, "preferences": p, "status": status, "cursorSwitch": switches,
		"directoryPaths": usage.directoryPaths,
		"now":            now, "firstDay": firstDay(usage.rows, now),
	}
	if delta := usage.deltaSince(r.URL.Query().Get("since")); delta != nil {
		snapshot["rowsDelta"] = delta
	} else {
		snapshot["rows"] = usage.rows
	}
	reply(w, snapshot, err)
}

// All API operations are same-origin. Website observations can only come
// from the application's internal reader, never from an HTTP request.
func (s *Store) Handler(host string, assets fs.FS, refresh func() bool, syncer ...*QuotaSync) http.Handler {
	mux := http.NewServeMux()
	var live *QuotaSync
	if len(syncer) > 0 {
		live = syncer[0]
	}
	var bridge *browserBridge
	if live != nil {
		bridge = live.browser
	}
	mux.HandleFunc("POST /api/browser", bridge.configure)
	mux.HandleFunc("POST /api/check-accounts", live.checkAccounts)
	mux.HandleFunc("POST /api/grok-reset", live.changeGrokReset)
	mux.HandleFunc("GET /api/quotas", func(w http.ResponseWriter, r *http.Request) {
		// Read status first so a finished poll never accompanies a snapshot
		// that predates its transaction.
		revision, status, browser := s.accountStatus(r.Context(), live, bridge, r.URL.Query().Get("after"))
		if r.Context().Err() != nil {
			return
		}
		now := time.Now().Unix()
		if live != nil {
			now = live.now().Unix()
		}
		quotas, err := s.quotasAt(r.Context(), now)
		p, pe := s.preferences(r.Context())
		if err == nil && pe == nil && !s.Status().CacheOnly {
			err = s.accountChecks(r.Context(), &status, browser, quotas, p, now)
		}
		reply(w, map[string]any{
			"revision": revision, "quotas": quotas, "sync": status, "browser": browser, "preferences": p, "cacheOnly": s.Status().CacheOnly,
			"resetIn": live.resetIn(quotas, status), "retryIn": status.retryIn,
		}, errors.Join(err, pe))
	})
	mux.HandleFunc("POST /api/load-quotas", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]bool{"started": live.Start(false)}, nil)
	})
	mux.HandleFunc("POST /api/refresh-quotas", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]bool{"started": live.Start(true)}, nil)
	})
	// Compatibility for an already open pre-upgrade dashboard.
	mux.HandleFunc("POST /api/refresh-membership", live.refreshAccount)
	mux.HandleFunc("POST /api/refresh-antigravity", live.refreshAntigravity)
	mux.HandleFunc("POST /api/authorize-cursor", live.authorizeCursor)
	mux.HandleFunc("POST /api/refresh-account", live.refreshAccount)
	mux.HandleFunc("POST /api/wallet-keys", live.walletKeyAction)
	mux.HandleFunc("POST /api/add-wallet-key", live.walletKeyAction)
	mux.HandleFunc("POST /api/save-wallet-key", live.walletKeyAction)
	mux.HandleFunc("POST /api/replace-wallet-key", live.walletKeyAction)
	mux.HandleFunc("POST /api/rename-wallet-key", live.walletKeyAction)
	mux.HandleFunc("POST /api/delete-wallet-key", live.walletKeyAction)
	mux.HandleFunc("POST /api/wallet-candidates", live.walletCandidateAction)
	mux.HandleFunc("POST /api/bind-wallet-key", live.walletCandidateAction)
	mux.HandleFunc("POST /api/connect-bigmodel", live.directAction)
	mux.HandleFunc("POST /api/disconnect-bigmodel", live.directAction)
	mux.HandleFunc("POST /api/connect-deepseek", live.directAction)
	mux.HandleFunc("POST /api/disconnect-deepseek", live.directAction)
	mux.HandleFunc("POST /api/import/subscription", live.importSubscription)
	device := s.deviceHandler()
	mux.HandleFunc("GET /api/device", device)
	mux.HandleFunc("PUT /api/device", device)
	mux.HandleFunc("GET /api/state", s.snapshot)
	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		// A scan may take less than a poll interval. Wake all listeners on
		// completion, keeping the previous cadence for long-running progress.
		if r.URL.Query().Get("wait") == "1" {
			s.mu.Lock()
			done := s.scanDone
			s.mu.Unlock()
			if done != nil {
				select {
				case <-done:
				case <-time.After(1250 * time.Millisecond):
				case <-r.Context().Done():
					return
				}
			}
		}
		reply(w, s.Status(), nil)
	})
	mux.HandleFunc("POST /api/history", s.historyHandler(refresh))
	mux.HandleFunc("POST /api/refresh", func(w http.ResponseWriter, r *http.Request) { reply(w, map[string]bool{"started": refresh()}, nil) })
	mux.HandleFunc("PUT /api/accounts", func(w http.ResponseWriter, r *http.Request) {
		s.writeAccounts(w, r)
		if live != nil && live.direct != nil {
			live.direct.prune()
		}
	})
	mux.HandleFunc("POST /api/import/cursor", s.importCursor)
	mux.HandleFunc("POST /api/import/grok", s.importGrok)
	mux.HandleFunc("GET /api/cursor-switch", func(w http.ResponseWriter, r *http.Request) {
		switches, err := s.cursorSwitch(r.Context())
		reply(w, switches, err)
	})
	mux.HandleFunc("PUT /api/cursor-switch", s.writeCursorSwitch)
	mux.Handle("GET /", http.FileServerFS(assets))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		if r.Host != host || (r.Header.Get("Origin") != "" && r.Header.Get("Origin") != "http://"+host) || r.Header.Get("Sec-Fetch-Site") == "cross-site" && strings.HasPrefix(r.URL.Path, "/api/") || r.Method != "GET" && r.Method != "HEAD" && r.Header.Get("X-LeftCue") != "1" {
			http.Error(w, "仅允许本机同源访问", 403)
			return
		}
		mux.ServeHTTP(w, r)
	})
}
