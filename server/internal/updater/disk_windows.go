//go:build windows

package updater

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

func freeDiskBytes(path string) (uint64, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var freeBytes uint64
	if err := windows.GetDiskFreeSpaceEx(p, &freeBytes, nil, nil); err != nil {
		return 0, err
	}
	return freeBytes, nil
}

var _ = unsafe.Sizeof(0)
