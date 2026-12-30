//go:build windows

package updater

import "os"

// Windows needs nothing: files created under the data dir inherit its ACL, which already
// grants the service account (deploy/windows/setup.ps1).
func adoptForService(string, ...string) error { return nil }

// updater-backups inherits the data dir's ACL, so there is nothing to share or to claim.
func shareWithService(string, string) error { return nil }

func claimDir(string) error { return nil }

func ownedByUpdater(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}
