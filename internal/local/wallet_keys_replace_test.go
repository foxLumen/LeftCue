package local

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

const replaceKeyRoute = "/api/replace-wallet-key"

func TestWalletKeyAliasProtectsSavedValues(t *testing.T) {
	for _, action := range []string{"save", "add", "rename", "replace"} {
		t.Run(action, func(t *testing.T) {
			b := deepSeekFixture(t)
			deep, google := &fakeWallet{items: map[string][]byte{}}, &fakeWallet{items: map[string][]byte{}}
			b.live.SetDeepSeekReader(noPiPrompt, func(context.Context, []byte) ([]WalletBalance, error) { panic("unexpected query") })
			b.live.UseDeepSeekKeychain(deep)
			var alias string
			b.live.UseWalletKeyStore(func(context.Context, string) (string, []byte, error) {
				return alias, []byte(secondSavedKey), nil
			}, google)
			const sibling, foreign = "opaque-local-fixture", "opaque-foreign-fixture"
			b.call("POST", "/api/save-wallet-key", grokTestOrigin, `{"source":"deepseek","key":"`+sibling+`","alias":"first"}`, 200)
			b.call("POST", "/api/save-wallet-key", grokTestOrigin, `{"source":"deepseek","key":"`+piDS+`","alias":"second"}`, 200)
			b.call("POST", "/api/save-wallet-key", grokTestOrigin, `{"source":"gemini","key":"`+foreign+`","alias":"third"}`, 200)
			before, others := b.walletKeys("deepseek"), b.walletKeys("gemini")
			id := before.Items[1].ID
			for _, secret := range []string{sibling, foreign} {
				alias = "备注" + secret + "备用"
				switch action {
				case "save":
					b.call("POST", "/api/save-wallet-key", grokTestOrigin, `{"source":"deepseek","key":"`+secondSavedKey+`","alias":"`+alias+`"}`, 400)
				case "add":
					b.addWalletKey("deepseek", 400)
				case "rename":
					b.call("POST", "/api/rename-wallet-key", grokTestOrigin, `{"source":"deepseek","id":"`+id+`","alias":"`+alias+`"}`, 400)
				case "replace":
					b.replaceWalletKey(id, secondSavedKey, alias, 400)
				}
			}
			if !reflect.DeepEqual(before, b.walletKeys("deepseek")) || !reflect.DeepEqual(others, b.walletKeys("gemini")) ||
				len(deep.items) != 2 || len(google.items) != 1 || deep.loads+google.loads != 0 {
				t.Fatal("alias validation changed saved keys or read the keychain")
			}
		})
	}
}

func TestWalletKeyAliasIsolatesOtherProviders(t *testing.T) {
	b := deepSeekFixture(t)
	v := &interruptedWallet{fakeWallet: &fakeWallet{items: map[string][]byte{}}}
	b.installReplaceVault(v)
	b.call("POST", "/api/save-wallet-key", grokTestOrigin, `{"source":"gemini","key":"opaque-foreign-fixture","alias":"third"}`, 200)
	if _, err := b.store.db.Exec("INSERT INTO wallet_keys VALUES ('broken','gemini',X'00')"); err != nil {
		t.Fatal(err)
	}
	b.call("POST", "/api/save-wallet-key", grokTestOrigin, `{"source":"deepseek","key":"`+piDS+`","alias":"normal"}`, 200)
	id := b.walletKeys("deepseek").Items[0].ID
	b.call("POST", "/api/rename-wallet-key", grokTestOrigin, `{"source":"deepseek","id":"`+id+`","alias":"opaque-foreign-fixture"}`, 400)
	if b.walletKeys("deepseek").Items[0].Alias != "normal" || v.loads != 0 {
		t.Fatal("unreadable foreign entry disabled protection or accessed keychain")
	}
}

func (b *bridgeFixture) replaceWalletKey(id, key, alias string, want int) bool {
	b.t.Helper()
	body, _ := json.Marshal(map[string]string{"source": "deepseek", "id": id, "key": key, "alias": alias})
	out := b.call("POST", replaceKeyRoute, grokTestOrigin, string(body), want)
	if bytes.Contains(out, []byte(key)) || bytes.Contains(out, []byte(piDS)) {
		b.t.Fatal("credential in response")
	}
	var result struct{ Replaced, PendingDelete bool }
	if want == 200 && (json.Unmarshal(out, &result) != nil || !result.Replaced) {
		b.t.Fatal("missing replacement confirmation")
	}
	return result.PendingDelete
}

