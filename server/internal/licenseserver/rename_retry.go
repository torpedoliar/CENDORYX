package licenseserver

import (
	"errors"
	"os"
	"runtime"
	"time"
)

// windowsRetryAttempts bounds the retry loop for a transient sharing violation. A virus
// scanner or indexer briefly holds a freshly written file, which makes Rename of its parent
// directory fail with "Access is denied" on Windows only; POSIX rename is atomic and has no
// such window, so the loop costs nothing there. A scanner that holds the directory for the
// whole write (some endpoint agents on a monitored tree do) outlasts any bounded retry —
// that is a host configuration fact, not something this code can wait out.
const windowsRetryAttempts = 6

// renameWithRetry renames staging into place, retrying a Windows sharing violation. It only
// retries that specific transient shape; a real permission or layout problem still fails
// immediately with its own error.
func renameWithRetry(oldPath, newPath string) error {
	err := os.Rename(oldPath, newPath)
	if err == nil || runtime.GOOS != "windows" {
		return err
	}
	for attempt := 1; attempt < windowsRetryAttempts; attempt++ {
		if !isSharingViolation(err) {
			return err
		}
		time.Sleep(time.Duration(attempt) * 50 * time.Millisecond)
		if err = os.Rename(oldPath, newPath); err == nil {
			return nil
		}
	}
	return err
}

// isSharingViolation matches ERROR_ACCESS_DENIED / ERROR_SHARING_VIOLATION as Windows
// reports them through os.Rename.
func isSharingViolation(err error) bool {
	var pe *os.PathError
	if !errors.As(err, &pe) {
		return false
	}
	msg := pe.Err.Error()
	return msg == "Access is denied." || msg == "The process cannot access the file because it is being used by another process."
}
