//go:build unix

package server

import "golang.org/x/sys/unix"

// diskSpace returns the free and total bytes of the file system holding
// dir, or zeros when it cannot be read.
func diskSpace(dir string) (free, total int64) {
	if dir == "" {
		return 0, 0
	}
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, 0
	}
	bs := int64(st.Bsize) //nolint:unconvert // Bsize is uint32 on some systems
	return int64(st.Bavail) * bs, int64(st.Blocks) * bs
}
