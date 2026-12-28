package local

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"slices"
	"sync"
	"time"
)

var browserSites = []string{"grok", "play", "chatgpt", "gemini", "deepseek", "bigmodel"}

type browserJob struct {
	source, mode string
	viaPlay      string
	google       googleTarget
	previous     browserStatus
	interval     int64
	manual       bool
	explicitSite bool
}

type browserLink struct {
	synced   int64
	identity string
	failures int
	viaPlay  string
}

type browserBridge struct {
	mu      sync.Mutex
	store   *Store
	live    *QuotaSync
	read    func(context.Context, string, string) ([]byte, error)
	sources map[string]browserStatus
	links   map[string]browserLink // Last success, only for explicitly connected sites.
	queue   []browserJob           // One worker, with the active job at the front.
	cancel  context.CancelFunc
}

// SetBrowserReader installs the application's private website reader. Neither
// registration nor status checks open a site or start a background schedule.
func (q *QuotaSync) SetBrowserReader(fn func(context.Context, string, string) ([]byte, error)) {
	if q == nil || q.browser == nil {
		return
	}
	b := q.browser
	b.mu.Lock()
	defer b.mu.Unlock()
	b.read = fn
}

func newBrowserBridge(q *QuotaSync) (*browserBridge, error) {
	b := &browserBridge{live: q, store: q.store, sources: map[string]browserStatus{}, links: map[string]browserLink{}}
	// Upgrade only the website scheduler, leaving the usage cache and
	// existing user-approved account bindings intact.
	var present int
	if err := q.store.db.QueryRowContext(q.ctx, "SELECT COUNT(*) FROM pragma_table_info('browser_sources') WHERE name='failures'").Scan(&present); err != nil {
		return nil, err
	}
	if present == 0 {
		if _, err := q.store.db.ExecContext(q.ctx, "ALTER TABLE browser_sources ADD COLUMN failures INTEGER NOT NULL DEFAULT 0"); err != nil {
			return nil, err
		}
	}
	if err := q.store.db.QueryRowContext(q.ctx, "SELECT COUNT(*) FROM pragma_table_info('browser_sources') WHERE name='via_play'").Scan(&present); err != nil {
		return nil, err
	}
	if present == 0 {
		if _, err := q.store.db.ExecContext(q.ctx, "ALTER TABLE browser_sources ADD COLUMN via_play TEXT NOT NULL DEFAULT ''"); err != nil {
			return nil, err
		}
	}
	rows, err := q.store.db.QueryContext(q.ctx, "SELECT source,checked,synced,state,identity,failures,via_play FROM browser_sources")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var source string
		var p browserStatus
		var link browserLink
		if err := rows.Scan(&source, &p.At, &link.synced, &p.State, &link.identity, &link.failures, &link.viaPlay); err != nil {
			return nil, err
		}
		if !slices.Contains(browserSites, source) {
			continue
		}
		switch p.State {
		case "ok", "skipped", "paused", "login_timeout":
			if link.synced > 0 && link.identity != "" {
				if p.State == "skipped" {
					// Rows predating the failure counter represent at least one miss.
					link.failures = min(max(link.failures, 1), 5)
				}
				b.links[source] = link
			}
		case "expired", "clear_failed":
		default:
			continue
		}
		b.sources[source] = p
	}
	return b, rows.Err()
}

// Keep the site, last attempt and verified account digest. Pending
// observations and one-use tickets never survive a restart.
func (b *browserBridge) save(ctx context.Context, source string, p browserStatus) error {
	state, link := p.State, b.links[source]
	switch state {
	case "ok":
		link = browserLink{synced: p.At, identity: p.identity, viaPlay: p.viaPlay}
	case "confirm":
		state, link = "expired", browserLink{}
	case "clear_failed":
		link = browserLink{}
	}
	_, err := b.store.db.ExecContext(ctx, "INSERT OR REPLACE INTO browser_sources(source,checked,synced,state,identity,failures,via_play) VALUES(?,?,?,?,?,?,?)",
		source, p.At, link.synced, state, link.identity, link.failures, link.viaPlay)
	if err != nil {
		b.sources[source] = browserStatus{At: p.At, State: "skipped"}
		return err
	}
	b.links[source], b.sources[source] = link, p
	return nil
}

