package local

import (
	"mime"
	"net/http"
	"strings"
	"time"

	"leftcue/internal/collect"
)

// Page requests describe demand, never a URL, a client command or an identity.
// The browser gets the next wake-up delay, not a second copy of the policy.
type demand struct {
	page, section string
	manual        bool
	background    bool
	active        map[string]bool
}
type wake struct {
	Running bool  `json:"running"`
	Next    int64 `json:"next"`
}

func (q *QuotaSync) checkAccounts(w http.ResponseWriter, r *http.Request) {
	if media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); media != "application/json" {
		http.Error(w, "需要 JSON", http.StatusUnsupportedMediaType)
		return
	}
	var d demand
	var mode string
	n := decodeStringFields(http.MaxBytesReader(w, r.Body, 1024), map[string]*string{"page": &d.page, "section": &d.section, "mode": &mode})
	if n != 3 || (d.page != "accounts" && d.page != "usage") ||
		(d.section != "both" && d.section != "subscription" && d.section != "api") ||
		(mode != "auto" && !(mode == "manual" && d.page == "accounts")) {
		http.Error(w, "请检查页面和分区", http.StatusBadRequest)
		return
	}
	d.manual = mode == "manual"
	reply(w, q.schedule(d), nil)
}

// The background activity probe does not run discovery, scan journals or
// advance usage timestamps. With no activity it never opens a client or site.
func (q *QuotaSync) WatchActivity() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.ctx.Err() != nil || q.store.Status().CacheOnly || q.watchingActivity {
		return
	}
	q.watchingActivity = true
	q.wg.Add(1)
	go func() {
		defer q.wg.Done()
		timer := time.NewTimer(time.Minute)
		defer timer.Stop()
		for {
			select {
			case <-q.ctx.Done():
				return
			case <-timer.C:
				delay := int64(60)
				if active := q.store.activeSources(q.now()); len(active) > 0 || q.direct != nil {
					section := "both"
					if len(active) == 0 {
						section = "api"
					}
					result := q.schedule(demand{active: active, section: section, background: true})
					delay = min(result.Next, delay)
				}
				timer.Reset(time.Duration(delay) * time.Second)
			}
		}
	}()
}

// A zero interval means there is no demand. Time spent hidden is not
// replayed when a tab becomes visible again.
func (d demand) interval(key string) int64 {
	if walletProviders[key] != "" && d.section == "subscription" || walletProviders[key] == "" && d.section == "api" {
		return 0
	}
	if d.page == "accounts" || d.active[key] {
		return 300
	}
	if d.page == "usage" {
		return 900
	}
	return 0
}

// A reset must only shorten the deadline once. Check the source's actual
// observation time, not the date the account page was opened.
func nextReset(rows []collect.Quota, source string, checked int64) int64 {
	var due int64
	for _, a := range rows {
		if a.Inactive || a.Source != source {
			continue
		}
		for _, l := range a.Limits {
			if l.Reset <= 0 {
				continue
			}
			at := l.Reset + 10
			if l.ResetAtMs%1000 > 0 {
				at++
			}
			if at > checked && (due == 0 || at < due) {
				due = at
			}
		}
	}
	return due
}

func boundGrokReset(rows []collect.Quota, link browserLink) int64 {
	for _, a := range rows {
		if a.Source == "cursor" && !a.Inactive && a.Email != "" && collect.Hash("grok", a.ID, strings.ToLower(a.Email)) == link.identity {
			return nextReset([]collect.Quota{a}, "cursor", link.synced)
		}
	}
	return 0
}

// GET remains passive. A new window from a single-card action, a completed
// client read or a newly linked site can shorten an existing page deadline.
func (q *QuotaSync) resetIn(rows []collect.Quota, status QuotaStatus) int64 {
	if q == nil || q.browser == nil {
		return 0
	}
	now := q.now().Unix()
	var next int64
	consider := func(reset, floor int64) {
		if reset == 0 {
			return
		}
		at := max(reset, floor)
		if at > now && (next == 0 || at < next) {
			next = at
		}
	}
	for _, p := range status.Sources {
		if !p.ManualOnly && p.Failures == 0 {
			consider(nextReset(rows, p.Source, p.Checked), p.Checked+30)
		}
	}
	b := q.browser
	b.mu.Lock()
	defer b.mu.Unlock()
	if at := b.nextRefresh("grok"); at != 0 {
		consider(boundGrokReset(rows, b.links["grok"]), at)
	}
	if next == 0 {
		return 0
	}
	return next - now
}

// The desktop and CLI may share a profile reader but have different clocks.
// When just one is due, keep its peer's last check and failure state intact.
type loginPair struct {
	due, peer collect.Quota
}

