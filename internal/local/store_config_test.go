package local

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"leftcue/internal/collect"
)

func TestStateGroupsByModelConfiguration(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	on, off := true, false
	// Keep the model, directory, agent and hour identical across all requests.
	events := []collect.Event{
		{ID: "a", Provider: "ChatGPT 订阅", Effort: "high", Fast: &on, Input: 10, Cached: 3, Output: 5, TTFTms: 100, GenerationMS: 500},
		{ID: "b", Provider: "ChatGPT 订阅", Effort: "high", Fast: &on, Output: 7, GenerationMS: 250, Estimated: true},
		{ID: "c", Provider: "ChatGPT 订阅", Effort: "high", Fast: &off, Output: 11, TTFTms: 200},
		{ID: "d", Provider: "ChatGPT 订阅", Effort: "high", Output: 13},
		{ID: "e", Provider: "ChatGPT 订阅", Effort: "low", Fast: &off, Output: 17},
		{ID: "f", Provider: "ChatGPT 订阅", Output: 19},
		{ID: "g", Provider: "OpenAI API", Effort: "high", Fast: &off, Output: 23},
	}
	for i := range events {
		e := &events[i]
		e.At, e.Agent, e.Dir, e.Model = historyStart().Unix()+int64(i), "Codex", "/tmp/demo", "shared"
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = insertEvents(ctx, tx, "original", events); err != nil {
		t.Fatal(err)
	}
	// A fork without configuration metadata must not count a second time.
	fork := events[0]
	fork.Effort, fork.Fast = "", nil
	if err = insertEvents(ctx, tx, "fork", []collect.Event{fork}); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}

	const host = "127.0.0.1:18426"
	s.SetCatalog([]collect.ModelSpec{{Provider: "ChatGPT 订阅", ID: "unused", Efforts: []string{"high"}, Fast: true}})
	h := s.Handler(host, fstest.MapFS{}, func() bool { return false })
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "http://"+host+"/api/state", nil))
	var data struct {
		Catalog []collect.ModelSpec `json:"catalog"`
		Rows    []struct {
			Row
			// Distinguish an explicit empty string or null from a missing field.
			Effort *string         `json:"effort"`
			Fast   json.RawMessage `json:"fast"`
		} `json:"rows"`
	}
	if err = json.Unmarshal(w.Body.Bytes(), &data); err != nil || w.Code != 200 {
		t.Fatal(w.Code, err)
	}
	type config struct{ provider, effort, fast string }
	if len(data.Catalog) != 1 || data.Catalog[0].ID != "unused" || !data.Catalog[0].Fast {
		t.Fatal("catalog must be independent of usage", data.Catalog)
	}
	type totals struct{ calls, tokens, ttftSamples, ttftMS int64 }
	want := map[config]totals{
		{"ChatGPT 订阅", "high", "true"}:  {2, 22, 1, 100},
		{"ChatGPT 订阅", "high", "false"}: {1, 11, 1, 200},
		{"ChatGPT 订阅", "high", "null"}:  {1, 13, 0, 0},
		{"ChatGPT 订阅", "low", "false"}:  {1, 17, 0, 0},
		{"ChatGPT 订阅", "", "null"}:      {1, 19, 0, 0},
		{"OpenAI API", "high", "false"}: {1, 23, 0, 0},
	}
	for _, r := range data.Rows {
		if r.Effort == nil || r.Model != "shared" || r.Total != r.Input+r.Output {
			t.Fatal("incomplete row", r)
		}
		k := config{r.Provider, *r.Effort, string(r.Fast)}
		got := totals{r.Calls, r.Total, r.TTFTSamples, r.TTFTms}
		if expected, ok := want[k]; !ok || got != expected {
			t.Fatalf("bucket %+v: got %+v, want %+v", k, got, expected)
		}
		delete(want, k)
		if k.fast == "true" {
			if r.Input != 10 || r.Cached != 3 || r.Output != 12 || r.GenerationMS != 750 ||
				r.GeneratedTokens != 12 || r.TPSSamples != 2 || r.EstimatedSamples != 1 {
				t.Fatal("incorrectly aggregated requests", r)
			}
		} else if r.TPSSamples != 0 || r.GeneratedTokens != 0 || r.GenerationMS != 0 || r.EstimatedSamples != 0 {
			t.Fatal("timing crossed configuration boundaries", r)
		}
	}
	if len(want) != 0 {
		t.Fatal("missing configurations", want)
	}
}
