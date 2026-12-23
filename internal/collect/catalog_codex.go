package collect

import (
	"path/filepath"
	"slices"
	"strings"
)

// Codex and Work advertise product capabilities. supported_in_api does not
// establish that an API account has access, and defaults are not usage.
func codexCatalog(home string) []ModelSpec {
	dir := sessionDir(home, ".codex")
	if dir == "" {
		return nil
	}
	var specs []ModelSpec
	for _, name := range []string{"models_cache.json", "models_cache.codex_work_desktop.json"} {
		var cache struct {
			Models []struct {
				Slug, Visibility string
				Levels           []struct{ Effort string }   `json:"supported_reasoning_levels"`
				Speeds           []string                    `json:"additional_speed_tiers"`
				Tiers            []struct{ ID, Name string } `json:"service_tiers"`
			}
		}
		if readCatalogJSON(filepath.Join(dir, name), &cache) != nil {
			continue
		}
		for _, m := range cache.Models {
			id := strings.TrimSpace(m.Slug)
			if m.Visibility != "list" || id == "" {
				continue
			}
			spec := ModelSpec{Provider: "ChatGPT 订阅", ID: id, Fast: slices.Contains(m.Speeds, "fast")}
			for _, tier := range m.Tiers {
				if tier.ID == "priority" || strings.EqualFold(tier.Name, "Fast") {
					spec.Fast = true
				}
			}
			for _, level := range m.Levels {
				if effort := strings.TrimSpace(level.Effort); effort != "" {
					spec.Efforts = append(spec.Efforts, effort)
				}
			}
			specs = append(specs, spec)
		}
	}
	return specs
}
