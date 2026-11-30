//go:build !windows

package updater

func msiInProgress() error { return nil }
