package local

import (
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
	"go.yaml.in/yaml/v3"
)

type keyFamily struct {
	provider, host string
	env            []string
	pattern        *regexp.Regexp
}

func (f keyFamily) official(value string) bool {
	u, err := url.Parse(value)
	return err == nil && u.Scheme == "https" && u.Host == f.host && u.User == nil
}
func (f keyFamily) named(name string) bool {
	for _, exact := range f.env {
		if name == exact || strings.HasPrefix(name, exact+"_") || strings.HasSuffix(name, "_"+exact) {
			return true
		}
	}
	return false
}

// Timestamps must describe a single entry. File modification times also
// change for unrelated edits and must not affect selection.
func keyTime(values ...any) int64 {
	for _, v := range values {
		var n int64
		switch t := v.(type) {
		case time.Time:
			n = t.Unix()
		case string:
			if date, err := time.Parse(time.RFC3339, t); err == nil {
				n = date.Unix()
			} else {
				n, _ = strconv.ParseInt(t, 10, 64)
			}
		case float64:
			n = int64(t)
		case int64:
			n = t
		case int:
			n = int64(t)
		}
		if n >= 1e12 {
			n /= 1000
		}
		if n >= 946684800 && n <= time.Now().Unix()+300 {
			return n
		}
	}
	return 0
}

func (p *walletFiles) entries(source string, file walletFile) []fileKey {
	var f keyFamily
	switch source {
	case "deepseek":
		f = keyFamily{"deepseek", "api.deepseek.com", []string{"DEEPSEEK_API_KEY"}, deepSeekKey}
	case "bigmodel":
		f = keyFamily{"zhipu-api", "open.bigmodel.cn", []string{"ZHIPU_API_KEY", "ZHIPUAI_API_KEY", "BIGMODEL_API_KEY"}, bigModelKey}
	default:
		return nil
	}
	data := p.config(file.path)
	if len(data) == 0 {
		return nil
	}
	defer clear(data)
	var keys []fileKey
	add := func(field, value string, primary bool, at int64) {
		if f.pattern.MatchString(value) {
			keys = append(keys, fileKey{field, []byte(value), at, primary})
		}
	}
	switch file.slot {
	case "dsh":
		// Only the references map holds API keys. Never inspect session records.
		var cfg struct {
			Refs map[string]any `yaml:"refs"`
		}
		if yaml.Unmarshal(data, &cfg) != nil {
			return nil
		}
		custom := map[string]bool{}
		if len(cfg.Refs) > 1 || cfg.Refs[f.env[0]] == nil && len(cfg.Refs) > 0 {
			custom = p.harnessRefs(f)
		}
		for name, value := range cfg.Refs {
			if !f.named(name) && !custom[name] {
				continue
			}
			primary := name == f.env[0]
			switch v := value.(type) {
			case string:
				add(name, v, primary, 0)
			case map[string]any:
				key, _ := v["value"].(string)
				add(name, key, primary, keyTime(v["updatedAt"], v["createdAt"]))
			}
		}
	case "auth":
		var cfg map[string]struct {
			Type, Key            string
			UpdatedAt, CreatedAt any
		}
		if json.Unmarshal(data, &cfg) != nil {
			return nil
		}
		rec := cfg[f.provider]
		if rec.Type == "api_key" {
			add(f.provider, rec.Key, true, keyTime(rec.UpdatedAt, rec.CreatedAt))
		}
	case "models", "gemini", "byok":
		// A custom provider is identified by its exact HTTPS origin, never
		// by a substring in its alias or the names of its models.
		var cfg struct {
			Providers map[string]struct {
				BaseURL, APIKey      string
				UpdatedAt, CreatedAt any
			}
			Env map[string]string
		}
		if json.Unmarshal(data, &cfg) != nil {
			return nil
		}
		for name, rec := range cfg.Providers {
			if f.official(rec.BaseURL) {
				add("providers/"+name, rec.APIKey, name == f.provider, keyTime(rec.UpdatedAt, rec.CreatedAt))
			}
		}
		if file.slot == "gemini" {
			for name, value := range cfg.Env {
				if f.named(name) {
					add("env/"+name, value, false, 0)
				}
			}
		}
		if file.slot == "byok" {
			var direct map[string]any
			if json.Unmarshal(data, &direct) == nil {
				for name, v := range direct {
					if name == f.provider+"ApiKey" || f.named(name) {
						if key, ok := v.(string); ok {
							add(name, key, false, 0)
						}
					}
				}
			}
		}
	case "grok":
		var cfg struct {
			Providers map[string]struct {
				BaseURL   string `toml:"base_url"`
				APIKey    string `toml:"api_key"`
				UpdatedAt any    `toml:"updated_at"`
				CreatedAt any    `toml:"created_at"`
			} `toml:"providers"`
		}
		if toml.Unmarshal(data, &cfg) != nil {
			return nil
		}
		for name, rec := range cfg.Providers {
			if f.official(rec.BaseURL) {
				add("providers/"+name, rec.APIKey, false, keyTime(rec.UpdatedAt, rec.CreatedAt))
			}
		}
	case "geminienv", "grokenv":
		// Parse literal assignments only. No process environment, project
		// files, interpolation, shell commands or includes.
		values := map[string]string{}
		for _, line := range strings.Split(string(data), "\n") {
			name, value, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(line), "export "), "=")
			name = strings.TrimSpace(name)
			if !ok || !f.named(name) {
				continue
			}
			v := strings.TrimSpace(value)
			if len(v) > 1 && (v[0] == '"' || v[0] == '\'') && v[0] == v[len(v)-1] {
				v = v[1 : len(v)-1]
			}
			values[name] = v
		}
		for name, v := range values {
			add(name, v, false, 0)
		}
	}
	slices.SortFunc(keys, func(a, b fileKey) int { return strings.Compare(a.field, b.field) })
	return keys
}

// Only explicit provider records that associate an API-key reference
// with the corresponding official origin can authorize an arbitrary alias.
func (p *walletFiles) harnessRefs(f keyFamily) map[string]bool {
	out := map[string]bool{}
	var visit func(any, int)
	visit = func(node any, depth int) {
		if depth > 24 {
			return
		}
		switch v := node.(type) {
		case map[string]any:
			host, _ := v["baseUrl"].(string)
			if host == "" {
				host, _ = v["baseURL"].(string)
			}
			name, _ := v["apiKeyEnv"].(string)
			if name != "" && f.official(host) {
				out[name] = true
			}
			for _, child := range v {
				visit(child, depth+1)
			}
		case []any:
			for _, child := range v {
				visit(child, depth+1)
			}
		}
	}
	for _, profile := range []string{"desktop", "web", "acp"} {
		data := p.config(".dsh/profiles/" + profile + "/cordis.patch.yml")
		var patch any
		if len(data) > 0 && yaml.Unmarshal(data, &patch) == nil {
			visit(patch, 0)
		}
		clear(data)
	}
	return out
}
