package local

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type walletKeyListResult struct {
	Available bool
	Items     []struct {
		ID, Alias, Mask, GrantVersion string
		InUse, PendingDelete          bool
	}
}

func (b *bridgeFixture) walletKeys(source string) walletKeyListResult {
	b.t.Helper()
	out := b.call("POST", "/api/wallet-keys", grokTestOrigin, `{"source":"`+source+`"}`, 200)
	var list walletKeyListResult
	if json.Unmarshal(out, &list) != nil || list.Items == nil {
		b.t.Fatal("missing wallet key list")
	}
	for _, secret := range []string{piDS, piBM, geminiSample, secondSavedKey} {
		if bytes.Contains(out, []byte(secret)) {
			b.t.Fatal("sensitive wallet key response")
		}
	}
	return list
}

func (b *bridgeFixture) addWalletKey(source string, want int) bool {
	b.t.Helper()
	out := b.call("POST", "/api/add-wallet-key", grokTestOrigin, `{"source":"`+source+`"}`, want)
	var reply struct{ Added *bool }
	if want == 200 && (json.Unmarshal(out, &reply) != nil || reply.Added == nil) || bytes.Contains(out, []byte(piDS)) {
		b.t.Fatal("invalid add response")
	}
	return reply.Added != nil && *reply.Added
}

func (b *bridgeFixture) deleteWalletKey(source, id string, want int) {
	b.t.Helper()
	out := b.call("POST", "/api/delete-wallet-key", grokTestOrigin, `{"source":"`+source+`","id":"`+id+`"}`, want)
	if want == 200 && !bytes.Contains(out, []byte(`"deleted":true`)) {
		b.t.Fatal("missing deletion status")
	}
}

const geminiSample = "AIza-gemini-unit-fixture-03"
const secondSavedKey = "sk-testonly-fake-example-04"