func (d demand) clientDue(p Poll, rows []collect.Quota, now int64, out *wake) bool {
	at := p.deadline(d.interval(p.Source), d.manual)
	if reset := nextReset(rows, p.Source, p.Checked); reset > 0 && p.Failures == 0 {
		at = min(at, max(reset, p.Checked+30))
		if reset > now {
			out.Next = min(out.Next, reset-now)
		}
	}
	if at <= now {
		return true
	}
	out.Next = min(out.Next, at-now)
	return false
}

func (q *QuotaSync) schedule(d demand) wake {
	out := wake{Next: 900}
	if q == nil || q.ctx.Err() != nil || q.store.Status().CacheOnly {
		return out
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.ctx.Err() != nil {
		return out
	}
	if q.batch != nil {
		return wake{Running: true, Next: 5}
	}
	now := q.now().Unix()
	if d.page == "accounts" {
		out.Next = 300
	}
	busy := make(map[string]bool)
	for _, source := range q.targets {
		busy[source] = true
		out.Running, out.Next = true, 5
	}
	var rows []collect.Quota
	if d.section != "api" {
		var err error
		rows, err = q.store.quotasAt(q.ctx, now)
		if err != nil {
			return wake{Next: 60}
		}
	}
	var due []int
	partial := make(map[int]loginPair)
	for i, p := range q.status.Sources {
		if p.ManualOnly || busy[p.Source] || d.interval(p.Source) == 0 {
			continue
		}
		var logins []collect.Quota
		if p.perAccount {
			for _, row := range rows {
				if row.Source == p.Source && !row.Inactive && !row.Unidentified {
					logins = append(logins, row)
				}
			}
		}
		if len(logins) == 2 {
			var ready []int
			for j, login := range logins {
				poll := p
				if err := q.store.latestPoll(q.ctx, &poll, login.ID); err != nil {
					return wake{Running: out.Running, Next: min(out.Next, 60)}
				}
				if d.clientDue(poll, logins[j:j+1], now, &out) {
					ready = append(ready, j)
				}
			}
			if len(ready) == 0 {
				continue
			}
			if len(ready) == 1 {
				partial[i] = loginPair{logins[ready[0]], logins[1-ready[0]]}
			}
		} else if !d.clientDue(p, rows, now, &out) {
			continue
		}
		due = append(due, i)
		busy[p.Source] = true
	}
	wallets := q.direct.due(d, now, &out)
	// Only a site's own client can change the identity we need to check.
	out = q.scheduleWeb(d, rows, out, func(key string) bool { return !busy[key] }, nil)
	if len(due) == 0 && len(wallets) == 0 {
		return out
	}
	q.beginBatchLocked(due, wallets)
	for _, pair := range partial {
		q.batch["skip:"+pair.peer.ID] = true
	}
	go q.runBatch(due, wallets, partial, func(source string, only *collect.Quota) {
		q.scheduleWeb(d, rows, out, func(key string) bool { return key == source }, only)
	})
	// The newly discovered reset may be sooner than the old plan.
	// Recompute locally once the asynchronous reader has had time to finish.
	return wake{Running: true, Next: min(out.Next, 5)}
}

// Subscription sites are considered after the corresponding client commits.
// All entry points use the same locked queue, last success and retry gates.
func (q *QuotaSync) scheduleWeb(d demand, rows []collect.Quota, out wake, include func(string) bool, only *collect.Quota) wake {
	b := q.browser
	if b == nil {
		return out
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.ready() {
		return out
	}
	now := q.now().Unix()
	for _, site := range browserSites {
		key := (subscriptionInput{Source: site}).client()
		if key == "" {
			key = site
		}
		if !include(key) || only != nil && b.links[site].identity != collect.Hash(site, only.ID, strings.ToLower(only.Email)) {
			continue
		}
		interval := d.interval(key)
		if interval == 0 {
			continue
		}
		earliest := b.nextVisit(site, d.manual)
		if earliest == 0 {
			continue
		}
		if site == "grok" {
			reset := boundGrokReset(rows, b.links[site])
			if reset > now {
				out.Next = min(out.Next, reset-now)
			} else if reset > 0 {
				interval = 0
			}
		}
		if earliest > now {
			out.Next = min(out.Next, earliest-now)
			continue
		}
		if b.dueWithInterval(site, now, d.manual, interval) {
			if !b.localCovers(q.ctx, site, now, interval, d.manual) {
				b.queueRead(site, now, interval, d.manual)
			}
		} else if site == "grok" {
			out.Next = min(out.Next, max(1, b.links[site].synced+interval-now))
		}
	}
	out.Running = out.Running || len(b.queue) > 0
	if out.Running {
		out.Next = min(out.Next, 5)
	}
	return out
}
