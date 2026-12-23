package collect

import (
	"context"

	"encoding/base64"

	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protowire"
)

// A local profile may be much older than the current CLI session. It can
// corroborate a display name, never the signed-in account, plan or term.
func SupplementAntigravity(ctx context.Context, home string, q *Quota) {
	if q.Source != "agy" || q.Unidentified || q.DisplayName != "" || q.Email == "" || !ValidEmail(q.Email) {
		return
	}
	for _, app := range []string{"Antigravity", "Antigravity IDE"} {
		dir := sessionDir(home, "Library", "Application Support", app, "User", "globalStorage")
		if dir == "" {
			continue
		}
		f := filepath.Join(dir, "state.vscdb")
		info, err := os.Lstat(f)
		if err != nil || !info.Mode().IsRegular() || info.ModTime().Unix() <= q.ProfileAt || info.ModTime().After(time.Now()) || !profileCheckpointed(f, info) {
			continue
		}
		name := agyDesktopName(ctx, f, q.Email)
		after, err := os.Lstat(f)
		if err != nil || name == "" || !os.SameFile(info, after) || !info.ModTime().Equal(after.ModTime()) || !profileCheckpointed(f, after) {
			continue
		}
		q.DisplayName, q.ProfileAt, q.ProfileSource = name, info.ModTime().Unix(), app+" 桌面"
	}
}

func agyDesktopName(ctx context.Context, path, email string) string {
	db := openProfileDB(ctx, path)
	if db == nil {
		return ""
	}
	defer db.Close()
	var encoded string
	// Read only this key in the checkpointed database. Do not access the WAL,
	// the extension's secret store, onboarding hints or other workspaces.
	err := db.QueryRowContext(ctx, `SELECT value FROM ItemTable
 WHERE key='antigravityUnifiedStateSync.userStatus'
 AND length(CAST(value AS BLOB)) BETWEEN 1 AND 524288`).Scan(&encoded)
	if err != nil {
		return ""
	}
	return matchingAgyName(encoded, email)
}

func matchingAgyName(encoded, email string) string {
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return ""
	}
	var result string
	for len(raw) > 0 {
		tag, kind, n := protowire.ConsumeTag(raw)
		if n < 0 {
			return ""
		}
		raw = raw[n:]
		size := protowire.ConsumeFieldValue(tag, kind, raw)
		if size < 0 {
			return ""
		}
		if tag == 1 && kind == protowire.BytesType {
			b, _ := protowire.ConsumeBytes(raw[:size])
			entry := antiMessage(b)
			if string(entry.bytes(1)) == "userStatusSentinelKey" {
				status, err := base64.StdEncoding.DecodeString(string(entry.bytes(2).bytes(1)))
				if err != nil {
					return ""
				}
				// Only UserStatus.name and email are authoritative for this match.
				// Upgrade messaging, user_tier and quota windows may be obsolete.
				m := antiMessage(status)
				if !strings.EqualFold(strings.TrimSpace(string(m.bytes(7))), email) {
					return ""
				}
				name := strings.TrimSpace(string(m.bytes(3)))
				if name == "" || !utf8.ValidString(name) || !ValidUsername(name) || result != "" && result != name {
					return ""
				}
				result = name
			}
		}
		raw = raw[size:]
	}
	return result
}