func TestWalletKeyHTTPGuards(t *testing.T) {
	b := deepSeekFixture(t)
	for _, path := range []string{"/api/wallet-keys", "/api/add-wallet-key", "/api/delete-wallet-key", "/api/rename-wallet-key", "/api/replace-wallet-key"} {
		b.call("POST", path, "https://example.invalid", `{"source":"deepseek"}`, 403)
		b.call("POST", path, grokTestOrigin, `{"source":"deepseek"}`, 403, func(r *http.Request) { r.Header.Del("X-LeftCue") })
		b.call("POST", path, grokTestOrigin, `{"source":"deepseek"}`, 415, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") })
		for _, input := range []string{`{}`, `{"source":null}`, `{"source":"google"}`, `{"source":"deepseek","source":"deepseek"}`, `{"source":"deepseek","key":"` + piDS + `"}`, `{"source":"gemini","alias":"test"}`} {
			out := b.call("POST", path, grokTestOrigin, input, 400)
			if bytes.Contains(out, []byte(piDS)) {
				t.Fatal("unexpected field echoed")
			}
		}
	}
	if b.walletKeys("deepseek").Available {
		t.Fatal("store without a native prompt")
	}
	b.addWalletKey("gemini", 503)
}

func TestWalletKeyStoreLifecycle(t *testing.T) {
	b := deepSeekFixture(t)
	vaults := map[string]*fakeWallet{
		"deepseek": {items: map[string][]byte{}},
		"bigmodel": {items: map[string][]byte{}},
		"gemini":   {items: map[string][]byte{}},
	}
	keys := map[string]string{"deepseek": piDS, "bigmodel": piBM, "gemini": geminiSample}
	alias := "测试用"
	var captured []byte
	var promptErr error
	install := func() {
		noRead := func(context.Context, []byte) ([]WalletBalance, error) { panic("saving a key fetched a balance") }
		b.live.SetDeepSeekReader(noPiPrompt, noRead)
		b.live.SetBigModelReader(noPiPrompt, noRead)
		b.live.UseDeepSeekKeychain(vaults["deepseek"])
		b.live.UseBigModelKeychain(vaults["bigmodel"])
		b.live.UseWalletKeyStore(func(_ context.Context, provider string) (string, []byte, error) {
			captured = []byte(keys[provider])
			return alias, captured, promptErr
		}, vaults["gemini"])
	}
	install()
	for source, mask := range map[string]string{"deepseek": "sk••••01", "bigmodel": "fa••••02", "gemini": "AI••••03"} {
		if !b.addWalletKey(source, 200) || !bytes.Equal(captured, make([]byte, len(captured))) {
			t.Fatal("key rejected or retained")
		}
		list := b.walletKeys(source)
		if !list.Available || len(list.Items) != 1 || list.Items[0].Alias != alias || list.Items[0].Mask != mask || list.Items[0].InUse || !choiceToken.MatchString(list.Items[0].ID) {
			t.Fatal("wrong masked list", source)
		}
		b.addWalletKey(source, 409)
		if len(vaults[source].items) != 1 {
			t.Fatal("duplicate was added")
		}
	}
	promptErr = context.Canceled
	if b.addWalletKey("deepseek", 200) {
		t.Fatal("cancelled input saved")
	}
	promptErr = errors.New(piDS)
	b.addWalletKey("deepseek", 503)
	promptErr = nil
	alias = piDS
	b.addWalletKey("deepseek", 400)
	alias = ""
	keys["deepseek"] = geminiSample
	b.addWalletKey("deepseek", 400)
	keys["deepseek"] = ""
	b.addWalletKey("deepseek", 400)
	keys["deepseek"] = secondSavedKey
	vaults["deepseek"].locked = true
	b.addWalletKey("deepseek", 503)
	vaults["deepseek"].locked = false
	if !b.addWalletKey("deepseek", 200) {
		t.Fatal("second item without alias")
	}
	if len(b.live.Status().Direct) > 0 || len(b.live.direct.clients) != 2 || mustPiPrefs(t, b).Revision != 1 {
		t.Fatal("saving altered accounts")
	}
	b.restart()
	install()
	deep := b.walletKeys("deepseek")
	if len(deep.Items) != 2 || len(b.walletKeys("gemini").Items) != 1 || len(b.walletKeys("bigmodel").Items) != 1 || deep.Items[1].Alias != "" {
		t.Fatal("lost saved items")
	}
	for source, v := range vaults {
		if v.loads != 0 {
			t.Fatal("listing or startup accessed the Keychain", source)
		}
	}
	for _, path := range []string{"leftcue.sqlite", "leftcue.sqlite-wal"} {
		data, err := os.ReadFile(filepath.Join(b.dir, path))
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		for _, secret := range []string{piDS, piBM, geminiSample, secondSavedKey, "测试用"} {
			if bytes.Contains(data, []byte(secret)) {
				t.Fatal("plaintext saved in ordinary storage")
			}
		}
	}
	b.deleteWalletKey("bigmodel", deep.Items[0].ID, 404)
	vaults["deepseek"].locked = true
	b.deleteWalletKey("deepseek", deep.Items[0].ID, 503)
	if len(b.walletKeys("deepseek").Items) != 2 {
		t.Fatal("failed delete lost reference")
	}
	vaults["deepseek"].locked = false
	b.deleteWalletKey("deepseek", deep.Items[0].ID, 200)
	b.deleteWalletKey("deepseek", deep.Items[0].ID, 404)
	if len(vaults["deepseek"].items) != 1 || len(b.walletKeys("deepseek").Items) != 1 || len(vaults["bigmodel"].items) != 1 || len(vaults["gemini"].items) != 1 {
		t.Fatal("deletion crossed providers or items")
	}
}

func TestWalletKeyBindSwitchAndRevoke(t *testing.T) {
	b := deepSeekFixture(t)
	home, dir := piFiles(t)
	putPi(t, dir, "auth", piAuth(piDS))
	vault := &fakeWallet{items: map[string][]byte{}}
	var calls []string
	var fault error
	install := func() {
		b.live.SetDeepSeekReader(noPiPrompt, func(_ context.Context, key []byte) ([]WalletBalance, error) {
			calls = append(calls, string(key))
			return demoBalances(), fault
		})
		b.live.UseWalletFiles(home)
		b.live.UseDeepSeekKeychain(vault)
		b.live.UseWalletKeyStore(func(context.Context, string) (string, []byte, error) { return "备用", []byte(secondSavedKey), nil }, nil)
	}
	install()
	b.addWalletKey("deepseek", 200)
	rows := b.piList("a")
	if len(rows) != 2 || rows[0].Saved || !rows[1].Saved || rows[1].Alias != "备用" || rows[1].Path != "" || rows[1].Current || rows[1].ID == b.walletKeys("deepseek").Items[0].ID || vault.loads != 0 {
		t.Fatal("bad choices")
	}
	b.bindPi("b", rows[1].ID, "unavailable")
	b.bindPi("a", rows[0].ID, "")
	b.live.Wait()
	if vault.loads != 0 {
		t.Fatal("file selection accessed Keychain")
	}
	last := mustPiPrefs(t, b).Accounts[0].Wallet.At
	b.now = b.now.Add(time.Minute)
	fault = errBalanceDenied
	b.bindPi("a", b.piList("a")[1].ID, "")
	b.live.Wait()
	if st := b.live.Status().Direct["a"]; !st.Failed || !st.Connected || st.KeySavedItem || !b.piList("a")[0].Current || mustPiPrefs(t, b).Accounts[0].Wallet.At != last || len(vault.items) != 1 {
		t.Fatal("failed replacement lost old authorization")
	}
	fault = nil
	b.now = b.now.Add(time.Minute)
	b.bindPi("a", b.piList("a")[1].ID, "")
	b.live.Wait()
	if st := b.live.Status().Direct["a"]; !st.KeySavedItem || !st.Saved || st.KeyMask != "sk••••04" || st.KeyPath != "" || !b.piList("a")[1].Current || len(b.live.direct.grants["a"].key) != 0 {
		t.Fatal("wrong saved binding")
	}
	b.restart()
	install()
	entry := b.walletKeys("deepseek").Items[0]
	if !entry.InUse || vault.loads != 2 || !b.live.Status().Direct["a"].KeySavedItem {
		t.Fatal("restart lost assignment or opened Keychain")
	}
	// Editing the bound key only updates encrypted display metadata.
	oldID := entry.ID
	version := b.live.Status().Direct["a"].GrantVersion
	if version == "" || entry.GrantVersion != version {
		t.Fatal("missing current grant")
	}
	rename := func(alias string, want int) {
		body := b.call("POST", "/api/rename-wallet-key", grokTestOrigin, `{"source":"deepseek","id":"`+oldID+`","alias":"`+alias+`"}`, want)
		if bytes.Contains(body, []byte(secondSavedKey)) || want == 200 && !bytes.Contains(body, []byte(`"renamed":true`)) {
			t.Fatal("unsafe rename response")
		}
	}
	rename(secondSavedKey, 400)
	rename(strings.Repeat("密", 65), 400)
	rename(" 默认项目 ", 200)
	rename("stale", 404)
	entry = b.walletKeys("deepseek").Items[0]
	if entry.Alias != "默认项目" || entry.GrantVersion != version || entry.ID == oldID || !entry.InUse || vault.loads != 2 || b.piList("a")[1].Alias != entry.Alias {
		t.Fatal("editing an alias changed binding or opened the vault")
	}
	b.deleteWalletKey("deepseek", entry.ID, 409)
	b.now = b.now.Add(time.Minute)
	b.refreshOne("a", "")
	b.live.Wait()
	b.now = b.now.Add(time.Minute)
	b.live.schedule(demand{page: "accounts", section: "api", manual: true})
	b.live.Wait()
	b.now = b.now.Add(24 * time.Hour)
	b.live.schedule(demand{section: "api", background: true})
	b.live.Wait()
	if len(calls) != 6 || calls[0] != piDS || calls[5] != secondSavedKey {
		t.Fatal("scheduled reads not directed to saved item")
	}
	putPi(t, dir, "auth", piAuth(secondSavedKey))
	loads := vault.loads
	b.bindPi("b", b.piList("b")[0].ID, "")
	b.live.Wait()
	if len(calls) != 6 || vault.loads != loads || b.live.Status().Direct["b"].Connected {
		t.Fatal("file duplicate reached Keychain or provider")
	}
	b.directAction("disconnect", "a", "")
	if b.walletKeys("deepseek").Items[0].InUse || len(vault.items) != 1 {
		t.Fatal("disconnect removed the saved item")
	}
	b.deleteWalletKey("deepseek", entry.ID, 200)
	if len(vault.items) != 0 {
		t.Fatal("key remained")
	}
	snap := b.call("GET", "/api/quotas", grokTestOrigin, "", 200)
	if strings.Contains(string(snap), secondSavedKey) || strings.Contains(string(snap), entry.ID) {
		t.Fatal("sensitive snapshot")
	}
}

func TestWalletKeyRejectsPastedAliases(t *testing.T) {
	for _, alias := range []string{piDS, piBM, geminiSample, "生产 " + piDS, "test\n", "long\u202e", strings.Repeat("a", 65)} {
		if validSavedKey("deepseek", alias, []byte(secondSavedKey)) {
			t.Fatal("alias may expose a pasted credential or ambiguous label")
		}
	}
	if !validSavedKey("deepseek", "部署测试", []byte(piDS)) {
		t.Fatal("ordinary alias rejected")
	}
}

func TestWalletKeyPendingBindingAndOwner(t *testing.T) {
	b := deepSeekFixture(t)
	vault := &fakeWallet{items: map[string][]byte{}}
	started, release := make(chan struct{}), make(chan struct{})
	calls := 0
	b.live.SetDeepSeekReader(noPiPrompt, func(ctx context.Context, key []byte) ([]WalletBalance, error) {
		calls++
		if calls == 1 {
			close(started)
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release:
			}
		}
		return demoBalances(), nil
	})
	b.live.UseDeepSeekKeychain(vault)
	b.live.UseWalletKeyStore(func(context.Context, string) (string, []byte, error) { return "", []byte(piDS), nil }, nil)
	b.addWalletKey("deepseek", 200)
	one, two := b.piList("a")[0].ID, b.piList("b")[0].ID
	b.bindPi("a", one, "")
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("no provider request")
	}
	item := b.walletKeys("deepseek").Items[0]
	if !item.InUse || len(b.piList("b")) != 0 {
		t.Fatal("unreserved pending authorization")
	}
	b.deleteWalletKey("deepseek", item.ID, 409)
	b.replaceWalletKey(item.ID, secondSavedKey, "", 409)
	b.bindPi("b", two, "unavailable")
	p := mustPiPrefs(t, b)
	p.Accounts[0].Email = "test@example.invalid"
	raw, _ := json.Marshal(p)
	b.call("PUT", "/api/accounts", grokTestOrigin, string(raw), 200)
	close(release)
	b.live.Wait()
	if b.live.Status().Direct["a"].Connected || mustPiPrefs(t, b).Accounts[0].Wallet != nil || calls != 1 || b.walletKeys("deepseek").Items[0].InUse {
		t.Fatal("in-flight binding followed an edited account")
	}
	b.bindPi("a", one, "unavailable")
	b.bindPi("b", two, "")
	b.live.Wait()
	if calls != 2 || !b.walletKeys("deepseek").Items[0].InUse {
		t.Fatal("pending item never released")
	}
	b.replaceWalletKey(item.ID, secondSavedKey, "", 409)
	b.bindPi("a", b.walletKeys("deepseek").Items[0].ID, "unavailable")
}

