//go:build windows

package mappack

import (
	"os"

	"golang.org/x/sys/windows"
)

// openSnapshotReadOnly reopens the finalized snapshot read-only with FILE_SHARE_READ and
// FILE_SHARE_DELETE (never FILE_SHARE_WRITE), so active pins cannot be modified/truncated
// and releasing or unlinking on Close never truncates a pinned reader.
func openSnapshotReadOnly(name string) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(
		p,
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: name, Err: err}
	}
	return os.NewFile(uintptr(h), name), nil
}
