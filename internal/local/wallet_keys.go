package local

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"mime"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"leftcue/internal/collect"
	"leftcue/internal/keychain"
)

// Saved items belong to a provider. Only a separate card grant authorizes
// reading a balance. Gemini has a vault but never a walletReader.
type walletKeyStore struct {
	prompt  func(context.Context, string) (string, []byte, error)
	vaults  map[string]keychain.Wallet
	nonce   [32]byte
	adding  bool            // q.mu, shared with other native prompts
	pending map[string]bool // d.mu, from binding request through commit
}

type savedWalletKey struct {
	ID            string `json:"id"`
	Alias         string `json:"alias,omitempty"`
	GrantVersion  string `json:"grantVersion,omitempty"`
	Mask          string `json:"mask"`
	PendingDelete bool   `json:"pendingDelete,omitempty"`
	InUse         bool   `json:"inUse,omitempty"`
	ref           string
	account       string
	info          []byte
	adding        bool
}

var savedReference = regexp.MustCompile(`^saved:(deepseek|bigmodel|gemini):[a-f0-9]{32}:[a-f0-9]{64}:([!-~]{2}••••[!-~]{2}|••••)$`)

// Reject a second credential accidentally pasted in the display label.
var keyInAlias = regexp.MustCompile(`sk-[a-zA-Z0-9_-]{16,}|AIza[a-zA-Z0-9_-]{12,}|(^|[^a-zA-Z0-9_.@-])[a-zA-Z0-9_-]{8,}\.[a-zA-Z0-9_-]{6,}($|[^a-zA-Z0-9_.@-])`)

func choiceReference(ref string) bool {
	return fileReference.MatchString(ref) || savedReference.MatchString(ref)
}

func savedRefFor(ref, source string) bool {
	return strings.HasPrefix(ref, "saved:"+source+":") && savedReference.MatchString(ref)
}

// Install after provider readers and vaults and before serving HTTP.
// The database contains authenticated references and display metadata only.
func (q *QuotaSync) UseWalletKeyStore(prompt func(context.Context, string) (string, []byte, error), gemini keychain.Wallet) {
	d := q.direct
	if d == nil || prompt == nil || q.store.Status().CacheOnly {
		return
	}
	if _, err := q.store.db.ExecContext(q.ctx, `CREATE TABLE IF NOT EXISTS wallet_keys(
		id TEXT PRIMARY KEY,source TEXT NOT NULL,info BLOB NOT NULL)`); err != nil {
		return
	}
	keys := &walletKeyStore{prompt: prompt, vaults: map[string]keychain.Wallet{"gemini": gemini}, pending: make(map[string]bool)}
	for source, client := range d.clients {
		keys.vaults[source] = client.vault
	}
	rand.Read(keys.nonce[:])
	d.mu.Lock()
	defer d.mu.Unlock()
	d.keys = keys
	for source := range keys.vaults {
		d.recoverWalletKeys(source, "")
	}
}

func validKeyAlias(alias string) bool {
	return utf8.ValidString(alias) && utf8.RuneCountInString(alias) <= 64 &&
		strings.IndexFunc(alias, func(r rune) bool { return !unicode.IsPrint(r) }) < 0 && !keyInAlias.MatchString(alias)
}

// Avoid opening the vault for a display edit. Reject a pasted credential
// even if it is surrounded by other text and has no familiar provider prefix.
func (item savedWalletKey) containsCredential(alias string) bool {
	prefix, suffix, _ := strings.Cut(item.Mask, "••••")
	// Check only the text just submitted, bounded by validKeyAlias. Similar
	// display masks alone do not demonstrate that a label contains a secret.
	for _, field := range strings.FieldsFunc(alias, func(r rune) bool { return r < 0x21 || r > 0x7e }) {
		for start := range field {
			rest := field[start:]
			if !strings.HasPrefix(rest, prefix) {
				continue
			}
			shortest, longest := 5, len(rest)
			if prefix == "" {
				shortest, longest = 1, min(4, longest)
			}
			for end := shortest; end <= longest; end++ {
				if strings.HasSuffix(rest[:end], suffix) && referenceKeyMatches(item.ref, []byte(rest[:end])) {
					return true
				}
			}
		}
	}
	return false
}

func validSavedKey(source, alias string, key []byte) bool {
	if len(key) == 0 || len(key) > 512 || !validKeyAlias(alias) || bytes.Contains([]byte(alias), key) {
		return false
	}
	for _, v := range key {
		if v < 0x21 || v > 0x7e {
			return false
		}
	}
	if source == "gemini" {
		return !bytes.HasPrefix(key, []byte("sk-")) && !bigModelKey.Match(key)
	}
	return (source == "deepseek" || source == "bigmodel") && !mismatchedKey(source, key)
}