func TestWalletKeyBigModelAndGemini(t *testing.T) {
	b := testBridge(t)
	bm := walletAccount("bigmodel")
	bm.Wallet.At = b.now.Unix() - 60
	gemini := Account{ID: "gemini", Provider: "Gemini", Type: "api", Currency: "USD", Alias: "Test"}
	raw, _ := json.Marshal(Preferences{Accounts: []Account{bm, gemini}})
	b.call("PUT", "/api/accounts", grokTestOrigin, string(raw), 200)
	big, google := &fakeWallet{items: map[string][]byte{}}, &fakeWallet{items: map[string][]byte{}}
	calls := 0
	b.live.SetBigModelReader(noPiPrompt, func(_ context.Context, key []byte) ([]WalletBalance, error) {
		calls++
		if string(key) != piBM {
			t.Error("incorrect provider or unconfirmed replacement")
		}
		return parseBigModelBalance([]byte(reportSample))
	})
	b.live.UseBigModelKeychain(big)
	b.live.UseWalletKeyStore(func(_ context.Context, source string) (string, []byte, error) {
		if source == "gemini" {
			return "", []byte(geminiSample), nil
		}
		return "", []byte(piBM), nil
	}, google)
	b.addWalletKey("gemini", 200)
	b.addWalletKey("bigmodel", 200)
	if len(b.piList("gemini")) != 0 || len(b.piList("bigmodel")) != 1 {
		t.Fatal("Gemini key exposed as a balance key")
	}
	b.bindPi("bigmodel", b.walletKeys("gemini").Items[0].ID, "unavailable")
	b.bindPi("bigmodel", b.piList("bigmodel")[0].ID, "")
	b.live.Wait()
	if calls != 1 || google.loads != 0 || !b.live.Status().Direct["bigmodel"].KeySavedItem {
		t.Fatal("wrong saved account")
	}
	last := mustPiPrefs(t, b).Accounts[0].Wallet.At
	big.locked = true
	b.now = b.now.Add(time.Minute)
	b.refreshOne("bigmodel", "")
	b.live.Wait()
	if st := b.live.Status().Direct["bigmodel"]; !st.Locked || !st.Connected || calls != 1 {
		t.Fatal("locked item was lost or sent")
	}
	big.locked = false
	for id := range big.items {
		big.items[id] = []byte("different.example")
	}
	b.now = b.now.Add(time.Minute)
	b.refreshOne("bigmodel", "")
	b.live.Wait()
	if st := b.live.Status().Direct["bigmodel"]; st.Connected || st.Problem != "changed" || calls != 1 || mustPiPrefs(t, b).Accounts[0].Wallet.At != last || len(big.items) != 1 {
		t.Fatal("changed key followed automatically or prior balance lost")
	}
}

