package local

import (
	"context"
	"database/sql"
	"errors"
	"mime"
	"net/http"
	"slices"
	"strings"
	"time"

	"leftcue/internal/collect"
)

type accountRefreshResult struct {
	Started bool   `json:"started"`
	Reason  string `json:"reason,omitempty"`
}

// Discover the current Antigravity login on explicit request, including on
// first use when there is no card to select. No client arguments are accepted.
func (q *QuotaSync) refreshAntigravity(w http.ResponseWriter, r *http.Request) {
	if media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); media != "application/json" {
		http.Error(w, "需要 JSON", http.StatusUnsupportedMediaType)
		return
	}
	if decodeStringFields(http.MaxBytesReader(w, r.Body, 64), nil) != 0 {
		http.Error(w, "请发送空对象", http.StatusBadRequest)
		return
	}
	reason := q.startAntigravity()
	reply(w, accountRefreshResult{Started: reason == "", Reason: reason}, nil)
}

func (q *QuotaSync) startAntigravity() string {
	if q == nil || q.ctx.Err() != nil || q.store.Status().CacheOnly {
		return "unavailable"
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.ctx.Err() != nil || q.status.Running {
		return "busy"
	}
	for i, p := range q.status.Sources {
		if p.Source != "agy" || !p.ManualOnly {
			continue
		}
		if q.recentGoogleLocked("") {
			return "recent"
		}
		if !p.due(q.now().Unix(), true) {
			return "cooldown"
		}
		q.beginBatchLocked([]int{i}, nil)
		go q.runBatch([]int{i}, nil, nil, nil)
		return ""
	}
	return "unavailable"
}

// The caller can nominate one local ID, never a provider, command, URL,
// email, or a new login. Both readers must use an existing binding.
func (q *QuotaSync) refreshAccount(w http.ResponseWriter, r *http.Request) {
	q.refreshTarget(w, r, false)
}
func (q *QuotaSync) authorizeCursor(w http.ResponseWriter, r *http.Request) {
	q.refreshTarget(w, r, true)
}
func (q *QuotaSync) refreshTarget(w http.ResponseWriter, r *http.Request, authorize bool) {
	if media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); media != "application/json" {
		http.Error(w, "需要 JSON", http.StatusUnsupportedMediaType)
		return
	}
	var id string
	if decodeStringFields(http.MaxBytesReader(w, r.Body, 1024), map[string]*string{"id": &id}) != 1 || !accountID.MatchString(id) {
		http.Error(w, "请指定一个账号", http.StatusBadRequest)
		return
	}
	if r.URL.Path == "/api/refresh-membership" && !strings.HasPrefix(id, "agy-") {
		http.Error(w, "请指定 Google 账号", http.StatusBadRequest)
		return
	}
	reason, err := q.startAccount(r.Context(), id, authorize)
	reply(w, accountRefreshResult{Started: reason == "", Reason: reason}, err)
}