type browserView struct {
	links       map[string]browserLink
	Available   bool                     `json:"available"`
	Running     bool                     `json:"running"`
	Enabled     []string                 `json:"enabled"`
	Sources     map[string]browserStatus `json:"sources"`
	NextRefresh map[string]int64         `json:"nextRefresh"`
}

func (b *browserBridge) ready() bool {
	return b.read != nil && b.live.ctx.Err() == nil && !b.store.Status().CacheOnly
}

func (b *browserBridge) status() browserView {
	v := browserView{Enabled: []string{}, Sources: map[string]browserStatus{}, NextRefresh: map[string]int64{}}
	if b == nil {
		return v
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	v.Available, v.Running = b.ready(), len(b.queue) > 0
	v.links = make(map[string]browserLink)
	now := b.live.now().Unix()
	for _, source := range browserSites {
		if b.links[source].synced != 0 {
			v.Enabled = append(v.Enabled, source)
			v.links[source] = b.links[source]
		}
		if next := b.nextRefresh(source); next != 0 {
			v.NextRefresh[source] = next
		}
		if p, ok := b.sources[source]; ok {
			if p.pending != nil && now-p.At >= 900 {
				p = browserStatus{At: p.At, State: "expired"}
				b.sources[source] = p
			}
			p.SharedGoogle = p.viaPlay != "" || b.links[source].viaPlay != ""
			p.pending = nil
			v.Sources[source] = p
		}
	}
	return v
}

func (b *browserBridge) configure(w http.ResponseWriter, r *http.Request) {
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media != "application/json" {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	var action, source, ticket, id, section string
	n := decodeStringFields(http.MaxBytesReader(w, r.Body, 2048), map[string]*string{
		"action": &action, "source": &source, "ticket": &ticket, "id": &id, "section": &section,
	})
	switch {
	case action == "load" && n == 1:
	case (action == "load" || action == "refresh-section") && n == 2 && (section == "subscription" || section == "api"):
	case (action == "refresh" || action == "connect" || action == "disconnect") && n == 2 && slices.Contains(browserSites, source):
	case action == "reuse-google" && source == "gemini" && n == 3 && accountID.MatchString(id):
	case action == "bind" && n == 4 && walletProviders[source] != "" && accountID.MatchString(id) && ticket != "":
	default:
		http.Error(w, "请检查官网来源和操作", http.StatusBadRequest)
		return
	}
	if b == nil {
		w.WriteHeader(http.StatusConflict)
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.ready() {
		http.Error(w, "当前无法读取官网", http.StatusConflict)
		return
	}
	ctx, now := r.Context(), b.live.now().Unix()
	switch action {
	case "reuse-google":
		card, digest, err := b.googleCard(ctx, id, "")
		if err != nil || len(b.queue) > 0 || b.links[source].synced != 0 || b.sources[source].State == "confirm" || b.sources[source].State == "clear_failed" || now < b.nextRefresh(source) {
			http.Error(w, "请核对 Google 登录和结算账号", http.StatusConflict)
			return
		}
		b.enqueueJob(browserJob{source: source, mode: "connect", manual: true, viaPlay: digest, google: card.googleTarget()}, now)
	case "bind":
		p := b.sources[source]
		item := p.pending
		if p.viaPlay != "" {
			if _, _, err := b.googleCard(ctx, id, p.viaPlay); err != nil {
				http.Error(w, "Google 账号已变化", http.StatusConflict)
				return
			}
		}
		if item == nil || ticket != p.Ticket || now < p.At || now-p.At >= 900 ||
			b.commitWallet(ctx, source, item.Email, item.OwnerKey, item.Unbound, item.Balances, time.Unix(p.At, 0), id) != nil {
			http.Error(w, "请核对当前官网账号和余额，再重新同步", http.StatusConflict)
			return
		}
		if err := b.save(ctx, source, browserStatus{At: p.At, State: "ok", identity: p.identity, viaPlay: p.viaPlay}); err != nil {
			reply(w, nil, err)
			return
		}
	case "disconnect":
		if (source == "play" || source == "gemini") && (b.links["gemini"].viaPlay != "" || b.sources["gemini"].viaPlay != "" || slices.ContainsFunc(b.queue, func(j browserJob) bool { return j.viaPlay != "" })) {
			if err := b.detachGemini(ctx); err != nil {
				reply(w, nil, err)
				return
			}
			if source == "gemini" {
				break
			}
		}
		// Revoke first. If the process exits during clear, leave a visible
		// cleanup action without authorizing another read.
		if err := b.save(ctx, source, browserStatus{At: now, State: "clear_failed"}); err != nil {
			reply(w, nil, err)
			return
		}
		b.enqueue(source, "clear", now)
	case "connect":
		p := b.sources[source]
		if p.State == "running" || b.links[source].viaPlay != "" || now < b.nextRefresh(source) {
			http.Error(w, "正在连接或刚刚同步，请稍后重试", http.StatusConflict)
			return
		}
		b.enqueue(source, "connect", now)
	case "refresh":
		if !b.due(source, now, true) || b.skipVisit(ctx, source, now, 300, true, true) {
			http.Error(w, "请先连接官网，或稍后重试", http.StatusConflict)
			return
		}
		b.enqueueJob(browserJob{source: source, mode: "refresh", interval: 300, manual: true, explicitSite: true}, now)
	case "load", "refresh-section":
		manual := action == "refresh-section"
		for _, site := range browserSites {
			if section != "" && (section == "api") != (walletProviders[site] != "") {
				continue
			}
			if b.due(site, now, manual) && !b.localCovers(ctx, site, now, 300, manual) {
				b.queueRead(site, now, 300, manual)
			}
		}
		reply(w, map[string]bool{"ok": true, "running": len(b.queue) > 0}, nil)
		return
	}
	reply(w, map[string]bool{"ok": true}, nil)
}

func (b *browserBridge) due(source string, now int64, manual bool) bool {
	return b.dueWithInterval(source, now, manual, 300)
}

// Only an explicit login can resume a paused account. The earliest manual
// retry is also a hard lower bound for every automatic refresh path.
func (b *browserBridge) nextRefresh(source string) int64 {
	p := b.sources[source]
	link := b.links[source]
	if link.synced <= 0 || link.identity == "" || (p.State != "ok" && p.State != "skipped") {
		return 0
	}
	if p.State == "skipped" {
		return p.At + min(60<<(max(link.failures, 1)-1), int64(900))
	}
	return p.At + 30
}

// Loading a billing website is more expensive than a direct API call.
// An unsuccessful visit also consumes today's automatic check. An explicit
// retry follows the normal cooldown, even after a service restart.
const walletWebsiteInterval = int64(24 * time.Hour / time.Second)

func (b *browserBridge) nextVisit(source string, manual bool) int64 {
	at := b.nextRefresh(source)
	if at == 0 || manual || walletProviders[source] == "" {
		return at
	}
	return max(at, max(b.links[source].synced, b.sources[source].At)+walletWebsiteInterval)
}

func (b *browserBridge) dueWithInterval(source string, now int64, manual bool, interval int64) bool {
	if next := b.nextVisit(source, manual); next == 0 || now < next {
		return false
	}
	if manual {
		return true
	}
	last := b.links[source].synced
	if walletProviders[source] != "" {
		return true
	}
	if source == "grok" {
		// Only an expired Grok window can request an early check.
		return interval == 0 || now-last >= max(interval, 300)
	}
	// A failed attempt must not count as today's successful renewal check.
	today := time.Unix(now, 0).Local().Format(time.DateOnly)
	return time.Unix(last, 0).Local().Format(time.DateOnly) < today
}

// Called with mu held. Disconnect replaces any queued read, cancels one
// already in progress and clears even a login that was never completed.
func (b *browserBridge) enqueue(source, mode string, now int64) {
	b.enqueueJob(browserJob{source: source, mode: mode, interval: 300, manual: true}, now)
}

func (b *browserBridge) queueRead(site string, now, interval int64, manual bool) {
	b.enqueueJob(browserJob{source: site, mode: "refresh", interval: interval, manual: manual}, now)
}

func (b *browserBridge) enqueueJob(job browserJob, now int64) {
	source, mode := job.source, job.mode
	if mode == "refresh" {
		job.previous = b.sources[source]
		job.viaPlay = b.links[source].viaPlay
	}
	b.sources[source] = browserStatus{At: now, State: "running"}
	for i, queued := range b.queue {
		if queued.source == source {
			if mode == "clear" && queued.mode != "clear" {
				b.queue[i] = job
				if i == 0 && b.cancel != nil {
					b.cancel()
				}
			}
			return
		}
	}
	b.queue = append(b.queue, job)
	if len(b.queue) == 1 {
		b.live.wg.Add(1)
		go b.run()
	}
}

func (b *browserBridge) run() {
	defer b.live.wg.Done()
	b.mu.Lock()
	defer b.mu.Unlock()
	// Every completed or skipped job is visible before the next site runs.
	for ; len(b.queue) > 0; b.store.notifyAccounts() {
		if !b.ready() {
			for _, job := range b.queue {
				delete(b.sources, job.source)
			}
			b.queue = nil
			continue
		}
		job, read := b.queue[0], b.read
		if job.mode == "detached" {
			b.queue = b.queue[1:]
			continue
		}
		mode := job.mode
		if job.viaPlay != "" {
			card, _, err := b.googleCard(b.live.ctx, "", job.viaPlay)
			target := card.googleTarget()
			if err != nil || job.source != "gemini" || job.mode == "connect" && target != job.google {
				if job.mode == "refresh" && job.source == "gemini" && !errors.Is(err, errSubscriptionMismatch) {
					// No visit took place. Keep this wallet due for the next check.
					b.sources[job.source] = job.previous
				} else {
					_ = b.save(b.live.ctx, job.source, browserStatus{At: b.live.now().Unix(), State: "paused"})
				}
				b.queue = b.queue[1:]
				continue
			}
			// Check the live result against the preflight identity even if
			// local verification becomes unavailable during the site read.
			job.google = target
			b.queue[0] = job
			mode = "refresh-play"
		}
		// A preceding login can occupy the worker for several minutes.
		// Recheck the binding before visiting a site, without starting a
		// new cooldown for an attempt that never happened.
		if job.mode == "refresh" && b.skipVisit(b.live.ctx, job.source, b.live.now().Unix(), job.interval, job.manual, job.explicitSite) {
			b.sources[job.source] = job.previous
			b.queue = b.queue[1:]
			continue
		}
		timeout := 55 * time.Second
		if job.mode != "clear" {
			// Record the attempt before opening any website. An interrupted
			// login can still be cleared and cannot grant a new permission.
			p := browserStatus{At: b.live.now().Unix(), State: "skipped"}
			if job.mode == "connect" {
				p.State = "paused"
				if job.viaPlay == "" {
					timeout = 6 * time.Minute
				}
			} else {
				// Reserve the retry once before opening the site. A crash leaves
				// the same backoff as a failed read. Success clears the counter.
				link := b.links[job.source]
				link.failures = min(link.failures+1, 5)
				b.links[job.source] = link
			}
			if err := b.save(b.live.ctx, job.source, p); err != nil {
				b.queue = b.queue[1:]
				continue
			}
			b.sources[job.source] = browserStatus{At: p.At, State: "running"}
		}
		ctx, cancel := context.WithTimeout(b.live.ctx, timeout)
		b.cancel = cancel
		b.mu.Unlock()
		body, err := read(ctx, job.source, mode)
		b.mu.Lock()
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		cancel()
		b.cancel = nil
		if job != b.queue[0] {
			continue // disconnected while the reader was running
		}
		b.queue = b.queue[1:]
		if !b.ready() {
			delete(b.sources, job.source)
			continue
		}
		now := b.live.now()
		p := browserStatus{At: now.Unix(), State: "skipped"}
		if job.mode == "clear" {
			if err == nil {
				_, err = b.store.db.ExecContext(b.live.ctx, "DELETE FROM browser_sources WHERE source=?", job.source)
			}
			delete(b.sources, job.source)
			delete(b.links, job.source)
			if err != nil {
				p.State = "clear_failed"
				_ = b.save(b.live.ctx, job.source, p)
			}
			continue
		}
		if err == nil {
			p = b.observe(b.live.ctx, job, body, now)
		} else if job.mode == "connect" && err.Error() == "login_timeout" {
			p.State = "login_timeout"
		} else if err.Error() == "login_required" || err.Error() == "login_timeout" {
			p.State = "paused"
		}
		// A cancelled or unreadable re-login does not reauthorize the
		// previous account. Only a verified login may resume passive reads.
		if job.mode == "connect" && p.State == "skipped" && b.links[job.source].synced > 0 {
			p.State = "paused"
		}
		_ = b.save(b.live.ctx, job.source, p)
	}
}