func TestWalletKeyRejectsStaleReplacement(t *testing.T) {
	b := deepSeekFixture(t)
	vault := &fakeWallet{items: map[string][]byte{}}
	calls := 0
	b.live.SetDeepSeekReader(noPiPrompt, func(context.Context, []byte) ([]WalletBalance, error) { calls++; return demoBalances(), nil })
	b.live.UseDeepSeekKeychain(vault)
	key := piDS
	b.live.UseWalletKeyStore(func(context.Context, string) (string, []byte, error) { return "", []byte(key), nil }, nil)
	b.addWalletKey("deepseek", 200)
	b.bindPi("a", b.piList("a")[0].ID, "")
	b.live.Wait()
	version := b.live.Status().Direct["a"].GrantVersion
	if !choiceToken.MatchString(version) {
		t.Fatal("missing grant version")
	}
	for _, value := range []string{"sk-same-mask-other-key-01", piDS + "x"} {
		key = value
		b.addWalletKey("deepseek", 200)
	}
	choices := b.piList("a")
	b.now = b.now.Add(time.Minute)
	b.bindPi("a", choices[1].ID, "")
	b.live.Wait()
	b.now = b.now.Add(time.Minute)
	b.bindPi("a", choices[2].ID, "unavailable")
	if calls != 2 || !b.piList("a")[1].Current {
		t.Fatal("stale replacement authorized")
	}
	replaced := b.live.Status().Direct["a"]
	if replaced.KeyMask != "sk••••01" || replaced.GrantVersion == version {
		t.Fatal("same-mask replacement retained the version")
	}
	// A second page may have drawn the old confirmation before requesting
	// a fresh list. Even a new token must not override that mismatch.
	fresh := b.piList("a")[2].ID
	b.bindPiVersion("a", fresh, "", "unavailable")
	b.bindPiVersion("a", fresh, version, "unavailable")
	for _, body := range []string{`{"id":"a"}`, `{"id":"a","grantVersion":"` + version + `"}`} {
		out := b.call("POST", "/api/disconnect-deepseek", grokTestOrigin, body, 200)
		if !bytes.Contains(out, []byte(`"started":false`)) || !b.live.Status().Direct["a"].Connected {
			t.Fatal("stale or missing version disconnected a different key")
		}
	}
	b.refreshOne("a", "")
	b.live.Wait()
	if b.live.Status().Direct["a"].GrantVersion != replaced.GrantVersion {
		t.Fatal("ordinary refresh invalidated grant")
	}
	b.directAction("disconnect", "a", "")
}

