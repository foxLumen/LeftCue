package local

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"mime"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"leftcue/internal/keychain"
)

// The provider reports money but no identity. Only the user's per-card
// consent binds a key. File bindings store only a reference to the chosen entry.
type directState struct {
	checked      int64
	GrantVersion string `json:"grantVersion,omitempty"`
	KeySavedItem bool   `json:"keySavedItem,omitempty"`
	KeyPath      string `json:"keyPath,omitempty"`
	KeyMask      string `json:"keyMask,omitempty"`
	Saved        bool   `json:"saved,omitempty"`
	Locked       bool   `json:"locked,omitempty"`
	Connected    bool   `json:"connected"`
	Failed       bool   `json:"failed,omitempty"`
	Problem      string `json:"problem,omitempty"`
	Next         int64  `json:"next,omitempty"`
}
type directLogin struct {
	version  string
	owner    directOwner
	ref      string
	digest   [32]byte
	locked   bool
	key      []byte
	failures int
	problem  string
	checked  int64
}
type directOwner struct{ source, email, member, wallet, site string }

func directSource(a Account) string {
	switch a.Provider {
	case "DeepSeek":
		return "deepseek"
	case "智谱":
		return "bigmodel"
	}
	return ""
}

func walletOwner(a Account) directOwner {
	o := directOwner{source: directSource(a), email: strings.ToLower(a.Email), member: a.ProviderAccountID}
	if a.Wallet != nil {
		o.wallet, o.site = a.Wallet.Owner, a.Wallet.BrowserKey
	}
	return o
}
func directEligible(a Account) bool {
	source := directSource(a)
	return source != "" && (a.Wallet == nil || a.Wallet.Source == source) && a.Type == "api" && !detectedID.MatchString(a.ID)
}
func (v directLogin) active() bool { return v.ref != "" || len(v.key) > 0 }
func (v directLogin) status() directState {
	delay := int64(30)
	if v.failures > 0 {
		delay = min(60<<(v.failures-1), int64(900))
	}
	state := directState{
		checked: v.checked, Connected: v.active(), Saved: v.ref != "",
		KeyMask: keyMask(v.ref), KeySavedItem: savedReference.MatchString(v.ref), KeyPath: keyPath(v.ref),
		Locked: v.locked, Failed: v.failures > 0, Problem: v.problem, Next: v.checked + delay,
	}
	if state.Connected {
		state.GrantVersion = v.version
	}
	return state
}

type walletReader struct {
	prompt func(context.Context, string) ([]byte, error)
	fetch  func(context.Context, []byte) ([]WalletBalance, error)
	vault  keychain.Wallet
}
type walletSession struct {
	q       *QuotaSync
	files   *walletFiles
	keys    *walletKeyStore
	clients map[string]*walletReader
	mu      sync.Mutex
	grants  map[string]directLogin
}