func savedKeyReference(source, id string, key []byte) string {
	digest := sha256.Sum256(key)
	mask := "••••"
	if len(key) > 4 {
		mask = string(key[:2]) + mask + string(key[len(key)-2:])
	}
	return "saved:" + source + ":" + id + ":" + hex.EncodeToString(digest[:]) + ":" + mask
}

func (s *Store) openWalletKeyInfo(source, id string, info []byte) (savedWalletKey, error) {
	plain, err := s.accountCipher.Open(nil, nil, info, []byte("wallet-key/"+source+"/"+id))
	stage, data, _ := strings.Cut(string(plain), "\n")
	ref, alias, ok := strings.Cut(data, "\n")
	if err != nil || !ok || (stage != "active" && stage != "adding" && stage != "deleting") || !savedRefFor(ref, source) || strings.SplitN(ref, ":", 4)[2] != id {
		return savedWalletKey{}, errAccountKey
	}
	return savedWalletKey{
		Alias: alias, Mask: keyMask(ref), ref: ref, account: id, info: info,
		PendingDelete: stage == "deleting", adding: stage == "adding",
	}, nil
}

// Check every readable saved reference, even for providers without a current
// Keychain client. A damaged entry only blocks writes to its own provider.
func (d *walletSession) checkWalletKeyAlias(source, alias string) int {
	if !validKeyAlias(alias) {
		return 400
	}
	s := d.q.store
	rows, err := s.accountReader.QueryContext(d.q.ctx, "SELECT source,id,info FROM wallet_keys")
	if err != nil {
		return 503
	}
	defer rows.Close()
	for rows.Next() {
		var provider, id string
		var info []byte
		if err := rows.Scan(&provider, &id, &info); err != nil {
			return 503
		}
		item, err := s.openWalletKeyInfo(provider, id, info)
		if err != nil {
			if provider == source {
				return 503
			}
			continue
		}
		if item.containsCredential(alias) {
			return 400
		}
	}
	if rows.Err() != nil {
		return 503
	}
	return 200
}