type interruptedWallet struct {
	*fakeWallet
	afterAdd, afterDelete func()
}

func (v *interruptedWallet) Add(ref string, key []byte) bool {
	ok := v.fakeWallet.Add(ref, key)
	if ok && v.afterAdd != nil {
		v.afterAdd()
	}
	return ok
}

func (v *interruptedWallet) Delete(ref string) bool {
	ok := v.fakeWallet.Delete(ref)
	if ok && v.afterDelete != nil {
		v.afterDelete()
	}
	return ok
}

func TestWalletKeyMutationRecovery(t *testing.T) {
	for _, mode := range []string{"cancelAdd", "cancelDelete", "failedCompensation", "failedCleanup"} {
		t.Run(mode, func(t *testing.T) {
			b := deepSeekFixture(t)
			v := &interruptedWallet{fakeWallet: &fakeWallet{items: map[string][]byte{}}}
			install := func() {
				b.live.SetDeepSeekReader(noPiPrompt, func(context.Context, []byte) ([]WalletBalance, error) { panic("recovery requested a balance") })
				b.live.UseDeepSeekKeychain(v)
				b.live.UseWalletKeyStore(func(context.Context, string) (string, []byte, error) { return "临时", []byte(piDS), nil }, nil)
			}
			install()
			switch mode {
			case "cancelAdd":
				v.afterAdd = b.cancel
				b.addWalletKey("deepseek", 503)
				v.afterAdd = nil
			case "cancelDelete":
				b.addWalletKey("deepseek", 200)
				v.afterDelete = b.cancel
				b.deleteWalletKey("deepseek", b.walletKeys("deepseek").Items[0].ID, 503)
				v.afterDelete = nil
			case "failedCompensation":
				if _, err := b.store.db.Exec("CREATE TRIGGER interrupt BEFORE UPDATE ON wallet_keys BEGIN SELECT RAISE(FAIL,'fail'); END"); err != nil {
					t.Fatal(err)
				}
				v.afterAdd = func() { v.locked = true }
				b.addWalletKey("deepseek", 503)
				if len(v.items) != 1 || len(b.walletKeys("deepseek").Items) != 0 || len(b.piList("a")) != 0 {
					t.Fatal("uncommitted item exposed")
				}
				v.locked = false
				v.afterAdd = nil
				if _, err := b.store.db.Exec("DROP TRIGGER interrupt"); err != nil {
					t.Fatal(err)
				}
			case "failedCleanup":
				b.addWalletKey("deepseek", 200)
				if _, err := b.store.db.Exec("CREATE TRIGGER interrupt BEFORE DELETE ON wallet_keys BEGIN SELECT RAISE(FAIL,'fail'); END"); err != nil {
					t.Fatal(err)
				}
				b.deleteWalletKey("deepseek", b.walletKeys("deepseek").Items[0].ID, 503)
				if len(v.items) != 0 || !b.walletKeys("deepseek").Items[0].PendingDelete || len(b.piList("a")) != 0 {
					t.Fatal("uncommitted deletion exposed as usable")
				}
				if _, err := b.store.db.Exec("DROP TRIGGER interrupt"); err != nil {
					t.Fatal(err)
				}
			}
			b.restart()
			install()
			var n int
			if err := b.store.db.QueryRow("SELECT count(*) FROM wallet_keys").Scan(&n); err != nil || n != 0 || len(v.items) != 0 || len(b.walletKeys("deepseek").Items) != 0 {
				t.Fatal("orphaned reference or key after restart")
			}
			b.addWalletKey("deepseek", 200)
			if len(v.items) != 1 || len(b.walletKeys("deepseek").Items) != 1 {
				t.Fatal("lost re-add after recovery")
			}
		})
	}
}

