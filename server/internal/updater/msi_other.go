//go:build !windows

package updater

func msiInProgress() error { return nil }

func installerSources(string) ([]string, error) { return nil, nil }
