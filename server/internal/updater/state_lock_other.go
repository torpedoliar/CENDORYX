//go:build !windows

package updater

// stateLockHeld has no Windows boot recovery to synchronize with.
func stateLockHeld() bool { return false }