func TestWalletKeyReplacementSurvivesUnreadablePreferences(t *testing.T) {
	b := deepSeekFixture(t)
	vault := &fakeWallet{items: map[string][]byte{}}
	sample := piDS
	install := func() {
		b.live.SetDeepSeekReader(noPiPrompt, func(_ context.Context, key []byte) ([]WalletBalance, error) {
			if string(key) == secondSavedKey {
				if err := b.store.accountReader.Close(); err != nil {
					t.Error(err)
				}
				return nil, errBalanceTimeout
			}
			return demoBalances(), nil
		})
		b.live.UseDeepSeekKeychain(vault)
		b.live.UseWalletKeyStore(func(context.Context, string) (string, []byte, error) { return "", []byte(sample), nil }, nil)
	}
	install()
	b.addWalletKey("deepseek", 200)
	sample = secondSavedKey
	b.addWalletKey("deepseek", 200)
	b.bindPi("a", b.piList("a")[0].ID, "")
	b.live.Wait()
	previous := b.live.Status().Direct["a"]
	last := mustPiPrefs(t, b).Accounts[0].Wallet.At
	b.now = b.now.Add(time.Minute)
	b.bindPi("a", b.piList("a")[1].ID, "")
	b.live.Wait()
	var active int
	if err := b.store.db.QueryRow("SELECT COUNT(*) FROM wallet_grants WHERE id='a' AND source='deepseek' AND revoked=0").Scan(&active); err != nil || active != 1 {
		t.Fatal("temporary preference error revoked old grant")
	}
	if now := b.live.Status().Direct["a"]; !now.Connected || now.GrantVersion != previous.GrantVersion || now.Problem != "timeout" {
		t.Fatal("lost active authorization after temporary read failure")
	}
	b.restart()
	install()
	if !b.piList("a")[0].Current || mustPiPrefs(t, b).Accounts[0].Wallet.At != last {
		t.Fatal("old binding or success time lost on restart")
	}
}