// Install before the service accepts requests. The native prompt is never
// accessible from bulk reads, discovery, automatic checks or website binds.
func (q *QuotaSync) SetDeepSeekReader(prompt func(context.Context, string) ([]byte, error), fetch func(context.Context, []byte) ([]WalletBalance, error)) {
	q.setWalletReader("deepseek", &walletReader{prompt: prompt, fetch: fetch})
}
func (q *QuotaSync) SetBigModelReader(prompt func(context.Context, string) ([]byte, error), fetch func(context.Context, []byte) ([]WalletBalance, error)) {
	q.setWalletReader("bigmodel", &walletReader{prompt: prompt, fetch: fetch})
}
func (q *QuotaSync) setWalletReader(source string, reader *walletReader) {
	if reader.prompt == nil || reader.fetch == nil || q.store.Status().CacheOnly {
		return
	}
	if q.direct != nil {
		q.direct.clients[source] = reader
		return
	}
	d := &walletSession{q: q, clients: map[string]*walletReader{source: reader}, grants: make(map[string]directLogin)}
	q.direct = d
	context.AfterFunc(q.ctx, func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		for id, v := range d.grants {
			clear(v.key)
			delete(d.grants, id)
		}
	})
}
func (d *walletSession) status() map[string]directState {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make(map[string]directState, len(d.grants))
	for id, v := range d.grants {
		out[id] = v.status()
	}
	return out
}
func (d *walletSession) connected(a Account) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	v := d.grants[a.ID]
	return directEligible(a) && v.owner == walletOwner(a) && v.active()
}
func (d *walletSession) prune() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.grants) == 0 {
		return
	}
	p, err := d.q.store.preferences(d.q.ctx)
	if err != nil {
		return
	}
	for id, v := range d.grants {
		if !slices.ContainsFunc(p.Accounts, func(a Account) bool { return a.ID == id && directEligible(a) && walletOwner(a) == v.owner }) {
			d.forget(id, v.owner.source, v.ref)
			clear(v.key)
			delete(d.grants, id)
		}
	}
}
func (d *walletSession) due(req demand, now int64, out *wake) []Account {
	if d == nil || req.section == "subscription" {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.grants) == 0 {
		return nil
	}
	p, err := d.q.store.preferences(d.q.ctx)
	if err != nil {
		return nil
	}
	var rows []Account
	for _, a := range p.Accounts {
		if d.q.targets[a.ID] != "" {
			continue
		}
		g := d.grants[a.ID]
		interval := req.interval(directSource(a))
		if req.background && interval == 0 {
			interval = 86400
		}
		if interval == 0 || !directEligible(a) || !g.active() || g.owner != walletOwner(a) {
			continue
		}
		at := g.status().Next
		if !req.manual && g.failures == 0 {
			at = max(at, g.checked+interval)
		}
		if now >= at {
			rows = append(rows, a)
		} else {
			out.Next = min(out.Next, at-now)
		}
	}
	return rows
}

func (q *QuotaSync) directAction(w http.ResponseWriter, r *http.Request) {
	if typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); typ != "application/json" {
		http.Error(w, "需要 JSON", 415)
		return
	}
	var id, version string
	fields := map[string]*string{"id": &id}
	disconnect := strings.HasPrefix(r.URL.Path, "/api/disconnect-")
	if disconnect {
		fields["grantVersion"] = &version
	}
	if decodeStringFields(http.MaxBytesReader(w, r.Body, 1024), fields) < 1 || !accountID.MatchString(id) || version != "" && !choiceToken.MatchString(version) {
		http.Error(w, "请指定 API 账号", 400)
		return
	}
	reason := "unavailable"
	if q != nil && q.direct != nil {
		p, err := q.store.preferences(r.Context())
		if err != nil {
			reply(w, nil, err)
			return
		}
		for _, a := range p.Accounts {
			source := directSource(a)
			if a.ID == id && directEligible(a) && q.direct.clients[source] != nil && (r.URL.Path == "/api/connect-"+source || r.URL.Path == "/api/disconnect-"+source) {
				action := "connect"
				if r.URL.Path == "/api/disconnect-"+source {
					action = "disconnect"
				}
				reason = q.startSelectedDirect(a, action, "", version)
				break
			}
		}
	}
	reply(w, accountRefreshResult{Started: reason == "", Reason: reason}, nil)
}

func (q *QuotaSync) startDirect(a Account, action string) string {
	return q.startSelectedDirect(a, action, "", "")
}

