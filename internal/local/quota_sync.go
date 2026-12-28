package local

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"time"

	"leftcue/internal/collect"
)

// A failed read advances only the per-source retry timer. Keep every
// identified account's own last good projection, independent of preferences.
const quotaSchema = `
CREATE TABLE IF NOT EXISTS quota_polls (
 source TEXT PRIMARY KEY, active_id TEXT NOT NULL DEFAULT '',
 checked INTEGER NOT NULL, next_check INTEGER NOT NULL, failures INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS account_snapshots (
 source TEXT NOT NULL, id TEXT NOT NULL, ts INTEGER NOT NULL, payload TEXT NOT NULL,
 PRIMARY KEY(source,id)
);
CREATE TABLE IF NOT EXISTS active_accounts (
 source TEXT NOT NULL, id TEXT NOT NULL, PRIMARY KEY(source,id)
);
CREATE TABLE IF NOT EXISTS account_polls (
 source TEXT NOT NULL, id TEXT NOT NULL, checked INTEGER NOT NULL,
 next_check INTEGER NOT NULL, failures INTEGER NOT NULL, PRIMARY KEY(source,id)
);
CREATE VIEW IF NOT EXISTS current_polls AS
 SELECT a.source,a.id,p.active_id,
 CASE WHEN t.checked>p.checked THEN t.failures ELSE p.failures END AS failures
 FROM account_snapshots a JOIN quota_polls p USING(source)
 LEFT JOIN account_polls t ON t.source=a.source AND t.id=a.id;
CREATE TABLE IF NOT EXISTS membership_polls (
 id TEXT PRIMARY KEY, checked INTEGER NOT NULL, next_check INTEGER NOT NULL, failures INTEGER NOT NULL
);
INSERT OR IGNORE INTO active_accounts SELECT source,active_id FROM quota_polls WHERE active_id!='';
`

const quotaInterval = 15 * time.Minute

type QuotaReader struct {
	Source string
	// A compatibility reader runs only on an explicit account or client
	// request, never during discovery, activity or a bulk refresh.
	ManualOnly bool
	Read       func(context.Context) (collect.Quota, error)
	// A desktop app and its CLI may have different signed-in accounts.
	ReadAll func(context.Context) ([]collect.Quota, error)
	// Only a confirmed personal Grok account may query Cursor's Included pool.
	CursorWeekly func(context.Context, collect.Quota) (collect.Limit, error)
	// Opt-in, single-account operation. Never put it on an automatic path.
	CursorAuthorize func(context.Context, collect.Quota) (collect.Limit, error)
	// A targeted read must verify the requested identity before opening the private session.
	ReadGoogle func(context.Context, string) (collect.Quota, error)
}

func (r QuotaReader) snapshots(ctx context.Context) ([]collect.Quota, error) {
	if r.ReadAll != nil {
		return r.ReadAll(ctx)
	}
	v, err := r.Read(ctx)
	return []collect.Quota{v}, err
}

type Poll struct {
	perAccount   bool   // ReadAll allows separate targeted polls for each login.
	Source       string `json:"source"`
	CanAuthorize bool   `json:"canAuthorize,omitempty"`
	AuthorizeID  string `json:"authorizeID,omitempty"` // last verified account missing silent access
	ManualOnly   bool   `json:"manualOnly,omitempty"`
	Checked      int64  `json:"checked"`
	Next         int64  `json:"next"`
	Failures     int    `json:"failures"`
}

func (p Poll) due(now int64, manual bool) bool {
	return now >= p.deadline(300, manual)
}

func (p Poll) deadline(interval int64, manual bool) int64 {
	if p.Failures > 0 {
		// Clamp pre-upgrade two-hour retry deadlines too.
		return min(p.Next, p.Checked+900)
	}
	if manual {
		interval = 30
	}
	return p.Checked + interval
}

