package local

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"leftcue/internal/collect"
)

func testSnapshot(id string) collect.Quota {
	count := 3
	return collect.Quota{ID: "codex-" + collect.Hash(id), Provider: "ChatGPT", Source: "codex", Tier: "plus",
		Limits: []collect.Limit{{Name: "5 小时", Left: 55}}, CardCount: &count, Cards: []collect.ResetBatch{{Count: 2, Expires: 1990000000}},
		Until: 1990000001, Renewal: "auto"}
}
func TestQuotaIdentityFailureAndPartial(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	if _, err := s.db.Exec(`INSERT INTO quotas VALUES('log','codex',1,'{"id":"codex","provider":"ChatGPT","at":1}')`); err != nil {
		t.Fatal(err)
	}
	old := testSnapshot("first")
	now := time.Unix(1800000000, 0)
	read := old
	var failure error
	reader := QuotaReader{Source: "codex", Read: func(ctx context.Context) (collect.Quota, error) { return read, failure }}
	syncer, err := NewQuotaSync(ctx, s, []QuotaReader{reader})
	if err != nil {
		t.Fatal(err)
	}
	syncer.now = func() time.Time { return now }
	run := func() []collect.Quota {
		t.Helper()
		if !syncer.Start(false) {
			t.Fatal("not due", syncer.Status())
		}
		syncer.Wait()
		if syncer.Start(true) {
			t.Fatal("manual refresh should respect cooldown")
		}
		rows, err := s.quotasAt(ctx, now.Unix())
		if err != nil || len(rows) == 0 {
			t.Fatal(err, rows)
		}
		now = now.Add(quotaInterval)
		return rows
	}
	rows := run()
	if len(rows) != 1 || rows[0].ID != old.ID || rows[0].Stale {
		t.Fatal("journal duplicate", rows)
	}
	firstAt := rows[0].At
	failure = errors.New("sensitive error must not be stored")
	rows = run()
	if !rows[0].Failed || !rows[0].Stale || rows[0].At != firstAt || *rows[0].CardCount != 3 {
		t.Fatal(rows)
	}
	failure = nil
	read = testSnapshot("first")
	read.CardCount = nil
	read.Cards = nil
	read.Tier = ""
	read.Renewal = ""
	read.Until = 0
	rows = run()
	if rows[0].Failed || !rows[0].Partial || rows[0].At == firstAt || !strings.Contains(strings.Join(rows[0].Previous, ","), "cardCount") || rows[0].Tier != "plus" || rows[0].Until != old.Until || len(rows[0].Cards) != 1 {
		t.Fatal(rows)
	}
	zero := 0
	read.CardCount = &zero
	rows = run()
	if rows[0].CardCount == nil || *rows[0].CardCount != 0 || len(rows[0].Cards) != 0 {
		t.Fatal("zero must override dates", rows)
	}
	read = testSnapshot("other")
	read.CardCount = nil
	read.Cards = nil
	read.Tier = ""
	read.Until = 0
	read.Renewal = ""
	rows = run()
	if len(rows) != 2 || rows[0].ID != read.ID || rows[0].Inactive || rows[0].CardCount != nil || rows[0].Tier != "" || rows[0].Until != 0 || !rows[1].Inactive || !rows[1].Stale {
		t.Fatal("leaked between accounts", rows)
	}
	read = old
	read.Tier = "pro"
	read.Until = 0
	read.Renewal = ""
	rows = run()
	if len(rows) != 2 || rows[0].Tier != "pro" || rows[0].Until != 0 || rows[0].Inactive {
		t.Fatal("tier change", rows)
	}
	rows, err = s.quotasAt(ctx, now.Add(quotaInterval).Unix())
	if err != nil || !rows[0].Stale {
		t.Fatal("old snapshot", rows, err)
	}
}
func TestQuotaUnidentifiedAccount(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	v := collect.Quota{ID: "agy-current", Source: "agy", Provider: "Google", Unidentified: true, Tier: "pro", At: 1}
	p := Poll{Source: "agy"}
	if err := s.saveQuota(ctx, p, &v); err != nil {
		t.Fatal(err)
	}
	v.Tier = ""
	v.Limits = []collect.Limit{{Name: "weekly", Left: 0}}
	v.At = 2
	if err := s.saveQuota(ctx, p, &v); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.quotasAt(ctx, 3); err != nil || len(rows) != 1 || rows[0].Tier != "" || rows[0].Limits[0].Left != 0 {
		t.Fatal(rows, err)
	}
	v.ID = "agy-" + collect.Hash("stable")
	v.Unidentified = false
	if err := s.saveQuota(ctx, p, &v); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.quotasAt(ctx, 3); err != nil || len(rows) != 1 || rows[0].ID != v.ID {
		t.Fatal(rows, err)
	}
}
func TestQuotaBackoffAndRestart(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	now := time.Unix(1800000000, 0)
	tries := 0
	for i := 0; i < 5; i++ {
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		reader := QuotaReader{Source: "agy", Read: func(ctx context.Context) (collect.Quota, error) {
			tries++
			return collect.Quota{}, errors.New("not available")
		}}
		syncer, err := NewQuotaSync(ctx, s, []QuotaReader{reader})
		if err != nil {
			t.Fatal(err)
		}
		syncer.now = func() time.Time { return now }
		if i > 0 {
			if syncer.Start(true) || syncer.Start(false) {
				t.Fatal("restart bypassed retry")
			}
			now = now.Add(time.Second)
		}
		if !syncer.Start(false) {
			t.Fatal("never retried", i)
		}
		syncer.Wait()
		delay := min(time.Minute<<i, 15*time.Minute)
		if n := syncer.Status().Sources[0].Next; n != now.Add(delay).Unix() {
			t.Fatal(i, n)
		}
		now = now.Add(delay - time.Second)
		s.Close()
	}
	if tries != 5 {
		t.Fatal(tries)
	}
}
func TestQuotaHTTPReadIsPassive(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := openTest(t)
	entered := make(chan struct{})
	q, err := NewQuotaSync(ctx, s, []QuotaReader{{Source: "codex", Read: func(ctx context.Context) (collect.Quota, error) {
		close(entered)
		<-ctx.Done()
		return collect.Quota{}, ctx.Err()
	}}})
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler(grokTestHost, fstest.MapFS{}, func() bool { return false }, q)
	send := func(method, path, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, grokTestOrigin+"/api/"+path, nil)
		r.Header.Set("Origin", origin)
		r.Header.Set("X-LeftCue", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := send("GET", "quotas", grokTestOrigin); w.Code != 200 || !json.Valid(w.Body.Bytes()) || q.Status().Running {
		t.Fatal(w)
	}
	if w := send("POST", "refresh-quotas", "https://other.invalid"); w.Code != http.StatusForbidden {
		t.Fatal("accepted cross-origin")
	}
	if w := send("POST", "refresh-quotas", grokTestOrigin); !strings.Contains(w.Body.String(), `"started":true`) {
		t.Fatal(w)
	}
	<-entered
	if q.Start(true) {
		t.Fatal("parallel refresh")
	}
	if w := send("GET", "quotas", grokTestOrigin); !strings.Contains(w.Body.String(), `"running":true`) {
		t.Fatal(w)
	}
	cancel()
	q.Wait()
	if q.Status().Running || q.Status().Sources[0].Failures != 0 {
		t.Fatal(q.Status())
	}
	s.UseCacheOnly()
	offline, err := NewQuotaSync(context.Background(), s, q.readers)
	if err != nil || offline.Start(true) || len(offline.Status().Sources) != 0 {
		t.Fatal(err)
	}
}
func TestManualQuotaLinks(t *testing.T) {
	zero := 0
	a := Account{ID: "a", LinkedID: "codex-" + collect.Hash("example"), Provider: "ChatGPT", Type: "subscription", Alias: "local", CardCount: &zero}
	valid := func(accounts ...Account) bool { return (Preferences{Accounts: accounts}).valid() }
	b := a
	b.ID = "b"
	if !valid(a) || valid(a, b) {
		t.Fatal("duplicate binding")
	}
	b.Provider = "Google"
	if valid(b) {
		t.Fatal("provider mismatch")
	}
	b.LinkedID = "agy-current"
	if valid(b) {
		t.Fatal("anonymous link")
	}
	b.LinkedID = "agy-" + collect.Hash("example")
	credits := 0.0
	b.Credits = &credits
	if !valid(a, b) {
		t.Fatal("missing zero")
	}
	credits = -1
	if valid(b) {
		t.Fatal("negative credits")
	}
}

func TestProfileFieldsStayLocalAndSeparate(t *testing.T) {
	s := openTest(t)
	h := s.Handler(grokTestHost, fstest.MapFS{}, func() bool { return false })
	a := Account{ID: "personal", Provider: "ChatGPT", Type: "subscription", Alias: "alias", Email: "demo@example.invalid"}
	write := func(account Account, revision int64) int {
		raw, err := json.Marshal(Preferences{Revision: revision, Accounts: []Account{account}})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPut, grokTestOrigin+"/api/accounts", strings.NewReader(string(raw)))
		r.Header.Set("X-LeftCue", "1")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", grokTestOrigin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if write(a, 0) != 200 {
		t.Fatal("valid account rejected")
	}
	b := a
	b.Email = "bad"
	if write(b, 1) != 400 {
		t.Fatal("malformed email")
	}
	q := testSnapshot("first")
	q.DisplayName = "Example"
	q.Email = "separate@example.invalid"
	if err := s.saveQuota(context.Background(), Poll{Source: "codex"}, &q); err != nil {
		t.Fatal(err)
	}
	rows, err := s.Quotas(context.Background())
	if err != nil || len(rows) != 1 || rows[0].DisplayName != q.DisplayName || rows[0].Email != q.Email {
		t.Fatal("lost supplied fields", err)
	}
	next := testSnapshot("first")
	preserveQuota(&next, q)
	if next.Email != "" || next.DisplayName != "" {
		t.Fatal("reused an unconfirmed profile")
	}
	p, err := s.preferences(context.Background())
	if err != nil || p.Revision != 1 || len(p.Accounts) != 1 || p.Accounts[0].Email != a.Email || p.Accounts[0].Alias != a.Alias {
		t.Fatal("misattributed profile")
	}
}