func TestInlineWalletKeyOnlySaves(t *testing.T) {
	b := deepSeekFixture(t)
	v := &fakeWallet{items: map[string][]byte{}}
	b.live.SetDeepSeekReader(noPiPrompt, func(context.Context, []byte) ([]WalletBalance, error) { panic("a save must not authorize a query") })
	b.live.UseDeepSeekKeychain(v)
	b.live.UseWalletKeyStore(func(context.Context, string) (string, []byte, error) { panic("unexpected native prompt") }, nil)
	const route = "/api/save-wallet-key"
	valid := `{"source":"deepseek","key":"` + piDS + `","alias":"工作"}`
	b.call("POST", route, grokTestOrigin, valid, 403, func(r *http.Request) { r.Header.Del("Origin") })
	b.call("POST", route, "https://example.invalid", valid, 403)
	b.call("POST", route, grokTestOrigin, valid, 403, func(r *http.Request) { r.Header.Del("X-LeftCue") })
	for _, input := range []string{strings.Replace(valid, "工作", piDS, 1), strings.Replace(valid, piDS, "", 1), valid + valid, strings.Replace(valid, "工作", geminiSample, 1)} {
		if body := b.call("POST", route, grokTestOrigin, input, 400); bytes.Contains(body, []byte(piDS)) {
			t.Fatal("key returned in error")
		}
	}
	body := b.call("POST", route, grokTestOrigin, valid, 200)
	if bytes.Contains(body, []byte(piDS)) || !bytes.Contains(body, []byte(`"added":true`)) {
		t.Fatal("invalid response")
	}
	b.call("POST", route, grokTestOrigin, valid, 409)
	saved := b.walletKeys("deepseek")
	if len(saved.Items) != 1 || saved.Items[0].Alias != "工作" || saved.Items[0].InUse || len(v.items) != 1 {
		t.Fatal("incorrect save or implicit binding")
	}
}

