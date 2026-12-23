package collect

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func TestOrcaCatalog(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "Library", "Application Support", "orca")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "agent-model-catalog.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE "rows"(seq INTEGER PRIMARY KEY, value TEXT)`); err != nil {
		t.Fatal(err)
	}
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1), zstd.WithWindowSize(2<<20))
	if err != nil {
		t.Fatal(err)
	}
	pack := func(s string) string {
		t.Helper()
		// Flush before closing to preserve Orca's streaming window declaration
		// even for a catalog much smaller than the decoder's output limit.
		var buf bytes.Buffer
		enc.Reset(&buf)
		if _, err := enc.Write([]byte(s)); err != nil {
			t.Fatal(err)
		}
		if err := enc.Flush(); err != nil {
			t.Fatal(err)
		}
		if err := enc.Close(); err != nil {
			t.Fatal(err)
		}
		var header zstd.Header
		if header.Decode(buf.Bytes()) != nil || header.WindowSize != 2<<20 {
			t.Fatal("fixture does not match the Orca frame format")
		}
		return "z1:" + base64.StdEncoding.EncodeToString(buf.Bytes())
	}
	for _, v := range []string{
		pack(`{"agent":"pi","discovered":{"at":40,"models":[
			{"id":"zhipu-api/glm-5.3-flash","efforts":[{"value":"off"},{"value":"high"},{"value":"high"}]},
			{"id":"zhipu-api/glm-5.3-flash"},
			{"id":"dgx-qwen/Qwen4-35B-A3B"},
			{"id":"unknown/ignore"},
			{"id":"dgx-qwen/nested/ignore"},
			{"id":"missing-provider"}
		]}}`),
		pack(`{"agent":"cursor","discovered":{"at":10,"models":[
			{"id":"default"},
			{"id":"grok-4.6","defaultEffort":"high","efforts":[{"value":"low"},{"value":"high"},{"value":"xhigh"}],"supportsFastMode":true},
			{"id":"composer-2.5","supportsFastMode":true}
		]},"configured":{"modelId":"ignore"}}`),
		pack(`{"agent":"cursor","discovered":{"at":5,"models":[{"id":"outdated"}]}}`),
		pack(`{"agent":"unrelated","discovered":{"at":100,"models":[{"id":"ignore"}]}}`),
		pack(`{"agent":"cursor","discovered":{"at":200,"models":[{"id":"over-limit"}]},"padding":"` + strings.Repeat("x", orcaCatalogMaxDecoded) + `"}`),
		pack(`{"agent":"pi","configured":{"modelId":"ignore"}}`),
		"unknown:format", "z1:!!!", "z1:AAAA", pack("{"),
	} {
		if _, err := db.Exec(`INSERT INTO "rows"(value) VALUES(?)`, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := []ModelSpec{
		{Provider: "未识别", Agent: "Cursor", ID: "grok-4.6", Efforts: []string{"low", "high", "xhigh"}, Fast: true},
		{Provider: "未识别", Agent: "Cursor", ID: "composer-2.5", Fast: true},
		{Provider: "智谱 API", ID: "glm-5.3-flash", Efforts: []string{"off", "high"}},
		{Provider: "DGX 本地", ID: "Qwen4-35B-A3B"},
	}
	if got := orcaCatalog(home); !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected model catalog %+v", got)
	}
	after, err := os.ReadFile(path)
	entries, readErr := os.ReadDir(dir)
	if err != nil || readErr != nil || !bytes.Equal(before, after) || len(entries) != 1 {
		t.Fatal("modified Orca catalog or created sidecar")
	}
}

func TestOrcaCatalogUnavailable(t *testing.T) {
	home := t.TempDir()
	if len(orcaCatalog(home)) != 0 {
		t.Fatal("missing catalog should be ignored")
	}
	dir := filepath.Join(home, "Library", "Application Support", "orca")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "agent-model-catalog.db"), []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if len(orcaCatalog(home)) != 0 {
		t.Fatal("invalid catalog should be ignored")
	}
}
