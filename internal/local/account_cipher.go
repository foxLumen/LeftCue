package local

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"

	"leftcue/internal/collect"
)

// Keep the key separate from SQLite, including WAL files and database-only
// backups. This protects a leaked database, not access to the OS account.
const accountKeySuffix = ".account-key"
const sealedPrefix = "lc1:"
const verifierContext = "LeftCue/account_protection/v1"

type accountVault struct {
	cipher.AEAD
	path     string
	verifier []byte
}

// The running process still has its in-memory cipher if the companion key
// was removed or replaced. Do not commit new account data in that situation.
func (v accountVault) checkKey() error {
	key, err := openAccountCipher(v.path, false)
	if err != nil {
		return err
	}
	if _, err := key.Open(nil, nil, v.verifier, []byte(verifierContext)); err != nil {
		return errAccountKey
	}
	return nil
}

var errAccountKey = errors.New("无法验证账号数据，请检查 LeftCue 数据库及配套的 .account-key 密钥文件")

func openAccountCipher(path string, create bool) (cipher.AEAD, error) {
	var key [32]byte
	info, err := os.Lstat(path)
	if os.IsNotExist(err) && create {
		// Never replace a key, even if another process is starting up.
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return nil, errAccountKey
		}
		rand.Read(key[:])
		_, err = f.Write(key[:])
		if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
			return nil, errAccountKey
		}
	} else {
		if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(key)) || info.Mode().Perm()&0077 != 0 {
			return nil, errAccountKey
		}
		f, err := os.Open(path)
		if err != nil {
			return nil, errAccountKey
		}
		defer f.Close()
		if actual, err := f.Stat(); err != nil || !os.SameFile(actual, info) {
			return nil, errAccountKey
		}
		if _, err := io.ReadFull(f, key[:]); err != nil {
			return nil, errAccountKey
		}
	}
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

// Bind ciphertext to its account and field, so copying values from another
// login, or replacing an email with a provider ID, never authenticates.
func identityContext(scope, id string, field int) []byte {
	return []byte(scope + "\x00" + id + "\x00" + []string{"email", "providerAccountId", "displayName"}[field])
}

func (s *Store) sealIdentity(scope, id string, fields ...*string) {
	for i, p := range fields {
		if *p != "" {
			aad := identityContext(scope, id, i)
			b := s.accountCipher.Seal(nil, nil, []byte(*p), aad)
			*p = sealedPrefix + base64.RawStdEncoding.EncodeToString(b)
		}
	}
}

func (s *Store) openIdentity(scope, id string, fields ...*string) error {
	for i, p := range fields {
		if *p == "" {
			continue
		}
		encoded, ok := strings.CutPrefix(*p, sealedPrefix)
		ciphertext, err := base64.RawStdEncoding.Strict().DecodeString(encoded)
		if !ok || err != nil {
			return errAccountKey
		}
		aad := identityContext(scope, id, i)
		plain, err := s.accountCipher.Open(nil, nil, ciphertext, aad)
		if err != nil {
			return errAccountKey
		}
		*p = string(plain)
	}
	return nil
}

func (s *Store) encodeQuota(q collect.Quota) ([]byte, error) {
	// A plain usage journal with no account fields has no key dependency.
	if q.Source != "" || q.Email != "" || q.ProviderAccountID != "" || q.DisplayName != "" {
		if err := s.accountCipher.checkKey(); err != nil {
			return nil, err
		}
	}
	s.sealIdentity("quota", q.ID, &q.Email, &q.ProviderAccountID, &q.DisplayName)
	return json.Marshal(q)
}

func (s *Store) decodeQuota(raw []byte, q *collect.Quota) error {
	if err := json.Unmarshal(raw, q); err != nil {
		return err
	}
	return s.openIdentity("quota", q.ID, &q.Email, &q.ProviderAccountID, &q.DisplayName)
}

