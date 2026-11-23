//go:build !windows

package backup

import "golang.org/x/sys/unix"

// DiskUsage reports total and available bytes on the filesystem holding path.
func DiskUsage(path string) (totalBytes, freeBytes uint64, err error) {
	path = existingAncestor(path)
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, 0, err
	}
	bsize := uint64(st.Bsize)
	return st.Blocks * bsize, st.Bavail * bsize, nil
}
