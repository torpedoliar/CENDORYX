//go:build windows

package updater

import (
	"errors"

	"golang.org/x/sys/windows"
)

// msiInProgress checks whether Windows Installer holds the Global\_MSIExecute mutex.
func msiInProgress() error {
	name, err := windows.UTF16PtrFromString(`Global\_MSIExecute`)
	if err != nil {
		return err
	}
	h, err := windows.OpenMutex(windows.SYNCHRONIZE, false, name)
	if err == nil {
		_ = windows.CloseHandle(h)
		return errors.New("another Windows Installer (MSI) installation is already in progress")
	}
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return errors.New("another Windows Installer (MSI) installation is already in progress")
	}
	return nil
}
