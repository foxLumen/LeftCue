package local

import (
	"io"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"leftcue/internal/collect"
	"leftcue/internal/pricing"
)

func TestSparsePrices(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	start := time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC).Unix()
	r := pricing.Rule{Model: "gpt-example", Tier: "standard", Currency: "USD", Base: pricing.Rates{Input: 10, Read: 1, Output: 30}}
	apply := func(at int64, want bool, rules ...pricing.Rule) {
		t.Helper()
		got, err := s.applyPrice(ctx, "openai", at, at, rules)
		if err != nil || got != want {
			t.Fatalf("apply %v: %v %v", at, got, err)
		}
	}
	count := func(n int) {
		t.Helper()
		var rows int
		if err := s.db.QueryRow("SELECT count(*) FROM model_prices WHERE model='gpt-example'").Scan(&rows); err != nil || rows != n {
			t.Fatalf("versions %d, want %d: %v", rows, n, err)
		}
	}
	apply(start, true, r)
	for i := int64(1); i < 366; i++ {
		apply(start+86400*i, false, r)
	}
	count(1)
	cut := start + 366*86400 + 1800
	tx, n, err := s.beginUsage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	event := func(id string, at int64) collect.Event {
		return collect.Event{ID: id, Agent: "Codex", At: at, Provider: "OpenAI API", Model: r.Model, Input: 100000, Cached: 80000, ReadKnown: true, Output: 10000}
	}
	if err = insertEvents(ctx, tx, "file", []collect.Event{event("old", start-1), event("before", cut-1), event("after", cut), {ID: "unsplit", Agent: "Codex", At: cut, Provider: "OpenAI API", Model: r.Model, Unsplit: 1}}); err != nil {
		t.Fatal(err)
	}
	if err = commitUsage(ctx, tx, n); err != nil {
		t.Fatal(err)
	}
	if err = s.rebuildHours(ctx); err != nil {
		t.Fatal(err)
	}
	check := func(past, want float64) {
		t.Helper()
		rows, err := s.Rows(ctx)
		if err != nil || len(rows) != 2 || math.Abs(rows[0].CostUSD-past) > 1e-8 || rows[0].Inferred != 1 || math.Abs(rows[1].CostUSD-want) > 1e-8 || rows[1].Calls != 3 || rows[1].PricedUSD != 2 {
			t.Fatalf("unexpected values: %+v %v", rows, err)
		}
		checkHours(t, s, rows)
	}
	check(.58, 1.16)
	first := r
	r.Base = pricing.Rates{Input: 5, Read: .5, Output: 15}
	changed, err := s.applyPrice(ctx, "openai", cut+30, cut, []pricing.Rule{r})
	if err != nil || !changed {
		t.Fatalf("official boundary %v %v", changed, err)
	}
	check(.29, .87)
	count(2)
	apply(cut+40, true, first)
	count(3)
	check(.58, .87)
	if _, err = s.applyPrice(ctx, "openai", cut+50, cut+50, []pricing.Rule{r, {Model: "bad"}}); err == nil {
		t.Fatal("accepted malformed feed")
	}
	count(3)
	apply(cut+60, false, first)
	count(3)
}

