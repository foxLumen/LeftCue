package collect

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeCodexCatalog(t *testing.T, home, name, data string) {
	t.Helper()
	dir := filepath.Join(home, ".codex")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestCodexCatalog(t *testing.T) {
	home := t.TempDir()
	writeCodexCatalog(t, home, "models_cache.json", `{"models":[
		{"slug":"example","visibility":"list","supported_in_api":true,
		 "supported_reasoning_levels":[{"effort":"low"},{"effort":"persistent"},{"effort":""}],
		 "additional_speed_tiers":["fast"]},
		{"slug":"example-high","visibility":"list","default_reasoning_level":"high",
		 "service_tiers":[{"id":"default","name":"Standard"}]},
		{"slug":"hidden","visibility":"hide"},
		{"slug":"no-visibility"},{"visibility":"list","slug":" "}
	]}`)
	writeCodexCatalog(t, home, "models_cache.codex_work_desktop.json", `{"models":[
		{"slug":"example-work","visibility":"list","service_tiers":[{"id":"priority"}]},
		{"slug":"example-work-mini","visibility":"list","service_tiers":[{"name":"Fast"}]}
	]}`)
	want := []ModelSpec{
		{Provider: "ChatGPT 订阅", ID: "example", Efforts: []string{"low", "persistent"}, Fast: true},
		{Provider: "ChatGPT 订阅", ID: "example-high"},
		{Provider: "ChatGPT 订阅", ID: "example-work", Fast: true},
		{Provider: "ChatGPT 订阅", ID: "example-work-mini", Fast: true},
	}
	if got := codexCatalog(home); !reflect.DeepEqual(got, want) {
		t.Fatalf("catalog = %+v, want %+v", got, want)
	}
}

func TestCodexCatalogUnavailable(t *testing.T) {
	home := t.TempDir()
	if got := codexCatalog(home); len(got) != 0 {
		t.Fatalf("missing cache: %+v", got)
	}
	const valid = `{"models":[{"slug":"sample","visibility":"list"}]}`
	writeCodexCatalog(t, home, "models_cache.other.json", valid)
	writeCodexCatalog(t, home, "models_cache.json", valid+"{")
	writeCodexCatalog(t, home, "models_cache.codex_work_desktop.json", valid)
	if got := codexCatalog(home); len(got) != 1 || got[0].ID != "sample" {
		t.Fatalf("corrupt Codex cache should not affect Work: %+v", got)
	}
	writeCodexCatalog(t, home, "models_cache.json", valid+strings.Repeat(" ", 4<<20))
	dir := filepath.Join(home, ".codex")
	work := filepath.Join(dir, "models_cache.codex_work_desktop.json")
	if err := os.Remove(work); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("models_cache.other.json", work); err != nil {
		t.Fatal(err)
	}
	if got := codexCatalog(home); len(got) != 0 {
		t.Fatalf("oversize, linked or unrelated cache: %+v", got)
	}
}
