package collect

import (
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAntigravityWorktrees(t *testing.T) {
	home := t.TempDir()
	projects := filepath.Join(home, ".gemini", "config", "projects")
	base := filepath.Join(home, ".gemini", "antigravity", "worktrees", "repo one")
	root := filepath.Join(home, "project", "repo one")
	other := filepath.Join(home, "elsewhere", "repo one")
	old, current := filepath.Join(base, "old"), filepath.Join(base, "current")
	occupied, changed := filepath.Join(base, "occupied"), filepath.Join(base, "changed")
	for _, dir := range []string{projects, current, occupied, changed, root, other} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	uri := func(path string) string { return (&url.URL{Scheme: "file", Path: path}).String() }
	writeProject := func(name string, repos, paths []string) {
		t.Helper()
		var roots, envs []string
		for _, repo := range repos {
			roots = append(roots, fmt.Sprintf(`{"gitFolder":{"folderUri":%q}}`, uri(repo)))
		}
		for _, path := range paths {
			envs = append(envs, fmt.Sprintf(`{"resources":{"resources":[{"folderUri":%q}]}}`, uri(path)))
		}
		data := fmt.Sprintf(`{"projectResources":{"resources":[%s]},"environments":{"environments":[%s]}}`,
			strings.Join(roots, ","), strings.Join(envs, ","))
		if err := os.WriteFile(filepath.Join(projects, name+".json"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	live := func(path string) string {
		switch path {
		case current:
			return root
		case changed:
			return other
		case occupied:
			return ""
		default:
			t.Fatalf("unexpected live lookup: %s", path)
			return ""
		}
	}
	check := func(want map[string]string) {
		t.Helper()
		if got := antigravityWorktrees(home, live); !maps.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	}

	writeProject("one", []string{other}, []string{old, current})
	check(nil) // The project resource no longer agrees with Git.
	writeProject("one", []string{root, other}, []string{old, current})
	check(nil) // Ambiguous repository names within a project.
	writeProject("one", []string{root}, []string{old, current, changed})
	check(nil) // Conflicting live siblings.
	writeProject("one", []string{root}, []string{old})
	writeProject("two", []string{root}, []string{current})
	check(nil) // The live sibling belongs to another project.

	writeProject("one", []string{filepath.Join(home, "different"), root}, []string{
		old, current, occupied, filepath.Join(old, "subdir"), filepath.Join(home, "repo one", "old"),
	})
	check(map[string]string{old: root})
	writeProject("two", []string{other}, []string{old, changed})
	check(nil) // Two projects claim the same deleted path.
}