func TestPriceCheckAndFX(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	now := time.Now().UTC().Unix()
	for i := 0; i < 3; i++ {
		yes, err := s.reserveCheck(ctx, "openai", now+int64(i)*43200)
		if err != nil || yes != (i != 1) {
			t.Fatal(i, yes, err)
		}
	}
	day := 20811
	rates := map[int]float64{day - 1200: 8, day - 31: 7, day: 6.9}
	// At most one series per calendar year, also for historical imports.
	if changed, err := s.applyFX(ctx, rates); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if changed, err := s.applyFX(ctx, rates); err != nil || changed {
		t.Fatal(changed, err)
	}
	var n int
	if err := s.db.QueryRow("SELECT count(*) FROM exchange_rates").Scan(&n); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if err := s.db.QueryRow("SELECT count(*) FROM price_poll").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func TestOfflinePriceBaseline(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	tx, n, err := s.beginUsage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	e := collect.Event{ID: "example", Agent: "Codex", Provider: "ChatGPT 订阅", Model: "gpt-6.3-astra", At: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).Unix(), Input: 100000, ReadKnown: true}
	if err := insertEvents(ctx, tx, "native", []collect.Event{e}); err != nil {
		t.Fatal(err)
	}
	if err := insertEvents(ctx, tx, "copy", []collect.Event{e}); err != nil {
		t.Fatal(err)
	}
	if err := commitUsage(ctx, tx, n); err != nil {
		t.Fatal(err)
	}
	s.UseCacheOnly()
	s.RunPriceSync(ctx)
	rows, err := s.Rows(ctx)
	if err != nil || len(rows) != 1 || rows[0].CostUSD != .8 || rows[0].PricedCNY != 1 || rows[0].Inferred != 1 || rows[0].Calls != 1 {
		t.Fatalf("offline dedup: %+v %v", rows, err)
	}
	checkHours(t, s, rows)
	var count int
	if err := s.db.QueryRow("SELECT count(*) FROM price_poll").Scan(&count); err != nil || count != 0 {
		t.Fatalf("offline polling %d: %v", count, err)
	}
}

func TestHistoricalFXBeforeBackfill(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	if ok, err := s.applyFX(ctx, map[int]float64{20000: 7.2, 20001: 7.1, 20002: 7.05}); !ok || err != nil {
		t.Fatal(ok, err)
	}
	book, err := loadPrices(ctx, s.reader)
	if err != nil {
		t.Fatal(err)
	}
	var e pricing.Estimate
	book.Charge(&e, "OpenAI API", "gpt-6.3-astra", false, pricing.Request{20001 * 86400, 125000, 0, 0, 0})
	if e.CostCNY != 7.1 {
		t.Fatal(e)
	}
}

func TestPriceTierUpgrade(t *testing.T) {
	for _, agent := range []string{"Codex", "Grok API"} {
		t.Run(agent, func(t *testing.T) {
			s := openTest(t)
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "log.jsonl")
			if err := os.WriteFile(path, []byte("event"), 0600); err != nil {
				t.Fatal(err)
			}
			fresh := false
			src := collect.Source{Agent: agent, Parse: func(_ string, _ io.Reader, emit func(collect.Event), _ func(collect.Quota)) error {
				emit(collect.Event{ID: "id", At: historyStart().Unix() + 3, Agent: agent, Model: "gpt-6.3-astra", Provider: "OpenAI API", UnpricedTier: fresh, Input: 125000, Output: 4})
				return nil
			}}
			if _, err := s.importFile(ctx, src, path); err != nil {
				t.Fatal(err)
			}
			if _, err := s.db.Exec("UPDATE files SET stamp=replace(stamp,':tier-v1',''); UPDATE events SET rowid=801"); err != nil {
				t.Fatal(err)
			}
			fresh = true
			if ok, err := s.importFile(ctx, src, path); err != nil || !ok {
				t.Fatal("did not recheck tier", ok, err)
			}
			var id int64
			if err := s.db.QueryRow("SELECT rowid FROM events WHERE unpriced_tier=1").Scan(&id); err != nil || id != 801 {
				t.Fatal("did not preserve identity", id, err)
			}
			if rows, err := s.Rows(ctx); err != nil || len(rows) != 1 || rows[0].Total != 125004 || rows[0].PricedUSD != 0 {
				t.Fatal(rows, err)
			}
			if ok, err := s.importFile(ctx, src, path); err != nil || ok {
				t.Fatal("replayed twice", ok, err)
			}
		})
	}
}

