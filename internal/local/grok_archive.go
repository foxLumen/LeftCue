package local

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"

	"leftcue/internal/collect"
)

// Keep the original bytes, including out-of-range rows. The account
// service never needs access to the user's project or download directory.
var errGrokArchive = errors.New("无法保存 Grok 原始账单")

func (s *Store) archiveGrokFile(r io.Reader) (path string, created bool, err error) {
	dir := s.dir
	for _, part := range []string{"imports", "grok"} {
		dir = filepath.Join(dir, part)
		if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
			return "", false, errGrokArchive
		}
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
			return "", false, errGrokArchive
		}
	}
	f, err := os.CreateTemp(dir, ".upload-*")
	if err != nil {
		return "", false, errGrokArchive
	}
	defer os.Remove(f.Name())
	digest := sha256.New()
	size, err := io.Copy(io.MultiWriter(f, digest), io.LimitReader(r, collect.MaxGrokBytes+1))
	if size > collect.MaxGrokBytes {
		f.Close()
		return "", false, errors.New("Grok CSV 文件不能超过 64 MiB")
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return "", false, errGrokArchive
	}
	name := hex.EncodeToString(digest.Sum(nil))
	path = filepath.Join(dir, name+".csv")
	// A hard link publishes the completed file without overwriting another
	// upload. Verify existing bytes rather than trusting a supplied filename.
	if err := os.Link(f.Name(), path); err == nil {
		return path, true, nil
	} else if !os.IsExist(err) {
		return "", false, errGrokArchive
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != size {
		return "", false, errGrokArchive
	}
	old, err := os.Open(path)
	if err != nil {
		return "", false, errGrokArchive
	}
	defer old.Close()
	digest.Reset()
	if _, err = io.Copy(digest, io.LimitReader(old, size+1)); err != nil || hex.EncodeToString(digest.Sum(nil)) != name {
		return "", false, errGrokArchive
	}
	return path, false, nil
}

func (s *Store) wantedHistory() historyRanges {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.wanted
}

// launchd may not have access to the project when a later backfill runs.
// Make a private, discoverable copy for installations with limited history.
func (s *Store) localGrokOriginal(path string) (string, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", false, errGrokArchive
	}
	return s.archiveGrokFile(f)
}
