//go:build !windows

package mappack

import "syscall"

// freeSpace reports the bytes available to this process on dir's volume.
func freeSpace(dir string) (uint64, bool) {
	var st syscall.Statfs_t
	if syscall.Statfs(dir, &st) != nil {
		return 0, false
	}
	return uint64(st.Bavail) * uint64(st.Bsize), true
}
