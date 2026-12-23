package local

import (
	"crypto/rand"
	"encoding/hex"
	"strings"

	"leftcue/internal/collect"
	"leftcue/internal/keychain"
)

func newGrantVersion() string {
	var version [32]byte
	rand.Read(version[:])
	return hex.EncodeToString(version[:])
}

// Only authenticated references persist. Bind each reference to the
// installation, card and owner. No provider secret is stored in SQLite.
func directBinding(o directOwner) string {
	return collect.Hash(o.source, o.email, o.member, o.wallet, o.site)
}

func (d *walletSession) remember(id string, v directLogin) string {
	s := d.q.store
	source := v.owner.source
	vault := d.clients[source].vault
	if vault == nil || s.accountCipher.checkKey() != nil {
		return ""
	}
	ref := collect.Hash(rand.Text())
	if !vault.Add(ref, v.key) {
		return ""
	}
	if !d.saveReference(id, v.owner, ref) {
		vault.Delete(ref)
		return ""
	}
	return ref
}

func (d *walletSession) saveReference(id string, owner directOwner, ref string) bool {
	s := d.q.store
	if s.accountCipher.checkKey() != nil {
		return false
	}
	link := s.accountCipher.Seal(nil, nil, []byte(ref+directBinding(owner)), []byte(owner.source+"/"+id))
	_, err := s.db.ExecContext(d.q.ctx, "INSERT INTO wallet_grants(id,link,source) VALUES(?,?,?)", id, link, owner.source)
	return err == nil
}

// Revoke in SQLite before attempting OS cleanup. A locked keychain must
// never silently reconnect an account. Retry pending deletes on startup.
func (d *walletSession) forget(id, source, ref string) bool {
	if ref == "" {
		return true
	}
	db, ctx := d.q.store.db, d.q.ctx
	if strings.HasPrefix(ref, "file:") || savedRefFor(ref, source) {
		_, err := db.ExecContext(ctx, "DELETE FROM wallet_grants WHERE id=? AND source=?", id, source)
		return err == nil
	}
	vault := d.clients[source].vault
	_, err := db.ExecContext(ctx, "UPDATE wallet_grants SET revoked=1 WHERE id=? AND source=?", id, source)
	if vault.Delete(ref) {
		_, e := db.ExecContext(ctx, "DELETE FROM wallet_grants WHERE id=? AND source=?", id, source)
		return e == nil || err == nil
	}
	return err == nil
}

// UseDeepSeekKeychain is installed before serving HTTP. Only recover the
// binding here. The secret stays in Keychain until a card is actually due.
func (q *QuotaSync) UseDeepSeekKeychain(vault keychain.Wallet) {
	q.useWalletKeychain("deepseek", vault)
}
func (q *QuotaSync) UseBigModelKeychain(vault keychain.Wallet) {
	q.useWalletKeychain("bigmodel", vault)
}
func (q *QuotaSync) useWalletKeychain(source string, vault keychain.Wallet) {
	d := q.direct
	if d == nil || d.clients[source] == nil || vault == nil || q.store.Status().CacheOnly {
		return
	}
	d.clients[source].vault = vault
	q.restoreWalletGrants(source, false)
}

func (q *QuotaSync) restoreWalletGrants(source string, fromFile bool) {
	d := q.direct
	d.mu.Lock()
	defer d.mu.Unlock()
	db := q.store.db
	if _, err := db.ExecContext(q.ctx, "CREATE TABLE IF NOT EXISTS wallet_grants(id TEXT PRIMARY KEY,link BLOB NOT NULL,revoked INTEGER NOT NULL DEFAULT 0)"); err != nil {
		return
	}
	var hasSource int
	if err := db.QueryRowContext(q.ctx, "SELECT COUNT(*) FROM pragma_table_info('wallet_grants') WHERE name='source'").Scan(&hasSource); err != nil {
		return
	}
	if hasSource == 0 {
		if _, err := db.ExecContext(q.ctx, "ALTER TABLE wallet_grants ADD COLUMN source TEXT NOT NULL DEFAULT 'deepseek'"); err != nil {
			return
		}
	}
	p, err := q.store.preferences(q.ctx)
	if err != nil {
		return
	}
	rows, err := db.QueryContext(q.ctx, "SELECT id,link,revoked FROM wallet_grants WHERE source=?", source)
	if err != nil {
		return
	}
	defer rows.Close()
	discard := map[string]string{}
	for rows.Next() {
		var id string
		var link []byte
		var revoked bool
		if rows.Scan(&id, &link, &revoked) != nil {
			return
		}
		entry, err := q.store.accountCipher.Open(nil, nil, link, []byte(source+"/"+id))
		if err != nil || len(entry) < 64 {
			continue
		}
		cut := len(entry) - 32
		ref, binding := string(entry[:cut]), string(entry[cut:])
		if fromFile && !fileReference.MatchString(ref) || !fromFile && len(ref) != 32 && !savedRefFor(ref, source) {
			continue
		}
		discard[id] = ref
		if revoked {
			continue
		}
		for _, a := range p.Accounts {
			if a.ID == id && directSource(a) == source && directEligible(a) && a.Wallet != nil && directBinding(walletOwner(a)) == binding {
				d.grants[id] = directLogin{owner: walletOwner(a), ref: ref, version: newGrantVersion(), checked: min(a.Wallet.At, q.now().Unix())}
				delete(discard, id)
				break
			}
		}
	}
	if rows.Err() != nil || rows.Close() != nil {
		return
	}
	for id, ref := range discard {
		d.forget(id, source, ref)
	}
}
