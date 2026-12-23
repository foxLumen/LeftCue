//go:build !unix

package local

import "os"

func journalIdentity(info os.FileInfo) string { return info.Name() }
