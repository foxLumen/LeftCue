package local

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestDeviceNamePersistsWithoutChangingSourceOrPreferences(t *testing.T) {
	t.Setenv("LEFTCUE_DEVICE_NAME", "  Studio Mac  ")
	b := testBridge(t)
	check := func(method, body, name string, custom bool) {
		t.Helper()
		raw := b.call(method, "/api/device", grokTestOrigin, body, 200)
		var got map[string]any
		if err := json.Unmarshal(raw, &got); err != nil || len(got) != 2 || got["name"] != name || got["custom"] != custom {
			t.Fatalf("unexpected device response %q", raw)
		}
	}
	check("GET", "", "Studio Mac", false)
	id := func(b *bridgeFixture) string {
		t.Helper()
		var source string
		if err := b.store.db.QueryRow("SELECT source_id FROM local_device WHERE id=1").Scan(&source); err != nil || len(source) != 32 {
			t.Fatalf("missing source identity: %v", err)
		}
		return source
	}
	first := id(b)
	check("PUT", `{"name":" 工作电脑 "}`, "工作电脑", true)
	t.Setenv("LEFTCUE_DEVICE_NAME", "Laptop")
	b.restart()
	check("GET", "", "工作电脑", true)
	b.store.UseCacheOnly()
	check("PUT", `{"name":""}`, "Laptop", false)
	b.restart()
	check("GET", "", "Laptop", false)
	check("PUT", `{"name":"Home"}`, "Home", true)
	t.Setenv("LEFTCUE_DEVICE_NAME", "Office")
	check("PUT", `{"name":""}`, "Office", false)
	if first != id(b) {
		t.Fatal("a new label must not create a new source")
	}
	if p, err := b.store.preferences(t.Context()); err != nil || p.Revision != 0 || len(p.Accounts) != 0 {
		t.Fatal("device settings changed accounts")
	}
	if first == id(testBridge(t)) {
		t.Fatal("unrelated databases shared a source identity")
	}
}

func TestDeviceNameValidationAndOrigin(t *testing.T) {
	t.Setenv("LEFTCUE_DEVICE_NAME", "Laptop")
	b := testBridge(t)
	const valid = `{"name":"新版"}`
	for _, method := range []string{"GET", "PUT"} {
		b.call(method, "/api/device", "https://example.invalid", valid, 403)
	}
	b.call("PUT", "/api/device", grokTestOrigin, valid, 403, func(r *http.Request) { r.Header.Del("X-LeftCue") })
	b.call("PUT", "/api/device", grokTestOrigin, valid, 415, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") })
	for _, body := range []string{
		`{}`, `{"name":null}`, `{"name":" "}`, `{"name":"a\tb"}`, `{"name":"x\n"}`, `{"name":"x\u2028y"}`,
		`{"name":"a","name":"b"}`, `{"name":"a","source_id":"b"}`, valid + valid,
		`{"name":"` + strings.Repeat("台", 65) + `"}`,
	} {
		b.call("PUT", "/api/device", grokTestOrigin, body, 400)
	}
	if got := b.call("GET", "/api/device", grokTestOrigin, "", 200); !strings.Contains(string(got), "Laptop") {
		t.Fatal("invalid value was saved")
	}
	b.call("PUT", "/api/device", grokTestOrigin, `{"name":"`+strings.Repeat("台", 64)+`"}`, 200)
}
