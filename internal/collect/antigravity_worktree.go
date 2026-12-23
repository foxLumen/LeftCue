package collect

import (
	"maps"
	"os"
	"path/filepath"
)

// Decode only directory references from the local project configuration.
type antiResources struct {
	Resources []struct {
		FolderURI string
		GitFolder struct{ FolderURI string }
	}
}

type antiProject struct {
	ProjectResources antiResources
	Environments     struct {
		Environments []struct{ Resources antiResources }
	}
}

// Recover deleted environments only. Existing directories use live Git
// checks, including when a new checkout has reused an old path.
func antigravityWorktrees(home string, live func(string) string) map[string]string {
	configs := sessionDir(home, ".gemini", "config", "projects")
	base := sessionDir(home, ".gemini", "antigravity", "worktrees")
	if configs == "" || base == "" || !filepath.IsAbs(base) {
		return nil
	}
	entries, err := os.ReadDir(configs)
	if err != nil {
		return nil
	}
	out := make(map[string]string)
	for _, entry := range entries {
		if !entry.Type().IsRegular() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		var project antiProject
		if readCatalogJSON(filepath.Join(configs, entry.Name()), &project) == nil {
			project.addDeletedWorktrees(base, live, out)
		}
	}
	// Keep conflicts blocked until all projects have been considered.
	maps.DeleteFunc(out, func(_, root string) bool { return root == "" })
	return out
}

func (p antiProject) addDeletedWorktrees(base string, live func(string) string, out map[string]string) {
	type siblings struct {
		root     string
		verified bool
		missing  []string
	}
	// A repository name only identifies a candidate parent within this project.
	groups := make(map[string]*siblings)
	for _, resource := range p.ProjectResources.Resources {
		root := antiWorkspacePath(antiMessage(resource.GitFolder.FolderURI))
		if root == "" || filepath.Clean(root) != root || filepath.Dir(root) == root {
			continue
		}
		parent := sessionDir(base, filepath.Base(root))
		if parent == "" {
			continue
		}
		if group := groups[parent]; group != nil {
			group.root = ""
		} else {
			groups[parent] = &siblings{root: root}
		}
	}
	for _, env := range p.Environments.Environments {
		for _, resource := range env.Resources.Resources {
			path := antiWorkspacePath(antiMessage(resource.FolderURI))
			group := groups[filepath.Dir(path)]
			if group == nil || filepath.Clean(path) != path {
				continue
			}
			info, err := os.Lstat(path)
			if os.IsNotExist(err) {
				group.missing = append(group.missing, path)
				continue
			}
			if err != nil || !info.IsDir() || group.root == "" {
				continue
			}
			if root := live(path); root == group.root {
				group.verified = true
			} else if root != "" {
				group.root = ""
			}
		}
	}
	for _, group := range groups {
		if !group.verified {
			group.root = ""
		}
		for _, path := range group.missing {
			if prior, ok := out[path]; ok && prior != group.root {
				out[path] = ""
			} else {
				out[path] = group.root
			}
		}
	}
}