func TestRetiredUsernamesRemainLocalToOriginalManualRecord(t *testing.T) {
	s := openTest(t)
	h := s.Handler(grokTestHost, fstest.MapFS{}, func() bool { return false })
	const legacy = `[
		{"id":"one","provider":"Google","type":"subscription","alias":"same","username":"legacy-one","email":"demo@example.invalid"},
		{"id":"two","provider":"Google","type":"subscription","alias":"same","username":"legacy-two","email":"demo@example.invalid"}
	]`
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("UPDATE preferences SET payload=? WHERE id=1", legacy); err != nil {
		t.Fatal(err)
	}
	if err := s.migrateIdentities(tx, true); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	q := testSnapshot("old")
	q.DisplayName, q.Email = "Demo Name", "demo@example.invalid"
	if err := s.saveQuota(context.Background(), Poll{Source: "codex"}, &q); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE account_snapshots SET payload=json_set(payload,'$.username','legacy-auto')`); err != nil {
		t.Fatal(err)
	}
	call := func(method, path, body string, status int) string {
		t.Helper()
		r := httptest.NewRequest(method, grokTestOrigin+path, strings.NewReader(body))
		r.Header.Set("X-LeftCue", "1")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", grokTestOrigin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		raw := w.Body.String()
		if w.Code != status || strings.Contains(raw, "username") || strings.Contains(raw, "legacy-") {
			t.Fatalf("%s %s returned status %d or leaked a retired field", method, path, w.Code)
		}
		return raw
	}
	for _, path := range []string{"/api/state", "/api/quotas"} {
		raw := call(http.MethodGet, path, "", 200)
		if !strings.Contains(raw, "Demo Name") || !strings.Contains(raw, q.Email) {
			t.Fatal("unrelated profile fields missing")
		}
	}
	const edit = `{"revision":0,"accounts":[
		{"id":"two","provider":"Google","type":"subscription","alias":"renamed"},
		{"id":"new","provider":"Google","type":"subscription","alias":"same","email":"demo@example.invalid"},
		{"id":"one","provider":"Google","type":"subscription","alias":"same","tag":"updated"}
	]}`
	call(http.MethodPut, "/api/accounts", strings.Replace(edit, `"id":"one"`, `"id":"one","username":"injected"`, 1), 400)
	call(http.MethodPut, "/api/accounts", edit, 200)
	call(http.MethodPut, "/api/accounts", edit, 409)
	call(http.MethodGet, "/api/state", "", 200)
	var payload []byte
	if err := s.db.QueryRow("SELECT payload FROM preferences WHERE id=1").Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var records []struct{ ID, Username, Tag, Alias string }
	if err := json.Unmarshal(payload, &records); err != nil || len(records) != 3 ||
		records[0].ID != "two" || records[0].Username != "legacy-two" || records[0].Alias != "renamed" ||
		records[1].ID != "new" || records[1].Username != "" ||
		records[2].ID != "one" || records[2].Username != "legacy-one" || records[2].Tag != "updated" {
		t.Fatal("local legacy data lost or transferred to another ID")
	}
}

func TestSubscriptionWithMissingCodexProfile(t *testing.T) {
	for _, single := range []bool{true, false} {
		b := testBridge(t)
		a := testSnapshot("member")
		a.ProviderAccountID = "verified-workspace"
		a.Until, a.Renewal = 0, ""
		a.At = b.now.Unix()
		a.Email, a.DisplayName = "member@example.invalid", "Sample"
		a.Subscription = &collect.SubscriptionDate{Source: "chatgpt", Tier: a.Tier, At: a.At, Date: "2039-01-01", Renewal: "auto"}
		saveMemberFixture(t, b.store, a)
		v := a
		v.Email, v.DisplayName, v.Subscription = "", "", nil
		v.Limits = []collect.Limit{{Name: "5 小时", Left: 29.5}}
		b.attachReaders(QuotaReader{Source: "codex", Read: func(context.Context) (collect.Quota, error) { return v, nil }})
		for i := 0; i < 2; i++ {
			b.now = b.now.Add(10 * time.Minute)
			if i == 1 {
				v.Email = a.Email
			}
			if single {
				b.refreshOne(a.ID, "")
			} else {
				b.live.Start(false)
			}
			b.live.Wait()
			got := quotaByID(t, b.store, a.ID, b.now)
			if got.At != b.now.Unix() || got.Limits[0].Left != 29.5 || got.Subscription == nil || got.Email != a.Email || got.DisplayName != a.DisplayName {
				t.Fatal("lost previously verified profile")
			}
			_, err := b.store.activeSubscriber(b.live.ctx, b.store.db, "codex", a.ID, b.now.Unix())
			if (err != nil) != (i == 0) {
				t.Fatal("historic email used for binding or not recovered")
			}
		}
	}
}
