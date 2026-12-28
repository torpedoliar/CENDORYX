//go:build windows

package updater

// Windows needs nothing: files created under the data dir inherit its ACL, which already
// grants the service account (deploy/windows/setup.ps1).
func adoptForService(string, ...string) error { return nil }