func TestPriceFromGrokReceiptAndNativeUsage(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	priority := true
	e := collect.Event{ID: "x", At: historyStart().Unix() + 1, Model: "grok-4.7", Agent: "Grok CLI", Provider: "Grok API", Input: 125000, Fast: &priority}
	add := func(name string, want float64) {
		t.Helper()
		tx, n, err := s.beginUsage(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if err := insertEvents(ctx, tx, name, []collect.Event{e}); err != nil {
			t.Fatal(err)
		}
		if err := commitUsage(ctx, tx, n); err != nil {
			t.Fatal(err)
		}
		rows, err := s.Rows(ctx)
		if err != nil || len(rows) != 1 || rows[0].CostUSD != want || rows[0].Total != 125000 {
			t.Fatal(name, rows, err)
		}
		checkHours(t, s, rows)
	}
	add("export", .5)
	e.Fast = nil
	e.Agent = "Pi"
	e.Session = "pi"
	add("native", .5)
	e.Agent = "Grok CLI"
	e.Session = ""
	e.Fast = new(bool)
	add("conflict", 0)
}

// Uses public documents only, never normal user configuration or live accounts.
// LEFTCUE_PRICE_LIVE=1 go test ./internal/local -run TestPublicPriceFeeds -count=1 -v
func TestPublicPriceFeeds(t *testing.T) {
	if os.Getenv("LEFTCUE_PRICE_LIVE") != "1" {
		t.Skip("offline by default")
	}
	s := openTest(t)
	ctx := t.Context()
	for _, source := range priceSources {
		t.Run(source.name, func(t *testing.T) {
			raw, err := fetchPrice(ctx, source.url)
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now().Unix()
			if source.parse == nil {
				rates, err := pricing.ParseFX(raw)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = s.applyFX(ctx, rates); err != nil {
					t.Fatal(err)
				}
				if changed, err := s.applyFX(ctx, rates); changed || err != nil {
					t.Fatal(changed, err)
				}
				t.Logf("%d published days", len(rates))
				return
			}
			rules, err := source.parse(raw)
			if err != nil {
				t.Fatal(err)
			}
			changed, err := s.applyPrice(ctx, source.name, now, now, rules)
			if err != nil {
				t.Fatal(err)
			}
			if again, err := s.applyPrice(ctx, source.name, now+86400, now+86400, rules); err != nil || again {
				t.Fatal("duplicate", again, err)
			}
			t.Logf("%d tariff rows, delta from baseline: %v", len(rules), changed)
		})
	}
	for _, q := range []string{"SELECT COUNT(*) FROM model_prices", "SELECT COUNT(*) FROM exchange_rates", "SELECT SUM(length(rates)) FROM exchange_rates", "SELECT SUM(length(terms)) FROM model_prices"} {
		var n int
		if err := s.db.QueryRow(q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		t.Log(q, n)
	}
}

func TestUpgradePricingAndHours(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	if _, err := s.db.Exec("DELETE FROM model_prices WHERE source IN ('build','anthropic')"); err != nil {
		t.Fatal(err)
	}
	tx, n, err := s.beginUsage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 9, 10, 0, 0, 0, 0, time.UTC).Unix()
	e := collect.Event{ID: "a", At: at, Agent: "Antigravity", Provider: "Google 订阅", Model: "claude-opus-5-5-medium", Input: 100000, Cached: 80000, ReadKnown: true, Output: 10000}
	if err = insertEvents(ctx, tx, "old", []collect.Event{e}); err != nil {
		t.Fatal(err)
	}
	if err = commitUsage(ctx, tx, n); err != nil {
		t.Fatal(err)
	}
	if err = s.rebuildHours(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("UPDATE hourly_state SET format=4"); err != nil {
		t.Fatal(err)
	}
	// A preexisting quote with a different timestamp must not be replaced.
	if _, err = s.db.Exec("UPDATE model_prices SET effective=42 WHERE source='grok' AND model='grok-4.6'"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = initPrices(s.db); err != nil {
			t.Fatal(err)
		}
	}
	var count int
	if err = s.db.QueryRow("SELECT count(*) FROM model_prices WHERE source='grok' AND model='grok-4.6' AND effective<>42").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	if err = s.rebuildHours(ctx); err != nil {
		t.Fatal(err)
	}
	rows, err := s.Rows(ctx)
	if err != nil || len(rows) != 1 || rows[0].PricedTokensCNY != 110000 || rows[0].PricedTokensUSD != 110000 || math.Abs(rows[0].CostUSD-.296) > 1e-9 {
		t.Fatalf("historical price: %+v %v", rows, err)
	}
	checkHours(t, s, rows)
}

func TestSupplementarySeed(t *testing.T) {
	s := openTest(t)
	b, err := loadPrices(t.Context(), s.reader)
	if err != nil {
		t.Fatal(err)
	}
	q := pricing.Request{1, 100000, 50000, 0, 10000}
	for _, tc := range []struct {
		p, m  string
		usd   float64
		blend int64
	}{
		{"Cursor 订阅", "auto", .1225, 1},
		{"Grok 订阅", "grok-bot-default", .185, 1},
		{"Cursor 订阅", "cursor-grok-4.5-high-fast", .43, 0},
		{"Cursor 订阅", "composer-2.5-fast", .325, 0},
		{"Google 订阅", "gemini-4-neon-control", .3075, 0},
		{"ChatGPT 订阅", "codex-auto-review", .2875, 0},
		{"ChatGPT 订阅", "codex-unpublished", 0, 0},
		{"Cursor 订阅", "composer-2", .06, 0},
		{"Cursor 订阅", "composer-2-fast", .1675, 0},
		{"DGX 本地", "local", 0, 0},
	} {
		var e pricing.Estimate
		b.Charge(&e, tc.p, tc.m, false, q)
		if math.Abs(e.CostUSD-tc.usd) > 1e-9 || e.Blended != tc.blend {
			t.Errorf("%v, got %+v", tc, e)
		}
	}
}

func TestReferenceHistoryRebuild(t *testing.T) {
	s := openTest(t)
	ctx := t.Context()
	ts := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC).Unix()
	tx, n, err := s.beginUsage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	tests := []struct {
		p, m                    string
		local, review, composer int64
		cny, usd                float64
	}{
		{"DGX 本地", "Qwen3.8-27B", 1, 0, 0, .3, 0},
		{"DGX 本地", "Qwen4-35B-A3B", 1, 0, 0, .045, 0},
		{"ChatGPT 订阅", "codex-auto-review", 0, 1, 0, 0, .2875},
		{"Cursor 订阅", "composer-2", 0, 0, 1, 0, .06},
		{"Cursor 订阅", "composer-2-fast", 0, 0, 1, 0, .1675},
	}
	for i, v := range tests {
		e := collect.Event{ID: v.m, Agent: "Pi", At: ts + int64(i)*3600, Provider: v.p, Model: v.m, Input: 100000, ReadKnown: true, Cached: 50000, Output: 10000}
		if err = insertEvents(ctx, tx, "history", []collect.Event{e}); err != nil {
			t.Fatal(err)
		}
	}
	if err = commitUsage(ctx, tx, n); err != nil {
		t.Fatal(err)
	}
	if err = s.rebuildHours(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("UPDATE hourly_state SET format=5;UPDATE hourly_rows SET payload='[]'"); err != nil {
		t.Fatal(err)
	}
	if err = s.rebuildHours(ctx); err != nil {
		t.Fatal(err)
	}
	rows, err := queryRows(ctx, s.reader)
	if err != nil || len(rows) != len(tests) {
		t.Fatal(err, len(rows))
	}
	for i, r := range rows {
		v := tests[i]
		if r.Model != v.m || r.PricedTokensCNY != 110000 || r.PricedTokensUSD != 110000 || r.Inferred != 1 || r.LocalReference != v.local || r.ReviewReference != v.review || r.ComposerReference != v.composer || (v.usd != 0 && math.Abs(r.CostUSD-v.usd) > 1e-9) || (v.cny != 0 && math.Abs(r.CostCNY-v.cny) > 1e-9) {
			t.Fatal(v, r)
		}
	}
	checkHours(t, s, rows)
	var invalid int
	if err = s.db.QueryRow("SELECT count(*) FROM hourly_rows WHERE payload='[]'").Scan(&invalid); err != nil || invalid > 0 {
		t.Fatal(invalid, err)
	}
}