func (b *bridgeFixture) installReplaceVault(v *interruptedWallet) {
	b.live.SetDeepSeekReader(noPiPrompt, func(context.Context, []byte) ([]WalletBalance, error) { panic("replacement queried balance") })
	b.live.UseDeepSeekKeychain(v)
	b.live.UseWalletKeyStore(func(context.Context, string) (string, []byte, error) { panic("unexpected prompt") }, &fakeWallet{items: map[string][]byte{}})
}

func TestWalletKeyReplaceOne(t *testing.T) {
	b := deepSeekFixture(t)
	v := &interruptedWallet{fakeWallet: &fakeWallet{items: map[string][]byte{}}}
	b.installReplaceVault(v)
	const other = "sk-another-same-mask-01"
	for _, key := range []string{piDS, other} {
		b.call("POST", "/api/save-wallet-key", grokTestOrigin, `{"source":"deepseek","key":"`+key+`","alias":"old"}`, 200)
	}
	before := b.walletKeys("deepseek").Items
	id := before[0].ID
	body := `{"source":"deepseek","id":"` + id + `","key":"` + secondSavedKey + `","alias":""}`
	b.call("POST", replaceKeyRoute, grokTestOrigin, body, 403, func(r *http.Request) { r.Header.Del("Origin") })
	b.call("POST", replaceKeyRoute, grokTestOrigin, strings.Replace(body, `,"alias":""`, "", 1), 400)
	b.replaceWalletKey("", secondSavedKey, "", 400)
	b.call("POST", replaceKeyRoute, grokTestOrigin, strings.NewReplacer("deepseek", "gemini", secondSavedKey, geminiSample).Replace(body), 404)
	b.replaceWalletKey(id, piDS, "", 409)
	b.replaceWalletKey(id, other, "", 409)
	b.replaceWalletKey(id, secondSavedKey, piDS, 400)
	b.replaceWalletKey(id, geminiSample, "", 400)
	if b.replaceWalletKey(id, secondSavedKey, " 工作 ", 200) {
		t.Fatal("unexpected pending cleanup")
	}
	b.replaceWalletKey(id, secondSavedKey, "工作", 404)
	b.replaceWalletKey(id, "different", "", 404)
	items := b.walletKeys("deepseek").Items
	if len(items) != 2 || items[0] != before[1] || items[1].Alias != "工作" || items[1].Mask != "sk••••04" || items[1].InUse || items[1].ID == id || len(v.items) != 2 || v.loads != 0 {
		t.Fatal("changed sibling or incorrect replacement")
	}
	for _, key := range v.items {
		if string(key) != other && string(key) != secondSavedKey {
			t.Fatal("unexpected retained credential")
		}
	}
}

func TestWalletKeyReplaceRecovery(t *testing.T) {
	b := deepSeekFixture(t)
	v := &interruptedWallet{fakeWallet: &fakeWallet{items: map[string][]byte{}}}
	b.installReplaceVault(v)
	const original = "no-prefix-original"
	b.call("POST", "/api/save-wallet-key", grokTestOrigin, `{"source":"deepseek","key":"`+original+`","alias":"old"}`, 200)
	old := b.walletKeys("deepseek").Items[0]
	b.replaceWalletKey(old.ID, secondSavedKey, "test "+original, 400)
	v.locked = true
	b.replaceWalletKey(old.ID, secondSavedKey, "", 503)
	v.locked = false
	if _, err := b.store.db.Exec("CREATE TRIGGER fail_old BEFORE UPDATE ON wallet_keys WHEN OLD.rowid=1 BEGIN SELECT RAISE(FAIL,'fail'); END"); err != nil {
		t.Fatal(err)
	}
	b.replaceWalletKey(old.ID, secondSavedKey, "", 503)
	if items := b.walletKeys("deepseek").Items; len(items) != 1 || items[0] != old || len(v.items) != 1 {
		t.Fatal("failed replacement lost original or leaked new entry")
	}
	if _, err := b.store.db.Exec("DROP TRIGGER fail_old"); err != nil {
		t.Fatal(err)
	}
	v.afterAdd = func() { v.locked = true }
	if !b.replaceWalletKey(old.ID, secondSavedKey, "", 200) {
		t.Fatal("missing cleanup warning")
	}
	if items := b.walletKeys("deepseek").Items; len(items) != 2 || !items[0].PendingDelete || items[1].PendingDelete || len(b.piList("a")) != 1 {
		t.Fatal("old item usable during cleanup")
	}
	v.locked = false
	b.replaceWalletKey(old.ID, "different", "", 404)
	b.restart()
	b.installReplaceVault(v)
	if items := b.walletKeys("deepseek").Items; len(items) != 1 || items[0].Mask != "sk••••04" || items[0].Alias != "" || len(v.items) != 1 {
		t.Fatal("cleanup did not retain only the replacement")
	}
}
