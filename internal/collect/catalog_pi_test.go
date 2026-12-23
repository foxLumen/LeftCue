package collect

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func piCatalogFixture(t *testing.T, prefix, file, body string) string {
	t.Helper()
	dir := filepath.Join(prefix, "lib/node_modules/@earendil-works/pi-coding-agent/node_modules/@earendil-works/pi-ai/dist/providers/data")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, file)
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPiCatalogProjectsProviderChatModels(t *testing.T) {
	prefix := t.TempDir()
	piCatalogFixture(t, prefix, "google-ai-ultra.json", `{"google-interactions":{
		"chat:shared":{"id":"shared","provider":"google-ai-ultra","reasoning":true,
			"thinkingLevelMap":{"high":"HIGH","off":null,"low":"LOW","max":"","other":"extra"},"fast":true},
		"chat:wrong-provider":{"id":"wrong-provider","provider":"google"},
		"chat:wrong-key":{"id":"mismatch","provider":"google-ai-ultra"},
		"image:skip":{"id":"skip","provider":"google-ai-ultra"}
	}}`)
	piCatalogFixture(t, prefix, "google.json", `{"google-generative-ai":{
		"chat:shared":{"id":"shared","provider":"google","reasoning":true,"thinkingLevelMap":{"minimal":"minimal"}},
		"chat:no-map":{"id":"no-map","provider":"google","reasoning":true},
		"chat:disabled":{"id":"disabled","provider":"google","reasoning":false,"thinkingLevelMap":{"high":"high"}}
	}}`)
	piCatalogFixture(t, prefix, "deepseek.json", `{"openai-completions":{
		"chat:flash":{"id":"flash","provider":"deepseek","reasoning":true,"thinkingLevelMap":{"max":"max","medium":null,"high":"high"}}
	}}`)
	want := []ModelSpec{
		{Provider: "Google 订阅", ID: "shared", Efforts: []string{"low", "high"}},
		{Provider: "Gemini API", ID: "disabled"},
		{Provider: "Gemini API", ID: "no-map"},
		{Provider: "Gemini API", ID: "shared", Efforts: []string{"minimal"}},
		{Provider: "DeepSeek API", ID: "flash", Efforts: []string{"high", "max"}},
	}
	if got := piCatalogAt(prefix); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestPiCatalogIsolatedInstallations(t *testing.T) {
	const valid = `{"google-generative-ai":{"chat:m":{"id":"m","provider":"google"}}}`
	empty, broken, linked, first, second := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	if got := piCatalogAt(empty); len(got) != 0 {
		t.Fatal(got)
	}
	bad := piCatalogFixture(t, broken, "google-ai-ultra.json", "{")
	piCatalogFixture(t, broken, "google.json", valid+strings.Repeat(" ", 4<<20))
	piCatalogFixture(t, first, "google.json", valid)
	piCatalogFixture(t, second, "google.json", `{"google-generative-ai":{"chat:older":{"id":"older","provider":"google"}}}`)
	target := piCatalogFixture(t, second, "deepseek.json", `{"openai-completions":{"chat:d":{"id":"d","provider":"deepseek"}}}`)
	if err := os.Symlink(filepath.Join(first, "lib"), filepath.Join(linked, "lib")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(filepath.Dir(bad), "deepseek.json")); err != nil {
		t.Fatal(err)
	}
	if got := piCatalogAt(broken, linked); len(got) != 0 {
		t.Fatalf("accepted an invalid catalog: %+v", got)
	}
	want := []ModelSpec{{Provider: "Gemini API", ID: "m"}, {Provider: "DeepSeek API", ID: "d"}}
	if got := piCatalogAt(broken, first, second); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}
