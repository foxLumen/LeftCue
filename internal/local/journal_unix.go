//go:build unix

package local

import (
	"fmt"
	"os"
	"syscall"
)

func journalIdentity(info os.FileInfo) string {
	st := info.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("%d:%d", st.Dev, st.Ino)
}
