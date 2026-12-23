package local

import (
	"cmp"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"

	"leftcue/internal/collect"
)

// The account settings endpoint and explicitly bound wallets are the only
// callers. Neither the usage scanner nor the web UI supplies a file path.
type walletFiles struct {
	home  string
	nonce [32]byte
}

func (q *QuotaSync) UseWalletFiles(home string) {
	if q.direct == nil || home == "" || q.store.Status().CacheOnly {
		return
	}
	p := &walletFiles{home: home}
	rand.Read(p.nonce[:])
	q.direct.files = p
	for source := range q.direct.clients {
		q.restoreWalletGrants(source, true)
	}
}

type walletFile struct{ slot, app, path string }

var walletLocations = []walletFile{
	{"dsh", "DeepSeek Harness", ".dsh/.credentials.yaml"},
	{"auth", "Pi", ".pi/agent/auth.json"},
	{"models", "Pi", ".pi/agent/models.json"},
	{"gemini", "Gemini CLI", ".gemini/settings.json"},
	{"geminienv", "Gemini CLI", ".gemini/.env"},
	{"grok", "Grok Build", ".grok/config.toml"},
	{"grokenv", "Grok Build", ".grok/.env"},
	{"byok", "Grok Build", ".grok/build-desktop/byok.json"},
}

type walletCandidate struct {
	Alias      string   `json:"alias,omitempty"`
	Saved      bool     `json:"saved,omitempty"`
	Current    bool     `json:"current,omitempty"`
	ID         string   `json:"id"`
	Mask       string   `json:"mask"`
	Source     string   `json:"source"`
	Path       string   `json:"path"`
	Also       []string `json:"also,omitempty"`
	Official   bool     `json:"official,omitempty"`
	Default    bool     `json:"default,omitempty"`
	Configured int64    `json:"configured,omitempty"`
}

var (
	deepSeekKey   = regexp.MustCompile(`^sk-[A-Za-z0-9_-]{16,128}$`)
	bigModelKey   = regexp.MustCompile(`^[A-Za-z0-9_-]{8,128}\.[A-Za-z0-9_-]{6,128}$`)
	choiceToken   = regexp.MustCompile(`^[a-f0-9]{64}$`)
	fileReference = regexp.MustCompile(`^file:[a-z]+:[a-f0-9]{32}:[a-f0-9]{64}:[a-zA-Z0-9_-]{2}••••[a-zA-Z0-9_-]{2}$`)
)

func (p *walletFiles) config(name string) []byte {
	if p == nil {
		return nil
	}
	root, err := os.OpenRoot(p.home)
	if err != nil {
		return nil
	}
	defer root.Close()
	for i, c := range name {
		if c != '/' {
			continue
		}
		info, err := root.Lstat(name[:i])
		if err != nil || !info.IsDir() || info.Mode().Perm()&0022 != 0 {
			return nil
		}
	}
	const size = 512 << 10
	before, err := root.Lstat(name)
	if err != nil || !before.Mode().IsRegular() || before.Size() > size || before.Mode().Perm()&0077 != 0 {
		return nil
	}
	f, err := root.Open(name)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(before, info) || info.Mode().Perm()&0077 != 0 {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(f, size+1))
	if err != nil || len(raw) > size {
		clear(raw)
		return nil
	}
	return raw
}

type fileKey struct {
	field      string
	key        []byte
	configured int64
	primary    bool
}

func (f fileKey) ref(slot string) string {
	sum := sha256.Sum256(f.key)
	return "file:" + slot + ":" + collect.Hash(f.field) + ":" + hex.EncodeToString(sum[:]) + ":" + string(f.key[:2]) + "••••" + string(f.key[len(f.key)-2:])
}
func referenceKeyMatches(ref string, key []byte) bool {
	sum := sha256.Sum256(key)
	return choiceReference(ref) && strings.SplitN(ref, ":", 5)[3] == hex.EncodeToString(sum[:])
}
func keyMask(ref string) string {
	if !choiceReference(ref) {
		return ""
	}
	return strings.SplitN(ref, ":", 5)[4]
}
func keyPath(ref string) string {
	if !fileReference.MatchString(ref) {
		return ""
	}
	for _, file := range walletLocations {
		if file.slot == strings.Split(ref, ":")[1] {
			return "~/" + file.path
		}
	}
	return ""
}

// An ordinary refresh reads just the chosen source. No fallback following
// deletion, rotation, a different field with the same value or a newer file.
func (p *walletFiles) resolve(source, ref string) []byte {
	if !fileReference.MatchString(ref) || p == nil {
		return nil
	}
	for _, file := range walletLocations {
		if file.slot != strings.Split(ref, ":")[1] {
			continue
		}
		var result []byte
		for _, item := range p.entries(source, file) {
			if hmac.Equal([]byte(item.ref(file.slot)), []byte(ref)) && result == nil {
				result = item.key
			} else {
				clear(item.key)
			}
		}
		return result
	}
	return nil
}

func walletToken(nonce [32]byte, scope, ref string) string {
	h := hmac.New(sha256.New, nonce[:])
	io.WriteString(h, scope+"\x00"+ref)
	return hex.EncodeToString(h.Sum(nil))
}

func walletChoiceToken(nonce [32]byte, a Account, ref, version string) string {
	return walletToken(nonce, a.ID+"\x00"+directBinding(walletOwner(a))+"\x00"+version, ref)
}

// Process-only opaque choices are scoped to the provider, card and owner.
// Ranking affects the initial selection only, never a confirmed binding.
func (p *walletFiles) choices(a Account, selected, current, version string) ([]walletCandidate, string) {
	out := []walletCandidate{}
	if p == nil {
		return out, ""
	}
	type option struct {
		walletCandidate
		ref    string
		digest [32]byte
		rank   int
	}
	var candidates []option
	for _, file := range walletLocations {
		for _, item := range p.entries(directSource(a), file) {
			ref := item.ref(file.slot)
			sum := sha256.Sum256(item.key)
			clear(item.key)
			token := walletChoiceToken(p.nonce, a, ref, version)
			official := file.slot == "dsh" && directSource(a) == "deepseek"
			rank := 2
			if official {
				rank = 1
				if item.primary {
					rank = 0
				}
			}
			row := walletCandidate{ID: token, Mask: keyMask(ref), Current: current == ref, Source: file.app, Path: "~/" + file.path, Official: official, Default: item.primary, Configured: item.configured}
			candidates = append(candidates, option{row, ref, sum, rank})
		}
	}
	slices.SortStableFunc(candidates, func(a, b option) int {
		if x := cmp.Compare(a.rank, b.rank); x != 0 {
			return x
		}
		return cmp.Compare(b.Configured, a.Configured)
	})
	seen := map[[32]byte]int{}
	var chosen string
	for _, c := range candidates {
		if index, ok := seen[c.digest]; ok {
			prev := &out[index]
			if c.Path != prev.Path && !slices.Contains(prev.Also, c.Path) {
				prev.Also = append(prev.Also, c.Path)
			}
			continue
		}
		seen[c.digest] = len(out)
		out = append(out, c.walletCandidate)
		if selected != "" && hmac.Equal([]byte(selected), []byte(c.ID)) {
			chosen = c.ref
		}
	}
	return out, chosen
}
