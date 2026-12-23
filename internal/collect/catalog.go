package collect

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"regexp"
	"slices"
)

// ModelSpec is a local product candidate, never a usage record or an
// assertion about the permissions of a particular account.
type ModelSpec struct {
	Provider string   `json:"provider"`
	Agent    string   `json:"agent,omitempty"`
	ID       string   `json:"id"`
	Efforts  []string `json:"efforts,omitempty"`
	Fast     bool     `json:"fast"`
}

func readCatalogJSON(path string, dst any) error {
	const limit = 4 << 20
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return errors.New("模型目录文件无效")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(b) > limit {
		return errors.New("无法读取模型目录")
	}
	return json.Unmarshal(b, dst)
}

func Catalog(home string) []ModelSpec {
	return mergeCatalogs(codexCatalog(home), orcaCatalog(home), piCatalog(home))
}

var validCatalogID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$`)
var validLevel = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// Keep independent sets of capabilities separate. In particular, a Fast
// flag from one client does not extend the efforts listed by another.
func mergeCatalogs(groups ...[]ModelSpec) []ModelSpec {
	type identity struct {
		provider, agent, id string
		fast                bool
	}
	seen := make(map[identity]int)
	out := []ModelSpec{}
	for _, group := range groups {
		for _, m := range group {
			if m.Provider == "" || !validCatalogID.MatchString(m.ID) {
				continue
			}
			key := identity{m.Provider, m.Agent, m.ID, m.Fast}
			i, found := seen[key]
			if !found {
				i = len(out)
				seen[key] = i
				spec := m
				spec.Efforts = nil
				out = append(out, spec)
			}
			for _, level := range m.Efforts {
				if validLevel.MatchString(level) && !slices.Contains(out[i].Efforts, level) {
					out[i].Efforts = append(out[i].Efforts, level)
				}
			}
		}
	}
	return out
}