func (q *QuotaSync) startSelectedDirect(a Account, action, selected, version string) string {
	q.mu.Lock()
	defer q.mu.Unlock()
	d := q.direct
	if d == nil || d.clients[directSource(a)] == nil || q.ctx.Err() != nil || q.store.Status().CacheOnly {
		return "unavailable"
	}
	if q.batch["wallet:"+a.ID] || q.targets[a.ID] != "" {
		return "busy"
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	v, ok := d.grants[a.ID]
	// The confirmation must refer to the same grant even when two keys
	// have identical masks, or the user has switched away and back.
	if (selected != "" || action == "disconnect") && v.version != version {
		return "unavailable"
	}
	if action == "disconnect" {
		if !v.active() || version == "" || v.owner != walletOwner(a) {
			return "unavailable"
		}
		if !d.forget(a.ID, v.owner.source, v.ref) {
			return "unavailable"
		}
		v.ref, v.locked, v.digest = "", false, [32]byte{}
		clear(v.key)
		// Revoking access must not bypass the existing retry deadline.
		v.version = newGrantVersion()
		v.key = nil
		v.problem = ""
		d.grants[a.ID] = v
		return ""
	}
	if ok && v.owner != walletOwner(a) {
		d.forget(a.ID, v.owner.source, v.ref)
		clear(v.key)
		delete(d.grants, a.ID)
		return "unavailable"
	}
	replace := selected != "" && selected != v.ref && choiceReference(v.ref)
	if action == "connect" && v.active() && !replace || action == "refresh" && !v.active() {
		return "unavailable"
	}
	if ok && q.now().Unix() < v.status().Next {
		return "cooldown"
	}
	if action == "connect" {
		if selected == "" && d.keys != nil && d.keys.adding {
			return "busy"
		}
		// Serialize new grants within the provider for duplicate checks.
		// Independent file-based providers can bind without claiming a native prompt.
		for _, source := range q.targets {
			if source == "connect" || source == "file:"+directSource(a) || selected == "" && strings.HasPrefix(source, "file:") {
				return "busy"
			}
		}
	}
	target := action
	if selected != "" {
		target = "file:" + directSource(a)
	}
	// Reserve a saved item under the same lock as deletion. Recheck the
	// catalog in case it changed after the candidate list was built.
	saved := savedRefFor(selected, directSource(a))
	if saved {
		items, err := d.walletKeyItems(directSource(a))
		if err != nil || !slices.ContainsFunc(items, func(item savedWalletKey) bool {
			return item.ref == selected && !item.InUse && !item.adding && !item.PendingDelete
		}) {
			return "unavailable"
		}
		d.keys.pending[selected] = true
	}
	q.beginTargetLocked(a.ID, target)
	go func() {
		defer q.wg.Done()
		defer q.finishTarget(a.ID)
		if saved {
			defer func() {
				d.mu.Lock()
				delete(d.keys.pending, selected)
				d.mu.Unlock()
			}()
		}
		d.readSelected(a, action == "connect", selected)
	}()
	return ""
}

// Copy only for the lifetime of a single read. Never hold a lock over a
// prompt or network request. Check identity before sending and before saving.
func (d *walletSession) read(a Account, connect bool) {
	d.readSelected(a, connect, "")
}

func (d *walletSession) readSelected(a Account, connect bool, selected string) {
	q := d.q
	reader := d.clients[directSource(a)]
	if reader == nil || q.ctx.Err() != nil || q.store.Status().CacheOnly {
		return
	}
	d.mu.Lock()
	v, exists := d.grants[a.ID]
	key := bytes.Clone(v.key)
	d.mu.Unlock()
	replacing := connect && selected != "" && choiceReference(v.ref) && v.owner == walletOwner(a)
	if connect && v.active() && !replacing || !connect && (!exists || !v.active() || v.owner != walletOwner(a)) {
		clear(key)
		return
	}
	var err error
	locked := false
	if !connect && choiceReference(v.ref) {
		selected = v.ref
	}
	if fileReference.MatchString(selected) {
		key = d.files.resolve(directSource(a), selected)
		if len(key) == 0 {
			err = errBalanceDenied
		}
	} else if selected != "" || !connect && len(key) == 0 && v.ref != "" {
		account := v.ref
		if selected != "" {
			if !savedRefFor(selected, directSource(a)) || reader.vault == nil {
				return
			}
			account = strings.SplitN(selected, ":", 4)[2]
		}
		var missing bool
		d.mu.Lock()
		key, missing = reader.vault.Load(account)
		d.mu.Unlock()
		if selected != "" && len(key) > 0 && !referenceKeyMatches(selected, key) {
			// Never silently follow a Keychain replacement.
			clear(key)
			key, missing = nil, true
		}
		if len(key) == 0 {
			if missing {
				err = errBalanceDenied
			} else {
				locked = true
				err = errBalanceRead
			}
		}
	}
	if connect && selected == "" {
		ctx, cancel := context.WithTimeout(q.ctx, 10*time.Minute)
		alias := strings.TrimSpace(a.Alias)
		if alias == "" {
			alias = a.Provider + " API"
		}
		key, err = reader.prompt(ctx, alias)
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		cancel()
		// Dismissing the prompt is not a failed provider request.
		if err != nil || len(key) == 0 {
			clear(key)
			return
		}
	}
	defer clear(key)
	p, readErr := q.store.preferences(q.ctx)
	if readErr != nil || !slices.ContainsFunc(p.Accounts, func(current Account) bool { return reflect.DeepEqual(current, a) }) {
		return
	}
	d.mu.Lock()
	for id, g := range d.grants {
		if id == a.ID || len(key) == 0 || !g.active() || g.owner.source != directSource(a) {
			continue
		}
		// A file selection must never open the Keychain, including for a
		// duplicate check against a manually configured sibling.
		if choiceReference(g.ref) {
			if referenceKeyMatches(g.ref, key) {
				err = errWalletMismatch
			}
		} else if connect && fileReference.MatchString(selected) {
			if g.digest == ([32]byte{}) || g.digest == sha256.Sum256(key) {
				err = errWalletMismatch
			}
		} else if connect && len(g.key) == 0 {
			other, missing := reader.vault.Load(g.ref)
			if !missing && (len(other) == 0 || bytes.Equal(key, other)) {
				err = errWalletMismatch
			}
			clear(other)
		}
		if bytes.Equal(key, g.key) {
			err = errWalletMismatch
		}
	}
	d.mu.Unlock()
	var amounts []WalletBalance
	if err == nil {
		ctx, cancel := context.WithTimeout(q.ctx, 18*time.Second)
		amounts, err = reader.fetch(ctx, key)
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		cancel()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if q.ctx.Err() != nil || q.store.Status().CacheOnly {
		return
	}
	current, ok := d.grants[a.ID]
	if exists != ok || ((!connect || replacing) && (current.ref != v.ref || !bytes.Equal(current.key, v.key))) {
		return
	}
	now := q.now()
	next := directLogin{owner: walletOwner(a), checked: now.Unix(), version: v.version}
	if err == nil {
		// Another wallet may have committed while this fetch was in flight.
		// Rebase only if the target itself is unchanged. Keep the revision
		// check on the write to reject any subsequent conflicting edit.
		p, err = q.store.preferences(q.ctx)
		if err == nil && !slices.ContainsFunc(p.Accounts, func(current Account) bool { return reflect.DeepEqual(current, a) }) {
			err = errWalletMismatch
		}
		var saved Account
		if err == nil {
			var bind string
			if connect {
				bind = selected
			}
			saved, err = q.store.saveDirectWallet(q.ctx, p, a, amounts, now, bind, replacing)
		}
		if err == nil {
			next.owner = walletOwner(saved)
		}
	}
	if err != nil {
		// A card can disappear or be reassigned during an in-flight
		// request. Neither its old authorization nor an error belongs
		// on the replacement card.
		// An unreadable snapshot is not evidence that the owner changed.
		latest, readErr := q.store.preferences(q.ctx)
		if readErr == nil && !slices.ContainsFunc(latest.Accounts, func(x Account) bool {
			return x.ID == a.ID && directEligible(x) && walletOwner(x) == next.owner
		}) {
			d.forget(a.ID, current.owner.source, current.ref)
			clear(current.key)
			delete(d.grants, a.ID)
			return
		}
		next.failures = min(v.failures+1, 5)
		switch {
		case errors.Is(err, errBalanceTimeout), errors.Is(err, context.DeadlineExceeded):
			next.problem = "timeout"
		case errors.Is(err, errBalanceDenied) && len(key) == 0 && selected != "":
			next.problem = "changed"
		case errors.Is(err, errBalanceDenied):
			next.problem = "denied"
		}
		if replacing || !connect && !errors.Is(err, errBalanceDenied) {
			next.key, next.ref, next.locked, next.digest = current.key, current.ref, locked, current.digest
		} else if current.ref != "" {
			d.forget(a.ID, current.owner.source, current.ref)
		}
	} else {
		next.ref = current.ref
		if selected != "" {
			next.ref = selected
		} else {
			next.digest = sha256.Sum256(key)
			if connect {
				next.key = key
				next.ref = d.remember(a.ID, next)
				next.key = nil
			}
			if next.ref == "" {
				next.key = bytes.Clone(key)
			}
		}
	}
	if next.failures == 0 || len(next.key) == 0 {
		clear(current.key)
	}
	if connect && err == nil || current.active() && !next.active() {
		next.version = newGrantVersion()
	}
	d.grants[a.ID] = next
}

func sameOfficialAmounts(w, prior *Wallet) bool {
	a, b := slices.Clone(w.Balances), slices.Clone(prior.Balances)
	for i := range a {
		a[i].GrantUntil = ""
	}
	for i := range b {
		b[i].GrantUntil = ""
	}
	return reflect.DeepEqual(a, b)
}

func (s *Store) saveDirectWallet(ctx context.Context, p Preferences, a Account, amounts []WalletBalance, now time.Time, bind string, replacing bool) (Account, error) {
	if a.Wallet == nil {
		a.Wallet = &Wallet{Source: directSource(a), Owner: availableWalletOwner(p, directSource(a))}
	}
	w := a.Wallet
	if w.At > now.Unix() || w.Source != directSource(a) {
		return Account{}, errBrowserWalletInvalid
	}
	// The account report does not separate remaining cash and gifts.
	// Lifetime recharge and gift totals can never replace those fields.
	if w.Source == "bigmodel" {
		w.Balances = nil
	}
	if !updateBrowserAmounts(w, amounts, now) {
		return Account{}, errBrowserWalletInvalid
	}
	w.Synced, w.Direct = false, true
	for i := range p.Accounts {
		if p.Accounts[i].ID == a.ID {
			p.Accounts[i] = a
		}
	}
	if !p.valid() {
		return Account{}, errBrowserWalletInvalid
	}
	payload, err := s.preferencePayload(ctx, p)
	if err != nil {
		return Account{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Account{}, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, "UPDATE preferences SET revision=revision+1,payload=? WHERE id=1 AND revision=?", string(payload), p.Revision)
	if err != nil {
		return Account{}, err
	}
	if n, e := res.RowsAffected(); e != nil || n != 1 {
		return Account{}, errWalletMismatch
	}
	// A selected key and the returned balance must commit together.
	if bind != "" {
		if !fileReference.MatchString(bind) && !savedRefFor(bind, w.Source) || s.accountCipher.checkKey() != nil {
			return Account{}, errWalletMismatch
		}
		owner := walletOwner(a)
		link := s.accountCipher.Seal(nil, nil, []byte(bind+directBinding(owner)), []byte(owner.source+"/"+a.ID))
		if replacing {
			res, err = tx.ExecContext(ctx, "UPDATE wallet_grants SET link=? WHERE id=? AND source=? AND revoked=0", link, a.ID, owner.source)
		} else {
			res, err = tx.ExecContext(ctx, "INSERT INTO wallet_grants(id,link,source) VALUES(?,?,?)", a.ID, link, owner.source)
		}
		if err != nil {
			return Account{}, err
		}
		if n, e := res.RowsAffected(); e != nil || n != 1 {
			return Account{}, errWalletMismatch
		}
	}
	return a, tx.Commit()
}
