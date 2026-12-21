//go:build !windows

package mappack

import "os"

// openSnapshotReadOnly reopens the finalized snapshot read-only.
func openSnapshotReadOnly(name string) (*os.File, error) {
	return os.Open(name)
}