func (q *QuotaSync) startAccount(ctx context.Context, id string, authorize bool) (string, error) {
	if q == nil || q.ctx.Err() != nil || q.store.Status().CacheOnly {
		return "unavailable", nil
	}
	prefs, err := q.store.preferences(ctx)
	if err != nil {
		return "", err
	}
	for _, a := range prefs.Accounts {
		if a.ID != id {
			continue
		}
		if !authorize && q.direct != nil && q.direct.connected(a) {
			return q.startDirect(a, "refresh"), nil
		}
		if !authorize && a.Type == "api" && a.Wallet != nil && a.Wallet.BrowserKey != "" && !detectedID.MatchString(id) {
			site := a.Wallet.Source
			return q.browser.refreshBound(site, collect.Hash(site, a.Wallet.BrowserKey), 300), nil
		}
		// Ambiguous IDs cannot be used to choose between local and live accounts.
		return "unavailable", nil
	}
	if !detectedID.MatchString(id) {
		return "unavailable", nil
	}
	now := q.now().Unix()
	quotas, err := q.store.quotasAt(ctx, now)
	if err != nil {
		return "", err
	}
	for _, account := range quotas {
		if account.ID != id || account.Inactive || account.Unidentified {
			continue
		}
		if authorize {
			if !grokPremium(account, time.Unix(now, 0)) {
				return "unavailable", nil
			}
			next, _, err := q.store.cursorWeeklyRetry(ctx, id)
			if err != nil {
				return "", err
			}
			if next > now {
				return "cooldown", nil
			}
		}
		q.mu.Lock()
		defer q.mu.Unlock()
		if q.ctx.Err() != nil || q.batch["client:"+account.Source] || q.targets[id] != "" {
			return "busy", nil
		}
		client := false
		for i, p := range q.status.Sources {
			if p.Source != account.Source {
				continue
			}
			if authorize && !p.CanAuthorize {
				return "unavailable", nil
			}
			client = true
			if p.Source == "agy" && q.recentGoogleLocked(account.ID) {
				return "recent", nil
			}
			// Desktop and CLI logins can share a reader. A poll of one ID
			// must not start the cooldown of a different login.
			if q.readers[i].ReadAll != nil {
				if err := q.store.latestPoll(ctx, &p, id); err != nil {
					return "", err
				}
			} else {
				for _, source := range q.targets {
					if source == account.Source {
						return "busy", nil
					}
				}
			}
			// A profile-only check did not query weekly usage. The explicit
			// follow-up may run immediately for this account only. Weekly retry
			// deadlines and failed profile checks still take precedence.
			followup := authorize && p.AuthorizeID == id && p.Failures == 0
			if !p.due(now, true) && !followup {
				break
			}
			if authorize && !followup {
				return "unavailable", nil
			}
			if followup {
				q.status.Sources[i].AuthorizeID = ""
			}
			q.beginTargetLocked(id, account.Source)
			go q.runTarget(i, &account, authorize)
			return "", nil
		}
		// A fresh, independently verified binding can still have an
		// eligible website even when its client is cooling down.
		if !authorize && (!account.Stale || account.Source == "agy") && !account.Failed {
			if reason := q.browser.refreshSubscription(account, 300); reason != "unavailable" {
				return reason, nil
			}
		}
		if client {
			return "cooldown", nil
		}
	}
	return "unavailable", nil
}

func (b *browserBridge) refreshSubscription(account collect.Quota, interval int64) string {
	if account.Email != "" {
		for _, site := range browserSites {
			if (subscriptionInput{Source: site}).client() == account.Source && account.Source != "" {
				return b.refreshBound(site, collect.Hash(site, account.ID, strings.ToLower(account.Email)), interval)
			}
		}
	}
	return "unavailable"
}