func (s *Store) initAccountCipher(databasePath string) error {
	// Remove the prior cells on migration. Do not rewrite the usage tables.
	if _, err := s.db.Exec("PRAGMA secure_delete=ON"); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("CREATE TABLE IF NOT EXISTS account_protection(id INTEGER PRIMARY KEY CHECK(id=1), verifier BLOB NOT NULL)"); err != nil {
		return err
	}
	v := &s.accountCipher
	v.path = databasePath + accountKeySuffix
	err = tx.QueryRow("SELECT verifier FROM account_protection WHERE id=1").Scan(&v.verifier)
	firstRun := errors.Is(err, sql.ErrNoRows)
	if err != nil && !firstRun {
		return err
	}
	v.AEAD, err = openAccountCipher(v.path, firstRun)
	if err != nil {
		return err
	}
	// Detect an incorrect key even before any account data is accessed.
	const profileVersion = "profile-v2"
	if !firstRun {
		version, err := v.Open(nil, nil, v.verifier, []byte(verifierContext))
		if err != nil || len(version) != 0 && string(version) != profileVersion {
			return errAccountKey
		}
		if string(version) == profileVersion {
			return tx.Commit()
		}
	}
	if err = s.migrateIdentities(tx, firstRun); err != nil {
		return err
	}
	v.verifier = v.Seal(nil, nil, []byte(profileVersion), []byte(verifierContext))
	if _, err = tx.Exec("INSERT OR REPLACE INTO account_protection VALUES(1,?)", v.verifier); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	// An existing reader can delay WAL truncation until its next checkpoint.
	_, _ = s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	return nil
}

// Display names can duplicate email addresses. Preserve retired or unknown
// fields as well as the revision and all balance and quota timestamps.
func (s *Store) migrateIdentities(tx *sql.Tx, firstRun bool) error {
	for _, tbl := range []string{"preferences", "account_snapshots", "quotas"} {
		scope, query := "quota", "SELECT rowid,'$',payload FROM "+tbl
		if tbl == "preferences" {
			scope = "preference"
			query = "SELECT p.rowid,'$['||j.key||']',j.value FROM preferences p,json_each(p.payload) j"
		}
		rows, err := tx.Query(query)
		if err != nil {
			return err
		}
		type patch struct {
			rowid       int64
			path, value string
		}
		var changes []patch
		for rows.Next() {
			var rowid int64
			var path string
			var raw []byte
			var a struct{ ID, Email, ProviderAccountID, DisplayName string }
			if err = rows.Scan(&rowid, &path, &raw); err != nil {
				rows.Close()
				return err
			}
			if err := json.Unmarshal(raw, &a); err != nil {
				rows.Close()
				return errAccountKey
			}
			if !firstRun {
				// The initial encrypted format already protects both IDs.
				a.Email, a.ProviderAccountID = "", ""
			}
			s.sealIdentity(scope, a.ID, &a.Email, &a.ProviderAccountID, &a.DisplayName)
			if scope == "quota" && a.DisplayName != "" {
				changes = append(changes, patch{rowid, path + ".displayName", a.DisplayName})
			}
			if a.Email != "" {
				changes = append(changes, patch{rowid, path + ".email", a.Email})
			}
			if a.ProviderAccountID != "" {
				changes = append(changes, patch{rowid, path + ".providerAccountId", a.ProviderAccountID})
			}
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, change := range changes {
			if _, err := tx.Exec("UPDATE "+tbl+" SET payload=json_set(payload,?,?) WHERE rowid=?", change.path, change.value, change.rowid); err != nil {
				return err
			}
		}
	}
	return nil
}

// Randomized ciphertext cannot be queried with SQL equality. Check each
// candidate of this client, rejecting an ambiguous login even if inactive.
func (s *Store) snapshotOwner(ctx context.Context, db interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, source, email string) (string, error) {
	rows, err := db.QueryContext(ctx, "SELECT id,payload FROM account_snapshots WHERE source=?", source)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var match string
	for rows.Next() {
		var id string
		var payload []byte
		if err := rows.Scan(&id, &payload); err != nil {
			return "", err
		}
		var q collect.Quota
		if err := s.decodeQuota(payload, &q); err != nil {
			return "", err
		}
		if id != q.ID || source != q.Source {
			return "", errSubscriptionMismatch
		}
		if email != "" && strings.EqualFold(q.Email, email) {
			if match != "" || !detectedID.MatchString(id) || !strings.HasPrefix(id, source+"-") {
				return "", errSubscriptionMismatch
			}
			match = id
		}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if match == "" {
		return "", errSubscriptionMismatch
	}
	return match, nil
}
