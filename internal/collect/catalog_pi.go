package collect

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
)

// Only Pi's bundled package data is a model catalog. Profile files such as
// models.json can contain credentials and must never be used for discovery.
func piCatalog(home string) []ModelSpec {
	prefixes := []string{
		sessionDir("/", "opt", "homebrew"),
		sessionDir("/", "usr", "local"),
		sessionDir("/", "usr"),
	}
	if filepath.IsAbs(home) {
		prefixes = append(prefixes, sessionDir(home, ".local"), sessionDir(home, ".npm-global"))
	}
	return piCatalogAt(prefixes...)
}

func piCatalogAt(prefixes ...string) []ModelSpec {
	var dirs []string
	for _, prefix := range prefixes {
		if prefix == "" {
			continue
		}
		dir := sessionDir(prefix, "lib", "node_modules", "@earendil-works", "pi-coding-agent",
			"node_modules", "@earendil-works", "pi-ai", "dist", "providers", "data")
		if dir != "" {
			dirs = append(dirs, dir)
		}
	}
	var out []ModelSpec
	for _, source := range []struct{ provider, api string }{
		{"google-ai-ultra", "google-interactions"},
		{"google", "google-generative-ai"},
		{"deepseek", "openai-completions"},
	} {
		for _, dir := range dirs {
			models := piProviderCatalog(dir, source.provider, source.api)
			if len(models) > 0 {
				// Two installs may ship different versions of the same catalog.
				out = append(out, models...)
				break
			}
		}
	}
	return out
}

func piProviderCatalog(dir, provider, api string) []ModelSpec {
	var data map[string]map[string]struct {
		ID        string             `json:"id"`
		Provider  string             `json:"provider"`
		Reasoning bool               `json:"reasoning"`
		Levels    map[string]*string `json:"thinkingLevelMap"`
	}
	if err := readCatalogJSON(filepath.Join(dir, provider+".json"), &data); err != nil {
		return nil
	}
	var out []ModelSpec
	for _, key := range slices.Sorted(maps.Keys(data[api])) {
		m := data[api][key]
		if m.Provider != provider || m.ID == "" || key != "chat:"+m.ID {
			continue
		}
		spec := ModelSpec{Provider: piProvider(provider), ID: m.ID}
		if m.Reasoning {
			// Pi records its selectable level names as keys. Values are wire
			// spellings, and null marks a level as unsupported.
			for _, level := range []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"} {
				if mapped := m.Levels[level]; mapped != nil && strings.TrimSpace(*mapped) != "" {
					spec.Efforts = append(spec.Efforts, level)
				}
			}
		}
		out = append(out, spec)
	}
	return out
}