func TestRenameRejectsEmbeddedCredential(t *testing.T) {
	b := deepSeekFixture(t)
	v := &fakeWallet{items: map[string][]byte{}}
	b.live.SetDeepSeekReader(noPiPrompt, func(context.Context, []byte) ([]WalletBalance, error) { panic("unexpected query") })
	b.live.UseWalletKeyStore(func(context.Context, string) (string, []byte, error) { panic("unexpected prompt") }, v)
	const fake = "sample-key-without-prefix"
	b.call("POST", "/api/save-wallet-key", grokTestOrigin, `{"source":"gemini","key":"`+fake+`","alias":"test"}`, 200)
	entry := b.walletKeys("gemini").Items[0]
	for _, alias := range []string{"工作 " + fake, "备注" + fake + "备用", "qa-" + fake + "-tmp"} {
		b.call("POST", "/api/rename-wallet-key", grokTestOrigin, `{"source":"gemini","id":"`+entry.ID+`","alias":"`+alias+`"}`, 400)
	}
	if b.walletKeys("gemini").Items[0].Alias != "test" || v.loads != 0 {
		t.Fatal("invalid label was stored or accessed the keychain")
	}
}

func TestRenameShortKeyAndSimilarLabel(t *testing.T) {
	b := deepSeekFixture(t)
	v := &fakeWallet{items: map[string][]byte{}}
	b.live.SetDeepSeekReader(noPiPrompt, func(context.Context, []byte) ([]WalletBalance, error) { panic("unexpected query") })
	b.live.UseDeepSeekKeychain(v)
	b.live.UseWalletKeyStore(func(context.Context, string) (string, []byte, error) { panic("unexpected prompt") }, nil)
	for i, fixture := range []struct {
		key, alias string
		status     int
	}{{"abcd", "工作 abcd", 400}, {"sk-test-only-01", "sketch01", 200}} {
		b.call("POST", "/api/save-wallet-key", grokTestOrigin, `{"source":"deepseek","key":"`+fixture.key+`","alias":"test"}`, 200)
		entry := b.walletKeys("deepseek").Items[i]
		b.call("POST", "/api/rename-wallet-key", grokTestOrigin, `{"source":"deepseek","id":"`+entry.ID+`","alias":"`+fixture.alias+`"}`, fixture.status)
	}
	entries := b.walletKeys("deepseek").Items
	if entries[0].Alias != "test" || entries[1].Alias != "sketch01" || v.loads != 0 {
		t.Fatal("incorrect saved key label")
	}
}