// Caller holds d.mu. Listing, including the in-use flag, never opens a
// Keychain item or includes the Keychain account in an HTTP response.
func (d *walletSession) walletKeyItems(source string) ([]savedWalletKey, error) {
	items := []savedWalletKey{}
	if d.keys == nil || d.keys.vaults[source] == nil {
		return items, nil
	}
	s := d.q.store
	rows, err := s.accountReader.QueryContext(d.q.ctx, "SELECT id,info FROM wallet_keys WHERE source=? ORDER BY rowid", source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var info []byte
		if err := rows.Scan(&id, &info); err != nil {
			return nil, err
		}
		item, err := s.openWalletKeyInfo(source, id, info)
		if err != nil {
			return nil, err
		}
		// A mask is not unique. Match the current card by its opaque grant version.
		item.ID = walletToken(d.keys.nonce, "list", item.ref+"\n"+item.Alias)
		item.InUse = d.keys.pending[item.ref]
		for _, g := range d.grants {
			if g.ref == item.ref {
				item.InUse, item.GrantVersion = true, g.version
				break
			}
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

type walletKeyWriter interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// SQLite and the Keychain cannot commit together. Authenticate the operation
// along with its reference and persist it *before* touching the Keychain.
// Conditional writes only finish the precise operation we staged.
func (d *walletSession) stageWalletKey(db walletKeyWriter, source, stage string, item *savedWalletKey) bool {
	s, ctx := d.q.store, d.q.ctx
	info := s.accountCipher.Seal(nil, nil, []byte(stage+"\n"+item.ref+"\n"+item.Alias), []byte("wallet-key/"+source+"/"+item.account))
	if stage == "adding" {
		if _, err := db.ExecContext(ctx, "INSERT INTO wallet_keys(id,source,info) VALUES(?,?,?)", item.account, source, info); err != nil {
			return false
		}
	} else {
		res, err := db.ExecContext(ctx, "UPDATE wallet_keys SET info=? WHERE id=? AND source=? AND info=?", info, item.account, source, item.info)
		if err != nil {
			return false
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return false
		}
	}
	item.info = info
	return true
}

func (d *walletSession) clearWalletKey(source string, item savedWalletKey) bool {
	res, err := d.q.store.db.ExecContext(d.q.ctx, "DELETE FROM wallet_keys WHERE id=? AND source=? AND info=?", item.account, source, item.info)
	if err != nil {
		return false
	}
	n, err := res.RowsAffected()
	return err == nil && n == 1
}

func (d *walletSession) deleteWalletKey(source string, item savedWalletKey) bool {
	return d.keys.vaults[source].Delete(item.account) && d.clearWalletKey(source, item)
}

// A failed cleanup remains recoverable. Never open active entries or
// recover on discovery, ordinary list reads, or file-based refreshes.
func (d *walletSession) recoverWalletKeys(source, account string) {
	items, err := d.walletKeyItems(source)
	if err != nil {
		return
	}
	for _, item := range items {
		if account != "" && item.account != account || item.InUse || (!item.adding && !item.PendingDelete) {
			continue
		}
		if d.q.ctx.Err() != nil || d.q.store.accountCipher.checkKey() != nil {
			return
		}
		vault := d.keys.vaults[source]
		if item.adding {
			// A crash can occur before Add, after Add, or after a failed
			// attempt at compensation. Don't delete an unrelated value.
			key, missing := vault.Load(item.account)
			match := referenceKeyMatches(item.ref, key)
			clear(key)
			if missing {
				d.clearWalletKey(source, item)
				continue
			}
			if !match {
				continue
			}
		}
		d.deleteWalletKey(source, item)
	}
}

// A crash must leave exactly one usable item. Keep the old entry active
// until its retirement and the new entry's activation commit together.
func (d *walletSession) activateWalletKey(source string, item, old *savedWalletKey) bool {
	if old == nil {
		return d.stageWalletKey(d.q.store.db, source, "active", item)
	}
	tx, err := d.q.store.db.BeginTx(d.q.ctx, nil)
	if err != nil {
		return false
	}
	defer tx.Rollback()
	return d.stageWalletKey(tx, source, "active", item) &&
		d.stageWalletKey(tx, source, "deleting", old) && tx.Commit() == nil
}

func (d *walletSession) addWalletKey(source, alias string, key []byte, old *savedWalletKey) bool {
	id := collect.Hash(rand.Text())
	item := savedWalletKey{account: id, Alias: alias, ref: savedKeyReference(source, id, key)}
	if !d.stageWalletKey(d.q.store.db, source, "adding", &item) {
		return false
	}
	if !d.keys.vaults[source].Add(id, key) {
		d.clearWalletKey(source, item)
		return false
	}
	if !d.activateWalletKey(source, &item, old) {
		// Re-read the durable stage before compensating. A canceled write
		// may already have committed. Startup can retry if either store fails.
		d.recoverWalletKeys(source, id)
		return false
	}
	return true
}

// Serialize deletion and replacement with reservations by startSelectedDirect.
// Pending additions are private and pending deletes cannot be bound.
func (d *walletSession) manageWalletKeys(source, id, alias string, key []byte, rename bool) ([]savedWalletKey, int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if alias != "" {
		if status := d.checkWalletKeyAlias(source, alias); status != 200 {
			return nil, status
		}
	}
	if key != nil && id == "" {
		d.recoverWalletKeys(source, "")
	}
	items, err := d.walletKeyItems(source)
	if err != nil {
		return nil, 503
	}
	if key == nil && id == "" {
		visible := items[:0]
		for _, item := range items {
			if !item.adding {
				visible = append(visible, item)
			}
		}
		return visible, 200
	}
	if d.q.ctx.Err() != nil || d.q.store.Status().CacheOnly || d.q.store.accountCipher.checkKey() != nil {
		return nil, 503
	}
	var target *savedWalletKey
	if id != "" {
		for i := range items {
			if items[i].ID == id && !items[i].adding {
				target = &items[i]
				break
			}
		}
		if target == nil || target.PendingDelete && (rename || key != nil) {
			return nil, 404
		}
		if !rename && target.InUse {
			return nil, 409
		}
	}
	if key != nil {
		for _, item := range items {
			if referenceKeyMatches(item.ref, key) {
				if item.adding || item.PendingDelete {
					return nil, 503
				}
				return nil, 409
			}
		}
		if !d.addWalletKey(source, alias, key, target) {
			return nil, 503
		}
		if target != nil && !d.deleteWalletKey(source, *target) {
			return nil, http.StatusAccepted
		}
		return nil, 200
	}
	if rename {
		// An alias update must never read or replace the actual credential.
		if alias != target.Alias {
			target.Alias = alias
			if !d.stageWalletKey(d.q.store.db, source, "active", target) {
				return nil, 503
			}
		}
		return nil, 200
	}
	if !target.PendingDelete && !d.stageWalletKey(d.q.store.db, source, "deleting", target) {
		return nil, 503
	}
	if !d.deleteWalletKey(source, *target) {
		return nil, 503
	}
	return nil, 200
}

func (q *QuotaSync) beginWalletKeyPrompt() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.ctx.Err() != nil || q.direct.keys.adding {
		return false
	}
	for _, target := range q.targets {
		if target == "connect" {
			return false
		}
	}
	q.direct.keys.adding = true
	q.wg.Add(1)
	return true
}

func (q *QuotaSync) walletKeyAction(w http.ResponseWriter, r *http.Request) {
	if typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); typ != "application/json" {
		http.Error(w, "需要 JSON", 415)
		return
	}
	var source, id, alias, secret string
	replace := r.URL.Path == "/api/replace-wallet-key"
	inline := replace || r.URL.Path == "/api/save-wallet-key"
	rename := r.URL.Path == "/api/rename-wallet-key"
	add, remove := inline || r.URL.Path == "/api/add-wallet-key", r.URL.Path == "/api/delete-wallet-key"
	fields := map[string]*string{"source": &source}
	if inline {
		// Deliberate submission from the dashboard only. No secrets in
		// URLs, response data, browser storage or server logs.
		if r.Header.Get("Origin") != "http://"+r.Host {
			http.Error(w, "请从本机账号设置保存", 403)
			return
		}
		fields["alias"] = &alias
		fields["key"] = &secret
	}
	if rename {
		fields["alias"] = &alias
	}
	needsID := remove || rename || replace
	if needsID {
		fields["id"] = &id
	}
	n := len(fields)
	if r.URL.RawQuery != "" || decodeStringFields(http.MaxBytesReader(w, r.Body, 4096), fields) != n ||
		(source != "deepseek" && source != "bigmodel" && source != "gemini") || needsID && !choiceToken.MatchString(id) {
		http.Error(w, "请核对服务商和密钥条目", 400)
		return
	}
	const unavailable = "无法访问本机钥匙串，请稍后重试"
	if q == nil || q.direct == nil || q.direct.keys == nil || q.direct.keys.vaults[source] == nil || q.ctx.Err() != nil || q.store.Status().CacheOnly {
		if add || remove || rename {
			http.Error(w, unavailable, 503)
		} else {
			reply(w, map[string]any{"available": false, "items": []savedWalletKey{}}, nil)
		}
		return
	}
	d := q.direct
	var key []byte
	if add {
		if !q.beginWalletKeyPrompt() {
			http.Error(w, "请先完成已打开的密钥输入", 409)
			return
		}
		defer func() {
			q.mu.Lock()
			d.keys.adding = false
			q.mu.Unlock()
			q.wg.Done()
		}()
		if inline {
			key = []byte(strings.TrimSpace(secret))
			secret = ""
			defer clear(key)
		} else {
			// The prompt may outlive the server's ordinary 30-second write deadline.
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(11 * time.Minute))
			ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
			stop := context.AfterFunc(q.ctx, cancel)
			defer stop()
			defer cancel()
			var err error
			alias, key, err = d.keys.prompt(ctx, source)
			defer clear(key)
			if errors.Is(err, context.Canceled) && ctx.Err() == nil {
				reply(w, map[string]bool{"added": false}, nil)
				return
			}
			if err != nil || ctx.Err() != nil {
				http.Error(w, "无法完成本机密钥输入", 503)
				return
			}
		}
		alias = strings.TrimSpace(alias)
		if !validSavedKey(source, alias, key) {
			http.Error(w, "请核对服务商、密钥和别名", 400)
			return
		}
	}
	items, status := d.manageWalletKeys(source, id, strings.TrimSpace(alias), key, rename)
	switch status {
	case http.StatusAccepted:
		reply(w, map[string]bool{"replaced": true, "pendingDelete": true}, nil)
	case 200:
		switch {
		case replace:
			reply(w, map[string]bool{"replaced": true}, nil)
		case rename:
			reply(w, map[string]bool{"renamed": true}, nil)
		case remove:
			reply(w, map[string]bool{"deleted": true}, nil)
		case add:
			reply(w, map[string]bool{"added": true}, nil)
		default:
			reply(w, map[string]any{"available": true, "items": items}, nil)
		}
	case 400:
		http.Error(w, "别名最多 64 个字符，请勿填写密钥", status)
	case 404:
		http.Error(w, "密钥列表已变化，请重新读取", status)
	case 409:
		if replace {
			http.Error(w, "无法替换，请检查原密钥是否正在使用，或新密钥是否已在列表中", status)
		} else if add {
			http.Error(w, "该密钥已保存", status)
		} else {
			http.Error(w, "请先解除这把密钥的卡片授权", status)
		}
	default:
		http.Error(w, unavailable, status)
	}
}
