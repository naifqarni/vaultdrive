//go:build unix

package store

import (
	"os"
	"syscall"
)

// keepOwner gives the file at tmp the owner and group of the file at path,
// best effort (it needs the right to: a rotation run as root has it).
func keepOwner(path, tmp string) {
	fi, err := os.Stat(path)
	if err != nil {
		return
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		_ = os.Chown(tmp, int(st.Uid), int(st.Gid))
	}
}
