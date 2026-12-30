//go:build windows

package updater

import (
	"errors"

	"golang.org/x/sys/windows"
)

// stateLockName is the mutex the boot recovery task and this service share while either is
// finishing a Windows update. The service keeps it while it starts recovery and until its
// history is written; boot recovery holds it while it checks/repairs, so the service never
// judges the run before the installer work has settled.
const stateLockName = `Global\CendoryxUpdaterState`

// stateLockHeld reports whether another process (boot recovery or the service itself) holds
// the state lock.
func stateLockHeld() bool {
	name, err := windows.UTF16PtrFromString(stateLockName)
	if err != nil {
		return false
	}
	h, err := windows.OpenMutex(windows.SYNCHRONIZE, false, name)
	if err == nil {
		_ = windows.CloseHandle(h)
		return true
	}
	return errors.Is(err, windows.ERROR_ACCESS_DENIED)
}