func (b *browserBridge) refreshBound(site, identity string, interval int64) string {
	if b == nil {
		return "unavailable"
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.sources[site]
	if !b.ready() || b.links[site].identity != identity {
		return "unavailable"
	}
	if p.State == "running" {
		return "busy"
	}
	if p.State != "ok" && p.State != "skipped" {
		return "unavailable"
	}
	now := b.live.now().Unix()
	if !b.due(site, now, true) {
		return "cooldown"
	}
	if b.localCovers(b.live.ctx, site, now, interval, true) {
		return "unavailable"
	}
	b.queueRead(site, now, interval, true)
	return ""
}

// A targeted read cannot replace the list of active clients. In particular,
// the desktop and CLI can return two logins in the same response. Record the
// outcome separately so an identity mismatch never marks its sibling failed.
func (s *Store) saveAccountPoll(ctx context.Context, p Poll, before collect.Quota, value *collect.Quota, weekly *collect.Limit) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if value != nil {
		var payload []byte
		err = tx.QueryRowContext(ctx, `SELECT payload FROM account_snapshots JOIN active_accounts USING(source,id)
 WHERE source=? AND id=?`, p.Source, before.ID).Scan(&payload)
		if err != nil {
			return err
		}
		var current collect.Quota
		if s.decodeQuota(payload, &current) != nil || current.ID != before.ID || current.Source != before.Source ||
			current.At > p.Checked || !strings.EqualFold(current.Email, before.Email) || value.ID != before.ID ||
			before.Email != "" && !strings.EqualFold(value.Email, before.Email) && !missingCodexEmail(*value, current) {
			return errors.New("账号信息已变化")
		}
		if err := mergeProfile(value, current, weekly); err != nil {
			return err
		}
		next, err := s.encodeQuota(*value)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "UPDATE account_snapshots SET ts=?,payload=? WHERE source=? AND id=?", p.Checked, string(next), p.Source, before.ID); err != nil {
			return err
		}
		// A passive observation is not an attempt to query the current
		// login. Preserve the manual discovery cooldown across restarts.
		if value.Source == "agy" && value.LimitsSource == "agy-passive" {
			return tx.Commit()
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO account_polls(source,id,checked,next_check,failures)
 VALUES(?,?,?,?,?)`, p.Source, before.ID, p.Checked, p.Next, p.Failures); err != nil {
		return err
	}
	return tx.Commit()
}

// A bulk check covers every login. A targeted check covers only that ID.
// With no ID, restore the latest use of the reader for the next bulk check.
func (s *Store) latestPoll(ctx context.Context, p *Poll, id string) error {
	err := s.db.QueryRowContext(ctx, `SELECT checked,next_check,failures FROM quota_polls WHERE source=?
 UNION ALL SELECT checked,next_check,failures FROM account_polls JOIN active_accounts USING(source,id) WHERE source=? AND (?='' OR id=?)
 ORDER BY checked DESC, next_check DESC LIMIT 1`, p.Source, p.Source, id, id).Scan(&p.Checked, &p.Next, &p.Failures)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

func (p Poll) retryAfter(failures int) Poll {
	p.Failures = min(failures+1, 5)
	p.Next = p.Checked + min(60<<(p.Failures-1), int64(900))
	return p
}

// A failed shared read leaves the active identities and snapshots in place.
// Keep the longest retry for source-wide callers, and commit each login's
// own retry together without a newer source poll overriding either one.
func (s *Store) saveReaderFailure(ctx context.Context, p Poll) Poll {
	if !p.perAccount {
		_ = s.saveQuota(ctx, p, nil)
		return p
	}
	rows, err := s.accountReader.QueryContext(ctx, "SELECT id FROM active_accounts WHERE source=?", p.Source)
	if err != nil {
		return p
	}
	defer rows.Close()
	retries := make(map[string]Poll)
	for rows.Next() {
		var id string
		last := Poll{Source: p.Source}
		if rows.Scan(&id) != nil || s.latestPoll(ctx, &last, id) != nil {
			return p
		}
		retries[id] = p.retryAfter(last.Failures)
	}
	if rows.Err() != nil {
		return p
	}
	if len(retries) < 2 {
		_ = s.saveQuota(ctx, p, nil)
		return p
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return p
	}
	defer tx.Rollback()
	for id, retry := range retries {
		if _, err := tx.ExecContext(ctx, "INSERT OR REPLACE INTO account_polls(source,id,checked,next_check,failures) VALUES(?,?,?,?,?)",
			p.Source, id, retry.Checked, retry.Next, retry.Failures); err != nil {
			return p
		}
		if retry.Next > p.Next {
			p = retry
		}
	}
	_ = tx.Commit()
	return p
}

// Build the read-only account log from actual checks. Never project the
// last attempt of one login onto every card that shares its provider.
func (s *Store) accountChecks(ctx context.Context, status *QuotaStatus, browser browserView, quotas []collect.Quota, prefs Preferences, now int64) error {
	// Mirror latestPoll for every active ID in the existing account query.
	// The displayed check may also include a passive observation or import.
	rows, err := s.accountReader.QueryContext(ctx, `
		SELECT a.id, max(p.checked, coalesce(t.checked,0)),
			CASE WHEN t.checked>p.checked THEN t.next_check ELSE p.next_check END,
			CASE WHEN t.checked>p.checked THEN t.failures ELSE p.failures END
		FROM active_accounts a JOIN quota_polls p USING(source)
		LEFT JOIN account_polls t ON t.source=a.source AND t.id=a.id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	status.Checks = make(map[string]int64)
	status.Sites = make(map[string]string)
	status.ManualReadyAt = make(map[string]int64)
	polls := make(map[string]Poll)
	for rows.Next() {
		var id string
		var p Poll
		if err := rows.Scan(&id, &p.Checked, &p.Next, &p.Failures); err != nil {
			return err
		}
		polls[id] = p
		status.Checks[id] = p.Checked
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// A single-card failure may need an earlier wake than the visible
	// page's current deadline. Only the ordinary schedule may start a read.
	status.retryIn = make(map[string]int64)
	retry := func(section string, at int64) {
		if delay := at - now; delay > 0 && (status.retryIn[section] == 0 || delay < status.retryIn[section]) {
			status.retryIn[section] = delay
		}
	}
	record := func(id, batch, site, identity string, checked int64) int64 {
		var siteAt int64
		running := status.batch[batch] && !status.batch["skip:"+id]
		if identity != "" && browser.links[site].identity == identity {
			if browser.Available {
				siteAt = browser.NextRefresh[site]
			}
			status.Sites[site] = id
			item := browser.Sources[site]
			if item.State == "running" {
				running = true
			} else if site != "play" {
				// Play verifies a renewal date, not a Google quota window.
				checked = max(checked, item.At)
			}
		}
		if running && !slices.Contains(status.Refreshing, id) {
			status.Refreshing = append(status.Refreshing, id)
		}
		if checked > status.Checks[id] {
			status.Checks[id] = checked
		}
		return siteAt
	}
	for _, q := range quotas {
		if q.Inactive || q.Unidentified {
			continue
		}
		site := map[string]string{"agy": "play", "codex": "chatgpt", "cursor": "grok"}[q.Source]
		siteAt := record(q.ID, "client:"+q.Source, site, collect.Hash(site, q.ID, strings.ToLower(q.Email)), q.At)
		if !detectedID.MatchString(q.ID) {
			continue
		}
		for _, p := range status.Sources {
			if p.Source != q.Source {
				continue
			}
			if perID, ok := polls[q.ID]; p.perAccount && ok {
				p = perID
			}
			if !p.ManualOnly && p.Failures > 0 {
				retry("subscription", p.deadline(300, false))
			}
			status.ManualReadyAt[q.ID] = p.deadline(300, true)
			break
		}
		if siteAt > 0 &&
			!browser.links[site].skipSubscription([]collect.Quota{q}, site, now, 300, true, false) {
			if browser.Sources[site].State == "skipped" {
				retry("subscription", siteAt)
			}
			if at, ok := status.ManualReadyAt[q.ID]; !ok || siteAt < at {
				status.ManualReadyAt[q.ID] = siteAt
			}
		}
	}
	for _, a := range prefs.Accounts {
		if detectedID.MatchString(a.ID) {
			delete(status.ManualReadyAt, a.ID)
		}
		if a.Type != "api" {
			continue
		}
		var site, identity string
		checked := status.Direct[a.ID].checked
		if w := a.Wallet; w != nil {
			if w.BrowserKey != "" {
				site, identity = w.Source, collect.Hash(w.Source, w.BrowserKey)
			}
			if w.Direct || w.Synced {
				checked = max(checked, w.At)
			}
		}
		siteAt := record(a.ID, "wallet:"+a.ID, site, identity, checked)
		if direct := status.Direct[a.ID]; direct.Connected && directEligible(a) {
			if direct.Failed {
				retry("api", direct.Next)
			}
			status.ManualReadyAt[a.ID] = direct.Next
		} else if siteAt > 0 && !detectedID.MatchString(a.ID) {
			status.ManualReadyAt[a.ID] = siteAt
		}
	}
	return nil
}
