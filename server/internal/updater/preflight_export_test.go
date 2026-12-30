package updater

import "context"

// SetDiskForTest replaces the database size, volume and free space lookups; nil keeps the real one.
func SetDiskForTest(dbSize uint64, volume func(path string) (string, error), free func(path string) (uint64, error)) func() {
	oldDB, oldVolume, oldFree := dbSizeFn, volumeFn, freeDiskFn
	dbSizeFn = func(context.Context, string) (uint64, error) { return dbSize, nil }
	if volume != nil {
		volumeFn = volume
	}
	if free != nil {
		freeDiskFn = free
	}
	return func() { dbSizeFn, volumeFn, freeDiskFn = oldDB, oldVolume, oldFree }
}

// ExistingFolderForTest and VolumeIDForTest reach the real lookups.
var (
	ExistingFolderForTest = existingFolder
	VolumeIDForTest       = volumeID
)
