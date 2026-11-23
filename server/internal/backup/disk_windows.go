//go:build windows

package backup

import (
	"path/filepath"

	"golang.org/x/sys/windows"
)

// DiskUsage reports total and available bytes on the volume or UNC share holding path.
func DiskUsage(path string) (totalBytes, freeBytes uint64, err error) {
	path = existingAncestor(path)
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, 0, err
	}
	var avail, total, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(p, &avail, &total, &totalFree); err != nil {
		return 0, 0, err
	}
	return total, avail, nil
}
