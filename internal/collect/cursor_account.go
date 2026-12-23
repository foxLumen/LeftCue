package collect

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var (
	errCursorAccount = errors.New("未能核实 Cursor 本机账号资料")
	cursorMembership = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.+-]{0,63}$`)
)

const cursorConfigLimit = 1 << 20

func cursorAccountPaths(home string) (desktop, cli string) {
	if !filepath.IsAbs(home) {
		return "", ""
	}
	if dir := sessionDir(home, "Library", "Application Support", "Cursor", "User", "globalStorage"); dir != "" {
		desktop = filepath.Join(dir, "state.vscdb")
	}
	if dir := sessionDir(home, ".cursor"); dir != "" {
		cli = filepath.Join(dir, "cli-config.json")
	}
	return desktop, cli
}

func cursorAccountFile(path string) os.FileInfo {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return nil
	}
	return fi
}

// CursorAccountAvailable only checks local file metadata, never account data.
func CursorAccountAvailable(home string) bool {
	desktop, cli := cursorAccountPaths(home)
	return cursorAccountFile(desktop) != nil || cursorAccountFile(cli) != nil
}

type cursorProfile struct {
	id, email, name, tier, status string
	shared                        cursorShared
}

func (p cursorProfile) quota(source string, modified int64) (Quota, bool) {
	switch strings.ToLower(p.id) {
	case "", "unknown", "default", "current", "null", "none":
		return Quota{}, false
	}
	if len(p.id) > 256 || !utf8.ValidString(p.id) || strings.IndexFunc(p.id, func(c rune) bool {
		return unicode.IsSpace(c) || unicode.IsControl(c) || c == utf8.RuneError
	}) >= 0 {
		return Quota{}, false
	}
	q := Quota{
		ID: "cursor-" + Hash("cursor-account", p.id), Provider: "Cursor",
		ProfileSource: source, ProfileAt: modified, Partial: true,
	}
	if ValidProviderAccountID(p.id) {
		q.ProviderAccountID = p.id
	}
	if ValidEmail(p.email) {
		q.Email = p.email
	}
	if ValidUsername(p.name) && utf8.ValidString(p.name) {
		q.DisplayName = strings.TrimSpace(p.name)
	}
	if cursorMembership.MatchString(p.tier) {
		q.Tier = p.tier
	}
	if cursorMembership.MatchString(p.status) {
		q.SubscriptionStatus = p.status
	}
	return q, q.Email != "" || q.DisplayName != "" || q.Tier != "" || q.SubscriptionStatus != ""
}

// A single statement projects only the four standalone metadata keys and
// two scoped profile fields. Never open the live WAL or a writable connection.
func cursorDesktopProfile(ctx context.Context, path string) (cursorProfile, bool) {
	db := openProfileDB(ctx, path)
	if db == nil {
		return cursorProfile{}, false
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `
		SELECT key, value FROM ItemTable
		WHERE key IN ('cursorAuth/cachedEmail','cursorAuth/stripeMembershipAuthId',
		  'cursorAuth/stripeMembershipType','cursorAuth/stripeSubscriptionStatus')
		  AND octet_length(value) BETWEEN 1 AND 1024
		UNION ALL
		SELECT j.key, j.value FROM ItemTable AS i CROSS JOIN json_each(CAST(i.value AS TEXT)) AS j
		WHERE i.key='cursorAuth/cachedScopedProfile' AND octet_length(i.value) BETWEEN 2 AND 65536
		  AND j.key IN ('authId','displayName') AND j.type='text'
		LIMIT 7`)
	if err != nil {
		return cursorProfile{}, false
	}
	defer rows.Close()
	metadata := map[string]string{}
	for rows.Next() {
		var k, v string
		if rows.Scan(&k, &v) != nil {
			return cursorProfile{}, false
		}
		if _, duplicate := metadata[k]; duplicate {
			return cursorProfile{}, false
		}
		metadata[k] = v
	}
	p := cursorProfile{id: metadata["authId"], name: metadata["displayName"]}
	// Unscoped email and Stripe keys may lag a login change. Do not
	// associate them when the owner is missing or differs from the profile.
	if p.id != "" && metadata["cursorAuth/stripeMembershipAuthId"] == p.id {
		p.email = metadata["cursorAuth/cachedEmail"]
		p.tier = metadata["cursorAuth/stripeMembershipType"]
		p.status = metadata["cursorAuth/stripeSubscriptionStatus"]
	} else if metadata["cursorAuth/stripeMembershipAuthId"] != "" {
		p.shared = true
	}
	return p, rows.Err() == nil
}

// Skip unrelated JSON values without decoding them into any Go fields.
type cursorIgnored struct{}

func (*cursorIgnored) UnmarshalJSON([]byte) error { return nil }

// Match exact, unique keys. A repeated authInfo object must not merge one
// login's identity with another login's email during JSON decoding.
func cursorProfileObject(d *json.Decoder, p *cursorProfile, root bool) bool {
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return false
	}
	seen := map[string]bool{}
	for d.More() {
		tok, err := d.Token()
		key, ok := tok.(string)
		if err != nil || !ok || seen[key] {
			return false
		}
		var dst any = &cursorIgnored{}
		if cursorScopeKey(key) {
			seen[key] = true
			dst = &p.shared
		}
		if root && key == "authInfo" {
			seen[key] = true
			if !cursorProfileObject(d, p, false) {
				return false
			}
			continue
		}
		if !root {
			switch key {
			case "authId":
				dst = &p.id
			case "email":
				dst = &p.email
			case "displayName":
				dst = &p.name
			}
		}
		if _, keep := dst.(*string); keep {
			seen[key] = true
		}
		if d.Decode(dst) != nil {
			return false
		}
	}
	tok, err := d.Token()
	return err == nil && tok == json.Delim('}')
}

func cursorCLIProfile(path string, fi os.FileInfo) (cursorProfile, bool) {
	if fi.Size() > cursorConfigLimit {
		return cursorProfile{}, false
	}
	f, err := os.Open(path)
	if err != nil {
		return cursorProfile{}, false
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil || !os.SameFile(opened, fi) {
		return cursorProfile{}, false
	}
	var p cursorProfile
	d := json.NewDecoder(io.LimitReader(f, fi.Size()))
	valid := cursorProfileObject(d, &p, true) && d.Decode(&cursorIgnored{}) == io.EOF
	return p, valid
}

type cursorLocal struct {
	Quota
	shared bool
}

func cursorLocalProfile(ctx context.Context, path string, desktop bool) cursorLocal {
	fi := cursorAccountFile(path)
	if fi == nil || fi.Size() == 0 || ctx.Err() != nil {
		return cursorLocal{}
	}
	var p cursorProfile
	var ok bool
	source := "Cursor CLI"
	if desktop {
		if !profileCheckpointed(path, fi) {
			return cursorLocal{shared: true}
		}
		source = "Cursor 桌面"
		p, ok = cursorDesktopProfile(ctx, path)
	} else {
		p, ok = cursorCLIProfile(path, fi)
	}
	after := cursorAccountFile(path)
	if !ok || after == nil || !os.SameFile(fi, after) || after.Size() != fi.Size() || !fi.ModTime().Equal(after.ModTime()) ||
		desktop && !profileCheckpointed(path, fi) {
		return cursorLocal{shared: true}
	}
	q, ok := p.quota(source, fi.ModTime().Unix())
	if !ok {
		return cursorLocal{shared: p.id != "" || bool(p.shared)}
	}
	return cursorLocal{Quota: q, shared: bool(p.shared)}
}

// Keep only the presence of a non-personal scope. Do not retain any team,
// organization or secondary account details in the account projection.
type cursorShared bool

// The weekly read is optional. An identity failure also invalidates the
// preceding profile read, while a transport failure only affects usage.
var (
	ErrCursorIdentity = errors.New("Cursor 当前登录未通过核对")
	ErrCursorUsage    = errors.New("暂时无法读取 Cursor 周额度")
)

func cursorScopeKey(key string) bool {
	switch key {
	case "teamId", "teamName", "activeTeamId", "selectedTeamId", "organizationId",
		"teams", "accounts", "organizations", "isTeam":
		return true
	}
	return false
}

func (s *cursorShared) UnmarshalJSON(data []byte) error {
	switch string(data) {
	case "null", "0", `"0"`, `""`, "false", "[]", "{}":
	default:
		*s = true
	}
	return nil
}

// Account discovery never executes a client, even with an incomplete profile.
func CursorAccount(ctx context.Context, home string) ([]Quota, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	desktopPath, cliPath := cursorAccountPaths(home)
	d := cursorLocalProfile(ctx, desktopPath, true)
	c := cursorLocalProfile(ctx, cliPath, false)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	desktop, cli := d.Quota, c.Quota
	hasDesktop, hasCLI := desktop.ID != "", cli.ID != ""
	switch {
	case hasDesktop && hasCLI && desktop.ID == cli.ID:
		if desktop.Email != "" && cli.Email != "" && !strings.EqualFold(desktop.Email, cli.Email) {
			return nil, ErrCursorIdentity
		}
		if cli.Email != "" {
			desktop.Email = cli.Email // CLI binds this directly to authId.
		}
		if desktop.DisplayName == "" || cli.DisplayName != "" && cli.ProfileAt > desktop.ProfileAt {
			desktop.DisplayName = cli.DisplayName
		}
		desktop.ProfileAt = min(desktop.ProfileAt, cli.ProfileAt)
		desktop.ProfileSource = "Cursor 桌面 + CLI"
		return []Quota{desktop}, nil
	case hasDesktop && hasCLI:
		if strings.EqualFold(desktop.Email, cli.Email) {
			desktop.Email = ""
			if desktop.DisplayName == "" && desktop.Tier == "" && desktop.SubscriptionStatus == "" {
				return []Quota{cli}, nil
			}
		}
		return []Quota{desktop, cli}, nil
	case hasDesktop:
		return []Quota{desktop}, nil
	case hasCLI:
		return []Quota{cli}, nil
	default:
		return nil, errCursorAccount
	}
}
