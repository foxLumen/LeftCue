package local

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Refresh even on a scan with no new receipts. GETs use only this snapshot.
func (s *Store) refreshMissingDirectories(ctx context.Context) {
	paths := s.paths.Load()
	if paths == nil || ctx.Err() != nil {
		return
	}
	home, _ := os.UserHomeDir()
	temp := filepath.Clean(os.TempDir())
	roots := []string{home, temp}
	if runtime.GOOS == "darwin" {
		roots = append(roots, "/tmp", "/private/tmp")
	}
	// macOS records the same per-user temp root as /var/... and /private/var/....
	if real, err := filepath.EvalSymlinks(temp); err == nil && real != temp {
		roots = append(roots, real)
	}
	missing := make(map[string]bool)
	for id, hint := range *paths {
		if ctx.Err() != nil {
			return
		}
		if hint.local && directoryMissing(hint.path, roots) {
			missing[id] = true
		}
	}
	old := s.missing.Load()
	if ctx.Err() != nil || (old == nil && len(missing) == 0) || (old != nil && maps.Equal(*old, missing)) {
		return
	}
	s.missing.Store(&missing)
}

// Limit probes to known local roots. Never follow a journal-provided symlink,
// mistake unavailable cloud folders for deletions, or treat a failed lookup
// other than a missing component as evidence.
func directoryMissing(path string, roots []string) bool {
	for _, base := range roots {
		if !filepath.IsAbs(base) || base == "/" {
			continue
		}
		rel, err := filepath.Rel(base, path)
		if err != nil || !filepath.IsLocal(rel) || rel == "." {
			continue
		}
		for _, prefix := range []string{"library/cloudstorage", "library/mobile documents"} {
			if strings.HasPrefix(strings.ToLower(rel)+"/", prefix+"/") {
				return false
			}
		}
		root, err := os.OpenRoot(base)
		if err != nil {
			return false
		}
		defer root.Close()
		name := "."
		for _, part := range strings.Split(rel, string(filepath.Separator)) {
			name = filepath.Join(name, part)
			info, err := root.Lstat(name)
			if err != nil {
				return errors.Is(err, os.ErrNotExist)
			}
			if !info.IsDir() {
				return info.Mode().IsRegular()
			}
		}
		return false
	}
	return false
}