type QuotaStatus struct {
	retryIn           map[string]int64
	ManualReadyAt     map[string]int64  `json:"manualReadyAt,omitempty"`
	Sites             map[string]string `json:"sites,omitempty"`
	Checks            map[string]int64  `json:"checks,omitempty"`
	batch             map[string]bool
	Refreshing        []string               `json:"refreshing"`
	BigModelAvailable bool                   `json:"bigModelAvailable,omitempty"`
	DirectAvailable   bool                   `json:"directAvailable,omitempty"`
	Direct            map[string]directState `json:"direct,omitempty"`
	Running           bool                   `json:"running"`
	Sources           []Poll                 `json:"sources"`
}
type QuotaSync struct {
	direct           *walletSession
	watchingActivity bool
	ctx              context.Context
	store            *Store
	readers          []QuotaReader
	mu               sync.Mutex
	status           QuotaStatus
	// Guarded by mu. Bulk reads reserve their clients, single reads only their own IDs.
	batch              map[string]bool
	targets            map[string]string
	now                func() time.Time
	wg                 sync.WaitGroup
	browser            *browserBridge
	pendingGoogle      *collect.Quota
	pendingAll         *demand
	googleRecheckUntil int64
}

func NewQuotaSync(ctx context.Context, s *Store, readers []QuotaReader) (*QuotaSync, error) {
	q := &QuotaSync{ctx: ctx, store: s, now: time.Now}
	if s.Status().CacheOnly {
		return q, nil
	}
	var err error
	q.browser, err = newBrowserBridge(q)
	if err != nil {
		return nil, err
	}
	for _, r := range readers {
		if r.Read == nil && r.ReadAll == nil {
			continue
		}
		p := Poll{Source: r.Source, perAccount: r.ReadAll != nil, ManualOnly: r.ManualOnly, CanAuthorize: r.Source == "cursor" && r.CursorAuthorize != nil}
		if err := s.latestPoll(ctx, &p, ""); err != nil {
			return nil, err
		}
		if p.Checked != 0 {
			p.Next = p.deadline(300, p.ManualOnly)
		}
		q.status.Sources = append(q.status.Sources, p)
		q.readers = append(q.readers, r)
	}
	return q, nil
}
func (q *QuotaSync) Status() QuotaStatus {
	if q == nil {
		return QuotaStatus{Sources: []Poll{}}
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	status := QuotaStatus{Refreshing: []string{}, Running: q.status.Running, Sources: append([]Poll{}, q.status.Sources...)}
	status.batch = make(map[string]bool, len(q.batch))
	for key := range q.batch {
		status.batch[key] = true
	}
	for id := range q.targets {
		status.Refreshing = append(status.Refreshing, id)
	}
	if q.direct != nil {
		status.DirectAvailable, status.BigModelAvailable, status.Direct = q.direct.clients["deepseek"] != nil, q.direct.clients["bigmodel"] != nil, q.direct.status()
	}
	return status
}
func (q *QuotaSync) Wait() {
	// A request may already have passed its final cancellation check
	// inside the lock. Let it register its worker before shutdown waits.
	q.mu.Lock()
	q.mu.Unlock()
	if q.browser != nil {
		q.browser.mu.Lock()
		q.browser.mu.Unlock()
	}
	q.wg.Wait()
}

// Both bulk refresh paths exclude compatibility readers. The manual flag
// only selects a shorter cooldown, not permission to launch those clients.
func (q *QuotaSync) Start(manual bool) bool {
	if q == nil || q.ctx.Err() != nil || q.store.Status().CacheOnly {
		return false
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.ctx.Err() != nil || q.status.Running {
		return false
	}
	now := q.now().Unix()
	var due []int
	for i, p := range q.status.Sources {
		if !p.ManualOnly && p.due(now, manual) {
			due = append(due, i)
		}
	}
	if len(due) == 0 {
		return false
	}
	q.beginBatchLocked(due, nil)
	go q.runBatch(due, nil, nil, nil)
	return true
}
func (q *QuotaSync) beginBatchLocked(due []int, wallets []Account) {
	q.batch = make(map[string]bool)
	for _, i := range due {
		q.batch["client:"+q.readers[i].Source] = true
	}
	for _, a := range wallets {
		q.batch["wallet:"+a.ID] = true
	}
	q.status.Running = true
	q.wg.Add(1)
}

func (q *QuotaSync) beginTargetLocked(id, source string) {
	if q.targets == nil {
		q.targets = make(map[string]string)
	}
	q.targets[id] = source
	q.status.Running = true
	q.wg.Add(1)
}

// Independent client requests and wallet lookups publish as they finish.
// Bound wallet fan-out even when many cards are configured.
func (q *QuotaSync) runBatch(due []int, wallets []Account, partial map[int]loginPair, follow func(string, *collect.Quota)) {
	defer q.wg.Done()
	defer q.finishReads()
	var workers sync.WaitGroup
	for _, i := range due {
		workers.Go(func() {
			pair, limited := partial[i]
			q.readClient(i, nil, false, pair)
			if follow != nil && q.ctx.Err() == nil {
				if limited {
					follow(q.readers[i].Source, &pair.due)
				} else {
					follow(q.readers[i].Source, nil)
				}
			}
		})
	}
	slots := make(chan struct{}, 4)
	for _, a := range wallets {
		slots <- struct{}{}
		workers.Go(func() {
			defer func() { <-slots }()
			q.direct.read(a, false)
			q.mu.Lock()
			delete(q.batch, "wallet:"+a.ID)
			q.store.notifyAccounts()
			q.mu.Unlock()
		})
	}
	workers.Wait()
}

func (q *QuotaSync) runTarget(i int, target *collect.Quota, authorize bool) {
	defer q.wg.Done()
	defer q.finishTarget(target.ID)
	q.readClient(i, target, authorize, loginPair{})
}

func (q *QuotaSync) readClient(i int, target *collect.Quota, authorize bool, pair loginPair) {
	if q.ctx.Err() != nil {
		return
	}
	reader := q.readers[i]
	timeout := 20 * time.Second
	if reader.Source == "agy" && reader.ManualOnly {
		timeout = 40 * time.Second
		if target != nil && reader.ReadGoogle != nil {
			reader.Read = func(ctx context.Context) (collect.Quota, error) {
				if target.Source != "agy" || target.Email == "" || !collect.ValidEmail(target.Email) {
					return collect.Quota{}, errors.New("无法确认 Google 账号")
				}
				return reader.ReadGoogle(ctx, target.Email)
			}
		}
	}
	if authorize {
		if target == nil || target.Source != "cursor" || target.ID == "" || reader.Source != "cursor" || reader.CursorAuthorize == nil {
			return
		}
		reader.CursorWeekly = reader.CursorAuthorize
		timeout = 90 * time.Second
	}
	ctx, cancel := context.WithTimeout(q.ctx, timeout)
	values, err := reader.snapshots(ctx)
	bulk := target == nil
	// A changed set of logins still needs full discovery. If the shared
	// reader failed, back off only the login that was actually due.
	if pair.due.ID != "" && (err != nil || len(values) == 0 || len(values) == 2 &&
		(values[0].ID == pair.due.ID && values[1].ID == pair.peer.ID ||
			values[1].ID == pair.due.ID && values[0].ID == pair.peer.ID)) {
		target = &pair.due
	}
	var weekly *collect.Limit
	var authorizeID string
	if err == nil && reader.Source == "cursor" && reader.CursorWeekly != nil && len(values) == 1 && values[0].ID != pair.peer.ID &&
		(target == nil || target.ID == values[0].ID && strings.EqualFold(target.Email, values[0].Email)) {
		weekly, err = q.cursorWeekly(ctx, reader, values[0])
		if !authorize && errors.Is(err, errCursorLoginUnavailable) {
			if reader.CursorAuthorize != nil {
				authorizeID = values[0].ID
			}
			err = nil // still commit the profile without advancing the weekly observation
		}
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	cancel()
	if q.ctx.Err() != nil {
		return
	}
	q.mu.Lock()
	p := q.status.Sources[i]
	q.mu.Unlock()
	checked := target
	if pair.due.ID != "" {
		checked = &pair.due
	}
	if checked != nil && reader.ReadAll != nil {
		if e := q.store.latestPoll(q.ctx, &p, checked.ID); e != nil {
			return
		}
	}
	p.AuthorizeID = ""
	priorFailures := p.Failures
	p.Checked = q.now().Unix()
	if reader.Source == "agy" && err == nil {
		err = q.matchGoogleLogin(values, p.Checked)
	}
	if target != nil {
		var matched []collect.Quota
		for _, item := range values {
			if item.ID == target.ID {
				matched = append(matched, item)
			}
		}
		values = matched
	}
	seen := map[string]bool{}
	for i := range values {
		value := &values[i]
		if !validQuota(reader.Source, *value) || seen[value.ID] {
			err = errors.New("无效或重复的账号快照")
			break
		}
		seen[value.ID] = true
		if !collect.ValidEmail(value.Email) {
			value.Email = ""
		}
		if !collect.ValidUsername(value.DisplayName) {
			value.DisplayName = ""
		}
		value.At = p.Checked
	}
	if err == nil && len(values) > 0 {
		p.Failures = 0
		p.Next = p.deadline(300, p.ManualOnly)
		if target == nil {
			err = q.store.saveDiscoveredProfiles(q.ctx, p, values, weekly, pair.peer.ID)
			if err == nil && len(values) == 1 && values[0].ID == pair.peer.ID {
				_ = q.store.latestPoll(q.ctx, &p, pair.peer.ID)
			}
		} else {
			err = q.store.saveAccountPoll(q.ctx, p, *target, &values[0], weekly)
			if err == nil && !authorize && !bulk {
				interval := int64(300)
				if old, ok := storedGrokWindow(*target); ok && old.Reset > 0 && old.Reset <= p.Checked {
					interval = 0 // same rollover check as the automatic plan
				}
				q.browser.refreshSubscription(values[0], interval)
			}
		}
	} else {
		err = errors.New("额度查询未返回有效快照")
	}
	if err != nil {
		p = p.retryAfter(priorFailures)
		// If the disk is unavailable, still back off in memory.
		if checked == nil {
			p = q.store.saveReaderFailure(q.ctx, p)
		} else {
			_ = q.store.saveAccountPoll(q.ctx, p, *checked, nil, nil)
		}
	}
	if err == nil {
		p.AuthorizeID = authorizeID
	}
	q.mu.Lock()
	q.status.Sources[i] = p
	if bulk {
		// Unrelated readers and wallets may still be running in this batch.
		delete(q.batch, "client:"+p.Source)
		delete(q.batch, "skip:"+pair.peer.ID)
		q.store.notifyAccounts()
	}
	if p.Source == "agy" && bulk && p.Failures == 0 {
		q.googleRecheckUntil = 0
	}
	q.mu.Unlock()
}

func validQuota(source string, v collect.Quota) bool {
	if v.Source != source || !strings.HasPrefix(v.ID, source+"-") ||
		(v.Unidentified && v.ID != source+"-current") || (!v.Unidentified && !detectedID.MatchString(v.ID)) ||
		(source == "codex" && v.Provider != "ChatGPT") || (source == "agy" && v.Provider != "Google") {
		return false
	}
	// Validate the profile independently of the authenticated weekly reading.
	for _, l := range v.Limits {
		if l.Name == "" || l.Left < 0 || l.Left > 100 || l.Reset < 0 ||
			l.ResetDayUTC != "" || l.ResetManual || l.ResetPrecision != "" || l.ResetAtMs != 0 {
			return false
		}
	}
	if source == "cursor" {
		return v.Provider == "Cursor" && !v.Unidentified && (v.Tier != "" || v.DisplayName != "" && collect.ValidUsername(v.DisplayName) ||
			v.Email != "" && collect.ValidEmail(v.Email) || v.SubscriptionStatus != "")
	}
	if len(v.Limits) == 0 && v.CardCount == nil && v.Credits == nil && v.Tier == "" && v.Until == 0 {
		return false
	}
	if v.CardCount != nil && (*v.CardCount < 0 || *v.CardCount > 100000) || v.Credits != nil && *v.Credits < 0 {
		return false
	}
	return true
}

func missingCodexEmail(v, old collect.Quota) bool {
	return v.Source == "codex" && v.Email == "" && v.ID == old.ID && v.ProviderAccountID != "" && v.ProviderAccountID == old.ProviderAccountID
}

// Carry missing fields only between observations of the same known account.
// A changed plan invalidates the old plan's windows and subscription date.
// A new reset-card count supersedes the entire prior list of expirations.
func preserveQuota(v *collect.Quota, old collect.Quota) {
	// Cursor membership is scoped to the current desktop auth ID. An
	// independent CLI profile must not inherit an old desktop plan.
	if v.Unidentified || old.Unidentified || v.ID != old.ID || v.Source != old.Source {
		return
	}
	if old.Email != "" && v.Email != "" && !strings.EqualFold(old.Email, v.Email) {
		return
	}
	if v.Tier != "" && old.Tier != "" && !strings.EqualFold(v.Tier, old.Tier) {
		return
	}
	if v.Source == "cursor" {
		// A CLI-only refresh sometimes omits the tier. Keep the separate
		// user import for the same identity but never restore an old CLI
		// tier. The date stays hidden until the plan can be matched again.
		if v.Email != "" && strings.EqualFold(v.Email, old.Email) && (v.Tier == "" || strings.EqualFold(v.Tier, "premium")) && old.BillingBrand == "Grok" {
			v.BillingBrand = old.BillingBrand
			if v.Until == 0 && v.Renewal == "" && old.Subscription != nil && old.Subscription.Source == "grok" &&
				strings.EqualFold("premium", old.Subscription.Tier) {
				v.Subscription = old.Subscription
			}
			// Desktop/CLI profile freshness does not refresh web quotas.
			preserveGrokLimits(v, old)
		}
		return
	}
	// Keep the timestamp of a previously verified tier when importing
	// a legacy record that only reports limits.
	if v.Source == "agy" && v.DisplayName == "" && old.DisplayName != "" && v.Email != "" && strings.EqualFold(v.Email, old.Email) {
		v.DisplayName, v.ProfileSource, v.ProfileAt = old.DisplayName, old.ProfileSource, old.ProfileAt
	}
	if v.Source == "agy" && old.TierAt > v.TierAt && old.Tier != "" {
		v.Tier, v.TierAt = old.Tier, old.TierAt
	}
	keep := func(name string) { v.Previous = append(v.Previous, name); v.Partial = true }
	// The direct usage API authenticates the workspace and member but may
	// omit profile fields. Keep these as historical observations only.
	if v.Source == "codex" && v.ProviderAccountID != "" && v.ProviderAccountID == old.ProviderAccountID {
		if missingCodexEmail(*v, old) && old.Email != "" {
			v.Email = old.Email
			keep("email")
		}
		if v.DisplayName == "" && old.DisplayName != "" {
			v.DisplayName, v.ProfileAt, v.ProfileSource = old.DisplayName, old.ProfileAt, old.ProfileSource
			v.Previous = append(v.Previous, "displayName")
		}
	}
	if v.Tier == "" && old.Tier != "" {
		v.Tier = old.Tier
		keep("tier")
	}
	if old.Subscription != nil && v.Until == 0 && v.Renewal == "" &&
		v.Email != "" && strings.EqualFold(v.Email, old.Email) && strings.EqualFold(v.Tier, old.Subscription.Tier) {
		v.Subscription = old.Subscription
	}
	if v.Limits == nil && len(old.Limits) > 0 {
		v.Limits = old.Limits
		keep("limits")
	}
	if v.Credits == nil && old.Credits != nil {
		v.Credits = old.Credits
		keep("credits")
	}
	if v.CardCount == nil && old.CardCount != nil {
		v.CardCount = old.CardCount
		v.Cards = old.Cards
		keep("cardCount")
	}
	if v.Until == 0 && v.Renewal == "" && old.Until != 0 {
		v.Until = old.Until
		v.Renewal = old.Renewal
		keep("until")
	}
}
func (s *Store) saveQuota(ctx context.Context, p Poll, v *collect.Quota) error {
	if v == nil {
		return s.saveSnapshots(ctx, p, nil)
	}
	return s.saveSnapshots(ctx, p, []collect.Quota{*v})
}

func (s *Store) saveSnapshots(ctx context.Context, p Poll, values []collect.Quota) error {
	return s.saveProfiles(ctx, p, values, nil)
}

func (s *Store) saveProfiles(ctx context.Context, p Poll, values []collect.Quota, weekly *collect.Limit) error {
	return s.saveDiscoveredProfiles(ctx, p, values, weekly, "")
}

// A login can change while its peer is cooling down. Keep discovery and
// active_id in sync without overwriting that peer's snapshot or retry.
func (s *Store) saveDiscoveredProfiles(ctx context.Context, p Poll, values []collect.Quota, weekly *collect.Limit, skip string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var id string
	if len(values) > 0 {
		id = values[0].ID
		if _, err = tx.ExecContext(ctx, "DELETE FROM active_accounts WHERE source=?", p.Source); err != nil {
			return err
		}
	}
	for i := range values {
		v := &values[i]
		if _, err = tx.ExecContext(ctx, "INSERT INTO active_accounts(source,id) VALUES(?,?)", p.Source, v.ID); err != nil {
			return err
		}
		if skip != "" {
			if v.ID == skip {
				continue
			}
			if _, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO account_polls(source,id,checked,next_check,failures) VALUES(?,?,?,?,?)",
				p.Source, v.ID, p.Checked, p.Next, p.Failures); err != nil {
				return err
			}
		}
		if !v.Unidentified {
			var raw string
			err = tx.QueryRowContext(ctx, "SELECT payload FROM account_snapshots WHERE source=? AND id=?", p.Source, v.ID).Scan(&raw)
			if err == nil {
				var old collect.Quota
				if err = s.decodeQuota([]byte(raw), &old); err != nil {
					return err
				}
				if err := mergeProfile(v, old, weekly); err != nil {
					return err
				}
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			// A placeholder is not an account. Never transfer its fields onto a login.
			if _, err = tx.ExecContext(ctx, "DELETE FROM account_snapshots WHERE source=? AND id=?", p.Source, p.Source+"-current"); err != nil {
				return err
			}
		}
		b, err := s.encodeQuota(*v)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO account_snapshots(source,id,ts,payload) VALUES(?,?,?,?)`, p.Source, v.ID, v.At, string(b)); err != nil {
			return err
		}
	}
	if skip != "" {
		if _, err = tx.ExecContext(ctx, "UPDATE quota_polls SET active_id=? WHERE source=?", id, p.Source); err != nil {
			return err
		}
		return tx.Commit()
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO quota_polls (source,active_id,checked,next_check,failures) VALUES(?,?,?,?,?)
 ON CONFLICT(source) DO UPDATE SET checked=excluded.checked,next_check=excluded.next_check,failures=excluded.failures,
 active_id=CASE WHEN excluded.failures>0 THEN quota_polls.active_id ELSE excluded.active_id END`, p.Source, id, p.Checked, p.Next, p.Failures)
	if err != nil {
		return err
	}
	return tx.Commit()
}
